package payment

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- Provider: recurring (Flow A) ----------------------------------------------------------------------------

func (s *Simulator) requireRecurring(op string) error {
	if !s.caps.Recurring {
		return notSupported(s.name, op+" (no recurring billing)")
	}
	return nil
}

// CreateCustomer implements Provider.
func (s *Simulator) CreateCustomer(_ context.Context, req CustomerRequest) (Customer, error) {
	if err := s.requireRecurring("customers"); err != nil {
		return Customer{}, err
	}
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Customer{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failure("customer"); err != nil {
		return Customer{}, err
	}
	fp := req.TenantID.String() + "|" + req.Reference + "|" + req.Email
	if id, found, err := s.keyed("customer", req.IdempotencyKey, fp); err != nil {
		return Customer{}, err
	} else if found {
		return *s.customers[id], nil
	}
	c := &Customer{ID: s.id("simcus", req.IdempotencyKey), Name: req.Name, Email: req.Email, CreatedAt: s.clk.Now(), InvoiceFooter: req.InvoiceFooter}
	s.customers[c.ID] = c
	s.custOrder = append(s.custOrder, c.ID)
	s.keys["customer|"+req.IdempotencyKey] = simKeyed{id: c.ID, fingerprint: fp}
	return *c, nil
}

// UpdateCustomer implements Provider: the customer's invoice footer is replaced (Customers() shows it).
func (s *Simulator) UpdateCustomer(_ context.Context, req UpdateCustomerRequest) (Customer, error) {
	if err := s.requireRecurring("customers"); err != nil {
		return Customer{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failure("customer"); err != nil {
		return Customer{}, err
	}
	c, ok := s.customers[req.CustomerID]
	if !ok {
		return Customer{}, apperr.NotFound("customer", req.CustomerID)
	}
	c.InvoiceFooter = req.InvoiceFooter
	return *c, nil
}

func validatePrice(p Price, caps Capabilities) error {
	var fes []apperr.FieldError
	if p.Amount.Minor <= 0 {
		fes = append(fes, apperr.Field("price.amount", "invalid", "must be > 0"))
	}
	if p.Interval != IntervalMonth && p.Interval != IntervalYear {
		fes = append(fes, apperr.Field("price.interval", "invalid", "month | year"))
	}
	if p.IntervalCount < 0 || p.IntervalCount > 12 {
		fes = append(fes, apperr.Field("price.interval_count", "invalid", "0..12"))
	}
	if strings.TrimSpace(p.Name) == "" && p.ProviderPriceID == "" {
		fes = append(fes, apperr.Field("price.name", "required", "a plan name is required"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid price", fes...)
	}
	if !caps.SupportsCurrency(p.Amount.Currency) {
		return ErrCurrencyUnsupported.WithMessage("currency %s is not supported", p.Amount.Currency)
	}
	return nil
}

func validateSubscriptionCheckout(req SubscriptionCheckoutRequest, caps Capabilities) error {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return err
	}
	var fes []apperr.FieldError
	if req.CustomerID == "" {
		fes = append(fes, apperr.Field("customer_id", "required", "create the customer first"))
	}
	if strings.TrimSpace(req.Reference) == "" {
		fes = append(fes, apperr.Field("reference", "required", "Owletly's reference is required"))
	}
	if req.TrialDays < 0 || req.TrialDays > 730 {
		fes = append(fes, apperr.Field("trial_days", "invalid", "0..730"))
	}
	if err := validURL("success_url", req.SuccessURL, true); err != nil {
		fes = append(fes, apperr.From(err).Fields...)
	}
	if err := validURL("cancel_url", req.CancelURL, true); err != nil {
		fes = append(fes, apperr.From(err).Fields...)
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid subscription checkout", fes...)
	}
	return validatePrice(req.Price, caps)
}

// CreateSubscriptionCheckout implements Provider.
func (s *Simulator) CreateSubscriptionCheckout(_ context.Context, req SubscriptionCheckoutRequest) (Attempt, error) {
	if err := s.requireRecurring("subscription checkout"); err != nil {
		return Attempt{}, err
	}
	if err := validateSubscriptionCheckout(req, s.caps); err != nil {
		return Attempt{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failure("subscription"); err != nil {
		return Attempt{}, err
	}
	if _, ok := s.customers[req.CustomerID]; !ok {
		return Attempt{}, apperr.NotFound("customer", req.CustomerID)
	}
	taxRates, err := s.simTaxRates(req.TaxRateIDs)
	if err != nil {
		return Attempt{}, err
	}
	fp := fmt.Sprintf("%s|%s|%s|%d|%s|%s", req.TenantID, req.CustomerID, req.Price.Code, req.Price.Amount.Minor, req.Price.Amount.Currency, req.Price.Interval) +
		fingerprintTaxRates(req.TaxRateIDs)
	if id, found, err := s.keyed("subcheckout", req.IdempotencyKey, fp); err != nil {
		return Attempt{}, err
	} else if found {
		return cloneAttempt(s.sessions[id].at), nil
	}
	now := s.clk.Now()
	exp := now.Add(simDefaultTTL)
	id := s.id("simchk", req.IdempotencyKey)
	cur := strings.ToUpper(req.Price.Amount.Currency)
	owner := orStr(req.Owner, OwnerBilling)
	price := req.Price
	price.Amount = money.New(price.Amount.Minor, cur)
	if price.IntervalCount == 0 {
		price.IntervalCount = 1
	}
	tok := signToken(s.tokKey, simClaims{V: 1, P: s.name, K: SimKindSubscription, O: owner, T: req.TenantID, I: id,
		A: price.Amount.Minor, C: cur, R: req.Reference, U: req.CustomerID, N: price.Interval, E: exp.Unix()})
	ss := &simSession{kind: SimKindSubscription, token: tok, owner: owner, tenant: req.TenantID, description: price.Name,
		returnURL: req.SuccessURL, cancelURL: req.CancelURL, capture: CaptureAutomatic, price: &price, trialDays: req.TrialDays,
		taxRates: taxRates,
		at: Attempt{Provider: s.name, Mode: ModeSimulator, ID: id, Reference: req.Reference, Status: StatusRequiresAction,
			Amount: price.Amount, AmountCaptured: money.Zero(cur), AmountRefunded: money.Zero(cur),
			NextAction: NextAction{Type: NextActionRedirect, URL: s.pageURL(tok)}, CustomerID: req.CustomerID,
			Metadata: simMeta(req.TenantID, owner, PurposeSubscription, req.Reference, req.Metadata), CreatedAt: now, ExpiresAt: &exp}}
	s.sessions[id] = ss
	s.tokens[tok] = id
	s.order = append(s.order, id)
	s.keys["subcheckout|"+req.IdempotencyKey] = simKeyed{id: id, fingerprint: fp}
	return cloneAttempt(ss.at), nil
}

func addInterval(t time.Time, p *Price) time.Time {
	n := 1
	if p != nil && p.IntervalCount > 0 {
		n = p.IntervalCount
	}
	if p != nil && p.Interval == IntervalYear {
		return t.AddDate(n, 0, 0)
	}
	return t.AddDate(0, n, 0)
}

// startSubscription completes a subscription checkout (caller holds s.mu).
func (s *Simulator) startSubscription(ss *simSession) []int {
	now := s.clk.Now()
	price := *ss.price
	sub := Subscription{ID: s.id("simsub", ss.at.ID), CustomerID: ss.at.CustomerID, Status: SubscriptionActive, Price: &price,
		CurrentPeriodStart: ptrTime(now), Metadata: maps.Clone(ss.at.Metadata)}
	end := addInterval(now, &price)
	if ss.trialDays > 0 {
		sub.Status = SubscriptionTrialing
		end = now.AddDate(0, 0, ss.trialDays)
		sub.TrialEnd = ptrTime(end)
		ss.at.Status = StatusCaptured
		ss.at.AmountCaptured = money.Zero(price.Amount.Currency)
		ss.at.CapturedAt = ptrTime(now)
		s.touch(ss)
	} else {
		gross, _ := simInvoiceTax(price.Amount, ss.taxRates)
		s.capture(ss, gross)
		sub.LatestInvoiceID = s.nextID("simin")
	}
	sub.CurrentPeriodEnd = ptrTime(end)
	ss.at.SubscriptionID = sub.ID
	rec := &simSub{sub: sub, owner: ss.owner, tenant: ss.tenant, taxRates: slices.Clone(ss.taxRates)}
	s.subs[sub.ID] = rec
	s.subOrder = append(s.subOrder, sub.ID)
	evs := []Event{s.event(EventCheckoutCompleted, ss), s.subEvent(EventSubscriptionCreated, rec)}
	if ss.trialDays == 0 {
		inv := s.invoiceEvent(EventInvoicePaid, rec)
		inv.Status, inv.PeriodEnd = "paid", ptrTime(end)
		inv.PaymentID = ss.at.ID // like Stripe's invoice.payment_intent: what a refund of this first payment targets
		evs = append(evs, inv)
	}
	return s.queue(ss.owner, evs...)
}

// Renew bills the next period of a subscription: paid → active for one more interval (invoice.paid +
// subscription.updated); failed → past_due (invoice.payment_failed + subscription.updated). A subscription set
// to cancel at the period end ends instead (subscription.deleted).
func (s *Simulator) Renew(ctx context.Context, subscriptionID, outcome string) (Subscription, error) {
	if outcome != RenewPaid && outcome != RenewFailed && outcome != RenewActionRequired {
		return Subscription{}, apperr.Invalid("invalid outcome", apperr.Field("outcome", "invalid", "paid | failed | action_required"))
	}
	s.mu.Lock()
	rec, ok := s.subs[subscriptionID]
	if !ok {
		s.mu.Unlock()
		return Subscription{}, apperr.NotFound("subscription", subscriptionID)
	}
	if rec.sub.Status == SubscriptionCanceled {
		s.mu.Unlock()
		return Subscription{}, ErrInvalidState.WithMessage("subscription %s is canceled", subscriptionID)
	}
	now := s.clk.Now()
	var evs []Event
	switch {
	case rec.sub.CancelAtPeriodEnd:
		rec.sub.Status, rec.sub.CanceledAt = SubscriptionCanceled, ptrTime(now)
		evs = append(evs, s.subEvent(EventSubscriptionDeleted, rec))
	case outcome == RenewPaid:
		start := now
		if rec.sub.CurrentPeriodEnd != nil {
			start = *rec.sub.CurrentPeriodEnd
		}
		end := addInterval(start, rec.sub.Price)
		rec.sub.Status, rec.sub.CurrentPeriodStart, rec.sub.CurrentPeriodEnd = SubscriptionActive, ptrTime(start), ptrTime(end)
		rec.sub.LatestInvoiceID = s.nextID("simin")
		inv := s.invoiceEvent(EventInvoicePaid, rec)
		inv.Status, inv.PeriodEnd = "paid", ptrTime(end)
		s.recordInvoice(rec, inv, false)
		evs = append(evs, inv, s.subEvent(EventSubscriptionUpdated, rec))
	case outcome == RenewActionRequired:
		rec.sub.Status = SubscriptionPastDue
		rec.sub.LatestInvoiceID = s.nextID("simin")
		ar := s.invoiceEvent(EventInvoiceActionRequired, rec)
		var amt money.Amount
		if ar.Amount != nil {
			amt = *ar.Amount
		}
		tok := signToken(s.tokKey, simClaims{V: 1, P: s.name, K: SimKindInvoice, O: rec.owner, T: rec.tenant, I: rec.sub.LatestInvoiceID,
			A: amt.Minor, C: amt.Currency, U: rec.sub.CustomerID, E: now.Add(30 * 24 * time.Hour).Unix()})
		ar.Status, ar.FailureCode, ar.HostedURL = "open", "authentication_required", s.pageURL(tok)
		failed := s.invoiceEvent(EventInvoicePaymentFailed, rec)
		failed.Status, failed.FailureCode, failed.HostedURL = "open", "authentication_required", ar.HostedURL
		s.recordInvoice(rec, ar, true)
		evs = append(evs, ar, failed, s.subEvent(EventSubscriptionUpdated, rec))
	default:
		rec.sub.Status = SubscriptionPastDue
		rec.sub.LatestInvoiceID = s.nextID("simin")
		inv := s.invoiceEvent(EventInvoicePaymentFailed, rec)
		inv.Status, inv.FailureCode = "open", "card_declined"
		s.recordInvoice(rec, inv, false)
		evs = append(evs, inv, s.subEvent(EventSubscriptionUpdated, rec))
	}
	pending := s.queue(rec.owner, evs...)
	out := cloneSub(rec.sub)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// recordInvoice keeps a renewal invoice for RetrieveInvoice (caller holds s.mu).
func (s *Simulator) recordInvoice(rec *simSub, ev Event, actionRequired bool) {
	inv := ProviderInvoice{ID: ev.InvoiceID, CustomerID: rec.sub.CustomerID, SubscriptionID: rec.sub.ID, Status: ev.Status,
		HostedURL: ev.HostedURL, ActionRequired: actionRequired, Metadata: maps.Clone(rec.sub.Metadata)}
	if ev.Amount != nil {
		a := *ev.Amount
		inv.AmountDue = &a
	}
	s.invoices[inv.ID] = &simInvoice{inv: inv, sub: rec.sub.ID, tenant: rec.tenant, owner: rec.owner}
}

// RetrieveInvoice implements InvoiceRetriever (the renewal invoices Renew created).
func (s *Simulator) RetrieveInvoice(_ context.Context, id string) (ProviderInvoice, error) {
	if err := s.requireRecurring("invoices"); err != nil {
		return ProviderInvoice{}, err
	}
	s.mu.rLock()
	defer s.mu.rUnlock()
	if err := s.failure("invoice"); err != nil {
		return ProviderInvoice{}, err
	}
	si, ok := s.invoices[id]
	if !ok {
		return ProviderInvoice{}, apperr.NotFound("invoice", id)
	}
	return cloneProviderInvoice(si.inv), nil
}

// ConfirmInvoice is the customer authenticating a renewal that waits for it (the invoice TEST page's approve): the
// invoice is paid and the subscription runs one more period (invoice.paid + subscription.updated). An invoice that
// does not wait for confirmation is returned unchanged (no events).
func (s *Simulator) ConfirmInvoice(ctx context.Context, invoiceID string) (ProviderInvoice, error) {
	s.mu.Lock()
	si, ok := s.invoices[invoiceID]
	if !ok {
		s.mu.Unlock()
		return ProviderInvoice{}, apperr.NotFound("invoice", invoiceID)
	}
	rec, ok := s.subs[si.sub]
	if si.inv.Status != "open" || !si.inv.ActionRequired || !ok || rec.sub.Status == SubscriptionCanceled {
		out := cloneProviderInvoice(si.inv)
		s.mu.Unlock()
		return out, nil
	}
	start := s.clk.Now()
	if rec.sub.CurrentPeriodEnd != nil {
		start = *rec.sub.CurrentPeriodEnd
	}
	end := addInterval(start, rec.sub.Price)
	rec.sub.Status, rec.sub.CurrentPeriodStart, rec.sub.CurrentPeriodEnd = SubscriptionActive, ptrTime(start), ptrTime(end)
	rec.sub.LatestInvoiceID = invoiceID
	si.inv.Status, si.inv.ActionRequired = "paid", false
	paid := s.invoiceEvent(EventInvoicePaid, rec)
	paid.Status, paid.PeriodEnd, paid.HostedURL = "paid", ptrTime(end), si.inv.HostedURL
	if si.inv.AmountDue != nil {
		a := *si.inv.AmountDue
		paid.Amount = &a
	}
	pending := s.queue(rec.owner, paid, s.subEvent(EventSubscriptionUpdated, rec))
	out := cloneProviderInvoice(si.inv)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// RetrieveSubscription implements Provider.
func (s *Simulator) RetrieveSubscription(_ context.Context, id string) (Subscription, error) {
	if err := s.requireRecurring("subscriptions"); err != nil {
		return Subscription{}, err
	}
	s.mu.rLock()
	defer s.mu.rUnlock()
	if err := s.failure("subscription"); err != nil {
		return Subscription{}, err
	}
	rec, ok := s.subs[id]
	if !ok {
		return Subscription{}, apperr.NotFound("subscription", id)
	}
	return cloneSub(rec.sub), nil
}

// CancelSubscription implements Provider.
func (s *Simulator) CancelSubscription(ctx context.Context, req CancelSubscriptionRequest) (Subscription, error) {
	if err := s.requireRecurring("subscriptions"); err != nil {
		return Subscription{}, err
	}
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Subscription{}, err
	}
	s.mu.Lock()
	rec, ok := s.subs[req.ID]
	if !ok {
		s.mu.Unlock()
		return Subscription{}, apperr.NotFound("subscription", req.ID)
	}
	var pending []int
	switch {
	case rec.sub.Status == SubscriptionCanceled:
	case req.AtPeriodEnd:
		// like Stripe (whose POST carries the key; the immediate DELETE does not): a key already used replays and
		// applies nothing again, so a cancellation after a resume needs a key of its own (BUG-0440)
		if _, found, err := s.keyed("subcancel", req.IdempotencyKey, req.ID); err != nil || found {
			out := cloneSub(rec.sub)
			s.mu.Unlock()
			return out, err
		}
		s.keys["subcancel|"+req.IdempotencyKey] = simKeyed{id: req.ID, fingerprint: req.ID}
		if !rec.sub.CancelAtPeriodEnd {
			rec.sub.CancelAtPeriodEnd = true
			pending = s.queue(rec.owner, s.subEvent(EventSubscriptionUpdated, rec))
		}
	default:
		rec.sub.Status, rec.sub.CanceledAt = SubscriptionCanceled, ptrTime(s.clk.Now())
		pending = s.queue(rec.owner, s.subEvent(EventSubscriptionDeleted, rec))
	}
	out := cloneSub(rec.sub)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// Subscriptions lists subscriptions (oldest first).
func (s *Simulator) Subscriptions() []Subscription {
	s.mu.rLock()
	defer s.mu.rUnlock()
	out := make([]Subscription, 0, len(s.subOrder))
	for _, id := range s.subOrder {
		out = append(out, cloneSub(s.subs[id].sub))
	}
	return out
}

// Customers lists customers (oldest first).
func (s *Simulator) Customers() []Customer {
	s.mu.rLock()
	defer s.mu.rUnlock()
	out := make([]Customer, 0, len(s.custOrder))
	for _, id := range s.custOrder {
		out = append(out, *s.customers[id])
	}
	return out
}

// simPortalTTL is how long a TEST portal link stays valid (Stripe's portal sessions are short-lived too).
const simPortalTTL = time.Hour

// CustomerPortal implements Provider: a TEST portal page on the checkout app's single-segment TEST page route
// (/pay/sim/<token>), whose signed token carries the return URL (BUG-0492: the old /pay/sim/portal/<customer> path was
// not served). There is nothing to manage on it: plan changes, cancellation and resume go through the owner's
// console (UpdateSubscription, CancelSubscription, ResumeSubscription).
func (s *Simulator) CustomerPortal(_ context.Context, req PortalRequest) (PortalSession, error) {
	if err := s.requireRecurring("customer portal"); err != nil {
		return PortalSession{}, err
	}
	if err := validURL("return_url", req.ReturnURL, true); err != nil {
		return PortalSession{}, err
	}
	s.mu.rLock()
	defer s.mu.rUnlock()
	if err := s.failure("portal"); err != nil {
		return PortalSession{}, err
	}
	if _, ok := s.customers[req.CustomerID]; !ok {
		return PortalSession{}, apperr.NotFound("customer", req.CustomerID)
	}
	owner, tenant := OwnerBilling, uuid.Nil // the customer's subscription says whose it is (customers carry no tenant)
	for _, id := range s.subOrder {
		if rec := s.subs[id]; rec.sub.CustomerID == req.CustomerID {
			owner, tenant = rec.owner, rec.tenant
		}
	}
	tok := signToken(s.tokKey, simClaims{V: 1, P: s.name, K: SimKindPortal, O: owner, T: tenant, I: req.CustomerID, L: req.ReturnURL,
		E: s.clk.Now().Add(simPortalTTL).Unix()})
	if len(tok) > simMaxToken {
		return PortalSession{}, apperr.Invalid("invalid portal request", apperr.Field("return_url", "too_long", "the return URL is too long"))
	}
	return PortalSession{URL: s.pageURL(tok)}, nil
}
