package pulse_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/pulse"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Fakes embed the port interface and override only what pulse calls (README: providers may add methods).
type fakeContacts struct {
	contracts.Contacts
	byPhone map[string]contracts.Contact
}

func (f fakeContacts) FindByPhone(_ context.Context, _ uuid.UUID, phone string) (contracts.Contact, error) {
	if c, ok := f.byPhone[phone]; ok {
		return c, nil
	}
	return contracts.Contact{}, contracts.ErrContactNotFound
}

type fakeOrders struct {
	contracts.Orders
	byContact map[uuid.UUID][]contracts.OrderSnapshot
}

func (f fakeOrders) ListOrdersByContact(_ context.Context, _, contactID uuid.UUID, _ int) ([]contracts.OrderSnapshot, error) {
	return f.byContact[contactID], nil
}

type fakeCatalog struct {
	contracts.Catalog
	cost int64
}

func (f fakeCatalog) UnitCost(context.Context, uuid.UUID, uuid.UUID) (money.Amount, error) {
	return money.New(f.cost, "BDT"), nil
}

// demoOrders builds sales-like snapshots for crm demo contacts 1..6 (phones per the documented key).
func demoOrders(now time.Time) (map[string]contracts.Contact, map[uuid.UUID][]contracts.OrderSnapshot) {
	contacts := map[string]contracts.Contact{}
	orders := map[uuid.UUID][]contracts.OrderSnapshot{}
	phones := []string{"+8801711500001", "+8801811500002", "+8801911500003", "+8801511500004", "+8801611500005", "+8801311500006"}
	for i, p := range phones {
		contacts[p] = contracts.Contact{ID: uuid.NewSHA1(uuid.NameSpaceDNS, []byte(p)), Phone: p, Name: fmt.Sprintf("Demo %d", i+1)}
	}
	statuses := []contracts.OrderStatus{contracts.StatusDelivered, contracts.StatusDelivered, contracts.StatusRefused, contracts.StatusDelivered,
		contracts.StatusCancelled, contracts.StatusDelivered, contracts.StatusReturned, contracts.StatusDispatched, contracts.StatusPendingVerification,
		contracts.StatusDraft, contracts.StatusDelivered, contracts.StatusDelivered, contracts.StatusReadyForDispatch, contracts.StatusDelivered}
	for i, st := range statuses {
		phone := phones[i%len(phones)]
		cid := contacts[phone].ID
		age := time.Duration(3+i*4) * 24 * time.Hour // 3 .. 55 days
		created := now.Add(-age)
		confirmed := created.Add(4 * time.Minute)
		o := contracts.OrderSnapshot{ID: uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("demo-order-%d", i))), Number: fmt.Sprintf("DT-%06d", i+1),
			Status: st, Channel: contracts.ChannelMessenger, ContactID: &cid, Currency: "BDT", PaymentMethod: "cod", CreatedAt: created,
			UpdatedAt: created.Add(30 * time.Hour),
			Lines: []contracts.OrderLine{{Line: contracts.Line{ProductID: uuid.NewSHA1(uuid.NameSpaceOID, []byte("prod")), SKU: "DT-HOODIE-M", Qty: qty.Int(1)},
				LineTotal: money.New(150000, "BDT")}},
			Totals: contracts.OrderTotals{Total: money.New(172500, "BDT"), Tax: money.New(22500, "BDT"), Delivery: money.New(6000, "BDT"),
				Paid: money.New(0, "BDT"), Subtotal: money.New(150000, "BDT")}}
		if st != contracts.StatusDraft {
			o.ConfirmedAt = &confirmed
		}
		if i%5 == 0 { // some orders carry the ad they came from
			o.Source = contracts.OrderSource{AdID: "dt-ad-02"}
		}
		orders[cid] = append(orders[cid], o)
	}
	return contacts, orders
}

func seededHarness(t *testing.T) (*harness, int) {
	t.Helper()
	h := newHarness(t)
	contacts, orders := demoOrders(h.now())
	n := 0
	for _, l := range orders {
		n += len(l)
	}
	ports.Replace[contracts.Contacts](h.env.Deps.Ports, fakeContacts{byPhone: contacts})
	ports.Replace[contracts.Orders](h.env.Deps.Ports, fakeOrders{byContact: orders})
	ports.Replace[contracts.Catalog](h.env.Deps.Ports, fakeCatalog{cost: 60000})
	return h, n
}

func (h *harness) seed() error {
	h.t.Helper()
	for _, m := range h.env.Deps.Platform.Registry.Modules() {
		if s, ok := m.(module.Seeder); ok && m.Manifest().ID == pulse.ModuleID {
			return s.Seed(context.Background(), h.env.Deps, h.tid)
		}
	}
	h.t.Fatal("pulse is not a Seeder")
	return nil
}

// assertProfitInvariant checks the accounting identity that ties the two views together: the realised profit of
// the period equals the sum of the order profits plus the ad spend nobody could be charged with.
//
//	Σ daily_kpis.net_profit = Σ order.net_profit + Σ allocated − Σ spend
func (h *harness) assertProfitInvariant() {
	h.t.Helper()
	h.env.RunJobs(h.t)
	// recompute pending days through the API (the overview flushes dirty days)
	h.overview(h.day(120), h.day(0))
	kpi := h.sqlInt(`SELECT coalesce(sum(net_profit_minor), 0) FROM pulse.daily_kpis`)
	orders := h.sqlInt(`SELECT coalesce(sum(net_profit_minor), 0) FROM pulse.order_economics`)
	alloc := h.sqlInt(`SELECT coalesce(sum(ad_cost_allocated_minor), 0) FROM pulse.order_economics`)
	spend := h.sqlInt(`SELECT coalesce(sum(spend_base_minor), 0) FROM pulse.ad_spend_daily`)
	if kpi != orders+alloc-spend {
		h.t.Fatalf("profit invariant broken: Σ KPI %d != Σ orders %d + allocated %d − spend %d (= %d)", kpi, orders, alloc, spend, orders+alloc-spend)
	}
}

func TestSeedBuildsALiveDemo(t *testing.T) {
	h, orders := seededHarness(t)
	if err := h.seed(); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// ads: 2 campaigns × 3 ads … 6 ads, 60 days
	if n := h.sqlInt(`SELECT count(*) FROM pulse.campaigns`); n != 2 {
		t.Fatalf("%d campaigns, want 2", n)
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.ads`); n != 6 {
		t.Fatalf("%d ads, want 6", n)
	}
	if n := h.sqlInt(`SELECT count(DISTINCT date) FROM pulse.ad_spend_daily`); n != 60 {
		t.Fatalf("%d spend days, want 60", n)
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.ad_spend_daily`); n != 360 {
		t.Fatalf("%d spend rows, want 360", n)
	}
	// orders replayed through the live projection path
	if n := h.sqlInt(`SELECT count(*) FROM pulse.order_economics`); n != int64(orders) {
		t.Fatalf("%d order economics rows, want %d", n, orders)
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.order_economics WHERE status = 'delivered' AND cogs_minor > 0 AND cogs_source = 'catalog'`); n == 0 {
		t.Fatalf("delivered seeded orders must carry catalog cost of goods")
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.order_economics WHERE seeded AND order_version = 0`); n != int64(orders) {
		t.Fatalf("seeded orders must be marked as estimates (order_version 0)")
	}
	// a share of the orders is attributed, all of them to the demo campaigns, resolved to rows
	attributed := h.sqlInt(`SELECT count(*) FROM pulse.attributions`)
	if attributed < 3 || attributed >= int64(orders) {
		t.Fatalf("%d of %d orders attributed; want a share", attributed, orders)
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.attributions WHERE campaign_id IS NULL`); n != 0 {
		t.Fatalf("%d seeded attributions did not resolve to a campaign", n)
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.attributions WHERE model = 'ref_code'`); n == 0 {
		t.Fatalf("orders carrying dt-ad-02 must be ref_code attributed")
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.attributions WHERE model = 'last_touch'`); n == 0 {
		t.Fatalf("expected touch based attributions")
	}
	// ad cost allocated to attributed live orders
	if n := h.sqlInt(`SELECT count(*) FROM pulse.order_economics WHERE ad_cost_allocated_minor > 0`); n == 0 {
		t.Fatalf("no ad cost allocated")
	}
	// funnel top and carts
	fn := testkit.StatusJSON[struct {
		Steps []struct {
			Key   string `json:"key"`
			Count int    `json:"count"`
		} `json:"steps"`
	}](t, h.get("/funnel?from="+h.day(89)+"&to="+h.day(0)), 200)
	counts := map[string]int{}
	for _, s := range fn.Steps {
		counts[s.Key] = s.Count
	}
	if counts["conversations"] < 200 || counts["carts"] <= counts["orders"]/2 || counts["orders"] != orders || counts["delivered"] == 0 {
		t.Fatalf("funnel %+v", counts)
	}
	if counts["conversations"] <= counts["orders"] {
		t.Fatalf("funnel top smaller than orders: %+v", counts)
	}
	// KPIs and the accounting identity
	ov := h.overview(h.day(89), h.day(0))
	if ov.Totals.Orders == 0 || ov.Totals.Profit == nil || ov.Totals.AdSpendMinor == 0 {
		t.Fatalf("overview %+v", ov.Totals)
	}
	if ov.Freshness.AdAccounts != 1 {
		t.Fatalf("ad accounts: %+v", ov.Freshness)
	}
	// UI review 2026-12-01: channels report the range's ad spend and the part no order carries, so the
	// channel profits reconcile with the overview
	chv := testkit.StatusJSON[struct {
		AdSpendMinor            int64 `json:"ad_spend_minor"`
		UnallocatedAdSpendMinor int64 `json:"unallocated_ad_spend_minor"`
	}](t, h.get("/channels?from="+h.day(89)+"&to="+h.day(0)), 200)
	alloc := h.sqlInt(`SELECT coalesce(sum(ad_cost_allocated_minor), 0) FROM pulse.order_economics WHERE stage >= 1 AND status <> 'cancelled'
		AND placed_on BETWEEN '` + h.day(89) + `'::date AND '` + h.day(0) + `'::date`)
	if chv.AdSpendMinor == 0 || chv.UnallocatedAdSpendMinor != max(chv.AdSpendMinor-alloc, 0) {
		t.Fatalf("channels ad spend %+v (allocated %d)", chv, alloc)
	}
	h.assertProfitInvariant()
}

// Running the seeder twice changes nothing (ids are deterministic, every write is an upsert).
func TestSeedIsIdempotent(t *testing.T) {
	h, _ := seededHarness(t)
	if err := h.seed(); err != nil {
		t.Fatal(err)
	}
	snap := func() [10]int64 {
		h.overview(h.day(120), h.day(0))
		return [10]int64{
			h.sqlInt(`SELECT count(*) FROM pulse.order_economics`), h.sqlInt(`SELECT count(*) FROM pulse.attributions`),
			h.sqlInt(`SELECT count(*) FROM pulse.conversations`), h.sqlInt(`SELECT count(*) FROM pulse.touches`),
			h.sqlInt(`SELECT count(*) FROM pulse.carts`), h.sqlInt(`SELECT count(*) FROM pulse.ad_spend_daily`),
			h.sqlInt(`SELECT coalesce(sum(net_profit_minor), 0) FROM pulse.daily_kpis`),
			h.sqlInt(`SELECT coalesce(sum(ad_cost_allocated_minor), 0) FROM pulse.order_economics`),
			h.sqlInt(`SELECT count(*) FROM pulse.ad_accounts`), h.sqlInt(`SELECT count(*) FROM pulse.sync_runs`)}
	}
	first := snap()
	if err := h.seed(); err != nil {
		t.Fatal(err)
	}
	if second := snap(); second != first {
		t.Fatalf("second seed changed the data\n first  %v\n second %v", first, second)
	}
}

// Without crm/sales ports the seeder still seeds ads and the funnel top and says so instead of failing.
func TestSeedWithoutOtherModules(t *testing.T) {
	h := newHarness(t)
	if err := h.seed(); err != nil {
		t.Fatalf("seed without ports: %v", err)
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.ad_spend_daily`); n != 360 {
		t.Fatalf("%d spend rows", n)
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.order_economics`); n != 0 {
		t.Fatalf("%d orders without a sales port", n)
	}
}

// The real events of a seeded order override the estimates the seeder made.
func TestRealEventsOverrideSeededEstimates(t *testing.T) {
	h, _ := seededHarness(t)
	if err := h.seed(); err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	var created time.Time
	err := h.env.Deps.DB.InTenantReadTx(context.Background(), h.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT order_id, created_at FROM pulse.order_economics WHERE status = 'delivered' ORDER BY created_at LIMIT 1`).Scan(&id, &created)
	})
	if err != nil {
		t.Fatal(err)
	}
	o := &order{ID: id, Number: "REAL-1", Total: 172500, Tax: 22500, Delivery: 6000, Cost: 52000, CreatedAt: created, Version: 0}
	conf := created.Add(5 * time.Minute)
	o.ConfirmedAt = &conf
	disp, del := conf.Add(2*time.Hour), conf.Add(26*time.Hour)
	h.status(o, "pending_verification", conf, nil)
	h.status(o, "dispatched", disp, map[string]any{"dispatched_at": disp})
	h.emit("shield.parcel.delivered", id.String(), map[string]any{"order_id": id, "delivery_fee_minor": 6500, "cod_collected_minor": 172500}, del)
	h.status(o, "delivered", del, map[string]any{"delivered_at": del, "cod_collected_minor": 172500})
	e := h.econ(o)
	if e.COGSSource != "order_lines" || e.COGSMinor != 52000 || e.ForwardShippingMinor != 6500 || e.ShippingSource != "delivered" {
		t.Fatalf("real facts did not replace the estimates: %+v", e)
	}
	h.assertProfitInvariant()
}
