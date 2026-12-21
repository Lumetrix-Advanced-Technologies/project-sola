package payment

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Stripe webhooks: Stripe-Signature (t=…, v1=HMAC-SHA256(endpoint secret, "t.payload"), several v1 values
// possible, constant-time compare, 300 s tolerance) is verified on the raw body BEFORE anything is parsed;
// then the event is mapped onto a normalised Event. Unmapped types come back as EventIgnored (verified): the
// owner acknowledges them with 200 and drops them.

type stEvent struct {
	ID       string `json:"id"`
	Object   string `json:"object"`
	Type     string `json:"type"`
	Created  int64  `json:"created"`
	Livemode bool   `json:"livemode"`
	Account  string `json:"account"`
	Data     struct {
		Object json.RawMessage `json:"object"`
	} `json:"data"`
}

type stDispute struct {
	ID            string            `json:"id"`
	Amount        int64             `json:"amount"`
	Currency      string            `json:"currency"`
	Charge        json.RawMessage   `json:"charge"`
	PaymentIntent json.RawMessage   `json:"payment_intent"`
	Status        string            `json:"status"`
	Reason        string            `json:"reason"`
	Metadata      map[string]string `json:"metadata"`
}

type stInvoice struct {
	ID                  string            `json:"id"`
	Customer            json.RawMessage   `json:"customer"`
	Subscription        json.RawMessage   `json:"subscription"`
	Status              string            `json:"status"`
	AmountPaid          int64             `json:"amount_paid"`
	AmountDue           int64             `json:"amount_due"`
	Currency            string            `json:"currency"`
	AttemptCount        int               `json:"attempt_count"`
	BillingReason       string            `json:"billing_reason"`
	HostedInvoiceURL    string            `json:"hosted_invoice_url"`
	PaymentIntent       json.RawMessage   `json:"payment_intent"` // id, or the object when expanded (API 2024-06-20)
	Metadata            map[string]string `json:"metadata"`
	SubscriptionDetails *struct {
		Metadata map[string]string `json:"metadata"`
	} `json:"subscription_details"`
	Lines struct {
		Data []struct {
			Period struct {
				Start int64 `json:"start"`
				End   int64 `json:"end"`
			} `json:"period"`
			Amount    int64    `json:"amount"`
			Proration bool     `json:"proration"`
			Type      string   `json:"type"` // subscription | invoiceitem
			Price     *stPrice `json:"price"`
		} `json:"data"`
	} `json:"lines"`
	LastFinalizationError *struct {
		Code string `json:"code"`
	} `json:"last_finalization_error"`
	// Tax (API 2024-06-20): totals and the amount per tax rate (tax_rate is an id unless expanded).
	Total             *int64 `json:"total"`
	TotalExcludingTax *int64 `json:"total_excluding_tax"`
	Tax               *int64 `json:"tax"`
	TotalTaxAmounts   []struct {
		Amount           int64           `json:"amount"`
		Inclusive        bool            `json:"inclusive"`
		TaxRate          json.RawMessage `json:"tax_rate"`
		TaxableAmount    int64           `json:"taxable_amount"`
		TaxabilityReason string          `json:"taxability_reason"`
	} `json:"total_tax_amounts"`
}

// priceCodes returns the codes of the prices an invoice charges (as Price.Code: the price's owletly_plan metadata, else
// its lookup key), the subscription's own period lines first, then the other lines that charge (the new price of a
// plan switched mid-period). A credit for unused time (a negative proration line) is on the price switched away from,
// so it names nothing. BUG-0474: after a plan switch in the customer portal the subscription metadata the invoice
// carries still names the old plan; these codes name the plan actually charged.
func (inv *stInvoice) priceCodes() []string {
	var own, other, out []string
	for _, l := range inv.Lines.Data {
		switch {
		case l.Price == nil || l.Amount < 0:
		case l.Type == "subscription" && !l.Proration:
			own = append(own, l.Price.code())
		default:
			other = append(other, l.Price.code())
		}
	}
	for _, c := range append(own, other...) {
		if c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// invoiceTax maps the tax Stripe reports on an invoice (nil when it reports none).
func (inv *stInvoice) invoiceTax() *InvoiceTax {
	if inv.Tax == nil && len(inv.TotalTaxAmounts) == 0 {
		return nil
	}
	out := &InvoiceTax{}
	for _, t := range inv.TotalTaxAmounts {
		line := InvoiceTaxLine{AmountMinor: t.Amount, TaxableMinor: t.TaxableAmount, Inclusive: t.Inclusive, TaxableReason: t.TaxabilityReason}
		var rate stTaxRate
		line.TaxRateID = expandable(t.TaxRate, &rate)
		if rate.ID != "" {
			line.RateBps = int(rate.Percentage*100 + 0.5)
		}
		out.TaxMinor += t.Amount
		out.Lines = append(out.Lines, line)
	}
	if inv.Tax != nil {
		out.TaxMinor = *inv.Tax
	}
	switch {
	case inv.TotalExcludingTax != nil:
		out.ExcludingTaxMinor = *inv.TotalExcludingTax
	case inv.Total != nil:
		out.ExcludingTaxMinor = *inv.Total - out.TaxMinor
	}
	return out
}

type stPayoutObj struct {
	stPayout
	Metadata map[string]string `json:"metadata"`
}

// ParseWebhook implements Provider.
func (s *stripeProvider) ParseWebhook(in WebhookInput) (Event, error) {
	if len(s.creds.WebhookSecrets) == 0 {
		return Event{}, ikit.NotConfigured("payment.stripe", "missing credential webhook_secret")
	}
	if _, err := VerifyTimestamped(in.Header.Get(StripeSignatureHeader), in.Body, s.creds.WebhookSecrets, s.tolerance, s.clk.Now()); err != nil {
		return Event{}, err
	}
	return parseStripeEvent(in.Body)
}

// parseStripeEvent maps a VERIFIED event body.
func parseStripeEvent(body []byte) (Event, error) {
	var raw stEvent
	if err := json.Unmarshal(body, &raw); err != nil {
		return Event{}, apperr.BadRequest("invalid_payload", "stripe event: "+err.Error())
	}
	if raw.ID == "" || raw.Type == "" || len(raw.Data.Object) == 0 {
		return Event{}, apperr.BadRequest("invalid_payload", "stripe event: id, type and data.object are required")
	}
	ev := Event{ID: raw.ID, Type: EventIgnored, ProviderType: raw.Type, Provider: NameStripe, Mode: stripeMode(raw.Livemode),
		Verified: true, CreatedAt: time.Unix(raw.Created, 0).UTC(), Account: raw.Account}
	obj := raw.Data.Object
	switch raw.Type {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded", "checkout.session.async_payment_failed", "checkout.session.expired":
		var cs stSession
		if err := json.Unmarshal(obj, &cs); err != nil {
			return Event{}, badObject(raw.Type, err)
		}
		a := (&stripeProvider{}).fromSession(&cs)
		ev.AttemptID, ev.PaymentID, ev.CustomerID, ev.SubscriptionID = cs.ID, a.PaymentID, a.CustomerID, a.SubscriptionID
		ev.Reference, ev.Status, ev.Amount = cs.ClientReferenceID, a.Status, amountPtr(cs.AmountTotal, cs.Currency)
		ev.Metadata = maps.Clone(cs.Metadata)
		switch raw.Type {
		case "checkout.session.completed":
			ev.Type = EventCheckoutCompleted
		case "checkout.session.async_payment_succeeded":
			ev.Type, ev.Status = EventPaymentSucceeded, StatusCaptured
		case "checkout.session.async_payment_failed":
			ev.Type, ev.Status = EventPaymentFailed, StatusFailed
		default:
			ev.Type, ev.Status = EventPaymentExpired, StatusExpired
		}
	case "payment_intent.succeeded", "payment_intent.payment_failed", "payment_intent.amount_capturable_updated", "payment_intent.canceled":
		var pi stPaymentIntent
		if err := json.Unmarshal(obj, &pi); err != nil {
			return Event{}, badObject(raw.Type, err)
		}
		ev.PaymentID, ev.ChargeID, ev.CustomerID = pi.ID, expandable(pi.LatestCharge, nil), expandable(pi.Customer, nil)
		ev.Metadata = maps.Clone(pi.Metadata)
		switch raw.Type {
		case "payment_intent.succeeded":
			ev.Type, ev.Status, ev.Amount = EventPaymentSucceeded, StatusCaptured, amountPtr(pi.AmountReceived, pi.Currency)
		case "payment_intent.payment_failed":
			ev.Type, ev.Status, ev.Amount = EventPaymentFailed, StatusFailed, amountPtr(pi.Amount, pi.Currency)
			if e := pi.LastPaymentError; e != nil {
				ev.FailureCode = orStr(e.DeclineCode, e.Code)
			}
		case "payment_intent.amount_capturable_updated":
			ev.Type, ev.Status, ev.Amount = EventPaymentAuthorised, StatusAuthorised, amountPtr(pi.AmountCapturable, pi.Currency)
		default:
			ev.Type, ev.Status, ev.Amount = EventPaymentVoided, StatusVoided, amountPtr(pi.Amount, pi.Currency)
		}
	case "charge.refunded":
		var ch stCharge
		if err := json.Unmarshal(obj, &ch); err != nil {
			return Event{}, badObject(raw.Type, err)
		}
		ev.Type, ev.ChargeID, ev.PaymentID = EventPaymentRefunded, ch.ID, expandable(ch.PaymentIntent, nil)
		ev.Amount, ev.Metadata = amountPtr(ch.AmountRefunded, ch.Currency), maps.Clone(ch.Metadata)
		ev.Status = StatusPartiallyRefunded
		if ch.Refunded {
			ev.Status = StatusRefunded
		}
	case "charge.dispute.created", "charge.dispute.closed":
		var dp stDispute
		if err := json.Unmarshal(obj, &dp); err != nil {
			return Event{}, badObject(raw.Type, err)
		}
		ev.Type, ev.DisputeID, ev.ChargeID, ev.PaymentID = EventDisputeOpened, dp.ID, expandable(dp.Charge, nil), expandable(dp.PaymentIntent, nil)
		ev.Status, ev.Amount, ev.Metadata = dp.Status, amountPtr(dp.Amount, dp.Currency), maps.Clone(dp.Metadata)
		if raw.Type == "charge.dispute.closed" {
			ev.Type = EventDisputeClosed
		}
	case "account.updated":
		var a stAccount
		if err := json.Unmarshal(obj, &a); err != nil {
			return Event{}, badObject(raw.Type, err)
		}
		st := fromStripeAccount(&a)
		ev.Type, ev.AccountState = EventAccountUpdated, &st
		ev.Account = orStr(ev.Account, a.ID)
		switch {
		case a.ChargesEnabled:
			ev.Status = "enabled"
		case a.DetailsSubmitted:
			ev.Status = "pending"
		default:
			ev.Status = "onboarding"
		}
	case "invoice.paid", "invoice.payment_failed", "invoice.payment_action_required":
		var inv stInvoice
		if err := json.Unmarshal(obj, &inv); err != nil {
			return Event{}, badObject(raw.Type, err)
		}
		ev.InvoiceID, ev.CustomerID, ev.SubscriptionID = inv.ID, expandable(inv.Customer, nil), expandable(inv.Subscription, nil)
		ev.Status = inv.Status
		ev.Metadata = maps.Clone(inv.Metadata)
		if inv.SubscriptionDetails != nil && len(inv.SubscriptionDetails.Metadata) > 0 {
			ev.Metadata = maps.Clone(inv.SubscriptionDetails.Metadata)
		}
		if n := len(inv.Lines.Data); n > 0 {
			ev.PeriodEnd = unix(inv.Lines.Data[n-1].Period.End)
		}
		ev.InvoiceTax = inv.invoiceTax()
		ev.PriceCodes = inv.priceCodes()
		ev.HostedURL = inv.HostedInvoiceURL
		ev.PaymentID = expandable(inv.PaymentIntent, nil)
		switch raw.Type {
		case "invoice.paid":
			ev.Type, ev.Amount = EventInvoicePaid, amountPtr(inv.AmountPaid, inv.Currency)
		case "invoice.payment_action_required":
			// a renewal the card issuer wants the customer to authenticate (3-D Secure): the PaymentIntent is
			// requires_action; Stripe sends invoice.payment_failed too (stripe-bd-cardholders.md §5, BUG-0567)
			ev.Type, ev.Amount, ev.FailureCode = EventInvoiceActionRequired, amountPtr(inv.AmountDue, inv.Currency), "authentication_required"
		default:
			ev.Type, ev.Amount, ev.FailureCode = EventInvoicePaymentFailed, amountPtr(inv.AmountDue, inv.Currency), "payment_failed"
			if inv.LastFinalizationError != nil {
				ev.FailureCode = inv.LastFinalizationError.Code
			}
		}
	case "customer.subscription.created", "customer.subscription.updated", "customer.subscription.deleted":
		var ss stSubscription
		if err := json.Unmarshal(obj, &ss); err != nil {
			return Event{}, badObject(raw.Type, err)
		}
		sub := fromStripeSub(&ss)
		ev.SubscriptionID, ev.CustomerID, ev.InvoiceID, ev.Status = sub.ID, sub.CustomerID, sub.LatestInvoiceID, sub.Status
		ev.Subscription, ev.Metadata = &sub, maps.Clone(sub.Metadata)
		if sub.Price != nil {
			a := sub.Price.Amount
			ev.Amount = &a
		}
		ev.Type = map[string]string{"customer.subscription.created": EventSubscriptionCreated,
			"customer.subscription.updated": EventSubscriptionUpdated, "customer.subscription.deleted": EventSubscriptionDeleted}[raw.Type]
	case "payout.paid":
		var po stPayoutObj
		if err := json.Unmarshal(obj, &po); err != nil {
			return Event{}, badObject(raw.Type, err)
		}
		ev.Type, ev.PayoutID, ev.Status, ev.Amount, ev.Metadata = EventPayoutPaid, po.ID, po.Status, amountPtr(po.Amount, po.Currency), maps.Clone(po.Metadata)
	}
	routing(&ev)
	return ev, nil
}

func badObject(typ string, err error) error {
	return apperr.BadRequest("invalid_payload", "stripe "+typ+": "+err.Error())
}

func amountPtr(minor int64, currency string) *money.Amount {
	if currency == "" {
		return nil
	}
	a := money.New(minor, strings.ToUpper(currency))
	return &a
}

// routing copies the owletly_* metadata into the routing hints.
func routing(ev *Event) {
	if ev.Metadata == nil {
		return
	}
	if t, err := uuid.Parse(ev.Metadata[MetaTenant]); err == nil {
		ev.TenantID = t
	}
	ev.Owner = ev.Metadata[MetaOwner]
	if ev.Reference == "" {
		ev.Reference = ev.Metadata[MetaReference]
	}
}
