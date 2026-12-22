package connect

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

type service struct {
	d *module.Deps
	// runStarted, when set (tests only), is called as a per-connection job starts (kind, payload).
	runStarted func(ctx context.Context, tid uuid.UUID, kind string, j connJob)
	metaApp    metaAppCache // contracts.MetaApp (metaapp.go)
	// retentionAt: when this process last looked for buyer data past its platform's retention (retention.go)
	retentionMu sync.Mutex
	retentionAt time.Time
	// simRestored: simulated connections whose published listings were given back to the simulator (restoreSim)
	simRestored sync.Map
}

func newService(d *module.Deps) *service { return &service{d: d} }

func (s *service) now() time.Time { return s.d.Clock.Now().UTC() }

// devExceptions reports whether a development-only relaxation applies (http / private WooCommerce shop addresses,
// BUG-0699): the simulator AND OWLETLY_ENV dev / test (config.DevExceptions, D-831) — never live, and never in a
// simulator-mode staging deployment (OWLETLY_ENV=prod).
func (s *service) devExceptions() bool { return s.d.Integr.Simulated() && s.d.Config.DevExceptions() }

func digestHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hashState(state string) string { return digestHex([]byte("owletly:connect:state:" + state)) }

func (s *service) publish(ctx context.Context, tx pgx.Tx, tid uuid.UUID, typ, subject string, data any) error {
	e, err := events.New(tid, typ, subject, data)
	if err != nil {
		return err
	}
	e.OccurredAt = s.now()
	return s.d.Bus.PublishTx(ctx, tx, e)
}

func (s *service) audit(ctx context.Context, tx pgx.Tx, action, resource, id string, before, after any) error {
	return s.d.Audit.Record(ctx, tx, audit.Entry{Action: action, Resource: resource, ResourceID: id, Before: before, After: after, At: s.now()})
}

func (s *service) platformEnabled(ctx context.Context, tid uuid.UUID, platform string) bool {
	return s.d.Flags.Enabled(ctx, tid, flagKey(platform))
}

func (s *service) mode() string {
	if s.d.Integr.Simulated() {
		return "simulator"
	}
	return "live"
}

func profileOf(platform string) (commerce.Profile, error) {
	p, ok := commerce.ProfileOf(platform)
	if !ok {
		return p, apperr.NotFound("platform", platform)
	}
	return p, nil
}

func (s *service) enqueue(ctx context.Context, tx pgx.Tx, tid uuid.UUID, kind string, payload any, unique string, at time.Time) error {
	j := jobs.Job{Kind: kind, TenantID: &tid, Payload: jobs.MustJSON(payload), UniqueKey: unique}
	if !at.IsZero() {
		j.RunAt = at
	}
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, j)
	return err
}

// enqueueRequested queues a run someone asked for ("Sync now", ops resync): never dropped. A queued or retrying job of
// the same stream runs now with this request; a running one runs exactly once more when it ends (jobs.Job.Coalesce).
func (s *service) enqueueRequested(ctx context.Context, tx pgx.Tx, tid uuid.UUID, kind string, payload any, unique string) error {
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: kind, TenantID: &tid, Payload: jobs.MustJSON(payload), UniqueKey: unique, Coalesce: true,
		MergePayload: true}) // a full resync survives a later plain "Sync now" coalesced into it (2026-12-05 review)
	return err
}

type connJob struct {
	ConnectionID uuid.UUID   `json:"connection_id"`
	Trigger      string      `json:"trigger,omitempty"`
	All          bool        `json:"all,omitempty"`
	ProductIDs   []uuid.UUID `json:"product_ids,omitempty"`
	Bucket       int64       `json:"bucket,omitempty"`
	// Full: the run starts from an empty cursor (a full resync). Kept on the job so a follow-up run coalesced while a
	// pull was running (which saves its own cursor when it ends) still starts from scratch.
	Full bool `json:"full,omitempty"`
}

// --- app credentials (owletly's app at a platform) ----------------------------------------------------------------

// appCreds is Owletly's app at platform: its id and secrets from the server environment (OWLETLY_<PLATFORM>_*,
// D-1676, through the integrations hub: the one source), with the public extras and the api_version override the
// operator keeps in connect.app_credentials (connect.set_app_extras). ok reports whether the environment configures
// the app; extras alone configure nothing.
func (s *service) appCreds(ctx context.Context, platform string) (commerce.AppCredentials, bool, error) {
	var row appCredRow
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		row, _, err = getAppCred(ctx, tx, platform)
		return err
	}); err != nil {
		return commerce.AppCredentials{}, false, err
	}
	out := commerce.AppCredentials{APIVersion: row.APIVersion, Extra: map[string]string{}}
	for k, v := range row.Extra {
		out.Extra[k] = v
	}
	if s.d.Integr == nil {
		return out, false, nil
	}
	return out, applyPlatformApp(&out, platform, s.d.Integr.Platform()), nil
}

// applyPlatformApp fills Owletly's app at platform from the server environment (OWLETLY_<PLATFORM>_*, D-1676, read
// once into the integrations hub): the client id and secret (Meta: the app id, secret and verify token — the id is
// required with the secret, config.MetaApp; Amazon: also the application id; Whop: also the ws_… webhook signing
// secret, which Whop signs deliveries with instead of the client secret; WooCommerce: the webhook master secret).
// The row's public extras (config ids, pii_role, api_version) are kept. It reports whether the environment configures
// the app at all.
func applyPlatformApp(app *commerce.AppCredentials, platform string, pc config.PlatformCredentials) bool {
	if app.Extra == nil {
		app.Extra = map[string]string{}
	}
	provider := platformProvider(platform)
	if provider == "" || !pc.Configured(provider) {
		return false
	}
	oauth := func(o config.OAuthApp) { app.ClientID, app.ClientSecret = o.ClientID, o.ClientSecret }
	switch platform {
	case commerce.PlatformShopify:
		oauth(pc.Shopify)
	case commerce.PlatformDaraz:
		oauth(pc.Daraz)
	case commerce.PlatformWhop:
		oauth(pc.Whop.OAuthApp)
		app.WebhookSecret = pc.Whop.WebhookSecret
	case commerce.PlatformGoogleMerchant:
		oauth(pc.Google)
	case commerce.PlatformAliExpress:
		oauth(pc.AliExpress)
	case commerce.PlatformAmazon:
		app.ClientID, app.ClientSecret, app.Extra["application_id"] = pc.Amazon.ClientID, pc.Amazon.ClientSecret, pc.Amazon.AppID
	case commerce.PlatformWooCommerce:
		app.WebhookSecret = pc.WooCommerce.WebhookSecret
	case contracts.MetaAppPlatform:
		app.ClientID, app.ClientSecret = pc.Meta.AppID, pc.Meta.AppSecret
		if pc.Meta.VerifyToken != "" {
			app.Extra["verify_token"] = pc.Meta.VerifyToken
		}
	}
	return true
}

// platformProvider names the credentials section (config.Provider*) that holds Owletly's app at platform in the
// server environment, or "" for a platform the environment knows no app of.
func platformProvider(platform string) string {
	switch platform {
	case commerce.PlatformShopify:
		return config.ProviderShopify
	case commerce.PlatformDaraz:
		return config.ProviderDaraz
	case commerce.PlatformWhop:
		return config.ProviderWhop
	case commerce.PlatformGoogleMerchant:
		return config.ProviderGoogle
	case commerce.PlatformAliExpress:
		return config.ProviderAliExpress
	case commerce.PlatformAmazon:
		return config.ProviderAmazon
	case commerce.PlatformWooCommerce:
		return config.ProviderWooCommerce
	case contracts.MetaAppPlatform:
		return config.ProviderMeta
	}
	return ""
}

// envApp reports whether the server environment configures Owletly's app at platform (D-1676) and the credentials
// section it lives in; false when the hub is absent (unit tests) or the section is not set (ops_reads).
func (s *service) envApp(platform string) (string, bool) {
	provider := platformProvider(platform)
	if provider == "" || s.d == nil || s.d.Integr == nil {
		return provider, false
	}
	return provider, s.d.Integr.Configured(provider)
}

// --- connection credentials (sealed) --------------------------------------------------------------------------------

func credPurpose(connID uuid.UUID, field string) string {
	return "connect:" + connID.String() + ":" + field
}

func (s *service) sealGrant(tid, connID uuid.UUID, g commerce.Grant) (credRow, error) {
	v := s.d.Vault
	if v == nil {
		return credRow{}, apperr.Internal(vault.ErrNoKey)
	}
	acc, err := v.SealString(tid, credPurpose(connID, "access"), g.AccessToken)
	if err != nil {
		return credRow{}, apperr.Internal(err)
	}
	c := credRow{ConnectionID: connID, SealedAccess: acc, TokenHint: vault.Hint(g.AccessToken), KeyID: v.KeyID(), Scopes: g.Scopes, ExpiresAt: g.ExpiresAt}
	if c.Scopes == nil {
		c.Scopes = []string{}
	}
	if g.RefreshToken != "" {
		if c.SealedRefresh, err = v.SealString(tid, credPurpose(connID, "refresh"), g.RefreshToken); err != nil {
			return credRow{}, apperr.Internal(err)
		}
	}
	if len(g.Extra) > 0 {
		if c.SealedExtra, err = v.SealJSON(tid, credPurpose(connID, "extra"), g.Extra); err != nil {
			return credRow{}, apperr.Internal(err)
		}
	}
	return c, nil
}

func (s *service) openGrant(tid uuid.UUID, c Connection, cr credRow) (commerce.Grant, error) {
	v := s.d.Vault
	g := commerce.Grant{AccountID: c.ExternalAccountID, AccountName: c.ExternalAccountName, ShopDomain: c.ShopDomain, Scopes: cr.Scopes, ExpiresAt: cr.ExpiresAt}
	var err error
	if g.AccessToken, err = v.OpenString(tid, credPurpose(c.ID, "access"), cr.SealedAccess); err != nil {
		return g, apperr.Internal(errors.New("connect: cannot open the connection's credentials"))
	}
	if cr.SealedRefresh != "" {
		if g.RefreshToken, err = v.OpenString(tid, credPurpose(c.ID, "refresh"), cr.SealedRefresh); err != nil {
			return g, apperr.Internal(errors.New("connect: cannot open the connection's refresh token"))
		}
	}
	if cr.SealedExtra != "" {
		if err := v.OpenJSON(tid, credPurpose(c.ID, "extra"), cr.SealedExtra, &g.Extra); err != nil {
			return g, apperr.Internal(errors.New("connect: cannot open the connection's credentials"))
		}
	}
	return g, nil
}

func (s *service) commerceConfig(ctx context.Context, c Connection, g commerce.Grant) commerce.Config {
	cfg := commerce.Config{Grant: g, ShopDomain: c.ShopDomain}
	if p, ok := commerce.ProfileOf(c.Platform); ok {
		cfg.PIIRetentionDays = p.PIIRetentionDays // enforced by the retention sweep (retention.go)
	}
	if len(c.Settings.Platform) > 0 { // the connection's platform settings, on every call
		cfg.Settings = map[string]string{}
		for k, v := range c.Settings.Platform {
			cfg.Settings[k] = v
		}
		if p, ok := commerce.ProfileOf(c.Platform); ok {
			cfg.Region = c.Settings.region(p)
		}
	}
	if !s.d.Integr.Simulated() {
		if app, ok, err := s.appCreds(ctx, c.Platform); err == nil && ok {
			cfg.App = app
		}
	}
	return cfg
}

// provider resolves a connection's provider, refreshing an expiring token first.
func (s *service) provider(ctx context.Context, tid uuid.UUID, c Connection) (commerce.Provider, error) {
	var cr credRow
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		cr, err = getCred(ctx, tx, c.ID)
		return err
	}); err != nil {
		return nil, err
	}
	g, err := s.openGrant(tid, c, cr)
	if err != nil {
		return nil, err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return nil, err
	}
	if commerce.NeedsRefresh(g, s.now(), time.Duration(cfg.TokenRefreshSkewMinutes)*time.Minute) && g.RefreshToken != "" {
		if g, err = s.refresh(ctx, tid, c, g); err != nil {
			return nil, err
		}
	}
	p, err := s.d.Integr.Commerce(c.Platform, s.commerceConfig(ctx, c, g))
	if err == nil && s.d.Integr.Simulated() {
		s.restoreSim(ctx, tid, c, p)
	}
	return p, err
}

// restoreSim gives the simulator back the listings owletly published on a simulated connection that it no longer
// knows (published before the simulator kept its accounts on disk, or its state directory was wiped): without them
// an inventory push recreated each variant as a price-0 stub and buyers' simulated orders came in at 0 (2026-12-05
// review). Once per connection per process; the links (variant ids, titles, prices, the last pushed quantity) are
// connect's own record of what it published. A linked owletly product names the listing (its template's name) and the
// variant (its label), as Publish does — the links' titles carry a variant suffix, and a listing of several variants
// came back named after its first one (BUG-0802). A link that no longer says what was published — a catalog pull
// re-read it from a stub (title "Rehydrated listing", price 0: the demo Shopify account, BUG-0802) — also takes the
// product's price (the price Publish would send), and the link is repaired with it.
func (s *service) restoreSim(ctx context.Context, tid uuid.UUID, c Connection, p commerce.Provider) {
	if _, done := s.simRestored.LoadOrStore(c.ID, true); done {
		return
	}
	ctl, ok := commerce.AsSimControl(p)
	if !ok {
		return
	}
	type simLink struct {
		id                                 uuid.UUID
		lid, vid, inv, sku, bc, title, cur string
		listing, variant                   string // from the linked product ("" / "Default" without one)
		price, q                           int64
		product                            *uuid.UUID
		repaired                           bool
	}
	var rows []simLink
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rs, err := tx.Query(ctx, `SELECT id, external_listing_id, external_variant_id, inventory_item_id, external_sku, external_barcode,
			external_title, coalesce(external_price_minor, 0), coalesce(currency, ''), coalesce(last_pushed_qty, 0)::bigint, product_id
			FROM connect.listing_links WHERE connection_id=$1 AND status='linked' AND external_variant_id <> ''
			ORDER BY created_at, id LIMIT 5000`, c.ID)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			r := simLink{variant: "Default"}
			if err := rs.Scan(&r.id, &r.lid, &r.vid, &r.inv, &r.sku, &r.bc, &r.title, &r.price, &r.cur, &r.q, &r.product); err != nil {
				return err
			}
			rows = append(rows, r)
		}
		return rs.Err()
	}); err != nil {
		s.simRestored.Delete(c.ID) // try again next time
		return
	}
	if len(rows) == 0 {
		return
	}
	cat, _ := ports.Get[contracts.Catalog](s.d.Ports)
	for i := range rows {
		r := &rows[i]
		if r.product == nil || cat == nil {
			continue
		}
		title, variant, sku, price, err := s.publishedAs(ctx, tid, cat, *r.product)
		if err != nil {
			continue
		}
		r.listing, r.variant = title, variant
		if (r.price > 0 && r.title != "" && r.title != commerce.SimStubTitle) || price.Minor <= 0 {
			continue // the link's own price is what was published
		}
		r.title, r.price, r.cur, r.repaired = title, price.Minor, orDefault(price.Currency, r.cur), true
		if r.sku == "" {
			r.sku = sku
		}
	}
	byListing := map[string]*commerce.Listing{}
	var order []string
	qty := map[string]int64{}
	for _, r := range rows {
		l, ok := byListing[r.lid]
		if !ok {
			l = &commerce.Listing{ExternalID: r.lid, Title: orDefault(r.listing, r.title), Status: commerce.ListingActive}
			byListing[r.lid] = l
			order = append(order, r.lid)
		} else if l.Title == "" || l.Title == commerce.SimStubTitle {
			l.Title = orDefault(r.listing, r.title)
		}
		l.Variants = append(l.Variants, commerce.Variant{ExternalID: r.vid, InventoryItemID: r.inv, SKU: r.sku, Barcode: r.bc, Title: r.variant,
			Price: money.New(r.price, r.cur)})
		qty[r.vid] = r.q
	}
	in := make([]commerce.Listing, 0, len(order))
	for _, lid := range order {
		in = append(in, *byListing[lid])
	}
	n, err := ctl.RestoreListings(ctx, in, qty)
	if err != nil {
		s.simRestored.Delete(c.ID)
		return
	}
	if n > 0 {
		s.d.Log.Info("connect: simulator listings restored from links", "connection", c.ID, "variants", n)
	}
	now := s.now()
	_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		for _, r := range rows {
			if !r.repaired {
				continue
			}
			title := cleanText(r.title+" "+variantTitle(commerce.Variant{Title: r.variant}), 300)
			if _, err := tx.Exec(ctx, `UPDATE connect.listing_links SET external_title=$2, external_price_minor=$3, currency=nullif($4,''),
				updated_at=$5 WHERE id=$1 AND (coalesce(external_price_minor, 0) <= 0 OR external_title IN ('', $6))`,
				r.id, title, r.price, strings.ToUpper(r.cur), now, commerce.SimStubTitle); err != nil {
				return err
			}
		}
		return nil
	})
}

// publishedAs is how Publish puts an owletly product (a variant or a standalone product) on a channel: the listing
// title (its template's name for a variant), the variant title, the SKU and the price (QuotePrice now, else the
// base price).
func (s *service) publishedAs(ctx context.Context, tid uuid.UUID, cat contracts.Catalog, pid uuid.UUID) (title, variant, sku string, price money.Amount, err error) {
	v, err := cat.GetProduct(ctx, tid, pid)
	if err != nil {
		return "", "", "", price, err
	}
	title = v.Name
	if v.ParentID != nil {
		if tmpl, err := cat.GetProduct(ctx, tid, *v.ParentID); err == nil && tmpl.Name != "" {
			title = tmpl.Name
		}
	}
	price = v.BasePrice
	if q, err := cat.QuotePrice(ctx, tid, v.ID, s.now()); err == nil {
		price = q.Price
	}
	return title, variantLabel(v), v.SKU, price, nil
}

// refresh renews a connection's token and stores it sealed. Refreshes of one connection are serialised across
// goroutines and processes (a transaction-scoped advisory lock held while the platform is called) and the stored
// credential is read again under the lock: a caller that read the grant before another refresh replaced it gets the
// newer grant instead of spending a refresh token that no longer works (2026-12-05 review: Whop and Shopify's
// expiring offline tokens rotate the refresh token on every use; two jobs refreshing at once marked a healthy
// connection reconnect_required). Only a refusal of the token that is still the stored one marks the connection.
func (s *service) refresh(ctx context.Context, tid uuid.UUID, c Connection, g commerce.Grant) (commerce.Grant, error) {
	auth, err := s.d.Integr.CommerceAuthorizer(c.Platform, s.commerceConfig(ctx, c, commerce.Grant{}))
	if err != nil {
		return g, err
	}
	var out commerce.Grant
	var refused error
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "connect:refresh:"+c.ID.String()); err != nil {
			return err
		}
		cr, err := getCred(ctx, tx, c.ID)
		if err != nil {
			return err
		}
		cur, err := s.openGrant(tid, c, cr)
		if err != nil {
			return err
		}
		if cur.AccessToken != g.AccessToken || cur.RefreshToken != g.RefreshToken {
			out = cur // another refresh (or a reconnect) got there first: its grant is the current one
			return nil
		}
		ng, err := auth.Refresh(ctx, cur)
		if err != nil {
			refused = err
			if apperr.HasCode(err, commerce.ErrUnauthorized.Code) { // the stored token itself was refused
				return s.markError(ctx, tx, tid, c, "reconnect_required", "the channel refused to renew access; reconnect it")
			}
			return nil
		}
		if ng.AccountID == "" {
			ng.AccountID = c.ExternalAccountID
		}
		ncr, err := s.sealGrant(tid, c.ID, ng)
		if err != nil {
			return err
		}
		now := s.now()
		ncr.RefreshedAt = &now
		if err := upsertCred(ctx, tx, tid, ncr, now); err != nil {
			return err
		}
		out = ng
		return nil
	})
	if err != nil {
		return g, err
	}
	if refused != nil {
		return g, refused
	}
	return out, nil
}

// markError moves a connection to error (reconnect / too many failures) and alerts.
func (s *service) markError(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c Connection, code, msg string) error {
	if c.Status == StatusError || c.Status == StatusDisconnected {
		return nil
	}
	if err := setConnError(ctx, tx, c.ID, code, msg, s.now()); err != nil {
		return err
	}
	return s.publish(ctx, tx, tid, contracts.EventConnectErrored, c.ID.String(), contracts.ConnectionEvent{ConnectionID: c.ID,
		Platform: c.Platform, Mode: c.Mode, Status: StatusError, DisplayName: c.DisplayName, Reason: code, OccurredAt: s.now()})
}

// --- reads ----------------------------------------------------------------------------------------------------------

func (s *service) getConnection(ctx context.Context, tid, id uuid.UUID) (Connection, error) {
	var c Connection
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		c, err = getConn(ctx, tx, id, false)
		return err
	})
	return c, err
}

func decorate(c *Connection) {
	if p, ok := commerce.ProfileOf(c.Platform); ok {
		c.PlatformName = p.Name
	}
}

// Detail returns a connection with its credential view (hint only) and health.
func (s *service) Detail(ctx context.Context, tid, id uuid.UUID) (Connection, error) {
	var c Connection
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if c, err = getConn(ctx, tx, id, false); err != nil {
			return err
		}
		if cr, err := getCred(ctx, tx, id); err == nil {
			c.Credentials = &CredentialView{TokenHint: cr.TokenHint, KeyID: cr.KeyID, Scopes: cr.Scopes, ExpiresAt: cr.ExpiresAt,
				RefreshedAt: cr.RefreshedAt, Refreshable: cr.SealedRefresh != ""}
		}
		h, err := s.healthTx(ctx, tx, c)
		c.Health = &h
		return err
	})
	decorate(&c)
	s.reviewDeadline(&c)
	return c, err
}

// reviewDeadline marks a privacy review past its deadline (owletly's clock).
func (s *service) reviewDeadline(c *Connection) {
	if c.PrivacyReview != nil {
		c.PrivacyReview.Overdue = c.PrivacyReview.DueAt != nil && s.now().After(*c.PrivacyReview.DueAt)
	}
}

func (s *service) List(ctx context.Context, tid uuid.UUID, all bool) ([]Connection, error) {
	var out []Connection
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if out, err = listConns(ctx, tx, all); err != nil {
			return err
		}
		for i := range out {
			h, err := s.healthTx(ctx, tx, out[i])
			if err != nil {
				return err
			}
			out[i].Health = &h
			decorate(&out[i])
			s.reviewDeadline(&out[i])
		}
		return nil
	})
	if out == nil {
		out = []Connection{}
	}
	return out, err
}

func (s *service) healthTx(ctx context.Context, tx pgx.Tx, c Connection) (Health, error) {
	now := s.now()
	h := Health{Status: "ok", LastSuccessAt: c.LastSuccessAt, ConsecutiveFailures: c.ConsecutiveFailures, APIVersion: c.APIVersion,
		RateLimitedUntil: c.RateLimitedUntil, RateLimited: c.RateLimitedUntil != nil && c.RateLimitedUntil.After(now)}
	if c.LastSuccessAt != nil {
		lag := int64(now.Sub(*c.LastSuccessAt).Seconds())
		h.LagSeconds = &lag
	}
	total, failed, err := runStats(ctx, tx, c.ID, now.Add(-24*time.Hour))
	if err != nil {
		return h, err
	}
	h.Runs24h, h.Failed24h = total, failed
	if total > 0 {
		h.ErrorRate = float64(failed) / float64(total)
	}
	if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM connect.listing_links WHERE connection_id=$1 AND push_dirty),
		(SELECT count(*) FROM connect.webhook_inbox WHERE connection_id=$1 AND status='dead'),
		(SELECT count(*) FROM connect.oversell_alerts WHERE connection_id=$1 AND status='open'),
		(SELECT count(*) FROM connect.order_links WHERE connection_id=$1 AND state='failed'),
		(SELECT count(*) FROM connect.order_links WHERE connection_id=$1 AND fulfillment_due_at IS NOT NULL AND fulfillment_pushed_at IS NULL),
		(SELECT count(*) FROM connect.order_links WHERE connection_id=$1 AND fulfillment_due_at IS NOT NULL AND fulfillment_pushed_at IS NULL
		   AND fulfillment_error <> ''),
		(SELECT count(*) FROM connect.order_links WHERE connection_id=$1 AND rts_requested_at IS NOT NULL AND rts_at IS NULL)`, c.ID).
		Scan(&h.DirtyLinks, &h.DeadWebhooks, &h.OpenAlerts, &h.FailedImports, &h.FulfillmentsDue, &h.FulfillmentErrors, &h.RTSPending); err != nil {
		return h, err
	}
	switch {
	case c.Status == StatusPaused || c.OpsKilled:
		h.Status = "paused"
	case c.Status == StatusError || c.Status == StatusDisconnected:
		h.Status = "down"
	case c.ConsecutiveFailures > 0 || h.RateLimited || h.DeadWebhooks > 0 || h.ErrorRate > 0.2:
		h.Status = "degraded"
	}
	return h, nil
}

// Platforms is the "Apps & channels" catalog for a workspace.
func (s *service) Platforms(ctx context.Context, tid uuid.UUID) ([]PlatformView, error) {
	counts := map[string]int{}
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT platform, count(*) FROM connect.connections WHERE status <> 'disconnected' GROUP BY platform`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p string
			var n int
			if err := rows.Scan(&p, &n); err != nil {
				return err
			}
			counts[p] = n
		}
		return rows.Err()
	}); err != nil {
		return nil, err
	}
	sim := s.d.Integr.Simulated()
	out := []PlatformView{}
	for _, p := range commerce.Profiles() {
		v := PlatformView{Profile: p, Enabled: s.platformEnabled(ctx, tid, p.Platform), Mode: s.mode(), Connections: counts[p.Platform]}
		_, appOK, _ := s.appCreds(ctx, p.Platform)
		v.LiveAvailable = s.d.Integr.CommerceLive(p.Platform) && appOK
		switch {
		case !v.Enabled:
			v.Reason = "disabled_by_operations"
		case sim:
			v.Available = true
		case !v.LiveAvailable:
			v.Reason = "live_gate_pending"
		default:
			v.Available = true
		}
		out = append(out, v)
	}
	return out, nil
}

// --- connect flow ------------------------------------------------------------------------------------------------

var shopifyDomainRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,60}\.myshopify\.com$`)

// shopifyShopHelp is the shop_domain field message (BUG-0698): the forms the owner may type, in a sentence.
const shopifyShopHelp = "Enter your Shopify store name (my-store), its address (my-store.myshopify.com) or your Shopify admin link " +
	"(admin.shopify.com/store/my-store). A custom domain such as shop.example.com does not work here: use the store's " +
	"myshopify.com address (Shopify admin → Settings → Domains)."

// shopifyShop turns what an owner typed into the shop's myshopify.com domain (BUG-0698, 2026-12-05): the store name
// ("my-store"), its address with or without a scheme or a path ("https://my-store.myshopify.com/admin"), or the admin
// link ("admin.shopify.com/store/my-store/products"). Only <name>.myshopify.com ever comes out (validated by
// shopifyDomainRe), so no form can point owletly at another host. ok is false for anything else.
func shopifyShop(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	host, path, _ := strings.Cut(s, "/")
	host, _, _ = strings.Cut(host, "?")
	switch host {
	case "admin.shopify.com", "www.admin.shopify.com":
		// admin.shopify.com/store/<name>[/...]
		parts := strings.Split(strings.Trim(path, "/"), "/")
		if len(parts) < 2 || parts[0] != "store" {
			return "", false
		}
		host = parts[1]
	}
	host, _, _ = strings.Cut(host, "?")
	host = strings.TrimSuffix(host, ".")
	if !strings.Contains(host, ".") {
		host += ".myshopify.com"
	}
	if !shopifyDomainRe.MatchString(host) {
		return "", false
	}
	return host, true
}

// CallbackPath is the OAuth redirect path (register <callback_base_url><CallbackPath> with every platform).
const CallbackPath = "/public/v1/connect/oauth/callback"

// normShop normalises the shop the owner names, per platform: a Shopify shop domain is case-insensitive (lower-cased
// and validated), a WooCommerce shop is an https URL (SSRF guard); every other platform's value is an account id the
// platform compares exactly (Whop business ids are case-sensitive): trimmed only.
func (s *service) normShop(ctx context.Context, platform, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	switch platform {
	case commerce.PlatformShopify:
		if raw == "" {
			if s.d.Integr.Simulated() {
				return "", nil
			}
			return "", apperr.Invalid("shop required", apperr.Field("shop_domain", "required", shopifyShopHelp))
		}
		shop, ok := shopifyShop(raw)
		if !ok {
			return "", apperr.Invalid("invalid shop", apperr.Field("shop_domain", "invalid", shopifyShopHelp))
		}
		return shop, nil
	case commerce.PlatformWooCommerce:
		if raw == "" && s.d.Integr.Simulated() {
			return "", nil
		}
		// BUG-0699 (2026-12-05): http and private / internal shop addresses are a development exception only
		// (simulator AND OWLETLY_ENV dev / test, like the other D-831 exceptions); a simulator-mode staging deployment
		// (OWLETLY_ENV=prod) keeps the https and public-address rules for the start request too.
		u, err := commerce.ValidateMerchantURL(ctx, raw, commerce.URLPolicy{AllowInsecure: s.devExceptions()})
		if err != nil {
			return "", err
		}
		return u.String(), nil
	}
	if len(raw) > 200 || strings.ContainsAny(raw, " \t\r\n") {
		return "", apperr.Invalid("invalid shop", apperr.Field("shop_domain", "invalid", "an account id of at most 200 characters, without spaces"))
	}
	return raw, nil
}

func (s *service) returnURL(cfg Settings, path string) (string, error) {
	base := strings.TrimRight(cfg.ConsoleURL, "/")
	path = strings.TrimSpace(path)
	if path == "" {
		return base, nil
	}
	// a path on the console only: never another origin (open redirect)
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\\\r\n") || len(path) > 200 {
		return "", apperr.Invalid("invalid return path", apperr.Field("return_path", "invalid", "a console path such as /apps"))
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", apperr.Internal(err)
	}
	return u.Scheme + "://" + u.Host + path, nil
}

// Start begins a connection: it stores the (hashed) state and the sealed PKCE verifier and returns the consent URL.
func (s *service) Start(ctx context.Context, tid uuid.UUID, in StartInput, actor string) (StartResult, error) {
	return s.start(ctx, tid, in, actor, nil)
}

// start runs Start; re (reconnect.go) renews that connection's credentials instead of creating a connection: its
// shop, account and platform settings are reused and the state remembers the connection.
func (s *service) start(ctx context.Context, tid uuid.UUID, in StartInput, actor string, re *Connection) (StartResult, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return StartResult{}, err
	}
	in.Platform = strings.ToLower(strings.TrimSpace(in.Platform))
	prof, err := profileOf(in.Platform)
	if err != nil {
		return StartResult{}, err
	}
	if !s.platformEnabled(ctx, tid, prof.Platform) {
		return StartResult{}, apperr.Unavailable("platform_disabled", prof.Name+" is switched off by operations").WithMeta("platform", prof.Platform)
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return StartResult{}, err
	}
	var shop string
	switch {
	case re != nil && strings.TrimSpace(in.ShopDomain) != "" && re.moveAllowed(s.now()):
		// an account move an operator allowed (P2n, NEW-35): the owner names the other shop
		if shop, err = s.normShop(ctx, prof.Platform, in.ShopDomain); err != nil {
			return StartResult{}, err
		}
	case re != nil:
		shop = re.ShopDomain // already normalised when the connection was made
	default:
		if shop, err = s.normShop(ctx, prof.Platform, in.ShopDomain); err != nil {
			return StartResult{}, err
		}
	}
	ret, err := s.returnURL(cfg, in.ReturnPath)
	if err != nil {
		return StartResult{}, err
	}
	var initial json.RawMessage
	if in.Settings != nil {
		if _, err := in.Settings.apply(defaultConnSettings(prof, cfg.DefaultBuffer), prof); err != nil {
			return StartResult{}, err
		}
		initial, _ = json.Marshal(in.Settings)
	}
	app := commerce.AppCredentials{}
	if !s.d.Integr.Simulated() {
		var ok bool
		if app, ok, err = s.appCreds(ctx, prof.Platform); err != nil {
			return StartResult{}, err
		} else if !ok {
			return StartResult{}, apperr.Unprocessable("live_gate_pending", prof.Name+" is not available yet: "+prof.LiveGate).WithMeta("platform", prof.Platform)
		}
	}
	acfg := commerce.Config{App: app, ShopDomain: shop, Region: in.Region}
	if in.Settings != nil && in.Settings.Platform != nil { // validated above (apply)
		acfg.Settings = *in.Settings.Platform
		if r := (ConnSettings{Platform: acfg.Settings}).region(prof); r != "" {
			acfg.Region = r
		}
	}
	if re != nil && len(re.Settings.Platform) > 0 { // a reconnect keeps the connection's platform settings
		acfg.Settings = map[string]string{}
		for k, v := range re.Settings.Platform {
			acfg.Settings[k] = v
		}
		acfg.Region = re.Settings.region(prof)
	}
	auth, err := s.d.Integr.CommerceAuthorizer(prof.Platform, acfg)
	if err != nil {
		return StartResult{}, err
	}
	state, err := commerce.NewState()
	if err != nil {
		return StartResult{}, apperr.Internal(err)
	}
	var verifier, challenge string
	if prof.Auth == commerce.AuthOAuth2PKCE {
		if verifier, challenge, err = commerce.NewPKCE(); err != nil {
			return StartResult{}, apperr.Internal(err)
		}
	}
	redirect := strings.TrimRight(cfg.CallbackBaseURL, "/") + CallbackPath
	currency := ""
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if p, err := ws.Profile(ctx, tid); err == nil {
			currency = p.Currency
		}
	}
	areq := commerce.AuthRequest{State: state, RedirectURI: redirect, Scopes: prof.Scopes, CodeChallenge: challenge,
		ShopDomain: shop, Region: acfg.Region, UserRef: state, Currency: currency}
	if re != nil {
		areq.Account = re.ExternalAccountID
	}
	authURL, err := auth.AuthorizeURL(areq)
	if err != nil {
		return StartResult{}, apperr.Unprocessable("authorize_failed", err.Error())
	}
	now := s.now()
	bind, bindHash, err := newBindCookie(state, redirect, stateTTL) // consent binding (consent.go)
	if err != nil {
		return StartResult{}, apperr.Internal(err)
	}
	row := stateRow{ID: ids.New(), Platform: prof.Platform, RedirectURI: redirect, ReturnURL: ret, ShopDomain: shop,
		DisplayName: cleanText(in.DisplayName, 120), Settings: initial, CreatedBy: actor, ExpiresAt: now.Add(stateTTL), BindHash: bindHash}
	action := "connect.connection.started"
	if re != nil {
		row.ReconnectID, row.DisplayName, row.Settings = &re.ID, "", nil
		action = "connect.connection.reconnect_started"
	}
	if verifier != "" {
		if row.SealedVerifier, err = s.d.Vault.SealString(tid, "connect:pkce:"+row.ID.String(), verifier); err != nil {
			return StartResult{}, apperr.Internal(err)
		}
	}
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if err := expirePending(ctx, tx, now.Add(-confirmWindow)); err != nil { // forget unanswered grants
			return err
		}
		if err := insertState(ctx, tx, tid, hashState(state), row, now); err != nil {
			return err
		}
		after := map[string]any{"platform": prof.Platform, "shop_domain": shop, "mode": s.mode()}
		if re != nil {
			after["connection_id"] = re.ID
		}
		return s.audit(ctx, tx, action, "connect.oauth_state", row.ID.String(), nil, after)
	}); err != nil {
		return StartResult{}, err
	}
	out := StartResult{AuthorizeURL: authURL, ExpiresAt: row.ExpiresAt, Mode: s.mode(), Platform: prof.Platform, bind: bind}
	if re != nil {
		out.ConnectionID, out.Reconnect = &re.ID, true
	}
	return out, nil
}

func cleanText(s string, n int) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if len(s) <= n {
		return s
	}
	for n > 0 && !isRuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// withQuery appends query parameters to a URL.
func withQuery(raw string, kv ...string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	for i := 0; i+1 < len(kv); i += 2 {
		q.Set(kv[i], kv[i+1])
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// Callback completes a consent round trip (public route): it returns where to send the browser. Errors after the
// state was resolved are turned into a redirect with ?connect=error&code=… (never a page that leaks detail).
// kind is "redirect" (the browser, bind = the value of its binding cookie, "" when absent) or "key_post"
// (WooCommerce posting keys server-to-server). Consent binding: see consent.go.
func (s *service) Callback(ctx context.Context, q url.Values, body []byte, kind, bind string) (string, error) {
	state := q.Get("state")
	if state == "" && len(body) > 0 { // key-grant platforms POST {user_id: <state>, ...}
		var b struct {
			UserID any `json:"user_id"`
		}
		if json.Unmarshal(body, &b) == nil && b.UserID != nil {
			state = fmt.Sprint(b.UserID)
		}
	}
	if state == "" || len(state) > 200 {
		return "", apperr.BadRequest("invalid_state", "missing state")
	}
	hash := hashState(state)
	var tid uuid.UUID
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		tid, err = routeState(ctx, tx, hash)
		return err
	}); err != nil {
		return "", err
	}
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return "", err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return "", err
	}
	ctx = audit.WithActor(ctx, audit.Actor{Type: "user", Name: "connect callback"})
	var st stateRow
	now := s.now()
	// returning: the browser comes back after WooCommerce posted the keys (a grant is pending). The first return
	// settles it (a confirmation token is recorded either way); any later one is refused.
	returning, confirmTok := false, ""
	// claim the state (single use) before any network call
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if st, err = stateByHash(ctx, tx, hash); err != nil {
			return err
		}
		if st.UsedAt != nil {
			if kind == "redirect" && st.ConnectionID == nil && st.SealedPending != "" && st.ConfirmHash == "" {
				if st.PendingAt == nil || now.After(st.PendingAt.Add(confirmWindow)) {
					return apperr.BadRequest("state_expired", "the connect request expired; start again")
				}
				returning = true
				var digest string
				if confirmTok, digest, err = newConfirmToken(); err != nil {
					return err
				}
				return setConfirm(ctx, tx, st.ID, digest)
			}
			return apperr.Conflict("state_used", "this connect request was already used")
		}
		if now.After(st.ExpiresAt) {
			return apperr.BadRequest("state_expired", "the connect request expired; start again")
		}
		return useState(ctx, tx, st.ID, nil, now)
	}); err != nil {
		if apperr.HasCode(err, "state_used") && st.ConnectionID != nil { // a browser refresh after success
			outcome := "connected"
			if st.ReconnectID != nil {
				outcome = "reconnected"
			}
			return withQuery(orDefault(st.ReturnURL, cfg.ConsoleURL), "connect", outcome, "platform", st.Platform,
				"connection", st.ConnectionID.String()), nil
		}
		return "", err
	}
	back := orDefault(st.ReturnURL, cfg.ConsoleURL)
	// fail: the browser goes back to the console with the error code; WooCommerce's key POST gets the error itself
	// (WooCommerce then shows it to the shop owner and does not send the browser back)
	fail := func(code string) (string, error) {
		if kind == "key_post" {
			return "", apperr.Unprocessable(code, "the connection could not be completed ("+code+")")
		}
		kv := []string{"connect", "error", "platform", st.Platform, "code", code}
		if st.ReconnectID != nil {
			kv = append(kv, "connection", st.ReconnectID.String())
		}
		return withQuery(back, kv...), nil
	}
	prof, err := profileOf(st.Platform)
	if err != nil {
		return fail("unknown_platform")
	}
	shopCode := needsShopCode(prof, st, cfg) // P2k: a WooCommerce connection is confirmed with the code placed in the shop
	confirmURL := func(tok string) string {
		kv := []string{"connect", "confirm", "platform", st.Platform, "confirm", tok}
		if st.ReconnectID != nil {
			kv = append(kv, "connection", st.ReconnectID.String())
		}
		if shopCode {
			kv = append(kv, "verify", "1")
		}
		return withQuery(back, kv...)
	}
	var g commerce.Grant
	if returning {
		if !st.bound(bind) || st.verificationRequired() { // another browser, or the shop code is still owed: the starter confirms in the console
			shopCode = shopCode || st.verificationRequired()
			return confirmURL(confirmTok), nil
		}
		if g, err = s.openPending(tid, st); err != nil {
			return fail("state_invalid")
		}
	} else {
		if e := q.Get("error"); e != "" {
			return fail(cleanCode(e))
		}
		verifier := ""
		if st.SealedVerifier != "" {
			if verifier, err = s.d.Vault.OpenString(tid, "connect:pkce:"+st.ID.String(), st.SealedVerifier); err != nil {
				return fail("state_invalid")
			}
		}
		app := commerce.AppCredentials{}
		if !s.d.Integr.Simulated() {
			app, _, _ = s.appCreds(ctx, prof.Platform)
		}
		acfg := commerce.Config{App: app, ShopDomain: st.ShopDomain}
		if len(st.Settings) > 2 { // the platform settings chosen at Start (Amazon region, Daraz country, ...)
			var p SettingsPatch
			if json.Unmarshal(st.Settings, &p) == nil && p.Platform != nil {
				acfg.Settings = *p.Platform
				acfg.Region = (ConnSettings{Platform: acfg.Settings}).region(prof)
			}
		}
		auth, err := s.d.Integr.CommerceAuthorizer(prof.Platform, acfg)
		if err != nil {
			return fail("not_configured")
		}
		shop := q.Get("shop")
		if shop == "" {
			shop = st.ShopDomain
		}
		if g, err = auth.Exchange(ctx, commerce.Callback{Code: q.Get("code"), State: state, ShopDomain: shop, Verifier: verifier,
			RedirectURI: st.RedirectURI, Query: q, Body: body, ReceivedAt: now, CallbackKind: kind}); err != nil {
			s.d.Log.Warn("connect: code exchange failed", "platform", prof.Platform, "code", apperr.From(err).Code)
			return fail(cleanCode(apperr.From(err).Code))
		}
		if kind == "key_post" || !st.bound(bind) || shopCode {
			// not the starting browser (or no browser at all): the grant waits sealed for the browser's return
			// (key_post) or for the starter's confirmation in the console; a WooCommerce grant always waits for the
			// starter to type the code owletly places in the shop with the received keys (P2k)
			tok, err := s.parkForConfirmation(ctx, tid, st, g, kind != "key_post")
			if err != nil {
				return fail(cleanCode(apperr.From(err).Code))
			}
			if shopCode {
				if err := s.placeShopCode(ctx, tid, prof, st, g, cfg); err != nil {
					return fail(cleanCode(apperr.From(err).Code))
				}
			}
			if kind == "key_post" {
				return "", nil
			}
			return confirmURL(tok), nil
		}
	}
	c, outcome, err := s.completeGrant(ctx, tid, prof, st, g)
	if err != nil {
		s.d.Log.Warn("connect: connection not completed", "platform", prof.Platform, "code", apperr.From(err).Code)
		if returning {
			_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return dropPending(ctx, tx, st.ID) })
		}
		return fail(cleanCode(apperr.From(err).Code))
	}
	return withQuery(back, "connect", outcome, "platform", prof.Platform, "connection", c.ID.String()), nil
}

func cleanCode(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' {
			out = append(out, r)
		}
		if len(out) >= 40 {
			break
		}
	}
	if len(out) == 0 {
		return "error"
	}
	return string(out)
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

// createConnection stores a new connection from a grant (sealed credentials, clearing account, first syncs).
func (s *service) createConnection(ctx context.Context, tid uuid.UUID, prof commerce.Profile, st stateRow, g commerce.Grant, kind string) (Connection, error) {
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return Connection{}, err
	}
	now := s.now()
	c := Connection{ID: ids.New(), Platform: prof.Platform, Mode: s.mode(), Status: StatusActive, ExternalAccountID: g.AccountID,
		ExternalAccountName: cleanText(g.AccountName, 200), ShopDomain: orDefault(g.ShopDomain, st.ShopDomain), Capabilities: prof.Capabilities.Strings(),
		Settings: defaultConnSettings(prof, cfg.DefaultBuffer), APIVersion: prof.APIVersion, ConnectedBy: st.CreatedBy, ConnectedAt: now,
		CredentialKind: kind}
	if app, ok, _ := s.appCreds(ctx, prof.Platform); ok && app.APIVersion != "" {
		c.APIVersion = app.APIVersion
	}
	if len(st.Settings) > 2 {
		var p SettingsPatch
		if err := json.Unmarshal(st.Settings, &p); err == nil {
			if ns, err := p.apply(c.Settings, prof); err == nil {
				c.Settings = ns
			}
		}
	}
	// the account itself (name, currency) from the platform
	if p, err := s.d.Integr.Commerce(prof.Platform, s.commerceConfig(ctx, c, g)); err == nil {
		if acct, err := p.Account(ctx); err == nil {
			if c.ExternalAccountID == "" {
				c.ExternalAccountID = acct.ExternalID
			}
			c.ExternalAccountName = orDefault(c.ExternalAccountName, acct.Name)
			c.ShopDomain = orDefault(c.ShopDomain, acct.Domain)
			c.Currency = strings.ToUpper(acct.Currency)
		}
	}
	if c.ExternalAccountID == "" {
		return Connection{}, apperr.Unprocessable("account_unknown", "the platform did not identify the account")
	}
	c.DisplayName = orDefault(st.DisplayName, orDefault(c.ExternalAccountName, prof.Name))
	// the same account connected before and disconnected: its connection comes back (revive.go), never a second one
	if prev, err := s.disconnectedPredecessor(ctx, tid, c); err != nil {
		return Connection{}, err
	} else if prev != nil {
		return s.reviveConnection(ctx, tid, prof, st, g, kind, *prev, c)
	}
	cr, err := s.sealGrant(tid, c.ID, g)
	if err != nil {
		return Connection{}, err
	}
	metaHash := s.metaUserHashOf(ctx, prof.Platform, g) // meta_catalog: matched to that person's deletion requests
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		if err := insertConn(tctx, tx, tid, &c); err != nil {
			return err
		}
		if err := setMetaUserHash(tctx, tx, c.ID, metaHash); err != nil {
			return err
		}
		if err := upsertCred(tctx, tx, tid, cr, now); err != nil {
			return err
		}
		if err := useState(tctx, tx, st.ID, &c.ID, now); err != nil {
			return err
		}
		if code, err := s.ensureClearing(tctx, tid, c); err == nil && code != "" {
			c.ClearingAccountCode = code
			if _, err := tx.Exec(tctx, `UPDATE connect.connections SET clearing_account_code=$2 WHERE id=$1`, c.ID, code); err != nil {
				return err
			}
		} else if err != nil {
			s.d.Log.Info("connect: clearing account not created yet (books unavailable)", "connection", c.ID, "code", apperr.From(err).Code)
		}
		if err := s.publish(tctx, tx, tid, contracts.EventConnectConnected, c.ID.String(), contracts.ConnectionEvent{ConnectionID: c.ID,
			Platform: c.Platform, Mode: c.Mode, Status: c.Status, DisplayName: c.DisplayName, OccurredAt: now}); err != nil {
			return err
		}
		if err := s.audit(tctx, tx, "connect.connection.connected", "connect.connection", c.ID.String(), nil,
			map[string]any{"platform": c.Platform, "mode": c.Mode, "account": c.ExternalAccountID, "token_hint": cr.TokenHint}); err != nil {
			return err
		}
		return s.enqueueInitialSync(tctx, tx, tid, c)
	})
	if err != nil {
		return Connection{}, err
	}
	return c, nil
}

func (s *service) enqueueInitialSync(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c Connection) error {
	caps := commerce.Capabilities{}
	for _, x := range c.Capabilities {
		caps = append(caps, commerce.Capability(x))
	}
	if caps.Has(commerce.CapCatalogRead) && c.Settings.Sync.Catalog {
		if err := s.enqueue(ctx, tx, tid, JobPullCatalog, connJob{ConnectionID: c.ID, Trigger: TriggerConnect}, "connect:catalog:"+c.ID.String(), time.Time{}); err != nil {
			return err
		}
	}
	if caps.Has(commerce.CapOrdersRead) && c.Settings.Sync.Orders {
		if err := s.enqueue(ctx, tx, tid, JobPullOrders, connJob{ConnectionID: c.ID, Trigger: TriggerConnect}, "connect:orders:"+c.ID.String(), time.Time{}); err != nil {
			return err
		}
	}
	return nil
}

// ensureClearing creates the connection's clearing account (1158.<id>) under "Marketplace & platform clearing".
func (s *service) ensureClearing(ctx context.Context, tid uuid.UUID, c Connection) (string, error) {
	led, err := ports.Get[contracts.Ledger](s.d.Ports)
	if err != nil {
		return "", err
	}
	if _, err := led.EnsureAccount(ctx, tid, contracts.AccountSpec{Code: "1158", Name: "Marketplace & platform clearing",
		Type: contracts.AccountAsset, Subtype: "platform_clearing", Reconcilable: true}); err != nil {
		return "", err
	}
	prof, _ := commerce.ProfileOf(c.Platform)
	name := cleanText(prof.Name+" clearing — "+orDefault(c.DisplayName, c.ExternalAccountName), 200)
	a, err := led.EnsureAccount(ctx, tid, contracts.AccountSpec{Code: clearingCode(c.ID), Name: name, Type: contracts.AccountAsset,
		Subtype: "platform_clearing", ParentCode: "1158", Reconcilable: true})
	if err != nil {
		return "", err
	}
	return a.Code, nil
}

// --- connection management -----------------------------------------------------------------------------------------

func (s *service) mutateConn(ctx context.Context, tid, id uuid.UUID, fn func(ctx context.Context, tx pgx.Tx, c *Connection) error) (Connection, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return Connection{}, err
	}
	return s.mutateConnAlways(ctx, tid, id, fn)
}

// mutateConnAlways is mutateConn without the kill-switch refusal (erasures, P2i).
func (s *service) mutateConnAlways(ctx context.Context, tid, id uuid.UUID, fn func(ctx context.Context, tx pgx.Tx, c *Connection) error) (Connection, error) {
	var c Connection
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if c, err = getConn(ctx, tx, id, true); err != nil {
			return err
		}
		if c.Status == StatusDisconnected {
			return apperr.Conflict("connection_disconnected", "the connection was disconnected")
		}
		return fn(ctx, tx, &c)
	})
	decorate(&c)
	return c, err
}

// UpdateSettings patches a connection's settings.
func (s *service) UpdateSettings(ctx context.Context, tid, id uuid.UUID, p SettingsPatch) (Connection, error) {
	return s.mutateConn(ctx, tid, id, func(ctx context.Context, tx pgx.Tx, c *Connection) error {
		if p.Version != nil && *p.Version != c.Version {
			return apperr.Conflict("version_conflict", "the connection was changed by someone else; reload and retry")
		}
		prof, err := profileOf(c.Platform)
		if err != nil {
			return err
		}
		before := c.Settings
		ns, err := p.apply(c.Settings, prof)
		if err != nil {
			return err
		}
		c.Settings = ns
		if p.DisplayName != nil {
			n := cleanText(*p.DisplayName, 120)
			if n == "" {
				return apperr.Invalid("invalid name", apperr.Field("display_name", "required", "a name is required"))
			}
			c.DisplayName = n
		}
		if err := updateConn(ctx, tx, c, s.now()); err != nil {
			return err
		}
		// buffer / warehouse changes move every pushed quantity
		if before.DefaultBuffer != ns.DefaultBuffer || fmt.Sprint(before.WarehouseID) != fmt.Sprint(ns.WarehouseID) || len(before.LocationMap) != len(ns.LocationMap) ||
			before.DefaultLocationID != ns.DefaultLocationID || c.withholdsSafetyBuffer() != (Connection{Platform: c.Platform, Settings: before}).withholdsSafetyBuffer() {
			if _, err := markDirtyConnection(ctx, tx, c.ID, s.now()); err != nil {
				return err
			}
			if err := s.schedulePush(ctx, tx, tid, c.ID, 0); err != nil {
				return err
			}
		}
		return s.audit(ctx, tx, "connect.connection.settings_updated", "connect.connection", c.ID.String(), before, ns)
	})
}

// SetPaused pauses (owner) or resumes a connection; cursors are kept, so a resume catches up.
func (s *service) SetPaused(ctx context.Context, tid, id uuid.UUID, paused bool, reason string) (Connection, error) {
	return s.mutateConn(ctx, tid, id, func(ctx context.Context, tx pgx.Tx, c *Connection) error {
		now := s.now()
		typ := contracts.EventConnectPaused
		switch {
		case paused && c.Status == StatusPaused, !paused && c.Status == StatusActive:
			return nil
		case paused:
			c.Status, c.PauseReason = StatusPaused, cleanText(orDefault(reason, "paused by the owner"), 200)
		default:
			if c.Status == StatusError {
				// resuming an errored connection retries it (a reconnect is needed when the credentials were refused)
				if _, err := getCred(ctx, tx, c.ID); err != nil {
					return apperr.Conflict("reconnect_required", "reconnect the channel to resume it")
				}
				if _, err := tx.Exec(ctx, `UPDATE connect.connections SET consecutive_failures=0 WHERE id=$1`, c.ID); err != nil {
					return err
				}
			}
			c.Status, c.PauseReason, typ = StatusActive, "", contracts.EventConnectResumed
		}
		if err := updateConn(ctx, tx, c, now); err != nil {
			return err
		}
		if !paused {
			if _, err := markDirtyConnection(ctx, tx, c.ID, now); err != nil {
				return err
			}
			if err := s.schedulePush(ctx, tx, tid, c.ID, 0); err != nil {
				return err
			}
			if err := s.enqueue(ctx, tx, tid, JobPullOrders, connJob{ConnectionID: c.ID, Trigger: TriggerManual}, "connect:orders:"+c.ID.String(), time.Time{}); err != nil {
				return err
			}
			// shipments and supplier orders that waited while it was paused go out now (rearmDue queues the catch-up)
			if err := s.rearmDue(ctx, tx, tid, c.ID, now); err != nil {
				return err
			}
		}
		if err := s.publish(ctx, tx, tid, typ, c.ID.String(), contracts.ConnectionEvent{ConnectionID: c.ID, Platform: c.Platform,
			Mode: c.Mode, Status: c.Status, DisplayName: c.DisplayName, Reason: c.PauseReason, OccurredAt: now}); err != nil {
			return err
		}
		return s.audit(ctx, tx, "connect.connection."+map[bool]string{true: "paused", false: "resumed"}[paused], "connect.connection", c.ID.String(), nil, map[string]any{"reason": c.PauseReason})
	})
}

// rearmDue makes the work a connection owes its channel eligible at once and queues its catch-up in tx (it runs
// after the commit): before 2026-12-05 (minor fixes, an E2E finding) the owed shipments and supplier orders waited for
// the next tick, up to 30 s after the owner resumed. Nothing owed, nothing queued.
func (s *service) rearmDue(ctx context.Context, tx pgx.Tx, tid, connID uuid.UUID, now time.Time) error {
	nf, err := rearmFulfillments(ctx, tx, connID, now)
	if err != nil {
		return err
	}
	ns, err := rearmSourcing(ctx, tx, connID, now)
	if err != nil {
		return err
	}
	for _, k := range []struct {
		kind string
		n    int64
	}{{"fulfillment", nf}, {"sourcing", ns}} {
		if k.n == 0 {
			continue
		}
		if err := s.enqueueRequested(ctx, tx, tid, JobCatchUp, map[string]any{"connection_id": connID, "kind": k.kind},
			"connect:catchup:"+k.kind+":"+connID.String()); err != nil {
			return err
		}
	}
	return nil
}

// SetKilled is the per-connection ops kill switch (sync stops, cursors and status kept).
func (s *service) SetKilled(ctx context.Context, tid, id uuid.UUID, killed bool, reason string) (Connection, error) {
	return s.mutateConn(ctx, tid, id, func(ctx context.Context, tx pgx.Tx, c *Connection) error {
		if c.OpsKilled == killed {
			return nil
		}
		c.OpsKilled, c.OpsKilledReason = killed, ""
		typ := contracts.EventConnectResumed
		if killed {
			c.OpsKilledReason, typ = cleanText(orDefault(reason, "kill switch engaged by operations"), 200), contracts.EventConnectPaused
		}
		if err := updateConn(ctx, tx, c, s.now()); err != nil {
			return err
		}
		if !killed {
			if err := s.rearmDue(ctx, tx, tid, c.ID, s.now()); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, tid, typ, c.ID.String(), contracts.ConnectionEvent{ConnectionID: c.ID, Platform: c.Platform, Mode: c.Mode,
			Status: c.Status, DisplayName: c.DisplayName, Reason: "ops: " + orDefault(c.OpsKilledReason, "kill switch released"), OccurredAt: s.now()})
	})
}

// Disconnect revokes the token where the platform allows, deletes the sealed credentials and the webhook bodies
// (channel-only data); orders, payouts and books entries stay. Listing links stay for history but are inert.
func (s *service) Disconnect(ctx context.Context, tid, id uuid.UUID, reason string) (Connection, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return Connection{}, err
	}
	return s.disconnect(ctx, tid, id, reason)
}

// disconnect is Disconnect without the kill-switch refusal: an erasure (a Meta data deletion request, P2i) is not
// postponed by an incident.
func (s *service) disconnect(ctx context.Context, tid, id uuid.UUID, reason string) (Connection, error) {
	c, err := s.getConnection(ctx, tid, id)
	if err != nil {
		return Connection{}, err
	}
	if c.Status == StatusDisconnected {
		return c, nil
	}
	revoked := "not_supported"
	if p, err := s.provider(ctx, tid, c); err == nil {
		switch rerr := p.Revoke(ctx); {
		case rerr == nil:
			revoked = "revoked"
		case errors.Is(rerr, commerce.ErrUnsupported):
		default:
			revoked = "failed"
			s.d.Log.Warn("connect: token revoke failed; credentials deleted anyway", "connection", c.ID, "code", apperr.From(rerr).Code)
		}
	}
	return s.mutateConnAlways(ctx, tid, id, func(ctx context.Context, tx pgx.Tx, c *Connection) error {
		now := s.now()
		if err := deleteCred(ctx, tx, c.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.webhook_inbox SET body = NULL WHERE connection_id = $1 AND body IS NOT NULL`, c.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.listing_links SET push_dirty = false WHERE connection_id = $1`, c.ID); err != nil {
			return err
		}
		// the granting person's hash is only needed to match their deletion requests while the connection lives
		if _, err := tx.Exec(ctx, `UPDATE connect.connections SET meta_user_hash = '' WHERE id = $1 AND meta_user_hash <> ''`, c.ID); err != nil {
			return err
		}
		c.Status, c.DisconnectedAt, c.PauseReason = StatusDisconnected, &now, cleanText(orDefault(reason, "disconnected"), 200)
		if err := updateConn(ctx, tx, c, now); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tid, contracts.EventConnectDisconnected, c.ID.String(), contracts.ConnectionEvent{ConnectionID: c.ID,
			Platform: c.Platform, Mode: c.Mode, Status: c.Status, DisplayName: c.DisplayName, Reason: c.PauseReason, OccurredAt: now}); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "connect.connection.disconnected", "connect.connection", c.ID.String(), nil,
			map[string]any{"reason": c.PauseReason, "token": revoked}); err != nil {
			return err
		}
		// buyer data that came only from this channel is erased (crm contacts, their order snapshots); orders,
		// payouts and books entries stay (ADR-0025 §7)
		return s.openPrivacyRequest(ctx, tx, tid, *c, privacyDisconnect, nil, commerce.PrivacyRequest{}, now)
	})
}
