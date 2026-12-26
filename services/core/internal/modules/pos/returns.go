package pos

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- returns --------------------------------------------------------------------------------------------------------

// ReturnInput is POST /v1/pos/sales/{id}/returns.
type ReturnInput struct {
	ClientID   string                        `json:"client_id" ts:"!"` // the till's id of the return: sent again, it returns the same return
	RegisterID *uuid.UUID                    `json:"register_id"`      // where the money goes back (default: the sale's register); same branch
	Lines      []contracts.CounterReturnLine `json:"lines"`            // empty = everything still returnable
	Reason     string                        `json:"reason"`
	Restock    *bool                         `json:"restock"` // default true: the goods go back on the shelf
	// The money goes back the way the customer paid, each method at most what the sale took by it (less what earlier
	// returns paid back by it). Refunds names the amount per method (they add up to the refund); RefundMethod sends it
	// all back by one method; with neither, it goes back over the sale's payments newest first, across methods.
	Refunds      []RefundAmount `json:"refunds"`
	RefundMethod RefundMethod   `json:"refund_method"`
	RefundMinor  *int64         `json:"refund_minor"` // default: what the customer paid for the lines (or what Refunds add up to)
}

// refundPlan checks how a return's money goes back (pure, before anything is written): nil = over the sale's payments
// newest first; otherwise the amount per method. Their total, if any, is the refund.
func (in *ReturnInput) refundPlan() ([]RefundAmount, *int64, error) {
	if len(in.Refunds) > 0 && strings.TrimSpace(in.RefundMethod) != "" {
		return nil, nil, fieldErr("refund_method", "conflict", "give refunds (per method) or refund_method, not both")
	}
	if m := strings.ToLower(strings.TrimSpace(in.RefundMethod)); m != "" {
		if !slices.Contains(Methods, m) {
			return nil, nil, fieldErr("refund_method", "invalid", "one of "+strings.Join(Methods, ", "))
		}
		return []RefundAmount{{Method: m}}, in.RefundMinor, nil // the amount is the refund's, known once sales priced it
	}
	if len(in.Refunds) == 0 {
		return nil, in.RefundMinor, nil
	}
	if len(in.Refunds) > len(Methods) {
		return nil, nil, fieldErr("refunds", "too_many", "one entry per method")
	}
	plan := make([]RefundAmount, 0, len(in.Refunds))
	var sum int64
	for i, r := range in.Refunds {
		m := strings.ToLower(strings.TrimSpace(r.Method))
		switch {
		case !slices.Contains(Methods, m):
			return nil, nil, fieldErr(fmt.Sprintf("refunds[%d].method", i), "invalid", "one of "+strings.Join(Methods, ", "))
		case slices.ContainsFunc(plan, func(p RefundAmount) bool { return p.Method == m }):
			return nil, nil, fieldErr(fmt.Sprintf("refunds[%d].method", i), "duplicate", "listed twice")
		case r.AmountMinor <= 0:
			return nil, nil, fieldErr(fmt.Sprintf("refunds[%d].amount_minor", i), "invalid", "a positive amount")
		}
		plan = append(plan, RefundAmount{Method: m, AmountMinor: r.AmountMinor})
		sum += r.AmountMinor
	}
	if in.RefundMinor != nil && *in.RefundMinor != sum {
		return nil, nil, errRefundSplit.WithMeta("refund_minor", *in.RefundMinor).WithMeta("refunds_minor", sum)
	}
	return plan, &sum, nil
}

// takeBack records a counter return: a sales return received and refunded at once (stock books the goods back, books
// credits the invoice), and the refund paid out of the open session's till through books' PaymentRefunds (an outbound
// payment refund_of the sale's payment, from the same money account). The cash part may not exceed the cash the till
// should hold.
func (s *service) takeBack(ctx context.Context, tenantID, saleID uuid.UUID, in ReturnInput) (Return, error) {
	in.ClientID = strings.TrimSpace(in.ClientID)
	if in.ClientID == "" || len(in.ClientID) > 100 {
		return Return{}, fieldErr("client_id", "required", "the till's id of the return (1 to 100 characters)")
	}
	if in.RefundMinor != nil && *in.RefundMinor < 0 {
		return Return{}, fieldErr("refund_minor", "invalid", "a refund is zero or more")
	}
	plan, refundMinor, err := in.refundPlan()
	if err != nil {
		return Return{}, err
	}
	rets, err := s.orderReturns()
	if err != nil {
		return Return{}, err
	}
	refunds, err := s.refunds()
	if err != nil {
		return Return{}, err
	}
	var out Return
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		sale, err := s.st.getSale(tctx, tx, saleID, true)
		if err != nil {
			return err
		}
		scope := httpx.BranchScopeFrom(ctx)
		if err := scope.Check(sale.BranchID); err != nil {
			return err
		}
		regID := sale.RegisterID
		if in.RegisterID != nil {
			regID = *in.RegisterID
		}
		reg, err := s.st.getRegister(tctx, tx, regID, true)
		if err != nil {
			return err
		}
		if err := scope.Check(reg.BranchID); err != nil {
			return err
		}
		if reg.BranchID != sale.BranchID {
			return apperr.Unprocessable("other_branch", "take the return back at a register of the branch that sold it")
		}
		if prev, ok, err := s.st.returnByClient(tctx, tx, reg.ID, in.ClientID); err != nil || ok {
			prev.Replayed = ok
			out = prev
			return err
		}
		ss, err := s.st.openSession(tctx, tx, reg.ID)
		if err != nil {
			return err
		}
		restock := in.Restock == nil || *in.Restock
		var refund *money.Amount
		if refundMinor != nil {
			r := money.New(*refundMinor, sale.Currency)
			refund = &r
		}
		ret, err := rets.ReturnAtCounter(tctx, tenantID, contracts.CounterReturnInput{OrderID: sale.OrderID, Lines: in.Lines,
			Reason: clean(in.Reason, 500), Restock: restock, Refund: refund})
		if err != nil {
			return err
		}
		amount := ret.Refund.Minor
		// the money goes back the way it came: out of the sale's payments, newest first, each at most what it holds
		parts, err := refundOver(sale.Payments, plan, amount)
		if err != nil {
			return err
		}
		var cashOut int64
		r := Return{ID: ids.New(), SaleID: sale.ID, RegisterID: reg.ID, SessionID: ss.ID, BranchID: reg.BranchID, ClientID: in.ClientID,
			SalesReturnID: ret.ID, ReturnNumber: ret.Number, Currency: sale.Currency, RefundMinor: amount, Refunds: []RefundAmount{},
			Restock: restock, Reason: clean(in.Reason, 500), Lines: ret.Lines, CreatedAt: s.now()}
		for _, part := range parts {
			if part.pay.Method == MethodCash {
				cashOut += part.amount
			}
			if k := slices.IndexFunc(r.Refunds, func(a RefundAmount) bool { return a.Method == part.pay.Method }); k >= 0 {
				r.Refunds[k].AmountMinor += part.amount
			} else {
				r.Refunds = append(r.Refunds, RefundAmount{Method: part.pay.Method, AmountMinor: part.amount})
			}
		}
		switch {
		case len(r.Refunds) == 1:
			r.RefundMethod = r.Refunds[0].Method
		case len(r.Refunds) > 1:
			r.RefundMethod = RefundSplit
		case len(plan) == 1:
			r.RefundMethod = plan[0].Method // nothing to pay back (refund 0): the method asked for
		default:
			r.RefundMethod = MethodCash
		}
		if cashOut > 0 { // the cash is paid out of this session's till: it cannot pay what it does not hold
			cash, err := s.st.cashSummary(tctx, tx, ss)
			if err != nil {
				return err
			}
			if cashOut > cash.ExpectedMinor {
				return errTillShort.WithMeta("expected_cash_minor", cash.ExpectedMinor).WithMeta("cash_refund_minor", cashOut)
			}
		}
		now := r.CreatedAt
		r.CashierID, r.CashierName = who(ctx)
		if err := s.st.insertReturn(tctx, tx, tenantID, r); err != nil {
			return err
		}
		n := len(sale.Payments)
		for i, part := range parts {
			ref, err := refunds.RefundRecordedPayment(tctx, tenantID, contracts.RecordedRefundInput{Method: part.pay.BooksMethod,
				Reference: part.pay.BooksRef, Amount: money.New(part.amount, sale.Currency),
				RefundReference: fmt.Sprintf("pos:refund:%s:%d", r.ID, i+1), RefundedAt: now,
				Reason: "owlERP POS return " + ret.Number + " of sale " + sale.Number})
			if err != nil {
				return err
			}
			id, retID, of := ref.ID, r.ID, part.pay.ID
			if err := s.st.insertPayment(tctx, tx, tenantID, Payment{ID: ids.New(), SaleID: sale.ID, ReturnID: &retID, RefundOf: &of, SessionID: ss.ID,
				RegisterID: reg.ID, Position: n + i + 1, Kind: KindRefund, Method: part.pay.Method, Currency: sale.Currency, AmountMinor: part.amount,
				TenderedMinor: part.amount, Reference: part.pay.Reference, BooksMethod: part.pay.BooksMethod,
				BooksRef: fmt.Sprintf("pos:refund:%s:%d", r.ID, i+1), BooksPaymentID: &id, CreatedAt: now}); err != nil {
				return err
			}
		}
		if err := s.st.addRefunded(tctx, tx, sale.ID, amount); err != nil {
			return err
		}
		out = r
		return s.d.Audit.Record(tctx, tx, audit.Entry{Action: "pos.sale.returned", Resource: "pos.sale", ResourceID: sale.ID.String(),
			After: map[string]any{"return_id": r.ID, "sales_return_id": ret.ID, "refund_minor": amount, "refund_method": r.RefundMethod,
				"refunds": r.Refunds, "restock": restock, "client_id": in.ClientID}, At: now})
	})
	return out, err
}

type refundPart struct {
	pay    Payment
	amount int64
}

// refundOver splits a refund over the sale's payments (pure): with no plan, newest first across every method; with a
// plan, each method's amount over that method's payments (one method with no amount: all of the refund). Each payment
// gives at most what it still holds (its amount less what earlier refunds of it took); 422 refund_exceeds_method when
// a method took less, refund_split_mismatch when the plan's amounts are not the refund.
func refundOver(ps []Payment, plan []RefundAmount, amount int64) ([]refundPart, error) {
	if amount <= 0 {
		return nil, nil
	}
	if len(plan) == 0 {
		return refundParts(ps, "", amount)
	}
	if len(plan) == 1 && plan[0].AmountMinor == 0 {
		return refundParts(ps, plan[0].Method, amount)
	}
	var sum int64
	for _, p := range plan {
		sum += p.AmountMinor
	}
	if sum != amount { // sales capped the refund below what the plan asks
		return nil, errRefundSplit.WithMeta("refund_minor", amount).WithMeta("refunds_minor", sum)
	}
	var out []refundPart
	for _, p := range plan {
		parts, err := refundParts(ps, p.Method, p.AmountMinor)
		if err != nil {
			return nil, err
		}
		out = append(out, parts...)
	}
	return out, nil
}

// refundParts splits a refund over the sale's payments of a method ("" = any method) (pure): newest first, each up to
// what it still holds. 422 refund_exceeds_method when they hold less.
func refundParts(ps []Payment, method string, amount int64) ([]refundPart, error) {
	if amount <= 0 {
		return nil, nil
	}
	refunded := map[uuid.UUID]int64{}
	for _, p := range ps {
		if p.Kind == KindRefund && p.RefundOf != nil {
			refunded[*p.RefundOf] += p.AmountMinor
		}
	}
	var out []refundPart
	left := amount
	for i := len(ps) - 1; i >= 0 && left > 0; i-- {
		p := ps[i]
		if p.Kind != KindPayment || (method != "" && p.Method != method) {
			continue
		}
		free := p.AmountMinor - refunded[p.ID]
		if free <= 0 {
			continue
		}
		take := min(free, left)
		out = append(out, refundPart{pay: p, amount: take})
		left -= take
	}
	if left > 0 {
		e := errRefundMethod.WithMeta("refundable_minor", amount-left)
		if method != "" {
			e = e.WithMeta("method", method)
		}
		return nil, e
	}
	return out, nil
}

func (s *service) returnsOf(ctx context.Context, tenantID, saleID uuid.UUID) ([]Return, error) {
	if _, err := s.getSale(ctx, tenantID, saleID); err != nil {
		return nil, err
	}
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Return, error) {
		return s.st.returnsOfSale(ctx, tx, saleID)
	})
}
