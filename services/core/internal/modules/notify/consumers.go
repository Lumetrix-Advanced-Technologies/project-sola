package notify

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/events"
)

// Events notify consumes (the owners of the workspace are told; each subscription is idempotent through the
// message de-duplication keys, so a redelivered event never sends twice).
const (
	evOversell        = contracts.EventConnectOversell
	evSyncFailed      = contracts.EventConnectSyncFailed
	evErrored         = contracts.EventConnectErrored
	evPrivacy         = contracts.EventConnectPrivacy
	evWebhookDisabled = "connect.webhook_endpoint.disabled"
	evInvoiceIssued   = "billing.invoice.issued"
	evPastDue         = "billing.subscription.past_due"
	evSuspended       = "billing.subscription.suspended"
	evPaymentFailed   = "billing.payment.failed"
)

func consumedEvents() []string {
	return []string{evOversell, evSyncFailed, evErrored, evPrivacy, evWebhookDisabled, evInvoiceIssued, evPastDue, evSuspended, evPaymentFailed}
}

func (m *Module) subscriptions() []events.Subscription {
	s := m.svc
	return []events.Subscription{
		{Name: "connect_alerts", Types: []string{evOversell, evSyncFailed, evErrored, evWebhookDisabled}, Handler: s.onConnectAlert},
		{Name: "privacy_confirmations", Types: []string{evPrivacy}, Handler: s.onPrivacy},
		{Name: "billing_reminders", Types: []string{evInvoiceIssued, evPastDue, evSuspended, evPaymentFailed}, Handler: s.onBilling},
	}
}

func (s *service) handlerCtx(ctx context.Context) context.Context {
	return audit.WithActor(ctx, audit.System("notify.events"))
}

func itoa(n int) string { return strconv.Itoa(n) }

func (s *service) onConnectAlert(ctx context.Context, e events.Event) error {
	ctx = s.handlerCtx(ctx)
	switch e.Type {
	case evOversell:
		var p contracts.OversellEvent
		if err := e.Decode(&p); err != nil {
			return nil // malformed: nothing to tell
		}
		_, err := s.notifyMembers(ctx, e.TenantID, nil, TplOversell, map[string]string{"detail": p.Detail,
			"links_paused": itoa(p.LinksPaused), "action_path": "/apps/channels"}, "oversell:"+p.AlertID.String(), e.ID.String())
		return err
	case evSyncFailed:
		var p contracts.SyncFailedEvent
		if err := e.Decode(&p); err != nil {
			return nil
		}
		cfg := s.settings(ctx, e.TenantID)
		// once at the threshold, then once a day per connection while it keeps failing
		if p.Failures < cfg.SyncFailureAlertAfter {
			return nil
		}
		day := clock.DhakaDate(e.OccurredAt)
		_, err := s.notifyMembers(ctx, e.TenantID, nil, TplSyncFailed, map[string]string{"platform": p.Platform, "kind": p.Kind,
			"error_code": p.ErrorCode, "failures": itoa(p.Failures), "action_path": "/apps/channels"},
			"sync_failed:"+p.ConnectionID.String()+":"+day, e.ID.String())
		return err
	case evErrored:
		var p contracts.ConnectionEvent
		if err := e.Decode(&p); err != nil {
			return nil
		}
		name := p.DisplayName
		if name == "" {
			name = p.Platform
		}
		_, err := s.notifyMembers(ctx, e.TenantID, nil, TplConnectionErrored, map[string]string{"platform": p.Platform,
			"display_name": name, "reason": p.Reason, "action_path": "/apps/channels"}, "errored:"+e.ID.String(), e.ID.String())
		return err
	case evWebhookDisabled:
		var p struct {
			EndpointID          string `json:"endpoint_id"`
			Reason              string `json:"reason"`
			ConsecutiveFailures int    `json:"consecutive_failures"`
		}
		if err := e.Decode(&p); err != nil {
			return nil
		}
		_, err := s.notifyMembers(ctx, e.TenantID, nil, TplWebhookDisabled, map[string]string{"reason": p.Reason,
			"failures": itoa(p.ConsecutiveFailures), "action_path": "/developer/webhooks"}, "webhook_disabled:"+e.ID.String(), e.ID.String())
		return err
	}
	return nil
}

func (s *service) onPrivacy(ctx context.Context, e events.Event) error {
	ctx = s.handlerCtx(ctx)
	var p contracts.PrivacyEvent
	if err := e.Decode(&p); err != nil {
		return nil
	}
	_, err := s.notifyMembers(ctx, e.TenantID, nil, TplPrivacyCompleted, map[string]string{"platform": p.Platform, "kind": p.Kind,
		"orders_redacted": itoa(p.OrdersRedacted), "contacts_erased": itoa(p.ContactsErased), "contacts_kept": itoa(p.ContactsKept),
		"request_id": p.RequestID.String(), "action_path": "/apps/channels"}, "privacy:"+p.RequestID.String()+":"+p.Kind, e.ID.String())
	return err
}

// billingPayload is the subset of billing's invoice and subscription payloads notify reads.
type billingPayload struct {
	InvoiceID      string     `json:"invoice_id"`
	SubscriptionID string     `json:"subscription_id"`
	Number         string     `json:"number"`
	Rail           string     `json:"rail"`
	Status         string     `json:"status"`
	Currency       string     `json:"currency"`
	AmountMinor    int64      `json:"amount_minor"`
	DueAt          *time.Time `json:"due_at"`
	FailureCode    string     `json:"failure_code"`
}

func (s *service) onBilling(ctx context.Context, e events.Event) error {
	ctx = s.handlerCtx(ctx)
	var p billingPayload
	if err := e.Decode(&p); err != nil {
		return nil
	}
	amount := ""
	if p.AmountMinor > 0 && p.Currency != "" {
		amount = formatMinor(p.AmountMinor, p.Currency)
	}
	data := map[string]string{"amount": amount, "number": p.Number, "action_path": "/billing"}
	switch e.Type {
	case evInvoiceIssued:
		// a card subscription's invoices are mirrored from Stripe, which sends its own receipts
		if p.Rail == "stripe" || (p.Status != "" && p.Status != "open") || p.Number == "" {
			return nil
		}
		if p.DueAt != nil {
			data["due_date"] = clock.DhakaDate(*p.DueAt)
		}
		_, err := s.notifyMembers(ctx, e.TenantID, nil, TplInvoiceIssued, data, "invoice:"+p.InvoiceID, e.ID.String())
		return err
	case evPastDue:
		_, err := s.notifyMembers(ctx, e.TenantID, nil, TplPastDue, data, fmt.Sprintf("past_due:%s:%s", p.SubscriptionID, clock.DhakaDate(e.OccurredAt)), e.ID.String())
		return err
	case evSuspended:
		_, err := s.notifyMembers(ctx, e.TenantID, nil, TplSuspended, data, "suspended:"+e.ID.String(), e.ID.String())
		return err
	case evPaymentFailed:
		data["reason"] = p.FailureCode
		_, err := s.notifyMembers(ctx, e.TenantID, nil, TplPaymentFailed, data, "payment_failed:"+e.ID.String(), e.ID.String())
		return err
	}
	return nil
}
