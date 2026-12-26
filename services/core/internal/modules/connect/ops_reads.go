package connect

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

// Ops read views (run 4, 2026-12-05): contracts.ConnectOps, relayed by ops at /ops/v1/connect/* and
// /ops/v1/tenants/{tid}/connect/* (ops authorises platform administrators and audits each workspace read with the
// operator's access reason). Before, the ops console rebuilt app credentials, Meta state and API keys from audit
// entries and could not see disconnected connections, failed runs' errors or the webhook inbox (D-869).

type opsPort struct{ s *service }

var _ contracts.ConnectOps = opsPort{}

func rawJSON(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	return b, nil
}

// --- platforms ------------------------------------------------------------------------------------------------------

// OpsPlatformView is one platform as ops sees it.
type OpsPlatformView struct {
	commerce.Profile
	Mode string `json:"mode"`
	// LiveAdapter: a live adapter is registered in this build (commerce.Register); AppConfigured: owletly's app at the
	// platform is set (the server environment's OWLETLY_<PLATFORM>_*, D-1676, or the sealed development fallback);
	// APIVersionOverride: the app credentials' api_version.
	LiveAdapter        bool   `json:"live_adapter"`
	AppConfigured      bool   `json:"app_configured"`
	APIVersionOverride string `json:"api_version_override,omitempty"`
	Flag               struct {
		Key       string `json:"key"`
		Default   bool   `json:"default"`
		Global    *bool  `json:"global"`
		Effective bool   `json:"effective"`
	} `json:"flag"`
	// Connections across workspaces: live (not disconnected) and in error.
	Connections int `json:"connections"`
	Errors      int `json:"errors"`
}

func (p opsPort) OpsPlatforms(ctx context.Context) (json.RawMessage, error) {
	s := p.s
	counts, errs := map[string]int{}, map[string]int{}
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT platform, count(*), count(*) FILTER (WHERE status = 'error') FROM connect.connections
			WHERE status <> 'disconnected' GROUP BY platform`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var pl string
			var n, e int
			if err := rows.Scan(&pl, &n, &e); err != nil {
				return err
			}
			counts[pl], errs[pl] = n, e
		}
		return rows.Err()
	}); err != nil {
		return nil, err
	}
	states := map[string]struct {
		def, eff bool
		global   *bool
	}{}
	if list, err := s.d.Flags.List(ctx, nil); err == nil {
		for _, st := range list {
			states[st.Key] = struct {
				def, eff bool
				global   *bool
			}{st.Default, st.Effective, st.Global}
		}
	}
	out := []OpsPlatformView{}
	for _, pr := range commerce.Profiles() {
		v := OpsPlatformView{Profile: pr, Mode: s.mode(), LiveAdapter: s.d.Integr.CommerceLive(pr.Platform),
			Connections: counts[pr.Platform], Errors: errs[pr.Platform]}
		app, ok, _ := s.appCreds(ctx, pr.Platform)
		v.AppConfigured, v.APIVersionOverride = ok, app.APIVersion
		v.Flag.Key = flagKey(pr.Platform)
		if st, found := states[v.Flag.Key]; found {
			v.Flag.Default, v.Flag.Effective, v.Flag.Global = st.def, st.eff, st.global
		} else {
			v.Flag.Effective = s.platformEnabled(ctx, uuid.Nil, pr.Platform)
		}
		out = append(out, v)
	}
	return rawJSON(map[string]any{"data": out})
}

// --- app credentials ------------------------------------------------------------------------------------------------

// OpsSecretView is one value of Owletly's app as ops sees it: never the value. A secret (client / webhook secret,
// Meta verify token) comes from the server environment (Source platform_env, Env its variable name, D-1676); a public
// extra from the connect.app_credentials row (Source db).
type OpsSecretView struct {
	Set    bool   `json:"set"`
	Hint   string `json:"hint,omitempty"`   // ••••last4
	Source string `json:"source,omitempty"` // platform_env | db
	Env    string `json:"env,omitempty"`    // the OWLETLY_<PLATFORM>_* variable (platform_env only)
}

// OpsEnvAppView is the server environment's view of owletly's app at a platform (D-1676): which credentials section
// holds it, whether every required variable is set, and the variable names (never values).
type OpsEnvAppView struct {
	Provider   string   `json:"provider"`
	Configured bool     `json:"configured"`
	Variables  []string `json:"variables"` // every variable of the section, set or not
	Set        []string `json:"set"`       // the ones set on this owletly-core
}

// OpsAppCredentialView is owletly's app at one platform.
type OpsAppCredentialView struct {
	Platform      string                   `json:"platform"`
	Name          string                   `json:"name"`
	Configured    bool                     `json:"configured"` // the server environment holds the app
	ClientID      string                   `json:"client_id,omitempty"`
	APIVersion    string                   `json:"api_version,omitempty"` // the operator's override (connect.set_app_extras)
	ClientSecret  OpsSecretView            `json:"client_secret"`
	WebhookSecret OpsSecretView            `json:"webhook_secret"`
	Extras        map[string]OpsSecretView `json:"extras"` // public extras from the row and the environment's (application_id, verify_token), values masked
	// Source: platform_env (the server environment holds the app, D-1676) | none. Nothing is sealed any more.
	Source    string         `json:"source"`
	Env       *OpsEnvAppView `json:"env,omitempty"`        // the environment's section for this platform (nil: the platform has none)
	UpdatedAt *time.Time     `json:"updated_at,omitempty"` // of the extras row
	UpdatedBy string         `json:"updated_by,omitempty"`
	// MetaApp: the meta_catalog app is owletly's one Meta app (closer's one-click connect, webhooks, CAPI, data
	// deletion read it).
	MetaApp bool `json:"meta_app,omitempty"`
}

func (p opsPort) OpsAppCredentials(ctx context.Context) (json.RawMessage, error) {
	s := p.s
	out := []OpsAppCredentialView{}
	for _, pr := range commerce.Profiles() {
		var row appCredRow
		var ok bool
		if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			var err error
			row, ok, err = getAppCred(ctx, tx, pr.Platform)
			return err
		}); err != nil {
			return nil, err
		}
		v := OpsAppCredentialView{Platform: pr.Platform, Name: pr.Name, Source: "none", Extras: map[string]OpsSecretView{},
			MetaApp: pr.Platform == contracts.MetaAppPlatform}
		if ok {
			at := row.UpdatedAt
			v.APIVersion, v.UpdatedAt, v.UpdatedBy = row.APIVersion, &at, row.UpdatedBy
			for k, val := range row.Extra { // public extras (config id, pii_role): present, masked like the rest
				v.Extras[k] = OpsSecretView{Set: true, Hint: vault.Hint(val), Source: "db"}
			}
		}
		s.applyEnvView(&v)
		out = append(out, v)
	}
	return rawJSON(map[string]any{"data": out})
}

// applyEnvView puts the server environment's app (D-1676) on the view of one platform, as appCreds does on the
// credentials: when the platform's OWLETLY_<PLATFORM>_* section is configured the app is "platform_env", its client id
// is the environment's, and each secret the environment holds is shown by its variable name and hint. The row's
// public extras stay listed.
func (s *service) applyEnvView(v *OpsAppCredentialView) {
	provider, fromEnv := s.envApp(v.Platform)
	if provider == "" || s.d == nil || s.d.Integr == nil {
		return
	}
	pc := s.d.Integr.Platform()
	env := &OpsEnvAppView{Provider: provider, Configured: fromEnv, Variables: []string{}, Set: []string{}}
	byKey := map[string]string{}
	for _, f := range pc.Variables(provider) {
		env.Variables = append(env.Variables, f.Env)
		byKey[f.Key] = f.Env
		if f.Set {
			env.Set = append(env.Set, f.Env)
		}
	}
	v.Env = env
	if !fromEnv {
		return
	}
	var app commerce.AppCredentials
	applyPlatformApp(&app, v.Platform, pc)
	fromVar := func(key, value string) OpsSecretView {
		return OpsSecretView{Set: true, Hint: vault.Hint(value), Source: "platform_env", Env: byKey[key]}
	}
	v.Configured, v.Source, v.ClientID = true, "platform_env", app.ClientID
	if app.ClientSecret != "" {
		v.ClientSecret = fromVar(config.FieldClientSecret, app.ClientSecret)
		if v.Platform == contracts.MetaAppPlatform {
			v.ClientSecret.Env = byKey[config.FieldAppSecret]
		}
	}
	if app.WebhookSecret != "" {
		v.WebhookSecret = fromVar(config.FieldWebhookSecret, app.WebhookSecret)
	}
	if tok := app.Extra["verify_token"]; tok != "" {
		v.Extras["verify_token"] = fromVar(config.FieldVerifyToken, tok)
	}
	if id := app.Extra["application_id"]; id != "" {
		v.Extras["application_id"] = fromVar(config.FieldAppID, id)
	}
}

// --- one workspace ----------------------------------------------------------------------------------------------------

func (p opsPort) OpsConnections(ctx context.Context, tid uuid.UUID, includeDisconnected bool) (json.RawMessage, error) {
	cs, err := p.s.List(ctx, tid, includeDisconnected)
	if err != nil {
		return nil, err
	}
	if cs == nil {
		cs = []Connection{}
	}
	return rawJSON(map[string]any{"data": cs})
}

// OpsConnectionCounts summarises a connection's records.
type OpsConnectionCounts struct {
	OrderLinks      map[string]int `json:"order_links"`   // imported | failed | skipped
	ListingLinks    map[string]int `json:"listing_links"` // linked | proposed | unmatched | ignored
	OpenAlerts      int            `json:"open_alerts"`
	PrivacyOpen     int            `json:"privacy_requests_open"`
	WebhooksByState map[string]int `json:"webhooks"` // received | processed | ignored | failed | dead
	Runs24h         int            `json:"runs_24h"`
	FailedRuns24h   int            `json:"failed_runs_24h"`
}

func countBy(ctx context.Context, tx pgx.Tx, q string, args ...any) (map[string]int, error) {
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

func (p opsPort) OpsConnection(ctx context.Context, tid, id uuid.UUID) (json.RawMessage, error) {
	s := p.s
	c, err := s.Detail(ctx, tid, id)
	if err != nil {
		return nil, err
	}
	var n OpsConnectionCounts
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if n.OrderLinks, err = countBy(ctx, tx, `SELECT state, count(*) FROM connect.order_links WHERE connection_id=$1 GROUP BY state`, id); err != nil {
			return err
		}
		if n.ListingLinks, err = countBy(ctx, tx, `SELECT status, count(*) FROM connect.listing_links WHERE connection_id=$1 GROUP BY status`, id); err != nil {
			return err
		}
		if n.WebhooksByState, err = countBy(ctx, tx, `SELECT status, count(*) FROM connect.webhook_inbox WHERE connection_id=$1 GROUP BY status`, id); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM connect.oversell_alerts WHERE connection_id=$1 AND status='open'`, id).Scan(&n.OpenAlerts); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM connect.privacy_requests WHERE connection_id=$1 AND status NOT IN ('completed','cancelled')`, id).Scan(&n.PrivacyOpen); err != nil {
			return err
		}
		n.Runs24h, n.FailedRuns24h, err = runStats(ctx, tx, id, s.now().Add(-24*time.Hour))
		return err
	}); err != nil {
		return nil, err
	}
	return rawJSON(map[string]any{"connection": c, "counts": n})
}

type opsCursor struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

func opsPage(q contracts.ConnectOpsQuery) (int, *opsCursor, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		return 0, nil, apperr.Invalid("invalid limit", apperr.Field("limit", "out_of_range", "limit must be between 1 and 200"))
	}
	var c opsCursor
	ok, err := httpx.DecodeCursor(strings.TrimSpace(q.Cursor), &c)
	if err != nil || !ok {
		return limit, nil, err
	}
	return limit, &c, nil
}

// connectionOf checks the connection belongs to the workspace (404 otherwise; disconnected ones included).
func (s *service) connectionOf(ctx context.Context, tid, id uuid.UUID) error {
	_, err := s.getConnection(ctx, tid, id)
	return err
}

func (p opsPort) OpsSyncRuns(ctx context.Context, tid, id uuid.UUID, q contracts.ConnectOpsQuery) (json.RawMessage, error) {
	s := p.s
	switch q.Status {
	case "", "running", "succeeded", "partial", "failed", "rate_limited", "skipped":
	default:
		return nil, apperr.Invalid("invalid status", apperr.Field("status", "invalid", "running, succeeded, partial, failed, rate_limited or skipped"))
	}
	limit, after, err := opsPage(q)
	if err != nil {
		return nil, err
	}
	if err := s.connectionOf(ctx, tid, id); err != nil {
		return nil, err
	}
	var at *time.Time
	var aid *uuid.UUID
	if after != nil {
		at, aid = &after.At, &after.ID
	}
	out := []SyncRun{}
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, connection_id, kind, trigger, status, items_ok, items_failed, error_code, error, detail,
			started_at, finished_at FROM connect.sync_runs WHERE connection_id=$1 AND ($2 = '' OR status = $2) AND ($3 = '' OR kind = $3)
			AND ($4::timestamptz IS NULL OR (started_at, id) < ($4, $5::uuid)) ORDER BY started_at DESC, id DESC LIMIT $6`,
			id, q.Status, q.Kind, at, aid, limit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r SyncRun
			var detail []byte
			if err := rows.Scan(&r.ID, &r.ConnectionID, &r.Kind, &r.Trigger, &r.Status, &r.ItemsOK, &r.ItemsFailed, &r.ErrorCode, &r.Error,
				&detail, &r.StartedAt, &r.FinishedAt); err != nil {
				return err
			}
			if len(detail) > 2 {
				r.Detail = detail
			}
			out = append(out, r)
		}
		return rows.Err()
	}); err != nil {
		return nil, err
	}
	return rawJSON(httpx.NewPage(out, limit, func(r SyncRun) any { return opsCursor{At: r.StartedAt, ID: r.ID} }))
}

// OpsWebhookView is a webhook inbox row with its replay eligibility.
type OpsWebhookView struct {
	WebhookRow
	Replayable bool `json:"replayable"`
	// ReplayBlocked says why a replay cannot help (connection disconnected, privacy body gone).
	ReplayBlocked string `json:"replay_blocked,omitempty"`
}

func replayability(c Connection, w WebhookRow) (bool, string) {
	switch {
	case c.Status == StatusDisconnected:
		return false, "connection_disconnected"
	case w.Status == "received":
		return false, "pending" // a job is on it
	}
	switch w.Topic {
	case commerce.TopicCustomerRedact, commerce.TopicCustomerDataRequest:
		if !w.BodyRetained {
			return false, "privacy_body_gone" // ask the platform to resend; shop redact needs no body
		}
	case commerce.TopicAppUninstalled:
		return false, "uninstall_is_final"
	}
	return true, ""
}

func (p opsPort) OpsWebhooks(ctx context.Context, tid, id uuid.UUID, q contracts.ConnectOpsQuery) (json.RawMessage, error) {
	s := p.s
	switch q.Status {
	case "", "received", "processed", "ignored", "failed", "dead":
	default:
		return nil, apperr.Invalid("invalid status", apperr.Field("status", "invalid", "received, processed, ignored, failed or dead"))
	}
	limit, after, err := opsPage(q)
	if err != nil {
		return nil, err
	}
	c, err := s.getConnection(ctx, tid, id)
	if err != nil {
		return nil, err
	}
	var at *time.Time
	var aid *uuid.UUID
	if after != nil {
		at, aid = &after.At, &after.ID
	}
	out := []OpsWebhookView{}
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, connection_id, platform, event_id, topic, object_id, status, attempts, error,
			body IS NOT NULL, received_at, processed_at FROM connect.webhook_inbox WHERE connection_id=$1 AND ($2 = '' OR status = $2)
			AND ($3 = '' OR topic = $3) AND ($4::timestamptz IS NULL OR (received_at, id) < ($4, $5::uuid))
			ORDER BY received_at DESC, id DESC LIMIT $6`, id, q.Status, q.Kind, at, aid, limit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var w WebhookRow
			if err := rows.Scan(&w.ID, &w.ConnectionID, &w.Platform, &w.EventID, &w.Topic, &w.ObjectID, &w.Status, &w.Attempts, &w.Error,
				&w.BodyRetained, &w.ReceivedAt, &w.ProcessedAt); err != nil {
				return err
			}
			v := OpsWebhookView{WebhookRow: w}
			v.Replayable, v.ReplayBlocked = replayability(c, w)
			out = append(out, v)
		}
		return rows.Err()
	}); err != nil {
		return nil, err
	}
	return rawJSON(httpx.NewPage(out, limit, func(w OpsWebhookView) any { return opsCursor{At: w.ReceivedAt, ID: w.ID} }))
}

func (p opsPort) OpsPrivacyReviews(ctx context.Context, ref string, limit int) ([]contracts.ConnectPrivacyReview, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	out := []contracts.ConnectPrivacyReview{}
	err := p.s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id, connection_id, platform, status, review_reason, review_ref, review_at,
			review_due_at, review_disconnected_at FROM connect.review_rows($1, $2)`, strings.ToUpper(strings.TrimSpace(ref)), limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r contracts.ConnectPrivacyReview
			if err := rows.Scan(&r.TenantID, &r.ConnectionID, &r.Platform, &r.Status, &r.Reason, &r.Ref, &r.At, &r.DueAt, &r.DisconnectedAt); err != nil {
				return err
			}
			r.Overdue = r.DueAt != nil && p.s.now().After(*r.DueAt)
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// OpsOrderLinks pages a connection's order links for ops (failed imports by default: ops dismisses them on the
// owner's request with connect.dismiss_import; 2026-12-05 review: ops could not see them).
func (p opsPort) OpsOrderLinks(ctx context.Context, tid, id uuid.UUID, q contracts.ConnectOpsQuery) (json.RawMessage, error) {
	s := p.s
	state := q.Status
	switch state {
	case "":
		state = "failed"
	case "imported", "failed", "skipped", "all":
	default:
		return nil, apperr.Invalid("invalid status", apperr.Field("status", "invalid", "imported, failed, skipped or all"))
	}
	if state == "all" {
		state = ""
	}
	limit, after, err := opsPage(q)
	if err != nil {
		return nil, err
	}
	if err := s.connectionOf(ctx, tid, id); err != nil {
		return nil, err
	}
	oq := orderLinkQuery{ConnID: &id, State: state, Limit: limit + 1}
	if after != nil {
		oq.After = &orderLinkCursor{At: after.At, ID: after.ID}
	}
	out, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) ([]OrderLink, error) {
		return queryOrderLinks(ctx, tx, oq)
	})
	if err != nil {
		return nil, err
	}
	return rawJSON(httpx.NewPage(out, limit, func(o OrderLink) any { return opsCursor{At: o.CreatedAt, ID: o.ID} }))
}

// OpsConnectionRow is one connection in the cross-workspace list (ids and states only).
type OpsConnectionRow struct {
	TenantID       uuid.UUID  `json:"tenant_id"`
	ConnectionID   uuid.UUID  `json:"connection_id"`
	Platform       string     `json:"platform"`
	Status         string     `json:"status" ts:"'active' | 'disconnected' | 'error' | 'paused'"`
	Mode           string     `json:"mode"`
	ConnectedAt    time.Time  `json:"connected_at"`
	DisconnectedAt *time.Time `json:"disconnected_at,omitempty"`
	LastErrorCode  string     `json:"last_error_code,omitempty"`
	OpsKilled      bool       `json:"ops_killed"`
	FailedImports  int64      `json:"failed_imports"`
}

// OpsAllConnections lists connections across workspaces, disconnected ones included (SECURITY DEFINER
// connect.ops_connection_rows; the names it also returns are not passed on).
func (p opsPort) OpsAllConnections(ctx context.Context, q contracts.ConnectOpsQuery) (json.RawMessage, error) {
	s := p.s
	if q.Kind != "" {
		if _, ok := commerce.ProfileOf(q.Kind); !ok {
			return nil, apperr.Invalid("invalid platform", apperr.Field("platform", "invalid", "a platform id (GET /ops/v1/connect/platforms)"))
		}
	}
	switch q.Status {
	case "", StatusActive, StatusPaused, StatusError, StatusDisconnected:
	default:
		return nil, apperr.Invalid("invalid status", apperr.Field("status", "invalid", "active, paused, error or disconnected"))
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		return nil, apperr.Invalid("invalid limit", apperr.Field("limit", "out_of_range", "limit must be between 1 and 500"))
	}
	out := []OpsConnectionRow{}
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id, connection_id, platform, status, mode, connected_at, disconnected_at, last_error_code,
			ops_killed, failed_imports FROM connect.ops_connection_rows($1, $2, $3)`, q.Kind, q.Status, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r OpsConnectionRow
			if err := rows.Scan(&r.TenantID, &r.ConnectionID, &r.Platform, &r.Status, &r.Mode, &r.ConnectedAt, &r.DisconnectedAt,
				&r.LastErrorCode, &r.OpsKilled, &r.FailedImports); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	}); err != nil {
		return nil, err
	}
	return rawJSON(map[string]any{"data": out})
}
