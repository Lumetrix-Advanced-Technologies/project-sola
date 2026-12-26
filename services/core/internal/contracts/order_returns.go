// Owned by module sales. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// OrderReturns is provided by sales for pos (added 2026-12-25, public beta track B3; a separate port so existing Orders
// fakes are unaffected): a customer return taken back at the counter goes through sales' returns exactly as one taken
// in the console (sales.return.requested, .received — stock books the goods back when Restock — and .refunded, which
// books credits as a credit note), in one step. The money paid back is the caller's to record (pos pays it out of the
// till through books' PaymentRefunds). Callers may join their own transaction (db.WithTx).
type OrderReturns interface {
	// ReturnAtCounter records the return of a delivered order as received and refunded. Lines name products of the
	// order (a product on several lines is taken from them in order); 422 order_not_delivered, exceeds_remaining or
	// exceeds_refundable when the order cannot give that much back; 422 returns_disabled when the flag
	// sales.returns is off. Refund nil = what the customer paid for the lines (VAT included).
	ReturnAtCounter(ctx context.Context, tenantID uuid.UUID, in CounterReturnInput) (OrderReturn, error)
}

// CounterReturnInput is a return taken back at the counter.
type CounterReturnInput struct {
	OrderID uuid.UUID           `json:"order_id"`
	Lines   []CounterReturnLine `json:"lines"` // empty = every unit still returnable
	Reason  string              `json:"reason"`
	Restock bool                `json:"restock"`          // the goods go back on the shelf (stock books them in)
	Refund  *money.Amount       `json:"refund,omitempty"` // nil = what the customer paid for the lines
}

// CounterReturnLine is a quantity of one product of the order.
type CounterReturnLine struct {
	ProductID uuid.UUID `json:"product_id" ts:"!"`
	Qty       qty.Qty   `json:"qty" ts:"!"`
}

// OrderReturn is a sales return as recorded.
type OrderReturn struct {
	ID      uuid.UUID           `json:"id"`
	Number  string              `json:"number"` // e.g. "RT-2026-000012"
	OrderID uuid.UUID           `json:"order_id"`
	State   string              `json:"state"` // refunded for a counter return
	Refund  money.Amount        `json:"refund"`
	Lines   []CounterReturnLine `json:"lines"`
}
