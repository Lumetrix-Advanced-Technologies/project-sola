package billing

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// decodeDefaults decodes the defaults the way the settings store would.
func decodeDefaults(t *testing.T) Settings {
	t.Helper()
	raw, err := json.Marshal(settingsSpec().Defaults)
	if err != nil {
		t.Fatal(err)
	}
	var cfg Settings
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestSettingsDefaultsSatisfySchemaAndRules(t *testing.T) {
	sch, err := jsonschemax.Compile("billing", settingsSpec().Schema)
	if err != nil {
		t.Fatalf("schema does not compile: %v", err)
	}
	if err := sch.Validate(settingsSpec().Defaults); err != nil {
		t.Fatalf("defaults violate the schema: %v", err)
	}
	cfg := decodeDefaults(t)
	if err := cfg.validate(); err != nil {
		t.Fatalf("defaults violate the rules: %v", apperr.From(err))
	}
	if err := module.ValidateManifest(New().Manifest()); err != nil {
		t.Fatal(err)
	}

	// PRD v2 §10 prices (BDT) and the placeholder international prices
	want := map[string]int64{"free": 0, "closer": 149_000, "shield": 149_000, "books_stock": 149_000, "growth": 499_000, "scale": 1_499_000}
	for code, minor := range want {
		p, ok := cfg.plan(code)
		if !ok {
			t.Fatalf("plan %s missing", code)
		}
		pr, ok := p.price("BDT")
		if !ok || pr.AmountMinor != minor || pr.Interval != IntervalMonth || pr.Placeholder {
			t.Fatalf("%s BDT price %+v", code, pr)
		}
		for _, cur := range []string{"USD", "AUD"} {
			ip, ok := p.price(cur)
			if !ok || (ip.AmountMinor > 0) != ip.Placeholder {
				t.Fatalf("%s %s price must exist and be marked placeholder when paid: %+v", code, cur, ip)
			}
		}
		for _, protected := range protectedModules {
			if p.Entitlements.HasModule(protected) {
				t.Fatalf("plan %s lists platform module %s", code, protected)
			}
		}
	}
	if g, _ := cfg.plan("growth"); g.TrialDays != 14 || !g.Entitlements.HasModule("shield") || g.Entitlements.Limits[LimitSeats] != 5 {
		t.Fatalf("growth %+v", g)
	}
	if cfg.GraceDays != 7 || len(cfg.DunningScheduleDays) != 3 || cfg.DunningScheduleDays[2] != 7 || cfg.TrialPlan != "growth" || cfg.FreePlan != "free" {
		t.Fatalf("defaults %+v", cfg)
	}
	if cfg.IssuerBD.Name != "Lumetrix · Owletly team" || cfg.IssuerIntl.Name != "Lumetrix · Owletly team" {
		t.Fatalf("issuers %+v %+v", cfg.IssuerBD, cfg.IssuerIntl)
	}
	// ADR-0028: one issuer, no agent, no patiHash anywhere in the defaults
	defaults, _ := json.Marshal(settingsSpec().Defaults)
	if cfg.Issuer.LegalName != "Lumetrix" || cfg.Issuer.ABN != "" || cfg.BDCollectionAgent.set() || strings.Contains(strings.ToLower(string(defaults)), "patihash") {
		t.Fatalf("issuer defaults %+v / %+v", cfg.Issuer, cfg.BDCollectionAgent)
	}
	// the Bangladesh profile carries no placeholder address: an Australian seller's invoice must not print a Dhaka
	// address until the operators record issuer.address_lines (review of 2026-12-22)
	if cfg.IssuerBD.Address != "" || cfg.issuerAddress() != "" || strings.Contains(string(defaults), "Dhaka, Bangladesh") {
		t.Fatalf("default BD seller address %q / %q", cfg.IssuerBD.Address, cfg.issuerAddress())
	}
	if cfg.prefix(countrypack.RailBkash) != "OWL-BD" || cfg.prefix(countrypack.RailStripe) != "OWL-INT" {
		t.Fatal("prefixes")
	}
}

func (e PlanEntitlements) HasModule(id string) bool {
	for _, m := range e.Modules {
		if m == id {
			return true
		}
	}
	return false
}

func TestSettingsRulesRejectBadCatalogs(t *testing.T) {
	cases := map[string]func(*Settings){
		"duplicate plan code": func(s *Settings) { s.Plans = append(s.Plans, s.Plans[0]) },
		"paid free plan": func(s *Settings) {
			for i := range s.Plans {
				if s.Plans[i].Code == "free" {
					s.Plans[i].Prices["BDT"] = PlanPrice{AmountMinor: 100, Interval: IntervalMonth}
				}
			}
		},
		"unknown free plan":       func(s *Settings) { s.FreePlan = "nope" },
		"unknown trial plan":      func(s *Settings) { s.TrialPlan = "nope" },
		"unsorted dunning days":   func(s *Settings) { s.DunningScheduleDays = []int{3, 0, 7} },
		"duplicate dunning days":  func(s *Settings) { s.DunningScheduleDays = []int{0, 3, 3} },
		"no dunning days":         func(s *Settings) { s.DunningScheduleDays = nil },
		"shared invoice prefixes": func(s *Settings) { s.InvoicePrefixes = map[string]string{"bkash": "OWLETLY", "stripe": "OWLETLY"} },
		"bad trial end action":    func(s *Settings) { s.TrialEndAction = "explode" },
		"no issuer name":          func(s *Settings) { s.IssuerBD.Name = " " },
		"bad issuer time zone":    func(s *Settings) { s.IssuerIntl.Timezone = "Mars/Olympus" },
		// ADR-0028: the one issuer's ABN and the collection agent's BIN
		"bad ABN":                  func(s *Settings) { s.Issuer.ABN = "1234" },
		"bad agent BIN":            func(s *Settings) { s.BDCollectionAgent = CollectionAgent{LegalName: "Agent", BIN: "12"} },
		"agent BIN without a name": func(s *Settings) { s.BDCollectionAgent = CollectionAgent{BIN: "123456789"} },
		"too many address lines":   func(s *Settings) { s.Issuer.AddressLines = make([]string, 7) },
		"bad currency":             func(s *Settings) { s.Plans[1].Prices["taka"] = PlanPrice{AmountMinor: 1} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := decodeDefaults(t)
			mutate(&cfg)
			err := cfg.validate()
			if err == nil || apperr.From(err).Code != "billing_settings_invalid" {
				t.Fatalf("want billing_settings_invalid, got %v", err)
			}
		})
	}
}

func TestSettingsSchemaMarksSecretsAndRejectsTypos(t *testing.T) {
	sch, err := jsonschemax.Compile("billing", settingsSpec().Schema)
	if err != nil {
		t.Fatal(err)
	}
	props := settingsSpec().Schema["properties"].(map[string]any)
	bk := props["credentials"].(map[string]any)["properties"].(map[string]any)["bkash"].(map[string]any)["properties"].(map[string]any)
	for _, k := range []string{"app_key", "app_secret", "username", "password"} {
		if bk[k].(map[string]any)["writeOnly"] != true {
			t.Fatalf("credentials.bkash.%s must be writeOnly (masked by ops)", k)
		}
	}
	st := props["stripe"].(map[string]any)["properties"].(map[string]any)
	for _, k := range []string{"secret_key", "webhook_secret"} {
		if st[k].(map[string]any)["writeOnly"] != true {
			t.Fatalf("stripe.%s must be writeOnly", k)
		}
	}
	bad := []map[string]any{
		{"grace_days": -1},
		{"mode": "production"},
		{"plans": []any{map[string]any{"code": "X", "name": "x", "prices": map[string]any{"BDT": map[string]any{"amount_minor": 1}}, "entitlements": map[string]any{"modules": []any{}}}}},
		{"plans": []any{map[string]any{"code": "x1", "name": "x", "prices": map[string]any{"BDT": map[string]any{"amount_minor": -5}}, "entitlements": map[string]any{"modules": []any{}}}}},
		{"public_api_base_url": "javascript:alert(1)"},
		{"credentials": map[string]any{"bkash": map[string]any{"base_url": "http://plain.example"}}},
		{"unknown_key": true},
	}
	for _, v := range bad {
		if err := sch.Validate(v); err == nil {
			t.Fatalf("schema accepted %v", v)
		}
	}
}

// BUG-0464: public_api_base_url and console_billing_url left unset come from the deployment (they defaulted to
// localhost dev ports, so a production deployment's pay links, provider return URLs and bKash callbacks pointed at
// http://localhost:8080); an operator's value wins.
func TestPublicURLsFromTheDeployment(t *testing.T) {
	dev := config.Default()
	prod := config.Default()
	prod.Env, prod.PublicBaseURL, prod.PublicAPIURL = config.EnvProd, "https://pay.owletly.com", "https://api.owletly.com"
	prodNoAPI := prod
	prodNoAPI.PublicAPIURL = ""
	for _, c := range []struct {
		cfg                      config.Config
		apiBase, console         string
		wantAPIBase, wantConsole string
	}{
		{dev, "", "", "http://localhost:8080", "http://localhost:5173/billing"},
		{prod, "", "", "https://api.owletly.com", "https://app.owletly.com/billing"},
		{prodNoAPI, "", " ", "https://pay.owletly.com", "https://app.owletly.com/billing"},
		{prod, "https://core.example.com/", "https://console.example.com/billing", "https://core.example.com", "https://console.example.com/billing"},
	} {
		s := &service{d: &module.Deps{Config: c.cfg}}
		if a, b := s.publicURLs(c.apiBase, c.console); a != c.wantAPIBase || b != c.wantConsole {
			t.Errorf("%s %q %q: %q %q", c.cfg.Env, c.apiBase, c.console, a, b)
		}
	}
	if d := settingsSpec().Defaults; d["public_api_base_url"] != "" || d["console_billing_url"] != "" {
		t.Errorf("defaults %v", d)
	}
	// an operator's localhost value left on a production deployment is reported by health; development is exempt
	left := Settings{PublicAPIBaseURL: "https://api.owletly.com", ConsoleBillingURL: "http://localhost:5173/billing"}
	if got := (&service{d: &module.Deps{Config: prod}}).unreachableURLs(left); len(got) != 1 || got[0] != "console_billing_url" {
		t.Errorf("unreachable in prod: %v", got)
	}
	if got := (&service{d: &module.Deps{Config: dev}}).unreachableURLs(left); len(got) != 0 {
		t.Errorf("unreachable in dev: %v", got)
	}
}

func TestCredentialsUnlockLiveOnlyWithFlagAndMode(t *testing.T) {
	cfg := decodeDefaults(t)
	cfg.Credentials.Bkash = BkashCredentials{AppKey: "k", AppSecret: "s", Username: "u", Password: "p", BaseURL: "https://sandbox.example"}
	cfg.Stripe = StripeSettings{SecretKey: "sk_test_1", WebhookSecret: "whsec_1"}
	c := cfg.credentials(payment.NameBkash, true) // flag on, mode test
	if c[payment.CredMode] != ModeTest || c[payment.CredLiveEnabled] != "" || c[payment.CredAppKey] != "k" || c[payment.CredBaseURL] != "https://sandbox.example" {
		t.Fatalf("test mode creds %v", c)
	}
	cfg.Mode = ModeLive
	if c := cfg.credentials(payment.NameBkash, false); c[payment.CredMode] != ModeTest || c[payment.CredLiveEnabled] != "" {
		t.Fatalf("live mode without the flag must stay locked: %v", c)
	}
	if c := cfg.credentials(payment.NameBkash, true); c[payment.CredMode] != ModeLive || c[payment.CredLiveEnabled] != "true" {
		t.Fatalf("live mode with the flag: %v", c)
	}
	if c := cfg.credentials(payment.NameStripe, false); c[payment.CredSecretKey] != "sk_test_1" || c[payment.CredWebhookSecret] != "whsec_1" || c[payment.CredLiveEnabled] != "" {
		t.Fatalf("stripe creds %v", c)
	}
	// credentials never print in clear (payment.Credentials masks itself)
	if s := payment.ParseCredentials(cfg.credentials(payment.NameStripe, false)).String(); strings.Contains(s, "sk_test_1") || strings.Contains(s, "whsec_1") {
		t.Fatalf("credentials leaked: %s", s)
	}
}

// The code patterns of the schema (its field tags carry them as text) are the validators' own regular expressions.
func TestSchemaCodePatternsAreTheValidators(t *testing.T) {
	at := func(path ...string) string {
		n := settingsSpec().Schema
		for _, p := range path {
			if p == "[]" {
				n = n["items"].(map[string]any)
				continue
			}
			n = n["properties"].(map[string]any)[p].(map[string]any)
		}
		return n["pattern"].(string)
	}
	for _, c := range []struct {
		path []string
		want string
	}{
		{[]string{"plans", "[]", "code"}, planCodeRe.String()},
		{[]string{"free_plan"}, planCodeRe.String()},
		{[]string{"trial_plan"}, planCodeRe.String()},
		{[]string{"catalog", "modules", "[]", "code"}, catalogCodeRe.String()},
		{[]string{"catalog", "bundles", "[]", "code"}, catalogCodeRe.String()},
		{[]string{"pricing", "actions", "[]", "code"}, catalogCodeRe.String()},
		{[]string{"pricing", "products", "[]", "code"}, catalogCodeRe.String()},
	} {
		if got := at(c.path...); got != c.want {
			t.Errorf("%s: pattern %q, the validator's %q", strings.Join(c.path, "."), got, c.want)
		}
	}
}
