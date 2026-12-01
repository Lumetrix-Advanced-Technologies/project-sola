package wallet

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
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
