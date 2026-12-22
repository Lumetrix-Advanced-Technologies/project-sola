package billing

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// Flow A providers (founders, 2026-12-02; one holder since D-1675, ADR-0028): the Bangladesh rail is collected by bKash or
// Nagad, the international rail by Stripe; every settlement account is Lumetrix's.
func TestRailsProvidersAndHolders(t *testing.T) {
	if got := railProviders(countrypack.RailBkash); !slices.Equal(got, []string{"bkash", "nagad"}) {
		t.Fatalf("BD rail providers %v", got)
	}
	if got := railProviders(countrypack.RailStripe); !slices.Equal(got, []string{"stripe"}) {
		t.Fatalf("INTL rail providers %v", got)
	}
	if railProviders("simulator")[0] != "simulator" || defaultProvider(countrypack.RailBkash) != "bkash" {
		t.Fatal("unknown rail / default provider")
	}
	if holderOf(countrypack.RailBkash) != contracts.HolderLumetrix || holderOf(countrypack.RailStripe) != contracts.HolderLumetrix || holderOf("simulator") != "simulator" {
		t.Fatal("rail holders: Lumetrix on every rail (ADR-0028)")
	}
	for _, a := range []string{"bkash", "nagad", "stripe"} {
		if contracts.HolderOfAccount(a) != holderOf(railOf(a)) {
			t.Errorf("account %s: contract holder %s ≠ billing holder %s", a, contracts.HolderOfAccount(a), holderOf(railOf(a)))
		}
	}
	if !slices.Equal(contracts.AccountsOf(contracts.HolderLumetrix), []string{"bkash", "nagad", "stripe"}) || railOf("paypal") != "" {
		t.Fatal("accounts of Lumetrix")
	}
	// an invoice's account: the provider recorded on it when it is one of its rail's, else the rail's default
	cases := []struct{ rail, provider, want string }{
		{"bkash", "nagad", "nagad"}, {"bkash", " Nagad ", "nagad"}, {"bkash", "bkash", "bkash"}, {"bkash", "", "bkash"},
		{"bkash", "stripe", "bkash"}, {"stripe", "stripe", "stripe"}, {"stripe", "nagad", "stripe"},
	}
	for _, c := range cases {
		if got := accountOf(Invoice{Rail: c.rail, Provider: c.provider}); got != c.want {
			t.Errorf("accountOf(%s, %q) = %s, want %s", c.rail, c.provider, got, c.want)
		}
	}
}

func TestBuildPayProvidersReadinessAndKillFlags(t *testing.T) {
	cfg := decodeDefaults(t)
	on := func(string) bool { return true }
	// simulator mode: both wallets ready without credentials
	ps := buildPayProviders(cfg, countrypack.RailBkash, true, payment.ModeSimulator, on)
	if len(ps) != 2 || ps[0].Name != "bkash" || !ps[0].Default || ps[1].Name != "nagad" || ps[1].Default || !ps[1].Usable ||
		ps[1].Holder != contracts.HolderLumetrix || ps[1].HolderEntity != "Lumetrix · Owletly team" || ps[1].AccountLabel != "Nagad merchant account" ||
		ps[1].LabelBN != "নগদ" || ps[1].Mode != payment.ModeSimulator {
		t.Fatalf("simulator providers %+v", ps)
	}
	// test/live mode: each wallet is ready only once its PLATFORM credentials are complete
	ps = buildPayProviders(cfg, countrypack.RailBkash, false, ModeTest, on)
	for _, p := range ps {
		if p.Ready || p.Usable || p.Reason != payReasonCredsMissing || !p.Enabled {
			t.Fatalf("no credentials: %+v", p)
		}
	}
	cfg.Credentials.Nagad = NagadCredentials{MerchantID: "683002007104225", MerchantNumber: "01711000000", MerchantPrivateKey: "k", PGPublicKey: "p"}
	ps = buildPayProviders(cfg, countrypack.RailBkash, false, ModeTest, on)
	if ps[0].Ready || !ps[1].Ready || !ps[1].Usable || ps[1].Reason != "" {
		t.Fatalf("Nagad configured only: %+v", ps)
	}
	cfg.Credentials.Nagad.PGPublicKey = " "
	if cfg.credentialsComplete(payment.NameNagad) {
		t.Fatal("a blank key is not a credential")
	}
	cfg.Credentials.Bkash = BkashCredentials{AppKey: "a", AppSecret: "b", Username: "c", Password: "d"}
	if !cfg.credentialsComplete(payment.NameBkash) || cfg.credentialsComplete("paypal") {
		t.Fatal("bKash credentials")
	}
	// kill flags per provider: killed wins over ready
	killNagad := func(flag string) bool { return flag != FlagProviderNagad }
	ps = buildPayProviders(cfg, countrypack.RailBkash, true, payment.ModeSimulator, killNagad)
	if !ps[0].Usable || ps[1].Enabled || ps[1].Usable || ps[1].Reason != payReasonKilled {
		t.Fatalf("Nagad killed: %+v", ps)
	}
	// the international rail: Stripe only (no Owletly-side kill switch), held by Lumetrix
	ps = buildPayProviders(cfg, countrypack.RailStripe, true, payment.ModeSimulator, func(string) bool { return false })
	if len(ps) != 1 || ps[0].Name != "stripe" || !ps[0].Enabled || ps[0].Holder != contracts.HolderLumetrix || ps[0].HolderEntity != "Lumetrix · Owletly team" {
		t.Fatalf("INTL providers %+v", ps)
	}
	if FlagProviderBkash != "billing.provider.bkash.enabled" || FlagProviderNagad != "billing.provider.nagad.enabled" {
		t.Fatal("flag keys")
	}
}

// Review 2026-12-08 (B-01): the pay providers are served to the merchant console (GET /v1/billing/subscription), so
// their JSON never names the internal holder entity; the holder stays an internal field (revenue reports are ops-only).
func TestPayProvidersJSONNeverNamesTheInternalHolder(t *testing.T) {
	cfg := decodeDefaults(t)
	on := func(string) bool { return true }
	for _, rail := range []string{countrypack.RailBkash, countrypack.RailStripe} {
		ps := buildPayProviders(cfg, rail, true, payment.ModeSimulator, on)
		if ps[0].Holder == "" {
			t.Fatalf("%s: the internal holder is still known in Go", rail)
		}
		raw, err := json.Marshal(ps)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(string(raw)), "patihash") || strings.Contains(string(raw), `"holder"`) {
			t.Fatalf("%s: merchant-facing pay providers carry the holder: %s", rail, raw)
		}
		if !strings.Contains(string(raw), `"holder_entity":"Lumetrix · Owletly team"`) {
			t.Fatalf("%s: the public issuer is missing: %s", rail, raw)
		}
	}
}

func TestCollectionNoticeNamesTheUsableWallets(t *testing.T) {
	cfg := decodeDefaults(t)
	sub := Subscription{Rail: countrypack.RailBkash, Interval: IntervalMonth}
	n := collectionNotice(cfg, sub, true, []string{"bkash", "nagad"})
	if n == nil || n.Automatic || !slices.Equal(n.Providers, []string{"bkash", "nagad"}) || !strings.Contains(n.Text, "bKash or Nagad") ||
		!strings.Contains(n.TextBN, "বিকাশ অথবা নগদ") || !strings.Contains(n.VDS, "bKash or Nagad") {
		t.Fatalf("notice %+v", n)
	}
	if n := collectionNotice(cfg, sub, false, []string{"nagad"}); !strings.Contains(n.Text, "with Nagad:") || n.VDS != "" {
		t.Fatalf("Nagad only %+v", n)
	}
	if n := collectionNotice(cfg, sub, false, nil); !strings.Contains(n.Text, "with bKash:") || len(n.Providers) != 0 {
		t.Fatalf("none usable %+v", n)
	}
	if collectionNotice(cfg, Subscription{Rail: countrypack.RailStripe}, false, []string{"stripe"}) != nil {
		t.Fatal("no notice on the international rail")
	}
}

func TestPaymentLimitPerProvider(t *testing.T) {
	cfg := decodeDefaults(t)
	inv := Invoice{Number: "OWL-BD-2026-000001", AmountMinor: 499_000, Currency: "BDT"}
	cfg.Bkash.MaxPaymentMinor, cfg.Nagad.MaxPaymentMinor = 0, 100_000
	if err := checkPaymentLimit(cfg, inv, payment.NameBkash); err != nil {
		t.Fatal(err)
	}
	err := checkPaymentLimit(cfg, inv, payment.NameNagad)
	if e := apperr.From(err); e.Code != "payment_amount_over_limit" || !strings.Contains(e.Message, "Nagad payment limit") {
		t.Fatalf("Nagad cap %+v", e)
	}
	inv.VDSWithheldMinor = 400_000 // the amount due is what counts
	if err := checkPaymentLimit(cfg, inv, payment.NameNagad); err != nil {
		t.Fatal(err)
	}
	// Nagad's rules default to unknown (no refund window enforced) and unverified
	if cfg.Nagad.RefundWindowDays != 0 || cfg.Nagad.VerifiedByAdviser || !strings.Contains(cfg.Nagad.SourceNote, "not researched") {
		t.Fatalf("Nagad rules %+v", cfg.Nagad)
	}
}
