package shield

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/integrations/telephony"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

var errQuietHours = errors.New("shield: inside voice quiet hours")

type pollJob struct {
	CallID uuid.UUID `json:"call_id"`
	Poll   int       `json:"poll"`
}

// voiceScript asks owletly-brain for the call script (heuristic fallback when unconfigured). The facts carry
// owletly-brain's own field names (schemas.VoiceOrder: shop_name, customer_name, items[].quantity, cod_amount_minor,
// address), so the script names the shop (D-587), the items, the amount due and the address; the heuristic reads
// merchant_name, total_minor and address.
func (s *service) voiceScript(ctx context.Context, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot) brain.VoiceScript {
	items := make([]map[string]any, 0, len(o.Lines))
	for i, l := range o.Lines {
		if i >= 10 {
			break
		}
		it := map[string]any{"name": l.Name}
		if l.Qty.IsWhole() && l.Qty.Whole() >= 0 && l.Qty.Whole() <= 100_000 { // owletly-brain's bounds
			it["quantity"] = l.Qty.Whole()
		}
		items = append(items, it)
	}
	merchant := cfg.MerchantName
	if merchant == "" {
		merchant = s.workspaceName(ctx, tenantID)
	}
	spoken := merchant
	if spoken == "" {
		spoken = "your shop"
	}
	addr := strings.Join(slices.DeleteFunc([]string{o.ShippingAddress.Line1, o.ShippingAddress.Area, o.ShippingAddress.District},
		func(p string) bool { return strings.TrimSpace(p) == "" }), ", ")
	facts := map[string]any{"order_number": o.Number, "shop_name": merchant, "merchant_name": merchant, "customer_name": o.Customer.Name,
		"items": items, "cod_amount_minor": o.Totals.Due.Minor, "total_minor": o.Totals.Total.Minor,
		"delivery_charge_minor": o.Totals.Delivery.Minor, "currency": o.Currency, "payment_method": o.PaymentMethod, "address": addr}
	if merchant == "" {
		delete(facts, "shop_name") // owletly-brain then says "our shop"
		delete(facts, "merchant_name")
	}
	if len(o.Currency) != 3 {
		delete(facts, "currency") // owletly-brain takes an ISO code or nothing (BDT)
	}
	bctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	vs, err := s.d.Integr.Brain().VoiceScript(bctx, brain.VoiceScriptRequest{Order: facts, Language: cfg.VoiceLanguage})
	if err != nil || len(vs.Turns) == 0 {
		vs = brain.VoiceScript{Turns: []string{
			fmt.Sprintf("This is an automated call from %s about order %s.", spoken, o.Number),
			fmt.Sprintf("The amount due on delivery is %s.", taka(o.Totals.Due.Minor, o.Currency)),
			"Press 1 to confirm, press 2 to cancel, or press 3 to speak to a representative."}} // the brain's keys (BUG-1508)
	}
	return vs
}

// scriptTurns is owletly-brain's structured script for a gateway that walks it (beta A13: say / ask / end, the keys
// mapped to answers): nil for the heuristic's plain turns, which every gateway reads in order.
func scriptTurns(vs brain.VoiceScript) []telephony.ScriptTurn {
	if len(vs.TurnDetails) == 0 {
		return nil
	}
	out := make([]telephony.ScriptTurn, 0, len(vs.TurnDetails))
	for _, t := range vs.TurnDetails {
		out = append(out, telephony.ScriptTurn{ID: t.ID, Text: t.Text, SSML: t.SSML, Expect: t.Expect, Next: t.Next, Reprompt: t.Reprompt, Outcome: t.Outcome})
	}
	return out
}

// runVoiceCall places attempt n of the confirmation call (job shield.voice_call).
func (s *service) runVoiceCall(ctx context.Context, j jobs.Job) error {
	var p voiceJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.OrderID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad voice job payload: %v", err))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	var v Verification
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		v, err = s.st.verification(ctx, tx, p.OrderID, false)
		return err
	}); err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if (v.State != StVoicePending && v.State != StRetryWait) || v.VoiceAttempts >= p.Attempt {
		return nil // superseded, answered, overridden or cancelled
	}
	if !s.d.Flags.Enabled(ctx, tenantID, FlagVoice) {
		// switched off after the call was scheduled (D-1683: no automated call while voice is off): the manual queue
		return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			lv, err := s.st.verification(ctx, tx, p.OrderID, true)
			if err != nil || (lv.State != StVoicePending && lv.State != StRetryWait) || lv.VoiceAttempts >= p.Attempt {
				return err
			}
			return s.manualReview(ctx, tx, tenantID, &lv, "voice confirmation is turned off (shield.voice_enabled): call the customer and mark the result, or approve or cancel")
		})
	}
	now := s.now()
	if at := nextCallTime(cfg, now); at.After(now) {
		return jobs.RetryAfter(errQuietHours, at.Sub(now))
	}
	o, err := s.orderOf(ctx, tenantID, p.OrderID)
	if err != nil {
		return err
	}
	if o.Status != contracts.StatusVoiceConfirming {
		return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			lv, err := s.st.verification(ctx, tx, p.OrderID, true)
			if err != nil || (lv.State != StVoicePending && lv.State != StRetryWait) {
				return err
			}
			return s.settleMoved(ctx, tx, tenantID, &lv)
		})
	}
	phone, perr := contracts.NormalizePhone(o.Customer.Phone)
	if perr != nil {
		return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			lv, err := s.st.verification(ctx, tx, p.OrderID, true)
			if err != nil {
				return err
			}
			return s.manualReview(ctx, tx, tenantID, &lv, "the order has no callable phone number")
		})
	}
	script := s.voiceScript(ctx, tenantID, cfg, o)
	prov, err := s.d.Integr.Telephony(cfg.TelephonyProvider, cfg.Credentials.Provider(cfg.TelephonyProvider))
	if err != nil {
		return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			lv, err2 := s.st.verification(ctx, tx, p.OrderID, true)
			if err2 != nil {
				return err2
			}
			return s.manualReview(ctx, tx, tenantID, &lv, "telephony is not configured: "+apperr.From(err).Message)
		})
	}
	if err := s.reserveCall(ctx, tenantID, p.OrderID, p.Attempt); err != nil { // action tokens (usage.go): at zero the merchant calls
		return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			lv, err2 := s.st.verification(ctx, tx, p.OrderID, true)
			if err2 != nil || (lv.State != StVoicePending && lv.State != StRetryWait) {
				return err2
			}
			return s.manualReview(ctx, tx, tenantID, &lv, tokensReviewReason)
		})
	}
	ref := fmt.Sprintf("%s:voice:%d", p.OrderID, p.Attempt)
	// No From: the adapter shows the caller id of the gateway it was built for (the workspace's own gateway's, or the
	// number of Owletly's trunk, which a workspace setting must never replace; integrations.platformCredentialsFor).
	req := telephony.CallRequest{Ref: ref, To: phone, Language: cfg.VoiceLanguage, Turns: script.Turns, SSML: script.SSML,
		Script: scriptTurns(script), CallbackURL: strings.TrimRight(cfg.WebhookBaseURL, "/") + "/hooks/shield/telephony",
		MaxDurationSec: cfg.VoiceMaxDurationSeconds}
	call, perr2 := prov.PlaceCall(ctx, req)
	if at, ok := telephony.QuietUntil(perr2); ok { // the gateway's own quiet hours: not an attempt (BUG-1509)
		return s.deferForGatewayQuiet(ctx, tenantID, p, at)
	}
	if perr2 != nil && !j.IsLastAttempt() {
		return perr2 // provider outage: the job retries with backoff
	}
	scriptJSON, _ := json.Marshal(map[string]any{"turns": script.Turns, "ssml": script.SSML, "language": cfg.VoiceLanguage})
	var rejected *VoiceCall // a call the gateway never accepted: its hold is freed after the commit (usage.go)
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		lv, err := s.st.verification(ctx, tx, p.OrderID, true)
		if err != nil {
			return err
		}
		if (lv.State != StVoicePending && lv.State != StRetryWait) || lv.VoiceAttempts >= p.Attempt {
			return nil
		}
		now := s.now()
		vc := VoiceCall{ID: ids.New(), VerificationID: lv.ID, OrderID: lv.OrderID, Attempt: p.Attempt, Provider: prov.Name(),
			Status: CallQueued, Script: scriptJSON, StartedAt: &now, CreatedAt: now}
		lv.VoiceAttempts, lv.State, lv.NextAttemptAt = p.Attempt, StCalling, nil
		if perr2 != nil { // the gateway never accepted the call: count it as a failed attempt
			failed := "provider_error"
			vc.Status, vc.Outcome, vc.EndedAt = CallFailed, &failed, &now
			if err := s.st.insertCall(ctx, tx, tenantID, vc); err != nil {
				return err
			}
			rejected = &vc
			return s.afterCall(ctx, tx, tenantID, cfg, &lv, &vc)
		}
		id := call.ID
		vc.ProviderCallID = &id
		vc.Status = callStatusFor(call.Status, call.Outcome)
		if err := s.st.insertCall(ctx, tx, tenantID, vc); err != nil {
			return err
		}
		if err := s.st.updateVerification(ctx, tx, &lv, now); err != nil {
			return err
		}
		if err := s.st.routePut(ctx, tx, "telephony", prov.Name(), call.ID, tenantID); err != nil {
			return err
		}
		tid := tenantID
		_, err = s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobVoicePoll, TenantID: &tid,
			RunAt: now.Add(time.Duration(cfg.VoiceResultPollSeconds) * time.Second), Payload: jobs.MustJSON(pollJob{CallID: vc.ID, Poll: 1}),
			UniqueKey: fmt.Sprintf("shield:voicepoll:%s:1", vc.ID)})
		return err
	})
	if err == nil && rejected != nil {
		s.meterCall(ctx, tenantID, *rejected)
	}
	return err
}

// maxGatewayQuietDeferrals bounds how often one attempt waits for the gateway's quiet hours: a gateway whose quiet
// hours never end (misconfigured) leaves the order to staff instead of postponing it day after day.
const maxGatewayQuietDeferrals = 3

// gatewayQuietDelay is when a call the gateway refused for its quiet hours is placed again: its retry_at, at least a
// minute and at most a day ahead (a retry_at in the past or years away is the gateway's clock, not a plan).
func gatewayQuietDelay(retryAt, now time.Time) time.Time {
	switch {
	case retryAt.Before(now.Add(time.Minute)):
		return now.Add(time.Minute)
	case retryAt.After(now.Add(24 * time.Hour)):
		return now.Add(24 * time.Hour)
	}
	return retryAt
}

// deferForGatewayQuiet handles a gateway's quiet-hours refusal (BUG-1509; Owletly's gateway keeps its own
// OWLETLY_VOICE_QUIET_HOURS, which a workspace's voice_quiet_hours or timezone may not match). Nobody was called, so
// no attempt is counted and no call row written: the same attempt is scheduled again at the gateway's retry_at
// (gatewayQuietDelay) under its own job key. The token hold stays (it is the same attempt; the hold's TTL or the
// next result settles it). After maxGatewayQuietDeferrals refusals of one attempt the order waits in manual review,
// and the attempt's hold is freed once that commits (releaseCall; BUG-1509 review): no call of it will be placed.
func (s *service) deferForGatewayQuiet(ctx context.Context, tenantID uuid.UUID, p voiceJob, retryAt time.Time) error {
	capped := false
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		capped = false // a retried transaction decides again
		lv, err := s.st.verification(ctx, tx, p.OrderID, true)
		if err != nil || (lv.State != StVoicePending && lv.State != StRetryWait) || lv.VoiceAttempts >= p.Attempt {
			return err
		}
		if p.QuietDeferrals >= maxGatewayQuietDeferrals {
			capped = true
			return s.manualReview(ctx, tx, tenantID, &lv, "the voice gateway refused the call for its quiet hours "+
				fmt.Sprint(p.QuietDeferrals+1)+" times (its OWLETLY_VOICE_QUIET_HOURS): call the customer and mark the result, or approve or cancel")
		}
		now := s.now()
		at := gatewayQuietDelay(retryAt, now)
		lv.NextAttemptAt = &at
		if err := s.st.updateVerification(ctx, tx, &lv, now); err != nil {
			return err
		}
		tid := tenantID
		next := voiceJob{OrderID: p.OrderID, Attempt: p.Attempt, QuietDeferrals: p.QuietDeferrals + 1}
		if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobVoiceCall, TenantID: &tid, RunAt: at, Payload: jobs.MustJSON(next),
			UniqueKey: fmt.Sprintf("shield:voice:%s:%d:quiet:%d", p.OrderID, p.Attempt, next.QuietDeferrals)}); err != nil {
			return err
		}
		return s.publish(ctx, tx, tenantID, EvVoiceCallScheduled, lv.OrderID.String(),
			callScheduledEvent{VerificationID: lv.ID, OrderID: lv.OrderID, Attempt: p.Attempt, ScheduledFor: at})
	})
	if err == nil && capped {
		s.releaseCall(ctx, tenantID, p.OrderID, p.Attempt)
	}
	return err
}

// runVoicePoll asks the gateway for a call result (fallback when no webhook arrives; job shield.voice_poll).
func (s *service) runVoicePoll(ctx context.Context, j jobs.Job) error {
	var p pollJob
	if err := j.Decode(&p); err != nil || j.TenantID == nil || p.CallID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("shield: bad poll job payload: %v", err))
	}
	tenantID := *j.TenantID
	ctx = sysCtx(ctx)
	var vc VoiceCall
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		vc, err = s.st.call(ctx, tx, p.CallID, false)
		return err
	}); err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if callFinal(vc.Status) || vc.ProviderCallID == nil {
		return nil
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	prov, err := s.d.Integr.Telephony(vc.Provider, cfg.Credentials.Provider(vc.Provider))
	if err != nil {
		return err
	}
	call, err := prov.GetCall(ctx, *vc.ProviderCallID)
	if err != nil {
		return err
	}
	if callStatusFor(call.Status, call.Outcome) == CallQueued || callStatusFor(call.Status, call.Outcome) == CallRinging {
		if p.Poll >= cfg.VoiceResultMaxPolls {
			call.Status, call.Outcome = telephony.StatusFailed, "no_result"
		} else {
			tid := tenantID
			return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, `UPDATE shield.voice_calls SET polls=$2, status=$3, updated_at=$4 WHERE id=$1`, vc.ID, p.Poll,
					callStatusFor(call.Status, call.Outcome), s.now()); err != nil {
					return err
				}
				_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobVoicePoll, TenantID: &tid,
					RunAt: s.now().Add(time.Duration(cfg.VoiceResultPollSeconds) * time.Second), Payload: jobs.MustJSON(pollJob{CallID: vc.ID, Poll: p.Poll + 1}),
					UniqueKey: fmt.Sprintf("shield:voicepoll:%s:%d", vc.ID, p.Poll+1)})
				return err
			})
		}
	}
	return s.applyCallResult(ctx, tenantID, cfg, vc.ID, call, p.Poll)
}

type callCompletedEvent struct {
	VerificationID uuid.UUID `json:"verification_id"`
	OrderID        uuid.UUID `json:"order_id"`
	Attempt        int       `json:"attempt"`
	Outcome        string    `json:"outcome"`
	DurationS      int       `json:"duration_s"`
	AddressChanged bool      `json:"address_changed,omitempty"`
}

// applyCallResult records a provider call result and advances the state machine (idempotent).
func (s *service) applyCallResult(ctx context.Context, tenantID uuid.UUID, cfg Settings, callID uuid.UUID, pc telephony.Call, polls int) error {
	var ended *VoiceCall // the call this result finished: metered after the commit (usage.go)
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		ended, err = s.applyCallResultTx(ctx, tx, tenantID, cfg, callID, pc, polls)
		return err
	})
	if err == nil && ended != nil {
		s.meterCall(ctx, tenantID, *ended)
	}
	return err
}

// applyCallResultTx is applyCallResult inside the caller's transaction (a staff member's "mark as called" records its
// call and the result in one, manual_call.go). It returns the call when this result finished it.
func (s *service) applyCallResultTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, callID uuid.UUID, pc telephony.Call, polls int) (*VoiceCall, error) {
	vc, err := s.st.call(ctx, tx, callID, true)
	if err != nil {
		return nil, err
	}
	if callFinal(vc.Status) {
		return nil, nil // already applied (duplicate webhook / poll)
	}
	now := s.now()
	vc.Status = callStatusFor(pc.Status, pc.Outcome)
	if pc.Outcome != "" {
		o := pc.Outcome
		vc.Outcome = &o
	}
	setStr := func(dst **string, v string) {
		if v != "" {
			*dst = &v
		}
	}
	setStr(&vc.DTMF, pc.DTMF)
	setStr(&vc.Transcript, pc.Transcript)
	setStr(&vc.NewAddress, pc.NewAddress)
	if pc.DurationSec > 0 {
		d := pc.DurationSec
		vc.DurationS = &d
	}
	if polls > vc.Polls {
		vc.Polls = polls
	}
	if callFinal(vc.Status) {
		end := now
		if pc.EndedAt != nil {
			end = *pc.EndedAt
		}
		vc.EndedAt = &end
	}
	if err := s.st.updateCall(ctx, tx, &vc, now); err != nil {
		return nil, err
	}
	if !callFinal(vc.Status) {
		return nil, nil
	}
	v, err := s.st.verificationByID(ctx, tx, vc.VerificationID, true)
	if err != nil {
		return nil, err
	}
	return &vc, s.afterCall(ctx, tx, tenantID, cfg, &v, &vc)
}

// afterCall advances the verification after a final call result (caller holds the locks).
func (s *service) afterCall(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, v *Verification, vc *VoiceCall) error {
	inc(s.met.calls, vc.Status)
	out := catalogOutcome(vc.Status)
	v.LastVoiceResult = &out
	dur := 0
	if vc.DurationS != nil {
		dur = *vc.DurationS
	}
	addressChanged := vc.Outcome != nil && *vc.Outcome == telephony.OutcomeAddressChanged
	if err := s.publish(ctx, tx, tenantID, EvVoiceCallCompleted, v.OrderID.String(), callCompletedEvent{VerificationID: v.ID,
		OrderID: v.OrderID, Attempt: vc.Attempt, Outcome: out, DurationS: dur, AddressChanged: addressChanged}); err != nil {
		return err
	}
	// The call drives the state machine when it is the attempt in progress — or, for a conclusive
	// answer (confirmed / declined), whenever the verification still waits for the customer on the
	// phone: a merchant "retry now" (or a later attempt) while this call was running must not throw
	// the customer's answer away and call them again.
	current := v.State == StCalling && v.VoiceAttempts == vc.Attempt
	conclusive := vc.Status == CallConfirmed || vc.Status == CallDeclined
	waitingForVoice := v.State == StCalling || v.State == StRetryWait || v.State == StVoicePending
	if !current && !(conclusive && waitingForVoice) {
		return s.st.updateVerification(ctx, tx, v, s.now()) // an override (or an answer) superseded this call
	}
	byStaff := vc.Provider == ProviderManual
	if reason := callNeedsStaff(vc); reason != "" {
		return s.manualReview(ctx, tx, tenantID, v, reason)
	}
	switch vc.Status {
	case CallConfirmed:
		reason := "shield: customer confirmed on the voice call"
		if byStaff {
			reason = "shield: customer confirmed when called by the shop (marked as called)"
		}
		if addressChanged && vc.NewAddress != nil {
			if err := s.correctAddress(ctx, tx, tenantID, v.OrderID, *vc.NewAddress); err != nil {
				s.d.Log.Warn("shield: corrected address not applied", "order", v.OrderID, "err", err)
				reason += " (address change requested — check the address)"
			} else {
				reason += " with a corrected address"
			}
		}
		return s.approve(ctx, tx, tenantID, v, reason)
	case CallDeclined:
		if byStaff {
			return s.reject(ctx, tx, tenantID, v, "shield: customer cancelled when called by the shop (marked as called)")
		}
		return s.reject(ctx, tx, tenantID, v, "shield: customer cancelled on the confirmation call")
	}
	// inconclusive: retry or exhaust
	if vc.Attempt-v.VoiceAttemptBase < cfg.VoiceMaxAttempts && !s.d.Flags.Enabled(ctx, tenantID, FlagVoice) {
		// no automated call while voice is off (D-1683): the order waits in the manual queue for the next try by hand
		return s.manualReview(ctx, tx, tenantID, v, fmt.Sprintf("%s (attempt %d of %d): call the customer again, or approve or cancel",
			unansweredReason(vc), vc.Attempt-v.VoiceAttemptBase, cfg.VoiceMaxAttempts))
	}
	if vc.Attempt-v.VoiceAttemptBase < cfg.VoiceMaxAttempts {
		at := nextCallTime(cfg, s.now().Add(time.Duration(cfg.VoiceRetryIntervalMinutes)*time.Minute))
		return s.scheduleCall(ctx, tx, tenantID, v, vc.Attempt+1, at, StRetryWait)
	}
	return s.exhausted(ctx, tx, tenantID, cfg, v)
}

// callNeedsStaff is why an answered call needs the shop rather than another automated call or an approval (beta A13,
// owletly-brain's script on Owletly's gateway): the customer confirmed but wants another address the call could not
// take down (no speech recognition yet), asked for a person, or was not the customer. "" for every other result.
func callNeedsStaff(vc *VoiceCall) string {
	if vc.Outcome == nil {
		return ""
	}
	switch {
	case *vc.Outcome == telephony.OutcomeAddressChanged && vc.NewAddress == nil && vc.Status == CallConfirmed:
		return "the customer confirmed on the call but asked to change the delivery address: call them for the new address, then approve"
	case *vc.Outcome == telephony.OutcomeAgent && vc.Status == CallAnswered:
		return "the customer asked on the confirmation call to speak to someone from the shop: call them back, then approve or cancel"
	case *vc.Outcome == telephony.OutcomeWrongPerson && vc.Status == CallAnswered:
		return "the person who answered the confirmation call said they are not the customer: check the phone number, then approve or cancel"
	}
	return ""
}

// correctAddress applies an address the customer gave on the call (sales emits sales.order.amended).
func (s *service) correctAddress(ctx context.Context, tx pgx.Tx, tenantID, orderID uuid.UUID, text string) error {
	o, err := s.orders()
	if err != nil {
		return err
	}
	tctx := sysCtx(db.WithTx(ctx, tx))
	snap, err := o.GetOrder(tctx, tenantID, orderID)
	if err != nil {
		return err
	}
	addr, ok := parseAddressText(text, snap.ShippingAddress)
	if !ok {
		return fmt.Errorf("cannot parse %q", text)
	}
	_, err = o.UpdateShippingAddress(tctx, tenantID, orderID, addr, "corrected by the customer on the shield confirmation call")
	return err
}

// retryCall places another call now (merchant action) for an order still in voice confirmation.
func (s *service) retryCall(ctx context.Context, tenantID, orderID uuid.UUID) (Verification, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Verification{}, err
	}
	if !s.d.Flags.Enabled(ctx, tenantID, FlagVoice) {
		return Verification{}, apperr.Unprocessable("voice_disabled", "voice confirmation is turned off (shield.voice_enabled)")
	}
	snap, err := s.orderOf(ctx, tenantID, orderID)
	if err != nil {
		return Verification{}, err
	}
	if snap.Status != contracts.StatusVoiceConfirming {
		return Verification{}, apperr.Conflict("not_voice_confirming", fmt.Sprintf("the order is %s, not voice_confirming", snap.Status))
	}
	var out Verification
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		v, err := s.st.verification(ctx, tx, orderID, true)
		if err != nil {
			return err
		}
		switch v.State {
		case StRetryWait, StExhausted, StManualReview, StVoicePending, StCalling:
		default:
			return apperr.Conflict("not_retryable", fmt.Sprintf("verification is %s", v.State))
		}
		if v.State == StVoicePending && v.NextAttemptAt != nil {
			return apperr.Conflict("call_already_scheduled", "a call is already scheduled")
		}
		if v.State == StExhausted || v.State == StManualReview {
			v.VoiceAttemptBase = v.VoiceAttempts
		}
		// A retry_wait verification already has the job of attempt n+1 (key shield:voice:<order>:<n+1>)
		// due at the retry interval: a job with that key would be deduplicated into it and nothing would
		// happen "now". The merchant's retry gets its own key; whichever job runs second finds the
		// attempt placed and does nothing (and PlaceCall is idempotent per order:voice:attempt).
		now := s.now()
		key := fmt.Sprintf("shield:voice:%s:%d:retry:%d", v.OrderID, v.VoiceAttempts+1, now.UnixNano())
		if err := s.scheduleCallKey(ctx, tx, tenantID, &v, v.VoiceAttempts+1, nextCallTime(cfg, now), StRetryWait, key); err != nil {
			return err
		}
		out = v
		return nil
	})
	return out, err
}
