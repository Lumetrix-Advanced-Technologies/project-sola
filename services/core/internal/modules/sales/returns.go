package sales

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// returnLineRequest asks to return qty of one order line.
type returnLineRequest struct {
	OrderLineID uuid.UUID `json:"order_line_id"`
	Qty         qty.Qty   `json:"qty"`
}

type createReturnInput struct {
	OrderID     uuid.UUID           `json:"order_id"`
	Lines       []returnLineRequest `json:"lines"` // empty = every remaining unit
	Reason      string              `json:"reason"`
	Restock     *bool               `json:"restock"`      // default true
	RefundMinor *int64              `json:"refund_minor"` // default: proportional to the lines' paid amounts (incl. VAT)
	Notes       string              `json:"notes"`
}

// lineRefund is the refundable amount of q units of l: what the customer paid
// for those units (after line and order discounts, VAT included when added on top).
func lineRefund(l Line, q qty.Qty, vatInclusive bool, cur string) (int64, error) {
	paid := l.AmountMinor - l.OrderDiscountMinor
	if !vatInclusive {
		paid += l.TaxMinor
	}
	if l.Qty.Raw() <= 0 {
		return 0, nil
	}
	a, err := money.New(paid, cur).MulFrac(q.Raw(), l.Qty.Raw())
	if err != nil {
		return 0, err
	}
	return a.Minor, nil
}

// checkRefund validates a requested refund against what is still refundable on
// the order (its total minus the refunds of its other non-rejected returns).
func checkRefund(v, left int64, cur string) error {
	if v < 0 || v > left {
		return fieldErr("refund_minor", "exceeds_refundable",
			fmt.Sprintf("refund must be between 0 and %s (order total less the order's other returns)", money.New(left, cur).Format()))
	}
	return nil
}

func (s *service) returnsEnabled(ctx context.Context, tenantID uuid.UUID) error {
	if !s.d.Flags.Enabled(ctx, tenantID, FlagReturns) {
		return errReturnsOff
	}
	return nil
}

func (s *service) createReturn(ctx context.Context, tenantID uuid.UUID, in createReturnInput) (Return, error) {
	if err := s.returnsEnabled(ctx, tenantID); err != nil {
		return Return{}, err
	}
	if in.OrderID == uuid.Nil {
		return Return{}, fieldErr("order_id", "required", "order_id is required")
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Return{}, err
	}
	var r Return
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		o, err := s.st.getOrder(tctx, tx, in.OrderID, true)
		if err != nil {
			if isNotFound(err) {
				return apperr.Invalid("unknown order", apperr.Field("order_id", "not_found", "order not found"))
			}
			return err
		}
		if o.Status != contracts.StatusDelivered {
			return apperr.Unprocessable("order_not_delivered", fmt.Sprintf("only delivered orders can be returned (order is %s)", o.Status))
		}
		if err := s.loadDetails(tctx, tx, &o, false); err != nil {
			return err
		}
		returned, err := s.st.returnedQty(tctx, tx, o.ID)
		if err != nil {
			return err
		}
		left := remainingReturnable(o.Lines, returned)
		byID := map[uuid.UUID]Line{}
		for _, l := range o.Lines {
			byID[l.ID] = l
		}
		reqs := in.Lines
		if len(reqs) == 0 {
			for _, l := range o.Lines {
				if left[l.ID] > 0 {
					reqs = append(reqs, returnLineRequest{OrderLineID: l.ID, Qty: left[l.ID]})
				}
			}
		}
		if len(reqs) == 0 {
			return apperr.Unprocessable("nothing_to_return", "every unit of this order was already returned")
		}
		now := s.now()
		r = Return{ID: ids.New(), OrderID: o.ID, OrderNumber: o.Number, State: ReturnRequested, Origin: ReturnOriginCustomer,
			Reason: cleanText(in.Reason, 500), Restock: in.Restock == nil || *in.Restock, Currency: o.Currency,
			Notes: cleanText(in.Notes, 2000), RequestedAt: now, CreatedAt: now, UpdatedAt: now}
		var fes []apperr.FieldError
		seen := map[uuid.UUID]bool{}
		var refund int64
		for i, rq := range reqs {
			f := fmt.Sprintf("lines[%d]", i)
			l, ok := byID[rq.OrderLineID]
			switch {
			case !ok:
				fes = append(fes, apperr.Field(f+".order_line_id", "not_found", "line is not on this order"))
				continue
			case seen[rq.OrderLineID]:
				fes = append(fes, apperr.Field(f+".order_line_id", "duplicate", "line listed twice"))
				continue
			case rq.Qty.Raw() <= 0:
				fes = append(fes, apperr.Field(f+".qty", "invalid", "quantity must be positive"))
				continue
			case rq.Qty > left[l.ID]:
				fes = append(fes, apperr.Field(f+".qty", "exceeds_remaining", fmt.Sprintf("at most %s can still be returned", left[l.ID])))
				continue
			}
			seen[rq.OrderLineID] = true
			amt, err := lineRefund(l, rq.Qty, o.VATInclusive, o.Currency)
			if err != nil {
				return err
			}
			refund += amt
			r.Lines = append(r.Lines, ReturnLine{ID: ids.New(), OrderLineID: l.ID, ProductID: l.ProductID, SKU: l.SKU,
				Name: l.Name, Qty: rq.Qty, RefundMinor: amt})
		}
		if len(fes) > 0 {
			return apperr.Invalid("invalid return lines", fes...)
		}
		others, err := s.st.refundedByOthers(tctx, tx, o.ID, uuid.Nil)
		if err != nil {
			return err
		}
		refundLeft := max(o.TotalMinor-others, 0) // earlier returns of this order already refund the rest
		r.RefundMinor = min(refund, refundLeft)
		if in.RefundMinor != nil {
			if err := checkRefund(*in.RefundMinor, refundLeft, o.Currency); err != nil {
				return err
			}
			r.RefundMinor = *in.RefundMinor
		}
		year := clock.InDhaka(now).Year()
		n, err := s.st.allocNumber(tctx, tx, tenantID, seriesName(cfg.ReturnPrefix, year), now)
		if err != nil {
			return err
		}
		r.Number = formatNumber(seriesName(cfg.ReturnPrefix, year), n, cfg.NumberDigits)
		if err := s.st.insertReturn(tctx, tx, tenantID, &r); err != nil {
			return err
		}
		r.finalize()
		if err := s.publishReturnEvent(tctx, tx, tenantID, EventReturnRequested, &r, &o, now); err != nil {
			return err
		}
		return s.d.Audit.Record(tctx, tx, audit.Entry{Action: EventReturnRequested, Resource: "sales.return", ResourceID: r.ID.String(),
			After: map[string]any{"number": r.Number, "order_id": o.ID, "refund_minor": r.RefundMinor, "lines": len(r.Lines)}, At: now})
	})
	return r, err
}

// returnPatch edits a requested return.
type returnPatch struct {
	Reason          *string `json:"reason"`
	Notes           *string `json:"notes"`
	Restock         *bool   `json:"restock"`
	RefundMinor     *int64  `json:"refund_minor"`
	ExpectedVersion *int    `json:"version"`
}

// changeReturn locks a return (and its order) and runs fn.
// The order row is locked too, so concurrent returns of one order serialise
// and refundLeft (order total − refunds of its other non-rejected returns) is exact.
func (s *service) changeReturn(ctx context.Context, tenantID, id uuid.UUID, expected *int,
	fn func(r *Return, o *Order, refundLeft int64) (event string, err error)) (Return, error) {
	if err := s.returnsEnabled(ctx, tenantID); err != nil {
		return Return{}, err
	}
	var r Return
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		var err error
		if r, err = s.st.getReturn(tctx, tx, id, true); err != nil {
			return err
		}
		if expected != nil && *expected != r.Version {
			return apperr.Conflict("version_conflict", "the return was changed by someone else; reload and retry").WithMeta("current_version", r.Version)
		}
		o, err := s.st.getOrder(tctx, tx, r.OrderID, true)
		if err != nil {
			return err
		}
		if err := s.loadDetails(tctx, tx, &o, false); err != nil {
			return err
		}
		others, err := s.st.refundedByOthers(tctx, tx, o.ID, r.ID)
		if err != nil {
			return err
		}
		before := r.State
		evt, err := fn(&r, &o, max(o.TotalMinor-others, 0))
		if err != nil {
			return err
		}
		now := s.now()
		r.UpdatedAt = now
		if err := s.st.updateReturn(tctx, tx, &r); err != nil {
			return err
		}
		r.finalize()
		if evt != "" {
			if err := s.publishReturnEvent(tctx, tx, tenantID, evt, &r, &o, now); err != nil {
				return err
			}
		}
		if evt == EventReturnRefunded {
			if err := s.scheduleOnlineRefund(tctx, tx, tenantID, &r); err != nil {
				return err
			}
		}
		action := evt
		if action == "" {
			action = "sales.return.updated"
		}
		return s.d.Audit.Record(tctx, tx, audit.Entry{Action: action, Resource: "sales.return", ResourceID: r.ID.String(),
			Before: map[string]any{"state": before}, After: map[string]any{"state": r.State, "refund_minor": r.RefundMinor, "restock": r.Restock}, At: now})
	})
	return r, err
}

func (s *service) updateReturn(ctx context.Context, tenantID, id uuid.UUID, p returnPatch) (Return, error) {
	return s.changeReturn(ctx, tenantID, id, p.ExpectedVersion, func(r *Return, o *Order, left int64) (string, error) {
		if r.State != ReturnRequested {
			return "", apperr.Unprocessable("return_not_editable", "only requested returns can be edited")
		}
		if p.Reason != nil {
			r.Reason = cleanText(*p.Reason, 500)
		}
		if p.Notes != nil {
			r.Notes = cleanText(*p.Notes, 2000)
		}
		if p.Restock != nil {
			r.Restock = *p.Restock
		}
		if p.RefundMinor != nil {
			if err := checkRefund(*p.RefundMinor, left, o.Currency); err != nil {
				return "", err
			}
			r.RefundMinor = *p.RefundMinor
		}
		return "", nil
	})
}

func (s *service) moveReturn(ctx context.Context, tenantID, id uuid.UUID, to string, expected *int,
	apply func(r *Return, o *Order, refundLeft int64) error) (Return, error) {
	evt := map[string]string{ReturnReceived: EventReturnReceived, ReturnRefunded: EventReturnRefunded, ReturnRejected: EventReturnRejected}[to]
	return s.changeReturn(ctx, tenantID, id, expected, func(r *Return, o *Order, left int64) (string, error) {
		if r.State == to {
			return "", nil // idempotent
		}
		if !canReturnTransition(r.State, to) {
			return "", apperr.Conflict("invalid_return_transition", fmt.Sprintf("cannot move a %s return to %s", r.State, to)).
				WithMeta("allowed", slices.Clone(returnTransitions[r.State]))
		}
		now := s.now()
		r.State = to
		switch to {
		case ReturnReceived:
			r.ReceivedAt = &now
		case ReturnRefunded:
			r.RefundedAt = &now
		case ReturnRejected:
			r.RejectedAt = &now
		}
		if apply != nil {
			if err := apply(r, o, left); err != nil {
				return "", err
			}
		}
		return evt, nil
	})
}

func (s *service) receiveReturn(ctx context.Context, tenantID, id uuid.UUID, restock *bool, expected *int) (Return, error) {
	return s.moveReturn(ctx, tenantID, id, ReturnReceived, expected, func(r *Return, _ *Order, _ int64) error {
		if restock != nil {
			r.Restock = *restock
		}
		return nil
	})
}

// refundReturn approves the refund of a return. When the order holds money paid online, the refund is paid back
// through payments by the sales.refund_online_payment job (enqueued in the same transaction, see payments.go).
func (s *service) refundReturn(ctx context.Context, tenantID, id uuid.UUID, refund *int64, expected *int) (Return, error) {
	return s.moveReturn(ctx, tenantID, id, ReturnRefunded, expected, func(r *Return, o *Order, left int64) error {
		if refund != nil {
			if err := checkRefund(*refund, left, o.Currency); err != nil {
				return err
			}
			r.RefundMinor = *refund
		}
		return nil
	})
}

func (s *service) rejectReturn(ctx context.Context, tenantID, id uuid.UUID, reason string, expected *int) (Return, error) {
	return s.moveReturn(ctx, tenantID, id, ReturnRejected, expected, func(r *Return, _ *Order, _ int64) error {
		r.RejectionReason = orDefault(cleanText(reason, 500), "rejected")
		return nil
	})
}

func (s *service) getReturn(ctx context.Context, tenantID, id uuid.UUID) (Return, error) {
	var r Return
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		r, err = s.st.getReturn(ctx, tx, id, false)
		return err
	})
	return r, err
}

func (s *service) listReturns(ctx context.Context, tenantID uuid.UUID, f returnFilter) ([]Return, error) {
	var out []Return
	var err error
	if f.BranchIDs, err = httpx.BranchScopeFrom(ctx).Narrow(nil); err != nil { // B2: the caller's branches
		return nil, err
	}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listReturns(ctx, tx, f)
		return err
	})
	return out, err
}
