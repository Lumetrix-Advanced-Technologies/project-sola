package books

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// entryAmounts sums an entry's lines per account code (debit − credit).
func (e *testEnv) entryAmounts(t *testing.T, id uuid.UUID) map[string]int64 {
	t.Helper()
	ent, err := e.s.GetEntry(e.ctx, e.Tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, l := range ent.Lines {
		out[l.AccountCode] += l.DebitMinor - l.CreditMinor
	}
	return out
}

func (e *testEnv) outbox(t *testing.T, typ string) int {
	t.Helper()
	return e.count(t, `SELECT count(*) FROM platform.outbox WHERE type = $1`, typ)
}

func TestInvoiceExclusiveVATPostingAndPayments(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	contact := uuid.New()
	body := map[string]any{"kind": "out_invoice", "contact_id": contact, "partner_name": "Rangdhonu Boutique",
		"issue_date": "2026-11-10", "due_date": "2026-12-10", "ref": "PO-1",
		"lines": []map[string]any{
			{"sku": "DT-SAREE-001", "description": "Taant saree", "qty": "3", "unit_price_minor": 33333, "tax_code": "VAT15"},
			{"sku": "DT-WINT-005", "description": "Muffler", "qty": "1", "unit_price_minor": 10, "tax_code": "VAT15"},
			{"kind": "delivery", "description": "Courier", "qty": "1", "unit_price_minor": 12000, "tax_code": ""},
		}}
	rec := e.Do(t, "POST", "/v1/books/invoices", e.Token(t, "sales"), body)
	testkit.Status(t, rec, http.StatusForbidden)
	rec = e.Do(t, "POST", "/v1/books/invoices", tok, body)
	testkit.Status(t, rec, http.StatusCreated)
	v := testkit.JSON[Invoice](t, rec)
	if v.State != InvDraft || v.Number != nil || v.EntryID != nil {
		t.Fatalf("draft %+v", v)
	}
	// 99,999 → VAT 15,000 (14,999.85); 10 → 2 (1.5, half away from zero); delivery untaxed
	if v.SubtotalMinor != 99999+10+12000 || v.TaxMinor != 15002 || v.TotalMinor != 127011 {
		t.Fatalf("totals: subtotal %d tax %d total %d", v.SubtotalMinor, v.TaxMinor, v.TotalMinor)
	}
	// drafts are editable
	body["lines"] = []map[string]any{
		{"sku": "DT-SAREE-001", "description": "Taant saree", "qty": "3", "unit_price_minor": 33333, "tax_code": "VAT15"},
		{"kind": "delivery", "description": "Courier", "qty": "1", "unit_price_minor": 12000, "tax_code": ""},
	}
	rec = e.Do(t, "PATCH", "/v1/books/invoices/"+v.ID.String(), tok, body)
	testkit.Status(t, rec, http.StatusOK)
	v = testkit.JSON[Invoice](t, rec)
	if v.TotalMinor != 99999+15000+12000 {
		t.Fatalf("edited total %d", v.TotalMinor)
	}
	rec = e.Do(t, "POST", "/v1/books/invoices/"+v.ID.String()+"/post", tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	v = testkit.JSON[Invoice](t, rec)
	if v.State != InvPosted || v.Number == nil || *v.Number != "INV/2026/000001" || v.EntryID == nil || v.AmountDueMinor != v.TotalMinor {
		t.Fatalf("posted %+v", v)
	}
	am := e.entryAmounts(t, *v.EntryID)
	if am["1120"] != 126999 || am["4100"] != -99999 || am["2210"] != -15000 || am["4150"] != -12000 {
		t.Fatalf("invoice entry %v", am)
	}
	rec = e.Do(t, "PATCH", "/v1/books/invoices/"+v.ID.String(), tok, body)
	if rec.Code != http.StatusConflict {
		t.Fatalf("editing a posted invoice: %d %s", rec.Code, rec.Body.String())
	}
	// posting twice is harmless
	rec = e.Do(t, "POST", "/v1/books/invoices/"+v.ID.String()+"/post", tok, nil)
	if rec.Code != http.StatusOK && rec.Code != http.StatusConflict {
		t.Fatalf("second post: %d", rec.Code)
	}

	// partial bKash payment, then the rest by bank
	rec = e.Do(t, "POST", "/v1/books/invoices/"+v.ID.String()+"/payments", tok,
		map[string]any{"method": "bkash", "amount_minor": 50000, "date": "2026-11-12", "ref": "BK1"})
	testkit.Status(t, rec, http.StatusCreated)
	p1 := testkit.JSON[Payment](t, rec)
	if p1.Direction != DirInbound || p1.AmountAllocatedMinor != 50000 || p1.ContactID == nil || *p1.ContactID != contact {
		t.Fatalf("payment %+v", p1)
	}
	if am := e.entryAmounts(t, p1.EntryID); am["1150"] != 50000 || am["1120"] != -50000 {
		t.Fatalf("payment entry %v", am)
	}
	got, _ := e.s.GetInvoice(e.ctx, e.Tenant, v.ID)
	if got.State != InvPartial || got.AmountDueMinor != v.TotalMinor-50000 {
		t.Fatalf("after partial: %s due %d", got.State, got.AmountDueMinor)
	}
	// replay with the same wallet trx id is idempotent
	rec = e.Do(t, "POST", "/v1/books/invoices/"+v.ID.String()+"/payments", tok,
		map[string]any{"method": "bkash", "amount_minor": 50000, "date": "2026-11-12", "ref": "BK1"})
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("replayed payment: %d %s", rec.Code, rec.Body.String())
	}
	if testkit.JSON[Payment](t, rec).ID != p1.ID {
		t.Fatal("replayed wallet payment created a second payment")
	}
	// over-allocation is refused
	rec = e.Do(t, "POST", "/v1/books/invoices/"+v.ID.String()+"/payments", tok,
		map[string]any{"method": "bank", "amount_minor": got.AmountDueMinor + 1, "date": "2026-11-13", "ref": "TOO-MUCH"})
	if rec.Code < 400 {
		// an overpayment may be accepted as an advance; then the invoice must still be settled exactly
		if after, _ := e.s.GetInvoice(e.ctx, e.Tenant, v.ID); after.AmountDueMinor != 0 || after.State != InvPaid {
			t.Fatalf("overpayment: %+v", after)
		}
	} else {
		rec = e.Do(t, "POST", "/v1/books/invoices/"+v.ID.String()+"/payments", tok,
			map[string]any{"method": "bank", "amount_minor": got.AmountDueMinor, "date": "2026-11-13", "ref": "BEFTN-9"})
		testkit.Status(t, rec, http.StatusCreated)
	}
	got, _ = e.s.GetInvoice(e.ctx, e.Tenant, v.ID)
	if got.State != InvPaid || got.AmountDueMinor != 0 || got.AmountPaidMinor != got.TotalMinor {
		t.Fatalf("after full payment: %+v", got)
	}
	// a paid invoice cannot be cancelled; a credit note is the way back
	rec = e.Do(t, "POST", "/v1/books/invoices/"+v.ID.String()+"/cancel", tok, map[string]any{"reason": "oops"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("cancel paid invoice: %d %s", rec.Code, rec.Body.String())
	}
	if e.outbox(t, EventInvoiceIssued) != 1 || e.outbox(t, EventInvoicePaid) != 1 || e.outbox(t, EventPaymentRecorded) < 2 {
		t.Fatalf("events issued %d paid %d payments %d", e.outbox(t, EventInvoiceIssued), e.outbox(t, EventInvoicePaid), e.outbox(t, EventPaymentRecorded))
	}
	e.assertBooksSound(t)
}

func TestInvoiceInclusiveVATRounding(t *testing.T) {
	e := newTestEnv(t)
	incl := true
	mk := func(lines ...InvoiceLineInput) Invoice {
		t.Helper()
		v, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{Kind: KindOutInvoice, PartnerName: "Walk-in", IssueDate: NewDate(2026, 11, 15),
			TaxInclusive: &incl, Post: true, Lines: lines})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	vat15 := "VAT15"
	v := mk(
		InvoiceLineInput{Description: "Hoodie", Qty: qty.Int(12), UnitPriceMinor: 185000, TaxCode: &vat15},
		InvoiceLineInput{Description: "Muffler", Qty: qty.Int(8), UnitPriceMinor: 65000, TaxCode: &vat15},
		InvoiceLineInput{Description: "Romper", Qty: qty.Int(5), UnitPriceMinor: 99000, TaxCode: &vat15},
	)
	// per line: 2,220,000 → 1,930,435 + 289,565; 520,000 → 452,174 + 67,826; 495,000 → 430,435 + 64,565
	if v.TotalMinor != 3235000 || v.SubtotalMinor != 1930435+452174+430435 || v.TaxMinor != 289565+67826+64565 {
		t.Fatalf("inclusive totals: %d = %d + %d", v.TotalMinor, v.SubtotalMinor, v.TaxMinor)
	}
	for _, l := range v.Lines {
		if l.NetMinor+l.TaxMinor != l.TotalMinor || l.TotalMinor != l.UnitPriceMinor*l.Qty.Whole() {
			t.Fatalf("inclusive line does not add up to its gross: %+v", l)
		}
	}
	am := e.entryAmounts(t, *v.EntryID)
	if am["1120"] != 3235000 || am["4100"] != -v.SubtotalMinor || am["2210"] != -v.TaxMinor {
		t.Fatalf("inclusive entry %v", am)
	}

	// global rounding: tax computed once on the summed base (Σ per-line rounding can differ by a paisa)
	e.setSettings(t, map[string]any{"tax_rounding": RoundGlobal})
	g := mk(
		InvoiceLineInput{Description: "a", Qty: qty.Int(1), UnitPriceMinor: 115, TaxCode: &vat15},
		InvoiceLineInput{Description: "b", Qty: qty.Int(1), UnitPriceMinor: 116, TaxCode: &vat15},
	)
	if g.TotalMinor != 231 || g.TaxMinor != 30 {
		t.Fatalf("global inclusive: %+v", g)
	}
	// 5% reduced rate and an exempt line in the same invoice
	e.setSettings(t, map[string]any{})
	vat5, exempt := "VAT5", "VATEX"
	m := mk(
		InvoiceLineInput{Description: "Kids romper (5%)", Qty: qty.Int(1), UnitPriceMinor: 105000, TaxCode: &vat5},
		InvoiceLineInput{Description: "Gift wrap (exempt)", Qty: qty.Int(1), UnitPriceMinor: 5000, TaxCode: &exempt},
	)
	if m.TaxMinor != 5000 || m.SubtotalMinor != 100000+5000 {
		t.Fatalf("mixed rates: %+v", m)
	}
	vat, err := e.s.VAT(e.ctx, e.Tenant, NewDate(2026, 11, 1), NewDate(2026, 11, 30))
	if err != nil {
		t.Fatal(err)
	}
	if vat.OutputVATMinor != v.TaxMinor+g.TaxMinor+m.TaxMinor || !vat.ReconciledToLedger {
		t.Fatalf("VAT summary %+v", vat)
	}
	e.assertBooksSound(t)
}

func TestCancelCreditNoteAndVendorBill(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	vat15, vat15p := "VAT15", "VAT15P"
	inv, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{Kind: KindOutInvoice, PartnerName: "Nakshi Kantha House", IssueDate: NewDate(2026, 11, 1),
		Post: true, Lines: []InvoiceLineInput{{Description: "Jamdani", Qty: qty.Int(10), UnitPriceMinor: 180000, TaxCode: &vat15}}})
	if err != nil {
		t.Fatal(err)
	}
	// cancel an unpaid posted invoice: its entry is reversed
	rec := e.Do(t, "POST", "/v1/books/invoices/"+inv.ID.String()+"/cancel", tok, map[string]any{"reason": "duplicate"})
	testkit.Status(t, rec, http.StatusOK)
	if c := testkit.JSON[Invoice](t, rec); c.State != InvCancelled {
		t.Fatalf("cancel: %+v", c)
	}
	if ent, _ := e.s.GetEntry(e.ctx, e.Tenant, *inv.EntryID); ent.State != "reversed" {
		t.Fatalf("cancelled invoice entry is %s", ent.State)
	}
	if e.balance(t, "1120", Date{}) != 0 || e.balance(t, "4100", Date{}) != 0 {
		t.Fatal("cancellation left balances")
	}
	// the invoice's entry cannot be reversed directly (owned by the document)
	inv2, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{Kind: KindOutInvoice, PartnerName: "Nakshi Kantha House", IssueDate: NewDate(2026, 11, 2),
		Post: true, Lines: []InvoiceLineInput{{Description: "Jamdani", Qty: qty.Int(4), UnitPriceMinor: 180000, TaxCode: &vat15}}})
	if err != nil {
		t.Fatal(err)
	}
	rec = e.Do(t, "POST", "/v1/books/entries/"+inv2.EntryID.String()+"/reverse", tok, nil)
	if rec.Code != http.StatusConflict || testkit.ProblemCode(rec) != "entry_owned_by_document" {
		t.Fatalf("reverse document entry: %d %s", rec.Code, rec.Body.String())
	}
	// partial payment then a full credit note for the rest
	if _, err := e.s.RecordPayment(e.ctx, e.Tenant, PaymentInput{Method: MethodCash, AmountMinor: 200000, Date: NewDate(2026, 11, 3), InvoiceID: &inv2.ID}); err != nil {
		t.Fatal(err)
	}
	rec = e.Do(t, "POST", "/v1/books/invoices/"+inv2.ID.String()+"/credit-note", tok, map[string]any{"reason": "goods returned"})
	testkit.Status(t, rec, http.StatusCreated)
	cn := testkit.JSON[Invoice](t, rec)
	// the whole invoice is credited: the open part settles the invoice, the paid part (৳2,000) is owed back
	if cn.Kind != KindOutRefund || cn.Number == nil || *cn.Number != "RINV/2026/000001" || cn.TotalMinor != inv2.TotalMinor ||
		cn.AmountDueMinor != 200000 {
		t.Fatalf("credit note %+v", cn)
	}
	after, _ := e.s.GetInvoice(e.ctx, e.Tenant, inv2.ID)
	if after.AmountDueMinor != 0 {
		t.Fatalf("invoice after credit note: %+v", after)
	}
	rec = e.Do(t, "POST", "/v1/books/invoices/"+cn.ID.String()+"/payments", tok,
		map[string]any{"method": "cash", "amount_minor": 200000, "date": "2026-11-18", "ref": "REFUND-1"})
	testkit.Status(t, rec, http.StatusCreated)
	if rp := testkit.JSON[Payment](t, rec); rp.Direction != DirOutbound {
		t.Fatalf("credit-note refund direction %s", rp.Direction)
	}
	if cnAfter, _ := e.s.GetInvoice(e.ctx, e.Tenant, cn.ID); cnAfter.State != InvPaid || cnAfter.AmountDueMinor != 0 {
		t.Fatalf("credit note after refund %+v", cnAfter)
	}
	if e.balance(t, "1120", Date{}) != 0 {
		t.Fatalf("AR after credit + refund = %d", e.balance(t, "1120", Date{}))
	}
	am := e.entryAmounts(t, *cn.EntryID)
	if am["1120"] != -cn.TotalMinor || am["2210"] <= 0 || am["4100"] <= 0 || am["2210"]+am["4100"] != cn.TotalMinor {
		t.Fatalf("credit note entry %v", am)
	}
	if e.outbox(t, EventCreditNoteIssued) != 1 {
		t.Fatal("books.credit_note.issued not published")
	}
	rec = e.Do(t, "POST", "/v1/books/invoices/"+inv2.ID.String()+"/credit-note", tok, map[string]any{"reason": "again"})
	testkit.Status(t, rec, http.StatusConflict)

	// vendor bill with input VAT, paid by bank (outbound)
	supplier := uuid.New()
	bill, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{Kind: KindInInvoice, SupplierID: &supplier, PartnerName: "Tangail Tant Weavers Co.",
		IssueDate: NewDate(2026, 10, 1), DueDate: NewDate(2026, 10, 31), Post: true,
		Lines: []InvoiceLineInput{{Description: "Fabric", Qty: qty.Int(100), UnitPriceMinor: 120000, TaxCode: &vat15p, ProductID: &supplier}}})
	if err != nil {
		t.Fatal(err)
	}
	if *bill.Number != "BILL/2026/000001" || bill.TaxMinor != 1800000 {
		t.Fatalf("bill %+v", bill)
	}
	am = e.entryAmounts(t, *bill.EntryID)
	if am["1140"] != 12000000 || am["1170"] != 1800000 || am["2110"] != -13800000 {
		t.Fatalf("bill entry %v", am)
	}
	ap, err := e.s.Aged(e.ctx, e.Tenant, "payable", NewDate(2026, 11, 18))
	if err != nil || ap.TotalMinor != 13800000 || ap.Totals["1_30"] != 13800000 {
		t.Fatalf("aged payables %+v %v", ap, err)
	}
	rec = e.Do(t, "POST", "/v1/books/invoices/"+bill.ID.String()+"/payments", tok,
		map[string]any{"method": "bank", "amount_minor": bill.TotalMinor, "date": "2026-11-05", "ref": "BEFTN-TTW"})
	testkit.Status(t, rec, http.StatusCreated)
	bp := testkit.JSON[Payment](t, rec)
	if bp.Direction != DirOutbound {
		t.Fatalf("bill payment direction %s", bp.Direction)
	}
	if am := e.entryAmounts(t, bp.EntryID); am["2110"] != bill.TotalMinor || am["1110"] != -bill.TotalMinor {
		t.Fatalf("bill payment entry %v", am)
	}
	vat, _ := e.s.VAT(e.ctx, e.Tenant, NewDate(2026, 10, 1), NewDate(2026, 11, 30))
	if vat.InputVATMinor != 1800000 || vat.NetPayableMinor != vat.OutputVATMinor-1800000 {
		t.Fatalf("VAT input %+v", vat)
	}
	e.assertBooksSound(t)
}

func TestCustomerAdvanceThenInvoice(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	contact := uuid.New()
	rec := e.Do(t, "POST", "/v1/books/payments", tok, map[string]any{"method": "nagad", "amount_minor": 30000, "date": "2026-11-01",
		"contact_id": contact, "partner_name": "Farhana Akter", "ref": "NG-ADV-1"})
	testkit.Status(t, rec, http.StatusCreated)
	adv := testkit.JSON[Payment](t, rec)
	if adv.AmountUnappliedMinor != 30000 {
		t.Fatalf("advance %+v", adv)
	}
	if b1, b2 := e.balance(t, "2310", Date{}), e.balance(t, "1151", Date{}); b1 != 30000 || b2 != 30000 {
		t.Fatalf("advance not booked as a liability against the Nagad wallet: 2310 %d, 1151 %d (%v)", b1, b2, e.entryAmounts(t, adv.EntryID))
	}
	vat15 := "VAT15"
	inv, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{Kind: KindOutInvoice, ContactID: &contact, PartnerName: "Farhana Akter",
		IssueDate: NewDate(2026, 11, 2), Post: true, Lines: []InvoiceLineInput{{Description: "Saree", Qty: qty.Int(1), UnitPriceMinor: 100000, TaxCode: &vat15}}})
	if err != nil {
		t.Fatal(err)
	}
	rec = e.Do(t, "POST", "/v1/books/payments/"+adv.ID.String()+"/allocate", tok, map[string]any{"invoice_id": inv.ID, "amount_minor": 30000})
	testkit.Status(t, rec, http.StatusOK)
	got, _ := e.s.GetInvoice(e.ctx, e.Tenant, inv.ID)
	if got.AmountDueMinor != 115000-30000 || got.State != InvPartial {
		t.Fatalf("after advance applied: %+v", got)
	}
	if e.balance(t, "2310", Date{}) != 0 || e.balance(t, "1120", Date{}) != 85000 {
		t.Fatalf("advance not moved to AR: advances %d AR %d", e.balance(t, "2310", Date{}), e.balance(t, "1120", Date{}))
	}
	rec = e.Do(t, "POST", "/v1/books/payments/"+adv.ID.String()+"/allocate", tok, map[string]any{"invoice_id": inv.ID, "amount_minor": 1})
	if rec.Code < 400 {
		t.Fatalf("allocating more than the payment: %d", rec.Code)
	}
	e.assertBooksSound(t)
}

func TestInvoicingPort(t *testing.T) {
	e := newTestEnv(t)
	inv := ports.MustGet[contracts.Invoicing](e.Deps.Ports)
	bdt := func(m int64) money.Amount { return money.New(m, "BDT") }
	order := contracts.OrderSnapshot{ID: uuid.New(), Number: "SO-2026-000777", Currency: "BDT", PaymentMethod: "bkash",
		Lines: []contracts.OrderLine{{Line: contracts.Line{SKU: "DT-PANJ-001", Name: "Panjabi", Qty: qty.Int(2), UnitPrice: bdt(160000), TaxRateBP: 1500},
			LineTotal: bdt(320000), TaxAmount: bdt(48000)}},
		Taxes:  []contracts.TaxLine{{Code: "VAT15", RateBP: 1500, Base: bdt(320000), Amount: bdt(48000)}},
		Totals: contracts.OrderTotals{Subtotal: bdt(320000), Tax: bdt(48000), Delivery: bdt(7000), Total: bdt(375000)}}
	// a prepayment recorded before the invoice is held as a customer advance …
	pay, err := inv.RecordPayment(e.ctx, e.Tenant, contracts.PaymentInput{OrderID: &order.ID, Amount: bdt(375000), Method: contracts.PayBkash,
		Reference: "BKPRE1", ReceivedAt: time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)})
	if err != nil || pay.Unapplied.Minor != 375000 || pay.InvoiceID != nil {
		t.Fatalf("prepayment %+v %v", pay, err)
	}
	again, err := inv.RecordPayment(e.ctx, e.Tenant, contracts.PaymentInput{OrderID: &order.ID, Amount: bdt(375000), Method: contracts.PayBkash,
		Reference: "BKPRE1", ReceivedAt: time.Now()})
	if err != nil || again.ID != pay.ID {
		t.Fatalf("RecordPayment not idempotent per (method, reference): %v", err)
	}
	// … and applied when the invoice is created
	ref, err := inv.InvoiceFromOrder(e.ctx, e.Tenant, order)
	if err != nil {
		t.Fatal(err)
	}
	if ref.Total.Minor != 375000 || ref.AmountDue.Minor != 0 || ref.Status != InvPaid || ref.EntryID == nil {
		t.Fatalf("invoice ref %+v", ref)
	}
	ref2, err := inv.InvoiceFromOrder(e.ctx, e.Tenant, order)
	if err != nil || ref2.ID != ref.ID {
		t.Fatalf("InvoiceFromOrder not idempotent: %v", err)
	}
	if got, err := inv.InvoiceForOrder(e.ctx, e.Tenant, order.ID); err != nil || got.ID != ref.ID {
		t.Fatalf("InvoiceForOrder %+v %v", got, err)
	}
	if _, err := inv.InvoiceForOrder(e.ctx, e.Tenant, uuid.New()); !apperr.IsNotFound(err) {
		t.Fatalf("InvoiceForOrder(unknown) = %v", err)
	}
	if e.balance(t, "2310", Date{}) != 0 || e.balance(t, "1150", Date{}) != 375000 || e.balance(t, "4150", Date{}) != 7000 {
		t.Fatal("prepaid order postings wrong")
	}
	if _, err := inv.RecordPayment(e.ctx, e.Tenant, contracts.PaymentInput{Amount: bdt(-5), Method: contracts.PayCash}); err == nil {
		t.Fatal("negative payment accepted")
	}
	e.assertBooksSound(t)
}
