package books

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// subscriptions are books' event consumers (event catalog §4; durable consumer "books__<name>"). Every handler
// is idempotent through the (source_module, source_ref) unique keys of the documents/entries it creates, and
// commutative through books.order_marks (a refusal seen before the dispatch blocks the late invoice).
func (m *Module) subscriptions() []events.Subscription {
	s := m.svc
	return []events.Subscription{
		{Name: "invoice_on_dispatch", Types: []string{EvOrderDispatched}, Handler: s.onOrderDispatched},
		{Name: "cod_collected", Types: []string{EvOrderDelivered}, Handler: s.onOrderDelivered},
		{Name: "credit_on_refusal", Types: []string{EvOrderRefused, EvOrderReturned}, Handler: s.onOrderRefused},
		{Name: "advance_on_cancel", Types: []string{EvOrderCancelled}, Handler: s.onOrderCancelled},
		{Name: "credit_on_return", Types: []string{EvReturnRefunded}, Handler: s.onReturnRefunded},
		{Name: "cogs_on_stock_move", Types: []string{EvStockMoveDone}, Handler: s.onStockMove},
		{Name: "goods_received", Types: []string{EvPurchaseReceived}, Handler: s.onPurchaseReceived},
		{Name: "advance_received", Types: []string{EvAdvancePaid}, Handler: s.onAdvancePaid},
		{Name: "advance_refunded", Types: []string{EvAdvanceRefunded}, Handler: s.onAdvanceRefunded},
		{Name: "advance_allocated", Types: []string{EvAdvanceAllocated}, Handler: s.onAdvanceAllocated},
		{Name: "return_fee", Types: []string{EvParcelReturned}, Handler: s.onParcelReturned},
		{Name: "settle_parcel", Types: []string{EvParcelSettled}, Handler: s.onParcelSettled},
		{Name: "seed_chart_of_accounts", Types: []string{EvCompanyCreated}, Handler: s.onCompanyCreated},
		{Name: "online_payments", Types: paymentsEvents, Handler: s.onPaymentsEvent},
	}
}

// handle runs fn in one tenant transaction. Deterministic validation failures (unbalanced, locked period,
// missing account, bad payload) are recorded as books.posting.rejected and dead-lettered at once (replay from
// ops after fixing the cause); anything else is retried with backoff.
func (s *service) handle(ctx context.Context, e events.Event, sourceRef string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	err := s.tx(ctx, e.TenantID, fn)
	if err == nil {
		return nil
	}
	if _, ok := rejectionReason(err); ok {
		s.recordRejection(ctx, e.TenantID, orDefault(e.Source, strings.SplitN(e.Type, ".", 2)[0]), sourceRef, err)
		return events.Permanent(err)
	}
	return err
}

func decode(e events.Event, dst any) error {
	if err := e.Decode(dst); err != nil {
		return events.Permanent(fmt.Errorf("books: decode %s: %w", e.Type, err))
	}
	return nil
}

func (s *service) orderFactsOf(e events.Event) (orderFacts, error) {
	var p salesOrderPayload
	if err := decode(e, &p); err != nil {
		return orderFacts{}, err
	}
	if p.OrderID == uuid.Nil {
		return orderFacts{}, events.Permanent(fmt.Errorf("books: %s without order_id", e.Type))
	}
	at := e.OccurredAt
	if at.IsZero() {
		at = s.now()
	}
	return p.facts(at), nil
}

func (s *service) onOrderDispatched(ctx context.Context, e events.Event) error {
	f, err := s.orderFactsOf(e)
	if err != nil {
		return err
	}
	partner := s.partnerName(ctx, e.TenantID, f.ContactID)
	return s.handle(ctx, e, refInvoice(f.OrderID), func(ctx context.Context, tx pgx.Tx) error {
		return s.orderDispatched(ctx, tx, e.TenantID, f, partner, &e.ID)
	})
}

func (s *service) onOrderDelivered(ctx context.Context, e events.Event) error {
	f, err := s.orderFactsOf(e)
	if err != nil {
		return err
	}
	partner := s.partnerName(ctx, e.TenantID, f.ContactID)
	return s.handle(ctx, e, refCOD(f.OrderID), func(ctx context.Context, tx pgx.Tx) error {
		return s.orderDelivered(ctx, tx, e.TenantID, f, partner, &e.ID)
	})
}

func (s *service) onOrderRefused(ctx context.Context, e events.Event) error {
	f, err := s.orderFactsOf(e)
	if err != nil {
		return err
	}
	status := "refused"
	if e.Type == EvOrderReturned {
		status = "returned"
	}
	return s.handle(ctx, e, refCredit(f.OrderID), func(ctx context.Context, tx pgx.Tx) error {
		return s.orderClosed(ctx, tx, e.TenantID, f, status, &e.ID)
	})
}

func (s *service) onOrderCancelled(ctx context.Context, e events.Event) error {
	f, err := s.orderFactsOf(e)
	if err != nil {
		return err
	}
	return s.handle(ctx, e, "order:"+f.OrderID.String()+":cancel", func(ctx context.Context, tx pgx.Tx) error {
		return s.orderClosed(ctx, tx, e.TenantID, f, "cancelled", &e.ID)
	})
}

// stockMovePayload is stock.move.completed (catalog §3.4).
type stockMovePayload struct {
	MoveID      uuid.UUID  `json:"move_id"`
	OperationID uuid.UUID  `json:"operation_id"`
	Kind        string     `json:"kind"`
	Ref         string     `json:"ref"`
	OrderID     *uuid.UUID `json:"order_id"`
	BranchID    *uuid.UUID `json:"branch_id"` // the operation's branch (beta B1); absent on events older than it
	Lines       []struct {
		ProductID     uuid.UUID `json:"product_id"`
		Qty           qty.Qty   `json:"qty"`
		UnitCostMinor int64     `json:"unit_cost_minor"`
		LineCostMinor *int64    `json:"line_cost_minor"`
	} `json:"lines"`
	TotalCostMinor *int64     `json:"total_cost_minor"`
	Currency       string     `json:"currency"`
	DoneAt         *time.Time `json:"done_at"`
}

func (p stockMovePayload) total() (int64, error) {
	if p.TotalCostMinor != nil {
		return *p.TotalCostMinor, nil
	}
	var t int64
	for _, l := range p.Lines {
		if l.LineCostMinor != nil {
			t += *l.LineCostMinor
			continue
		}
		c, err := MulDiv(l.UnitCostMinor, l.Qty.Raw(), qty.Scale)
		if err != nil {
			return 0, err
		}
		t += c
	}
	return t, nil
}

func (s *service) onStockMove(ctx context.Context, e events.Event) error {
	var p stockMovePayload
	if err := decode(e, &p); err != nil {
		return err
	}
	id := p.MoveID
	if id == uuid.Nil {
		id = p.OperationID
	}
	if id == uuid.Nil {
		id = e.ID
	}
	total, err := p.total()
	if err != nil {
		return events.Permanent(err)
	}
	if total == 0 {
		return nil
	}
	date := DateOf(e.OccurredAt)
	if p.DoneAt != nil {
		date = DateOf(*p.DoneAt)
	}
	ref := "move:" + id.String()
	return s.handle(ctx, e, ref, func(ctx context.Context, tx pgx.Tx) error {
		st, err := s.settings(ctx, e.TenantID)
		if err != nil {
			return err
		}
		c, err := s.company(ctx, tx, e.TenantID, uuid.Nil)
		if err != nil {
			return err
		}
		if p.OrderID != nil { // shares the order's COGS keys with the order handlers
			if err := lockOrder(ctx, tx, *p.OrderID); err != nil {
				return err
			}
		}
		a := st.Accounts
		amount := total
		if amount < 0 {
			amount = -amount
		}
		switch strings.ToLower(p.Kind) {
		case "outgoing":
			if st.COGSSource == COGSOrder {
				return nil
			}
			key, src := ref+":cogs", &id
			if p.OrderID != nil {
				// The order handler posts the same entry (shared key) with source_id = the order; whichever event
				// arrives first must leave the same source_id, or GET /entries?source_id=<order> misses the COGS
				// depending on event timing (found by the E2E suite).
				key, src = refCOGS(*p.OrderID), p.OrderID
			}
			return s.postSimpleIn(ctx, tx, e.TenantID, c.ID, "MISC", date, p.Ref, "COGS for "+orDefault(p.Ref, "stock move"), "cogs",
				src, key, a.COGS, a.Inventory, amount, nil, p.BranchID)
		case "return":
			if st.COGSSource == COGSOrder {
				return nil
			}
			key, src := ref+":return", &id
			// a courier return (refusal / RTO) books back the whole shipment under the reservation ref "order:<id>"
			// and shares its key with books' own refusal handler; a customer RMA ("order:<id>:rma:<return>") is one
			// partial return among several and keeps its own per-move key.
			if p.OrderID != nil && (p.Ref == "" || p.Ref == "order:"+p.OrderID.String()) {
				key, src = refCOGSReturn(*p.OrderID), p.OrderID
				if _, done, err := entryIDBySource(ctx, tx, sourceBooks, key); err != nil || done {
					return err
				}
			}
			return s.postSimpleIn(ctx, tx, e.TenantID, c.ID, "MISC", date, p.Ref, "Goods returned to stock "+p.Ref, "cogs", src, key,
				a.Inventory, a.COGS, amount, nil, p.BranchID)
		case "write_off":
			return s.postSimpleIn(ctx, tx, e.TenantID, c.ID, "MISC", date, p.Ref, "Inventory write-off "+p.Ref, "inventory_adjustment",
				&id, ref, a.InventoryWriteoff, a.Inventory, amount, nil, p.BranchID)
		case "adjustment":
			loss := total < 0
			for _, l := range p.Lines {
				if l.Qty < 0 {
					loss = true
				}
			}
			if loss {
				return s.postSimpleIn(ctx, tx, e.TenantID, c.ID, "MISC", date, p.Ref, "Inventory adjustment (loss) "+p.Ref,
					"inventory_adjustment", &id, ref, a.InventoryWriteoff, a.Inventory, amount, nil, p.BranchID)
			}
			return s.postSimpleIn(ctx, tx, e.TenantID, c.ID, "MISC", date, p.Ref, "Inventory adjustment (gain) "+p.Ref,
				"inventory_adjustment", &id, ref, a.Inventory, a.InventoryWriteoff, amount, nil, p.BranchID)
		}
		return nil // receipt (valued by stock.purchase_order.received) and transfer (same account) post nothing
	})
}

// purchaseReceived is stock.purchase_order.received (catalog §3.4).
type purchaseReceived struct {
	POID       uuid.UUID  `json:"po_id"`
	PONumber   string     `json:"po_number"`
	Number     string     `json:"number"`
	ReceiptID  *uuid.UUID `json:"receipt_id"`
	SupplierID *uuid.UUID `json:"supplier_id"`
	Supplier   string     `json:"supplier_name"`
	Lines      []struct {
		ProductID     uuid.UUID `json:"product_id"`
		SKU           string    `json:"sku"`
		Qty           qty.Qty   `json:"qty"`
		UnitCostMinor int64     `json:"unit_cost_minor"`
	} `json:"lines"`
	TotalMinor int64      `json:"total_minor"`
	Currency   string     `json:"currency"`
	ReceivedAt *time.Time `json:"received_at"`
}

// onPurchaseReceived values a goods receipt: Dr Inventory / Cr GRNI plus a draft vendor bill (grni_draft_bill),
// or a posted vendor bill Dr Inventory / Cr AP (post_bill).
func (s *service) onPurchaseReceived(ctx context.Context, e events.Event) error {
	var p purchaseReceived
	if err := decode(e, &p); err != nil {
		return err
	}
	if p.POID == uuid.Nil || len(p.Lines) == 0 {
		return events.Permanent(fmt.Errorf("books: %s without po_id or lines", e.Type))
	}
	rid := e.ID
	if p.ReceiptID != nil {
		rid = *p.ReceiptID
	}
	key := "po:" + p.POID.String() + ":receipt:" + rid.String()
	number := orDefault(p.PONumber, p.Number)
	date := DateOf(e.OccurredAt)
	if p.ReceivedAt != nil {
		date = DateOf(*p.ReceivedAt)
	}
	return s.handle(ctx, e, key, func(ctx context.Context, tx pgx.Tx) error {
		st, err := s.settings(ctx, e.TenantID)
		if err != nil {
			return err
		}
		post := st.PurchaseReceiptMode == ReceiptPostBill
		account := st.Accounts.GRNI
		if post {
			account = st.Accounts.Inventory
		}
		none := ""
		in := InvoiceInput{Kind: KindInInvoice, SupplierID: p.SupplierID, PartnerName: orDefault(p.Supplier, "Supplier (PO "+number+")"),
			IssueDate: date, Currency: p.Currency, Ref: number, Notes: "Goods received on purchase order " + number, Post: post,
			sourceModule: "stock", sourceRef: key, automated: true}
		for _, l := range p.Lines {
			if l.Qty <= 0 {
				continue
			}
			pid := l.ProductID
			in.Lines = append(in.Lines, InvoiceLineInput{Kind: "product", ProductID: &pid, SKU: l.SKU, Description: orDefault(l.SKU, "PO line"),
				Qty: l.Qty, UnitPriceMinor: l.UnitCostMinor, AccountCode: account, TaxCode: &none})
		}
		bill, existing, err := s.createInvoiceTx(ctx, tx, e.TenantID, in)
		if err != nil || existing || post {
			return err
		}
		return s.postSimple(ctx, tx, e.TenantID, bill.CompanyID, "PUR", date, number, "Goods received, not invoiced · PO "+number,
			"purchase_receipt", &p.POID, key, st.Accounts.Inventory, st.Accounts.GRNI, bill.SubtotalMinor, p.SupplierID)
	})
}

// advancePaid is shield.advance_fee.paid / refunded (catalog §3.8; rail, payment_attempt_id additive 2026-12-02).
type advancePaid struct {
	AdvanceFeeID     uuid.UUID  `json:"advance_fee_id"`
	OrderID          *uuid.UUID `json:"order_id"`
	AmountMinor      int64      `json:"amount_minor"`
	Currency         string     `json:"currency"`
	WalletProvider   string     `json:"wallet_provider"`
	TrxID            string     `json:"trx_id"`
	PaidAt           *time.Time `json:"paid_at"`
	RefundRef        string     `json:"refund_ref"`
	Rail             string     `json:"rail"`
	PaymentAttemptID *uuid.UUID `json:"payment_attempt_id"`
	Unallocated      bool       `json:"unallocated"` // paid: a late, duplicate or mismatching advance shield holds to refund
	// refunded: a refund the merchant made outside Owletly and recorded in shield (BUG-1021): no money moved through
	// Owletly, the merchant records it in Books
	RecordedOutside bool `json:"recorded_outside"`
}

func refAdvance(id uuid.UUID) string { return "advance:" + id.String() }

// viaPayments reports an advance fee shield collected through the payments integration (ADR-0021 step 4).
//
// EXACTLY-ONCE (decision 2026-12-02): books posts an advance fee collected through payments from
// payments.payment.captured / payments.payment.refunded ONLY (payments_events.go: Dr <provider> clearing / Cr
// customer advances, source ref "attempt:<id>:captured:advance", so the D-051 advance policy applies) — the money
// event of the module that verified the money, with the provider's fee, settlement and disputes on the same
// attempt. shield.advance_fee.paid / refunded of such an advance (rail "payments", with payment_attempt_id) is
// ignored here; only the deprecated wallet-kind advances (rail "wallet", or no rail: events before 2026-12-02) are
// still posted from the shield events. Each advance therefore has exactly one posting path, whatever is redelivered.
func (p advancePaid) viaPayments() bool { return p.Rail == "payments" || p.PaymentAttemptID != nil }

// onAdvancePaid books a paid advance fee: Dr wallet / Cr customer advances (or AR when the order is invoiced).
// Deprecated wallet-kind advances only (see viaPayments). An unallocated one (late, duplicate, mismatching) is held
// to refund on either rail: it stays a customer advance (holds.go, BUG-1009).
func (s *service) onAdvancePaid(ctx context.Context, e events.Event) error {
	var p advancePaid
	if err := decode(e, &p); err != nil {
		return err
	}
	if p.viaPayments() {
		if !p.Unallocated || p.OrderID == nil || p.PaymentAttemptID == nil {
			return nil // posted from payments.payment.captured (exactly once)
		}
		ref := p.holdRef() // the capture, booked from payments.payment.captured before or after, is held
		return s.handle(ctx, e, "hold:"+ref, func(ctx context.Context, tx pgx.Tx) error {
			return s.holdTx(ctx, tx, e.TenantID, ref, p.OrderID, DateOf(e.OccurredAt))
		})
	}
	if p.AdvanceFeeID == uuid.Nil || p.AmountMinor <= 0 {
		return events.Permanent(fmt.Errorf("books: %s without advance_fee_id or amount", e.Type))
	}
	date := DateOf(e.OccurredAt)
	if p.PaidAt != nil {
		date = DateOf(*p.PaidAt)
	}
	method := NormalizeMethod(p.WalletProvider)
	if method == "" {
		method = MethodBkash
	}
	return s.handle(ctx, e, refAdvance(p.AdvanceFeeID), func(ctx context.Context, tx pgx.Tx) error {
		if p.Unallocated {
			if err := s.holdTx(ctx, tx, e.TenantID, p.holdRef(), p.OrderID, date); err != nil {
				return err
			}
		}
		held, err := isHeld(ctx, tx, p.holdRef()) // false once released (a reinstatement seen first)
		if err != nil {
			return err
		}
		_, _, err = s.recordPaymentTx(ctx, tx, e.TenantID, PaymentInput{Method: method, AmountMinor: p.AmountMinor, Currency: p.Currency,
			Date: date, OrderID: p.OrderID, Ref: p.TrxID, Memo: "Advance fee " + p.TrxID, sourceModule: "shield",
			sourceRef: refAdvance(p.AdvanceFeeID), automated: true, heldForRefund: held})
		return err
	})
}

// onAdvanceRefunded pays a customer advance back to the wallet (Dr customer advances / Cr wallet). Deprecated
// wallet-kind advances only: a refund of an advance collected through payments is posted from
// payments.payment.refunded (see viaPayments).
func (s *service) onAdvanceRefunded(ctx context.Context, e events.Event) error {
	var p advancePaid
	if err := decode(e, &p); err != nil {
		return err
	}
	if p.viaPayments() {
		return nil // posted from payments.payment.refunded (exactly once)
	}
	if p.RecordedOutside {
		// refunded from the merchant's own wallet account (what the wallet rail left after its one refund): recorded
		// in Books by the merchant, as shield tells them; booking it here too would pay it back twice (BUG-1021)
		return nil
	}
	if p.AdvanceFeeID == uuid.Nil || p.AmountMinor <= 0 {
		return events.Permanent(fmt.Errorf("books: %s without advance_fee_id or amount", e.Type))
	}
	return s.handle(ctx, e, refAdvance(p.AdvanceFeeID)+":refund", func(ctx context.Context, tx pgx.Tx) error {
		if _, ok, err := paymentWhere(ctx, tx, false, `p.source_module = 'books' AND p.source_ref = $1`, refAdvance(p.AdvanceFeeID)+":refund"); err != nil || ok {
			return err
		}
		orig, ok, err := paymentWhere(ctx, tx, true, `p.source_module = 'shield' AND p.source_ref = $1`, refAdvance(p.AdvanceFeeID))
		if err != nil {
			return err
		}
		if !ok { // the paid event has not been processed yet: retry later (commutative handling)
			return fmt.Errorf("books: advance %s not recorded yet", p.AdvanceFeeID)
		}
		_, err = s.refundTx(ctx, tx, e.TenantID, orig.ID, p.AmountMinor, orDefault(p.RefundRef, "refund-"+p.TrxID), DateOf(e.OccurredAt),
			refAdvance(p.AdvanceFeeID)+":refund", "advance fee refunded", true)
		return err
	})
}

// parcelReturned is shield.parcel.returned (catalog §3.8).
type parcelReturned struct {
	ParcelID       uuid.UUID  `json:"parcel_id"`
	OrderID        *uuid.UUID `json:"order_id"`
	Courier        string     `json:"courier"`
	TrackingID     string     `json:"tracking_id"`
	ReturnFeeMinor int64      `json:"return_fee_minor"`
	Currency       string     `json:"currency"`
	ReturnedAt     *time.Time `json:"returned_at"`
}

func (s *service) onParcelReturned(ctx context.Context, e events.Event) error {
	var p parcelReturned
	if err := decode(e, &p); err != nil {
		return err
	}
	if p.ReturnFeeMinor <= 0 {
		return nil
	}
	orderID := p.ParcelID
	if p.OrderID != nil {
		orderID = *p.OrderID
	}
	date := DateOf(e.OccurredAt)
	if p.ReturnedAt != nil {
		date = DateOf(*p.ReturnedAt)
	}
	return s.handle(ctx, e, refReturnFee(orderID), func(ctx context.Context, tx pgx.Tx) error {
		st, err := s.settings(ctx, e.TenantID)
		if err != nil {
			return err
		}
		// Label the entry like the order handler does (shared key; whichever event comes first posts it): the
		// order number from the order's invoice, else the courier's tracking id — never the bare parcel uuid
		// prefix ("Courier return charge for order parcel 01a230f3", E2E suite). The invoice also names the
		// order's branch, so the fee lands in the same branch P&L whichever event posts it (the parcel event
		// carries none); without an invoice the default branch, like every other posting that has no branch.
		label := "parcel " + p.ParcelID.String()[:8]
		if p.TrackingID != "" {
			label = p.Courier + " " + p.TrackingID
		}
		var branch *uuid.UUID
		if p.OrderID != nil {
			if inv, ok, err := orderInvoice(ctx, tx, *p.OrderID, false); err == nil && ok {
				if inv.OrderNumber != "" {
					label = inv.OrderNumber
				}
				b := inv.BranchID
				branch = &b
			}
		}
		return s.bookReturnFee(ctx, tx, e.TenantID, st, orderID, label, p.Courier, p.ReturnFeeMinor, date, branch)
	})
}

func (s *service) onParcelSettled(ctx context.Context, e events.Event) error {
	var p parcelSettled
	if err := decode(e, &p); err != nil {
		return err
	}
	if p.ParcelID == uuid.Nil {
		return events.Permanent(fmt.Errorf("books: %s without parcel_id", e.Type))
	}
	return s.handle(ctx, e, "parcel:"+p.ParcelID.String()+":settled", func(ctx context.Context, tx pgx.Tx) error {
		return s.settleParcel(ctx, tx, e.TenantID, p)
	})
}

// onCompanyCreated provisions the books company, chart of accounts, taxes and journals from the country pack.
// v0.1 keeps one default company per tenant: when books already auto-provisioned it, the identity name is kept.
func (s *service) onCompanyCreated(ctx context.Context, e events.Event) error {
	var p struct {
		CompanyID uuid.UUID `json:"company_id"`
		Name      string    `json:"name"`
		Currency  string    `json:"currency"`
	}
	if err := decode(e, &p); err != nil {
		return err
	}
	return s.handle(ctx, e, "company:"+p.CompanyID.String(), func(ctx context.Context, tx pgx.Tx) error {
		st, err := s.settings(ctx, e.TenantID)
		if err != nil {
			return err
		}
		if !st.AutoProvisionChart {
			return nil
		}
		if c, err := defaultCompany(ctx, tx); err == nil {
			if p.Name != "" && c.Name != p.Name {
				_, err = tx.Exec(ctx, `UPDATE books.companies SET name = $2, updated_at = $3 WHERE id = $1`, c.ID, truncate(p.Name, 200), s.now())
			}
			return err
		} else if !isNoRows(err) {
			return err
		}
		if cur := strings.ToUpper(strings.TrimSpace(p.Currency)); currencyRe.MatchString(cur) {
			st.BaseCurrency, st.baseCurrencySet = cur, true
		}
		_, err = s.provision(ctx, tx, e.TenantID, p.CompanyID, orDefault(p.Name, "Main company"), st)
		return err
	})
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) || apperr.IsNotFound(err) }
