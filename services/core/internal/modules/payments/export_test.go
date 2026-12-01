package payments

import (
	"log/slog"

	"github.com/google/uuid"
)

// ReturnPathForTest is the router path of an attempt's return URL (tests only).
func ReturnPathForTest(linkSecret string, tenant, attempt uuid.UUID) string {
	return "/public/v1/" + ModuleID + "/return/" + newTokenSigner(linkSecret).issue(tenant, attempt)
}

// LoggerForTest is the module's (redacting) logger.
func (m *Module) LoggerForTest() *slog.Logger { return m.d.Log }
