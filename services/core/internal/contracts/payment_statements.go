// Owned by module books. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// PaymentStatements is provided by books (public beta B5, 2026-12-25, additive): which recorded payments the
// merchant's own statement has confirmed. A payment is confirmed when the ledger line it posted on its money account
// (the bKash merchant wallet, the card terminal's clearing account …) is reconciled with a line of an imported bank or
// wallet statement (books' bank reconciliation, books.md §3.10). Owletly never settles a counter payment (D-587): the
// statement import is where the merchant's own provider says the money arrived. Consumed by pos (the POS day).
type PaymentStatements interface {
	// StatementMatches returns the statement line of each payment that has one; a payment not matched yet (or
	// unknown, or cancelled) is absent from the map. At most 5000 ids per call.
	StatementMatches(ctx context.Context, tenantID uuid.UUID, paymentIDs []uuid.UUID) (map[uuid.UUID]StatementMatch, error)
}

// StatementMatch is the statement line a recorded payment was reconciled with.
type StatementMatch struct {
	PaymentID     uuid.UUID `json:"payment_id"`
	StatementID   uuid.UUID `json:"statement_id"`
	StatementName string    `json:"statement_name"`
	LineID        uuid.UUID `json:"line_id"`
	LineDate      string    `json:"line_date"` // YYYY-MM-DD, the statement's transaction date
	AmountMinor   int64     `json:"amount_minor"`
	ReconciledAt  time.Time `json:"reconciled_at"`
}
