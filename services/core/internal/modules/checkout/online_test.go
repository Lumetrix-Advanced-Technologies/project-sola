package checkout_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// onlineHarness is the checkout harness with payments, stock and (optionally) a workspace in another country.
type onlineHarness struct {
	*harness
	pay *fakePayments
	inv *fakeInventory
}

func setupOnline(t *testing.T, providers ...contracts.PaymentProviderStatus) *onlineHarness {
	t.Helper()
	h := &onlineHarness{harness: setup(t), pay: newFakePayments(providers...), inv: newFakeInventory()}
	ports.Replace[contracts.Payments](h.env.Deps.Ports, h.pay)
	ports.Replace[contracts.Inventory](h.env.Deps.Ports, h.inv)
	return h
}

func (h *onlineHarness) inCountry(cc string) {
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, &fakeWorkspace{country: cc})
}

// publishPayment publishes a payments.* event and drains the outbox.
func (h *onlineHarness) publishPayment(t *testing.T, typ string, ev contracts.PaymentEvent) {
	t.Helper()
	var m map[string]any
	b, _ := json.Marshal(ev)
	_ = json.Unmarshal(b, &m)
	h.publish(t, typ, m)
}

func onlineSubmit(provider string) map[string]any {
	return with(goodSubmit(), map[string]any{"payment_method": "online:" + provider})
}

func methods(p *checkout.PublicPayment) []string {
	if p == nil {
		return nil
	}
	var out []string
	for _, o := range p.Options {
		out = append(out, o.Method)
	}
	return out
}

func (h *onlineHarness) page(t *testing.T) *checkout.PublicPayment {
	t.Helper()
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	return testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200).Payment
}

// The page offers the country pack's methods that payment_methods allows; online ones only through a ready
// payments provider; legacy wallets only when asked for; cash on delivery as the last resort.
func TestPaymentChoicesFollowTheCountryPack(t *testing.T) {
	h := setupOnline(t)
	p := h.page(t)
	if got := strings.Join(methods(p), ","); got != "cod,online:bkash" || p.Default != "cod" {
		t.Fatalf("BD options = %s (default %s)", got, p.Default)
	}
	if o := p.Options[1]; o.Kind != "online" || o.Provider != "bkash" || o.Channel != "bkash" || o.Mode != "simulator" || o.Label == "" || o.LabelBN == "" {
		t.Fatalf("online option = %+v", o)
	}
	// the store does not take bKash
	h.set(t, map[string]any{"payment_methods": []any{"cod"}})
	if got := strings.Join(methods(h.page(t)), ","); got != "cod" {
		t.Fatalf("cod only = %s", got)
	}
	// bKash not ready at payments: no online choice; the legacy advance choice only with legacy_wallet_methods
	h.set(t, map[string]any{"payment_methods": []any{"cod", "bkash"}})
	h.pay.setProviders(contracts.PaymentProviderStatus{Name: "bkash", Available: true, Enabled: true, Ready: false, Methods: []string{"bkash"}})
	if got := strings.Join(methods(h.page(t)), ","); got != "cod" {
		t.Fatalf("not ready = %s", got)
	}
	h.set(t, map[string]any{"legacy_wallet_methods": true})
	p = h.page(t)
	if got := strings.Join(methods(p), ","); got != "cod,bkash" || p.Options[1].Kind != "advance" {
		t.Fatalf("legacy = %+v", p.Options)
	}
	// Bangladesh never offers cards (ADR-0021 §7), even with a ready Stripe and card in the setting
	h.set(t, map[string]any{"legacy_wallet_methods": false, "payment_methods": []any{"cod", "bkash", "card"}})
	h.pay.setProviders(bkashReady(), stripeStatus(false, true))
	if got := strings.Join(methods(h.page(t)), ","); got != "cod,online:bkash" {
		t.Fatalf("BD with stripe = %s", got)
	}
	// international workspace: card through Stripe, no cash on delivery in the pack
	h.inCountry("AU")
	h.pay.setProviders(contracts.PaymentProviderStatus{Name: "bkash", Methods: []string{"bkash"}}, stripeStatus(true, true))
	p = h.page(t)
	if got := strings.Join(methods(p), ","); got != "online:stripe" || p.Default != "online:stripe" || p.Options[0].Channel != "card" || p.Options[0].Mode != "test" {
		t.Fatalf("AU options = %+v", p)
	}
	// Stripe not onboarded yet: the store keeps taking orders (cash on delivery fallback)
	h.pay.setProviders(stripeStatus(true, false))
	if got := strings.Join(methods(h.page(t)), ","); got != "cod" {
		t.Fatalf("AU without stripe = %s", got)
	}
	// a choice that is not offered is refused, on quote and submit
	h.inCountry("BD")
	h.pay.setProviders(bkashReady())
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	rec := h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("stripe"))
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "payment_method") {
		t.Fatalf("online:stripe in BD = %d %s", rec.Code, rec.Body)
	}
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/quote", map[string]any{"payment_method": "online:stripe"}), 400)
	q := testkit.StatusJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+tok+"/quote", map[string]any{"payment_method": "online:bkash"}), 200)
	if q.PaymentMethod != "online:bkash" {
		t.Fatalf("quote = %+v", q)
	}
}

// Pay first: the order is a draft holding its stock until the payment is captured; the customer is sent to the
// provider's page; the capture confirms the order already paid; everything replays safely.
func TestPayFirstCaptureConfirmsThePaidOrder(t *testing.T) {
	h := setupOnline(t)
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 2)))
	linkID := h.linkID(t, tok)
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 201)
	if res.Status != contracts.StatusDraft || res.Stage != checkout.StageAwaitingPayment || res.NextAction.Type != checkout.NextPayOnline ||
		!strings.HasPrefix(res.NextAction.PaymentURL, "https://pay.test/sim/") || res.NextAction.AmountMinor == nil ||
		*res.NextAction.AmountMinor != res.Totals.TotalMinor || res.NextAction.Provider != "bkash" || res.Payment == nil || res.Payment.State != "awaiting_payment" {
		t.Fatalf("submit = %+v (payment %+v)", res, res.Payment)
	}
	// sales priced and created a draft adopting checkout's hold; the hold lives as long as the attempt + grace
	if h.ord.createCount() != 1 {
		t.Fatalf("orders created = %d", h.ord.createCount())
	}
	call := h.ord.created[0]
	ref := "checkout:" + linkID.String()
	if call.In.Submit || call.In.PaymentMethod != "bkash" || call.Opts.ReservationRef != ref || call.In.IdempotencyKey != "checkout:"+linkID.String() {
		t.Fatalf("create = %+v / %+v", call.In, call.Opts)
	}
	hold := h.inv.hold(ref)
	if hold.Status != contracts.ReservationActive || hold.TTL != 45*time.Minute || len(hold.Lines) != 1 || hold.Lines[0].ProductID != h.hoodie.ID {
		t.Fatalf("hold = %+v", hold)
	}
	// the payment: the order's total, the order as reference, back to the tracking page
	req := h.pay.lastRequest()
	var orderID uuid.UUID
	for id := range h.ord.orders {
		orderID = id
	}
	if req.Purpose != contracts.PaymentPurposeOrderPrepayment || req.RefType != "sales.order" || req.RefID != orderID ||
		req.Amount.Minor != res.Totals.TotalMinor || req.ReturnURL != res.StatusURL || req.Provider != "bkash" ||
		req.IdempotencyKey != "checkout:"+orderID.String()+":1" || req.Customer.Phone != "+8801712345678" {
		t.Fatalf("payment request = %+v", req)
	}
	// replay by the same customer: the same payment, no second attempt
	again := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 200)
	if !again.Replayed || again.NextAction.Type != checkout.NextPayOnline || again.NextAction.PaymentURL != res.NextAction.PaymentURL || h.pay.requestCount() != 1 {
		t.Fatalf("replay = %+v (requests %d)", again, h.pay.requestCount())
	}
	st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil), 200)
	if st.NextAction.Type != checkout.NextPayOnline || st.Payment == nil || st.Payment.Mode != "simulator" {
		t.Fatalf("status = %+v", st)
	}
	// the customer's redirect proves nothing: only the capture event moves the order
	attempt := attemptOf(res.NextAction.PaymentURL)
	ev := h.pay.settle(attempt, contracts.PaymentCaptured)
	st = testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil), 200)
	if st.NextAction.Type != checkout.NextPaid { // captured at payments, the event not processed yet
		t.Fatalf("captured, before the event = %+v", st.NextAction)
	}
	h.publishPayment(t, contracts.EventPaymentCaptured, ev)
	h.publishPayment(t, contracts.EventPaymentCaptured, ev) // duplicate delivery
	o := h.ord.order(orderID)
	if o.Status != contracts.StatusPendingVerification || o.Totals.Paid.Minor != res.Totals.TotalMinor || o.Totals.Due.Minor != 0 {
		t.Fatalf("order after capture = %s paid %d due %d", o.Status, o.Totals.Paid.Minor, o.Totals.Due.Minor)
	}
	if rec := h.ord.recordedFor(orderID); len(rec) != 1 || rec[0].DedupeKey != "payments:"+attempt.String() || rec[0].Kind != "prepaid" || rec[0].Method != "bkash" {
		t.Fatalf("recorded = %+v", rec)
	}
	if hold = h.inv.hold(ref); hold.Status != contracts.ReservationActive || hold.TTL != 0 {
		t.Fatalf("hold after confirm = %+v (want pinned, no expiry)", hold)
	}
	st = testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil), 200)
	if st.Status != contracts.StatusPendingVerification || st.NextAction.Type != checkout.NextNone || st.Payment == nil || st.Payment.State != "paid" ||
		st.Totals.DueMinor != 0 {
		t.Fatalf("status after capture = %+v (payment %+v)", st, st.Payment)
	}
	// a capture for an order checkout did not create (a payment link staff sent) is not checkout's business
	other := ev
	other.RefID, other.AttemptID = uuid.New(), uuid.New()
	h.publishPayment(t, contracts.EventPaymentCaptured, other)
	// stats count the pay-first orders
	stats := testkit.StatusJSON[checkout.Stats](t, h.api(t, "owner", "GET", "/stats", nil), 200)
	if stats.OnlinePayments["paid"] != 1 {
		t.Fatalf("stats online = %v", stats.OnlinePayments)
	}
}

// A failed or abandoned payment releases the stock; the customer retries (a new attempt, the stock held again) or
// falls back to cash on delivery; stale events of an older attempt change nothing; a capture after the switch is
// recorded but the order stays on cash on delivery.
func TestPayFirstFailureRetryAndCashOnDelivery(t *testing.T) {
	h := setupOnline(t)
	_, tok := h.issue(t, h.cart(cl(h.saree, 1)))
	ref := "checkout:" + h.linkID(t, tok).String()
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 201)
	stURL := "/orders/" + res.PublicStatusToken
	a1 := attemptOf(res.NextAction.PaymentURL)
	h.publishPayment(t, contracts.EventPaymentFailed, h.pay.settle(a1, contracts.PaymentFailed))
	if hold := h.inv.hold(ref); hold.Status != contracts.ReservationReleased {
		t.Fatalf("hold after failure = %+v", hold)
	}
	st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", stURL+"/status", nil), 200)
	if st.Status != contracts.StatusDraft || st.Stage != checkout.StageAwaitingPayment || st.NextAction.Type != checkout.NextPaymentFailed ||
		!st.NextAction.CanRetry || !st.NextAction.CODAvailable || st.NextAction.FailureCode != "payment_failed" || st.Payment.State != "failed" {
		t.Fatalf("after failure = %+v", st)
	}
	// retry: a new attempt (key :2), the stock held again
	st = testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "POST", stURL+"/pay", nil), 200)
	a2 := attemptOf(st.NextAction.PaymentURL)
	if st.NextAction.Type != checkout.NextPayOnline || a2 == a1 || !strings.HasSuffix(h.pay.lastRequest().IdempotencyKey, ":2") || st.Payment.Attempts != 2 {
		t.Fatalf("retry = %+v (key %s)", st, h.pay.lastRequest().IdempotencyKey)
	}
	if hold := h.inv.hold(ref); hold.Status != contracts.ReservationActive || hold.TTL != 45*time.Minute {
		t.Fatalf("hold after retry = %+v", hold)
	}
	// retrying while the attempt is open hands back the same one
	if again := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "POST", stURL+"/pay", nil), 200); attemptOf(again.NextAction.PaymentURL) != a2 {
		t.Fatalf("second retry opened another attempt")
	}
	// a late event of the first attempt does not touch the current one
	h.publishPayment(t, contracts.EventPaymentExpired, h.pay.settle(a1, contracts.PaymentExpired))
	if hold := h.inv.hold(ref); hold.Status != contracts.ReservationActive {
		t.Fatalf("stale event released the hold: %+v", hold)
	}
	// the customer gives up on the provider page, then takes cash on delivery
	h.publishPayment(t, contracts.EventPaymentCancelled, h.pay.settle(a2, contracts.PaymentCancelled))
	st = testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "POST", stURL+"/cod", nil), 200)
	var orderID uuid.UUID
	for id := range h.ord.orders {
		orderID = id
	}
	o := h.ord.order(orderID)
	if o.Status != contracts.StatusPendingVerification || o.PaymentMethod != "cod" || st.Payment.State != "cod_fallback" || st.NextAction.Type != checkout.NextNone {
		t.Fatalf("after cod = %s / %s / %+v", o.Status, o.PaymentMethod, st)
	}
	if hold := h.inv.hold(ref); hold.Status != contracts.ReservationActive || hold.TTL != 0 {
		t.Fatalf("hold after cod = %+v", hold)
	}
	testkit.Status(t, h.pub(t, "POST", stURL+"/cod", nil), 200) // idempotent
	// the cancelled attempt is captured after all (a provider race): the money is recorded, the order keeps COD
	h.publishPayment(t, contracts.EventPaymentCaptured, h.pay.settle(a2, contracts.PaymentCaptured))
	if rec := h.ord.recordedFor(orderID); len(rec) != 1 || h.ord.order(orderID).Totals.Paid.Minor != o.Totals.Total.Minor {
		t.Fatalf("late capture recorded = %+v", rec)
	}
	if st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", stURL+"/status", nil), 200); st.Payment.State != "cod_fallback" {
		t.Fatalf("late capture changed the state: %+v", st.Payment)
	}
	testkit.Status(t, h.pub(t, "POST", stURL+"/pay", nil), 409) // cod chosen
}

// BUG-0456: while a payment attempt was open the status said cod_available false (the flag followed can_retry), so a
// shopper who decided not to pay online had to cancel on the provider page or wait for the attempt to expire before
// the fallback appeared, although POST …/cod already accepted an awaiting order (it cancels the open attempt). Cash on
// delivery is now on offer for as long as the order is unpaid, where the store offers it; can_retry still means a
// failed attempt.
func TestCODOfferedWhileAwaitingPayment(t *testing.T) {
	t.Run("offered while the attempt is open", func(t *testing.T) {
		h := setupOnline(t)
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		ref := "checkout:" + h.linkID(t, tok).String()
		res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 201)
		if res.NextAction.Type != checkout.NextPayOnline || !res.NextAction.CODAvailable || res.NextAction.CanRetry {
			t.Fatalf("submit next = %+v", res.NextAction)
		}
		stURL := "/orders/" + res.PublicStatusToken
		st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", stURL+"/status", nil), 200)
		if st.NextAction.Type != checkout.NextPayOnline || !st.NextAction.CODAvailable || st.NextAction.CanRetry ||
			st.Payment == nil || st.Payment.State != "awaiting_payment" || !st.Payment.CODAvailable || st.Payment.CanRetry {
			t.Fatalf("awaiting: next %+v, payment %+v", st.NextAction, st.Payment)
		}
		// taking it cancels the open attempt and confirms the order on cash on delivery
		a := attemptOf(res.NextAction.PaymentURL)
		st = testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "POST", stURL+"/cod", nil), 200)
		if len(h.pay.cancels) != 1 || h.pay.cancels[0] != a {
			t.Fatalf("open attempt not cancelled: %v", h.pay.cancels)
		}
		if st.Payment == nil || st.Payment.State != "cod_fallback" || st.NextAction.Type != checkout.NextNone || st.PaymentMethod != "cod" ||
			st.Payment.CODAvailable {
			t.Fatalf("after cod = %+v (payment %+v)", st, st.Payment)
		}
		if hold := h.inv.hold(ref); hold.Status != contracts.ReservationActive || hold.TTL != 0 {
			t.Fatalf("hold after cod = %+v", hold)
		}
	})
	t.Run("not offered by a store without cash on delivery", func(t *testing.T) {
		h := setupOnline(t)
		h.set(t, map[string]any{"payment_methods": []any{"bkash"}})
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 201)
		st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil), 200)
		if st.NextAction.Type != checkout.NextPayOnline || st.NextAction.CODAvailable || st.Payment == nil || st.Payment.CODAvailable {
			t.Fatalf("awaiting without cod: next %+v, payment %+v", st.NextAction, st.Payment)
		}
	})
	t.Run("not offered while the attempt on record cannot be read", func(t *testing.T) {
		// POST …/cod has to cancel that attempt first, and while payments does not answer it cannot: the button would
		// only lead to an error. The status shows the payment as unavailable (with a retry), as before BUG-0456.
		h := setupOnline(t)
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 201)
		stURL := "/orders/" + res.PublicStatusToken
		h.pay.down = apperr.Unavailable("payments_unavailable", "payments is not answering")
		st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", stURL+"/status", nil), 200)
		if st.NextAction.Type != checkout.NextPaymentFailed || st.NextAction.FailureCode != "payment_unavailable" || st.NextAction.CODAvailable ||
			st.Payment == nil || st.Payment.CODAvailable {
			t.Fatalf("attempt unreadable: next %+v, payment %+v", st.NextAction, st.Payment)
		}
		testkit.Status(t, h.pub(t, "POST", stURL+"/cod", nil), 503) // where the button would have led
		h.pay.down = nil
		st = testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", stURL+"/status", nil), 200)
		if st.NextAction.Type != checkout.NextPayOnline || !st.NextAction.CODAvailable || st.Payment == nil || !st.Payment.CODAvailable {
			t.Fatalf("payments answering again: next %+v, payment %+v", st.NextAction, st.Payment)
		}
	})
	t.Run("offered when payments no longer knows the attempt", func(t *testing.T) {
		// POST …/cod takes an attempt payments does not know as closed and goes ahead, so the button stays
		h := setupOnline(t)
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 201)
		stURL := "/orders/" + res.PublicStatusToken
		h.pay.mu.Lock()
		delete(h.pay.attempts, attemptOf(res.NextAction.PaymentURL))
		h.pay.mu.Unlock()
		st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", stURL+"/status", nil), 200)
		if st.NextAction.Type != checkout.NextPaymentFailed || !st.NextAction.CODAvailable || st.Payment == nil || !st.Payment.CODAvailable {
			t.Fatalf("attempt unknown: next %+v, payment %+v", st.NextAction, st.Payment)
		}
		st = testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "POST", stURL+"/cod", nil), 200)
		if st.Payment == nil || st.Payment.State != "cod_fallback" || st.PaymentMethod != "cod" {
			t.Fatalf("after cod = %+v (payment %+v)", st, st.Payment)
		}
	})
	t.Run("not offered once paid", func(t *testing.T) {
		h := setupOnline(t)
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 201)
		h.pay.settle(attemptOf(res.NextAction.PaymentURL), contracts.PaymentCaptured) // captured, event still in flight
		st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil), 200)
		if st.NextAction.Type != checkout.NextPaid || st.NextAction.CODAvailable || st.Payment == nil || st.Payment.CODAvailable {
			t.Fatalf("captured: next %+v, payment %+v", st.NextAction, st.Payment)
		}
	})
}

// Cash on delivery as a fallback only where the store offers it; a capture that wins the race with the switch keeps
// the order paid; the provider being down at submit still leaves a working order (retry later).
func TestPayFirstEdgeCases(t *testing.T) {
	t.Run("no cod in the store", func(t *testing.T) {
		h := setupOnline(t)
		h.set(t, map[string]any{"payment_methods": []any{"bkash"}})
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 201)
		h.publishPayment(t, contracts.EventPaymentFailed, h.pay.settle(attemptOf(res.NextAction.PaymentURL), contracts.PaymentFailed))
		st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil), 200)
		if st.NextAction.CODAvailable || !st.NextAction.CanRetry {
			t.Fatalf("next = %+v", st.NextAction)
		}
		rec := h.pub(t, "POST", "/orders/"+res.PublicStatusToken+"/cod", nil)
		if rec.Code != 422 || testkit.ProblemCode(rec) != "cod_not_available" {
			t.Fatalf("cod = %d %s", rec.Code, rec.Body)
		}
	})
	t.Run("capture wins the race with cod", func(t *testing.T) {
		h := setupOnline(t)
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 201)
		h.pay.settle(attemptOf(res.NextAction.PaymentURL), contracts.PaymentCaptured) // captured, event still in flight
		rec := h.pub(t, "POST", "/orders/"+res.PublicStatusToken+"/cod", nil)
		if rec.Code != 409 || testkit.ProblemCode(rec) != "already_paid" {
			t.Fatalf("cod after capture = %d %s", rec.Code, rec.Body)
		}
		st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil), 200)
		if st.Status != contracts.StatusPendingVerification || st.Payment.State != "paid" || st.PaymentMethod == "cod" {
			t.Fatalf("status = %+v", st)
		}
	})
	t.Run("provider down at submit", func(t *testing.T) {
		h := setupOnline(t)
		h.pay.failNext = apperr.Unavailable("provider_disabled", "this payment provider is currently disabled")
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		ref := "checkout:" + h.linkID(t, tok).String()
		res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 201)
		if res.NextAction.Type != checkout.NextPaymentFailed || res.NextAction.FailureCode != "provider_disabled" || !res.NextAction.CODAvailable {
			t.Fatalf("submit = %+v", res.NextAction)
		}
		if hold := h.inv.hold(ref); hold.Status != contracts.ReservationReleased {
			t.Fatalf("hold = %+v", hold)
		}
		st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "POST", "/orders/"+res.PublicStatusToken+"/pay", nil), 200)
		if st.NextAction.Type != checkout.NextPayOnline || h.inv.hold(ref).Status != contracts.ReservationActive {
			t.Fatalf("retry = %+v", st.NextAction)
		}
	})
	t.Run("out of stock", func(t *testing.T) {
		h := setupOnline(t)
		h.inv.short = true
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		rec := h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash"))
		if rec.Code != 422 || testkit.ProblemCode(rec) != "insufficient_stock" || h.ord.createCount() != 0 || h.pay.requestCount() != 0 {
			t.Fatalf("submit = %d %s (orders %d)", rec.Code, rec.Body, h.ord.createCount())
		}
		page := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
		if page.Link.State != "open" {
			t.Fatalf("link state = %s", page.Link.State)
		}
	})
	t.Run("order cancelled before payment", func(t *testing.T) {
		h := setupOnline(t)
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 201)
		a := attemptOf(res.NextAction.PaymentURL)
		var orderID uuid.UUID
		for id := range h.ord.orders {
			orderID = id
		}
		h.ord.setStatus(orderID, contracts.StatusCancelled)
		h.publish(t, "sales.order.cancelled", map[string]any{"order_id": orderID})
		if len(h.pay.cancels) != 1 || h.pay.cancels[0] != a {
			t.Fatalf("attempt not cancelled: %v", h.pay.cancels)
		}
		// the shopper paid in the same second: recorded and flagged for the merchant
		ev := h.pay.settle(a, contracts.PaymentCaptured)
		h.publishPayment(t, contracts.EventPaymentCaptured, ev)
		st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil), 200)
		if len(h.ord.recordedFor(orderID)) != 1 || st.Payment == nil || st.Payment.State != "needs_review" {
			t.Fatalf("capture after cancel: recorded %d, payment %+v", len(h.ord.recordedFor(orderID)), st.Payment)
		}
	})
	t.Run("live link keeps its lock", func(t *testing.T) {
		h := setupOnline(t)
		in := h.cart(cl(h.hoodie, 1))
		in.Purpose, in.ReservationRef = contracts.LinkLiveCheckout, "live:s1:c1"
		_, tok := h.issue(t, in)
		testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash")), 201)
		if len(h.inv.reserves) != 0 || h.ord.created[0].Opts.ReservationRef != "live:s1:c1" {
			t.Fatalf("live: reserves %d, ref %q", len(h.inv.reserves), h.ord.created[0].Opts.ReservationRef)
		}
	})
}

// TestPayFirstRefusedForPreOrderInBangladesh (BUG-1012): Bangladesh allows at most 10 % of the goods value in advance
// for goods not ready to ship (DCOG 2021 ৩.২.১০), and a cart with a pre-order line is never ready to ship. Pay-first
// took the whole price online for such a cart. The page now says online pay-first is not for pre-order carts (the
// flag, the line's and the variant's pre_order), and the submit refuses it before anything is held, created or
// charged, recording the rejection; cash on delivery still places the order (shield may ask its capped advance). A
// workspace in another country is unaffected.
func TestPayFirstRefusedForPreOrderInBangladesh(t *testing.T) {
	h := setupOnline(t)
	pre := h.cat.add("DT-EID-027", "Eid Lehenga (pre-order)", 800000)
	h.cat.SetQuote(pre.ID, contracts.Quote{Price: money.BDT(800000), Rule: contracts.RulePreOrder, PreOrder: true})
	tpl, vs := h.cat.addTemplate("DT-KURTI-030", "Cotton Kurti", 95000, "S", "M")
	h.cat.SetQuote(vs[1].ID, contracts.Quote{Price: money.BDT(95000), Rule: contracts.RulePreOrder, PreOrder: true})
	line := func(p contracts.Product) map[string]any { return map[string]any{"product_id": p.ID, "qty": "1"} }

	_, tok := h.issue(t, h.cart(cl(pre, 1), cl(h.hoodie, 1)))
	page := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if page.Payment == nil || !page.Payment.OnlineBlockedForPreOrder || strings.Join(methods(page.Payment), ",") != "cod,online:bkash" ||
		!page.Lines[0].PreOrder || page.Lines[1].PreOrder {
		t.Fatalf("page: payment %+v, lines %+v", page.Payment, page.Lines)
	}
	rec := h.pub(t, "POST", "/links/"+tok+"/submit", onlineSubmit("bkash"))
	if rec.Code != 422 || testkit.ProblemCode(rec) != "prepayment_not_for_pre_order" || !strings.Contains(rec.Body.String(), "cash on delivery") {
		t.Fatalf("pay first with a pre-order line = %d %s", rec.Code, rec.Body)
	}
	if h.ord.createCount() != 0 || len(h.inv.reserves) != 0 || h.pay.requestCount() != 0 {
		t.Fatalf("refused, yet orders %d, holds %d, payments %d", h.ord.createCount(), len(h.inv.reserves), h.pay.requestCount())
	}
	if ev := h.events(t, "checkout.submission"); len(ev) != 1 || ev[0].Data["outcome"] != "rejected" || ev[0].Data["reject_code"] != "prepayment_not_for_pre_order" {
		t.Fatalf("rejection not recorded: %+v", ev)
	}
	// the shopper removes the pre-order line: pay-first is open again
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", with(onlineSubmit("bkash"),
		map[string]any{"lines": []any{line(h.hoodie)}})), 201)
	if res.Status != contracts.StatusDraft || res.NextAction.Type != checkout.NextPayOnline {
		t.Fatalf("without the pre-order line = %+v", res)
	}

	// a pre-order variant picked on the page counts too; cash on delivery places the order
	_, tok = h.issue(t, h.cart(cl(tpl, 1)))
	page = testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	vv := page.Lines[0].Variants // in the catalog's order (the fake's is random)
	if len(vv) != 2 {
		t.Fatalf("variants %+v", vv)
	}
	for _, v := range vv {
		if v.PreOrder != (v.ProductID == vs[1].ID) || !v.Available {
			t.Fatalf("variants %+v", vv)
		}
	}
	rec = h.pub(t, "POST", "/links/"+tok+"/submit", with(onlineSubmit("bkash"), map[string]any{"lines": []any{line(vs[1])}}))
	if rec.Code != 422 || testkit.ProblemCode(rec) != "prepayment_not_for_pre_order" {
		t.Fatalf("pre-order variant, pay first = %d %s", rec.Code, rec.Body)
	}
	cod := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", with(goodSubmit(), map[string]any{"lines": []any{line(vs[1])}})), 201)
	if cod.Outcome != checkout.OutcomeCreated || h.ord.created[len(h.ord.created)-1].In.PaymentMethod != "cod" {
		t.Fatalf("cash on delivery for a pre-order = %+v", cod)
	}

	// another country: no such rule, the card is paid first
	h.inCountry("AU")
	h.pay.setProviders(stripeStatus(true, true))
	_, tok = h.issue(t, h.cart(cl(pre, 1)))
	page = testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if page.Payment == nil || page.Payment.OnlineBlockedForPreOrder {
		t.Fatalf("AU page payment %+v", page.Payment)
	}
	// an Australian shopper's details: the international address (BUG-0490), no phone
	au := map[string]any{"name": "Olivia Brown", "payment_method": "online:stripe",
		"address": map[string]any{"line1": "1 George Street", "city": "Sydney", "region": "nsw", "post_code": "2000"}}
	if res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", au), 201); res.NextAction.Type != checkout.NextPayOnline {
		t.Fatalf("AU pay first with a pre-order = %+v", res.NextAction)
	}
}

var _ = httptest.NewRecorder
