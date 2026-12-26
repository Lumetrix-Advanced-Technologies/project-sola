package sales_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func TestPortCreateIdempotentAndAmend(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	orders := ports.MustGet[contracts.Orders](h.env.Deps.Ports)
	ctx := context.Background()
	shown := money.BDT(250000)
	in := contracts.CreateOrderInput{IdempotencyKey: "conv-1:msg-9", Channel: contracts.ChannelWhatsApp,
		Customer:        contracts.Customer{Name: "Rakib", Phone: "01552000104"},
		ShippingAddress: contracts.Address{Line1: "Agrabad", District: "Dhaka"},
		Lines:           []contracts.OrderLineInput{{ProductID: h.panjabi.ID, Qty: qty.Int(1), UnitPrice: &shown}},
		Source:          contracts.OrderSource{ConversationID: "conv-1"}, Submit: true}
	a, err := orders.CreateOrderWith(ctx, h.env.Tenant, in, contracts.CreateOrderOptions{CampaignID: "winter"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := orders.CreateOrder(ctx, h.env.Tenant, in)
	if err != nil || b.ID != a.ID {
		t.Fatalf("idempotency: %v %s vs %s", err, b.ID, a.ID)
	}
	if a.Status != contracts.StatusPendingVerification || a.ConfirmedAt == nil || a.Totals.Total.Minor != 257000 || a.Customer.Phone != "+8801552000104" {
		t.Fatalf("port order %+v", a)
	}
	got, err := orders.GetOrderByNumber(ctx, h.env.Tenant, a.Number)
	if err != nil || got.ID != a.ID || got.Source.ConversationID != "conv-1" {
		t.Fatalf("by number: %v %+v", err, got.Source)
	}
	// shown price is stale → price_changed
	stale := money.BDT(200000)
	in.IdempotencyKey, in.Lines[0].UnitPrice = "", &stale
	if _, err := orders.CreateOrder(ctx, h.env.Tenant, in); !apperr.HasCode(err, "price_changed") {
		t.Fatalf("stale price accepted: %v", err)
	}
	// delivery fee override
	in.Lines[0].UnitPrice, in.DeliveryFee, in.Submit = nil, money.BDT(5000), false
	q, err := orders.QuoteOrder(ctx, h.env.Tenant, in, contracts.CreateOrderOptions{})
	if err != nil || q.Totals.Delivery.Minor != 5000 || q.ID != uuid.Nil {
		t.Fatalf("quote: %v %+v", err, q.Totals)
	}
	// address corrected on the voice call: Dhaka → Chattogram re-prices delivery and emits amended
	s2, err := orders.UpdateShippingAddress(ctx, h.env.Tenant, a.ID, contracts.Address{Line1: "GEC Circle", District: "Chattogram"}, "voice call correction")
	if err != nil || s2.Totals.Delivery.Minor != 13000 || s2.Totals.Total.Minor != 263000 || s2.Version != a.Version+1 {
		t.Fatalf("address update: %v %+v v%d", err, s2.Totals, s2.Version)
	}
	evs := h.events(t, a.ID.String())
	am := evs[len(evs)-1]
	if am.Type != "sales.order.amended" || am.Data["reason"] != "voice call correction" || am.Data["total_before_minor"] != float64(257000) {
		t.Fatalf("amended: %v", am)
	}
	// transition via the port + tracking
	if _, err := orders.Transition(ctx, h.env.Tenant, a.ID, contracts.StatusReadyForDispatch, "approved"); err != nil {
		t.Fatal(err)
	}
	if err := orders.AttachTracking(ctx, h.env.Tenant, a.ID, "pathao", "PT-9"); err != nil {
		t.Fatal(err)
	}
	if _, err := orders.Transition(ctx, h.env.Tenant, a.ID, contracts.StatusDelivered, ""); !errors.Is(err, contracts.ErrInvalidTransition) {
		t.Fatalf("port allowed ready → delivered: %v", err)
	}
	list, err := orders.ListOrdersByContact(ctx, h.env.Tenant, *a.ContactID, 0)
	if err != nil || len(list) != 1 || list[0].TrackingID != "PT-9" {
		t.Fatalf("by contact: %v %d", err, len(list))
	}
}

func TestStaleSweepAndActions(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	ctx := context.Background()
	b := orderBody(ln(h.panjabi.ID, "1"))
	b["submit"] = true
	stale := h.create(t, b)
	paid := func() sales.Order {
		x := orderBody(ln(h.panjabi.ID, "1"))
		x["submit"], x["prepaid_minor"], x["payment_method"] = true, 7000, "bkash"
		return h.create(t, x)
	}()
	if paid.PaymentMethod != "partial" || paid.AdvancePaidMinor != 7000 || paid.DueMinor != 250000 {
		t.Fatalf("partial prepaid: %s adv %d due %d", paid.PaymentMethod, paid.AdvancePaidMinor, paid.DueMinor)
	}
	tid := h.env.Tenant
	reg := h.env.Deps.Platform.Registry
	invoke := func(key string, input any, confirm bool) (any, error) {
		raw, _ := json.Marshal(input)
		return reg.Invoke(ctx, module.ActionCall{Key: key, TenantID: &tid, Input: raw, Confirm: confirm}, h.env.Deps.Audit)
	}
	h.env.Clock.Advance(73 * time.Hour)
	res, err := invoke(sales.ActionCancelStale, map[string]any{"dry_run": true}, false)
	if err != nil {
		t.Fatal(err)
	}
	if r := res.(sales.SweepResult); r.Candidates != 1 || len(r.Cancelled) != 0 {
		t.Fatalf("dry run: %+v", r)
	}
	if n := h.env.RunJobs(t, sales.JobStaleSweep); n == 0 {
		t.Fatal("hourly stale sweep job did not run")
	}
	got := testkit.JSON[sales.Order](t, h.do(t, "GET", "/orders/"+stale.ID.String(), "viewer", nil))
	if got.Status != contracts.StatusCancelled || h.inv.status("order:"+stale.ID.String()) != contracts.ReservationReleased {
		t.Fatalf("stale order: %s", got.Status)
	}
	if p := testkit.JSON[sales.Order](t, h.do(t, "GET", "/orders/"+paid.ID.String(), "viewer", nil)); p.Status != contracts.StatusPendingVerification {
		t.Fatalf("an order with money paid was auto-cancelled: %s", p.Status)
	}

	// force transition: dangerous → needs confirm; bypasses the guard; audited + evented
	if _, err := invoke(sales.ActionForceTransition, map[string]any{"order_id": paid.ID, "to": "delivered", "reason": "courier portal says delivered"}, false); err == nil {
		t.Fatal("dangerous action ran without confirm")
	}
	if _, err := invoke(sales.ActionForceTransition, map[string]any{"order_id": paid.ID, "to": "delivered", "reason": "courier portal says delivered"}, true); err != nil {
		t.Fatal(err)
	}
	forced := testkit.JSON[sales.Order](t, h.do(t, "GET", "/orders/"+paid.ID.String(), "viewer", nil))
	last := forced.History[len(forced.History)-1]
	if forced.Status != contracts.StatusDelivered || !last.Forced {
		t.Fatalf("forced: %s %+v", forced.Status, last)
	}
	evs := h.events(t, paid.ID.String())
	if e := evs[len(evs)-1]; e.Type != "sales.order.delivered" || e.Data["forced"] != true {
		t.Fatalf("forced event: %v", e)
	}

	// recalculate: settings changed after confirmation
	o := h.create(t, b)
	h.setSettings(t, map[string]any{"delivery_charge_inside_dhaka_minor": 6000})
	res, err = invoke(sales.ActionRecalculate, map[string]any{"order_id": o.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if r := res.(sales.RecalcResult); !r.Changed || r.TotalBeforeMinor != 257000 || r.TotalAfterMinor != 256000 {
		t.Fatalf("recalculate: %+v", r)
	}
	res, _ = invoke(sales.ActionRecalculate, map[string]any{"order_id": o.ID}, false)
	if r := res.(sales.RecalcResult); r.Changed {
		t.Fatalf("second recalculate changed the order: %+v", r)
	}
}

func TestConsumersAndStats(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	ctx := context.Background()
	b := orderBody(ln(h.panjabi.ID, "1"))
	b["submit"] = true
	o := h.create(t, b)
	publish := func(typ string, data any) {
		t.Helper()
		err := h.env.DB.InTenantTx(ctx, h.env.Tenant, func(tx pgx.Tx) error {
			evt, err := events.New(h.env.Tenant, typ, ids.New().String(), data)
			if err != nil {
				return err
			}
			return h.env.Deps.Bus.PublishTx(ctx, tx, evt)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	h.env.Drain(t)
	inv := uuid.New()
	publish("books.invoice.issued", map[string]any{"invoice_id": inv, "number": "INV-2026-0001", "order_id": o.ID})
	publish("shield.assessment.completed", map[string]any{"assessment_id": uuid.New(), "order_id": o.ID, "score": 64, "decision": "voice_confirm"})
	adv := map[string]any{"advance_fee_id": uuid.New(), "order_id": o.ID, "amount_minor": 13000, "currency": "BDT",
		"wallet_provider": "bkash", "trx_id": "TRX1"}
	publish("shield.advance_fee.paid", adv)
	publish("shield.advance_fee.paid", adv) // duplicate delivery
	publish("books.payment.recorded", map[string]any{"payment_id": uuid.New(), "method": "bkash", "amount_minor": 13000,
		"currency": "BDT", "order_id": o.ID, "external_ref": "TRX1"}) // same wallet trx seen by books
	publish("books.invoice.issued", map[string]any{"invoice_id": uuid.New(), "number": "INV-X"}) // no order: ignored
	h.env.Drain(t)
	got := testkit.JSON[sales.Order](t, h.do(t, "GET", "/orders/"+o.ID.String(), "viewer", nil))
	if got.InvoiceID == nil || *got.InvoiceID != inv || got.InvoiceNumber != "INV-2026-0001" {
		t.Fatalf("invoice not attached: %+v", got.InvoiceID)
	}
	if got.RiskScore == nil || *got.RiskScore != 64 || got.RiskDecision != "voice_confirm" {
		t.Fatalf("risk not recorded: %v %s", got.RiskScore, got.RiskDecision)
	}
	if got.PaidMinor != 13000 || got.AdvancePaidMinor != 13000 || got.PaymentMethod != "partial" {
		t.Fatalf("payments: paid %d adv %d method %s", got.PaidMinor, got.AdvancePaidMinor, got.PaymentMethod)
	}
	// advance fee expired with action=cancel cancels only unpaid advance_required orders
	o2 := h.create(t, b)
	testkit.Status(t, h.transition(t, o2.ID, contracts.StatusAdvanceRequired, nil), 200)
	publish("shield.advance_fee.expired", map[string]any{"advance_fee_id": uuid.New(), "order_id": o2.ID, "action": "manual_review"})
	h.env.Drain(t)
	if x := testkit.JSON[sales.Order](t, h.do(t, "GET", "/orders/"+o2.ID.String(), "viewer", nil)); x.Status != contracts.StatusAdvanceRequired {
		t.Fatalf("manual_review cancelled the order: %s", x.Status)
	}
	publish("shield.advance_fee.expired", map[string]any{"advance_fee_id": uuid.New(), "order_id": o2.ID, "action": "cancel"})
	h.env.Drain(t)
	if x := testkit.JSON[sales.Order](t, h.do(t, "GET", "/orders/"+o2.ID.String(), "viewer", nil)); x.Status != contracts.StatusCancelled {
		t.Fatalf("advance expiry (cancel): %s", x.Status)
	}
	// reservation expired (stock TTL) → flagged on the order
	publish("stock.reservation.expired", map[string]any{"reservation_id": uuid.New(), "ref": "order:" + o.ID.String(), "reason": "ttl"})
	h.env.Drain(t)
	if x := testkit.JSON[sales.Order](t, h.do(t, "GET", "/orders/"+o.ID.String(), "viewer", nil)); x.ReservationStatus != "expired" {
		t.Fatalf("reservation expiry: %s", x.ReservationStatus)
	}

	st := testkit.JSON[sales.Stats](t, h.do(t, "GET", "/stats", "viewer", nil))
	if st.Today.Orders != 2 || st.Today.Cancelled != 1 || st.Today.GMVMinor != 257000 || st.BusinessDate != "2026-11-18" {
		t.Fatalf("stats: %+v", st.Today)
	}
	meta := testkit.JSON[sales.Meta](t, h.do(t, "GET", "/meta", "viewer", nil))
	if len(meta.Statuses) != 10 || meta.Settings.DeliveryChargeInsideDhakaMinor != 7000 || meta.Features["vouchers"] {
		t.Fatalf("meta: %+v", meta)
	}
}

func TestTenantIsolation(t *testing.T) {
	h := setup(t)
	o := h.create(t, orderBody(ln(h.panjabi.ID, "1")))
	other := testkit.NewTenant(t, h.env.DB)
	tok := h.env.TokenFor(t, other, ids.New(), "owner")
	if rec := h.env.Do(t, "GET", "/v1/sales/orders/"+o.ID.String(), tok, nil); rec.Code != 404 {
		t.Fatalf("other tenant read the order: %d", rec.Code)
	}
	page := testkit.JSON[httpx.Page[sales.Order]](t, h.env.Do(t, "GET", "/v1/sales/orders", tok, nil))
	if len(page.Data) != 0 {
		t.Fatal("tenant leak in list")
	}
	// numbering is per tenant
	rec := h.env.Do(t, "POST", "/v1/sales/orders", tok, orderBody(ln(h.panjabi.ID, "1")))
	testkit.Status(t, rec, 201)
	if n := testkit.JSON[sales.Order](t, rec).Number; n != "SO-2026-000001" {
		t.Fatalf("other tenant number %s", n)
	}
}

func TestSeedDemoData(t *testing.T) {
	h := setup(t)
	for _, p := range []contracts.Product{h.panjabi, h.saree, h.wrap} {
		h.inv.stock(p.ID, 500)
	}
	seeder := h.mod.(module.Seeder)
	ctx := context.Background()
	// crm seeds first (sales DependsOn crm): demo contacts 1–40 except the chat-only 22, 25, 30,
	// phone "+880" + op + "115000" + NN (crm.md §4.1). Sales must reuse them, not duplicate them.
	ops := []string{"17", "18", "19", "15", "16", "13"}
	for n := 1; n <= 40; n++ {
		if n == 22 || n == 25 || n == 30 {
			continue
		}
		phone := fmt.Sprintf("+880%s115000%02d", ops[(n-1)%len(ops)], n)
		if _, err := h.crm.UpsertByPhone(ctx, h.env.Tenant, contracts.UpsertContactInput{Phone: phone, Name: fmt.Sprintf("crm contact %d", n)}); err != nil {
			t.Fatal(err)
		}
	}
	crmContacts := h.crm.count()
	if err := seeder.Seed(ctx, h.env.Deps, h.env.Tenant); err != nil {
		t.Fatal(err)
	}
	all := h.allOrders(t)
	if len(all) < 55 {
		t.Fatalf("seeded %d orders", len(all))
	}
	counts := map[contracts.OrderStatus]int{}
	for _, o := range all {
		counts[o.Status]++
		if !o.Seeded || o.ContactID == nil {
			t.Fatalf("seed order %s: seeded=%v contact=%v", o.Number, o.Seeded, o.ContactID)
		}
	}
	if counts[contracts.StatusDelivered] < 20 || counts[contracts.StatusRefused] < 4 || counts[contracts.StatusDraft] == 0 ||
		counts[contracts.StatusPendingVerification] == 0 || counts[contracts.StatusDispatched] == 0 {
		t.Fatalf("seed mix: %v", counts)
	}
	if h.crm.count() != crmContacts {
		t.Fatalf("sales seed created contacts instead of reusing crm's demo contacts: %d → %d", crmContacts, h.crm.count())
	}
	// customer RMAs for the returns screens: one requested, one refunded (plus the courier return)
	returnStates := func() map[string]int {
		page := testkit.JSON[httpx.Page[sales.Return]](t, h.do(t, "GET", "/returns?limit=200", "viewer", nil))
		out := map[string]int{}
		for _, r := range page.Data {
			out[r.Origin+":"+r.State]++
		}
		return out
	}
	rs := returnStates()
	if rs["customer:requested"] != 1 || rs["customer:refunded"] != 1 || rs["courier:received"] != counts[contracts.StatusReturned] {
		t.Fatalf("seeded returns: %v", rs)
	}
	// idempotent
	if err := seeder.Seed(ctx, h.env.Deps, h.env.Tenant); err != nil {
		t.Fatal(err)
	}
	if again := h.allOrders(t); len(again) != len(all) {
		t.Fatalf("second seed run: %d → %d orders", len(all), len(again))
	}
	if again := returnStates(); len(again) != len(rs) || again["customer:requested"] != 1 || again["customer:refunded"] != 1 {
		t.Fatalf("second seed run changed returns: %v → %v", rs, again)
	}
	st := testkit.JSON[sales.Stats](t, h.do(t, "GET", "/stats", "viewer", nil))
	if st.Last30Days.DeliveryRate == nil || st.Last30Days.GMVMinor == 0 {
		t.Fatalf("dashboard after seed: %+v", st.Last30Days)
	}
	// history is quiet: no workflow events for long-closed demo orders, but outcome events exist
	var quiet, outcomes int
	for _, o := range all {
		if o.Status != contracts.StatusDelivered {
			continue
		}
		for _, e := range h.events(t, o.ID.String()) {
			switch e.Type {
			case "sales.order.pending_verification", "sales.order.ready_for_dispatch", "sales.order.created":
				quiet++
			case "sales.order.delivered":
				outcomes++
				if e.Data["seeded"] != true {
					t.Fatal("seeded flag missing on demo event")
				}
			}
		}
	}
	if quiet != 0 || outcomes != counts[contracts.StatusDelivered] {
		t.Fatalf("seed events: quiet=%d outcomes=%d delivered=%d", quiet, outcomes, counts[contracts.StatusDelivered])
	}
	// regression (UI review 2026-12-01): the quiet history is the seed's own; a LIVE transition of a seeded
	// order (shield asking for an advance) is evented, or crm / checkout / closer never hear of it
	var open *sales.Order
	for i := range all {
		if all[i].Status == contracts.StatusPendingVerification {
			open = &all[i]
			break
		}
	}
	if open == nil {
		t.Fatal("no seeded pending_verification order")
	}
	testkit.Status(t, h.transition(t, open.ID, contracts.StatusAdvanceRequired, nil), 200)
	live := 0
	for _, e := range h.events(t, open.ID.String()) {
		if e.Type == "sales.order.advance_required" {
			live++
		}
	}
	if live != 1 {
		t.Fatalf("live transition of a seeded order published %d sales.order.advance_required events", live)
	}
}

func (h *harness) allOrders(t *testing.T) []sales.Order {
	t.Helper()
	var out []sales.Order
	cursor := ""
	for {
		rec := h.do(t, "GET", "/orders?limit=200&cursor="+cursor, "viewer", nil)
		testkit.Status(t, rec, 200)
		var page struct {
			Data       []sales.Order `json:"data"`
			NextCursor *string       `json:"next_cursor"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		out = append(out, page.Data...)
		if page.NextCursor == nil {
			return out
		}
		cursor = *page.NextCursor
	}
}
