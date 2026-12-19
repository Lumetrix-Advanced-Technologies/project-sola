package wallet

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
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
	if _, err := owner.CreatePayment(ctx, req); err != nil {
		t.Fatalf("owner: %v", err)
	}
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
		}
	}))
	defer srv.Close()
	var out map[string]any
	for path, sent := range map[string]bool{"/drop": true, "/502": true, "/garbled": true, "/429": false} {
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
