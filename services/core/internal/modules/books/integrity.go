package books

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// --- integrity ----------------------------------------------------------------------------------------------------

// Anomaly is one integrity finding.
type Anomaly struct {
	Kind    string     `json:"kind"`
	EntryID *uuid.UUID `json:"entry_id,omitempty"`
	Number  string     `json:"number,omitempty"`
	Detail  string     `json:"detail"`
}

// IntegrityReport is the result of books.verify_ledger_integrity.
type IntegrityReport struct {
	CheckedAt     time.Time `json:"checked_at"`
	Entries       int       `json:"entries"`
	Lines         int       `json:"lines"`
	DebitMinor    int64     `json:"debit_minor"`
	CreditMinor   int64     `json:"credit_minor"`
	TrialBalanced bool      `json:"trial_balanced"`
	Anomalies     []Anomaly `json:"anomalies"`
	OK            bool      `json:"ok"`
}

// VerifyIntegrity recomputes Σ debit = Σ credit per entry and overall, checks line counts, stored totals,
// reversal links, the balance cache and invoice totals, and reports anomalies (never fixes the ledger).
func (s *service) VerifyIntegrity(ctx context.Context, tid uuid.UUID, from, to Date) (IntegrityReport, error) {
	rep := IntegrityReport{CheckedAt: s.now(), Anomalies: []Anomaly{}}
	var fromP, toP *Date
	if !from.IsZero() {
		fromP = &from
	}
	if !to.IsZero() {
		toP = &to
	}
	err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(DISTINCT entry_id), count(*), coalesce(sum(debit_minor),0), coalesce(sum(credit_minor),0)
			FROM books.journal_lines WHERE ($1::date IS NULL OR entry_date >= $1) AND ($2::date IS NULL OR entry_date <= $2)`, fromP, toP).
			Scan(&rep.Entries, &rep.Lines, &rep.DebitMinor, &rep.CreditMinor); err != nil {
			return err
		}
		rep.TrialBalanced = rep.DebitMinor == rep.CreditMinor
		if !rep.TrialBalanced {
			rep.Anomalies = append(rep.Anomalies, Anomaly{Kind: "trial_balance", Detail: fmt.Sprintf("Σ debit %d ≠ Σ credit %d", rep.DebitMinor, rep.CreditMinor)})
		}
		add := func(kind, q string, args ...any) error {
			rows, err := tx.Query(ctx, q, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id *uuid.UUID
				var num, detail string
				if err := rows.Scan(&id, &num, &detail); err != nil {
					return err
				}
				rep.Anomalies = append(rep.Anomalies, Anomaly{Kind: kind, EntryID: id, Number: num, Detail: detail})
				if len(rep.Anomalies) > 500 {
					break
				}
			}
			return rows.Err()
		}
		if err := add("unbalanced_entry", `SELECT e.id, e.number, format('debit %s credit %s lines %s total %s', coalesce(sum(l.debit_minor),0),
				coalesce(sum(l.credit_minor),0), count(l.id), e.total_minor)
			FROM books.journal_entries e LEFT JOIN books.journal_lines l ON l.entry_id = e.id
			WHERE ($1::date IS NULL OR e.entry_date >= $1) AND ($2::date IS NULL OR e.entry_date <= $2)
			GROUP BY e.id, e.number, e.total_minor
			HAVING coalesce(sum(l.debit_minor),0) <> coalesce(sum(l.credit_minor),0) OR count(l.id) < 2
			    OR coalesce(sum(l.debit_minor),0) <> e.total_minor
			LIMIT 200`, fromP, toP); err != nil {
			return err
		}
		if err := add("reversal_link", `SELECT e.id, e.number, 'reversed entry without a matching reversal'
			FROM books.journal_entries e WHERE e.state = 'reversed'
			  AND NOT EXISTS (SELECT 1 FROM books.journal_entries r WHERE r.id = e.reversed_by AND r.reversal_of = e.id) LIMIT 100`); err != nil {
			return err
		}
		if err := add("balance_cache", `WITH l AS (SELECT account_id, entry_date, sum(debit_minor) d, sum(credit_minor) c
				FROM books.journal_lines GROUP BY account_id, entry_date)
			SELECT NULL::uuid, coalesce(a.code, ''), format('%s on %s: lines %s/%s, cache %s/%s', coalesce(a.code,'?'), coalesce(l.entry_date, b.balance_date),
			       coalesce(l.d,0), coalesce(l.c,0), coalesce(b.debit_minor,0), coalesce(b.credit_minor,0))
			FROM l FULL JOIN books.account_balances b ON b.account_id = l.account_id AND b.balance_date = l.entry_date
			LEFT JOIN books.accounts a ON a.id = coalesce(l.account_id, b.account_id)
			WHERE coalesce(l.d,0) <> coalesce(b.debit_minor,0) OR coalesce(l.c,0) <> coalesce(b.credit_minor,0) LIMIT 100`); err != nil {
			return err
		}
		if err := add("invoice_totals", `SELECT i.entry_id, coalesce(i.number, i.id::text), format('invoice total %s, lines %s', i.total_minor, coalesce(sum(l.total_minor),0))
			FROM books.invoices i LEFT JOIN books.invoice_lines l ON l.invoice_id = i.id
			WHERE i.state <> 'draft' GROUP BY i.id HAVING i.total_minor <> coalesce(sum(l.total_minor),0) LIMIT 100`); err != nil {
			return err
		}
		return add("invoice_paid", `SELECT i.entry_id, coalesce(i.number, i.id::text), format('amount_paid %s, active allocations %s', i.amount_paid_minor, coalesce(sum(a.amount_minor),0))
			FROM books.invoices i LEFT JOIN books.payment_allocations a ON (a.invoice_id = i.id OR a.credit_note_id = i.id) AND a.reversed_at IS NULL
			WHERE i.state <> 'draft' GROUP BY i.id HAVING i.amount_paid_minor <> coalesce(sum(a.amount_minor),0) LIMIT 100`)
	})
	rep.OK = err == nil && len(rep.Anomalies) == 0
	if err == nil {
		s.mu.Lock()
		s.integrity[tid] = integritySummary{At: rep.CheckedAt, Anomalies: len(rep.Anomalies)}
		s.mu.Unlock()
		if s.anomalies != nil {
			s.anomalies.WithLabelValues(tid.String()).Set(float64(len(rep.Anomalies)))
		}
		if len(rep.Anomalies) > 0 && s.d.Log != nil {
			s.d.Log.Error("books: LEDGER INTEGRITY ANOMALIES (SEV1 if unbalanced, incidents/README §3)", "tenant", tid,
				"anomalies", len(rep.Anomalies), "first", rep.Anomalies[0].Kind)
		}
	}
	return rep, err
}

// RebuildReportCache recomputes books.account_balances from journal_lines and invalidates cached reports.
func (s *service) RebuildReportCache(ctx context.Context, tid uuid.UUID) (map[string]any, error) {
	var before, after int64
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		// serialise with concurrent postings of this tenant for the rebuild
		if _, err := tx.Exec(ctx, `LOCK TABLE books.account_balances IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM books.account_balances`).Scan(&before); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM books.account_balances`); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO books.account_balances (tenant_id, company_id, account_id, balance_date, debit_minor, credit_minor)
			SELECT tenant_id, company_id, account_id, entry_date, sum(debit_minor), sum(credit_minor)
			  FROM books.journal_lines GROUP BY tenant_id, company_id, account_id, entry_date`)
		after = tag.RowsAffected()
		return err
	})
	if err != nil {
		return nil, err
	}
	s.bumpReportEpoch(ctx, tid)
	return map[string]any{"rows_before": before, "rows_after": after, "rebuilt_at": s.now()}, nil
}
