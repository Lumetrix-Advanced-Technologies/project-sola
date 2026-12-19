package books

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// TestAgedUsesTheRefundBusinessDate (BUG-1017): a payment recorded on the invoice itself settles it on the invoice's
// own receivable, so its allocation has no transfer entry and its un-apply no reversal entry. payment_allocations kept
// only reversed_at (the wall clock), and the historical aged receivables ended the allocation on the day the refund was
// recorded (2026-11-18), not on the refund's date (2026-11-10): as of 11-12 the invoice showed fully settled. The
// un-apply's business date is now stored (reversed_on) and the report ends the allocation on it.
func TestAgedUsesTheRefundBusinessDate(t *testing.T) {
	noTax := ""
	// a ৳1,000 invoice of 2026-11-02 paid in full on 2026-11-03 on its own receivable (no transfer entry)
	paidInvoice := func(t *testing.T, e *testEnv, tok, ref string) (Invoice, Payment) {
		t.Helper()
		inv, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{Kind: KindOutInvoice, PartnerName: "Nusrat Jahan",
			IssueDate: NewDate(2026, 11, 2), Post: true, Lines: []InvoiceLineInput{{Description: "Jamdani saree", Qty: qty.Int(1),
				UnitPriceMinor: 100000, TaxCode: &noTax}}})
		if err != nil {
			t.Fatal(err)
		}
		rec := e.Do(t, "POST", "/v1/books/invoices/"+inv.ID.String()+"/payments", tok,
			map[string]any{"method": "bank", "amount_minor": 100000, "date": "2026-11-03", "ref": ref})
		testkit.Status(t, rec, http.StatusCreated)
		pay := testkit.JSON[Payment](t, rec)
		if p, err := e.s.GetPayment(e.ctx, e.Tenant, pay.ID); err != nil || len(p.Allocations) != 1 || p.Allocations[0].EntryID != nil {
			t.Fatalf("setup: not a payment on the invoice's own receivable: %+v %v", p.Allocations, err)
		}
		return inv, pay
	}
	aged := func(t *testing.T, e *testEnv, d Date) int64 {
		t.Helper()
		rep, err := e.s.Aged(e.ctx, e.Tenant, "receivable", d)
		if err != nil {
			t.Fatal(err)
		}
		return rep.TotalMinor
	}
	reversedOn := func(t *testing.T, e *testEnv, paymentID uuid.UUID) []Date {
		t.Helper()
		var out []Date
		if err := e.s.tx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT reversed_on FROM books.payment_allocations WHERE payment_id = $1 AND reversed_at IS NOT NULL
				ORDER BY allocated_at`, paymentID)
			if err != nil {
				return err
			}
			out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Date, error) {
				var d Date
				return d, r.Scan(&d)
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}

	t.Run("a back-dated partial refund", func(t *testing.T) {
		e := newTestEnv(t)
		tok := e.Token(t, "accountant")
		_, pay := paidInvoice(t, e, tok, "BEFTN-1017")
		// recorded today (2026-11-18), dated 2026-11-10
		testkit.Status(t, e.Do(t, "POST", "/v1/books/payments/"+pay.ID.String()+"/refund", tok,
			map[string]any{"amount_minor": 10000, "date": "2026-11-10", "ref": "RF-1017"}), http.StatusCreated)
		if got := reversedOn(t, e, pay.ID); len(got) != 1 || !got[0].Equal(NewDate(2026, 11, 10)) {
			t.Fatalf("reversed_on %v, want [2026-11-10]", got)
		}
		for _, c := range []struct {
			day  Date
			want int64
		}{
			{NewDate(2026, 11, 5), 0},      // settled by the payment
			{NewDate(2026, 11, 9), 0},      // the day before the refund
			{NewDate(2026, 11, 10), 10000}, // the refunded ৳100 is due again from the refund's date …
			{NewDate(2026, 11, 12), 10000}, // … not from the day it was recorded
			{e.today(), 10000},
		} {
			if got := aged(t, e, c.day); got != c.want {
				t.Fatalf("aged receivables as of %s: %d, want %d", c.day, got, c.want)
			}
		}
		e.assertBooksSound(t)
	})

	// a refund without a date is dated today: the ledger keeps the invoice settled until today (the refund's own entry
	// opens the receivable again), so the allocation ends today, not on the payment's date as an undated un-apply does
	t.Run("an undated partial refund", func(t *testing.T) {
		e := newTestEnv(t)
		tok := e.Token(t, "accountant")
		_, pay := paidInvoice(t, e, tok, "BEFTN-1017-D")
		testkit.Status(t, e.Do(t, "POST", "/v1/books/payments/"+pay.ID.String()+"/refund", tok,
			map[string]any{"amount_minor": 10000, "ref": "RF-1017-D"}), http.StatusCreated)
		if got := reversedOn(t, e, pay.ID); len(got) != 1 || !got[0].Equal(e.today()) {
			t.Fatalf("reversed_on %v, want [%s]", got, e.today())
		}
		for _, c := range []struct {
			day  Date
			want int64
		}{
			{NewDate(2026, 11, 5), 0},
			{e.today().AddDays(-1), 0},
			{e.today(), 10000},
		} {
			if got := aged(t, e, c.day); got != c.want {
				t.Fatalf("aged receivables as of %s: %d, want %d", c.day, got, c.want)
			}
		}
		e.assertBooksSound(t)
	})

	// an order refused on 11-08 un-applies the payment; the payment itself is cancelled later (11-15): the invoice is
	// open again from the refusal, not from the cancellation
	t.Run("un-applied, then the payment cancelled later", func(t *testing.T) {
		e := newTestEnv(t)
		tok := e.Token(t, "accountant")
		_, pay := paidInvoice(t, e, tok, "BEFTN-1017-B")
		p, err := e.s.GetPayment(e.ctx, e.Tenant, pay.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.s.tx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
			if err := e.s.unallocateTx(ctx, tx, e.Tenant, p.Allocations[0].ID, "order refused", NewDate(2026, 11, 8)); err != nil {
				return err
			}
			return e.s.cancelPaymentTx(ctx, tx, e.Tenant, pay.ID, "bounced", NewDate(2026, 11, 15))
		}); err != nil {
			t.Fatal(err)
		}
		if got := aged(t, e, NewDate(2026, 11, 7)); got != 0 {
			t.Fatalf("aged receivables as of 2026-11-07: %d, want 0", got)
		}
		if got := aged(t, e, NewDate(2026, 11, 10)); got != 100000 {
			t.Fatalf("aged receivables as of 2026-11-10: %d, want 100000 (un-applied on 11-08)", got)
		}
		e.assertBooksSound(t)
	})

	// an undated un-apply (a payment cancelled as if it never happened) takes the payment's own date: the invoice was
	// never settled
	t.Run("an undated cancellation", func(t *testing.T) {
		e := newTestEnv(t)
		tok := e.Token(t, "accountant")
		_, pay := paidInvoice(t, e, tok, "BEFTN-1017-C")
		if err := e.s.tx(e.ctx, e.Tenant, func(ctx context.Context, tx pgx.Tx) error {
			return e.s.cancelPaymentTx(ctx, tx, e.Tenant, pay.ID, "entered twice", Date{})
		}); err != nil {
			t.Fatal(err)
		}
		if got := reversedOn(t, e, pay.ID); len(got) != 1 || !got[0].Equal(NewDate(2026, 11, 3)) {
			t.Fatalf("reversed_on %v, want [2026-11-03]", got)
		}
		for _, d := range []Date{NewDate(2026, 11, 3), NewDate(2026, 11, 10), e.today()} {
			if got := aged(t, e, d); got != 100000 {
				t.Fatalf("aged receivables as of %s: %d, want 100000", d, got)
			}
		}
	})
}
