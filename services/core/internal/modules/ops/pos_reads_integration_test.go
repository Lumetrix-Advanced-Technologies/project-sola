package ops_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakePOSDays answers contracts.POSDays with a fixed day and records what it was asked.
type fakePOSDays struct {
	tenants []uuid.UUID
	dates   []string
	branch  *uuid.UUID
}

func (f *fakePOSDays) POSDay(_ context.Context, tid uuid.UUID, date string, branchID *uuid.UUID) (contracts.POSDay, error) {
	if date == "not-a-date" {
		return contracts.POSDay{}, apperr.Invalid("invalid input", apperr.Field("date", "invalid", "YYYY-MM-DD"))
	}
	f.tenants, f.dates, f.branch = append(f.tenants, tid), append(f.dates, date), branchID
	if date == "" {
		date = "2026-12-25"
	}
	tot := contracts.POSDayFigures{Sessions: 1, SalesCount: 3, SalesMinor: 430_000, NetMinor: 430_000, TillCashMinor: 150_000,
		RecordedReceiptsMinor: 280_000, Reconciled: true, AwaitingMinor: 280_000, AwaitingCount: 2,
		Methods: []contracts.POSDayMethod{{Method: "cash", Count: 1, PaymentsMinor: 150_000, NetMinor: 150_000}}}
	return contracts.POSDay{Date: date, Timezone: "Asia/Dhaka", Currency: "BDT", StatementsAvailable: true, Total: tot,
		Branches: []contracts.POSDayFigures{tot}}, nil
}

// B5: the ops tenant page reads a workspace's POS day through pos (contracts.POSDays): 503 without pos, the reason
// required and audited (ops.tenant_data.viewed, resource pos.day and the date), the date and branch passed through,
// pos' validation passed back, an unknown workspace 404.
func TestOpsTenantPOSDay(t *testing.T) {
	h := newHarness(t)
	tid := testkit.NewTenant(t, h.DB)
	base := "/ops/v1/tenants/" + tid.String() + "/pos/day"
	if p := asProblem(t, h.do(t, "GET", base+"?reason=INC-0101", h.admin, nil, http.StatusServiceUnavailable)); p.Code != "pos_unavailable" {
		t.Fatalf("without pos: %+v", p)
	}
	f := &fakePOSDays{}
	ports.Replace[contracts.POSDays](h.Deps.Ports, contracts.POSDays(f))

	if p := asProblem(t, h.do(t, "GET", base, h.admin, nil, http.StatusBadRequest)); len(p.Errors) != 1 || p.Errors[0].Field != "reason" {
		t.Fatalf("without a reason: %+v", p)
	}
	if len(f.tenants) != 0 {
		t.Fatal("pos was asked before the reason was checked")
	}
	day := decode[contracts.POSDay](t, h.do(t, "GET", base+"?reason=INC-0101+till+short", h.admin, nil, http.StatusOK))
	if day.Date != "2026-12-25" || !day.Total.Reconciled || day.Total.AwaitingCount != 2 || len(day.Branches) != 1 || f.dates[0] != "" || f.tenants[0] != tid {
		t.Fatalf("day %+v (asked %v %v)", day, f.tenants, f.dates)
	}
	views := h.auditRows(t, "ops.tenant_data.viewed")
	if len(views) != 1 || views[0].Resource != "pos.day" || views[0].ResourceID != "2026-12-25" || !strings.Contains(string(views[0].After), "INC-0101 till short") {
		t.Fatalf("audit %+v", views)
	}
	branch := uuid.New()
	h.do(t, "GET", base+"?date=2026-12-24&branch_id="+branch.String()+"&reason=INC-0101", h.admin, nil, http.StatusOK)
	if f.dates[1] != "2026-12-24" || f.branch == nil || *f.branch != branch {
		t.Fatalf("date and branch not passed: %v %v", f.dates, f.branch)
	}
	h.do(t, "GET", base+"?branch_id=nope&reason=INC-0101", h.admin, nil, http.StatusBadRequest)
	if p := asProblem(t, h.do(t, "GET", base+"?date=not-a-date&reason=INC-0101", h.admin, nil, http.StatusBadRequest)); len(p.Errors) != 1 || p.Errors[0].Field != "date" {
		t.Fatalf("pos' validation: %+v", p)
	}
	h.do(t, "GET", "/ops/v1/tenants/"+uuid.New().String()+"/pos/day?reason=INC-0101", h.admin, nil, http.StatusNotFound)
	// a workspace member is no operator
	h.do(t, "GET", base+"?reason=INC-0101", h.Token(t, "owner"), nil, http.StatusForbidden)
}
