package billing

import (
	"slices"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The card contingency relaxes exactly one row of the country lock (international issuer → Bangladeshi customer) and
// only when the caller says so; under it the export code needs the documented evidence, otherwise the purchase is
// HELD (never the domestic GST fallback).
func TestCardContingencyTaxDecision(t *testing.T) {
	cfg := decodeDefaults(t)
	reviewed := taxDay
	in := func(rail, country, currency string, p TaxProfile, contingency bool) taxInput {
		if p.BusinessStatus == "" {
			p.BusinessStatus = StatusUnknownBuyer
		}
		return taxInput{Rail: rail, CustomerCountry: country, CustomerName: "Dhaka Threads", Currency: currency, Profile: p, On: taxDay,
			CardContingency: contingency}
	}
	business := TaxProfile{BusinessStatus: StatusBusiness, LegalName: "Dhaka Threads Ltd", TaxID: "123456789-0123", Address: "Dhaka"}

	// without the contingency: unchanged (locked both ways)
	for _, c := range []taxInput{in(countrypack.RailStripe, "BD", "USD", business, false), in(countrypack.RailBkash, "AU", "BDT", business, true),
		in(countrypack.RailBkash, "US", "BDT", business, true)} {
		if _, err := decideTax(cfg, taxpack.Builtin(), c); apperr.From(err).Code != "billing_country_locked" {
			t.Fatalf("%+v: want billing_country_locked, got %v", c, err)
		}
	}

	cases := []struct {
		name    string
		profile TaxProfile
		code    string
		rule    string
		hold    bool
	}{
		{"business with BIN, no AU establishment: export", business, "GST_EXPORT", ruleForeign, false},
		{"status unknown: held (never GST10)", TaxProfile{}, "GST10", ruleForeignFallback, true},
		{"consumer: held", TaxProfile{BusinessStatus: StatusConsumer}, "GST10", ruleForeignFallback, true},
		{"business with an AU establishment: held", TaxProfile{BusinessStatus: StatusBusiness, TaxID: "1", AustralianEstablishment: true},
			"GST10", ruleForeignFallback, true},
		{"operator-reviewed consumer: export", TaxProfile{BusinessStatus: StatusConsumer, OperatorReviewedAt: &reviewed}, "GST_EXPORT", ruleForeign, false},
	}
	for _, c := range cases {
		dec, err := decideTax(cfg, taxpack.Builtin(), in(countrypack.RailStripe, "BD", "USD", c.profile, true))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		s := dec.Snap
		if dec.Code != c.code || s.Rule != c.rule || dec.Hold != c.hold || s.Country != "AU" || s.Regime != "AU_GST" || s.Buyer.Country != "BD" ||
			s.Issuer.Name != cfg.IssuerIntl.Name || s.Buyer.IDLabel != taxpack.For("BD").Registration.IDLabel {
			t.Errorf("%s: code %s rule %s hold %v snapshot %+v", c.name, dec.Code, s.Rule, dec.Hold, s)
		}
		if !slices.Contains(s.Warnings, contingencyTaxWarning) || s.VerifiedByAdviser {
			t.Errorf("%s: the contingency warning must be on the snapshot: %v", c.name, s.Warnings)
		}
		if c.hold && (dec.HoldReason == "" || !strings.Contains(dec.HoldReason, "Tax details")) {
			t.Errorf("%s: hold reason %q", c.name, dec.HoldReason)
		}
		if c.code == "GST_EXPORT" && (s.RateBps != 0 || !strings.Contains(s.RuleReason, "card contingency")) {
			t.Errorf("%s: export snapshot %+v", c.name, s)
		}
	}
	// a business export on the contingency needs the buyer's identity and tax id (the BIN) — the strict purchase refuses
	dec, _ := decideTax(cfg, taxpack.Builtin(), in(countrypack.RailStripe, "BD", "USD", TaxProfile{BusinessStatus: StatusBusiness}, true))
	if err := strictCheckout(&dec, 3_900, "USD"); apperr.From(err).Code != "tax_profile_required" || !slices.Contains(dec.Snap.BuyerDetailsMissing, "tax_id") {
		t.Fatalf("business without a BIN: %v %v", err, dec.Snap.BuyerDetailsMissing)
	}
	dec, _ = decideTax(cfg, taxpack.Builtin(), in(countrypack.RailStripe, "BD", "USD", TaxProfile{}, true))
	if err := strictCheckout(&dec, 3_900, "USD"); apperr.From(err).Code != "tax_review_required" {
		t.Fatalf("no evidence: %v", err)
	}
	dec, _ = decideTax(cfg, taxpack.Builtin(), in(countrypack.RailStripe, "BD", "USD", business, true))
	must.NoErr(t, strictCheckout(&dec, 3_900, "USD"), "evidence complete")
	// the flag never changes anyone else's decision: an Australian customer stays domestic GST10, without the warning
	dec, err := decideTax(cfg, taxpack.Builtin(), in(countrypack.RailStripe, "AU", "AUD", TaxProfile{}, true))
	if err != nil || dec.Code != "GST10" || dec.Snap.Rule != ruleDomestic || slices.Contains(dec.Snap.Warnings, contingencyTaxWarning) {
		t.Fatalf("AU customer under the flag: %+v %v", dec, err)
	}
}

func TestCardContingencySettingsAndChoice(t *testing.T) {
	cfg := decodeDefaults(t)
	if cfg.BDCardContingencyCounselCleared || cfg.cardCurrency() != "USD" {
		t.Fatalf("defaults: cleared %v currency %s", cfg.BDCardContingencyCounselCleared, cfg.cardCurrency())
	}
	cfg.BDCardContingencyCurrency = " bdt "
	if cfg.cardCurrency() != "BDT" {
		t.Fatal(cfg.cardCurrency())
	}
	for in, want := range map[string]bool{"stripe": true, " Card ": true, "STRIPE": true, "bkash": false, "nagad": false, "": false, "sslcommerz": false} {
		if isCardChoice(in) != want {
			t.Errorf("isCardChoice(%q) = %v", in, !want)
		}
	}
	// the adoption check: a contingency subscription of the workspace's own customer, pulled from the provider — any of
	// its card checkouts (an older one paid after a newer one was opened is still the merchant's money)
	prev := Subscription{Rail: countrypack.RailBkash, Collection: "owletly_managed", ProviderCustomerID: "cus_1", CheckoutRef: "chk_1"}
	marker := func(ref string) payment.Subscription {
		return payment.Subscription{ID: "sub_1", CustomerID: "cus_1", Metadata: map[string]string{payment.MetaReference: ref, metaContingency: ContingencyBDCard}}
	}
	if !cardSwitchPending(prev, marker("chk_1")) || !cardSwitchPending(prev, marker("chk_0")) {
		t.Fatal("pending switch not recognised")
	}
	for name, mut := range map[string]func(*Subscription, *payment.Subscription){
		"other customer": func(_ *Subscription, p *payment.Subscription) { p.CustomerID = "cus_2" },
		"no marker":      func(_ *Subscription, p *payment.Subscription) { delete(p.Metadata, metaContingency) },
		"another marker": func(_ *Subscription, p *payment.Subscription) { p.Metadata[metaContingency] = "x" },
		"already card rail": func(s *Subscription, _ *payment.Subscription) {
			s.Collection, s.Rail = "provider_managed", countrypack.RailStripe
		},
		"no customer":            func(s *Subscription, _ *payment.Subscription) { s.ProviderCustomerID = "" },
		"already on contingency": func(s *Subscription, _ *payment.Subscription) { s.Contingency = ContingencyBDCard },
	} {
		p2, ps2 := prev, marker("chk_1")
		mut(&p2, &ps2)
		if cardSwitchPending(p2, ps2) {
			t.Errorf("%s: must not be adopted as a contingency switch", name)
		}
	}
}
