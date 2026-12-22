package payments

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/payment"
)

// ReturnPathForTest is the router path of an attempt's return URL (tests only).
func ReturnPathForTest(linkSecret string, tenant, attempt uuid.UUID) string {
	return "/public/v1/" + ModuleID + "/return/" + newTokenSigner(linkSecret).issue(tenant, attempt)
}

// LoggerForTest is the module's (redacting) logger.
func (m *Module) LoggerForTest() *slog.Logger { return m.d.Log }

// SetBeforeManualFinishForTest sets the hook a manual refund's confirm or cancel runs between its read and its
// finishRefund, so a test can settle the refund concurrently in that window (BUG-0547).
func (m *Module) SetBeforeManualFinishForTest(f func(refundID uuid.UUID)) {
	m.svc.beforeManualFinish = f
}

// ApplyRemoteForTest applies a provider's record of an attempt exactly as a pull or a webhook does (applyRemote), for
// records the test providers cannot produce, e.g. a refunded amount that settles a pending manual refund (BUG-0547).
func (m *Module) ApplyRemoteForTest(ctx context.Context, tenantID, attemptID uuid.UUID, remote payment.Attempt) error {
	_, err := m.svc.applyRemote(ctx, tenantID, attemptID, remote)
	return err
}

// StaleOverrideWriteForTest writes the workspace's provider override as an operator who read it at version (found
// false: who saw none) would: a change (clear false) or a clear. It fails with the conflict when the override moved
// on since (BUG-0481 optimistic lock).
func (m *Module) StaleOverrideWriteForTest(ctx context.Context, tenantID uuid.UUID, found bool, version int, clear bool) error {
	return m.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		prev := providerOverride{Version: version}
		if clear {
			return deleteOverride(ctx, tx, tenantID, prev)
		}
		return putOverride(ctx, tx, tenantID, prev, found, providerOverride{Providers: []string{}, Reason: "Stale write", SetBy: "ops-test",
			SetAt: time.Now()})
	})
}

// SealStoredCredentialsForTest runs the merchant-credential sealing sweep the worker runs at start and every 10 minutes
// (job payments.seal_credentials; the action of the same name went with D-1676, since no platform secret is stored).
func (m *Module) SealStoredCredentialsForTest(ctx context.Context) (SealResult, error) {
	return m.svc.SealStoredCredentials(ctx)
}
