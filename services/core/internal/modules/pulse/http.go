package pulse

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/settings"
)

// routes mounts /v1/pulse (authenticated, tenant from the credential, module guard applied by the platform).
func (m *Module) routes(r chi.Router) {
	read := httpx.Require(PermRead)
	manage := httpx.Require(PermSettingsManage)
	r.With(read).Get("/overview", httpx.H(m.overview))
	r.With(read).Get("/campaigns", httpx.H(m.campaigns))
	r.With(read).Get("/campaigns/{id}", httpx.H(m.campaign))
	r.With(read).Get("/funnel", httpx.H(m.funnel))
	r.With(read).Get("/channels", httpx.H(m.channels))
	r.With(read).Get("/orders", httpx.H(m.orders))
	r.With(read).Get("/orders/{id}/economics", httpx.H(m.orderEconomics))
	r.With(read).Get("/alerts", httpx.H(m.alerts))
	r.With(read).Get("/ad-accounts", httpx.H(m.adAccounts))
	r.With(read).Get("/sync-runs", httpx.H(m.syncRuns))
	r.With(read).Get("/settings", httpx.H(m.getSettings))
	r.With(manage).Post("/ad-accounts", httpx.H(m.connectAccount))
	r.With(manage).Post("/ad-accounts/{id}/sync", httpx.H(m.syncAccountNow))
	r.With(manage).Delete("/ad-accounts/{id}", httpx.H(m.disconnectAccount))
	r.With(manage).Put("/settings", httpx.H(m.putSettings))
}

// rangeOf reads ?from&to as days of the workspace's own zone (BUG-1043).
func (m *Module) rangeOf(r *http.Request, tid uuid.UUID) (DateRange, error) {
	loc, err := m.svc.dayZone(r.Context(), tid)
	if err != nil {
		return DateRange{}, err
	}
	q := r.URL.Query()
	return ParseRange(q.Get("from"), q.Get("to"), m.d.Clock.Now(), loc)
}

func (m *Module) requireProfit(r *http.Request, tid uuid.UUID) error {
	if !m.svc.profitEnabled(r.Context(), tid) {
		return apperr.Forbidden("feature_disabled", "the profit dashboard is turned off for this workspace (flag pulse.profit_dashboard)")
	}
	return nil
}

// GET /overview?from&to&branch_id — KPI tiles with the previous period and the daily series (branch_id: one branch's).
func (m *Module) overview(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	rg, err := m.rangeOf(r, tid)
	if err != nil {
		return err
	}
	branch, err := httpx.QueryUUID(r, "branch_id")
	if err != nil {
		return err
	}
	v, err := m.svc.Overview(r.Context(), tid, rg, branch)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// GET /campaigns?from&to — spend, funnel, ROAS and profit per campaign.
func (m *Module) campaigns(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	rg, err := m.rangeOf(r, tid)
	if err != nil {
		return err
	}
	v, err := m.svc.Campaigns(r.Context(), tid, rg)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// GET /campaigns/{id}?from&to — ads and daily series of one campaign.
func (m *Module) campaign(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	rg, err := m.rangeOf(r, tid)
	if err != nil {
		return err
	}
	v, err := m.svc.CampaignDetail(r.Context(), tid, id, rg)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// GET /funnel?from&to — conversations → carts → orders → confirmed → … → delivered.
func (m *Module) funnel(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	rg, err := m.rangeOf(r, tid)
	if err != nil {
		return err
	}
	v, err := m.svc.Funnel(r.Context(), tid, rg)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// GET /channels?from&to — orders, delivery rate and profit per sales channel.
func (m *Module) channels(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	rg, err := m.rangeOf(r, tid)
	if err != nil {
		return err
	}
	v, err := m.svc.Channels(r.Context(), tid, rg)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// GET /orders?from&to&status&channel&campaign_id&branch_id — order economics list (profit flag required).
func (m *Module) orders(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	if err := m.requireProfit(r, tid); err != nil {
		return err
	}
	rg, err := m.rangeOf(r, tid)
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	campaign, err := httpx.QueryUUID(r, "campaign_id")
	if err != nil {
		return err
	}
	branch, err := httpx.QueryUUID(r, "branch_id")
	if err != nil {
		return err
	}
	var after struct {
		At time.Time `json:"a"`
		ID uuid.UUID `json:"i"`
	}
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	f := OrderFilter{Range: rg, Status: r.URL.Query().Get("status"), Channel: r.URL.Query().Get("channel"), CampaignID: campaign, BranchID: branch,
		Limit: limit + 1}
	if has {
		f.After = &struct {
			At time.Time
			ID uuid.UUID
		}{after.At, after.ID}
	}
	rows, err := m.svc.Orders(r.Context(), tid, f)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(o OrderRow) any { return map[string]any{"a": o.CreatedAt, "i": o.OrderID} }))
}

// GET /orders/{id}/economics — the profit waterfall of one order.
func (m *Module) orderEconomics(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	if err := m.requireProfit(r, tid); err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	v, err := m.svc.OrderEconomics(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// GET /alerts — raised alerts, newest first.
func (m *Module) alerts(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	var out []Alert
	if err := m.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgxTx) error {
		var err error
		out, err = m.svc.st.alerts(r.Context(), tx, min(max(limit, 1), 200))
		return err
	}); err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

// GET /ad-accounts — connected accounts with their sync state.
func (m *Module) adAccounts(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var out []adAccountView
	if err := m.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgxTx) error {
		list, err := m.svc.st.adAccounts(r.Context(), tx)
		if err != nil {
			return err
		}
		for _, a := range list {
			out = append(out, viewOf(a))
		}
		return nil
	}); err != nil {
		return err
	}
	if out == nil {
		out = []adAccountView{}
	}
	return httpx.OK(w, map[string]any{"data": out})
}

// adAccountView adds the synced-through date to the account.
type adAccountView struct {
	AdAccount
	SyncedThrough *string `json:"synced_through"`
}

func viewOf(a AdAccount) adAccountView {
	v := adAccountView{AdAccount: a}
	if a.SyncedThrough != nil {
		d := a.SyncedThrough.Format("2006-01-02")
		v.SyncedThrough = &d
	}
	return v
}

// GET /sync-runs — recent ads sync attempts.
func (m *Module) syncRuns(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var out []syncRun
	if err := m.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgxTx) error {
		var err error
		out, err = m.svc.st.syncRuns(r.Context(), tx, 50)
		return err
	}); err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

// POST /ad-accounts {external_id, name?, access_token?} — connect a Meta ad account.
func (m *Module) connectAccount(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in ConnectInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	a, err := m.svc.ConnectAccount(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, viewOf(a))
}

// POST /ad-accounts/{id}/sync — sync one account now (synchronous).
func (m *Module) syncAccountNow(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	if !m.svc.adsEnabled(r.Context(), tid) {
		return apperr.Unprocessable("feature_disabled", "ads sync is turned off for this workspace (flag pulse.ads_sync)")
	}
	days, err := httpx.QueryInt(r, "days", 0)
	if err != nil {
		return err
	}
	res, err := m.svc.syncAll(r.Context(), tid, TriggerManual, &id, min(max(days, 0), 365))
	if err != nil {
		return err
	}
	return httpx.OK(w, res[0])
}

// DELETE /ad-accounts/{id} — stop syncing the account (history is kept).
func (m *Module) disconnectAccount(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	a, err := m.svc.DisconnectAccount(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, viewOf(a))
}

// --- settings -----------------------------------------------------------------------------------

type settingsResponse struct {
	Settings         map[string]any  `json:"settings"`
	SecretsSet       map[string]bool `json:"secrets_set"`
	OverriddenKeys   []string        `json:"overridden_keys"`
	IntegrationsMode string          `json:"integrations_mode"`
}

// tenantReadOnly are settings only operators may change (a tenant must not point the server at another host).
var tenantReadOnly = []string{"meta_graph_api_base"}

func (m *Module) settingsView(r *http.Request, tid uuid.UUID) (settingsResponse, error) {
	eff, err := m.d.Settings.Effective(r.Context(), tid, ModuleID)
	if err != nil {
		return settingsResponse{}, err
	}
	layer, err := m.d.Settings.Get(r.Context(), &tid, ModuleID)
	if err != nil {
		return settingsResponse{}, err
	}
	set := map[string]bool{}
	for _, k := range secretKeys {
		s, _ := eff[k].(string)
		set[k] = s != ""
	}
	set[platformMetaSecretKey] = m.d.Integr != nil && m.d.Integr.Configured(config.ProviderMeta) // the environment's, D-1676
	keys := make([]string, 0, len(layer))
	for k := range layer {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return settingsResponse{Settings: maskSettings(eff), SecretsSet: set, OverriddenKeys: keys, IntegrationsMode: m.d.Integr.Mode()}, nil
}

// GET /settings — effective settings, secrets masked.
func (m *Module) getSettings(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.settingsView(r, tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// PUT /settings — merge a partial update into the tenant's overrides. A masked secret ("••••1234") sent back
// unchanged keeps the stored value; an empty string clears it; null removes the tenant override of a key.
func (m *Module) putSettings(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var patch map[string]any
	if err := httpx.Decode(r, &patch); err != nil {
		return err
	}
	if len(patch) == 0 {
		return apperr.Invalid("empty update", apperr.Field("body", "required", "send at least one setting"))
	}
	for _, k := range tenantReadOnly {
		if _, ok := patch[k]; ok {
			return apperr.Forbidden("setting_operator_only", k+" can only be changed by the platform operator")
		}
	}
	ctx := r.Context()
	layer, err := m.d.Settings.Get(ctx, &tid, ModuleID)
	if err != nil {
		return err
	}
	for _, k := range secretKeys {
		if s, ok := patch[k].(string); ok && strings.HasPrefix(s, "•") {
			delete(patch, k) // unchanged masked value echoed back
		}
	}
	next := settings.DeepMerge(layer, patch)
	for k, v := range patch { // DeepMerge keeps nulls only as removals at read time; store them as explicit nulls
		if v == nil {
			delete(next, k)
		}
	}
	// validate the whole effective configuration (schema runs again inside Set)
	eff, err := m.d.Settings.Effective(ctx, tid, ModuleID)
	if err != nil {
		return err
	}
	for k := range layer {
		delete(eff, k)
	}
	var cfg Settings
	b, _ := json.Marshal(settings.DeepMerge(eff, next))
	if err := json.Unmarshal(b, &cfg); err != nil {
		return apperr.Invalid("invalid settings: " + err.Error())
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	actor := audit.ActorFrom(ctx)
	if _, err := m.d.Settings.Set(ctx, &tid, ModuleID, next, actor.String()); err != nil {
		return err
	}
	keys := make([]string, 0, len(patch))
	for k := range patch {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if err := m.d.Audit.RecordStandalone(ctx, audit.Entry{TenantID: &tid, Action: "pulse.settings.updated", Resource: "pulse.settings",
		ResourceID: tid.String(), After: map[string]any{"keys": keys}}); err != nil { // never the values: they may be secrets
		return err
	}
	if len(cfg.AdAccountIDs) > 0 {
		cfg2, err := m.svc.settings(ctx, tid)
		if err == nil {
			m.svc.ensureAdsSync(ctx, tid, cfg2)
		}
	}
	v, err := m.settingsView(r, tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}
