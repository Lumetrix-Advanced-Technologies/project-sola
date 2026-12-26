package shield

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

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
