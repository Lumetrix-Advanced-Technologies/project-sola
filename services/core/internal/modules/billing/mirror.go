package billing

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// Mirroring (provider_managed): the provider (Stripe Billing) renews, retries and prorates; billing copies the
// provider's authoritative subscription — pulled with RetrieveSubscription after a VERIFIED webhook, never taken
// from a client redirect — onto its own row. Grace and suspension still follow billing's settings: a provider
// past_due starts the same clock as a owletly_managed unpaid invoice.

// planCodes returns the Owletly plan codes a provider subscription names, the price actually charged first (the
// price's own owletly_plan metadata or lookup key), then the subscription's owletly_plan metadata. BUG-0474: a plan
// switched in the customer portal changes the price but leaves the subscription metadata as it was, so the price wins.
// Owletly's own checkouts and updates never disagree: their inline Stripe prices carry no code (the metadata decides),
// and the simulator's carry the metadata's code.
func planCodes(ps payment.Subscription) []string {
	var out []string
	if ps.Price != nil && ps.Price.Code != "" {
		out = append(out, ps.Price.Code)
	}
	if c := ps.Metadata["owletly_plan"]; c != "" {
		out = append(out, c)
	}
	return out
}

// invoicePlanCodes returns the Owletly plan codes a provider invoice names, in planCodes' order: the prices it charges
// first, then the subscription's owletly_plan metadata as the invoice carries it. BUG-0474: an invoice after a plan
// switched in the customer portal charges the new price while that metadata still names the old plan, and it may
// arrive before the subscription event that moves the workspace to the new plan. The simulator's invoice events carry
// the subscription itself.
func invoicePlanCodes(ev payment.Event) []string {
	out := slices.Clone(ev.PriceCodes)
	if ev.Subscription != nil {
		out = append(out, planCodes(*ev.Subscription)...)
	}
	if c := ev.Metadata["owletly_plan"]; c != "" {
		out = append(out, c)
	}
	return out
}

// planOf returns the plan of a provider subscription: the first of its plan codes that is a plan of cfg (a price code
// that is no plan, such as another product's lookup key, falls back to the metadata); false when none is.
func planOf(cfg Settings, ps payment.Subscription) (Plan, bool) {
	return firstPlan(cfg, planCodes(ps))
}

// firstPlan returns the first of codes that is a plan of cfg; false when none is.
func firstPlan(cfg Settings, codes []string) (Plan, bool) {
	for _, c := range codes {
		if p, ok := cfg.plan(c); ok {
			return p, true
		}
	}
	return Plan{}, false
}

// mirror applies a provider subscription to the tenant's row. It ignores subscriptions of another customer
// (not created for this workspace on the team's account). A verified live subscription for this customer that
// is not the current one replaces it (plan change through a new checkout); the replaced provider subscription
// is cancelled after commit. It returns the outcome for webhook bookkeeping.
func (s *service) mirror(ctx context.Context, cfg Settings, tenantID uuid.UUID, ps payment.Subscription, reason string) (string, error) {
	outcome := "mirrored"
	err := s.transition(ctx, tenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		// a Bangladeshi workspace's contingency checkout (contingency.go): its verified subscription moves the workspace
		// from its own rail to the card rail
		switching := cardSwitchPending(prev, ps)
		if !switching && (!prev.providerManaged() || prev.ProviderCustomerID == "" || ps.CustomerID != prev.ProviderCustomerID) {
			outcome = resultIgnored
			s.d.Log.Warn("billing: provider subscription of another customer ignored", "tenant_id", tenantID, "subscription", ps.ID)
			return nil
		}
		live := ps.Status == payment.SubscriptionActive || ps.Status == payment.SubscriptionTrialing || ps.Status == payment.SubscriptionPastDue
		next := prev
		if ps.ID != prev.ProviderSubscriptionID {
			if !live || !adoptable(prev, ps) {
				// an old, abandoned or replaced subscription of this customer: never flip back to it
				outcome = resultIgnored
				if switching && !live {
					outcome = resultPending // incomplete: the checkout is not paid yet
				}
				return nil
			}
			// BUG-0571: a second subscription of a workspace whose subscription is running, that does not declare that it
			// replaces it (a second tab or click), is a duplicate: the first stays, the second is cancelled and refunded
			if liveProviderSub(prev) && !switching && ps.Metadata["owletly_replaces"] != prev.ProviderSubscriptionID {
				outcome = resultDuplicate
				return t.duplicateSubscription(cfg, prev, ps)
			}
			if old := prev.ProviderSubscriptionID; old != "" && prev.Status != StatusCancelled && !switching {
				t.later(func(ctx context.Context) { s.cancelReplaced(ctx, cfg, tenantID, prev.Rail, old) })
			}
			next.ProviderSubscriptionID = ps.ID
			if switching {
				if err := t.adoptCard(prev, &next); err != nil {
					return err
				}
				reason = "card_contingency"
			}
		}
		if p, ok := planOf(cfg, ps); ok {
			next.PlanCode = p.Code
		}
		if ps.Price != nil && ps.Price.Amount.Currency != "" {
			next.AmountMinor, next.Currency = ps.Price.Amount.Minor, strings.ToUpper(ps.Price.Amount.Currency)
			if ps.Price.Interval == IntervalYear || ps.Price.Interval == IntervalMonth {
				next.Interval = ps.Price.Interval
			}
		}
		if ps.CurrentPeriodStart != nil && ps.CurrentPeriodEnd != nil && ps.CurrentPeriodEnd.After(*ps.CurrentPeriodStart) {
			next.CurrentPeriodStart, next.CurrentPeriodEnd = *ps.CurrentPeriodStart, *ps.CurrentPeriodEnd
		}
		next.CancelAtPeriodEnd, next.PendingPlanCode = ps.CancelAtPeriodEnd, ""
		switch ps.Status {
		case payment.SubscriptionTrialing:
			next.Status, next.TrialEnd = StatusTrialing, ps.TrialEnd
			next.PastDueSince, next.GraceUntil = nil, nil
		case payment.SubscriptionActive:
			next.Status, next.TrialEnd, next.PastDueSince, next.GraceUntil = StatusActive, nil, nil, nil
		case payment.SubscriptionPastDue, payment.SubscriptionUnpaid:
			if !prev.unpaid() {
				now := t.now
				next.Status, next.PastDueSince = StatusPastDue, &now
			}
		case payment.SubscriptionCanceled:
			free, _ := cfg.plan(cfg.FreePlan)
			if ps.ID != prev.ProviderSubscriptionID || prev.Status == StatusCancelled {
				return nil
			}
			if prev.Contingency != "" { // the card subscription ended: back to the workspace's own rail
				return t.returnFromCard(prev, free)
			}
			_, err := t.downgrade(prev, free, StatusCancelled, "cancelled")
			return err
		default: // incomplete: nothing to mirror yet
			outcome = resultPending
			return nil
		}
		if prev.Status == StatusSuspended && next.Status != StatusSuspended {
			if prev.SuspendedByBilling {
				next.SuspendedAt, next.SuspendedByBilling = nil, false
			} else {
				next.Status = StatusSuspended // an operator suspension stays
			}
		}
		// per-module subscriptions (stripe_modules.go): the items follow the subscription's modules
		itemsChanged := false
		adopted := ps.ID != prev.ProviderSubscriptionID
		switch {
		case next.PlanCode == PlanModules:
			if itemsChanged, err = t.syncProviderItems(next, ps, adopted); err != nil {
				return err
			}
			if off, ok := ps.Metadata[metaSwitchOff]; ok && adopted {
				next.OptedOut = strings.Join(splitCodes(off), ",")
			}
		case prev.PlanCode == PlanModules:
			n, err := s.st.deleteAllItems(t.ctx, t.tx, t.tid)
			if err != nil {
				return err
			}
			itemsChanged = n > 0
		}
		if next == prev {
			outcome = "unchanged"
			if itemsChanged {
				outcome = "mirrored"
				return t.applyModules(prev)
			}
			return nil
		}
		saved, err := t.save(prev, next)
		if err != nil {
			return err
		}
		if itemsChanged {
			if err := t.applyModules(saved); err != nil {
				return err
			}
		}
		if err := s.announce(t, prev, saved, reason); err != nil {
			return err
		}
		return t.audit("billing.subscription.mirrored", "billing.subscription", saved.ID.String(),
			map[string]any{"status": prev.Status, "plan": prev.PlanCode, "provider_subscription_id": prev.ProviderSubscriptionID},
			map[string]any{"status": saved.Status, "plan": saved.PlanCode, "provider_subscription_id": saved.ProviderSubscriptionID, "reason": reason})
	})
	return outcome, err
}

// adoptable reports whether a live provider subscription that is not the current one may become current: the
// workspace has none (or it ended), it comes from the LATEST checkout billing started (owletly_ref = checkout_ref),
// or it declares that it replaces the current one (plan change). A subscription that was itself replaced keeps
// failing all three, so a late event for it (or a failed cancellation) never flips the workspace back.
func adoptable(cur Subscription, ps payment.Subscription) bool {
	switch {
	case cur.ProviderSubscriptionID == "" || cur.Status == StatusCancelled:
		return true
	case cur.CheckoutRef != "" && ps.Metadata[payment.MetaReference] == cur.CheckoutRef:
		return true
	}
	return ps.Metadata["owletly_replaces"] != "" && ps.Metadata["owletly_replaces"] == cur.ProviderSubscriptionID
}

// cancelReplaced cancels a provider subscription replaced by a plan change (best effort: logged; the sync
// action or the next webhook retries the picture).
func (s *service) cancelReplaced(ctx context.Context, cfg Settings, tenantID uuid.UUID, rail, id string) {
	p, err := s.provider(ctx, cfg, rail)
	if err != nil {
		s.d.Log.Error("billing: cancel replaced subscription: provider", "tenant_id", tenantID, "err", err)
		return
	}
	key, err := payment.IdempotencyKey(tenantID, payment.PurposeSubscription, id, 1, "replace")
	if err != nil {
		s.d.Log.Error("billing: cancel replaced subscription: key", "tenant_id", tenantID, "err", err)
		return
	}
	if _, err := p.CancelSubscription(ctx, payment.CancelSubscriptionRequest{ID: id, IdempotencyKey: key}); err != nil {
		s.d.Log.Error("billing: cancel replaced subscription", "tenant_id", tenantID, "subscription", id, "err", err)
	}
}

// mirrorInvoice records a provider-managed invoice (paid or failed) as a Owletly invoice with the next number of
// the rail's sequence, so every rail's invoices are numbered and listed the same way. A paid invoice also ends
// dunning (the subscription webhook usually does too); a failed one starts it.
func (s *service) mirrorInvoice(ctx context.Context, cfg Settings, tenantID uuid.UUID, provider string, ev payment.Event) (string, error) {
	if ev.InvoiceID == "" || ev.Amount == nil {
		return resultIgnored, nil
	}
	outcome := "mirrored"
	paid := ev.Type == payment.EventInvoicePaid
	err := s.transition(ctx, tenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if !ownsProviderInvoice(prev, ev) {
			outcome = resultIgnored
			return nil
		}
		inv, err := s.mirroredInvoice(t, cfg, prev, provider, ev)
		if err != nil {
			return err
		}
		id := inv.ID
		foreignSub := ev.SubscriptionID != "" && prev.ProviderSubscriptionID != "" && ev.SubscriptionID != prev.ProviderSubscriptionID
		if paid {
			if inv.Status == InvoicePaid {
				outcome = "unchanged"
				return nil
			}
			now := t.now
			inv.Status, inv.PaidAt, inv.PaymentRef = InvoicePaid, &now, ev.PaymentID
			if err := s.st.updateInvoice(t.ctx, t.tx, inv, now); err != nil {
				return err
			}
			inc(s.met.paid, inv.Rail)
			if err := t.event(EventInvoicePaid, inv.ID.String(), invEvent(inv, "provider")); err != nil {
				return err
			}
			if prev.unpaid() && !foreignSub {
				next := prev
				next.Status, next.PastDueSince, next.GraceUntil = StatusActive, nil, nil
				if prev.Status == StatusSuspended {
					if prev.SuspendedByBilling {
						next.SuspendedAt, next.SuspendedByBilling = nil, false
					} else {
						next.Status = StatusSuspended
					}
				}
				saved, err := t.save(prev, next)
				if err != nil {
					return err
				}
				if err := s.announce(t, prev, saved, "payment"); err != nil {
					return err
				}
			}
			if foreignSub && ev.PaymentID != "" {
				// the payment of a duplicate subscription (BUG-0571) completes its refund
				if _, err := s.st.refundForSubscription(t.ctx, t.tx, t.tid, provider, ev.SubscriptionID); err == nil {
					if err := t.owe(PaymentRefund{Reason: RefundDuplicateSubscription, Provider: provider, PaymentRef: ev.PaymentID, InvoiceID: &id,
						ProviderSubscriptionID: ev.SubscriptionID, AmountMinor: inv.AmountMinor, Currency: inv.Currency}); err != nil {
						return err
					}
				} else if !isNotFound(err) {
					return err
				}
			}
			return t.notify("invoice_paid", SeverityInfo, "Payment received",
				fmt.Sprintf("Thank you: invoice %s (%s) is paid.", inv.Number, inv.Amount().Format()), &id, "invoice_paid:"+inv.ID.String())
		}
		// payment failed: the provider retries on its own schedule; billing records it and starts the clock
		if foreignSub {
			outcome = resultIgnored // the last invoice of a replaced subscription: not this subscription's debt
			return nil
		}
		isNew, err := t.dunning(prev, &id, DunPaymentFailed, 0, map[string]any{"provider_invoice": ev.InvoiceID, "failure_code": ev.FailureCode},
			"payment_failed:"+ev.InvoiceID+":"+ev.ID)
		if err != nil || !isNew {
			return err
		}
		inc(s.met.failed, inv.Rail)
		if err := t.event(EventPaymentFailed, inv.ID.String(), PaymentFailedEvent{InvoiceID: &id, SubscriptionID: prev.ID,
			Rail: prev.Rail, Provider: provider, FailureCode: ev.FailureCode, Currency: inv.Currency, AmountMinor: inv.AmountMinor}); err != nil {
			return err
		}
		if !prev.unpaid() {
			next := prev
			now := t.now
			next.Status, next.PastDueSince = StatusPastDue, &now
			saved, err := t.save(prev, next)
			if err != nil {
				return err
			}
			if err := s.announce(t, prev, saved, "payment_failed"); err != nil {
				return err
			}
		}
		title, body := "Card payment failed", fmt.Sprintf("We could not charge your card for invoice %s (%s). Update your card in the billing portal.",
			inv.Number, inv.Amount().Format())
		if inv.needsAction() || ev.FailureCode == failureAuthRequired {
			// Stripe sends payment_failed with payment_action_required: the card works, the bank wants a confirmation
			title, body = "Confirm your card payment", confirmText(inv, inv.ActionURL)
		}
		return t.notify("payment_failed", SeverityWarning, title, body, &id, "payment_failed:"+ev.InvoiceID+":"+ev.ID)
	})
	return outcome, err
}

// ownsProviderInvoice reports whether a provider invoice event belongs to the tenant's provider-managed subscription
// (same customer).
func ownsProviderInvoice(prev Subscription, ev payment.Event) bool {
	return prev.providerManaged() && prev.ProviderCustomerID != "" && (ev.CustomerID == "" || ev.CustomerID == prev.ProviderCustomerID)
}

// mirroredInvoice returns the Owletly invoice mirroring a provider invoice, issuing it (kind provider, on the rail's
// sequence, with the tax the provider reported) the first time the provider names it.
func (s *service) mirroredInvoice(t *txn, cfg Settings, prev Subscription, provider string, ev payment.Event) (Invoice, error) {
	inv, err := s.st.invoiceByProviderID(t.ctx, t.tx, t.tid, provider, ev.InvoiceID)
	if err == nil || !isNotFound(err) {
		return inv, err
	}
	start, end := prev.CurrentPeriodStart, prev.CurrentPeriodEnd
	if ev.PeriodEnd != nil {
		end = *ev.PeriodEnd
		start = end.AddDate(0, -1, 0)
		if prev.Interval == IntervalYear {
			start = end.AddDate(-1, 0, 0)
		}
	}
	// the plan the invoice charges, by the subscription mirror's rule (BUG-0474: never the stale metadata over the
	// price), else the workspace's plan
	p, ok := firstPlan(cfg, invoicePlanCodes(ev))
	if !ok {
		p, _ = cfg.plan(prev.PlanCode)
	}
	billed := prev
	billed.Currency = strings.ToUpper(ev.Amount.Currency)
	return t.issue(billed, KindProvider, p, PlanPrice{AmountMinor: ev.Amount.Minor, Interval: prev.Interval},
		start, end, t.now, &providerInvoice{ID: ev.InvoiceID, Tax: ev.InvoiceTax})
}

// sync pulls the tenant's provider subscription and mirrors it (ops action billing.sync_from_stripe; also
// after a subscription checkout returns). The latest checkout billing started is pulled first when its session is
// remembered (BUG-0572: every webhook lost and the return link never opened): a subscription it created that is not
// the stored one — a first card checkout, a Bangladesh card contingency checkout, a new card plan after a cancelled
// one, a plan change through a new checkout — goes through mirror as its verified webhook would (adoptable decides; a
// replaced subscription is cancelled). A checkout whose subscription is already the stored one, or that is unpaid,
// expired or no longer adoptable, leaves the stored subscription to be mirrored as before.
func (s *service) sync(ctx context.Context, tenantID uuid.UUID, reason string) (string, Subscription, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return "", Subscription{}, err
	}
	sub, err := s.read(ctx, tenantID)
	if err != nil {
		return "", Subscription{}, err
	}
	checkout := ""
	if sub.CheckoutRef != "" && sub.CheckoutSessionID != "" {
		p, err := s.checkoutProvider(ctx, cfg, sub)
		if err != nil {
			return "", Subscription{}, err
		}
		id, out, err := s.checkoutSession(ctx, p, sub, sub.CheckoutSessionID)
		if err != nil {
			return "", Subscription{}, err
		}
		if out == "" && id != sub.ProviderSubscriptionID {
			ps, err := p.RetrieveSubscription(ctx, id)
			if err != nil {
				return "", Subscription{}, err
			}
			if out, err = s.mirror(ctx, cfg, tenantID, ps, "checkout"); err != nil {
				return "", Subscription{}, err
			}
			if out = checkoutResult(out); out == "active" || out == resultDuplicate {
				sub, err = s.read(ctx, tenantID)
				return out, sub, err
			}
		}
		checkout = out
	}
	if !sub.providerManaged() || sub.ProviderSubscriptionID == "" {
		return orStr(checkout, "nothing_to_sync"), sub, nil
	}
	p, err := s.provider(ctx, cfg, sub.Rail)
	if err != nil {
		return "", Subscription{}, err
	}
	ps, err := p.RetrieveSubscription(ctx, sub.ProviderSubscriptionID)
	if err != nil {
		return "", Subscription{}, err
	}
	out, err := s.mirror(ctx, cfg, tenantID, ps, reason)
	if err != nil {
		return "", Subscription{}, err
	}
	sub, err = s.read(ctx, tenantID)
	return out, sub, err
}

// verifyCheckout pulls a returned subscription checkout (session id from the return URL or the webhook): the
// session must belong to this workspace's customer; its subscription is then pulled and mirrored.
func (s *service) verifyCheckout(ctx context.Context, cfg Settings, tenantID uuid.UUID, sessionID string) (string, error) {
	sub, err := s.read(ctx, tenantID)
	if err != nil {
		return "", err
	}
	p, err := s.checkoutProvider(ctx, cfg, sub)
	if err != nil {
		return "", err
	}
	id, out, err := s.checkoutSession(ctx, p, sub, sessionID)
	if err != nil || out != "" {
		return out, err
	}
	ps, err := p.RetrieveSubscription(ctx, id)
	if err != nil {
		return "", err
	}
	if out, err = s.mirror(ctx, cfg, tenantID, ps, "checkout"); err != nil {
		return "", err
	}
	return checkoutResult(out), nil
}

// checkoutProvider is the provider of a workspace's subscription checkouts: they exist only on the card rail, so a
// workspace on its own (wallet) rail can have one pending only through the Bangladesh card contingency (contingency.go).
func (s *service) checkoutProvider(ctx context.Context, cfg Settings, sub Subscription) (payment.Provider, error) {
	rail := sub.Rail
	if !sub.providerManaged() {
		rail = countrypack.RailStripe
	}
	return s.provider(ctx, cfg, rail)
}

// checkoutSession retrieves a subscription checkout session of the workspace's customer: the id of the subscription it
// created, or the outcome when there is none to mirror (ignored: not found or another customer's; pending: not paid
// yet; failed: failed or expired).
func (s *service) checkoutSession(ctx context.Context, p payment.Provider, sub Subscription, sessionID string) (string, string, error) {
	a, err := p.Retrieve(ctx, sessionID)
	if err != nil {
		if isNotFound(err) {
			return "", resultIgnored, nil
		}
		return "", "", err
	}
	if sub.ProviderCustomerID == "" || (a.CustomerID != "" && a.CustomerID != sub.ProviderCustomerID) {
		return "", resultIgnored, nil
	}
	if a.SubscriptionID == "" {
		if a.Status == payment.StatusFailed || a.Status == payment.StatusExpired {
			return "", resultFailed, nil
		}
		return "", resultPending, nil
	}
	return a.SubscriptionID, "", nil
}

// checkoutResult is mirror's outcome for a checkout's subscription as a checkout result: ignored, duplicate (the
// console says the second payment is being refunded, BUG-0571) and pending (incomplete: not live yet, nothing adopted)
// pass through; anything else adopted or mirrored it (active).
func checkoutResult(out string) string {
	if out == resultIgnored || out == resultDuplicate || out == resultPending {
		return out
	}
	return "active"
}

// stamp is a unique-enough dedupe suffix for one-off records.
func stamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano) + ":" + ids.New().String()[28:]
}
