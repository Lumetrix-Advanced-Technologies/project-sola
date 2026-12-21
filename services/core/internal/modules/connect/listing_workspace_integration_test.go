package connect_test

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// workspaceWriter is the configured brain with a listing writer that records the workspace of every request.
type workspaceWriter struct {
	brain.Client
	mu  sync.Mutex
	got []string
}

func (b *workspaceWriter) WriteListings(_ context.Context, req brain.ListingRequest) (brain.ListingResult, error) {
	b.mu.Lock()
	b.got = append(b.got, req.WorkspaceID)
	b.mu.Unlock()
	return brain.LocalListings(req), nil
}

// Review 2026-12-11 (S3): listing drafts were requested from owletly-brain without workspace_id, so every
// workspace's drafts counted against one shared "unknown workspace" daily LLM budget there. Each request now carries
// the workspace whose products are written (an opaque tenant id).
func TestListingRequestsCarryTheWorkspace(t *testing.T) {
	w := newWorld(t)
	rec := &workspaceWriter{Client: w.env.Deps.Integr.Brain()}
	w.env.Deps.Integr.SetBrain(rec)
	pid := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](t, w.call("POST", "/v1/stock/products", map[string]any{"sku": "WS-1", "name": "Cotton Panjabi", "list_price_minor": 150000,
		"cost_minor": 60000}, 201)).ID
	shop := w.connectPlatform("shopify")
	w.settle()
	w.call("POST", "/v1/connect/listing-drafts/generate", map[string]any{"product_ids": []uuid.UUID{pid},
		"connection_ids": []uuid.UUID{shop}, "languages": []string{"en"}}, 201)
	rec.mu.Lock()
	got := append([]string(nil), rec.got...)
	rec.mu.Unlock()
	if len(got) != 1 || got[0] != w.tid.String() {
		t.Fatalf("listing requests carry workspaces %v, want [%s]", got, w.tid)
	}
}
