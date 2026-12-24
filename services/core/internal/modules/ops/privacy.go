package ops

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// The ops Privacy page (E7, 2026-12-23; kb/runbooks/privacy.md): the merchants' privacy requests as identity records
// them through contracts.PrivacyOps — every workspace closure (pending, scheduled, purging, done, cancelled, with the
// reason a purge is waiting) and the recent exports (never a link). The rows carry workspace and user ids only, so
// reading them is platform data (ops.tenant.read, no per-workspace read audit); cancelling a closure on the owner's
// request to privacy@ is ops.tenant.manage and identity audits it with the operator and the ticket. Phone erasures
// and contact erasures are module actions (shield.network_erase_phone, crm.anonymize_contact) run from the module
// pages; the console's merchant-facing erasure lives in crm.
//
//	GET  /ops/v1/privacy/closures?status=scheduled,purging&limit=
//	GET  /ops/v1/privacy/exports?limit=
//	POST /ops/v1/privacy/closures/{wid}/cancel   {reason}
func (m *Module) privacyRoutes(r chi.Router) {
	h, req := httpx.H, httpx.Require
	r.With(req(PermTenantRead)).Get("/privacy/closures", h(m.listClosures))
	r.With(req(PermTenantRead)).Get("/privacy/exports", h(m.listPrivacyExports))
	r.With(req(PermTenantManage)).Post("/privacy/closures/{wid}/cancel", h(m.cancelClosure))
}

func (m *Module) privacyOps() (contracts.PrivacyOps, error) {
	p, err := ports.Get[contracts.PrivacyOps](m.svc.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("identity_unavailable", "the privacy requests (identity module) are not available")
	}
	return p, nil
}

func limitParam(r *http.Request) (int, error) {
	v := r.URL.Query().Get("limit")
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 200 {
		return 0, apperr.Invalid("bad limit", apperr.Field("limit", "out_of_range", "1-200"))
	}
	return n, nil
}

func (m *Module) listClosures(w http.ResponseWriter, r *http.Request) error {
	p, err := m.privacyOps()
	if err != nil {
		return err
	}
	q := contracts.ClosureQuery{}
	if q.Limit, err = limitParam(r); err != nil {
		return err
	}
	for _, s := range strings.Split(r.URL.Query().Get("status"), ",") {
		if s = strings.TrimSpace(s); s != "" {
			q.Status = append(q.Status, s)
		}
	}
	rows, err := p.ListWorkspaceClosures(r.Context(), q)
	if err != nil {
		return err
	}
	if rows == nil {
		rows = []contracts.WorkspaceClosureView{}
	}
	return httpx.OK(w, map[string]any{"data": rows})
}

func (m *Module) listPrivacyExports(w http.ResponseWriter, r *http.Request) error {
	p, err := m.privacyOps()
	if err != nil {
		return err
	}
	limit, err := limitParam(r)
	if err != nil {
		return err
	}
	rows, err := p.ListWorkspaceExports(r.Context(), limit)
	if err != nil {
		return err
	}
	if rows == nil {
		rows = []contracts.WorkspaceExportView{}
	}
	return httpx.OK(w, map[string]any{"data": rows})
}

// cancelClosure cancels a pending or scheduled closure on the owner's request (the ticket is the reason; identity
// audits it with the operator and refuses once the purge has started: 409 closure_not_cancellable).
func (m *Module) cancelClosure(w http.ResponseWriter, r *http.Request) error {
	p, err := m.privacyOps()
	if err != nil {
		return err
	}
	wid, err := httpx.URLParamUUID(r, "wid")
	if err != nil {
		return err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if strings.TrimSpace(in.Reason) == "" {
		return apperr.Invalid("reason required", apperr.Field("reason", "required", "the privacy@ ticket or the owner's message"))
	}
	who := httpx.MustPrincipal(r.Context())
	by := who.Email
	if by == "" {
		by = who.UserID.String()
	}
	out, err := p.CancelWorkspaceClosure(r.Context(), wid, by, strings.TrimSpace(in.Reason))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}
