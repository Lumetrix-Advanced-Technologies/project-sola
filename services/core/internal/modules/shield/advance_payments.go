package shield

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Advance fees through the payments integration (ADR-0021 staged plan step 4, 2026-12-02).
//
//	startAdvance (verification.go)  → advance_payments row "initiated", rail payments, jobs request / remind / expire
//	runAdvanceRequest  (job)        → a provider must be able to take the payment (contracts.Payments.ListProviders;
//	                                  none → manual review), then the link and the message → awaiting_payment
//	POST /public/…/advance/{t}/pay  → contracts.Payments.CreatePayment(purpose advance_fee, ref sales.order <order>,
//	                                  provider chosen by the shopper among the usable ones (BD: bKash or Nagad, the
//	                                  pack default bKash first) → next_action
//	payments.payment.* (events)     → applyPaymentResult: captured → paid → ready_for_dispatch (or unallocated);
//	                                  failed / expired / cancelled → that attempt closed (the advance stays open until
//	                                  its own advance_fee_ttl_hours); refunded → refunded
//	GET  /public/…/advance/{t}/return → where payments' return page sends the payer: GetAttempt (payments pulled it
//	                                  already), apply, redirect to the page with ?payment=
//	runAdvanceExpire   (job)        → last read of every attempt, open ones cancelled, then advance_fee_expired_action
//	refunds                         → contracts.Payments.Refund (its outcome also arrives as payments.payment.refunded)
//
// Money is never accepted on a redirect: shield moves on the attempt state payments verified (webhook or pull,
// D-057). Owletly never holds the money: the shopper pays the merchant's own provider account (ADR-0021 Flow B;
// kb/legal/bangladesh-payments-and-bkash.md §5 A1). Accounting is exactly-once: books posts the advance from
// payments.payment.captured / refunded (it ignores shield.advance_fee.paid / refunded for rail payments), sales
// records it from the same events.

// legacyWalletRailForTest makes startAdvance create deprecated wallet-kind attempts for the tenants it holds (keys
// uuid.UUID): tests use it to stand for attempts created before the migration (in flight). Production never sets it.
var legacyWalletRailForTest sync.Map

func (s *service) railFor(tenantID uuid.UUID) string {
	if _, ok := legacyWalletRailForTest.Load(tenantID); ok {
		return RailWallet
	}
	return RailPayments
}

// --- ports -------------------------------------------------------------------------------------

func (s *service) payments() (contracts.Payments, bool) {
	p, err := ports.Get[contracts.Payments](s.d.Ports)
	return p, err == nil
}

// errNoAdvanceProvider: no payment provider can take the advance fee for this workspace (422).
var errNoAdvanceProvider = apperr.Unprocessable("advance_provider_not_ready",
	"no online payment provider can collect the advance fee for this workspace")

// transient reports an outage worth retrying (payments or the provider unavailable), as opposed to a refusal. A refund
// whose answer the wallet lost (refund_outcome_unknown) is unavailable but never retried: the wallet may have made it
// (BUG-1108).
func transient(err error) bool {
	if err == nil {
		return false
	}
	if apperr.HasCode(err, walletRefundOutcomeUnknown) {
		return false
	}
	if errors.Is(err, ikit.ErrUnavailable) {
		return true
	}
	ae, ok := apperr.As(err)
	if !ok {
		return true
	}
	return ae.Kind == apperr.KindUnavailable || ae.Kind == apperr.KindInternal
}

// refundModes maps each payments provider of the workspace to its refund mode (contracts.PaymentRefundMode*: Nagad
// is manual). Empty when payments is not reachable.
func (s *service) refundModes(ctx context.Context, tenantID uuid.UUID) map[string]string {
	out := map[string]string{}
	pay, ok := s.payments()
	if !ok {
		return out
	}
	ps, err := pay.ListProviders(ctx, tenantID)
	if err != nil {
		return out
	}
	for _, p := range ps {
		if p.RefundMode != "" {
			out[p.Name] = p.RefundMode
		}
	}
	return out
}

// decorateAdvances fills the response-only RefundMode of rail-payments advances whose provider is known, and the
// RefundOutside of advances only the merchant can refund (BUG-1021).
func (s *service) decorateAdvances(ctx context.Context, tenantID uuid.UUID, advs []AdvancePayment) {
	var modes map[string]string
	var rules *advanceRules
	for i := range advs {
		if (advs[i].Status == PayPaid || advs[i].Status == PayRefunded) && advs[i].NetPaid() > 0 {
			if rules == nil {
				r := advanceRules{}
				if cfg, err := s.settings(ctx, tenantID); err == nil {
					r = s.rulesFor(ctx, tenantID, cfg)
				}
				rules = &r
			}
			advs[i].RefundOutside = refundOutsideReason(advs[i], *rules, s.now())
		}
		if advs[i].Rail != RailPayments || advs[i].Provider == "" {
			continue
		}
		if modes == nil {
			modes = s.refundModes(ctx, tenantID)
		}
		advs[i].RefundMode = modes[advs[i].Provider]
	}
}

// advanceProviders lists the payment providers that can take an advance fee now (available in the workspace's
// country pack, enabled, ready), the pack default first; why says what blocks the default when none can.
func (s *service) advanceProviders(ctx context.Context, tenantID uuid.UUID) (usable []string, why string, err error) {
	pay, ok := s.payments()
	if !ok {
		return nil, "online payments are not installed", nil
	}
	ps, err := pay.ListProviders(ctx, tenantID)
	if err != nil {
		return nil, "", err
	}
	for _, p := range ps {
		if p.Available && p.Enabled && p.Ready {
			if p.Default {
				usable = append([]string{p.Name}, usable...)
			} else {
				usable = append(usable, p.Name)
			}
		}
	}
	// SSLCommerz's card only while the shop's pages carry what its website review lists (BUG-0600, advance_shop_site.go)
	usable, cardBlocked := s.withoutUnreadyCard(ctx, tenantID, usable)
	if len(usable) == 0 {
		why = "no provider is set up"
		for _, p := range ps {
			if p.Default {
				why = p.Name + ": " + orDefault(p.Reason, "not ready")
			}
		}
		if cardBlocked {
			why = "sslcommerz: the shop's details and policies are not complete (Checkout → Shop details and policies)"
		}
	}
	return usable, why, nil
}

// pickProvider chooses the provider of a new payments attempt: want when it is usable, else the default usable one.
func (s *service) pickProvider(ctx context.Context, tenantID uuid.UUID, want string) (string, []string, error) {
	usable, why, err := s.advanceProviders(ctx, tenantID)
	if err != nil {
		return "", nil, err
	}
	if len(usable) == 0 {
		return "", nil, apperr.From(errNoAdvanceProvider).WithMessage("no online payment provider can collect the advance fee (%s)", why).
			WithMeta("reason", why)
	}
	if want == "" {
		return usable[0], usable, nil
	}
	if !slices.Contains(usable, want) {
		return "", usable, apperr.Invalid("invalid provider", apperr.Field("provider", "invalid", "choose one of "+strings.Join(usable, ", ")))
	}
	return want, usable, nil
}

// purposeOf is the payments purpose of an advance attempt: the whole amount due of a wallet-paid order (legacy
// collect_prepayment) is an order prepayment; every other advance is an advance fee.
func purposeOf(adv AdvancePayment) string {
	if adv.Mode == FeeModePrepayment {
		return contracts.PaymentPurposeOrderPrepayment
	}
	return contracts.PaymentPurposeAdvanceFee
}

// paymentReturnURL is where payments' return page sends the payer back: shield's public return endpoint for this
// advance (a token signed for the advance, valid a week past its expiry so a late return still lands).
func (s *service) paymentReturnURL(cfg Settings, tenantID uuid.UUID, adv AdvancePayment) string {
	tok := s.signAdvanceToken(advanceToken{TenantID: tenantID, AdvanceID: adv.ID, Exp: adv.ExpiresAt.Add(7 * 24 * time.Hour).Unix()})
	return s.hookURL(cfg, "/public/v1/shield/advance/"+tok+"/return")
}

// --- request (job) -------------------------------------------------------------------------------

// requestViaPayments is runAdvanceRequest for the payments rail: no payment is created yet (a payments attempt
// lives attempt_ttl_minutes; the shopper opens the link hours later): a provider must be able to take it, then the
// link and the message. No usable provider → manual review (the merchant collects it another way or approves).
func (s *service) requestViaPayments(ctx context.Context, tenantID uuid.UUID, cfg Settings, adv AdvancePayment, o contracts.OrderSnapshot, last bool) error {
	provider, _, perr := s.pickProvider(ctx, tenantID, "")
	if perr != nil && transient(perr) && !last {
		return perr // payments down: retry before handing the order to the merchant
	}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.advance(ctx, tx, adv.ID, true)
		if err != nil {
			return err
		}
		lv, err := s.st.verification(ctx, tx, adv.OrderID, true)
		if err != nil {
			return err
		}
		if cur.Status != PayInitiated || (lv.State != StAdvancePending && lv.State != StAwaitingPayment) {
			return nil
		}
		now := s.now()
		if perr != nil {
			code := "no_payment_provider"
			cur.Status, cur.FailureCode = PayCancelled, &code
			if err := s.st.updateAdvance(ctx, tx, &cur, now); err != nil {
				return err
			}
			inc(s.met.advance, "no_provider")
			return s.manualReview(ctx, tx, tenantID, &lv, fmt.Sprintf("the advance fee of %s cannot be collected online (%s): set up bKash under "+
				"Payments → Providers, or collect it yourself and approve the order", taka(cur.AmountMinor, cur.Currency), apperr.From(perr).Message))
		}
		if cur.Provider == "" {
			cur.Provider = provider
		}
		if cur.LinkURL == nil {
			url, jti := s.issueLink(ctx, tx, tenantID, cfg, o, cur)
			cur.LinkURL, cur.LinkJTI = &url, jti
		}
		if err := s.st.updateAdvance(ctx, tx, &cur, now); err != nil {
			return err
		}
		if lv.State == StAdvancePending {
			lv.State = StAwaitingPayment
			if err := s.st.updateVerification(ctx, tx, &lv, now); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, tenantID, EvAdvanceRequested, cur.OrderID.String(), advanceRequestedEvent{AdvanceFeeID: cur.ID,
				OrderID: cur.OrderID, Attempt: cur.Attempt, AmountMinor: cur.AmountMinor, Currency: cur.Currency, Mode: cur.Mode,
				ExpiresAt: cur.ExpiresAt, LinkJTI: cur.LinkJTI, WalletProvider: cur.Provider, Rail: RailPayments, Provider: cur.Provider}); err != nil {
				return err
			}
		}
		adv = cur
		return nil
	})
	if err != nil || perr != nil {
		return err
	}
	if adv.NotifiedAt == nil && adv.LinkURL != nil && cfg.SendAdvanceLink && adv.Status == PayInitiated {
		if sent := s.sendAdvanceMessage(ctx, tenantID, cfg, o, adv, false); sent {
			now := s.now()
			_ = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `UPDATE shield.advance_payments SET notified_at=$2 WHERE id=$1 AND notified_at IS NULL`, adv.ID, now)
				return err
			})
		}
	}
	return nil
}

// --- pay (public page) ---------------------------------------------------------------------------

// startViaPayments opens (or resumes) the payments attempt of an advance for the shopper's chosen provider and
// answers its next action (the provider's hosted page, or the simulator's TEST page).
func (s *service) startViaPayments(ctx context.Context, tenantID uuid.UUID, cfg Settings, adv AdvancePayment, provider, returnURL string) (PayStart, error) {
	pay, ok := s.payments()
	if !ok {
		return PayStart{}, apperr.Unavailable("payments_unavailable", "online payments are not available right now, please try again later")
	}
	if adv.Status != PayInitiated || !s.now().Before(adv.ExpiresAt) {
		return PayStart{}, apperr.Conflict("payment_closed", "this advance payment is no longer open")
	}
	want := provider
	if want == "" {
		want = adv.Provider // the provider chosen when the request was sent (the pack default)
	}
	chosen, _, err := s.pickProvider(ctx, tenantID, want)
	if err != nil && provider == "" && want != "" && apperr.HasCode(err, "validation_failed") {
		// the earlier choice is no longer usable (switched off meanwhile): the default usable one instead
		chosen, _, err = s.pickProvider(ctx, tenantID, "")
	}
	if err != nil {
		return PayStart{}, err
	}
	provider = chosen
	// resume the current attempt when it is still open on the same provider; close it when the shopper switches
	if adv.PaymentAttemptID != nil {
		cur, err := pay.GetAttempt(ctx, tenantID, *adv.PaymentAttemptID)
		if err != nil && !apperr.IsNotFound(err) {
			return PayStart{}, err
		}
		if err == nil {
			switch {
			case contracts.PaymentStatusPaid(cur.Status) || cur.Status == contracts.PaymentRefunded:
				if _, aerr := s.applyPaymentResult(ctx, tenantID, resultFromAttempt(cur)); aerr != nil {
					return PayStart{}, aerr
				}
				return PayStart{}, apperr.Conflict("payment_closed", "this advance has already been paid")
			case contracts.PaymentStatusOpen(cur.Status) && cur.Provider == provider && cur.NextAction.Type == contracts.PaymentNextRedirect && cur.NextAction.URL != "":
				if returnURL != "" && (adv.ReturnURL == nil || *adv.ReturnURL != returnURL) {
					_ = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
						_, err := tx.Exec(ctx, `UPDATE shield.advance_payments SET return_url=$2 WHERE id=$1`, adv.ID, returnURL)
						return err
					})
				}
				na := cur.NextAction
				id := cur.ID
				return PayStart{Provider: provider, RedirectURL: na.URL, PaymentID: cur.ID.String(), AttemptID: &id, NextAction: &na, Rail: RailPayments}, nil
			case contracts.PaymentStatusOpen(cur.Status):
				closed, cerr := pay.CancelAttempt(ctx, tenantID, cur.ID, "the payer switched to "+provider)
				if errors.Is(cerr, contracts.ErrPaymentNotCancellable) {
					if _, aerr := s.applyPaymentResult(ctx, tenantID, resultFromAttempt(closed)); aerr != nil {
						return PayStart{}, aerr
					}
					return PayStart{}, apperr.Conflict("payment_closed", "this advance has already been paid")
				}
				if cerr != nil {
					return PayStart{}, cerr
				}
			}
		}
	}
	o, err := s.orderOf(ctx, tenantID, adv.OrderID)
	if err != nil {
		return PayStart{}, err
	}
	if o.Status != contracts.StatusAdvanceRequired {
		return PayStart{}, apperr.Conflict("payment_closed", "this order no longer needs an advance")
	}
	var seq int
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		seq, err = s.st.nextAdvanceAttemptSeq(ctx, tx, adv.ID)
		return err
	}); err != nil {
		return PayStart{}, err
	}
	ref := o.Number
	if ref == "" {
		ref = o.ID.String()
	}
	ret := s.paymentReturnURL(cfg, tenantID, adv)
	payer, _ := contracts.NormalizePhone(o.Customer.Phone)
	att, err := pay.CreatePayment(ctx, tenantID, contracts.PaymentRequest{Purpose: purposeOf(adv), RefType: refTypeOrder, RefID: adv.OrderID,
		Amount: money.New(adv.AmountMinor, adv.Currency), Description: "Advance for order " + ref,
		Customer: contracts.PaymentCustomer{Name: o.Customer.Name, Phone: payer}, ReturnURL: ret, CancelURL: ret, Provider: provider,
		IdempotencyKey: fmt.Sprintf("shield:advance:%s:%d", adv.ID, seq)})
	if err != nil {
		inc(s.met.advance, "payment_create_failed")
		return PayStart{}, err
	}
	closedMeanwhile := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.advance(ctx, tx, adv.ID, true)
		if err != nil {
			return err
		}
		now := s.now()
		// recorded whatever happened meanwhile: a capture of this attempt must always find its advance
		if err := s.st.insertAdvanceAttempt(ctx, tx, tenantID, cur, advanceAttempt{PaymentAttemptID: att.ID, Seq: seq, Provider: att.Provider}, now); err != nil {
			return err
		}
		if cur.Status != PayInitiated {
			// the advance closed while the attempt was being opened (paid on another attempt, expired, superseded):
			// the new attempt is closed again by a job (a capture that still happens is kept, owed back)
			closedMeanwhile = true
			return s.enqueueCloseAttempts(ctx, tx, tenantID, cur.ID, cur.OrderID)
		}
		id := att.ID
		cur.PaymentAttemptID, cur.Provider, cur.FailureCode = &id, att.Provider, nil
		cur.PaymentURL = strPtrOrNil(att.NextAction.URL)
		if returnURL != "" {
			cur.ReturnURL = &returnURL
		}
		return s.st.updateAdvance(ctx, tx, &cur, now)
	})
	if err != nil {
		return PayStart{}, err
	}
	if closedMeanwhile {
		return PayStart{}, apperr.Conflict("payment_closed", "this advance payment is no longer open")
	}
	na := att.NextAction
	id := att.ID
	return PayStart{Provider: att.Provider, RedirectURL: na.URL, PaymentID: att.ID.String(), AttemptID: &id, NextAction: &na, Rail: RailPayments}, nil
}

// --- results (events, the return page, pulls) ------------------------------------------------------

// paymentResult is the state of one payments attempt as shield applies it (from an event or GetAttempt).
type paymentResult struct {
	AttemptID   uuid.UUID
	Status      string
	Provider    string
	Amount      money.Amount
	Captured    money.Amount
	Refunded    money.Amount
	FailureCode string
	CapturedAt  *time.Time
	RefundID    string
	LateCapture bool
}

func resultFromAttempt(a contracts.PaymentAttempt) paymentResult {
	return paymentResult{AttemptID: a.ID, Status: a.Status, Provider: a.Provider, Amount: a.Amount, Captured: a.AmountCaptured,
		Refunded: a.AmountRefunded, FailureCode: a.FailureCode, CapturedAt: a.CapturedAt}
}

func resultFromEvent(p contracts.PaymentEvent, at time.Time) paymentResult {
	r := paymentResult{AttemptID: p.AttemptID, Status: p.Status, Provider: p.Provider, Amount: p.Amount, Captured: p.AmountCaptured,
		Refunded: p.AmountRefunded, FailureCode: p.FailureCode, LateCapture: p.LateCapture}
	if p.Refund != nil {
		r.RefundID = p.Refund.ID.String()
	}
	if r.Captured.Minor > 0 && !at.IsZero() {
		t := at.UTC()
		r.CapturedAt = &t
	}
	return r
}

func (r paymentResult) paid() bool {
	return contracts.PaymentStatusPaid(r.Status) || r.Status == contracts.PaymentRefunded || r.Captured.Minor > 0
}

// onPaymentEvent applies payments.payment.* of the advance fees shield collects (purpose advance_fee, or
// order_prepayment for the legacy collect_prepayment mode; ref sales.order). Attempts shield did not create
// (checkout's pay-first orders, billing) are ignored. Idempotent and commutative: the attempt's state decides.
func (s *service) onPaymentEvent(ctx context.Context, e events.Event) error {
	var p contracts.PaymentEvent
	if err := e.Decode(&p); err != nil {
		return events.Permanent(fmt.Errorf("shield: %s: bad payload: %w", e.Type, err))
	}
	if p.RefType != refTypeOrder || p.AttemptID == uuid.Nil {
		return nil
	}
	if p.Purpose != contracts.PaymentPurposeAdvanceFee && p.Purpose != contracts.PaymentPurposeOrderPrepayment {
		return nil
	}
	_, err := s.applyPaymentResult(sysCtx(ctx), e.TenantID, resultFromEvent(p, e.OccurredAt))
	return err
}

// applyPaymentResult records a verified payments attempt state on its advance (idempotent, commutative).
func (s *service) applyPaymentResult(ctx context.Context, tenantID uuid.UUID, r paymentResult) (walletOutcome, error) {
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return walletOutcome{}, err
	}
	rules := s.rulesFor(ctx, tenantID, cfg)
	var out walletOutcome
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		adv, err := s.st.advanceByPaymentAttempt(ctx, tx, r.AttemptID)
		if apperr.IsNotFound(err) {
			out.Status = "ignored" // not an attempt shield created
			return nil
		}
		if err != nil {
			return err
		}
		out = walletOutcome{OrderID: adv.OrderID, Status: "ignored"}
		attemptsOf := adv.ID                                                    // the advance the attempt was created for (a duplicate gets its own row below)
		if adv.ReturnURL != nil && allowedReturnURL(*adv.ReturnURL, cfg, adv) { // re-checked: never an open redirect
			out.ReturnURL = *adv.ReturnURL
		} else if adv.LinkURL != nil {
			out.ReturnURL = *adv.LinkURL
		}
		now := s.now()
		holds := adv.PaymentAttemptID != nil && *adv.PaymentAttemptID == r.AttemptID
		switch {
		case contracts.PaymentStatusOpen(r.Status) && !r.paid():
			out.Status = "pending"
			return nil
		case !r.paid(): // failed / expired / cancelled / voided: this attempt closed; the advance stays open
			if holds && adv.Status == PayInitiated {
				code := orDefault(r.FailureCode, "payment_"+r.Status)
				adv.FailureCode = &code
				if err := s.st.updateAdvance(ctx, tx, &adv, now); err != nil {
					return err
				}
				inc(s.met.advance, "payment_failed")
			}
			out.Status = "failed"
			return nil
		}
		if holds && (adv.Status == PayPaid || adv.Status == PayRefunded) {
			out.Status = "paid"
			if adv.Unallocated {
				out.Status = "unallocated"
			}
			return s.applyRefundTx(ctx, tx, tenantID, &adv, r) // duplicate delivery; refunds may have grown
		}
		if adv.Status == PayPaid || adv.Status == PayRefunded {
			// the advance already holds another payment (the shopper paid twice, e.g. after switching provider):
			// this one is a second, unallocated advance — kept and owed back, never dropped
			n, err := s.st.maxAdvanceAttempt(ctx, tx, adv.OrderID)
			if err != nil {
				return err
			}
			aid := r.AttemptID
			dup := AdvancePayment{ID: ids.New(), VerificationID: adv.VerificationID, OrderID: adv.OrderID, Attempt: n + 1, Rail: RailPayments,
				Provider: r.Provider, AmountMinor: adv.AmountMinor, Currency: adv.Currency, Mode: adv.Mode, PaymentAttemptID: &aid,
				LinkURL: adv.LinkURL, Status: PayInitiated, ExpiresAt: now, CreatedAt: now}
			if err := s.st.insertAdvance(ctx, tx, tenantID, dup); err != nil {
				return err
			}
			adv = dup
		}
		v, err := s.st.verificationByID(ctx, tx, adv.VerificationID, true)
		if err != nil {
			return err
		}
		paidAt := now
		if r.CapturedAt != nil {
			paidAt = r.CapturedAt.UTC()
		}
		amt := r.Captured.Minor
		if amt <= 0 {
			amt = r.Amount.Minor
		}
		wasOpen := adv.Status == PayInitiated
		aid := r.AttemptID
		adv.Status, adv.PaidAt, adv.PaidAmountMinor, adv.FailureCode = PayPaid, &paidAt, &amt, nil
		adv.PaymentAttemptID, adv.Provider = &aid, orDefault(r.Provider, adv.Provider)
		mismatch := !strings.EqualFold(orDefault(r.Amount.Currency, adv.Currency), adv.Currency) || amt < adv.AmountMinor
		// a capture on an attempt the shopper switched away from (payments flags it late_capture) still pays an advance
		// that is open — like a switched-away wallet payment; once the advance closed it is unallocated, owed back
		open := wasOpen && (v.State == StAdvancePending || v.State == StAwaitingPayment) && v.Decision == contracts.DecisionAdvanceFee
		if existing, err := s.st.paidAdvance(ctx, tx, adv.OrderID); err != nil {
			return err
		} else if existing != nil && existing.ID != adv.ID {
			open = false // the order already has an allocated advance (paid twice)
		}
		latest, err := s.st.latestAdvance(ctx, tx, adv.OrderID)
		if err != nil {
			return err
		}
		if latest.ID != adv.ID {
			open = false // an older attempt paid after a newer one was created
		}
		adv.Unallocated = mismatch || !open
		// a payment that lands after its order was cancelled (the shopper was on the provider's page when the merchant
		// cancelled, and shield saw the cancellation first) is money held for a cancelled order: with
		// advance_refund_on_cancel it is refunded automatically, like an advance paid just before the cancellation
		// (refundOnCancel). Adversarial review 2026-12-02: it used to wait for a manual refund.
		cancelled := adv.Unallocated && s.orderCancelled(ctx, tx, tenantID, adv.OrderID)
		autoRefund := cancelled && cfg.AdvanceRefundOnCancel
		if adv.Unallocated {
			// a late, duplicate or mismatching payment is owed back to the shopper (DCOG ৩.৫.১, ৩.১.১৯; legal §5 A11)
			why := "late or duplicate advance payment: reinstate the order or refund it"
			if cancelled {
				why = reasonOrderCancelled + ": the advance was paid after the cancellation"
			}
			s.startRefundClock(&adv, rules, paidAt, why, false)
			if cancelled && adv.RefundDueReason == nil {
				adv.RefundDueReason = &why // the cancellation is handled for it (cancelHandled), with or without a clock
			}
		}
		if err := s.st.updateAdvance(ctx, tx, &adv, now); err != nil {
			return err
		}
		// once paid, the advance's other open attempts are closed (a shopper who switched provider cannot pay twice;
		// a capture that still lands is kept and owed back)
		if err := s.enqueueCloseAttempts(ctx, tx, tenantID, attemptsOf, adv.OrderID); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvAdvancePaid, adv.OrderID.String(), advancePaidEvent{AdvanceFeeID: adv.ID,
			OrderID: adv.OrderID, AmountMinor: amt, Currency: adv.Currency, WalletProvider: adv.Provider, PaidAt: paidAt,
			Unallocated: adv.Unallocated, Rail: RailPayments, Provider: adv.Provider, PaymentAttemptID: &aid}); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.advance_fee.paid", Resource: "shield.advance_payment",
			ResourceID: adv.ID.String(), After: map[string]any{"amount_minor": amt, "provider": adv.Provider, "payment_attempt_id": aid,
				"rail": RailPayments, "unallocated": adv.Unallocated, "late_capture": r.LateCapture}, At: now}); err != nil {
			return err
		}
		if adv.Unallocated {
			out.Status = "unallocated"
			inc(s.met.advance, "unallocated")
			if err := s.scheduleRefundJobs(ctx, tx, tenantID, adv, autoRefund); err != nil {
				return err
			}
			if err := s.publishRefundDue(ctx, tx, tenantID, adv, autoRefund); err != nil {
				return err
			}
			why := fmt.Sprintf("advance of %s received (%s) but not applied to the order", taka(amt, adv.Currency), adv.Provider)
			if mismatch {
				why = fmt.Sprintf("advance payment %s does not match the requested %s", taka(amt, orDefault(r.Amount.Currency, adv.Currency)),
					taka(adv.AmountMinor, adv.Currency))
			}
			why += ": reinstate the order (override) or refund it"
			if err := s.publish(ctx, tx, tenantID, EvReviewRequested, adv.OrderID.String(), reviewEvent{VerificationID: v.ID, OrderID: v.OrderID, Reason: why}); err != nil {
				return err
			}
			return s.applyRefundTx(ctx, tx, tenantID, &adv, r)
		}
		out.Status = "paid"
		inc(s.met.advance, "paid")
		v.State, v.AdvancePaidAt = StPaid, &paidAt
		if err := s.st.updateVerification(ctx, tx, &v, now); err != nil {
			return err
		}
		tid := tenantID
		if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobDispatchSLA, TenantID: &tid,
			RunAt: paidAt.Add(time.Duration(cfg.DispatchSLAHours) * time.Hour), Payload: jobs.MustJSON(advanceJob{OrderID: adv.OrderID, AdvanceID: adv.ID}),
			UniqueKey: "shield:sla:" + adv.OrderID.String()}); err != nil {
			return err
		}
		if err := s.approve(ctx, tx, tenantID, &v, fmt.Sprintf("shield: advance fee %s paid (%s)", taka(amt, adv.Currency), adv.Provider)); err != nil {
			return err
		}
		return s.applyRefundTx(ctx, tx, tenantID, &adv, r)
	})
	return out, err
}

// orderCancelled reports whether the order is cancelled (read through the orders port in the caller's transaction).
// Unknown (no orders port, a read error) is false: the payment is then only owed back, never refunded blindly.
func (s *service) orderCancelled(ctx context.Context, tx pgx.Tx, tenantID, orderID uuid.UUID) bool {
	o, err := s.orders()
	if err != nil {
		return false
	}
	snap, err := o.GetOrder(db.WithTx(ctx, tx), tenantID, orderID)
	if err != nil {
		s.d.Log.Warn("shield: order unreadable while applying a late advance payment", "order", orderID, "err", err)
		return false
	}
	return snap.Status == contracts.StatusCancelled
}

// applyRefundTx records what payments refunded of the advance's attempt (cumulative, so a redelivered or older
// event never counts twice) and publishes shield.advance_fee.refunded for the new part.
func (s *service) applyRefundTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, adv *AdvancePayment, r paymentResult) error {
	if r.Refunded.Minor <= 0 || adv.PaidAmountMinor == nil {
		return nil
	}
	cur := int64(0)
	switch {
	case adv.RefundedAmountMinor != nil:
		cur = *adv.RefundedAmountMinor
	case adv.Status == PayRefunded:
		cur = *adv.PaidAmountMinor
	}
	total := min(r.Refunded.Minor, *adv.PaidAmountMinor)
	if total <= cur {
		return nil
	}
	now := s.now()
	delta := total - cur
	ref := r.RefundID
	if ref == "" && adv.RefundRef != nil {
		ref = *adv.RefundRef
	}
	adv.Status, adv.RefundedAt, adv.RefundedAmountMinor, adv.RefundStartedAt = PayRefunded, &now, &total, nil
	if ref != "" {
		adv.RefundRef = &ref
	}
	if adv.NetPaid() == 0 {
		adv.RefundDueAt, adv.RefundDueReason = nil, nil
	}
	if err := s.st.updateAdvance(ctx, tx, adv, now); err != nil {
		return err
	}
	inc(s.met.advance, "refunded")
	if err := s.publish(ctx, tx, tenantID, EvAdvanceRefunded, adv.OrderID.String(), advanceRefundedEvent{AdvanceFeeID: adv.ID,
		OrderID: adv.OrderID, AmountMinor: delta, Currency: adv.Currency, WalletProvider: adv.Provider, RefundRef: ref,
		Rail: RailPayments, Provider: adv.Provider, PaymentAttemptID: adv.PaymentAttemptID, RefundedTotalMinor: total}); err != nil {
		return err
	}
	return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.advance_fee.refunded", Resource: "shield.advance_payment",
		ResourceID: adv.ID.String(), After: map[string]any{"amount_minor": delta, "refunded_total_minor": total, "refund_ref": ref,
			"rail": RailPayments}, At: now})
}

// confirmAttempt reads a payments attempt that belongs to the order and applies it (the public return page and
// the expiry's last look). payments pulled the provider before; GetAttempt is its verified record.
func (s *service) confirmAttempt(ctx context.Context, tenantID, orderID, attemptID uuid.UUID) (walletOutcome, error) {
	pay, ok := s.payments()
	if !ok {
		return walletOutcome{}, apperr.Unavailable("payments_unavailable", "online payments are not available")
	}
	a, err := pay.GetAttempt(ctx, tenantID, attemptID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return walletOutcome{}, apperr.NotFound("payment", nil)
		}
		return walletOutcome{}, err
	}
	if a.RefType != refTypeOrder || a.RefID != orderID {
		return walletOutcome{}, apperr.NotFound("payment", nil)
	}
	out, err := s.applyPaymentResult(ctx, tenantID, resultFromAttempt(a))
	if err == nil && out.Status == "ignored" {
		return out, apperr.NotFound("payment", nil)
	}
	return out, err
}

// expirePaymentsAttempts is the last look before an advance on the payments rail expires: every attempt is read
// (a capture wins and is applied), open ones are cancelled so nothing is taken after the deadline — a capture
// that still happens is recorded as a late, unallocated payment owed back to the shopper.
func (s *service) expirePaymentsAttempts(ctx context.Context, tenantID uuid.UUID, adv AdvancePayment, last bool) (bool, error) {
	pay, ok := s.payments()
	if !ok {
		return false, nil
	}
	var atts []advanceAttempt
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		atts, err = s.st.advanceAttemptsOf(ctx, tx, adv.ID)
		return err
	}); err != nil {
		return false, err
	}
	for _, at := range atts {
		a, err := pay.GetAttempt(ctx, tenantID, at.PaymentAttemptID)
		if err != nil {
			if apperr.IsNotFound(err) {
				continue
			}
			if !last {
				return false, err
			}
			continue
		}
		if contracts.PaymentStatusOpen(a.Status) {
			closed, cerr := pay.CancelAttempt(ctx, tenantID, a.ID, "advance fee expired")
			switch {
			case errors.Is(cerr, contracts.ErrPaymentNotCancellable):
				a = closed
			case cerr != nil && transient(cerr) && !last:
				return false, cerr
			case cerr == nil:
				a = closed
			}
		}
		if contracts.PaymentStatusPaid(a.Status) || a.Status == contracts.PaymentRefunded {
			out, err := s.applyPaymentResult(ctx, tenantID, resultFromAttempt(a))
			if err != nil {
				return false, err
			}
			if out.Status == "paid" || out.Status == "unallocated" {
				return true, nil
			}
		}
	}
	return false, nil
}

// runCloseAttempts cancels the open payments attempts of an advance that closed (superseded, approved another way,
// order cancelled): the shopper cannot pay a closed advance; a capture that happened anyway is applied (unallocated,
// owed back). Job shield.advance_close_attempts.
func (s *service) runCloseAttempts(ctx context.Context, j jobs.Job) error {
	var p advanceJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.AdvanceID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad close-attempts job payload: %v", err))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	pay, ok := s.payments()
	if !ok {
		return nil
	}
	var atts []advanceAttempt
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		atts, err = s.st.advanceAttemptsOf(ctx, tx, p.AdvanceID)
		return err
	}); err != nil {
		return err
	}
	for _, at := range atts {
		a, err := pay.GetAttempt(ctx, tenantID, at.PaymentAttemptID)
		if err != nil {
			if apperr.IsNotFound(err) {
				continue
			}
			return err
		}
		if contracts.PaymentStatusOpen(a.Status) {
			closed, cerr := pay.CancelAttempt(ctx, tenantID, a.ID, "advance fee no longer requested")
			if cerr != nil && !errors.Is(cerr, contracts.ErrPaymentNotCancellable) {
				if transient(cerr) {
					return cerr
				}
				s.d.Log.Warn("shield: could not close a payments attempt of a closed advance", "advance", p.AdvanceID, "attempt", a.ID, "err", cerr)
				continue
			}
			a = closed
		}
		if contracts.PaymentStatusPaid(a.Status) || a.Status == contracts.PaymentRefunded {
			if _, err := s.applyPaymentResult(ctx, tenantID, resultFromAttempt(a)); err != nil {
				return err
			}
		}
	}
	return nil
}

// --- refunds -------------------------------------------------------------------------------------

// refundViaPayments refunds (part of) a paid advance through contracts.Payments, to the original payment (never
// another channel, never store credit; legal §5 A7, A10). One refund in flight per advance (claim); the outcome
// also arrives as payments.payment.refunded, applied idempotently by applyRefundTx.
func (s *service) refundViaPayments(ctx context.Context, tenantID uuid.UUID, cfg Settings, advanceID uuid.UUID, reason string, amountMinor *int64) (AdvancePayment, error) {
	pay, ok := s.payments()
	rules := s.rulesFor(ctx, tenantID, cfg)
	var adv AdvancePayment
	var amount int64
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.advance(ctx, tx, advanceID, true)
		if err != nil {
			return err
		}
		if (cur.Status != PayPaid && cur.Status != PayRefunded) || cur.NetPaid() <= 0 {
			return apperr.Conflict("not_refundable", "only paid advances with money left can be refunded")
		}
		if cur.PaymentAttemptID == nil {
			// paid, but not through a payments attempt Owletly holds (the demo seed's historical advances, BUG-0523):
			// there is no payment to refund online, the merchant refunds from its own wallet account
			where := "your own merchant account"
			if contains(walletProviders, cur.Provider) {
				label, _ := providerLabel(cur.Provider)
				where = "your " + label + " merchant panel"
			}
			return apperr.Unprocessable("refund_outside_owletly", fmt.Sprintf("this advance was not collected through Owletly's online "+
				"payments, so Owletly cannot refund it: refund the customer from %s, then record that refund here (Record a refund made "+
				"outside Owletly: POST /v1/shield/advance-payments/%s/record-refund) and in Books", where, cur.ID))
		}
		if !ok {
			return apperr.Unavailable("payments_unavailable", "online payments are not available to refund the advance")
		}
		now := s.now()
		if cur.RefundStartedAt != nil && now.Sub(*cur.RefundStartedAt) < refundClaimTTL {
			return apperr.Conflict("refund_in_progress", "a refund of this advance is already being processed")
		}
		if err := rules.refundWindowOpen(cur, now); err != nil {
			return err
		}
		amount = cur.NetPaid()
		if amountMinor != nil {
			if *amountMinor <= 0 || *amountMinor > amount {
				return apperr.Invalid("invalid refund", apperr.Field("amount_minor", "invalid", "must be between 1 and the amount still held"))
			}
			amount = *amountMinor
		}
		cur.RefundStartedAt = &now
		adv = cur
		return s.st.updateAdvance(ctx, tx, &cur, now)
	}); err != nil {
		return AdvancePayment{}, err
	}
	release := func() {
		rctx := context.WithoutCancel(ctx)
		_ = s.d.DB.InTenantTx(rctx, tenantID, func(tx pgx.Tx) error {
			_, err := tx.Exec(rctx, `UPDATE shield.advance_payments SET refund_started_at=NULL WHERE id=$1`, advanceID)
			return err
		})
	}
	rf, err := pay.Refund(ctx, tenantID, *adv.PaymentAttemptID, money.New(amount, adv.Currency), reason)
	if err != nil {
		if errors.Is(err, contracts.ErrRefundInProgress) {
			// a refund of this payment is already pending at payments (e.g. a manual Nagad refund the merchant has not
			// confirmed yet): keep the claim, the outcome arrives as payments.payment.refunded
			return AdvancePayment{}, apperr.Conflict("refund_in_progress", "a refund of this advance is already pending under Payments "+
				"(for Nagad: refund it in the Nagad merchant panel, then confirm the pending manual refund)").Wrap(err)
		}
		release()
		if apperr.HasCode(err, "payment_operation_not_supported") {
			return AdvancePayment{}, apperr.Unprocessable("refund_outside_owletly", fmt.Sprintf("%s cannot refund through Owletly: refund the shopper "+
				"from the %s merchant panel and record it (kb/runbooks/payments.md, advance fee refunds)", adv.Provider, adv.Provider)).Wrap(err)
		}
		return AdvancePayment{}, err
	}
	switch rf.Status {
	case contracts.PaymentRefundFailed:
		release()
		return AdvancePayment{}, apperr.Unprocessable("refund_failed", "the payment provider did not complete the refund (for bKash: the merchant's "+
			"bKash collection balance may be too low; top it up and try again)")
	case contracts.PaymentRefundSucceeded:
		if a, err := pay.GetAttempt(ctx, tenantID, *adv.PaymentAttemptID); err == nil {
			r := resultFromAttempt(a)
			r.RefundID = rf.ID.String()
			if _, err := s.applyPaymentResult(context.WithoutCancel(ctx), tenantID, r); err != nil {
				return AdvancePayment{}, err
			}
		}
	}
	// pending: the claim stays until payments.payment.refunded settles it (or the claim TTL lets an operator retry).
	// A provider without a refund API (Nagad) answers a PENDING manual refund: the merchant refunds in the provider's
	// merchant panel and confirms it under Payments; the refund deadline and its overdue alert keep running meanwhile.
	// So does a refund whose answer payments lost (bKash, BUG-1002): the provider may have made it, and the merchant
	// looks in the panel before refunding (the answer's manual_refund_id tells the console).
	manual := rf.Origin == contracts.PaymentRefundOriginManual && rf.Status == contracts.PaymentRefundPending
	if manual {
		inc(s.met.advance, "refund_manual_required")
		if aerr := s.d.Audit.RecordStandalone(context.WithoutCancel(ctx), audit.Entry{TenantID: &tenantID, Action: "shield.advance_fee.manual_refund_required",
			Resource: "shield.advance_payment", ResourceID: advanceID.String(), At: s.now(), Actor: audit.ActorFrom(ctx),
			After: map[string]any{"provider": adv.Provider, "amount_minor": amount, "payment_refund_id": rf.ID, "payment_attempt_id": adv.PaymentAttemptID}}); aerr != nil {
			s.d.Log.Warn("shield: audit of a manual refund failed", "advance", advanceID, "err", aerr)
		}
	}
	if rf.Status == contracts.PaymentRefundPending {
		// payments publishes only a success: follow the pending refund so the owners hear at once when it fails or
		// waits for them, not only at the deadline (BUG-0503)
		s.followRefund(context.WithoutCancel(ctx), tenantID, adv, rf, manual)
	}
	err = s.d.DB.InTenantReadTx(context.WithoutCancel(ctx), tenantID, func(tx pgx.Tx) error {
		var err error
		adv, err = s.st.advance(ctx, tx, advanceID, false)
		return err
	})
	if err == nil && manual {
		id := rf.ID
		adv.RefundMode, adv.ManualRefundID = contracts.PaymentRefundModeManual, &id
	}
	return adv, err
}

// startRefundClock sets the refund deadline of an advance that must go back to the shopper (no-op when one is set
// or the workspace's country has no refund rule). forceMajeure uses the 72-hour clock (DCOG ৩.৪.৪).
func (s *service) startRefundClock(adv *AdvancePayment, rules advanceRules, from time.Time, why string, forceMajeure bool) {
	if adv.RefundDueAt != nil || !rules.Applies {
		return
	}
	due := from.Add(time.Duration(rules.RefundDueDays) * 24 * time.Hour)
	if forceMajeure {
		due = from.Add(time.Duration(rules.ForceMajeureHours) * time.Hour)
	}
	adv.RefundDueAt, adv.RefundDueReason = &due, &why
}

type refundDueEvent struct {
	AdvanceFeeID     uuid.UUID  `json:"advance_fee_id"`
	OrderID          uuid.UUID  `json:"order_id"`
	OrderNumber      string     `json:"order_number,omitempty"` // added 2026-12-12 for notify's owner alert (BUG-0503)
	AmountMinor      int64      `json:"amount_minor"`
	Currency         string     `json:"currency"`
	DueAt            *time.Time `json:"due_at"`
	Reason           string     `json:"reason"`
	Automatic        bool       `json:"automatic"` // a refund job was scheduled (advance_refund_on_cancel)
	Rail             string     `json:"rail"`
	Provider         string     `json:"provider"`
	PaymentAttemptID *uuid.UUID `json:"payment_attempt_id,omitempty"`
	// FailureCode: a refund was refused for good (refund_window_closed, refund_failed …) or waits for the merchant
	// (refund_manual_required: the provider has no refund API, or lost the refund's reference); the event is
	// published again with automatic false so the owners refund by hand before due_at. Added 2026-12-12 (BUG-0503).
	FailureCode string `json:"failure_code,omitempty"`
	// PaymentRefundID: the payments refund FailureCode is about, when payments made one. Added 2026-12-12 (BUG-0503).
	PaymentRefundID *uuid.UUID `json:"payment_refund_id,omitempty"`
	// RefundMode: with refund_manual_required, the provider's refund mode (contracts.PaymentRefundMode*). manual: it
	// has no refund API (Nagad), the merchant makes the refund in its panel. api: payments asked the provider and lost
	// the answer (bKash) or the refund's reference (SSLCommerz), so the provider may have made it already and the
	// merchant looks in the panel before refunding (BUG-1002). "" when payments could not say. Added 2026-12-19.
	RefundMode string `json:"refund_mode,omitempty"`
}

// failureManualRefund is refund_due's failure_code for a refund payments handed to the merchant (a pending manual
// refund: made in the provider's merchant panel, then confirmed under Payments).
const failureManualRefund = "refund_manual_required"

func (s *service) publishRefundDue(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, adv AdvancePayment, automatic bool) error {
	return s.publishRefundDueAfter(ctx, tx, tenantID, adv, automatic, "", nil)
}

// publishRefundDueAfter publishes refund_due; failure is the code of a refund refused for good or handed to the
// merchant ("" when none), refundID the payments refund it is about (nil when none).
func (s *service) publishRefundDueAfter(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, adv AdvancePayment, automatic bool, failure string,
	refundID *uuid.UUID) error {
	ev := refundDueEvent{AdvanceFeeID: adv.ID, OrderID: adv.OrderID,
		OrderNumber: s.orderNumber(ctx, tx, tenantID, adv.OrderID), AmountMinor: adv.NetPaid(), Currency: adv.Currency, DueAt: adv.RefundDueAt,
		Reason: deref(adv.RefundDueReason), Automatic: automatic, FailureCode: failure, PaymentRefundID: refundID, Rail: adv.Rail,
		Provider: adv.Provider, PaymentAttemptID: adv.PaymentAttemptID}
	if failure == failureManualRefund {
		ev.RefundMode = adv.RefundMode // the provider's, filled by the refund check (BUG-1002)
	}
	return s.publish(ctx, tx, tenantID, EvAdvanceRefundDue, adv.OrderID.String(), ev)
}

// orderNumber is the order's human number for the owners' alerts ("" when sales cannot say), read through the
// orders port in the caller's transaction (a second transaction while one is held can exhaust the pool; db.Ambient).
func (s *service) orderNumber(ctx context.Context, tx pgx.Tx, tenantID, orderID uuid.UUID) string {
	o, err := s.orders()
	if err != nil {
		return ""
	}
	if snap, err := o.GetOrder(db.WithTx(ctx, tx), tenantID, orderID); err == nil {
		return snap.Number
	}
	return ""
}

// scheduleRefundJobs enqueues the overdue check at the deadline and, when refund is true, the refund itself.
func (s *service) scheduleRefundJobs(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, adv AdvancePayment, refund bool) error {
	tid := tenantID
	if adv.RefundDueAt != nil {
		if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobAdvanceRefundOverdue, TenantID: &tid, RunAt: *adv.RefundDueAt,
			Payload:   jobs.MustJSON(advanceJob{OrderID: adv.OrderID, AdvanceID: adv.ID}),
			UniqueKey: fmt.Sprintf("shield:refover:%s:%d", adv.ID, adv.RefundDueAt.Unix())}); err != nil {
			return err
		}
	}
	if !refund {
		return nil
	}
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobAdvanceRefund, TenantID: &tid, RunAt: s.now(),
		Payload: jobs.MustJSON(advanceJob{OrderID: adv.OrderID, AdvanceID: adv.ID}), UniqueKey: "shield:advrefund:" + adv.ID.String()})
	return err
}

// reasonOrderCancelled opens the refund reason of an advance owed back because its order was cancelled, set by the
// cancellation (refundOnCancel) or by a payment that landed after it (applyPaymentResult).
const reasonOrderCancelled = "order cancelled"

// cancelHandled reports an advance whose order's cancellation was already handled: its refund reason is the
// cancellation's (cleared with the clock once nothing is owed back, or when a late payment is applied to the order).
func cancelHandled(adv AdvancePayment) bool {
	return adv.RefundDueReason != nil && strings.HasPrefix(*adv.RefundDueReason, reasonOrderCancelled)
}

// refundOnCancel starts the refund of every advance the cancelled order still holds: the refund clock (BD:
// advance_refund_due_days, 72 h for force majeure / out of stock), shield.advance_fee.refund_due and, with
// advance_refund_on_cancel (default on), an automatic full refund to the original payment.
//
// Once per advance: a cancellation delivered again (under a new event id, which the inbox cannot dedupe) finds it
// handled (cancelHandled) and starts nothing — no second refund_due, and no second automatic refund after one that is
// pending at the provider or was refused for good (the merchant refunds by hand then). Until 2026-12-13 every delivery
// published refund_due again and queued the refund again once the first job had finished (BUG-0546). An advance owed
// back since a late or duplicate payment keeps its clock and takes the cancellation's reason and automatic refund.
func (s *service) refundOnCancel(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, rules advanceRules, orderID uuid.UUID, reason string) error {
	advs, err := s.st.refundableAdvances(ctx, tx, orderID)
	if err != nil {
		return err
	}
	fm := forceMajeureReason(reason)
	why := reasonOrderCancelled
	if strings.TrimSpace(reason) != "" {
		why += ": " + strings.TrimSpace(reason)
	}
	now := s.now()
	for i := range advs {
		adv := advs[i]
		if cancelHandled(adv) {
			continue
		}
		s.startRefundClock(&adv, rules, now, why, fm) // no-op when a late payment's clock already runs
		adv.RefundDueReason = &why
		if err := s.st.updateAdvance(ctx, tx, &adv, now); err != nil {
			return err
		}
		if err := s.scheduleRefundJobs(ctx, tx, tenantID, adv, cfg.AdvanceRefundOnCancel); err != nil {
			return err
		}
		if err := s.publishRefundDue(ctx, tx, tenantID, adv, cfg.AdvanceRefundOnCancel); err != nil {
			return err
		}
		inc(s.met.advance, "refund_due")
	}
	return nil
}

// forceMajeureReason reports a cancellation the seller could not avoid after payment (DCOG ৩.৪.৪: refund within 72 h).
func forceMajeureReason(reason string) bool {
	r := strings.ToLower(reason)
	return strings.Contains(r, "force_majeure") || strings.Contains(r, "force majeure") || strings.Contains(r, "out_of_stock") ||
		strings.Contains(r, "out of stock")
}

// runAdvanceRefund refunds a cancelled order's advance in full (job shield.advance_refund).
func (s *service) runAdvanceRefund(ctx context.Context, j jobs.Job) error {
	var p advanceJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.AdvanceID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad refund job payload: %v", err))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	var adv AdvancePayment
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		adv, err = s.st.advance(ctx, tx, p.AdvanceID, false)
		return err
	}); err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if adv.NetPaid() <= 0 {
		return nil
	}
	_, err := s.refundAdvance(ctx, tenantID, adv.ID, RefundInput{Reason: orDefault(deref(adv.RefundDueReason), "order cancelled") + " (automatic refund)"})
	switch {
	case err == nil, apperr.HasCode(err, "refund_in_progress"), apperr.HasCode(err, "not_refundable"):
		return nil
	case apperr.HasCode(err, walletRefundOutcomeUnknown):
		// the wallet may have made it: refundAdvance kept the claim, marked the advance and published refund_due for
		// the owners to look in the panel first; never sent again (BUG-1108)
		return nil
	case transient(err) && !j.IsLastAttempt():
		return err
	}
	// refused for good (window closed, provider cannot refund, balance too low): refund_due again, no longer
	// automatic and with the refusal, so notify tells the owners to refund by hand before the deadline rather than
	// only at it (BUG-0503: this used to be a log line)
	code := orDefault(apperr.From(err).Code, "refund_failed")
	inc(s.met.advance, "refund_failed")
	s.d.Log.Warn("shield: automatic advance refund failed; refund it by hand", "advance", adv.ID, "order", adv.OrderID, "code", code)
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.advance(ctx, tx, adv.ID, false)
		if err != nil || cur.NetPaid() <= 0 {
			if apperr.IsNotFound(err) {
				return nil
			}
			return err
		}
		return s.publishRefundDueAfter(ctx, tx, tenantID, cur, false, code, nil)
	})
}

// A refund payments answered as pending is followed (job shield.advance_refund_check) until it settles: first at
// once when it waits for the merchant, else after refundCheckFirst, then at doubling intervals up to refundCheckMax,
// for refundCheckFor after it was made (payments' reconcile job keeps sending or polling it meanwhile).
const (
	refundCheckFirst = 15 * time.Minute
	refundCheckMax   = 6 * time.Hour
	refundCheckFor   = 7 * 24 * time.Hour
)

// refundCheckJob is the payload of shield.advance_refund_check.
type refundCheckJob struct {
	OrderID   uuid.UUID `json:"order_id"`
	AdvanceID uuid.UUID `json:"advance_id"`
	RefundID  uuid.UUID `json:"refund_id"` // the payments refund
	Check     int       `json:"check,omitempty"`
}

// refundCheckDelay is the wait before check n (n ≥ 1) of a pending refund; check 0 runs refundCheckFirst after it.
func refundCheckDelay(n int) time.Duration {
	d := refundCheckFirst
	for i := 0; i < n && d < refundCheckMax; i++ {
		d *= 2
	}
	return min(d, refundCheckMax)
}

// followRefund schedules the first check of a refund payments answered as pending. A failure to schedule is logged:
// the refund itself was made, and the overdue alert at the deadline still follows.
func (s *service) followRefund(ctx context.Context, tenantID uuid.UUID, adv AdvancePayment, rf contracts.PaymentRefund, manual bool) {
	at := s.now().Add(refundCheckFirst)
	if manual {
		at = s.now()
	}
	if err := s.enqueueRefundCheck(ctx, tenantID, refundCheckJob{OrderID: adv.OrderID, AdvanceID: adv.ID, RefundID: rf.ID}, at); err != nil {
		s.d.Log.Warn("shield: could not schedule the check of a pending advance refund", "advance", adv.ID, "refund", rf.ID, "err", err)
	}
}

func (s *service) enqueueRefundCheck(ctx context.Context, tenantID uuid.UUID, p refundCheckJob, at time.Time) error {
	tid := tenantID
	_, err := s.d.Jobs.Enqueue(ctx, jobs.Job{Kind: JobAdvanceRefundCheck, TenantID: &tid, RunAt: at, Payload: jobs.MustJSON(p),
		UniqueKey: fmt.Sprintf("shield:refcheck:%s:%d", p.RefundID, p.Check)})
	return err
}

// runRefundCheck reads a refund payments answered as pending (job shield.advance_refund_check). Settled: a success
// reaches shield as payments.payment.refunded, nothing to do; a failure, or a refund handed to the merchant (a pending
// manual refund), publishes refund_due again with automatic false, the failure code and the payments refund (and for
// a manual refund the provider's refund mode: api means the provider may have made it already, BUG-1002), so
// notify tells the owners to refund by hand before the deadline (BUG-0503). Still being sent or polled by payments:
// checked again later. Only money owed back to the shopper is announced (owedBack: a cancelled order's advance, a late,
// duplicate or mismatching one, or one under a refund clock), with or without a deadline: outside Bangladesh there is
// no refund clock, and a failed refund of such money was only logged while a refusal at once was announced (BUG-1016).
// A refund the merchant chose to make of an advance applied to its order, and a manual refund the merchant withdrew,
// were made knowingly and stay silent (the overdue alert still follows at a deadline).
func (s *service) runRefundCheck(ctx context.Context, j jobs.Job) error {
	var p refundCheckJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.AdvanceID == uuid.Nil || p.RefundID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad refund check job payload: %v", err))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	pay, ok := s.payments()
	if !ok {
		return nil
	}
	rf, err := pay.GetRefund(ctx, tenantID, p.RefundID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	var failure string
	switch {
	case rf.Status == contracts.PaymentRefundSucceeded:
		return nil
	case rf.Status == contracts.PaymentRefundFailed:
		if rf.FailureCode == "manual_refund_cancelled" {
			return nil
		}
		failure = orDefault(rf.FailureCode, "refund_failed")
	case rf.Origin == contracts.PaymentRefundOriginManual:
		failure = failureManualRefund
	default:
		if s.now().Sub(rf.CreatedAt) >= refundCheckFor {
			s.d.Log.Warn("shield: advance refund still pending at payments; no longer followed", "advance", p.AdvanceID, "refund", p.RefundID)
			return nil
		}
		next := p
		next.Check++
		return s.enqueueRefundCheck(ctx, tenantID, next, s.now().Add(refundCheckDelay(next.Check)))
	}
	var modes map[string]string
	if failure == failureManualRefund {
		// why it waits for the merchant: a provider without a refund API, or one payments asked and lost the answer of
		// (it may have refunded already: the owners must look before refunding, BUG-1002). Read before the
		// transaction: payments' own read must not wait for a second connection while this one is held
		modes = s.refundModes(ctx, tenantID)
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		adv, err := s.st.advance(ctx, tx, p.AdvanceID, false)
		if err != nil {
			if apperr.IsNotFound(err) {
				return nil
			}
			return err
		}
		if !owedBack(adv) { // refunded meanwhile, or a refund the merchant chose to make
			return nil
		}
		if failure == failureManualRefund {
			inc(s.met.advance, "refund_manual_notice")
			adv.RefundMode = modes[adv.Provider]
		} else {
			inc(s.met.advance, "refund_failed")
			s.d.Log.Warn("shield: advance refund failed at payments; refund it by hand", "advance", adv.ID, "order", adv.OrderID, "code", failure)
		}
		id := rf.ID
		return s.publishRefundDueAfter(ctx, tx, tenantID, adv, false, failure, &id)
	})
}

// owedBack reports an advance still holding money that must go back to the shopper: its order was cancelled
// (RefundDueReason, set with or without a refund clock), it was paid late, twice or for the wrong amount (Unallocated),
// or a refund clock runs (refund_due_at, Bangladesh). Such money is owed back in every country; only the deadline is
// Bangladesh's (BUG-1016). Reinstating a late payment clears all three (applied to its order: no longer owed back).
func owedBack(adv AdvancePayment) bool {
	return adv.NetPaid() > 0 && (adv.RefundDueAt != nil || adv.RefundDueReason != nil || adv.Unallocated)
}

type refundOverdueEvent struct {
	AdvanceFeeID     uuid.UUID  `json:"advance_fee_id"`
	OrderID          uuid.UUID  `json:"order_id"`
	OrderNumber      string     `json:"order_number,omitempty"` // added 2026-12-12 for notify's owner alert (BUG-0503)
	AmountMinor      int64      `json:"amount_minor"`
	Currency         string     `json:"currency"`
	DueAt            time.Time  `json:"due_at"`
	Reason           string     `json:"reason"`
	Rail             string     `json:"rail"`
	Provider         string     `json:"provider"`
	PaymentAttemptID *uuid.UUID `json:"payment_attempt_id,omitempty"`
}

// runRefundOverdue alerts when an advance owed back to the shopper is still held at its deadline.
func (s *service) runRefundOverdue(ctx context.Context, j jobs.Job) error {
	var p advanceJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.AdvanceID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad overdue job payload: %v", err))
	}
	tenantID := *j.TenantID
	return s.d.DB.InTenantTx(sysCtx(ctx), tenantID, func(tx pgx.Tx) error {
		adv, err := s.st.advance(ctx, tx, p.AdvanceID, false)
		if err != nil {
			if apperr.IsNotFound(err) {
				return nil
			}
			return err
		}
		// the clock is set only for money owed back (a cancelled order, a late or duplicate payment) and cleared
		// when it is refunded in full or a late payment is applied to the order
		if adv.RefundDueAt == nil || adv.NetPaid() <= 0 || s.now().Before(*adv.RefundDueAt) {
			return nil
		}
		inc(s.met.advance, "refund_overdue")
		s.d.Log.Warn("shield: advance refund overdue", "advance", adv.ID, "order", adv.OrderID, "due_at", adv.RefundDueAt)
		return s.publish(ctx, tx, tenantID, EvAdvanceRefundOverdue, adv.OrderID.String(), refundOverdueEvent{AdvanceFeeID: adv.ID,
			OrderID: adv.OrderID, OrderNumber: s.orderNumber(ctx, tx, tenantID, adv.OrderID), AmountMinor: adv.NetPaid(), Currency: adv.Currency,
			DueAt: *adv.RefundDueAt, Reason: deref(adv.RefundDueReason), Rail: adv.Rail, Provider: adv.Provider, PaymentAttemptID: adv.PaymentAttemptID})
	})
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// refTypeOrder is contracts.PaymentRequest.RefType of a sales order.
const refTypeOrder = "sales.order"
