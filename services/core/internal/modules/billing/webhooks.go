package billing

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Webhooks (security.md §4, ADR-0021, D-057):
//
//   - POST /hooks/billing/stripe: Stripe-Signature verified by the adapter with billing's OWN endpoint secret
//     (stripe.webhook_secret) BEFORE anything is parsed; forged, expired or replayed bodies are 401 and change
//     nothing. The event only routes: subscription state is pulled (RetrieveSubscription) and mirrored; an
//     invoice.payment_action_required pulls the invoice (RetrieveInvoice) before its hosted page reaches the owner
//     (actionrequired.go, 2026-12-03).
//   - GET|POST /hooks/billing/bkash?t=<return token>&paymentID=&status=: an unsigned hint; the attempt is pulled
//     (bKash query / execute) and must belong to the token's invoice.
//   - GET|POST /hooks/billing/nagad?t=<return token>&payment_ref_id=&status=: Nagad's unsigned callback, a hint
//     like bKash's: the payment is pulled (Nagad verify) on the Nagad provider and must belong to the token's
//     invoice (added 2026-12-02 with the team's Nagad merchant account).
//   - POST /hooks/billing/simulator: the payment simulators' signed deliveries (X-Owletly-Signature), simulator
//     mode only.
//
// Verified events are recorded in billing.webhook_events under the provider's event id (unique): a replay is
// acknowledged as a duplicate and changes nothing. Every state change is also idempotent on its own.

// Webhook outcomes.
const (
	outcomeDuplicate = "duplicate"
	outcomeForeign   = "foreign" // another owner, a connected account, or no routing hint
)

// simulatorNames are the simulator instances billing accepts deliveries from (the hub creates one per name, so
// arbitrary names are refused rather than instantiated).
var simulatorNames = []string{ikit.SimulatorName, payment.NameBkash, payment.NameNagad, payment.NameStripe}

// processEvent routes one parsed provider event. It returns the outcome (ignored, duplicate, mirrored, paid,
// ...). Errors are transient (the provider should retry).
func (s *service) processEvent(ctx context.Context, cfg Settings, p payment.Provider, ev payment.Event) (string, error) {
	tenantID := ev.TenantID
	if ev.Account != "" || (ev.Owner != "" && ev.Owner != payment.OwnerBilling) || tenantID == uuid.Nil {
		return outcomeForeign, nil
	}
	if ev.Type == payment.EventIgnored {
		return resultIgnored, nil
	}
	if ev.ID != "" {
		seen := false
		if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			var err error
			seen, err = s.st.webhookSeen(ctx, tx, p.Name(), ev.ID)
			return err
		}); err != nil {
			return "", err
		}
		if seen {
			return outcomeDuplicate, nil
		}
	}
	if _, err := s.read(ctx, tenantID); err != nil {
		if apperr.IsNotFound(err) {
			return outcomeForeign, nil // no subscription: nothing of ours
		}
		return "", err
	}
	outcome, err := s.route(ctx, cfg, p, ev)
	if err != nil {
		return "", err
	}
	if ev.ID != "" {
		if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			_, err := s.st.recordWebhook(ctx, tx, tenantID, p.Name(), ev.ID, orStr(ev.ProviderType, ev.Type), outcome, s.now())
			return err
		}); err != nil {
			return "", err
		}
	}
	return outcome, nil
}

func (s *service) route(ctx context.Context, cfg Settings, p payment.Provider, ev payment.Event) (string, error) {
	tid := ev.TenantID
	switch ev.Type {
	case payment.EventCheckoutCompleted:
		if ev.SubscriptionID != "" || ev.Metadata[payment.MetaPurpose] == payment.PurposeSubscription {
			return s.verifyCheckout(ctx, cfg, tid, ev.AttemptID)
		}
		return s.invoiceEvent(ctx, tid, p.Name(), ev)
	case payment.EventPaymentAuthorised, payment.EventPaymentSucceeded, payment.EventPaymentFailed, payment.EventPaymentExpired,
		payment.EventPaymentVoided:
		return s.invoiceEvent(ctx, tid, p.Name(), ev)
	case payment.EventSubscriptionCreated, payment.EventSubscriptionUpdated, payment.EventSubscriptionDeleted:
		if ev.SubscriptionID == "" {
			return resultIgnored, nil
		}
		ps, err := p.RetrieveSubscription(ctx, ev.SubscriptionID) // pull the authoritative, latest state
		if err != nil {
			if !apperr.IsNotFound(err) || ev.Subscription == nil || !ev.Verified {
				return "", err
			}
			ps = *ev.Subscription
		}
		return s.mirror(ctx, cfg, tid, ps, "provider")
	case payment.EventInvoicePaid, payment.EventInvoicePaymentFailed:
		// a pending Bangladesh card contingency checkout is adopted first: its first invoice may arrive before the
		// subscription events (contingency.go)
		if err := s.adoptPendingCard(ctx, cfg, p, tid, ev); err != nil {
			return "", err
		}
		return s.mirrorInvoice(ctx, cfg, tid, p.Name(), ev)
	case payment.EventInvoiceActionRequired: // a renewal waiting for the owner's 3-D Secure confirmation (BUG-0567)
		if err := s.adoptPendingCard(ctx, cfg, p, tid, ev); err != nil {
			return "", err
		}
		return s.invoiceActionRequired(ctx, cfg, tid, p, ev)
	}
	return resultIgnored, nil
}

// invoiceEvent pulls the invoice payment an event of provider names (reference = invoice id).
func (s *service) invoiceEvent(ctx context.Context, tenantID uuid.UUID, provider string, ev payment.Event) (string, error) {
	invID, err := uuid.Parse(ev.Reference)
	if err != nil {
		return resultIgnored, nil
	}
	res, err := s.verifyInvoicePayment(ctx, tenantID, invID, provider, orStr(ev.AttemptID, ev.PaymentID), ev.NextStep == payment.NextStepCapture)
	if apperr.IsNotFound(err) {
		return resultIgnored, nil
	}
	return res, err
}

// webhook verifies and processes one delivery for provider name.
func (s *service) webhook(ctx context.Context, name string, in payment.WebhookInput) (string, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return "", err
	}
	p, err := s.provider(ctx, cfg, name)
	if err != nil {
		return "", err
	}
	ev, err := p.ParseWebhook(in) // signature verified before parsing
	if err != nil {
		inc(s.met.webhooks, name, "rejected")
		return "", err
	}
	out, err := s.processEvent(ctx, cfg, p, ev)
	if err != nil {
		inc(s.met.webhooks, name, "error")
		return "", err
	}
	inc(s.met.webhooks, name, out)
	return out, nil
}

// simulatorWebhook handles POST /hooks/billing/simulator (simulator mode only).
func (s *service) simulatorWebhook(ctx context.Context, name string, in payment.WebhookInput) (string, error) {
	if !s.d.Integr.Simulated() || !slices.Contains(simulatorNames, name) {
		return "", apperr.NotFound("simulator", name)
	}
	return s.webhook(ctx, name, in)
}

// bkashHint handles /hooks/billing/bkash: the token says which tenant and invoice; the hint's paymentID is
// pulled (and executed when approved) and must belong to that invoice.
func (s *service) bkashHint(ctx context.Context, token string, q url.Values) (string, error) {
	return s.walletHint(ctx, payment.NameBkash, token, q)
}

// nagadHint handles /hooks/billing/nagad: like bkashHint for Nagad's unsigned callback (?payment_ref_id=&status=):
// whatever the status says, the payment is pulled (Nagad verify) and must belong to the token's invoice (D-057).
func (s *service) nagadHint(ctx context.Context, token string, q url.Values) (string, error) {
	return s.walletHint(ctx, payment.NameNagad, token, q)
}

// walletHint turns an unsigned wallet callback into a pull of the named attempt on provider name.
func (s *service) walletHint(ctx context.Context, name, token string, q url.Values) (string, error) {
	c, err := parseLink(s.d.Config.LinkSecrets(), token, tokenReturn, s.now())
	if err != nil || c.G != targetInvoice {
		return "", errBadLink
	}
	cfg, err := s.settings(ctx)
	if err != nil {
		return "", err
	}
	p, err := s.provider(ctx, cfg, name)
	if err != nil {
		return "", err
	}
	ev, err := p.ParseWebhook(payment.WebhookInput{Query: q})
	if err != nil {
		return "", err
	}
	res, err := s.verifyInvoicePayment(ctx, c.T, c.I, name, orStr(ev.AttemptID, ev.PaymentID), ev.NextStep == payment.NextStepCapture)
	if err == nil {
		inc(s.met.webhooks, name, res)
	}
	return res, err
}

// --- public links --------------------------------------------------------------------------------------------------

// payLink handles GET /public/v1/billing/pay/{token}[?provider=bkash|nagad]: it opens (or reuses) a provider
// attempt with the payer's chosen provider (none: the invoice's last one, else the rail's default) and returns the
// URL to send the payer to — the provider page, or the console when there is nothing to pay. It deliberately
// works for a suspended workspace (the guard's tenant_suspended check is not applied): paying is how a
// billing suspension ends. Kill switches still apply.
func (s *service) payLink(ctx context.Context, token, provider string) (string, error) {
	c, err := parseLink(s.d.Config.LinkSecrets(), token, tokenPay, s.now())
	if err != nil {
		return "", err
	}
	cfg, err := s.settings(ctx)
	if err != nil {
		return "", err
	}
	res, err := s.payInvoice(ctx, c.T, c.I, provider)
	if err != nil {
		e := apperr.From(err)
		if e.Kind == apperr.KindConflict || e.Kind == apperr.KindNotFound {
			return consoleURL(cfg, map[string]string{"invoice": c.I.String(), "result": "closed"}), nil
		}
		return "", err
	}
	if res.NextAction.Type == NextRedirect {
		return res.NextAction.URL, nil
	}
	return consoleURL(cfg, map[string]string{"invoice": c.I.String(), "result": resultPaid}), nil
}

// returnFrom handles GET /public/v1/billing/return/{token}: the provider sent the payer back. Nothing in the
// query is trusted: the attempt (or checkout session) is pulled from the provider, then the payer is sent to
// the console billing page with the verified result.
func (s *service) returnFrom(ctx context.Context, token string, q url.Values) (string, error) {
	c, err := parseLink(s.d.Config.LinkSecrets(), token, tokenReturn, s.now())
	if err != nil {
		return "", err
	}
	cfg, err := s.settings(ctx)
	if err != nil {
		return "", err
	}
	params := map[string]string{}
	var res string
	switch c.G {
	case targetInvoice:
		params["invoice"] = c.I.String()
		// the token names the provider the attempt was opened with (c.R; "" on links issued before 2026-12-02). bKash
		// appends ?paymentID=&status=success|failure|cancel to its callback (unsigned: only a hint to execute); Nagad
		// ?payment_ref_id=&status=Success|Aborted (unsigned: only a hint to verify)
		approved := q.Get("paymentID") != "" && strings.EqualFold(q.Get("status"), "success")
		res, err = s.verifyInvoicePayment(ctx, c.T, c.I, c.R, orStr(q.Get("paymentID"), orStr(q.Get("payment_ref_id"), q.Get("session_id"))), approved)
	case targetSubscription:
		if q.Get("cancelled") != "" || q.Get("session_id") == "" {
			res = resultCancelled
		} else {
			res, err = s.verifyCheckout(ctx, cfg, c.T, q.Get("session_id"))
		}
	default:
		return "", errBadLink
	}
	if err != nil {
		s.d.Log.Warn("billing: return verification failed", "tenant_id", c.T, "err", err)
		res = resultPending // the webhook (or the next return) settles it
	}
	params["result"] = res
	return consoleURL(cfg, params), nil
}
