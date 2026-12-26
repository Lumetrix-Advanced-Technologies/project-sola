package shield

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/wallet"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// --- wallet results --------------------------------------------------------------------------

// walletOutcome is the result of applying a wallet payment state.
type walletOutcome struct {
	OrderID   uuid.UUID `json:"order_id"`
	Status    string    `json:"status"` // paid | unallocated | failed | pending | ignored
	ReturnURL string    `json:"-"`
}

// confirmWalletPayment pulls the authoritative payment state from the wallet (executing an
// authorised bKash payment when execute is true) and applies it. Callbacks and IPNs are hints only (D-057).
func (s *service) confirmWalletPayment(ctx context.Context, tenantID uuid.UUID, provider, paymentID string, execute bool) (walletOutcome, error) {
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return walletOutcome{}, err
	}
	prov, err := s.d.Integr.Wallet(provider, cfg.Credentials.Provider(provider))
	if err != nil {
		return walletOutcome{}, err
	}
	wp, err := prov.Verify(ctx, paymentID)
	if err != nil {
		return walletOutcome{}, err
	}
	if wp.Status == wallet.StatusInitiated && execute {
		if wp, err = prov.ExecutePayment(ctx, paymentID); err != nil {
			return walletOutcome{}, err
		}
	}
	return s.applyWalletPayment(ctx, tenantID, cfg, provider, wp)
}

// applyWalletPayment records a verified wallet payment state (idempotent, commutative).
func (s *service) applyWalletPayment(ctx context.Context, tenantID uuid.UUID, cfg Settings, provider string, wp wallet.Payment) (walletOutcome, error) {
	var out walletOutcome
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		adv, err := s.st.advanceByProviderID(ctx, tx, provider, wp.ID)
		orphan := false
		if apperr.IsNotFound(err) {
			// a payment of a wallet the customer switched away from (shield.wallet_payments)
			adv, err = s.st.advanceByWalletPayment(ctx, tx, provider, wp.ID)
			orphan = err == nil
		}
		if err != nil {
			return err
		}
		out = walletOutcome{OrderID: adv.OrderID, Status: "ignored"}
		if adv.ReturnURL != nil && allowedReturnURL(*adv.ReturnURL, cfg, adv) { // re-checked: never an open redirect
			out.ReturnURL = *adv.ReturnURL
		} else if adv.LinkURL != nil {
			out.ReturnURL = *adv.LinkURL
		}
		now := s.now()
		switch wp.Status {
		case wallet.StatusInitiated:
			out.Status = "pending"
			return nil
		case wallet.StatusCompleted, wallet.StatusRefunded:
			if orphan {
				if adv.Status == PayPaid || adv.Status == PayRefunded {
					// the attempt already holds another payment: this one is a second, unallocated advance
					n, err := s.st.maxAdvanceAttempt(ctx, tx, adv.OrderID)
					if err != nil {
						return err
					}
					pid := wp.ID
					dup := AdvancePayment{ID: ids.New(), VerificationID: adv.VerificationID, OrderID: adv.OrderID, Attempt: n + 1,
						Provider: provider, AmountMinor: adv.AmountMinor, Currency: adv.Currency, Mode: adv.Mode, ProviderPaymentID: &pid,
						LinkURL: adv.LinkURL, Status: PayInitiated, ExpiresAt: now, CreatedAt: now}
					if err := s.st.insertAdvance(ctx, tx, tenantID, dup); err != nil {
						return err
					}
					adv = dup
				} else {
					// nothing was paid on the attempt yet: this payment is the attempt's payment
					pid := wp.ID
					adv.Provider, adv.ProviderPaymentID, adv.PaymentURL = provider, &pid, nil
				}
			}
		default: // failed / cancelled / expired at the wallet: the customer may try again
			if orphan {
				out.Status = "failed" // not the attempt's current payment: nothing to record on it
				return nil
			}
			if adv.Status == PayInitiated {
				code := wp.FailureCode
				if code == "" {
					code = wp.Status
				}
				adv.FailureCode = &code
				// keep the attempt open (another wallet / retry); only record why this payment failed
				if err := s.st.updateAdvance(ctx, tx, &adv, now); err != nil {
					return err
				}
				inc(s.met.advance, "payment_failed")
			}
			out.Status = "failed"
			return nil
		}
		if adv.Status == PayPaid || adv.Status == PayRefunded {
			out.Status = "paid"
			if adv.Unallocated {
				out.Status = "unallocated"
			}
			return nil // duplicate callback
		}
		v, err := s.st.verificationByID(ctx, tx, adv.VerificationID, true)
		if err != nil {
			return err
		}
		paidAt := now
		if wp.CompletedAt != nil {
			paidAt = wp.CompletedAt.UTC()
		}
		amt := wp.AmountMinor
		trx := wp.TrxID
		adv.Status, adv.PaidAt, adv.PaidAmountMinor, adv.FailureCode = PayPaid, &paidAt, &amt, nil
		if trx != "" {
			adv.TrxID = &trx
		}
		mismatch := !strings.EqualFold(orDefault(wp.Currency, adv.Currency), adv.Currency) || wp.AmountMinor < adv.AmountMinor
		open := adv.Status == PayPaid && (v.State == StAdvancePending || v.State == StAwaitingPayment) && v.Decision == contracts.DecisionAdvanceFee
		if existing, err := s.st.paidAdvance(ctx, tx, adv.OrderID); err != nil {
			return err
		} else if existing != nil {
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
		if err := s.st.updateAdvance(ctx, tx, &adv, now); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvAdvancePaid, adv.OrderID.String(), advancePaidEvent{AdvanceFeeID: adv.ID,
			OrderID: adv.OrderID, AmountMinor: amt, Currency: adv.Currency, WalletProvider: provider, TrxID: trx, PaidAt: paidAt,
			Unallocated: adv.Unallocated, Rail: RailWallet, Provider: provider}); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.advance_fee.paid", Resource: "shield.advance_payment",
			ResourceID: adv.ID.String(), After: map[string]any{"amount_minor": amt, "provider": provider, "trx_id": trx,
				"unallocated": adv.Unallocated}, At: now}); err != nil {
			return err
		}
		if adv.Unallocated {
			out.Status = "unallocated"
			inc(s.met.advance, "unallocated")
			why := fmt.Sprintf("advance of %s received (%s %s) but not applied to the order", taka(amt, adv.Currency), provider, trx)
			if mismatch {
				why = fmt.Sprintf("advance payment %s does not match the requested %s", taka(amt, orDefault(wp.Currency, adv.Currency)), taka(adv.AmountMinor, adv.Currency))
			}
			why += ": reinstate the order (override) or refund it"
			return s.publish(ctx, tx, tenantID, EvReviewRequested, adv.OrderID.String(), reviewEvent{VerificationID: v.ID, OrderID: v.OrderID, Reason: why})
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
		return s.approve(ctx, tx, tenantID, &v, fmt.Sprintf("shield: advance fee %s paid (%s %s)", taka(amt, adv.Currency), provider, trx))
	})
	return out, err
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}
