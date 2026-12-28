package connect

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/integrations/metaapi"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Ops actions (manifest; invoked from owletly ops, audited by the platform).

var objectSchema = module.ObjectSchema

var uuidProp = map[string]any{"type": "string", "format": "uuid"}

func actionSpecs() []module.ActionSpec {
	platforms := []any{}
	for _, p := range commerce.PlatformNames() {
		platforms = append(platforms, p)
	}
	streams := map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []any{"orders", "inventory", "catalog", "payouts", "fulfillment", "sourcing"}}}
	return []module.ActionSpec{
		{Key: ActionResync, Title: "Resync a connection", Scope: module.ScopeTenant,
			Description: "Queues the connection's streams now (all by default). full resets their cursors (orders and payouts are imported idempotently, so a full resync never duplicates). retry_failed re-pulls the orders whose import failed.",
			InputSchema: objectSchema([]any{"connection_id"}, map[string]any{"connection_id": uuidProp, "streams": streams,
				"full": map[string]any{"type": "boolean"}, "retry_failed": map[string]any{"type": "boolean"}})},
		{Key: ActionReplayWebhook, Title: "Replay a webhook", Scope: module.ScopeTenant,
			Description: "Re-processes a stored webhook (dead letters included) by pulling its object from the platform again (raw bodies are not kept).",
			InputSchema: objectSchema(nil, map[string]any{"inbox_id": uuidProp, "event_id": map[string]any{"type": "string", "minLength": 1, "maxLength": 255}})},
		{Key: ActionRebuildPush, Title: "Rebuild the inventory push", Scope: module.ScopeTenant,
			Description: "Recomputes available − buffer for every linked listing (of one connection, or all) and pushes it now.",
			InputSchema: objectSchema(nil, map[string]any{"connection_id": uuidProp})},
		{Key: ActionDisconnect, Title: "Disconnect a connection", Scope: module.ScopeTenant, Dangerous: true,
			Description: "Revokes the platform token where the API allows, deletes the sealed credentials and the stored webhook bodies; orders, payouts and books entries stay.",
			InputSchema: objectSchema([]any{"connection_id"}, map[string]any{"connection_id": uuidProp, "reason": map[string]any{"type": "string", "maxLength": 200}})},
		{Key: ActionKillConnection, Title: "Kill switch for one connection", Scope: module.ScopeTenant,
			Description: "killed=true stops every sync of the connection (cursors kept, nothing lost); killed=false resumes it. Platform-wide: flags connect.<platform>.enabled.",
			InputSchema: objectSchema([]any{"connection_id", "killed"}, map[string]any{"connection_id": uuidProp, "killed": map[string]any{"type": "boolean"},
				"reason": map[string]any{"type": "string", "maxLength": 200}})},
		{Key: ActionSetAppExtras, Title: "Set Owletly's app extras at a platform", Scope: module.ScopeGlobal, Dangerous: true,
			Description: "Owletly's app at a platform (its id and secrets) lives in the server environment as OWLETLY_<PLATFORM>_* (deploy/prod/.env, D-1676; GET /ops/v1/credentials shows what is set) and is never typed here. This action keeps what is not a credential: the public platform extras (Amazon version / pii_role, Meta config_id and whatsapp_config_id, Google token_url overrides) and an api_version override; extras merge into the stored ones and an extra set to \"\" is removed. The meta_catalog row is Owletly's one Meta app: closer's one-click connect reads its configuration ids. Live mode needs the environment's app together with the platform's live gate and its flag.",
			InputSchema: objectSchema([]any{"platform"}, map[string]any{"platform": map[string]any{"type": "string", "enum": platforms},
				"api_version": map[string]any{"type": "string", "maxLength": 40},
				"extra": map[string]any{"type": "object", "maxProperties": 20, "propertyNames": map[string]any{"pattern": extraKeyPattern},
					"additionalProperties": map[string]any{"type": "string", "maxLength": 500}}})},
		{Key: ActionEnsureWebhooks, Title: "Register a connection's platform webhooks again", Scope: module.ScopeTenant,
			Description: "Tells the platform (WooCommerce, Shopify shop-level subscriptions) to deliver webhooks to <callback_base_url>/hooks/connect/<platform> again and removes Owletly's subscriptions on other URLs. The tick does it by itself when callback_base_url changes.",
			InputSchema: objectSchema([]any{"connection_id"}, map[string]any{"connection_id": uuidProp})},
		{Key: ActionDismissImport, Title: "Dismiss a failed channel import", Scope: module.ScopeTenant,
			Description: "Marks a failed import (GET /v1/connect/orders?state=failed) as skipped with skip_reason dismissed and the reason: it leaves the failed list and is never imported later. Nothing is booked or reversed (money a payout already paid out for it stays unexplained in the clearing view).",
			InputSchema: objectSchema([]any{"order_link_id", "reason"}, map[string]any{"order_link_id": uuidProp,
				"reason": map[string]any{"type": "string", "minLength": 3, "maxLength": 300}})},
		{Key: ActionResolveReview, Title: "Resolve a connection's privacy review", Scope: module.ScopeTenant, Dangerous: true,
			Description: "A Meta data deletion request of the Facebook user who connected a Meta catalog flags that catalog connection for review (GET /ops/v1/connect/meta/data-deletions). decision=disconnect disconnects it (token revoked where Meta allows, credentials deleted, the usual disconnect erasure); decision=keep clears the flag (e.g. the shop reconnected the catalog with another person). Both are audited with the reason.",
			InputSchema: objectSchema([]any{"connection_id", "decision", "reason"}, map[string]any{"connection_id": uuidProp,
				"decision": map[string]any{"type": "string", "enum": []any{"disconnect", "keep"}},
				"reason":   map[string]any{"type": "string", "minLength": 3, "maxLength": 200}})},
		{Key: ActionRewrapSecrets, Title: "Re-seal secrets with the current vault key", Scope: module.ScopeGlobal,
			Description: "After OWLETLY_VAULT_KEY rotation (old key moved to OWLETLY_VAULT_OLD_KEYS): re-wraps every vault-sealed value of the platform with the current key — connect's connection tokens, webhook-endpoint secrets, closer's Meta login / asset tokens and WhatsApp PINs, and merchants' payment credentials. Owletly's own app secrets are not sealed anywhere (server environment, D-1676). Safe to run twice; drop the old key only after it succeeds.",
			InputSchema: objectSchema(nil, map[string]any{})},
	}
}

// RunAction implements module.ActionRunner.
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	if out, handled, err := m.openPlatformAction(ctx, call); handled { // open_platform.go
		return out, err
	}
	if out, handled, err := m.phase2Action(ctx, call); handled { // phase2.go
		return out, err
	}
	s := m.svc
	if call.Actor.Type != "" {
		ctx = audit.WithActor(ctx, call.Actor)
	}
	switch call.Key {
	case ActionSetAppExtras:
		return s.setAppExtras(ctx, call)
	case ActionRewrapSecrets:
		return s.rewrapAll(ctx)
	}
	if call.TenantID == nil {
		return nil, apperr.BadRequest("tenant_required", "this action runs per workspace; pass tenant_id")
	}
	tid := *call.TenantID
	var in struct {
		ConnectionID *uuid.UUID `json:"connection_id"`
		Streams      []string   `json:"streams"`
		Full         bool       `json:"full"`
		RetryFailed  bool       `json:"retry_failed"`
		InboxID      *uuid.UUID `json:"inbox_id"`
		EventID      string     `json:"event_id"`
		Reason       string     `json:"reason"`
		Killed       bool       `json:"killed"`
		Decision     string     `json:"decision"`
		OrderLinkID  *uuid.UUID `json:"order_link_id"`
	}
	if err := call.DecodeInput(&in); err != nil {
		return nil, apperr.BadRequest("invalid_input", err.Error())
	}
	switch call.Key {
	case ActionResync:
		q, err := s.Resync(ctx, tid, *in.ConnectionID, in.Streams, in.Full, in.RetryFailed, TriggerOps)
		return map[string]any{"queued": q}, err
	case ActionReplayWebhook:
		if in.InboxID == nil && strings.TrimSpace(in.EventID) == "" {
			return nil, apperr.Invalid("webhook required", apperr.Field("inbox_id", "required", "inbox_id or event_id"))
		}
		id := uuid.Nil
		if in.InboxID != nil {
			id = *in.InboxID
		}
		w, err := s.ReplayWebhook(ctx, tid, id, strings.TrimSpace(in.EventID))
		// outcome is the inbox row's state AFTER the replay (processed, ignored with its reason, failed, dead):
		// never "processed" for a webhook that was ignored or whose order failed to import (note says why)
		return map[string]any{"webhook": w, "outcome": w.Status, "note": w.Error}, err
	case ActionRebuildPush:
		var conns []uuid.UUID
		if in.ConnectionID != nil {
			conns = []uuid.UUID{*in.ConnectionID}
		} else {
			cs, err := s.List(ctx, tid, false)
			if err != nil {
				return nil, err
			}
			for _, c := range cs {
				conns = append(conns, c.ID)
			}
		}
		var queued []uuid.UUID
		for _, id := range conns {
			if _, err := s.Resync(ctx, tid, id, []string{"inventory"}, false, false, TriggerOps); err != nil {
				return nil, err
			}
			queued = append(queued, id)
		}
		return map[string]any{"connections": queued}, nil
	case ActionDisconnect:
		c, err := s.Disconnect(ctx, tid, *in.ConnectionID, orDefault(in.Reason, "disconnected by operations"))
		return map[string]any{"connection_id": c.ID, "status": c.Status}, err
	case ActionDismissImport:
		l, _, err := s.DismissImport(ctx, tid, *in.OrderLinkID, in.Reason, call.Actor.String(), true)
		return map[string]any{"order_link": l}, err
	case ActionResolveReview:
		c, err := s.ResolvePrivacyReview(ctx, tid, *in.ConnectionID, in.Decision, in.Reason)
		return map[string]any{"connection_id": c.ID, "status": c.Status, "decision": in.Decision}, err
	case ActionKillConnection:
		c, err := s.SetKilled(ctx, tid, *in.ConnectionID, in.Killed, in.Reason)
		return map[string]any{"connection_id": c.ID, "ops_killed": c.OpsKilled}, err
	case ActionEnsureWebhooks:
		err := s.EnsureWebhooks(ctx, tid, *in.ConnectionID)
		if errors.Is(err, errSkip) {
			return map[string]any{"connection_id": *in.ConnectionID, "skipped": "connection not active"}, nil
		}
		c, gerr := s.getConnection(ctx, tid, *in.ConnectionID)
		if gerr != nil {
			return nil, gerr
		}
		return map[string]any{"connection_id": c.ID, "webhooks_url": c.WebhooksURL, "webhooks_error": c.WebhooksError}, err
	}
	return nil, apperr.NotFound("action", call.Key)
}

// extraKeyPattern names an app extra (version, pii_role, config_id, ...).
const extraKeyPattern = `^[a-z][a-z0-9_]{0,40}$`

var extraKeyRe = regexp.MustCompile(extraKeyPattern)

// setAppExtras stores the public extras and the api_version override of Owletly's app at a platform. Nothing here is a
// credential: the app's id and secrets come from the server environment alone (OWLETLY_<PLATFORM>_*, D-1676) and the
// row has no column for them (migration 0053). Extras merge into the stored ones; "" removes one. The api_version is
// replaced as given (empty = the adapter's pinned version). A platform may get its extras before its variables are set.
func (s *service) setAppExtras(ctx context.Context, call module.ActionCall) (any, error) {
	var in struct {
		Platform   string            `json:"platform"`
		APIVersion string            `json:"api_version"`
		Extra      map[string]string `json:"extra"`
	}
	if err := call.DecodeInput(&in); err != nil {
		return nil, apperr.BadRequest("invalid_input", err.Error())
	}
	if _, err := profileOf(in.Platform); err != nil {
		return nil, err
	}
	if v := strings.TrimSpace(in.APIVersion); v != "" && in.Platform == contracts.MetaAppPlatform {
		// owletly's Meta app: the catalog's login (Graph API) and items_batch (Marketing API) use this one version, so
		// an unknown version or one Meta retired for either family is refused (meta.md §2, 2026-12-05)
		if err := metaapi.Check(v, metaapi.Families, s.now()); err != nil {
			return nil, apperr.Invalid("invalid api_version", apperr.Field("api_version", "invalid", err.Error()))
		}
	}
	for k := range in.Extra {
		if !extraKeyRe.MatchString(k) {
			return nil, apperr.Invalid("invalid input", apperr.Field("extra", "invalid", "extra names are snake_case"))
		}
	}
	row := appCredRow{Platform: in.Platform, APIVersion: strings.TrimSpace(in.APIVersion), UpdatedBy: call.Actor.String(), UpdatedAt: s.now()}
	if err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if prev, ok, err := getAppCred(ctx, tx, in.Platform); err != nil {
			return err
		} else if ok {
			row.Extra = prev.Extra
		}
		if row.Extra == nil {
			row.Extra = map[string]string{}
		}
		for k, v := range in.Extra {
			if v = strings.TrimSpace(v); v == "" {
				delete(row.Extra, k)
			} else {
				row.Extra[k] = v
			}
		}
		return upsertAppCred(ctx, tx, row)
	}); err != nil {
		return nil, err
	}
	if in.Platform == contracts.MetaAppPlatform {
		s.metaApp.drop() // closer reads the new configuration ids at once in this process
	}
	// the platform audits the action's input and result: public values only
	return map[string]any{"platform": in.Platform, "api_version": row.APIVersion, "extra": row.Extra}, nil
}

// rewrapAll moves every sealed value to the current vault key.
func (s *service) rewrapAll(ctx context.Context) (any, error) {
	v := s.d.Vault
	n := 0
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		type row struct {
			id   uuid.UUID
			vals [3]string
		}
		rows, err := tx.Query(ctx, `SELECT id, sealed_access, sealed_refresh, sealed_extra FROM connect.credentials FOR UPDATE`)
		if err != nil {
			return err
		}
		var rs []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.vals[0], &r.vals[1], &r.vals[2]); err != nil {
				rows.Close()
				return err
			}
			rs = append(rs, r)
		}
		rows.Close()
		for _, r := range rs {
			changed := false
			for i, sv := range r.vals {
				if sv != "" && v.NeedsRewrap(sv) {
					nv, err := v.Rewrap(sv)
					if err != nil {
						return apperr.Unprocessable("rewrap_failed", "a sealed value cannot be opened with the configured keys")
					}
					r.vals[i], changed = nv, true
				}
			}
			if changed {
				if _, err := tx.Exec(ctx, `UPDATE connect.credentials SET sealed_access=$2, sealed_refresh=$3, sealed_extra=$4, key_id=$5 WHERE id=$1`,
					r.id, r.vals[0], r.vals[1], r.vals[2], v.KeyID()); err != nil {
					return err
				}
				n++
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	modules, err := rewrapOtherModules(ctx, s.d.Ports)
	return map[string]any{"rewrapped": n, "key_id": v.KeyID(), "modules": modules}, err
}

// rewrapOtherModules runs the vault rotation of every other module that stores sealed values (closer's Meta tokens
// and PINs, payments' provider credentials, identity's two-step login secrets), so connect.rewrap_secrets is the one platform-wide rewrap action. A
// module that is not installed is reported as such; one that fails is reported and fails the action (after the
// others ran), so the operator keeps the old key until it succeeds.
func rewrapOtherModules(ctx context.Context, reg *ports.Registry) ([]map[string]any, error) {
	type src struct {
		module string
		get    func() (contracts.SealedSecrets, error)
	}
	srcs := []src{
		{"closer", func() (contracts.SealedSecrets, error) { return ports.Get[contracts.MetaSealedSecrets](reg) }},
		{"payments", func() (contracts.SealedSecrets, error) { return ports.Get[contracts.PaymentsSealedSecrets](reg) }},
		{"identity", func() (contracts.SealedSecrets, error) { return ports.Get[contracts.IdentitySealedSecrets](reg) }},
	}
	out := make([]map[string]any, 0, len(srcs))
	var firstErr error
	for _, sp := range srcs {
		p, err := sp.get()
		if err != nil {
			out = append(out, map[string]any{"module": sp.module, "installed": false})
			continue
		}
		res, err := p.RewrapSealed(ctx)
		row := map[string]any{"module": sp.module, "installed": true, "rewrapped": res.Rewrapped}
		if err != nil {
			row["error"] = apperr.From(err).Code
			if firstErr == nil {
				firstErr = err
			}
		}
		out = append(out, row)
	}
	return out, firstErr
}

// --- health -------------------------------------------------------------------------------------------------------

// Health implements module.HealthChecker: per connection last success, lag, error rate and rate-limit state
// (SECURITY DEFINER connect.health_rows: ids and counters only).
func (m *Module) Health(ctx context.Context) module.Health {
	s := m.svc
	details := map[string]any{"integrations_mode": s.mode(), "vault_key_id": s.d.Vault.KeyID()}
	if err := s.d.DB.Ping(ctx); err != nil {
		details["error"] = err.Error()
		return module.Health{Status: module.HealthDown, Details: details}
	}
	now := s.now()
	disabled := []string{}
	for _, p := range commerce.PlatformNames() {
		if !s.d.Flags.Enabled(ctx, uuid.Nil, flagKey(p)) {
			disabled = append(disabled, p)
		}
	}
	details["platforms_disabled"] = disabled
	details["live_adapters"] = commerce.Names()
	type row struct {
		TenantID            uuid.UUID  `json:"tenant_id"`
		ConnectionID        uuid.UUID  `json:"connection_id"`
		Platform            string     `json:"platform"`
		Mode                string     `json:"mode"`
		Status              string     `json:"status"`
		OpsKilled           bool       `json:"ops_killed"`
		LastSuccessAt       *time.Time `json:"last_success_at,omitempty"`
		LagSeconds          *int64     `json:"lag_seconds,omitempty"`
		LastErrorCode       string     `json:"last_error_code,omitempty"`
		ConsecutiveFailures int        `json:"consecutive_failures"`
		RateLimitedUntil    *time.Time `json:"rate_limited_until,omitempty"`
		Runs24h             int64      `json:"runs_24h"`
		Failed24h           int64      `json:"failed_24h"`
		ErrorRate           float64    `json:"error_rate"`
		DeadWebhooks        int64      `json:"dead_webhooks"`
		DirtyLinks          int64      `json:"dirty_links"`
		OpenAlerts          int64      `json:"open_alerts"`
	}
	var rows []row
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rs, err := tx.Query(ctx, `SELECT * FROM connect.health_rows($1, 200)`, now)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r row
			if err := rs.Scan(&r.TenantID, &r.ConnectionID, &r.Platform, &r.Mode, &r.Status, &r.OpsKilled, &r.LastSuccessAt, &r.LastErrorCode,
				&r.ConsecutiveFailures, &r.RateLimitedUntil, &r.Runs24h, &r.Failed24h, &r.DeadWebhooks, &r.DirtyLinks, &r.OpenAlerts); err != nil {
				return err
			}
			if r.LastSuccessAt != nil {
				l := int64(now.Sub(*r.LastSuccessAt).Seconds())
				r.LagSeconds = &l
			}
			if r.Runs24h > 0 {
				r.ErrorRate = float64(r.Failed24h) / float64(r.Runs24h)
			}
			rows = append(rows, r)
		}
		return rs.Err()
	})
	status := module.HealthOK
	if err != nil {
		details["error"] = apperr.From(err).Code
		return module.Health{Status: module.HealthDegraded, Details: details}
	}
	errored, limited, dead := 0, 0, int64(0)
	for _, r := range rows {
		if r.Status == StatusError {
			errored++
		}
		if r.RateLimitedUntil != nil && r.RateLimitedUntil.After(now) {
			limited++
		}
		dead += r.DeadWebhooks
	}
	if errored > 0 || dead > 0 {
		status = module.HealthDegraded
	}
	details["connections"] = rows
	details["counts"] = map[string]any{"connections": len(rows), "errored": errored, "rate_limited": limited, "dead_webhooks": dead}
	if op, err := s.openPlatformHealth(ctx, now); err != nil {
		details["open_platform_error"] = apperr.From(err).Code
	} else {
		details["open_platform"] = op
	}
	if cfg, err := s.settings(ctx, uuid.Nil); err == nil {
		if local := s.unreachableURLs(cfg); len(local) > 0 { // OAuth redirects, webhooks and owners' returns lead nowhere (EDGE-7)
			details["unreachable_urls"] = local
			status = module.HealthDegraded
		}
		if stale := s.staleConsoleURLs(cfg); len(stale) > 0 { // a value set by hand before the console moved (deploy §1.7)
			details["stale_console_urls"] = stale
			status = module.HealthDegraded
		}
	}
	return module.Health{Status: status, Details: details}
}

// openPlatformHealth is the open platform's part of the ops health (follow-up 2026-12-04): per workspace, its
// outbound webhook endpoints (failing, disabled, deliveries waiting or failed) and its MCP traffic over 24 hours
// (requests, tool calls, errors, refusals, rate limiting); plus the failing and disabled endpoints themselves (host
// only: a path may carry the receiver's own secret). Owner-side problems: they never make the module degraded.
func (s *service) openPlatformHealth(ctx context.Context, now time.Time) (map[string]any, error) {
	type tenantRow struct {
		TenantID              uuid.UUID  `json:"tenant_id"`
		WebhookEndpoints      int64      `json:"webhook_endpoints"`
		EndpointsFailing      int64      `json:"endpoints_failing"`
		EndpointsDisabled     int64      `json:"endpoints_disabled"`
		EndpointsAutoDisabled int64      `json:"endpoints_auto_disabled"`
		DeliveriesPending     int64      `json:"deliveries_pending"`
		DeliveriesFailed24h   int64      `json:"deliveries_failed_24h"`
		MCPRequests24h        int64      `json:"mcp_requests_24h"`
		MCPToolCalls24h       int64      `json:"mcp_tool_calls_24h"`
		MCPErrors24h          int64      `json:"mcp_errors_24h"`
		MCPRefused24h         int64      `json:"mcp_refused_24h"`
		MCPRateLimited24h     int64      `json:"mcp_rate_limited_24h"`
		MCPErrorRate          float64    `json:"mcp_error_rate"`
		MCPLastCallAt         *time.Time `json:"mcp_last_call_at,omitempty"`
	}
	type endpointRow struct {
		TenantID            uuid.UUID  `json:"tenant_id"`
		EndpointID          uuid.UUID  `json:"endpoint_id"`
		Host                string     `json:"host"`
		Status              string     `json:"status"`
		DisabledReason      string     `json:"disabled_reason,omitempty"`
		ConsecutiveFailures int        `json:"consecutive_failures"`
		FailingSince        *time.Time `json:"failing_since,omitempty"`
		LastError           string     `json:"last_error,omitempty"`
	}
	byTenant := map[uuid.UUID]*tenantRow{}
	row := func(tid uuid.UUID) *tenantRow {
		if r, ok := byTenant[tid]; ok {
			return r
		}
		r := &tenantRow{TenantID: tid}
		byTenant[tid] = r
		return r
	}
	var problems []endpointRow
	since := now.Add(-24 * time.Hour)
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rs, err := tx.Query(ctx, `SELECT tenant_id, count(*),
			count(*) FILTER (WHERE status='active' AND consecutive_failures > 0),
			count(*) FILTER (WHERE status='disabled'),
			count(*) FILTER (WHERE status='disabled' AND disabled_reason='failures')
			FROM connect.webhook_endpoints GROUP BY tenant_id`)
		if err != nil {
			return err
		}
		for rs.Next() {
			var tid uuid.UUID
			var a, b, c, d int64
			if err := rs.Scan(&tid, &a, &b, &c, &d); err != nil {
				rs.Close()
				return err
			}
			r := row(tid)
			r.WebhookEndpoints, r.EndpointsFailing, r.EndpointsDisabled, r.EndpointsAutoDisabled = a, b, c, d
		}
		rs.Close()
		if rs, err = tx.Query(ctx, `SELECT tenant_id, count(*) FILTER (WHERE status='pending'),
			count(*) FILTER (WHERE status='failed' AND updated_at >= $1)
			FROM connect.webhook_deliveries WHERE status IN ('pending','failed') GROUP BY tenant_id`, since); err != nil {
			return err
		}
		for rs.Next() {
			var tid uuid.UUID
			var a, b int64
			if err := rs.Scan(&tid, &a, &b); err != nil {
				rs.Close()
				return err
			}
			r := row(tid)
			r.DeliveriesPending, r.DeliveriesFailed24h = a, b
		}
		rs.Close()
		if rs, err = tx.Query(ctx, `SELECT tenant_id, sum(requests), sum(tool_calls), sum(errors), sum(refused), sum(rate_limited), max(last_call_at)
			FROM connect.mcp_usage WHERE hour >= $1 GROUP BY tenant_id`, since.Truncate(time.Hour)); err != nil {
			return err
		}
		for rs.Next() {
			var tid uuid.UUID
			var a, b, c, d, e int64
			var last *time.Time
			if err := rs.Scan(&tid, &a, &b, &c, &d, &e, &last); err != nil {
				rs.Close()
				return err
			}
			r := row(tid)
			r.MCPRequests24h, r.MCPToolCalls24h, r.MCPErrors24h, r.MCPRefused24h, r.MCPRateLimited24h, r.MCPLastCallAt = a, b, c, d, e, last
			if a > 0 {
				r.MCPErrorRate = float64(c) / float64(a)
			}
		}
		rs.Close()
		if rs, err = tx.Query(ctx, `SELECT tenant_id, id, url, status, disabled_reason, consecutive_failures, failing_since, last_error
			FROM connect.webhook_endpoints WHERE status='disabled' OR consecutive_failures > 0
			ORDER BY (status='disabled') DESC, consecutive_failures DESC, id LIMIT 100`); err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var e endpointRow
			var raw string
			if err := rs.Scan(&e.TenantID, &e.EndpointID, &raw, &e.Status, &e.DisabledReason, &e.ConsecutiveFailures, &e.FailingSince, &e.LastError); err != nil {
				return err
			}
			if u, perr := url.Parse(raw); perr == nil {
				e.Host = u.Host
			}
			problems = append(problems, e)
		}
		return rs.Err()
	})
	if err != nil {
		return nil, err
	}
	tenants := make([]tenantRow, 0, len(byTenant))
	totals := map[string]int64{}
	for _, r := range byTenant {
		tenants = append(tenants, *r)
		totals["webhook_endpoints"] += r.WebhookEndpoints
		totals["endpoints_failing"] += r.EndpointsFailing
		totals["endpoints_disabled"] += r.EndpointsDisabled
		totals["deliveries_pending"] += r.DeliveriesPending
		totals["deliveries_failed_24h"] += r.DeliveriesFailed24h
		totals["mcp_requests_24h"] += r.MCPRequests24h
		totals["mcp_errors_24h"] += r.MCPErrors24h
		totals["mcp_rate_limited_24h"] += r.MCPRateLimited24h
	}
	sort.Slice(tenants, func(i, j int) bool {
		a, b := tenants[i], tenants[j]
		if a.EndpointsDisabled+a.EndpointsFailing != b.EndpointsDisabled+b.EndpointsFailing {
			return a.EndpointsDisabled+a.EndpointsFailing > b.EndpointsDisabled+b.EndpointsFailing
		}
		if a.MCPRequests24h != b.MCPRequests24h {
			return a.MCPRequests24h > b.MCPRequests24h
		}
		return a.TenantID.String() < b.TenantID.String()
	})
	if len(tenants) > 200 {
		tenants = tenants[:200]
	}
	if problems == nil {
		problems = []endpointRow{}
	}
	return map[string]any{"tenants": tenants, "problem_endpoints": problems, "totals": totals}, nil
}
