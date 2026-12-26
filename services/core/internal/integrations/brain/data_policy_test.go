package brain

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Review 2026-12-08 (D-746): once owletly-core runs live it marks every brain request as real customer data, so
// owletly-brain never hands it to an AI backend that may train on prompts; and graduation reads brain's data policy.
func TestLiveDataHeaderAndDataPolicy(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}
	info := `{"service":"owletly-brain","data_policy":{"allow_may_train":true,"may_train_backends":["gemini"],"live_data_guard":true}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path] = r.Header.Get(LiveDataHeader)
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/info":
			_, _ = io.WriteString(w, info)
		default:
			_, _ = io.WriteString(w, `{"text":"ok","provider":"template","language":"en"}`)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	live := New(srv.URL, 0, nil, WithAPIKey("k"), WithLiveData(true))
	if _, err := live.Reply(ctx, ReplyRequest{Intent: IntentGreeting, Language: LangEnglish}); err != nil {
		t.Fatal(err)
	}
	if seen["/v1/reply"] != "live" {
		t.Fatalf("a live core did not mark its reply request: %q", seen["/v1/reply"])
	}
	sim := New(srv.URL, 0, nil, WithAPIKey("k"))
	if _, err := sim.Reply(ctx, ReplyRequest{Intent: IntentGreeting, Language: LangEnglish}); err != nil {
		t.Fatal(err)
	}
	if seen["/v1/reply"] != "" {
		t.Fatalf("a simulator core marked its request as live data: %q", seen["/v1/reply"])
	}

	dp, err := live.DataPolicy(ctx)
	if err != nil || !dp.AllowMayTrain || len(dp.MayTrainBackends) != 1 || dp.MayTrainBackends[0] != "gemini" || !dp.LiveDataGuard {
		t.Fatalf("data policy %+v %v", dp, err)
	}
	info = `{"service":"owletly-brain"}` // a brain older than the report
	if _, err := live.DataPolicy(ctx); !errors.Is(err, ErrNoDataPolicy) {
		t.Fatalf("older brain: %v", err)
	}
	if _, err := New("", 0, nil).DataPolicy(ctx); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("no brain: %v", err)
	}
}

// Beta D4: ops' System page shows the AI profile the server runs and the committed model review for it, read from
// GET /v1/info → deployment; an older brain says so instead of reporting nothing.
func TestDeploymentReport(t *testing.T) {
	info := `{"service":"owletly-brain","deployment":{"ai_profile":"vps-16gb","selfhosted":true,"model_review":` +
		`{"run":"2027-02-09-gemma-4-e2b@vps-16gb","status":"accepted","valid":true,"date":"2027-02-11","profile":"vps-16gb",` +
		`"model_file":"gemma-4-E2B-it-Q4_0.gguf","accepted_replies":65,"rejected_replies":0}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/info" || r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, info)
	}))
	defer srv.Close()
	ctx := context.Background()
	c := New(srv.URL, 0, nil, WithAPIKey("k"))
	var _ DeploymentReporter = c
	d, err := c.Deployment(ctx)
	if err != nil || d.AIProfile != "vps-16gb" || !d.SelfHosted || !d.ModelReview.Accepted() || !d.ReviewAccepted() ||
		d.ModelReview.AcceptedReplies != 65 {
		t.Fatalf("deployment %+v %v", d, err)
	}
	// an accepted review only counts for the profile the server runs: none without a profile, never another one's
	review := *d.ModelReview
	for _, other := range []Deployment{{AIProfile: "", ModelReview: &review}, {AIProfile: "vps-8gb", ModelReview: &review}} {
		if other.ReviewAccepted() {
			t.Fatalf("%+v counted the vps-16gb review as accepted", other)
		}
	}
	// the 8 GB default: no profile, no review; a pending or invalid review never counts as accepted
	info = `{"deployment":{"ai_profile":null,"selfhosted":false,"model_review":null}}`
	if d, err = c.Deployment(ctx); err != nil || d.AIProfile != "" || d.ModelReview != nil || d.ModelReview.Accepted() || d.ReviewAccepted() {
		t.Fatalf("default deployment %+v %v", d, err)
	}
	for _, r := range []ModelReview{{Status: "pending", Valid: true}, {Status: "accepted", Valid: false}, {Status: "rejected", Valid: true}} {
		if r.Accepted() {
			t.Fatalf("%+v counted as accepted", r)
		}
	}
	info = `{"service":"owletly-brain"}`
	if _, err := c.Deployment(ctx); !errors.Is(err, ErrNoDeployment) {
		t.Fatalf("older brain: %v", err)
	}
	if _, err := New(srv.URL, 0, nil).Deployment(ctx); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("no key: %v", err)
	}
	if _, err := New("", 0, nil).Deployment(ctx); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("no brain: %v", err)
	}
}
