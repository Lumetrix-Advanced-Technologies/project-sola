package books

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Customer returns (RMAs) of delivered orders. sales publishes sales.return.refunded when the refund of a customer
// return is approved (sales.md §7); books credits the refunded amount against the order's invoice — revenue and
// output VAT go down — as a credit note (books.credit_note.issued). The invoice was usually settled already (COD),
// so the credit note stays due (a customer credit on AR) until the refund payment is registered against it
// (POST /invoices/{credit_note}/payments). Courier returns are sales.order.refused / .returned (orderClosed); the
// goods coming back are valued by stock (stock.move.completed kind "return", ref order:<id>:rma:<return>).

// returnRefunded is the sales.return.refunded payload (sales.md §7: return_id, number, order_id, order_number,
// state, origin, reason, restock, currency, refund_minor, contact_id, lines[], occurred_at).
type returnRefunded struct {
	ReturnID    uuid.UUID  `json:"return_id"`
	Number      string     `json:"number"`
	OrderID     uuid.UUID  `json:"order_id"`
	OrderNumber string     `json:"order_number"`
	State       string     `json:"state"`
	Origin      string     `json:"origin"`
	Reason      string     `json:"reason"`
	Currency    string     `json:"currency"`
	RefundMinor int64      `json:"refund_minor"`
	ContactID   *uuid.UUID `json:"contact_id"`
	Lines       []struct {
		OrderLineID uuid.UUID `json:"order_line_id"`
		ProductID   uuid.UUID `json:"product_id"`
		SKU         string    `json:"sku"`
		Qty         qty.Qty   `json:"qty"`
		RefundMinor int64     `json:"refund_minor"`
	} `json:"lines"`
	OccurredAt *time.Time `json:"occurred_at"`
}

// refReturnCredit is the idempotency key of the credit note of a customer return (books namespace).
func refReturnCredit(returnID uuid.UUID) string {
	return "return:" + returnID.String() + ":credit_note"
}

// lockOrder serialises books' handling of one order for the rest of the transaction. Order handlers run in
// different consumers (dispatch, refusal, refund, advance, stock moves) and decide on plain READ COMMITTED reads
// of order_marks and of the order's invoice: without the lock a refusal and a dispatch processed at the same time
// both miss each other and a refused order ends up invoiced.
func lockOrder(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('books:order:' || $1::text, 0))`, orderID)
	return err
}

func (s *service) onReturnRefunded(ctx context.Context, e events.Event) error {
	var p returnRefunded
	if err := decode(e, &p); err != nil {
		return err
	}
	if p.ReturnID == uuid.Nil || p.OrderID == uuid.Nil {
		return events.Permanent(fmt.Errorf("books: %s without return_id or order_id", e.Type))
	}
	if p.RefundMinor <= 0 || (p.State != "" && p.State != "refunded") {
		return nil // nothing refunded: nothing to credit
	}
	at := e.OccurredAt
	if p.OccurredAt != nil && !p.OccurredAt.IsZero() {
		at = *p.OccurredAt
	}
	if at.IsZero() {
		at = s.now()
	}
	return s.handle(ctx, e, refReturnCredit(p.ReturnID), func(ctx context.Context, tx pgx.Tx) error {
		return s.returnRefundedTx(ctx, tx, e.TenantID, p, DateOf(at))
	})
}

// returnRefundedTx issues (idempotently per return) the credit note of a refunded customer return.
func (s *service) returnRefundedTx(ctx context.Context, tx pgx.Tx, tid uuid.UUID, p returnRefunded, date Date) error {
	if err := lockOrder(ctx, tx, p.OrderID); err != nil {
		return err
	}
	if _, ok, err := invoiceBySource(ctx, tx, sourceBooks, refReturnCredit(p.ReturnID)); err != nil || ok {
		return err
	}
	inv, ok, err := orderInvoice(ctx, tx, p.OrderID, true)
	if err != nil {
		return err
	}
	if !ok || inv.State == InvDraft {
		if _, closed, err := orderClosedWithoutSale(ctx, tx, p.OrderID); err != nil || closed {
			return err // refused/returned/cancelled orders were credited in full by orderClosed
		}
		// the dispatch/delivery event that invoices the order may still be on its way (unordered delivery): retry
		return fmt.Errorf("books: order %s refunded by return %s but not invoiced yet", p.OrderID, orDefault(p.Number, p.ReturnID.String()))
	}
	if cur := strings.ToUpper(strings.TrimSpace(p.Currency)); cur != "" && cur != inv.Currency {
		return ErrCurrency.WithMessage("return %s refunds %s but invoice %s is in %s", p.Number, cur, deref(inv.Number), inv.Currency)
	}
	returned := make([]returnedLine, 0, len(p.Lines))
	for _, l := range p.Lines {
		returned = append(returned, returnedLine{ProductID: l.ProductID, SKU: l.SKU, Qty: l.Qty, RefundMinor: l.RefundMinor})
	}
	lines, err := creditLines(ctx, tx, inv, p.RefundMinor, returned)
	if err != nil || len(lines) == 0 {
		return err // everything was credited already
	}
	inc := inv.TaxInclusive
	reason := orDefault(strings.TrimSpace(p.Reason), "customer return")
	_, _, err = s.createInvoiceTx(ctx, tx, tid, InvoiceInput{Kind: KindOutRefund, OriginInvoiceID: &inv.ID, IssueDate: date,
		Currency: inv.Currency, FXRate: inv.FXRate, TaxInclusive: &inc, Ref: orDefault(p.Number, deref(inv.Number)),
		Notes: truncate("Customer return "+orDefault(p.Number, p.ReturnID.String())+" refunded: "+reason, 2000),
		Lines: lines, Post: true, sourceModule: sourceBooks, sourceRef: refReturnCredit(p.ReturnID), automated: true})
	return err
}

// creditGroup is the part of an invoice not credited yet, per (product, sku, account, tax).
type creditGroup struct {
	tpl              InvoiceLine // first invoice line of the group (template of the credit-note line)
	total, tax       int64       // invoiced
	remTotal, remTax int64       // not yet credited
	want, give       int64
	qty              qty.Qty
}

func creditKey(productID *uuid.UUID, sku string, accountID uuid.UUID, taxID *uuid.UUID) string {
	p, t := "", ""
	if productID != nil {
		p = productID.String()
	}
	if taxID != nil {
		t = taxID.String()
	}
	return p + "|" + strings.ToUpper(strings.TrimSpace(sku)) + "|" + accountID.String() + "|" + t
}

// returnedLine is one returned order line of a refund (matched to invoice lines by product, else SKU).
type returnedLine struct {
	ProductID   uuid.UUID
	SKU         string
	Qty         qty.Qty
	RefundMinor int64
}

// creditLines builds credit-note lines worth amount (capped at what is still uncredited on the invoice): first onto
// the returned lines in proportion to their refunds, the rest (a refunded delivery charge, a goodwill amount, or
// "credit the rest" with no returned lines) over the remaining lines in proportion to what is left on them. Each
// credited amount keeps its line's VAT ratio (round half away); a line credited in full takes exactly its
// remaining VAT, so revenue and VAT of a fully credited line come back to zero whatever was credited before.
func creditLines(ctx context.Context, tx pgx.Tx, inv Invoice, refund int64, returned []returnedLine) ([]InvoiceLineInput, error) {
	origin, err := invoiceLines(ctx, tx, inv.ID)
	if err != nil {
		return nil, err
	}
	var groups []*creditGroup
	byKey := map[string]*creditGroup{}
	for _, l := range origin {
		k := creditKey(l.ProductID, l.SKU, l.AccountID, l.TaxID)
		g := byKey[k]
		if g == nil {
			g = &creditGroup{tpl: l}
			byKey[k] = g
			groups = append(groups, g)
		}
		g.total += l.TotalMinor
		g.tax += l.TaxMinor
	}
	for _, g := range groups {
		g.remTotal, g.remTax = g.total, g.tax
	}
	// what earlier credit notes (refusal, other returns, manual) already took
	rows, err := tx.Query(ctx, `SELECT l.product_id, l.sku, l.account_id, l.tax_id, l.total_minor, l.tax_minor
		FROM books.invoice_lines l JOIN books.invoices c ON c.id = l.invoice_id
		WHERE c.origin_invoice_id = $1 AND c.state <> 'cancelled'`, inv.ID)
	if err != nil {
		return nil, err
	}
	type credited struct {
		key        string
		total, tax int64
	}
	prior, err := collect(rows, func(r pgx.Row) (credited, error) {
		var c credited
		var pid, taxID *uuid.UUID
		var sku string
		var acc uuid.UUID
		err := r.Scan(&pid, &sku, &acc, &taxID, &c.total, &c.tax)
		c.key = creditKey(pid, sku, acc, taxID)
		return c, err
	})
	if err != nil {
		return nil, err
	}
	var unmatched int64
	for _, c := range prior {
		if g := byKey[c.key]; g != nil {
			take := min(c.total, g.remTotal)
			g.remTotal -= take
			g.remTax -= min(c.tax, g.remTax)
			unmatched += c.total - take
			continue
		}
		unmatched += c.total
	}
	if unmatched > 0 { // credit lines that match no invoice line reduce every line proportionally
		w := make([]int64, len(groups))
		for i, g := range groups {
			w[i] = g.remTotal
		}
		for i, sh := range AllocateMinor(min(unmatched, sumOf(w)), w) {
			g := groups[i]
			if sh <= 0 || g.remTotal == 0 {
				continue
			}
			tax, _ := MulDiv(g.remTax, sh, g.remTotal)
			g.remTotal -= sh
			g.remTax = max(g.remTax-tax, 0)
		}
	}
	for _, g := range groups {
		g.remTax = min(g.remTax, g.remTotal)
	}
	var capacity int64
	for _, g := range groups {
		capacity += g.remTotal
	}
	amount := min(refund, capacity)
	if amount <= 0 {
		return nil, nil
	}
	// 1. the returned lines
	for _, rl := range returned {
		var g *creditGroup
		for _, c := range groups {
			if rl.ProductID != uuid.Nil && c.tpl.ProductID != nil && *c.tpl.ProductID == rl.ProductID {
				g = c
				break
			}
		}
		if g == nil && strings.TrimSpace(rl.SKU) != "" {
			for _, c := range groups {
				if strings.EqualFold(strings.TrimSpace(c.tpl.SKU), strings.TrimSpace(rl.SKU)) {
					g = c
					break
				}
			}
		}
		if g == nil {
			continue
		}
		g.want += max(rl.RefundMinor, 0)
		if rl.Qty > 0 {
			g.qty += rl.Qty
		}
	}
	w := make([]int64, len(groups))
	for i, g := range groups {
		w[i] = min(g.want, g.remTotal)
	}
	for i, sh := range AllocateMinor(min(amount, sumOf(w)), w) {
		groups[i].give = sh
	}
	// 2. the rest over what is left
	left := amount
	for i, g := range groups {
		left -= g.give
		w[i] = g.remTotal - g.give
	}
	if left > 0 {
		for i, sh := range AllocateMinor(left, w) {
			groups[i].give += sh
		}
	}
	var out []InvoiceLineInput
	for _, g := range groups {
		if g.give <= 0 {
			continue
		}
		tax := g.remTax
		if g.give < g.remTotal {
			if g.total > 0 {
				if tax, err = MulDiv(g.tax, g.give, g.total); err != nil {
					return nil, err
				}
			}
			// keep the VAT left on the line ≤ the amount left on it
			tax = min(max(tax, g.remTax-(g.remTotal-g.give)), g.remTax, g.give)
		}
		net := g.give - tax
		q := g.qty
		if q <= 0 {
			q = qty.Int(1)
		}
		basis := net
		if inv.TaxInclusive {
			basis = g.give
		}
		unit, err := MulDiv(basis, qty.Scale, q.Raw())
		if err != nil {
			return nil, err
		}
		l := g.tpl
		acc := l.AccountID
		out = append(out, InvoiceLineInput{Kind: l.Kind, ProductID: l.ProductID, SKU: l.SKU, Description: l.Description, Qty: q,
			UnitPriceMinor: unit, AccountID: &acc, fixed: &LineCalc{NetMinor: net, TaxMinor: tax}, fixedBp: l.TaxRateBps,
			fixedTax: l.TaxID, fixedTaxSet: true})
	}
	if len(out) == 0 {
		return nil, apperr.Unprocessable("empty_invoice", "the refund matches nothing left to credit")
	}
	return out, nil
}

func sumOf(v []int64) int64 {
	var s int64
	for _, x := range v {
		s += x
	}
	return s
}
