package e2e

import (
	"fmt"
	"testing"
)

// Derived-state checks shared by the scenarios: what books, crm, pulse and shield must show after an order
// moved, read through each module's own API.

var accountsCache = map[string]J{}

// Account returns a books account of the demo tenant by code (cached per run).
func (e *Env) Account(t *testing.T, code string) J {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(accountsCache) == 0 {
		r := e.Owner.Get(t, "/v1/books/accounts?limit=200").Expect(t, 200)
		for _, a := range r.J.Get("data").Arr() {
			accountsCache[a.Get("code").Str()] = a
		}
	}
	return accountsCache[code]
}

// Entry reads a journal entry and checks it balances; it returns the entry and Σ debit by account subtype.
func (e *Env) Entry(t *testing.T, id string) (*Res, map[string]int64) {
	t.Helper()
	r := e.Owner.Get(t, "/v1/books/entries/"+id).Expect(t, 200)
	var dr, cr int64
	bySubtype := map[string]int64{}
	lines := r.J.Get("lines").Arr()
	Check(t, r, len(lines) >= 2, "journal entry %s has fewer than two lines", id)
	for _, l := range lines {
		d, c := l.Get("debit_minor").Int(), l.Get("credit_minor").Int()
		Check(t, r, d >= 0 && c >= 0 && (d == 0 || c == 0), "entry line with negative or two-sided amounts: %s", l)
		dr, cr = dr+d, cr+c
		st := e.Account(t, l.Get("account_code").Str()).Get("subtype").Str()
		bySubtype[st] += d - c
	}
	Check(t, r, dr == cr, "journal entry %s does not balance: debits %d != credits %d", id, dr, cr)
	Eq(t, r, "entry total", r.J.Get("total_minor").Int(), dr)
	Eq(t, r, "entry state", r.J.Get("state").Str(), "posted")
	return r, bySubtype
}

// LedgerBalanced checks the demo tenant's trial balance (Σ debit == Σ credit) and books' integrity report.
func (e *Env) LedgerBalanced(t *testing.T) {
	t.Helper()
	e.LedgerBalancedFor(t, e.Owner)
}

// LedgerBalancedFor checks the trial balance and integrity report of the workspace c belongs to.
func (e *Env) LedgerBalancedFor(t *testing.T, c *Client) {
	t.Helper()
	tb := c.Get(t, "/v1/books/reports/trial-balance").Expect(t, 200)
	Check(t, tb, tb.J.Get("balanced").Bool(), "trial balance reports balanced=false")
	Eq(t, tb, "trial balance Σ debit vs Σ credit", tb.J.Get("totals.debit_minor").Int(), tb.J.Get("totals.credit_minor").Int())
	var dr, cr int64
	for _, row := range tb.J.Get("rows").Arr() {
		dr += row.Get("debit_minor").Int()
		cr += row.Get("credit_minor").Int()
	}
	Eq(t, tb, "trial balance rows Σ debit", dr, tb.J.Get("totals.debit_minor").Int())
	Eq(t, tb, "trial balance rows Σ credit", cr, tb.J.Get("totals.credit_minor").Int())
	in := c.Get(t, "/v1/books/reports/integrity").Expect(t, 200)
	Check(t, in, in.J.Get("ok").Bool() && in.J.Get("trial_balanced").Bool(), "books integrity report is not ok")
	Eq(t, in, "integrity Σ debit vs Σ credit", in.J.Get("debit_minor").Int(), in.J.Get("credit_minor").Int())
}

// OrderInvoice waits for the order's customer invoice and returns it (GET /v1/books/invoices/{id}).
func (e *Env) OrderInvoice(t *testing.T, orderID string, pred func(J) bool, what string) *Res {
	t.Helper()
	var id string
	e.Eventually(t, "books invoice for order "+orderID, func() (*Res, bool) {
		r := e.Owner.Get(t, "/v1/books/invoices?order_id="+orderID)
		inv, ok := r.J.Get("data").Find(func(x J) bool { return x.Get("kind").Str() == "out_invoice" })
		id = inv.Get("id").Str()
		return r, ok
	})
	return e.Eventually(t, what, func() (*Res, bool) {
		r := e.Owner.Get(t, "/v1/books/invoices/"+id)
		return r, r.Status == 200 && pred(r.J)
	})
}

// VerifyBooksDelivered checks what books must show for a delivered COD order: one posted customer invoice for
// the order total (Dr receivable / Cr revenue + delivery income), paid by the advance (if any) and the courier's
// COD collection, which is a debit on the courier COD receivable; and a balanced ledger.
func (e *Env) VerifyBooksDelivered(t *testing.T, order J, advance int64) {
	t.Helper()
	id, total := order.Get("id").Str(), order.Get("total_minor").Int()
	cod := total - advance
	inv := e.OrderInvoice(t, id, func(j J) bool { return j.Get("state").Str() == "paid" }, "invoice of the delivered order to be paid")
	Eq(t, inv, "invoice order number", inv.J.Get("order_number").Str(), order.Get("number").Str())
	Eq(t, inv, "invoice total", inv.J.Get("total_minor").Int(), total)
	Eq(t, inv, "invoice amount paid", inv.J.Get("amount_paid_minor").Int(), total)
	Eq(t, inv, "invoice amount due", inv.J.Get("amount_due_minor").Int(), 0)
	Eq(t, inv, "sales order points at the invoice", order.Get("invoice_id").Str(), inv.J.Get("id").Str())
	// The demo company is VAT-registered (books seed: registered_vat, VAT-inclusive prices): the invoice splits the
	// total into the net (revenue + delivery income) and the output VAT the order already showed (BUG-0636).
	Eq(t, inv, "invoice tax == the order's tax", inv.J.Get("tax_minor").Int(), order.Get("tax_minor").Int())
	Eq(t, inv, "invoice net + tax == total", inv.J.Get("subtotal_minor").Int()-inv.J.Get("discount_minor").Int()+inv.J.Get("tax_minor").Int(), total)
	er, bySub := e.Entry(t, inv.J.Get("entry_id").Str())
	Eq(t, er, "invoice entry: Dr accounts receivable", bySub["receivable"], total)
	Eq(t, er, "invoice entry: Cr output VAT", -bySub["tax_output"], inv.J.Get("tax_minor").Int())
	Eq(t, er, "invoice entry: Cr revenue + delivery income + output VAT", -(bySub["revenue"] + bySub["delivery_income"] + bySub["tax_output"]), total)

	pays := e.Eventually(t, "books payments of order "+id, func() (*Res, bool) {
		r := e.Owner.Get(t, "/v1/books/payments?order_id="+id)
		var sum int64
		for _, p := range r.J.Get("data").Arr() {
			if p.Get("state").Str() == "posted" && p.Get("direction").Str() == "inbound" {
				sum += p.Get("amount_minor").Int()
			}
		}
		return r, sum == total
	})
	codPay, ok := pays.J.Get("data").Find(func(p J) bool { return p.Get("method").Str() == "cod_courier" })
	Check(t, pays, ok, "no cod_courier payment recorded for the delivered order")
	Eq(t, pays, "COD payment amount", codPay.Get("amount_minor").Int(), cod)
	pr, pSub := e.Entry(t, codPay.Get("entry_id").Str())
	Eq(t, pr, "COD entry: Dr courier COD receivable", pSub["courier_receivable"], cod)
	Eq(t, pr, "COD entry: Cr accounts receivable", -pSub["receivable"], cod)
	if advance > 0 {
		adv, ok := pays.J.Get("data").Find(func(p J) bool {
			m := p.Get("method").Str()
			return m == "bkash" || m == "nagad"
		})
		Check(t, pays, ok, "the advance fee paid by wallet is not a books payment of the order")
		Eq(t, pays, "advance payment amount", adv.Get("amount_minor").Int(), advance)
	}
	e.LedgerBalanced(t)
}

// WaitContactStats waits until the crm contact's order statistics satisfy pred.
func (e *Env) WaitContactStats(t *testing.T, contactID, what string, pred func(stats J) bool) *Res {
	t.Helper()
	return e.Eventually(t, "crm contact "+contactID+": "+what, func() (*Res, bool) {
		r := e.Owner.Get(t, "/v1/crm/contacts/"+contactID)
		return r, r.Status == 200 && pred(r.J.Get("stats"))
	})
}

// VerifyPulse waits for pulse's order economics in the given status and checks they add up.
func (e *Env) VerifyPulse(t *testing.T, order J, status string, cogs int64) *Res {
	t.Helper()
	id := order.Get("id").Str()
	r := e.Eventually(t, fmt.Sprintf("pulse economics of %s in status %s", id, status), func() (*Res, bool) {
		r := e.Owner.Get(t, "/v1/pulse/orders/"+id+"/economics")
		return r, r.Status == 200 && r.J.Get("status").Str() == status
	})
	Eq(t, r, "pulse order number", r.J.Get("number").Str(), order.Get("number").Str())
	Eq(t, r, "pulse order total", r.J.Get("total_minor").Int(), order.Get("total_minor").Int())
	if cogs >= 0 {
		Eq(t, r, "pulse COGS (qty × moving-average cost from stock)", r.J.Get("cogs_minor").Int(), cogs)
	}
	var sum int64
	for _, w := range r.J.Get("waterfall").Arr() {
		if w.Get("key").Str() != "net_profit" {
			sum += w.Get("amount_minor").Int()
		}
	}
	Eq(t, r, "pulse waterfall adds up to net profit", sum, r.J.Get("net_profit_minor").Int())
	return r
}
