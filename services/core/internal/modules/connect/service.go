package connect

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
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

// --- reads ----------------------------------------------------------------------------------------------------------

func (s *service) getConnection(ctx context.Context, tid, id uuid.UUID) (Connection, error) {
	return db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (Connection, error) {
		return getConn(ctx, tx, id, false)
	})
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
