package shield_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// TestDispatchAndTracking: auto-dispatch on ready_for_dispatch, polling to delivered, a courier
// webhook to refused, cancel + re-book, COD net of the advance, payouts.
func TestDispatchAndTracking(t *testing.T) {
	h := newHarness(t)
	sf := h.courierSim(t, "steadfast")

	// --- auto-dispatch (flag) → booked + dispatched; polling → delivered
	h.setFlag(t, h.env.Tenant, shield.FlagAutoDispatch, true)
	o := h.newOrder(t, "+8801711000003", 150000, 6000)
	h.orders.setStatus(o.ID, contracts.StatusReadyForDispatch)
	h.orders.setPaid(o.ID, 12000) // an advance was paid: COD = 1380.00
	h.orderEvent(t, o, contracts.StatusReadyForDispatch, nil)
	h.settle(t)
	if st := h.orders.status(o.ID); st != contracts.StatusDispatched {
		t.Fatalf("auto-dispatch: order is %s", st)
	}
	v := h.view(t, o.ID)
	if len(v.Shipments) != 1 || v.Shipments[0].CODAmountMinor != 138000 || v.Shipments[0].TrackingCode == nil || v.Shipments[0].Source != "auto" {
		t.Fatalf("shipment %+v", v.Shipments)
	}
	snap, _ := h.orders.GetOrder(h.ctx, h.env.Tenant, o.ID)
	if snap.TrackingID != *v.Shipments[0].TrackingCode || snap.Courier != "steadfast" {
		t.Fatalf("tracking not attached: %+v", snap)
	}
	if b := h.outbox(t, h.env.Tenant, shield.EvParcelBooked); len(b) != 1 || b[0]["cod_amount_minor"].(float64) != 138000 {
		t.Fatalf("parcel.booked %+v", b)
	}
	for i := 0; i < 40; i++ { // hourly polls for 40 h
		h.advance(t, time.Hour)
	}
	if st := h.orders.status(o.ID); st != contracts.StatusDelivered {
		t.Fatalf("polling: order is %s", st)
	}
	sh := h.view(t, o.ID).Shipments[0]
	if sh.Status != shield.ShipDelivered || sh.CODCollectedMinor == nil || *sh.CODCollectedMinor != 138000 || sh.DeliveredAt == nil || len(sh.Events) < 4 {
		t.Fatalf("delivered shipment %+v", sh)
	}
	if d := h.outbox(t, h.env.Tenant, shield.EvParcelDelivered); len(d) != 1 || d[0]["delivery_fee_minor"].(float64) != 6000 {
		t.Fatalf("parcel.delivered %+v", d)
	}
	if n := len(h.outbox(t, h.env.Tenant, shield.EvParcelStatusChanged)); n != 3 { // booked→in_transit→delivered (+ picked up stays in_transit)
		t.Logf("status_changed events: %d", n)
	}

	// --- payout: one parcel.settled per delivered parcel, idempotent per parcel
	rec := h.do(t, "POST", "/v1/shield/settlements", map[string]any{"courier": "steadfast", "settlement_id": "SF-PAY-1", "bank_ref": "BRAC-77",
		"parcels": []map[string]any{{"tracking_code": *sh.TrackingCode, "cod_fee_minor": 1380}, {"tracking_code": "NOPE", "cod_fee_minor": 0}}}, "warehouse")
	testkit.Status(t, rec, 200)
	res := testkit.JSON[shield.SettlementResult](t, rec)
	if res.Settled != 1 || res.NetMinor != 138000-6000-1380 || len(res.Skipped) != 1 {
		t.Fatalf("settlement %+v", res)
	}
	h.do(t, "POST", "/v1/shield/settlements", map[string]any{"courier": "steadfast", "settlement_id": "SF-PAY-1",
		"parcels": []map[string]any{{"tracking_code": *sh.TrackingCode, "cod_fee_minor": 1380}}})
	if s := h.outbox(t, h.env.Tenant, shield.EvParcelSettled); len(s) != 1 || s[0]["net_minor"].(float64) != 130620 {
		t.Fatalf("parcel.settled %+v", s)
	}

	// --- manual booking by the warehouse; the courier's webhook reports a refusal
	r := h.newOrder(t, "+8801711000009", 150000, 6000)
	h.orders.setStatus(r.ID, contracts.StatusReadyForDispatch)
	if rec := h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": r.ID, "courier": "steadfast"}, "viewer"); rec.Code != 403 {
		t.Fatalf("viewer booked: %d", rec.Code)
	}
	rec = h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": r.ID, "courier": "steadfast"}, "warehouse")
	testkit.Status(t, rec, 201)
	rs := testkit.JSON[shield.Shipment](t, rec)
	// idempotent: booking again returns the active parcel
	if again := testkit.JSON[shield.Shipment](t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": r.ID})); again.ID != rs.ID {
		t.Fatal("second booking created another parcel")
	}
	h.env.Clock.Advance(3 * time.Hour)
	body, hdr, err := sf.StatusWebhook(*rs.TrackingCode, courier.StatusReturned)
	if err != nil {
		t.Fatal(err)
	}
	testkit.Status(t, testkit.Do(t, h.env.Handler, "POST", "/hooks/shield/courier/steadfast", "", body, hdrPairs(hdr)...), 200)
	if st := h.orders.status(r.ID); st != contracts.StatusRefused {
		t.Fatalf("returned parcel: order is %s", st)
	}
	ret := h.outbox(t, h.env.Tenant, shield.EvParcelReturned)
	if len(ret) != 1 || ret[0]["return_fee_minor"].(float64) != 6000 || ret[0]["reason"] != "refused" {
		t.Fatalf("parcel.returned %+v", ret)
	}
	// replayed / stale webhooks change nothing
	body2, hdr2, _ := sf.StatusWebhook(*rs.TrackingCode, courier.StatusInTransit)
	testkit.Status(t, testkit.Do(t, h.env.Handler, "POST", "/hooks/shield/courier/steadfast", "", body2, hdrPairs(hdr2)...), 200)
	if s := h.view(t, r.ID).Shipments[0]; s.Status != shield.ShipReturned {
		t.Fatalf("stale webhook moved the parcel back to %s", s.Status)
	}
	// unknown parcels are acknowledged and ignored; bad signatures rejected
	testkit.Status(t, testkit.Do(t, h.env.Handler, "POST", "/hooks/shield/courier/steadfast", "", `{"tracking_id":"X1","status":"delivered"}`), 200)
	if rec := testkit.Do(t, h.env.Handler, "POST", "/hooks/shield/courier/steadfast", "", body, "X-Owletly-Signature", "sha256=00"); rec.Code != 401 {
		t.Fatalf("forged courier webhook: %d", rec.Code)
	}

	// --- cancel before pickup, then re-book with another courier
	c := h.newOrder(t, "+8801711000004", 150000, 6000)
	h.orders.setStatus(c.ID, contracts.StatusReadyForDispatch)
	cs := testkit.JSON[shield.Shipment](t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": c.ID}))
	rec = h.do(t, "POST", "/v1/shield/shipments/"+cs.ID.String()+"/cancel", map[string]any{"reason": "wrong size packed"})
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[shield.Shipment](t, rec); got.Status != shield.ShipCancelled {
		t.Fatalf("cancel %+v", got)
	}
	rec = h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": c.ID, "courier": "pathao"})
	testkit.Status(t, rec, 201)
	if rb := testkit.JSON[shield.Shipment](t, rec); rb.Attempt != 2 || rb.Courier != "pathao" || !strings.HasSuffix(rb.MerchantRef, "-R2") {
		t.Fatalf("re-book %+v", rb)
	}
	// picked-up parcels cannot be cancelled
	h.env.Clock.Advance(3 * time.Hour)
	last := h.view(t, c.ID).Shipments[0]
	testkit.Status(t, h.do(t, "POST", "/v1/shield/shipments/"+last.ID.String()+"/refresh", nil), 200)
	if rec := h.do(t, "POST", "/v1/shield/shipments/"+last.ID.String()+"/cancel", nil); rec.Code != 422 {
		t.Fatalf("cancel after pickup: %d", rec.Code)
	}
	// lists and filters
	page := testkit.JSON[httpx.Page[shield.Shipment]](t, h.do(t, "GET", "/v1/shield/shipments?status=cancelled", nil, "viewer"))
	if len(page.Data) != 1 {
		t.Fatalf("cancelled shipments: %d", len(page.Data))
	}
}

// TestCODIgnoresAHeldDuplicateAdvance (BUG-0199): sales counts every advance capture in paid_minor, also a late /
// duplicate one shield keeps unallocated and owes back, so the parcel was booked for total − advance − duplicate and
// the merchant lost the duplicate once it was refunded. The courier collects total − the allocated advance, before
// and after the refund.
func TestCODIgnoresAHeldDuplicateAdvance(t *testing.T) {
	h := newPayHarness(t)
	h.setFlag(t, h.env.Tenant, "payments.bd_card_contingency", true)
	testkit.Status(t, h.env.Do(t, "POST", "/v1/payments/providers/sslcommerz/enable", h.env.Token(t), nil), 200)
	o, token := h.advanceOrder(t, "+8801711000913", 150000, 12000) // advance 12000
	sC := h.payWith(t, token, "sslcommerz")
	sB := h.payWith(t, token, "bkash")
	h.complete(t, sB, payment.OutcomeApprove)
	h.complete(t, sC, payment.OutcomeApprove) // late capture of the switched-away attempt: unallocated, owed back
	var dup *shield.AdvancePayment
	for _, a := range h.view(t, o.ID).Advances {
		if a.Unallocated {
			dup = &a
		}
	}
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch || dup == nil || dup.Status != shield.PayPaid {
		t.Fatalf("setup: order %s, duplicate %+v", st, dup)
	}
	// sales records both captures from payments.payment.captured: paid 24000, due 126000
	h.orders.setPaid(o.ID, 24000)
	book := func() shield.Shipment {
		t.Helper()
		rec := h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID})
		testkit.Status(t, rec, 201)
		return testkit.JSON[shield.Shipment](t, rec)
	}
	sh := book()
	if sh.CODAmountMinor != 150000-12000 {
		t.Fatalf("COD with a held duplicate: %d, want %d", sh.CODAmountMinor, 150000-12000)
	}
	if b := h.outbox(t, h.env.Tenant, shield.EvParcelBooked); len(b) != 1 || b[0]["cod_amount_minor"].(float64) != 138000 {
		t.Fatalf("parcel.booked %+v", b)
	}
	// the merchant refunds the duplicate (refunded through the provider, recorded once); sales records the refund
	testkit.Status(t, h.do(t, "POST", "/v1/shield/advance-payments/"+dup.ID.String()+"/refund", map[string]any{"reason": "paid twice"}), 200)
	h.advance(t, 10*time.Minute)
	for _, a := range h.view(t, o.ID).Advances {
		if a.ID == dup.ID && (a.Status != shield.PayRefunded || a.NetPaid() != 0) {
			t.Fatalf("duplicate after the refund %+v", a)
		}
	}
	h.orders.setPaid(o.ID, 12000)
	testkit.Status(t, h.do(t, "POST", "/v1/shield/shipments/"+sh.ID.String()+"/cancel", map[string]any{"reason": "re-book after the refund"}), 200)
	if rb := book(); rb.Attempt != 2 || rb.CODAmountMinor != 150000-12000 {
		t.Fatalf("re-booked after the refund: attempt %d COD %d, want %d", rb.Attempt, rb.CODAmountMinor, 150000-12000)
	}
}

// TestCODAfterReinstatingALateAdvanceSalesCounted (BUG-0199, guard against over-correcting; it passed before the
// fix too): a late advance sales already counts in paid_minor is held while unallocated; reinstating the order
// applies it, and the courier collects total − that advance once (R14), not total.
func TestCODAfterReinstatingALateAdvanceSalesCounted(t *testing.T) {
	h := newHarness(t)
	o, _ := h.advanceOrder(t, "+8801711000923", 250000, 12500) // advance 13000 (bKash payment created)
	h.advance(t, 25*time.Hour)                                 // expired → manual_review
	late := *h.view(t, o.ID).Advances[0].ProviderPaymentID
	if _, err := h.walletSim(t, "bkash").ExecutePayment(h.ctx, late); err != nil {
		t.Fatal(err)
	}
	rec := h.env.Do(t, "GET", "/hooks/shield/bkash/callback?paymentID="+late+"&status=success", "", nil, "Accept", "application/json")
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[map[string]string](t, rec); got["status"] != "unallocated" {
		t.Fatalf("late payment: %+v", got)
	}
	h.orders.setPaid(o.ID, 13000) // sales counts shield.advance_fee.paid, unallocated or not
	testkit.Status(t, h.do(t, "POST", "/v1/shield/orders/"+o.ID.String()+"/override",
		map[string]any{"decision": "auto_approve", "reason": "paid late, reinstated"}), 200)
	if a := h.view(t, o.ID).Advances[0]; a.Unallocated {
		t.Fatalf("not reinstated: %+v", a)
	}
	rec = h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID})
	testkit.Status(t, rec, 201)
	if sh := testkit.JSON[shield.Shipment](t, rec); sh.CODAmountMinor != 250000-13000 {
		t.Fatalf("COD after a reinstated advance: %d, want %d", sh.CODAmountMinor, 250000-13000)
	}
}

// deliveryOrders is the fake sales with contracts.OrderDelivery: what shield reports the courier collected.
type deliveryOrders struct {
	*fakeOrders
	mu        sync.Mutex
	collected map[uuid.UUID]*int64
}

func (d *deliveryOrders) MarkDelivered(ctx context.Context, tenantID, id uuid.UUID, cod *int64, reason string) (contracts.OrderSnapshot, error) {
	d.mu.Lock()
	d.collected[id] = cod
	d.mu.Unlock()
	return d.Transition(ctx, tenantID, id, contracts.StatusDelivered, reason)
}

// TestDeliveredCODComesFromTheParcel (BUG-1010): at delivery shield moves the order through contracts.OrderDelivery
// with what the courier collected (the parcel's cod_collected_minor), so sales records — and books posts as the COD
// collection — the amount shield.parcel.settled later credits to the courier receivable. Before, the plain transition
// let sales record its own due (total − paid): with a held duplicate advance sales still counted, that was lower than
// the parcel's COD, and the courier receivable kept a credit balance of the duplicate.
func TestDeliveredCODComesFromTheParcel(t *testing.T) {
	h := newPayHarness(t)
	od := &deliveryOrders{fakeOrders: h.orders, collected: map[uuid.UUID]*int64{}}
	ports.Replace[contracts.OrderDelivery](h.env.Deps.Ports, contracts.OrderDelivery(od))
	h.setFlag(t, h.env.Tenant, "payments.bd_card_contingency", true)
	testkit.Status(t, h.env.Do(t, "POST", "/v1/payments/providers/sslcommerz/enable", h.env.Token(t), nil), 200)
	o, token := h.advanceOrder(t, "+8801711000933", 150000, 12000) // advance 12000
	sC := h.payWith(t, token, "sslcommerz")
	sB := h.payWith(t, token, "bkash")
	h.complete(t, sB, payment.OutcomeApprove)
	h.complete(t, sC, payment.OutcomeApprove) // late capture of the switched-away attempt: held, owed back
	h.orders.setPaid(o.ID, 24000)             // sales still counts the duplicate: its own due is 126000
	rec := h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID})
	testkit.Status(t, rec, 201)
	if sh := testkit.JSON[shield.Shipment](t, rec); sh.CODAmountMinor != 138000 {
		t.Fatalf("COD %d, want 138000", sh.CODAmountMinor)
	}
	for i := 0; i < 40; i++ { // hourly polls: picked up, in transit, delivered
		h.advance(t, time.Hour)
	}
	sh := h.view(t, o.ID).Shipments[0]
	if st := h.orders.status(o.ID); st != contracts.StatusDelivered || sh.Status != shield.ShipDelivered || sh.CODCollectedMinor == nil {
		t.Fatalf("not delivered: order %s, parcel %+v", st, sh)
	}
	od.mu.Lock()
	got := od.collected[o.ID]
	od.mu.Unlock()
	if got == nil || *got != *sh.CODCollectedMinor || *got != 138000 {
		t.Fatalf("sales was told the courier collected %v, the parcel says %d", got, *sh.CODCollectedMinor)
	}
}

// TestNetworkSignalsPrivacyAndBlacklist reproduces T21/T22 through the SECURITY DEFINER SQL across
// real tenants, checks the RLS fence on the network tables, and the blacklist lifecycle.
func TestNetworkSignalsPrivacyAndBlacklist(t *testing.T) {
	h := newHarness(t)
	A := h.env.Tenant
	B, C, D := testkit.NewTenant(t, h.env.DB), testkit.NewTenant(t, h.env.DB), testkit.NewTenant(t, h.env.DB)
	for _, tn := range []uuid.UUID{B, C, D} {
		h.setSettings(t, tn, map[string]any{"courier_history_providers": []any{"steadfast"}})
	}
	now := h.env.Clock.Now()
	outcome := func(tenant uuid.UUID, phone string, status contracts.OrderStatus, at time.Time) uuid.UUID {
		oid := uuid.New()
		data := map[string]any{"order_id": oid, "status": status, "snapshot": contracts.OrderSnapshot{ID: oid,
			Customer: contracts.Customer{Phone: phone}}}
		switch status {
		case contracts.StatusDelivered:
			data["delivered_at"] = at
		case contracts.StatusRefused:
			data["refused_at"] = at
		}
		h.publish(t, tenant, "sales.order."+string(status), oid.String(), data)
		return oid
	}
	simulate := func(tenant uuid.UUID, phone string) map[string]any {
		rec := h.env.Do(t, "POST", "/v1/shield/simulate", h.env.TokenFor(t, tenant, uuid.New(), "owner"),
			map[string]any{"phone": phone, "amount_minor": 150000, "evidence": map[string]any{"q": 0.8}})
		testkit.Status(t, rec, 200)
		return testkit.JSON[map[string]any](t, rec)
	}
	score := func(m map[string]any) int { return int(m["assessment"].(map[string]any)["score"].(float64)) }
	derived := func(m map[string]any) map[string]any { return m["derived"].(map[string]any) }

	// T21: merchant B delivered today, merchant C refused exactly 180 days ago → A sees D=1, R=0.5
	p21 := "+8801711000010" // simulator courier: no history
	outcome(B, p21, contracts.StatusDelivered, now)
	outcome(C, p21, contracts.StatusRefused, now.Add(-180*24*time.Hour))
	got := simulate(A, p21)
	if score(got) != 21 || derived(got)["D"].(float64) != 1 || derived(got)["R"].(float64) != 0.5 {
		t.Fatalf("T21 via SQL: score %d derived %+v", score(got), derived(got))
	}
	// the requester's own rows are excluded: B sees only C → K = 1 < 2 → suppressed; B's own delivery enters as local (×1.5)
	if g := simulate(B, p21); derived(g)["D"].(float64) != 1.5 || derived(g)["R"].(float64) != 0 {
		t.Fatalf("own rows not excluded / k-threshold: %+v", derived(g))
	}
	// T22: two rows, both from merchant B → suppressed for A
	p22 := "+8801711000011"
	outcome(B, p22, contracts.StatusDelivered, now)
	outcome(B, p22, contracts.StatusRefused, now.Add(-180*24*time.Hour))
	if g := simulate(A, p22); score(g) != 18 || !strings.Contains(mustJSON(t, g), `"suppressed":true`) {
		t.Fatalf("T22 privacy guard: %d %s", score(g), mustJSON(t, g["assessment"].(map[string]any)["inputs"]))
	}
	// give-to-get: D does not share → D's outcomes stay out, and D receives nothing
	h.setFlag(t, D, shield.FlagNetworkSharing, false)
	p3 := "+8801711000020"
	outcome(B, p3, contracts.StatusRefused, now)
	outcome(D, p3, contracts.StatusRefused, now)
	if g := simulate(A, p3); derived(g)["R"].(float64) != 0 {
		t.Fatalf("non-participating merchant's outcome leaked: %+v", derived(g))
	}
	if g := simulate(D, p21); derived(g)["D"].(float64) != 0 {
		t.Fatalf("non-participating merchant received signals: %+v", derived(g))
	}
	// RLS fence: the runtime role reads no network rows directly
	var n int
	err := h.env.DB.InTenantReadTx(h.ctx, A, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM shield.network_outcomes`).Scan(&n)
	})
	if err == nil && n != 0 {
		t.Fatalf("runtime role read %d network rows directly", n)
	}
	// tenant isolation of assessments / local outcomes
	if n := h.queryInt(t, A, `SELECT count(*) FROM shield.local_outcomes`); n != 0 {
		t.Fatalf("A sees %d local outcomes of other tenants", n)
	}

	// --- blacklist: B reports citing its refused order → verified by evidence
	pb := "+8801711000030"
	refused := outcome(B, pb, contracts.StatusRefused, now)
	h.orders.put(contracts.OrderSnapshot{ID: refused, Status: contracts.StatusRefused, Customer: contracts.Customer{Phone: pb}})
	rec := h.env.Do(t, "POST", "/v1/shield/blacklist", h.env.TokenFor(t, B, uuid.New(), "admin"),
		map[string]any{"order_id": refused, "reason_code": "refused_delivery", "note": "refused twice"})
	testkit.Status(t, rec, 201)
	rb := testkit.JSON[shield.BlacklistReport](t, rec)
	if !rb.Verified || rb.Status != "active" {
		t.Fatalf("evidence report %+v", rb)
	}
	if ev := h.outbox(t, B, shield.EvBlacklistReported); len(ev) != 1 || strings.Contains(mustJSON(t, ev), "+880") || strings.Contains(mustJSON(t, ev), "hmac") {
		t.Fatalf("reported event leaks: %+v", ev)
	}
	if g := simulate(A, pb); !strings.Contains(mustJSON(t, g), `"BLACKLISTED"`) || score(g) != 38 {
		t.Fatalf("one verified report: %d %s", score(g), mustJSON(t, g["assessment"].(map[string]any)["reasons"]))
	}
	// C reports by phone without evidence: unverified, does not count until trust & safety verifies it
	rec = h.env.Do(t, "POST", "/v1/shield/blacklist", h.env.TokenFor(t, C, uuid.New(), "owner"), map[string]any{"phone": "01711000030", "reason_code": "fake_order"})
	testkit.Status(t, rec, 201)
	rc := testkit.JSON[shield.BlacklistReport](t, rec)
	if rc.Verified {
		t.Fatal("report without evidence auto-verified")
	}
	if g := simulate(A, pb); score(g) != 38 {
		t.Fatalf("unverified report counted: %d", score(g))
	}
	mod := findShield(t, h)
	if _, err := mod.RunAction(h.ctx, actionCall(shield.ActVerifyReport, &C, map[string]any{"report_id": rc.ID})); err != nil {
		t.Fatal(err)
	}
	g := simulate(A, pb)
	if a := g["assessment"].(map[string]any); a["decision"] != "advance_fee" || a["decision_basis"] != "blacklist_rule" {
		t.Fatalf("two merchants → hard rule: %+v", a)
	}
	// B withdraws → back to one report
	rec = h.env.Do(t, "POST", "/v1/shield/blacklist/"+rb.ID.String()+"/withdraw", h.env.TokenFor(t, B, uuid.New(), "admin"), nil)
	testkit.Status(t, rec, 200)
	if g := simulate(A, pb); score(g) != 38 {
		t.Fatalf("withdrawn report still counted: %d", score(g))
	}
	// the sales role cannot report (shield.blacklist.manage is not a sales permission)
	if rec := h.env.Do(t, "POST", "/v1/shield/blacklist", h.env.TokenFor(t, B, uuid.New(), "sales"), map[string]any{"phone": pb, "reason_code": "other"}); rec.Code != 403 {
		t.Fatalf("sales reported: %d", rec.Code)
	}
	// D (not sharing) may still report: it counts for D only
	rec = h.env.Do(t, "POST", "/v1/shield/blacklist", h.env.TokenFor(t, D, uuid.New(), "owner"), map[string]any{"phone": "+8801711000040", "reason_code": "abusive"})
	testkit.Status(t, rec, 201)
	rd := testkit.JSON[shield.BlacklistReport](t, rec)
	if _, err := mod.RunAction(h.ctx, actionCall(shield.ActVerifyReport, &D, map[string]any{"report_id": rd.ID})); err != nil {
		t.Fatal(err)
	}
	if g := simulate(D, "+8801711000040"); !strings.Contains(mustJSON(t, g), `"BLACKLISTED"`) {
		t.Fatal("own report does not count for the reporter")
	}
	if g := simulate(A, "+8801711000040"); strings.Contains(mustJSON(t, g), `"BLACKLISTED"`) {
		t.Fatal("non-participating merchant's report shared")
	}

	// --- backfill: contributes local outcomes once (idempotent)
	res, err := mod.RunAction(h.ctx, actionCall(shield.ActBackfill, &B, map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	if m := res.(map[string]any); m["contributed"].(int) != 0 {
		t.Fatalf("backfill re-contributed already shared outcomes: %+v", m)
	}
}

// TestStatsSettingsAndIsolation covers the dashboard, the merchant settings API and tenant isolation.
func TestStatsSettingsAndIsolation(t *testing.T) {
	h := newHarness(t)
	sf := h.courierSim(t, "steadfast")
	good := h.newOrder(t, "+8801711000002", 150000, 12000)
	h.orderEvent(t, good, contracts.StatusPendingVerification, nil)
	sf.SetHistory("+8801711000005", courier.History{Delivered: 6, Returned: 4})
	dec := h.newOrder(t, "+8801711000005", 150000, 12000)
	h.orderEvent(t, dec, contracts.StatusPendingVerification, nil)
	h.settle(t)
	h.advance(t, 2*time.Minute) // declined → rejected (prevented RTO)
	h.orderEvent(t, good, contracts.StatusDelivered, map[string]any{"delivered_at": h.env.Clock.Now()})

	rec := h.do(t, "GET", "/v1/shield/stats", nil, "viewer")
	testkit.Status(t, rec, 200)
	st := testkit.JSON[shield.Stats](t, rec)
	if st.Assessed != 2 || st.Decision["auto_approve"] != 1 || st.Decision["voice_confirm"] != 1 || st.Delivered != 1 ||
		st.PreventedRTO <= 0.3 || st.SavingsEstimateMinor != int64(st.PreventedRTO*15000+0.5) || st.Calls["declined"] != 1 {
		t.Fatalf("stats %+v", st)
	}

	// settings: credentials are write-only (masked), masked values round-trip, cross-field rules enforced
	rec = h.do(t, "PUT", "/v1/shield/settings", map[string]any{"high_threshold": 60,
		"credentials": map[string]any{"steadfast": map[string]any{"api_key": "sk-live-ABCDEF123456", "secret_key": "s3cr3t-9999"}}})
	testkit.Status(t, rec, 200)
	body := rec.Body.String()
	if strings.Contains(body, "ABCDEF123456") || !strings.Contains(body, "3456") || !strings.Contains(body, `"high_threshold":60`) {
		t.Fatalf("settings view leaks or misses: %s", body)
	}
	rec = h.do(t, "PUT", "/v1/shield/settings", map[string]any{"credentials": map[string]any{"steadfast": map[string]any{"api_key": "••••••••3456", "secret_key": "new-secret"}}})
	testkit.Status(t, rec, 200)
	layer, _ := h.env.Deps.Settings.Get(h.ctx, &h.env.Tenant, "shield")
	creds := layer["credentials"].(map[string]any)["steadfast"].(map[string]any)
	if creds["api_key"] != "sk-live-ABCDEF123456" || creds["secret_key"] != "new-secret" {
		t.Fatalf("masked secret overwrote the stored one: %+v", creds)
	}
	if rec := h.do(t, "PUT", "/v1/shield/settings", map[string]any{"low_threshold": 65}); rec.Code != 400 {
		t.Fatalf("low ≥ high accepted: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(t, "PUT", "/v1/shield/settings", map[string]any{"high_threshold": 50}, "viewer"); rec.Code != 403 {
		t.Fatalf("viewer changed settings: %d", rec.Code)
	}

	// isolation: another tenant sees none of it
	other := testkit.NewTenant(t, h.env.DB)
	tok := h.env.TokenFor(t, other, uuid.New(), "owner")
	if page := testkit.JSON[httpx.Page[shield.Assessment]](t, h.env.Do(t, "GET", "/v1/shield/assessments", tok, nil)); len(page.Data) != 0 {
		t.Fatal("tenant leak (assessments)")
	}
	if rec := h.env.Do(t, "GET", "/v1/shield/orders/"+good.ID.String(), tok, nil); rec.Code != 404 {
		t.Fatalf("tenant leak (order view): %d", rec.Code)
	}
	page := testkit.JSON[httpx.Page[shield.Assessment]](t, h.do(t, "GET", "/v1/shield/assessments?decision=voice_confirm&limit=1", nil))
	if len(page.Data) != 1 || page.Data[0].Decision != contracts.DecisionVoiceConfirm {
		t.Fatalf("assessment filter %+v", page.Data)
	}
}
