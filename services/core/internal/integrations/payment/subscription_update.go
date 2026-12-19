package payment

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Subscription updates (Flow A; added 2026-12-07 for per-module billing, P2-09 "upgrades like Claude's", and BUG-0571):
// a running provider subscription changes price in place instead of being replaced by a second checkout. An upgrade
// charges the difference for the rest of the period at once (ProrationAlwaysInvoice; the update is refused when that
// payment fails, so nothing changes without being paid); a downgrade takes effect from the next period
// (ProrationNone).

// Proration behaviours of a subscription update.
const (
	ProrationAlwaysInvoice = "always_invoice" // invoice and charge the prorated difference now
	ProrationNone          = "none"           // the new price applies from the next period
)

// SubscriptionUpdateRequest changes a subscription's (single) price.
type SubscriptionUpdateRequest struct {
	ID             string            `json:"id"`
	Price          Price             `json:"price"`
	Proration      string            `json:"proration"`
	Metadata       map[string]string `json:"metadata,omitempty"` // merged into the subscription's metadata
	TaxRateIDs     []string          `json:"tax_rate_ids,omitempty"`
	IdempotencyKey string            `json:"idempotency_key"`
}

// SubscriptionUpdater is implemented by providers that update a subscription in place (Stripe Billing and its
// simulator).
type SubscriptionUpdater interface {
	UpdateSubscription(ctx context.Context, req SubscriptionUpdateRequest) (Subscription, error)
}

// AsSubscriptionUpdater returns p's subscription update when it has it (Recurring providers only).
func AsSubscriptionUpdater(p Provider) (SubscriptionUpdater, bool) {
	u, ok := p.(SubscriptionUpdater)
	return u, ok && p.Capabilities().Recurring
}

// ResumeSubscriptionRequest undoes a cancellation scheduled at the period end (CancelSubscriptionRequest with
// AtPeriodEnd): the subscription renews again. Added 2026-12-12 (BUG-0440).
type ResumeSubscriptionRequest struct {
	ID             string `json:"id"`
	IdempotencyKey string `json:"idempotency_key"`
}

// SubscriptionResumer is implemented by providers that clear a scheduled cancellation in place (Stripe Billing:
// cancel_at_period_end=false, and its simulator), so billing never has to send the owner to the customer portal.
type SubscriptionResumer interface {
	ResumeSubscription(ctx context.Context, req ResumeSubscriptionRequest) (Subscription, error)
}

// AsSubscriptionResumer returns p's resume when it has it (Recurring providers only).
func AsSubscriptionResumer(p Provider) (SubscriptionResumer, bool) {
	r, ok := p.(SubscriptionResumer)
	return r, ok && p.Capabilities().Recurring
}

func validateSubscriptionResume(req ResumeSubscriptionRequest) error {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return err
	}
	if strings.TrimSpace(req.ID) == "" {
		return apperr.Invalid("invalid subscription resume", apperr.Field("id", "required", "the subscription id is required"))
	}
	return nil
}

func validateSubscriptionUpdate(req SubscriptionUpdateRequest, caps Capabilities) error {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return err
	}
	var fes []apperr.FieldError
	if strings.TrimSpace(req.ID) == "" {
		fes = append(fes, apperr.Field("id", "required", "the subscription id is required"))
	}
	if req.Proration != ProrationAlwaysInvoice && req.Proration != ProrationNone {
		fes = append(fes, apperr.Field("proration", "invalid", "always_invoice | none"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid subscription update", fes...)
	}
	return validatePrice(req.Price, caps)
}

// --- Stripe ------------------------------------------------------------------------------------------------------------

type stSubscriptionItems struct {
	ID    string `json:"id"`
	Items struct {
		Data []struct {
			ID    string `json:"id"`
			Price struct {
				ID      string          `json:"id"`
				Product json.RawMessage `json:"product"`
			} `json:"price"`
		} `json:"data"`
	} `json:"items"`
}

// UpdateSubscription implements SubscriptionUpdater: POST /v1/subscriptions/{id} replacing the single item's price
// (inline price_data on the item's own product), proration_behavior, and for an upgrade
// payment_behavior=error_if_incomplete (Stripe refuses the update when the prorated invoice cannot be paid).
func (s *stripeProvider) UpdateSubscription(ctx context.Context, req SubscriptionUpdateRequest) (Subscription, error) {
	if err := validateSubscriptionUpdate(req, stripeCapabilities()); err != nil {
		return Subscription{}, err
	}
	if !strings.HasPrefix(req.ID, "sub_") {
		return Subscription{}, apperr.NotFound("subscription", req.ID)
	}
	path := "/v1/subscriptions/" + url.PathEscape(req.ID)
	var cur stSubscriptionItems
	if err := s.call(ctx, http.MethodGet, path, nil, "", s.account(), &cur); err != nil {
		return Subscription{}, err
	}
	if len(cur.Items.Data) != 1 {
		return Subscription{}, ErrInvalidState.WithMessage("subscription %s has %d items; Owletly subscriptions have one", req.ID, len(cur.Items.Data))
	}
	item := cur.Items.Data[0]
	product := expandable(item.Price.Product, nil)
	if product == "" {
		return Subscription{}, ErrInvalidState.WithMessage("subscription %s has no product on its price", req.ID)
	}
	n := req.Price.IntervalCount
	if n <= 0 {
		n = 1
	}
	f := url.Values{}
	f.Set("items[0][id]", item.ID)
	f.Set("items[0][price_data][currency]", strings.ToLower(req.Price.Amount.Currency))
	f.Set("items[0][price_data][unit_amount]", strconv.FormatInt(req.Price.Amount.Minor, 10))
	f.Set("items[0][price_data][product]", product)
	f.Set("items[0][price_data][recurring][interval]", req.Price.Interval)
	f.Set("items[0][price_data][recurring][interval_count]", strconv.Itoa(n))
	for i, id := range req.TaxRateIDs {
		f.Set("items[0][tax_rates]["+strconv.Itoa(i)+"]", id)
	}
	f.Set("proration_behavior", req.Proration)
	if req.Proration == ProrationAlwaysInvoice {
		f.Set("payment_behavior", "error_if_incomplete")
	}
	meta := maps.Clone(req.Metadata)
	if meta == nil {
		meta = map[string]string{}
	}
	if req.Price.Code != "" {
		meta["owletly_plan"] = req.Price.Code
	}
	setMeta(f, "metadata", meta)
	var ss stSubscription
	if err := s.call(ctx, http.MethodPost, path, f, req.IdempotencyKey, s.account(), &ss); err != nil {
		return Subscription{}, err
	}
	return fromStripeSub(&ss), nil
}

// ResumeSubscription implements SubscriptionResumer: POST /v1/subscriptions/{id} cancel_at_period_end=false (Stripe's
// own way to undo a cancellation scheduled at the period end; a subscription already canceled is refused by Stripe).
func (s *stripeProvider) ResumeSubscription(ctx context.Context, req ResumeSubscriptionRequest) (Subscription, error) {
	if err := validateSubscriptionResume(req); err != nil {
		return Subscription{}, err
	}
	if !strings.HasPrefix(req.ID, "sub_") {
		return Subscription{}, apperr.NotFound("subscription", req.ID)
	}
	var ss stSubscription
	if err := s.call(ctx, http.MethodPost, "/v1/subscriptions/"+url.PathEscape(req.ID), url.Values{"cancel_at_period_end": {"false"}},
		req.IdempotencyKey, s.account(), &ss); err != nil {
		return Subscription{}, err
	}
	return fromStripeSub(&ss), nil
}

// --- simulator ---------------------------------------------------------------------------------------------------------

// UpdateSubscription implements SubscriptionUpdater on the simulator: the price and metadata change; an upgrade
// (ProrationAlwaysInvoice with a higher price) is charged at once for the rest of the period (invoice.paid with the
// prorated amount and its tax, then subscription.updated); a failure configured with FailWith("subscription_update")
// refuses the update and changes nothing (Stripe's error_if_incomplete).
func (s *Simulator) UpdateSubscription(ctx context.Context, req SubscriptionUpdateRequest) (Subscription, error) {
	if err := s.requireRecurring("subscriptions"); err != nil {
		return Subscription{}, err
	}
	if err := validateSubscriptionUpdate(req, s.caps); err != nil {
		return Subscription{}, err
	}
	s.mu.Lock()
	fp := req.ID + "|" + strconv.FormatInt(req.Price.Amount.Minor, 10) + "|" + req.Proration
	// like Stripe: a key already used replays its stored result — a stored decline included — and a key reused with
	// other parameters is an idempotency error
	if k, ok := s.keys["subupdate|"+req.IdempotencyKey]; ok && k.err != nil {
		s.mu.Unlock()
		if k.fingerprint != fp {
			return Subscription{}, ErrIdempotencyConflict
		}
		return Subscription{}, k.err
	}
	if err := s.failure("subscription_update"); err != nil {
		if !IsRetryable(err) { // a refusal (not an outage) is stored under the key
			s.keys["subupdate|"+req.IdempotencyKey] = simKeyed{fingerprint: fp, err: err}
		}
		s.mu.Unlock()
		return Subscription{}, err
	}
	rec, ok := s.subs[req.ID]
	if !ok {
		s.mu.Unlock()
		return Subscription{}, apperr.NotFound("subscription", req.ID)
	}
	if rec.sub.Status == SubscriptionCanceled {
		s.mu.Unlock()
		return Subscription{}, ErrInvalidState.WithMessage("subscription %s is canceled", req.ID)
	}
	if _, found, err := s.keyed("subupdate", req.IdempotencyKey, fp); err != nil || found {
		out := cloneSub(rec.sub)
		s.mu.Unlock()
		return out, err
	}
	s.keys["subupdate|"+req.IdempotencyKey] = simKeyed{id: req.ID, fingerprint: fp}
	now := s.clk.Now()
	old := int64(0)
	if rec.sub.Price != nil {
		old = rec.sub.Price.Amount.Minor
	}
	price := req.Price
	price.Amount = money.New(price.Amount.Minor, strings.ToUpper(price.Amount.Currency))
	if price.IntervalCount == 0 {
		price.IntervalCount = 1
	}
	var prorated *money.Amount // the upgrade's charge for the rest of the period, tax included
	var proratedTax *InvoiceTax
	if req.Proration == ProrationAlwaysInvoice && price.Amount.Minor > old && rec.sub.CurrentPeriodStart != nil &&
		rec.sub.CurrentPeriodEnd != nil && rec.sub.Status != SubscriptionTrialing {
		total := rec.sub.CurrentPeriodEnd.Sub(*rec.sub.CurrentPeriodStart)
		rem := rec.sub.CurrentPeriodEnd.Sub(now)
		if rem > 0 && total > 0 {
			delta := price.Amount.Minor - old
			secs, tot := int64(rem.Seconds()), int64(total.Seconds())
			charge := (delta*secs + tot/2) / tot
			if charge > 0 {
				gross, tax := simInvoiceTax(money.New(charge, price.Amount.Currency), rec.taxRates)
				prorated, proratedTax = &gross, tax
			}
		}
	}
	if req.Price.Code == "" {
		price.Code = ""
	}
	rec.sub.Price = &price
	if rec.sub.Metadata == nil {
		rec.sub.Metadata = map[string]string{}
	}
	for k, v := range req.Metadata {
		rec.sub.Metadata[k] = v
	}
	if req.Price.Code != "" {
		rec.sub.Metadata["owletly_plan"] = req.Price.Code
	}
	if len(req.TaxRateIDs) > 0 {
		if rates, err := s.simTaxRates(req.TaxRateIDs); err == nil {
			rec.taxRates = rates
		}
	}
	var evs []Event
	if prorated != nil {
		// built from the subscription as updated, like Stripe's proration invoice (the update sets the price and
		// owletly_plan in the same call, so its subscription_details.metadata names the new plan): built before the
		// change, a move from growth to modules was mirrored as a growth invoice (BUG-0994)
		inv := s.subEvent(EventInvoicePaid, rec)
		inv.InvoiceID, inv.Status, inv.PeriodEnd = s.nextID("simin"), "paid", rec.sub.CurrentPeriodEnd
		inv.Amount, inv.InvoiceTax = prorated, proratedTax
		evs = append(evs, inv)
	}
	evs = append(evs, s.subEvent(EventSubscriptionUpdated, rec))
	pending := s.queue(rec.owner, evs...)
	out := cloneSub(rec.sub)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// ResumeSubscription implements SubscriptionResumer on the simulator: a cancellation scheduled at the period end is
// cleared (subscription.updated, like Stripe); resuming a subscription that is not scheduled to end changes nothing
// and delivers nothing; a canceled subscription cannot be resumed; FailWith("subscription_resume") refuses it.
func (s *Simulator) ResumeSubscription(ctx context.Context, req ResumeSubscriptionRequest) (Subscription, error) {
	if err := s.requireRecurring("subscriptions"); err != nil {
		return Subscription{}, err
	}
	if err := validateSubscriptionResume(req); err != nil {
		return Subscription{}, err
	}
	s.mu.Lock()
	if err := s.failure("subscription_resume"); err != nil {
		s.mu.Unlock()
		return Subscription{}, err
	}
	rec, ok := s.subs[req.ID]
	if !ok {
		s.mu.Unlock()
		return Subscription{}, apperr.NotFound("subscription", req.ID)
	}
	if rec.sub.Status == SubscriptionCanceled {
		s.mu.Unlock()
		return Subscription{}, ErrInvalidState.WithMessage("subscription %s is canceled", req.ID)
	}
	// like Stripe: a key already used replays and applies nothing again
	if _, found, err := s.keyed("subresume", req.IdempotencyKey, req.ID); err != nil || found {
		out := cloneSub(rec.sub)
		s.mu.Unlock()
		return out, err
	}
	s.keys["subresume|"+req.IdempotencyKey] = simKeyed{id: req.ID, fingerprint: req.ID}
	var pending []int
	if rec.sub.CancelAtPeriodEnd {
		rec.sub.CancelAtPeriodEnd = false
		pending = s.queue(rec.owner, s.subEvent(EventSubscriptionUpdated, rec))
	}
	out := cloneSub(rec.sub)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}
