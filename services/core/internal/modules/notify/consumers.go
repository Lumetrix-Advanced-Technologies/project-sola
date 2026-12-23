package notify

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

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
	// shield's advance-fee refund clock (Bangladesh: DCOG 2021 ৩.৫.১, ৩.৪.৪; BUG-0503)
	evAdvanceRefundDue     = "shield.advance_fee.refund_due"
	evAdvanceRefundOverdue = "shield.advance_fee.refund_overdue"
)

func consumedEvents() []string {
	return []string{evOversell, evSyncFailed, evErrored, evPrivacy, evWebhookDisabled, evInvoiceIssued, evPastDue, evSuspended, evPaymentFailed,
		evAdvanceRefundDue, evAdvanceRefundOverdue}
}

func (m *Module) subscriptions() []events.Subscription {
	s := m.svc
	return []events.Subscription{
		{Name: "connect_alerts", Types: []string{evOversell, evSyncFailed, evErrored, evWebhookDisabled}, Handler: s.onConnectAlert},
		{Name: "privacy_confirmations", Types: []string{evPrivacy}, Handler: s.onPrivacy},
		{Name: "billing_reminders", Types: []string{evInvoiceIssued, evPastDue, evSuspended, evPaymentFailed}, Handler: s.onBilling},
		{Name: "shield_refunds", Types: []string{evAdvanceRefundDue, evAdvanceRefundOverdue}, Handler: s.onAdvanceRefund},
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
	// DocumentURL / DocumentURLs: the Mushak-6.3 PDF of a Bangladesh invoice (billing E13), English and per language.
	DocumentURL  string            `json:"document_url"`
	DocumentURLs map[string]string `json:"document_urls"`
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
		if p.DocumentURL != "" { // the tax invoice PDF rides in the e-mail as its signed links (billing/mushak.go)
			data["document_url"], data["document_url_bn"] = p.DocumentURL, p.DocumentURLs["bn"]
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

// advanceRefundPayload is the subset of shield's refund_due / refund_overdue payloads notify reads.
type advanceRefundPayload struct {
	AdvanceFeeID string     `json:"advance_fee_id"`
	OrderID      string     `json:"order_id"`
	OrderNumber  string     `json:"order_number"`
	AmountMinor  int64      `json:"amount_minor"`
	Currency     string     `json:"currency"`
	DueAt        *time.Time `json:"due_at"`
	Reason       string     `json:"reason"`
	Automatic    bool       `json:"automatic"`
	FailureCode  string     `json:"failure_code"`
	Provider     string     `json:"provider"`
	// PaymentRefundID: the payments refund that failed or waits for the merchant (shield's refund check).
	PaymentRefundID string `json:"payment_refund_id"`
	// RefundMode: with refund_manual_required, the provider's refund mode (api | manual; since 2026-12-19, BUG-1002).
	RefundMode string `json:"refund_mode"`
}

// refundManualRequired is shield's failure_code for a refund payments handed to the merchant (no refund API, or the
// provider lost the refund's reference): made in the provider's merchant panel, then confirmed under Payments.
const refundManualRequired = "refund_manual_required"

// answerLost tells a refund handed to the merchant by a provider WITH a refund API (refund_mode api): payments asked
// the provider and lost its answer (bKash) or the refund's reference (SSLCommerz), so the provider may have refunded
// the shopper already, and an owner told to "refund it in the panel" could refund twice (BUG-1002). Only a provider
// without a refund API (manual: Nagad) means the refund is still to make; an event without the mode (published before
// 2026-12-19, or payments could not say) counts as lost unless its provider is Nagad, as the console reads it.
func (p advanceRefundPayload) answerLost() bool {
	switch p.RefundMode {
	case "api":
		return true
	case "manual":
		return false
	}
	return !strings.EqualFold(p.Provider, "nagad")
}

// providerLabel is how a payment provider is named to the merchant.
func providerLabel(p string) string {
	switch strings.ToLower(p) {
	case "bkash":
		return "bKash"
	case "nagad":
		return "Nagad"
	case "sslcommerz":
		return "SSLCommerz"
	case "stripe":
		return "Stripe"
	case "": // a paid advance always names its provider
		return "payment provider"
	}
	return clip(p, 30)
}

// onAdvanceRefund tells the owners when an advance must go back to a shopper by hand (refund_due without an automatic
// refund: a late or duplicate payment, automatic refunds turned off, a refund refused for good — at once or after
// payments retried it — or a refund to make in the provider's merchant panel, or to look for there first when the
// provider may have made it, BUG-1002) and, urgently, when its deadline passed
// with the money still held (refund_overdue). One message per advance, deadline and outcome (per payments refund when
// there is one), however often the event is delivered (BUG-0503; also absorbs BUG-0546's repeated refund_due).
func (s *service) onAdvanceRefund(ctx context.Context, e events.Event) error {
	ctx = s.handlerCtx(ctx)
	var p advanceRefundPayload
	if err := e.Decode(&p); err != nil || p.AdvanceFeeID == "" || p.AmountMinor <= 0 {
		return nil
	}
	if e.Type == evAdvanceRefundDue && p.Automatic {
		return nil // Owletly refunds it; the owners hear of it only if that fails
	}
	if e.Type == evAdvanceRefundOverdue && p.DueAt == nil {
		return nil
	}
	data := map[string]string{"amount": formatMinor(p.AmountMinor, p.Currency), "order": clip(p.OrderNumber, 40),
		"reason": clip(p.Reason, 200), "failure": strings.ReplaceAll(clip(p.FailureCode, 60), "_", " "), "action_path": "/shield/orders/" + p.OrderID}
	if _, err := uuid.Parse(p.OrderID); err != nil {
		data["action_path"] = "/shield/verification?tab=advance"
	}
	deadline := "none"
	if p.DueAt != nil {
		prof, _ := s.workspace(ctx, e.TenantID) // the owners' local time (Dhaka when unknown)
		data["due"] = p.DueAt.In(loadTZ(prof.Timezone)).Format("2 Jan 2006, 15:04")
		deadline = strconv.FormatInt(p.DueAt.Unix(), 10)
	}
	tpl, key := TplAdvanceRefundDue, "advance_refund_due:"+p.AdvanceFeeID+":"+deadline
	switch {
	case e.Type == evAdvanceRefundOverdue:
		tpl, key = TplAdvanceRefundOverdue, "advance_refund_overdue:"+p.AdvanceFeeID+":"+deadline
	case p.FailureCode == refundManualRequired:
		data["manual"], data["failure"] = providerLabel(p.Provider), ""
		if p.answerLost() {
			data["lost"] = "1" // look in the panel before refunding (BUG-1002)
		}
		key += ":manual"
	case p.FailureCode != "":
		key += ":refused" // the owners may have heard of this refund before, not that Owletly could not make it
	}
	if e.Type == evAdvanceRefundDue && p.FailureCode != "" && p.PaymentRefundID != "" {
		key += ":" + clip(p.PaymentRefundID, 40) // a later refund (the merchant's retry) that fails again is news again
	}
	_, err := s.notifyMembers(ctx, e.TenantID, nil, tpl, data, key, e.ID.String())
	return err
}
