package shield_test

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// seededPaidAdvance seeds the demo history for a ready-for-dispatch order whose prank contact paid its ৳60 advance:
// a paid advance on the payments rail with no payments attempt (BUG-0523), as on a seeded stack.
func seededPaidAdvance(t *testing.T, h *harness) (contracts.OrderSnapshot, shield.AdvancePayment) {
	t.Helper()
	now := h.env.Clock.Now()
	cid := ids.New()
	h.contacts.byID[cid] = contracts.Contact{ID: cid, Name: "Contact 40", Phone: crmPhone(40)}
	o := h.newOrder(t, crmPhone(40), 150000, 6000)
	delete(h.contacts.byID, *o.ContactID)
	o.ContactID, o.Status = &cid, contracts.StatusReadyForDispatch
	placed := now.Add(-6 * time.Hour)
	o.ConfirmedAt, o.CreatedAt, o.UpdatedAt = &placed, placed, placed.Add(time.Hour)
	o.Totals.Paid.Minor, o.Totals.Due.Minor = 6000, o.Totals.Total.Minor-6000
	delete(h.orders.orders, o.ID)
	h.orders.byContact = map[uuid.UUID][]uuid.UUID{}
	h.orders.put(o)
	must.NoErr(t, findShield(t, h).(module.Seeder).Seed(h.ctx, h.env.Deps, h.env.Tenant), "seed")
	v := h.view(t, o.ID)
	if len(v.Advances) != 1 || v.Advances[0].Status != shield.PayPaid || v.Advances[0].PaymentAttemptID != nil || v.Advances[0].Rail != shield.RailPayments {
		t.Fatalf("setup: seeded advances %+v", v.Advances)
	}
	return o, v.Advances[0]
}

func (h *harness) recordRefund(t *testing.T, adv shield.AdvancePayment, body map[string]any, roles ...string) (int, string, shield.AdvancePayment) {
	t.Helper()
	rec := h.do(t, "POST", "/v1/shield/advance-payments/"+adv.ID.String()+"/record-refund", body, roles...)
	if rec.Code != 200 {
		return rec.Code, testkit.ProblemCode(rec), shield.AdvancePayment{}
	}
	return rec.Code, "", testkit.JSON[shield.AdvancePayment](t, rec)
}

// TestRecordOutsideRefundClearsTheClock (BUG-1021): a seeded paid advance has no payment Owletly can refund. Cancelling
// its order started the refund clock, the automatic refund answered refund_outside_owletly and the merchant was told to
// refund from the bKash merchant panel, but nothing in Shield could record that refund: the advance stayed paid, the
// card kept showing "Refund due/overdue" and the overdue alert fired at the deadline. POST …/record-refund records it
// (amount and the provider's reference, audited): the refunded amount grows, and once nothing is held the clock stops.
func TestRecordOutsideRefundClearsTheClock(t *testing.T) {
	h := newHarness(t)
	o, adv := seededPaidAdvance(t, h)
	if adv.RefundOutside != shield.RefundOutsideNoOnlinePayment {
		t.Fatalf("seeded advance refund_outside %q", adv.RefundOutside)
	}
	// the order is cancelled: refund clock, the automatic refund cannot be made
	h.orders.setStatus(o.ID, contracts.StatusCancelled)
	h.orderEvent(t, o, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed their mind"})
	h.settle(t)
	due := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue)
	if len(due) == 0 || due[len(due)-1]["failure_code"] != "refund_outside_owletly" || due[len(due)-1]["automatic"] != false {
		t.Fatalf("refund_due %+v", due)
	}
	adv = h.view(t, o.ID).Advances[0]
	if adv.Status != shield.PayPaid || adv.RefundDueAt == nil {
		t.Fatalf("after the cancellation %+v", adv)
	}
	// the refund itself still says where to refund, and now how to record it
	rec := h.do(t, "POST", "/v1/shield/advance-payments/"+adv.ID.String()+"/refund", map[string]any{"reason": "customer asked"})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "refund_outside_owletly" || !strings.Contains(rec.Body.String(), "record-refund") {
		t.Fatalf("refund of a seeded advance: %d %s", rec.Code, rec.Body)
	}

	// validation and permissions
	for _, bad := range []map[string]any{
		{"reason": "refunded from the bKash panel"},                            // no reference
		{"reference": "BK", "reason": "refunded from the bKash panel"},         // too short
		{"reference": "BKRF1021A", "reason": "x"},                              // no reason
		{"reference": "BKRF1021A", "reason": "refunded", "amount_minor": 0},    // nothing
		{"reference": "BKRF1021A", "reason": "refunded", "amount_minor": 6001}, // more than held
	} {
		if code, _, _ := h.recordRefund(t, adv, bad); code != 400 && code != 422 {
			t.Fatalf("invalid record %v: %d", bad, code)
		}
	}
	if code, _, _ := h.recordRefund(t, adv, map[string]any{"reference": "BKRF1021A", "reason": "refunded"}, "viewer"); code != 403 {
		t.Fatalf("a viewer records a refund: %d", code)
	}

	// ৳20 refunded first: ৳40 still held, the clock runs on
	code, _, part := h.recordRefund(t, adv, map[string]any{"reference": "BKRF1021A", "reason": "refunded from the bKash panel", "amount_minor": 2000})
	if code != 200 || part.Status != shield.PayRefunded || part.RefundedAmountMinor == nil || *part.RefundedAmountMinor != 2000 ||
		part.NetPaid() != 4000 || part.RefundDueAt == nil || part.RefundRef == nil || *part.RefundRef != "BKRF1021A" ||
		part.RefundOutside != shield.RefundOutsideNoOnlinePayment {
		t.Fatalf("partial record: %d %+v", code, part)
	}
	// the rest: nothing held, the clock stops
	code, _, full := h.recordRefund(t, part, map[string]any{"reference": "BKRF1021B", "reason": "refunded the rest"})
	if code != 200 || full.NetPaid() != 0 || full.RefundDueAt != nil || full.RefundDueReason != nil || full.RefundOutside != "" ||
		*full.RefundedAmountMinor != 6000 {
		t.Fatalf("full record: %d %+v", code, full)
	}
	if v := h.view(t, o.ID).Advances[0]; v.RefundDueAt != nil || v.NetPaid() != 0 {
		t.Fatalf("stored advance %+v", v)
	}
	if code, problem, _ := h.recordRefund(t, full, map[string]any{"reference": "BKRF1021C", "reason": "again"}); code != 409 || problem != "not_refundable" {
		t.Fatalf("record with nothing held: %d %s", code, problem)
	}
	rf := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefunded)
	if len(rf) != 2 || rf[0]["amount_minor"] != float64(2000) || rf[1]["amount_minor"] != float64(4000) || rf[1]["refunded_total_minor"] != float64(6000) ||
		rf[1]["recorded_outside"] != true || rf[1]["rail"] != shield.RailPayments || rf[1]["refund_ref"] != "BKRF1021B" {
		t.Fatalf("refunded events %+v", rf)
	}
	if n := h.queryInt(t, h.env.Tenant, `SELECT count(*)::int FROM platform.audit_log WHERE action = 'shield.advance_fee.refund_recorded'
		AND resource_id = $1`, adv.ID.String()); n != 2 {
		t.Fatalf("%d audit entries", n)
	}
	// the deadline passes: nothing is overdue
	h.advance(t, 11*24*time.Hour)
	if n := len(h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundOverdue)); n != 0 {
		t.Fatalf("overdue after the refund was recorded: %d", n)
	}
}

// TestRecordOutsideRefundOnlyWhenOwletlyCannotRefund (BUG-1021): an advance Owletly refunds itself (a bKash payment
// within its 60-day window, a paid wallet-rail advance) is refunded through …/refund, never recorded by hand (409
// refund_through_owletly); past bKash's refund window it can only be refunded outside Owletly, and is recorded.
func TestRecordOutsideRefundOnlyWhenOwletlyCannotRefund(t *testing.T) {
	h := newPayHarness(t)
	o, token := h.advanceOrder(t, "+8801711001021", 150000, 12000)
	h.complete(t, h.payWith(t, token, "bkash"), payment.OutcomeApprove)
	adv := h.view(t, o.ID).Advances[0]
	if adv.Status != shield.PayPaid || adv.PaymentAttemptID == nil || adv.RefundOutside != "" {
		t.Fatalf("setup: %+v", adv)
	}
	body := map[string]any{"reference": "BKRF1021W", "reason": "refunded from the bKash panel"}
	if code, problem, _ := h.recordRefund(t, adv, body); code != 409 || problem != "refund_through_owletly" {
		t.Fatalf("record a refund Owletly can make: %d %s", code, problem)
	}
	// 61 days later bKash refuses the refund: it is made outside Owletly and recorded
	h.env.Clock.Advance(61 * 24 * time.Hour)
	rec := h.do(t, "POST", "/v1/shield/advance-payments/"+adv.ID.String()+"/refund", map[string]any{"reason": "late return"})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "refund_window_closed" || !strings.Contains(rec.Body.String(), "record-refund") {
		t.Fatalf("refund after 60 days: %d %s", rec.Code, rec.Body.String())
	}
	if v := h.view(t, o.ID).Advances[0]; v.RefundOutside != shield.RefundOutsideWindowClosed {
		t.Fatalf("refund_outside after 60 days: %q", v.RefundOutside)
	}
	code, _, got := h.recordRefund(t, adv, body)
	if code != 200 || got.NetPaid() != 0 || got.Status != shield.PayRefunded {
		t.Fatalf("record after the window: %d %+v", code, got)
	}
	// payments never refunded it: the attempt still shows the capture (the merchant records the refund in Books)
	if a, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, *adv.PaymentAttemptID); err != nil || a.AmountRefunded.Minor != 0 {
		t.Fatalf("payments attempt %+v %v", a.AmountRefunded, err)
	}
}

// TestRecordOutsideRefundOfAWalletRest (BUG-1021): the deprecated wallet rail refunds a paid advance once; what a
// partial refund left can only go back outside Owletly, and is recorded.
func TestRecordOutsideRefundOfAWalletRest(t *testing.T) {
	h := newHarness(t)
	o, token := h.advanceOrder(t, "+8801711001031", 250000, 12500)
	h.payWithBkash(t, token)
	adv := h.view(t, o.ID).Advances[0]
	if adv.Status != shield.PayPaid || adv.Rail != shield.RailWallet || adv.Provider != "bkash" || adv.RefundOutside != "" {
		t.Fatalf("setup: %+v", adv)
	}
	body := map[string]any{"reference": "BKRF1031", "reason": "refunded the rest from the bKash panel"}
	if code, problem, _ := h.recordRefund(t, adv, body); code != 409 || problem != "refund_through_owletly" {
		t.Fatalf("record a paid wallet advance: %d %s", code, problem)
	}
	rec := h.do(t, "POST", "/v1/shield/advance-payments/"+adv.ID.String()+"/refund", map[string]any{"reason": "part refunded", "amount_minor": 2500})
	testkit.Status(t, rec, 200)
	paid := *adv.PaidAmountMinor
	// the refund's answer says so too, like every read of the advance
	if got := testkit.JSON[shield.AdvancePayment](t, rec); got.NetPaid() != paid-2500 || got.RefundOutside != shield.RefundOutsideWalletRest {
		t.Fatalf("partial wallet refund answered %+v", got)
	}
	if v := h.view(t, o.ID).Advances[0]; v.Status != shield.PayRefunded || v.NetPaid() != paid-2500 || v.RefundOutside != shield.RefundOutsideWalletRest {
		t.Fatalf("after the partial wallet refund %+v", v)
	}
	// the wallet is not asked for the rest: it is refunded outside Owletly (BUG-1021 review: this said not_refundable)
	rec = h.do(t, "POST", "/v1/shield/advance-payments/"+adv.ID.String()+"/refund", map[string]any{"reason": "the rest"})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "refund_outside_owletly" || !strings.Contains(rec.Body.String(), "record-refund") {
		t.Fatalf("refund of the wallet rest: %d %s", rec.Code, rec.Body.String())
	}
	code, _, got := h.recordRefund(t, adv, body)
	if code != 200 || got.NetPaid() != 0 || *got.RefundedAmountMinor != paid {
		t.Fatalf("record the wallet rest: %d %+v", code, got)
	}
	if n := h.walletRefunds(t, adv); n != 1 {
		t.Fatalf("wallet refunds: %d", n)
	}
}

// TestRecordOutsideRefundOnTheWalletRail (BUG-1021 review): a paid advance on the deprecated wallet rail that the
// wallet cannot refund was offered only "Refund to the customer", and record-refund answered refund_through_owletly.
// bKash refuses a refund past its 60-day window (2071) and Nagad's wallet connection has no refund call, so the advance
// stayed paid, the refund clock ran on and the overdue alert fired. Both are now refunded outside Owletly and recorded;
// the wallet is never asked.
func TestRecordOutsideRefundOnTheWalletRail(t *testing.T) {
	t.Run("bKash past its refund window", func(t *testing.T) {
		h := newHarness(t)
		o, token := h.advanceOrder(t, "+8801711001041", 250000, 12500)
		h.payWithBkash(t, token)
		adv := h.view(t, o.ID).Advances[0]
		if adv.Status != shield.PayPaid || adv.Rail != shield.RailWallet || adv.Provider != "bkash" || adv.RefundOutside != "" {
			t.Fatalf("setup: %+v", adv)
		}
		// 61 days later the order is cancelled: the refund clock starts and the automatic refund is refused at once
		h.env.Clock.Advance(61 * 24 * time.Hour)
		if v := h.view(t, o.ID).Advances[0]; v.RefundOutside != shield.RefundOutsideWindowClosed {
			t.Fatalf("refund_outside after 61 days: %q", v.RefundOutside)
		}
		h.orders.setStatus(o.ID, contracts.StatusCancelled)
		h.orderEvent(t, o, contracts.StatusCancelled, map[string]any{"cancel_reason": "customer changed their mind"})
		h.settle(t)
		due := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundDue)
		if len(due) == 0 || due[len(due)-1]["failure_code"] != "refund_window_closed" || due[len(due)-1]["automatic"] != false {
			t.Fatalf("refund_due %+v", due)
		}
		adv = h.view(t, o.ID).Advances[0]
		if adv.Status != shield.PayPaid || adv.RefundDueAt == nil {
			t.Fatalf("after the cancellation %+v", adv)
		}
		rec := h.do(t, "POST", "/v1/shield/advance-payments/"+adv.ID.String()+"/refund", map[string]any{"reason": "late cancellation"})
		if rec.Code != 422 || testkit.ProblemCode(rec) != "refund_window_closed" || !strings.Contains(rec.Body.String(), "record-refund") {
			t.Fatalf("refund after 60 days: %d %s", rec.Code, rec.Body.String())
		}
		code, _, got := h.recordRefund(t, adv, map[string]any{"reference": "BKRF1041", "reason": "refunded from the bKash panel"})
		if code != 200 || got.Status != shield.PayRefunded || got.NetPaid() != 0 || got.RefundDueAt != nil || got.RefundDueReason != nil ||
			got.RefundOutside != "" {
			t.Fatalf("record after the window: %d %+v", code, got)
		}
		if n := h.walletRefunds(t, adv); n != 0 {
			t.Fatalf("wallet refunds: %d", n)
		}
		rf := h.outbox(t, h.env.Tenant, shield.EvAdvanceRefunded)
		if len(rf) != 1 || rf[0]["recorded_outside"] != true || rf[0]["rail"] != shield.RailWallet || rf[0]["refund_ref"] != "BKRF1041" {
			t.Fatalf("refunded events %+v", rf)
		}
		h.advance(t, 11*24*time.Hour)
		if n := len(h.outbox(t, h.env.Tenant, shield.EvAdvanceRefundOverdue)); n != 0 {
			t.Fatalf("overdue after the refund was recorded: %d", n)
		}
	})

	t.Run("Nagad has no refund call", func(t *testing.T) {
		h := newHarness(t)
		o, token := h.advanceOrder(t, "+8801711001051", 250000, 12500)
		h.payWithNagad(t, token)
		adv := h.view(t, o.ID).Advances[0]
		if adv.Status != shield.PayPaid || adv.Rail != shield.RailWallet || adv.RefundOutside != shield.RefundOutsideNoRefundAPI {
			t.Fatalf("setup: %+v", adv)
		}
		rec := h.do(t, "POST", "/v1/shield/advance-payments/"+adv.ID.String()+"/refund", map[string]any{"reason": "customer asked"})
		if rec.Code != 422 || testkit.ProblemCode(rec) != "refund_outside_owletly" || !strings.Contains(rec.Body.String(), "Nagad merchant panel") ||
			!strings.Contains(rec.Body.String(), "record-refund") {
			t.Fatalf("refund of a Nagad wallet advance: %d %s", rec.Code, rec.Body.String())
		}
		if n := h.queryInt(t, h.env.Tenant, `SELECT count(*)::int FROM shield.advance_payments WHERE id = $1 AND status = 'paid'
			AND refund_started_at IS NULL`, adv.ID); n != 1 {
			t.Fatal("a refused refund left a claim")
		}
		code, _, got := h.recordRefund(t, adv, map[string]any{"reference": "NGRF1051", "reason": "refunded from the Nagad panel", "amount_minor": 5000})
		if code != 200 || got.Status != shield.PayRefunded || got.NetPaid() != *adv.PaidAmountMinor-5000 || got.RefundOutside != shield.RefundOutsideWalletRest {
			t.Fatalf("partial record: %d %+v", code, got)
		}
		code, _, got = h.recordRefund(t, got, map[string]any{"reference": "NGRF1052", "reason": "refunded the rest"})
		if code != 200 || got.NetPaid() != 0 || got.RefundOutside != "" {
			t.Fatalf("record the rest: %d %+v", code, got)
		}
		if n := h.walletRefunds(t, adv); n != 0 {
			t.Fatalf("wallet refunds: %d", n)
		}
	})
}

// walletRefunds counts the wallet simulator's refunds of a wallet-rail advance's payment.
func (h *harness) walletRefunds(t *testing.T, adv shield.AdvancePayment) int {
	t.Helper()
	n := 0
	for _, r := range h.walletSim(t, adv.Provider).Refunds() {
		if adv.ProviderPaymentID != nil && r.PaymentID == *adv.ProviderPaymentID {
			n++
		}
	}
	return n
}

// payWithBkash pays a wallet-rail advance on shield's page with bKash (the callback triggers the server-side execute).
func (h *harness) payWithBkash(t *testing.T, token string) shield.PayStart {
	t.Helper()
	rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "bkash"})
	start := testkit.StatusJSON[shield.PayStart](t, rec, 200)
	u, _ := url.Parse(start.RedirectURL)
	testkit.Status(t, h.env.Do(t, "GET", "/hooks/shield/bkash/callback?"+u.RawQuery, "", nil, "Accept", "application/json"), 200)
	return start
}
