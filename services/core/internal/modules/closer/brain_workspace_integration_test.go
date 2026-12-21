package closer_test

import (
	"context"
	"sync"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/brain"
)

// workspaceBrain is the configured brain that records the workspace of every reply request.
type workspaceBrain struct {
	brain.Client
	mu  sync.Mutex
	got []string
}

func (b *workspaceBrain) Reply(ctx context.Context, req brain.ReplyRequest) (brain.Reply, error) {
	b.mu.Lock()
	b.got = append(b.got, req.WorkspaceID)
	b.mu.Unlock()
	return b.Client.Reply(ctx, req)
}

func (b *workspaceBrain) seen() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.got...)
}

// Review 2026-12-11 (S3): the agent never sent workspace_id to owletly-brain, so every workspace's AI replies counted
// against one shared "unknown workspace" daily budget there: one busy shop used it up and every other shop's replies
// fell back to templates for the rest of the day (security.md §9, a daily token budget per tenant). Each reply
// request now carries the conversation's workspace (an opaque tenant id, never PII).
func TestReplyRequestsCarryTheWorkspace(t *testing.T) {
	h := newHarness(t)
	rec := &workspaceBrain{Client: h.env.Deps.Integr.Brain()}
	h.env.Deps.Integr.SetBrain(rec)
	h.sandbox(t, "messenger", "psid-budget", "A2 er dam koto?", map[string]any{"name": "Rahim"})
	got := rec.seen()
	if len(got) == 0 {
		t.Fatal("no reply was phrased through owletly-brain")
	}
	for _, w := range got {
		if w != h.env.Tenant.String() {
			t.Fatalf("reply requests carry workspace %q, want %s (all: %v)", w, h.env.Tenant, got)
		}
	}
}
