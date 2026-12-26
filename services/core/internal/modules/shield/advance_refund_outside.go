package shield

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// Refunds made outside Owletly (BUG-1021, 2026-12-18). Some advances can only go back to the shopper from the
// merchant's own provider account: Owletly has no payment to refund, the provider has no refund call, or its refund
// window has closed (refundOutsideReason). Their refund clock (DCOG 2021 ৩.৫.১) used to run
// on for ever: the card kept showing "Refund due/overdue" and the overdue alert fired at the deadline, although the
// merchant had refunded. POST /v1/shield/advance-payments/{id}/record-refund records such a refund (amount and the
// provider's reference, audited): the advance's refunded amount grows, and once nothing is held its clock stops.
// Books never sees the money move (it books advance refunds from payments, or from shield on the deprecated wallet rail
// once per advance), so the merchant records it in Books as well.

// RefundOutside is one of the constants below.
type RefundOutside = string

// Why the money still held on an advance can only go back outside Owletly (AdvancePayment.RefundOutside).
const (
	// RefundOutsideNoOnlinePayment: paid without a payments attempt (the demo seed's historical advances, BUG-0523).
	RefundOutsideNoOnlinePayment RefundOutside = "no_online_payment"
	// RefundOutsideWindowClosed: the provider refunds a payment only within its refund window (bKash: 60 days).
	RefundOutsideWindowClosed RefundOutside = "refund_window_closed"
	// RefundOutsideWalletRest: the deprecated wallet rail refunds a paid advance once; the rest after a partial refund.
	RefundOutsideWalletRest RefundOutside = "wallet_rest"
	// RefundOutsideNoRefundAPI: the deprecated wallet rail's provider has no refund call (Nagad: refunds are made in the
	// Nagad merchant panel). Added 2026-12-19 (BUG-1021 review).
	RefundOutsideNoRefundAPI RefundOutside = "no_refund_api"
	// RefundOutsideOutcomeUnknown: the deprecated wallet rail sent the refund and lost the wallet's answer, so the wallet
	// may have made it (walletRefundOutcomeUnknown): Owletly never sends it again; the merchant looks in the wallet's
	// merchant panel and records the refund found or made there. Added 2026-12-22 (BUG-1092, BUG-1108).
	RefundOutsideOutcomeUnknown RefundOutside = "refund_outcome_unknown"
)

// walletRefundsOnline says whether the deprecated wallet rail refunds a payment of provider through the wallet: bKash
// does; Nagad's wallet adapter has no refund call (it answers refund_unsupported; on the payments rail Nagad refunds are
// manual for the same reason), so the merchant refunds from the Nagad merchant panel.
func walletRefundsOnline(provider string) bool { return provider == countrypack.ProviderBkash }

// refundOutsideReason says why the money still held on adv can only go back to the shopper outside Owletly: "" when
// nothing is held or Owletly refunds it itself (POST …/refund). refundAdvance refuses each of these the same way
// (refundOutsideErr), so the card never offers a refund the server turns down.
func refundOutsideReason(adv AdvancePayment, rules advanceRules, now time.Time) string {
	if (adv.Status != PayPaid && adv.Status != PayRefunded) || adv.NetPaid() <= 0 {
		return ""
	}
	if adv.Rail == RailWallet {
		switch {
		case adv.Status == PayPaid && adv.FailureCode != nil && *adv.FailureCode == walletRefundOutcomeUnknown:
			return RefundOutsideOutcomeUnknown // the wallet may have refunded it already (BUG-1092)
		case adv.Status == PayRefunded: // refundAdvance's wallet path refunds a paid advance once
			return RefundOutsideWalletRest
		case adv.ProviderPaymentID == nil:
			return RefundOutsideNoOnlinePayment
		case !walletRefundsOnline(adv.Provider):
			return RefundOutsideNoRefundAPI
		case rules.refundWindowOpen(adv, now) != nil: // bKash answers 2071 past its window (BUG-1021 review)
			return RefundOutsideWindowClosed
		}
		return ""
	}
	switch {
	case adv.PaymentAttemptID == nil:
		return RefundOutsideNoOnlinePayment
	case rules.refundWindowOpen(adv, now) != nil:
		return RefundOutsideWindowClosed
	}
	return ""
}

// refundOutsideErr is refundAdvance's refusal of an advance on the deprecated wallet rail it cannot refund
// (refundOutsideReason why, not ""): it says where to refund the shopper and how to record that refund.
func refundOutsideErr(adv AdvancePayment, why string, rules advanceRules, now time.Time) error {
	label, _ := providerLabel(adv.Provider)
	record := fmt.Sprintf("then record that refund here (Record a refund made outside Owletly: POST /v1/shield/advance-payments/%s/record-refund) "+
		"and in Books", adv.ID)
	switch why {
	case RefundOutsideWindowClosed:
		return rules.refundWindowOpen(adv, now)
	case RefundOutsideWalletRest:
		return apperr.Unprocessable("refund_outside_owletly", fmt.Sprintf("the earlier wallet connection refunds an advance once, and part of "+
			"this one was refunded: refund the rest (%s) from your %s merchant panel to the customer's same account, %s",
			taka(adv.NetPaid(), adv.Currency), label, record))
	case RefundOutsideNoRefundAPI:
		return apperr.Unprocessable("refund_outside_owletly", fmt.Sprintf("%s has no refund call on the earlier wallet connection, so Owletly "+
			"cannot refund this advance: refund the customer from your %s merchant panel to the same account, %s", label, label, record))
	case RefundOutsideOutcomeUnknown:
		return apperr.Unprocessable("refund_outside_owletly", fmt.Sprintf("Owletly asked %s to refund this advance but did not get its answer, so "+
			"%s may already have refunded the customer; Owletly will not send this refund again. Look for the refund in your %s merchant panel "+
			"first: if it is there, %s; if it is not, refund the customer there to the same account, %s", label, label, label, record, record))
	}
	return apperr.Unprocessable("refund_outside_owletly", fmt.Sprintf("this advance has no wallet payment Owletly can refund: refund the "+
		"customer from your %s merchant panel, %s", label, record))
}

// RecordRefundInput is POST /v1/shield/advance-payments/{id}/record-refund.
type RecordRefundInput struct {
	AmountMinor *int64 `json:"amount_minor,omitempty"` // default: everything still held
	Reference   string `json:"reference" ts:"!"`       // the refund's transaction id at the provider (3–100 characters)
	Reason      string `json:"reason" ts:"!"`
}

func (in RecordRefundInput) validate() error {
	var fes []apperr.FieldError
	if r := strings.TrimSpace(in.Reference); len([]rune(r)) < 3 || len([]rune(r)) > 100 {
		fes = append(fes, apperr.Field("reference", "required", "the refund's transaction id at the provider (3–100 characters) is required"))
	}
	if r := strings.TrimSpace(in.Reason); len([]rune(r)) < 3 || len([]rune(r)) > 500 {
		fes = append(fes, apperr.Field("reason", "required", "a reason of 3–500 characters is required"))
	}
	if in.AmountMinor != nil && *in.AmountMinor <= 0 {
		fes = append(fes, apperr.Field("amount_minor", "invalid", "must be between 1 and the amount still held"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid refund", fes...)
	}
	return nil
}

// recordOutsideRefund records a refund the merchant made outside Owletly of an advance Owletly cannot refund
// (refundOutsideReason): 409 refund_through_owletly for any other advance, whose refund goes through …/refund.
func (s *service) recordOutsideRefund(ctx context.Context, tenantID, advanceID uuid.UUID, in RecordRefundInput) (AdvancePayment, error) {
	if err := in.validate(); err != nil {
		return AdvancePayment{}, err
	}
	ref, reason := strings.TrimSpace(in.Reference), strings.TrimSpace(in.Reason)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return AdvancePayment{}, err
	}
	rules := s.rulesFor(ctx, tenantID, cfg)
	var out AdvancePayment
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.advance(ctx, tx, advanceID, true)
		if err != nil {
			return err
		}
		if (cur.Status != PayPaid && cur.Status != PayRefunded) || cur.NetPaid() <= 0 {
			return apperr.Conflict("not_refundable", "only paid advances with money left can be refunded")
		}
		now := s.now()
		why := refundOutsideReason(cur, rules, now)
		if why == "" {
			return apperr.Conflict("refund_through_owletly", fmt.Sprintf("Owletly refunds this advance itself: use Refund to the customer "+
				"(POST /v1/shield/advance-payments/%s/refund). A refund made outside Owletly is recorded only for an advance Owletly cannot refund", cur.ID))
		}
		// a refund payments or the wallet may still be making (claimed before bKash's window closed); the wallet rail
		// keeps its claim after a refund it completed, and never refunds the rest anyway, nor after a refund whose
		// answer it lost: that claim only keeps the refund from being sent again, the merchant records what the panel
		// shows at once (BUG-1092)
		inFlight := cur.Rail != RailWallet || (cur.Status == PayPaid && why != RefundOutsideOutcomeUnknown)
		if inFlight && cur.RefundStartedAt != nil && now.Sub(*cur.RefundStartedAt) < refundClaimTTL {
			return apperr.Conflict("refund_in_progress", "a refund of this advance is already being processed")
		}
		held := cur.NetPaid()
		amount := held
		if in.AmountMinor != nil {
			if *in.AmountMinor > held {
				return apperr.Invalid("invalid refund", apperr.Field("amount_minor", "invalid", "must be between 1 and the amount still held ("+
					taka(held, cur.Currency)+")"))
			}
			amount = *in.AmountMinor
		}
		total := *cur.PaidAmountMinor - held + amount // everything refunded of the advance so far
		cur.Status, cur.RefundedAt, cur.RefundRef, cur.RefundedAmountMinor, cur.RefundStartedAt = PayRefunded, &now, &ref, &total, nil
		if why == RefundOutsideOutcomeUnknown {
			cur.FailureCode = nil // the lost refund is accounted for by what the merchant recorded
		}
		if cur.NetPaid() == 0 { // nothing owed back any more: stop the refund clock and its overdue alert
			cur.RefundDueAt, cur.RefundDueReason = nil, nil
		}
		if err := s.st.updateAdvance(ctx, tx, &cur, now); err != nil {
			return err
		}
		inc(s.met.advance, "refund_recorded")
		if err := s.publish(ctx, tx, tenantID, EvAdvanceRefunded, cur.OrderID.String(), advanceRefundedEvent{AdvanceFeeID: cur.ID,
			OrderID: cur.OrderID, AmountMinor: amount, Currency: cur.Currency, WalletProvider: cur.Provider, TrxID: deref(cur.TrxID),
			RefundRef: ref, Rail: cur.Rail, Provider: cur.Provider, PaymentAttemptID: cur.PaymentAttemptID, RefundedTotalMinor: total,
			RecordedOutside: true}); err != nil {
			return err
		}
		out = cur
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.advance_fee.refund_recorded", Resource: "shield.advance_payment",
			ResourceID: cur.ID.String(), Before: map[string]any{"held_minor": held},
			After: map[string]any{"amount_minor": amount, "refunded_total_minor": total, "reference": ref, "reason": reason,
				"refund_outside": why, "held_minor": cur.NetPaid()}, At: now})
	})
	if err != nil {
		return AdvancePayment{}, err
	}
	return out, nil // the handler adds refund_outside (decorateAdvances)
}
