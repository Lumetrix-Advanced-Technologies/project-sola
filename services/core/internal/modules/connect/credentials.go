package connect

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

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
	cr, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (credRow, error) {
		return getCred(ctx, tx, c.ID)
	})
	if err != nil {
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
