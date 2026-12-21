package payment

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

func TestPercentString(t *testing.T) {
	for bps, want := range map[int]string{1000: "10", 1500: "15", 750: "7.5", 0: "0", 5: "0.05", 10000: "100", 1234: "12.34"} {
		if got := percentString(bps); got != want {
			t.Errorf("percentString(%d) = %q, want %q", bps, got, want)
		}
	}
}

// Stripe tax_rates: created once per Owletly rate key (form fields, idempotency key, the team's own account), then
// attached to the subscription Checkout Session's line; invoices report the tax back through verified webhooks.
func TestStripeTaxRatesOnSubscriptionCheckout(t *testing.T) {
	ctx := context.Background()
	e := newStripeEnv(t)
	p := e.provider(t, nil)
	var _ TaxRates = p
	if _, ok := AsTaxRates(p); !ok {
		t.Fatal("the Stripe adapter must hold tax rates")
	}
	e.fake.reply(http.MethodPost, "/v1/tax_rates", 200, map[string]any{"id": "txr_gst10", "object": "tax_rate", "active": true,
		"inclusive": false, "percentage": 10.0, "display_name": "GST"})
	tk := key(t, PurposeTaxRate, "AU_GST.GST10.1000.exclusive", 1, "")
	tr, err := p.EnsureTaxRate(ctx, TaxRateRequest{IdempotencyKey: tk, TenantID: tenantA, Key: "AU_GST:GST10:1000:exclusive",
		DisplayName: "GST", Description: "GST 10% (AU_GST GST10)", RateBps: 1000, Country: "au", TaxType: "GST"})
	if err != nil || tr.ID != "txr_gst10" || tr.RateBps != 1000 || tr.Inclusive || tr.Key != "AU_GST:GST10:1000:exclusive" {
		t.Fatalf("tax rate %+v %v", tr, err)
	}
	c := e.fake.last()
	assertHeaders(t, c, tk, "")
	assertForm(t, c, map[string]string{"display_name": "GST", "percentage": "10", "inclusive": "false", "country": "AU",
		"tax_type": "gst", "description": "GST 10% (AU_GST GST10)", "metadata[owletly_tax_key]": "AU_GST:GST10:1000:exclusive",
		"metadata[owletly_owner]": OwnerBilling, "metadata[owletly_purpose]": PurposeTaxRate, "jurisdiction": ""})

	// an inclusive 7.5 % VAT-style rate renders a decimal percentage; an unknown tax_type is left out
	e.fake.reply(http.MethodPost, "/v1/tax_rates", 200, map[string]any{"id": "txr_incl", "active": true, "inclusive": true, "percentage": 7.5})
	if tr, err := p.EnsureTaxRate(ctx, TaxRateRequest{IdempotencyKey: key(t, PurposeTaxRate, "x", 1, ""), TenantID: tenantA, Key: "X:Y:750:inclusive",
		DisplayName: "VAT", RateBps: 750, Inclusive: true, TaxType: "sales_tax"}); err != nil || !tr.Inclusive {
		t.Fatalf("inclusive %+v %v", tr, err)
	}
	assertForm(t, e.fake.last(), map[string]string{"percentage": "7.5", "inclusive": "true", "tax_type": "", "country": ""})

	// invalid requests never reach Stripe
	n := len(e.fake.all())
	for name, req := range map[string]TaxRateRequest{
		"no key":        {IdempotencyKey: tk, Key: "", DisplayName: "GST", RateBps: 1000},
		"rate > 100 %":  {IdempotencyKey: tk, Key: "k:k", DisplayName: "GST", RateBps: 10001},
		"no name":       {IdempotencyKey: tk, Key: "k:k", RateBps: 1000},
		"bad country":   {IdempotencyKey: tk, Key: "k:k", DisplayName: "GST", RateBps: 1000, Country: "AUS"},
		"no idempotent": {Key: "k:k", DisplayName: "GST", RateBps: 1000},
	} {
		if _, err := p.EnsureTaxRate(ctx, req); apperr.From(err).Kind != apperr.KindInvalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(e.fake.all()) != n {
		t.Fatal("an invalid tax rate request reached Stripe")
	}

	// the subscription checkout attaches the rate(s) to its line
	sess := openSession("cs_tax")
	sess["mode"], sess["customer"], sess["url"] = "subscription", "cus_1", "https://checkout.stripe.com/c/pay/cs_tax"
	e.fake.reply(http.MethodPost, "/v1/checkout/sessions", 200, sess)
	sk := key(t, PurposeSubscription, "tenant-a", 1, "")
	if _, err := p.CreateSubscriptionCheckout(ctx, SubscriptionCheckoutRequest{IdempotencyKey: sk, TenantID: tenantA, Owner: OwnerBilling,
		Reference: "chk_1", CustomerID: "cus_1", Price: Price{Code: "growth", Name: "Owletly Growth", Amount: money.New(5900, "AUD"),
			Interval: IntervalMonth}, SuccessURL: "https://console.test/b", CancelURL: "https://console.test/b",
		TaxRateIDs: []string{"txr_gst10"}}); err != nil {
		t.Fatal(err)
	}
	assertForm(t, e.fake.last(), map[string]string{"line_items[0][tax_rates][0]": "txr_gst10", "line_items[0][tax_rates][1]": "",
		"line_items[0][price_data][unit_amount]": "5900"})
	// without tax rates no tax field is sent
	if _, err := p.CreateSubscriptionCheckout(ctx, SubscriptionCheckoutRequest{IdempotencyKey: key(t, PurposeSubscription, "tenant-a", 2, ""),
		TenantID: tenantA, Owner: OwnerBilling, Reference: "chk_2", CustomerID: "cus_1", Price: Price{Code: "growth", Name: "Owletly Growth",
			Amount: money.New(5900, "AUD"), Interval: IntervalMonth}, SuccessURL: "https://console.test/b", CancelURL: "https://console.test/b"}); err != nil {
		t.Fatal(err)
	}
	for k := range e.fake.last().Form {
		if strings.Contains(k, "tax_rates") {
			t.Fatalf("unexpected %s", k)
		}
	}
}

func TestStripeInvoiceWebhookCarriesTax(t *testing.T) {
	e := newStripeEnv(t)
	p := e.provider(t, nil)
	inv := map[string]any{"id": "in_tax", "object": "invoice", "customer": "cus_1", "subscription": "sub_1", "status": "paid",
		"amount_paid": 6490, "amount_due": 6490, "currency": "aud", "total": 6490, "total_excluding_tax": 5900, "tax": 590,
		"total_tax_amounts": []any{map[string]any{"amount": 590, "inclusive": false, "tax_rate": "txr_gst10", "taxable_amount": 5900,
			"taxability_reason": "standard_rated"}},
		"lines": map[string]any{"data": []any{map[string]any{"period": map[string]any{"start": stripeTestNowUTC, "end": stripeTestNowUTC + 86400*30}}}}}
	now := time.Unix(stripeTestNowUTC, 0)
	ev, err := p.ParseWebhook(signed(testStripeHook, now, stripeEvent(t, "evt_in_tax", "invoice.paid", "", inv)))
	if err != nil {
		t.Fatal(err)
	}
	tx := ev.InvoiceTax
	if ev.Type != EventInvoicePaid || ev.Amount == nil || ev.Amount.Minor != 6490 || tx == nil || tx.TaxMinor != 590 ||
		tx.ExcludingTaxMinor != 5900 || len(tx.Lines) != 1 || tx.Lines[0].TaxRateID != "txr_gst10" || tx.Lines[0].AmountMinor != 590 ||
		tx.Lines[0].TaxableMinor != 5900 || tx.Lines[0].Inclusive {
		t.Fatalf("event %+v tax %+v", ev, tx)
	}
	// an expanded tax rate carries its percentage; total minus tax when total_excluding_tax is absent
	inv2 := map[string]any{"id": "in_tax2", "object": "invoice", "customer": "cus_1", "status": "paid", "amount_paid": 5900, "currency": "aud",
		"total": 5900, "tax": 536, "total_tax_amounts": []any{map[string]any{"amount": 536, "inclusive": true,
			"tax_rate": map[string]any{"id": "txr_incl", "object": "tax_rate", "percentage": 10.0, "inclusive": true}}}}
	ev, err = p.ParseWebhook(signed(testStripeHook, now, stripeEvent(t, "evt_in_tax2", "invoice.paid", "", inv2)))
	if err != nil || ev.InvoiceTax == nil || ev.InvoiceTax.ExcludingTaxMinor != 5364 || ev.InvoiceTax.Lines[0].RateBps != 1000 ||
		ev.InvoiceTax.Lines[0].TaxRateID != "txr_incl" || !ev.InvoiceTax.Lines[0].Inclusive {
		t.Fatalf("expanded %+v %v", ev.InvoiceTax, err)
	}
	// an invoice without tax fields reports none
	inv3 := map[string]any{"id": "in_notax", "object": "invoice", "customer": "cus_1", "status": "paid", "amount_paid": 5900, "currency": "aud"}
	if ev, err := p.ParseWebhook(signed(testStripeHook, now, stripeEvent(t, "evt_in_notax", "invoice.paid", "", inv3))); err != nil || ev.InvoiceTax != nil {
		t.Fatalf("no tax %+v %v", ev.InvoiceTax, err)
	}
}

// The simulator behaves like Stripe Billing: an exclusive rate adds tax on top of the price on every invoice, an
// inclusive one carves it out; the invoice events report it.
func TestSimulatorAppliesTaxRates(t *testing.T) {
	ctx := context.Background()
	s, h, clk := newSim(t, NameStripe)
	if _, ok := AsTaxRates(s); !ok {
		t.Fatal("the simulator must hold tax rates")
	}
	gst, err := s.EnsureTaxRate(ctx, TaxRateRequest{IdempotencyKey: key(t, PurposeTaxRate, "gst", 1, ""), TenantID: tenantA,
		Key: "AU_GST:GST10:1000:exclusive", DisplayName: "GST", RateBps: 1000})
	if err != nil || !strings.HasPrefix(gst.ID, "simtxr_") {
		t.Fatalf("tax rate %+v %v", gst, err)
	}
	if again, _ := s.EnsureTaxRate(ctx, TaxRateRequest{IdempotencyKey: key(t, PurposeTaxRate, "gst", 2, ""), TenantID: tenantA,
		Key: "AU_GST:GST10:1000:exclusive", DisplayName: "GST", RateBps: 1000}); again.ID != gst.ID {
		t.Fatalf("a rate key is reused: %s vs %s", again.ID, gst.ID)
	}
	if _, err := s.EnsureTaxRate(ctx, TaxRateRequest{IdempotencyKey: key(t, PurposeTaxRate, "gst", 3, ""), TenantID: tenantA,
		Key: "AU_GST:GST10:1000:exclusive", DisplayName: "GST", RateBps: 1500}); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("same key, other rate: %v", err)
	}
	cust, _ := s.CreateCustomer(ctx, CustomerRequest{IdempotencyKey: key(t, PurposeCustomer, "tenant-a", 1, ""), TenantID: tenantA, Reference: "tenant-a"})
	chk := SubscriptionCheckoutRequest{IdempotencyKey: key(t, PurposeSubscription, "tenant-a", 1, ""), TenantID: tenantA, Owner: OwnerBilling,
		Reference: "sub-1", CustomerID: cust.ID, Price: Price{Code: "growth", Name: "Owletly Growth", Amount: money.New(5900, "AUD"), Interval: IntervalMonth},
		SuccessURL: "https://console.test/ok", CancelURL: "https://console.test/no", TaxRateIDs: []string{"simtxr_missing"}}
	if _, err := s.CreateSubscriptionCheckout(ctx, chk); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("unknown tax rate: %v", err)
	}
	chk.TaxRateIDs = []string{gst.ID}
	chk.IdempotencyKey = key(t, PurposeSubscription, "tenant-a", 2, "")
	a, err := s.CreateSubscriptionCheckout(ctx, chk)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Complete(ctx, tokenOf(t, a), OutcomeApprove); err != nil {
		t.Fatal(err)
	}
	inv := h.last()
	if inv.Type != EventInvoicePaid || inv.Amount.Minor != 6490 || inv.InvoiceTax == nil || inv.InvoiceTax.TaxMinor != 590 ||
		inv.InvoiceTax.ExcludingTaxMinor != 5900 || inv.InvoiceTax.Lines[0].TaxRateID != gst.ID {
		t.Fatalf("first invoice %+v %+v", inv, inv.InvoiceTax)
	}
	if got, _ := s.Retrieve(ctx, a.ID); got.AmountCaptured.Minor != 6490 {
		t.Fatalf("captured %v", got.AmountCaptured)
	}
	clk.Advance(31 * 24 * time.Hour)
	if _, err := s.Renew(ctx, inv.SubscriptionID, RenewPaid); err != nil {
		t.Fatal(err)
	}
	var renewal Event
	for _, e := range h.got {
		if e.Type == EventInvoicePaid {
			renewal = e
		}
	}
	if renewal.InvoiceTax == nil || renewal.Amount.Minor != 6490 || renewal.InvoiceTax.TaxMinor != 590 {
		t.Fatalf("renewal %+v", renewal)
	}
	// inclusive: 59.00 incl. 10 % → 5.36 tax (half up), total unchanged
	total, tax := simInvoiceTax(money.New(5900, "AUD"), []TaxRate{{ID: "x", RateBps: 1000, Inclusive: true}})
	if total.Minor != 5900 || tax.TaxMinor != 536 || tax.ExcludingTaxMinor != 5364 {
		t.Fatalf("inclusive %v %+v", total, tax)
	}
	// half-up rounding on exclusive: 10.05 × 10 % = 1.005 → 1.01
	total, tax = simInvoiceTax(money.New(1005, "AUD"), []TaxRate{{ID: "x", RateBps: 1000}})
	if total.Minor != 1106 || tax.TaxMinor != 101 {
		t.Fatalf("half up %v %+v", total, tax)
	}
}
