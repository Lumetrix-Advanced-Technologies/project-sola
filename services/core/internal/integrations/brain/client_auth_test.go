package brain

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// recorder is a fake owletly-brain that requires a bearer key on /v1/* (as brain does when OWLETLY_BRAIN_API_KEY is
// set) and records what it received.
type recorder struct {
	mu     sync.Mutex
	key    string
	auth   map[string]string
	bodies map[string]map[string]any
	delay  time.Duration
}

func (r *recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.auth[req.URL.Path] = req.Header.Get("Authorization")
	var body map[string]any
	b, _ := io.ReadAll(req.Body)
	_ = json.Unmarshal(b, &body)
	r.bodies[req.URL.Path] = body
	delay := r.delay
	r.mu.Unlock()
	if r.key != "" && req.Header.Get("Authorization") != "Bearer "+r.key {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"code":"unauthorized"}`)
		return
	}
	if delay > 0 {
		time.Sleep(delay)
	}
	switch req.URL.Path {
	case "/v1/reply":
		_, _ = io.WriteString(w, `{"text":"Ji apu, dam 2,500 taka.","provider":"selfhosted","model":"owletly-local"}`)
	case "/v1/understand":
		_, _ = io.WriteString(w, `{"language":"banglish","normalized_text":"x","intent":"price_inquiry","confidence":0.9,"entities":{"product_codes":[]},"sentiment":"neutral"}`)
	case "/v1/listing/write":
		_, _ = io.WriteString(w, `{"drafts":[{"channel":"shopify","language":"en","title":"Khadi Panjabi","bullets":[],"description":"Cotton."}],"provider":"groq"}`)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func newRecorder(key string) *recorder {
	return &recorder{key: key, auth: map[string]string{}, bodies: map[string]map[string]any{}}
}

// BUG (accounts-and-secrets G1): the client sent no key, so setting OWLETLY_BRAIN_API_KEY on owletly-brain turned
// every call into a 401 and core silently answered with its own heuristics.
func TestHTTPClientSendsTheSharedKey(t *testing.T) {
	rec := newRecorder("brain-test-key")
	srv := httptest.NewServer(rec)
	defer srv.Close()
	c := New(srv.URL, 2*time.Second, nil, WithAPIKey("brain-test-key"))
	ctx := context.Background()

	r, err := c.Reply(ctx, ReplyRequest{Intent: IntentPriceInquiry, Language: LangBanglish, Facts: map[string]any{}, WorkspaceID: "ws-1"})
	if err != nil || r.Provider != "selfhosted" {
		t.Fatalf("reply with key must reach brain, got %+v %v", r, err)
	}
	u, err := c.Understand(ctx, UnderstandRequest{Text: "dam koto"})
	if err != nil || u.Provider != ProviderBrain {
		t.Fatalf("understand with key must reach brain, got %+v %v", u, err)
	}
	lr, err := c.WriteListings(ctx, ListingRequest{Product: ListingProduct{Name: "Khadi Panjabi"}, Channels: []string{"shopify"}, Languages: []string{"en"}, WorkspaceID: "ws-1"})
	if err != nil || lr.Provider != "groq" {
		t.Fatalf("listing with key must reach brain, got %+v %v", lr, err)
	}
	for _, p := range []string{"/v1/reply", "/v1/understand", "/v1/listing/write"} {
		if got := rec.auth[p]; got != "Bearer brain-test-key" {
			t.Errorf("%s: Authorization = %q", p, got)
		}
	}
	if rec.bodies["/v1/reply"]["workspace_id"] != "ws-1" || rec.bodies["/v1/listing/write"]["workspace_id"] != "ws-1" {
		t.Errorf("workspace_id must travel for the per-workspace budget: %v / %v", rec.bodies["/v1/reply"], rec.bodies["/v1/listing/write"])
	}
}

func TestHTTPClientWithoutKeySendsNoHeaderAndFallsBackOn401(t *testing.T) {
	rec := newRecorder("brain-test-key")
	srv := httptest.NewServer(rec)
	defer srv.Close()
	c := New(srv.URL, 2*time.Second, nil) // no key: brain answers 401
	r, err := c.Reply(context.Background(), ReplyRequest{Intent: IntentGreeting, Language: LangBanglish, Facts: map[string]any{}})
	if err != nil || r.Provider != ProviderHeuristic {
		t.Fatalf("a 401 must fall back to the heuristic reply, got %+v %v", r, err)
	}
	if rec.auth["/v1/reply"] != "" {
		t.Fatalf("no key configured → no Authorization header, got %q", rec.auth["/v1/reply"])
	}
	if _, ok := rec.bodies["/v1/reply"]["workspace_id"]; ok {
		t.Fatalf("empty workspace_id must be omitted: %v", rec.bodies["/v1/reply"])
	}
}

// A CPU-served model needs several seconds: the reply call must not be cut at the 4 s default of the other calls.
func TestReplyUsesTheLongerTimeout(t *testing.T) {
	rec := newRecorder("")
	rec.delay = 300 * time.Millisecond
	srv := httptest.NewServer(rec)
	defer srv.Close()
	c := New(srv.URL, 100*time.Millisecond, nil)
	if c.replyHTTP.Timeout != DefaultReplyTimeout {
		t.Fatalf("reply timeout = %v, want %v", c.replyHTTP.Timeout, DefaultReplyTimeout)
	}
	r, err := c.Reply(context.Background(), ReplyRequest{Intent: IntentPriceInquiry, Language: LangBanglish, Facts: map[string]any{}})
	if err != nil || r.Provider != "selfhosted" {
		t.Fatalf("a slow LLM reply within the reply timeout must reach brain, got %+v %v", r, err)
	}
	u, _ := c.Understand(context.Background(), UnderstandRequest{Text: "dam koto"})
	if u.Provider != ProviderHeuristic {
		t.Fatalf("understand keeps the short timeout and falls back, got %+v", u)
	}
	short := New(srv.URL, 100*time.Millisecond, nil, WithReplyTimeout(150*time.Millisecond))
	if r, _ := short.Reply(context.Background(), ReplyRequest{Intent: IntentGreeting, Language: LangBanglish, Facts: map[string]any{}}); r.Provider != ProviderHeuristic {
		t.Fatalf("WithReplyTimeout must bound the reply call, got %+v", r)
	}
	if New(srv.URL, 30*time.Second, nil).replyHTTP.Timeout != 30*time.Second {
		t.Fatal("the reply timeout is never shorter than the general timeout")
	}
}
