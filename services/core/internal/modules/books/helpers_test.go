package books

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// testEnv is a books-only integration environment (throw-away database, Deps, router, one tenant).
type testEnv struct {
	*testkit.Env
	m   *Module
	s   *service
	ctx context.Context
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	m := New().(*Module)
	env := testkit.New(t, m)
	return &testEnv{Env: env, m: m, s: m.svc, ctx: context.Background()}
}

// today is the books date of the test clock (2026-11-18, Asia/Dhaka).
func (e *testEnv) today() Date { return e.s.today() }

// company returns (provisioning) the tenant's default company.
func (e *testEnv) company(t *testing.T) Company {
	t.Helper()
	var c Company
	if err := e.s.tx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		c, err = e.s.company(ctx, tx, e.Tenant, uuid.Nil)
		return err
	}); err != nil {
		t.Fatalf("company: %v", err)
	}
	return c
}

// publish writes an event to the outbox (as another module would) in its own tenant transaction.
func (e *testEnv) publish(t *testing.T, typ string, occurred time.Time, data any) uuid.UUID {
	t.Helper()
	ev, err := events.New(e.Tenant, typ, "", data)
	if err != nil {
		t.Fatalf("event: %v", err)
	}
	if !occurred.IsZero() {
		ev.OccurredAt = occurred
	}
	if err := e.DB.InTenantTx(e.ctx, e.Tenant, func(tx pgx.Tx) error { return e.Deps.Bus.PublishTx(e.ctx, tx, ev) }); err != nil {
		t.Fatalf("publish %s: %v", typ, err)
	}
	return ev.ID
}

// balance returns the closing balance (natural sign) of an account code through asOf (zero = today).
func (e *testEnv) balance(t *testing.T, code string, asOf Date) int64 {
	t.Helper()
	if asOf.IsZero() {
		asOf = e.today()
	}
	tb, err := e.s.TrialBalance(e.ctx, e.Tenant, uuid.Nil, NewDate(2020, 1, 1), asOf, true)
	if err != nil {
		t.Fatalf("trial balance: %v", err)
	}
	for _, r := range tb.Rows {
		if r.Code == code {
			return r.BalanceMinor
		}
	}
	t.Fatalf("account %s not in trial balance", code)
	return 0
}

// assertBooksSound checks the trial balance, the balance-sheet identity and the integrity verifier.
func (e *testEnv) assertBooksSound(t *testing.T) {
	t.Helper()
	tb, err := e.s.TrialBalance(e.ctx, e.Tenant, uuid.Nil, NewDate(2020, 1, 1), e.today().AddDays(400), false)
	if err != nil {
		t.Fatalf("trial balance: %v", err)
	}
	if !tb.Balanced || tb.Totals.DebitMinor != tb.Totals.CreditMinor {
		t.Fatalf("trial balance not balanced: %+v", tb.Totals)
	}
	bs, err := e.s.BalanceSheet(e.ctx, e.Tenant, uuid.Nil, e.today().AddDays(400))
	if err != nil {
		t.Fatalf("balance sheet: %v", err)
	}
	if !bs.Balanced || bs.TotalAssetsMinor != bs.LiabilitiesEquityMinor {
		t.Fatalf("balance sheet identity broken: assets %d ≠ liabilities+equity %d", bs.TotalAssetsMinor, bs.LiabilitiesEquityMinor)
	}
	rep, err := e.s.VerifyIntegrity(e.ctx, e.Tenant, Date{}, Date{})
	if err != nil {
		t.Fatalf("verify integrity: %v", err)
	}
	if !rep.OK || len(rep.Anomalies) > 0 {
		t.Fatalf("integrity anomalies: %+v", rep.Anomalies)
	}
}

// count runs a SELECT count(*) in the tenant.
func (e *testEnv) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := e.DB.InTenantReadTx(e.ctx, e.Tenant, func(tx pgx.Tx) error { return tx.QueryRow(e.ctx, sql, args...).Scan(&n) }); err != nil {
		t.Fatalf("count %q: %v", sql, err)
	}
	return n
}

// MustDate parses or panics.
func MustDate(s string) Date {
	d, err := ParseDate(s)
	if err != nil {
		panic(err)
	}
	return d
}
