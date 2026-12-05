package books

// Independent adversarial review (2026-11-21). Every test here failed against the implementation as delivered and
// passes with its fix; kb/architecture/modules/books.md §11 (testing) and §13 (change history) summarise them.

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

// lastPayload returns the data of the newest outbox event of a type.
func (e *testEnv) lastPayload(t *testing.T, typ string) map[string]any {
	t.Helper()
	var raw []byte
	if err := e.DB.InTenantReadTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(e.ctx, `SELECT data FROM platform.outbox WHERE type = $1 ORDER BY created_at DESC, id DESC LIMIT 1`, typ).Scan(&raw)
	}); err != nil {
		t.Fatalf("outbox %s: %v", typ, err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestReviewEveryBooksTableIsTenantIsolated: every table of the books schema is enrolled with forced RLS, and a
// second tenant sees none of a fully seeded tenant's rows.
func TestReviewEveryBooksTableIsTenantIsolated(t *testing.T) {
	e := newTestEnv(t)
	if err := e.s.seed(e.ctx, e.Tenant); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// a posting rejection and an order mark so those tables have rows too
	_, _ = e.s.Post(e.ctx, e.Tenant, PostInput{SourceModule: "pulse", SourceRef: "x:1", Automated: true,
		Lines: []PostLine{{AccountCode: "9999", Debit: 1}, {AccountCode: "1101", Credit: 1}}})
	e.publish(t, EvOrderCancelled, time.Time{}, orderEvent(uuid.New(), uuid.New(), "SO-RLS", nil))
	e.drain(t)

	var tables []string
	if err := e.DB.InTenantReadTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(e.ctx, `SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'books' AND c.relkind IN ('r','p') ORDER BY c.relname`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var rls, force bool
			if err := rows.Scan(&name, &rls, &force); err != nil {
				return err
			}
			if !rls || !force {
				t.Errorf("books.%s: row level security enabled=%v forced=%v", name, rls, force)
			}
			tables = append(tables, name)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if len(tables) < 18 {
		t.Fatalf("only %d books tables found: %v", len(tables), tables)
	}
	other := testkit.NewTenant(t, e.DB)
	empty := 0
	for _, tbl := range tables {
		q := `SELECT count(*) FROM books.` + pgx.Identifier{tbl}.Sanitize()[1:len(pgx.Identifier{tbl}.Sanitize())-1]
		if mine := e.count(t, q); mine == 0 {
			empty++
		}
		var n int
		if err := e.DB.InTenantReadTx(e.ctx, other, func(tx pgx.Tx) error { return tx.QueryRow(e.ctx, q).Scan(&n) }); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("tenant leak: another tenant sees %d rows of books.%s", n, tbl)
		}
	}
	if empty > 0 {
		t.Logf("%d books tables had no seeded rows", empty)
	}
	// and over HTTP
	rec := e.Do(t, "GET", "/v1/books/invoices", e.TokenFor(t, other, uuid.New(), "owner"), nil)
	testkit.Status(t, rec, http.StatusOK)
	if page := testkit.JSON[struct{ Data []Invoice }](t, rec); len(page.Data) != 0 {
		t.Fatalf("tenant leak over HTTP: %d invoices", len(page.Data))
	}
}

// TestReviewLockPeriodSerialisesWithConcurrentPosting: a posting racing books.lock_period must not commit an
// entry dated inside the range that the lock just closed (BUG: plain read of companies.lock_date).
func TestReviewLockPeriodSerialisesWithConcurrentPosting(t *testing.T) {
	e := newTestEnv(t)
	c := e.company(t)
	e.post(t, NewDate(2026, 10, 1), "1101", "3100", 1_000)

	locked, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() { // the lock transaction: holds the company row update open until released
		done <- e.DB.InTenantTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
			if _, err := tx.Exec(e.ctx, `UPDATE books.companies SET lock_date = '2026-10-31', updated_at = now() WHERE id = $1`, c.ID); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	posted := make(chan error, 1)
	go func() {
		_, err := e.s.PostManual(e.ctx, e.Tenant, ManualEntryInput{JournalCode: "MISC", Date: NewDate(2026, 10, 15), Memo: "racing",
			Lines: []ManualEntryLine{{AccountCode: "6900", DebitMinor: 500}, {AccountCode: "1101", CreditMinor: 500}}}, "")
		posted <- err
	}()
	select {
	case err := <-posted:
		close(release)
		<-done
		t.Fatalf("the posting did not wait for the in-flight lock (err=%v): an entry dated 2026-10-15 committed next to a lock through 2026-10-31", err)
	case <-time.After(400 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	err := <-posted
	if !apperr.HasCode(err, "period_locked") {
		t.Fatalf("racing posting: want period_locked, got %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM books.journal_entries WHERE entry_date = '2026-10-15'`); n != 0 {
		t.Fatalf("%d entries inside the locked range", n)
	}
}

// TestReviewCustomerReturnsRestoreInventoryPerReturn: two partial customer returns (RMAs) of one delivered order
// each put their goods back on the books (BUG: both shared the refusal key order:<id>:cogs_return, so the second
// return was silently dropped while stock counted it back on hand).
func TestReviewCustomerReturnsRestoreInventoryPerReturn(t *testing.T) {
	e := newTestEnv(t)
	order, contact := uuid.New(), uuid.New()
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	e.publish(t, EvOrderDispatched, day, orderEvent(order, contact, "SO-RMA", map[string]any{"dispatched_at": day}))
	e.publish(t, EvOrderDelivered, day.Add(24*time.Hour), orderEvent(order, contact, "SO-RMA",
		map[string]any{"delivered_at": day.Add(24 * time.Hour), "cod_collected_minor": 257000}))
	e.drain(t)
	if e.balance(t, "1140", Date{}) != -104000 {
		t.Fatalf("COGS not posted: 1140 = %d", e.balance(t, "1140", Date{}))
	}
	product := uuid.NewSHA1(uuid.NameSpaceOID, []byte("DT-HOOD-001-M"))
	for i, rma := range []uuid.UUID{uuid.New(), uuid.New()} {
		move := map[string]any{"move_id": uuid.New(), "operation_id": uuid.New(), "kind": "return", "order_id": order,
			"ref": "order:" + order.String() + ":rma:" + rma.String(), "currency": "BDT", "total_cost_minor": 52000,
			"done_at": day.Add(time.Duration(72+i*24) * time.Hour),
			"lines":   []map[string]any{{"product_id": product, "qty": "1", "unit_cost_minor": 52000, "line_cost_minor": 52000}}}
		e.publish(t, EvStockMoveDone, day.Add(time.Duration(72+i*24)*time.Hour), move)
		e.drain(t)
		// redelivery of the same move changes nothing
		e.publish(t, EvStockMoveDone, day.Add(time.Duration(72+i*24)*time.Hour), move)
		e.drain(t)
	}
	if got := e.balance(t, "1140", Date{}); got != 0 {
		t.Fatalf("inventory after two returns of one hoodie each: %d, want 0", got)
	}
	if got := e.balance(t, "5100", Date{}); got != 0 {
		t.Fatalf("COGS after both hoodies came back: %d, want 0", got)
	}
	e.assertBooksSound(t)
}

// TestReviewCourierReturnStillSharesRefusalKey: the refusal path keeps a single COGS reversal when stock's
// courier return (ref = the reservation ref "order:<id>") and books' own refusal handler both fire.
func TestReviewCourierReturnStillSharesRefusalKey(t *testing.T) {
	e := newTestEnv(t)
	order, contact := uuid.New(), uuid.New()
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	e.publish(t, EvOrderDispatched, day, orderEvent(order, contact, "SO-RTO", nil))
	e.drain(t)
	e.publish(t, EvStockMoveDone, day.Add(time.Hour), map[string]any{"move_id": uuid.New(), "kind": "return", "order_id": order,
		"ref": "order:" + order.String(), "currency": "BDT", "total_cost_minor": 104000})
	e.publish(t, EvOrderRefused, day.Add(2*time.Hour), orderEvent(order, contact, "SO-RTO", map[string]any{"refused_at": day.Add(2 * time.Hour)}))
	e.drain(t)
	if e.balance(t, "1140", Date{}) != 0 || e.balance(t, "5100", Date{}) != 0 {
		t.Fatalf("courier return: 1140 %d 5100 %d", e.balance(t, "1140", Date{}), e.balance(t, "5100", Date{}))
	}
	e.assertBooksSound(t)
}

// TestReviewCustomerReturnRefundIssuesCreditNote: sales.return.refunded (customer return of a delivered order)
// credits the refunded amount — revenue and output VAT go down — and the refund payment settles the credit note
// (BUG: books did not consume the event, so refunds of delivered orders never reached revenue or VAT).
func TestReviewCustomerReturnRefundIssuesCreditNote(t *testing.T) {
	e := newTestEnv(t)
	order, contact := uuid.New(), uuid.New()
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	e.publish(t, EvOrderDispatched, day, orderEvent(order, contact, "SO-REF", nil))
	e.publish(t, EvOrderDelivered, day.Add(24*time.Hour), orderEvent(order, contact, "SO-REF",
		map[string]any{"delivered_at": day.Add(24 * time.Hour), "cod_collected_minor": 257000}))
	e.drain(t)
	inv, ok := e.orderInvoice(t, order)
	if !ok || inv.State != InvPaid {
		t.Fatalf("delivered invoice %+v", inv)
	}
	product := uuid.NewSHA1(uuid.NameSpaceOID, []byte("DT-HOOD-001-M"))
	ret := uuid.New()
	refunded := map[string]any{"return_id": ret, "number": "RMA-2026-000001", "order_id": order, "order_number": "SO-REF",
		"state": "refunded", "origin": "customer", "reason": "too small", "restock": true, "currency": "BDT", "refund_minor": 125000,
		"contact_id": contact, "occurred_at": day.Add(96 * time.Hour),
		"lines": []map[string]any{{"order_line_id": uuid.New(), "product_id": product, "sku": "DT-HOOD-001-M", "qty": "1", "refund_minor": 125000}}}
	e.publish(t, EvReturnRefunded, day.Add(96*time.Hour), refunded)
	e.drain(t)
	e.publish(t, EvReturnRefunded, day.Add(97*time.Hour), refunded) // redelivered with a new event id
	e.drain(t)

	cns, err := e.s.ListInvoices(e.ctx, e.Tenant, InvoiceFilter{Kind: KindOutRefund, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(cns) != 1 {
		t.Fatalf("want one credit note for the refund, got %d", len(cns))
	}
	cn := cns[0]
	if cn.TotalMinor != 125000 || cn.OriginInvoiceID == nil || *cn.OriginInvoiceID != inv.ID || cn.IssueDate.String() != "2026-11-14" {
		t.Fatalf("credit note %+v", cn)
	}
	// the hoodie line carried ৳326.09 VAT on ৳2,500.00: half of it is credited (round half away: 16,304.5 → 16,305)
	if cn.TaxMinor != 16305 || cn.SubtotalMinor != 108695 {
		t.Fatalf("credit note split: net %d tax %d", cn.SubtotalMinor, cn.TaxMinor)
	}
	if e.balance(t, "4100", Date{}) != 217391-108695 || e.balance(t, "2210", Date{}) != 32609-16305 {
		t.Fatalf("revenue %d VAT %d after the refund", e.balance(t, "4100", Date{}), e.balance(t, "2210", Date{}))
	}
	if p := e.lastPayload(t, EventCreditNoteIssued); p["total_minor"].(float64) != 125000 || p["order_id"] != order.String() {
		t.Fatalf("credit note event %v", p)
	}
	// the invoice was already paid (COD): the credit note is a customer credit until the refund is paid out
	if cn.AmountDueMinor != 125000 || e.balance(t, "1120", Date{}) != -125000 {
		t.Fatalf("credit note due %d, AR %d", cn.AmountDueMinor, e.balance(t, "1120", Date{}))
	}
	rec := e.Do(t, "POST", "/v1/books/invoices/"+cn.ID.String()+"/payments", e.Token(t, "accountant"),
		map[string]any{"method": "bkash", "amount_minor": 125000, "ref": "BKREF-RMA1", "date": "2026-11-15"})
	testkit.Status(t, rec, http.StatusCreated)
	if p := testkit.JSON[Payment](t, rec); p.Direction != DirOutbound {
		t.Fatalf("refund direction %s", p.Direction)
	}
	cn, _ = e.s.GetInvoice(e.ctx, e.Tenant, cn.ID)
	if cn.State != InvPaid || e.balance(t, "1120", Date{}) != 0 || e.balance(t, "1150", Date{}) != -125000 {
		t.Fatalf("refund: credit note %s, AR %d, bKash %d", cn.State, e.balance(t, "1120", Date{}), e.balance(t, "1150", Date{}))
	}
	// a second partial refund of the remaining hoodie credits the rest of that line only
	refunded["return_id"], refunded["refund_minor"] = uuid.New(), int64(125000)
	e.publish(t, EvReturnRefunded, day.Add(120*time.Hour), refunded)
	e.drain(t)
	if e.balance(t, "4100", Date{}) != 0 || e.balance(t, "2210", Date{}) != 0 || e.balance(t, "4150", Date{}) != 7000 {
		t.Fatalf("after both hoodies: revenue %d VAT %d delivery %d", e.balance(t, "4100", Date{}), e.balance(t, "2210", Date{}),
			e.balance(t, "4150", Date{}))
	}
	e.assertBooksSound(t)
}

// TestReviewEntryPostedPayloadCurrencyIsBase: books.journal_entry.posted carries base-currency line amounts, so its
// currency must be the base currency (BUG: it named the transaction currency next to BDT amounts).
func TestReviewEntryPostedPayloadCurrencyIsBase(t *testing.T) {
	e := newTestEnv(t)
	if err := e.Deps.Flags.Set(e.ctx, &e.Tenant, FlagMultiCurrency, true, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.PostManual(e.ctx, e.Tenant, ManualEntryInput{JournalCode: "MISC", Date: NewDate(2026, 11, 10), Currency: "USD",
		FXRate: Rate(120 * RateScale), Lines: []ManualEntryLine{{AccountCode: "6450", DebitMinor: 1000}, {AccountCode: "1110", CreditMinor: 1000}}}, ""); err != nil {
		t.Fatal(err)
	}
	p := e.lastPayload(t, EventEntryPosted)
	lines := p["lines"].([]any)
	if l0 := lines[0].(map[string]any); l0["debit_minor"].(float64) != 120000 {
		t.Fatalf("line amounts are not base: %v", l0)
	}
	if p["currency"] != "BDT" || p["transaction_currency"] != "USD" || p["fx_rate"] != "120" {
		t.Fatalf("payload currency %v / transaction_currency %v / fx_rate %v", p["currency"], p["transaction_currency"], p["fx_rate"])
	}
}

// TestReviewAgedReceivablesAsOfPastDate: an aged report as of a past date shows what was open then (BUG: it used
// today's amount_paid/state, so an invoice paid later vanished from historical ageing).
func TestReviewAgedReceivablesAsOfPastDate(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	rec := e.Do(t, "POST", "/v1/books/invoices", tok, map[string]any{"kind": "out_invoice", "partner_name": "Rangdhonu Boutique",
		"issue_date": "2026-10-01", "due_date": "2026-10-08", "post": true,
		"lines": []map[string]any{{"description": "Panjabi", "qty": "10", "unit_price_minor": 100000, "tax_code": "VAT15"}}})
	testkit.Status(t, rec, http.StatusCreated)
	inv := testkit.JSON[Invoice](t, rec)
	rec = e.Do(t, "POST", "/v1/books/invoices/"+inv.ID.String()+"/payments", tok,
		map[string]any{"method": "bank", "amount_minor": 400000, "date": "2026-10-20", "ref": "DBBL-1"})
	testkit.Status(t, rec, http.StatusCreated)
	rec = e.Do(t, "POST", "/v1/books/invoices/"+inv.ID.String()+"/payments", tok,
		map[string]any{"method": "bank", "amount_minor": 750000, "date": "2026-11-10", "ref": "DBBL-2"})
	testkit.Status(t, rec, http.StatusCreated)

	for _, c := range []struct {
		asOf string
		due  int64
	}{{"2026-09-30", 0}, {"2026-10-15", 1150000}, {"2026-10-25", 750000}, {"2026-11-12", 0}} {
		rep, err := e.s.Aged(e.ctx, e.Tenant, "receivable", MustDate(c.asOf))
		if err != nil {
			t.Fatal(err)
		}
		if rep.TotalMinor != c.due {
			t.Errorf("aged receivables as of %s: %d, want %d (%+v)", c.asOf, rep.TotalMinor, c.due, rep.Items)
		}
	}
}

// TestReviewInvoiceCannotReturnToDraft: the database refuses to flip a posted invoice back to draft (BUG: the
// guard froze the amounts but not the state, re-opening its lines for edits under a posted entry).
func TestReviewInvoiceCannotReturnToDraft(t *testing.T) {
	e := newTestEnv(t)
	v, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{Kind: KindOutInvoice, PartnerName: "X", Post: true,
		Lines: []InvoiceLineInput{{Description: "x", Qty: 1_0000, UnitPriceMinor: 1000}}})
	if err != nil {
		t.Fatal(err)
	}
	err = e.DB.InTenantTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(e.ctx, `UPDATE books.invoices SET state = 'draft' WHERE id = $1`, v.ID)
		return err
	})
	if !apperr.HasCode(mapPgErr(err), ErrInvoiceFrozen.Code) {
		t.Fatalf("posted → draft: %v", err)
	}
}

// TestReviewAccountParentCycleRejected: re-parenting must not create a cycle in the chart (BUG: only self-parenting
// was refused).
func TestReviewAccountParentCycleRejected(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	rec := e.Do(t, "POST", "/v1/books/accounts", tok, map[string]any{"code": "6901", "name": "Events", "type": "expense"})
	testkit.Status(t, rec, http.StatusCreated)
	a := testkit.JSON[Account](t, rec)
	rec = e.Do(t, "POST", "/v1/books/accounts", tok, map[string]any{"code": "6902", "name": "Fair stalls", "type": "expense", "parent_id": a.ID})
	testkit.Status(t, rec, http.StatusCreated)
	b := testkit.JSON[Account](t, rec)
	rec = e.Do(t, "POST", "/v1/books/accounts", tok, map[string]any{"code": "6903", "name": "Fair stall rent", "type": "expense", "parent_id": b.ID})
	testkit.Status(t, rec, http.StatusCreated)
	c := testkit.JSON[Account](t, rec)
	rec = e.Do(t, "PATCH", "/v1/books/accounts/"+a.ID.String(), tok, map[string]any{"parent_id": c.ID})
	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("cycle 6901 → 6903 → 6902 → 6901 accepted: %d %s", rec.Code, rec.Body.String())
	}
}

// TestReviewInboundPaymentReferenceReuse: an inbound payment whose (method, ref) was already recorded with another
// amount is a conflict, not a silent replay of the first payment (BUG: the second payment vanished with 201).
func TestReviewInboundPaymentReferenceReuse(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	body := map[string]any{"method": "bkash", "amount_minor": 50000, "ref": "BK8N4X2", "partner_name": "Walk-in"}
	rec := e.Do(t, "POST", "/v1/books/payments", tok, body)
	testkit.Status(t, rec, http.StatusCreated)
	first := testkit.JSON[Payment](t, rec)
	rec = e.Do(t, "POST", "/v1/books/payments", tok, body) // a true replay returns the same payment
	if p := testkit.JSON[Payment](t, rec); rec.Code >= 300 || p.ID != first.ID {
		t.Fatalf("replay: %d %s", rec.Code, rec.Body.String())
	}
	body["amount_minor"] = 90000
	rec = e.Do(t, "POST", "/v1/books/payments", tok, body)
	if rec.Code != http.StatusConflict || testkit.ProblemCode(rec) != "duplicate_reference" {
		t.Fatalf("same trx id, other amount: %d %s", rec.Code, rec.Body.String())
	}
	if n := e.count(t, `SELECT count(*) FROM books.payments`); n != 1 {
		t.Fatalf("%d payments", n)
	}
}

// TestReviewForeignCurrencySettlementBooksRealisedFX: a USD invoice paid at another rate leaves no base-currency
// residue on AR; the difference is a realised FX gain/loss, undone with the allocation (BUG: AR kept the
// difference forever although the invoice showed paid).
func TestReviewForeignCurrencySettlementBooksRealisedFX(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	if err := e.Deps.Flags.Set(e.ctx, &e.Tenant, FlagMultiCurrency, true, "test"); err != nil {
		t.Fatal(err)
	}
	for _, r := range []map[string]any{{"date": "2026-11-01", "rate": "120"}, {"date": "2026-11-15", "rate": "122"}, {"date": "2026-11-16", "rate": "119"}} {
		r["from_currency"], r["to_currency"] = "USD", "BDT"
		testkit.Status(t, e.Do(t, "POST", "/v1/books/fx-rates", tok, r), http.StatusCreated)
	}
	invoice := func(n string) Invoice {
		rec := e.Do(t, "POST", "/v1/books/invoices", tok, map[string]any{"kind": "out_invoice", "partner_name": "Bengal Crafts UK " + n,
			"issue_date": "2026-11-05", "currency": "USD", "post": true,
			"lines": []map[string]any{{"description": "Nakshi kantha", "qty": "1", "unit_price_minor": 10000, "tax_code": "VAT0"}}})
		testkit.Status(t, rec, http.StatusCreated)
		return testkit.JSON[Invoice](t, rec)
	}
	// direct payment at a higher rate: gain
	a := invoice("A")
	if e.balance(t, "1120", Date{}) != 1_200_000 {
		t.Fatalf("AR %d", e.balance(t, "1120", Date{}))
	}
	rec := e.Do(t, "POST", "/v1/books/invoices/"+a.ID.String()+"/payments", tok, map[string]any{"method": "bank", "amount_minor": 10000, "date": "2026-11-15"})
	testkit.Status(t, rec, http.StatusCreated)
	pay := testkit.JSON[Payment](t, rec)
	if e.balance(t, "1110", Date{}) != 1_220_000 || e.balance(t, "1120", Date{}) != 0 || e.balance(t, "4930", Date{}) != 20_000 {
		t.Fatalf("realised gain: bank %d AR %d fx gain %d", e.balance(t, "1110", Date{}), e.balance(t, "1120", Date{}), e.balance(t, "4930", Date{}))
	}
	// cancelling the payment undoes the gain with the allocation
	testkit.Status(t, e.Do(t, "POST", "/v1/books/payments/"+pay.ID.String()+"/cancel", tok, map[string]any{"reason": "bounced"}), http.StatusOK)
	if e.balance(t, "1120", Date{}) != 1_200_000 || e.balance(t, "4930", Date{}) != 0 {
		t.Fatalf("after cancel: AR %d fx gain %d", e.balance(t, "1120", Date{}), e.balance(t, "4930", Date{}))
	}
	// an advance received at a lower rate, applied later: loss, and the advance account clears exactly
	b := invoice("B")
	rec = e.Do(t, "POST", "/v1/books/payments", tok, map[string]any{"method": "bank", "amount_minor": 10000, "currency": "USD",
		"date": "2026-11-16", "partner_name": "Bengal Crafts UK B"})
	testkit.Status(t, rec, http.StatusCreated)
	adv := testkit.JSON[Payment](t, rec)
	rec = e.Do(t, "POST", "/v1/books/payments/"+adv.ID.String()+"/allocate", tok, map[string]any{"invoice_id": b.ID})
	testkit.Status(t, rec, http.StatusOK)
	if e.balance(t, "2310", Date{}) != 0 || e.balance(t, "6950", Date{}) != 10_000 {
		t.Fatalf("advance applied: 2310 %d fx loss %d", e.balance(t, "2310", Date{}), e.balance(t, "6950", Date{}))
	}
	if e.balance(t, "1120", Date{}) != 1_200_000 { // invoice A is open again, B is settled
		t.Fatalf("AR %d", e.balance(t, "1120", Date{}))
	}
	e.assertBooksSound(t)
}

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
