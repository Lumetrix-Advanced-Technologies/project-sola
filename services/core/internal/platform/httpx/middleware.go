package httpx

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/telemetry"
)

// Middleware is the chi/net/http middleware shape.
type Middleware = func(http.Handler) http.Handler

// mwKey keys context values owned by the middleware in this file.
type mwKey int

const (
	infoKey mwKey = iota
	guardKey
)

// reqInfo is a mutable per-request record created by Observe and filled in by
// inner middleware (module mount, authentication) so the access log and the
// metrics, which run outermost, can label the request.
type reqInfo struct {
	module  string
	tenant  uuid.UUID
	subject string
}

func infoFrom(ctx context.Context) *reqInfo {
	ri, _ := ctx.Value(infoKey).(*reqInfo)
	return ri
}

// ---------------------------------------------------------------------------
// Request id, client IP
// ---------------------------------------------------------------------------

// HeaderRequestID is the request id header (echoed on every response).
const HeaderRequestID = "X-Request-ID"

func validRequestID(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == ':') {
			return false
		}
	}
	return true
}

// reservedRequestIDAgents are the agents whose request ids ("<agent>:<id>", e.g. "pilot:<proposal id>", ADR-0030)
// link audit rows and events to the agent's own records: such an id is honoured only on a request that already
// carries that agent's principal (the agent's in-process call, built before the router runs), so no person or key
// can write rows that look like an autopilot proposal's.
var reservedRequestIDAgents = []string{"pilot"}

// reservedRequestID reports whether id carries an agent's prefix that the request's principal may not use.
func reservedRequestID(ctx context.Context, id string) bool {
	for _, a := range reservedRequestIDAgents {
		if strings.HasPrefix(id, a+":") {
			p, ok := PrincipalFrom(ctx)
			return !ok || !p.IsAgent() || p.Agent != a
		}
	}
	return false
}

// RequestIDMiddleware assigns a request id (honouring a well-formed incoming
// X-Request-ID, except an agent's reserved prefix from anyone but that agent),
// echoes it on the response and uses it as the correlation id of every event
// published while handling the request.
func RequestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(HeaderRequestID)
		if !validRequestID(id) || reservedRequestID(r.Context(), id) {
			id = ids.New().String()
		}
		w.Header().Set(HeaderRequestID, id)
		ctx := context.WithValue(r.Context(), reqIDKey, id)
		ctx = events.WithCorrelation(ctx, id, "")
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RealIP resolves the client IP. X-Real-IP / the first X-Forwarded-For entry
// are trusted only when the TCP peer is a loopback or private address (i.e. a
// reverse proxy in front of owletly-core); otherwise the peer address is used, so
// internet clients cannot spoof their IP to dodge per-IP rate limits.
func RealIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		ctx := context.WithValue(r.Context(), ipKey, ip)
		ctx = audit.WithRequestMeta(ctx, ip, RequestID(ctx))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func clientIP(r *http.Request) string {
	peer := r.RemoteAddr
	if h, _, err := net.SplitHostPort(peer); err == nil {
		peer = h
	}
	addr, err := netip.ParseAddr(peer)
	if err != nil || !(addr.IsLoopback() || addr.IsPrivate()) {
		return peer
	}
	if v := strings.TrimSpace(r.Header.Get("X-Real-IP")); v != "" {
		if a, err := netip.ParseAddr(v); err == nil {
			return a.String()
		}
	}
	if v := r.Header.Get("X-Forwarded-For"); v != "" {
		first, _, _ := strings.Cut(v, ",")
		if a, err := netip.ParseAddr(strings.TrimSpace(first)); err == nil {
			return a.String()
		}
	}
	return peer
}

// ---------------------------------------------------------------------------
// Observe: logger, access log, metrics, panic recovery
// ---------------------------------------------------------------------------

// statusWriter records the status code and body size.
type statusWriter struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// Flush supports streaming responses (SSE).
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		if !w.wroteHeader {
			w.WriteHeader(http.StatusOK)
		}
		f.Flush()
	}
}

// Hijack supports websocket upgrades.
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := w.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("httpx: hijack not supported")
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Observe is the outermost per-request middleware: it attaches a
// request-scoped logger (request_id), recovers panics into 500 problem+json,
// writes one access-log line per request and records
// http_requests_total{module,route,status} / http_request_duration_seconds.
// metrics may be nil.
func Observe(base *slog.Logger, metrics *telemetry.Metrics) Middleware {
	if base == nil {
		base = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ri := &reqInfo{}
			ctx := context.WithValue(r.Context(), infoKey, ri)
			ctx = WithLog(ctx, base.With("request_id", RequestID(ctx)))
			ctx = withMetrics(ctx, metrics)
			r = r.WithContext(ctx)
			sw := &statusWriter{ResponseWriter: w}
			defer func() {
				if p := recover(); p != nil {
					if p == http.ErrAbortHandler {
						panic(p)
					}
					Log(ctx).Error("panic", "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
					if !sw.wroteHeader {
						Problem(sw, r, apperr.Internal(fmt.Errorf("panic: %v", p)))
					}
				}
				status := sw.status
				if status == 0 {
					status = http.StatusOK
				}
				route := "unmatched"
				if rc := chi.RouteContext(ctx); rc != nil {
					if p := rc.RoutePattern(); p != "" {
						route = p
					}
				}
				mod := ri.module
				if mod == "" {
					mod = "root"
				}
				dur := time.Since(start)
				if metrics != nil {
					metrics.HTTPRequests.WithLabelValues(mod, route, strconv.Itoa(status)).Inc()
					metrics.HTTPDuration.WithLabelValues(mod, route).Observe(dur.Seconds())
				}
				if route == "/healthz" || route == "/readyz" || route == "/metrics" {
					return // keep probe noise out of the access log
				}
				attrs := []any{"method", r.Method, "path", RedactPath(r.URL.Path), "route", route, "status", status,
					"bytes", sw.bytes, "ms", dur.Milliseconds(), "ip", ClientIP(ctx), "module", mod}
				if ri.tenant != uuid.Nil {
					attrs = append(attrs, "tenant_id", ri.tenant.String())
				}
				if ri.subject != "" {
					attrs = append(attrs, "principal", ri.subject)
				}
				lvl := slog.LevelInfo
				if status >= 500 {
					lvl = slog.LevelError
				}
				Log(ctx).Log(ctx, lvl, "http request", attrs...)
			}()
			next.ServeHTTP(sw, r)
		})
	}
}

// ---------------------------------------------------------------------------
// CORS
// ---------------------------------------------------------------------------

// AllowedCORSHeaders are the request headers a cross-origin preflight allows: every header the SDK, the web apps and
// browser MCP clients send that is not on the Fetch safelist. Last-Event-ID is required: the SDK resumes a live-session
// stream with it (packages/sdk/src/modules/live.ts), and a preflight that refuses it fails every reconnect.
const AllowedCORSHeaders = "Authorization, Content-Type, Idempotency-Key, X-Request-ID, Last-Event-ID, MCP-Protocol-Version"

// CORSPreflightMaxAge is how long, in seconds, a browser may cache a preflight answer: 7200 is Chromium's cap (Firefox
// allows a day). Every /v1 call carries Authorization, so each distinct URL is preflighted at most this often.
const CORSPreflightMaxAge = 7200

// exposedCORSHeaders are the response headers a cross-origin caller may read.
const exposedCORSHeaders = "X-Request-ID, Retry-After, Idempotent-Replayed, X-RateLimit-Limit, X-RateLimit-Remaining, Location"

// AnyOrigin is for a public, read-only, credential-free route whose answer a shared cache may keep (billing's public
// catalogue and GET quote, Cache-Control: public): it answers "Access-Control-Allow-Origin: *" without credentials,
// whatever the Origin (or none, and also when no CORS origin is configured), and drops Origin from Vary, so the cached
// copy is the same for every origin and a CDN that ignores Vary cannot serve one origin's Access-Control-Allow-Origin
// to another (EDGE-9). It runs inside CORS and overrides it. It covers simple requests only: it wraps the route's own
// method, so a preflight (a GET with a header outside the Fetch safelist) is still answered by CORS, which passes an
// origin outside its list through to the router, and with no OPTIONS route the browser refuses the call. Never use it
// on a route that reads a cookie or a bearer token.
func AnyOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Del("Access-Control-Allow-Credentials")
		h.Set("Access-Control-Expose-Headers", exposedCORSHeaders)
		if vary := h.Values("Vary"); len(vary) > 0 {
			h.Del("Vary")
			for _, v := range vary {
				var keep []string
				for _, f := range strings.Split(v, ",") {
					if f = strings.TrimSpace(f); f != "" && !strings.EqualFold(f, "Origin") {
						keep = append(keep, f)
					}
				}
				if len(keep) > 0 {
					h.Add("Vary", strings.Join(keep, ", "))
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// CORS answers preflight requests and sets CORS headers for allowed origins
// (OWLETLY_CORS_ORIGINS; "*" allows any origin). Credentials are bearer tokens,
// so Access-Control-Allow-Credentials is sent only to the exact origins listed in
// credentialOrigins (OWLETLY_CORS_CREDENTIAL_ORIGINS: the console's, never "*";
// 2026-12-05). They exist for one cookie: connect's consent-binding cookie, which
// Start sets on the starting browser — HttpOnly and scoped to the OAuth callback
// path, so no request to /v1 ever carries it (connect.md §10). A credential origin
// is an allowed origin too, and is always echoed (never "*", which browsers refuse
// with credentials).
//
// Cross-origin hosting (kb/architecture/hosting-topology.md WEB-1, EDGE-2, EDGE-9; 2026-12-28): the preflight allows
// every request header a browser client of this API sends that is not on the Fetch safelist (AllowedCORSHeaders:
// Last-Event-ID is how the SDK resumes a live-session stream, MCP-Protocol-Version is sent by browser MCP clients), and
// is cached for CORSPreflightMaxAge (Chromium's cap). Once CORS is configured at all, every response carries
// "Vary: Origin" — allowed origin, other origin or none — so a shared cache in front of the API never serves one
// origin's copy to another.
//
// Origins match without case (scheme and host are case-insensitive, RFC 6454): browsers send them lower-case, so a
// configured https://Console.example.net matches, as owletly-core's start-up check (config Validate) already assumes.
// The browser's own Origin is what is echoed.
func CORS(origins []string, credentialOrigins ...string) Middleware {
	allowAll := false
	allowed := map[string]bool{}
	for _, o := range origins {
		o = strings.ToLower(strings.TrimRight(strings.TrimSpace(o), "/"))
		if o == "*" {
			allowAll = true
		}
		allowed[o] = true
	}
	withCreds := map[string]bool{}
	for _, o := range credentialOrigins {
		if o = strings.ToLower(strings.TrimRight(strings.TrimSpace(o), "/")); o != "" && o != "*" {
			withCreds[o] = true
		}
	}
	configured := len(allowed) > 0 || len(withCreds) > 0
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			if configured {
				h.Add("Vary", "Origin")
			}
			origin := r.Header.Get("Origin")
			key := strings.ToLower(origin)
			creds := origin != "" && withCreds[key]
			if origin == "" || !(allowAll || allowed[key] || creds) {
				next.ServeHTTP(w, r)
				return
			}
			if allowAll && !creds {
				h.Set("Access-Control-Allow-Origin", "*")
			} else {
				h.Set("Access-Control-Allow-Origin", origin)
			}
			if creds {
				h.Set("Access-Control-Allow-Credentials", "true")
			}
			h.Set("Access-Control-Expose-Headers", exposedCORSHeaders)
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				h.Add("Vary", "Access-Control-Request-Method")
				h.Add("Vary", "Access-Control-Request-Headers")
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				h.Set("Access-Control-Allow-Headers", AllowedCORSHeaders)
				h.Set("Access-Control-Max-Age", strconv.Itoa(CORSPreflightMaxAge))
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ---------------------------------------------------------------------------
// Authentication & authorization
// ---------------------------------------------------------------------------

// Authenticate resolves "Authorization: Bearer <jwt | owletly_sk_...>" through
// a (the identity module's resolver, or the JWT-only fallback). Requests
// without an Authorization header pass through unauthenticated (RequireAuth
// rejects them); a present but invalid credential is 401 immediately.
func Authenticate(a Authenticator) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cred, present := bearer(r.Header.Get("Authorization"))
			if !present {
				next.ServeHTTP(w, r)
				return
			}
			if cred == "" {
				Problem(w, r, apperr.Unauthorized("malformed Authorization header (want: Bearer <token>)"))
				return
			}
			if a == nil {
				Problem(w, r, apperr.Unauthorized("authentication is not configured"))
				return
			}
			p, err := a.Authenticate(r.Context(), cred)
			if err != nil {
				Problem(w, r, err)
				return
			}
			ctx := WithPrincipal(r.Context(), p)
			if ri := infoFrom(ctx); ri != nil {
				ri.tenant, ri.subject = p.TenantID, p.Subject()
			}
			l := Log(ctx).With("principal", p.Subject())
			if p.TenantID != uuid.Nil {
				l = l.With("tenant_id", p.TenantID.String())
			}
			next.ServeHTTP(w, r.WithContext(WithLog(ctx, l)))
		})
	}
}

// RequireAuth rejects unauthenticated requests with 401, and a session that still runs on a one-time password with
// 403 password_change_required on every route but PasswordChangeRoutes.
func RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFrom(r.Context())
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="owletly"`)
			Problem(w, r, apperr.Unauthorized(""))
			return
		}
		if p.PasswordChangeRequired && !p.IsAPIKey() && !passwordChangeAllowed(r.Method, r.URL.Path) {
			Problem(w, r, apperr.Forbidden(CodePasswordChangeRequired,
				"you signed in with a one-time password: choose your own first (POST /v1/identity/auth/change-password)"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// CodePasswordChangeRequired is the problem code of a request refused until a one-time password is replaced.
const CodePasswordChangeRequired = "password_change_required"

// PasswordChangeRoutes are the only routes a session on a one-time password may call (method + path): read who it
// is, choose a new password, sign out. Everything else, ops included, waits for the new password (phase-1 review gap,
// 2026-12-07: the flag used to be advisory only).
var PasswordChangeRoutes = []string{
	"GET /v1/identity/me",
	"POST /v1/identity/auth/change-password",
	"POST /v1/identity/auth/logout",
}

func passwordChangeAllowed(method, path string) bool {
	path = strings.TrimRight(path, "/")
	for _, rt := range PasswordChangeRoutes {
		if rt == method+" "+path {
			return true
		}
	}
	return false
}

// Require rejects callers lacking perm (403 permission_denied). The owner
// role implies every permission.
//
//	r.With(httpx.Require("books.journal.post")).Post("/journals", httpx.H(h.post))
func Require(perm string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := Check(r.Context(), perm); err != nil {
				Problem(w, r, err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireTenant rejects principals without a workspace (403 tenant_required).
func RequireTenant(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := TenantID(r.Context()); err != nil {
			Problem(w, r, err)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequirePlatformAdmin rejects everyone but platform admins (users with
// pa=true; API keys never qualify). 403 platform_admin_required.
func RequirePlatformAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := PrincipalFrom(r.Context())
		if !ok {
			Problem(w, r, apperr.Unauthorized(""))
			return
		}
		if p.AdminMFARequired && !p.IsAPIKey() {
			Problem(w, r, apperr.Forbidden("mfa_required",
				"two-step login is required for operators: set it up under your account (POST /v1/identity/mfa/totp/setup), then sign in again"))
			return
		}
		if !p.PlatformAdmin || p.IsAPIKey() {
			Problem(w, r, apperr.Forbidden("platform_admin_required", "platform administrators only"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireNetwork answers 403 network_not_allowed unless the client address (RealIP) is inside one of allowed. An
// empty list allows everyone. Used for /ops/v1 with OWLETLY_OPS_ALLOWED_CIDRS (A-13, security.md §3.5).
func RequireNetwork(allowed []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if len(allowed) == 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip, err := netip.ParseAddr(ClientIP(r.Context()))
			ok := false
			if err == nil {
				ip = ip.Unmap()
				for _, p := range allowed {
					if p.Contains(ip) {
						ok = true
						break
					}
				}
			}
			if !ok {
				Problem(w, r, apperr.Forbidden("network_not_allowed", "this console is not reachable from your network"))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ---------------------------------------------------------------------------
// Module guard
// ---------------------------------------------------------------------------

// ModuleChecker decides whether a tenant may use a module (tenancy.Store
// implements it). It returns 503 module_killed / 403 module_disabled /
// 403 tenant_suspended as apperr values.
type ModuleChecker interface {
	Check(ctx context.Context, tenantID uuid.UUID, moduleID string, skipEnablement bool) error
}

type guardState struct {
	chk          ModuleChecker
	module       string
	platformTier bool
}

// EnterModule tags the request with the module id (logs, metrics,
// httpx.Module) and remembers the guard so handlers can call CheckModuleFor.
// The router installs it on every module mount.
func EnterModule(moduleID string, chk ModuleChecker, platformTier bool) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := context.WithValue(r.Context(), moduleKey, moduleID)
			ctx = context.WithValue(ctx, guardKey, guardState{chk: chk, module: moduleID, platformTier: platformTier})
			if ri := infoFrom(ctx); ri != nil {
				ri.module = moduleID
			}
			ctx = WithLog(ctx, Log(ctx).With("module", moduleID))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// ModuleGuard enforces module availability for the authenticated tenant:
// 503 module_killed when a kill switch is engaged (global or tenant),
// 403 module_disabled when the tenant has the module off, 403 tenant_required
// when the credential carries no tenant. Platform-tier modules (identity)
// skip the enablement check and accept tenant-less platform admins.
func ModuleGuard(chk ModuleChecker, moduleID string, platformTier bool) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := PrincipalFrom(r.Context())
			if !ok {
				Problem(w, r, apperr.Unauthorized(""))
				return
			}
			if p.TenantID == uuid.Nil && !platformTier {
				Problem(w, r, apperr.Forbidden("tenant_required", "this endpoint needs a workspace; switch tenant first"))
				return
			}
			if chk != nil {
				if err := chk.Check(r.Context(), p.TenantID, moduleID, platformTier); err != nil {
					Problem(w, r, err)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// KillGuard rejects requests while the module is killed globally (public and
// hook routes, where the tenant is not known up front). 503 module_killed.
func KillGuard(chk ModuleChecker, moduleID string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if chk != nil {
				if err := chk.Check(r.Context(), uuid.Nil, moduleID, true); err != nil {
					Problem(w, r, err)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CheckModuleFor is for public/hook handlers that resolve the tenant
// themselves (from a signed link, a webhook payload, ...): it returns the
// same errors as the module guard (module_killed / module_disabled /
// tenant_suspended) for the current module and tenantID. Outside a module
// mount it returns nil.
//
//	tid, err := h.links.Resolve(token)
//	if err := httpx.CheckModuleFor(r.Context(), tid); err != nil { return err }
func CheckModuleFor(ctx context.Context, tenantID uuid.UUID) error {
	g, ok := ctx.Value(guardKey).(guardState)
	if !ok || g.chk == nil {
		return nil
	}
	return g.chk.Check(ctx, tenantID, g.module, g.platformTier)
}

// ---------------------------------------------------------------------------
// Rate limiting
// ---------------------------------------------------------------------------

// RateLimitOption tunes RateLimitByIP.
type RateLimitOption func(*rateLimitOpts)

type rateLimitOpts struct {
	log     *slog.Logger
	metrics *telemetry.Metrics
}

// WithRateLimitLogger sets the logger of the fallback's engage / recover lines. Without it the lines go to the
// request-scoped logger (Log(ctx): the router's JSON logger with the request id, or slog.Default() outside a router).
func WithRateLimitLogger(l *slog.Logger) RateLimitOption {
	return func(o *rateLimitOpts) {
		if l != nil {
			o.log = l
		}
	}
}

// WithRateLimitMetrics records http_rate_limit_fallback_total{scope} (requests decided by the in-memory fallback)
// and http_rate_limit_fallback_engaged{scope} (1 while the cache is down). Without it the registry is the one Observe
// put in the request context (Metrics(ctx)), found on the first request; none at all = no metrics.
func WithRateLimitMetrics(m *telemetry.Metrics) RateLimitOption {
	return func(o *rateLimitOpts) { o.metrics = m }
}

// logger is the logger of the engage / recover lines for the request in ctx.
func (o rateLimitOpts) logger(ctx context.Context) *slog.Logger {
	if o.log != nil {
		return o.log
	}
	return Log(ctx)
}

// rateLimitMetrics are one scope's fallback counter and gauge.
type rateLimitMetrics struct {
	fallbackTotal prometheus.Counter
	engagedGauge  prometheus.Gauge
}

func newRateLimitMetrics(m *telemetry.Metrics, scope string) *rateLimitMetrics {
	rm := &rateLimitMetrics{
		fallbackTotal: m.Counter("http", "rate_limit_fallback_total",
			"Requests whose rate limit was decided by the per-replica in-memory fallback (cache unavailable).", "scope").WithLabelValues(scope),
		engagedGauge: m.Gauge("http", "rate_limit_fallback_engaged",
			"1 while the rate limiter of this scope runs on its in-memory fallback (cache unavailable).", "scope").WithLabelValues(scope),
	}
	rm.engagedGauge.Set(0)
	return rm
}

// RateLimitByIP applies a per-client-IP token bucket (Redis or memory cache). Over the limit → 429 rate_limited with
// Retry-After. When the cache errors (Redis down) the limit does NOT fail open: a per-replica in-memory bucket at the
// same rate takes over (cache.Limiter), one warning is logged when it engages and one when the cache answers again,
// and http_rate_limit_fallback_total / _engaged{scope} count what it decided (security.md §2.9; beta E5). The router
// passes its logger and metrics explicitly (WithRateLimitLogger, WithRateLimitMetrics); a mount without the options
// (the OAuth endpoints, mounted by the identity module) uses the request's logger and the registry Observe put in
// the request context, so every mount logs and counts the same way. Every mount of this middleware is a public
// surface (/public/v1, /hooks, the OAuth endpoints); the authenticated /v1 limits live in the modules and keep
// failing open.
func RateLimitByIP(c cache.Cache, scope string, rate cache.Rate, opts ...RateLimitOption) Middleware {
	var o rateLimitOpts
	for _, opt := range opts {
		opt(&o)
	}
	return func(next http.Handler) http.Handler {
		if c == nil || rate.Limit <= 0 {
			return next
		}
		// the metrics are resolved once: at mount when given, else from the first request that carries a registry
		var metrics atomic.Pointer[rateLimitMetrics]
		var metricsMu sync.Mutex
		if o.metrics != nil {
			metrics.Store(newRateLimitMetrics(o.metrics, scope))
		}
		metricsFor := func(ctx context.Context) *rateLimitMetrics {
			if rm := metrics.Load(); rm != nil {
				return rm
			}
			reg := Metrics(ctx)
			if reg == nil {
				return nil
			}
			metricsMu.Lock()
			defer metricsMu.Unlock()
			if rm := metrics.Load(); rm != nil {
				return rm
			}
			rm := newRateLimitMetrics(reg, scope)
			metrics.Store(rm)
			return rm
		}
		lim := cache.NewLimiter(c, nil)
		lim.Engage = func(ctx context.Context, err error) {
			o.logger(ctx).Warn("rate limiter cache unavailable; per-replica in-memory limits engaged", "scope", scope, "err", err)
			if rm := metricsFor(ctx); rm != nil {
				rm.engagedGauge.Set(1)
			}
		}
		lim.Recover = func(ctx context.Context) {
			o.logger(ctx).Info("rate limiter cache back; shared limits resumed", "scope", scope)
			if rm := metricsFor(ctx); rm != nil {
				rm.engagedGauge.Set(0)
			}
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := "rl:" + scope + ":" + ClientIP(r.Context())
			rm := metricsFor(r.Context()) // before Take, so the gauge exists at 0 before it can be set to 1
			d, fellBack := lim.Take(r.Context(), key, rate)
			if fellBack && rm != nil {
				rm.fallbackTotal.Inc()
			}
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(rate.Limit))
			if d.Remaining >= 0 {
				w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(d.Remaining))
			}
			if !d.Allowed {
				secs := int(d.RetryAfter.Round(time.Second) / time.Second)
				if secs < 1 {
					secs = 1
				}
				Problem(w, r, apperr.RateLimited("").WithMeta("retry_after", secs))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ---------------------------------------------------------------------------
// Fallback handlers
// ---------------------------------------------------------------------------

// NotFoundHandler renders 404 route_not_found as problem+json.
func NotFoundHandler(w http.ResponseWriter, r *http.Request) {
	Problem(w, r, &apperr.Error{Kind: apperr.KindNotFound, Code: "route_not_found", Message: "no route for " + r.Method + " " + RedactPath(r.URL.Path)})
}

// MethodNotAllowedHandler renders 405 as problem+json.
func MethodNotAllowedHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", ContentTypeProblem)
	w.WriteHeader(http.StatusMethodNotAllowed)
	_, _ = fmt.Fprintf(w, `{"type":%q,"title":"Method Not Allowed","status":405,"code":"method_not_allowed","detail":%q}`+"\n",
		apperr.TypeURI("method_not_allowed"), r.Method+" is not allowed on "+RedactPath(r.URL.Path))
}
