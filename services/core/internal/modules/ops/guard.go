package ops

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/sola/core/internal/platform/apperr"
	"github.com/patihash/sola/core/internal/platform/httpx"
)

// Maintenance mode is enforced by Guard, the platform guard hook.
//
// Guard is an httpx.ModuleChecker: it answers 503 maintenance while the ops
// setting maintenance_mode is on, then delegates to the tenancy checks
// (module_killed / tenant_suspended / module_disabled). ops provides it as the
// httpx.ModuleChecker port; the router's module guard (/v1), KillGuard
// (/public, /hooks) and httpx.CheckModuleFor all call ModuleChecker.Check, so
// wiring it as RouterConfig.Guard covers every surface the spec names.
//
// PLATFORM GAP: app.NewHandler passes d.Platform.Tenancy as the guard and has
// no hook to decorate it. Until Platform resolves the guard from the port
// (one line: `if g, err := ports.Get[httpx.ModuleChecker](d.Ports); err == nil
// { guard = g }`), ops ALSO decorates the request authenticator
// (maintenanceAuthenticator), which enforces maintenance on every
// authenticated /v1 request today. Unauthenticated /public traffic is only
// covered once the platform wires Guard.

// Guard decorates the tenancy checks with global maintenance mode.
type Guard struct {
	inner httpx.ModuleChecker
	svc   *service

	mu    sync.Mutex
	until time.Time // cached settings expiry
	st    Settings

	// wired becomes true the first time the router calls Check, i.e. once the
	// platform uses Guard as its ModuleChecker (reported by GET maintenance).
	wired atomic.Bool
}

// guardCacheTTL bounds how stale the guard's copy of the ops settings may be
// on top of the settings store's own cache.
const guardCacheTTL = time.Second

// Check implements httpx.ModuleChecker.
func (g *Guard) Check(ctx context.Context, tenantID uuid.UUID, moduleID string, skipEnablement bool) error {
	g.wired.Store(true)
	if err := g.maintenance(ctx, tenantID, moduleID); err != nil {
		return err
	}
	if g.inner == nil {
		return nil
	}
	return g.inner.Check(ctx, tenantID, moduleID, skipEnablement)
}

func (g *Guard) settings(ctx context.Context) Settings {
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if now.Before(g.until) {
		return g.st
	}
	g.st = g.svc.settings(ctx)
	g.until = now.Add(guardCacheTTL)
	return g.st
}

// invalidate drops the cached settings (after an ops settings write).
func (g *Guard) invalidate() {
	g.mu.Lock()
	g.until = time.Time{}
	g.mu.Unlock()
}

// maintenance returns 503 maintenance when the request must be refused.
func (g *Guard) maintenance(ctx context.Context, tenantID uuid.UUID, moduleID string) error {
	if moduleID == ModuleID || moduleID == "" {
		return nil
	}
	st := g.settings(ctx)
	if !maintenanceBlocks(st, g.svc.d.Clock.Now(), maintenanceRequest{
		Module: moduleID, Tenant: tenantID, Surface: surfaceOf(ctx), PlatformAdmin: isPlatformAdmin(ctx),
	}) {
		return nil
	}
	g.svc.maintenanceRejections.WithLabelValues(moduleID).Inc()
	return maintenanceError(st)
}

// maintenanceError is the 503 maintenance problem.
func maintenanceError(st Settings) error {
	e := apperr.Unavailable("maintenance", st.MaintenanceMessage)
	if st.MaintenanceRetryAfterSeconds > 0 {
		e = e.WithMeta("retry_after", st.MaintenanceRetryAfterSeconds)
	}
	if st.MaintenanceUntil != "" {
		e = e.WithMeta("maintenance_until", st.MaintenanceUntil)
	}
	return e
}

// Surfaces a request can arrive on.
const (
	surfaceAPI    = "api"    // /v1/{module}
	surfacePublic = "public" // /public/v1/{module}
	surfaceHooks  = "hooks"  // /hooks/{module}
)

// maintenanceRequest is what the maintenance decision looks at.
type maintenanceRequest struct {
	Module        string
	Tenant        uuid.UUID
	Surface       string
	PlatformAdmin bool
}

// alwaysMaintenanceExempt keep serving during maintenance whatever the
// setting says: ops is the console that ends maintenance, and identity is
// how operators sign in to reach it (/public/v1/identity/auth/login). The
// schema also refuses an exempt list without identity; this covers a stale
// stored layer written before that rule.
var alwaysMaintenanceExempt = []string{ModuleID, identityModuleID}

// maintenanceExempt reports whether module keeps serving during maintenance.
func maintenanceExempt(st Settings, moduleID string) bool {
	return slices.Contains(alwaysMaintenanceExempt, moduleID) || slices.Contains(st.MaintenanceExemptModules, moduleID)
}

// maintenanceBlocks is the pure maintenance decision (table-tested).
func maintenanceBlocks(st Settings, now time.Time, r maintenanceRequest) bool {
	if !st.maintenanceActive(now) || maintenanceExempt(st, r.Module) {
		return false
	}
	if r.Surface == surfaceHooks && !st.MaintenanceBlockHooks {
		return false
	}
	if r.PlatformAdmin && st.MaintenanceAllowPlatformAdmin && r.Surface == surfaceAPI {
		return false
	}
	if r.Tenant != uuid.Nil {
		for _, t := range st.MaintenanceAllowedTenantIDs {
			if strings.EqualFold(strings.TrimSpace(t), r.Tenant.String()) {
				return false
			}
		}
	}
	return true
}

// surfaceOf derives the mount (/v1, /public/v1, /hooks) from chi's matched
// route patterns ("/hooks/shield/*" is the first pattern inside a mount).
func surfaceOf(ctx context.Context) string {
	rc := chi.RouteContext(ctx)
	if rc == nil {
		return surfaceAPI
	}
	for _, p := range rc.RoutePatterns {
		switch {
		case strings.HasPrefix(p, "/hooks/"):
			return surfaceHooks
		case strings.HasPrefix(p, "/public/"):
			return surfacePublic
		case strings.HasPrefix(p, "/v1/"):
			return surfaceAPI
		}
	}
	return surfaceAPI
}

func isPlatformAdmin(ctx context.Context) bool {
	p, ok := httpx.PrincipalFrom(ctx)
	return ok && p.PlatformAdmin && !p.IsAPIKey()
}

// maintenanceAuthenticator decorates the request authenticator so that every
// authenticated /v1 request honours maintenance mode even before the
// platform wires Guard (see the package note above).
type maintenanceAuthenticator struct {
	inner httpx.Authenticator
	guard *Guard
}

// Authenticate implements httpx.Authenticator.
func (a maintenanceAuthenticator) Authenticate(ctx context.Context, credential string) (httpx.Principal, error) {
	p, err := a.inner.Authenticate(ctx, credential)
	if err != nil {
		return p, err
	}
	mod := httpx.Module(ctx)
	if mod == "" || mod == ModuleID {
		return p, nil
	}
	if err := a.guard.maintenance(httpx.WithPrincipal(ctx, p), p.TenantID, mod); err != nil {
		return httpx.Principal{}, err
	}
	return p, nil
}
