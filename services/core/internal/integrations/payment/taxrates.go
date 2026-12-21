package payment

import (
	"context"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Tax rates on Flow A subscription checkouts (Stripe Billing tax_rates). Owletly computes VAT / GST itself
// (internal/platform/taxpack, country-locked); a provider that renews on its own must apply the same rate, so the
// owner (billing) creates — or reuses — one provider tax rate per (regime, code, rate, inclusive) and attaches its
// id to the subscription checkout. The provider then charges the tax on every renewal and reports it on its
// invoices (Event.InvoiceTax), which billing mirrors. Rates are never computed by the provider (no Stripe Tax).

// PurposeTaxRate is the idempotency-key purpose of provider tax-rate creation.
const PurposeTaxRate = "tax_rate"

// TaxRateRequest creates a provider-held tax rate.
type TaxRateRequest struct {
	IdempotencyKey string    `json:"idempotency_key"`
	TenantID       uuid.UUID `json:"tenant_id"` // the workspace whose checkout needs it (routing / audit only)
	// Key is Owletly's stable identity of the rate ("AU_GST:GST10:1000:exclusive"); stored as metadata owletly_tax_key.
	Key         string `json:"key"`
	DisplayName string `json:"display_name"` // "GST", "VAT" (shown on the provider's invoice)
	Description string `json:"description,omitempty"`
	RateBps     int    `json:"rate_bps"` // 0..10000 (0 = a GST-free / zero-rated line still labelled on the invoice)
	Inclusive   bool   `json:"inclusive"`
	Country     string `json:"country,omitempty"`  // ISO 3166-1 alpha-2 of the regime
	TaxType     string `json:"tax_type,omitempty"` // vat | gst | "" (Stripe tax_type)
}

// TaxRate is a provider-held tax rate.
type TaxRate struct {
	ID        string `json:"id"`
	Key       string `json:"key"`
	RateBps   int    `json:"rate_bps"`
	Inclusive bool   `json:"inclusive"`
	Active    bool   `json:"active"`
}

// TaxRates is implemented by providers that hold tax rates for their own recurring invoices (Stripe Billing and
// its simulator). Billing calls EnsureTaxRate before a subscription checkout and passes the ids in
// SubscriptionCheckoutRequest.TaxRateIDs.
type TaxRates interface {
	EnsureTaxRate(ctx context.Context, req TaxRateRequest) (TaxRate, error)
}

// AsTaxRates returns p's tax-rate operations when it has them (recurring providers only).
func AsTaxRates(p Provider) (TaxRates, bool) {
	t, ok := p.(TaxRates)
	return t, ok && p.Capabilities().Recurring
}

// InvoiceTax is the tax a provider reports on one of its invoices (verified webhooks).
type InvoiceTax struct {
	// ExcludingTaxMinor is the invoice total excluding tax; TaxMinor the tax; ExcludingTax + Tax = the total.
	ExcludingTaxMinor int64            `json:"excluding_tax_minor"`
	TaxMinor          int64            `json:"tax_minor"`
	Lines             []InvoiceTaxLine `json:"lines,omitempty"`
}

// InvoiceTaxLine is the tax of one provider tax rate on an invoice.
type InvoiceTaxLine struct {
	TaxRateID     string `json:"tax_rate_id"`
	AmountMinor   int64  `json:"amount_minor"`
	TaxableMinor  int64  `json:"taxable_minor,omitempty"`
	Inclusive     bool   `json:"inclusive"`
	RateBps       int    `json:"rate_bps,omitempty"` // when the provider expanded the rate
	TaxableReason string `json:"taxability_reason,omitempty"`
}

func validateTaxRate(req TaxRateRequest) error {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return err
	}
	var fes []apperr.FieldError
	if k := strings.TrimSpace(req.Key); len(k) < 3 || len(k) > 200 {
		fes = append(fes, apperr.Field("key", "invalid", "3..200 characters"))
	}
	if d := strings.TrimSpace(req.DisplayName); d == "" || len(d) > 50 {
		fes = append(fes, apperr.Field("display_name", "invalid", "1..50 characters"))
	}
	if req.RateBps < 0 || req.RateBps > 10000 {
		fes = append(fes, apperr.Field("rate_bps", "invalid", "0..10000"))
	}
	if req.Country != "" && len(req.Country) != 2 {
		fes = append(fes, apperr.Field("country", "invalid", "ISO 3166-1 alpha-2"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid tax rate", fes...)
	}
	return nil
}

// percentString renders basis points as Stripe's decimal percentage ("10", "7.5", "0").
func percentString(bps int) string {
	r := new(big.Rat).SetFrac64(int64(bps), 100)
	return strings.TrimRight(strings.TrimRight(r.FloatString(2), "0"), ".")
}

// --- Stripe ------------------------------------------------------------------------------------------------------

type stTaxRate struct {
	ID          string            `json:"id"`
	Active      bool              `json:"active"`
	Inclusive   bool              `json:"inclusive"`
	Percentage  float64           `json:"percentage"`
	DisplayName string            `json:"display_name"`
	Metadata    map[string]string `json:"metadata"`
}

// EnsureTaxRate implements TaxRates: POST /v1/tax_rates (Stripe deduplicates retries by the idempotency key; the
// owner stores the returned id and reuses it for every later checkout with the same Key).
func (s *stripeProvider) EnsureTaxRate(ctx context.Context, req TaxRateRequest) (TaxRate, error) {
	if err := validateTaxRate(req); err != nil {
		return TaxRate{}, err
	}
	f := url.Values{}
	f.Set("display_name", strings.TrimSpace(req.DisplayName))
	f.Set("percentage", percentString(req.RateBps))
	f.Set("inclusive", strconv.FormatBool(req.Inclusive))
	if req.Description != "" {
		f.Set("description", req.Description)
	}
	if req.Country != "" {
		f.Set("country", strings.ToUpper(req.Country))
	}
	if t := strings.ToLower(strings.TrimSpace(req.TaxType)); t == "vat" || t == "gst" {
		f.Set("tax_type", t)
	}
	setMeta(f, "metadata", map[string]string{"owletly_tax_key": req.Key, MetaOwner: OwnerBilling, MetaPurpose: PurposeTaxRate})
	var tr stTaxRate
	if err := s.call(ctx, http.MethodPost, "/v1/tax_rates", f, req.IdempotencyKey, s.account(), &tr); err != nil {
		return TaxRate{}, err
	}
	if tr.ID == "" {
		return TaxRate{}, ErrRejected.WithMessage("stripe returned no tax rate id")
	}
	return TaxRate{ID: tr.ID, Key: req.Key, RateBps: req.RateBps, Inclusive: tr.Inclusive, Active: tr.Active}, nil
}

// --- simulator -----------------------------------------------------------------------------------------------------

type simTaxRate struct {
	rate TaxRate
}

// EnsureTaxRate implements TaxRates for the simulator (one rate per Key; a repeat returns it).
func (s *Simulator) EnsureTaxRate(_ context.Context, req TaxRateRequest) (TaxRate, error) {
	if err := s.requireRecurring("tax rates"); err != nil {
		return TaxRate{}, err
	}
	if err := validateTaxRate(req); err != nil {
		return TaxRate{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.taxRates == nil {
		s.taxRates = map[string]*simTaxRate{}
	}
	for _, tr := range s.taxRates {
		if tr.rate.Key == req.Key {
			if tr.rate.RateBps != req.RateBps || tr.rate.Inclusive != req.Inclusive {
				return TaxRate{}, ErrIdempotencyConflict.WithMessage("tax rate %s exists with other parameters", req.Key)
			}
			return tr.rate, nil
		}
	}
	id := s.nextID("simtxr")
	tr := &simTaxRate{rate: TaxRate{ID: id, Key: req.Key, RateBps: req.RateBps, Inclusive: req.Inclusive, Active: true}}
	s.taxRates[id] = tr
	return tr.rate, nil
}

// TaxRates lists the simulator's tax rates (tests).
func (s *Simulator) TaxRates() []TaxRate {
	s.mu.rLock()
	defer s.mu.rUnlock()
	out := make([]TaxRate, 0, len(s.taxRates))
	for _, tr := range s.taxRates {
		out = append(out, tr.rate)
	}
	slices.SortFunc(out, func(a, b TaxRate) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// simTaxRates resolves tax rate ids for a checkout (caller holds s.mu).
func (s *Simulator) simTaxRates(ids []string) ([]TaxRate, error) {
	out := make([]TaxRate, 0, len(ids))
	for _, id := range ids {
		tr, ok := s.taxRates[id]
		if !ok {
			return nil, apperr.Invalid("invalid subscription checkout", apperr.Field("tax_rate_ids", "unknown", "no tax rate "+id))
		}
		out = append(out, tr.rate)
	}
	return out, nil
}

// simInvoiceTax applies tax rates to a price like Stripe: exclusive rates add tax on top (rounded half up per
// rate), inclusive rates carve it out of the price. It returns the invoice total and the reported tax.
func simInvoiceTax(price money.Amount, rates []TaxRate) (money.Amount, *InvoiceTax) {
	if len(rates) == 0 {
		return price, nil
	}
	out := &InvoiceTax{}
	total := price.Minor
	for _, r := range rates {
		var tax int64
		den := int64(10000)
		if r.Inclusive {
			den += int64(r.RateBps)
		}
		n := price.Minor * int64(r.RateBps)
		tax = n / den
		if (n%den)*2 >= den {
			tax++
		}
		if !r.Inclusive {
			total += tax
		}
		out.TaxMinor += tax
		out.Lines = append(out.Lines, InvoiceTaxLine{TaxRateID: r.ID, AmountMinor: tax, Inclusive: r.Inclusive, RateBps: r.RateBps})
	}
	out.ExcludingTaxMinor = total - out.TaxMinor
	return money.New(total, price.Currency), out
}

// fingerprintTaxRates renders tax rate ids for idempotency fingerprints.
func fingerprintTaxRates(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	return "|tax=" + strings.Join(ids, ",")
}
