package e2e

import (
	"strings"
	"testing"
)

// TestNagadCheckoutPrepayment (founders' decision 2026-12-02: Bangladesh offers BOTH bKash and Nagad by default): the
// demo (BD) workspace's providers list both wallets enabled and ready (simulator mode); the checkout page offers
// both next to cash on delivery; a shopper pays the order by Nagad on Nagad's TEST page (Nagad captures on its own
// page; Owletly verifies by a pull) → the draft order is confirmed and paid → books posts the capture once on the Nagad
// merchant wallet (1151) against customer advances. Nagad has no refund API: refunds are manual (refund_mode).
// The advance page with Nagad is TestAdvanceFeeThroughPayments/nagad_paid; paying a Owletly invoice by Nagad and the
// revenue under Nagad · patiHash are TestTaxAndRevenue; an Australian workspace sees neither wallet
// (TestTaxAndRevenue/au_workspace_gst_only, TestPaymentsInternational).
func TestNagadCheckoutPrepayment(t *testing.T) {
	e := E2E(t)
	provs, pr := e.Providers(t, e.Owner)
	for _, name := range []string{"bkash", "nagad"} {
		p := provs[name]
		Check(t, pr, p.Get("available").Bool() && p.Get("enabled").Bool() && p.Get("ready").Bool(), "%s is not available, enabled and ready for a BD workspace: %s", name, p)
	}
	Check(t, pr, provs["bkash"].Get("default").Bool(), "bKash stays the default Bangladeshi provider")
	Eq(t, pr, "Nagad refunds are made in its merchant panel", provs["nagad"].Get("refund_mode").Str(), "manual")

	p := e.NewProduct(t, ProductSpec{Label: "Shalwar", ListPrice: 135000, Cost: 50000, Qty: 5})
	token := e.StaffLink(t, []Line{{p.ID, 1}}, "")
	page := e.Public.Get(t, "/public/v1/checkout/links/"+token).Expect(t, 200)
	var methods []string
	for _, o := range page.J.Get("payment.options").Arr() {
		methods = append(methods, o.Get("method").Str())
	}
	Check(t, page, strings.Contains(strings.Join(methods, ","), "online:bkash") && strings.Contains(strings.Join(methods, ","), "online:nagad"),
		"the BD checkout page should offer bKash and Nagad: %v", methods)
	ng, _ := page.J.Get("payment.options").Find(func(o J) bool { return o.Get("method").Str() == "online:nagad" })
	Eq(t, page, "Nagad option kind", ng.Get("kind").Str(), "online")
	Eq(t, page, "Nagad option mode", ng.Get("mode").Str(), "simulator")
	Eq(t, page, "cash on delivery stays the default", page.J.Get("payment.default").Str(), "cod")

	sub := e.OnlineSubmit(t, token, SubmitBody(NewCustomer("Nagad "+strings.ToUpper(e.RunID), 3), []Line{{p.ID, 1}}, "online:nagad", ""))
	total := sub.J.Get("totals.total_minor").Int()
	o := e.OrderByNumber(t, sub.J.Get("order_number").Str())
	oid := o.J.Get("id").Str()
	Eq(t, o, "order payment provider", o.J.Get("payment_provider").Str(), "nagad")
	atts := e.OrderAttempts(t, e.Owner, oid)
	Check(t, o, len(atts) == 1, "want one payment attempt, got %d", len(atts))
	aid := atts[0].Get("id").Str()
	ar := e.Attempt(t, e.Owner, aid)
	Eq(t, ar, "attempt provider", ar.J.Get("provider").Str(), "nagad")
	Eq(t, ar, "attempt purpose", ar.J.Get("purpose").Str(), "order_prepayment")
	Eq(t, ar, "attempt amount == order total", ar.J.Get("amount.minor").Int(), total)

	sim := SimToken(t, sub, sub.J.Get("next_action.payment_url").Str())
	sp := e.SimPage(t, sim)
	Eq(t, sp, "TEST page provider", sp.J.Get("provider").Str(), "nagad")
	Eq(t, sp, "TEST page amount", sp.J.Get("amount.minor").Int(), total)
	e.SimComplete(t, sim, "approve")
	ar = e.WaitAttempt(t, e.Owner, aid, "captured")
	Eq(t, ar, "captured amount", ar.J.Get("amount_captured.minor").Int(), total)
	o = e.WaitOrderStatus(t, oid, "ready_for_dispatch", "dispatched")
	Eq(t, o, "order paid by Nagad", o.J.Get("paid_minor").Int(), total)
	e.WaitOnlineState(t, sub.J.Get("public_status_token").Str(), "paid")

	key := "attempt:" + aid + ":captured"
	bp := e.Eventually(t, "books to record the Nagad capture", func() (*Res, bool) {
		r := e.BooksPayments(t, e.Owner, oid)
		_, ok := r.J.Get("data").Find(func(x J) bool { return x.Get("source_ref").Str() == key && x.Get("state").Str() == "posted" })
		return r, ok
	})
	var inbound []J
	for _, x := range bp.J.Get("data").Arr() {
		if x.Get("direction").Str() == "inbound" {
			inbound = append(inbound, x)
		}
	}
	Eq(t, bp, "inbound books payments of the prepaid order (exactly once)", len(inbound), 1)
	Eq(t, bp, "books payment method", inbound[0].Get("method").Str(), "nagad")
	Eq(t, bp, "books payment amount", inbound[0].Get("amount_minor").Int(), total)
	ent := e.Owner.Get(t, "/v1/books/entries/"+inbound[0].Get("entry_id").Str()).Expect(t, 200)
	byCode := map[string]int64{}
	for _, l := range ent.J.Get("lines").Arr() {
		byCode[l.Get("account_code").Str()] += l.Get("debit_minor").Int() - l.Get("credit_minor").Int()
	}
	Eq(t, ent, "capture entry: Dr Nagad merchant wallet (1151)", byCode["1151"], total)
	Eq(t, ent, "capture entry: Cr customer advances (2310)", -byCode["2310"], total)
	e.LedgerBalanced(t)
}
