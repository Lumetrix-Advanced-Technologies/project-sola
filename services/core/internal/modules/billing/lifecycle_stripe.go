package billing

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// --- Stripe (provider_managed) -------------------------------------------------------------------------------------

// ensureCustomer creates the workspace's customer on the team's Stripe account once (meta: extra customer metadata,
// e.g. the card contingency's marker). An existing customer gets the current legal line when the issuer setting changed
// since it was last sent (refreshLegalFooter, beta E15), so the invoice this checkout leads to prints it.
func (s *service) ensureCustomer(ctx context.Context, cfg Settings, sub Subscription, p payment.Provider, meta map[string]string) (Subscription, error) {
	if sub.ProviderCustomerID != "" {
		return s.refreshLegalFooter(ctx, cfg, sub, p)
	}
	prof, err := s.profile(ctx, sub.TenantID)
	if err != nil {
		return Subscription{}, err
	}
	email := ""
	if ws, err := s.workspace(); err == nil {
		if owners, err := ws.Owners(ctx, sub.TenantID); err == nil && len(owners) > 0 {
			email = owners[0].Email // receipts go to the oldest owner (the merchant's business contact)
		}
	}
	key, err := payment.IdempotencyKey(sub.TenantID, payment.PurposeCustomer, sub.TenantID.String(), 1, "")
	if err != nil {
		return Subscription{}, err
	}
	footer := cfg.legalFooter()
	c, err := p.CreateCustomer(ctx, payment.CustomerRequest{IdempotencyKey: key, TenantID: sub.TenantID,
		Reference: sub.TenantID.String(), Name: prof.Name, Email: email, Metadata: meta, InvoiceFooter: footer})
	if err != nil {
		return Subscription{}, err
	}
	var out Subscription
	err = s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if prev.ProviderCustomerID != "" {
			out = prev
			return nil
		}
		next := prev
		next.ProviderCustomerID, next.ProviderInvoiceFooter = c.ID, footer
		out, err = t.save(prev, next)
		return err
	})
	return out, err
}

// remainingDays rounds the time until t up to whole days (0 when t is not in the future).
func remainingDays(now, t time.Time) int {
	d := t.Sub(now)
	if d <= 0 {
		return 0
	}
	return int((d + 24*time.Hour - 1) / (24 * time.Hour))
}

func (s *service) stripeChoose(ctx context.Context, cfg Settings, sub Subscription, plan Plan, price PlanPrice) (CheckoutResult, error) {
	p, err := s.provider(ctx, cfg, sub.Rail)
	if err != nil {
		return CheckoutResult{}, err
	}
	if !p.Capabilities().Recurring {
		return CheckoutResult{}, apperr.Unprocessable("recurring_not_supported", "the billing provider cannot run subscriptions")
	}
	hasProviderSub := sub.ProviderSubscriptionID != "" && sub.Status != StatusCancelled
	if hasProviderSub && plan.Code == sub.PlanCode {
		if sub.CancelAtPeriodEnd {
			return s.resume(ctx, sub.TenantID)
		}
		return s.result(ctx, sub, nil, NextAction{Type: NextNone}, false)
	}
	if price.AmountMinor == 0 {
		if hasProviderSub {
			return s.cancel(ctx, sub.TenantID)
		}
		return s.switchFree(ctx, cfg, sub, plan, "plan_change")
	}
	// a Bangladeshi workspace on the card rail: new card purchases and plan changes only while the contingency is
	// offered (switch on, counsel gate passed); its running card subscription is not touched
	if sub.Contingency != "" {
		prof, err := s.profile(ctx, sub.TenantID)
		if err != nil {
			return CheckoutResult{}, err
		}
		if st := s.cardState(ctx, cfg, sub.TenantID, prof.Pack); !st.Offered {
			reason := cardReasonOff
			if st.Switch && st.Gate.Blocked {
				reason = cardReasonCounsel
			}
			return CheckoutResult{}, errCardOff(reason)
		}
	}
	dec, err := s.checkoutDecision(ctx, cfg, sub.TenantID, sub.Rail, sub.Currency, sub.Contingency != "")
	if err != nil {
		return CheckoutResult{}, err
	}
	if err := strictCheckout(&dec, price.AmountMinor, sub.Currency); err != nil {
		return CheckoutResult{}, err
	}
	if sub, err = s.ensureCustomer(ctx, cfg, sub, p, nil); err != nil {
		return CheckoutResult{}, err
	}
	var taxRates []string
	if id, err := s.providerTaxRate(ctx, p, sub.TenantID, dec); err != nil {
		return CheckoutResult{}, err
	} else if id != "" {
		taxRates = []string{id}
	}
	trial := 0
	switch {
	case hasProviderSub:
		trial = remainingDays(s.now(), sub.CurrentPeriodEnd) // the new plan bills from the end of the paid period
	case sub.Status == StatusTrialing && sub.TrialEnd != nil:
		trial = remainingDays(s.now(), *sub.TrialEnd) // keep the rest of the Owletly trial
	}
	meta := map[string]string{"owletly_plan": plan.Code}
	if hasProviderSub {
		meta["owletly_replaces"] = sub.ProviderSubscriptionID
	}
	if sub.Contingency != "" {
		meta[metaContingency], meta[metaCountry] = sub.Contingency, countrypack.CodeBD
	}
	url, err := s.openSubscriptionCheckout(ctx, cfg, sub, p, payment.Price{Code: plan.Code, Name: plan.Name,
		Amount: price.amount(sub.Currency), Interval: price.Interval, IntervalCount: 1}, plan.Code, trial, meta, taxRates)
	if err != nil {
		return CheckoutResult{}, err
	}
	return s.result(ctx, sub, nil, NextAction{Type: NextRedirect, URL: url}, false)
}

// openSubscriptionCheckout returns the URL of a Stripe subscription checkout for price. The open checkout of the same
// selection (key) and amount is REUSED while the provider still shows it open, so a second click or a second tab never
// creates a second paid subscription (BUG-0571); otherwise a new one is created with a new reference (the latest
// reference is the one billing adopts) and remembered on the subscription.
func (s *service) openSubscriptionCheckout(ctx context.Context, cfg Settings, sub Subscription, p payment.Provider, price payment.Price,
	key string, trial int, meta map[string]string, taxRates []string) (string, error) {
	now := s.now()
	if sub.CheckoutSessionID != "" && sub.CheckoutURL != "" && sub.CheckoutPlanCode == key && sub.CheckoutAmountMinor == price.Amount.Minor &&
		sub.CheckoutExpiresAt != nil && sub.CheckoutExpiresAt.After(now.Add(time.Minute)) {
		if a, err := p.Retrieve(ctx, sub.CheckoutSessionID); err == nil && a.SubscriptionID == "" &&
			(a.Status == payment.StatusRequiresAction || a.Status == payment.StatusCreated) {
			return sub.CheckoutURL, nil
		}
	}
	ref := "chk_" + strings.ReplaceAll(uuid.New().String(), "-", "")
	err := s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		next := prev
		next.CheckoutRef, next.CheckoutPlanCode = ref, key
		next.CheckoutSessionID, next.CheckoutURL, next.CheckoutExpiresAt, next.CheckoutAmountMinor = "", "", nil, 0
		_, err = t.save(prev, next)
		return err
	})
	if err != nil {
		return "", err
	}
	idem, err := payment.IdempotencyKey(sub.TenantID, payment.PurposeSubscription, ref, 1, "")
	if err != nil {
		return "", err
	}
	ret := s.returnURL(cfg, sub.TenantID, targetSubscription, sub.ID, ref)
	a, err := p.CreateSubscriptionCheckout(ctx, payment.SubscriptionCheckoutRequest{IdempotencyKey: idem, TenantID: sub.TenantID,
		Owner: payment.OwnerBilling, Reference: ref, CustomerID: sub.ProviderCustomerID, Price: price,
		TrialDays: trial, SuccessURL: ret + "?session_id={CHECKOUT_SESSION_ID}", CancelURL: ret + "?cancelled=1", Metadata: meta,
		TaxRateIDs: taxRates, BillingAddressRequired: sub.Contingency != "" || meta[metaContingency] != ""})
	if err != nil {
		return "", err
	}
	if a.NextAction.URL != "" && a.ExpiresAt != nil && validCheckoutURL(a.NextAction.URL) {
		err = s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
			prev, err := t.sub()
			if err != nil || prev.CheckoutRef != ref {
				return err // a newer checkout was opened meanwhile
			}
			next := prev
			next.CheckoutSessionID, next.CheckoutURL, next.CheckoutExpiresAt, next.CheckoutAmountMinor = a.ID, a.NextAction.URL, a.ExpiresAt, price.Amount.Minor
			_, err = t.save(prev, next)
			return err
		})
		if err != nil {
			s.d.Log.Warn("billing: remember the open checkout", "tenant_id", sub.TenantID, "err", err)
		}
	}
	return a.NextAction.URL, nil
}

// keyVersion is a subscription row version as an idempotency-key attempt (1..9999): it wraps rather than failing a
// long-lived row, since a provider keeps a key's stored response for a day only.
func keyVersion(v int) int { return (max(v, 1)-1)%9999 + 1 }

// validCheckoutURL fits the subscriptions.checkout_url constraint.
func validCheckoutURL(u string) bool {
	return len(u) <= 2000 && (strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")) && !strings.ContainsAny(u, " \t\n")
}
