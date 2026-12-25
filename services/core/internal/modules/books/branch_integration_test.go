package books

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// The branch dimension on the ledger (public beta, track B1): every entry and every line carries a branch — the one
// the source names, else the workspace's default branch under the deterministic id — reversals and credit notes stay
// in their origin's branch, and the profit and loss narrows to one branch.
func TestEntriesCarryTheirBranch(t *testing.T) {
	e := newTestEnv(t)
	def := contracts.DefaultBranchID(e.Tenant)
	ctg := uuid.New()
	day := time.Date(2026, 11, 12, 6, 0, 0, 0, time.UTC)

	// a manual entry without a branch: the default branch; with one: that branch; the lines copy it (trigger)
	plain := e.post(t, NewDate(2026, 11, 2), "6420", "1110", 50_000)
	if plain.BranchID != def {
		t.Fatalf("manual entry branch = %s, want the default %s", plain.BranchID, def)
	}
	branched, err := e.s.PostManual(e.ctx, e.Tenant, ManualEntryInput{JournalCode: "MISC", Date: NewDate(2026, 11, 3), Memo: "ctg rent",
		BranchID: &ctg, Lines: []ManualEntryLine{{AccountCode: "6420", DebitMinor: 80_000}, {AccountCode: "1110", CreditMinor: 80_000}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if branched.BranchID != ctg {
		t.Fatalf("manual entry with branch_id = %s, want %s", branched.BranchID, ctg)
	}
	lineBranches := func(entryID uuid.UUID) map[uuid.UUID]int {
		out := map[uuid.UUID]int{}
		if err := e.DB.InTenantReadTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
			rows, err := tx.Query(e.ctx, `SELECT branch_id FROM books.journal_lines WHERE entry_id = $1`, entryID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var b uuid.UUID
				if err := rows.Scan(&b); err != nil {
					return err
				}
				out[b]++
			}
			return rows.Err()
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if lb := lineBranches(branched.ID); lb[ctg] != 2 || len(lb) != 1 {
		t.Fatalf("lines of the CTG entry carry %v", lb)
	}
	// a reversal is reported where the original was
	rev, err := e.s.Reverse(e.ctx, e.Tenant, branched.ID, ReverseInput{Reason: "wrong month"})
	if err != nil {
		t.Fatal(err)
	}
	if rev.BranchID != ctg {
		t.Fatalf("reversal branch = %s, want %s", rev.BranchID, ctg)
	}

	// order postings follow the order's branch: invoice (revenue), COGS, credit note, return fee
	order, contact := uuid.New(), uuid.New()
	e.publish(t, EvOrderDispatched, day, orderEvent(order, contact, "SO-9", map[string]any{"dispatched_at": day, "branch_id": ctg}))
	e.drain(t)
	inv, ok := e.orderInvoice(t, order)
	if !ok || inv.BranchID != ctg || inv.EntryID == nil {
		t.Fatalf("order invoice = %+v (found %v)", inv, ok)
	}
	invEntry, err := e.s.GetEntry(e.ctx, e.Tenant, *inv.EntryID)
	if err != nil || invEntry.BranchID != ctg {
		t.Fatalf("invoice entry branch = %s (%v), want %s", invEntry.BranchID, err, ctg)
	}
	var cogsBranch uuid.UUID
	if err := e.DB.InTenantReadTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(e.ctx, `SELECT branch_id FROM books.journal_entries WHERE source_ref = $1`, refCOGS(order)).Scan(&cogsBranch)
	}); err != nil || cogsBranch != ctg {
		t.Fatalf("COGS entry branch = %s (%v), want %s", cogsBranch, err, ctg)
	}
	// while the sale stands, the CTG P&L shows its revenue and cost of sales; the default branch's shows none of it
	sold, err := e.s.ProfitAndLoss(e.ctx, e.Tenant, uuid.Nil, NewDate(2026, 11, 1), NewDate(2026, 11, 30), &ctg)
	if err != nil {
		t.Fatal(err)
	}
	if sold.IncomeMinor != 217391+7000 || sold.ExpenseMinor != 104000 {
		t.Fatalf("CTG P&L after the sale = income %d expense %d, want 224391 / 104000", sold.IncomeMinor, sold.ExpenseMinor)
	}
	if other, err := e.s.ProfitAndLoss(e.ctx, e.Tenant, uuid.Nil, NewDate(2026, 11, 1), NewDate(2026, 11, 30), &def); err != nil || other.IncomeMinor != 0 {
		t.Fatalf("default-branch P&L shows CTG's sale: income %d (%v)", other.IncomeMinor, err)
	}
	e.publish(t, EvOrderReturned, day.Add(72*time.Hour), orderEvent(order, contact, "SO-9", map[string]any{"returned_at": day.Add(72 * time.Hour),
		"branch_id": ctg, "return_fee_minor": 9000, "reason": "customer refused"}))
	e.drain(t)
	var branches []uuid.UUID
	if err := e.DB.InTenantReadTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(e.ctx, `SELECT branch_id FROM books.journal_entries WHERE source_id = $1 OR source_id IN
			(SELECT id FROM books.invoices WHERE order_id = $1)`, order)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var b uuid.UUID
			if err := rows.Scan(&b); err != nil {
				return err
			}
			branches = append(branches, b)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if len(branches) < 4 { // invoice, COGS, COGS reversal, credit note, return fee
		t.Fatalf("order entries = %d", len(branches))
	}
	for _, b := range branches {
		if b != ctg {
			t.Fatalf("an order entry is reported under %s, want %s: %v", b, ctg, branches)
		}
	}

	// a stock move names its branch; one without (older event) lands in the default branch
	e.publish(t, EvStockMoveDone, day, map[string]any{"operation_id": uuid.New(), "kind": "write_off", "ref": "WO-1", "branch_id": ctg,
		"currency": "BDT", "total_cost_minor": 3000, "lines": []map[string]any{{"product_id": uuid.New(), "qty": "1", "unit_cost_minor": 3000}}})
	e.publish(t, EvStockMoveDone, day, map[string]any{"operation_id": uuid.New(), "kind": "write_off", "ref": "WO-2",
		"currency": "BDT", "total_cost_minor": 4000, "lines": []map[string]any{{"product_id": uuid.New(), "qty": "1", "unit_cost_minor": 4000}}})
	e.drain(t)
	count := func(branch uuid.UUID, ref string) int {
		return e.count(t, `SELECT count(*) FROM books.journal_entries WHERE branch_id = $1 AND ref = $2`, branch, ref)
	}
	if count(ctg, "WO-1") != 1 || count(def, "WO-2") != 1 {
		t.Fatalf("write-offs: CTG %d, default %d", count(ctg, "WO-1"), count(def, "WO-2"))
	}

	// the P&L narrows to a branch: the CTG figures exclude the default branch's expense and vice versa
	all, err := e.s.ProfitAndLoss(e.ctx, e.Tenant, uuid.Nil, NewDate(2026, 11, 1), NewDate(2026, 11, 30), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctgPL, err := e.s.ProfitAndLoss(e.ctx, e.Tenant, uuid.Nil, NewDate(2026, 11, 1), NewDate(2026, 11, 30), &ctg)
	if err != nil {
		t.Fatal(err)
	}
	defPL, err := e.s.ProfitAndLoss(e.ctx, e.Tenant, uuid.Nil, NewDate(2026, 11, 1), NewDate(2026, 11, 30), &def)
	if err != nil {
		t.Fatal(err)
	}
	if ctgPL.BranchID == nil || *ctgPL.BranchID != ctg || all.BranchID != nil {
		t.Fatalf("branch markers: all %v ctg %v", all.BranchID, ctgPL.BranchID)
	}
	if ctgPL.ExpenseMinor+defPL.ExpenseMinor != all.ExpenseMinor || ctgPL.IncomeMinor+defPL.IncomeMinor != all.IncomeMinor {
		t.Fatalf("branches do not add up: all %d/%d, ctg %d/%d, default %d/%d", all.IncomeMinor, all.ExpenseMinor,
			ctgPL.IncomeMinor, ctgPL.ExpenseMinor, defPL.IncomeMinor, defPL.ExpenseMinor)
	}
	if defPL.ExpenseMinor != 50_000+4000 || defPL.IncomeMinor != 0 {
		t.Fatalf("default-branch P&L = income %d expense %d, want 0 / 54000", defPL.IncomeMinor, defPL.ExpenseMinor)
	}
	// the return credited the invoice and reversed the COGS: what is left in CTG is the write-off and the return fee
	if ctgPL.IncomeMinor != 0 || ctgPL.ExpenseMinor != 3000+9000 {
		t.Fatalf("CTG P&L after the return = income %d expense %d, want 0 / 12000", ctgPL.IncomeMinor, ctgPL.ExpenseMinor)
	}
	// over HTTP
	tok := e.Token(t, "viewer")
	rec := e.Do(t, "GET", "/v1/books/reports/profit-and-loss?from=2026-11-01&to=2026-11-30&branch_id="+ctg.String(), tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	if got := testkit.JSON[ProfitAndLoss](t, rec); got.NetProfitMinor != ctgPL.NetProfitMinor || got.BranchID == nil {
		t.Fatalf("HTTP branch P&L = %+v", got)
	}
	rec = e.Do(t, "GET", "/v1/books/reports/profit-and-loss?branch_id=nope", tok, nil)
	testkit.Status(t, rec, http.StatusBadRequest)

	// a courier return fee shield reports first (shield.parcel.returned names no branch) is posted under the order's
	// branch, read from its invoice — the sales event sharing the key then finds it booked, in the same branch P&L
	second := uuid.New()
	e.publish(t, EvOrderDispatched, day, orderEvent(second, contact, "SO-10", map[string]any{"dispatched_at": day, "branch_id": ctg}))
	e.drain(t)
	e.publish(t, EvParcelReturned, day.Add(48*time.Hour), map[string]any{"parcel_id": uuid.New(), "order_id": second, "courier": "steadfast",
		"tracking_id": "SF-10", "return_fee_minor": 7000, "currency": "BDT"})
	e.drain(t)
	var feeBranch uuid.UUID
	var feeRef string
	if err := e.DB.InTenantReadTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(e.ctx, `SELECT branch_id, ref FROM books.journal_entries WHERE source_ref = $1`, refReturnFee(second)).Scan(&feeBranch, &feeRef)
	}); err != nil || feeBranch != ctg || feeRef != "SO-10" {
		t.Fatalf("shield-driven return fee = branch %s ref %q (%v), want %s SO-10", feeBranch, feeRef, err, ctg)
	}
	e.publish(t, EvOrderReturned, day.Add(72*time.Hour), orderEvent(second, contact, "SO-10", map[string]any{"returned_at": day.Add(72 * time.Hour),
		"branch_id": ctg, "return_fee_minor": 7000, "reason": "customer refused"}))
	e.drain(t)
	if n := e.count(t, `SELECT count(*) FROM books.journal_entries WHERE source_ref = $1`, refReturnFee(second)); n != 1 {
		t.Fatalf("return fee of SO-10 booked %d times", n)
	}
	// a parcel of an order books never invoiced (no dispatch seen) has no branch to follow: the default branch
	unknown := uuid.New()
	e.publish(t, EvParcelReturned, day.Add(48*time.Hour), map[string]any{"parcel_id": uuid.New(), "order_id": unknown, "courier": "pathao",
		"tracking_id": "PT-10", "return_fee_minor": 5000, "currency": "BDT"})
	e.drain(t)
	if err := e.DB.InTenantReadTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(e.ctx, `SELECT branch_id FROM books.journal_entries WHERE source_ref = $1`, refReturnFee(unknown)).Scan(&feeBranch)
	}); err != nil || feeBranch != def {
		t.Fatalf("return fee without an invoice = branch %s (%v), want the default %s", feeBranch, err, def)
	}
	e.assertBooksSound(t)
}
