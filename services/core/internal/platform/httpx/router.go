package httpx

import (
	"log/slog"
	"net/netip"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/telemetry"
)

// OpsModuleID is the module whose Router is mounted at /ops/v1 (platform
// admins only) instead of /v1/ops.
const OpsModuleID = "ops"

// Default per-IP rate limits.
var (
	DefaultPublicRate = cache.Rate{Limit: 300, Per: time.Minute, Burst: 60}   // 300/min, burst 60
	DefaultHookRate   = cache.Rate{Limit: 1200, Per: time.Minute, Burst: 300} // 1200/min, burst 300
)

// RouterConfig is everything NewRouter needs. Only Registry is mandatory.
type RouterConfig struct {
	Registry    *module.Registry
	Authn       Authenticator      // identity's resolver (or JWTAuthenticator fallback)
	Guard       ModuleChecker      // tenancy.Store: kill switches + enablement
	DB          *db.DB             // idempotency keys (nil disables Idempotency-Key support)
	Cache       cache.Cache        // rate limits (nil disables rate limiting)
	Clock       clock.Clock        // idempotency expiry
	Log         *slog.Logger       // access log
	Metrics     *telemetry.Metrics // nil = no HTTP metrics
	CORSOrigins []string
	PublicRate  cache.Rate // per IP on /public/v1/*; zero = DefaultPublicRate
	HookRate    cache.Rate // per IP on /hooks/*; zero = DefaultHookRate
	// CORSCredentialOrigins get credentialed CORS (OWLETLY_CORS_CREDENTIAL_ORIGINS: the console's origins).
	CORSCredentialOrigins []string
	// OpsAllowedNets restricts /ops/v1 to these client networks (OWLETLY_OPS_ALLOWED_CIDRS); empty = everyone.
	OpsAllowedNets []netip.Prefix
	// ClientIP says which peers are trusted proxies and which header carries the client address
	// (OWLETLY_TRUSTED_PROXIES, OWLETLY_CLIENT_IP_HEADER); the zero value = loopback and private peers, X-Forwarded-For.
	ClientIP ClientIPConfig
	// Root registers extra root routes (/healthz; /readyz and /metrics unless OWLETLY_ADMIN_ADDR serves them).
	Root func(r chi.Router)
}

// NewRouter assembles the HTTP surface (contract §10):
//
//	/v1/{id}/...         module Router: Authenticate → RequireAuth → ModuleGuard → Idempotency
//	/ops/v1/...          the ops module's Router: Authenticate → RequireAuth → RequirePlatformAdmin → Idempotency
//	/public/v1/{id}/...  module PublicRouter: per-IP rate limit → KillGuard → Idempotency (no auth)
//	/hooks/{id}/...      module HookRouter: per-IP rate limit → KillGuard (module verifies signatures)
//
// The per-IP limits of the public and hook mounts never fail open: when the cache errors they run on a per-replica
// in-memory bucket at the same rate (RateLimitByIP, cache.Limiter).
//
// Every request goes through RequestID → RealIP (RealIPWith(c.ClientIP)) → Observe (log, metrics,
// recover) → CORS. Unknown routes are 404 problem+json.
func NewRouter(c RouterConfig) chi.Router {
	if c.Log == nil {
		c.Log = slog.Default()
	}
	if c.PublicRate.Limit == 0 {
		c.PublicRate = DefaultPublicRate
	}
	if c.HookRate.Limit == 0 {
		c.HookRate = DefaultHookRate
	}
	r := chi.NewRouter()
	r.Use(RequestIDMiddleware, RealIPWith(c.ClientIP), Observe(c.Log, c.Metrics), CORS(c.CORSOrigins, c.CORSCredentialOrigins...))
	r.NotFound(NotFoundHandler)
	r.MethodNotAllowed(MethodNotAllowedHandler)
	if c.Root != nil {
		c.Root(r)
	}
	if c.Registry == nil {
		return r
	}
	idem := Idempotency(c.DB, c.Clock)
	// the public and hook limiters log and count their in-memory fallback (cache down) through the router's logger and metrics
	rlOpts := []RateLimitOption{WithRateLimitLogger(c.Log), WithRateLimitMetrics(c.Metrics)}
	for _, m := range c.Registry.Modules() {
		man := m.Manifest()
		id := man.ID
		platformTier := man.Tier == module.TierPlatform
		if rt, ok := m.(module.Router); ok {
			if id == OpsModuleID {
				r.Route("/ops/v1", func(sr chi.Router) {
					sr.Use(EnterModule(id, c.Guard, true), RequireNetwork(c.OpsAllowedNets), Authenticate(c.Authn), RequireAuth, RequirePlatformAdmin, idem)
					rt.Routes(sr)
				})
			} else {
				r.Route("/v1/"+id, func(sr chi.Router) {
					sr.Use(EnterModule(id, c.Guard, platformTier), Authenticate(c.Authn), RequireAuth,
						ModuleGuard(c.Guard, id, platformTier), idem)
					rt.Routes(sr)
				})
			}
		}
		if pr, ok := m.(module.PublicRouter); ok {
			r.Route("/public/v1/"+id, func(sr chi.Router) {
				sr.Use(EnterModule(id, c.Guard, platformTier), RateLimitByIP(c.Cache, "public:"+id, c.PublicRate, rlOpts...),
					KillGuard(c.Guard, id), idem)
				pr.PublicRoutes(sr)
			})
		}
		if hr, ok := m.(module.HookRouter); ok {
			r.Route("/hooks/"+id, func(sr chi.Router) {
				sr.Use(EnterModule(id, c.Guard, platformTier), RateLimitByIP(c.Cache, "hooks:"+id, c.HookRate, rlOpts...),
					KillGuard(c.Guard, id))
				hr.Hooks(sr)
			})
		}
	}
	return r
}
