package courier

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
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
	_, err := build(t, "pathao", creds("secret-a", "pw-a")).Track(ctx, "DLA1")
	must.NoErr(t, err, "owner")
	if tr, err := build(t, "pathao", creds("guess", "guess")).Track(ctx, "DLA1"); err == nil {
		t.Fatalf("wrong credentials reused the cached token: %+v (grants %d)", tr, grants)
	}
	if grants != 2 {
		t.Fatalf("token grants: %d, want 2 (one per credential set)", grants)
	}
}

// Compaction F5 (R2's review): courier.call read a 2xx whose body did not arrive (cut off before it, or empty) as an
// empty answer, so a parcel Steadfast may have booked was refused with "no detail" (a definite failure) and a track
// answered no status. Both are a retryable outage now.
func TestAnswerThatCannotBeReadIsAnOutage(t *testing.T) {
	cut := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !cut {
			w.WriteHeader(http.StatusOK)
			return
		}
		conn, buf, err := w.(http.Hijacker).Hijack() // 200 and a Content-Length the body never reaches
		if err != nil {
			return
		}
		_, _ = fmt.Fprint(buf, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 64\r\n\r\n")
		_ = buf.Flush()
		_ = conn.Close()
	}))
	defer srv.Close()
	p := build(t, "steadfast", map[string]string{"api_key": "k", "secret_key": "s", "base_url": srv.URL})
	ctx := context.Background()
	for _, c := range []bool{true, false} {
		cut = c
		parcel, err := p.CreateParcel(ctx, ParcelRequest{MerchantRef: "SO-F5", RecipientName: "R", RecipientPhone: "+8801712345678", Address: "Dhaka"})
		if !errors.Is(err, ikit.ErrUnavailable) || apperr.HasCode(err, "courier_rejected") {
			t.Fatalf("cut %v: a booking whose answer cannot be read: %+v %v", c, parcel, err)
		}
		if tr, err := p.Track(ctx, "15BAEB8A"); !errors.Is(err, ikit.ErrUnavailable) {
			t.Fatalf("cut %v: a track whose answer cannot be read: %+v %v", c, tr, err)
		}
	}
}

// R2's second F5 review: call's unreadable rule reaches every call that decodes an answer. A RedX cancel never reads
// its answer, so an empty 2xx (204 or an empty 200) is still a cancel; a customer history whose 2xx is empty is an
// outage (shield marks the provider degraded instead of caching zero deliveries), and so is a Pathao token grant
// (before, "no access token issued", integration_not_configured).
func TestEmptyAnswerOnlyFailsCallsThatReadIt(t *testing.T) {
	status := http.StatusNoContent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	defer srv.Close()
	ctx := context.Background()
	redx := build(t, "redx", map[string]string{"access_token": "RT", "webhook_token": "wt", "base_url": srv.URL})
	steadfast := build(t, "steadfast", map[string]string{"api_key": "k", "secret_key": "s", "base_url": srv.URL})
	pathao := build(t, "pathao", map[string]string{"client_id": "cid-empty", "client_secret": "cs", "username": "u@example.com",
		"password": "pw", "store_id": "1", "base_url": srv.URL})
	for _, status = range []int{http.StatusNoContent, http.StatusOK} {
		if tr, err := redx.CancelParcel(ctx, "RX1"); err != nil || tr.Status != StatusCancelled {
			t.Fatalf("%d: a redx cancel whose answer is empty: %+v %v", status, tr, err)
		}
		if h, err := steadfast.CustomerHistory(ctx, "+8801712345678"); !errors.Is(err, ikit.ErrUnavailable) {
			t.Fatalf("%d: a steadfast history whose answer is empty: %+v %v", status, h, err)
		}
		if h, err := pathao.CustomerHistory(ctx, "+8801712345678"); !errors.Is(err, ikit.ErrUnavailable) {
			t.Fatalf("%d: a pathao history (its token grant) whose answer is empty: %+v %v", status, h, err)
		}
	}
}

// BUG-1565: a booking is unknown (BookingUnknown) only when its request may have reached the courier: its answer cut off
// or a 5xx; not when the connection was refused (it never left) or the courier throttled it (429: not processed).
func TestBookingUnknownOnlyWhenTheRequestMayHaveReachedTheCourier(t *testing.T) {
	status := http.StatusBadGateway
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	ctx := context.Background()
	req := ParcelRequest{MerchantRef: "SO-1565", RecipientName: "R", RecipientPhone: "+8801712345678", Address: "Dhaka"}
	p := build(t, "steadfast", map[string]string{"api_key": "k", "secret_key": "s", "base_url": srv.URL})
	for st, unknown := range map[int]bool{http.StatusBadGateway: true, http.StatusOK: true, http.StatusTooManyRequests: false} {
		status = st
		if _, err := p.CreateParcel(ctx, req); !errors.Is(err, ikit.ErrUnavailable) || BookingUnknown(err) != unknown {
			t.Errorf("HTTP %d: %v, unknown %v", st, err, BookingUnknown(err))
		}
	}
	srv.Close() // nothing listens now: the connection is refused before anything is sent
	if _, err := p.CreateParcel(ctx, req); !errors.Is(err, ikit.ErrUnavailable) || BookingUnknown(err) {
		t.Errorf("refused connection: %v, unknown %v", err, BookingUnknown(err))
	}
}
