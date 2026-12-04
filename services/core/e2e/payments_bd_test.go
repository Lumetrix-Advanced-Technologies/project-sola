package e2e

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Online prepayment on the Bangladesh rail (ADR-0021 Flow B): the shopper pays the merchant's own bKash account
// on a hosted page; only the provider's record (verified webhook / pull) moves the order — never the redirect.

// TestPaymentsBkashPrepaid: checkout link → "Pay now with bKash" → TEST page approve → the draft order is confirmed
// PREPAID and auto-approved by shield → books holds the money as a customer advance and applies it to the invoice
// → a partial refund through /v1/payments reverses it in books and on the order.
func TestPaymentsBkashPrepaid(t *testing.T) {
	e := E2E(t)
	p := e.NewProduct(t, ProductSpec{Label: "Panjabi", ListPrice: 220000, Cost: 90000, Qty: 10})
	token := e.StaffLink(t, []Line{{p.ID, 2}}, "")

	// --- the page offers bKash next to cash on delivery (BD pack), never a card ------------------------------
	page := e.Public.Get(t, "/public/v1/checkout/links/"+token).Expect(t, 200)
	opts := page.J.Get("payment.options")
	bk, ok := opts.Find(func(o J) bool { return o.Get("method").Str() == "online:bkash" })
	Check(t, page, ok, "the BD checkout page does not offer online:bkash")
	Eq(t, page, "bKash option kind", bk.Get("kind").Str(), "online")
	Eq(t, page, "bKash option mode", bk.Get("mode").Str(), "simulator")
	_, card := opts.Find(func(o J) bool {
		return o.Get("channel").Str() == "card" || strings.Contains(o.Get("method").Str(), "stripe")
	})
	Check(t, page, !card, "a Bangladeshi shopper must not be offered a card payment at launch (ADR-0021 §7)")
	Eq(t, page, "cash on delivery stays the default", page.J.Get("payment.default").Str(), "cod")

	// --- submit (idempotent): a draft order holding its stock, a hosted bKash page for the total ------------
	cust := NewCustomer("Karim "+strings.ToUpper(e.RunID), 3)
	body := SubmitBody(cust, []Line{{p.ID, 2}}, "online:bkash", "")
	key := e.Uniq("pay-submit")
	sub := e.OnlineSubmit(t, token, body, Idem(key))
	number, statusToken := sub.J.Get("order_number").Str(), sub.J.Get("public_status_token").Str()
	total := sub.J.Get("totals.total_minor").Int()
	Check(t, sub, total > 2*p.ListPrice-1, "order total %d below the items", total)
	payURL := sub.J.Get("next_action.payment_url").Str()
	rep := e.Public.Post(t, "/public/v1/checkout/links/"+token+"/submit", body, Idem(key)).Expect(t, 201)
	Eq(t, rep, "replayed submit: same order", rep.J.Get("order_number").Str(), number)
	Eq(t, rep, "replayed submit: same payment page", rep.J.Get("next_action.payment_url").Str(), payURL)

	o := e.OrderByNumber(t, number)
	oid := o.J.Get("id").Str()
	Eq(t, o, "draft until paid", o.J.Get("status").Str(), "draft")
	Eq(t, o, "order payment method", o.J.Get("payment_method").Str(), "prepaid")
	Eq(t, o, "order payment provider", o.J.Get("payment_provider").Str(), "bkash")
	e.WaitStock(t, p.ID, "the pay-first order to hold its 2 units", func(s StockLevel) bool { return s.Reserved == 2 && s.Available == 8 })

	atts := e.OrderAttempts(t, e.Owner, oid)
	Check(t, o, len(atts) == 1, "want exactly one payment attempt for the order (replay must not open another), got %d", len(atts))
	att := atts[0]
	aid := att.Get("id").Str()
	ar := e.Attempt(t, e.Owner, aid)
	Eq(t, ar, "attempt status", ar.J.Get("status").Str(), "requires_action")
	Eq(t, ar, "attempt provider", ar.J.Get("provider").Str(), "bkash")
	Eq(t, ar, "attempt purpose", ar.J.Get("purpose").Str(), "order_prepayment")
	Eq(t, ar, "attempt amount == order total (never the client's)", ar.J.Get("amount.minor").Int(), total)
	Eq(t, ar, "attempt currency", ar.J.Get("amount.currency").Str(), "BDT")

	// --- the TEST page: approve (bKash authorises, Owletly executes on the verified pull) -----------------------
	sim := SimToken(t, sub, payURL)
	sp := e.SimPage(t, sim)
	Eq(t, sp, "TEST page provider", sp.J.Get("provider").Str(), "bkash")
	Eq(t, sp, "TEST page amount", sp.J.Get("amount.minor").Int(), total)
	Eq(t, sp, "TEST page status before paying", sp.J.Get("status").Str(), "requires_action")
	Check(t, sp, sp.J.Get("merchant").Str() != "", "TEST page does not name the merchant")
	done := e.SimComplete(t, sim, "approve")
	redirect := done.J.Get("redirect_url").Str()
	Check(t, done, strings.Contains(redirect, "/public/v1/payments/return/"), "approved session without a return redirect: %q", redirect)

	ar = e.WaitAttempt(t, e.Owner, aid, "captured")
	Eq(t, ar, "captured amount", ar.J.Get("amount_captured.minor").Int(), total)
	Eq(t, ar, "payment method shown (no card data)", ar.J.Get("payment_method.type").Str(), "bkash")
	// the payer's browser lands on the return endpoint: it pulls and redirects to the order page with a hint
	back := e.Public.Get(t, strings.TrimPrefix(redirect, e.Cfg.BaseURL)).Expect(t, 303)
	loc := back.Header.Get("Location")
	Check(t, back, strings.Contains(loc, "status=captured") && strings.Contains(loc, "payment_attempt="+aid), "return redirect %q", loc)

	// --- the order: paid online → pending_verification → shield PREPAID auto-approve → dispatched ------------
	o = e.WaitOrderStatus(t, oid, "ready_for_dispatch", "dispatched")
	var paidStep, approved bool
	for _, h := range o.J.Get("history").Arr() {
		paidStep = paidStep || (h.Get("from_status").Str() == "draft" && h.Get("to_status").Str() == "pending_verification")
		approved = approved || (h.Get("from_status").Str() == "pending_verification" && h.Get("to_status").Str() == "ready_for_dispatch")
	}
	Check(t, o, paidStep && approved, "order history should go draft → pending_verification (paid) → ready_for_dispatch")
	o = e.WaitRisk(t, oid, "auto_approve")
	sv := e.Owner.Get(t, "/v1/shield/orders/"+oid).Expect(t, 200)
	_, prepaid := sv.J.Get("assessment.reasons").Find(func(r J) bool { return r.Get("code").Str() == "PREPAID" })
	Check(t, sv, prepaid, "shield should auto-approve a fully prepaid order with reason PREPAID")
	o = e.WaitDispatched(t, oid)
	Eq(t, o, "order paid", o.J.Get("paid_minor").Int(), total)
	Eq(t, o, "nothing due on delivery", o.J.Get("due_minor").Int(), 0)
	sh := e.Owner.Get(t, "/v1/shield/shipments?order_id="+oid).Expect(t, 200)
	parcel, ok := sh.J.Get("data").Find(func(x J) bool { return x.Get("status").Str() != "cancelled" })
	Check(t, sh, ok, "no parcel for the dispatched prepaid order")
	Eq(t, sh, "a prepaid parcel collects no cash", parcel.Get("cod_amount_minor").Int(), 0)
	e.WaitStock(t, p.ID, "the dispatched units to leave the warehouse", func(s StockLevel) bool { return s.OnHand == 8 && s.Reserved == 0 })
	ps := e.OnlineStatus(t, statusToken)
	Eq(t, ps, "order page: online payment state", ps.J.Get("payment.state").Str(), "paid")

	// --- books: Dr bKash clearing / Cr customer advances, applied to the invoice at dispatch ------------------
	capture := e.Eventually(t, "books to record the captured bKash payment", func() (*Res, bool) {
		r := e.BooksPayments(t, e.Owner, oid)
		_, ok := r.J.Get("data").Find(func(x J) bool {
			return x.Get("source_module").Str() == "payments" && x.Get("direction").Str() == "inbound"
		})
		return r, ok
	})
	var inbound []J
	for _, x := range capture.J.Get("data").Arr() {
		if x.Get("direction").Str() == "inbound" {
			inbound = append(inbound, x)
		}
	}
	Check(t, capture, len(inbound) == 1, "want one inbound books payment for the prepaid order, got %d", len(inbound))
	bp := inbound[0]
	Eq(t, capture, "books payment amount", bp.Get("amount_minor").Int(), total)
	Eq(t, capture, "books payment method", bp.Get("method").Str(), "bkash")
	Eq(t, capture, "books payment posting key", bp.Get("source_ref").Str(), "attempt:"+aid+":captured")
	er, bySub := e.Entry(t, bp.Get("entry_id").Str())
	Eq(t, er, "capture entry: Dr bKash merchant wallet (clearing)", bySub["wallet"], total)
	Eq(t, er, "capture entry: Cr customer advances", -bySub["customer_advances"], total)
	inv := e.OrderInvoice(t, oid, func(j J) bool { return j.Get("state").Str() == "paid" }, "the dispatched order's invoice to be paid by the advance")
	Eq(t, inv, "invoice total", inv.J.Get("total_minor").Int(), total)
	Eq(t, inv, "invoice paid", inv.J.Get("amount_paid_minor").Int(), total)
	e.LedgerBalanced(t)

	// --- partial refund through /v1/payments ---------------------------------------------------------------
	refund := total / 4
	e.Accountant.Post(t, "/v1/payments/attempts/"+aid+"/refund", map[string]any{"amount": map[string]any{"minor": refund, "currency": "BDT"},
		"reason": "e2e goodwill"}).Expect(t, 403)
	e.Owner.Post(t, "/v1/payments/attempts/"+aid+"/refund", map[string]any{"amount": map[string]any{"minor": total + 1, "currency": "BDT"},
		"reason": "too much"}).Problem(t, 422, "refund_exceeds_captured")
	rf := e.Owner.Post(t, "/v1/payments/attempts/"+aid+"/refund", map[string]any{"amount": map[string]any{"minor": refund, "currency": "BDT"},
		"reason": "e2e goodwill " + e.RunID}).Expect(t, 201)
	Eq(t, rf, "refund status", rf.J.Get("status").Str(), "succeeded")
	refundID := rf.J.Get("id").Str()
	ar = e.WaitAttempt(t, e.Owner, aid, "partially_refunded")
	Eq(t, ar, "attempt refunded", ar.J.Get("amount_refunded.minor").Int(), refund)
	Eq(t, ar, "attempt still refundable", ar.J.Get("amount_refundable.minor").Int(), total-refund)

	// books: an outbound payment reverses the clearing (Dr customer advances / Cr bKash), the invoice re-opens by
	// the refunded amount; sales follows the same money (paid down, due up) — both agree.
	out := e.Eventually(t, "books to post the online refund", func() (*Res, bool) {
		r := e.BooksPayments(t, e.Owner, oid)
		_, ok := r.J.Get("data").Find(func(x J) bool {
			return x.Get("source_ref").Str() == "refund:"+refundID && x.Get("state").Str() == "posted"
		})
		return r, ok
	})
	rp, _ := out.J.Get("data").Find(func(x J) bool { return x.Get("source_ref").Str() == "refund:"+refundID })
	Eq(t, out, "refund payment direction", rp.Get("direction").Str(), "outbound")
	Eq(t, out, "refund payment amount", rp.Get("amount_minor").Int(), refund)
	rer, rSub := e.Entry(t, rp.Get("entry_id").Str())
	Eq(t, rer, "refund entry: Cr bKash merchant wallet", -rSub["wallet"], refund)
	Eq(t, rer, "refund entry: Dr customer advances", rSub["customer_advances"], refund)
	capAfter, _ := out.J.Get("data").Find(func(x J) bool { return x.Get("id").Str() == bp.Get("id").Str() })
	Eq(t, out, "capture payment: refunded part", capAfter.Get("amount_refunded_minor").Int(), refund)
	inv = e.OrderInvoice(t, oid, func(j J) bool { return j.Get("amount_paid_minor").Int() == total-refund }, "the invoice to show the refund")
	Eq(t, inv, "invoice due after the refund", inv.J.Get("amount_due_minor").Int(), refund)
	o = e.Eventually(t, "the order to show the refund (paid down, due up)", func() (*Res, bool) {
		r := e.Order(t, oid)
		return r, r.J.Get("paid_minor").Int() == total-refund && r.J.Get("due_minor").Int() == refund
	})
	Eq(t, o, "sales paid == books invoice paid", o.J.Get("paid_minor").Int(), inv.J.Get("amount_paid_minor").Int())
	Eq(t, o, "sales due == books invoice due", o.J.Get("due_minor").Int(), inv.J.Get("amount_due_minor").Int())
	e.LedgerBalanced(t)

	// a second refund larger than what is left is refused; the attempt is unchanged
	e.Owner.Post(t, "/v1/payments/attempts/"+aid+"/refund", map[string]any{"amount": map[string]any{"minor": total - refund + 1, "currency": "BDT"},
		"reason": "too much"}).Problem(t, 422, "refund_exceeds_captured")
}

// TestPaymentsDeclineAndExpiry: a declined or expired online payment releases the order's stock hold and leaves the
// draft waiting; the shopper retries (a new attempt, the hold taken again) or falls back to cash on delivery.
func TestPaymentsDeclineAndExpiry(t *testing.T) {
	e := E2E(t)
	t.Run("decline_then_retry", func(t *testing.T) {
		p := e.NewProduct(t, ProductSpec{Label: "Saree", ListPrice: 310000, Cost: 120000, Qty: 3})
		token := e.StaffLink(t, []Line{{p.ID, 2}}, "")
		sub := e.OnlineSubmit(t, token, SubmitBody(NewCustomer("Decline "+e.RunID, 4), []Line{{p.ID, 2}}, "online:bkash", ""))
		statusToken, total := sub.J.Get("public_status_token").Str(), sub.J.Get("totals.total_minor").Int()
		oid := e.OrderByNumber(t, sub.J.Get("order_number").Str()).J.Get("id").Str()
		e.WaitStock(t, p.ID, "the hold of 2 units", func(s StockLevel) bool { return s.Reserved == 2 })

		first := sub.J.Get("next_action.payment_url").Str()
		dec := e.SimComplete(t, SimToken(t, sub, first), "decline")
		Eq(t, dec, "declined session", dec.J.Get("status").Str(), "failed")
		a1 := e.OrderAttempts(t, e.Owner, oid)[0].Get("id").Str()
		e.WaitAttempt(t, e.Owner, a1, "failed")
		st := e.WaitOnlineState(t, statusToken, "failed")
		Eq(t, st, "next action after a decline", st.J.Get("next_action.type").Str(), "payment_failed")
		Check(t, st, st.J.Get("next_action.can_retry").Bool(), "a declined payment must be retryable")
		Check(t, st, st.J.Get("next_action.cod_available").Bool(), "a BD store offers cash on delivery as the fallback")
		e.WaitStock(t, p.ID, "the declined order's hold to be released", func(s StockLevel) bool { return s.Reserved == 0 && s.Available == 3 })
		Eq(t, e.Order(t, oid), "order stays a draft", e.Order(t, oid).J.Get("status").Str(), "draft")

		// retry: a new attempt (number 2), the hold is taken again, approve → paid and confirmed
		rt := e.Public.Post(t, "/public/v1/checkout/orders/"+statusToken+"/pay", nil).Expect(t, 200)
		Eq(t, rt, "retry next action", rt.J.Get("next_action.type").Str(), "pay_online")
		second := rt.J.Get("next_action.payment_url").Str()
		Check(t, rt, second != "" && second != first, "the retry must open a new payment page")
		e.WaitStock(t, p.ID, "the retry to hold the 2 units again", func(s StockLevel) bool { return s.Reserved == 2 })
		atts := e.OrderAttempts(t, e.Owner, oid)
		Check(t, rt, len(atts) == 2 && atts[1].Get("number").Int() == 2, "want attempts #1 (failed) and #2, got %d", len(atts))
		e.SimComplete(t, SimToken(t, rt, second), "approve")
		e.WaitAttempt(t, e.Owner, atts[1].Get("id").Str(), "captured")
		o := e.WaitOrderStatus(t, oid, "ready_for_dispatch", "dispatched")
		Eq(t, o, "retried order paid", o.J.Get("paid_minor").Int(), total)
		e.WaitOnlineState(t, statusToken, "paid")
		// the declined attempt took no money: books holds exactly one capture
		bp := e.Eventually(t, "one books capture for the retried order", func() (*Res, bool) {
			r := e.BooksPayments(t, e.Owner, oid)
			n := 0
			for _, x := range r.J.Get("data").Arr() {
				if x.Get("source_module").Str() == "payments" && x.Get("direction").Str() == "inbound" {
					n++
				}
			}
			return r, n == 1
		})
		_, ok := bp.J.Get("data").Find(func(x J) bool { return x.Get("source_ref").Str() == "attempt:"+a1+":captured" })
		Check(t, bp, !ok, "the declined attempt was booked")
	})

	t.Run("expiry_then_cash_on_delivery", func(t *testing.T) {
		p := e.NewProduct(t, ProductSpec{Label: "Lehenga", ListPrice: 450000, Cost: 200000, Qty: 4})
		token := e.StaffLink(t, []Line{{p.ID, 2}}, "")
		cust := NewCustomer("Expiry "+e.RunID, 3)
		sub := e.OnlineSubmit(t, token, SubmitBody(cust, []Line{{p.ID, 2}}, "online:bkash", ""))
		statusToken, total := sub.J.Get("public_status_token").Str(), sub.J.Get("totals.total_minor").Int()
		oid := e.OrderByNumber(t, sub.J.Get("order_number").Str()).J.Get("id").Str()
		e.WaitStock(t, p.ID, "the hold of 2 units", func(s StockLevel) bool { return s.Reserved == 2 })
		a := e.Attempt(t, e.Owner, e.OrderAttempts(t, e.Owner, oid)[0].Get("id").Str())
		aid := a.J.Get("id").Str()
		exp, err := time.Parse(time.RFC3339Nano, a.J.Get("expires_at").Str())
		Check(t, a, err == nil, "attempt expires_at %q: %v", a.J.Get("expires_at").Str(), err)

		// the shopper never pays: the attempt runs out (the expiry job, here run as of just after the expiry)
		x := e.OpsAction(t, "payments", "payments.expire_attempts", e.TenantID, map[string]any{"as_of": exp.Add(time.Minute).UTC().Format(time.RFC3339)})
		Check(t, x, x.J.Get("result.expired").Int() >= 1, "expire_attempts closed nothing")
		e.WaitAttempt(t, e.Owner, aid, "expired")
		st := e.WaitOnlineState(t, statusToken, "failed")
		Eq(t, st, "failure after expiry", st.J.Get("payment.failure_code").Str(), "payment_expired")
		e.WaitStock(t, p.ID, "the expired order's hold to be released", func(s StockLevel) bool { return s.Reserved == 0 && s.Available == 4 })

		// approving the expired bKash session afterwards takes no money: Owletly never executes a closed attempt
		e.SimComplete(t, SimToken(t, sub, sub.J.Get("next_action.payment_url").Str()), "approve")
		late := e.Attempt(t, e.Owner, aid)
		Eq(t, late, "a closed bKash attempt stays expired", late.J.Get("status").Str(), "expired")
		Eq(t, late, "nothing captured after expiry", late.J.Get("amount_captured.minor").Int(), 0)

		// cash on delivery instead: the order is confirmed as COD and goes through shield like any COD order
		cod := e.Public.Post(t, "/public/v1/checkout/orders/"+statusToken+"/cod", nil).Expect(t, 200)
		Eq(t, cod, "online payment state after the fallback", cod.J.Get("payment.state").Str(), "cod_fallback")
		again := e.Public.Post(t, "/public/v1/checkout/orders/"+statusToken+"/cod", nil).Expect(t, 200)
		Eq(t, again, "COD fallback is idempotent", again.J.Get("payment.state").Str(), "cod_fallback")
		e.Public.Post(t, "/public/v1/checkout/orders/"+statusToken+"/pay", nil).Problem(t, 409, "cod_chosen")
		o := e.WaitOrderStatus(t, oid, "ready_for_dispatch", "dispatched")
		Eq(t, o, "payment method after the fallback", o.J.Get("payment_method").Str(), "cod")
		Eq(t, o, "nothing paid online", o.J.Get("paid_minor").Int(), 0)
		Eq(t, o, "the whole total is due on delivery", o.J.Get("due_minor").Int(), total)
		o = e.WaitDispatched(t, oid)
		sh := e.Owner.Get(t, "/v1/shield/shipments?order_id="+oid).Expect(t, 200)
		parcel, ok := sh.J.Get("data").Find(func(x J) bool { return x.Get("status").Str() != "cancelled" })
		Check(t, sh, ok, "no parcel for the COD fallback order")
		Eq(t, sh, "the parcel collects the total", parcel.Get("cod_amount_minor").Int(), total)
		e.WaitStock(t, p.ID, "the COD order's units to be shipped", func(s StockLevel) bool { return s.OnHand == 2 && s.Reserved == 0 })
		bp := e.BooksPayments(t, e.Owner, oid)
		_, booked := bp.J.Get("data").Find(func(x J) bool { return x.Get("source_module").Str() == "payments" })
		Check(t, bp, !booked, "an expired online payment was booked")
	})
}

// TestPaymentsWebhooks: provider webhooks arrive twice, late or forged. A replayed simulator webhook is
// acknowledged as a duplicate, a re-notification of a settled payment changes nothing, unsigned bKash hints are
// only pulled, and forged signatures are refused without any state change.
func TestPaymentsWebhooks(t *testing.T) {
	e := E2E(t)
	p := e.NewProduct(t, ProductSpec{Label: "Fatua", ListPrice: 95000, Cost: 40000, Qty: 6})

	// a captured payment ...
	token := e.StaffLink(t, []Line{{p.ID, 1}}, "")
	sub := e.OnlineSubmit(t, token, SubmitBody(NewCustomer("Hook "+e.RunID, 2), []Line{{p.ID, 1}}, "online:bkash", ""))
	total := sub.J.Get("totals.total_minor").Int()
	oid := e.OrderByNumber(t, sub.J.Get("order_number").Str()).J.Get("id").Str()
	e.SimComplete(t, SimToken(t, sub, sub.J.Get("next_action.payment_url").Str()), "approve")
	aid := e.OrderAttempts(t, e.Owner, oid)[0].Get("id").Str()
	ar := e.WaitAttempt(t, e.Owner, aid, "captured")
	e.WaitOrderStatus(t, oid, "ready_for_dispatch", "dispatched")
	ref := ar.J.Get("provider_ref").Str()
	succ, ok := ar.J.Get("webhooks").Find(func(w J) bool { return w.Get("type").Str() == "payment.succeeded" })
	Check(t, ar, ok, "no payment.succeeded webhook in the attempt's trail")
	trail := len(ar.J.Get("webhooks").Arr())
	booked := e.Eventually(t, "the capture in books", func() (*Res, bool) {
		r := e.BooksPayments(t, e.Owner, oid)
		return r, len(r.J.Get("data").Arr()) == 1
	})
	bookedID := booked.J.Get("data.0.id").Str()
	captureEvents := func() int {
		r := e.Ops.Get(t, "/ops/v1/events/recent?source=payments&tenant_id="+e.TenantID+"&limit=200&reason=e2e+webhook+check").Expect(t, 200)
		n := 0
		for _, ev := range r.J.Get("data").Arr() {
			if ev.Get("subject").Str() == aid && ev.Get("type").Str() == "payments.payment.captured" {
				n++
			}
		}
		return n
	}
	Eq(t, ar, "payments.payment.captured events for the attempt", captureEvents(), 1)

	genuine := SimEvent{ID: succ.Get("event_id").Str(), Type: "payment.succeeded", ProviderType: "simulator.payment.succeeded", Provider: "bkash",
		Mode: "simulator", CreatedAt: time.Now().UTC(), TenantID: e.TenantID, Owner: "payments", AttemptID: ref, PaymentID: ref, Status: "captured",
		Amount: map[string]any{"minor": total, "currency": "BDT"}}

	t.Run("replayed_webhook_is_a_duplicate", func(t *testing.T) {
		r := e.SimHook(t, "payments", e.simWebhookKey(), genuine).Expect(t, 200)
		Eq(t, r, "replayed simulator webhook", r.J.Get("status").Str(), "duplicate")
		again := e.Attempt(t, e.Owner, aid)
		Eq(t, again, "webhook trail after the replay", len(again.J.Get("webhooks").Arr()), trail)
		w, _ := again.J.Get("webhooks").Find(func(w J) bool { return w.Get("event_id").Str() == genuine.ID })
		Eq(t, again, "the replayed event was processed once", w.Get("process_count").Int(), 1)
	})

	t.Run("renotified_capture_changes_nothing", func(t *testing.T) {
		fresh := genuine
		fresh.ID = "simevt_e2e" + strings.ReplaceAll(e.Uniq("x"), "-", "")
		r := e.SimHook(t, "payments", e.simWebhookKey(), fresh).Expect(t, 200)
		Eq(t, r, "a new event about a settled payment is processed (pulled)", r.J.Get("status").Str(), "processed")
		hint := e.Public.Get(t, "/hooks/payments/bkash?paymentID="+ref+"&status=success").Expect(t, 200)
		Check(t, hint, hint.J.Get("status").Str() != "", "bKash callback hint not acknowledged")
		after := e.Attempt(t, e.Owner, aid)
		Eq(t, after, "attempt status", after.J.Get("status").Str(), "captured")
		Eq(t, after, "captured once", after.J.Get("amount_captured.minor").Int(), total)
		Eq(t, after, "trail grew by the two notifications", len(after.J.Get("webhooks").Arr()), trail+2)
		Eq(t, after, "no second capture event", captureEvents(), 1)
		bp := e.BooksPayments(t, e.Owner, oid)
		Eq(t, bp, "books payments of the order", len(bp.J.Get("data").Arr()), 1)
		Eq(t, bp, "the same books payment", bp.J.Get("data.0.id").Str(), bookedID)
		Eq(t, e.Order(t, oid), "order paid once", e.Order(t, oid).J.Get("paid_minor").Int(), total)
	})

	t.Run("forged_webhooks_are_refused", func(t *testing.T) {
		// an attempt still waiting for the shopper
		tk := e.StaffLink(t, []Line{{p.ID, 1}}, "")
		open := e.OnlineSubmit(t, tk, SubmitBody(NewCustomer("Forged "+e.RunID, 2), []Line{{p.ID, 1}}, "online:bkash", ""))
		ooid := e.OrderByNumber(t, open.J.Get("order_number").Str()).J.Get("id").Str()
		oa := e.Attempt(t, e.Owner, e.OrderAttempts(t, e.Owner, ooid)[0].Get("id").Str())
		oaid, oref := oa.J.Get("id").Str(), oa.J.Get("provider_ref").Str()
		before := len(oa.J.Get("webhooks").Arr())
		t.Cleanup(func() { e.Owner.call(http.MethodPost, "/v1/payments/attempts/"+oaid+"/cancel", nil, nil) })

		forged := SimEvent{ID: "simevt_forged" + strings.ReplaceAll(e.Uniq("f"), "-", ""), Type: "payment.succeeded", Provider: "bkash",
			Mode: "simulator", CreatedAt: time.Now().UTC(), TenantID: e.TenantID, Owner: "payments", AttemptID: oref, PaymentID: oref,
			Status: "captured", Amount: map[string]any{"minor": open.J.Get("totals.total_minor").Int(), "currency": "BDT"}}
		e.SimHook(t, "payments", "not-the-simulator-key", forged).Expect(t, 401)
		// a genuine signature outside the 5-minute window is a replay: refused too
		raw := []byte(`{"id":"` + forged.ID + `","type":"payment.succeeded","provider":"bkash","tenant_id":"` + e.TenantID + `","attempt_id":"` + oref + `"}`)
		e.Public.Do(t, http.MethodPost, "/hooks/payments/simulator", raw, Header("X-Owletly-Simulator", "bkash"),
			Header("X-Owletly-Signature", signTimestamped(e.simWebhookKey(), time.Now().Add(-10*time.Minute), raw))).Expect(t, 401)
		// a forged Stripe-Signature: the Connect endpoint does not exist on a simulated deployment (404), billing's
		// verifies before parsing (401)
		stripeBody := []byte(`{"id":"evt_forged","type":"checkout.session.completed","account":"acct_forged","data":{"object":{"id":"cs_forged","payment_intent":"` + oref + `"}}}`)
		forgedSig := "t=" + time.Now().Format("20060102") + ",v1=" + strings.Repeat("ab", 32)
		e.Public.Do(t, http.MethodPost, "/hooks/payments/stripe", stripeBody, Header("Stripe-Signature", forgedSig)).Expect(t, 401, 404)
		e.Public.Do(t, http.MethodPost, "/hooks/billing/stripe", stripeBody, Header("Stripe-Signature", forgedSig)).Expect(t, 401)

		after := e.Attempt(t, e.Owner, oaid)
		Eq(t, after, "a forged webhook moves nothing", after.J.Get("status").Str(), "requires_action")
		Eq(t, after, "nothing captured", after.J.Get("amount_captured.minor").Int(), 0)
		Eq(t, after, "forged events are not recorded", len(after.J.Get("webhooks").Arr()), before)
		Eq(t, e.Order(t, ooid), "the order still waits for its payment", e.Order(t, ooid).J.Get("status").Str(), "draft")
	})
}
