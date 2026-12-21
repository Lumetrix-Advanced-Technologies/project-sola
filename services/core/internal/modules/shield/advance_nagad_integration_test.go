package shield_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/shield"
)

// TestAdvanceFeeWithNagad: the shopper chooses Nagad on the advance page (founders' decision 2026-12-02: bKash and
// Nagad are both first-class); the payments attempt records the chosen provider. A decline and an expired attempt
// only close that attempt; an approval pays the advance (Nagad completes on its side: no execute step) and the
// shopper comes back through Nagad's unsigned callback, which payments pulls to verify (D-057).
func TestAdvanceFeeWithNagad(t *testing.T) {
	h := newPayHarness(t)
	o, token := h.advanceOrder(t, "+8801711000603", 150000, 12000)

	// declined at Nagad
	s1 := h.payWith(t, token, "nagad")
	if s1.Provider != "nagad" || s1.Rail != shield.RailPayments || s1.AttemptID == nil {
		t.Fatalf("pay start %+v", s1)
	}
	a1, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, *s1.AttemptID)
	if err != nil || a1.Provider != "nagad" || a1.Purpose != contracts.PaymentPurposeAdvanceFee || a1.RefID != o.ID || a1.Amount.Minor != 12000 {
		t.Fatalf("payments attempt %+v %v", a1, err)
	}
	h.complete(t, s1, payment.OutcomeDecline)
	if st := h.orders.status(o.ID); st != contracts.StatusAdvanceRequired {
		t.Fatalf("declined: order is %s", st)
	}
	if pv := h.publicView(t, token); pv.Status != "awaiting_payment" || pv.FailureCode == "" || pv.NextAction != nil {
		t.Fatalf("after the decline %+v", pv)
	}

	// abandoned on Nagad's page: the attempt expires (payments' attempt_ttl_minutes), the advance stays open
	s2 := h.payWith(t, token, "nagad")
	if *s2.AttemptID == *s1.AttemptID {
		t.Fatal("a closed attempt was reused")
	}
	h.advance(t, 31*time.Minute)
	if a, _ := h.pay.GetAttempt(h.ctx, h.env.Tenant, *s2.AttemptID); a.Status != contracts.PaymentExpired {
		t.Fatalf("nagad attempt after its ttl: %s", a.Status)
	}
	if pv := h.publicView(t, token); pv.Status != "awaiting_payment" || pv.FailureCode != "payment_expired" {
		t.Fatalf("after the expiry %+v", pv)
	}

	// approved: the advance is paid by Nagad, the order moves on
	s3 := h.payWith(t, token, "nagad")
	page := h.complete(t, s3, payment.OutcomeApprove)
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("paid by nagad: order is %s", st)
	}
	advs := h.view(t, o.ID).Advances
	if len(advs) != 1 || advs[0].Status != shield.PayPaid || advs[0].Provider != "nagad" || advs[0].PaymentAttemptID == nil ||
		*advs[0].PaymentAttemptID != *s3.AttemptID || advs[0].Unallocated {
		t.Fatalf("advance %+v", advs)
	}
	if paid := h.outbox(t, h.env.Tenant, shield.EvAdvancePaid); len(paid) != 1 || paid[0]["provider"] != "nagad" || paid[0]["rail"] != "payments" {
		t.Fatalf("advance_fee.paid %+v", paid)
	}
	if n := h.queryInt(t, h.env.Tenant, `SELECT count(*)::int FROM shield.advance_payment_attempts WHERE order_id=$1 AND provider='nagad'`, o.ID); n != 3 {
		t.Fatalf("nagad attempts recorded: %d", n)
	}
	// Nagad's return (?payment_ref_id=&status=Success, unsigned) goes through payments' return page to shield's
	if !strings.Contains(page.RedirectURL, "payment_ref_id=") {
		t.Fatalf("nagad return url %q", page.RedirectURL)
	}
	rec := h.env.Do(t, "GET", pathOf(t, page.RedirectURL), "", nil)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "/public/v1/shield/advance/") {
		t.Fatalf("payments return: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	rec = h.env.Do(t, "GET", pathOf(t, rec.Header().Get("Location")), "", nil)
	if rec.Code != http.StatusFound || !strings.Contains(rec.Header().Get("Location"), "payment=paid") {
		t.Fatalf("shield return: %d %s", rec.Code, rec.Header().Get("Location"))
	}

	// the advance requested while bKash is killed defaults to Nagad (the first usable provider)
	h.setFlag(t, h.env.Tenant, "payments.provider.bkash.enabled", false)
	_, tok2 := h.advanceOrder(t, "+8801711000613", 150000, 12000)
	if pv := h.publicView(t, tok2); strings.Join(pv.Providers, ",") != "nagad" || pv.Provider != "nagad" {
		t.Fatalf("bkash killed: %v (%s)", pv.Providers, pv.Provider)
	}
	if s := h.payWith(t, tok2, ""); s.Provider != "nagad" {
		t.Fatalf("default provider with bkash killed: %+v", s)
	}
}
