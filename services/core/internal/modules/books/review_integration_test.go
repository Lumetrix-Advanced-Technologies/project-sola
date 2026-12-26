package books

// Independent adversarial review (2026-11-21). Every test here failed against the implementation as delivered and
// passes with its fix; kb/architecture/modules/books.md §11 (testing) and §13 (change history) summarise them.

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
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
