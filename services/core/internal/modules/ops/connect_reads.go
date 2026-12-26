package ops

// owletly connect read APIs for the ops console (run 4, 2026-12-05; D-869 rebuilt these from audit entries). ops
// computes nothing itself: connect (contracts.ConnectOps), closer (contracts.MetaChannels, contracts.MetaPrivacy) and
// identity (contracts.APIKeyDirectory) answer; ops authorises platform administrators and audits every read of one
// workspace's data as ops.tenant_data.viewed with the operator's access reason (?reason= or X-Ops-Reason), exactly
// like the other tenant reads. Secrets never appear (masked hints only); the Facebook user behind a Meta login is
// never shown (no name, a masked id).
//
//	GET /connect/platforms                     profiles, pinned API version, live gate, docs, capabilities, rate-limit
//	                                           notes, live adapter registered, app configured, flag state, counts
//	GET /connect/app-credentials               owletly's app per platform: client id, masked secret hints, extras
//	                                           present (masked), source env / db, env still matching, updated at / by
//	GET /connect/meta/data-deletions           Meta data deletion requests (+ the catalog connections each flagged)
//	GET /connect/privacy-reviews[?ref=]        connections waiting for a privacy review (ids only)
//	GET /connect/connections?platform=&status=&limit=   connections of every workspace, disconnected included
//	                                           (ids, platform, status, dates, last error, kill switch, failed imports)
//	GET /tenants/{tid}/connect/connections[?include_disconnected=false]          (audited)
//	GET /tenants/{tid}/connect/connections/{cid}                                 (audited)
//	GET /tenants/{tid}/connect/connections/{cid}/runs?status=&kind=&limit=&cursor=   (audited)
//	GET /tenants/{tid}/connect/connections/{cid}/webhooks?status=&topic=&limit=&cursor=  (audited)
//	GET /tenants/{tid}/connect/connections/{cid}/dead-letters                    dead webhooks + dead jobs (audited)
//	GET /tenants/{tid}/connect/connections/{cid}/order-links?status=failed|imported|skipped|all&limit=&cursor=
//	                                           order links (failed imports by default; dismiss: connect.dismiss_import)
//	                                           (audited)
//	GET /tenants/{tid}/connect/meta            the workspace's Meta logins, assets, token expiry, subscription and
//	                                           registration state, its Meta catalog connections (audited)
//	GET /tenants/{tid}/api-keys                the workspace's API keys (prefix, scopes, created, last used, revoked)

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//nolint:dupl // a route table: alike to the other route tables in shape only
func (m *Module) connectRoutes(r chi.Router) {
	h, req := httpx.H, httpx.Require
	r.With(req(PermIntegrationRead)).Get("/connect/platforms", h(m.connectPlatforms))
	r.With(req(PermIntegrationRead)).Get("/connect/app-credentials", h(m.connectAppCredentials))
	r.With(req(PermIntegrationRead)).Get("/connect/meta/data-deletions", h(m.connectMetaDeletions))
	r.With(req(PermIntegrationRead)).Get("/connect/privacy-reviews", h(m.connectPrivacyReviews))
	r.With(req(PermIntegrationRead)).Get("/connect/connections", h(m.connectAllConnections))
	r.With(req(PermTenantRead)).Get("/tenants/{tid}/connect/connections", h(m.connectTenantConnections))
	r.With(req(PermTenantRead)).Get("/tenants/{tid}/connect/connections/{cid}", h(m.connectTenantConnection))
	r.With(req(PermTenantRead)).Get("/tenants/{tid}/connect/connections/{cid}/runs", h(m.connectTenantRuns))
	r.With(req(PermTenantRead)).Get("/tenants/{tid}/connect/connections/{cid}/webhooks", h(m.connectTenantWebhooks))
	r.With(req(PermTenantRead)).Get("/tenants/{tid}/connect/connections/{cid}/dead-letters", h(m.connectTenantDeadLetters))
	r.With(req(PermTenantRead)).Get("/tenants/{tid}/connect/connections/{cid}/order-links", h(m.connectTenantOrderLinks))
	r.With(req(PermTenantRead)).Get("/tenants/{tid}/connect/meta", h(m.connectTenantMeta))
	r.With(req(PermTenantRead)).Get("/tenants/{tid}/api-keys", h(m.tenantAPIKeys))
}

func (m *Module) connectOps() (contracts.ConnectOps, error) {
	c, err := ports.Get[contracts.ConnectOps](m.svc.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("connect_unavailable", "the connect module is not available")
	}
	return c, nil
}

func rawOK(w http.ResponseWriter, raw json.RawMessage) error { return httpx.OK(w, raw) }

// tenantRead resolves {tid}, checks the workspace exists and audits the read (resource, id) with the access reason.
// The reason is REQUIRED (P2o, NEW-17 interim, CF-14): a connect, Meta or API-key view of one workspace is refused
// without one (400 reason required), so every such read names why in the audit log.
func (m *Module) tenantRead(r *http.Request, resource, resourceID string) (uuid.UUID, error) {
	tid, err := tenantID(r)
	if err != nil {
		return uuid.Nil, err
	}
	if len([]rune(strings.Join(strings.Fields(readReason(r)), " "))) < 3 {
		return uuid.Nil, apperr.Invalid("reason required", apperr.Field("reason", "required",
			"say why you open this workspace's connect, Meta or API-key data (?reason= or X-Ops-Reason, 3-500 characters, ideally the ticket or incident code)"))
	}
	if err := m.svc.inReadTx(r.Context(), func(tx pgx.Tx) error { return m.svc.requireTenant(r.Context(), tx, &tid) }); err != nil {
		return uuid.Nil, err
	}
	return tid, m.svc.viewedTenantData(r.Context(), tid, resource, resourceID, readReason(r))
}

func (m *Module) connectPlatforms(w http.ResponseWriter, r *http.Request) error {
	c, err := m.connectOps()
	if err != nil {
		return err
	}
	raw, err := c.OpsPlatforms(r.Context())
	if err != nil {
		return err
	}
	return rawOK(w, raw)
}

func (m *Module) connectAppCredentials(w http.ResponseWriter, r *http.Request) error {
	c, err := m.connectOps()
	if err != nil {
		return err
	}
	raw, err := c.OpsAppCredentials(r.Context())
	if err != nil {
		return err
	}
	return rawOK(w, raw)
}

// MetaDeletionView is a Meta data deletion request with the catalog connections it flagged.
type MetaDeletionView struct {
	contracts.MetaDataDeletion
	CatalogReviews []contracts.ConnectPrivacyReview `json:"catalog_reviews"`
}

func (m *Module) connectMetaDeletions(w http.ResponseWriter, r *http.Request) error {
	mp, err := ports.Get[contracts.MetaPrivacy](m.svc.d.Ports)
	if err != nil {
		return apperr.Unavailable("closer_unavailable", "the closer module is not available")
	}
	q := contracts.MetaDataDeletionQuery{Status: strings.TrimSpace(r.URL.Query().Get("status")), Code: strings.TrimSpace(r.URL.Query().Get("code"))}
	if q.Limit, err = httpx.QueryInt(r, "limit", 50); err != nil {
		return err
	}
	if v := strings.TrimSpace(r.URL.Query().Get("before")); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return apperr.Invalid("invalid before", apperr.Field("before", "invalid", "an RFC 3339 time (the last row's requested_at)"))
		}
		q.Before = &t
	}
	list, err := mp.MetaDataDeletions(r.Context(), q)
	if err != nil {
		return err
	}
	out := make([]MetaDeletionView, 0, len(list))
	co, _ := ports.Get[contracts.ConnectOps](m.svc.d.Ports)
	for _, d := range list {
		v := MetaDeletionView{MetaDataDeletion: d, CatalogReviews: []contracts.ConnectPrivacyReview{}}
		if co != nil && d.CatalogFlagged > 0 {
			if rv, err := co.OpsPrivacyReviews(r.Context(), d.ConfirmationCode, 50); err == nil {
				v.CatalogReviews = rv
			}
		}
		out = append(out, v)
	}
	var next *string
	if len(list) > 0 && len(list) == q.Limit {
		c := list[len(list)-1].RequestedAt.UTC().Format(time.RFC3339Nano)
		next = &c
	}
	return httpx.OK(w, map[string]any{"data": out, "next_before": next,
		"resolve_action": "connect.resolve_privacy_review"})
}

func (m *Module) connectPrivacyReviews(w http.ResponseWriter, r *http.Request) error {
	c, err := m.connectOps()
	if err != nil {
		return err
	}
	limit, err := httpx.QueryInt(r, "limit", 100)
	if err != nil {
		return err
	}
	list, err := c.OpsPrivacyReviews(r.Context(), r.URL.Query().Get("ref"), limit)
	return httpx.Reply(w, httpx.ListOf(list), err)
}

// connectAllConnections lists connections across workspaces (ids and states only: not audited as a workspace read).
func (m *Module) connectAllConnections(w http.ResponseWriter, r *http.Request) error {
	c, err := m.connectOps()
	if err != nil {
		return err
	}
	q, err := opsQuery(r, "platform")
	if err != nil {
		return err
	}
	if r.URL.Query().Get("limit") == "" {
		q.Limit = 100
	}
	raw, err := c.OpsAllConnections(r.Context(), q)
	if err != nil {
		return err
	}
	return rawOK(w, raw)
}

// connectTenantOrderLinks pages a connection's order links (failed imports by default; audited).
func (m *Module) connectTenantOrderLinks(w http.ResponseWriter, r *http.Request) error {
	c, err := m.connectOps()
	if err != nil {
		return err
	}
	cid, err := connectionParam(r)
	if err != nil {
		return err
	}
	q, err := opsQuery(r, "kind")
	if err != nil {
		return err
	}
	tid, err := m.tenantRead(r, "connect.order_links", cid.String())
	if err != nil {
		return err
	}
	raw, err := c.OpsOrderLinks(r.Context(), tid, cid, q)
	if err != nil {
		return err
	}
	return rawOK(w, raw)
}

func (m *Module) connectTenantConnections(w http.ResponseWriter, r *http.Request) error {
	c, err := m.connectOps()
	if err != nil {
		return err
	}
	tid, err := m.tenantRead(r, "connect.connections", "")
	if err != nil {
		return err
	}
	all := r.URL.Query().Get("include_disconnected") != "false" // disconnected connections are listed by default
	raw, err := c.OpsConnections(r.Context(), tid, all)
	if err != nil {
		return err
	}
	return rawOK(w, raw)
}

func connectionParam(r *http.Request) (uuid.UUID, error) { return httpx.URLParamUUID(r, "cid") }

func (m *Module) connectTenantConnection(w http.ResponseWriter, r *http.Request) error {
	c, err := m.connectOps()
	if err != nil {
		return err
	}
	cid, err := connectionParam(r)
	if err != nil {
		return err
	}
	tid, err := m.tenantRead(r, "connect.connection", cid.String())
	if err != nil {
		return err
	}
	raw, err := c.OpsConnection(r.Context(), tid, cid)
	if err != nil {
		return err
	}
	return rawOK(w, raw)
}

func opsQuery(r *http.Request, kindParam string) (contracts.ConnectOpsQuery, error) {
	q := r.URL.Query()
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return contracts.ConnectOpsQuery{}, err
	}
	return contracts.ConnectOpsQuery{Status: strings.TrimSpace(q.Get("status")), Kind: strings.TrimSpace(q.Get(kindParam)),
		Cursor: strings.TrimSpace(q.Get("cursor")), Limit: limit}, nil
}

func (m *Module) connectTenantRuns(w http.ResponseWriter, r *http.Request) error {
	c, err := m.connectOps()
	if err != nil {
		return err
	}
	cid, err := connectionParam(r)
	if err != nil {
		return err
	}
	q, err := opsQuery(r, "kind")
	if err != nil {
		return err
	}
	tid, err := m.tenantRead(r, "connect.sync_runs", cid.String())
	if err != nil {
		return err
	}
	raw, err := c.OpsSyncRuns(r.Context(), tid, cid, q)
	if err != nil {
		return err
	}
	return rawOK(w, raw)
}

func (m *Module) connectTenantWebhooks(w http.ResponseWriter, r *http.Request) error {
	c, err := m.connectOps()
	if err != nil {
		return err
	}
	cid, err := connectionParam(r)
	if err != nil {
		return err
	}
	q, err := opsQuery(r, "topic")
	if err != nil {
		return err
	}
	tid, err := m.tenantRead(r, "connect.webhook_inbox", cid.String())
	if err != nil {
		return err
	}
	raw, err := c.OpsWebhooks(r.Context(), tid, cid, q)
	if err != nil {
		return err
	}
	return rawOK(w, raw)
}

// DeadLetters are what a connection gave up on: dead webhooks (8 attempts) and dead connect jobs.
type DeadLetters struct {
	Webhooks json.RawMessage `json:"webhooks"` // page of webhook inbox rows with status dead
	Jobs     []jobs.Job      `json:"jobs"`     // dead connect.* jobs of this connection (newest first, at most 50)
	// Replay: connect.replay_webhook {inbox_id} for a webhook, POST /ops/v1/jobs/{id}/retry for a job.
	Replay map[string]string `json:"replay"`
}

func (m *Module) connectTenantDeadLetters(w http.ResponseWriter, r *http.Request) error {
	c, err := m.connectOps()
	if err != nil {
		return err
	}
	cid, err := connectionParam(r)
	if err != nil {
		return err
	}
	tid, err := m.tenantRead(r, "connect.dead_letters", cid.String())
	if err != nil {
		return err
	}
	hooks, err := c.OpsWebhooks(r.Context(), tid, cid, contracts.ConnectOpsQuery{Status: "dead", Limit: 50})
	if err != nil {
		return err
	}
	out := DeadLetters{Webhooks: hooks, Jobs: []jobs.Job{},
		Replay: map[string]string{"webhook": "POST /ops/v1/modules/connect/actions/connect.replay_webhook {tenant_id, input: {inbox_id}}",
			"job": "POST /ops/v1/jobs/{id}/retry"}}
	list, err := m.svc.d.Jobs.List(r.Context(), jobs.Filter{Status: "dead", Kind: "connect.", TenantID: &tid, Limit: 200})
	if err != nil {
		return err
	}
	for _, j := range list {
		var p struct {
			ConnectionID string `json:"connection_id"`
		}
		if json.Unmarshal(j.Payload, &p) == nil && p.ConnectionID == cid.String() {
			out.Jobs = append(out.Jobs, j)
			if len(out.Jobs) == 50 {
				break
			}
		}
	}
	return httpx.OK(w, out)
}

// MetaTenantView is one workspace's Meta state for ops.
type MetaTenantView struct {
	contracts.MetaConnectStatus
	// CatalogConnections are the workspace's meta_catalog connections (connect; disconnected included).
	CatalogConnections json.RawMessage `json:"catalog_connections"`
}

// maskID keeps the last 4 characters of an external id.
func maskID(s string) string {
	r := []rune(s)
	if len(r) <= 4 {
		return strings.Repeat("•", len(r))
	}
	return "••••" + string(r[len(r)-4:])
}

func (m *Module) connectTenantMeta(w http.ResponseWriter, r *http.Request) error {
	mc, err := ports.Get[contracts.MetaChannels](m.svc.d.Ports)
	if err != nil {
		return apperr.Unavailable("closer_unavailable", "the closer module is not available")
	}
	tid, err := m.tenantRead(r, "closer.meta_connect", "")
	if err != nil {
		return err
	}
	st, err := mc.MetaStatus(r.Context(), tid)
	if err != nil {
		return err
	}
	// the person behind a Facebook login is not ops' business: no name, a masked id
	for i := range st.Logins {
		if st.Logins[i].Kind == "facebook" {
			st.Logins[i].Name = ""
		}
		st.Logins[i].ExternalID = maskID(st.Logins[i].ExternalID)
	}
	v := MetaTenantView{MetaConnectStatus: st, CatalogConnections: json.RawMessage(`[]`)}
	if c, err := ports.Get[contracts.ConnectOps](m.svc.d.Ports); err == nil {
		raw, err := c.OpsConnections(r.Context(), tid, true)
		if err != nil {
			return err
		}
		var page struct {
			Data []map[string]any `json:"data"`
		}
		if json.Unmarshal(raw, &page) == nil {
			cat := []map[string]any{}
			for _, x := range page.Data {
				if x["platform"] == "meta_catalog" {
					cat = append(cat, x)
				}
			}
			v.CatalogConnections, _ = json.Marshal(cat)
		}
	}
	return httpx.OK(w, v)
}

func (m *Module) tenantAPIKeys(w http.ResponseWriter, r *http.Request) error {
	d, err := ports.Get[contracts.APIKeyDirectory](m.svc.d.Ports)
	if err != nil {
		return apperr.Unavailable("identity_unavailable", "the identity module is not available")
	}
	tid, err := m.tenantRead(r, "identity.api_keys", "")
	if err != nil {
		return err
	}
	keys, err := d.WorkspaceAPIKeys(r.Context(), tid)
	return httpx.Reply(w, httpx.ListOf(keys), err)
}
