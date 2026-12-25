package ops

// shield's calibration in the control plane (public beta D6; kb/architecture/fraud-scoring.md §9): how well shield's
// refusal probabilities matched what happened, for the whole network and for one workspace. ops computes nothing:
// shield answers through contracts.RiskCalibration from its daily snapshots (aggregates only: no order, phone or
// customer). The network view adds every workspace up and counts the workspaces by verdict, naming none, and only from
// contracts.CalibrationMinWorkspaces workspaces with labelled orders (shield suppresses it below: with one or two the
// unaudited sums would be a workspace's own figures, or one audited read away from them); a workspace's own figures (its headline, reliability bins, decision bands and history) are business data, so that
// read is audited as ops.tenant_data.viewed with the operator's access reason, which is required.
//
//	GET /shield/calibration                               (the network: every workspace's latest snapshot added up, counts by verdict; suppressed below 3 workspaces)
//	GET /tenants/{tid}/shield/calibration?reason=          (audited; the workspace's latest snapshot and 30 days)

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

func (m *Module) shieldRoutes(r chi.Router) {
	r.With(httpx.Require(PermModuleRead)).Get("/shield/calibration", httpx.H(m.networkCalibration))
	r.With(httpx.Require(PermTenantRead)).Get("/tenants/{tid}/shield/calibration", httpx.H(m.tenantCalibration))
}

func (m *Module) calibrationPort() (contracts.RiskCalibration, error) {
	p, err := ports.Get[contracts.RiskCalibration](m.svc.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("shield_unavailable", "the owlERP Shield module is not available")
	}
	return p, nil
}

func (m *Module) networkCalibration(w http.ResponseWriter, r *http.Request) error {
	p, err := m.calibrationPort()
	if err != nil {
		return err
	}
	out, err := p.NetworkCalibration(r.Context())
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) tenantCalibration(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantID(r)
	if err != nil {
		return err
	}
	if len([]rune(strings.Join(strings.Fields(readReason(r)), " "))) < 3 {
		return apperr.Invalid("reason required", apperr.Field("reason", "required",
			"say why you open this workspace's fraud-score calibration (?reason= or X-Ops-Reason, 3-500 characters, ideally the ticket or incident code)"))
	}
	p, err := m.calibrationPort()
	if err != nil {
		return err
	}
	if err := m.svc.inReadTx(r.Context(), func(tx pgx.Tx) error { return m.svc.requireTenant(r.Context(), tx, &tid) }); err != nil {
		return err
	}
	out, err := p.Calibration(r.Context(), tid, 30)
	if err != nil {
		return err
	}
	day := ""
	if out.Latest != nil {
		day = out.Latest.Day
	}
	if err := m.svc.viewedTenantData(r.Context(), tid, "shield.calibration", day, readReason(r)); err != nil {
		return err
	}
	return httpx.OK(w, out)
}
