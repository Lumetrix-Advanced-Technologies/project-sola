package alpha_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/alpha"
)

// Review 2026-12-08 (D-746): graduation refuses while owletly-brain still lets an AI backend that may train on prompts
// in (OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN, meant for the alpha's made-up data) — live mode sends real shoppers' messages —
// or cannot say which backends it uses.
func TestBrainDataPolicyGate(t *testing.T) {
	ctx := context.Background()
	serve := func(info string, status int) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/info" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, info)
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	gate := func(url string) (ok bool, detail string) {
		g := alpha.BrainGate(ctx, url, brain.New(url, 0, nil))
		if g.Key != "brain.no_training_backends" || !g.Blocking {
			t.Fatalf("gate %+v", g)
		}
		return g.OK, g.Detail
	}
	if ok, d := gate(serve(`{"data_policy":{"allow_may_train":false,"may_train_backends":[],"live_data_guard":true}}`, 200)); !ok {
		t.Fatalf("no-training brain refused: %s", d)
	}
	if ok, d := gate(serve(`{"data_policy":{"allow_may_train":true,"may_train_backends":["gemini","openrouter"],"live_data_guard":true}}`, 200)); ok ||
		!strings.Contains(d, "gemini") || !strings.Contains(d, "OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN") {
		t.Fatalf("training backends passed: %v %s", ok, d)
	}
	if ok, _ := gate(serve(`{"data_policy":{"allow_may_train":true,"may_train_backends":[],"live_data_guard":true}}`, 200)); ok {
		t.Fatal("the alpha-only switch left on passed")
	}
	if ok, _ := gate(serve(`{"service":"owletly-brain"}`, 200)); ok {
		t.Fatal("a brain that does not report its data policy passed")
	}
	if ok, _ := gate(serve(`{}`, 503)); ok {
		t.Fatal("an unreachable brain passed")
	}
	if ok, d := gate(""); !ok || !strings.Contains(d, "heuristics") {
		t.Fatalf("no brain configured: %v %s", ok, d)
	}
}
