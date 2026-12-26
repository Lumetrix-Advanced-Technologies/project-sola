package payment

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Flow A on Stripe Billing (the team's own Stripe account: no Stripe-Account header). Customers, subscription
// Checkout Sessions (mode=subscription, inline recurring price_data or a dashboard price id), subscription
// retrieve / cancel, and the hosted customer portal. Billing mirrors state from verified webhooks and
// RetrieveSubscription, never from a client redirect.

type stCustomer struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Email           string `json:"email"`
	Created         int64  `json:"created"`
	InvoiceSettings struct {
		Footer string `json:"footer"`
	} `json:"invoice_settings"`
}

func (c stCustomer) customer() Customer {
	return Customer{ID: c.ID, Name: c.Name, Email: c.Email, CreatedAt: time.Unix(c.Created, 0).UTC(), InvoiceFooter: c.InvoiceSettings.Footer}
}

type stPrice struct {
	ID         string `json:"id"`
	UnitAmount int64  `json:"unit_amount"`
	Currency   string `json:"currency"`
	Nickname   string `json:"nickname"`
	LookupKey  string `json:"lookup_key"`
	Recurring  *struct {
		Interval      string `json:"interval"`
		IntervalCount int    `json:"interval_count"`
	} `json:"recurring"`
	Metadata map[string]string `json:"metadata"`
}

// code is a price's Owletly plan code (Price.Code): its owletly_plan metadata, else its lookup key. Inline price_data
// carries neither (Owletly puts owletly_plan on the product and the subscription instead).
func (p *stPrice) code() string {
	return orStr(p.Metadata["owletly_plan"], p.LookupKey)
}

type stSubscription struct {
	ID                 string            `json:"id"`
	Customer           json.RawMessage   `json:"customer"`
	Status             string            `json:"status"`
	CurrentPeriodStart int64             `json:"current_period_start"`
	CurrentPeriodEnd   int64             `json:"current_period_end"`
	TrialEnd           int64             `json:"trial_end"`
	CancelAtPeriodEnd  bool              `json:"cancel_at_period_end"`
	CanceledAt         int64             `json:"canceled_at"`
	LatestInvoice      json.RawMessage   `json:"latest_invoice"`
	Metadata           map[string]string `json:"metadata"`
	Items              struct {
		Data []struct {
			Price stPrice `json:"price"`
		} `json:"data"`
	} `json:"items"`
}

func subStatus(s string) string {
	switch s {
	case "trialing":
		return SubscriptionTrialing
	case "active":
		return SubscriptionActive
	case "past_due":
		return SubscriptionPastDue
	case "unpaid":
		return SubscriptionUnpaid
	case "canceled", "incomplete_expired":
		return SubscriptionCanceled
	}
	return SubscriptionIncomplete // incomplete | paused | unknown
}

func fromStripeSub(ss *stSubscription) Subscription {
	out := Subscription{ID: ss.ID, CustomerID: expandable(ss.Customer, nil), Status: subStatus(ss.Status),
		CurrentPeriodStart: unix(ss.CurrentPeriodStart), CurrentPeriodEnd: unix(ss.CurrentPeriodEnd), TrialEnd: unix(ss.TrialEnd),
		CancelAtPeriodEnd: ss.CancelAtPeriodEnd, CanceledAt: unix(ss.CanceledAt), LatestInvoiceID: expandable(ss.LatestInvoice, nil),
		Metadata: maps.Clone(ss.Metadata)}
	if len(ss.Items.Data) > 0 {
		p := ss.Items.Data[0].Price
		price := Price{Code: p.code(), Name: p.Nickname,
			Amount: money.New(p.UnitAmount, cur(p.Currency)), ProviderPriceID: p.ID}
		if p.Recurring != nil {
			price.Interval, price.IntervalCount = p.Recurring.Interval, p.Recurring.IntervalCount
		}
		out.Price = &price
	}
	return out
}

// CreateCustomer implements Provider.
func (s *stripeProvider) CreateCustomer(ctx context.Context, req CustomerRequest) (Customer, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Customer{}, err
	}
	f := url.Values{}
	if req.Name != "" {
		f.Set("name", req.Name)
	}
	if req.Email != "" {
		f.Set("email", req.Email)
	}
	if req.Phone != "" {
		f.Set("phone", req.Phone)
	}
	if req.InvoiceFooter != "" {
		f.Set("invoice_settings[footer]", req.InvoiceFooter)
	}
	setMeta(f, "metadata", simMeta(req.TenantID, OwnerBilling, PurposeCustomer, req.Reference, req.Metadata))
	var c stCustomer
	if err := s.call(ctx, http.MethodPost, "/v1/customers", f, req.IdempotencyKey, s.account(), &c); err != nil {
		return Customer{}, err
	}
	return c.customer(), nil
}

// UpdateCustomer implements Provider: POST /v1/customers/{id} with the new invoice_settings[footer]. Stripe prints
// the customer's footer on every invoice it finalises from then on (billing refreshes it when the issuer setting
// changes, beta E15). No idempotency key: the request sets a value and replaying it is harmless.
func (s *stripeProvider) UpdateCustomer(ctx context.Context, req UpdateCustomerRequest) (Customer, error) {
	if req.CustomerID == "" {
		return Customer{}, apperr.Invalid("invalid customer update", apperr.Field("customer_id", "required", "the customer id is required"))
	}
	f := url.Values{}
	f.Set("invoice_settings[footer]", req.InvoiceFooter)
	var c stCustomer
	if err := s.call(ctx, http.MethodPost, "/v1/customers/"+url.PathEscape(req.CustomerID), f, "", s.account(), &c); err != nil {
		return Customer{}, err
	}
	return c.customer(), nil
}

// CreateSubscriptionCheckout implements Provider: a Checkout Session in subscription mode.
func (s *stripeProvider) CreateSubscriptionCheckout(ctx context.Context, req SubscriptionCheckoutRequest) (Attempt, error) {
	if err := validateSubscriptionCheckout(req, stripeCapabilities()); err != nil {
		return Attempt{}, err
	}
	f := url.Values{}
	f.Set("mode", "subscription")
	f.Set("customer", req.CustomerID)
	f.Set("success_url", req.SuccessURL)
	f.Set("cancel_url", req.CancelURL)
	f.Set("client_reference_id", req.Reference)
	f.Set("line_items[0][quantity]", "1")
	if req.Price.ProviderPriceID != "" {
		f.Set("line_items[0][price]", req.Price.ProviderPriceID)
	} else {
		n := req.Price.IntervalCount
		if n <= 0 {
			n = 1
		}
		f.Set("line_items[0][price_data][currency]", strings.ToLower(req.Price.Amount.Currency))
		f.Set("line_items[0][price_data][unit_amount]", strconv.FormatInt(req.Price.Amount.Minor, 10))
		f.Set("line_items[0][price_data][recurring][interval]", req.Price.Interval)
		f.Set("line_items[0][price_data][recurring][interval_count]", strconv.Itoa(n))
		f.Set("line_items[0][price_data][product_data][name]", req.Price.Name)
		if req.Price.Code != "" {
			f.Set("line_items[0][price_data][product_data][metadata][owletly_plan]", req.Price.Code)
		}
	}
	for i, id := range req.TaxRateIDs {
		f.Set("line_items[0][tax_rates]["+strconv.Itoa(i)+"]", id)
	}
	if req.TrialDays > 0 {
		f.Set("subscription_data[trial_period_days]", strconv.Itoa(req.TrialDays))
	}
	if req.BillingAddressRequired {
		f.Set("billing_address_collection", "required")
	}
	meta := simMeta(req.TenantID, orStr(req.Owner, OwnerBilling), PurposeSubscription, req.Reference, req.Metadata)
	if req.Price.Code != "" {
		meta["owletly_plan"] = req.Price.Code
	}
	setMeta(f, "metadata", meta)
	setMeta(f, "subscription_data[metadata]", meta)
	var cs stSession
	if err := s.call(ctx, http.MethodPost, "/v1/checkout/sessions", f, req.IdempotencyKey, s.account(), &cs); err != nil {
		return Attempt{}, err
	}
	a := s.fromSession(&cs)
	if a.NextAction.Type != NextActionRedirect {
		return Attempt{}, ErrRejected.WithMessage("stripe returned no checkout URL")
	}
	return a, nil
}

// RetrieveSubscription implements Provider.
func (s *stripeProvider) RetrieveSubscription(ctx context.Context, id string) (Subscription, error) {
	if !strings.HasPrefix(id, "sub_") {
		return Subscription{}, apperr.NotFound("subscription", id)
	}
	var ss stSubscription
	if err := s.call(ctx, http.MethodGet, "/v1/subscriptions/"+url.PathEscape(id), nil, "", s.account(), &ss); err != nil {
		return Subscription{}, err
	}
	return fromStripeSub(&ss), nil
}

// CancelSubscription implements Provider: at the period end (POST cancel_at_period_end=true) or now (DELETE).
func (s *stripeProvider) CancelSubscription(ctx context.Context, req CancelSubscriptionRequest) (Subscription, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Subscription{}, err
	}
	if !strings.HasPrefix(req.ID, "sub_") {
		return Subscription{}, apperr.NotFound("subscription", req.ID)
	}
	var ss stSubscription
	path := "/v1/subscriptions/" + url.PathEscape(req.ID)
	var err error
	if req.AtPeriodEnd {
		err = s.call(ctx, http.MethodPost, path, url.Values{"cancel_at_period_end": {"true"}}, req.IdempotencyKey, s.account(), &ss)
	} else {
		err = s.call(ctx, http.MethodDelete, path, nil, "", s.account(), &ss)
	}
	if err != nil {
		return Subscription{}, err
	}
	return fromStripeSub(&ss), nil
}

// CustomerPortal implements Provider (a billing portal session).
func (s *stripeProvider) CustomerPortal(ctx context.Context, req PortalRequest) (PortalSession, error) {
	if req.CustomerID == "" {
		return PortalSession{}, apperr.Invalid("invalid portal request", apperr.Field("customer_id", "required", "customer_id is required"))
	}
	if err := validURL("return_url", req.ReturnURL, true); err != nil {
		return PortalSession{}, err
	}
	var out struct {
		URL string `json:"url"`
	}
	f := url.Values{"customer": {req.CustomerID}, "return_url": {req.ReturnURL}}
	if err := s.call(ctx, http.MethodPost, "/v1/billing_portal/sessions", f, "", s.account(), &out); err != nil {
		return PortalSession{}, err
	}
	return PortalSession{URL: out.URL}, nil
}

// RetrieveInvoice implements InvoiceRetriever: the invoice with its PaymentIntent expanded, so billing can tell a
// renewal that waits for the customer's authentication (requires_action, 3-D Secure) from a declined card, and
// read the hosted invoice page Stripe sends the customer to (pull-to-verify before an invoice link reaches the
// owner, D-057; BUG-0567).
func (s *stripeProvider) RetrieveInvoice(ctx context.Context, id string) (ProviderInvoice, error) {
	if !strings.HasPrefix(id, "in_") {
		return ProviderInvoice{}, apperr.NotFound("invoice", id)
	}
	var inv stInvoice
	if err := s.call(ctx, http.MethodGet, "/v1/invoices/"+url.PathEscape(id), url.Values{"expand[]": {"payment_intent"}}, "", s.account(), &inv); err != nil {
		return ProviderInvoice{}, err
	}
	out := ProviderInvoice{ID: inv.ID, CustomerID: expandable(inv.Customer, nil), SubscriptionID: expandable(inv.Subscription, nil),
		Status: inv.Status, AmountDue: amountPtr(inv.AmountDue, inv.Currency), HostedURL: inv.HostedInvoiceURL, Metadata: maps.Clone(inv.Metadata)}
	if inv.SubscriptionDetails != nil && len(inv.SubscriptionDetails.Metadata) > 0 {
		out.Metadata = maps.Clone(inv.SubscriptionDetails.Metadata)
	}
	var pi struct {
		Status string `json:"status"`
	}
	expandable(inv.PaymentIntent, &pi)
	out.ActionRequired = inv.Status == "open" && pi.Status == "requires_action"
	return out, nil
}
