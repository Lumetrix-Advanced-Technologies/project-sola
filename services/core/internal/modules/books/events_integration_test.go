package books

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// orderEvent builds a sales.order.<status> payload (event catalog §3.5): 2 hoodies at ৳1,250 VAT-inclusive
// (15 %), unit cost ৳520, delivery ৳70 → total ৳2,570.
func orderEvent(orderID, contactID uuid.UUID, number string, extra map[string]any) map[string]any {
	productID := uuid.NewSHA1(uuid.NameSpaceOID, []byte("DT-HOOD-001-M"))
	p := map[string]any{
		"order_id": orderID, "number": number, "contact_id": contactID, "currency": "BDT", "vat_inclusive": true,
		"payment_method": "cod", "tax_minor": 32609, "delivery_charge_minor": 7000, "total_minor": 257000,
		"courier": "steadfast", "tracking_id": "SF-" + number,
		"lines": []map[string]any{{"product_id": productID, "sku": "DT-HOOD-001-M", "name": "Fleece hoodie", "qty": "2",
			"unit_price_minor": 125000, "unit_cost_minor": 52000, "discount_minor": 0, "order_discount_minor": 0,
			"tax_rule_code": "VAT15", "tax_rate_bp": 1500, "tax_minor": 32609, "line_total_minor": 217391}},
		"taxes": []map[string]any{{"code": "VAT15", "rate_bp": 1500, "base_minor": 217391, "tax_minor": 32609}},
	}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func (e *testEnv) drain(t *testing.T) {
	t.Helper()
	for i := 0; i < 5; i++ {
		if e.Drain(t) == 0 {
			return
		}
	}
}

func (e *testEnv) orderInvoice(t *testing.T, orderID uuid.UUID) (Invoice, bool) {
	t.Helper()
	var v Invoice
	var ok bool
	must.NoErr(t, e.s.readTx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		v, ok, err = orderInvoice(ctx, tx, orderID, false)
		return err
	}))
	return v, ok
}

func TestOrderLifecycleOnDispatch(t *testing.T) {
	e := newTestEnv(t)
	order, contact := uuid.New(), uuid.New()
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)

	// D-051: an advance fee paid by bKash before dispatch is a liability …
	advID := uuid.New()
	e.publish(t, EvAdvancePaid, day, map[string]any{"advance_fee_id": advID, "order_id": order, "amount_minor": 7000, "currency": "BDT",
		"wallet_provider": "bkash", "trx_id": "BKADV1", "paid_at": day})
	e.drain(t)
	if e.balance(t, "2310", Date{}) != 7000 || e.balance(t, "1150", Date{}) != 7000 {
		t.Fatalf("advance: 2310 = %d, 1150 = %d", e.balance(t, "2310", Date{}), e.balance(t, "1150", Date{}))
	}

	// … dispatch recognises revenue (D-050), applies the advance and books COGS from the order unit costs
	e.publish(t, EvOrderDispatched, day.Add(24*time.Hour), orderEvent(order, contact, "SO-1", map[string]any{"dispatched_at": day.Add(24 * time.Hour)}))
	e.drain(t)
	inv, ok := e.orderInvoice(t, order)
	if !ok || inv.State != InvPartial || inv.TotalMinor != 257000 || inv.AmountDueMinor != 250000 || inv.IssueDate.String() != "2026-11-11" {
		t.Fatalf("dispatch invoice %+v (found %v)", inv, ok)
	}
	am := e.entryAmounts(t, *inv.EntryID)
	if am["1120"] != 257000 || am["4100"] != -217391 || am["2210"] != -32609 || am["4150"] != -7000 {
		t.Fatalf("invoice entry %v", am)
	}
	if e.balance(t, "5100", Date{}) != 104000 || e.balance(t, "1140", Date{}) != -104000 {
		t.Fatal("COGS not booked from order unit costs")
	}
	if e.balance(t, "2310", Date{}) != 0 {
		t.Fatal("advance not applied to the invoice")
	}
	if e.outbox(t, EventInvoiceIssued) != 1 {
		t.Fatal("books.invoice.issued not published")
	}

	// replayed dispatch (new event id, same order) changes nothing
	before := e.count(t, `SELECT count(*) FROM books.journal_entries`)
	e.publish(t, EvOrderDispatched, day.Add(25*time.Hour), orderEvent(order, contact, "SO-1", nil))
	e.drain(t)
	if after := e.count(t, `SELECT count(*) FROM books.journal_entries`); after != before {
		t.Fatalf("replayed dispatch posted %d more entries", after-before)
	}

	// delivery: the courier collected the COD remainder → courier receivable
	e.publish(t, EvOrderDelivered, day.Add(48*time.Hour), orderEvent(order, contact, "SO-1",
		map[string]any{"delivered_at": day.Add(48 * time.Hour), "cod_collected_minor": 250000}))
	e.drain(t)
	inv, _ = e.orderInvoice(t, order)
	if inv.State != InvPaid || inv.AmountDueMinor != 0 {
		t.Fatalf("after delivery %+v", inv)
	}
	if e.balance(t, "1131", Date{}) != 250000 || e.balance(t, "1120", Date{}) != 0 {
		t.Fatalf("courier receivable %d AR %d", e.balance(t, "1131", Date{}), e.balance(t, "1120", Date{}))
	}
	if e.outbox(t, EventInvoicePaid) != 1 {
		t.Fatal("books.invoice.paid not published")
	}

	// courier payout: delivery fee ৳60 + COD charge 1 % → expenses; the net goes to the payout clearing account
	parcel := uuid.New()
	e.publish(t, EvParcelSettled, day.Add(96*time.Hour), map[string]any{"settlement_id": "SF-PAY-77", "parcel_id": parcel, "order_id": order,
		"courier": "steadfast", "tracking_id": "SF-SO-1", "currency": "BDT", "cod_amount_minor": 250000, "delivery_fee_minor": 6000,
		"cod_fee_minor": 2500, "net_minor": 241500, "settled_at": day.Add(96 * time.Hour), "bank_ref": "SFB-1"})
	e.drain(t)
	if e.balance(t, "1131", Date{}) != 0 || e.balance(t, "1135", Date{}) != 241500 || e.balance(t, "6110", Date{}) != 6000 ||
		e.balance(t, "6115", Date{}) != 2500 {
		t.Fatalf("settlement: 1131 %d 1135 %d 6110 %d 6115 %d", e.balance(t, "1131", Date{}), e.balance(t, "1135", Date{}),
			e.balance(t, "6110", Date{}), e.balance(t, "6115", Date{}))
	}
	// gross profit = 2,173.91 + 70 − 1,040 − 60 − 25
	pl, err := e.s.ProfitAndLoss(e.ctx, e.Tenant, uuid.Nil, NewDate(2026, 11, 1), NewDate(2026, 11, 30), nil)
	must.NoErr(t, err)
	if pl.NetProfitMinor != 217391+7000-104000-6000-2500 {
		t.Fatalf("net profit %d", pl.NetProfitMinor)
	}
	if n := e.outbox(t, EventEntryPosted); n < 5 {
		t.Fatalf("only %d %s events", n, EventEntryPosted)
	}
	e.assertBooksSound(t)
}

func TestOrderRefusedCreditNoteRTOAndAdvancePolicy(t *testing.T) {
	e := newTestEnv(t)
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)

	// order A: refused at the door; return fee to the courier receivable (default), advance kept (refund policy)
	a, contact := uuid.New(), uuid.New()
	e.publish(t, EvAdvancePaid, day, map[string]any{"advance_fee_id": uuid.New(), "order_id": a, "amount_minor": 7000, "currency": "BDT",
		"wallet_provider": "nagad", "trx_id": "NGADV1"})
	e.publish(t, EvOrderDispatched, day, orderEvent(a, contact, "SO-A", nil))
	e.drain(t)
	e.publish(t, EvOrderRefused, day.Add(48*time.Hour), orderEvent(a, contact, "SO-A",
		map[string]any{"refused_at": day.Add(48 * time.Hour), "refusal_reason": "customer not reachable", "return_fee_minor": 6000}))
	e.drain(t)
	inv, _ := e.orderInvoice(t, a)
	if inv.AmountDueMinor != 0 || (inv.State != InvCredited && inv.State != InvPaid) {
		t.Fatalf("refused order invoice %+v", inv)
	}
	if e.outbox(t, EventCreditNoteIssued) != 1 {
		t.Fatal("books.credit_note.issued not published")
	}
	if e.balance(t, "4100", Date{}) != 0 || e.balance(t, "2210", Date{}) != 0 || e.balance(t, "4150", Date{}) != 0 {
		t.Fatal("recognised revenue/VAT not reversed by the credit note")
	}
	if e.balance(t, "5100", Date{}) != 0 || e.balance(t, "1140", Date{}) != 0 {
		t.Fatal("COGS not reversed for goods coming back")
	}
	if e.balance(t, "6120", Date{}) != 6000 || e.balance(t, "1131", Date{}) != -6000 {
		t.Fatalf("return fee: 6120 %d 1131 %d", e.balance(t, "6120", Date{}), e.balance(t, "1131", Date{}))
	}
	if e.balance(t, "2310", Date{}) != 7000 {
		t.Fatalf("advance should stay a liability until refunded (policy refund): %d", e.balance(t, "2310", Date{}))
	}
	// shield.parcel.returned for the same order shares the return-fee key: no double booking
	e.publish(t, EvParcelReturned, day.Add(50*time.Hour), map[string]any{"parcel_id": uuid.New(), "order_id": a, "courier": "steadfast",
		"return_fee_minor": 6000, "currency": "BDT"})
	e.drain(t)
	if e.balance(t, "6120", Date{}) != 6000 {
		t.Fatal("return fee booked twice")
	}

	// order B: returned, return fee to courier payable, advance forfeited (retain policy)
	e.setSettings(t, map[string]any{"return_fee_credit": ReturnFeeCourierPayable, "advance_on_refusal": AdvanceRetain})
	b := uuid.New()
	e.publish(t, EvAdvancePaid, day, map[string]any{"advance_fee_id": uuid.New(), "order_id": b, "amount_minor": 13000, "currency": "BDT",
		"wallet_provider": "bkash", "trx_id": "BKADV2"})
	e.publish(t, EvOrderDispatched, day, orderEvent(b, contact, "SO-B", nil))
	e.drain(t)
	e.publish(t, EvOrderReturned, day.Add(72*time.Hour), orderEvent(b, contact, "SO-B",
		map[string]any{"returned_at": day.Add(72 * time.Hour), "return_reason": "wrong size", "return_fee_minor": 5000}))
	e.drain(t)
	if e.balance(t, "2130", Date{}) != 5000 {
		t.Fatalf("courier payable %d", e.balance(t, "2130", Date{}))
	}
	if e.balance(t, "4900", Date{}) != 13000 {
		t.Fatalf("forfeited advance %d", e.balance(t, "4900", Date{}))
	}
	if e.balance(t, "4100", Date{}) != 0 || e.balance(t, "1120", Date{}) != 0 {
		t.Fatalf("returned order left revenue %d / AR %d", e.balance(t, "4100", Date{}), e.balance(t, "1120", Date{}))
	}

	// order C: the refusal arrives before the (late) dispatch event — the dispatch must not invoice it
	c := uuid.New()
	e.publish(t, EvOrderRefused, day, orderEvent(c, contact, "SO-C", map[string]any{"refused_at": day}))
	e.drain(t)
	e.publish(t, EvOrderDispatched, day, orderEvent(c, contact, "SO-C", nil))
	e.drain(t)
	if _, ok := e.orderInvoice(t, c); ok {
		t.Fatal("late dispatch invoiced a refused order")
	}
	e.assertBooksSound(t)
}

func TestRevenueRecognitionOnDelivery(t *testing.T) {
	e := newTestEnv(t)
	e.setSettings(t, map[string]any{"revenue_recognition": RecognizeOnDelivery})
	order, contact := uuid.New(), uuid.New()
	day := time.Date(2026, 11, 12, 6, 0, 0, 0, time.UTC)
	e.publish(t, EvOrderDispatched, day, orderEvent(order, contact, "SO-D", nil))
	e.drain(t)
	if _, ok := e.orderInvoice(t, order); ok {
		t.Fatal("on_delivery: dispatch must not invoice")
	}
	e.publish(t, EvOrderDelivered, day.Add(24*time.Hour), orderEvent(order, contact, "SO-D", map[string]any{"delivered_at": day.Add(24 * time.Hour)}))
	e.drain(t)
	inv, ok := e.orderInvoice(t, order)
	if !ok || inv.State != InvPaid || inv.IssueDate.String() != "2026-11-13" {
		t.Fatalf("on_delivery invoice %+v", inv)
	}
	if e.balance(t, "1131", Date{}) != 257000 {
		t.Fatalf("COD receivable %d", e.balance(t, "1131", Date{}))
	}
	e.assertBooksSound(t)
}

func TestPurchaseReceiptAndStockMoves(t *testing.T) {
	e := newTestEnv(t)
	supplier := uuid.New()
	po := uuid.New()
	day := time.Date(2026, 11, 5, 6, 0, 0, 0, time.UTC)
	e.publish(t, EvPurchaseReceived, day, map[string]any{"po_id": po, "po_number": "PO-2026-0007", "supplier_id": supplier,
		"supplier_name": "Rangpur Panjabi Karkhana", "currency": "BDT", "received_at": day,
		"lines": []map[string]any{{"product_id": uuid.New(), "sku": "DT-PANJ-001-L", "qty": "40", "unit_cost_minor": 85000},
			{"product_id": uuid.New(), "sku": "DT-PANJ-002-M", "qty": "10", "unit_cost_minor": 160000}}})
	e.drain(t)
	// default grni_draft_bill: Dr Inventory / Cr GRNI + a draft vendor bill for the accountant
	if e.balance(t, "1140", Date{}) != 5000000 || e.balance(t, "2120", Date{}) != 5000000 {
		t.Fatalf("goods received: 1140 %d 2120 %d", e.balance(t, "1140", Date{}), e.balance(t, "2120", Date{}))
	}
	bills, err := e.s.ListInvoices(e.ctx, e.Tenant, InvoiceFilter{Kind: KindInInvoice, Limit: 10})
	if err != nil || len(bills) != 1 || bills[0].State != InvDraft || bills[0].SubtotalMinor != 5000000 {
		t.Fatalf("draft bill %+v %v", bills, err)
	}

	// post_bill mode: the bill is posted at receipt (Dr Inventory / Cr AP)
	e.setSettings(t, map[string]any{"purchase_receipt_mode": ReceiptPostBill})
	e.publish(t, EvPurchaseReceived, day, map[string]any{"po_id": uuid.New(), "po_number": "PO-2026-0008", "supplier_id": supplier,
		"currency": "BDT", "lines": []map[string]any{{"product_id": uuid.New(), "sku": "X", "qty": "1", "unit_cost_minor": 100000}}})
	e.drain(t)
	if e.balance(t, "2110", Date{}) != 100000 || e.balance(t, "1140", Date{}) != 5100000 {
		t.Fatalf("posted bill: AP %d inventory %d", e.balance(t, "2110", Date{}), e.balance(t, "1140", Date{}))
	}

	// stock moves: write-off and adjustments
	e.publish(t, EvStockMoveDone, day, map[string]any{"move_id": uuid.New(), "kind": "write_off", "ref": "WO-1", "currency": "BDT",
		"total_cost_minor": 42000, "lines": []map[string]any{{"product_id": uuid.New(), "qty": "1", "unit_cost_minor": 42000}}})
	e.publish(t, EvStockMoveDone, day, map[string]any{"move_id": uuid.New(), "kind": "transfer", "ref": "TR-1", "currency": "BDT",
		"total_cost_minor": 99000})
	e.drain(t)
	if e.balance(t, "6130", Date{}) != 42000 || e.balance(t, "1140", Date{}) != 5100000-42000 {
		t.Fatalf("write-off: 6130 %d 1140 %d", e.balance(t, "6130", Date{}), e.balance(t, "1140", Date{}))
	}
	e.assertBooksSound(t)
}

func TestCompanyCreatedProvisionsChart(t *testing.T) {
	e := newTestEnv(t)
	cid := uuid.New()
	e.publish(t, EvCompanyCreated, time.Time{}, map[string]any{"company_id": cid, "name": "Dhaka Threads Ltd.", "currency": "BDT"})
	e.drain(t)
	c := e.company(t)
	if c.ID != cid || c.Name != "Dhaka Threads Ltd." || c.BaseCurrency != "BDT" || c.FiscalYearStartMonth != 7 {
		t.Fatalf("company %+v", c)
	}
	if n := e.count(t, `SELECT count(*) FROM books.accounts`); n < 35 {
		t.Fatalf("%d accounts", n)
	}
	// a second company event (rename) keeps the same books company
	e.publish(t, EvCompanyCreated, time.Time{}, map[string]any{"company_id": uuid.New(), "name": "Dhaka Threads Limited"})
	e.drain(t)
	if c2 := e.company(t); c2.ID != cid || c2.Name != "Dhaka Threads Limited" {
		t.Fatalf("company after second event %+v", c2)
	}
}

func TestBadEventsAreRejectedNotRetried(t *testing.T) {
	e := newTestEnv(t)
	order := uuid.New()
	// totals that do not reconcile (lines + delivery ≠ total): a deterministic failure → posting rejection, dead-lettered
	e.publish(t, EvOrderDispatched, time.Time{}, orderEvent(order, uuid.New(), "SO-BAD", map[string]any{"total_minor": 1, "lines": []any{},
		"taxes": []any{}, "tax_minor": 5, "delivery_charge_minor": 7000}))
	e.drain(t)
	if _, ok := e.orderInvoice(t, order); ok {
		t.Fatal("invoice created for a bad order")
	}
	if n := e.count(t, `SELECT count(*) FROM books.posting_rejections WHERE source_ref = $1`, refInvoice(order)); n != 1 {
		t.Fatalf("rejections recorded: %d", n)
	}
	if e.outbox(t, EventPostingRejected) != 1 {
		t.Fatal("books.posting.rejected not published")
	}
	// retries do not duplicate the rejection
	e.Clock.Advance(10 * time.Minute)
	e.drain(t)
	if n := e.count(t, `SELECT count(*) FROM books.posting_rejections`); n != 1 {
		t.Fatalf("rejection retried: %d rows", n)
	}
	// missing order id → permanent decode failure, nothing posted
	e.publish(t, EvOrderDelivered, time.Time{}, map[string]any{"number": "SO-X"})
	e.drain(t)
	if n := e.count(t, `SELECT count(*) FROM books.journal_entries`); n != 0 {
		t.Fatalf("%d entries from bad events", n)
	}
}

// Regression (E2E suite): the order's COGS entry carries source_id = the order whichever event posts it first —
// stock.move.completed (outgoing, with order_id) or the order's own dispatch handler share the key, so
// GET /v1/books/entries?source_id=<order> must find the COGS in both orders of arrival.
func TestStockMoveCOGSUsesTheOrderAsSource(t *testing.T) {
	e := newTestEnv(t)
	order, op := uuid.New(), uuid.New()
	day := time.Date(2026, 11, 12, 6, 0, 0, 0, time.UTC)
	e.publish(t, EvStockMoveDone, day, map[string]any{"operation_id": op, "kind": "outgoing", "ref": "order:" + order.String(),
		"order_id": order, "currency": "BDT", "total_cost_minor": 104000,
		"lines": []map[string]any{{"product_id": uuid.New(), "qty": "2", "unit_cost_minor": 52000}}})
	e.drain(t)
	if n := e.count(t, `SELECT count(*) FROM books.journal_entries WHERE source_ref = $1 AND source_id = $2 AND source_type = 'cogs'`,
		refCOGS(order), order); n != 1 {
		t.Fatalf("COGS posted from the stock move: %d entries with source_id = order, want 1", n)
	}
	// the later dispatch event shares the key: no second COGS entry
	e.publish(t, EvOrderDispatched, day, orderEvent(order, uuid.New(), "SO-77", map[string]any{"dispatched_at": day}))
	e.drain(t)
	if n := e.count(t, `SELECT count(*) FROM books.journal_entries WHERE source_ref = $1`, refCOGS(order)); n != 1 {
		t.Fatalf("COGS entries after dispatch = %d, want 1", n)
	}
	// a courier return books the goods back under the order too
	e.publish(t, EvStockMoveDone, day, map[string]any{"operation_id": uuid.New(), "kind": "return", "ref": "order:" + order.String(),
		"order_id": order, "currency": "BDT", "total_cost_minor": 104000,
		"lines": []map[string]any{{"product_id": uuid.New(), "qty": "2", "unit_cost_minor": 52000}}})
	e.drain(t)
	if n := e.count(t, `SELECT count(*) FROM books.journal_entries WHERE source_ref = $1 AND source_id = $2`, refCOGSReturn(order), order); n != 1 {
		t.Fatalf("goods-returned entry with source_id = order: %d, want 1", n)
	}
	e.assertBooksSound(t)
}

// Regression (E2E suite): when shield.parcel.returned arrives before sales.order.refused, the RTO entry is labelled
// with the order number (from the order's invoice), not "parcel <uuid prefix>".
func TestParcelReturnedFirstLabelsTheReturnFeeWithTheOrder(t *testing.T) {
	e := newTestEnv(t)
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	order, contact := uuid.New(), uuid.New()
	e.publish(t, EvOrderDispatched, day, orderEvent(order, contact, "SO-77", nil))
	e.drain(t)
	e.publish(t, EvParcelReturned, day.Add(48*time.Hour), map[string]any{"parcel_id": uuid.New(), "order_id": order, "courier": "steadfast",
		"tracking_id": "SF-TRK-77", "return_fee_minor": 6000, "currency": "BDT", "reason": "refused"})
	e.drain(t)
	if n := e.count(t, `SELECT count(*) FROM books.journal_entries WHERE source_ref = $1 AND ref = 'SO-77' AND memo LIKE '%SO-77%'`,
		refReturnFee(order)); n != 1 {
		t.Fatalf("return-fee entry not labelled with the order number (%d)", n)
	}
	// without an invoice (no dispatch seen yet) the courier's tracking id is the label
	other := uuid.New()
	e.publish(t, EvParcelReturned, day.Add(48*time.Hour), map[string]any{"parcel_id": uuid.New(), "order_id": other, "courier": "pathao",
		"tracking_id": "PT-TRK-9", "return_fee_minor": 5000, "currency": "BDT", "reason": "refused"})
	e.drain(t)
	if n := e.count(t, `SELECT count(*) FROM books.journal_entries WHERE source_ref = $1 AND ref = 'pathao PT-TRK-9'`, refReturnFee(other)); n != 1 {
		t.Fatalf("return-fee entry not labelled with the tracking id (%d)", n)
	}
	e.assertBooksSound(t)
}
