package shield

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// The verification state machine of fraud-scoring.md §10. Every state change
// happens inside one tenant transaction together with the order transition
// (contracts.Orders joins the transaction through db.WithTx), the jobs it
// schedules and the events it publishes.

var shieldActor = audit.System(ModuleID)

func sysCtx(ctx context.Context) context.Context {
	if audit.ActorFrom(ctx).Type == "" {
		return audit.WithActor(ctx, shieldActor)
	}
	return ctx
}

// --- quiet hours -----------------------------------------------------------------------------

func parseHHMM(s string) (int, bool) {
	var h, m int
	if _, err := fmt.Sscanf(s, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// nextCallTime returns t, or the end of the quiet window when t falls inside it
// (tenant time zone, window may wrap midnight; start == end disables quiet hours).
func nextCallTime(cfg Settings, t time.Time) time.Time {
	start, ok1 := parseHHMM(cfg.VoiceQuietHours.Start)
	end, ok2 := parseHHMM(cfg.VoiceQuietHours.End)
	if !ok1 || !ok2 || start == end {
		return t
	}
	loc := cfg.Location()
	lt := t.In(loc)
	m := lt.Hour()*60 + lt.Minute()
	inside := (start < end && m >= start && m < end) || (start > end && (m >= start || m < end))
	if !inside {
		return t
	}
	day := time.Date(lt.Year(), lt.Month(), lt.Day(), 0, 0, 0, 0, loc)
	at := day.Add(time.Duration(end) * time.Minute)
	if !at.After(lt) {
		at = at.AddDate(0, 0, 1)
	}
	return at.UTC()
}

// --- order transitions -----------------------------------------------------------------------

// transition moves the order inside tx (sales joins it). Moving to the current status is a no-op.
func (s *service) transition(ctx context.Context, tx pgx.Tx, tenantID, orderID uuid.UUID, to contracts.OrderStatus, reason string) (contracts.OrderSnapshot, error) {
	o, err := s.orders()
	if err != nil {
		return contracts.OrderSnapshot{}, err
	}
	return o.Transition(sysCtx(db.WithTx(ctx, tx)), tenantID, orderID, to, reason)
}

func isTransitionConflict(err error) bool {
	return err != nil && (errors.Is(err, contracts.ErrInvalidTransition) || apperr.HasCode(err, "invalid_transition"))
}

// settleMoved records that the order left verification outside shield (cancelled or moved on elsewhere).
func (s *service) settleMoved(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, v *Verification) error {
	o, err := s.orders()
	if err != nil {
		return err
	}
	snap, err := o.GetOrder(db.WithTx(ctx, tx), tenantID, v.OrderID)
	if err != nil {
		return err
	}
	reason := fmt.Sprintf("order moved to %s outside shield", snap.Status)
	v.OutcomeReason = &reason
	if snap.Status == contracts.StatusCancelled {
		v.State = StRejected
	} else {
		v.State = StApproved
	}
	return s.st.updateVerification(ctx, tx, v, s.now())
}

func (s *service) approve(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, v *Verification, reason string) error {
	if _, err := s.transition(ctx, tx, tenantID, v.OrderID, contracts.StatusReadyForDispatch, reason); err != nil {
		if isTransitionConflict(err) {
			return s.settleMoved(ctx, tx, tenantID, v)
		}
		return err
	}
	v.State, v.NextAttemptAt = StApproved, nil
	v.OutcomeReason = &reason
	return s.st.updateVerification(ctx, tx, v, s.now())
}

func (s *service) reject(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, v *Verification, reason string) error {
	if _, err := s.transition(ctx, tx, tenantID, v.OrderID, contracts.StatusCancelled, reason); err != nil {
		if isTransitionConflict(err) {
			return s.settleMoved(ctx, tx, tenantID, v)
		}
		return err
	}
	v.State, v.NextAttemptAt = StRejected, nil
	v.OutcomeReason = &reason
	if err := s.cancelOpenAdvances(ctx, tx, v.OrderID, "order cancelled"); err != nil {
		return err
	}
	return s.st.updateVerification(ctx, tx, v, s.now())
}

type reviewEvent struct {
	VerificationID uuid.UUID `json:"verification_id"`
	OrderID        uuid.UUID `json:"order_id"`
	Reason         string    `json:"reason"`
}

func (s *service) manualReview(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, v *Verification, reason string) error {
	v.State, v.NextAttemptAt = StManualReview, nil
	v.ReviewReason = &reason
	if err := s.st.updateVerification(ctx, tx, v, s.now()); err != nil {
		return err
	}
	return s.publish(ctx, tx, tenantID, EvReviewRequested, v.OrderID.String(), reviewEvent{VerificationID: v.ID, OrderID: v.OrderID, Reason: reason})
}

// --- decision application --------------------------------------------------------------------

// applyDecision creates the verification for a freshly assessed order and acts on the decision.
func (s *service) applyDecision(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot, a Assessment) error {
	now := s.now()
	v := Verification{ID: ids.New(), OrderID: o.ID, ContactID: o.ContactID, AssessmentID: a.ID, Decision: a.Decision, State: StAssessing,
		CreatedAt: now, UpdatedAt: now, branchID: orderBranch(o)}
	if err := s.st.insertVerification(ctx, tx, tenantID, v); err != nil {
		return err
	}
	if due := o.Totals.Due.Minor; cfg.CollectPrepayment && o.PaymentMethod == PaymentMethodPrepaid && due > 0 {
		// the customer chose to pay before delivery (bKash / Nagad at checkout): collect what is due first
		return s.enterAdvance(ctx, tx, tenantID, cfg, o, &v, due, FeeModePrepayment,
			fmt.Sprintf("shield: payment of %s requested (the customer chose to pay before delivery; %s)", taka(due, o.Currency), decisionNote(a)))
	}
	switch a.Decision {
	case contracts.DecisionAutoApprove:
		return s.approve(ctx, tx, tenantID, &v, "shield: auto-approved ("+decisionNote(a)+")")
	case contracts.DecisionVoiceConfirm:
		return s.enterVoice(ctx, tx, tenantID, cfg, &v, "shield: voice confirmation ("+decisionNote(a)+")")
	default:
		fee := int64(0)
		if a.AdvanceFeeMinor != nil {
			fee = *a.AdvanceFeeMinor
		}
		return s.enterAdvance(ctx, tx, tenantID, cfg, o, &v, fee, cfg.AdvanceFeeMode, "shield: advance fee required ("+decisionNote(a)+")")
	}
}

func (s *service) enterVoice(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, v *Verification, reason string) error {
	if _, err := s.transition(ctx, tx, tenantID, v.OrderID, contracts.StatusVoiceConfirming, reason); err != nil {
		if isTransitionConflict(err) {
			return s.settleMoved(ctx, tx, tenantID, v)
		}
		return err
	}
	v.Decision = contracts.DecisionVoiceConfirm
	if !s.d.Flags.Enabled(ctx, tenantID, FlagVoice) {
		return s.manualReview(ctx, tx, tenantID, v, "voice confirmation is turned off (shield.voice_enabled): confirm with the customer and approve or cancel")
	}
	v.VoiceAttemptBase = v.VoiceAttempts
	return s.scheduleCall(ctx, tx, tenantID, v, v.VoiceAttempts+1, nextCallTime(cfg, s.now()), StVoicePending)
}

type callScheduledEvent struct {
	VerificationID uuid.UUID `json:"verification_id"`
	OrderID        uuid.UUID `json:"order_id"`
	Attempt        int       `json:"attempt"`
	ScheduledFor   time.Time `json:"scheduled_for"`
}

type voiceJob struct {
	OrderID uuid.UUID `json:"order_id"`
	Attempt int       `json:"attempt"`
	// QuietDeferrals counts how often the gateway refused this attempt for its own quiet hours (deferForGatewayQuiet).
	QuietDeferrals int `json:"quiet_deferrals,omitempty"`
}

func (s *service) scheduleCall(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, v *Verification, attempt int, at time.Time, state string) error {
	return s.scheduleCallKey(ctx, tx, tenantID, v, attempt, at, state, fmt.Sprintf("shield:voice:%s:%d", v.OrderID, attempt))
}

// scheduleCallKey schedules attempt n with an explicit job unique key (merchant retries).
func (s *service) scheduleCallKey(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, v *Verification, attempt int, at time.Time, state, key string) error {
	v.State, v.NextAttemptAt = state, &at
	if err := s.st.updateVerification(ctx, tx, v, s.now()); err != nil {
		return err
	}
	tid := tenantID
	if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobVoiceCall, TenantID: &tid, RunAt: at,
		Payload: jobs.MustJSON(voiceJob{OrderID: v.OrderID, Attempt: attempt}), UniqueKey: key}); err != nil {
		return err
	}
	return s.publish(ctx, tx, tenantID, EvVoiceCallScheduled, v.OrderID.String(),
		callScheduledEvent{VerificationID: v.ID, OrderID: v.OrderID, Attempt: attempt, ScheduledFor: at})
}

// enterAdvance moves the order to advance_required and starts collecting the fee.
func (s *service) enterAdvance(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot, v *Verification,
	feeMinor int64, mode, reason string) error {
	if _, err := s.transition(ctx, tx, tenantID, v.OrderID, contracts.StatusAdvanceRequired, reason); err != nil {
		if isTransitionConflict(err) {
			return s.settleMoved(ctx, tx, tenantID, v)
		}
		return err
	}
	v.Decision, v.NextAttemptAt = contracts.DecisionAdvanceFee, nil
	if o.Totals.Due.Minor <= 0 {
		// paid in full since it was assessed (sales does not tell shield): no advance is asked of a customer who owes
		// nothing (BUG-0198)
		return s.manualReview(ctx, tx, tenantID, v, nothingToCollect)
	}
	if !s.d.Flags.Enabled(ctx, tenantID, FlagAdvanceFee) {
		return s.manualReview(ctx, tx, tenantID, v, "advance-fee collection is turned off (shield.advance_fee_enabled): collect the advance and approve, or cancel")
	}
	if feeMinor <= 0 {
		feeMinor = AdvanceFeeMinor(cfg, o.Totals.Delivery.Minor, o.Totals.Total.Minor, o.Totals.Due.Minor)
		mode = cfg.AdvanceFeeMode
	}
	if feeMinor <= 0 {
		return s.manualReview(ctx, tx, tenantID, v, "advance fee would be zero for this order")
	}
	return s.startAdvance(ctx, tx, tenantID, cfg, o, v, feeMinor, mode)
}

// nothingToCollect is the review reason of an advance-fee order with nothing left to pay (a live snapshot's
// Totals.Due of 0: sales counts the order paid in full).
const nothingToCollect = "nothing is left to collect: the order is paid in full; approve it, or cancel"

type advanceJob struct {
	AdvanceID uuid.UUID `json:"advance_id,omitempty"`
	OrderID   uuid.UUID `json:"order_id"`
}

// startAdvance creates advance attempt n+1 and schedules request, reminder and expiry.
func (s *service) startAdvance(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot, v *Verification,
	feeMinor int64, mode string) error {
	now := s.now()
	n, err := s.st.maxAdvanceAttempt(ctx, tx, v.OrderID)
	if err != nil {
		return err
	}
	cur := o.Currency
	if cur == "" {
		cur = "BDT"
	}
	// never more than the amount still due (BUG-0198): the assessment's fee may predate a payment recorded since. A
	// live snapshot's due is always known, so 0 means the order is paid in full, not "unknown".
	if feeMinor = min(feeMinor, max(o.Totals.Due.Minor, 0)); feeMinor <= 0 {
		if err := s.cancelOpenAdvances(ctx, tx, v.OrderID, "superseded"); err != nil {
			return err
		}
		return s.manualReview(ctx, tx, tenantID, v, nothingToCollect)
	}
	// goods not ready to ship: at most advance_fee_cap_percent_not_ready % of the goods value (Bangladesh, DCOG ৩.২.১০)
	rules := s.rulesFor(ctx, tenantID, cfg)
	if capped := rules.capFee(feeMinor, o); capped < feeMinor {
		if mode == FeeModePrepayment || capped <= 0 {
			if err := s.cancelOpenAdvances(ctx, tx, v.OrderID, "superseded"); err != nil {
				return err
			}
			return s.manualReview(ctx, tx, tenantID, v, fmt.Sprintf("%s, so at most %d%% of the goods value may be "+
				"taken in advance (Digital Commerce Operation Guidelines 2021 ৩.২.১০): confirm the order with the customer, or ship it and approve",
				notReadyReason(o), rules.CapPercentNotReady))
		}
		feeMinor = capped
	}
	expires := now.Add(time.Duration(cfg.AdvanceFeeTTLHours) * time.Hour)
	// new attempts are collected through online payments (ADR-0021 step 4); the provider is chosen when the request
	// is sent (the workspace's country pack: BD → bKash) or by the shopper on the payment page
	rail, provider := s.railFor(tenantID), ""
	if rail == RailWallet {
		provider = cfg.WalletProvider
	}
	p := AdvancePayment{ID: ids.New(), VerificationID: v.ID, OrderID: v.OrderID, Attempt: n + 1, Rail: rail, Provider: provider,
		AmountMinor: feeMinor, Currency: cur, Mode: mode, Status: PayInitiated, ExpiresAt: expires, CreatedAt: now}
	if err := s.cancelOpenAdvances(ctx, tx, v.OrderID, "superseded"); err != nil {
		return err
	}
	if err := s.st.insertAdvance(ctx, tx, tenantID, p); err != nil {
		return err
	}
	v.State, v.AdvanceDueAt = StAdvancePending, &expires
	if err := s.st.updateVerification(ctx, tx, v, now); err != nil {
		return err
	}
	tid := tenantID
	enq := func(kind string, at time.Time, key string, payload any) error {
		_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: kind, TenantID: &tid, RunAt: at, Payload: jobs.MustJSON(payload), UniqueKey: key})
		return err
	}
	if err := enq(JobAdvanceRequest, now, "shield:advreq:"+p.ID.String(), advanceJob{AdvanceID: p.ID, OrderID: v.OrderID}); err != nil {
		return err
	}
	if err := enq(JobAdvanceExpire, expires, fmt.Sprintf("shield:advexp:%s:%d", v.OrderID, expires.Unix()), advanceJob{OrderID: v.OrderID}); err != nil {
		return err
	}
	if h := cfg.AdvanceFeeReminderHours; h > 0 && h < cfg.AdvanceFeeTTLHours && n == 0 {
		if err := enq(JobAdvanceRemind, now.Add(time.Duration(h)*time.Hour), "shield:advrem:"+v.OrderID.String(), advanceJob{OrderID: v.OrderID}); err != nil {
			return err
		}
	}
	inc(s.met.advance, "requested")
	return nil
}

// cancelOpenAdvances marks initiated attempts of the order cancelled (superseded / aborted). Their open payments
// attempts are closed by a job (an external call never runs inside the transaction).
func (s *service) cancelOpenAdvances(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, why string) error {
	rows, err := tx.Query(ctx, `UPDATE shield.advance_payments SET status='cancelled', failure_code=$2, updated_at=$3
		WHERE order_id=$1 AND status='initiated' RETURNING id, tenant_id, rail, payment_attempt_id`, orderID, why, s.now())
	if err != nil {
		return err
	}
	type closed struct {
		id, tenant uuid.UUID
	}
	var toClose []closed
	for rows.Next() {
		var id, tenant uuid.UUID
		var rail string
		var att *uuid.UUID
		if err := rows.Scan(&id, &tenant, &rail, &att); err != nil {
			rows.Close()
			return err
		}
		if rail != RailWallet && att != nil {
			toClose = append(toClose, closed{id, tenant})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range toClose {
		if err := s.enqueueCloseAttempts(ctx, tx, c.tenant, c.id, orderID); err != nil {
			return err
		}
	}
	return nil
}

// enqueueCloseAttempts schedules the closing of an advance's open payments attempts (job shield.advance_close_attempts).
func (s *service) enqueueCloseAttempts(ctx context.Context, tx pgx.Tx, tenantID, advanceID, orderID uuid.UUID) error {
	tid := tenantID
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobAdvanceCloseAttempts, TenantID: &tid, RunAt: s.now(),
		Payload: jobs.MustJSON(advanceJob{AdvanceID: advanceID, OrderID: orderID}), UniqueKey: "shield:advclose:" + advanceID.String()})
	return err
}

// --- re-checking an open advance (BUG-1011) ---------------------------------------------------

// advanceWant is what an advance of feeMinor may still ask of the order as it is now: never more than the amount
// still due (BUG-0198) nor, goods not ready to ship, the country's cap (BUG-0502). startAdvance applies the same rules
// when it creates an attempt.
func advanceWant(rules advanceRules, o contracts.OrderSnapshot, feeMinor int64) int64 {
	return rules.capFee(min(feeMinor, max(o.Totals.Due.Minor, 0)), o)
}

// recapOpenAdvance re-checks the open advance adv against the order o as it is now. Sales does not tell shield about
// payments, so a link sent before the merchant recorded one (a bank transfer of most of the order) kept asking the
// original amount for advance_fee_ttl_hours and the shopper could overpay (BUG-1011). When adv asks too much,
// startAdvance supersedes it: a new attempt at the lower amount (adv's payments attempts are closed), or manual review
// when nothing is left to collect or a prepayment is above the not-ready cap. The new attempt's link is issued here,
// in tx: with checkout it is a new advance_fee link, which supersedes (revokes) the one adv's payer holds, so the payer
// is sent to it (errAdvanceRecapped) and its request job messages it instead of issuing another. It returns the
// advance that replaced adv (nil when the order went to review) and whether adv was replaced. tx holds the locks of adv
// and of its verification v.
func (s *service) recapOpenAdvance(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot,
	v *Verification, adv AdvancePayment) (*AdvancePayment, bool, error) {
	if adv.Status != PayInitiated || o.Status != contracts.StatusAdvanceRequired || (v.State != StAdvancePending && v.State != StAwaitingPayment) {
		return nil, false, nil
	}
	if advanceWant(s.rulesFor(ctx, tenantID, cfg), o, adv.AmountMinor) >= adv.AmountMinor {
		return nil, false, nil
	}
	if err := s.startAdvance(ctx, tx, tenantID, cfg, o, v, adv.AmountMinor, adv.Mode); err != nil {
		return nil, false, err
	}
	inc(s.met.advance, "recapped")
	next, err := s.st.latestAdvance(ctx, tx, adv.OrderID)
	if err != nil {
		return nil, false, err
	}
	after := map[string]any{"order_id": adv.OrderID, "due_minor": o.Totals.Due.Minor,
		"reason": "the advance asked more than the order still owes (paid since it was requested) or than the not-ready cap"}
	var replaced *AdvancePayment
	if next.ID != adv.ID && next.Status == PayInitiated {
		if next.LinkURL == nil {
			url, jti := s.issueLink(ctx, tx, tenantID, cfg, o, next)
			next.LinkURL, next.LinkJTI = &url, jti
			if err := s.st.updateAdvance(ctx, tx, &next, s.now()); err != nil {
				return nil, false, err
			}
		}
		replaced = &next
		after["new_advance_id"], after["new_amount_minor"] = next.ID, next.AmountMinor
	} else {
		after["review_reason"] = deref(v.ReviewReason)
	}
	return replaced, true, s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.advance_fee.recapped", Resource: "shield.advance_payment",
		ResourceID: adv.ID.String(), Before: map[string]any{"amount_minor": adv.AmountMinor}, After: after, At: s.now()})
}

// recapAdvance runs recapOpenAdvance for the open advance adv in its own transaction, with the order read in it
// (BUG-1011). It returns changed with the open advance that replaced adv (nil when none is open) both when it replaces
// adv now and when adv is found closed under its lock (paid, expired, or replaced meanwhile by a concurrent recap of
// the request or reminder job): the caller's copy of adv is stale then, and the pay page must not go on to resume its
// still-open payments attempt before shield.advance_close_attempts closes it. An advance with any payments attempt
// already paid (the current one or one the shopper switched away from) is left alone: sales may count that capture
// before shield applies it (both follow payments.payment.captured), which must not read as "paid meanwhile" and turn the
// shopper's own advance into a late payment.
func (s *service) recapAdvance(ctx context.Context, tenantID uuid.UUID, cfg Settings, adv AdvancePayment) (*AdvancePayment, bool, error) {
	if adv.Status != PayInitiated {
		return nil, false, nil
	}
	if paid, err := s.advanceCaptured(ctx, tenantID, adv); err != nil || paid {
		return nil, false, err
	}
	op, err := s.orders()
	if err != nil {
		return nil, false, err
	}
	var next *AdvancePayment
	var changed bool
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		// the verification first, then the advance: the order of the expiry and of the overrides (startAdvance)
		v, err := s.st.verification(ctx, tx, adv.OrderID, true)
		if err != nil {
			return err
		}
		cur, err := s.st.advance(ctx, tx, adv.ID, true)
		if err != nil {
			return err
		}
		if cur.Status != PayInitiated || (v.State != StAdvancePending && v.State != StAwaitingPayment) {
			// closed meanwhile: point the payer at the advance open now, if any
			changed = true
			latest, err := s.st.latestAdvance(ctx, tx, adv.OrderID)
			if err != nil {
				return err
			}
			if latest.ID != adv.ID && latest.Status == PayInitiated && (v.State == StAdvancePending || v.State == StAwaitingPayment) {
				next = &latest
			}
			return nil
		}
		o, err := op.GetOrder(sysCtx(db.WithTx(ctx, tx)), tenantID, adv.OrderID)
		if err != nil {
			return err
		}
		next, changed, err = s.recapOpenAdvance(ctx, tx, tenantID, cfg, o, &v, cur)
		return err
	})
	return next, changed, err
}

// advanceCaptured reports whether any payments attempt of the advance adv (payments rail) is already paid at payments:
// the current one, or one the shopper switched away from (BUG-1011 review).
func (s *service) advanceCaptured(ctx context.Context, tenantID uuid.UUID, adv AdvancePayment) (bool, error) {
	pay, ok := s.payments()
	if adv.Rail == RailWallet || !ok {
		return false, nil
	}
	var attempts []uuid.UUID
	if adv.PaymentAttemptID != nil {
		attempts = append(attempts, *adv.PaymentAttemptID)
	}
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		atts, err := s.st.advanceAttemptsOf(ctx, tx, adv.ID)
		for _, at := range atts {
			if adv.PaymentAttemptID == nil || at.PaymentAttemptID != *adv.PaymentAttemptID {
				attempts = append(attempts, at.PaymentAttemptID)
			}
		}
		return err
	}); err != nil {
		return false, err
	}
	for _, id := range attempts {
		a, err := pay.GetAttempt(ctx, tenantID, id)
		if err != nil {
			if apperr.IsNotFound(err) {
				continue
			}
			return false, err
		}
		if contracts.PaymentStatusPaid(a.Status) || a.Status == contracts.PaymentRefunded || a.AmountCaptured.Minor > 0 {
			return true, nil
		}
	}
	return false, nil
}

// errAdvanceRecapped answers the payer of an advance that recapAdvance found replaced or closed (409). The amount
// changed (next, the open advance that replaced it): advance_amount_changed with its amount and payment_url, its link,
// where the page sends the payer (with checkout, the link they hold was superseded by it and no longer opens). Nothing
// is left to pay in advance (next nil: the order went to manual review, or the advance was paid or closed meanwhile):
// payment_closed, and the page shows the advance's state.
func errAdvanceRecapped(next *AdvancePayment) error {
	if next == nil {
		return apperr.Conflict("payment_closed", "this advance is no longer open: it was paid, or it is no longer asked and the shop will "+
			"contact you about this order")
	}
	e := apperr.Conflict("advance_amount_changed", fmt.Sprintf("the advance for this order changed (a payment was recorded, or the order "+
		"changed): it is now %s. Pay it on its new link", taka(next.AmountMinor, next.Currency))).
		WithMeta("amount_minor", next.AmountMinor).WithMeta("currency", next.Currency)
	if next.LinkURL != nil {
		e = e.WithMeta("payment_url", *next.LinkURL)
	}
	return e
}

// --- re-checking an open advance after a change (BUG-1014) ------------------------------------

// recheckOpenAdvance re-checks the order's open advance, if any, against the order and the settings as they are now.
// The due cap (BUG-0198) and the not-ready cap (BUG-0502) were applied only when an attempt was created, so an advance
// requested before an amendment (sales.order.amended: a pre-order line swapped in, a lower total) or before the
// merchant tightened the cap (advance_fee_goods_ready_to_ship switched off, a lower advance_fee_cap_percent_not_ready)
// kept asking its old amount until it expired. recapAdvance supersedes an advance asking too much (a new attempt at the
// capped amount with its own link and message, the old payments attempt closed) or sends the order to manual review
// (a prepayment above the cap, nothing left to collect); an advance the shopper already paid at payments is left alone.
// An advance past its expiry is left to shield.advance_expire: a new attempt would restart its clock.
func (s *service) recheckOpenAdvance(ctx context.Context, tenantID uuid.UUID, cfg Settings, orderID uuid.UUID) error {
	var adv AdvancePayment
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		adv, err = s.st.latestAdvance(ctx, tx, orderID)
		return err
	}); err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if adv.Status != PayInitiated || !s.now().Before(adv.ExpiresAt) {
		return nil
	}
	_, _, err := s.recapAdvance(ctx, tenantID, cfg, adv)
	return err
}

// tightensNotReadyCap reports whether next lets less be taken in advance for goods not ready to ship than prev did:
// the open advances are then re-checked (job shield.advance_recheck; BUG-1014).
func tightensNotReadyCap(prev, next Settings) bool {
	return (prev.AdvanceFeeGoodsReadyToShip && !next.AdvanceFeeGoodsReadyToShip) ||
		next.AdvanceFeeCapPercentNotReady < prev.AdvanceFeeCapPercentNotReady
}

// enqueueAdvanceRecheck schedules the re-check of the tenant's open advances (one run at a time; a request while one
// runs makes one follow-up run).
func (s *service) enqueueAdvanceRecheck(ctx context.Context, tenantID uuid.UUID) error {
	tid := tenantID
	_, err := s.d.Jobs.Enqueue(ctx, jobs.Job{Kind: JobAdvanceRecheck, TenantID: &tid, RunAt: s.now(),
		UniqueKey: "shield:advrecheck:" + tenantID.String(), Coalesce: true})
	return err
}

// runAdvanceRecheck re-checks every open advance of the tenant (job shield.advance_recheck, enqueued when the merchant
// tightens the not-ready cap; BUG-1014). One order failing does not stop the others; the job is retried for it.
func (s *service) runAdvanceRecheck(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(errors.New("shield: advance recheck job without a tenant"))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	var orderIDs []uuid.UUID
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT order_id FROM shield.advance_payments WHERE status='initiated'`)
		if err != nil {
			return err
		}
		orderIDs, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	}); err != nil {
		return err
	}
	var errs []error
	for _, id := range orderIDs {
		if err := s.recheckOpenAdvance(ctx, tenantID, cfg, id); err != nil && !apperr.IsNotFound(err) {
			s.d.Log.Warn("shield: re-checking an open advance failed", "order", id, "err", err)
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// escalateOnReassess applies a re-assessment while a voice confirmation is still pending:
// only escalation to advance_fee is automatic (a lower score never relaxes a running verification).
func (s *service) escalateOnReassess(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot, a Assessment) error {
	v, err := s.st.verification(ctx, tx, o.ID, true)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if a.Decision != contracts.DecisionAdvanceFee || (v.State != StVoicePending && v.State != StRetryWait) {
		return nil
	}
	v.AssessmentID = a.ID
	fee := int64(0)
	if a.AdvanceFeeMinor != nil {
		fee = *a.AdvanceFeeMinor
	}
	return s.enterAdvance(ctx, tx, tenantID, cfg, o, &v, fee, cfg.AdvanceFeeMode, fmt.Sprintf("shield: re-assessed risk %d after the order changed", a.Score))
}

// exhausted applies voice_exhausted_action after the last inconclusive call.
func (s *service) exhausted(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, v *Verification) error {
	v.State = StExhausted
	switch cfg.VoiceExhaustedAction {
	case ActionCancel:
		return s.reject(ctx, tx, tenantID, v, "shield: voice confirmation unanswered after the last attempt (voice_exhausted_action = cancel)")
	case ActionManualReview:
		return s.manualReview(ctx, tx, tenantID, v, fmt.Sprintf("no conclusive answer after %d calls", v.VoiceAttempts-v.VoiceAttemptBase))
	}
	o, err := s.orders()
	if err != nil {
		return err
	}
	snap, err := o.GetOrder(db.WithTx(ctx, tx), tenantID, v.OrderID)
	if err != nil {
		return err
	}
	return s.enterAdvance(ctx, tx, tenantID, cfg, snap, v, 0, cfg.AdvanceFeeMode,
		fmt.Sprintf("shield: no answer after %d calls, advance fee required", v.VoiceAttempts-v.VoiceAttemptBase))
}

// --- overrides -------------------------------------------------------------------------------

type overrideEvent struct {
	VerificationID uuid.UUID `json:"verification_id"`
	OrderID        uuid.UUID `json:"order_id"`
	FromDecision   string    `json:"from_decision"`
	ToDecision     string    `json:"to_decision"`
	Actor          string    `json:"actor"`
}

// OverrideInput is a merchant/ops override (fraud-scoring §10 "merchant override at any state").
type OverrideInput struct {
	Decision    string `json:"decision"` // auto_approve | voice_confirm | advance_fee | cancel
	Reason      string `json:"reason"`
	AmountMinor *int64 `json:"amount_minor,omitempty"` // advance_fee: explicit amount (mode manual)
}

func (in OverrideInput) validate() error {
	var fes []apperr.FieldError
	switch in.Decision {
	case string(contracts.DecisionAutoApprove), string(contracts.DecisionVoiceConfirm), string(contracts.DecisionAdvanceFee), "cancel":
	default:
		fes = append(fes, apperr.Field("decision", "invalid", "decision must be auto_approve, voice_confirm, advance_fee or cancel"))
	}
	if r := strings.TrimSpace(in.Reason); len([]rune(r)) < 3 || len([]rune(r)) > 500 {
		fes = append(fes, apperr.Field("reason", "required", "a reason of 3–500 characters is required"))
	}
	if in.AmountMinor != nil && (*in.AmountMinor <= 0 || in.Decision != string(contracts.DecisionAdvanceFee)) {
		fes = append(fes, apperr.Field("amount_minor", "invalid", "amount_minor (> 0) is only allowed with decision advance_fee"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid override", fes...)
	}
	return nil
}

// override applies a manual decision to an order still in verification (audited, evented).
func (s *service) override(ctx context.Context, tenantID, orderID uuid.UUID, in OverrideInput) (Verification, error) {
	if err := in.validate(); err != nil {
		return Verification{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Verification{}, err
	}
	snap, err := s.orderOf(ctx, tenantID, orderID)
	if err != nil {
		return Verification{}, err
	}
	switch snap.Status {
	case contracts.StatusPendingVerification, contracts.StatusVoiceConfirming, contracts.StatusAdvanceRequired:
	default:
		return Verification{}, apperr.Conflict("not_in_verification", fmt.Sprintf("the order is %s; only orders in verification can be overridden", snap.Status))
	}
	if in.AmountMinor != nil {
		switch due, total := max(snap.Totals.Due.Minor, 0), snap.Totals.Total.Minor; {
		case total > 0 && *in.AmountMinor > total:
			// never more than the order total (fraud-scoring §11; Bangladesh: DCOG 2021 ৩.১.১৯)
			return Verification{}, apperr.Invalid("invalid override", apperr.Field("amount_minor", "exceeds_total",
				"the advance cannot exceed the order total ("+taka(total, snap.Currency)+")"))
		case *in.AmountMinor > due:
			// nor more than the amount still due (fraud-scoring §11; BUG-0198: a partially prepaid order, or ৳0 when
			// the order was paid in full: a live snapshot's due is always known)
			return Verification{}, apperr.Invalid("invalid override", apperr.Field("amount_minor", "exceeds_due",
				"the advance cannot exceed the amount still due ("+taka(due, snap.Currency)+")"))
		}
	}
	// an order never assessed (e.g. shield was off) gets an assessment first
	var ev *evaluation
	if _, err := s.LatestAssessment(ctx, tenantID, orderID); apperr.IsNotFound(err) {
		e, err := s.evaluate(ctx, tenantID, cfg, requestFromOrder(snap, "reassess"), nil)
		if err != nil {
			return Verification{}, err
		}
		ev = &e
	}
	actor := audit.ActorFrom(ctx)
	if actor.Type == "" {
		actor = shieldActor
	}
	reason := strings.TrimSpace(in.Reason)
	var out Verification
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if ev != nil {
			if err := s.persist(ctx, tx, tenantID, *ev); err != nil {
				return err
			}
		}
		a, err := s.st.latestAssessment(ctx, tx, orderID)
		if err != nil {
			return err
		}
		v, err := s.st.verification(ctx, tx, orderID, true)
		if apperr.IsNotFound(err) {
			now := s.now()
			v = Verification{ID: ids.New(), OrderID: orderID, ContactID: snap.ContactID, AssessmentID: a.ID, Decision: a.Decision,
				State: StManualReview, CreatedAt: now, UpdatedAt: now, branchID: orderBranch(snap)}
			err = s.st.insertVerification(ctx, tx, tenantID, v)
		}
		if err != nil {
			return err
		}
		from := string(v.Decision)
		if v.State == StApproved || v.State == StRejected {
			from = v.State
		}
		why := "override: " + reason
		switch in.Decision {
		case string(contracts.DecisionAutoApprove):
			if err := s.cancelOpenAdvances(ctx, tx, orderID, "override approved"); err != nil {
				return err
			}
			if err := s.allocateLateAdvance(ctx, tx, tenantID, cfg, &v); err != nil {
				return err
			}
			v.Decision = contracts.DecisionAutoApprove
			err = s.approve(ctx, tx, tenantID, &v, why)
		case "cancel":
			err = s.reject(ctx, tx, tenantID, &v, why)
		case string(contracts.DecisionVoiceConfirm):
			if snap.Status == contracts.StatusAdvanceRequired {
				return apperr.Conflict("invalid_transition", "an order waiting for its advance fee cannot go back to voice confirmation")
			}
			if snap.Status == contracts.StatusPendingVerification {
				err = s.enterVoice(ctx, tx, tenantID, cfg, &v, why)
			} else if !s.d.Flags.Enabled(ctx, tenantID, FlagVoice) {
				err = s.manualReview(ctx, tx, tenantID, &v, "voice confirmation is turned off (shield.voice_enabled)")
			} else {
				// own job key: in retry_wait the job of attempt n+1 already exists (due later) and the
				// default key would fold this "call again now" into it (as R1 for retry-call)
				now := s.now()
				v.Decision, v.VoiceAttemptBase = contracts.DecisionVoiceConfirm, v.VoiceAttempts
				err = s.scheduleCallKey(ctx, tx, tenantID, &v, v.VoiceAttempts+1, nextCallTime(cfg, now), StVoicePending,
					fmt.Sprintf("shield:voice:%s:%d:override:%d", v.OrderID, v.VoiceAttempts+1, now.UnixNano()))
			}
		case string(contracts.DecisionAdvanceFee):
			fee, mode := int64(0), cfg.AdvanceFeeMode
			if in.AmountMinor != nil {
				fee, mode = *in.AmountMinor, FeeModeManual
			} else if a.AdvanceFeeMinor != nil {
				fee = *a.AdvanceFeeMinor
			}
			if snap.Status == contracts.StatusAdvanceRequired {
				if fee <= 0 {
					fee = AdvanceFeeMinor(cfg, snap.Totals.Delivery.Minor, snap.Totals.Total.Minor, snap.Totals.Due.Minor)
				}
				v.Decision = contracts.DecisionAdvanceFee
				err = s.startAdvance(ctx, tx, tenantID, cfg, snap, &v, fee, mode)
			} else {
				err = s.enterAdvance(ctx, tx, tenantID, cfg, snap, &v, fee, mode, why)
			}
		}
		if err != nil {
			return err
		}
		now := s.now()
		if err := s.st.setOverride(ctx, tx, a.ID, actor.String(), in.Decision, reason, now); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.override", Resource: "shield.verification", ResourceID: v.ID.String(),
			Before: map[string]any{"decision": from, "assessment_id": a.ID, "score": a.Score},
			After:  map[string]any{"decision": in.Decision, "reason": reason, "state": v.State}, At: now}); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvVerificationOverriden, orderID.String(), overrideEvent{VerificationID: v.ID, OrderID: orderID,
			FromDecision: from, ToDecision: in.Decision, Actor: actor.String()}); err != nil {
			return err
		}
		out = v
		return nil
	})
	return out, err
}

// allocateLateAdvance applies a late (unallocated) advance payment to the order a merchant
// reinstates — the runbook's "reinstate (override) or refund" (fraud-scoring §10 "late payment"):
// the courier then collects total − advance and the dispatch SLA of advance-paid orders runs.
// Nothing happens when the order already holds an allocated advance or has no late payment.
func (s *service) allocateLateAdvance(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, v *Verification) error {
	if p, err := s.st.paidAdvance(ctx, tx, v.OrderID); err != nil || p != nil {
		return err
	}
	late, err := s.st.latestUnallocatedAdvance(ctx, tx, v.OrderID)
	if err != nil || late == nil || late.PaidAt == nil || late.NetPaid() == 0 {
		return err
	}
	now := s.now()
	late.Unallocated = false
	late.RefundDueAt, late.RefundDueReason = nil, nil // applied to the order: no longer owed back
	if err := s.st.updateAdvance(ctx, tx, late, now); err != nil {
		return err
	}
	v.AdvancePaidAt = late.PaidAt
	tid := tenantID
	if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobDispatchSLA, TenantID: &tid,
		RunAt: late.PaidAt.Add(time.Duration(cfg.DispatchSLAHours) * time.Hour), Payload: jobs.MustJSON(advanceJob{OrderID: v.OrderID, AdvanceID: late.ID}),
		UniqueKey: "shield:sla:" + v.OrderID.String()}); err != nil {
		return err
	}
	inc(s.met.advance, "allocated")
	// sales and books held the money as owed back to the shopper; it now pays the order (BUG-1009)
	ev := advanceAllocatedEvent{AdvanceFeeID: late.ID, OrderID: v.OrderID, AmountMinor: late.NetPaid(), Currency: late.Currency,
		WalletProvider: late.Provider, TrxID: deref(late.TrxID), Rail: late.Rail, Provider: late.Provider, AllocatedAt: now, Reason: "order reinstated"}
	if late.Rail != RailWallet {
		ev.PaymentAttemptID = late.PaymentAttemptID
	}
	if err := s.publish(ctx, tx, tenantID, EvAdvanceAllocated, v.OrderID.String(), ev); err != nil {
		return err
	}
	return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.advance_fee.allocated", Resource: "shield.advance_payment",
		ResourceID: late.ID.String(), After: map[string]any{"order_id": v.OrderID, "amount_minor": late.NetPaid(), "reason": "order reinstated"}, At: now})
}

// --- order events ----------------------------------------------------------------------------

// assessOrder is the sales.order.pending_verification flow: assess, store, publish and apply.
func (s *service) assessOrder(ctx context.Context, tenantID, orderID uuid.UUID) error {
	exists := false
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := s.st.verification(ctx, tx, orderID, false)
		if err == nil {
			exists = true
			return nil
		}
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}); err != nil {
		return err
	}
	if exists {
		return nil // already verified (redelivery)
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	o, err := s.orderOf(ctx, tenantID, orderID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if o.Status != contracts.StatusPendingVerification || counterSale(o) {
		return nil // moved on (cancelled, verified manually); a counter sale is paid at the till: nothing to verify (B3)
	}
	ev, err := s.evaluate(ctx, tenantID, cfg, requestFromOrder(o, "order"), nil)
	if err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.persist(ctx, tx, tenantID, ev); err != nil {
			return err
		}
		return s.applyDecision(ctx, tx, tenantID, cfg, o, ev.Assessment)
	})
}

// abortOnCancel closes the verification of an order cancelled elsewhere and starts the refund of any advance the
// order holds (refund clock, shield.advance_fee.refund_due, automatic refund with advance_refund_on_cancel).
func (s *service) abortOnCancel(ctx context.Context, tenantID, orderID uuid.UUID, reason string) error {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	rules := s.rulesFor(ctx, tenantID, cfg)
	var cancelParcel *Shipment
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.cancelOpenAdvances(ctx, tx, orderID, "order cancelled"); err != nil {
			return err
		}
		if err := s.refundOnCancel(ctx, tx, tenantID, cfg, rules, orderID, reason); err != nil {
			return err
		}
		if sh, err := s.st.activeShipment(ctx, tx, orderID); err != nil {
			return err
		} else if sh != nil && sh.Status == ShipBooked {
			cancelParcel = sh
		}
		v, err := s.st.verification(ctx, tx, orderID, true)
		if err != nil {
			if apperr.IsNotFound(err) {
				return nil
			}
			return err
		}
		if !openStates[v.State] {
			return nil
		}
		why := "order cancelled"
		if reason != "" {
			why += ": " + reason
		}
		v.State, v.OutcomeReason, v.NextAttemptAt = StRejected, &why, nil
		return s.st.updateVerification(ctx, tx, &v, s.now())
	})
	if err != nil || cancelParcel == nil {
		return err
	}
	if _, cerr := s.cancelShipment(ctx, tenantID, cancelParcel.ID, "order cancelled"); cerr != nil {
		s.d.Log.Warn("shield: could not cancel the parcel of a cancelled order", "order", orderID, "err", cerr)
	}
	return nil
}

// PaymentMethodPrepaid is sales' payment_method for an order the customer pays before dispatch (a wallet
// chosen at checkout, or already paid in full).
const PaymentMethodPrepaid = "prepaid"

// decisionNote is the merchant wording of an assessment for order history: "risk 70" when the score
// decided, plus the rule when a policy did ("risk 12, new-customer policy"); never internal basis codes.
func decisionNote(a Assessment) string {
	note := fmt.Sprintf("risk %d", a.Score)
	if l := basisLabel(a.DecisionBasis); l != "" {
		note += ", " + l
	}
	return note
}

// basisLabel names a decision basis in merchant words ("" for the plain score).
func basisLabel(basis string) string {
	switch basis {
	case BasisPrepaid:
		return "fully prepaid"
	case BasisNewCustomerPolicy:
		return "new-customer policy"
	case BasisBlacklistRule:
		return "reported by other shops"
	}
	return ""
}

func taka(minor int64, cur string) string {
	if cur == "" {
		cur = "BDT"
	}
	return money.New(minor, cur).Format()
}
