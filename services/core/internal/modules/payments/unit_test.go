package payments

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"github.com/patihash/owletly/core/internal/platform/testkit/tamper"
)

func TestCardDetection(t *testing.T) {
	cards := []string{"4111111111111111", "4111 1111 1111 1111", "4111-1111-1111-1111", "5555555555554444", "378282246310005",
		"paid with 4242424242424242 yesterday", "card:6011111111111117.", "4000 0566 5566 5556"}
	for _, c := range cards {
		if !containsCardNumber(c) {
			t.Errorf("not detected: %q", c)
		}
		if r := redactCards(c); containsCardNumber(r) || !strings.Contains(r, "[card redacted]") {
			t.Errorf("redact %q → %q", c, r)
		}
	}
	notCards := []string{"4111111111111112", "123456789012", "01a2319e-1907-7691-9c67-7d4be1007f1c", "SO-2026-000123",
		"12345678-1234-1234-1234-123456789012", "simpay_e3ffbf7319613cf641e501f3", "৳1,23,456.78", "41111111111111111111111",
		"1234 5678", "owletly:5e1d0000-0000-5000-8000-00000000c0de:order_prepayment:x:1"}
	for _, c := range notCards {
		if containsCardNumber(c) {
			t.Errorf("false positive: %q", c)
		}
	}
	// strict mode (paths, queries): provider ids glued to letters are not cards
	for _, id := range []string{"paymentID=TR0011ON4111111111111111&status=success", "pi_4111111111111111", "sim_abc4111111111111111xyz"} {
		if looksLikeCardParam(id) {
			t.Errorf("strict false positive: %q", id)
		}
	}
	for _, q := range []string{"paymentID=4111111111111111", "/v1/payments/attempts/4111-1111-1111-1111", "x=4111 1111 1111 1111&y=1"} {
		if !looksLikeCardParam(q) {
			t.Errorf("strict miss: %q", q)
		}
	}
	if got := redactCards("a 4111 1111 1111 1111 b 5555555555554444 c"); got != "a [card redacted] b [card redacted] c" {
		t.Errorf("multi redact %q", got)
	}
	if !containsCardInJSON(map[string]any{"a": []any{map[string]any{"b": "x 4111111111111111"}}}) || containsCardInJSON(map[string]any{"a": 4111111111111111.0}) {
		t.Error("json walk")
	}
}

func TestRedactingLogger(t *testing.T) {
	var buf bytes.Buffer
	l := newRedactingLogger(slog.New(slog.NewJSONHandler(&buf, nil)))
	if newRedactingLogger(l) != l {
		t.Error("double wrapping")
	}
	l.With("pan", "4111111111111111").WithGroup("g").Info("got 5555 5555 5555 4444", "err", errors.New("bad card 378282246310005"),
		"raw", []byte("4242424242424242"), "n", 42, "grp", slog.GroupValue(slog.String("inner", "6011111111111117")))
	out := buf.String()
	for _, pan := range []string{"4111111111111111", "5555 5555 5555 4444", "378282246310005", "4242424242424242", "6011111111111117"} {
		if strings.Contains(out, pan) {
			t.Fatalf("leaked %s in %s", pan, out)
		}
	}
	if strings.Count(out, "[card redacted]") != 5 || !strings.Contains(out, `"n":42`) {
		t.Fatalf("log %s", out)
	}
}

func TestReturnTokens(t *testing.T) {
	s := newTokenSigner("secret-a")
	tenant, attempt := uuid.New(), uuid.New()
	tok := s.issue(tenant, attempt)
	if strings.Contains(tok, tenant.String()) || len(tok) != 66 {
		t.Fatalf("token %q", tok)
	}
	gt, ga, err := s.parse(tok)
	if err != nil || gt != tenant || ga != attempt {
		t.Fatalf("parse %v %v %v", gt, ga, err)
	}
	if _, _, err := newTokenSigner("secret-b").parse(tok); !apperr.IsNotFound(err) {
		t.Fatal("other secret accepted")
	}
	b := []byte(tok)
	b[20] ^= 1
	alias, ok := tamper.Alias(tok) // decodes to the same bytes, but a token has one spelling (BUG-1554)
	if !ok {
		t.Fatal("a 66-character token has padding bits")
	}
	for _, bad := range []string{alias, string(b), tok[:65], tok + "A", "", strings.Repeat("A", 66)} {
		if _, _, err := s.parse(bad); !apperr.IsNotFound(err) {
			t.Fatalf("accepted %q", bad)
		}
	}
}

// BUG-0479: rotating OWLETLY_LINK_SECRET keeps the return links issued before it working while the old secret is
// listed in OWLETLY_LINK_SECRET_PREVIOUS (the tenant unmasked with the secret that signed it); new links are signed
// with the new secret only, and dropping the old secret ends the old links.
func TestReturnTokensSurviveRotation(t *testing.T) {
	tenant, attempt := uuid.New(), uuid.New()
	old := newTokenSigner("secret-a").issue(tenant, attempt)
	rotated := newTokenSigner("secret-b", "secret-a")
	if gt, ga, err := rotated.parse(old); err != nil || gt != tenant || ga != attempt {
		t.Fatalf("an old link after the rotation: %v %v %v", gt, ga, err)
	}
	fresh := rotated.issue(tenant, attempt)
	if fresh == old || fresh != newTokenSigner("secret-b").issue(tenant, attempt) {
		t.Fatal("new links are not signed with the new secret alone")
	}
	if _, _, err := newTokenSigner("secret-b").parse(old); !apperr.IsNotFound(err) {
		t.Fatal("an old link still works after the previous secret was dropped")
	}
	if _, _, err := newTokenSigner("secret-a").parse(fresh); !apperr.IsNotFound(err) {
		t.Fatal("a new link verified with the old secret")
	}
	if _, _, err := newTokenSigner("secret-b", "secret-c").parse(old); !apperr.IsNotFound(err) {
		t.Fatal("a link of an unlisted secret accepted")
	}
}

// BUG-0479: the Stripe link state (30 minutes) is verified with the current then the previous secrets, and still
// expires.
func TestLinkStateSurvivesRotation(t *testing.T) {
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	tenant := uuid.New()
	state := signLinkState("secret-a", tenant, now.Add(linkStateTTL))
	if got, err := parseLinkState([]string{"secret-b", "secret-a"}, state, now); err != nil || got != tenant {
		t.Fatalf("state after the rotation: %v %v", got, err)
	}
	if _, err := parseLinkState([]string{"secret-b"}, state, now); err == nil {
		t.Fatal("state accepted after the previous secret was dropped")
	}
	if _, err := parseLinkState([]string{"secret-b", "secret-a"}, state, now.Add(linkStateTTL+time.Second)); err == nil {
		t.Fatal("expired state accepted")
	}
}

func TestMerchantPatchRules(t *testing.T) {
	cur := map[string]any{"return_base_url": "http://localhost:8080", "platform_fee_bps": float64(0),
		"credentials": map[string]any{"bkash": map[string]any{"base_url": "https://sandbox"}}}
	ok := []map[string]any{
		{"attempt_ttl_minutes": 10},
		{"return_base_url": "http://localhost:8080"},
		{"return_base_url": nil},
		{"platform_fee_bps": float64(0)},
		{"credentials": map[string]any{"bkash": map[string]any{"base_url": "https://sandbox", "username": "x"}}},
	}
	for _, p := range ok {
		if err := checkMerchantPatch(p, cur); err != nil {
			t.Errorf("%v refused: %v", p, err)
		}
	}
	bad := []map[string]any{
		{"return_base_url": "https://evil"},
		{"return_base_url": map[string]any{"x": 1}},
		{"platform_fee_bps": float64(10)},
		{"connect_return_url": "https://evil"},
		{"credentials": map[string]any{"bkash": map[string]any{"base_url": "http://169.254.169.254"}}},
		{"stripe": nil},
	}
	for _, p := range bad {
		if err := checkMerchantPatch(p, cur); apperr.From(err).Status() != 403 {
			t.Errorf("%v allowed: %v", p, err)
		}
	}
}

// BUG-0464: return_base_url and connect_return_url left unset come from the deployment (they defaulted to localhost
// dev ports, so a production deployment sent shoppers back to http://localhost:8080); an operator's value wins.
func TestPublicURLsFromTheDeployment(t *testing.T) {
	dev := config.Default()
	dev.HTTPAddr = ":8181"
	prod := config.Default()
	prod.Env, prod.PublicBaseURL, prod.PublicAPIURL = config.EnvProd, "https://pay.owletly.com", "https://api.owletly.com"
	prodNoAPI := prod
	prodNoAPI.PublicAPIURL = ""
	for _, c := range []struct {
		cfg                            config.Config
		returnBase, connectReturn      string
		wantReturnBase, wantConnectRet string
	}{
		{dev, "", "", "http://localhost:8181", "http://localhost:5173/payments/providers"},
		{prod, "", "", "https://api.owletly.com", "https://app.owletly.com/payments/providers"},
		{prodNoAPI, " ", "", "https://pay.owletly.com", "https://app.owletly.com/payments/providers"},
		{prod, "https://core.example.com/", "https://console.example.com/pay", "https://core.example.com", "https://console.example.com/pay"},
	} {
		s := &service{d: &module.Deps{Config: c.cfg}}
		if rb, cr := s.publicURLs(c.returnBase, c.connectReturn); rb != c.wantReturnBase || cr != c.wantConnectRet {
			t.Errorf("%s %q %q: %q %q", c.cfg.Env, c.returnBase, c.connectReturn, rb, cr)
		}
	}
	// the defaults leave both unset (an empty value is valid; a host must still be http(s))
	sch, err := jsonschemax.Compile("payments.settings", settingsSpec().Schema)
	must.NoErr(t, err)
	if d := settingsSpec().Defaults; d["return_base_url"] != "" || d["connect_return_url"] != "" {
		t.Errorf("defaults %v", d)
	}
	if err := sch.Validate(map[string]any{"return_base_url": "javascript:alert(1)"}); err == nil {
		t.Error("a non-http return_base_url accepted")
	}
	// an operator's localhost value left on a production deployment is reported by health; development is exempt
	left := Settings{ReturnBaseURL: "http://localhost:8080", ConnectReturnURL: "https://app.owletly.com/payments/providers"}
	if got := (&service{d: &module.Deps{Config: prod}}).unreachableURLs(left); len(got) != 1 || got[0] != "return_base_url" {
		t.Errorf("unreachable in prod: %v", got)
	}
	if got := (&service{d: &module.Deps{Config: dev}}).unreachableURLs(left); len(got) != 0 {
		t.Errorf("unreachable in dev: %v", got)
	}
}

func TestSettingsSchemaAndDefaults(t *testing.T) {
	sch, err := jsonschemax.Compile("payments.settings", settingsSpec().Schema)
	must.NoErr(t, err)
	must.NoErr(t, sch.Validate(settingsSpec().Defaults), "defaults")
	for _, bad := range []map[string]any{
		{"providers_enabled": []any{"paypal"}},
		{"attempt_ttl_minutes": 1},
		{"platform_fee_bps": 5000},
		{"platform_fee_bps": 1}, // capped at 0 (D-587): Owletly takes no cut of buyer payments
		{"statement_descriptor": "4111111111111111"},
		{"credentials": map[string]any{"bkash": map[string]any{"base_url": "http://plain-http"}}},
		{"stripe": map[string]any{"mode": "prod"}},
		{"unknown": true},
	} {
		if err := sch.Validate(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	if err := (Settings{StatementDescriptor: "Dhaka Threads 24"}).validate(); err != nil {
		t.Error(err)
	}
	if err := (Settings{StatementDescriptor: "1234567"}).validate(); err == nil {
		t.Error("descriptor without a letter")
	}
	// the platform fee is capped at 0 everywhere: the schema (every write path, ops included) and validate, whose
	// message cites the founders' rule; the description the ops console shows says the same
	if err := sch.Validate(map[string]any{"platform_fee_bps": 0}); err != nil {
		t.Errorf("0 refused: %v", err)
	}
	err = (Settings{PlatformFeeBps: 150}).validate()
	if fe := apperr.From(err).Fields; len(fe) != 1 || fe[0].Field != "platform_fee_bps" || fe[0].Code != "d587_no_platform_fee" ||
		!strings.Contains(fe[0].Message, "D-587") || !strings.Contains(fe[0].Message, "no cut of buyer payments") {
		t.Errorf("platform fee: %v", err)
	}
	props := settingsSpec().Schema["properties"].(map[string]any)
	if d := props["platform_fee_bps"].(map[string]any); d["maximum"] != 0 || !strings.Contains(d["description"].(string), "D-587") {
		t.Errorf("schema %v", d)
	}
}

func TestStatusFromAmountsAndExpiry(t *testing.T) {
	a := &Attempt{Amount: money.BDT(1000), AmountCaptured: money.BDT(1000), AmountRefunded: money.BDT(0), AmountDisputeLost: money.BDT(0)}
	if statusFromAmounts(a) != stCaptured {
		t.Fatal("captured")
	}
	a.AmountRefunded = money.BDT(100)
	if statusFromAmounts(a) != stPartiallyRefunded {
		t.Fatal("partial")
	}
	a.AmountDisputeLost = money.BDT(900)
	if statusFromAmounts(a) != stRefunded {
		t.Fatal("refunded by refund + dispute")
	}
	a.recompute()
	if a.AmountRefundable.Minor != 0 {
		t.Fatal("refundable")
	}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if got := providerExpiry("stripe", now, now.Add(10*time.Minute)); got != now.Add(31*time.Minute) {
		t.Fatalf("stripe min expiry %v", got)
	}
	if got := providerExpiry("stripe", now, now.Add(48*time.Hour)); got.Sub(now) > 24*time.Hour {
		t.Fatalf("stripe max expiry %v", got)
	}
	if got := providerExpiry("bkash", now, now.Add(10*time.Minute)); got != now.Add(10*time.Minute) {
		t.Fatalf("other expiry %v", got)
	}
}

func TestNormalizeRequest(t *testing.T) {
	in := contracts.PaymentRequest{Purpose: "order_prepayment", RefType: "sales.order", RefID: uuid.New(), Amount: money.New(100, "bdt"),
		ReturnURL: "https://x.test/ok", IdempotencyKey: " k ", Description: "card 4111111111111111", Provider: " BKASH "}
	out, err := normalize(in)
	if err != nil || out.Amount.Currency != "BDT" || out.IdempotencyKey != "k" || out.Provider != "bkash" || strings.Contains(out.Description, "4111") {
		t.Fatalf("normalize %+v %v", out, err)
	}
	for _, u := range []string{"ftp://x", "/relative", "https://user:pw@x.test/", "javascript:alert(1)"} {
		in.ReturnURL = u
		if _, err := normalize(in); err == nil {
			t.Errorf("return url %q accepted", u)
		}
	}
	if requestHash(out) == requestHash(contracts.PaymentRequest{}) {
		t.Fatal("hash")
	}
}
