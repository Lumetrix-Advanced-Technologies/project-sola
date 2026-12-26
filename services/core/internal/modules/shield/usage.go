package shield

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

var _ contracts.UsageCounter = (*service)(nil)

// CountUsage implements contracts.UsageCounter for billing's warn-first limits (P2-14): shield_checks = the COD risk
// assessments made in [from, to) (every trigger, re-assessments included; the demo seed's are not checks).
func (s *service) CountUsage(ctx context.Context, tenantID uuid.UUID, key string, from, to time.Time) (int64, bool, error) {
	if key != contracts.LimitShieldChecks {
		return 0, false, nil
	}
	var n int64
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM shield.assessments WHERE tenant_id = $1 AND created_at >= $2 AND created_at < $3
			AND trigger <> 'seed'`, tenantID, from, to).Scan(&n)
	})
	return n, err == nil, err
}

// --- action tokens (ADR-0027, founders' D-1124): the confirmation call ----------------------------------------------------

// The full Shield check (action shield_full_check) is metered by billing from shield.assessment.completed; the basic
// check and order taking are never metered. A confirmation call (action confirmation_call) holds its tokens before it is
// placed and is settled when it ends: answered (confirmed, declined or inconclusive) = one call of up to 2 minutes plus
// one call_extra_minute per started minute after that; unanswered, busy and failed attempts are free (released).

// callFreeSeconds is the part of an answered call the confirmation_call action covers (2 minutes).
const callFreeSeconds = 120

// callReserveTTL bounds a call's hold (the result arrives by webhook or the polls within minutes; the sweeper frees
// a forgotten hold and a late result is still settled as a started action).
const callReserveTTL = 2 * time.Hour

// callActionID is the metered action id of one call attempt (opaque: the order id and the attempt, never the phone).
func callActionID(orderID uuid.UUID, attempt int) string {
	return fmt.Sprintf("call:%s:%d", orderID, attempt)
}

// tokensPort resolves billing's optional metering port (nil when billing is absent).
func (s *service) tokensPort() contracts.Tokens {
	tok, err := ports.Get[contracts.Tokens](s.d.Ports)
	if err != nil {
		return nil
	}
	return tok
}

// reserveCall holds a confirmation call's tokens before it is placed. It returns the zero-balance refusal (enforce mode)
// so the caller sends the order to the manual call queue (manual review: the merchant calls); any other failure lets
// the call go ahead (fail open: its settlement charges it as a started action).
func (s *service) reserveCall(ctx context.Context, tenantID, orderID uuid.UUID, attempt int) error {
	tok := s.tokensPort()
	if tok == nil {
		return nil
	}
	_, err := tok.Reserve(ctx, tenantID, contracts.TokenCharge{Action: contracts.ActionConfirmationCall,
		ActionID: callActionID(orderID, attempt), Units: 1, TTL: callReserveTTL})
	if contracts.IsTokensExhausted(err) {
		return err
	}
	if err != nil {
		s.d.Log.Warn("shield: reserve call tokens (the call goes ahead)", "order_id", orderID, "attempt", attempt, "err", err)
	}
	return nil
}

// callExtraMinutes is the started minutes of an answered call after the first two.
func callExtraMinutes(durationS int) int64 {
	if durationS <= callFreeSeconds {
		return 0
	}
	return int64((durationS - callFreeSeconds + 59) / 60)
}

// callAnswered reports whether a final call status is an answered (metered) call.
func callAnswered(status string) bool {
	return status == CallAnswered || status == CallConfirmed || status == CallDeclined
}

// meterCall settles a finished call's tokens (answered) or frees its hold (unanswered, busy, failed). Best effort and
// idempotent per call attempt: billing queues a failed settlement itself.
func (s *service) meterCall(ctx context.Context, tenantID uuid.UUID, vc VoiceCall) {
	if !callFinal(vc.Status) || vc.Provider == ProviderManual { // a call the shop made itself reserved no tokens
		return
	}
	tok := s.tokensPort()
	if tok == nil {
		return
	}
	id := callActionID(vc.OrderID, vc.Attempt)
	var err error
	if callAnswered(vc.Status) {
		dur := 0
		if vc.DurationS != nil {
			dur = *vc.DurationS
		}
		_, err = tok.Settle(ctx, tenantID, contracts.TokenSettle{Action: contracts.ActionConfirmationCall, ActionID: id, Units: 1,
			ExtraUnits: callExtraMinutes(dur)})
	} else {
		_, err = tok.Release(ctx, tenantID, contracts.ActionConfirmationCall, id)
	}
	if err != nil {
		s.d.Log.Warn("shield: meter call tokens", "order_id", vc.OrderID, "attempt", vc.Attempt, "err", err)
	}
}

// releaseCall frees the hold of a call attempt that will never be placed (the gateway's quiet hours refused it too
// often: deferForGatewayQuiet). Best effort, like meterCall: the hold's TTL frees it otherwise.
func (s *service) releaseCall(ctx context.Context, tenantID, orderID uuid.UUID, attempt int) {
	tok := s.tokensPort()
	if tok == nil {
		return
	}
	if _, err := tok.Release(ctx, tenantID, contracts.ActionConfirmationCall, callActionID(orderID, attempt)); err != nil {
		s.d.Log.Warn("shield: release call tokens", "order_id", orderID, "attempt", attempt, "err", err)
	}
}

// tokensReviewReason is the manual-review reason of a call paused for want of action tokens.
const tokensReviewReason = "no action tokens left for the confirmation call: call the customer yourself, or buy a token pack in Billing"
