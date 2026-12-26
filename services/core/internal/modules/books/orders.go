package books

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// orderFacts is what books needs from a sales order (event catalog §3.5 payload, or a contracts.OrderSnapshot).
// books never reads the sales schema: every figure comes from here.
type orderFacts struct {
	OrderID           uuid.UUID
	Number            string
	BranchID          *uuid.UUID // the order's branch (nil on events older than branches: the default branch)
	ContactID         *uuid.UUID
	Currency          string
	VATInclusive      bool
	PaymentMethod     string
	Courier           string
	TrackingID        string
	Lines             []orderLine
	LinesTruncated    bool
	Taxes             []orderTax
	DeliveryMinor     int64
	TaxMinor          int64
	TotalMinor        int64
	Date              Date // accounting date of the event (Asia/Dhaka)
	CODCollectedMinor *int64
	ReturnFeeMinor    int64
	Reason            string
}

type orderLine struct {
	ProductID      uuid.UUID
	SKU, Name      string
	Qty            qty.Qty
	UnitPriceMinor int64
	DiscountMinor  int64 // line + allocated order discount
	NetMinor       int64 // excl. VAT, after every discount
	TaxMinor       int64
	RateBps        int
	UnitCostMinor  *int64
}

type orderTax struct {
	RateBps             int
	BaseMinor, TaxMinor int64
}

// parseTaxCode turns a sales tax rule code into basis points: "VAT15" → 1500, "VAT7.5" → 750 (−1 = unknown).
func parseTaxCode(code string) int {
	c := strings.ToUpper(strings.TrimSpace(code))
	if cc, ok := taxpack.CountryOfCode(c); ok { // a regime code (VAT7_5, VATEX, GST10, GST_FREE …)
		if r, ok := taxpack.For(cc).Rate(c); ok {
			return r.RateBps
		}
	}
	if c == "NO_TAX" {
		return 0
	}
	var prefix string
	for _, p := range []string{"VAT", "GST", "TAX"} {
		if strings.HasPrefix(c, p) {
			prefix = p
		}
	}
	if prefix == "" {
		return -1
	}
	c = strings.ReplaceAll(strings.TrimPrefix(c, prefix), "_", ".")
	whole, frac, _ := strings.Cut(c, ".")
	w, err := strconv.Atoi(whole)
	if err != nil || w < 0 || w > 100 {
		return -1
	}
	f := 0
	if frac != "" {
		for len(frac) < 2 {
			frac += "0"
		}
		if f, err = strconv.Atoi(frac[:2]); err != nil {
			return -1
		}
	}
	return w*100 + f
}

// salesOrderPayload decodes the common order payload (catalog §3.5 + sales' additive fields).
type salesOrderPayload struct {
	OrderID             uuid.UUID  `json:"order_id"`
	Number              string     `json:"number"`
	BranchID            *uuid.UUID `json:"branch_id"` // the order's branch (beta B1); absent on events older than it
	ContactID           *uuid.UUID `json:"contact_id"`
	Currency            string     `json:"currency"`
	VATInclusive        bool       `json:"vat_inclusive"`
	PaymentMethod       string     `json:"payment_method"`
	TaxMinor            int64      `json:"tax_minor"`
	DeliveryChargeMinor int64      `json:"delivery_charge_minor"`
	TotalMinor          int64      `json:"total_minor"`
	Lines               []struct {
		ProductID          uuid.UUID `json:"product_id"`
		SKU                string    `json:"sku"`
		Name               string    `json:"name"`
		Qty                qty.Qty   `json:"qty"`
		UnitPriceMinor     int64     `json:"unit_price_minor"`
		UnitCostMinor      *int64    `json:"unit_cost_minor"`
		DiscountMinor      int64     `json:"discount_minor"`
		OrderDiscountMinor int64     `json:"order_discount_minor"`
		TaxRuleCode        string    `json:"tax_rule_code"`
		TaxRateBP          *int64    `json:"tax_rate_bp"`
		TaxMinor           int64     `json:"tax_minor"`
		LineTotalMinor     int64     `json:"line_total_minor"`
	} `json:"lines"`
	LinesTruncated bool `json:"lines_truncated"`
	Taxes          []struct {
		Code      string `json:"code"`
		RateBP    int64  `json:"rate_bp"`
		BaseMinor int64  `json:"base_minor"`
		TaxMinor  int64  `json:"tax_minor"`
	} `json:"taxes"`
	Courier           *string    `json:"courier"`
	TrackingID        *string    `json:"tracking_id"`
	DispatchedAt      *time.Time `json:"dispatched_at"`
	DeliveredAt       *time.Time `json:"delivered_at"`
	RefusedAt         *time.Time `json:"refused_at"`
	ReturnedAt        *time.Time `json:"returned_at"`
	CancelledAt       *time.Time `json:"cancelled_at"`
	CODCollectedMinor *int64     `json:"cod_collected_minor"`
	ReturnFeeMinor    *int64     `json:"return_fee_minor"`
	Reason            *string    `json:"reason"`
	RefusalReason     *string    `json:"refusal_reason"`
	ReturnReason      *string    `json:"return_reason"`
	CancelReason      *string    `json:"cancel_reason"`
}

func firstNonEmpty(ps ...*string) string {
	for _, p := range ps {
		if p != nil && strings.TrimSpace(*p) != "" {
			return strings.TrimSpace(*p)
		}
	}
	return ""
}

// facts converts the payload; at is the event's occurred_at fallback for the business date.
func (p salesOrderPayload) facts(at time.Time) orderFacts {
	f := orderFacts{OrderID: p.OrderID, Number: p.Number, BranchID: p.BranchID, ContactID: p.ContactID, Currency: strings.ToUpper(p.Currency),
		VATInclusive: p.VATInclusive, PaymentMethod: p.PaymentMethod, Courier: firstNonEmpty(p.Courier),
		TrackingID: firstNonEmpty(p.TrackingID), LinesTruncated: p.LinesTruncated, DeliveryMinor: p.DeliveryChargeMinor,
		TaxMinor: p.TaxMinor, TotalMinor: p.TotalMinor, CODCollectedMinor: p.CODCollectedMinor,
		Reason: firstNonEmpty(p.RefusalReason, p.ReturnReason, p.CancelReason, p.Reason)}
	if p.ReturnFeeMinor != nil {
		f.ReturnFeeMinor = *p.ReturnFeeMinor
	}
	for _, t := range []*time.Time{p.DispatchedAt, p.DeliveredAt, p.RefusedAt, p.ReturnedAt, p.CancelledAt} {
		if t != nil && !t.IsZero() {
			at = *t
			break
		}
	}
	f.Date = DateOf(at)
	for _, l := range p.Lines {
		rate := -1
		if l.TaxRateBP != nil {
			rate = int(*l.TaxRateBP)
		}
		if rate < 0 {
			rate = parseTaxCode(l.TaxRuleCode)
		}
		if rate < 0 {
			rate = 0
		}
		f.Lines = append(f.Lines, orderLine{ProductID: l.ProductID, SKU: l.SKU, Name: l.Name, Qty: l.Qty, UnitPriceMinor: l.UnitPriceMinor,
			DiscountMinor: l.DiscountMinor + l.OrderDiscountMinor, NetMinor: l.LineTotalMinor - l.OrderDiscountMinor, TaxMinor: l.TaxMinor,
			RateBps: rate, UnitCostMinor: l.UnitCostMinor})
	}
	for _, t := range p.Taxes {
		f.Taxes = append(f.Taxes, orderTax{RateBps: int(t.RateBP), BaseMinor: t.BaseMinor, TaxMinor: t.TaxMinor})
	}
	return f
}

// factsFromSnapshot converts the contracts read model (Invoicing.InvoiceFromOrder). The order-level discount is
// spread over the lines by largest remainder; totals stay exact.
func factsFromSnapshot(o contracts.OrderSnapshot, at time.Time) orderFacts {
	f := orderFacts{OrderID: o.ID, Number: o.Number, ContactID: o.ContactID, Currency: strings.ToUpper(o.Currency),
		PaymentMethod: o.PaymentMethod, Courier: o.Courier, TrackingID: o.TrackingID, DeliveryMinor: o.Totals.Delivery.Minor,
		TaxMinor: o.Totals.Tax.Minor, TotalMinor: o.Totals.Total.Minor, Date: DateOf(at)}
	if o.BranchID != uuid.Nil {
		id := o.BranchID
		f.BranchID = &id
	}
	weights := make([]int64, len(o.Lines))
	for i, l := range o.Lines {
		weights[i] = l.LineTotal.Minor
	}
	shares := AllocateMinor(o.Totals.Discount.Minor, weights)
	for i, l := range o.Lines {
		f.Lines = append(f.Lines, orderLine{ProductID: l.ProductID, SKU: l.SKU, Name: l.Name, Qty: l.Qty, UnitPriceMinor: l.UnitPrice.Minor,
			DiscountMinor: l.Discount.Minor + shares[i], NetMinor: l.LineTotal.Minor - shares[i], TaxMinor: l.TaxAmount.Minor,
			RateBps: int(l.TaxRateBP)})
	}
	for _, t := range o.Taxes {
		f.Taxes = append(f.Taxes, orderTax{RateBps: int(t.RateBP), BaseMinor: t.Base.Minor, TaxMinor: t.Amount.Minor})
	}
	return f
}

// invoiceLines turns the order into invoice lines whose total equals the order total exactly: per order line
// when they reconcile, else per tax rate (taxes summary), else one aggregate line. Delivery is its own line with
// VAT extracted at delivery_tax_bps.
func (f orderFacts) invoiceLines(st Settings) ([]InvoiceLineInput, error) {
	var out []InvoiceLineInput
	delivery := InvoiceLineInput{}
	var dNet, dTax int64
	if f.DeliveryMinor > 0 {
		var err error
		if dNet, dTax, err = SplitInclusive(f.DeliveryMinor, st.DeliveryTaxBps); err != nil {
			return nil, err
		}
		delivery = InvoiceLineInput{Kind: "delivery", Description: "Delivery charge", Qty: qty.Int(1), UnitPriceMinor: f.DeliveryMinor,
			AccountCode: st.Accounts.DeliveryIncome, fixed: &LineCalc{NetMinor: dNet, TaxMinor: dTax}, fixedBp: st.DeliveryTaxBps}
	}
	goods := f.TotalMinor - f.DeliveryMinor
	var sum int64
	for _, l := range f.Lines {
		sum += l.NetMinor + l.TaxMinor
	}
	switch {
	case !f.LinesTruncated && len(f.Lines) > 0 && sum == goods && allNonNegative(f.Lines):
		for _, l := range f.Lines {
			q := l.Qty
			if q <= 0 {
				q = qty.Int(1)
			}
			pid := l.ProductID
			desc := strings.TrimSpace(strings.Trim(l.SKU+" — "+l.Name, " —"))
			il := InvoiceLineInput{Kind: "product", SKU: l.SKU, Description: desc, Qty: q, UnitPriceMinor: l.UnitPriceMinor,
				DiscountMinor: l.DiscountMinor, AccountCode: st.Accounts.Revenue, UnitCostMinor: l.UnitCostMinor,
				fixed: &LineCalc{NetMinor: l.NetMinor, TaxMinor: l.TaxMinor}, fixedBp: l.RateBps}
			if pid != uuid.Nil {
				il.ProductID = &pid
			}
			out = append(out, il)
		}
	case len(f.Taxes) > 0 && taxesSum(f.Taxes) == goods:
		for _, t := range f.Taxes {
			if t.BaseMinor+t.TaxMinor == 0 {
				continue
			}
			out = append(out, InvoiceLineInput{Kind: "product", Description: fmt.Sprintf("Order %s items (VAT %s)", f.Number, bpsLabel(t.RateBps)),
				Qty: qty.Int(1), UnitPriceMinor: t.BaseMinor + t.TaxMinor, AccountCode: st.Accounts.Revenue,
				fixed: &LineCalc{NetMinor: t.BaseMinor, TaxMinor: t.TaxMinor}, fixedBp: t.RateBps})
		}
	default:
		net := goods - f.TaxMinor
		if net < 0 || f.TaxMinor < 0 {
			return nil, apperr.Unprocessable("order_totals_mismatch",
				fmt.Sprintf("order %s: total %d, delivery %d and tax %d do not reconcile", f.Number, f.TotalMinor, f.DeliveryMinor, f.TaxMinor))
		}
		rate := 0
		if f.TaxMinor > 0 && net > 0 {
			r, _ := MulDiv(f.TaxMinor, 10000, net)
			rate = int(r)
			if d := rate - st.DefaultSalesTaxBps; d >= -5 && d <= 5 { // rounding noise around the standard rate
				rate = st.DefaultSalesTaxBps
			}
		}
		if goods > 0 {
			out = append(out, InvoiceLineInput{Kind: "product", Description: "Order " + f.Number + " items", Qty: qty.Int(1),
				UnitPriceMinor: goods, AccountCode: st.Accounts.Revenue, fixed: &LineCalc{NetMinor: net, TaxMinor: f.TaxMinor}, fixedBp: rate})
		}
	}
	if f.DeliveryMinor > 0 {
		out = append(out, delivery)
	}
	if len(out) == 0 {
		return nil, apperr.Unprocessable("empty_invoice", fmt.Sprintf("order %s has nothing to invoice", f.Number))
	}
	return out, nil
}

func allNonNegative(ls []orderLine) bool {
	for _, l := range ls {
		if l.NetMinor < 0 || l.TaxMinor < 0 {
			return false
		}
	}
	return true
}

func taxesSum(ts []orderTax) int64 {
	var s int64
	for _, t := range ts {
		s += t.BaseMinor + t.TaxMinor
	}
	return s
}

func bpsLabel(bp int) string {
	if bp%100 == 0 {
		return fmt.Sprintf("%d%%", bp/100)
	}
	return strings.TrimRight(fmt.Sprintf("%d.%02d", bp/100, bp%100), "0") + "%"
}

// cogsMinor is Σ round(unit cost × qty) over lines with a known cost, and whether every line had one.
func (f orderFacts) cogsMinor() (int64, bool, error) {
	var total int64
	complete := true
	for _, l := range f.Lines {
		if l.UnitCostMinor == nil {
			complete = false
			continue
		}
		q := l.Qty
		if q <= 0 {
			q = qty.Int(1)
		}
		c, err := MulDiv(*l.UnitCostMinor, q.Raw(), qty.Scale)
		if err != nil {
			return 0, false, err
		}
		total += c
	}
	return total, complete && !f.LinesTruncated, nil
}

func isCOD(method string) bool {
	m := strings.ToLower(strings.TrimSpace(method))
	return m == "" || m == "cod" || m == MethodCODCourier || m == "cash_on_delivery"
}

// Order source refs (idempotency keys, books namespace unless noted).
func refInvoice(o uuid.UUID) string    { return "order:" + o.String() + ":invoice" } // source_module "sales"
func refCOGS(o uuid.UUID) string       { return "order:" + o.String() + ":cogs" }
func refCOGSReturn(o uuid.UUID) string { return "order:" + o.String() + ":cogs_return" }
func refCOD(o uuid.UUID) string        { return "order:" + o.String() + ":cod" }
func refCredit(o uuid.UUID) string     { return "order:" + o.String() + ":credit_note" }
func refReturnFee(o uuid.UUID) string  { return "order:" + o.String() + ":return_fee" }

// partnerName resolves a customer's display name through the crm port (best effort, outside any transaction:
// a failing foreign query must not poison books' transaction).
func (s *service) partnerName(ctx context.Context, tid uuid.UUID, contactID *uuid.UUID) string {
	if contactID == nil || s.d.Ports == nil {
		return ""
	}
	cp, err := ports.Get[contracts.Contacts](s.d.Ports)
	if err != nil {
		return ""
	}
	c, err := cp.GetContact(ctx, tid, *contactID)
	if err != nil {
		return ""
	}
	return truncate(c.Name, 200)
}

// invoiceOrderTx issues (idempotently) the customer invoice of an order, applies the order's prepayments
// (customer advances, D-051), posts COGS from the order's unit costs and, with cod_receivable_timing =
// on_invoice, moves the COD due to the courier receivable. A refused/returned/cancelled order is never invoiced.
func (s *service) invoiceOrderTx(ctx context.Context, tx pgx.Tx, tid uuid.UUID, f orderFacts, partner string) (Invoice, bool, error) {
	if f.OrderID == uuid.Nil {
		return Invoice{}, false, apperr.Invalid("invalid order", apperr.Field("order_id", "required", "order id is required"))
	}
	if err := lockOrder(ctx, tx, f.OrderID); err != nil {
		return Invoice{}, false, err
	}
	if v, ok, err := invoiceBySource(ctx, tx, "sales", refInvoice(f.OrderID)); err != nil || ok {
		return v, false, err
	}
	if status, closed, err := orderClosedWithoutSale(ctx, tx, f.OrderID); err != nil {
		return Invoice{}, false, err
	} else if closed {
		s.d.Log.Info("books: order closed without a sale; not invoicing", "order", f.OrderID, "status", status)
		return Invoice{}, false, nil
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return Invoice{}, false, err
	}
	if st.DeliveryTaxBps > 0 { // the merchant's delivery_tax_bps is country-locked like every tax rate (tax.go)
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return Invoice{}, false, err
		}
		st.DeliveryTaxBps = s.lockedDeliveryTaxBps(ctx, c, st.DeliveryTaxBps)
	}
	lines, err := f.invoiceLines(st)
	if err != nil {
		return Invoice{}, false, err
	}
	inc := f.VATInclusive
	inv, _, err := s.createInvoiceTx(ctx, tx, tid, InvoiceInput{Kind: KindOutInvoice, ContactID: f.ContactID, PartnerName: partner,
		OrderID: &f.OrderID, OrderNumber: f.Number, IssueDate: f.Date, Currency: f.Currency, TaxInclusive: &inc, Ref: f.Number,
		Lines: lines, Post: true, BranchID: f.BranchID, sourceModule: "sales", sourceRef: refInvoice(f.OrderID), automated: true})
	if err != nil {
		return inv, false, err
	}
	if inv.TotalMinor != f.TotalMinor {
		return inv, false, apperr.Unprocessable("order_totals_mismatch",
			fmt.Sprintf("invoice total %d ≠ order %s total %d", inv.TotalMinor, f.Number, f.TotalMinor))
	}
	// prepayments recorded before the invoice (advance fees, bKash prepayments) settle it now.
	pays, err := orderPayments(ctx, tx, f.OrderID)
	if err != nil {
		return inv, false, err
	}
	for _, p := range pays {
		cur, err := invoiceByID(ctx, tx, inv.ID, false)
		if err != nil {
			return inv, false, err
		}
		if amt := min(p.unapplied(), cur.amountDue()); amt > 0 && p.Currency == cur.Currency {
			if err := s.allocatePaymentTx(ctx, tx, tid, p.ID, inv.ID, amt); err != nil {
				return inv, false, err
			}
		}
	}
	if st.COGSSource != COGSStockMove {
		if err := s.postOrderCOGS(ctx, tx, tid, st, f, inv.CompanyID); err != nil {
			return inv, false, err
		}
	}
	if st.CODReceivableTiming == CODOnInvoice && isCOD(f.PaymentMethod) {
		cur, err := invoiceByID(ctx, tx, inv.ID, false)
		if err != nil {
			return inv, false, err
		}
		if due := cur.amountDue(); due > 0 {
			if _, err := s.collectCODTx(ctx, tx, tid, st, f, cur, due); err != nil {
				return inv, false, err
			}
		}
	}
	v, _, err := s.loadInvoice(ctx, tx, inv.ID)
	return v, true, err
}

// postOrderCOGS posts Dr COGS / Cr Inventory from the order lines' unit costs (key order:<id>:cogs, shared with
// stock.move.completed so the first source wins under cogs_source = auto).
func (s *service) postOrderCOGS(ctx context.Context, tx pgx.Tx, tid uuid.UUID, st Settings, f orderFacts, companyID uuid.UUID) error {
	cost, complete, err := f.cogsMinor()
	if err != nil || cost <= 0 {
		return err
	}
	memo := "COGS for order " + f.Number
	if !complete {
		memo += " (lines without unit cost excluded)"
	}
	return s.postSimpleIn(ctx, tx, tid, companyID, "MISC", f.Date, f.Number, memo, "cogs", &f.OrderID, refCOGS(f.OrderID),
		st.Accounts.COGS, st.Accounts.Inventory, cost, nil, f.BranchID)
}

// postSimple posts a two-line automated entry Dr debitCode / Cr creditCode under the workspace's default branch.
func (s *service) postSimple(ctx context.Context, tx pgx.Tx, tid, companyID uuid.UUID, journal string, date Date, ref, memo, sourceType string,
	sourceID *uuid.UUID, sourceRef, debitCode, creditCode string, amount int64, contact *uuid.UUID) error {
	return s.postSimpleIn(ctx, tx, tid, companyID, journal, date, ref, memo, sourceType, sourceID, sourceRef, debitCode, creditCode, amount, contact, nil)
}

// postSimpleIn is postSimple reported under branch (nil = the default branch): the order's branch for order
// postings, the operation's for stock moves (beta B1).
func (s *service) postSimpleIn(ctx context.Context, tx pgx.Tx, tid, companyID uuid.UUID, journal string, date Date, ref, memo, sourceType string,
	sourceID *uuid.UUID, sourceRef, debitCode, creditCode string, amount int64, contact, branch *uuid.UUID) error {
	if amount <= 0 {
		return nil
	}
	_, err := s.postTx(ctx, tx, tid, PostInput{CompanyID: companyID, JournalCode: journal, Date: date, Ref: ref, Memo: memo,
		SourceModule: sourceBooks, SourceType: sourceType, SourceID: sourceID, SourceRef: sourceRef, Automated: true, BranchID: branch,
		Lines: []PostLine{{AccountCode: debitCode, Debit: amount, ContactID: contact}, {AccountCode: creditCode, Credit: amount, ContactID: contact}}})
	return err
}

// codRef is the reference of a COD collection: the tracking id qualified by its courier, because tracking ids are
// unique per courier only while inbound references are unique per payment method (cod_courier) — a bare id
// shared by a Pathao and a Steadfast parcel would make the second collection replay the first.
func codRef(f orderFacts) string {
	if f.TrackingID == "" {
		return ""
	}
	if c := strings.ToLower(strings.TrimSpace(f.Courier)); c != "" {
		return c + ":" + f.TrackingID
	}
	return f.TrackingID
}

// collectCODTx records the courier's COD collection: Dr courier receivable / Cr AR, allocated to the invoice.
func (s *service) collectCODTx(ctx context.Context, tx pgx.Tx, tid uuid.UUID, st Settings, f orderFacts, inv Invoice, amount int64) (Payment, error) {
	p, _, err := s.recordPaymentTx(ctx, tx, tid, PaymentInput{Method: MethodCODCourier, AmountMinor: amount, Currency: inv.Currency,
		Date: f.Date, InvoiceID: &inv.ID, OrderID: &f.OrderID, Ref: codRef(f), AccountCode: st.courierAccount(f.Courier),
		Memo:         strings.TrimSpace("COD collected by " + orDefault(f.Courier, "courier") + " for order " + f.Number),
		sourceModule: sourceBooks, sourceRef: refCOD(f.OrderID), automated: true})
	return p, err
}

// orderDispatched handles sales.order.dispatched (D-050 default recognition point).
func (s *service) orderDispatched(ctx context.Context, tx pgx.Tx, tid uuid.UUID, f orderFacts, partner string, eventID *uuid.UUID) error {
	if err := lockOrder(ctx, tx, f.OrderID); err != nil {
		return err
	}
	if _, err := markOrder(ctx, tx, tid, f.OrderID, "dispatched", eventID, f.Date.Time(), s.now()); err != nil {
		return err
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	if st.RevenueRecognition != RecognizeOnDispatch {
		return nil
	}
	_, _, err = s.invoiceOrderTx(ctx, tx, tid, f, partner)
	return err
}

// orderDelivered handles sales.order.delivered: invoice (on_delivery recognition, or catch-up), then the COD
// collection Dr courier receivable / Cr AR (overview §6.3 #3a).
func (s *service) orderDelivered(ctx context.Context, tx pgx.Tx, tid uuid.UUID, f orderFacts, partner string, eventID *uuid.UUID) error {
	if err := lockOrder(ctx, tx, f.OrderID); err != nil {
		return err
	}
	if _, err := markOrder(ctx, tx, tid, f.OrderID, "delivered", eventID, f.Date.Time(), s.now()); err != nil {
		return err
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	if st.RevenueRecognition == RecognizeOnDelivery || st.AutoInvoiceOnDelivery {
		if _, _, err := s.invoiceOrderTx(ctx, tx, tid, f, partner); err != nil {
			return err
		}
	}
	inv, ok, err := orderInvoice(ctx, tx, f.OrderID, true)
	if err != nil || !ok {
		return err
	}
	due := inv.amountDue()
	amount := due
	if f.CODCollectedMinor != nil {
		amount = min(*f.CODCollectedMinor, due)
	} else if !isCOD(f.PaymentMethod) {
		return nil // prepaid remainder stays on AR until the wallet/bank payment is recorded
	}
	if amount <= 0 {
		return nil
	}
	_, err = s.collectCODTx(ctx, tx, tid, st, f, inv, amount)
	return err
}

// orderClosed handles sales.order.refused / sales.order.returned / sales.order.cancelled: unwind the order's
// settlements, credit the invoice (overview §6.3 #3b), restore COGS, book the return fee and apply the advance
// policy (D-051).
func (s *service) orderClosed(ctx context.Context, tx pgx.Tx, tid uuid.UUID, f orderFacts, status string, eventID *uuid.UUID) error {
	if err := lockOrder(ctx, tx, f.OrderID); err != nil {
		return err
	}
	if _, err := markOrder(ctx, tx, tid, f.OrderID, status, eventID, f.Date.Time(), s.now()); err != nil {
		return err
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	reason := orDefault(f.Reason, status)
	if inv, ok, err := orderInvoice(ctx, tx, f.OrderID, true); err != nil {
		return err
	} else if ok && (inv.State == InvPosted || inv.State == InvPartial || inv.State == InvPaid) {
		allocs, err := allocationsOf(ctx, tx, inv.ID, true)
		if err != nil {
			return err
		}
		for _, a := range allocs {
			if a.PaymentID != nil && a.InvoiceID == inv.ID {
				if err := s.unallocateTx(ctx, tx, tid, a.ID, "order "+status, f.Date); err != nil {
					return err
				}
			}
		}
		if p, ok, err := paymentWhere(ctx, tx, true, `p.source_module = $1 AND p.source_ref = $2`, sourceBooks, refCOD(f.OrderID)); err != nil {
			return err
		} else if ok && p.State == "posted" {
			if err := s.cancelPaymentTx(ctx, tx, tid, p.ID, "order "+status, f.Date); err != nil {
				return err
			}
		}
		if _, err := s.creditNoteTx(ctx, tx, tid, inv.ID, "Order "+f.Number+" "+status+": "+reason, refCredit(f.OrderID), f.Date, true); err != nil &&
			!apperr.HasCode(err, "already_credited") {
			return err
		}
	}
	if status != "cancelled" && st.COGSSource != COGSStockMove {
		if id, ok, err := entryIDBySource(ctx, tx, sourceBooks, refCOGS(f.OrderID)); err != nil {
			return err
		} else if ok {
			if _, done, err := entryIDBySource(ctx, tx, sourceBooks, refCOGSReturn(f.OrderID)); err != nil {
				return err
			} else if !done {
				if _, err := s.reverseTx(ctx, tx, tid, id, ReverseInput{Reason: "goods returning: order " + status, allowDocuments: true,
					sourceRef: refCOGSReturn(f.OrderID), Date: f.Date, automated: true}); err != nil && !errors.Is(err, ErrAlreadyReversed) && !apperr.HasCode(err, ErrAlreadyReversed.Code) {
					return err
				}
			}
		}
	}
	if f.ReturnFeeMinor > 0 {
		if err := s.bookReturnFee(ctx, tx, tid, st, f.OrderID, f.Number, f.Courier, f.ReturnFeeMinor, f.Date, f.BranchID); err != nil {
			return err
		}
	}
	policy := st.AdvanceOnRefusal
	if status == "cancelled" {
		policy = st.AdvanceOnCancel
	}
	return s.applyAdvancePolicy(ctx, tx, tid, st, f.OrderID, policy, "order "+f.Number+" "+status, f.Date)
}

// bookReturnFee posts the courier return charge: Dr RTO losses / Cr courier receivable (netted from the next
// payout) or courier payable (setting return_fee_credit). Shared key with shield.parcel.returned.
func (s *service) bookReturnFee(ctx context.Context, tx pgx.Tx, tid uuid.UUID, st Settings, orderID uuid.UUID, number, courier string,
	amount int64, date Date, branch *uuid.UUID) error {
	c, err := s.company(ctx, tx, tid, uuid.Nil)
	if err != nil {
		return err
	}
	credit := st.courierAccount(courier)
	if st.ReturnFeeCredit == ReturnFeeCourierPayable {
		credit = st.Accounts.CourierPayable
	}
	return s.postSimpleIn(ctx, tx, tid, c.ID, "COD", date, number, "Courier return charge for order "+number, "return_fee", &orderID,
		refReturnFee(orderID), st.Accounts.RTOLoss, credit, amount, nil, branch)
}

// applyAdvancePolicy forfeits (retain) the unapplied customer advances of an order, or keeps them as a
// liability until the wallet refund arrives (refund).
func (s *service) applyAdvancePolicy(ctx context.Context, tx pgx.Tx, tid uuid.UUID, st Settings, orderID uuid.UUID, policy, reason string, date Date) error {
	if policy != AdvanceRetain {
		return nil
	}
	pays, err := orderPayments(ctx, tx, orderID)
	if err != nil {
		return err
	}
	c, err := s.company(ctx, tx, tid, uuid.Nil)
	if err != nil {
		return err
	}
	adv, err := accountByCode(ctx, tx, c.ID, st.Accounts.CustomerAdvances)
	if err != nil {
		return err
	}
	for _, p := range pays {
		if p.SourceModule == sourcePayments && (p.SourceRef == nil || !strings.HasSuffix(*p.SourceRef, ":advance")) {
			continue // an online order prepayment is the customer's money for the goods, not an advance fee (refunded, never forfeited)
		}
		if p.CounterpartAccountID == adv.ID && p.unapplied() > 0 {
			if err := s.forfeitTx(ctx, tx, tid, p, p.unapplied(), reason, date); err != nil {
				return err
			}
		}
	}
	return nil
}

// --- settlements ---------------------------------------------------------------------------------------------

// SettlementSplit is the posting of one parcel in a courier payout.
type SettlementSplit struct {
	DeliveryExpense int64 // Dr 6110
	CODCharge       int64 // Dr 6115
	ReturnFeeUsed   int64 // Dr the account the return fee was credited to (already expensed as RTO loss)
	ReceivableCr    int64 // Cr courier receivable (COD collected)
	NetDr           int64 // Dr settlement clearing (payout > 0)
	NetCr           int64 // Cr settlement clearing (payout < 0: the courier kept more than it collected)
}

// SplitSettlement computes the settlement posting of a parcel: cod collected, the courier's fees and the return
// fee already booked for it (shield.parcel.returned). Fees up to the booked return fee were expensed already,
// so they only clear the netted amount; the rest are delivery / COD-charge expenses. The split always balances:
// DeliveryExpense + CODCharge + ReturnFeeUsed + NetDr = ReceivableCr + NetCr.
func SplitSettlement(cod, deliveryFee, codFee, bookedReturnFee int64) SettlementSplit {
	var sp SettlementSplit
	fees := deliveryFee + codFee
	used := min(max(bookedReturnFee, 0), fees)
	fromDelivery := min(used, deliveryFee)
	sp.DeliveryExpense = deliveryFee - fromDelivery
	sp.CODCharge = codFee - (used - fromDelivery)
	sp.ReturnFeeUsed = used
	sp.ReceivableCr = cod
	if net := cod - fees; net >= 0 {
		sp.NetDr = net
	} else {
		sp.NetCr = -net
	}
	return sp
}

// settleParcel posts a parcel included in a courier payout (overview §6.3 #4a).
func (s *service) settleParcel(ctx context.Context, tx pgx.Tx, tid uuid.UUID, p parcelSettled) error {
	st, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	c, err := s.company(ctx, tx, tid, uuid.Nil)
	if err != nil {
		return err
	}
	ref := "parcel:" + p.ParcelID.String() + ":settled"
	if _, ok, err := entryIDBySource(ctx, tx, sourceBooks, ref); err != nil || ok {
		return err
	}
	var booked int64
	bookedAcct := ""
	if p.OrderID != nil {
		if id, ok, err := entryIDBySource(ctx, tx, sourceBooks, refReturnFee(*p.OrderID)); err != nil {
			return err
		} else if ok {
			e, err := entryByID(ctx, tx, id, false)
			if err != nil {
				return err
			}
			if e.State == "posted" {
				booked = e.TotalMinor
				lines, err := entryLines(ctx, tx, id)
				if err != nil {
					return err
				}
				for _, l := range lines[id] {
					if l.CreditMinor > 0 {
						bookedAcct = l.AccountCode
					}
				}
			}
		}
	}
	sp := SplitSettlement(p.CODAmountMinor, p.DeliveryFeeMinor, p.CODFeeMinor, booked)
	recv := st.courierAccount(p.Courier)
	var lines []PostLine
	add := func(code string, dr, cr int64, desc string) {
		if dr > 0 || cr > 0 {
			lines = append(lines, PostLine{AccountCode: code, Debit: dr, Credit: cr, Description: desc})
		}
	}
	add(st.CourierSettlementAccountCode, sp.NetDr, 0, "payout "+p.BankRef)
	add(st.Accounts.DeliveryExpense, sp.DeliveryExpense, 0, "delivery fee")
	add(st.Accounts.CODCharge, sp.CODCharge, 0, "COD charge")
	if sp.ReturnFeeUsed > 0 {
		add(orDefault(bookedAcct, recv), sp.ReturnFeeUsed, 0, "return charge deducted")
	}
	add(recv, 0, sp.ReceivableCr, "COD collected")
	add(st.CourierSettlementAccountCode, 0, sp.NetCr, "payout "+p.BankRef)
	if len(lines) < 2 {
		return nil // nothing moved (zero parcel)
	}
	date := DateOf(p.SettledAt)
	if p.SettledAt.IsZero() {
		date = s.today()
	}
	_, err = s.postTx(ctx, tx, tid, PostInput{CompanyID: c.ID, JournalCode: "COD", Date: date, Ref: p.TrackingOrRef(),
		Memo:         fmt.Sprintf("%s payout %s · parcel %s", orDefault(p.Courier, "courier"), p.SettlementID, p.TrackingOrRef()),
		SourceModule: sourceBooks, SourceType: "settlement", SourceID: &p.ParcelID, SourceRef: ref, Currency: p.Currency,
		Lines: lines, Automated: true})
	return err
}

// parcelSettled is the shield.parcel.settled payload (catalog §3.8).
type parcelSettled struct {
	SettlementID     string     `json:"settlement_id"`
	ParcelID         uuid.UUID  `json:"parcel_id"`
	OrderID          *uuid.UUID `json:"order_id"`
	Courier          string     `json:"courier"`
	TrackingID       string     `json:"tracking_id"`
	Currency         string     `json:"currency"`
	CODAmountMinor   int64      `json:"cod_amount_minor"`
	DeliveryFeeMinor int64      `json:"delivery_fee_minor"`
	CODFeeMinor      int64      `json:"cod_fee_minor"`
	NetMinor         int64      `json:"net_minor"`
	SettledAt        time.Time  `json:"settled_at"`
	BankRef          string     `json:"bank_ref"`
}

// TrackingOrRef is a human reference for the parcel.
func (p parcelSettled) TrackingOrRef() string {
	return orDefault(p.TrackingID, p.ParcelID.String())
}
