package wallet

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// R17 (shield review 2026-11-27): the bKash id_token cache was keyed by base URL + app_key only, so
// any configuration presenting a known app_key — with a wrong secret, username or password — got the
// token another merchant's credentials had obtained and could create payments and refunds on that
// merchant's bKash account.
func TestBkashTokenCacheRequiresTheFullCredentials(t *testing.T) {
	grants := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tokenized/checkout/token/grant" {
			grants++
			if r.Header.Get("username") != "merchant-a" || r.Header.Get("password") != "pw-a" {
				w.WriteHeader(401)
				return
			}
			_, _ = w.Write([]byte(`{"id_token":"IDT-A","expires_in":3600,"statusCode":"0000"}`))
			return
		}
		if r.Header.Get("Authorization") != "IDT-A" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(`{"paymentID":"TR-A-1","bkashURL":"https://sandbox.payment.bkash.com/?paymentId=TR-A-1","statusCode":"0000","transactionStatus":"Initiated","amount":"120.00","currency":"BDT"}`))
	}))
	defer srv.Close()
	ctx := context.Background()
	req := PaymentRequest{IdempotencyKey: "o:advance:1:bkash", MerchantRef: "DT-1-ADV1", AmountMinor: 12000, Currency: "BDT",
		CallbackURL: "https://core.example/hooks/shield/bkash/callback"}
	owner := build(t, "bkash", map[string]string{"app_key": "shared-ak", "app_secret": "as-a", "username": "merchant-a", "password": "pw-a", "base_url": srv.URL})
	_, err := owner.CreatePayment(ctx, req)
	must.NoErr(t, err, "owner")
	intruder := build(t, "bkash", map[string]string{"app_key": "shared-ak", "app_secret": "guess", "username": "merchant-b", "password": "guess", "base_url": srv.URL})
	if p, err := intruder.CreatePayment(ctx, req); err == nil {
		t.Fatalf("wrong credentials reused the cached token: payment %+v (grants %d)", p, grants)
	}
	if grants != 2 {
		t.Fatalf("token grants: %d, want 2 (one per credential set)", grants)
	}
	if _, err := owner.CreatePayment(ctx, req); err != nil || grants != 2 {
		t.Fatalf("owner's cached token: %v (grants %d)", err, grants)
	}
}

// BUG-1002: a refund call is not idempotent at bKash (no idempotency key, up to 10 partial refunds per payment), so call
// must tell an outage that came before the request reached the provider (safe to send again) from one that came after
// it may have (maybeSent: a dropped connection, a timeout waiting for the answer, a 5xx, an answer that cannot be read).
func TestCallTellsWhetherTheRequestMayHaveBeenSent(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/drop":
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
		case "/502":
			w.WriteHeader(http.StatusBadGateway)
		case "/429":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/garbled":
			_, _ = w.Write([]byte("<html>upstream</html>"))
		case "/cut":
			cutAnswer(w, ``)
		case "/empty":
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()
	var out map[string]any
	for path, sent := range map[string]bool{"/drop": true, "/502": true, "/garbled": true, "/cut": true, "/empty": true, "/429": false} {
		err := call(context.Background(), srv.Client(), "bkash", http.MethodPost, srv.URL+path, nil, map[string]string{"a": "b"}, &out)
		if !errors.Is(err, ikit.ErrUnavailable) || maybeSent(err) != sent {
			t.Fatalf("%s: %v (maybe sent %v, want %v)", path, err, maybeSent(err), sent)
		}
	}
	// refused before anything was sent: a closed port, and a context given up before the call
	closed := httptest.NewServer(http.NotFoundHandler())
	gone := closed.URL
	closed.Close()
	if err := call(context.Background(), nil, "bkash", http.MethodPost, gone+"/refund", nil, nil, nil); !errors.Is(err, ikit.ErrUnavailable) || maybeSent(err) {
		t.Fatalf("connection refused: %v (maybe sent %v)", err, maybeSent(err))
	}
	before := hits.Load()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := call(ctx, srv.Client(), "bkash", http.MethodPost, srv.URL+"/drop", nil, nil, nil); !errors.Is(err, ikit.ErrUnavailable) || maybeSent(err) || hits.Load() != before {
		t.Fatalf("a cancelled call: %v (maybe sent %v, requests %d)", err, maybeSent(err), hits.Load()-before)
	}
}

// cutAnswer answers 200 with a Content-Length its body never reaches, then drops the connection: the answer the wallet
// sent after it acted on the call, cut off on the way.
func cutAnswer(w http.ResponseWriter, body string) {
	conn, buf, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(buf, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", len(body)+64, body)
	_ = buf.Flush()
	_ = conn.Close()
}

// Compaction F5 (R2's review): wallet.call read a 2xx whose body did not arrive (cut off, or empty) as an empty answer,
// so a bKash v1 refund bKash may have executed read as a failed refund (inviting a second one) and a Nagad verify as a
// failed payment. Both are an outcome nobody knows now: the refund ErrRefundOutcomeUnknown (never retried, settled in
// the merchant's panel), the verify a retryable outage; an execute whose answer was lost is settled by the query.
func TestAnswerThatCannotBeReadIsNeverAnOutcome(t *testing.T) {
	var answer atomic.Value // the next refund's or verify's answer: "cut" or "empty"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tokenized/checkout/token/grant":
			_, _ = w.Write([]byte(`{"id_token":"IDT-F5","expires_in":3600,"statusCode":"0000"}`))
		case "/tokenized/checkout/payment/status":
			_, _ = w.Write([]byte(`{"paymentID":"TR-F5","trxID":"TRX-F5","transactionStatus":"Completed","amount":"120.00","statusCode":"0000"}`))
		case "/tokenized/checkout/payment/refund", "/tokenized/checkout/execute", "/api/dfs/verify/payment/MDEy":
			if answer.Load() == "cut" {
				cutAnswer(w, ``) // cut off before its body: until F5 read as an empty answer
				return
			}
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	bk := build(t, "bkash", map[string]string{"app_key": "ak-f5", "app_secret": "as", "username": "u", "password": "p", "base_url": srv.URL})
	for _, a := range []string{"cut", "empty"} {
		answer.Store(a)
		r, err := bk.Refund(ctx, RefundRequest{PaymentID: "TR-F5", AmountMinor: 5000})
		if !errors.Is(err, ErrRefundOutcomeUnknown) || errors.Is(err, ikit.ErrUnavailable) {
			t.Fatalf("%s: a refund whose answer cannot be read: %+v %v", a, r, err)
		}
		p, err := bk.ExecutePayment(ctx, "TR-F5")
		if err != nil || p.Status != StatusCompleted || p.TrxID != "TRX-F5" {
			t.Fatalf("%s: an execute whose answer cannot be read is settled by the query: %+v %v", a, p, err)
		}
	}
	nagad := nagadForTest(t, srv.URL)
	for _, a := range []string{"cut", "empty"} {
		answer.Store(a)
		if p, err := nagad.Verify(ctx, "MDEy"); !errors.Is(err, ikit.ErrUnavailable) {
			t.Fatalf("%s: a verify whose answer cannot be read must be retried, not read as %+v (%v)", a, p, err)
		}
	}
}

// nagadForTest is a Nagad adapter on base with fresh keys (the verify call needs none of them).
func nagadForTest(t *testing.T, base string) Provider {
	t.Helper()
	pg, _ := rsa.GenerateKey(rand.Reader, 2048)
	merchant, _ := rsa.GenerateKey(rand.Reader, 2048)
	pgPub, _ := x509.MarshalPKIXPublicKey(&pg.PublicKey)
	merchantPriv, _ := x509.MarshalPKCS8PrivateKey(merchant)
	return build(t, "nagad", map[string]string{"merchant_id": "683002007104225", "merchant_number": "01711111111",
		"merchant_private_key": base64.StdEncoding.EncodeToString(merchantPriv), "pg_public_key": base64.StdEncoding.EncodeToString(pgPub),
		"base_url": base})
}
