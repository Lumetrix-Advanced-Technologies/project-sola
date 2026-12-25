package sales

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// returnsPort implements contracts.OrderReturns for pos (public beta, track B3): a return taken back at the counter
// is a customer return like one taken in the console — createReturn, receiveReturn and refundReturn in one
// transaction, with their events, audit and the online refund job — so stock books the goods back and books credits
// the invoice exactly as for any other return. The till's refund is pos's to record.
type returnsPort struct{ s *service }

var _ contracts.OrderReturns = returnsPort{}

// ReturnAtCounter implements contracts.OrderReturns.
func (p returnsPort) ReturnAtCounter(ctx context.Context, tenantID uuid.UUID, in contracts.CounterReturnInput) (contracts.OrderReturn, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return contracts.OrderReturn{}, err
	}
	if in.OrderID == uuid.Nil {
		return contracts.OrderReturn{}, fieldErr("order_id", "required", "order_id is required")
	}
	var out contracts.OrderReturn
	err := p.s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		o, err := p.s.st.getOrder(tctx, tx, in.OrderID, false)
		if err != nil {
			if isNotFound(err) {
				return apperr.Invalid("unknown order", apperr.Field("order_id", "not_found", "order not found"))
			}
			return err
		}
		if err := p.s.loadDetails(tctx, tx, &o, false); err != nil {
			return err
		}
		returned, err := p.s.st.returnedQty(tctx, tx, o.ID)
		if err != nil {
			return err
		}
		reqs, err := counterReturnLines(o.Lines, remainingReturnable(o.Lines, returned), in.Lines)
		if err != nil {
			return err
		}
		var refund *int64
		if in.Refund != nil {
			if c := strings.ToUpper(strings.TrimSpace(in.Refund.Currency)); c != "" && c != o.Currency {
				return fieldErr("refund", "currency_mismatch", "refund must be in "+o.Currency)
			}
			v := in.Refund.Minor
			refund = &v
		}
		restock := in.Restock
		r, err := p.s.createReturn(tctx, tenantID, CreateReturnInput{OrderID: o.ID, Lines: reqs, Reason: orDefault(in.Reason, "returned at the counter"),
			Restock: &restock, RefundMinor: refund, Notes: "owlERP POS counter return"})
		if err != nil {
			return err
		}
		if r, err = p.s.receiveReturn(tctx, tenantID, r.ID, &restock, nil); err != nil {
			return err
		}
		if r, err = p.s.refundReturn(tctx, tenantID, r.ID, nil, nil); err != nil {
			return err
		}
		out = contracts.OrderReturn{ID: r.ID, Number: r.Number, OrderID: r.OrderID, State: r.State,
			Refund: money.New(r.RefundMinor, r.Currency), Lines: []contracts.CounterReturnLine{}}
		for _, l := range r.Lines {
			out.Lines = append(out.Lines, contracts.CounterReturnLine{ProductID: l.ProductID, Qty: l.Qty})
		}
		return nil
	})
	return out, err
}

// counterReturnLines maps the products a counter return names to the order's lines (pure): a product on several lines
// is taken from them in order, up to what each can still give back (left); a line named twice is merged. Empty
// requested = nil (every unit still returnable, createReturn).
func counterReturnLines(lines []Line, left map[uuid.UUID]qty.Qty, requested []contracts.CounterReturnLine) ([]returnLineRequest, error) {
	if len(requested) == 0 {
		return nil, nil
	}
	free := make(map[uuid.UUID]qty.Qty, len(left))
	for id, q := range left {
		free[id] = q
	}
	take := map[uuid.UUID]qty.Qty{}
	var order []uuid.UUID
	var fes []apperr.FieldError
	for i, rq := range requested {
		f := fmt.Sprintf("lines[%d]", i)
		if rq.Qty.Raw() <= 0 {
			fes = append(fes, apperr.Field(f+".qty", "invalid", "quantity must be positive"))
			continue
		}
		need, onOrder := rq.Qty, false
		for _, l := range lines {
			if l.ProductID != rq.ProductID {
				continue
			}
			onOrder = true
			n := min(free[l.ID], need)
			if n <= 0 {
				continue
			}
			if _, ok := take[l.ID]; !ok {
				order = append(order, l.ID)
			}
			take[l.ID] = take[l.ID].Add(n)
			free[l.ID] = free[l.ID].Sub(n)
			need = need.Sub(n)
			if need <= 0 {
				break
			}
		}
		switch {
		case !onOrder:
			fes = append(fes, apperr.Field(f+".product_id", "not_found", "the product is not on this order"))
		case need > 0:
			fes = append(fes, apperr.Field(f+".qty", "exceeds_remaining", fmt.Sprintf("%s more than can still be returned", need)))
		}
	}
	if len(fes) > 0 {
		return nil, apperr.Invalid("invalid return lines", fes...)
	}
	out := make([]returnLineRequest, 0, len(order))
	for _, id := range order {
		out = append(out, returnLineRequest{OrderLineID: id, Qty: take[id]})
	}
	return out, nil
}
