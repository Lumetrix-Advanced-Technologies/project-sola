package shield

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/settings"
)

// routes mounts /v1/shield (every route behind a manifest permission).
func (m *Module) routes(r chi.Router) {
	read := r.With(httpx.Require(PermRead))
	read.Post("/simulate", httpx.H(m.simulate))
	read.Get("/assessments", httpx.H(m.listAssessments))
	read.Get("/assessments/{id}", httpx.H(m.getAssessment))
	read.Get("/orders/{order_id}", httpx.H(m.getOrderView))
	read.Get("/verifications", httpx.H(m.listVerifications))
	read.Get("/voice-calls", httpx.H(m.listCalls))
	read.Get("/voice-calls/{id}", httpx.H(m.getCall))
	read.Get("/advance-payments", httpx.H(m.listAdvances))
	read.Get("/advance-payments/{id}", httpx.H(m.getAdvance))
	read.Get("/shipments", httpx.H(m.listShipments))
	read.Get("/shipments/{id}", httpx.H(m.getShipment))
	read.Get("/blacklist", httpx.H(m.listReports))
	read.Get("/stats", httpx.H(m.getStats))
	read.Get("/calibration", httpx.H(m.getCalibration))
	read.Get("/settings", httpx.H(m.getSettings))
	read.Get("/compliance", httpx.H(m.getCompliance))
	read.Get("/network-notice", httpx.H(m.getNetworkNotice))
	read.Get("/orders/{order_id}/call-script", httpx.H(m.getCallScript))

	r.With(httpx.Require(PermOverride)).Post("/orders/{order_id}/override", httpx.H(m.overrideOrder))
	r.With(httpx.Require(PermOverride)).Post("/advance-payments/{id}/refund", httpx.H(m.refund))
	r.With(httpx.Require(PermOverride)).Post("/advance-payments/{id}/record-refund", httpx.H(m.recordRefund))
	r.With(httpx.Require(PermVerification)).Post("/orders/{order_id}/reassess", httpx.H(m.reassessOrder))
	r.With(httpx.Require(PermVerification)).Post("/orders/{order_id}/retry-call", httpx.H(m.retryOrderCall))
	r.With(httpx.Require(PermVerification)).Post("/voice-calls/{id}/retry", httpx.H(m.retryCall))
	r.With(httpx.Require(PermVerification)).Post("/orders/{order_id}/manual-call", httpx.H(m.markCalled))

	disp := r.With(httpx.Require(PermDispatch))
	disp.Post("/shipments", httpx.H(m.bookShipment))
	disp.Post("/shipments/{id}/cancel", httpx.H(m.cancelShipment))
	disp.Post("/shipments/{id}/refresh", httpx.H(m.refreshShipment))
	disp.Post("/settlements", httpx.H(m.recordSettlement))

	bl := r.With(httpx.Require(PermBlacklist))
	bl.Post("/blacklist", httpx.H(m.reportCustomer))
	bl.Post("/blacklist/{id}/withdraw", httpx.H(m.withdrawReport))

	r.With(httpx.Require(PermSettings)).Put("/settings", httpx.H(m.putSettings))
}

func tenantOf(r *http.Request) (uuid.UUID, error) { return httpx.TenantID(r.Context()) }

// pageCursor is the keyset cursor of every list.
type pageCursor struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

func pageArgs(r *http.Request) (int, *time.Time, uuid.UUID, error) {
	limit, c, err := httpx.PageAfter[pageCursor](r)
	if err != nil || c == nil {
		return limit, nil, uuid.Nil, err
	}
	return limit, &c.At, c.ID, nil
}

func cursorOf(at time.Time, id uuid.UUID) pageCursor { return pageCursor{At: at, ID: id} }

// queryTime parses a window bound: an RFC 3339 instant as given, or a calendar day (YYYY-MM-DD) in
// the tenant's time zone (merchants think in Dhaka days, not UTC ones). A day is inclusive: as a
// lower bound it is the local midnight that starts it, as an upper bound (endOfDay) the one that ends it.
func queryTime(r *http.Request, name string, loc *time.Location, endOfDay bool) (*time.Time, error) {
	v := strings.TrimSpace(r.URL.Query().Get(name))
	if v == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		d, derr := time.ParseInLocation("2006-01-02", v, loc)
		if derr != nil {
			return nil, apperr.Invalid("invalid query", apperr.Field(name, "invalid", "RFC 3339 timestamp or YYYY-MM-DD expected"))
		}
		if endOfDay {
			d = d.AddDate(0, 0, 1)
		}
		d = d.UTC()
		return &d, nil
	}
	return &t, nil
}

// tenantLocation is the tenant's time zone for date filters (Asia/Dhaka when unset or invalid;
// read without the cross-field validation so a list never fails on unrelated settings).
func (m *Module) tenantLocation(r *http.Request) *time.Location {
	cfg := struct {
		Timezone string `json:"timezone"`
	}{}
	if tid, err := tenantOf(r); err == nil {
		_ = m.svc.d.Settings.Decode(r.Context(), tid, ModuleID, &cfg)
	}
	// time.LoadLocation("") is UTC: an empty zone must mean the default, not UTC
	return Settings{Timezone: orDefault(strings.TrimSpace(cfg.Timezone), "Asia/Dhaka")}.Location()
}

// branches is the caller's branch narrowing for shield's lists (BUG-1460): nil for an unscoped caller (every row),
// else the scope's branches; a row without a branch is never in a narrowed list.
func branches(r *http.Request) []uuid.UUID {
	s := httpx.BranchScopeFrom(r.Context())
	if s.Unscoped() {
		return nil
	}
	return append([]uuid.UUID{}, s.IDs()...)
}

// checkOrderBranch refuses a branch-scoped caller one order's shield rows unless the order is of one of their
// branches (403 branch_forbidden, as sales answers; BUG-1460). The branch is the one shield's rows carry; when none
// carries one (an order shield never assessed, such as a prepaid order booked through dispatch, or rows from before
// 0047 not yet labelled) it is asked of sales as the caller (contracts.Orders, which applies the caller's scope), so a
// branch manager still opens their own branch's order (BUG-1460 review). An order sales does not hold either is
// refused. It runs in its own read transaction and reads sales outside it, like the labelling pass (branch.go).
func (m *Module) checkOrderBranch(r *http.Request, orderID uuid.UUID) error {
	ctx := r.Context()
	scope := httpx.BranchScopeFrom(ctx)
	if scope.Unscoped() {
		return nil
	}
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	b, err := db.TenantRead(ctx, m.svc.d.DB, tid, func(tx pgx.Tx) (*uuid.UUID, error) {
		return m.svc.st.orderBranch(ctx, tx, orderID)
	})
	if err != nil {
		return err
	}
	if b != nil {
		return scope.Check(*b)
	}
	if orderID == uuid.Nil {
		return scope.Check(uuid.Nil)
	}
	o, err := m.svc.orderOf(ctx, tid, orderID)
	switch {
	case apperr.IsNotFound(err):
		return scope.Check(uuid.Nil) // fails closed: no branch is known for it
	case err != nil:
		return err // branch_forbidden from sales, or sales unavailable
	}
	return scope.Check(*rowBranch(tid, &o.BranchID))
}

// readAs runs fn in a read transaction of the caller's tenant, which it reads first (after whatever the handler read
// before it).
func readAs[T any](m *Module, r *http.Request, fn func(ctx context.Context, tx pgx.Tx) (T, error)) (T, error) {
	tid, err := tenantOf(r)
	if err != nil {
		var zero T
		return zero, err
	}
	ctx := r.Context()
	return db.TenantRead(ctx, m.svc.d.DB, tid, func(tx pgx.Tx) (T, error) { return fn(ctx, tx) })
}

// --- assessments -----------------------------------------------------------------------------

func (m *Module) simulate(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusOK, m.svc.simulate)
}

func (m *Module) listAssessments(w http.ResponseWriter, r *http.Request) error {
	limit, at, id, err := pageArgs(r)
	if err != nil {
		return err
	}
	f := assessmentFilter{AfterAt: at, AfterID: id, Limit: limit + 1, Decision: r.URL.Query().Get("decision"), Basis: r.URL.Query().Get("basis")}
	if f.OrderID, err = httpx.QueryUUID(r, "order_id"); err != nil {
		return err
	}
	if v := r.URL.Query().Get("min_score"); v != "" {
		n, err := httpx.QueryInt(r, "min_score", 0)
		if err != nil {
			return err
		}
		f.MinScore = &n
	}
	if v := r.URL.Query().Get("max_score"); v != "" {
		n, err := httpx.QueryInt(r, "max_score", 100)
		if err != nil {
			return err
		}
		f.MaxScore = &n
	}
	loc := m.tenantLocation(r)
	if f.From, err = queryTime(r, "from", loc, false); err != nil {
		return err
	}
	if f.To, err = queryTime(r, "to", loc, true); err != nil {
		return err
	}
	f.Branches = branches(r)
	rows, err := readAs(m, r, func(ctx context.Context, tx pgx.Tx) ([]Assessment, error) {
		return m.svc.st.listAssessments(ctx, tx, f)
	})
	return httpx.ReplyPage(w, rows, limit, err, func(a Assessment) pageCursor { return cursorOf(a.CreatedAt, a.ID) })
}

func (m *Module) getAssessment(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	a, err := readAs(m, r, func(ctx context.Context, tx pgx.Tx) (Assessment, error) { return m.svc.st.assessment(ctx, tx, id) })
	if err != nil {
		return err
	}
	return httpx.Reply(w, a, m.checkOrderBranch(r, a.OrderID))
}

// OrderView is everything shield knows about one order (console order panel).
type OrderView struct {
	OrderID      uuid.UUID        `json:"order_id"`
	Assessment   *Assessment      `json:"assessment"`
	History      []Assessment     `json:"assessments"`
	Verification *Verification    `json:"verification"`
	Calls        []VoiceCall      `json:"voice_calls"`
	Advances     []AdvancePayment `json:"advance_payments"`
	Shipments    []Shipment       `json:"shipments"`
}

func (m *Module) getOrderView(w http.ResponseWriter, r *http.Request) error {
	oid, err := httpx.URLParamUUID(r, "order_id")
	if err != nil {
		return err
	}
	if err := m.checkOrderBranch(r, oid); err != nil {
		return err
	}
	out, err := readAs(m, r, func(ctx context.Context, tx pgx.Tx) (OrderView, error) {
		out := OrderView{OrderID: oid}
		var err error
		if out.History, err = m.svc.st.listAssessments(ctx, tx, assessmentFilter{OrderID: &oid, Limit: 20}); err != nil {
			return out, err
		}
		if len(out.History) > 0 {
			out.Assessment = &out.History[0]
		}
		if v, err := m.svc.st.verification(ctx, tx, oid, false); err == nil {
			out.Verification = &v
		} else if !apperr.IsNotFound(err) {
			return out, err
		}
		if out.Calls, err = m.svc.st.listCalls(ctx, tx, &oid, "", nil, nil, uuid.Nil, 50); err != nil {
			return out, err
		}
		if out.Advances, err = m.svc.st.listAdvances(ctx, tx, &oid, "", nil, nil, uuid.Nil, 50); err != nil {
			return out, err
		}
		out.Shipments, err = m.svc.st.listShipments(ctx, tx, shipmentFilter{OrderID: &oid, Limit: 20})
		return out, err
	})
	if err != nil {
		return err
	}
	if out.Assessment == nil && out.Verification == nil && len(out.Shipments) == 0 {
		return apperr.NotFound("shield record for order", oid)
	}
	if tid, err := tenantOf(r); err == nil {
		m.svc.decorateAdvances(r.Context(), tid, out.Advances)
	}
	return httpx.OK(w, out)
}

func (m *Module) overrideOrder(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	oid, err := httpx.URLParamUUID(r, "order_id")
	if err != nil {
		return err
	}
	var in OverrideInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.override(r.Context(), tid, oid, in)
	return httpx.Reply(w, v, err)
}

func (m *Module) reassessOrder(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	oid, err := httpx.URLParamUUID(r, "order_id")
	if err != nil {
		return err
	}
	a, err := m.svc.reassess(r.Context(), tid, oid, "reassess")
	return httpx.Reply(w, a, err)
}

// --- verifications & calls -------------------------------------------------------------------

func (m *Module) listVerifications(w http.ResponseWriter, r *http.Request) error {
	limit, at, id, err := pageArgs(r)
	if err != nil {
		return err
	}
	var states []string
	if s := strings.TrimSpace(r.URL.Query().Get("state")); s != "" {
		states = strings.Split(s, ",")
	}
	var total int64
	scope := branches(r) // BUG-1460: a branch-scoped caller's rows only, and their count
	rows, err := readAs(m, r, func(ctx context.Context, tx pgx.Tx) ([]Verification, error) {
		rows, err := m.svc.st.listVerifications(ctx, tx, states, scope, at, id, limit+1)
		if err != nil {
			return nil, err
		}
		// the exact count of the filter (e.g. ?state=manual_review for the review queue badge), whatever the page
		if states == nil {
			states = []string{}
		}
		return rows, tx.QueryRow(ctx, `SELECT count(*) FROM shield.verifications WHERE (cardinality($1::text[]) = 0 OR state = ANY($1))
			AND ($2::uuid[] IS NULL OR branch_id = ANY($2))`, states, scope).Scan(&total)
	})
	if err != nil {
		return err
	}
	pg := httpx.NewPage(rows, limit, func(v Verification) any { return cursorOf(v.UpdatedAt, v.ID) })
	data := pg.Data
	if data == nil {
		data = []Verification{}
	}
	var next *string
	if pg.NextCursor != "" {
		next = &pg.NextCursor
	}
	if r.URL.Query().Get("include") == "call" { // the manual call queue: each waiting row's number, normalised here
		tid, err := tenantOf(r)
		if err != nil {
			return err
		}
		return httpx.OK(w, map[string]any{"data": m.svc.withCallNumbers(r.Context(), tid, data), "next_cursor": next, "total": total})
	}
	return httpx.OK(w, map[string]any{"data": data, "next_cursor": next, "total": total})
}

func (m *Module) listCalls(w http.ResponseWriter, r *http.Request) error {
	limit, at, id, err := pageArgs(r)
	if err != nil {
		return err
	}
	oid, err := httpx.QueryUUID(r, "order_id")
	if err != nil {
		return err
	}
	rows, err := readAs(m, r, func(ctx context.Context, tx pgx.Tx) ([]VoiceCall, error) {
		return m.svc.st.listCalls(ctx, tx, oid, r.URL.Query().Get("status"), branches(r), at, id, limit+1)
	})
	return httpx.ReplyPage(w, rows, limit, err, func(c VoiceCall) pageCursor { return cursorOf(c.CreatedAt, c.ID) })
}

func (m *Module) getCall(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	c, err := readAs(m, r, func(ctx context.Context, tx pgx.Tx) (VoiceCall, error) { return m.svc.st.call(ctx, tx, id, false) })
	if err != nil {
		return err
	}
	return httpx.Reply(w, c, m.checkOrderBranch(r, c.OrderID))
}

func (m *Module) retryCall(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	c, err := readAs(m, r, func(ctx context.Context, tx pgx.Tx) (VoiceCall, error) { return m.svc.st.call(ctx, tx, id, false) })
	if err != nil {
		return err
	}
	v, err := m.svc.retryCall(r.Context(), tid, c.OrderID)
	return httpx.Reply(w, v, err)
}

func (m *Module) retryOrderCall(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	oid, err := httpx.URLParamUUID(r, "order_id")
	if err != nil {
		return err
	}
	v, err := m.svc.retryCall(r.Context(), tid, oid)
	return httpx.Reply(w, v, err)
}

// --- stats & settings ------------------------------------------------------------------------

func (m *Module) getStats(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	// workspace-wide counts (refusal rates, calls, parcels, advance fees, the network's figures): no branch form
	// (BUG-1502; security.md §3.3)
	if err := httpx.BranchScopeFrom(r.Context()).RequireUnscoped("the shield dashboard"); err != nil {
		return err
	}
	to := m.svc.now().Add(time.Second) // half-open window [from, to) that includes "now"
	from := to.AddDate(0, 0, -30)
	loc := m.tenantLocation(r)
	if t, err := queryTime(r, "from", loc, false); err != nil {
		return err
	} else if t != nil {
		from = *t
	}
	if t, err := queryTime(r, "to", loc, true); err != nil {
		return err
	} else if t != nil {
		to = *t
	}
	if !from.Before(to) {
		return apperr.Invalid("invalid window", apperr.Field("from", "invalid", "from must be before to"))
	}
	st, err := m.svc.stats(r.Context(), tid, from, to)
	return httpx.Reply(w, st, err)
}

// settingsView is the tenant's effective shield settings with secrets masked.
type settingsView struct {
	Settings    map[string]any               `json:"settings"`
	Credentials map[string]map[string]string `json:"credentials"`
	Overrides   []string                     `json:"overridden_keys"`
}

func (m *Module) settingsView(ctx context.Context, tid uuid.UUID) (settingsView, error) {
	eff, err := m.svc.d.Settings.Effective(ctx, tid, ModuleID)
	if err != nil {
		return settingsView{}, err
	}
	var cfg Settings
	b, _ := json.Marshal(eff)
	_ = json.Unmarshal(b, &cfg)
	delete(eff, "credentials")
	layer, err := m.svc.d.Settings.Get(ctx, &tid, ModuleID)
	if err != nil {
		return settingsView{}, err
	}
	keys := []string{}
	for k := range layer {
		keys = append(keys, k)
	}
	return settingsView{Settings: eff, Credentials: maskedCredentials(cfg.Credentials), Overrides: keys}, nil
}

func (m *Module) getSettings(w http.ResponseWriter, r *http.Request) error {
	return httpx.Call(w, r, m.settingsView)
}

// putSettings merges a partial update into the tenant's settings layer. Masked secrets ("••••…")
// sent back unchanged keep the stored value; null removes a tenant override.
func (m *Module) putSettings(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	var patch map[string]any
	if err := httpx.Decode(r, &patch); err != nil {
		return err
	}
	ctx := r.Context()
	layer, err := m.svc.d.Settings.Get(ctx, &tid, ModuleID)
	if err != nil {
		return err
	}
	current, err := m.svc.d.Settings.Effective(ctx, tid, ModuleID)
	if err != nil {
		return err
	}
	if err := checkOperatorOnly(patch, current); err != nil {
		return err
	}
	if creds, ok := patch["credentials"].(map[string]any); ok {
		old, _ := layer["credentials"].(map[string]any)
		for prov, kv := range creds {
			m2, ok := kv.(map[string]any)
			if !ok {
				continue
			}
			oldProv, _ := old[prov].(map[string]any)
			for k, v := range m2 {
				if s, ok := v.(string); ok && strings.HasPrefix(s, "•") {
					if ov, ok := oldProv[k]; ok {
						m2[k] = ov
					} else {
						delete(m2, k)
					}
				}
			}
		}
	}
	next := settings.DeepMerge(layer, patch)
	eff, err := m.svc.d.Settings.Effective(ctx, tid, ModuleID)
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
	// country-locked bounds (Bangladesh: DCOG 2021 refund deadlines and the not-ready-to-ship cap; compliance.go)
	if err := cfg.ValidateForCountry(m.svc.countryOf(ctx, tid)); err != nil {
		return err
	}
	prev, prevErr := m.svc.settings(ctx, tid)
	actor := audit.ActorFrom(ctx)
	if _, err := m.svc.d.Settings.Set(ctx, &tid, ModuleID, next, actor.String()); err != nil {
		return err
	}
	// less may now be taken in advance for goods not ready to ship: the advances already requested are re-checked,
	// not only those created from now on (BUG-1014); should this fail, the pay page and the request and reminder jobs
	// still re-check each one before it is paid or sent (BUG-1011)
	if prevErr != nil || tightensNotReadyCap(prev, cfg) {
		if err := m.svc.enqueueAdvanceRecheck(ctx, tid); err != nil {
			m.svc.d.Log.Warn("shield: open advances not re-checked after the cap changed", "tenant", tid, "err", err)
		}
	}
	keys := make([]string, 0, len(patch))
	for k := range patch {
		keys = append(keys, k)
	}
	if err := m.svc.d.Audit.RecordStandalone(ctx, audit.Entry{TenantID: &tid, Action: "shield.settings.updated", Resource: "shield.settings",
		ResourceID: tid.String(), After: map[string]any{"keys": keys}}); err != nil {
		return err
	}
	v, err := m.settingsView(ctx, tid)
	return httpx.Reply(w, v, err)
}

// checkOperatorOnly rejects merchant writes of the URLs owletly-core calls or hands to providers:
// webhook_base_url and every credentials.<provider>.base_url. A merchant choosing them would make
// the server send requests (with credentials) to any host — SSRF (security.md §4: "base URLs from
// configuration, never from request data"; pulse D-194). The operator sets them in the ops console
// (global or tenant layer). Sending the current value back unchanged (a settings form) and null
// (drop a tenant override) are allowed.
func checkOperatorOnly(patch, current map[string]any) error {
	deny := func(key string) error {
		return apperr.Forbidden("setting_operator_only", key+" can only be changed by the platform operator")
	}
	same := func(a, b any) bool { // never compare arbitrary JSON with == (maps panic)
		as, ok1 := a.(string)
		bs, ok2 := b.(string)
		return ok1 && ok2 && as == bs
	}
	if v, ok := patch["webhook_base_url"]; ok && v != nil && !same(v, current["webhook_base_url"]) {
		return deny("webhook_base_url")
	}
	creds, _ := patch["credentials"].(map[string]any)
	curCreds, _ := current["credentials"].(map[string]any)
	for prov, kv := range creds {
		m, _ := kv.(map[string]any)
		curProv, _ := curCreds[prov].(map[string]any)
		if v, ok := m["base_url"]; ok && v != nil && !same(v, curProv["base_url"]) {
			return deny("credentials." + prov + ".base_url")
		}
	}
	return nil
}

var _ = contracts.LinkAdvanceFee
