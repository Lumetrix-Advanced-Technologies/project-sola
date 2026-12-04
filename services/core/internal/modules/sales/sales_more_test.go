package sales_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// publishAt writes an event to the outbox (tenant tx) with an explicit occurred_at.
func (h *harness) publishAt(t *testing.T, typ string, at time.Time, data any) {
	t.Helper()
	ctx := context.Background()
	err := h.env.DB.InTenantTx(ctx, h.env.Tenant, func(tx pgx.Tx) error {
		evt, err := events.New(h.env.Tenant, typ, ids.New().String(), data)
		if err != nil {
			return err
		}
		evt.OccurredAt = at
		return h.env.Deps.Bus.PublishTx(ctx, tx, evt)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Shield registered but disabled for the tenant: sales learns it from
// ops.module.disabled (it may not read platform enablement) and auto-approves;
// stale/out-of-order enablement events are ignored.
func TestShieldDisabledForTenantAutoApproves(t *testing.T) {
	h := setup(t)
	ports.Replace[contracts.Risk](h.env.Deps.Ports, fakeRisk{})
	body := orderBody(ln(h.panjabi.ID, "1"))
	body["submit"] = true
	if o := h.create(t, body); o.Status != contracts.StatusPendingVerification {
		t.Fatalf("shield enabled (no record): %s", o.Status)
	}
	t0 := time.Now().UTC()
	h.publishAt(t, "ops.module.disabled", t0, map[string]any{"module_id": "shield", "by": "ops"})
	h.publishAt(t, "ops.module.enabled", t0.Add(-time.Hour), map[string]any{"module_id": "shield"}) // older: ignored
	h.publishAt(t, "ops.module.disabled", t0, map[string]any{"module_id": "pulse"})                 // other module
	h.env.Drain(t)
	if o := h.create(t, body); o.Status != contracts.StatusReadyForDispatch {
		t.Fatalf("shield disabled for tenant: %s", o.Status)
	}
	h.publishAt(t, "ops.module.enabled", t0.Add(time.Minute), map[string]any{"module_id": "shield"})
	h.env.Drain(t)
	if o := h.create(t, body); o.Status != contracts.StatusPendingVerification {
		t.Fatalf("shield re-enabled: %s", o.Status)
	}
	// manual mode never auto-approves, even without shield
	h.publishAt(t, "ops.module.disabled", t0.Add(2*time.Minute), map[string]any{"module_id": "shield"})
	h.env.Drain(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	if o := h.create(t, body); o.Status != contracts.StatusPendingVerification {
		t.Fatalf("manual mode: %s", o.Status)
	}
}

// Template products with variants cannot be ordered; a variant line keeps
// its template id, published as variant_id/parent_product_id.
func TestVariantsOnOrders(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	tpl, vs := h.cat.addVariants("KR-COT", "Cotton Kurti", 180000, "M", "L")
	h.inv.stock(vs[1].ID, 5)
	rec := h.do(t, "POST", "/orders", "sales", orderBody(ln(tpl.ID, "1")))
	if rec.Code != 422 || testkit.ProblemCode(rec) != "variant_required" {
		t.Fatalf("template ordered: %d %s", rec.Code, rec.Body)
	}
	o := h.create(t, orderBody(ln(vs[1].ID, "2")))
	l := o.Lines[0]
	if l.ProductID != vs[1].ID || l.ParentProductID == nil || *l.ParentProductID != tpl.ID || l.Attributes["size"] != "L" {
		t.Fatalf("variant line: %+v", l)
	}
	o = testkit.JSON[sales.Order](t, h.do(t, "POST", "/orders/"+o.ID.String()+"/confirm", "sales", nil))
	if o.Lines[0].ParentProductID == nil || *o.Lines[0].ParentProductID != tpl.ID {
		t.Fatalf("parent lost on confirm re-quote: %+v", o.Lines[0])
	}
	evs := h.events(t, o.ID.String())
	last := evs[len(evs)-1]
	if last.Type != "sales.order.pending_verification" {
		t.Fatalf("last event %s", last.Type)
	}
	line := last.Data["lines"].([]any)[0].(map[string]any)
	if line["variant_id"] != vs[1].ID.String() || line["parent_product_id"] != tpl.ID.String() || line["product_id"] != vs[1].ID.String() {
		t.Fatalf("event line: %v", line)
	}
	// a standalone product has no variant id
	o = h.create(t, orderBody(ln(h.panjabi.ID, "1")))
	if o.Lines[0].ParentProductID != nil {
		t.Fatalf("standalone product got a parent: %+v", o.Lines[0])
	}
}

// A gift_product voucher's zero-priced line survives every re-pricing
// (address change, confirmation re-quote) — it used to be dropped.
func TestGiftVoucherSurvivesRepricing(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	vs := newFakeVouchers()
	vs.gift["FREEWRAP"] = h.wrap.ID
	ports.Replace[contracts.Vouchers](h.env.Deps.Ports, vs)
	body := orderBody(ln(h.panjabi.ID, "1"))
	body["voucher_code"] = "FREEWRAP"
	o := h.create(t, body)
	gift := func(o sales.Order) *sales.Line {
		for i := range o.Lines {
			if o.Lines[i].PriceRule == "voucher_gift" {
				return &o.Lines[i]
			}
		}
		return nil
	}
	if g := gift(o); g == nil || g.ProductID != h.wrap.ID || g.UnitPriceMinor != 0 || o.ItemsTotalMinor != 250000 {
		t.Fatalf("gift line on create: %+v items %d", o.Lines, o.ItemsTotalMinor)
	}
	rec := h.do(t, "PATCH", "/orders/"+o.ID.String(), "sales", map[string]any{
		"shipping_address": map[string]any{"line1": "Zindabazar 4", "district": "Sylhet"}, "version": o.Version})
	testkit.Status(t, rec, 200)
	o = testkit.JSON[sales.Order](t, rec)
	if gift(o) == nil || o.DeliveryChargeMinor != 13000 || len(o.Lines) != 2 {
		t.Fatalf("gift line dropped by address change: %+v delivery %d", o.Lines, o.DeliveryChargeMinor)
	}
	o = testkit.JSON[sales.Order](t, h.do(t, "POST", "/orders/"+o.ID.String()+"/confirm", "sales", nil))
	if o.Status != contracts.StatusPendingVerification || gift(o) == nil || len(o.Lines) != 2 || !vs.isRedeemed("FREEWRAP") {
		t.Fatalf("gift line after confirm: %s %+v", o.Status, o.Lines)
	}
}

// A percent voucher is re-validated at confirmation when the catalog price
// changed since the draft (its discount depends on the price).
func TestConfirmRevalidatesVoucherWhenPricesChange(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	vs := newFakeVouchers()
	vs.percent["EID10"] = 1000
	ports.Replace[contracts.Vouchers](h.env.Deps.Ports, vs)
	body := orderBody(ln(h.panjabi.ID, "2"))
	body["voucher_code"] = "EID10"
	o := h.create(t, body)
	if o.VoucherDiscountMinor != 50000 {
		t.Fatalf("draft discount %d", o.VoucherDiscountMinor)
	}
	h.cat.setQuote(h.panjabi.ID, contracts.Quote{Price: money.BDT(200000), Rule: "season", Available: true})
	o = testkit.JSON[sales.Order](t, h.do(t, "POST", "/orders/"+o.ID.String()+"/confirm", "sales", nil))
	// 2 × ৳2000 = ৳4000, 10% = ৳400; + ৳70 delivery
	if o.ItemsTotalMinor != 400000 || o.VoucherDiscountMinor != 40000 || o.TotalMinor != 367000 {
		t.Fatalf("confirm re-quote: items %d voucher %d total %d", o.ItemsTotalMinor, o.VoucherDiscountMinor, o.TotalMinor)
	}
}

// Bangla free text is capped without producing invalid UTF-8 (Postgres
// rejects a split multi-byte rune).
func TestLongBanglaNotesAreStored(t *testing.T) {
	h := setup(t)
	body := orderBody(ln(h.panjabi.ID, "1"))
	note := ""
	for len(note) < 2100 {
		note += "সন্ধ্যার পরে ডেলিভারি দিন। "
	}
	body["notes"] = note
	body["customer"] = map[string]any{"name": "নুসরাত জাহান নুসরাত জাহান নুসরাত জাহান নুসরাত জাহান নুসরাত জাহান নুসরাত জাহান নুসরাত জাহান নুসরাত জাহান", "phone": "01711000101"}
	o := h.create(t, body)
	if len(o.Notes) > 2000 || len(o.Notes) < 1990 {
		t.Fatalf("notes length %d", len(o.Notes))
	}
	got := testkit.JSON[sales.Order](t, h.do(t, "GET", "/orders/"+o.ID.String(), "viewer", nil))
	if got.Notes != o.Notes || got.Customer.Name != o.Customer.Name {
		t.Fatal("stored notes/name differ")
	}
}

// Editing the lines of a confirmed order whose voucher is already redeemed
// keeps the voucher's terms (play would reject re-validating it), capped at
// the new items total, and swaps the stock reservation.
func TestLineEditKeepsRedeemedVoucher(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	vs := newFakeVouchers()
	vs.percent["EID10"] = 1000
	ports.Replace[contracts.Vouchers](h.env.Deps.Ports, vs)
	body := orderBody(ln(h.panjabi.ID, "2"))
	body["voucher_code"] = "EID10"
	body["submit"] = true
	o := h.create(t, body)
	if o.Status != contracts.StatusPendingVerification || !vs.isRedeemed("EID10") || o.VoucherDiscountMinor != 50000 {
		t.Fatalf("submitted: %s redeemed=%v discount %d", o.Status, vs.isRedeemed("EID10"), o.VoucherDiscountMinor)
	}
	rec := h.do(t, "PUT", "/orders/"+o.ID.String()+"/lines", "sales", map[string]any{
		"lines": []any{ln(h.panjabi.ID, "1"), ln(h.wrap.ID, "1")}, "version": o.Version})
	testkit.Status(t, rec, 200)
	o2 := testkit.JSON[sales.Order](t, rec)
	// items ৳2500 + ৳50 = ৳2550; voucher keeps its ৳500; + ৳70 delivery
	if o2.VoucherDiscountMinor != 50000 || o2.ItemsTotalMinor != 255000 || o2.TotalMinor != 212000 || len(o2.Lines) != 2 {
		t.Fatalf("after edit: voucher %d items %d total %d lines %d", o2.VoucherDiscountMinor, o2.ItemsTotalMinor, o2.TotalMinor, len(o2.Lines))
	}
	if h.inv.status("order:"+o.ID.String()) != contracts.ReservationReleased || o2.ReservationStatus != "active" ||
		o2.ReservationRef == "order:"+o.ID.String() {
		t.Fatalf("reservation not swapped: old %s new %s/%s", h.inv.status("order:"+o.ID.String()), o2.ReservationRef, o2.ReservationStatus)
	}
	evs := h.events(t, o.ID.String())
	if last := evs[len(evs)-1]; last.Type != "sales.order.amended" || last.Data["total_before_minor"] != float64(457000) {
		t.Fatalf("amended event: %s %v", last.Type, last.Data["total_before_minor"])
	}
	// shrinking below the voucher caps it at the items total (never a negative total)
	rec = h.do(t, "PUT", "/orders/"+o.ID.String()+"/lines", "sales", map[string]any{"lines": []any{ln(h.wrap.ID, "1")}})
	testkit.Status(t, rec, 200)
	o3 := testkit.JSON[sales.Order](t, rec)
	if o3.VoucherDiscountMinor != 5000 || o3.TotalMinor != 7000 {
		t.Fatalf("capped voucher: %d total %d", o3.VoucherDiscountMinor, o3.TotalMinor)
	}
}

// The stale sweep leaves advance_required orders to the merchant by default
// (D-046: unpaid advance fees go to manual review); it is an opt-in status.
func TestStaleSweepAdvanceRequiredIsOptIn(t *testing.T) {
	h := setup(t)
	h.setSettings(t, map[string]any{"verification_mode": "manual"})
	b := orderBody(ln(h.panjabi.ID, "1"))
	b["submit"] = true
	adv := h.create(t, b)
	testkit.Status(t, h.transition(t, adv.ID, contracts.StatusAdvanceRequired, nil), 200)
	voice := h.create(t, b)
	testkit.Status(t, h.transition(t, voice.ID, contracts.StatusVoiceConfirming, nil), 200)
	h.env.Clock.Advance(73 * time.Hour)
	h.env.RunJobs(t, sales.JobStaleSweep)
	status := func(o sales.Order) contracts.OrderStatus {
		return testkit.JSON[sales.Order](t, h.do(t, "GET", "/orders/"+o.ID.String(), "viewer", nil)).Status
	}
	if status(adv) != contracts.StatusAdvanceRequired || status(voice) != contracts.StatusCancelled {
		t.Fatalf("default sweep: advance %s voice %s", status(adv), status(voice))
	}
	h.setSettings(t, map[string]any{"auto_cancel_statuses": []any{"pending_verification", "voice_confirming", "advance_required"}})
	h.env.Clock.Advance(time.Hour)
	h.env.RunJobs(t, sales.JobStaleSweep)
	if status(adv) != contracts.StatusCancelled {
		t.Fatalf("opted-in sweep: advance %s", status(adv))
	}
}
