package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Scenario 1 — conversational quote-to-cash.
//
// A customer chats with the closer agent in Banglish (sandbox = the real agent turn on a simulator channel),
// the agent finds the product by code and quotes the price stock's seasonal rules give TODAY, collects the
// details and sends a checkout link; the customer opens and submits the public checkout page (with an
// Idempotency-Key, replayed), sales creates the order in pending_verification, shield assesses it. Each of
// shield's three decision paths is forced through shield's own levers — the what-if simulator predicts the
// decision first and the real assessment must agree:
//
//	auto_approve  — default policy, new customer (no courier history: phone ends in 1)
//	voice_confirm — tenant new_customer_policy=voice; the gateway reports the call confirmed (signed webhook)
//	advance_fee   — tenant new_customer_policy=advance; the customer pays the advance on the public page
//	                through the bKash simulator (payer phone ends in 1 → completed)
//
// Then the parcel is booked, the courier reports delivery (signed webhook) and the order is delivered; books
// shows the paid invoice, balanced entries and the courier COD receivable; crm's contact statistics and pulse's
// order economics follow.
func TestQuoteToCash(t *testing.T) {
	e := E2E(t)
	// A seasonal product out of season (off-season price) with a product flash sale on top: the price the
	// customer must be quoted is neither the list price nor the off-season price but stock's quote for today.
	p := e.NewProduct(t, ProductSpec{Label: "Kurti", ListPrice: 180000, Cost: 70000, Qty: 40, OffSeason: true, OffPrice: 150000})
	e.NewPriceEvent(t, p.ID, 1000)
	price, rule, qr := e.Quote(t, p.ID)
	Check(t, qr, strings.HasPrefix(rule, "event:") && price != p.ListPrice && price > 0,
		"stock quote should apply the price event over the off-season price (rule=%s price=%d)", rule, price)

	paths := []struct {
		name     string
		decision string
		policy   string // shield new_customer_policy for the order ("" = tenant default)
		digit    int
		status   string // order status after the assessment
	}{
		{"auto_approve", "auto_approve", "", 1, ""},
		{"voice_confirm", "voice_confirm", "voice", 0, "voice_confirming"},
		{"advance_fee", "advance_fee", "advance", 1, "advance_required"},
	}
	for _, path := range paths {
		t.Run(path.name, func(t *testing.T) {
			cust := NewCustomer("Rahim "+strings.ToUpper(e.RunID), path.digit)
			conv := e.chatToCheckout(t, p, price, cust, 2)

			// --- public checkout page -------------------------------------------------------------------
			page := e.Public.Get(t, "/public/v1/checkout/links/"+conv.token).Expect(t, 200)
			Eq(t, page, "link purpose", page.J.Get("link.purpose").Str(), "checkout")
			Eq(t, page, "link state", page.J.Get("link.state").Str(), "open")
			Check(t, page, page.Header.Get("Cache-Control") == "no-store", "public checkout page is cacheable")
			line := page.J.Get("lines.0")
			Eq(t, page, "page line product", line.Get("product_id").Str(), p.ID)
			Eq(t, page, "page line qty (from the chat)", line.Get("qty").Int(), 2)
			Eq(t, page, "page unit price == stock quote", line.Get("unit_price_minor").Int(), price)
			Eq(t, page, "page price rule == stock rule", line.Get("price_rule").Str(), rule)
			Eq(t, page, "prefilled name from the chat", page.J.Get("prefill.name").Str(), cust.Name)
			inside := page.J.Get("delivery.inside_dhaka_minor").Int()

			body := SubmitBody(cust, []Line{{p.ID, 2}}, "cod", "")
			q := e.Public.Post(t, "/public/v1/checkout/links/"+conv.token+"/quote", body).Expect(t, 200)
			total := 2*price + inside
			Eq(t, q, "checkout quote total (items + inside-Dhaka delivery)", q.J.Get("totals.total_minor").Int(), total)

			if path.policy != "" {
				restore := e.ShieldSettings(t, map[string]any{"new_customer_policy": path.policy,
					"voice_quiet_hours": map[string]any{"start": "00:00", "end": "00:00"}}) // start == end: no quiet hours
				defer restore()
			}
			// shield's what-if must predict the decision the real assessment takes.
			sim := e.Owner.Post(t, "/v1/shield/simulate", map[string]any{"phone": cust.Phone, "amount_minor": total,
				"delivery_charge_minor": inside, "district": cust.District, "channel": "messenger",
				"address": map[string]any{"line1": cust.Line1, "area": cust.Area, "district": cust.District}}).Expect(t, 200)
			Eq(t, sim, "shield what-if decision", sim.J.Get("assessment.decision").Str(), path.decision)

			// --- submit (idempotent) ----------------------------------------------------------------------
			key := e.Uniq("submit")
			sub := e.Submit(t, conv.token, body, Idem(key))
			number := sub.J.Get("order_number").Str()
			Eq(t, sub, "submit status", sub.J.Get("status").Str(), "pending_verification")
			Eq(t, sub, "submit total", sub.J.Get("totals.total_minor").Int(), total)
			Check(t, sub, MentionsAmount(conv.linkReply, total), "the agent's link message should state the order total %s: %q", Taka(total), conv.linkReply)
			rep := e.Public.Post(t, "/public/v1/checkout/links/"+conv.token+"/submit", body, Idem(key)).Expect(t, 201)
			Eq(t, rep, "replay (same Idempotency-Key) returns the same order", rep.J.Get("order_number").Str(), number)
			SoftEq(t, rep, "Idempotent-Replayed header", rep.Header.Get("Idempotent-Replayed"), "true")
			SoftEq(t, rep, "replayed public response keeps Cache-Control", rep.Header.Get("Cache-Control"), "no-store")
			SoftEq(t, rep, "replayed public response keeps Referrer-Policy", rep.Header.Get("Referrer-Policy"), "no-referrer")
			again := e.Public.Post(t, "/public/v1/checkout/links/"+conv.token+"/submit", body).Expect(t, 200)
			Eq(t, again, "same customer resubmitting (no key) gets the same order", again.J.Get("order_number").Str(), number)
			Check(t, again, again.J.Get("replayed").Bool(), "a resubmission should answer replayed=true")

			o := e.OrderByNumber(t, number)
			oid := o.J.Get("id").Str()
			Eq(t, o, "order channel", o.J.Get("channel").Str(), "messenger")
			Eq(t, o, "order contact == conversation contact", o.J.Get("contact_id").Str(), conv.contactID)
			Eq(t, o, "order source conversation", o.J.Get("source.conversation_id").Str(), conv.id)
			Eq(t, o, "order customer phone", o.J.Get("customer.phone").Str(), E164(cust.Phone))
			Eq(t, o, "order line unit price == stock quote", o.J.Get("lines.0.unit_price_minor").Int(), price)
			Eq(t, o, "order total", o.J.Get("total_minor").Int(), total)
			Eq(t, o, "order delivery zone", o.J.Get("delivery_zone").Str(), "inside_dhaka")

			// --- shield assessment --------------------------------------------------------------------------
			sv := e.Eventually(t, "shield assessment of "+number, func() (*Res, bool) {
				r := e.Owner.Get(t, "/v1/shield/orders/"+oid)
				return r, r.Status == 200 && r.J.Get("assessment.id").Exists()
			})
			a := sv.J.Get("assessment")
			Eq(t, sv, "assessment decision", a.Get("decision").Str(), path.decision)
			Check(t, sv, len(a.Get("reasons").Arr()) > 0, "assessment has no reason codes")
			Check(t, sv, a.Get("reasons").Arr()[0].Get("code").Str() != "", "assessment reason without a code")
			Eq(t, sv, "assessed amount == order total", a.Get("amount_minor").Int(), total)
			Eq(t, sv, "assessment score == what-if score", a.Get("score").Int(), sim.J.Get("assessment.score").Int())

			var advance int64
			switch path.decision {
			case "auto_approve":
				e.WaitOrderStatus(t, oid, "ready_for_dispatch", "dispatched")
			case "voice_confirm":
				e.WaitOrderStatus(t, oid, path.status)
				e.confirmByVoice(t, oid, cust)
			case "advance_fee":
				e.WaitOrderStatus(t, oid, path.status)
				advance = e.payAdvance(t, sub.J.Get("public_status_token").Str(), a.Get("advance_fee_minor").Int())
			}
			e.WaitDispatched(t, oid)
			o = e.WaitRisk(t, oid, path.decision)
			Eq(t, o, "risk assessment on the order", o.J.Get("risk_assessment_id").Str(), a.Get("id").Str())
			Eq(t, o, "advance paid on the order", o.J.Get("advance_paid_minor").Int(), advance)
			Eq(t, o, "due on delivery", o.J.Get("due_minor").Int(), total-advance)
			sh := e.Owner.Get(t, "/v1/shield/shipments?order_id="+oid).Expect(t, 200)
			parcel, ok := sh.J.Get("data").Find(func(x J) bool { return x.Get("status").Str() != "cancelled" })
			Check(t, sh, ok, "no active parcel for the dispatched order")
			Eq(t, sh, "parcel tracking == order tracking", parcel.Get("tracking_code").Str(), o.J.Get("tracking_id").Str())
			Eq(t, sh, "parcel COD amount == due", parcel.Get("cod_amount_minor").Int(), total-advance)

			// --- delivery ---------------------------------------------------------------------------------
			e.CourierHook(t, o.J.Get("courier").Str(), o.J.Get("tracking_id").Str(), "delivered", "", total-advance)
			o = e.WaitOrderStatus(t, oid, "delivered")
			Eq(t, o, "COD collected", o.J.Get("cod_collected_minor").Int(), total-advance)
			// paid/due follow books' payment allocation (books.payment.* → sales), asynchronously.
			o = e.Eventually(t, "the order to show the COD collection as paid", func() (*Res, bool) {
				r := e.Order(t, oid)
				return r, r.J.Get("paid_minor").Int() == total && r.J.Get("due_minor").Int() == 0
			})

			ps := e.Public.Get(t, "/public/v1/checkout/orders/"+sub.J.Get("public_status_token").Str()+"/status").Expect(t, 200)
			SoftEq(t, ps, "customer's order page status", ps.J.Get("status").Str(), "delivered")
			SoftEq(t, ps, "customer's order page: nothing due", ps.J.Get("totals.due_minor").Int(), 0)

			// --- derived state in other modules -------------------------------------------------------------
			e.VerifyBooksDelivered(t, o.J, advance)
			e.WaitContactStats(t, conv.contactID, "one delivered order with its value", func(s J) bool {
				return s.Get("orders_count").Int() == 1 && s.Get("delivered_count").Int() == 1 &&
					s.Get("ltv_minor").Int() == total && s.Get("delivery_rate_bp").Int() == 10000
			})
			e.VerifyPulse(t, o.J, "delivered", 2*p.Cost)
			cv := e.Owner.Get(t, "/v1/closer/conversations/"+conv.id).Expect(t, 200)
			Eq(t, cv, "conversation stage after the order", cv.J.Get("stage").Str(), "ordered")
			Eq(t, cv, "conversation order", cv.J.Get("order_id").Str(), oid)
		})
	}
}

// conversation is the outcome of a sandbox chat that ended with a checkout link.
type conversation struct {
	id, contactID, token, linkReply string
}

// Chat sends one customer message to the closer agent's sandbox and returns the synchronous turn.
func (e *Env) Chat(t *testing.T, user, name, text string) *Res {
	t.Helper()
	return e.Owner.Post(t, "/v1/closer/sandbox/messages", map[string]any{"channel": "messenger", "external_user_id": user,
		"name": name, "text": text}).Expect(t, 200)
}

func replyText(r *Res) string {
	var b []string
	for _, m := range r.J.Get("replies").Arr() {
		b = append(b, m.Get("body").Str())
	}
	return strings.Join(b, "\n")
}

// chatToCheckout runs a Banglish conversation: price question by code → "2ta nibo" → phone → address → link.
func (e *Env) chatToCheckout(t *testing.T, p Product, price int64, c Customer, qty int) conversation {
	t.Helper()
	user := e.Uniq("psid")
	r := e.Chat(t, user, c.Name, fmt.Sprintf("assalamu alaikum vai, %s er dam koto?", p.Code))
	Eq(t, r, "intent of a Banglish price question", r.J.Get("inbound.intent").Str(), "price_inquiry")
	lang := r.J.Get("understanding.language").Str()
	Check(t, r, lang == "banglish" || lang == "mixed", "Banglish message understood as %q", lang)
	ctx := r.J.Get("conversation.context")
	cand, ok := ctx.Get("candidates").Find(func(x J) bool { return x.Get("product_id").Str() == p.ID })
	Check(t, r, ok, "the agent did not find product %s by its code", p.Code)
	Eq(t, r, "price the agent offers == stock quote for today", cand.Get("price_minor").Int(), price)
	Check(t, r, MentionsAmount(replyText(r), price), "the agent's reply should quote %s: %q", Taka(price), replyText(r))
	Check(t, r, !MentionsAmount(replyText(r), p.ListPrice), "the agent quoted the list price instead of today's price: %q", replyText(r))
	conv := conversation{id: r.J.Get("conversation.id").Str(), contactID: r.J.Get("conversation.contact_id").Str()}
	Check(t, r, conv.id != "" && conv.contactID != "", "conversation/contact ids missing")

	r = e.Chat(t, user, c.Name, fmt.Sprintf("%dta nibo", qty))
	cart := r.J.Get("conversation.context.cart.0")
	Eq(t, r, "cart product", cart.Get("product_id").Str(), p.ID)
	Eq(t, r, "cart qty from \"Nta nibo\"", cart.Get("qty").Int(), int64(qty))
	Eq(t, r, "cart unit price == stock quote", cart.Get("unit_price_minor").Int(), price)

	// A number that is no BD mobile (10 digits) must not be "noted": the agent asks for it again.
	r = e.Chat(t, user, c.Name, "amar number "+c.Phone[:10])
	Eq(t, r, "an invalid phone is not captured", r.J.Get("conversation.context.phone").Str(), "")
	Eq(t, r, "still waiting for the phone", r.J.Get("conversation.context.awaiting").Str(), "phone")
	Soft(t, r, !strings.Contains(replyText(r), "নম্বর নোট") && !strings.Contains(replyText(r), "নোট করে নিয়েছি") &&
		!strings.Contains(strings.ToLower(replyText(r)), "noted your number"), "the agent claims it noted an invalid number: %q", replyText(r))

	r = e.Chat(t, user, c.Name, "amar number "+c.Phone)
	Eq(t, r, "phone captured (E.164)", r.J.Get("conversation.context.phone").Str(), E164(c.Phone))
	for _, m := range r.J.Get("replies").Arr() {
		SoftEq(t, r, "agent reply updated_at is set", strings.HasPrefix(m.Get("updated_at").Str(), "0001-"), false)
	}

	r = e.Chat(t, user, c.Name, fmt.Sprintf("%s, %s, %s", c.Line1, c.Area, c.District))
	u := r.J.Get("checkout_url").Str()
	if u == "" {
		u = r.J.Get("conversation.context.checkout_url").Str()
	}
	Check(t, r, u != "", "no checkout link after the customer gave product, quantity, phone and address")
	Eq(t, r, "conversation stage", r.J.Get("conversation.stage").Str(), "checkout_sent")
	conv.linkReply = replyText(r)
	Check(t, r, strings.Contains(conv.linkReply, u), "the link message does not contain the checkout url")
	conv.token = LinkToken(u)
	return conv
}

// confirmByVoice waits for shield's confirmation call and reports it answered + confirmed (DTMF 1) through
// the signed telephony result webhook, as the gateway would.
func (e *Env) confirmByVoice(t *testing.T, orderID string, c Customer) {
	t.Helper()
	r := e.Eventually(t, "shield to place the confirmation call", func() (*Res, bool) {
		r := e.Owner.Get(t, "/v1/shield/orders/"+orderID)
		return r, r.J.Get("voice_calls.0.provider_call_id").Str() != ""
	})
	call := r.J.Get("voice_calls.0")
	Eq(t, r, "verification state while calling", r.J.Get("verification.state").Str(), "calling")
	Check(t, r, call.Get("script.ssml").Str() != "", "the call has no voice script")
	now := time.Now().UTC().Format(time.RFC3339)
	hook := e.SignedHook(t, "/hooks/shield/telephony", map[string]any{"provider": call.Get("provider").Str(),
		"id": call.Get("provider_call_id").Str(), "to": E164(c.Phone), "status": "completed", "outcome": "confirmed",
		"dtmf": "1", "duration_sec": 38, "queued_at": now, "ended_at": now}).Expect(t, 200)
	Eq(t, hook, "telephony webhook ack", hook.J.Get("status").Str(), "ok")
	e.Eventually(t, "the confirmed call to approve the verification", func() (*Res, bool) {
		r := e.Owner.Get(t, "/v1/shield/orders/"+orderID)
		return r, r.J.Get("verification.state").Str() == "approved" && r.J.Get("voice_calls.0.outcome").Str() == "confirmed"
	})
}

// payAdvance pays the advance fee from the public order-status page through the wallet simulator and returns
// the amount paid.
func (e *Env) payAdvance(t *testing.T, statusToken string, assessedFee int64) int64 {
	t.Helper()
	st := e.Eventually(t, "the order status page to ask for the advance", func() (*Res, bool) {
		r := e.Public.Get(t, "/public/v1/checkout/orders/"+statusToken+"/status")
		return r, r.J.Get("next_action.type").Str() == "pay_advance"
	})
	amount := st.J.Get("next_action.amount_minor").Int()
	Check(t, st, amount > 0, "advance amount missing")
	if assessedFee > 0 {
		Eq(t, st, "advance asked == assessment's advance fee", amount, assessedFee)
	}
	payTok := LinkToken(st.J.Get("next_action.payment_url").Str())
	pg := e.Public.Get(t, "/public/v1/shield/advance/"+payTok).Expect(t, 200)
	Eq(t, pg, "advance page amount", pg.J.Get("amount_minor").Int(), amount)
	Eq(t, pg, "advance page status", pg.J.Get("status").Str(), "awaiting_payment")
	pay := e.Public.Post(t, "/public/v1/shield/advance/"+payTok+"/pay", map[string]any{"provider": "bkash"}).Expect(t, 200)
	redirect := pay.J.Get("redirect_url").Str()
	Check(t, pay, redirect != "", "no wallet redirect url")
	// The customer's browser follows the wallet's redirect back to Sola (an HTML navigation, not an API call).
	cb := e.Public.Do(t, http.MethodGet, redirect, nil, Header("Accept", "text/html")).Expect(t, http.StatusFound, http.StatusSeeOther)
	Check(t, cb, strings.Contains(cb.Header.Get("Location"), "payment=paid"), "wallet callback did not report the payment paid")
	pg = e.Eventually(t, "advance to be paid", func() (*Res, bool) {
		r := e.Public.Get(t, "/public/v1/shield/advance/"+payTok)
		return r, r.J.Get("status").Str() == "paid"
	})
	return amount
}
