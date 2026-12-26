package books

// The independent adversarial review of 2026-11-21, continued from review_integration_test.go (the same rule: every
// test here failed against the implementation as delivered and passes with its fix).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// factsOf decodes an order payload as the consumers do.
func factsOf(t *testing.T, payload map[string]any, at time.Time) orderFacts {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var p salesOrderPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return p.facts(at)
}

// TestReviewConcurrentDispatchAndRefusalNeverInvoiceARefusedOrder: the dispatch handler racing the refusal
// handler of the same order must not invoice the refused order (BUG: both decided on plain READ COMMITTED reads of
// order_marks and the invoice, so each missed the other's uncommitted work and the invoice was never credited).
func TestReviewConcurrentDispatchAndRefusalNeverInvoiceARefusedOrder(t *testing.T) {
	e := newTestEnv(t)
	e.company(t)
	order, contact := uuid.New(), uuid.New()
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	f := factsOf(t, orderEvent(order, contact, "SO-RACE", nil), day)

	held, release, closed := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() { // the refusal: processed, not yet committed
		closed <- e.s.tx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
			if err := e.s.orderClosed(ctx, tx, e.Tenant, f, "refused", nil); err != nil {
				return err
			}
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	dispatched := make(chan error, 1)
	go func() {
		dispatched <- e.s.tx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
			return e.s.orderDispatched(ctx, tx, e.Tenant, f, "", nil)
		})
	}()
	var dErr error
	early := false
	select {
	case dErr = <-dispatched:
		early = true
	case <-time.After(400 * time.Millisecond):
	}
	close(release)
	if err := <-closed; err != nil {
		t.Fatalf("refusal: %v", err)
	}
	if !early {
		dErr = <-dispatched
	}
	if dErr != nil {
		t.Fatalf("dispatch: %v", dErr)
	}
	if inv, ok := e.orderInvoice(t, order); ok {
		t.Fatalf("refused order invoiced by the racing dispatch (finished early: %v): %s %s total %d due %d", early, deref(inv.Number),
			inv.State, inv.TotalMinor, inv.AmountDueMinor)
	}
	if e.balance(t, "1120", Date{}) != 0 || e.balance(t, "4100", Date{}) != 0 {
		t.Fatalf("AR %d revenue %d", e.balance(t, "1120", Date{}), e.balance(t, "4100", Date{}))
	}
	e.assertBooksSound(t)
}

// TestReviewRefusalUnwindsOnTheRefusalDate: a refusal in November credits revenue and restores COGS in November;
// October keeps the sale and its cost (BUG: the COGS reversal was dated on the October dispatch day and the credit
// note on the processing day, so October showed revenue without cost and the credit landed wherever the event
// happened to be processed).
func TestReviewRefusalUnwindsOnTheRefusalDate(t *testing.T) {
	e := newTestEnv(t)
	order, contact := uuid.New(), uuid.New()
	dispatched := time.Date(2026, 10, 30, 6, 0, 0, 0, time.UTC)
	refused := time.Date(2026, 11, 5, 6, 0, 0, 0, time.UTC)
	e.publish(t, EvOrderDispatched, dispatched, orderEvent(order, contact, "SO-OCT", map[string]any{"dispatched_at": dispatched}))
	e.drain(t)
	e.publish(t, EvOrderRefused, refused, orderEvent(order, contact, "SO-OCT", map[string]any{"refused_at": refused, "refusal_reason": "not home"}))
	e.drain(t)
	oct := NewDate(2026, 10, 31)
	if got := e.balance(t, "5100", oct); got != 104000 {
		t.Errorf("October COGS %d, want 104000 (the goods came back in November)", got)
	}
	if got := e.balance(t, "4100", oct); got != 217391 {
		t.Errorf("October revenue %d, want 217391", got)
	}
	if e.balance(t, "5100", Date{}) != 0 || e.balance(t, "4100", Date{}) != 0 || e.balance(t, "1140", Date{}) != 0 {
		t.Fatalf("after the refusal: COGS %d revenue %d inventory %d", e.balance(t, "5100", Date{}), e.balance(t, "4100", Date{}),
			e.balance(t, "1140", Date{}))
	}
	cns, err := e.s.ListInvoices(e.ctx, e.Tenant, InvoiceFilter{Kind: KindOutRefund, Limit: 5})
	if err != nil || len(cns) != 1 {
		t.Fatalf("credit notes %v %v", cns, err)
	}
	if cns[0].IssueDate.String() != "2026-11-05" {
		t.Fatalf("credit note dated %s, want the refusal day 2026-11-05", cns[0].IssueDate)
	}
	if n := e.count(t, `SELECT count(*) FROM books.journal_entries WHERE source_ref = $1 AND entry_date = '2026-11-05'`, refCOGSReturn(order)); n != 1 {
		t.Fatalf("COGS reversal not dated on the refusal day (%d)", n)
	}
	e.assertBooksSound(t)
}

// TestReviewCreditNoteCannotExceedItsInvoice: a credit note never credits more than its invoice, nor in another
// currency (BUG: POST /invoices with origin_invoice_id accepted any total and any currency; the excess stayed as
// an unexplained customer credit and a BDT credit note settled a USD invoice 1:1).
func TestReviewCreditNoteCannotExceedItsInvoice(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	rec := e.Do(t, "POST", "/v1/books/invoices", tok, map[string]any{"kind": "out_invoice", "partner_name": "Nakshi Kantha House",
		"issue_date": "2026-11-02", "post": true, "lines": []map[string]any{{"description": "Jamdani", "qty": "1", "unit_price_minor": 100000, "tax_code": "VAT15"}}})
	testkit.Status(t, rec, http.StatusCreated)
	inv := testkit.JSON[Invoice](t, rec)
	credit := func(n string, extra map[string]any) *httptest.ResponseRecorder {
		body := map[string]any{"kind": "out_refund", "origin_invoice_id": inv.ID, "issue_date": "2026-11-03", "post": true,
			"lines": []map[string]any{{"description": "Jamdani returned", "qty": n, "unit_price_minor": 100000, "tax_code": "VAT15"}}}
		for k, v := range extra {
			body[k] = v
		}
		return e.Do(t, "POST", "/v1/books/invoices", tok, body)
	}
	if rec := credit("2", nil); rec.Code != http.StatusUnprocessableEntity || testkit.ProblemCode(rec) != "over_credit" {
		t.Fatalf("credit note of 2 units on a 1-unit invoice: %d %s", rec.Code, rec.Body.String())
	}
	if rec := credit("1", map[string]any{"currency": "USD"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("USD credit note on a BDT invoice: %d %s", rec.Code, rec.Body.String())
	}
	testkit.Status(t, credit("1", nil), http.StatusCreated)
	if rec := credit("1", nil); rec.Code != http.StatusUnprocessableEntity || testkit.ProblemCode(rec) != "over_credit" {
		t.Fatalf("second full credit: %d %s", rec.Code, rec.Body.String())
	}
	got, _ := e.s.GetInvoice(e.ctx, e.Tenant, inv.ID)
	if got.State != InvCredited || e.balance(t, "1120", Date{}) != 0 {
		t.Fatalf("invoice %s AR %d", got.State, e.balance(t, "1120", Date{}))
	}
	e.assertBooksSound(t)
}

// TestReviewReportCacheNotStaleAfterCommit: a report computed while a posting is in flight must not survive the
// posting's commit (BUG: the cache epoch was bumped before COMMIT only, so the stale report was cached under the
// new epoch for report_cache_ttl_seconds).
func TestReviewReportCacheNotStaleAfterCommit(t *testing.T) {
	e := newTestEnv(t)
	e.company(t)
	from := NewDate(2020, 1, 1)
	if err := e.s.tx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := e.s.postTx(ctx, tx, e.Tenant, PostInput{JournalCode: "MISC", Date: e.today(), Memo: "in flight",
			Lines: []PostLine{{AccountCode: "6900", Debit: 50000}, {AccountCode: "1101", Credit: 50000}}}); err != nil {
			return err
		}
		// a dashboard request meanwhile (its own transaction: it cannot see the uncommitted entry)
		_, err := e.s.TrialBalance(context.Background(), e.Tenant, uuid.Nil, from, e.today(), true)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := e.balance(t, "6900", Date{}); got != 50000 {
		t.Fatalf("trial balance after commit shows 6900 = %d (stale cache), want 50000", got)
	}
}

// TestReviewAdvanceAppliedOnTheInvoiceDate: an advance applied when the order is invoiced moves to AR on the
// invoice date (BUG: the transfer entry was dated on the processing day, so AR and customer advances were wrong
// for every report between the invoice and the day the event was processed).
func TestReviewAdvanceAppliedOnTheInvoiceDate(t *testing.T) {
	e := newTestEnv(t)
	order, contact := uuid.New(), uuid.New()
	paid := time.Date(2026, 10, 1, 6, 0, 0, 0, time.UTC)
	dispatched := time.Date(2026, 10, 10, 6, 0, 0, 0, time.UTC)
	e.publish(t, EvAdvancePaid, paid, map[string]any{"advance_fee_id": uuid.New(), "order_id": order, "amount_minor": 20000,
		"currency": "BDT", "wallet_provider": "bkash", "trx_id": "BKADV1001", "paid_at": paid})
	e.drain(t)
	e.publish(t, EvOrderDispatched, dispatched, orderEvent(order, contact, "SO-ADV", map[string]any{"dispatched_at": dispatched}))
	e.drain(t)
	inv, ok := e.orderInvoice(t, order)
	if !ok || inv.AmountPaidMinor != 20000 {
		t.Fatalf("advance not applied: %+v", inv)
	}
	if n := e.count(t, `SELECT count(*) FROM books.journal_entries WHERE source_type = 'allocation' AND entry_date = '2026-10-10'`); n != 1 {
		t.Fatalf("advance transfer not dated on the invoice day 2026-10-10 (%d)", n)
	}
	if got := e.balance(t, "2310", NewDate(2026, 10, 31)); got != 0 {
		t.Fatalf("customer advances at the end of October: %d, want 0", got)
	}
	e.assertBooksSound(t)
}

// TestReviewBankStatementEntriesBelongToTheStatement: entries created by reconciling a statement line (bank
// difference, counterpart) are reversed by unreconciling, not by the generic reversal endpoint (BUG: the
// difference entry could be reversed while the line stayed reconciled, so the bank account no longer matched).
func TestReviewBankStatementEntriesBelongToTheStatement(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	e.setSettings(t, map[string]any{"bank_match_tolerance_minor": 500})
	pay, err := e.s.RecordPayment(e.ctx, e.Tenant, PaymentInput{Method: MethodBank, AmountMinor: 1_000_000, Date: NewDate(2026, 11, 8),
		PartnerName: "Rangdhonu Boutique", Ref: "BEFTN-RB-1199"})
	if err != nil {
		t.Fatal(err)
	}
	rec := e.Do(t, "POST", "/v1/books/bank-statements", tok, map[string]any{"account_code": "1110", "name": "Dhaka Bank wk 46",
		"lines": []map[string]any{{"date": "2026-11-09", "amount_minor": 999_800, "ref": "BEFTN-RB-1199", "external_id": "dbl-99"}}})
	testkit.Status(t, rec, http.StatusCreated)
	line := testkit.JSON[ImportResult](t, rec).Statement.Lines[0]
	var jl uuid.UUID
	if err := e.DB.InTenantReadTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(e.ctx, `SELECT l.id FROM books.journal_lines l JOIN books.accounts a ON a.id = l.account_id
			WHERE l.entry_id = $1 AND a.code = '1110'`, pay.EntryID).Scan(&jl)
	}); err != nil {
		t.Fatal(err)
	}
	rec = e.Do(t, "POST", "/v1/books/bank-statement-lines/"+line.ID.String()+"/reconcile", tok, map[string]any{"journal_line_id": jl})
	testkit.Status(t, rec, http.StatusOK)
	var diff uuid.UUID
	if err := e.DB.InTenantReadTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(e.ctx, `SELECT id FROM books.journal_entries WHERE source_type = 'bank_statement' AND source_id = $1`, line.ID).Scan(&diff)
	}); err != nil {
		t.Fatal(err)
	}
	rec = e.Do(t, "POST", "/v1/books/entries/"+diff.String()+"/reverse", tok, map[string]any{"reason": "oops"})
	if rec.Code != http.StatusConflict || testkit.ProblemCode(rec) != "entry_owned_by_document" {
		t.Fatalf("generic reversal of a statement difference entry: %d %s", rec.Code, rec.Body.String())
	}
	if e.balance(t, "1110", Date{}) != 999_800 {
		t.Fatalf("bank %d, want the statement's 999800", e.balance(t, "1110", Date{}))
	}
	rec = e.Do(t, "POST", "/v1/books/bank-statement-lines/"+line.ID.String()+"/unreconcile", tok, map[string]any{"reason": "redo"})
	testkit.Status(t, rec, http.StatusOK)
	if e.balance(t, "1110", Date{}) != 1_000_000 {
		t.Fatalf("bank after unreconcile %d", e.balance(t, "1110", Date{}))
	}
	e.assertBooksSound(t)
}

// TestReviewCreditTheRestAfterAPartialReturn: crediting the rest of a partly credited invoice credits exactly what
// is left on each line (BUG: the remainder was spread by the ORIGINAL line totals, so after a returned hoodie the
// "full" credit note over-credited revenue and VAT and left part of the delivery charge as income).
func TestReviewCreditTheRestAfterAPartialReturn(t *testing.T) {
	e := newTestEnv(t)
	order, contact := uuid.New(), uuid.New()
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	e.publish(t, EvOrderDispatched, day, orderEvent(order, contact, "SO-REST", nil))
	e.publish(t, EvOrderDelivered, day.Add(24*time.Hour), orderEvent(order, contact, "SO-REST",
		map[string]any{"delivered_at": day.Add(24 * time.Hour), "cod_collected_minor": 257000}))
	e.drain(t)
	inv, _ := e.orderInvoice(t, order)
	product := uuid.NewSHA1(uuid.NameSpaceOID, []byte("DT-HOOD-001-M"))
	e.publish(t, EvReturnRefunded, day.Add(72*time.Hour), map[string]any{"return_id": uuid.New(), "number": "RMA-2026-000009",
		"order_id": order, "state": "refunded", "origin": "customer", "currency": "BDT", "refund_minor": 125000, "occurred_at": day.Add(72 * time.Hour),
		"lines": []map[string]any{{"product_id": product, "sku": "DT-HOOD-001-M", "qty": "1", "refund_minor": 125000}}})
	e.drain(t)
	rec := e.Do(t, "POST", "/v1/books/invoices/"+inv.ID.String()+"/credit-note", e.Token(t, "accountant"), map[string]any{"reason": "goodwill: all of it"})
	testkit.Status(t, rec, http.StatusCreated)
	if cn := testkit.JSON[Invoice](t, rec); cn.TotalMinor != 132000 {
		t.Fatalf("credit of the rest %d, want 132000", cn.TotalMinor)
	}
	if r, v, d := e.balance(t, "4100", Date{}), e.balance(t, "2210", Date{}), e.balance(t, "4150", Date{}); r != 0 || v != 0 || d != 0 {
		t.Fatalf("after crediting everything: revenue %d VAT %d delivery income %d, want 0/0/0", r, v, d)
	}
	e.assertBooksSound(t)
}

// TestReviewForeignCurrencyBankStatementReconciles: a USD bank account's statement is in USD, so it matches ledger
// lines on their USD amounts and counterpart postings (bank fees) are made in USD (BUG: matching compared the USD
// statement with base-currency (BDT) amounts, so nothing ever matched, and counterpart/difference postings were
// made in BDT, which the USD-only account refuses).
func TestReviewForeignCurrencyBankStatementReconciles(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	if err := e.Deps.Flags.Set(e.ctx, &e.Tenant, FlagMultiCurrency, true, "test"); err != nil {
		t.Fatal(err)
	}
	testkit.Status(t, e.Do(t, "POST", "/v1/books/fx-rates", tok, map[string]any{"date": "2026-11-01", "from_currency": "USD",
		"to_currency": "BDT", "rate": "122"}), http.StatusCreated)
	testkit.Status(t, e.Do(t, "POST", "/v1/books/accounts", tok, map[string]any{"code": "1116", "name": "City Bank USD (ERQ)", "type": "asset",
		"subtype": "bank", "reconcilable": true, "currency": "USD"}), http.StatusCreated)
	if _, err := e.s.RecordPayment(e.ctx, e.Tenant, PaymentInput{Method: MethodBank, AccountCode: "1116", AmountMinor: 50000, Currency: "USD",
		Date: NewDate(2026, 11, 8), PartnerName: "Bengal Crafts UK", Ref: "SWIFT-BC-1108"}); err != nil {
		t.Fatal(err)
	}
	rec := e.Do(t, "POST", "/v1/books/bank-statements", tok, map[string]any{"account_code": "1116", "name": "City Bank USD Nov", "auto_match": true,
		"lines": []map[string]any{
			{"date": "2026-11-09", "amount_minor": 50000, "ref": "SWIFT-BC-1108", "external_id": "cb-1"},
			{"date": "2026-11-10", "amount_minor": -1500, "ref": "FEE", "description": "SWIFT charge", "external_id": "cb-2"}}})
	testkit.Status(t, rec, http.StatusCreated)
	res := testkit.JSON[ImportResult](t, rec)
	if res.Statement.Currency != "USD" || res.AutoMatch == nil || res.AutoMatch.Matched != 1 {
		t.Fatalf("USD statement auto-match: currency %s %+v", res.Statement.Currency, res.AutoMatch)
	}
	var fee StatementLine
	for _, l := range res.Statement.Lines {
		if l.ExternalID == "cb-2" {
			fee = l
		}
	}
	rec = e.Do(t, "POST", "/v1/books/bank-statement-lines/"+fee.ID.String()+"/reconcile", tok, map[string]any{"counterpart_account_code": "6320"})
	testkit.Status(t, rec, http.StatusOK)
	if got := e.balance(t, "6320", Date{}); got != 183000 { // $15.00 × 122
		t.Fatalf("bank charge %d, want 183000", got)
	}
	e.assertBooksSound(t)
}

// TestReviewCODCollectionsOfDifferentCouriersDoNotCollide: tracking ids are unique per courier only, so two
// couriers' parcels may share one; each order's COD collection must still be booked (BUG: COD payments were unique
// on (cod_courier, tracking id), so the second order's collection silently replayed the first order's payment and
// its invoice stayed open forever).
func TestReviewCODCollectionsOfDifferentCouriersDoNotCollide(t *testing.T) {
	e := newTestEnv(t)
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	var orders []uuid.UUID
	for i, courier := range []string{"steadfast", "pathao"} {
		order, contact := uuid.New(), uuid.New()
		orders = append(orders, order)
		n := fmt.Sprintf("SO-TRK-%d", i)
		extra := map[string]any{"courier": courier, "tracking_id": "100200300"}
		e.publish(t, EvOrderDispatched, day, orderEvent(order, contact, n, extra))
		extra["delivered_at"], extra["cod_collected_minor"] = day.Add(24*time.Hour), 257000
		e.publish(t, EvOrderDelivered, day.Add(24*time.Hour), orderEvent(order, contact, n, extra))
	}
	e.drain(t)
	for _, o := range orders {
		if inv, _ := e.orderInvoice(t, o); inv.State != InvPaid {
			t.Fatalf("order %s invoice %s due %d: its COD collection was swallowed", o, inv.State, inv.AmountDueMinor)
		}
	}
	if e.balance(t, "1131", Date{}) != 257000 || e.balance(t, "1132", Date{}) != 257000 || e.balance(t, "1120", Date{}) != 0 {
		t.Fatalf("Steadfast %d Pathao %d AR %d", e.balance(t, "1131", Date{}), e.balance(t, "1132", Date{}), e.balance(t, "1120", Date{}))
	}
	e.assertBooksSound(t)
}

// TestReviewLongIdempotencyKeyOnManualEntry: the platform accepts Idempotency-Key values up to 255 characters, so
// a manual entry must accept them too (BUG: source_ref "manual:<key>" exceeded the 200-character column check and
// the request failed with 422 constraint_violation).
func TestReviewLongIdempotencyKeyOnManualEntry(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	key := strings.Repeat("k", 250)
	body := map[string]any{"journal_code": "MISC", "date": "2026-11-12", "memo": "petty cash top-up",
		"lines": []map[string]any{{"account_code": "1102", "debit_minor": 50000}, {"account_code": "1101", "credit_minor": 50000}}}
	rec := e.Do(t, "POST", "/v1/books/entries", tok, body, "Idempotency-Key", key)
	testkit.Status(t, rec, http.StatusCreated)
	first := testkit.JSON[Entry](t, rec)
	again, err := e.s.PostManual(e.ctx, e.Tenant, ManualEntryInput{JournalCode: "MISC", Date: NewDate(2026, 11, 12), Memo: "petty cash top-up",
		Lines: []ManualEntryLine{{AccountCode: "1102", DebitMinor: 50000}, {AccountCode: "1101", CreditMinor: 50000}}}, key)
	if err != nil || again.ID != first.ID {
		t.Fatalf("ledger-level idempotency with a long key: %v %s vs %s", err, again.ID, first.ID)
	}
}

// TestReviewLedgerPortRejectsOverlongSourceRef: a source_ref the ledger cannot store is a clean validation error
// recorded as a posting rejection (BUG: it reached the database CHECK and surfaced as an anonymous
// constraint_violation, invisible in books.posting_rejections).
func TestReviewLedgerPortRejectsOverlongSourceRef(t *testing.T) {
	e := newTestEnv(t)
	e.company(t)
	ledger := ports.MustGet[contracts.Ledger](e.Deps.Ports)
	_, err := ledger.Post(e.ctx, e.Tenant, contracts.JournalEntryInput{SourceModule: "pulse", SourceRef: strings.Repeat("r", 201), Currency: "BDT",
		Lines: []contracts.JournalLine{{AccountCode: "6210", Debit: money.New(1000, "BDT")}, {AccountCode: "1110", Credit: money.New(1000, "BDT")}}})
	if ae, ok := apperr.As(err); !ok || ae.Kind != apperr.KindInvalid || len(ae.Fields) == 0 || ae.Fields[0].Field != "source_ref" {
		t.Fatalf("overlong source_ref: %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM books.posting_rejections WHERE source_module = 'pulse'`); n != 1 {
		t.Fatalf("%d rejections recorded", n)
	}
}

// errorsAs keeps errors imported for helpers below.
var _ = errors.As

// TestReportCacheBumpWaitsForTheCallersCommit: a posting made inside a CALLER's transaction (connect posts payouts
// and settlements with db.WithTx) bumps the report epoch only once that transaction commits (2026-12-05 review: the
// bump ran when books returned, so a report computed before the caller's commit was cached with the old figures).
func TestReportCacheBumpWaitsForTheCallersCommit(t *testing.T) {
	e := newTestEnv(t)
	e.company(t)
	from := NewDate(2020, 1, 1)
	if err := e.Deps.DB.InTenantTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		ctx := db.WithTx(e.ctx, tx)
		if err := e.s.tx(ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := e.s.postTx(ctx, tx, e.Tenant, PostInput{JournalCode: "MISC", Date: e.today(), Memo: "caller's tx",
				Lines: []PostLine{{AccountCode: "6900", Debit: 70000}, {AccountCode: "1101", Credit: 70000}}})
			return err
		}); err != nil {
			return err
		}
		// books returned; the caller has not committed: a dashboard request meanwhile caches what it sees
		_, err := e.s.TrialBalance(context.Background(), e.Tenant, uuid.Nil, from, e.today(), true)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := e.balance(t, "6900", Date{}); got != 70000 {
		t.Fatalf("trial balance after the caller's commit shows 6900 = %d (stale cache), want 70000", got)
	}
}
