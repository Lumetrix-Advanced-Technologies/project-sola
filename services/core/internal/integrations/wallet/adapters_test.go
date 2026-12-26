package wallet

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

func build(t *testing.T, name string, creds map[string]string) Provider {
	t.Helper()
	f, ok := Adapters.Lookup(name)
	if !ok {
		t.Fatalf("%s not registered", name)
	}
	p, err := f(ikit.Config{Name: name, Credentials: creds, Clock: clock.NewFixed(time.Date(2026, 11, 20, 4, 0, 0, 0, time.UTC))})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return p
}

func TestBkashAdapter(t *testing.T) {
	executed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tokenized/checkout/token/grant" {
			if r.Header.Get("username") != "u" || r.Header.Get("password") != "p" {
				w.WriteHeader(401)
				return
			}
			_, _ = w.Write([]byte(`{"id_token":"IDT","expires_in":3600,"statusCode":"0000"}`))
			return
		}
		if r.Header.Get("Authorization") != "IDT" || r.Header.Get("X-App-Key") != "ak" {
			w.WriteHeader(401)
			return
		}
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		switch r.URL.Path {
		case "/tokenized/checkout/create":
			if in["amount"] != "120.00" || in["mode"] != "0011" || !strings.HasSuffix(in["callbackURL"], "/hooks/shield/bkash/callback") {
				t.Errorf("create body %+v", in)
			}
			_, _ = w.Write([]byte(`{"paymentID":"TR0011abc","bkashURL":"https://sandbox.payment.bkash.com/?paymentId=TR0011abc","statusCode":"0000","transactionStatus":"Initiated","amount":"120.00","currency":"BDT"}`))
		case "/tokenized/checkout/execute":
			executed = true
			_, _ = w.Write([]byte(`{"paymentID":"TR0011abc","trxID":"BFK90XYZ","transactionStatus":"Completed","amount":"120.00","currency":"BDT","statusCode":"0000"}`))
		case "/tokenized/checkout/payment/status":
			st := "Initiated"
			if executed {
				st = "Completed"
			}
			_, _ = w.Write([]byte(`{"paymentID":"TR0011abc","trxID":"BFK90XYZ","transactionStatus":"` + st + `","amount":"120.00","currency":"BDT"}`))
		case "/tokenized/checkout/payment/refund":
			if in["trxID"] != "BFK90XYZ" || in["amount"] != "120.00" || in["sku"] != "advance" { // shield's default label
				t.Errorf("refund body %+v", in)
			}
			_, _ = w.Write([]byte(`{"refundTrxID":"RFD1","transactionStatus":"Completed"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	p := build(t, "bkash", map[string]string{"app_key": "ak", "app_secret": "as", "username": "u", "password": "p", "base_url": srv.URL})
	ctx := context.Background()
	pay, err := p.CreatePayment(ctx, PaymentRequest{IdempotencyKey: "o:advance:1:bkash", MerchantRef: "DT-1-ADV1", AmountMinor: 12000, Currency: "BDT",
		PayerPhone: "+8801711000003", CallbackURL: "https://core.example/hooks/shield/bkash/callback"})
	if err != nil || pay.ID != "TR0011abc" || pay.Status != StatusInitiated || !strings.Contains(pay.RedirectURL, "bkash") {
		t.Fatalf("create %+v %v", pay, err)
	}
	if v, err := p.Verify(ctx, pay.ID); err != nil || v.Status != StatusInitiated {
		t.Fatalf("verify before execute %+v %v", v, err)
	}
	ex, err := p.ExecutePayment(ctx, pay.ID)
	if err != nil || ex.Status != StatusCompleted || ex.TrxID != "BFK90XYZ" || ex.AmountMinor != 12000 {
		t.Fatalf("execute %+v %v", ex, err)
	}
	rf, err := p.Refund(ctx, RefundRequest{PaymentID: pay.ID, AmountMinor: 12000, Reason: "order cancelled"})
	if err != nil || rf.Status != StatusCompleted || rf.ID != "RFD1" {
		t.Fatalf("refund %+v %v", rf, err)
	}
	ev, err := p.ParseWebhook([]byte(`{"paymentID":"TR0011abc","transactionStatus":"Completed","amount":"120.00"}`), nil)
	if err != nil || ev.PaymentID != "TR0011abc" || ev.Status != StatusCompleted {
		t.Fatalf("webhook %+v %v", ev, err)
	}
}

// BUG-0505: bKash answers a refusal of a refund with HTTP 200 and an error code (statusCode, or errorCode on older
// gateways). The two the operator can act on are distinct states: 2071 (past the 60-day refund window: refund outside
// Owletly) and 2023 (the merchant's collection balance is too low: add funds, refund again); any other code is a
// rejection with bKash's message. None is retried by itself; a completed refund is unchanged.
func TestBkashRefundErrorCodes(t *testing.T) {
	var answer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tokenized/checkout/token/grant":
			_, _ = w.Write([]byte(`{"id_token":"IDT-0505","expires_in":3600,"statusCode":"0000"}`))
		case "/tokenized/checkout/payment/status":
			_, _ = w.Write([]byte(`{"paymentID":"TR0505","trxID":"BFK0505","transactionStatus":"Completed","amount":"500.00","currency":"BDT","statusCode":"0000"}`))
		case "/tokenized/checkout/payment/refund":
			_, _ = w.Write([]byte(answer))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	p := build(t, "bkash", map[string]string{"app_key": "ak-0505", "app_secret": "as", "username": "u", "password": "p", "base_url": srv.URL})
	ctx := context.Background()
	for _, c := range []struct{ answer, code string }{
		{`{"statusCode":"2071","statusMessage":"Refund after 60 days not allowed"}`, "refund_window_closed"},
		{`{"errorCode":"2071","errorMessage":"Refund after 60 days not allowed"}`, "refund_window_closed"},
		{`{"statusCode":"2023","statusMessage":"Insufficient Balance"}`, "insufficient_provider_balance"},
		{`{"errorCode":"2023","errorMessage":"Insufficient Balance"}`, "insufficient_provider_balance"},
		{`{"statusCode":"2029","statusMessage":"Duplicate for All Transactions"}`, "wallet_rejected"},
	} {
		answer = c.answer
		rf, err := p.Refund(ctx, RefundRequest{PaymentID: "TR0505", AmountMinor: 50000, Reason: "order cancelled"})
		if !apperr.HasCode(err, c.code) || apperr.From(err).Kind != apperr.KindUnprocessable || rf.ID != "" {
			t.Fatalf("%s: refund %+v, err %v; want %s", c.answer, rf, err, c.code)
		}
		if c.code == "wallet_rejected" && !strings.Contains(err.Error(), "Duplicate for All Transactions") {
			t.Fatalf("bKash's message lost: %v", err)
		}
	}
	answer = `{"refundTrxID":"RFD0505","transactionStatus":"Completed","statusCode":"0000","statusMessage":"Successful"}`
	if rf, err := p.Refund(ctx, RefundRequest{PaymentID: "TR0505", AmountMinor: 50000}); err != nil || rf.Status != StatusCompleted || rf.ID != "RFD0505" {
		t.Fatalf("completed refund %+v %v", rf, err)
	}
	answer = `{"refundTrxID":"RFD0506","transactionStatus":"Failed","statusCode":"0000"}` // no reason stated: a failed refund, as before
	if rf, err := p.Refund(ctx, RefundRequest{PaymentID: "TR0505", AmountMinor: 50000}); err != nil || rf.Status != StatusFailed {
		t.Fatalf("failed refund %+v %v", rf, err)
	}
}

// fakeNagad plays Nagad: decrypts with the PG private key, answers encrypted with the merchant public key.
func TestNagadAdapter(t *testing.T) {
	pgKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	merchantKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	pgPub, _ := x509.MarshalPKIXPublicKey(&pgKey.PublicKey)
	merchantPriv, _ := x509.MarshalPKCS8PrivateKey(merchantKey)
	open := func(sens, sig string) map[string]string {
		enc, _ := base64.StdEncoding.DecodeString(sens)
		plain, err := rsa.DecryptPKCS1v15(rand.Reader, pgKey, enc)
		if err != nil {
			t.Fatalf("nagad cannot decrypt: %v", err)
		}
		s, _ := base64.StdEncoding.DecodeString(sig)
		sum := sha256.Sum256(plain)
		if err := rsa.VerifyPKCS1v15(&merchantKey.PublicKey, crypto.SHA256, sum[:], s); err != nil {
			t.Fatalf("bad merchant signature: %v", err)
		}
		var m map[string]string
		_ = json.Unmarshal(plain, &m)
		return m
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-KM-Api-Version") != "v-0.2.0" {
			w.WriteHeader(400)
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/dfs/check-out/initialize/683002007104225/"):
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			m := open(in["sensitiveData"], in["signature"])
			if m["merchantId"] != "683002007104225" || len(m["orderId"]) > 20 {
				t.Errorf("init sensitive %+v", m)
			}
			plain, _ := json.Marshal(map[string]string{"paymentReferenceId": "MTEyMDE0MDYxMjQ", "challenge": "c0ffee"})
			enc, _ := rsa.EncryptPKCS1v15(rand.Reader, &merchantKey.PublicKey, plain)
			_ = json.NewEncoder(w).Encode(map[string]string{"sensitiveData": base64.StdEncoding.EncodeToString(enc), "signature": "x"})
		case r.URL.Path == "/api/dfs/check-out/complete/MTEyMDE0MDYxMjQ":
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			m := open(in["sensitiveData"], in["signature"])
			if m["amount"] != "120.00" || m["challenge"] != "c0ffee" || m["currencyCode"] != "050" {
				t.Errorf("complete sensitive %+v", m)
			}
			_, _ = w.Write([]byte(`{"status":"Success","callBackUrl":"https://sandbox.mynagad.com/check-out/MTEyMDE0MDYxMjQ"}`))
		case r.URL.Path == "/api/dfs/verify/payment/MTEyMDE0MDYxMjQ":
			_, _ = w.Write([]byte(`{"merchantId":"683002007104225","orderId":"OWLETLY1","paymentRefId":"MTEyMDE0MDYxMjQ","amount":"120","clientMobileNo":"017****0003","issuerPaymentRefNo":"000NGD1","status":"Success","statusCode":"000"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	creds := map[string]string{"merchant_id": "683002007104225", "merchant_number": "01711111111",
		"merchant_private_key": base64.StdEncoding.EncodeToString(merchantPriv), "pg_public_key": base64.StdEncoding.EncodeToString(pgPub), "base_url": srv.URL}
	p := build(t, "nagad", creds)
	ctx := context.Background()
	req := PaymentRequest{IdempotencyKey: "o:advance:1:nagad", MerchantRef: "DT-1-ADV1", AmountMinor: 12000, Currency: "BDT", CallbackURL: "https://core.example/hooks/shield/nagad/callback"}
	pay, err := p.CreatePayment(ctx, req)
	if err != nil || pay.ID != "MTEyMDE0MDYxMjQ" || !strings.Contains(pay.RedirectURL, "check-out") {
		t.Fatalf("create %+v %v", pay, err)
	}
	if again, _ := p.CreatePayment(ctx, req); again.ID != pay.ID {
		t.Fatal("create not idempotent per key")
	}
	v, err := p.ExecutePayment(ctx, pay.ID)
	if err != nil || v.Status != StatusCompleted || v.AmountMinor != 12000 || v.TrxID != "000NGD1" {
		t.Fatalf("verify %+v %v", v, err)
	}
	if _, err := p.Refund(ctx, RefundRequest{PaymentID: pay.ID, AmountMinor: 100}); !apperr.HasCode(err, "refund_unsupported") {
		t.Fatalf("refund: %v", err)
	}
	ev, err := p.ParseWebhook([]byte("merchant=683002007104225&order_id=OWLETLY1&payment_ref_id=MTEyMDE0MDYxMjQ&status=Success"), nil)
	if err != nil || ev.PaymentID != "MTEyMDE0MDYxMjQ" || ev.Status != StatusCompleted {
		t.Fatalf("webhook %+v %v", ev, err)
	}
	f, _ := Adapters.Lookup("nagad")
	if _, err := f(ikit.Config{Name: "nagad", Credentials: map[string]string{"merchant_id": "1", "merchant_private_key": "bad", "pg_public_key": "bad"}}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("bad keys: %v", err)
	}
}

func TestWalletSimulator(t *testing.T) {
	clk := clock.NewFixed(time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC))
	s := NewSimulator(ikit.Config{Name: "bkash", Clock: clk, WebhookSecret: "sec"})
	ctx := context.Background()
	for phone, want := range map[string]string{"+8801711000003": StatusCompleted, "+8801711000007": StatusFailed, "+8801711000008": StatusCancelled,
		"+8801711000009": StatusExpired} {
		p, err := s.CreatePayment(ctx, PaymentRequest{IdempotencyKey: phone, AmountMinor: 12000, PayerPhone: phone, CallbackURL: "https://x/cb"})
		if err != nil || !strings.Contains(p.RedirectURL, "paymentID="+p.ID) {
			t.Fatalf("create %+v %v", p, err)
		}
		ex, _ := s.ExecutePayment(ctx, p.ID)
		if ex.Status != want {
			t.Errorf("%s → %s want %s", phone, ex.Status, want)
		}
		// a fresh instance (restart) recomputes amount and outcome from the id
		other := NewSimulator(ikit.Config{Name: "bkash", Clock: clk})
		if v, _ := other.ExecutePayment(ctx, p.ID); v.Status != want || v.AmountMinor != 12000 {
			t.Errorf("adopted %s → %+v", phone, v)
		}
	}
}

// TestWalletSimulatorLosesTheRefundAnswer (BUG-1092 / BUG-1108): LoseAnswer("refund") makes the simulator what a live
// wallet is when the connection drops after the refund request was sent — the refund is made, the caller learns only
// ErrRefundOutcomeUnknown — so shield's one-refund rule for that answer can be tested.
func TestWalletSimulatorLosesTheRefundAnswer(t *testing.T) {
	clk := clock.NewFixed(time.Date(2026, 12, 22, 4, 0, 0, 0, time.UTC))
	s := NewSimulator(ikit.Config{Name: "bkash", Clock: clk, WebhookSecret: "sec"})
	ctx := context.Background()
	p, err := s.CreatePayment(ctx, PaymentRequest{IdempotencyKey: "k1", AmountMinor: 12000, PayerPhone: "+8801711000003", CallbackURL: "https://x/cb"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExecutePayment(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	s.LoseAnswer("refund", true)
	_, err = s.Refund(ctx, RefundRequest{PaymentID: p.ID, AmountMinor: 12000, Reason: "lost"})
	if !errors.Is(err, ErrRefundOutcomeUnknown) || !apperr.HasCode(err, "refund_outcome_unknown") {
		t.Fatalf("lost answer: %v", err)
	}
	if rf := s.Refunds(); len(rf) != 1 || rf[0].PaymentID != p.ID || rf[0].Status != StatusCompleted {
		t.Fatalf("the refund was made on the wallet's side: %+v", rf)
	}
	if v, _ := s.Verify(ctx, p.ID); v.Status != StatusRefunded {
		t.Fatalf("payment after the lost refund: %s", v.Status)
	}
	s.LoseAnswer("refund", false)
	if _, err := s.Refund(ctx, RefundRequest{PaymentID: p.ID, AmountMinor: 12000, Reason: "again"}); !apperr.HasCode(err, "payment_not_refundable") {
		t.Fatalf("a second refund of a refunded payment: %v", err)
	}
}
