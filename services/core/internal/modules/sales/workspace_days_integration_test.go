package sales_test

import (
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-1043: the order list's ?from&to are days of the workspace's zone, the days the dashboard counts (BUG-1025):
// an Australian shop asking for 19 November got the Dhaka day, which starts at 05:00 in Sydney and missed its
// early-morning orders. A Bangladeshi workspace's days are unchanged.
func TestOrderListDatesAreWorkspaceDays(t *testing.T) {
	h := setup(t)
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "AU", currency: "AUD", timezone: "Australia/Sydney"})
	tee := h.cat.add("AU-TEE", "Merino Tee", 4500, true)
	h.cat.mu.Lock()
	p := h.cat.products[tee.ID]
	p.BasePrice = money.New(4500, "AUD")
	h.cat.products[tee.ID] = p
	h.cat.mu.Unlock()
	h.inv.stock(tee.ID, 20)
	if _, err := time.LoadLocation("Australia/Sydney"); err != nil {
		t.Skipf("no tz database: %v", err)
	}
	h.env.Clock.Set(time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)) // 23:00 on 18 Nov in Sydney, 18:00 in Dhaka
	late := h.create(t, with(auOrder("", ln(tee.ID, "1")), map[string]any{"submit": true}))
	h.env.Clock.Set(time.Date(2026, 11, 18, 14, 0, 0, 0, time.UTC)) // 01:00 on 19 Nov in Sydney, 20:00 on 18 Nov in Dhaka
	early := h.create(t, with(auOrder("", ln(tee.ID, "2")), map[string]any{"submit": true}))

	ids := func(path string) map[string]bool {
		t.Helper()
		out := map[string]bool{}
		for _, o := range testkit.JSON[httpx.Page[sales.Order]](t, h.do(t, "GET", path, "viewer", nil)).Data {
			out[o.ID.String()] = true
		}
		return out
	}
	if got := ids("/orders?from=2026-11-19&to=2026-11-19"); len(got) != 1 || !got[early.ID.String()] {
		t.Fatalf("19 Nov in Sydney: %v, want only the 01:00 order", got)
	}
	if got := ids("/orders?from=2026-11-18&to=2026-11-18"); len(got) != 1 || !got[late.ID.String()] {
		t.Fatalf("18 Nov in Sydney: %v, want only the 23:00 order", got)
	}

	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "BD", currency: "BDT", timezone: "Asia/Dhaka"})
	if got := ids("/orders?from=2026-11-18&to=2026-11-18"); len(got) != 2 {
		t.Fatalf("18 Nov in Dhaka: %v, want both orders", got)
	}
	if got := ids("/orders?from=2026-11-19&to=2026-11-19"); len(got) != 0 {
		t.Fatalf("19 Nov in Dhaka: %v, want none", got)
	}
}
