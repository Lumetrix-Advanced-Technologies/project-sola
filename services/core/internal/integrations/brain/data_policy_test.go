package brain

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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
