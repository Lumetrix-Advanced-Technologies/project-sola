package shield_test

import (
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// TestOpenAdvanceIsRecappedWhenTheOrderIsPaidMeanwhile (BUG-1011): BUG-0198 capped the advance at the amount due when
// an attempt was created only. Sales does not tell shield about payments, so a link already sent kept asking the
// original amount for advance_fee_ttl_hours: a merchant who recorded a bank transfer of most of the order meanwhile
// let the shopper still pay the full advance and overpay. Now the pay page, the request and the reminder re-check the
// open advance against the order's current due: an advance asking too much is replaced by one for the amount due (the
// old payments attempt is closed, a new link is sent, the payer is told the new amount), and an order with nothing
// left to pay goes to manual review. The page no longer offers to resume the old attempt either. This harness has no
// checkout module, so the links are shield's own sa1. tokens.
func TestOpenAdvanceIsRecappedWhenTheOrderIsPaidMeanwhile(t *testing.T) {
	h := newPayHarness(t)
	advances := func(o contracts.OrderSnapshot) (first, latest shield.AdvancePayment, n int) {
		t.Helper()
		as := h.view(t, o.ID).Advances
		for _, a := range as {
			if a.Attempt == 1 {
				first = a
			}
			if a.Attempt == len(as) {
				latest = a
			}
		}
		return first, latest, len(as)
	}

	// the shopper opened the ৳120 bKash page and left it; the merchant then records a bank transfer: ৳50 is still due
	o, token := h.advanceOrder(t, "+8801711001011", 150000, 12000)
	start := h.payWith(t, token, "bkash")
	if pv := h.publicView(t, token); pv.NextAction == nil || pv.AmountMinor != 12000 {
		t.Fatalf("setup: the open attempt is not offered %+v", pv)
	}
	h.orders.setPaid(o.ID, 145000)
	requested, sent := len(h.outbox(t, h.env.Tenant, shield.EvAdvanceRequested)), h.msgr.count()
	// the page no longer sends the shopper back to the ৳120 page
	if pv := h.publicView(t, token); pv.NextAction != nil {
		t.Fatalf("the old attempt is still offered %+v", pv.NextAction)
	}
	// paying replaces the advance and says so
	rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "bkash"})
	if rec.Code != 409 || testkit.ProblemCode(rec) != "advance_amount_changed" || !strings.Contains(rec.Body.String(), "৳50") {
		t.Fatalf("pay after a payment was recorded: %d %s", rec.Code, rec.Body.String())
	}
	changed := testkit.JSON[map[string]any](t, rec)
	h.settle(t)
	first, latest, n := advances(o)
	if n != 2 || first.Status != shield.PayCancelled || latest.Status != shield.PayInitiated || latest.AmountMinor != 5000 || latest.LinkURL == nil {
		t.Fatalf("recapped advances: first %+v, latest %+v (%d)", first, latest, n)
	}
	if changed["amount_minor"] != float64(5000) || changed["currency"] != "BDT" || changed["payment_url"] != *latest.LinkURL {
		t.Fatalf("409 advance_amount_changed does not name the new advance and its link: %v (link %s)", changed, *latest.LinkURL)
	}
	if a, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, *start.AttemptID); err != nil || a.Status != contracts.PaymentCancelled {
		t.Fatalf("the ৳120 attempt is still open: %s %v", a.Status, err)
	}
	if got := len(h.outbox(t, h.env.Tenant, shield.EvAdvanceRequested)); got != requested+1 || h.msgr.count() != sent+1 {
		t.Fatalf("new request: %d requested events (was %d), %d messages (was %d)", got, requested, h.msgr.count(), sent)
	}
	if v := h.view(t, o.ID).Verification; v.State != shield.StAwaitingPayment {
		t.Fatalf("verification %s", v.State)
	}
	// shield's own sa1. token follows the order's latest advance, so it now pays the ৳50 too (a checkout link is
	// superseded instead: TestRecappedAdvanceSendsThePayerToItsNewLink)
	if pv := h.publicView(t, token); pv.AmountMinor != 5000 || pv.Status != "awaiting_payment" {
		t.Fatalf("view after the recap %+v", pv)
	}
	s2 := h.payWith(t, token, "bkash")
	if a, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, *s2.AttemptID); err != nil || a.Amount.Minor != 5000 {
		t.Fatalf("new attempt %+v %v", a.Amount, err)
	}
	h.complete(t, s2, payment.OutcomeApprove)
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("paid ৳50: order is %s", st)
	}

	// paid in full meanwhile: nothing is asked, the merchant reviews the order
	o2, tok2 := h.advanceOrder(t, "+8801711001021", 150000, 12000)
	h.orders.setPaid(o2.ID, 150000)
	rec = h.env.Do(t, "POST", "/public/v1/shield/advance/"+tok2+"/pay", "", map[string]any{"provider": "bkash"})
	if rec.Code != 409 || testkit.ProblemCode(rec) != "payment_closed" {
		t.Fatalf("pay an order paid in full: %d %s", rec.Code, rec.Body.String())
	}
	h.settle(t)
	v2 := h.view(t, o2.ID)
	if v2.Verification.State != shield.StManualReview || v2.Verification.ReviewReason == nil ||
		!strings.Contains(*v2.Verification.ReviewReason, "nothing is left to collect") || len(v2.Advances) != 1 || v2.Advances[0].Status != shield.PayCancelled {
		t.Fatalf("paid in full: verification %+v, advances %+v", v2.Verification, v2.Advances)
	}
	if pv := h.publicView(t, tok2); pv.Status != "closed" {
		t.Fatalf("view of an order paid in full: %s", pv.Status)
	}

	// the reminder never asks the old amount: the advance is replaced and the new attempt's link is the message
	o3, _ := h.advanceOrder(t, "+8801711001031", 150000, 12000)
	h.orders.setPaid(o3.ID, 146000)
	h.advance(t, 6*time.Hour+time.Minute) // advance_fee_reminder_hours
	first, latest, n = advances(o3)
	if n != 2 || first.Status != shield.PayCancelled || first.RemindedAt != nil || latest.AmountMinor != 4000 || latest.NotifiedAt == nil {
		t.Fatalf("reminder after a payment: first %+v, latest %+v (%d)", first, latest, n)
	}

	// the shopper's own capture is not "paid meanwhile": sales may count it before shield applies it (both follow
	// payments.payment.captured), and the advance must not be replaced under it (it would turn into a late payment)
	h.courierSim(t, "steadfast").SetHistory("+8801711001041", courier.History{Delivered: 0, Returned: 20})
	o4 := h.newOrder(t, "+8801711001041", 150000, 12000)
	h.orders.setPaid(o4.ID, 138000) // ৳120 still due: the advance asks all of it
	h.orderEvent(t, o4, contracts.StatusPendingVerification, nil)
	h.settle(t)
	_, adv4, _ := advances(o4)
	if adv4.AmountMinor != 12000 || adv4.LinkURL == nil {
		t.Fatalf("setup: advance %+v", adv4)
	}
	tok4 := (*adv4.LinkURL)[strings.LastIndex(*adv4.LinkURL, "/")+1:]
	s4 := h.payWith(t, tok4, "bkash")
	i := strings.Index(s4.NextAction.URL, payment.SimPagePath)
	testkit.Status(t, h.env.Do(t, "POST", "/public/v1/payments/sim/"+s4.NextAction.URL[i+len(payment.SimPagePath):]+"/complete", "",
		map[string]string{"outcome": payment.OutcomeApprove}), 200) // captured at payments; shield has not seen it yet
	h.orders.setPaid(o4.ID, 150000) // sales counted the capture first
	rec = h.env.Do(t, "POST", "/public/v1/shield/advance/"+tok4+"/pay", "", map[string]any{"provider": "bkash"})
	if rec.Code != 409 || testkit.ProblemCode(rec) != "payment_closed" || !strings.Contains(rec.Body.String(), "already been paid") {
		t.Fatalf("pay again after the capture: %d %s", rec.Code, rec.Body.String())
	}
	h.settle(t)
	if _, adv4, n := advances(o4); n != 1 || adv4.Status != shield.PayPaid || adv4.Unallocated || h.orders.status(o4.ID) != contracts.StatusReadyForDispatch {
		t.Fatalf("own capture: advance %+v (%d), order %s", adv4, n, h.orders.status(o4.ID))
	}
}

// TestRecappedAdvanceSendsThePayerToItsNewLink (BUG-1011, review): with checkout installed every advance link is a
// checkout advance_fee link, and the link of the advance that replaces a recapped one supersedes (revokes) the link the
// shopper holds, so "reload the same link" could not work: the reload answered link_revoked and the page kept the old
// amount. The replacement's link is now issued with the recap and named in the 409 (payment_url), where the page sends
// the payer; its request job messages that same link instead of issuing another. A pay click holding a copy of the
// advance read before a concurrent recap (the request or reminder job) gets the same answer and never resumes the
// replaced advance's ৳120 attempt, still open until shield.advance_close_attempts runs.
func TestRecappedAdvanceSendsThePayerToItsNewLink(t *testing.T) {
	h := newPayHarness(t, checkout.New())
	o, token := h.advanceOrder(t, "+8801711001061", 150000, 12000)
	if first := h.view(t, o.ID).Advances[0]; first.LinkURL == nil || !strings.Contains(*first.LinkURL, "/o/") || strings.HasPrefix(token, "sa1.") {
		t.Fatalf("setup: not a checkout link: %+v", first)
	}
	start := h.payWith(t, token, "bkash")
	stale := h.view(t, o.ID).Advances[0] // what a second pay click read before the recap
	h.orders.setPaid(o.ID, 145000)       // the merchant records a bank transfer: ৳50 is still due
	sent := h.msgr.count()

	rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "bkash"})
	if rec.Code != 409 || testkit.ProblemCode(rec) != "advance_amount_changed" {
		t.Fatalf("pay after a payment was recorded: %d %s", rec.Code, rec.Body.String())
	}
	p := testkit.JSON[map[string]any](t, rec)
	newURL, _ := p["payment_url"].(string)
	newTok := newURL[strings.LastIndex(newURL, "/")+1:]
	if p["amount_minor"] != float64(5000) || !strings.Contains(newURL, "/o/") || newTok == token {
		t.Fatalf("409 without the new checkout link: %v", p)
	}
	// the link the shopper holds is dead, on checkout's page and on shield's: the page must not reload it
	for _, path := range []string{"/public/v1/checkout/links/" + token, "/public/v1/shield/advance/" + token} {
		if rec := h.env.Do(t, "GET", path, "", nil); rec.Code != 404 || testkit.ProblemCode(rec) != "link_revoked" {
			t.Fatalf("GET %s after the recap: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	// the new link asks the ৳50, on checkout's page and on shield's, and offers no resume of the ৳120 attempt
	if pv := h.publicView(t, newTok); pv.AmountMinor != 5000 || pv.Status != "awaiting_payment" || pv.NextAction != nil {
		t.Fatalf("shield's view of the new link %+v", pv)
	}
	page := testkit.JSON[checkout.PublicLink](t, h.env.Do(t, "GET", "/public/v1/checkout/links/"+newTok, "", nil))
	if page.Advance == nil || page.Advance.AmountMinor != 5000 {
		t.Fatalf("checkout's page of the new link %+v", page.Advance)
	}

	// a pay click with the advance as read before the recap: the replaced advance is closed under its lock, so the
	// payer is sent to the new link, never to the ৳120 attempt
	if a, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, *start.AttemptID); err != nil || !contracts.PaymentStatusOpen(a.Status) {
		t.Fatalf("setup: the ৳120 attempt is not open before the close job: %s %v", a.Status, err)
	}
	resumed, err := shield.PayStaleAdvanceForTest(findShield(t, h.harness), h.env.Tenant, stale, "bkash")
	if err == nil {
		t.Fatalf("stale pay click resumed the replaced advance's attempt: %+v", resumed)
	}
	if e := apperr.From(err); e.Code != "advance_amount_changed" || e.Meta["payment_url"] != newURL || e.Meta["amount_minor"] != int64(5000) {
		t.Fatalf("stale pay click: %v %v", err, e.Meta)
	}

	h.settle(t)
	if a, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, *start.AttemptID); err != nil || a.Status != contracts.PaymentCancelled {
		t.Fatalf("the ৳120 attempt is still open: %s %v", a.Status, err)
	}
	// the request job messages the link the payer was sent to: no third link
	v := h.view(t, o.ID)
	var latest shield.AdvancePayment
	for _, a := range v.Advances {
		if a.Attempt > latest.Attempt {
			latest = a
		}
	}
	if len(v.Advances) != 2 || latest.LinkURL == nil || *latest.LinkURL != newURL || latest.NotifiedAt == nil || h.msgr.count() != sent+1 {
		t.Fatalf("after the request job: %+v (%d advances), %d messages (was %d)", latest, len(v.Advances), h.msgr.count(), sent)
	}
	h.msgr.mu.Lock()
	msg := h.msgr.sent[len(h.msgr.sent)-1]
	h.msgr.mu.Unlock()
	if msg.Link != newURL || !strings.Contains(msg.Text, "৳50") {
		t.Fatalf("message %q (link %s)", msg.Text, msg.Link)
	}
	if rq := h.outbox(t, h.env.Tenant, shield.EvAdvanceRequested); len(rq) != 2 || rq[1]["advance_fee_id"] != latest.ID.String() {
		t.Fatalf("requested events %v", rq)
	}
	if rec := h.env.Do(t, "GET", "/public/v1/checkout/links/"+newTok, "", nil); rec.Code != 200 {
		t.Fatalf("the new link after the request job: %d %s", rec.Code, rec.Body.String())
	}
	s2 := h.payWith(t, newTok, "bkash")
	if a, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, *s2.AttemptID); err != nil || a.Amount.Minor != 5000 {
		t.Fatalf("new attempt %+v %v", a.Amount, err)
	}
	h.complete(t, s2, payment.OutcomeApprove)
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("paid ৳50 on the new link: order is %s", st)
	}
}

// TestCaptureOnASwitchedAwayAttemptIsNotPaidMeanwhile (BUG-1011, review): the shopper started on the card page,
// switched to bKash, then finished the card page anyway (a late capture of the attempt they left). Sales counts that
// capture before shield applies it (both follow payments.payment.captured): the order's due drops to ৳0. That is the
// shopper's own advance, not a payment made meanwhile: the advance is not recapped (which would send the order to
// review and turn the money into a late payment owed back) but paid by it.
func TestCaptureOnASwitchedAwayAttemptIsNotPaidMeanwhile(t *testing.T) {
	h := newPayHarness(t)
	h.setFlag(t, h.env.Tenant, "payments.bd_card_contingency", true)
	testkit.Status(t, h.env.Do(t, "POST", "/v1/payments/providers/sslcommerz/enable", h.env.Token(t), nil), 200)
	o, token := h.advanceOrder(t, "+8801711001071", 150000, 12000)
	h.orders.setPaid(o.ID, 138000) // ৳120 still due: the advance asks all of it
	card := h.payWith(t, token, "sslcommerz")
	bkash := h.payWith(t, token, "bkash") // the card attempt is cancelled at payments
	i := strings.Index(card.NextAction.URL, payment.SimPagePath)
	testkit.Status(t, h.env.Do(t, "POST", "/public/v1/payments/sim/"+card.NextAction.URL[i+len(payment.SimPagePath):]+"/complete", "",
		map[string]string{"outcome": payment.OutcomeApprove}), 200) // a late capture at payments; shield has not seen it yet
	if a, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, *card.AttemptID); err != nil || !contracts.PaymentStatusPaid(a.Status) {
		t.Fatalf("setup: card attempt %s %v", a.Status, err)
	}
	h.orders.setPaid(o.ID, 150000) // sales counted the card capture first

	rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "bkash"})
	if code := testkit.ProblemCode(rec); rec.Code == 409 && (code == "advance_amount_changed" || code == "payment_closed") {
		t.Fatalf("the shopper's own capture was taken for a payment made meanwhile: %d %s", rec.Code, rec.Body.String())
	}
	h.settle(t)
	v := h.view(t, o.ID)
	if len(v.Advances) != 1 || v.Advances[0].Status != shield.PayPaid || v.Advances[0].Unallocated || v.Advances[0].PaymentAttemptID == nil ||
		*v.Advances[0].PaymentAttemptID != *card.AttemptID || v.Verification.State == shield.StManualReview {
		t.Fatalf("switched-away capture: verification %s, advances %+v", v.Verification.State, v.Advances)
	}
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("order is %s", st)
	}
	if a, err := h.pay.GetAttempt(h.ctx, h.env.Tenant, *bkash.AttemptID); err != nil || contracts.PaymentStatusOpen(a.Status) {
		t.Fatalf("the bKash attempt is still open after the advance was paid: %s %v", a.Status, err)
	}
}
