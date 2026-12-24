package books

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// B5: counter receipts recorded through contracts.Invoicing with their statement reference (the bKash TrxID a cashier
// typed) are matched line by line when the merchant imports their own bKash statement — two receipts of the same
// amount on the same day included, which amount and date alone leave ambiguous — and contracts.PaymentStatements
// reports which payments a statement confirmed, until a line is unreconciled again.
func TestStatementRefMatchesCounterReceipts(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	p := &portImpl{s: e.s}
	day := e.Deps.Clock.Now()
	rec := func(ref, sref string) contracts.PaymentRef {
		t.Helper()
		r, err := p.RecordPayment(e.ctx, e.Tenant, contracts.PaymentInput{Amount: money.New(145_000, "BDT"), Method: contracts.PayBkash,
			Reference: ref, ReceivedAt: day, Memo: "owlERP POS sale", StatementRef: sref})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a := rec("pos:sale-a:1", "9KJ2M4X7Q1")
	b := rec("pos:sale-b:1", "7HH1Q2W3E4")
	c := rec("pos:sale-c:1", "") // recorded without a TrxID: amount and date only
	pa, err := e.s.GetPayment(e.ctx, e.Tenant, a.ID)
	if err != nil || pa.StatementRef != "9KJ2M4X7Q1" {
		t.Fatalf("payment a: statement_ref %q %v", pa.StatementRef, err)
	}

	date := e.today().String()
	resp := e.Do(t, "POST", "/v1/books/bank-statements", tok, map[string]any{"account_code": "1150", "name": "bKash merchant statement",
		"auto_match": true, "lines": []map[string]any{
			// the export lists them the other way round, the TrxID in the description
			{"date": date, "amount_minor": 145_000, "description": "Payment received TrxID:7HH1Q2W3E4 from 01711XXXXXX", "external_id": "bk-1"},
			{"date": date, "amount_minor": 145_000, "description": "Payment received TrxID:9KJ2M4X7Q1 from 01819XXXXXX", "external_id": "bk-2"},
			{"date": date, "amount_minor": 145_000, "description": "Payment received from 01911XXXXXX", "external_id": "bk-3"},
		}})
	testkit.Status(t, resp, http.StatusCreated)
	res := testkit.JSON[ImportResult](t, resp)
	if res.AutoMatch == nil || res.AutoMatch.Matched != 2 || res.AutoMatch.Ambiguous+res.AutoMatch.NoMatch != 1 {
		t.Fatalf("auto-match %+v", res.AutoMatch)
	}
	m, err := p.StatementMatches(e.ctx, e.Tenant, []uuid.UUID{a.ID, b.ID, c.ID, uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	lines := res.Statement.Lines
	if len(m) != 2 || m[a.ID].LineID != lines[1].ID || m[b.ID].LineID != lines[0].ID || m[a.ID].StatementID != res.Statement.ID ||
		m[a.ID].StatementName != "bKash merchant statement" || m[a.ID].LineDate != date || m[a.ID].AmountMinor != 145_000 ||
		m[a.ID].ReconciledAt.IsZero() {
		t.Fatalf("statement matches %+v (lines %+v)", m, lines)
	}
	if _, ok := m[c.ID]; ok {
		t.Fatal("the receipt without a TrxID was matched to a line naming none")
	}
	// the third line is the reference-less receipt's, but only the merchant can tell: matched by hand it confirms it
	jl := e.moneyLine(t, c.ID)
	testkit.Status(t, e.Do(t, "POST", "/v1/books/bank-statement-lines/"+lines[2].ID.String()+"/reconcile", tok,
		map[string]any{"journal_line_id": jl}), http.StatusOK)
	if m, _ = p.StatementMatches(e.ctx, e.Tenant, []uuid.UUID{c.ID}); m[c.ID].LineID != lines[2].ID {
		t.Fatalf("hand match not reported: %+v", m)
	}
	// unreconciled, the payment awaits its statement again
	testkit.Status(t, e.Do(t, "POST", "/v1/books/bank-statement-lines/"+lines[1].ID.String()+"/unreconcile", tok,
		map[string]any{"reason": "wrong statement"}), http.StatusOK)
	if m, _ = p.StatementMatches(e.ctx, e.Tenant, []uuid.UUID{a.ID, b.ID}); len(m) != 1 || m[b.ID].LineID != lines[0].ID {
		t.Fatalf("after unreconciling a's line: %+v", m)
	}
	if m, err = p.StatementMatches(e.ctx, e.Tenant, nil); err != nil || len(m) != 0 {
		t.Fatalf("no ids: %v %v", m, err)
	}
	e.assertBooksSound(t)
}

// moneyLine is the ledger line a payment posted on its money account.
func (e *testEnv) moneyLine(t *testing.T, paymentID uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := e.DB.InTenantReadTx(e.ctx, e.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(e.ctx, `SELECT jl.id FROM books.payments p JOIN books.journal_lines jl ON jl.entry_id = p.entry_id
			AND jl.account_id = p.account_id WHERE p.id = $1`, paymentID).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}
