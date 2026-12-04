package e2e

import (
	"testing"
)

// Scenario 2 — refusal at the door.
//
// An approved COD order is dispatched, the courier reports it returned because the customer refused it
// (signed webhook). Sales moves the order to refused; books issues the credit note for the whole invoice,
// reverses the cost of goods (the goods come back) and books the courier's return charge as an RTO loss;
// stock takes the unit back; shield records the outcome in the merchant-local history and — pseudonymously —
// in the Owletly network (visible to ANOTHER merchant only as a k-suppressed signal); crm counts the refusal.
func TestRefusal(t *testing.T) {
	e := E2E(t)
	observer := e.TenantB(t) // a second merchant: what the shared network shows it about this phone
	p := e.NewProduct(t, ProductSpec{Label: "Panjabi", ListPrice: 220000, Cost: 90000, Qty: 5})
	cust := NewCustomer("Refuser "+e.RunID, 3) // good courier history → auto-approved
	simReq := map[string]any{"phone": cust.Phone, "amount_minor": 227000, "district": "Dhaka"}

	before := observer.Owner.Post(t, "/v1/shield/simulate", simReq).Expect(t, 200)
	Eq(t, before, "network signal for a fresh phone (other merchant)", before.J.Get("assessment.inputs.network.suppressed").Bool(), false)

	sub := e.Submit(t, e.StaffLink(t, []Line{{p.ID, 1}}, ""), SubmitBody(cust, []Line{{p.ID, 1}}, "cod", ""))
	o := e.OrderByNumber(t, sub.J.Get("order_number").Str())
	oid, total := o.J.Get("id").Str(), o.J.Get("total_minor").Int()
	e.WaitDispatched(t, oid)
	o = e.WaitRisk(t, oid, "auto_approve")
	e.WaitStock(t, p.ID, "the dispatched unit to leave stock", func(s StockLevel) bool { return s.OnHand == 4 && s.Reserved == 0 })
	inv := e.OrderInvoice(t, oid, func(j J) bool { return j.Get("state").Str() == "posted" }, "the invoice issued at dispatch")
	Eq(t, inv, "invoice total", inv.J.Get("total_minor").Int(), total)
	contactID := o.J.Get("contact_id").Str()
	Check(t, o, contactID != "", "order has no crm contact")

	// --- the customer refuses the parcel ---------------------------------------------------------------
	e.CourierHook(t, o.J.Get("courier").Str(), o.J.Get("tracking_id").Str(), "returned", "refused", 0)
	o = e.WaitOrderStatus(t, oid, "refused")
	Check(t, o, o.J.Get("refused_at").Exists(), "refused order without refused_at")
	sv := e.Owner.Get(t, "/v1/shield/orders/"+oid).Expect(t, 200)
	parcel, ok := sv.J.Get("shipments").Find(func(x J) bool { return x.Get("tracking_code").Str() == o.J.Get("tracking_id").Str() })
	Check(t, sv, ok, "shield lost the parcel")
	Eq(t, sv, "parcel status", parcel.Get("status").Str(), "returned")

	// books: credit note for the whole invoice
	cn := e.Eventually(t, "a credit note for the refused order", func() (*Res, bool) {
		r := e.Owner.Get(t, "/v1/books/invoices?order_id="+oid)
		x, ok := r.J.Get("data").Find(func(x J) bool { return x.Get("kind").Str() == "out_refund" })
		return r, ok && x.Get("total_minor").Int() == total
	})
	note, _ := cn.J.Get("data").Find(func(x J) bool { return x.Get("kind").Str() == "out_refund" })
	orig, _ := cn.J.Get("data").Find(func(x J) bool { return x.Get("kind").Str() == "out_invoice" })
	Eq(t, cn, "original invoice state after the credit note", orig.Get("state").Str(), "credited")
	Eq(t, cn, "original invoice amount due", orig.Get("amount_due_minor").Int(), 0)
	cnr := e.Owner.Get(t, "/v1/books/invoices/"+note.Get("id").Str()).Expect(t, 200)
	Eq(t, cnr, "credit note points at the invoice", cnr.J.Get("origin_invoice_id").Str(), orig.Get("id").Str())
	// the credit note reverses the invoice line for line: net and the output VAT of the VAT-registered demo company
	// (BUG-0636)
	Eq(t, cnr, "credit note tax == the invoice's tax", cnr.J.Get("tax_minor").Int(), inv.J.Get("tax_minor").Int())
	er, bySub := e.Entry(t, cnr.J.Get("entry_id").Str())
	Eq(t, er, "credit note entry: Cr accounts receivable", -bySub["receivable"], total)
	Eq(t, er, "credit note entry: Dr output VAT", bySub["tax_output"], cnr.J.Get("tax_minor").Int())
	Eq(t, er, "credit note entry: Dr revenue + delivery income + output VAT", bySub["revenue"]+bySub["delivery_income"]+bySub["tax_output"], total)

	// books: RTO loss, and the cost of goods taken back (either the COGS entry is reversed by books' refusal
	// handler or stock's return move books the goods back — whichever event arrives first; net COGS is zero).
	rto := e.Eventually(t, "the RTO loss (courier return charge) and the COGS taken back", func() (*Res, bool) {
		r := e.Owner.Get(t, "/v1/books/entries?source_id="+oid)
		_, fee := r.J.Get("data").Find(func(x J) bool { return x.Get("source_type").Str() == "return_fee" })
		var cogs, reversed, posted int
		for _, x := range r.J.Get("data").Arr() {
			if x.Get("source_type").Str() == "cogs" {
				cogs++
				switch x.Get("state").Str() {
				case "reversed":
					reversed++
				case "posted":
					posted++
				}
			}
		}
		return r, fee && cogs > 0 && (reversed == 1 || posted == 2)
	})
	var netCOGS int64
	for _, x := range rto.J.Get("data").Arr() {
		if x.Get("source_type").Str() == "cogs" && x.Get("state").Str() == "posted" {
			_, sub := e.Entry(t, x.Get("id").Str())
			netCOGS += sub["cogs"]
		}
	}
	Eq(t, rto, "net cost of goods of a refused order", netCOGS, 0)
	fee, _ := rto.J.Get("data").Find(func(x J) bool { return x.Get("source_type").Str() == "return_fee" })
	fr, feeSub := e.Entry(t, fee.Get("id").Str())
	SoftEq(t, fr, "the RTO entry is labelled with the order number", fr.J.Get("ref").Str(), o.J.Get("number").Str())
	Check(t, fr, feeSub["rto_loss"] > 0, "the return charge is not booked as an RTO loss")
	sv = e.Owner.Get(t, "/v1/shield/orders/"+oid).Expect(t, 200)
	parcel, _ = sv.J.Get("shipments").Find(func(x J) bool { return x.Get("tracking_code").Str() == o.J.Get("tracking_id").Str() })
	Eq(t, fr, "RTO loss == the parcel's return fee in shield", feeSub["rto_loss"], parcel.Get("return_fee_minor").Int())
	Eq(t, fr, "return charge reduces the courier COD receivable", -feeSub["courier_receivable"], feeSub["rto_loss"])
	e.LedgerBalanced(t)

	// stock: the refused unit is back on the shelf
	e.WaitStock(t, p.ID, "the refused unit to be restocked", func(s StockLevel) bool { return s.OnHand == 5 && s.Available == 5 })

	// shield: merchant-local history now holds the refusal …
	own := e.Eventually(t, "shield's local history to record the refusal", func() (*Res, bool) {
		r := e.Owner.Post(t, "/v1/shield/simulate", simReq)
		return r, r.J.Get("assessment.inputs.local.rl").Int() == 1
	})
	Eq(t, own, "local deliveries", own.J.Get("assessment.inputs.local.dl").Int(), 0)
	// … and the network outcome exists for other merchants, below the k-threshold (pseudonymous, suppressed).
	after := e.Eventually(t, "the network outcome to reach the shared ledger", func() (*Res, bool) {
		r := observer.Owner.Post(t, "/v1/shield/simulate", simReq)
		return r, r.J.Get("assessment.inputs.network.suppressed").Bool()
	})
	Eq(t, after, "k-threshold keeps a single merchant's refusal out of the score (rnet_w)", after.J.Get("assessment.inputs.network.rnet_w").Float(), 0)

	// crm: the refusal is counted
	e.WaitContactStats(t, contactID, "one refused order", func(s J) bool {
		return s.Get("orders_count").Int() == 1 && s.Get("refused_count").Int() == 1 && s.Get("delivered_count").Int() == 0 &&
			s.Get("ltv_minor").Int() == 0 && s.Get("delivery_rate_bp").Int() == 0
	})

	// pulse: the refused order costs money
	pr := e.VerifyPulse(t, o.J, "refused", -1)
	Check(t, pr, pr.J.Get("net_profit_minor").Int() < 0, "a refused COD order should show a loss in pulse")
	Check(t, pr, pr.J.Get("return_shipping_minor").Int() > 0, "pulse does not charge the return shipping of a refused order")
}
