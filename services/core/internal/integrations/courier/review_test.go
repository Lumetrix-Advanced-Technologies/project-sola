package courier

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// R17 (shield review 2026-11-27): the Pathao access-token cache was keyed by base URL + client_id +
// username (the merchant's login e-mail) only, so a configuration with a known client id and e-mail
// but a wrong secret/password got another merchant's token: it could book, track and read that
// merchant's parcels.
func TestPathaoTokenCacheRequiresTheFullCredentials(t *testing.T) {
	grants := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/aladdin/api/v1/issue-token" {
			grants++
			var in map[string]string
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in["client_secret"] != "secret-a" || in["password"] != "pw-a" {
				w.WriteHeader(401)
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"AT-A","expires_in":432000}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer AT-A" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"consignment_id":"DLA1","order_status":"Pending","order_status_slug":"Pending","updated_at":"2026-11-20 12:00:00"}}`))
	}))
	defer srv.Close()
	ctx := context.Background()
	creds := func(secret, pw string) map[string]string {
		return map[string]string{"client_id": "cid-1", "client_secret": secret, "username": "shop@example.com", "password": pw,
			"store_id": "77", "base_url": srv.URL}
	}
	if _, err := build(t, "pathao", creds("secret-a", "pw-a")).Track(ctx, "DLA1"); err != nil {
		t.Fatalf("owner: %v", err)
	}
	if tr, err := build(t, "pathao", creds("guess", "guess")).Track(ctx, "DLA1"); err == nil {
		t.Fatalf("wrong credentials reused the cached token: %+v (grants %d)", tr, grants)
	}
	if grants != 2 {
		t.Fatalf("token grants: %d, want 2 (one per credential set)", grants)
	}
}
