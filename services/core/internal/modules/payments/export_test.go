package payments

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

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
