package checkout

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// --- attempts -------------------------------------------------------------------------------------------------

// ensureAttempt makes sure a pay-first order has a payment attempt to send the customer to: the current one while
// it is open (or already paid), else — when the order has none yet, or retry and the last one closed — a new one
// with the next number. It returns the row and the attempt (nil when there is none: the row is failed or done).
func (s *service) ensureAttempt(ctx context.Context, tenantID, orderID uuid.UUID, cfg Settings, retry bool) (onlinePayment, *contracts.PaymentAttempt, error) {
	pay, ok := s.payments()
	if !ok {
		return onlinePayment{}, nil, apperr.Unavailable("payments_unavailable", "online payments are not available right now")
	}
	row, found, err := s.onlineFor(ctx, tenantID, orderID)
	if err != nil || !found {
		if err == nil {
			err = errNotOnline
		}
		return row, nil, err
	}
	if row.State != OnlineAwaiting && !(retry && row.State == OnlineFailed) {
		return row, nil, nil
	}
	if row.AttemptID != nil {
		a, err := pay.GetAttempt(ctx, tenantID, *row.AttemptID)
		if err != nil {
			return row, nil, err
		}
		if contracts.PaymentStatusOpen(a.Status) || contracts.PaymentStatusPaid(a.Status) || !retry {
			return row, &a, nil
		}
	}
	// a new attempt (or the in-flight one, same number = same idempotency key)
	var n int
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, found, err := s.st.onlineByOrder(ctx, tx, orderID, true)
		if err != nil || !found {
			return err
		}
		if cur.State != OnlineAwaiting && cur.State != OnlineFailed {
			row = cur
			return nil
		}
		if cur.AttemptID != nil || cur.AttemptNo == 0 || cur.State == OnlineFailed {
			cur.AttemptNo++
		}
		n = cur.AttemptNo
		cur.AttemptID, cur.State, cur.FailureCode = nil, OnlineAwaiting, ""
		if cur.OwnReservation && n > 1 { // the hold was released when the last attempt closed: take it again
			if err := s.retake(db.WithTx(ctx, tx), tx, tenantID, cur, s.holdTTL(ctx, tenantID, cfg)); err != nil {
				return err
			}
		}
		row = cur
		return s.st.updateOnline(ctx, tx, &cur, s.now())
	})
	if err != nil || n == 0 {
		return row, nil, err
	}
	orders, err := s.orders()
	if err != nil {
		return row, nil, err
	}
	o, err := orders.GetOrder(ctx, tenantID, orderID)
	if err != nil {
		return row, nil, err
	}
	if o.Status != contracts.StatusDraft {
		return row, nil, nil
	}
	due := o.Totals.Due
	if !due.IsPositive() {
		return row, nil, nil // nothing left to pay (recorded meanwhile)
	}
	var a contracts.PaymentAttempt
	if retry && row.Provider == countrypack.ProviderSSLCommerz && !s.cardSiteReady(ctx, tenantID) {
		// the card is paid again only while the shop's pages still carry what SSLCommerz's review lists, as when it was
		// offered (BUG-0600): a policy withdrawn or a detail cleared since the order fails the new attempt instead
		err = errCardSiteIncomplete
	} else {
		a, err = pay.CreatePayment(ctx, tenantID, contracts.PaymentRequest{Purpose: contracts.PaymentPurposeOrderPrepayment, RefType: refTypeOrder,
			RefID: orderID, Amount: due, Description: "Order " + o.Number,
			Customer:  contracts.PaymentCustomer{Name: o.Customer.Name, Phone: o.Customer.Phone, Email: o.Customer.Email},
			ReturnURL: row.ReturnURL, CancelURL: row.ReturnURL, Provider: row.Provider,
			IdempotencyKey: fmt.Sprintf("checkout:%s:%d", orderID, n)})
	}
	if err != nil {
		code := "payment_unavailable"
		if ae, ok := apperr.As(err); ok {
			code = ae.Code
		}
		s.d.Log.Warn("checkout: could not open the online payment", "order", orderID, "attempt", n, "err", err)
		if ferr := s.closeOnline(ctx, tenantID, orderID, nil, n, code); ferr != nil {
			return row, nil, ferr
		}
		row.State, row.FailureCode = OnlineFailed, code
		return row, nil, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, found, err := s.st.onlineByOrder(ctx, tx, orderID, true)
		if err != nil || !found {
			return err
		}
		if cur.AttemptNo == n && cur.AttemptID == nil {
			id := a.ID
			cur.AttemptID = &id
			if err := s.st.updateOnline(ctx, tx, &cur, s.now()); err != nil {
				return err
			}
		}
		row = cur
		return nil
	})
	if err != nil {
		return row, nil, err
	}
	if contracts.PaymentStatusFinal(a.Status) && !contracts.PaymentStatusPaid(a.Status) { // declined at once
		if err := s.closeOnline(ctx, tenantID, orderID, &a.ID, n, orDefault(a.FailureCode, "payment_"+a.Status)); err != nil {
			return row, nil, err
		}
		row.State, row.FailureCode = OnlineFailed, orDefault(a.FailureCode, "payment_"+a.Status)
	}
	return row, &a, nil
}

// retake holds the stock of an online order again (its hold was released when an attempt closed). A hold that is
// still active is kept as is; an insufficient stock answers 422 insufficient_stock.
func (s *service) retake(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, row onlinePayment, ttl time.Duration) error {
	inv, ok := s.inventory()
	if !ok || row.ReservationRef == "" {
		return nil
	}
	r, err := inv.GetReservation(ctx, tenantID, row.ReservationRef)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	switch r.Status {
	case contracts.ReservationActive, contracts.ReservationCommitted:
		return nil
	case contracts.ReservationExpired:
		return nil // sales learnt it from stock.reservation.expired and reserves for the order itself on confirm
	}
	lines := make([]contracts.ReserveLine, 0, len(r.Lines))
	for _, l := range r.Lines {
		wh := l.WarehouseID
		lines = append(lines, contracts.ReserveLine{ProductID: l.ProductID, WarehouseID: &wh, Qty: l.Qty})
	}
	if len(lines) == 0 {
		return nil
	}
	return db.Savepoint(ctx, tx, func() error {
		_, err := inv.Reserve(ctx, tenantID, contracts.ReserveRequest{Ref: row.ReservationRef, Lines: lines, TTL: ttl})
		return err
	})
}

// pin removes the TTL of an online order's own hold once the order is confirmed (Release + Reserve TTL 0 on the same
// ref inside the caller's transaction, like live's lock conversion): from then on the order holds its stock like any
// confirmed order. A released hold is taken again (insufficient stock fails the confirmation); an expired one is
// left to sales (it reserves for the order itself).
func (s *service) pin(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, row onlinePayment) error {
	inv, ok := s.inventory()
	if !ok || !row.OwnReservation || row.ReservationRef == "" {
		return nil
	}
	r, err := inv.GetReservation(ctx, tenantID, row.ReservationRef)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if r.Status == contracts.ReservationExpired || r.Status == contracts.ReservationCommitted {
		return nil
	}
	lines := make([]contracts.ReserveLine, 0, len(r.Lines))
	for _, l := range r.Lines {
		wh := l.WarehouseID
		lines = append(lines, contracts.ReserveLine{ProductID: l.ProductID, WarehouseID: &wh, Qty: l.Qty})
	}
	if len(lines) == 0 {
		return nil
	}
	return db.Savepoint(ctx, tx, func() error {
		if r.Status == contracts.ReservationActive {
			if err := inv.Release(ctx, tenantID, row.ReservationRef); err != nil {
				return err
			}
		}
		_, err := inv.Reserve(ctx, tenantID, contracts.ReserveRequest{Ref: row.ReservationRef, Lines: lines, TTL: 0})
		return err
	})
}

// release frees an online order's own hold (the attempt closed without money); idempotent.
func (s *service) release(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, row onlinePayment) {
	inv, ok := s.inventory()
	if !ok || !row.OwnReservation || row.ReservationRef == "" {
		return
	}
	if err := db.Savepoint(ctx, tx, func() error { return inv.Release(ctx, tenantID, row.ReservationRef) }); err != nil && !apperr.IsNotFound(err) {
		s.d.Log.Warn("checkout: could not release an online order's stock hold", "ref", row.ReservationRef, "err", err)
	}
}

// closeOnline marks the current attempt (number n, or attempt id) of an awaiting order failed and releases its hold.
func (s *service) closeOnline(ctx context.Context, tenantID, orderID uuid.UUID, attemptID *uuid.UUID, n int, code string) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		row, found, err := s.st.onlineByOrder(ctx, tx, orderID, true)
		if err != nil || !found || row.State != OnlineAwaiting {
			return err
		}
		current := (attemptID != nil && row.AttemptID != nil && *row.AttemptID == *attemptID) || (n > 0 && row.AttemptNo == n)
		if !current {
			return nil // an older attempt closed: the current one decides
		}
		row.State, row.FailureCode = OnlineFailed, truncateRunes(code, 60)
		if attemptID != nil && row.AttemptID == nil {
			row.AttemptID = attemptID
		}
		s.release(db.WithTx(ctx, tx), tx, tenantID, row)
		if err := s.st.updateOnline(ctx, tx, &row, s.now()); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "checkout.online_payment.failed", Resource: "checkout.online_payment",
			ResourceID: row.ID.String(), After: map[string]any{"order_id": orderID, "attempt_no": row.AttemptNo, "failure_code": row.FailureCode},
			At: s.now(), Actor: audit.System("checkout")})
	})
}
