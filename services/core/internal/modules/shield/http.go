package shield

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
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

// --- advance payments ------------------------------------------------------------------------

func (m *Module) listAdvances(w http.ResponseWriter, r *http.Request) error {
	limit, at, id, err := pageArgs(r)
	if err != nil {
		return err
	}
	oid, err := httpx.QueryUUID(r, "order_id")
	if err != nil {
		return err
	}
	rows, err := readAs(m, r, func(ctx context.Context, tx pgx.Tx) ([]AdvancePayment, error) {
		return m.svc.st.listAdvances(ctx, tx, oid, r.URL.Query().Get("status"), branches(r), at, id, limit+1)
	})
	if err != nil {
		return err
	}
	if tid, err := tenantOf(r); err == nil {
		m.svc.decorateAdvances(r.Context(), tid, rows)
	}
	return httpx.ReplyPage(w, rows, limit, nil, func(p AdvancePayment) pageCursor { return cursorOf(p.CreatedAt, p.ID) })
}

func (m *Module) getAdvance(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	p, err := readAs(m, r, func(ctx context.Context, tx pgx.Tx) (AdvancePayment, error) {
		return m.svc.st.advance(ctx, tx, id, false)
	})
	if err != nil {
		return err
	}
	if err := m.checkOrderBranch(r, p.OrderID); err != nil {
		return err
	}
	if tid, err := tenantOf(r); err == nil {
		p = m.decorated(r.Context(), tid, p)
	}
	return httpx.OK(w, p)
}

// decorated is one advance as every advance read answers it: refund_mode, and refund_outside for what a partial
// refund left or while money is still held (BUG-1021).
func (m *Module) decorated(ctx context.Context, tid uuid.UUID, p AdvancePayment) AdvancePayment {
	one := []AdvancePayment{p}
	m.svc.decorateAdvances(ctx, tid, one)
	return one[0]
}

func (m *Module) refund(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in RefundInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	p, err := m.svc.refundAdvance(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, m.decorated(r.Context(), tid, p))
}

// recordRefund records a refund the merchant made outside Owletly of an advance Owletly cannot refund (BUG-1021).
func (m *Module) recordRefund(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in RecordRefundInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	p, err := m.svc.recordOutsideRefund(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, m.decorated(r.Context(), tid, p))
}

// --- shipments -------------------------------------------------------------------------------

func (m *Module) listShipments(w http.ResponseWriter, r *http.Request) error {
	limit, at, id, err := pageArgs(r)
	if err != nil {
		return err
	}
	f := shipmentFilter{AfterAt: at, AfterID: id, Limit: limit + 1, Status: r.URL.Query().Get("status"), Courier: r.URL.Query().Get("courier")}
	if f.OrderID, err = httpx.QueryUUID(r, "order_id"); err != nil {
		return err
	}
	if v := r.URL.Query().Get("needs_attention"); v != "" {
		b, err := httpx.QueryBool(r, "needs_attention", false)
		if err != nil {
			return err
		}
		f.NeedsAttention = &b
	}
	rows, err := readAs(m, r, func(ctx context.Context, tx pgx.Tx) ([]Shipment, error) { return m.svc.st.listShipments(ctx, tx, f) })
	return httpx.ReplyPage(w, rows, limit, err, func(s Shipment) pageCursor { return cursorOf(s.CreatedAt, s.ID) })
}

func (m *Module) getShipment(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.getShipment)
}

func (m *Module) bookShipment(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, func(ctx context.Context, tid uuid.UUID, in BookInput) (Shipment, error) {
		if in.OrderID == uuid.Nil {
			return Shipment{}, apperr.Invalid("invalid booking", apperr.Field("order_id", "required", "order_id is required"))
		}
		return m.svc.bookParcel(ctx, tid, in, "manual")
	})
}

func (m *Module) cancelShipment(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if err := httpx.DecodeOptional(r, &in); err != nil {
		return err
	}
	s, err := m.svc.cancelShipment(r.Context(), tid, id, orDefault(strings.TrimSpace(in.Reason), "cancelled by merchant"))
	return httpx.Reply(w, s, err)
}

func (m *Module) refreshShipment(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.refreshShipment)
}

func (m *Module) recordSettlement(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusOK, m.svc.recordSettlement)
}

// --- blacklist -------------------------------------------------------------------------------

func (m *Module) listReports(w http.ResponseWriter, r *http.Request) error {
	limit, at, id, err := pageArgs(r)
	if err != nil {
		return err
	}
	rows, err := readAs(m, r, func(ctx context.Context, tx pgx.Tx) ([]BlacklistReport, error) {
		return m.svc.st.listReports(ctx, tx, r.URL.Query().Get("status"), m.svc.now(), at, id, limit+1)
	})
	return httpx.ReplyPage(w, rows, limit, err, func(b BlacklistReport) pageCursor { return cursorOf(b.CreatedAt, b.ID) })
}

func (m *Module) reportCustomer(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.report)
}

func (m *Module) withdrawReport(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, func(ctx context.Context, tid, id uuid.UUID) (BlacklistReport, error) {
		return m.svc.setReportStatus(ctx, tid, id, "withdraw")
	})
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

// --- public payment page ---------------------------------------------------------------------

// PublicRoutes mounts /public/v1/shield (advance-fee payment page).
func (m *Module) PublicRoutes(r chi.Router) {
	r.Get("/advance/{token}", httpx.H(m.publicAdvance))
	r.Post("/advance/{token}/pay", httpx.H(m.publicPay))
	r.Get("/advance/{token}/return", httpx.H(m.publicReturn))
}

// publicReturn is where payments' return page sends the payer back (?payment_attempt=&status=, a hint only): the
// attempt is read from payments (which pulled the provider first), applied, and the payer is redirected to the
// advance page with ?payment=paid|unallocated|failed|pending (or gets JSON).
func (m *Module) publicReturn(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	tid, adv, err := m.svc.resolveAdvanceToken(ctx, chi.URLParam(r, "token"))
	if err != nil {
		return err
	}
	if err := httpx.CheckModuleFor(ctx, tid); err != nil {
		return err
	}
	attemptID := uuid.Nil
	if raw := r.URL.Query().Get("payment_attempt"); raw != "" {
		if id, perr := uuid.Parse(raw); perr == nil {
			attemptID = id
		}
	}
	if attemptID == uuid.Nil && adv.PaymentAttemptID != nil {
		attemptID = *adv.PaymentAttemptID
	}
	if attemptID == uuid.Nil {
		return apperr.NotFound("payment", nil)
	}
	out, err := m.svc.confirmAttempt(ctx, tid, adv.OrderID, attemptID)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if out.ReturnURL != "" && !wantsJSON(r) {
		u, perr := url.Parse(out.ReturnURL)
		if perr == nil {
			qq := u.Query()
			qq.Set("payment", out.Status)
			u.RawQuery = qq.Encode()
			http.Redirect(w, r, u.String(), http.StatusFound)
			return nil
		}
	}
	return httpx.OK(w, map[string]string{"status": out.Status, "order_id": out.OrderID.String()})
}

// getCompliance answers GET /v1/shield/compliance: the advance-fee rules of the workspace's country with their
// sources, the settings that may conflict with them (warnings) and the counsel status (never legal advice).
func (m *Module) getCompliance(w http.ResponseWriter, r *http.Request) error {
	return httpx.Call(w, r, m.svc.compliance)
}

// publicAdvance is the advance's view: JSON for API clients and the checkout page, the shopper page for a browser
// on shield's own link (Accept: text/html; BUG-1136, advance_page.go).
func (m *Module) publicAdvance(w http.ResponseWriter, r *http.Request) error {
	token := chi.URLParam(r, "token")
	v, err := m.publicAdvanceView(r, token)
	if wantsHTML(r) {
		return m.renderAdvancePage(w, r, v, err)
	}
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) publicAdvanceView(r *http.Request, token string) (AdvanceView, error) {
	tid, adv, err := m.svc.resolveAdvanceToken(r.Context(), token)
	if err != nil {
		return AdvanceView{}, err
	}
	if err := httpx.CheckModuleFor(r.Context(), tid); err != nil {
		return AdvanceView{}, err
	}
	return m.svc.advanceView(r.Context(), tid, adv)
}

func (m *Module) publicPay(w http.ResponseWriter, r *http.Request) error {
	tid, adv, err := m.svc.resolveAdvanceToken(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		return err
	}
	if err := httpx.CheckModuleFor(r.Context(), tid); err != nil {
		return err
	}
	var in struct {
		Provider  string `json:"provider"`
		ReturnURL string `json:"return_url"`
	}
	if err := httpx.DecodeOptional(r, &in); err != nil {
		return err
	}
	if len(in.ReturnURL) > 1000 {
		return apperr.Invalid("invalid return_url", apperr.Field("return_url", "too_long", "at most 1000 characters"))
	}
	out, err := m.svc.startPayment(r.Context(), tid, adv, strings.ToLower(strings.TrimSpace(in.Provider)), in.ReturnURL)
	return httpx.Reply(w, out, err)
}

var _ = contracts.LinkAdvanceFee
