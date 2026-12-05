package connect

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/module"
)

// RunStart is what the test hook sees when a per-connection job starts.
type RunStart struct {
	Kind         string
	ConnectionID uuid.UUID
	Trigger      string
	Full         bool
}

// SetRunStarted installs a hook called as each per-connection job of m starts (tests only).
func SetRunStarted(m module.Module, fn func(ctx context.Context, tid uuid.UUID, r RunStart)) {
	m.(*Module).svc.runStarted = func(ctx context.Context, tid uuid.UUID, kind string, j connJob) {
		fn(ctx, tid, RunStart{Kind: kind, ConnectionID: j.ConnectionID, Trigger: j.Trigger, Full: j.Full})
	}
}

// GenerateAsJob exposes the sync / job decision of POST /listing-drafts/generate.
func GenerateAsJob(products int, async, llm bool) bool { return generateAsJob(products, async, llm) }

// ApplyDraft exposes how an approved draft is put on a listing input.
var ApplyDraft = applyDraft

// ProviderFor resolves a connection's provider the way every sync job does (an expiring token is refreshed first).
func ProviderFor(ctx context.Context, m module.Module, tid, connID uuid.UUID) error {
	s := m.(*Module).svc
	c, err := s.getConnection(ctx, tid, connID)
	if err != nil {
		return err
	}
	_, err = s.provider(ctx, tid, c)
	return err
}

// ProcessPrivacy runs the privacy job of one request (connect.privacy_request) as the worker would.
func ProcessPrivacy(ctx context.Context, m module.Module, tid, id uuid.UUID) error {
	return m.(*Module).svc.ProcessPrivacy(ctx, tid, id)
}

// ListingsForProduct is where a product is listed (the MCP tool list_product_listings reads it).
func ListingsForProduct(ctx context.Context, m module.Module, tid, productID uuid.UUID) ([]ProductListing, error) {
	return m.(*Module).svc.listingsForProduct(ctx, tid, productID)
}

// ForgetSimRestore makes m restore its simulated connections' listings again on their next provider (restoreSim), as a
// restarted owletly-core would.
func ForgetSimRestore(m module.Module) {
	m.(*Module).svc.simRestored.Clear()
}
