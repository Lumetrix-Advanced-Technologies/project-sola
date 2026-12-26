package payment

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

var tenantA = uuid.MustParse("0192f0aa-0000-7000-8000-00000000000a")

func key(t testing.TB, purpose, ref string, attempt int, op string) string {
	t.Helper()
	k, err := IdempotencyKey(tenantA, purpose, ref, attempt, op)
	must.NoErr(t, err, "IdempotencyKey")
	return k
}

func TestIdempotencyKeys(t *testing.T) {
	k := key(t, PurposeOrderPrepayment, "0192f0aa-1111-7000-8000-000000000001", 1, "")
	if k != "owletly:0192f0aa-0000-7000-8000-00000000000a:order_prepayment:0192f0aa-1111-7000-8000-000000000001:1" {
		t.Fatalf("key %q", k)
	}
	got, err := ParseIdempotencyKey(k)
	if err != nil || got.Tenant != tenantA || got.Purpose != PurposeOrderPrepayment || got.Attempt != 1 || got.Op != "" {
		t.Fatalf("parse %+v %v", got, err)
	}
	withOp := key(t, PurposeAdvanceFee, "SO-2026-000001", 3, "refund-2")
	if p, err := ParseIdempotencyKey(withOp); err != nil || p.Op != "refund-2" || p.Attempt != 3 || p.String() != withOp {
		t.Fatalf("op key %+v %v", p, err)
	}
	for _, bad := range []struct {
		tenant           uuid.UUID
		purpose, ref, op string
		attempt          int
	}{
		{uuid.Nil, "order_prepayment", "r", "", 1},
		{tenantA, "Order", "r", "", 1},
		{tenantA, "order_prepayment", "", "", 1},
		{tenantA, "order_prepayment", "a:b", "", 1},
		{tenantA, "order_prepayment", "r", "", 0},
		{tenantA, "order_prepayment", "r", "", 10000},
		{tenantA, "order_prepayment", "r", "Cap ture", 1},
		{tenantA, "order_prepayment", strings.Repeat("x", 101), "", 1},
	} {
		if _, err := IdempotencyKey(bad.tenant, bad.purpose, bad.ref, bad.attempt, bad.op); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	for _, bad := range []string{"", "abc", "owletly:x:order_prepayment:r:1", "owletly:" + tenantA.String() + ":p:r:01",
		"owletly:" + tenantA.String() + ":p:r:1:", "nope:" + tenantA.String() + ":p:r:1", "owletly:" + tenantA.String() + ":p:r:1:a:b",
		strings.Repeat("s", 300)} {
		if _, err := ParseIdempotencyKey(bad); err == nil {
			t.Errorf("parsed %q", bad)
		} else if e := apperr.From(err); e.Kind != apperr.KindInvalid {
			t.Errorf("%q: kind %v", bad, e.Kind)
		}
	}
}

func TestCredentialsNeverPrintSecrets(t *testing.T) {
	m := map[string]string{CredSecretKey: "sk_test_SUPERSECRET1234", CredWebhookSecret: "whsec_AAAAold1, whsec_BBBBnew2",
		CredAccountID: "acct_1Merchant", CredAppSecret: "bk-app-secret-9876", CredPassword: "hunter2-pass", CredUsername: "merchant-user",
		CredLiveEnabled: "TRUE", CredMode: " LIVE ", CredBaseURL: "https://example.test/v1/"}
	c := ParseCredentials(m)
	if c.SecretKey != "sk_test_SUPERSECRET1234" || len(c.WebhookSecrets) != 2 || c.WebhookSecrets[1] != "whsec_BBBBnew2" ||
		!c.LiveEnabled || c.Mode != "live" || c.BaseURL != "https://example.test/v1" {
		t.Fatalf("parse %#v", c.Map())
	}
	var logged bytes.Buffer
	slog.New(slog.NewTextHandler(&logged, nil)).Info("creds", "c", c)
	for _, out := range []string{fmt.Sprint(c), fmt.Sprintf("%v %+v %#v %s %q", c, c, c, c, c), c.String(), logged.String()} {
		for _, secret := range []string{"SUPERSECRET", "whsec_AAAA", "whsec_BBBB", "bk-app-secret", "hunter2"} {
			if strings.Contains(out, secret) {
				t.Fatalf("secret %q leaked in %q", secret, out)
			}
		}
		if !strings.Contains(out, "acct_1Merchant") || !strings.Contains(out, "1234") {
			t.Fatalf("masked output lost non-secret data: %q", out)
		}
	}
	masked := MaskCredentials(m)
	if masked[CredAccountID] != "acct_1Merchant" || masked[CredUsername] != "merchant-user" || strings.Contains(masked[CredWebhookSecret], "AAAA") ||
		!strings.HasSuffix(masked[CredSecretKey], "1234") || masked[CredSecretKey] == m[CredSecretKey] {
		t.Fatalf("masked %v", masked)
	}
	if !IsSecretKey(CredPassword) || !IsSecretKey(CredMerchantPrivateKey) || !IsSecretKey(CredStorePasswd) || IsSecretKey(CredAccountID) ||
		IsSecretKey(CredStoreID) || len(secretKeys) != 7 {
		t.Fatal("secret key list")
	}
	if back := ParseCredentials(c.Map()); back.String() != c.String() || back.Map()[CredLiveEnabled] != "true" {
		t.Fatalf("round trip %v", back.Map())
	}
}

func TestCapabilities(t *testing.T) {
	b, s := bkashCapabilities(), stripeCapabilities()
	// bKash is not recurring: an agreement still needs the payer's PIN on every payment, and auto-debit (Subscription
	// Payment / Direct Charge) is not enabled, so billing sends a pay link per cycle (BUG-0500)
	if !b.SupportsCurrency("bdt") || b.SupportsCurrency("USD") || b.SupportsCurrency("") || b.AuthCapture || b.Recurring || b.SignedWebhooks || !b.ConfirmRequired {
		t.Fatalf("bkash caps %+v", b)
	}
	if !s.SupportsCurrency("aud") || !s.Recurring || !s.Connect || !s.SignedWebhooks || s.ConfirmRequired {
		t.Fatalf("stripe caps %+v", s)
	}
	if s.Exponent("JPY") != 0 || s.Exponent("USD") != 2 || (Capabilities{Exponents: map[string]int{"HUF": 0}}).Exponent("huf") != 0 {
		t.Fatal("exponents")
	}
}

func TestValidatePayment(t *testing.T) {
	ok := PaymentRequest{IdempotencyKey: key(t, PurposeOrderPrepayment, "r1", 1, ""), Reference: "r1", Amount: money.New(1000, "USD"),
		ReturnURL: "https://shop.test/return"}
	must.NoErr(t, validatePayment(ok, stripeCapabilities()))
	cases := map[string]func(r *PaymentRequest){
		"no key":         func(r *PaymentRequest) { r.IdempotencyKey = "" },
		"zero amount":    func(r *PaymentRequest) { r.Amount = money.New(0, "USD") },
		"no reference":   func(r *PaymentRequest) { r.Reference = " " },
		"relative url":   func(r *PaymentRequest) { r.ReturnURL = "/return" },
		"bad cancel":     func(r *PaymentRequest) { r.CancelURL = "javascript:alert(1)" },
		"capture method": func(r *PaymentRequest) { r.CaptureMethod = "later" },
		"lines sum": func(r *PaymentRequest) {
			r.LineItems = []LineItem{{Name: "a", Quantity: 1, UnitAmount: money.New(999, "USD")}}
		},
		"line currency": func(r *PaymentRequest) {
			r.LineItems = []LineItem{{Name: "a", Quantity: 1, UnitAmount: money.New(1000, "EUR")}}
		},
	}
	for name, mut := range cases {
		r := ok
		mut(&r)
		if err := validatePayment(r, stripeCapabilities()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	r := ok
	r.Amount = money.New(1000, "USD")
	if err := validatePayment(r, bkashCapabilities()); !errors.Is(err, ErrCurrencyUnsupported) {
		t.Errorf("bkash USD: %v", err)
	}
	r = ok
	r.Amount, r.CaptureMethod = money.New(1000, "BDT"), CaptureManual
	if err := validatePayment(r, bkashCapabilities()); !errors.Is(err, ErrNotSupported) {
		t.Errorf("bkash manual capture: %v", err)
	}
}

func TestRegistry(t *testing.T) {
	names := Adapters.Names()
	for _, want := range []string{NameBkash, ikit.SimulatorName, NameStripe} {
		found := false
		for _, n := range names {
			found = found || n == want
		}
		if !found {
			t.Fatalf("%s not registered: %v", want, names)
		}
	}
	if !IsRetryable(ikit.Unavailable("x", errors.New("boom"))) || IsRetryable(ErrDeclined) {
		t.Fatal("IsRetryable")
	}
	_ = time.Second
}

func TestCapabilitiesOf(t *testing.T) {
	for name, manual := range map[string]bool{"bkash": false, "stripe": false, " Nagad ": true} {
		c, ok := CapabilitiesOf(name)
		if !ok || c.ManualRefunds != manual || len(c.Methods) == 0 {
			t.Errorf("%q: %+v %v", name, c, ok)
		}
	}
	if _, ok := CapabilitiesOf("paypal"); ok {
		t.Error("unknown adapter")
	}
	// the simulator stand-in declares the same capabilities as the adapter it mimics
	for _, n := range []string{NameBkash, NameNagad, NameStripe} {
		c, _ := CapabilitiesOf(n)
		if sc := simCapabilities(n); sc.ManualRefunds != c.ManualRefunds || sc.ConfirmRequired != c.ConfirmRequired || sc.RefundPartial != c.RefundPartial {
			t.Errorf("%s: simulator %+v vs adapter %+v", n, sc, c)
		}
	}
}

func TestRailModeAndBase(t *testing.T) {
	for _, tc := range []struct {
		c        Credentials
		want     string
		wantCode string
	}{
		{Credentials{}, ModeTest, ""},
		{Credentials{Mode: "sandbox"}, ModeTest, ""},
		{Credentials{Mode: ModeTest}, ModeTest, ""},
		{Credentials{Mode: ModeLive, LiveEnabled: true}, ModeLive, ""},
		{Credentials{Mode: ModeLive}, "", "payment_live_gated"}, // ADR-0021
		{Credentials{Mode: "production"}, "", "integration_not_configured"},
	} {
		mode, err := railMode("payment.bkash", tc.c)
		if mode != tc.want || (tc.wantCode == "") != (err == nil) || (tc.wantCode != "" && !apperr.HasCode(err, tc.wantCode)) {
			t.Errorf("railMode(%+v) = %q, %v; want %q, %s", tc.c, mode, err, tc.want, tc.wantCode)
		}
	}
	if _, err := railMode("payment.nagad", Credentials{Mode: "x"}); err == nil || !strings.Contains(err.Error(), "integration payment.nagad is not configured: mode must be test or live") {
		t.Errorf("invalid mode: %v", err)
	}
	const sandbox, production = "https://sandbox.test", "https://pay.test"
	for _, tc := range []struct {
		cred, override, mode, want string
	}{
		{"", "", ModeTest, sandbox},
		{"", "", ModeLive, production},
		{"", "http://127.0.0.1:9/", ModeLive, "http://127.0.0.1:9"},                        // the Config's override, either mode
		{"https://operator.test", "http://127.0.0.1:9", ModeTest, "https://operator.test"}, // base_url wins
	} {
		if got := railBase(Credentials{BaseURL: tc.cred}, ikit.Config{BaseURL: tc.override}, tc.mode, sandbox, production); got != tc.want {
			t.Errorf("railBase(%q, %q, %s) = %q, want %q", tc.cred, tc.override, tc.mode, got, tc.want)
		}
	}
}
