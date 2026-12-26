package payments_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// preOrder makes o an order with a pre-order line (sales' OrderSnapshot.HasPreOrder: no stock to ship yet).
func (f *fakeOrders) preOrder(o contracts.OrderSnapshot) contracts.OrderSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	o.HasPreOrder = true
	f.orders[o.ID] = o
	return o
}

// attemptsOf counts the payment attempts of tenant.
func (h *harness) attemptsOf(t *testing.T, tenant uuid.UUID) int {
	t.Helper()
	return len(testkit.JSON[httpx.Page[payments.Attempt]](t, h.do(t, "GET", "/v1/payments/attempts", h.owner(t, tenant), nil)).Data)
}

// TestBUG1085OrderPrepaymentRefusedForAPreOrderInBangladesh: POST /v1/payments/attempts (the staff and API "send a
// payment link") opened an order prepayment for the whole price of a Bangladeshi order with a pre-order line, the
// case checkout refuses (BUG-1012): Bangladesh allows at most 10 % of the goods value in advance for goods not ready
// to ship (DCOG 2021 ৩.২.১০; D-541, D-1472). It now answers checkout's 422 prepayment_not_for_pre_order and opens no
// attempt. Another country has no such rule.
func TestBUG1085OrderPrepaymentRefusedForAPreOrderInBangladesh(t *testing.T) {
	h := newHarness(t)
	bd, au := h.tenant(t, "BD"), h.tenant(t, "AU")
	h.enable(t, bd, "bkash")
	h.enable(t, au, "stripe")

	o := h.orders.preOrder(h.orders.add(80000, "BDT"))
	body := map[string]any{"ref_id": o.ID, "return_url": "https://shop.test/ok"}
	testkit.Problem(t, h.do(t, "POST", "/v1/payments/attempts", h.owner(t, bd), body), 422, "prepayment_not_for_pre_order")
	if n := h.attemptsOf(t, bd); n != 0 {
		t.Fatalf("attempts opened for the pre-order: %d", n)
	}
	// the same order without the pre-order line is paid in full in advance as before
	plain := h.orders.add(80000, "BDT")
	testkit.Status(t, h.do(t, "POST", "/v1/payments/attempts", h.owner(t, bd), map[string]any{"ref_id": plain.ID, "return_url": "https://shop.test/ok"}), 201)

	// Australia: no advance cap for goods not ready to ship, the pre-order is paid first
	oAU := h.orders.preOrder(h.orders.add(12000, "AUD"))
	testkit.Status(t, h.do(t, "POST", "/v1/payments/attempts", h.owner(t, au), map[string]any{"ref_id": oAU.ID, "return_url": "https://shop.test/ok"}), 201)
}

// TestBUG1100OrderPrepaymentRefusedWhileGoodsAreNotReadyToShip: the same staff path collected 100 % in advance for
// any Bangladeshi order while the merchant said its goods are not ready to ship (shield's
// advance_fee_goods_ready_to_ship off), which checkout withholds (BUG-1012) and shield caps (BUG-0502). The
// attestation is read as checkout reads it (shield's setting; its default, ready, when shield is not installed):
// off → 422 prepayment_not_for_goods_not_ready and no attempt; back on → the link opens.
func TestBUG1100OrderPrepaymentRefusedWhileGoodsAreNotReadyToShip(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")
	h.enable(t, bd, "bkash")
	sp := shield.New().Manifest().Settings // shield's own key and default (ready); payments only reads it
	must.NoErr(t, h.env.Deps.Settings.Register(shield.ModuleID, sp.Schema, sp.Defaults))
	attest := func(ready bool) {
		t.Helper()
		_, err := h.env.Deps.Settings.Set(context.Background(), &bd, shield.ModuleID,
			map[string]any{"advance_fee_goods_ready_to_ship": ready}, "test")
		must.NoErr(t, err, "shield settings")
	}
	o := h.orders.add(80000, "BDT")
	body := map[string]any{"ref_id": o.ID, "return_url": "https://shop.test/ok"}
	tok := h.owner(t, bd)

	attest(false)
	testkit.Problem(t, h.do(t, "POST", "/v1/payments/attempts", tok, body), 422, "prepayment_not_for_goods_not_ready")
	if n := h.attemptsOf(t, bd); n != 0 {
		t.Fatalf("attempts opened while the goods are not ready: %d", n)
	}
	attest(true)
	rec := h.do(t, "POST", "/v1/payments/attempts", tok, body)
	if a := testkit.StatusJSON[payments.Attempt](t, rec, 201); a.Amount.Minor != 80000 || a.Purpose != contracts.PaymentPurposeOrderPrepayment {
		t.Fatalf("attempt once the goods are ready %+v", a)
	}
}
