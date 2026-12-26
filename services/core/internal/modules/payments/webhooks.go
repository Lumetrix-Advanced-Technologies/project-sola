package payments

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Webhook ingestion (ADR-0021 sequence): the hook handler has VERIFIED the body (or, for unsigned providers,
// turned it into a hint) and resolved the tenant; ingest persists the event under the unique provider event id
// (duplicates are acknowledged and dropped), then processes it by PULLING the provider's authoritative record
// (D-057) — the event body only says which object to look at. Disputes and connected-account updates use the
// verified event data. A provider outage during processing leaves the event `failed` and a retry job; the
// webhook is still answered 200 because it was persisted. A redelivery of an event whose processing failed (or
// was interrupted for longer than webhookStuckAfter) is processed again instead of being dropped as a duplicate.

// Webhook results (the hook's JSON answer and the webhooks_total metric).
const (
	hookProcessed = "processed"
	hookDuplicate = "duplicate"
	hookIgnored   = "ignored"
	hookQueued    = "queued" // persisted; processing retried by a job
)

// webhookStuckAfter is how long a recorded event may stay `received` (being processed) before a redelivery of
// it is processed again (the process stopped between recording and finishing it).
const webhookStuckAfter = 2 * time.Minute

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// objectRef is the provider object an event is about.
func objectRef(ev payment.Event) string {
	for _, r := range []string{ev.AttemptID, ev.PaymentID, ev.DisputeID, ev.Account, ev.PayoutID, ev.ChargeID} {
		if r != "" {
			return truncate(r, 200)
		}
	}
	return ""
}

// ingest records and processes one event for tenantID. provider is the rail the event belongs to (the
// simulator instance name for simulator webhooks).
func (s *service) ingest(ctx context.Context, tenantID uuid.UUID, provider string, client payment.Provider, ev payment.Event, body []byte) (string, error) {
	now := s.now()
	eventID := ev.ID
	if eventID == "" { // unsigned hint without an id: every hint is recorded and pulled (pulls are idempotent)
		eventID = "hint_" + newID().String()
	}
	w := WebhookEvent{ID: newID(), Provider: provider, EventID: truncate(eventID, 255), Type: truncate(ev.Type, 60),
		ProviderType: truncate(ev.ProviderType, 100), Verified: ev.Verified, Account: truncate(ev.Account, 100), ObjectRef: objectRef(ev),
		PayloadDigest: digest(body), Status: "received", ReceivedAt: now}
	var inserted bool
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if inserted, err = insertWebhookEvent(ctx, tx, tenantID, w); err != nil || inserted {
			return err
		}
		// a known event: a duplicate, unless its earlier processing failed or was interrupted — then this
		// (verified) redelivery is what the provider's retry is for, so it is processed again
		id, err := reclaimWebhookEvent(ctx, tx, w.Provider, w.EventID, now, now.Add(-webhookStuckAfter))
		if err == nil && id != uuid.Nil {
			w.ID, inserted = id, true
		}
		return err
	}); err != nil {
		return "", err
	}
	if !inserted {
		inc(s.met.webhooks, provider, hookDuplicate)
		return hookDuplicate, nil
	}
	status, attemptID, perr := s.process(ctx, tenantID, client, ev, w)
	result := hookProcessed
	errMsg := ""
	switch {
	case perr != nil && payment.IsRetryable(perr):
		status, result, errMsg = "failed", hookQueued, apperr.From(perr).Code
		if _, err := s.d.Jobs.Enqueue(ctx, jobs.Job{Kind: JobProcessWebhook, TenantID: &tenantID,
			Payload: jobs.MustJSON(map[string]any{"webhook_id": w.ID}), UniqueKey: "webhook:" + w.ID.String()}); err != nil {
			s.d.Log.Error("payments: could not queue webhook retry", "tenant_id", tenantID, "webhook_id", w.ID, "err", err)
		}
	case perr != nil:
		status, result, errMsg = "failed", "failed", apperr.From(perr).Code
		s.d.Log.Warn("payments: webhook processing failed", "tenant_id", tenantID, "provider", provider, "type", ev.Type,
			"code", apperr.From(perr).Code)
	case status == hookIgnored:
		result = hookIgnored
	}
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return finishWebhookEvent(ctx, tx, w.ID, status, errMsg, attemptID, s.now())
	}); err != nil {
		return "", err
	}
	inc(s.met.webhooks, provider, result)
	if perr != nil && !payment.IsRetryable(perr) && apperr.From(perr).Kind == apperr.KindInternal {
		return "", perr // our own failure: let the provider retry
	}
	return result, nil
}

// process acts on one event and returns the webhook row status ("processed" | "ignored").
func (s *service) process(ctx context.Context, tenantID uuid.UUID, client payment.Provider, ev payment.Event, w WebhookEvent) (string, *uuid.UUID, error) {
	if ev.Owner != "" && ev.Owner != payment.OwnerPayments {
		return hookIgnored, nil, nil // billing's object (routing hint only)
	}
	switch ev.Type {
	case payment.EventCheckoutCompleted, payment.EventPaymentAuthorised, payment.EventPaymentSucceeded, payment.EventPaymentFailed,
		payment.EventPaymentExpired, payment.EventPaymentVoided, payment.EventPaymentRefunded:
		a, ok, err := s.attemptByRefs(ctx, tenantID, w.Provider, ev.AttemptID, ev.PaymentID)
		if err != nil || !ok {
			return hookIgnored, nil, err
		}
		if ev.Account != "" && !s.accountMatches(ctx, tenantID, a.Provider, ev.Account) {
			return hookIgnored, nil, nil // a connected account other than the tenant's: never trust it
		}
		var out Attempt
		if ev.NextStep == payment.NextStepCapture {
			out, err = s.captureApproved(ctx, tenantID, a)
		} else {
			out, err = s.syncAttemptWith(ctx, tenantID, a, client)
		}
		if errors.Is(err, contracts.ErrAmountMismatch) && out.held() {
			// the record disagrees and the attempt is held for review (holdForReview, BUG-1006): the hold is what ops
			// reviews, so the event is processed. Recorded as failed it degraded health for good, past the review that
			// closed the attempt (a replay pulls the same disagreeing record). A record no attempt holds still fails.
			err = nil
		}
		return hookProcessed, &a.ID, err
	case payment.EventDisputeOpened, payment.EventDisputeClosed:
		if !ev.Verified {
			return hookIgnored, nil, nil // disputes only from verified (signed) events
		}
		a, ok, err := s.attemptByRefs(ctx, tenantID, w.Provider, ev.AttemptID, ev.PaymentID)
		if err != nil || !ok {
			return hookIgnored, nil, err
		}
		if ev.Account != "" && !s.accountMatches(ctx, tenantID, a.Provider, ev.Account) {
			return hookIgnored, nil, nil
		}
		return hookProcessed, &a.ID, s.applyDispute(ctx, tenantID, a.ID, ev)
	case payment.EventAccountUpdated:
		if ev.Verified && ev.AccountState != nil {
			return hookProcessed, nil, s.applyAccountState(ctx, tenantID, w.Provider, *ev.AccountState)
		}
		_, err := s.RefreshStripe(ctx, tenantID)
		return hookProcessed, nil, err
	case payment.EventPayoutPaid:
		_, err := s.syncSettlements(ctx, tenantID, w.Provider, nil)
		return hookProcessed, nil, err
	}
	return hookIgnored, nil, nil
}

// syncAttemptWith pulls with a given client (the hook already built it from today's settings), unless the attempt was
// made on another API of the provider (bKash: BUG-0501 review), which syncAttempt's own client speaks.
func (s *service) syncAttemptWith(ctx context.Context, tenantID uuid.UUID, a Attempt, client payment.Provider) (Attempt, error) {
	if client == nil || a.ProviderRef == "" || !speaksAPI(client, a) {
		return s.syncAttempt(ctx, tenantID, a)
	}
	remote, err := client.Retrieve(ctx, a.ProviderRef)
	if err != nil {
		inc(s.met.errors, a.Provider, "retrieve")
		s.noteSyncFailure(ctx, tenantID, a.ID)
		return a, err
	}
	return s.applyRemote(ctx, tenantID, a.ID, remote)
}

func (s *service) attemptByRefs(ctx context.Context, tenantID uuid.UUID, provider string, refs ...string) (Attempt, bool, error) {
	var a Attempt
	var ok bool
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		a, ok, err = getAttemptByProviderRef(ctx, tx, provider, refs...)
		return err
	})
	return a, ok, err
}

// accountMatches checks a Connect event's account against the tenant's own connected account.
func (s *service) accountMatches(ctx context.Context, tenantID uuid.UUID, provider, account string) bool {
	if s.d.Integr.Simulated() {
		return true
	}
	var acct ProviderAccount
	var ok bool
	_ = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		acct, ok, err = getAccount(ctx, tx, provider, false)
		return err
	})
	return ok && acct.ExternalAccountID == account
}

// replayWebhook re-processes a recorded event by pulling its object again (the raw body is never stored).
func (s *service) replayWebhook(ctx context.Context, tenantID uuid.UUID, w WebhookEvent) (string, error) {
	ev := payment.Event{ID: w.EventID, Type: w.Type, ProviderType: w.ProviderType, Provider: w.Provider, Verified: false,
		Account: w.Account, AttemptID: w.ObjectRef, PaymentID: w.ObjectRef}
	if w.Type == payment.EventPaymentAuthorised && !w.Verified {
		ev.NextStep = payment.NextStepCapture
	}
	var status string
	var attemptID *uuid.UUID
	var err error
	switch w.Type {
	case payment.EventDisputeOpened, payment.EventDisputeClosed:
		// the dispute row was recorded from the verified event; re-pull the attempt's money state
		var a Attempt
		var ok bool
		if w.AttemptID != nil {
			a, err = s.GetAttempt(ctx, tenantID, *w.AttemptID)
			ok = err == nil
		}
		status = hookIgnored
		if ok {
			_, err = s.syncAttempt(ctx, tenantID, a)
			status, attemptID = hookProcessed, &a.ID
		}
	case payment.EventAccountUpdated:
		_, err = s.RefreshStripe(ctx, tenantID)
		status = hookProcessed
	default:
		status, attemptID, err = s.process(ctx, tenantID, nil, ev, w)
	}
	st, msg := status, ""
	if err != nil {
		st, msg = "failed", apperr.From(err).Code
	}
	if ferr := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return finishWebhookEvent(ctx, tx, w.ID, st, msg, attemptID, s.now())
	}); ferr != nil {
		return "", ferr
	}
	return st, err
}

func (s *service) runProcessWebhook(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(apperr.BadRequest("invalid_payload", "tenant required"))
	}
	var p struct {
		WebhookID uuid.UUID `json:"webhook_id"`
	}
	if err := j.Decode(&p); err != nil || p.WebhookID == uuid.Nil {
		return jobs.Permanent(apperr.BadRequest("invalid_payload", "webhook_id required"))
	}
	w, err := db.TenantRead(ctx, s.d.DB, *j.TenantID, func(tx pgx.Tx) (WebhookEvent, error) {
		return getWebhookEvent(ctx, tx, p.WebhookID)
	})
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if w.Status == "processed" || w.Status == hookIgnored {
		return nil
	}
	_, err = s.replayWebhook(ctx, *j.TenantID, w)
	if err != nil && payment.IsRetryable(err) {
		return jobs.RetryAfter(err, 30*time.Second)
	}
	return err
}

// --- disputes -------------------------------------------------------------------------------------------------------

// applyDispute records a dispute from a VERIFIED event and moves the attempt: opened → disputed; closed won →
// back to its paid status; lost → the disputed amount is gone (dispute_lost), refunded when nothing remains.
func (s *service) applyDispute(ctx context.Context, tenantID, attemptID uuid.UUID, ev payment.Event) error {
	if ev.DisputeID == "" {
		return apperr.BadRequest("invalid_payload", "dispute id missing")
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		a, err := getAttempt(ctx, tx, attemptID, true)
		if err != nil {
			return err
		}
		now := s.now()
		d, found, err := getDisputeByProviderID(ctx, tx, a.Provider, ev.DisputeID)
		if err != nil {
			return err
		}
		if !found {
			amt := a.AmountRefundable
			if ev.Amount != nil && strings.EqualFold(ev.Amount.Currency, a.Amount.Currency) && ev.Amount.Minor > 0 && ev.Amount.Minor <= a.AmountRefundable.Minor {
				amt = money.New(ev.Amount.Minor, a.Amount.Currency)
			}
			opened := ev.CreatedAt
			if opened.IsZero() {
				opened = now
			}
			d = Dispute{ID: newID(), AttemptID: a.ID, Provider: a.Provider, ProviderDisputeID: truncate(ev.DisputeID, 100), Status: "open",
				Amount: amt, OpenedAt: opened}
		}
		d.ProviderStatus = truncate(ev.Status, 60)
		if r := ev.Metadata["reason"]; r != "" {
			d.Reason = truncate(r, 100)
		}
		var evs []pendingEvent
		wasOpen := found && d.Status == "open"
		switch ev.Type {
		case payment.EventDisputeOpened:
			if !found {
				evs = append(evs, pendingEvent{contracts.EventDisputeOpened, d.ID.String(), nil})
			}
			if paidStatus(a.Status) && a.Status != stDisputed {
				a.Status = stDisputed
			}
		case payment.EventDisputeClosed:
			if d.Status != "open" && found {
				break // already closed (duplicate delivery under another event id)
			}
			outcome := strings.ToLower(ev.Status)
			switch outcome {
			case "won", "lost":
			default:
				outcome = "closed"
			}
			if !found || wasOpen || d.Status == "open" {
				d.Status, d.ClosedAt = outcome, &now
				if outcome == "lost" {
					lost := min(d.Amount.Minor, a.AmountRefundable.Minor)
					a.AmountDisputeLost = money.New(a.AmountDisputeLost.Minor+lost, a.Amount.Currency)
				}
				if a.Status == stDisputed || paidStatus(a.Status) {
					a.Status = statusFromAmounts(&a)
					if a.Status == stRefunded && a.FinishedAt == nil {
						a.FinishedAt = &now
					}
				}
				if !found {
					evs = append(evs, pendingEvent{contracts.EventDisputeOpened, d.ID.String(), nil})
				}
				evs = append(evs, pendingEvent{contracts.EventDisputeClosed, d.ID.String(), nil})
			}
		}
		if err := saveDispute(ctx, tx, tenantID, d, now); err != nil {
			return err
		}
		a.recompute()
		if err := updateAttempt(ctx, tx, &a, now); err != nil {
			return err
		}
		for _, e := range evs {
			outcome := ""
			if d.Status != "open" && e.typ == contracts.EventDisputeClosed {
				outcome = d.Status
			}
			if err := s.publish(ctx, tx, tenantID, e.typ, a.ID.String(), contracts.DisputeEvent{DisputeID: d.ID, AttemptID: a.ID,
				Purpose: a.Purpose, RefType: a.RefType, RefID: a.RefID, Provider: a.Provider, Status: d.Status, Outcome: outcome,
				Reason: d.Reason, Amount: d.Amount}); err != nil {
				return err
			}
		}
		return nil
	})
}

// --- connected accounts ---------------------------------------------------------------------------------------------

// applyAccountState mirrors a connected account's onboarding state (account.updated, status refresh). An account that
// is not the merchant's own full Stripe account (payment.Account.MerchantOwned: a legacy Express or Custom account,
// or one whose configuration Stripe does not report) is never usable: Owletly's view of it has charges off, status
// restricted and last_error account_not_merchant_owned (reason reconnect_required), whatever Stripe says about
// charges — the platform would otherwise carry its losses (D-587, BUG-0565). Connecting again replaces it.
func (s *service) applyAccountState(ctx context.Context, tenantID uuid.UUID, provider string, st payment.Account) error {
	if provider != "stripe" {
		provider = "stripe" // Connect exists only on the international rail today
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, ok, err := getAccount(ctx, tx, provider, true)
		if err != nil {
			return err
		}
		if !ok || (p.ExternalAccountID != "" && st.ID != "" && p.ExternalAccountID != st.ID) {
			return nil // not this tenant's account
		}
		before := p
		now := s.now()
		p.ChargesEnabled, p.PayoutsEnabled, p.DetailsSubmitted = st.ChargesEnabled, st.PayoutsEnabled, st.DetailsSubmitted
		p.Requirements = append([]string{}, st.CurrentlyDue...)
		if st.Country != "" {
			p.Country = st.Country
		}
		if st.DefaultCurrency != "" {
			p.DefaultCurrency = st.DefaultCurrency
		}
		p.LastSyncedAt, p.UpdatedAt, p.LastError = &now, now, ""
		owned := st.MerchantOwned()
		if !owned {
			p.ChargesEnabled, p.PayoutsEnabled, p.LastError = false, false, errNotMerchantOwned
		}
		if p.Status != acctDisabled {
			switch {
			case !owned:
				p.Status = acctRestricted
			case st.ChargesEnabled:
				p.Status = acctActive
			case st.DetailsSubmitted:
				p.Status = acctRestricted
			default:
				p.Status = acctPending
			}
		}
		if p.Status == acctActive && p.ConnectedAt == nil {
			p.ConnectedAt = &now
		}
		if err := upsertAccount(ctx, tx, tenantID, p); err != nil {
			return err
		}
		reason := ""
		if !owned {
			reason = "not the merchant's own full Stripe account (" + orDefault(st.Type, "unknown configuration") + "): connect Stripe again"
			if before.LastError != errNotMerchantOwned {
				if err := s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.provider.account_refused", "payments.provider", provider, nil,
					map[string]any{"external_account_id": p.ExternalAccountID, "type": st.Type, "controller": st.Controller,
						"reason": errNotMerchantOwned})); err != nil {
					return err
				}
			}
		}
		return s.accountTransition(ctx, tx, tenantID, before, p, reason)
	})
}

// accountTransition publishes connected / disconnected when an account starts or stops taking charges.
func (s *service) accountTransition(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, before, after ProviderAccount, reason string) error {
	wasActive, isActive := before.Status == acctActive, after.Status == acctActive
	if wasActive == isActive {
		return nil
	}
	typ := contracts.EventProviderConnected
	action := "payments.provider.connected"
	if !isActive {
		typ, action = contracts.EventProviderDisconnect, "payments.provider.disconnected"
	}
	payload := contracts.ProviderEvent{Provider: after.Provider, Mode: after.Mode, Status: after.Status, ExternalAccountID: after.ExternalAccountID, Reason: reason}
	if err := s.d.Audit.Record(ctx, tx, auditEntry(tenantID, action, "payments.provider", after.Provider, nil, payload)); err != nil {
		return err
	}
	return s.publish(ctx, tx, tenantID, typ, after.Provider, payload)
}

func capabilitiesJSON(c payment.Capabilities) json.RawMessage {
	b, _ := json.Marshal(c)
	return b
}
