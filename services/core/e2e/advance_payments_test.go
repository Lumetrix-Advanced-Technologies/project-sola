package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Shield's advance fee on the payments integration (ADR-0021 step 4, 2026-12-02): the advance a risky COD order must
// pay is a contracts.Payments attempt (purpose advance_fee) on the merchant's own bKash or Nagad account — the
// simulators' TEST page here — never the deprecated wallet kind. Books keys off payments' money events, so the
// advance is posted exactly once whatever shield publishes too.
//
//	bkash_paid          policy advance → advance page (payments rail, bKash and Nagad offered) → TEST page approve →
//	                    return chain says paid → ready_for_dispatch → books: one capture (Dr wallet / Cr customer
//	                    advances) under the payments posting key, applied to the invoice at dispatch; sales counts it once
//	voice_to_advance    a voice-confirm order the merchant escalates to an advance (override) → paid the same way
//	decline_then_retry  decline → the page shows the failure, no open attempt → retry (a new attempt) → approve
//	expiry              an unpaid advance past its deadline (ops shield.expire_advances, dev time lever): the open
//	                    attempt is cancelled at payments and advance_fee_expired_action applies — manual review by
//	                    default, the order cancelled when the merchant opted in
//	cancel_refund       an order cancelled after its advance was paid (auto-dispatch off): refunded in full to the
//	                    original payment automatically; books posts the refund once
//	nagad_paid          the shopper chooses Nagad on the advance page: Nagad's TEST page, books on the Nagad wallet
func TestAdvanceFeeThroughPayments(t *testing.T) {
	e := E2E(t)
	p := e.NewProduct(t, ProductSpec{Label: "Lehenga", ListPrice: 240000, Cost: 100000, Qty: 30})
	e.ShieldSettings(t, map[string]any{"new_customer_policy": "advance",
		"voice_quiet_hours": map[string]any{"start": "00:00", "end": "00:00"}})

	t.Run("bkash_paid", func(t *testing.T) {
		a := e.newAdvanceOrder(t, p, 1)
		aid, done := e.payAdvanceOnline(t, a, "bkash", "approve")
		Check(t, done, strings.Contains(e.followReturn(t, done.J.Get("redirect_url").Str()), "payment=paid"), "the payer's return did not report the advance paid")
		e.waitAdvancePaid(t, a)
		o := e.WaitDispatched(t, a.orderID)
		Eq(t, o, "advance paid on the order (counted once)", o.J.Get("advance_paid_minor").Int(), a.fee)
		e.verifyAdvanceBookedOnce(t, a, aid, "bkash", "1150")
		inv := e.OrderInvoice(t, a.orderID, func(j J) bool { return j.Get("amount_paid_minor").Int() == a.fee },
			"the dispatched order's invoice to carry the advance")
		Eq(t, inv, "invoice due on delivery", inv.J.Get("amount_due_minor").Int(), inv.J.Get("total_minor").Int()-a.fee)
		e.verifyAdvanceBookedOnce(t, a, aid, "bkash", "1150") // still once after dispatch and the invoice
		e.LedgerBalanced(t)
	})

	t.Run("voice_to_advance", func(t *testing.T) {
		e.ShieldSettings(t, map[string]any{"new_customer_policy": "voice"})
		cust := NewCustomer("Voice "+strings.ToUpper(e.RunID), 0) // no courier history; nobody reports the call: the order waits
		token := e.StaffLink(t, []Line{{p.ID, 1}}, "")
		sub := e.Submit(t, token, SubmitBody(cust, []Line{{p.ID, 1}}, "cod", ""))
		oid := e.OrderByNumber(t, sub.J.Get("order_number").Str()).J.Get("id").Str()
		e.WaitOrderStatus(t, oid, "voice_confirming")
		ov := e.Owner.Post(t, "/v1/shield/orders/"+oid+"/override", map[string]any{"decision": "advance_fee",
			"reason": "e2e: the customer asked to pay in advance"}).OK(t)
		Check(t, ov, ov.Status < 300, "override")
		e.WaitOrderStatus(t, oid, "advance_required")
		a := e.advanceOf(t, oid, sub.J.Get("public_status_token").Str())
		aid, _ := e.payAdvanceOnline(t, a, "bkash", "approve")
		e.waitAdvancePaid(t, a)
		e.WaitOrderStatus(t, oid, "ready_for_dispatch", "dispatched")
		e.verifyAdvanceBookedOnce(t, a, aid, "bkash", "1150")
	})

	t.Run("decline_then_retry", func(t *testing.T) {
		a := e.newAdvanceOrder(t, p, 1)
		first, _ := e.payAdvanceOnline(t, a, "bkash", "decline")
		e.WaitAttempt(t, e.Owner, first, "failed")
		pg := e.Eventually(t, "the advance page to show the declined payment", func() (*Res, bool) {
			r := e.Public.Get(t, "/public/v1/shield/advance/"+a.payToken)
			return r, r.J.Get("failure_code").Str() != ""
		})
		Eq(t, pg, "advance still awaiting payment", pg.J.Get("status").Str(), "awaiting_payment")
		Check(t, pg, !pg.J.Get("next_action").Exists(), "a declined attempt is still offered: %s", pg.J.Get("next_action"))
		Eq(t, e.Order(t, a.orderID), "order still waits for the advance", e.Order(t, a.orderID).J.Get("status").Str(), "advance_required")
		second, _ := e.payAdvanceOnline(t, a, "bkash", "approve")
		Check(t, pg, second != first, "the retry reused the declined attempt %s", first)
		e.waitAdvancePaid(t, a)
		e.WaitOrderStatus(t, a.orderID, "ready_for_dispatch", "dispatched")
		var advAttempts []string
		for _, x := range e.OrderAttempts(t, e.Owner, a.orderID) {
			if x.Get("purpose").Str() == "advance_fee" {
				advAttempts = append(advAttempts, x.Get("id").Str()+":"+x.Get("status").Str())
			}
		}
		Eq(t, pg, "the order's advance attempts", strings.Join(advAttempts, ","), first+":failed,"+second+":captured")
		e.verifyAdvanceBookedOnce(t, a, second, "bkash", "1150")
	})

	t.Run("expiry", func(t *testing.T) {
		ttl := e.Owner.Get(t, "/v1/shield/settings").Expect(t, 200).J.Get("settings.advance_fee_ttl_hours").Int()
		Check(t, nil, ttl > 0, "advance_fee_ttl_hours %d", ttl)
		late := time.Now().Add(time.Duration(ttl+1) * time.Hour).UTC().Format(time.RFC3339)

		// default action: manual review (D-046: shield never cancels on its own initiative)
		a := e.newAdvanceOrder(t, p, 1)
		open, _ := e.payAdvanceOnline(t, a, "bkash", "") // the shopper opened the page and walked away
		early := e.OpsAction(t, "shield", "shield.expire_advances", e.TenantID, map[string]any{"order_id": a.orderID,
			"as_of": time.Now().Add(time.Minute).UTC().Format(time.RFC3339)})
		Eq(t, early, "nothing expires before the deadline", early.J.Get("result.expired").Int(), 0)
		r := e.OpsAction(t, "shield", "shield.expire_advances", e.TenantID, map[string]any{"order_id": a.orderID, "as_of": late})
		Eq(t, r, "advances expired", r.J.Get("result.expired").Int(), 1)
		e.WaitAttempt(t, e.Owner, open, "cancelled")
		sv := e.Eventually(t, "the expired advance to go to manual review", func() (*Res, bool) {
			r := e.Owner.Get(t, "/v1/shield/orders/"+a.orderID)
			return r, r.J.Get("verification.state").Str() == "manual_review"
		})
		Eq(t, sv, "advance status", latestAdvance(sv.J).Get("status").Str(), "expired")
		Check(t, sv, strings.Contains(sv.J.Get("verification.review_reason").Str(), "not paid"), "review reason %q", sv.J.Get("verification.review_reason").Str())
		Eq(t, e.Order(t, a.orderID), "the order is kept (manual review)", e.Order(t, a.orderID).J.Get("status").Str(), "advance_required")
		again := e.OpsAction(t, "shield", "shield.expire_advances", e.TenantID, map[string]any{"order_id": a.orderID, "as_of": late})
		Eq(t, again, "expiry is applied once", again.J.Get("result.expired").Int(), 0)

		// the merchant opted in to cancelling unpaid orders
		e.ShieldSettings(t, map[string]any{"advance_fee_expired_action": "cancel"})
		b := e.newAdvanceOrder(t, p, 1)
		r = e.OpsAction(t, "shield", "shield.expire_advances", e.TenantID, map[string]any{"order_id": b.orderID, "as_of": late})
		Eq(t, r, "advances expired (cancel)", r.J.Get("result.expired").Int(), 1)
		e.WaitOrderStatus(t, b.orderID, "cancelled")
		bp := e.BooksPayments(t, e.Owner, b.orderID)
		Eq(t, bp, "an unpaid advance books nothing", len(bp.J.Get("data").Arr()), 0)
	})

	t.Run("cancel_refund", func(t *testing.T) {
		e.OpsTenantFlag(t, "shield.auto_dispatch", e.TenantID, false) // keep the paid order before dispatch
		a := e.newAdvanceOrder(t, p, 1)
		aid, _ := e.payAdvanceOnline(t, a, "bkash", "approve")
		e.waitAdvancePaid(t, a)
		e.WaitOrderStatus(t, a.orderID, "ready_for_dispatch")
		e.verifyAdvanceBookedOnce(t, a, aid, "bkash", "1150")
		e.Owner.Post(t, "/v1/sales/orders/"+a.orderID+"/cancel", map[string]any{"reason": "customer cancelled (e2e)"}).Expect(t, 200)

		at := e.WaitAttempt(t, e.Owner, aid, "refunded")
		Eq(t, at, "refunded in full to the original payment", at.J.Get("amount_refunded.minor").Int(), a.fee)
		sv := e.Eventually(t, "shield to record the refund", func() (*Res, bool) {
			r := e.Owner.Get(t, "/v1/shield/orders/"+a.orderID)
			return r, latestAdvance(r.J).Get("status").Str() == "refunded"
		})
		Eq(t, sv, "advance refunded amount", latestAdvance(sv.J).Get("refunded_amount_minor").Int(), a.fee)
		out := e.Eventually(t, "books to post the refund", func() (*Res, bool) {
			r := e.BooksPayments(t, e.Owner, a.orderID)
			_, ok := r.J.Get("data").Find(func(x J) bool { return x.Get("direction").Str() == "outbound" && x.Get("state").Str() == "posted" })
			return r, ok
		})
		var outbound []J
		for _, x := range out.J.Get("data").Arr() {
			if x.Get("direction").Str() == "outbound" {
				outbound = append(outbound, x)
			}
		}
		Eq(t, out, "refund payments in books (exactly once)", len(outbound), 1)
		Eq(t, out, "refund amount", outbound[0].Get("amount_minor").Int(), a.fee)
		Eq(t, out, "refund source", outbound[0].Get("source_module").Str(), "payments")
		er, sub := e.Entry(t, outbound[0].Get("entry_id").Str())
		Eq(t, er, "refund entry: Cr bKash wallet", -sub["wallet"], a.fee)
		Eq(t, er, "refund entry: Dr customer advances", sub["customer_advances"], a.fee)
		e.verifyAdvanceBookedOnce(t, a, aid, "bkash", "1150")
		e.LedgerBalanced(t)
	})

	t.Run("nagad_paid", func(t *testing.T) {
		a := e.newAdvanceOrder(t, p, 1)
		aid, done := e.payAdvanceOnline(t, a, "nagad", "approve")
		Check(t, done, strings.Contains(e.followReturn(t, done.J.Get("redirect_url").Str()), "payment=paid"), "the payer's return did not report the Nagad advance paid")
		e.waitAdvancePaid(t, a)
		at := e.Attempt(t, e.Owner, aid)
		Eq(t, at, "attempt provider", at.J.Get("provider").Str(), "nagad")
		sv := e.Owner.Get(t, "/v1/shield/orders/"+a.orderID).Expect(t, 200)
		Eq(t, sv, "advance provider", latestAdvance(sv.J).Get("provider").Str(), "nagad")
		e.WaitOrderStatus(t, a.orderID, "ready_for_dispatch", "dispatched")
		e.verifyAdvanceBookedOnce(t, a, aid, "nagad", "1151")
	})
}

// advanceCase is an order waiting for its advance fee.
type advanceCase struct {
	orderID, statusToken, payToken string
	fee                            int64
}

// newAdvanceOrder submits a COD order for a new customer (no courier history: phone ending in 1) while the demo
// tenant's new_customer_policy is "advance", and waits until shield asks for the advance.
func (e *Env) newAdvanceOrder(t *testing.T, p Product, qty int) advanceCase {
	t.Helper()
	cust := NewCustomer("Advance "+strings.ToUpper(e.RunID), 1)
	token := e.StaffLink(t, []Line{{p.ID, qty}}, "")
	sub := e.Submit(t, token, SubmitBody(cust, []Line{{p.ID, qty}}, "cod", ""))
	oid := e.OrderByNumber(t, sub.J.Get("order_number").Str()).J.Get("id").Str()
	e.WaitOrderStatus(t, oid, "advance_required")
	return e.advanceOf(t, oid, sub.J.Get("public_status_token").Str())
}

// advanceOf reads the advance the order's public status page asks for.
func (e *Env) advanceOf(t *testing.T, orderID, statusToken string) advanceCase {
	t.Helper()
	// the page asks for the advance at once; the amount and link follow when shield's request job issued the link
	st := e.Eventually(t, "the order status page to ask for the advance with its link", func() (*Res, bool) {
		r := e.Public.Get(t, "/public/v1/checkout/orders/"+statusToken+"/status")
		return r, r.J.Get("next_action.type").Str() == "pay_advance" && r.J.Get("next_action.payment_url").Str() != ""
	})
	fee := st.J.Get("next_action.amount_minor").Int()
	Check(t, st, fee > 0, "advance amount missing")
	sv := e.Owner.Get(t, "/v1/shield/orders/"+orderID).Expect(t, 200)
	Eq(t, sv, "advance asked == shield's advance", latestAdvance(sv.J).Get("amount_minor").Int(), fee)
	Eq(t, sv, "new advances are on the payments rail (not the deprecated wallet kind)", latestAdvance(sv.J).Get("rail").Str(), "payments")
	return advanceCase{orderID: orderID, statusToken: statusToken, payToken: LinkToken(st.J.Get("next_action.payment_url").Str()), fee: fee}
}

// payAdvanceOnline opens a payments attempt on the advance page with provider and, unless outcome is "", presses
// that TEST page button. It returns the payments attempt id and the TEST page answer.
func (e *Env) payAdvanceOnline(t *testing.T, a advanceCase, provider, outcome string) (string, *Res) {
	t.Helper()
	pg := e.Public.Get(t, "/public/v1/shield/advance/"+a.payToken).Expect(t, 200)
	Eq(t, pg, "advance page amount", pg.J.Get("amount_minor").Int(), a.fee)
	Eq(t, pg, "advance page status", pg.J.Get("status").Str(), "awaiting_payment")
	Eq(t, pg, "advance page rail", pg.J.Get("rail").Str(), "payments")
	Eq(t, pg, "advance page country", pg.J.Get("country").Str(), "BD")
	Eq(t, pg, "Bangladesh offers bKash and Nagad (bKash first)", pg.J.Get("providers").String(), `["bkash","nagad"]`)
	Check(t, pg, len(pg.J.Get("disclosures").Arr()) > 0, "the advance page shows no disclosures before payment")
	pay := e.Public.Post(t, "/public/v1/shield/advance/"+a.payToken+"/pay", map[string]any{"provider": provider}).Expect(t, 200)
	Eq(t, pay, "pay rail", pay.J.Get("rail").Str(), "payments")
	Eq(t, pay, "pay provider", pay.J.Get("provider").Str(), provider)
	aid := pay.J.Get("attempt_id").Str()
	Check(t, pay, aid != "", "no payments attempt id")
	Eq(t, pay, "next action", pay.J.Get("next_action.type").Str(), "redirect")
	at := e.Attempt(t, e.Owner, aid)
	Eq(t, at, "attempt purpose", at.J.Get("purpose").Str(), "advance_fee")
	Eq(t, at, "attempt amount == the advance (never the client's)", at.J.Get("amount.minor").Int(), a.fee)
	Eq(t, at, "attempt order", at.J.Get("ref_id").Str(), a.orderID)
	Eq(t, at, "attempt provider", at.J.Get("provider").Str(), provider)
	sim := SimToken(t, pay, pay.J.Get("next_action.url").Str())
	sp := e.SimPage(t, sim)
	Eq(t, sp, "TEST page provider", sp.J.Get("provider").Str(), provider)
	Eq(t, sp, "TEST page amount", sp.J.Get("amount.minor").Int(), a.fee)
	if outcome == "" {
		return aid, pay
	}
	return aid, e.SimComplete(t, sim, outcome)
}

// followReturn follows the payer's browser from the provider's return URL through Owletly's redirects (payments'
// return page → shield's advance return) and returns the first location outside owletly-core (the checkout app page).
func (e *Env) followReturn(t *testing.T, u string) string {
	t.Helper()
	for i := 0; i < 5 && strings.HasPrefix(u, e.Cfg.BaseURL); i++ {
		r := e.Public.Do(t, http.MethodGet, u, nil, Header("Accept", "text/html"))
		Check(t, r, r.Status >= 300 && r.Status < 400, "return step %d: want a redirect", i)
		u = r.Header.Get("Location")
	}
	return u
}

func (e *Env) waitAdvancePaid(t *testing.T, a advanceCase) {
	t.Helper()
	e.Eventually(t, "the advance to be paid", func() (*Res, bool) {
		r := e.Public.Get(t, "/public/v1/shield/advance/"+a.payToken)
		return r, r.J.Get("status").Str() == "paid"
	})
}

// verifyAdvanceBookedOnce: books holds the advance exactly once — one inbound payment, posted from payments'
// capture of the attempt (posting key attempt:<id>:captured:advance), Dr the provider's wallet / Cr customer
// advances — and nothing from shield's own advance event.
func (e *Env) verifyAdvanceBookedOnce(t *testing.T, a advanceCase, attemptID, method, walletCode string) {
	t.Helper()
	key := "attempt:" + attemptID + ":captured:advance"
	r := e.Eventually(t, "books to post the advance "+key, func() (*Res, bool) {
		r := e.BooksPayments(t, e.Owner, a.orderID)
		_, ok := r.J.Get("data").Find(func(x J) bool { return x.Get("source_ref").Str() == key && x.Get("state").Str() == "posted" })
		return r, ok
	})
	var inbound []string
	var cap J
	for _, x := range r.J.Get("data").Arr() {
		if x.Get("direction").Str() != "inbound" || x.Get("method").Str() == "cod_courier" {
			continue
		}
		inbound = append(inbound, fmt.Sprintf("%s/%s/%s", x.Get("source_module").Str(), x.Get("source_ref").Str(), x.Get("method").Str()))
		if x.Get("source_ref").Str() == key {
			cap = x
		}
	}
	Eq(t, r, "advance payments in books (exactly once)", strings.Join(inbound, ","), "payments/"+key+"/"+method)
	Eq(t, r, "advance amount in books", cap.Get("amount_minor").Int(), a.fee)
	ent := e.Owner.Get(t, "/v1/books/entries/"+cap.Get("entry_id").Str()).Expect(t, 200)
	byCode := map[string]int64{}
	for _, l := range ent.J.Get("lines").Arr() {
		byCode[l.Get("account_code").Str()] += l.Get("debit_minor").Int() - l.Get("credit_minor").Int()
	}
	Eq(t, ent, "advance entry: Dr the "+method+" merchant wallet ("+walletCode+")", byCode[walletCode], a.fee)
	Eq(t, ent, "advance entry: Cr customer advances (2310)", -byCode["2310"], a.fee)
}

// latestAdvance is the order's current advance attempt in shield's order view (advance_payments, highest attempt).
func latestAdvance(view J) J {
	var out J
	for _, a := range view.Get("advance_payments").Arr() {
		if !out.Exists() || a.Get("attempt").Int() > out.Get("attempt").Int() {
			out = a
		}
	}
	return out
}
