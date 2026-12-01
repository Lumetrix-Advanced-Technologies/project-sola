package billing

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/sola/core/internal/platform/events"
)

// Event payloads (kb/architecture/event-catalog.md, billing section). They carry ids, plan codes, amounts and
// states only — never a name, email, phone or card detail (no PII).

// SubscriptionEvent is the payload of billing.subscription.*.
type SubscriptionEvent struct {
	SubscriptionID    uuid.UUID  `json:"subscription_id"`
	Plan              string     `json:"plan"`
	PreviousPlan      string     `json:"previous_plan,omitempty"`
	PendingPlan       string     `json:"pending_plan,omitempty"`
	Status            string     `json:"status"`
	PreviousStatus    string     `json:"previous_status,omitempty"`
	Rail              string     `json:"rail"`
	Collection        string     `json:"collection"`
	Currency          string     `json:"currency"`
	AmountMinor       int64      `json:"amount_minor"`
	Interval          string     `json:"interval"`
	CurrentPeriodEnd  time.Time  `json:"current_period_end"`
	TrialEnd          *time.Time `json:"trial_end,omitempty"`
	CancelAtPeriodEnd bool       `json:"cancel_at_period_end"`
	PastDueSince      *time.Time `json:"past_due_since,omitempty"`
	Reason            string     `json:"reason,omitempty"` // machine reason: payment, trial_ended, ops, dunning, provider, ...
}

// InvoiceEvent is the payload of billing.invoice.*.
type InvoiceEvent struct {
	InvoiceID      uuid.UUID  `json:"invoice_id"`
	SubscriptionID uuid.UUID  `json:"subscription_id"`
	Number         string     `json:"number"`
	Kind           string     `json:"kind"`
	Plan           string     `json:"plan"`
	Rail           string     `json:"rail"`
	Status         string     `json:"status"`
	Currency       string     `json:"currency"`
	AmountMinor    int64      `json:"amount_minor"`
	PeriodStart    time.Time  `json:"period_start"`
	PeriodEnd      time.Time  `json:"period_end"`
	DueAt          time.Time  `json:"due_at"`
	PaidAt         *time.Time `json:"paid_at,omitempty"`
	Reason         string     `json:"reason,omitempty"`
}

// PaymentFailedEvent is the payload of billing.payment.failed.
type PaymentFailedEvent struct {
	InvoiceID      *uuid.UUID `json:"invoice_id,omitempty"`
	SubscriptionID uuid.UUID  `json:"subscription_id"`
	Rail           string     `json:"rail"`
	Provider       string     `json:"provider"`
	FailureCode    string     `json:"failure_code,omitempty"`
	Currency       string     `json:"currency,omitempty"`
	AmountMinor    int64      `json:"amount_minor,omitempty"`
}

func publishedEvents() []string {
	return []string{EventSubscriptionStarted, EventSubscriptionUpdated, EventSubscriptionPastDue, EventSubscriptionSuspended,
		EventSubscriptionReactivated, EventSubscriptionCancelled, EventInvoiceIssued, EventInvoicePaid, EventInvoiceVoided,
		EventPaymentFailed}
}

func subEvent(s Subscription, prev *Subscription, reason string) SubscriptionEvent {
	e := SubscriptionEvent{SubscriptionID: s.ID, Plan: s.PlanCode, PendingPlan: s.PendingPlanCode, Status: s.Status,
		Rail: s.Rail, Collection: s.Collection, Currency: s.Currency, AmountMinor: s.AmountMinor, Interval: s.Interval,
		CurrentPeriodEnd: s.CurrentPeriodEnd, TrialEnd: s.TrialEnd, CancelAtPeriodEnd: s.CancelAtPeriodEnd,
		PastDueSince: s.PastDueSince, Reason: reason}
	if prev != nil {
		if prev.PlanCode != s.PlanCode {
			e.PreviousPlan = prev.PlanCode
		}
		if prev.Status != s.Status {
			e.PreviousStatus = prev.Status
		}
	}
	return e
}

func invEvent(i Invoice, reason string) InvoiceEvent {
	return InvoiceEvent{InvoiceID: i.ID, SubscriptionID: i.SubscriptionID, Number: i.Number, Kind: i.Kind, Plan: i.PlanCode,
		Rail: i.Rail, Status: i.Status, Currency: i.Currency, AmountMinor: i.AmountMinor, PeriodStart: i.PeriodStart,
		PeriodEnd: i.PeriodEnd, DueAt: i.DueAt, PaidAt: i.PaidAt, Reason: reason}
}

// publish writes one event to the outbox inside tx.
func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ, subject string, data any) error {
	evt, err := events.New(tenantID, typ, subject, data)
	if err != nil {
		return err
	}
	return s.d.Bus.PublishTx(ctx, tx, evt)
}
