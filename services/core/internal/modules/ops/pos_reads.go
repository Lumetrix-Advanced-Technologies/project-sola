package ops

// owlERP POS in the control plane (public beta B5): the POS day of a workspace on the ops tenant page. ops computes
// nothing: pos answers through contracts.POSDays (the sessions opened on a date, per branch: whether the till's cash
// plus the recorded wallet and card receipts equal the sales less the refunds, and which receipts the merchant's own
// statement confirmed in books). Counter payments are record-only (D-587, D-1679): the view moves no money. A read of
// one workspace's figures is audited as ops.tenant_data.viewed with the operator's access reason, which is required.
//
//	GET /tenants/{tid}/pos/day?date=YYYY-MM-DD&branch_id=&reason=   (audited; date default: today in the workspace's zone)

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

func (m *Module) posRoutes(r chi.Router) {
	r.With(httpx.Require(PermTenantRead)).Get("/tenants/{tid}/pos/day", httpx.H(m.tenantPOSDay))
}

func (m *Module) tenantPOSDay(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantID(r)
	if err != nil {
		return err
	}
	if len([]rune(strings.Join(strings.Fields(readReason(r)), " "))) < 3 {
		return apperr.Invalid("reason required", apperr.Field("reason", "required",
			"say why you open this workspace's POS figures (?reason= or X-Ops-Reason, 3-500 characters, ideally the ticket or incident code)"))
	}
	branch, err := httpx.QueryUUID(r, "branch_id")
	if err != nil {
		return err
	}
	date := strings.TrimSpace(r.URL.Query().Get("date"))
	p, err := ports.Get[contracts.POSDays](m.svc.d.Ports)
	if err != nil {
		return apperr.Unavailable("pos_unavailable", "the owlERP POS module is not available")
	}
	if err := m.svc.inReadTx(r.Context(), func(tx pgx.Tx) error { return m.svc.requireTenant(r.Context(), tx, &tid) }); err != nil {
		return err
	}
	out, err := p.POSDay(r.Context(), tid, date, branch)
	if err != nil {
		return err
	}
	if err := m.svc.viewedTenantData(r.Context(), tid, "pos.day", out.Date, readReason(r)); err != nil {
		return err
	}
	return httpx.OK(w, out)
}
