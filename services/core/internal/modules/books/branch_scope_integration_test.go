package books

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Branch-scoped roles (public beta, track B2): a branch manager of CTG reads CTG's entries and CTG's profit and loss
// (unasked: the lone branch; MAIN's: refused) and none of the company-wide statements, which have no branch form; a
// scoped writer posts and reverses within their branches only.
func TestBranchScopedLedgerIsolation(t *testing.T) {
	e := newTestEnv(t)
	def := contracts.DefaultBranchID(e.Tenant)
	ctg := uuid.New()

	mainEntry := e.post(t, NewDate(2026, 11, 2), "6420", "1110", 50_000)
	ctgEntry, err := e.s.PostManual(e.ctx, e.Tenant, ManualEntryInput{JournalCode: "MISC", Date: NewDate(2026, 11, 3), Memo: "ctg rent",
		BranchID: &ctg, Lines: []ManualEntryLine{{AccountCode: "6420", DebitMinor: 80_000}, {AccountCode: "1110", CreditMinor: 80_000}}}, "")
	must.NoErr(t, err)
	scoped := httpx.WithPrincipal(e.ctx, httpx.Principal{TenantID: e.Tenant, Roles: []string{"branch_manager"}, BranchIDs: []uuid.UUID{ctg}})
	forbidden := func(err error) {
		t.Helper()
		if a := apperr.From(err); a == nil || a.Status() != 403 || a.Code != "branch_forbidden" {
			t.Fatalf("err = %v, want 403 branch_forbidden", err)
		}
	}

	// entries: CTG's only
	list, err := e.s.ListEntries(scoped, e.Tenant, EntryFilter{Limit: 50})
	if err != nil || len(list) != 1 || list[0].ID != ctgEntry.ID {
		t.Fatalf("scoped entries = %+v, %v", list, err)
	}
	if _, err := e.s.GetEntry(scoped, e.Tenant, mainEntry.ID); err == nil {
		t.Fatal("MAIN entry read by a CTG manager")
	} else {
		forbidden(err)
	}
	if _, err := e.s.GetEntry(scoped, e.Tenant, ctgEntry.ID); err != nil {
		t.Fatal(err)
	}
	all, err := e.s.ListEntries(e.ctx, e.Tenant, EntryFilter{Limit: 50})
	if err != nil || len(all) < 2 {
		t.Fatalf("unscoped entries = %d, %v", len(all), err)
	}

	// the profit and loss: the lone branch unasked, MAIN refused, the workspace's never
	pl, err := e.s.ProfitAndLoss(scoped, e.Tenant, uuid.Nil, NewDate(2026, 11, 1), NewDate(2026, 11, 30), nil)
	if err != nil || pl.BranchID == nil || *pl.BranchID != ctg {
		t.Fatalf("scoped P&L = %+v, %v", pl.BranchID, err)
	}
	if pl.NetProfitMinor != -80_000 {
		t.Fatalf("CTG P&L net = %d, want -80,000 (CTG's rent only)", pl.NetProfitMinor)
	}
	_, err = e.s.ProfitAndLoss(scoped, e.Tenant, uuid.Nil, NewDate(2026, 11, 1), NewDate(2026, 11, 30), &def)
	forbidden(err)
	two := httpx.WithPrincipal(e.ctx, httpx.Principal{TenantID: e.Tenant, BranchIDs: []uuid.UUID{ctg, uuid.New()}})
	_, err = e.s.ProfitAndLoss(two, e.Tenant, uuid.Nil, NewDate(2026, 11, 1), NewDate(2026, 11, 30), nil)
	forbidden(err) // two branches: name one

	// over HTTP: the branch manager's P&L answers, the company-wide statements do not
	tok := e.BranchToken(t, []string{"branch_manager"}, ctg)
	rec := e.Do(t, "GET", "/v1/books/reports/profit-and-loss?from=2026-11-01&to=2026-11-30", tok, nil)
	if got := testkit.StatusJSON[ProfitAndLoss](t, rec, 200); got.BranchID == nil || *got.BranchID != ctg {
		t.Fatalf("HTTP scoped P&L branch = %v", got.BranchID)
	}
	for _, path := range []string{"/reports/profit-and-loss?from=2026-11-01&to=2026-11-30&branch_id=" + def.String(), "/reports/balance-sheet?as_of=2026-11-30",
		"/reports/trial-balance?from=2026-11-01&to=2026-11-30", "/reports/general-ledger?from=2026-11-01&to=2026-11-30", "/reports/summary",
		"/reports/aged-receivables", "/reports/vat-summary?from=2026-11-01&to=2026-11-30", "/entries/" + mainEntry.ID.String()} {
		rec := e.Do(t, "GET", "/v1/books"+path, tok, nil)
		if rec.Code != 403 || testkit.ProblemCode(rec) != "branch_forbidden" {
			t.Fatalf("GET %s as a CTG manager = %d %s, want 403 branch_forbidden", path, rec.Code, rec.Body)
		}
	}
	rec = e.Do(t, "GET", "/v1/books/entries", tok, nil)
	if page := testkit.StatusJSON[struct{ Data []Entry }](t, rec, 200); len(page.Data) != 1 || page.Data[0].ID != ctgEntry.ID {
		t.Fatalf("HTTP scoped entries = %+v", page.Data)
	}

	// writes (review fix): a manual entry under MAIN — named, or by default — is refused before anything is posted,
	// and so is reversing MAIN's entry; under CTG both land
	before, err := e.s.ListEntries(e.ctx, e.Tenant, EntryFilter{Limit: 50})
	must.NoErr(t, err)
	manual := func(branch *uuid.UUID) ManualEntryInput {
		return ManualEntryInput{JournalCode: "MISC", Date: NewDate(2026, 11, 4), Memo: "scoped post", BranchID: branch,
			Lines: []ManualEntryLine{{AccountCode: "6420", DebitMinor: 1_000}, {AccountCode: "1110", CreditMinor: 1_000}}}
	}
	_, err = e.s.PostManual(scoped, e.Tenant, manual(&def), "")
	forbidden(err)
	_, err = e.s.PostManual(scoped, e.Tenant, manual(nil), "")
	forbidden(err)
	_, err = e.s.Reverse(scoped, e.Tenant, mainEntry.ID, ReverseInput{Date: NewDate(2026, 11, 5), Reason: "not ours"})
	forbidden(err)
	after, err := e.s.ListEntries(e.ctx, e.Tenant, EntryFilter{Limit: 50})
	if err != nil || len(after) != len(before) {
		t.Fatalf("refused writes left entries: %d → %d, %v", len(before), len(after), err)
	}
	if orig, err := e.s.GetEntry(e.ctx, e.Tenant, mainEntry.ID); err != nil || orig.State != "posted" {
		t.Fatalf("MAIN entry after a refused reversal = %s, %v", orig.State, err)
	}
	posted, err := e.s.PostManual(scoped, e.Tenant, manual(&ctg), "")
	if err != nil || posted.BranchID != ctg {
		t.Fatalf("scoped CTG post = %v, %v", posted.BranchID, err)
	}
	if rev, err := e.s.Reverse(scoped, e.Tenant, posted.ID, ReverseInput{Date: NewDate(2026, 11, 5), Reason: "ours"}); err != nil || rev.BranchID != ctg {
		t.Fatalf("scoped CTG reversal = %v, %v", rev.BranchID, err)
	}
}
