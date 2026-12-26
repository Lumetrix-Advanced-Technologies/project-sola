package integrations

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// G1 (kb/runbooks/accounts-and-secrets.md §7): owletly-core sends OWLETLY_BRAIN_API_KEY to owletly-brain on every call, so
// the production stack can make the brain enforce it. The brain client had the option; the hub never passed the key.
func TestHubSendsTheBrainAPIKey(t *testing.T) {
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"intent":"greeting","confidence":0.9,"language":"en"}`))
	}))
	defer srv.Close()
	cfg := config.Default()
	cfg.BrainURL, cfg.BrainAPIKey = srv.URL, "k3y-of-the-brain"
	h := FromConfig(cfg, clock.Real{}, nil)
	_, err := h.Brain().Understand(context.Background(), brain.UnderstandRequest{Text: "hello"})
	must.NoErr(t, err, "understand")
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0] != "Bearer k3y-of-the-brain" {
		t.Fatalf("Authorization sent to the brain: %q", got)
	}
}

// The key is read from OWLETLY_BRAIN_API_KEY (empty: no header, as before).
func TestConfigReadsTheBrainAPIKey(t *testing.T) {
	c, err := config.FromLookup(func(k string) (string, bool) {
		if k == "OWLETLY_BRAIN_API_KEY" {
			return " s3cret ", true
		}
		return "", false
	})
	if err != nil || c.BrainAPIKey != "s3cret" {
		t.Fatalf("BrainAPIKey = %q, %v", c.BrainAPIKey, err)
	}
}
