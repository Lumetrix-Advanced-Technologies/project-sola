package checkout

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
)

// --- payments events --------------------------------------------------------------------------------------------

// onPaymentEvent moves a pay-first order on its payment's outcome.
func (s *service) onPaymentEvent(ctx context.Context, e events.Event) error {
	var p contracts.PaymentEvent
	if err := e.Decode(&p); err != nil {
		return events.Permanent(errBadPayload(e.Type))
	}
	if p.RefType != refTypeOrder || p.Purpose != contracts.PaymentPurposeOrderPrepayment || p.RefID == uuid.Nil || p.AttemptID == uuid.Nil {
		return nil
	}
	ctx = audit.WithActor(ctx, audit.System("checkout"))
	if e.Type == contracts.EventPaymentCaptured {
		return s.confirmPaid(ctx, e.TenantID, p)
	}
	code := strings.TrimPrefix(e.Type, "payments.payment.")
	if p.FailureCode != "" {
		code = p.FailureCode
	} else {
		code = "payment_" + code
	}
	return s.closeOnline(ctx, e.TenantID, p.RefID, &p.AttemptID, 0, code)
}

// confirmPaid records a captured online payment on the order and confirms the draft (→ pending_verification,
// already paid) in one transaction. Money is always recorded; when the order cannot be confirmed (stock gone, the
// order was cancelled meanwhile) the row is flagged needs_review for the merchant (refund or confirm by hand).
func (s *service) confirmPaid(ctx context.Context, tenantID uuid.UUID, p contracts.PaymentEvent) error {
	orders, err := s.orders()
	if err != nil {
		return err
	}
	amt := p.AmountCaptured
	if amt.Minor <= 0 {
		amt = p.Amount
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		row, found, err := s.st.onlineByOrder(ctx, tx, p.RefID, true)
		if err != nil || !found {
			return err
		}
		if row.PaidAttemptID != nil && *row.PaidAttemptID == p.AttemptID {
			return nil // duplicate delivery
		}
		tctx := db.WithTx(ctx, tx)
		var snap contracts.OrderSnapshot
		err = db.Savepoint(tctx, tx, func() error {
			var err error
			snap, err = orders.RecordPayment(tctx, tenantID, row.OrderID, contracts.OrderPayment{DedupeKey: "payments:" + p.AttemptID.String(),
				Kind: contracts.OrderPaymentPrepaid, Method: p.Provider, Reference: p.AttemptID.String(), Amount: amt, ReceivedAt: s.now()})
			return err
		})
		if err != nil {
			if !isClientError(err) {
				return err
			}
			return s.flagReview(ctx, tx, &row, p.AttemptID, codeOf(err))
		}
		now := s.now()
		switch {
		case row.State == OnlinePaid || row.State == OnlineReview || row.State == OnlineCOD:
			// a second capture, or one after the customer switched to cash on delivery: the money is recorded on
			// the order (paid / refund_due tell the merchant); nothing to confirm
			return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "checkout.online_payment.extra_capture", Resource: "checkout.online_payment",
				ResourceID: row.ID.String(), After: map[string]any{"order_id": row.OrderID, "attempt_id": p.AttemptID, "state": row.State}, At: now})
		case snap.Status == contracts.StatusCancelled:
			return s.flagReview(ctx, tx, &row, p.AttemptID, "order_cancelled")
		case snap.Status != contracts.StatusDraft: // confirmed some other way meanwhile (staff)
			row.State, row.PaidAttemptID, row.PaidAt = OnlinePaid, &p.AttemptID, &now
			return s.st.updateOnline(ctx, tx, &row, now)
		}
		err = db.Savepoint(tctx, tx, func() error {
			if err := s.pin(tctx, tx, tenantID, row); err != nil {
				return err
			}
			_, err := orders.Transition(tctx, tenantID, row.OrderID, contracts.StatusPendingVerification, "paid online ("+p.Provider+")")
			return err
		})
		if err != nil {
			if !isClientError(err) {
				return err
			}
			s.d.Log.Warn("checkout: a paid online order could not be confirmed", "order", row.OrderID, "err", err)
			return s.flagReview(ctx, tx, &row, p.AttemptID, codeOf(err))
		}
		row.State, row.PaidAttemptID, row.PaidAt, row.ConfirmedAt, row.FailureCode = OnlinePaid, &p.AttemptID, &now, &now, ""
		if err := s.st.updateOnline(ctx, tx, &row, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "checkout.online_payment.paid", Resource: "checkout.online_payment",
			ResourceID: row.ID.String(), After: map[string]any{"order_id": row.OrderID, "attempt_id": p.AttemptID, "amount_minor": amt.Minor,
				"currency": amt.Currency}, At: now})
	})
}

func (s *service) flagReview(ctx context.Context, tx pgx.Tx, row *onlinePayment, attemptID uuid.UUID, code string) error {
	now := s.now()
	row.State, row.PaidAttemptID, row.PaidAt, row.FailureCode = OnlineReview, &attemptID, &now, truncateRunes(code, 60)
	if err := s.st.updateOnline(ctx, tx, row, now); err != nil {
		return err
	}
	return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "checkout.online_payment.needs_review", Resource: "checkout.online_payment",
		ResourceID: row.ID.String(), After: map[string]any{"order_id": row.OrderID, "attempt_id": attemptID, "reason": row.FailureCode}, At: now})
}

// onlineOrderCancelled closes the online payment of an order cancelled before it was paid: the open attempt is
// cancelled at payments (best effort; a capture racing it is recorded by confirmPaid and flagged for review).
func (s *service) onlineOrderCancelled(ctx context.Context, tenantID, orderID uuid.UUID) error {
	var attempt *uuid.UUID
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		row, found, err := s.st.onlineByOrder(ctx, tx, orderID, true)
		if err != nil || !found || (row.State != OnlineAwaiting && row.State != OnlineFailed) {
			return err
		}
		if row.State == OnlineAwaiting {
			attempt = row.AttemptID
		}
		row.State = OnlineCancelled
		return s.st.updateOnline(ctx, tx, &row, s.now())
	})
	if err != nil || attempt == nil {
		return err
	}
	if pay, ok := s.payments(); ok {
		if _, err := pay.CancelAttempt(ctx, tenantID, *attempt, "order cancelled"); err != nil && !errors.Is(err, contracts.ErrPaymentNotCancellable) &&
			!apperr.IsNotFound(err) {
			s.d.Log.Warn("checkout: could not cancel the payment of a cancelled order", "order", orderID, "err", err)
		}
	}
	return nil
}

// --- public: status, retry, cash on delivery --------------------------------------------------------------------

// fillOnline adds the online payment of a pay-first order to its status: while the order is a draft the next action
// is the payment (pay_online, payment_failed, paid).
func (s *service) fillOnline(ctx context.Context, tenantID uuid.UUID, o contracts.OrderSnapshot, cfg Settings, st *PublicStatus) {
	row, found, err := s.onlineFor(ctx, tenantID, o.ID)
	if err != nil || !found {
		return
	}
	pay := s.paymentChoices(ctx, tenantID, cfg)
	pub := &PublicOnlinePayment{State: row.State, Provider: row.Provider, Method: row.Method, AmountMinor: row.AmountMinor, Currency: row.Currency,
		Attempts: row.AttemptNo, FailureCode: row.FailureCode}
	st.Payment = pub
	if o.Status != contracts.StatusDraft {
		return
	}
	var a *contracts.PaymentAttempt
	var attemptErr error // why the open attempt could not be read (nil: read, or none on record)
	if row.State == OnlineAwaiting {
		if row.AttemptID == nil { // the attempt was never opened (the process stopped after the submit): open it now
			// a refusal before the row was read (payments missing) returns no row: keep the one we have
			if r, got, err := s.ensureAttempt(ctx, tenantID, o.ID, cfg, false); r.ID != uuid.Nil {
				row, a, attemptErr = r, got, err
			}
		} else if p, ok := s.payments(); ok {
			got, err := p.GetAttempt(ctx, tenantID, *row.AttemptID)
			if err == nil {
				a = &got
			}
			attemptErr = err
		}
		pub.State, pub.Attempts, pub.FailureCode = row.State, row.AttemptNo, row.FailureCode
	}
	if a != nil {
		pub.Mode, pub.AmountMinor, pub.Currency = a.Mode, a.Amount.Minor, a.Amount.Currency
	}
	retryable := row.State == OnlineFailed || (a != nil && contracts.PaymentStatusFinal(a.Status) && !contracts.PaymentStatusPaid(a.Status))
	// cash on delivery stays on offer for as long as the order is unpaid, also while an attempt is open: ChooseCOD
	// cancels that attempt first (BUG-0456: it used to appear only once the attempt had failed or expired, so a
	// shopper who decided not to pay online waited up to the attempt's TTL for the fallback). Not while payments does
	// not answer for the attempt on record: ChooseCOD could not cancel it either, so the button would only lead to an
	// error. An attempt payments no longer knows is closed, so ChooseCOD goes ahead and the button stays.
	unreadable := row.AttemptID != nil && a == nil && attemptErr != nil && !apperr.IsNotFound(attemptErr)
	cod := pay.offersCOD() && (row.State == OnlineFailed || (row.State == OnlineAwaiting && !unreadable))
	pub.CanRetry = retryable
	na := NextAction{Provider: row.Provider}
	switch {
	case row.State == OnlinePaid || row.State == OnlineReview || (a != nil && contracts.PaymentStatusPaid(a.Status)):
		na.Type = NextPaid
		st.Stage = StageReceived
	case retryable || a == nil:
		pub.CODAvailable = cod
		na.Type, na.FailureCode, na.CanRetry, na.CODAvailable = NextPaymentFailed, orDefault(row.FailureCode, "payment_"+statusOf(a)), true, cod
		if na.FailureCode == "payment_" {
			na.FailureCode = "payment_unavailable"
		}
		pub.FailureCode = na.FailureCode
		st.Stage = StageAwaitingPayment
	default:
		pub.CODAvailable = cod
		amt := a.Amount.Minor
		na.Type, na.PaymentURL, na.AmountMinor, na.Currency, na.ExpiresAt = NextPayOnline, a.NextAction.URL, &amt, a.Amount.Currency, a.ExpiresAt
		na.CODAvailable = cod
		st.Stage = StageAwaitingPayment
	}
	st.NextAction = na
}

func statusOf(a *contracts.PaymentAttempt) string {
	if a == nil {
		return ""
	}
	return a.Status
}

// orderForToken resolves a status-capable token (tracking link, used checkout link, advance link) to its order.
func (s *service) orderForToken(ctx context.Context, token string) (resolved, uuid.UUID, error) {
	r, err := s.resolve(ctx, token, resolveOpts{AllowSubmitted: true, UsedAfterExpiry: true})
	if err != nil {
		return r, uuid.Nil, err
	}
	l := r.Link
	ok := l.OrderID != nil && (l.Purpose == PurposeOrderStatus || (l.Submittable() && l.State(s.now()) == StateSubmitted))
	if !ok {
		return r, uuid.Nil, errLinkNotFound
	}
	return r, *l.OrderID, nil
}

// RetryOnline answers POST /public/v1/checkout/orders/{token}/pay: a new payment attempt for a pay-first order whose
// last one failed (the open one when there is one); the status carries next_action pay_online.
func (s *service) RetryOnline(ctx context.Context, token string, meta reqMeta) (PublicStatus, error) {
	r, orderID, err := s.orderForToken(ctx, token)
	if err != nil {
		return PublicStatus{}, err
	}
	if err := s.hit(ctx, "pay", r.Link, meta, r.Cfg.SubmitAttemptsPerHour); err != nil {
		return PublicStatus{}, err
	}
	ctx = audit.WithActor(ctx, audit.Actor{Type: audit.ActorSystem, ID: "checkout-link:" + r.Link.ID.String(), Name: "customer via checkout link"})
	row, _, err := s.ensureAttempt(ctx, r.Link.TenantID, orderID, r.Cfg, true)
	if err != nil && (!isClientError(err) || errors.Is(err, errNotOnline) || apperr.HasCode(err, "insufficient_stock")) {
		return PublicStatus{}, err
	}
	if row.State == OnlineCOD {
		return PublicStatus{}, apperr.Conflict("cod_chosen", "this order is paid on delivery")
	}
	return s.statusFor(ctx, r.Link.TenantID, orderID, r.Cfg)
}

// ChooseCOD answers POST /public/v1/checkout/orders/{token}/cod: the customer gives up paying online and takes cash
// on delivery (only when the store offers it). The open attempt is cancelled first; a capture that won the race
// keeps the order paid instead.
func (s *service) ChooseCOD(ctx context.Context, token string, meta reqMeta) (PublicStatus, error) {
	r, orderID, err := s.orderForToken(ctx, token)
	if err != nil {
		return PublicStatus{}, err
	}
	tenantID, cfg := r.Link.TenantID, r.Cfg
	if err := s.hit(ctx, "cod", r.Link, meta, cfg.SubmitAttemptsPerHour); err != nil {
		return PublicStatus{}, err
	}
	ctx = audit.WithActor(ctx, audit.Actor{Type: audit.ActorSystem, ID: "checkout-link:" + r.Link.ID.String(), Name: "customer via checkout link"})
	row, found, err := s.onlineFor(ctx, tenantID, orderID)
	if err != nil {
		return PublicStatus{}, err
	}
	if !found {
		return PublicStatus{}, errNotOnline
	}
	switch row.State {
	case OnlineCOD:
		return s.statusFor(ctx, tenantID, orderID, cfg) // idempotent
	case OnlinePaid, OnlineReview:
		return PublicStatus{}, errPaidOnce
	case OnlineCancelled:
		return PublicStatus{}, apperr.Unprocessable("order_cancelled", "this order was cancelled")
	}
	if !s.paymentChoices(ctx, tenantID, cfg).offersCOD() {
		return PublicStatus{}, errNoCOD
	}
	pay, ok := s.payments()
	if ok && row.AttemptID != nil {
		a, err := pay.CancelAttempt(ctx, tenantID, *row.AttemptID, "customer chose cash on delivery")
		switch {
		case err == nil:
		case errors.Is(err, contracts.ErrPaymentNotCancellable) && contracts.PaymentStatusPaid(a.Status):
			if err := s.confirmPaid(ctx, tenantID, eventOf(a)); err != nil {
				return PublicStatus{}, err
			}
			return PublicStatus{}, errPaidOnce
		case errors.Is(err, contracts.ErrPaymentNotCancellable), apperr.IsNotFound(err):
			// already closed: nothing to stop
		default:
			return PublicStatus{}, err
		}
	}
	orders, err := s.orders()
	if err != nil {
		return PublicStatus{}, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, found, err := s.st.onlineByOrder(ctx, tx, orderID, true)
		if err != nil || !found {
			return err
		}
		if cur.State == OnlineCOD {
			return nil
		}
		if cur.State == OnlinePaid || cur.State == OnlineReview {
			return errPaidOnce
		}
		tctx := db.WithTx(ctx, tx)
		if cur.OwnReservation {
			if err := s.retake(tctx, tx, tenantID, cur, s.holdTTL(ctx, tenantID, cfg)); err != nil {
				return err
			}
		}
		if _, err := orders.SetPaymentMethod(tctx, tenantID, orderID, PayCOD, "customer chose cash on delivery after the online payment"); err != nil {
			return err
		}
		if err := s.pin(tctx, tx, tenantID, cur); err != nil {
			return err
		}
		if _, err := orders.Transition(tctx, tenantID, orderID, contracts.StatusPendingVerification, "customer chose cash on delivery"); err != nil {
			return err
		}
		now := s.now()
		cur.State, cur.ConfirmedAt = OnlineCOD, &now
		if err := s.st.updateOnline(ctx, tx, &cur, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "checkout.online_payment.cod_fallback", Resource: "checkout.online_payment",
			ResourceID: cur.ID.String(), After: map[string]any{"order_id": orderID, "attempts": cur.AttemptNo}, At: now})
	})
	if err != nil {
		return PublicStatus{}, err
	}
	return s.statusFor(ctx, tenantID, orderID, cfg)
}

// eventOf turns an attempt into the payload confirmPaid needs (a capture that won a race with a cancellation).
func eventOf(a contracts.PaymentAttempt) contracts.PaymentEvent {
	return contracts.PaymentEvent{AttemptID: a.ID, Number: a.Number, Purpose: a.Purpose, RefType: a.RefType, RefID: a.RefID, Provider: a.Provider,
		Mode: a.Mode, Status: a.Status, Amount: a.Amount, AmountCaptured: a.AmountCaptured, AmountRefunded: a.AmountRefunded}
}
