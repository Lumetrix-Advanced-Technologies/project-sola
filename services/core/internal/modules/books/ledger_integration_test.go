package books

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// post posts a simple two-line manual entry through the service.
func (e *testEnv) post(t *testing.T, date Date, debit, credit string, minor int64) Entry {
	t.Helper()
	ent, err := e.s.PostManual(e.ctx, e.Tenant, ManualEntryInput{JournalCode: "MISC", Date: date, Memo: "test",
		Lines: []ManualEntryLine{{AccountCode: debit, DebitMinor: minor}, {AccountCode: credit, CreditMinor: minor}}}, "")
	if err != nil {
		t.Fatalf("post %s/%s %d on %s: %v", debit, credit, minor, date, err)
	}
	return ent
}

func (e *testEnv) setSettings(t *testing.T, values map[string]any) {
	t.Helper()
	if _, err := e.Deps.Settings.Set(e.ctx, &e.Tenant, ModuleID, values, "test"); err != nil {
		t.Fatalf("settings: %v", err)
	}
}

func TestBalanceTriggerRejectsUnbalancedEntryAtCommit(t *testing.T) {
	e := newTestEnv(t)
	ok := e.post(t, NewDate(2026, 11, 1), "1101", "3100", 50_000)

	// 1) a valid entry plus a stray line inserted in the same transaction: the insert itself succeeds (the
	//    constraint trigger is deferred) but COMMIT fails.
	var inserted bool
	err := e.DB.InTenantTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		ctx := withTx(e.ctx, tx)
		res, err := e.s.postTx(ctx, tx, e.Tenant, PostInput{Date: NewDate(2026, 11, 2), Memo: "will be unbalanced",
			Lines: []PostLine{{AccountCode: "1101", Debit: 1000}, {AccountCode: "4100", Credit: 1000}}})
		if err != nil {
			return err
		}
		var acct uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT id FROM books.accounts WHERE code = '6900'`).Scan(&acct); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO books.journal_lines (id, tenant_id, entry_id, line_no, company_id, entry_date, account_id,
			debit_minor, credit_minor, currency, amount_currency_minor, created_at)
			VALUES ($1,$2,$3,99,$4,$5,$6,1,0,'BDT',1,now())`, ids.New(), e.Tenant, res.Entry.ID, res.Entry.CompanyID, NewDate(2026, 11, 2), acct); err != nil {
			return err
		}
		inserted = true
		return nil
	})
	if !inserted {
		t.Fatalf("the stray line should insert before commit (deferred trigger): %v", err)
	}
	if err == nil || !(strings.Contains(err.Error(), "unbalanced") || apperr.HasCode(err, "unbalanced_entry")) {
		t.Fatalf("commit of an unbalanced entry: err = %v, want unbalanced", err)
	}

	// 2) an entry row whose lines never arrive (fewer than two lines) fails at commit too.
	err = e.DB.InTenantTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		var journal uuid.UUID
		if err := tx.QueryRow(e.ctx, `SELECT id FROM books.journals WHERE code = 'MISC'`).Scan(&journal); err != nil {
			return err
		}
		_, err := tx.Exec(e.ctx, `INSERT INTO books.journal_entries (id, tenant_id, company_id, journal_id, number, entry_date, currency,
			fx_rate, total_minor, state, created_by, posted_at, created_at, branch_id)
			VALUES ($1,$2,$3,$4,'MISC/2026/999999','2026-11-03','BDT',1,500,'posted','test',now(),now(),platform.default_branch_id($2))`,
			ids.New(), e.Tenant, ok.CompanyID, journal)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "at least two") {
		t.Fatalf("entry without lines: err = %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM books.journal_entries`); n != 1 {
		t.Fatalf("rolled-back entries persisted: %d entries", n)
	}

	// 3) the service refuses unbalanced input before touching the database.
	_, err = e.s.PostManual(e.ctx, e.Tenant, ManualEntryInput{Date: NewDate(2026, 11, 3),
		Lines: []ManualEntryLine{{AccountCode: "1101", DebitMinor: 100}, {AccountCode: "4100", CreditMinor: 90}}}, "")
	if !apperr.HasCode(err, "unbalanced_entry") {
		t.Fatalf("service validation: %v", err)
	}
}

func TestPostedEntriesAreImmutable(t *testing.T) {
	e := newTestEnv(t)
	ent := e.post(t, NewDate(2026, 11, 1), "1101", "3100", 50_000)
	for name, sql := range map[string]string{
		"update line amount":   `UPDATE books.journal_lines SET debit_minor = debit_minor + 1 WHERE entry_id = $1`,
		"delete lines":         `DELETE FROM books.journal_lines WHERE entry_id = $1`,
		"update entry memo":    `UPDATE books.journal_entries SET memo = 'tampered' WHERE id = $1`,
		"delete entry":         `DELETE FROM books.journal_entries WHERE id = $1`,
		"flip state directly":  `UPDATE books.journal_entries SET state = 'reversed', reversed_by = id WHERE id = $1`,
		"flip via fake mirror": `SELECT books.mark_entry_reversed($1, gen_random_uuid(), now())`,
	} {
		err := e.DB.InTenantTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
			_, err := tx.Exec(e.ctx, sql, ent.ID)
			return err
		})
		if err == nil {
			t.Errorf("%s: allowed", name)
		} else if !strings.Contains(err.Error(), "immutable") && !strings.Contains(err.Error(), "reversal") &&
			!strings.Contains(err.Error(), "reversed") && !apperr.HasCode(err, ErrImmutable.Code) {
			t.Errorf("%s: unexpected error %v", name, err)
		}
	}
	got, err := e.s.GetEntry(e.ctx, e.Tenant, ent.ID)
	if err != nil || got.State != "posted" || got.Memo != "test" || got.TotalMinor != 50_000 {
		t.Fatalf("entry changed: %+v %v", got, err)
	}
}

func TestPeriodLock(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	e.post(t, NewDate(2026, 8, 10), "1101", "3100", 10_000)

	// lock August through the HTTP API (books.period.lock)
	rec := e.Do(t, "POST", "/v1/books/fiscal-periods/lock", e.Token(t, "sales"), map[string]any{"through_date": "2026-08-31"})
	testkit.Status(t, rec, http.StatusForbidden)
	rec = e.Do(t, "POST", "/v1/books/fiscal-periods/lock", tok, map[string]any{"through_date": "2026-08-31"})
	testkit.Status(t, rec, http.StatusOK)
	lr := testkit.JSON[LockResult](t, rec)
	names := map[string]bool{}
	for _, p := range lr.LockedPeriods {
		names[p.Name] = true
		if p.EndsOn.After(NewDate(2026, 8, 31)) {
			t.Fatalf("period %s ends after the lock date", p.Name)
		}
	}
	if lr.ThroughDate.String() != "2026-08-31" || !names["2026-07"] || !names["2026-08"] || names["2026-09"] {
		t.Fatalf("lock result %+v", lr)
	}
	rec = e.Do(t, "POST", "/v1/books/fiscal-periods/lock", tok, map[string]any{"through_date": "2026-08-15"})
	testkit.Status(t, rec, http.StatusConflict)
	rec = e.Do(t, "POST", "/v1/books/fiscal-periods/lock", tok, map[string]any{"through_date": "2027-01-31"})
	if rec.Code != http.StatusUnprocessableEntity || testkit.ProblemCode(rec) != "lock_in_future" {
		t.Fatalf("future lock: %d %s", rec.Code, rec.Body.String())
	}

	// manual posting into the locked period fails (422 period_locked) …
	rec = e.Do(t, "POST", "/v1/books/entries", tok, map[string]any{"journal_code": "MISC", "date": "2026-08-20", "memo": "late",
		"lines": []map[string]any{{"account_code": "6900", "debit_minor": 500}, {"account_code": "1101", "credit_minor": 500}}})
	if rec.Code != http.StatusUnprocessableEntity || testkit.ProblemCode(rec) != "period_locked" {
		t.Fatalf("post into locked period: %d %s", rec.Code, rec.Body.String())
	}
	// … and so does a raw insert (database trigger BK003)
	err := e.DB.InTenantTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		c := e.company(t)
		var journal uuid.UUID
		if err := tx.QueryRow(e.ctx, `SELECT id FROM books.journals WHERE code = 'MISC'`).Scan(&journal); err != nil {
			return err
		}
		_, err := tx.Exec(e.ctx, `INSERT INTO books.journal_entries (id, tenant_id, company_id, journal_id, number, entry_date, currency,
			fx_rate, total_minor, state, created_by, posted_at, created_at, branch_id)
			VALUES ($1,$2,$3,$4,'MISC/2026/888888','2026-08-20','BDT',1,500,'posted','test',now(),now(),platform.default_branch_id($2))`,
			ids.New(), e.Tenant, c.ID, journal)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("raw insert into a locked period: %v", err)
	}

	// automated postings (ports, events) move to the first open day (late_posting_policy = next_open_date)
	ledger := ports.MustGet[contracts.Ledger](e.Deps.Ports)
	bdt := func(m int64) money.Amount { return money.New(m, "BDT") }
	in := contracts.JournalEntryInput{Date: time.Date(2026, 8, 20, 12, 0, 0, 0, time.UTC), Memo: "ad spend accrual", SourceModule: "pulse",
		SourceRef: "late:1", Currency: "BDT", Lines: []contracts.JournalLine{{AccountCode: "6210", Debit: bdt(700)}, {AccountCode: "2420", Credit: bdt(700)}}}
	id, err := ledger.Post(e.ctx, e.Tenant, in)
	if err != nil {
		t.Fatalf("automated late posting: %v", err)
	}
	moved, _ := e.s.GetEntry(e.ctx, e.Tenant, id)
	if moved.Date.String() != "2026-09-01" || !strings.Contains(moved.Memo, "moved from locked 2026-08-20") {
		t.Fatalf("late posting not moved: %s %q", moved.Date, moved.Memo)
	}
	// … unless the policy is reject: then it fails and is recorded as a rejection
	e.setSettings(t, map[string]any{"late_posting_policy": "reject"})
	in.SourceRef = "late:2"
	if _, err := ledger.Post(e.ctx, e.Tenant, in); !apperr.HasCode(err, "period_locked") {
		t.Fatalf("reject policy: %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM books.posting_rejections WHERE reason = 'period_closed' AND source_ref = 'late:2'`); n != 1 {
		t.Fatalf("rejection not recorded (%d)", n)
	}

	// soft lock (setting lock_date) blocks manual postings on/before it
	e.setSettings(t, map[string]any{"lock_date": "2026-10-31"})
	if _, err := e.s.PostManual(e.ctx, e.Tenant, ManualEntryInput{Date: NewDate(2026, 10, 15),
		Lines: []ManualEntryLine{{AccountCode: "6900", DebitMinor: 1}, {AccountCode: "1101", CreditMinor: 1}}}, ""); !apperr.HasCode(err, "period_locked") {
		t.Fatalf("soft lock: %v", err)
	}
	e.setSettings(t, map[string]any{})

	// reopen (audited) and post again
	rec = e.Do(t, "POST", "/v1/books/fiscal-periods/reopen", tok, map[string]any{"from_date": "2026-08-01", "reason": "late supplier bill"})
	testkit.Status(t, rec, http.StatusOK)
	e.post(t, NewDate(2026, 8, 20), "6900", "1101", 500)
	ps, err := e.s.Periods(e.ctx, e.Tenant, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Name == "2026-07" && !p.Locked {
			t.Error("July should stay locked")
		}
		if p.Name == "2026-08" && p.Locked {
			t.Error("August should be reopened")
		}
	}
	e.assertBooksSound(t)
}

func TestManualEntryAndReversalOverHTTP(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	body := map[string]any{"journal_code": "BNK", "date": "2026-11-10", "ref": "RENT-2026-11", "memo": "November rent",
		"lines": []map[string]any{
			{"account_code": "6420", "debit_minor": 6_500_000, "description": "rent"},
			{"account_code": "1110", "credit_minor": 6_500_000, "description": "bank"},
		}}
	rec := e.Do(t, "POST", "/v1/books/entries", e.Token(t, "viewer"), body)
	testkit.Status(t, rec, http.StatusForbidden)
	rec = e.Do(t, "POST", "/v1/books/entries", tok, body, "Idempotency-Key", "rent-nov")
	testkit.Status(t, rec, http.StatusCreated)
	ent := testkit.JSON[Entry](t, rec)
	if ent.Number != "BNK/2026/000001" || ent.State != "posted" || ent.TotalMinor != 6_500_000 || len(ent.Lines) != 2 {
		t.Fatalf("entry %+v", ent)
	}
	// unknown account → 422 with a field error
	bad := map[string]any{"date": "2026-11-10", "lines": []map[string]any{{"account_code": "9999", "debit_minor": 1}, {"account_code": "1110", "credit_minor": 1}}}
	rec = e.Do(t, "POST", "/v1/books/entries", tok, bad)
	if rec.Code != http.StatusUnprocessableEntity && rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown account: %d %s", rec.Code, rec.Body.String())
	}

	// reverse: mirror entry, original flipped to reversed
	rec = e.Do(t, "POST", "/v1/books/entries/"+ent.ID.String()+"/reverse", tok, map[string]any{"reason": "wrong month"})
	testkit.Status(t, rec, http.StatusCreated)
	rev := testkit.JSON[Entry](t, rec)
	if rev.ReversalOf == nil || *rev.ReversalOf != ent.ID || rev.TotalMinor != ent.TotalMinor || rev.Date.String() != "2026-11-10" {
		t.Fatalf("reversal %+v", rev)
	}
	for _, l := range rev.Lines {
		if (l.AccountCode == "6420" && l.CreditMinor != 6_500_000) || (l.AccountCode == "1110" && l.DebitMinor != 6_500_000) {
			t.Fatalf("reversal lines not mirrored: %+v", rev.Lines)
		}
	}
	rec = e.Do(t, "GET", "/v1/books/entries/"+ent.ID.String(), e.Token(t, "viewer"), nil)
	testkit.Status(t, rec, http.StatusOK)
	if got := testkit.JSON[Entry](t, rec); got.State != "reversed" || got.ReversedBy == nil || *got.ReversedBy != rev.ID {
		t.Fatalf("original after reversal %+v", got)
	}
	rec = e.Do(t, "POST", "/v1/books/entries/"+ent.ID.String()+"/reverse", tok, nil)
	if rec.Code != http.StatusConflict || testkit.ProblemCode(rec) != "already_reversed" {
		t.Fatalf("second reversal: %d %s", rec.Code, rec.Body.String())
	}
	rec = e.Do(t, "POST", "/v1/books/entries/"+rev.ID.String()+"/reverse", tok, nil)
	testkit.Status(t, rec, http.StatusConflict)
	if e.balance(t, "6420", Date{}) != 0 || e.balance(t, "1110", Date{}) != 0 {
		t.Fatal("reversal did not cancel the balances")
	}
	if n := e.count(t, `SELECT count(*) FROM platform.outbox WHERE type = $1`, EventEntryReversed); n != 1 {
		t.Fatalf("%s events = %d", EventEntryReversed, n)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.outbox WHERE type = $1`, EventEntryPosted); n != 2 {
		t.Fatalf("%s events = %d", EventEntryPosted, n)
	}

	// listing with filters
	rec = e.Do(t, "GET", "/v1/books/entries?journal=bnk&limit=1", tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	page := testkit.JSON[struct {
		Data       []Entry `json:"data"`
		NextCursor *string `json:"next_cursor"`
	}](t, rec)
	if len(page.Data) != 1 || page.NextCursor == nil {
		t.Fatalf("page %+v", page)
	}
	rec = e.Do(t, "GET", "/v1/books/entries?journal=bnk&limit=1&cursor="+*page.NextCursor, tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	if p2 := testkit.JSON[struct {
		Data []Entry `json:"data"`
	}](t, rec); len(p2.Data) != 1 || p2.Data[0].ID == page.Data[0].ID {
		t.Fatalf("second page %+v", p2)
	}
	e.assertBooksSound(t)
}

func TestLedgerPort(t *testing.T) {
	e := newTestEnv(t)
	ledger := ports.MustGet[contracts.Ledger](e.Deps.Ports)
	bdt := func(m int64) money.Amount { return money.New(m, "BDT") }
	in := contracts.JournalEntryInput{Date: e.s.now(), Memo: "Meta ads top-up", SourceModule: "pulse", SourceRef: "meta:topup:1", Currency: "BDT",
		Lines: []contracts.JournalLine{{AccountCode: "6210", Debit: bdt(250_000)}, {AccountCode: "1110", Credit: bdt(250_000)}}}
	id1, err := ledger.Post(e.ctx, e.Tenant, in)
	if err != nil {
		t.Fatal(err)
	}
	id2, err := ledger.Post(e.ctx, e.Tenant, in)
	if err != nil || id2 != id1 {
		t.Fatalf("Post not idempotent: %s vs %s (%v)", id1, id2, err)
	}
	if got, ok, err := ledger.EntryBySource(e.ctx, e.Tenant, "pulse", "meta:topup:1"); err != nil || !ok || got != id1 {
		t.Fatalf("EntryBySource = %s %v %v", got, ok, err)
	}
	if _, ok, _ := ledger.EntryBySource(e.ctx, e.Tenant, "pulse", "nope"); ok {
		t.Fatal("EntryBySource found a missing ref")
	}
	acc, err := ledger.AccountByCode(e.ctx, e.Tenant, "1150")
	if err != nil || acc.Type != contracts.AccountAsset || acc.Currency != "BDT" || !acc.Active {
		t.Fatalf("AccountByCode = %+v %v", acc, err)
	}
	if _, err := ledger.AccountByCode(e.ctx, e.Tenant, "0000"); !apperr.IsNotFound(err) {
		t.Fatalf("missing account: %v", err)
	}
	bal, err := ledger.BalanceOf(e.ctx, e.Tenant, "6210", e.s.now())
	if err != nil || bal.Balance.Minor != 250_000 || bal.Debit.Minor != 250_000 {
		t.Fatalf("BalanceOf = %+v %v", bal, err)
	}
	bank, _ := ledger.BalanceOf(e.ctx, e.Tenant, "1110", e.s.now())
	if bank.Balance.Minor != -250_000 {
		t.Fatalf("bank balance = %d", bank.Balance.Minor)
	}

	// validation: unbalanced, unknown account, reserved namespace
	bad := in
	bad.SourceRef = "x:1"
	bad.Lines = []contracts.JournalLine{{AccountCode: "6210", Debit: bdt(10)}, {AccountCode: "1110", Credit: bdt(9)}}
	if _, err := ledger.Post(e.ctx, e.Tenant, bad); !apperr.HasCode(err, contracts.ErrUnbalanced.Code) {
		t.Fatalf("unbalanced: %v", err)
	}
	bad.Lines = []contracts.JournalLine{{AccountCode: "6211", Debit: bdt(10)}, {AccountCode: "1110", Credit: bdt(10)}}
	if _, err := ledger.Post(e.ctx, e.Tenant, bad); err == nil || len(apperr.From(err).Fields) == 0 ||
		apperr.From(err).Fields[0].Code != "account_missing" || apperr.From(err).Meta["reason"] != "account_missing" {
		t.Fatalf("unknown account: %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM books.posting_rejections WHERE reason = 'account_missing' AND source_ref = 'x:1'`); n != 1 {
		t.Fatalf("account_missing rejection not recorded (%d)", n)
	}
	bad.SourceModule = "books"
	bad.Lines = in.Lines
	if _, err := ledger.Post(e.ctx, e.Tenant, bad); err == nil {
		t.Fatal("books namespace accepted from the port")
	}

	// reversal through the port: idempotent
	r1, err := ledger.ReverseEntry(e.ctx, e.Tenant, id1, "duplicate top-up")
	if err != nil {
		t.Fatal(err)
	}
	r2, err := ledger.ReverseEntry(e.ctx, e.Tenant, id1, "again")
	if err != nil || r2 != r1 {
		t.Fatalf("ReverseEntry not idempotent: %s %s %v", r1, r2, err)
	}
	if bal, _ := ledger.BalanceOf(e.ctx, e.Tenant, "6210", e.s.now()); bal.Balance.Minor != 0 {
		t.Fatalf("balance after reversal = %d", bal.Balance.Minor)
	}
	// books' own entries cannot be reversed by other modules
	own := e.post(t, e.today(), "1101", "3100", 100)
	if _, err := ledger.ReverseEntry(e.ctx, e.Tenant, own.ID, "x"); !apperr.IsConflict(err) {
		t.Fatalf("reversing a books entry via the port: %v", err)
	}
	// the port joins a caller's transaction: rolled back together
	err = e.DB.InTenantTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		ctx := withTx(e.ctx, tx)
		in2 := in
		in2.SourceRef = "meta:topup:rollback"
		if _, err := ledger.Post(ctx, e.Tenant, in2); err != nil {
			return err
		}
		return errRollback
	})
	if err != errRollback {
		t.Fatalf("tx: %v", err)
	}
	if _, ok, _ := ledger.EntryBySource(e.ctx, e.Tenant, "pulse", "meta:topup:rollback"); ok {
		t.Fatal("posting survived the caller's rollback")
	}
	e.assertBooksSound(t)
}

var errRollback = apperr.Conflict("test_rollback", "rollback")

func TestActions(t *testing.T) {
	e := newTestEnv(t)
	tid := e.Tenant
	call := func(key string, input string) (any, error) {
		return e.m.RunAction(e.ctx, module.ActionCall{Key: key, TenantID: &tid, Input: []byte(input)})
	}
	res, err := call(ActionProvision, `{"company_name":"Dhaka Threads Ltd."}`)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if pr := res.(ProvisionResult); pr.Accounts < 35 || pr.Taxes != 9 || pr.Journals != 7 || pr.CompanyID == uuid.Nil {
		t.Fatalf("provision result %+v", pr)
	}
	if res, err = call(ActionProvision, `{}`); err != nil || res.(ProvisionResult).Accounts != 0 {
		t.Fatalf("second provision should add nothing: %+v %v", res, err)
	}
	if c := e.company(t); c.Name != "Dhaka Threads Ltd." {
		t.Fatalf("company name %q", c.Name)
	}
	e.post(t, NewDate(2026, 9, 10), "1101", "3100", 1000)
	res, err = call(ActionVerifyIntegrity, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if rep := res.(IntegrityReport); !rep.OK || rep.Entries != 1 || rep.DebitMinor != 1000 || !rep.TrialBalanced {
		t.Fatalf("integrity %+v", rep)
	}
	if _, err = call(ActionRebuildCache, `{}`); err != nil {
		t.Fatalf("rebuild cache: %v", err)
	}
	if _, err = call(ActionLockPeriod, `{"through_date":"2026-09-30"}`); err != nil {
		t.Fatalf("lock: %v", err)
	}
	if c := e.company(t); c.LockDate.String() != "2026-09-30" {
		t.Fatalf("lock date %s", c.LockDate)
	}
	if _, err = call(ActionReopenPeriod, `{"from_date":"2026-09-01","reason":"correction"}`); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if c := e.company(t); c.LockDate.String() != "2026-08-31" {
		t.Fatalf("lock date after reopen %s", c.LockDate)
	}
	if _, err = call("books.nope", `{}`); !apperr.IsNotFound(err) {
		t.Fatalf("unknown action: %v", err)
	}
	if _, err = e.m.RunAction(e.ctx, module.ActionCall{Key: ActionRebuildCache}); err == nil {
		t.Fatal("tenant-less action accepted")
	}
	// health
	h := e.m.Health(context.Background())
	if h.Status != module.HealthOK || h.Details["ledger_port"] != true || h.Details["invoicing_port"] != true {
		t.Fatalf("health %+v", h)
	}
	// the nightly integrity job runs and records the result for Health
	e.Clock.Advance(24 * time.Hour)
	e.RunJobs(t, JobIntegrityDaily)
	if h := e.m.Health(context.Background()); h.Details["integrity_checked_tenants"] != 1 {
		t.Fatalf("integrity job did not run: %+v", h.Details)
	}
}

func TestTenantIsolation(t *testing.T) {
	e := newTestEnv(t)
	ent := e.post(t, NewDate(2026, 11, 1), "1101", "3100", 7_777)
	other := testkit.NewTenant(t, e.DB)
	tok := e.TokenFor(t, other, ids.New(), "owner")
	rec := e.Do(t, "GET", "/v1/books/entries/"+ent.ID.String(), tok, nil)
	testkit.Status(t, rec, http.StatusNotFound)
	rec = e.Do(t, "GET", "/v1/books/reports/trial-balance", tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	if tb := testkit.JSON[TrialBalance](t, rec); tb.Totals.DebitMinor != 0 {
		t.Fatalf("other tenant sees ledger totals %d", tb.Totals.DebitMinor)
	}
}
