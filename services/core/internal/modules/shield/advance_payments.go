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
	"github.com/patihash/owletly/core/internal/platform/db"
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
	seq, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (int, error) {
		return s.st.nextAdvanceAttemptSeq(ctx, tx, adv.ID)
	})
	if err != nil {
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

// refTypeOrder is contracts.PaymentRequest.RefType of a sales order.
const refTypeOrder = "sales.order"
