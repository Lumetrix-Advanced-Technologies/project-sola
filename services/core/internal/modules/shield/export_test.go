package shield

import (
	"bytes"
	"context"
	"log/slog"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/module"
)

// UseLegacyWalletRail makes the advance attempts shield creates for tenant use the DEPRECATED wallet kind until the
// returned stop function runs (or the test ends): it stands for attempts created before the move to online payments
// (ADR-0021 step 4, 2026-12-02) that are still in flight, so the legacy completion path stays tested.
func UseLegacyWalletRail(t testing.TB, tenant uuid.UUID) (stop func()) {
	t.Helper()
	legacyWalletRailForTest.Store(tenant, true)
	stop = func() { legacyWalletRailForTest.Delete(tenant) }
	t.Cleanup(stop)
	return stop
}

// OrderKey and ContributorKey expose the network's pseudonyms to the tests (P2v).
func OrderKey(pepper string, orderID uuid.UUID) string { return orderKey(pepper, orderID) }

// ContributorKey is the network pseudonym of a workspace.
func ContributorKey(pepper string, tenantID uuid.UUID) string {
	return contributorKey(pepper, tenantID)
}

// RotateLinkSecretForTest sets OWLETLY_LINK_SECRET and OWLETLY_LINK_SECRET_PREVIOUS in shield's own configuration,
// which it reads on every request (BUG-1001).
func RotateLinkSecretForTest(m module.Module, current string, previous ...string) {
	d := m.(*Module).deps
	d.Config.LinkSecret, d.Config.LinkSecretPrevious = current, previous
}

// PayStaleAdvanceForTest pays adv as the pay page does, with a copy of adv read before a concurrent change: the race of
// a pay click with the request or reminder job recapping the same advance (BUG-1011).
func PayStaleAdvanceForTest(m module.Module, tenantID uuid.UUID, adv AdvancePayment, provider string) (PayStart, error) {
	return m.(*Module).svc.startPayment(context.Background(), tenantID, adv, provider, "")
}

// MarkCalledForTest marks a manual call as the caller in ctx (its principal and branch scope): no built-in role is
// both branch-scoped and holds shield.verification.manage, so a branch-scoped mark is reachable only this way.
func MarkCalledForTest(m module.Module, ctx context.Context, tenantID, orderID uuid.UUID, in ManualCallInput) (Verification, error) {
	return m.(*Module).svc.markCalled(ctx, tenantID, orderID, in)
}

// LabelBranchesForTest runs the labelling of rows without a branch (BUG-1460), as the hourly provenance pass does
// (one run; it queues no follow-up), and returns the orders labelled and the workspaces it left unfinished.
func LabelBranchesForTest(m module.Module, ctx context.Context) (int, int, error) {
	n, left, err := m.(*Module).svc.labelBranches(ctx, nil)
	return n, len(left), err
}

// ContinueLabellingForTest queues the labelling follow-up for left, as a run that leaves workspaces does.
func ContinueLabellingForTest(m module.Module, ctx context.Context, left map[uuid.UUID]uuid.UUID) error {
	return m.(*Module).svc.continueLabelling(ctx, left)
}

// SetLabelBranchLimitsForTest shrinks one labelling run (orders per page, pages per workspace) until the test ends.
func SetLabelBranchLimitsForTest(t testing.TB, batch, pages int) {
	t.Helper()
	b, p := labelBranchBatch, labelBranchPages
	labelBranchBatch, labelBranchPages = batch, pages
	t.Cleanup(func() { labelBranchBatch, labelBranchPages = b, p })
}

// CaptureLogForTest sends shield's log to the returned function's text until the test ends.
func CaptureLogForTest(t testing.TB, m module.Module) func() string {
	t.Helper()
	d := m.(*Module).deps
	prev := d.Log
	var mu sync.Mutex
	var buf bytes.Buffer
	d.Log = slog.New(slog.NewTextHandler(lockedWriter{&mu, &buf}, nil))
	t.Cleanup(func() { d.Log = prev })
	return func() string { mu.Lock(); defer mu.Unlock(); return buf.String() }
}

type lockedWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

// AbortOnCancelForTest runs what sales.order.cancelled runs for an order (abortOnCancel), so a test can interleave
// the order's cancel with a booking (BUG-1565).
func AbortOnCancelForTest(m module.Module, tenantID, orderID uuid.UUID, reason string) error {
	return m.(*Module).svc.abortOnCancel(sysCtx(context.Background()), tenantID, orderID, reason)
}

// UnresolveCourierForTest makes tenant's courier name fail to resolve until the test ends, as a live adapter whose
// credentials were removed does (the simulators need none).
func UnresolveCourierForTest(t testing.TB, tenant uuid.UUID, name string) {
	t.Helper()
	courierUnresolvedForTest.Store(tenant, name)
	t.Cleanup(func() { courierUnresolvedForTest.Delete(tenant) })
}
