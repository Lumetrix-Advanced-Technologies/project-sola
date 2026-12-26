package ops_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/config"
)

// Beta D4: GET /ops/v1/system carries what owletly-brain reports it runs — the server's AI profile, the self-hosted
// model in its chain and the committed model review for that profile — so the operator sees on the System page
// whether a consenting pilot workspace may have llm_enabled switched on (kb/runbooks/ai-models.md §4.6).
func TestSystemShowsTheAIDeployment(t *testing.T) {
	var body atomic.Value
	body.Store(`{"deployment":{"ai_profile":"vps-16gb","selfhosted":true,"model_review":{"run":"2027-02-09-gemma-4-e2b@vps-16gb",` +
		`"status":"pending","valid":true,"profile":"vps-16gb","model_file":"gemma-4-E2B-it-Q4_0.gguf","accepted_replies":0,"rejected_replies":0}}}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/info" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body.Load().(string))
	}))
	defer srv.Close()
	h := newHarnessWith(t, func(c *config.Config) { c.BrainURL = srv.URL })
	h.Deps.Integr.SetBrain(brain.New(srv.URL, 0, nil))

	sys := decode[ops.SystemView](t, h.do(t, "GET", "/ops/v1/system", h.admin, nil, http.StatusOK))
	ai := sys.AI
	if !ai.BrainConfigured || ai.AIProfile != "vps-16gb" || !ai.SelfHosted || ai.ModelReview == nil ||
		ai.ModelReview.Status != "pending" || ai.ModelReviewAccepted || ai.Error != "" {
		t.Fatalf("ai = %+v review = %+v", ai, ai.ModelReview)
	}
	body.Store(strings.Replace(body.Load().(string), `"status":"pending"`, `"status":"accepted"`, 1))
	if sys = decode[ops.SystemView](t, h.do(t, "GET", "/ops/v1/system", h.admin, nil, http.StatusOK)); !sys.AI.ModelReviewAccepted {
		t.Fatalf("accepted review not reported: %+v", sys.AI.ModelReview)
	}
	// an accepted review of another profile, or on a server without one (the 8 GB default), is not this server's
	accepted := body.Load().(string)
	for _, swap := range [][2]string{{`"ai_profile":"vps-16gb"`, `"ai_profile":null`}, {`"ai_profile":"vps-16gb"`, `"ai_profile":"vps-8gb"`}} {
		body.Store(strings.Replace(accepted, swap[0], swap[1], 1))
		if sys = decode[ops.SystemView](t, h.do(t, "GET", "/ops/v1/system", h.admin, nil, http.StatusOK)); sys.AI.ModelReviewAccepted {
			t.Fatalf("%s: another profile's review reported as accepted: %+v", swap[1], sys.AI)
		}
	}
	body.Store(accepted)
	// a brain that cannot say: the page still loads and names the reason
	srv.Close()
	sys = decode[ops.SystemView](t, h.do(t, "GET", "/ops/v1/system", h.admin, nil, http.StatusOK))
	if !sys.AI.BrainConfigured || sys.AI.Error == "" || sys.AI.ModelReviewAccepted {
		t.Fatalf("brain down: %+v", sys.AI)
	}

	// no brain (core's heuristics): nothing to report, no error
	plain := newHarness(t)
	if sys := decode[ops.SystemView](t, plain.do(t, "GET", "/ops/v1/system", plain.admin, nil, http.StatusOK)); sys.AI.BrainConfigured ||
		sys.AI.Error != "" || sys.AI.ModelReview != nil {
		t.Fatalf("no brain: %+v", sys.AI)
	}
}
