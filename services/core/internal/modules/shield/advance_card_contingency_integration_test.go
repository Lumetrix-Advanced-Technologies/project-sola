package shield_test

import (
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// TestAdvanceFeeByCardContingency: the Bangladesh card contingency (D-585 / D-586) on the advance-fee page. Dormant,
// the page offers the wallets only; once the operator switches payments.bd_card_contingency on and the merchant
// enables its own SSLCommerz store, "Card (Visa / Mastercard)" appears next to bKash and Nagad (saying the shop is paid
// directly), the advance is paid by card through payments exactly like a wallet advance, and a cancelled order's
// advance is refunded through SSLCommerz — pending until SSLCommerz reports it done (the reconcile job asks), then
// recorded once.
func TestAdvanceFeeByCardContingency(t *testing.T) {
	h := newPayHarness(t)
	o0, tok0 := h.advanceOrder(t, "+8801711000701", 150000, 12000)
	if pv := h.publicView(t, tok0); strings.Join(pv.Providers, ",") != "bkash,nagad" {
		t.Fatalf("dormant: %v", pv.Providers)
	}
	if rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+tok0+"/pay", "", map[string]any{"provider": "sslcommerz"}); rec.Code != 400 {
		t.Fatalf("card while dormant: %d %s", rec.Code, rec.Body.String())
	}
	_ = o0

	h.setFlag(t, h.env.Tenant, "payments.bd_card_contingency", true)
	testkit.Status(t, h.env.Do(t, "POST", "/v1/payments/providers/sslcommerz/enable", h.env.Token(t), nil), 200)
	o, token := h.advanceOrder(t, "+8801711000702", 150000, 12000)
	pv := h.publicView(t, token)
	if strings.Join(pv.Providers, ",") != "bkash,nagad,sslcommerz" || pv.Provider != "bkash" || len(pv.ProviderOptions) != 3 {
		t.Fatalf("contingency on: %v (%s) %+v", pv.Providers, pv.Provider, pv.ProviderOptions)
	}
	card := pv.ProviderOptions[2]
	if card.Name != "sslcommerz" || card.Label != "Card (Visa / Mastercard)" || card.LabelBN == "" || card.RefundMode != contracts.PaymentRefundModeAPI ||
		!strings.Contains(card.Note, "pay the shop directly") || card.NoteBN == "" || pv.ProviderOptions[0].Note != "" {
		t.Fatalf("card option %+v", card)
	}

	// declined card, then paid by card
	s1 := h.payWith(t, token, "sslcommerz")
	if s1.Provider != "sslcommerz" || s1.Rail != shield.RailPayments || s1.AttemptID == nil {
		t.Fatalf("pay start %+v", s1)
	}
	a1, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, *s1.AttemptID)
	if err != nil || a1.Provider != "sslcommerz" || a1.Purpose != contracts.PaymentPurposeAdvanceFee || a1.RefID != o.ID || a1.Amount.Minor != 12000 {
		t.Fatalf("payments attempt %+v %v", a1, err)
	}
	h.complete(t, s1, payment.OutcomeDecline)
	if st := h.orders.status(o.ID); st != contracts.StatusAdvanceRequired {
		t.Fatalf("declined: %s", st)
	}
	s2 := h.payWith(t, token, "sslcommerz")
	h.complete(t, s2, payment.OutcomeApprove)
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("paid by card: order is %s", st)
	}
	advs := h.view(t, o.ID).Advances
	if len(advs) != 1 || advs[0].Status != shield.PayPaid || advs[0].Provider != "sslcommerz" || advs[0].Unallocated {
		t.Fatalf("advance %+v", advs)
	}
	if paid := h.outbox(t, h.env.Tenant, shield.EvAdvancePaid); len(paid) != 1 || paid[0]["provider"] != "sslcommerz" || paid[0]["rail"] != "payments" {
		t.Fatalf("advance_fee.paid %+v", paid)
	}

	// the order is cancelled: the advance goes back through SSLCommerz — initiated (pending), then done
	h.orders.setStatus(o.ID, contracts.StatusCancelled)
	h.orderEvent(t, o, contracts.StatusCancelled, map[string]any{"cancel_reason": "out of stock"})
	h.settle(t)
	if as := h.attemptsOf(t, o.ID); len(as) == 0 || as[0].AmountRefunded.Minor != 0 {
		t.Fatalf("an SSLCommerz refund is pending until SSLCommerz reports it: %+v", as)
	}
	h.advance(t, 10*time.Minute) // payments' reconcile job asks SSLCommerz for the refund's status
	adv := h.view(t, o.ID).Advances[0]
	if adv.Status != shield.PayRefunded || adv.RefundedAmountMinor == nil || *adv.RefundedAmountMinor != 12000 || adv.RefundDueAt != nil {
		t.Fatalf("after the card refund %+v", adv)
	}
	if rf := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefunded); len(rf) != 1 || rf[0]["provider"] != "sslcommerz" {
		t.Fatalf("refunded events %+v", rf)
	}

	// the operator switches the contingency off again: new advances are wallets only
	h.setFlag(t, h.env.Tenant, "payments.bd_card_contingency", false)
	_, tok3 := h.advanceOrder(t, "+8801711000703", 150000, 12000)
	if pv := h.publicView(t, tok3); strings.Join(pv.Providers, ",") != "bkash,nagad" {
		t.Fatalf("switched off: %v", pv.Providers)
	}
}
