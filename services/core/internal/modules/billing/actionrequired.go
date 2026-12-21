package billing

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Renewals that wait for the customer (BUG-0567, 2026-12-03; stripe-bd-cardholders.md §5).
//
// A provider-collected renewal (Stripe Billing, off-session) whose card issuer asks the cardholder to authenticate
// (3-D Secure) does not fail for a bad card: Stripe sends invoice.payment_action_required (and invoice.payment_failed)
// with the PaymentIntent in requires_action, and the invoice stays open until the customer confirms the payment on
// Stripe's hosted invoice page. Billing marks the mirrored invoice as needing the owner's action, keeps the hosted
// page as its action link and shows it everywhere the owner looks: the invoice (action_required, action_url), the
// banner, POST …/pay (redirects there), the notice and every dunning reminder. The dunning clock itself is the one
// invoice.payment_failed starts; the link only tells the owner how to stop it. Likely more frequent for Bangladeshi
// cards on the dormant card contingency rail (D-586).
//
// Verify before trust (D-057): the event is signature-verified, and the invoice is pulled from the provider
// (payment.InvoiceRetriever) before its link is stored; only the pulled state and link are used (the event's own data
// only when the provider no longer knows the invoice). The link must be an absolute https URL (http only in simulator
// mode) and, in live mode on Stripe, on stripe.com.

const failureAuthRequired = "authentication_required"

// confirmText is the owner-facing sentence for an invoice whose card payment waits for the owner's confirmation.
func confirmText(inv Invoice, link string) string {
	s := fmt.Sprintf("Your bank needs you to confirm the card payment for invoice %s (%s) — a security check (3-D Secure), "+
		"not a declined card.", inv.Number, inv.Amount().Format())
	if link == "" {
		return s + " Open the invoice in Owletly's billing page to confirm it."
	}
	return s + " Confirm it on Stripe's secure page: " + link
}

// validActionURL accepts a provider's hosted invoice page: absolute, no credentials, https (http only from the
// simulator), and on stripe.com for live Stripe.
func validActionURL(raw string, p payment.Provider) bool {
	if raw == "" || len(raw) > 2000 || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Opaque != "" {
		return false
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && p.Mode() == payment.ModeSimulator:
	default:
		return false
	}
	if p.Name() == payment.NameStripe && p.Mode() == payment.ModeLive {
		h := strings.ToLower(u.Hostname())
		return h == "stripe.com" || strings.HasSuffix(h, ".stripe.com")
	}
	return true
}

// invoiceActionRequired handles a verified invoice.payment_action_required: the provider-collected renewal waits for
// the owner to confirm the card payment.
func (s *service) invoiceActionRequired(ctx context.Context, cfg Settings, tenantID uuid.UUID, p payment.Provider, ev payment.Event) (string, error) {
	if ev.InvoiceID == "" || ev.Amount == nil {
		return resultIgnored, nil
	}
	link, waits := ev.HostedURL, ev.Verified
	if r, ok := payment.AsInvoiceRetriever(p); ok {
		pi, err := r.RetrieveInvoice(ctx, ev.InvoiceID)
		switch {
		case err == nil:
			if ev.CustomerID != "" && pi.CustomerID != "" && pi.CustomerID != ev.CustomerID {
				return resultIgnored, nil // the event names another customer's invoice: never trust it
			}
			link, waits = pi.HostedURL, pi.Status == "open" && pi.ActionRequired
		case apperr.IsNotFound(err) && ev.Verified:
			// the provider no longer has it: keep the verified event's own data
		default:
			return "", err // transient: the provider retries the delivery
		}
	}
	if !waits {
		return "not_waiting", nil // confirmed, paid or voided meanwhile: invoice.paid / the subscription events mirror it
	}
	if !validActionURL(link, p) {
		s.d.Log.Warn("billing: refusing a provider invoice action link", "tenant_id", tenantID, "provider", p.Name(),
			"provider_invoice", ev.InvoiceID)
		return resultIgnored, nil
	}
	provider := p.Name()
	outcome := DunActionRequired
	err := s.transition(ctx, tenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if !ownsProviderInvoice(prev, ev) {
			outcome = resultIgnored
			return nil
		}
		if ev.SubscriptionID != "" && prev.ProviderSubscriptionID != "" && ev.SubscriptionID != prev.ProviderSubscriptionID {
			outcome = resultIgnored // the last invoice of a replaced subscription: not this subscription's debt
			return nil
		}
		inv, err := s.mirroredInvoice(t, cfg, prev, provider, ev)
		if err != nil {
			return err
		}
		if inv.Status != InvoiceOpen {
			outcome = "unchanged"
			return nil
		}
		id := inv.ID
		first := inv.ActionRequiredAt == nil
		if !first && inv.ActionURL == link {
			outcome = "unchanged"
		} else {
			if first {
				now := t.now
				inv.ActionRequiredAt = &now
			}
			inv.ActionURL = link
			if err := s.st.updateInvoice(t.ctx, t.tx, inv, t.now); err != nil {
				return err
			}
			if err := t.audit("billing.invoice.action_required", "billing.invoice", inv.ID.String(), nil,
				map[string]any{"number": inv.Number, "provider": provider, "provider_invoice": ev.InvoiceID, "action_url": link}); err != nil {
				return err
			}
		}
		if _, err := t.dunning(prev, &id, DunActionRequired, 0, map[string]any{"provider_invoice": ev.InvoiceID, "provider": provider},
			"action_required:"+ev.InvoiceID+":"+ev.ID); err != nil {
			return err
		}
		// one notice per invoice (the provider may ask again on each retry; the reminders repeat the link)
		return t.notify("payment_action_required", SeverityWarning, "Confirm your card payment", confirmText(inv, link), &id,
			"payment_action_required:"+inv.ID.String())
	})
	return outcome, err
}
