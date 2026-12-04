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
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/money"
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
	for _, bad := range []string{string(b), tok[:65], tok + "A", "", strings.Repeat("A", 66)} {
		if _, _, err := s.parse(bad); !apperr.IsNotFound(err) {
			t.Fatalf("accepted %q", bad)
		}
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

func TestSettingsSchemaAndDefaults(t *testing.T) {
	sch, err := jsonschemax.Compile("payments.settings", settingsSchema())
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(settingsDefaults()); err != nil {
		t.Fatalf("defaults: %v", err)
	}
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
	props := settingsSchema()["properties"].(map[string]any)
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
