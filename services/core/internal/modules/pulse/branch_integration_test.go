package pulse_test

import (
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// The branch dimension (public beta, track B1): every order's economics carry the branch its events name — the
// workspace's default branch under the deterministic id when they name none — and /orders and /overview narrow to
// one branch: a branch overview is aggregated from the orders themselves, with the ad cost allocated to them as its
// ad spend and no carts or conversations.
func TestOrderEconomicsCarryTheBranch(t *testing.T) {
	h := newHarness(t)
	def := contracts.DefaultBranchID(h.tid)
	ctg := uuid.New()

	// a CTG order: delivered, 120,000 incl. 10,000 tax, cost 40,000, courier 7,000
	a := newOrder(h.at(5, 0), 120000, 10000, 40000)
	h.status(a, "created", a.CreatedAt, map[string]any{"branch_id": ctg})
	conf := a.CreatedAt.Add(2 * 60 * 1e9)
	a.ConfirmedAt = &conf
	h.status(a, "pending_verification", conf, map[string]any{"branch_id": ctg})
	h.deliver(a, 7000) // later events of the order carry no branch_id: the row keeps the one it has
	// a default-branch order (events older than branches name none): delivered too
	b := newOrder(h.at(5, 30), 80000, 0, 30000)
	h.place(b)
	h.deliver(b, 6000)

	type row struct {
		OrderID  uuid.UUID `json:"order_id"`
		BranchID uuid.UUID `json:"branch_id"`
	}
	type page struct {
		Data []row `json:"data"`
	}
	all := testkit.StatusJSON[page](t, h.get(fmt.Sprintf("/orders?from=%s&to=%s", h.day(10), h.day(0))), 200)
	if len(all.Data) != 2 {
		t.Fatalf("orders = %+v", all.Data)
	}
	for _, r := range all.Data {
		want := def
		if r.OrderID == a.ID {
			want = ctg
		}
		if r.BranchID != want {
			t.Fatalf("order %s has branch %s, want %s", r.OrderID, r.BranchID, want)
		}
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.order_economics WHERE branch_id = $1`, ctg); n != 1 {
		t.Fatalf("CTG rows = %d", n)
	}
	only := testkit.StatusJSON[page](t, h.get(fmt.Sprintf("/orders?from=%s&to=%s&branch_id=%s", h.day(10), h.day(0), ctg)), 200)
	if len(only.Data) != 1 || only.Data[0].OrderID != a.ID {
		t.Fatalf("CTG orders = %+v", only.Data)
	}
	if rec := h.get("/orders?branch_id=nope"); rec.Code != 400 {
		t.Fatalf("branch_id=nope: %d %s", rec.Code, rec.Body)
	}

	// the overview: the workspace counts both, the CTG one only its order
	whole := h.overview(h.day(10), h.day(0))
	if whole.Totals.Orders != 2 || whole.Totals.Delivered != 2 || whole.Totals.Profit == nil {
		t.Fatalf("workspace overview = %+v", whole.Totals)
	}
	type branchOverview struct {
		overview
		BranchID *uuid.UUID `json:"branch_id"`
	}
	ov := testkit.StatusJSON[branchOverview](t, h.get(fmt.Sprintf("/overview?from=%s&to=%s&branch_id=%s", h.day(10), h.day(0), ctg)), 200)
	if ov.BranchID == nil || *ov.BranchID != ctg {
		t.Fatalf("branch overview marker = %v", ov.BranchID)
	}
	if ov.Totals.Orders != 1 || ov.Totals.Delivered != 1 || ov.Totals.GMVMinor != 120000 || ov.Totals.Conversations != 0 {
		t.Fatalf("CTG overview totals = %+v", ov.Totals)
	}
	p := ov.Totals.Profit
	if p == nil || p.NetRevenueMinor != 110000 || p.COGSMinor != 40000 || p.ShippingMinor != 7000 {
		t.Fatalf("CTG overview profit = %+v", p)
	}
	// the delivered order's figures are the same ones its own economics show (the day roles are computeKPI's)
	e := h.econ(a)
	if p.NetProfitMinor != e.NetProfitMinor || p.FeesMinor != e.CODFeeMinor+e.GatewayFeeMinor || p.PackagingMinor != e.PackagingMinor {
		t.Fatalf("CTG overview profit %+v does not match the order's economics %+v", p, e)
	}
	if whole.Totals.Profit.NetRevenueMinor != p.NetRevenueMinor+80000 {
		t.Fatalf("workspace revenue %d, CTG %d: the default branch's 80,000 is missing", whole.Totals.Profit.NetRevenueMinor, p.NetRevenueMinor)
	}
	days := 0
	for _, d := range ov.Series {
		if d.Orders > 0 {
			days++
		}
	}
	if len(ov.Series) != 11 || days != 1 {
		t.Fatalf("CTG series: %d days, %d with orders", len(ov.Series), days)
	}
	main := testkit.StatusJSON[branchOverview](t, h.get(fmt.Sprintf("/overview?from=%s&to=%s&branch_id=%s", h.day(10), h.day(0), def)), 200)
	if main.Totals.Orders != 1 || main.Totals.GMVMinor != 80000 {
		t.Fatalf("default-branch overview totals = %+v", main.Totals)
	}
	if rec := h.get("/overview?branch_id=nope"); rec.Code != 400 {
		t.Fatalf("overview branch_id=nope: %d %s", rec.Code, rec.Body)
	}
}
