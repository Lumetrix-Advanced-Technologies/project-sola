package pulse_test

import (
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Branch-scoped roles (public beta, track B2): a branch manager of CTG reads CTG's order economics and CTG's
// overview (unasked: the lone branch) and never MAIN's or the workspace's; scoped to two branches, the overview
// asks which one.
func TestBranchScopedPulseIsolation(t *testing.T) {
	h := newHarness(t)
	def := contracts.DefaultBranchID(h.tid)
	ctg, syl := uuid.New(), uuid.New()

	a := newOrder(h.at(5, 0), 120000, 10000, 40000)
	h.status(a, "created", a.CreatedAt, map[string]any{"branch_id": ctg})
	conf := a.CreatedAt.Add(2 * 60 * 1e9)
	a.ConfirmedAt = &conf
	h.status(a, "pending_verification", conf, map[string]any{"branch_id": ctg})
	h.deliver(a, 7000)
	b := newOrder(h.at(5, 30), 80000, 0, 30000)
	h.place(b)
	h.deliver(b, 6000)

	manager := h.env.BranchToken(t, []string{"branch_manager"}, ctg)
	get := func(path, tok string) int {
		t.Helper()
		return h.env.Do(t, "GET", "/v1/pulse"+path, tok, nil).Code
	}
	forbidden := func(path, tok string) {
		t.Helper()
		rec := h.env.Do(t, "GET", "/v1/pulse"+path, tok, nil)
		if rec.Code != 403 || testkit.ProblemCode(rec) != "branch_forbidden" {
			t.Fatalf("GET %s = %d %s, want 403 branch_forbidden", path, rec.Code, rec.Body)
		}
	}
	rng := fmt.Sprintf("from=%s&to=%s", h.day(10), h.day(0))

	type row struct {
		OrderID  uuid.UUID `json:"order_id"`
		BranchID uuid.UUID `json:"branch_id"`
	}
	rec := h.env.Do(t, "GET", "/v1/pulse/orders?"+rng, manager, nil)
	testkit.Status(t, rec, 200)
	rows := testkit.JSON[struct{ Data []row }](t, rec)
	if len(rows.Data) != 1 || rows.Data[0].OrderID != a.ID || rows.Data[0].BranchID != ctg {
		t.Fatalf("manager sees orders %+v", rows.Data)
	}
	forbidden("/orders?"+rng+"&branch_id="+def.String(), manager)
	if c := get("/orders?"+rng+"&branch_id="+ctg.String(), manager); c != 200 {
		t.Fatalf("own-branch filter: %d", c)
	}

	type branchOverview struct {
		BranchID *uuid.UUID `json:"branch_id"`
		Totals   struct {
			Orders   int   `json:"orders"`
			GMVMinor int64 `json:"gmv_minor"`
		} `json:"totals"`
	}
	rec = h.env.Do(t, "GET", "/v1/pulse/overview?"+rng, manager, nil)
	testkit.Status(t, rec, 200)
	ov := testkit.JSON[branchOverview](t, rec)
	if ov.BranchID == nil || *ov.BranchID != ctg || ov.Totals.Orders != 1 || ov.Totals.GMVMinor != 120000 {
		t.Fatalf("manager's unasked overview = %+v", ov)
	}
	forbidden("/overview?"+rng+"&branch_id="+def.String(), manager)

	// two branches: the overview asks which one, the orders list spans both
	two := h.env.BranchToken(t, []string{"branch_manager"}, ctg, syl)
	rec = h.env.Do(t, "GET", "/v1/pulse/overview?"+rng, two, nil)
	if rec.Code != 403 || testkit.ProblemCode(rec) != "branch_forbidden" {
		t.Fatalf("two-branch overview without branch_id = %d %s", rec.Code, rec.Body)
	}
	if c := get("/overview?"+rng+"&branch_id="+ctg.String(), two); c != 200 {
		t.Fatalf("two-branch overview of CTG: %d", c)
	}
	rec = h.env.Do(t, "GET", "/v1/pulse/orders?"+rng, two, nil)
	testkit.Status(t, rec, 200)
	if n := len(testkit.JSON[struct{ Data []row }](t, rec).Data); n != 1 {
		t.Fatalf("two-branch orders = %d, want CTG's 1", n)
	}
	// the owner still sees both
	whole := h.overview(h.day(10), h.day(0))
	if whole.Totals.Orders != 2 {
		t.Fatalf("owner overview = %+v", whole.Totals)
	}
}
