package ops_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeCalibration answers contracts.RiskCalibration with fixed snapshots and records what it was asked.
type fakeCalibration struct {
	tenants []uuid.UUID
	history []int
}

func (f *fakeCalibration) Calibration(_ context.Context, tid uuid.UUID, history int) (contracts.CalibrationView, error) {
	f.tenants, f.history = append(f.tenants, tid), append(f.history, history)
	b := 0.12
	return contracts.CalibrationView{Latest: &contracts.CalibrationReport{Day: "2026-12-25", Labelled: 412, Refused: 70, Brier: &b, Ready: true,
		MinLabels: 400}, History: []contracts.CalibrationPoint{{Day: "2026-12-25", Labelled: 412, Brier: &b}}}, nil
}

func (f *fakeCalibration) NetworkCalibration(context.Context) (contracts.NetworkCalibration, error) {
	b, s := 0.13, 0.08
	return contracts.NetworkCalibration{Combined: &contracts.CalibrationReport{Workspaces: 3, Labelled: 900, Brier: &b, BrierSkill: &s},
		Spread: contracts.CalibrationSpread{Workspaces: 3, Gathering: 2, Skilled: 1}, Contributing: 3, MinWorkspaces: contracts.CalibrationMinWorkspaces}, nil
}

// D6: the control plane reads shield's calibration through contracts.RiskCalibration: 503 without shield, the network
// view for any operator, a workspace's view with the access reason required and audited (ops.tenant_data.viewed,
// resource shield.calibration and the snapshot's day), an unknown workspace 404, a workspace member refused.
func TestOpsShieldCalibration(t *testing.T) {
	h := newHarness(t)
	tid := testkit.NewTenant(t, h.DB)
	base := "/ops/v1/tenants/" + tid.String() + "/shield/calibration"
	if p := asProblem(t, h.do(t, "GET", "/ops/v1/shield/calibration", h.admin, nil, http.StatusServiceUnavailable)); p.Code != "shield_unavailable" {
		t.Fatalf("without shield: %+v", p)
	}
	f := &fakeCalibration{}
	ports.Replace[contracts.RiskCalibration](h.Deps.Ports, contracts.RiskCalibration(f))

	net := decode[contracts.NetworkCalibration](t, h.do(t, "GET", "/ops/v1/shield/calibration", h.admin, nil, http.StatusOK))
	if net.Combined == nil || net.Combined.Workspaces != 3 || net.Combined.Labelled != 900 || net.Spread.Workspaces != 3 || net.Spread.Skilled != 1 ||
		net.Suppressed || net.Contributing != 3 || net.MinWorkspaces != 3 {
		t.Fatalf("network %+v", net)
	}
	if p := asProblem(t, h.do(t, "GET", base, h.admin, nil, http.StatusBadRequest)); len(p.Errors) != 1 || p.Errors[0].Field != "reason" {
		t.Fatalf("without a reason: %+v", p)
	}
	if len(f.tenants) != 0 {
		t.Fatal("shield was asked before the reason was checked")
	}
	v := decode[contracts.CalibrationView](t, h.do(t, "GET", base+"?reason=INC-0102+score+drift", h.admin, nil, http.StatusOK))
	if v.Latest == nil || v.Latest.Labelled != 412 || !v.Latest.Ready || f.tenants[0] != tid || f.history[0] != 30 {
		t.Fatalf("workspace %+v (asked %v %v)", v.Latest, f.tenants, f.history)
	}
	views := h.auditRows(t, "ops.tenant_data.viewed")
	if len(views) != 1 || views[0].Resource != "shield.calibration" || views[0].ResourceID != "2026-12-25" ||
		!strings.Contains(string(views[0].After), "INC-0102 score drift") {
		t.Fatalf("audit %+v", views)
	}
	h.do(t, "GET", "/ops/v1/tenants/"+uuid.New().String()+"/shield/calibration?reason=INC-0102", h.admin, nil, http.StatusNotFound)
	h.do(t, "GET", "/ops/v1/shield/calibration", h.Token(t, "owner"), nil, http.StatusForbidden)
}
