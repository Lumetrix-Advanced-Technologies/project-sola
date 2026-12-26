package books

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// contracts.PaymentStatements (public beta B5, §3.10): which recorded payments the merchant's own statement confirmed.
// A payment is confirmed when the ledger line it posted on its money account is reconciled with a statement line; a
// payment refunded or cancelled since keeps its match (the money did arrive), and an unreconciled line drops it again.

var _ contracts.PaymentStatements = (*portImpl)(nil)

// maxStatementMatchIDs bounds one StatementMatches call (a busy outlet's day is a few hundred receipts).
const maxStatementMatchIDs = 5000

// StatementMatches implements contracts.PaymentStatements.
func (p *portImpl) StatementMatches(ctx context.Context, tid uuid.UUID, paymentIDs []uuid.UUID) (map[uuid.UUID]contracts.StatementMatch, error) {
	out := map[uuid.UUID]contracts.StatementMatch{}
	if len(paymentIDs) == 0 {
		return out, nil
	}
	if len(paymentIDs) > maxStatementMatchIDs {
		return nil, apperr.Invalid("too many payments", apperr.Field("payment_ids", "too_many", fmt.Sprintf("at most %d per call", maxStatementMatchIDs)))
	}
	err := p.s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT p.id, s.id, s.name, b.id, b.txn_date, b.amount_minor, b.reconciled_at
			FROM books.payments p
			JOIN books.journal_lines jl ON jl.entry_id = p.entry_id AND jl.account_id = p.account_id
			JOIN books.bank_statement_lines b ON b.journal_line_id = jl.id AND b.state = 'reconciled'
			JOIN books.bank_statements s ON s.id = b.statement_id
			WHERE p.id = ANY($1)`, paymentIDs)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m contracts.StatementMatch
			var d Date
			var at *time.Time
			if err := rows.Scan(&m.PaymentID, &m.StatementID, &m.StatementName, &m.LineID, &d, &m.AmountMinor, &at); err != nil {
				return err
			}
			m.LineDate = d.String()
			if at != nil {
				m.ReconciledAt = *at
			}
			out[m.PaymentID] = m
		}
		return rows.Err()
	})
	return out, err
}
