package telephony

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

func TestGatewayAdapter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer gk" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "POST" && r.URL.Path == "/calls":
			var in CallRequest
			_ = json.NewDecoder(r.Body).Decode(&in)
			if r.Header.Get("Idempotency-Key") != in.Ref || in.From != "09610000000" || in.Language != "bn" {
				t.Errorf("place %+v", in)
			}
			_, _ = w.Write([]byte(`{"id":"CALL-1","ref":"` + in.Ref + `","status":"queued"}`))
		case r.URL.Path == "/calls/CALL-1":
			_, _ = w.Write([]byte(`{"id":"CALL-1","status":"completed","outcome":"confirmed","dtmf":"1","duration_sec":31}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	f, ok := Adapters.Lookup("gateway")
	if !ok {
		t.Fatal("gateway not registered")
	}
	p, err := f(ikit.Config{Name: "gateway", Credentials: map[string]string{"base_url": srv.URL, "api_key": "gk", "webhook_secret": "ws",
		"caller_id": "09610000000"}, Clock: clock.NewFixed(time.Date(2026, 11, 20, 4, 0, 0, 0, time.UTC))})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c, err := p.PlaceCall(ctx, CallRequest{Ref: "o:voice:1", To: "+8801711000001", Language: "bn", Turns: []string{"hello"}})
	if err != nil || c.ID != "CALL-1" || c.Status != StatusQueued {
		t.Fatalf("place %+v %v", c, err)
	}
	if got, err := p.GetCall(ctx, "CALL-1"); err != nil || got.Outcome != OutcomeConfirmed || got.DurationSec != 31 {
		t.Fatalf("get %+v %v", got, err)
	}
	body := []byte(`{"id":"CALL-1","status":"completed","outcome":"declined"}`)
	if _, err := p.ParseResultWebhook(body, http.Header{ikit.SignatureHeader: {"sha256=00"}}); err == nil {
		t.Fatal("forged result accepted")
	}
	got, err := p.ParseResultWebhook(body, http.Header{ikit.SignatureHeader: {"sha256=" + ikit.SignHex("ws", body)}})
	if err != nil || got.Outcome != OutcomeDeclined {
		t.Fatalf("webhook %+v %v", got, err)
	}
	if _, err := f(ikit.Config{Name: "gateway", Credentials: map[string]string{"base_url": "ftp://x"}}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("bad base url: %v", err)
	}
}

func TestTelephonySimulator(t *testing.T) {
	clk := clock.NewFixed(time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC))
	s := NewSimulator(ikit.Config{Name: "gateway", Clock: clk, WebhookSecret: "sec"})
	ctx := context.Background()
	for to, want := range map[string][2]string{"+8801711000001": {StatusCompleted, OutcomeConfirmed}, "+8801711000005": {StatusCompleted, OutcomeDeclined},
		"+8801711000006": {StatusCompleted, OutcomeAddressChanged}, "+8801711000007": {StatusNoAnswer, ""}, "+8801711000008": {StatusBusy, ""},
		"+8801711000009": {StatusFailed, ""}} {
		c, err := s.PlaceCall(ctx, CallRequest{Ref: to, To: to})
		if err != nil || c.Status != StatusQueued {
			t.Fatalf("place %v", err)
		}
		if again, _ := s.PlaceCall(ctx, CallRequest{Ref: to, To: to}); again.ID != c.ID {
			t.Fatal("not idempotent per ref")
		}
		got, _ := NewSimulator(ikit.Config{Name: "gateway", Clock: clk}).GetCall(ctx, c.ID) // decoded by another instance
		if got.Status != want[0] || got.Outcome != want[1] {
			t.Errorf("%s → %s/%s want %v", to, got.Status, got.Outcome, want)
		}
		body, h, _ := s.ResultWebhook(c.ID)
		if _, err := s.ParseResultWebhook(body, h); err != nil {
			t.Fatalf("signed result rejected: %v", err)
		}
	}
}

// TestGatewayAdapterAgainstTheVoiceGateway runs this adapter against Owletly's real voice gateway (beta A13:
// services/telephony-gateway with Asterisk and a softphone, deploy/voice/tests/e2e.sh sets OWLETLY_VOICE_E2E_*; skipped
// without it): a Bangla call placed, idempotent per ref, read back by GetCall until the softphone's key 1 confirms it.
func TestGatewayAdapterAgainstTheVoiceGateway(t *testing.T) {
	url := os.Getenv("OWLETLY_VOICE_E2E_URL")
	if url == "" {
		t.Skip("OWLETLY_VOICE_E2E_URL is not set: run deploy/voice/tests/e2e.sh")
	}
	f, _ := Adapters.Lookup(NameGateway)
	p, err := f(ikit.Config{Name: NameGateway, Credentials: map[string]string{CredBaseURL: url, CredAPIKey: os.Getenv("OWLETLY_VOICE_E2E_API_KEY"),
		CredWebhookSecret: os.Getenv("OWLETLY_VOICE_E2E_WEBHOOK_SECRET"), CredCallerID: os.Getenv("OWLETLY_VOICE_E2E_CALLER_ID")}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	req := CallRequest{Ref: "adapter-e2e:" + time.Now().Format("150405.000"), To: "+8801711000001", Language: "bn", MaxDurationSec: 120,
		Turns: []string{"আসসালামু আলাইকুম, রং বাজার থেকে একটি স্বয়ংক্রিয় কল।", "অর্ডার নিশ্চিত করতে ১ চাপুন, বাতিল করতে ২ চাপুন।"}}
	c, err := p.PlaceCall(ctx, req)
	if err != nil || c.Status != StatusQueued || c.ID == "" {
		t.Fatalf("place: %+v %v", c, err)
	}
	if again, err := p.PlaceCall(ctx, req); err != nil || again.ID != c.ID {
		t.Fatalf("a retry placed another call: %+v %v", again, err)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for {
		got, err := p.GetCall(ctx, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != StatusQueued && got.Status != StatusRinging {
			if got.Status != StatusCompleted || got.Outcome != OutcomeConfirmed || got.DTMF != "1" || got.DurationSec <= 0 {
				t.Fatalf("result %+v", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("still %s", got.Status)
		}
		time.Sleep(time.Second)
	}
}

// BUG-1509: the gateway's quiet-hours refusal (422 quiet_hours with retry_at) reaches shield as a QuietHoursError with
// its time, not as a rejected call; any other 422, or one without a usable retry_at, stays call_rejected.
func TestGatewayQuietHoursRefusal(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	f, _ := Adapters.Lookup("gateway")
	p, err := f(ikit.Config{Name: "gateway", Credentials: map[string]string{"base_url": srv.URL, "api_key": "gk"}})
	if err != nil {
		t.Fatal(err)
	}
	req := CallRequest{Ref: "o:voice:1", To: "+8801711000001", Language: "bn", Turns: []string{"hello"}}
	body = `{"code":"quiet_hours","message":"no calls during quiet hours","retry_at":"2026-12-27T03:00:00Z"}`
	_, err = p.PlaceCall(context.Background(), req)
	if at, ok := QuietUntil(err); !ok || !at.Equal(time.Date(2026, 12, 27, 3, 0, 0, 0, time.UTC)) {
		t.Fatalf("quiet hours: %v (%v %v)", err, at, ok)
	}
	for _, b := range []string{`{"code":"invalid_number","message":"x"}`, `{"code":"quiet_hours"}`, `not json`} {
		body = b
		_, err = p.PlaceCall(context.Background(), req)
		if _, ok := QuietUntil(err); ok || !apperr.HasCode(err, "call_rejected") {
			t.Fatalf("%s: %v", b, err)
		}
	}
}
