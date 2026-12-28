// Package config loads and validates owletly-core configuration from OWLETLY_*
// environment variables (contract §3). Every variable is documented in the
// repository-root .env.example.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/keyring"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

// Environments.
const (
	EnvDev  = "dev"
	EnvTest = "test"
	EnvProd = "prod"
)

// Integration modes.
const (
	ModeSimulator = "simulator"
	ModeLive      = "live"
)

// Insecure development defaults. Validate() refuses them when OWLETLY_ENV=prod.
const (
	DevJWTSecret    = "dev-only-insecure-jwt-secret-change-me-0000"
	DevPIIPepper    = "dev-only-insecure-pii-pepper-change-me-0000"
	DevLinkSecret   = "dev-only-insecure-link-secret-change-me-000"
	DevSeedPassword = "owletly-dev-password"
	// DevDatabaseURL is the docker-compose owner connection (user and password "owletly"). Refused in prod: the
	// runtime logs in as a non-owner role there (BUG-0015, security.md §3.4).
	DevDatabaseURL = "postgres://owletly:owletly@localhost:55432/owletly?sslmode=disable"
)

// Two-step login (TOTP) for platform operators (OWLETLY_OPERATOR_MFA, A-13 / security.md §3.1).
const (
	OperatorMFARequired = "required" // the ops console and support access need a session that passed two-step login
	OperatorMFAOptional = "optional" // dev / test default; in prod only with an ops network allow-list (interim)
)

// TrustedProxiesNone is the OWLETLY_TRUSTED_PROXIES value that trusts no proxy (the TCP peer is always the client).
const TrustedProxiesNone = "none"

// ClientIPHeaders are the values OWLETLY_CLIENT_IP_HEADER accepts (http.CanonicalHeaderKey form; httpx.ClientIPHeaders).
var ClientIPHeaders = []string{"X-Forwarded-For", "X-Real-Ip", "Cf-Connecting-Ip", "True-Client-Ip"}

// The console's sign-in gate at the edge (OWLETLY_GATE_CONSOLE; deploy/prod/caddy/Caddyfile, deploy.md §5).
const (
	GateConsoleOn  = "on"  // app.<domain> behind the gate: allow-listed testers and admins (the alpha, A-14)
	GateConsoleOff = "off" // app.<domain> served to everyone (the public beta; graduation flips it, deploy.md §9)
)

// Config is the fully parsed configuration.
type Config struct {
	Env             string // OWLETLY_ENV: dev | test | prod
	HTTPAddr        string // OWLETLY_HTTP_ADDR (default :8080)
	DatabaseURL     string // OWLETLY_DATABASE_URL (connects as owner; runtime does SET ROLE owletly_app)
	TestDatabaseURL string // OWLETLY_TEST_DATABASE_URL (admin URL for throw-away test DBs)
	NATSURL         string // OWLETLY_NATS_URL (empty = in-process event bus)
	RedisURL        string // OWLETLY_REDIS_URL (empty = in-memory cache)
	// JWTSecret is OWLETLY_JWT_SECRET as given (HS256): one secret, or the ring "<kid>:<secret>,<old kid>:<old secret>"
	// that auth.NewTokens signs with the first entry of and verifies with any (keyring; beta E10, D-1687). JWTKeyIDs
	// lists the ids.
	JWTSecret string
	// PIIPepper is the CURRENT pepper (the HMAC key of phone pseudonyms, ADR-0010): OWLETLY_PII_PEPPER itself, or the
	// first entry of its ring "<version>:<pepper>,<old version>:<old pepper>". PIIPepperVersion is its version
	// (1 for a plain value, the alpha); PIIPeppers holds every entry, current first, so a consumer can still read a
	// pseudonym derived with a retired pepper (PepperFor) while crm's rewrap job moves the rows to the current one.
	PIIPepper        string
	PIIPepperVersion int
	PIIPeppers       []Pepper
	pepperErr        error  // OWLETLY_PII_PEPPER did not parse (reported by Validate, never with a value)
	LinkSecret       string // OWLETLY_LINK_SECRET (signed public links)
	// TrainingExportPepper is OWLETLY_TRAINING_EXPORT_PEPPER: the HMAC key of the pseudonyms in ops' de-identified
	// training export (beta D5, platform/deid). Its own secret, never the PII pepper, so an export cannot be joined with
	// the phone hashes. "" (the default) = the export is refused (503 training_export_unconfigured).
	TrainingExportPepper string
	BrainURL             string // OWLETLY_BRAIN_URL (empty = local heuristic brain)
	// BrainAPIKey is OWLETLY_BRAIN_API_KEY: the shared secret sent to owletly-brain as "Authorization: Bearer <key>"
	// (the brain enforces it when it has the same key; accounts-and-secrets.md §7 G1). "" = no header.
	BrainAPIKey       string
	KBDir             string        // OWLETLY_KB_DIR (kb/ served read-only to ops)
	PublicBaseURL     string        // OWLETLY_PUBLIC_BASE_URL (used to build public links)
	IntegrationsMode  string        // OWLETLY_INTEGRATIONS_MODE: simulator | live
	CORSOrigins       []string      // OWLETLY_CORS_ORIGINS (comma separated; "*" allowed in dev)
	SeedPassword      string        // OWLETLY_SEED_PASSWORD (DEV ONLY demo users password)
	LogLevel          string        // OWLETLY_LOG_LEVEL: debug | info | warn | error
	LogFormat         string        // OWLETLY_LOG_FORMAT: json | text
	WorkerConcurrency int           // OWLETLY_WORKER_CONCURRENCY (job workers per process)
	ShutdownTimeout   time.Duration // OWLETLY_SHUTDOWN_TIMEOUT (graceful drain)
	// VaultKey is OWLETLY_VAULT_KEY: the current master key of platform/vault (base64 of 32 bytes, optionally
	// "<kid>:<base64>"); third-party tokens are sealed with it (ADR-0025, D-745). Default: the DEV ONLY key.
	VaultKey string
	// VaultOldKeys is OWLETLY_VAULT_OLD_KEYS (comma separated, same format): previous keys, decrypt only (rotation).
	VaultOldKeys []string
	Version      string // set at build time (-ldflags), not from env
	// LinkSecretPrevious is OWLETLY_LINK_SECRET_PREVIOUS (comma separated): earlier link secrets, verify only, so a
	// rotation of OWLETLY_LINK_SECRET keeps the links signed before it working until they expire (BUG-0479). New links
	// are always signed with LinkSecret. Honoured by payments (return links, the Stripe link state), billing (invoice
	// pay and return links) and, since BUG-1001, checkout, shield advance, notify unsubscribe and play / try links; only
	// the simulators' session tokens and closer's simulated Meta secret die at a rotation (kb/runbooks/payments.md §6).
	// "" = none.
	LinkSecretPrevious []string
	// PublicAPIURL is OWLETLY_PUBLIC_API_URL: the public origin of owletly-core's own API (e.g. https://api.owletly.com),
	// announced to external clients such as AI assistants (the MCP endpoint <PublicAPIURL>/mcp). An origin only: the API
	// is served at the root of its own origin (/v1, /public, /hooks, /oauth, /.well-known and /mcp; EDGE-13), so a path
	// is refused. Required with OWLETLY_ENV=prod (EDGE-8: the checkout's host does not serve /oauth, /.well-known or
	// /mcp). "" (dev and test only) = http://localhost:<OWLETLY_HTTP_ADDR port> (APIBaseURL).
	PublicAPIURL string
	// ConsoleURL is OWLETLY_CONSOLE_URL: the public origin of the merchant console (apps/console, e.g.
	// https://app.owletly.com), which every link back into the console starts with: password reset and invitations,
	// notify's e-mails, autopilot approvals, stop links and digests, payments and billing returns, connect's landing
	// page and the MCP OAuth consent screen (hosting-topology.md WEB-4, EDGE-3). An origin only (the console is served at
	// a host root). "" = guessed (ConsoleBaseURL: in prod the first OWLETLY_CORS_CREDENTIAL_ORIGINS entry, else
	// pay.<domain> → app.<domain> of OWLETLY_PUBLIC_BASE_URL), which a production start warns about (URLWarnings). With OWLETLY_ENV=prod it must be https and, when it is not the API's
	// own origin, listed in OWLETLY_CORS_CREDENTIAL_ORIGINS.
	ConsoleURL string
	// OpsURL is OWLETLY_OPS_URL: the public origin of the ops console (apps/ops, e.g. https://ops.owletly.com), for
	// notify's operator links. An origin only. "" = derived like ConsoleURL (ops.<domain>, OpsBaseURL).
	OpsURL string
	// SimStateDir is OWLETLY_SIM_STATE_DIR: where the commerce simulator keeps its simulated channels (orders,
	// listings with prices, payouts) and the payment simulators their sessions, refunds and subscriptions (<dir>/payment,
	// BUG-0861) across restarts — simulator mode only (dev/test, and the alpha's explicit setting), never live. "" = in
	// memory only; default in dev with the simulator: tmp/commerce-sim (relative to the working directory).
	SimStateDir string
	// CORSCredentialOrigins is OWLETLY_CORS_CREDENTIAL_ORIGINS (comma separated, exact origins; never "*"): the
	// console's origins. Only these get credentialed CORS (Access-Control-Allow-Credentials: true), so a console served
	// from another origin than the API (VITE_OWLETLY_API_URL) can receive connect's consent-binding cookie on Start
	// (connect.md §10, security.md §3.7). They are allowed CORS origins too. Default: the dev console.
	CORSCredentialOrigins []string
	// Alpha is OWLETLY_ALPHA (1 | true | yes): the explicit acknowledgement that this OWLETLY_ENV=prod deployment
	// runs the integration SIMULATORS (the internal alpha on the future production system, founders' A-01 option 2,
	// 2026-12-07). Without it prod refuses simulator mode; with it live mode is refused (graduate first:
	// `owletly alpha graduate`, kb/runbooks/alpha.md). While it is set the console sign-in allow-list is always on
	// (A-14) and the simulator TEST tools stay available (NEW-21, D-851).
	Alpha bool
	// MigrateDatabaseURL is OWLETLY_MIGRATE_DATABASE_URL: the OWNER connection migrations run with (`owletly migrate`,
	// `owletly-core --migrate`). "" = OWLETLY_DATABASE_URL (dev: the compose owner). In prod the runtime URL logs in as
	// a non-owner role (owletly_app_login, BUG-0015), so migrations need this separate owner URL.
	MigrateDatabaseURL string
	// MigrateStrict is OWLETLY_MIGRATE_STRICT (1 | true | yes): `owletly migrate up` and `owletly-core --migrate` refuse
	// to run when an applied migration file changed on disk (checksum drift) instead of only logging it (BUG-0094).
	// Default off (forward-only). `owletly migrate verify` checks the same without applying anything.
	MigrateStrict bool
	// OperatorMFA is OWLETLY_OPERATOR_MFA: required | optional. Required (the default in prod): platform operators
	// reach /ops/v1 and enter other workspaces only with a session that passed two-step login (TOTP or a recovery
	// code). Optional is refused in prod unless OWLETLY_OPS_ALLOWED_CIDRS restricts the ops console's network.
	OperatorMFA string
	// OpsAllowedCIDRs is OWLETLY_OPS_ALLOWED_CIDRS (comma separated CIDRs or addresses): when set, /ops/v1 answers
	// only clients from these networks (the client address as httpx.RealIP resolves it behind the reverse proxy).
	OpsAllowedCIDRs []netip.Prefix
	// TrustedProxies is OWLETLY_TRUSTED_PROXIES (comma separated CIDRs or addresses, or "none"): the TCP peers whose
	// forwarding header (ClientIPHeader) is believed for the client address that per-IP limits, audit rows and
	// OWLETLY_OPS_ALLOWED_CIDRS use (httpx.RealIPWith; hosting-topology.md EDGE-1). nil (unset or empty) = loopback and
	// the private ranges (httpx.DefaultTrustedProxies: the bundled Caddy on the Docker network); "none" = an empty list,
	// no proxy (core straight on the internet). Behind a load balancer or a CDN that reaches core directly, list its
	// addresses (and only those).
	TrustedProxies []netip.Prefix
	// ClientIPHeader is OWLETLY_CLIENT_IP_HEADER: where a trusted proxy puts the client address, X-Forwarded-For (the
	// default: walked from the right, past the trusted proxies), X-Real-IP, CF-Connecting-IP or True-Client-IP (one
	// address the proxy resolved). Stored in http.CanonicalHeaderKey form; "" = X-Forwarded-For.
	ClientIPHeader string
	// AdminAddr is OWLETLY_ADMIN_ADDR (e.g. :9090): a second listener of the api and all roles for /healthz, /readyz and
	// /metrics, which then leave the public listener (OWLETLY_HTTP_ADDR keeps /healthz for an external load balancer's
	// liveness check; hosting-topology.md EDGE-5). "" (the default) = all three on OWLETLY_HTTP_ADDR, as before.
	AdminAddr string
	// DrainDelay is OWLETLY_DRAIN_DELAY: on SIGTERM the api role first answers /readyz 503 "draining" (and closes
	// kept-alive connections after their current request) for this long, still serving requests, so a load balancer
	// takes it out of rotation before the listener closes; then the graceful shutdown runs within ShutdownTimeout
	// (hosting-topology.md EDGE-11). Default 0 (shut down at once, as before). The process needs DrainDelay plus
	// ShutdownTimeout to stop: keep the orchestrator's stop grace period above both.
	DrainDelay time.Duration
	// OpsMaxAdmins is OWLETLY_OPS_MAX_ADMINS: how many enabled platform operators `owletly admin create` allows
	// (A-13: at most 3 named admins). Default 3.
	OpsMaxAdmins int
	// GateConsole is OWLETLY_GATE_CONSOLE: on | off. The same variable Caddy reads to decide whether app.<domain>
	// sits behind the sign-in gate (deploy/prod/caddy/Caddyfile); compose passes it to core too, so a .env that opens
	// the console while OWLETLY_ALPHA is still set in prod is refused at start (the alpha admits allow-listed testers
	// only, A-14; graduation flips it, deploy.md §9). ConsoleGated reports it; nothing surfaces it yet (a
	// `console_gated` line in `alpha status` and a live gate are the identity and ops modules' to add; the go-live
	// checklist verifies the edge with curl meanwhile). Default on.
	GateConsole string
	// Credentials are Owletly's own credentials at external providers, OWLETLY_<PROVIDER>_<FIELD> (D-1676;
	// credentials.go). The integrations hub carries them to the modules; the vault keeps only per-workspace secrets.
	Credentials PlatformCredentials
	// DeprecatedVariables are the retired OWLETLY_CONNECT_* variables found set (names with their successors, never
	// values; credentials.go legacyCredentialEnv). Nothing reads them any more; the integrations hub logs each at
	// start for one release so the value is moved rather than silently ignored.
	DeprecatedVariables []string
}

// Pepper is one entry of OWLETLY_PII_PEPPER: its version (the pepper_version column) and the secret itself.
type Pepper struct {
	Version int
	Secret  string
}

// Default returns the development defaults (what you get with no env set).
func Default() Config {
	return Config{
		Env:               EnvDev,
		HTTPAddr:          ":8080",
		DatabaseURL:       "postgres://owletly:owletly@localhost:55432/owletly?sslmode=disable",
		NATSURL:           "",
		RedisURL:          "",
		JWTSecret:         DevJWTSecret,
		PIIPepper:         DevPIIPepper,
		PIIPepperVersion:  1,
		PIIPeppers:        []Pepper{{Version: 1, Secret: DevPIIPepper}},
		LinkSecret:        DevLinkSecret,
		BrainURL:          "",
		KBDir:             "../../kb",
		PublicBaseURL:     "http://localhost:5175",
		IntegrationsMode:  ModeSimulator,
		CORSOrigins:       []string{"http://localhost:5173", "http://localhost:5174", "http://localhost:5175"},
		SeedPassword:      DevSeedPassword,
		LogLevel:          "info",
		LogFormat:         "json",
		WorkerConcurrency: 8,
		ShutdownTimeout:   20 * time.Second,
		VaultKey:          vault.DevKey,
		Version:           "dev",
		// the dev console (apps/console :5173); ops and checkout never need cookies on the API
		CORSCredentialOrigins: []string{"http://localhost:5173"},
		OperatorMFA:           OperatorMFAOptional,
		OpsMaxAdmins:          3,
		GateConsole:           GateConsoleOn,
	}
}

// Load reads configuration from the process environment and validates it.
func Load() (Config, error) { return FromLookup(os.LookupEnv) }

// FromLookup reads configuration from an arbitrary lookup (tests).
func FromLookup(lookup func(string) (string, bool)) (Config, error) {
	c := Default()
	str := func(key string, dst *string) {
		if v, ok := lookup(key); ok {
			*dst = strings.TrimSpace(v)
		}
	}
	str("OWLETLY_ENV", &c.Env)
	str("OWLETLY_HTTP_ADDR", &c.HTTPAddr)
	str("OWLETLY_ADMIN_ADDR", &c.AdminAddr)
	if v, ok := lookup("OWLETLY_CLIENT_IP_HEADER"); ok {
		c.ClientIPHeader = http.CanonicalHeaderKey(strings.TrimSpace(v))
	}
	str("OWLETLY_DATABASE_URL", &c.DatabaseURL)
	str("OWLETLY_TEST_DATABASE_URL", &c.TestDatabaseURL)
	str("OWLETLY_NATS_URL", &c.NATSURL)
	str("OWLETLY_REDIS_URL", &c.RedisURL)
	str("OWLETLY_JWT_SECRET", &c.JWTSecret)
	if v, ok := lookup("OWLETLY_PII_PEPPER"); ok {
		c.setPeppers(strings.TrimSpace(v))
	}
	str("OWLETLY_LINK_SECRET", &c.LinkSecret)
	str("OWLETLY_TRAINING_EXPORT_PEPPER", &c.TrainingExportPepper)
	str("OWLETLY_BRAIN_URL", &c.BrainURL)
	str("OWLETLY_BRAIN_API_KEY", &c.BrainAPIKey)
	str("OWLETLY_KB_DIR", &c.KBDir)
	str("OWLETLY_PUBLIC_BASE_URL", &c.PublicBaseURL)
	str("OWLETLY_PUBLIC_API_URL", &c.PublicAPIURL)
	str("OWLETLY_CONSOLE_URL", &c.ConsoleURL)
	str("OWLETLY_OPS_URL", &c.OpsURL)
	simDirSet := false
	if v, ok := lookup("OWLETLY_SIM_STATE_DIR"); ok {
		c.SimStateDir, simDirSet = strings.TrimSpace(v), true
	}
	str("OWLETLY_INTEGRATIONS_MODE", &c.IntegrationsMode)
	seedSet := false
	if v, ok := lookup("OWLETLY_SEED_PASSWORD"); ok {
		c.SeedPassword, seedSet = strings.TrimSpace(v), true
	}
	str("OWLETLY_MIGRATE_DATABASE_URL", &c.MigrateDatabaseURL)
	mfaSet := false
	if v, ok := lookup("OWLETLY_OPERATOR_MFA"); ok && strings.TrimSpace(v) != "" {
		c.OperatorMFA, mfaSet = strings.ToLower(strings.TrimSpace(v)), true
	}
	if v, ok := lookup("OWLETLY_GATE_CONSOLE"); ok && strings.TrimSpace(v) != "" {
		c.GateConsole = strings.ToLower(strings.TrimSpace(v))
	}
	str("OWLETLY_LOG_LEVEL", &c.LogLevel)
	str("OWLETLY_LOG_FORMAT", &c.LogFormat)
	str("OWLETLY_VAULT_KEY", &c.VaultKey)
	if v, ok := lookup("OWLETLY_VAULT_OLD_KEYS"); ok {
		c.VaultOldKeys = splitList(v)
	}
	if v, ok := lookup("OWLETLY_LINK_SECRET_PREVIOUS"); ok {
		c.LinkSecretPrevious = splitList(v)
	}
	if v, ok := lookup("OWLETLY_CORS_ORIGINS"); ok {
		c.CORSOrigins = splitList(v)
	}
	credSet := false
	if v, ok := lookup("OWLETLY_CORS_CREDENTIAL_ORIGINS"); ok {
		credSet, c.CORSCredentialOrigins = true, nil
		for _, o := range splitList(v) {
			c.CORSCredentialOrigins = append(c.CORSCredentialOrigins, strings.TrimRight(o, "/"))
		}
	}
	c.Credentials = credentialsFromLookup(lookup)
	c.DeprecatedVariables = DeprecatedCredentialVariables(lookup)
	var errs []error
	if v, ok := lookup("OWLETLY_ALPHA"); ok && strings.TrimSpace(v) != "" {
		b, err := parseBool(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("OWLETLY_ALPHA: %w", err))
		}
		c.Alpha = b
	}
	if v, ok := lookup("OWLETLY_MIGRATE_STRICT"); ok && strings.TrimSpace(v) != "" {
		b, err := parseBool(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("OWLETLY_MIGRATE_STRICT: %w", err))
		}
		c.MigrateStrict = b
	}
	if v, ok := lookup("OWLETLY_OPS_ALLOWED_CIDRS"); ok {
		for _, p := range splitList(v) {
			pfx, err := parsePrefix(p)
			if err != nil {
				errs = append(errs, fmt.Errorf("OWLETLY_OPS_ALLOWED_CIDRS: %q is not a CIDR or address", p))
				continue
			}
			c.OpsAllowedCIDRs = append(c.OpsAllowedCIDRs, pfx)
		}
	}
	if v, ok := lookup("OWLETLY_TRUSTED_PROXIES"); ok && strings.TrimSpace(v) != "" {
		if strings.EqualFold(strings.TrimSpace(v), TrustedProxiesNone) {
			c.TrustedProxies = []netip.Prefix{}
		} else {
			for _, p := range splitList(v) {
				pfx, err := parsePrefix(p)
				if err != nil {
					errs = append(errs, fmt.Errorf("OWLETLY_TRUSTED_PROXIES: %q is not a CIDR or address (or \"none\" alone)", p))
					continue
				}
				c.TrustedProxies = append(c.TrustedProxies, pfx)
			}
		}
	}
	if v, ok := lookup("OWLETLY_OPS_MAX_ADMINS"); ok && strings.TrimSpace(v) != "" {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			errs = append(errs, fmt.Errorf("OWLETLY_OPS_MAX_ADMINS: %w", err))
		} else {
			c.OpsMaxAdmins = n
		}
	}
	if v, ok := lookup("OWLETLY_WORKER_CONCURRENCY"); ok && strings.TrimSpace(v) != "" {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			errs = append(errs, fmt.Errorf("OWLETLY_WORKER_CONCURRENCY: %w", err))
		} else {
			c.WorkerConcurrency = n
		}
	}
	if v, ok := lookup("OWLETLY_SHUTDOWN_TIMEOUT"); ok && strings.TrimSpace(v) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			errs = append(errs, fmt.Errorf("OWLETLY_SHUTDOWN_TIMEOUT: %w", err))
		} else {
			c.ShutdownTimeout = d
		}
	}
	if v, ok := lookup("OWLETLY_DRAIN_DELAY"); ok && strings.TrimSpace(v) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			errs = append(errs, fmt.Errorf("OWLETLY_DRAIN_DELAY: %w", err))
		} else {
			c.DrainDelay = d
		}
	}
	c.Env = strings.ToLower(c.Env)
	c.IntegrationsMode = strings.ToLower(c.IntegrationsMode)
	c.PublicBaseURL = strings.TrimRight(c.PublicBaseURL, "/")
	c.PublicAPIURL = strings.TrimRight(c.PublicAPIURL, "/")
	c.ConsoleURL = strings.TrimRight(c.ConsoleURL, "/")
	c.OpsURL = strings.TrimRight(c.OpsURL, "/")
	c.BrainURL = strings.TrimRight(c.BrainURL, "/")
	if !simDirSet && c.Env == EnvDev && c.IntegrationsMode == ModeSimulator {
		c.SimStateDir = DefaultSimStateDir
	}
	if c.IntegrationsMode == ModeLive || (c.Env == EnvProd && !(c.Alpha && simDirSet)) {
		// never in live mode; in prod only the alpha's explicit OWLETLY_SIM_STATE_DIR (purged by `owletly alpha graduate`)
		c.SimStateDir = ""
	}
	if !credSet && c.Env == EnvProd {
		c.CORSCredentialOrigins = nil // the dev console default never applies in prod: name the console's origin
	}
	if c.Env == EnvProd {
		if !seedSet {
			c.SeedPassword = "" // the dev demo password never applies in prod (the demo seed refuses prod anyway)
		}
		if !mfaSet {
			c.OperatorMFA = OperatorMFARequired
		}
	}
	if err := c.Validate(); err != nil {
		errs = append(errs, err)
	}
	return c, errors.Join(errs...)
}

func parseBool(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off", "":
		return false, nil
	}
	return false, fmt.Errorf("want 1 | 0 (true | false), got %q", v)
}

func parsePrefix(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		return p.Masked(), err
	}
	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// setPeppers reads OWLETLY_PII_PEPPER: a plain pepper is version 1; a ring names each pepper's version (a positive
// smallint, the pepper_version column of ADR-0010 §4), the first entry being current. A value that does not parse
// keeps the raw string as the pepper so nothing derives a pseudonym from a half-read ring, and Validate reports it.
func (c *Config) setPeppers(v string) {
	c.PIIPepper, c.PIIPepperVersion, c.PIIPeppers, c.pepperErr = v, 1, nil, nil
	ring, err := keyring.Parse(v)
	if err != nil {
		c.pepperErr = err
		return
	}
	for i, k := range ring {
		version := 1
		if k.ID != "" {
			n, err := strconv.Atoi(k.ID)
			if err != nil || n < 1 || n > 32767 {
				c.pepperErr = fmt.Errorf("entry %d: the id must be the pepper's version, 1..32767", i+1)
				c.PIIPeppers = nil
				return
			}
			version = n
		}
		c.PIIPeppers = append(c.PIIPeppers, Pepper{Version: version, Secret: k.Secret})
	}
	c.PIIPepper, c.PIIPepperVersion = c.PIIPeppers[0].Secret, c.PIIPeppers[0].Version
}

// PepperFor returns the pepper of a version: the current one or a retired one still listed in OWLETLY_PII_PEPPER
// (dual-read during a rotation, ADR-0010 §4). ok=false when the version is gone (its pseudonyms can only be erased).
func (c Config) PepperFor(version int) (string, bool) {
	for _, p := range c.PIIPeppers {
		if p.Version == version {
			return p.Secret, true
		}
	}
	return "", false
}

// JWTKeyIDs lists the ids of OWLETLY_JWT_SECRET's ring, current first ("" for a plain secret): for logs and the ops
// System page, never a secret.
func (c Config) JWTKeyIDs() []string {
	ring, err := keyring.Parse(c.JWTSecret)
	if err != nil {
		return []string{""}
	}
	return ring.IDs()
}

func splitList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Validate checks invariants. In prod it refuses insecure defaults.
func (c Config) Validate() error {
	var errs []error
	switch c.Env {
	case EnvDev, EnvTest, EnvProd:
	default:
		errs = append(errs, fmt.Errorf("OWLETLY_ENV must be dev|test|prod, got %q", c.Env))
	}
	switch c.IntegrationsMode {
	case ModeSimulator, ModeLive:
	default:
		errs = append(errs, fmt.Errorf("OWLETLY_INTEGRATIONS_MODE must be simulator|live, got %q", c.IntegrationsMode))
	}
	switch c.GateConsole {
	case GateConsoleOn:
	case GateConsoleOff:
		if c.Env == EnvProd && c.Alpha {
			errs = append(errs, errors.New("OWLETLY_GATE_CONSOLE=off with OWLETLY_ALPHA set: the alpha keeps the console behind the sign-in gate (A-14); graduation flips it (kb/runbooks/deploy.md §9)"))
		}
	default:
		errs = append(errs, fmt.Errorf("OWLETLY_GATE_CONSOLE must be on|off, got %q", c.GateConsole))
	}
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("OWLETLY_DATABASE_URL is required"))
	}
	if c.PublicAPIURL != "" {
		if u, err := url.Parse(c.PublicAPIURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" {
			errs = append(errs, fmt.Errorf("OWLETLY_PUBLIC_API_URL must be an absolute http(s) origin, got %q", c.PublicAPIURL))
		} else if u.Path != "" || u.RawPath != "" || u.Fragment != "" || u.User != nil {
			// EDGE-13: the routes, connect's callback_base_url and the OAuth issuer all live at the origin's root
			errs = append(errs, fmt.Errorf("OWLETLY_PUBLIC_API_URL must be an origin with no path (the API is served at the root "+
				"of its own origin, such as https://api.owletly.com; kb/runbooks/deploy.md §1.7), got %q", c.PublicAPIURL))
		} else if c.Env == EnvProd && (u.Scheme != "https" || isLocalHost(u.Hostname())) {
			errs = append(errs, fmt.Errorf("OWLETLY_PUBLIC_API_URL must be a public https origin with OWLETLY_ENV=prod "+
				"(such as https://api.owletly.com), got %q", c.PublicAPIURL))
		}
	} else if c.Env == EnvProd {
		errs = append(errs, errors.New("OWLETLY_PUBLIC_API_URL is required with OWLETLY_ENV=prod: the API's own public origin, "+
			"such as https://api.owletly.com (the checkout's host does not serve /oauth, /.well-known or /mcp; EDGE-8)"))
	}
	consoleOK := true
	for _, v := range []struct{ name, raw string }{{"OWLETLY_CONSOLE_URL", c.ConsoleURL}, {"OWLETLY_OPS_URL", c.OpsURL}} {
		if v.raw == "" {
			continue
		}
		u, err := url.Parse(v.raw)
		bad := true
		switch {
		case err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil:
			errs = append(errs, fmt.Errorf("%s must be an origin such as https://app.example.com (no path), got %q", v.name, v.raw))
		case c.Env == EnvProd && (u.Scheme != "https" || isLocalHost(u.Hostname())):
			errs = append(errs, fmt.Errorf("%s must be a public https origin with OWLETLY_ENV=prod, got %q", v.name, v.raw))
		default:
			bad = false
		}
		if bad && v.name == "OWLETLY_CONSOLE_URL" {
			consoleOK = false
		}
	}
	if c.Env == EnvProd && c.ConsoleURL != "" && consoleOK && !strings.EqualFold(c.ConsoleURL, c.PublicAPIURL) && !slices.ContainsFunc(c.CORSCredentialOrigins,
		func(o string) bool { return strings.EqualFold(strings.TrimRight(o, "/"), c.ConsoleURL) }) {
		// the console on another origin than the API needs credentialed CORS (connect's consent binding); without it
		// every API call fails CORS, which the console reports as "Could not reach the server"
		errs = append(errs, fmt.Errorf("OWLETLY_CONSOLE_URL %q is not in OWLETLY_CORS_CREDENTIAL_ORIGINS: list the console's "+
			"origin there too (kb/runbooks/deploy.md §1.7)", c.ConsoleURL))
	}
	if c.HTTPAddr == "" {
		errs = append(errs, errors.New("OWLETLY_HTTP_ADDR is required"))
	}
	if c.AdminAddr != "" {
		if _, port, err := net.SplitHostPort(c.AdminAddr); err != nil || port == "" {
			errs = append(errs, fmt.Errorf("OWLETLY_ADMIN_ADDR: %q is not a listen address such as :9090", c.AdminAddr))
		} else if _, httpPort, err := net.SplitHostPort(c.HTTPAddr); err == nil && httpPort == port && port != "0" {
			errs = append(errs, fmt.Errorf("OWLETLY_ADMIN_ADDR %q uses the port of OWLETLY_HTTP_ADDR %q: give the admin listener its own port", c.AdminAddr, c.HTTPAddr))
		}
	}
	if c.ClientIPHeader != "" && !slices.Contains(ClientIPHeaders, c.ClientIPHeader) {
		errs = append(errs, fmt.Errorf("OWLETLY_CLIENT_IP_HEADER: %q is not one of X-Forwarded-For, X-Real-IP, CF-Connecting-IP, True-Client-IP", c.ClientIPHeader))
	}
	if c.DrainDelay < 0 || c.DrainDelay > 5*time.Minute {
		errs = append(errs, fmt.Errorf("OWLETLY_DRAIN_DELAY must be 0..5m, got %s", c.DrainDelay))
	}
	for _, o := range c.CORSCredentialOrigins {
		// exact origins only: credentialed CORS to "*" (or a typo that matches nothing useful) is never what is meant
		u, err := url.Parse(o)
		if o == "*" || err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.Path != "" || u.RawQuery != "" || u.User != nil {
			errs = append(errs, fmt.Errorf("OWLETLY_CORS_CREDENTIAL_ORIGINS: %q is not an origin such as https://app.example.com", o))
		} else if c.Env == EnvProd && u.Scheme != "https" {
			errs = append(errs, fmt.Errorf("OWLETLY_CORS_CREDENTIAL_ORIGINS: %q must be https with OWLETLY_ENV=prod", o))
		}
	}
	if c.WorkerConcurrency < 1 || c.WorkerConcurrency > 256 {
		errs = append(errs, fmt.Errorf("OWLETLY_WORKER_CONCURRENCY must be 1..256, got %d", c.WorkerConcurrency))
	}
	// OWLETLY_JWT_SECRET and OWLETLY_PII_PEPPER may be rings (keyring): every entry is held to the bar of a secret
	jwtSecrets := []string{c.JWTSecret}
	if ring, err := keyring.Parse(c.JWTSecret); err != nil {
		errs = append(errs, fmt.Errorf("OWLETLY_JWT_SECRET: %w", err))
	} else {
		jwtSecrets = ring.Secrets()
	}
	if c.pepperErr != nil {
		errs = append(errs, fmt.Errorf("OWLETLY_PII_PEPPER: %w", c.pepperErr))
	}
	peppers := make([]string, 0, len(c.PIIPeppers))
	for _, p := range c.PIIPeppers {
		peppers = append(peppers, p.Secret)
	}
	if len(peppers) == 0 {
		peppers = []string{c.PIIPepper}
	}
	for i := range c.PIIPeppers {
		for j := range c.PIIPeppers[:i] {
			if c.PIIPeppers[i].Version == c.PIIPeppers[j].Version {
				errs = append(errs, fmt.Errorf("OWLETLY_PII_PEPPER: entries %d and %d share the version %d", j+1, i+1, c.PIIPeppers[i].Version))
			}
		}
	}
	if v := c.TrainingExportPepper; v != "" && len(v) < 32 {
		errs = append(errs, errors.New("OWLETLY_TRAINING_EXPORT_PEPPER must be at least 32 characters (or unset: no training export)"))
	}
	for _, s := range []struct {
		name    string
		secrets []string
	}{{"OWLETLY_JWT_SECRET", jwtSecrets}, {"OWLETLY_PII_PEPPER", peppers}, {"OWLETLY_LINK_SECRET", []string{c.LinkSecret}}} {
		for i, v := range s.secrets { // never echo a secret: only its position
			if len(v) < 32 {
				if len(s.secrets) == 1 {
					errs = append(errs, fmt.Errorf("%s must be at least 32 characters", s.name))
				} else {
					errs = append(errs, fmt.Errorf("%s: entry %d must be at least 32 characters", s.name, i+1))
				}
			}
		}
	}
	for i, v := range c.LinkSecretPrevious { // never echo a secret: only its position
		if len(v) < 32 {
			errs = append(errs, fmt.Errorf("OWLETLY_LINK_SECRET_PREVIOUS: entry %d must be at least 32 characters", i+1))
		}
		if v == c.LinkSecret {
			errs = append(errs, fmt.Errorf("OWLETLY_LINK_SECRET_PREVIOUS: entry %d is the current OWLETLY_LINK_SECRET (list only earlier secrets)", i+1))
		}
	}
	if _, err := vault.New(c.VaultKey, c.VaultOldKeys...); err != nil {
		// never echo the key: only the parse problem
		errs = append(errs, fmt.Errorf("OWLETLY_VAULT_KEY / OWLETLY_VAULT_OLD_KEYS: %w", err))
	}
	switch c.OperatorMFA {
	case OperatorMFARequired, OperatorMFAOptional:
	default:
		errs = append(errs, fmt.Errorf("OWLETLY_OPERATOR_MFA must be required|optional, got %q", c.OperatorMFA))
	}
	if c.OpsMaxAdmins < 1 || c.OpsMaxAdmins > 20 {
		errs = append(errs, fmt.Errorf("OWLETLY_OPS_MAX_ADMINS must be 1..20, got %d", c.OpsMaxAdmins))
	}
	// platform credentials: formats and completeness everywhere; no sandbox, test or template value in a live production
	// — except the staging set (staging.go), which takes TEST credentials only and refuses a live key instead
	staging := c.StagingSet()
	if err := c.Credentials.Validate(c.Env == EnvProd && c.IntegrationsMode == ModeLive && !staging); err != nil {
		errs = append(errs, err)
	}
	if staging {
		if err := c.Credentials.ValidateStaging(); err != nil {
			errs = append(errs, err)
		}
	}
	if c.Alpha && c.IntegrationsMode == ModeLive {
		errs = append(errs, errors.New("OWLETLY_ALPHA=1 is for simulator mode only: run `owletly alpha graduate --confirm`, "+
			"then unset OWLETLY_ALPHA before switching to OWLETLY_INTEGRATIONS_MODE=live (kb/runbooks/alpha.md)"))
	}
	if c.Env == EnvProd {
		if c.IntegrationsMode == ModeSimulator && !c.Alpha {
			errs = append(errs, errors.New("OWLETLY_ENV=prod with OWLETLY_INTEGRATIONS_MODE=simulator needs the explicit "+
				"acknowledgement OWLETLY_ALPHA=1 (the internal alpha on the production system, kb/runbooks/alpha.md); "+
				"a real launch sets OWLETLY_INTEGRATIONS_MODE=live"))
		}
		if strings.TrimSpace(c.VaultKey) == "" || vault.IsDevKey(c.VaultKey) {
			errs = append(errs, errors.New("refusing a missing or dev OWLETLY_VAULT_KEY with OWLETLY_ENV=prod"))
		}
		for _, s := range []struct {
			name    string
			secrets []string
		}{{"OWLETLY_JWT_SECRET", jwtSecrets}, {"OWLETLY_PII_PEPPER", peppers}, {"OWLETLY_LINK_SECRET", []string{c.LinkSecret}}} {
			for _, v := range s.secrets { // a retired key still verifies: the same bar as the current one
				if v == DevJWTSecret || v == DevPIIPepper || v == DevLinkSecret || strings.HasPrefix(strings.ToLower(v), "dev-only") {
					errs = append(errs, fmt.Errorf("refusing dev secrets with OWLETLY_ENV=prod (%s)", s.name))
					break
				}
			}
		}
		// every JWT key, every pepper and the link secret are different secrets (a ring entry equal to another is a
		// rotation that changed nothing)
		all := append(append(append([]string{}, jwtSecrets...), peppers...), c.LinkSecret)
		distinct := make(map[string]bool, len(all))
		for _, v := range all {
			distinct[v] = true
		}
		if len(distinct) != len(all) {
			errs = append(errs, errors.New("OWLETLY_JWT_SECRET, OWLETLY_PII_PEPPER and OWLETLY_LINK_SECRET must be three different secrets in prod (and no ring may repeat a secret)"))
		}
		for i, v := range c.LinkSecretPrevious { // a previous secret still verifies links: the same bar as the current one
			if v == DevLinkSecret || strings.HasPrefix(strings.ToLower(v), "dev-only") || distinct[v] {
				errs = append(errs, fmt.Errorf("OWLETLY_LINK_SECRET_PREVIOUS: entry %d is a dev secret or another owletly secret; refused with OWLETLY_ENV=prod", i+1))
			}
		}
		// the training export's pepper, when set, is its own secret (beta D5): never another owletly secret, never a dev value
		if v := c.TrainingExportPepper; v != "" && (strings.HasPrefix(strings.ToLower(v), "dev-only") || distinct[v]) {
			errs = append(errs, errors.New("OWLETLY_TRAINING_EXPORT_PEPPER must be its own secret in prod (not a dev value, not the JWT secret, PII pepper or link secret)"))
		}
		if c.SeedPassword == DevSeedPassword {
			errs = append(errs, errors.New("refusing the dev OWLETLY_SEED_PASSWORD with OWLETLY_ENV=prod (leave it unset)"))
		}
		for name, u := range map[string]string{"OWLETLY_DATABASE_URL": c.DatabaseURL, "OWLETLY_MIGRATE_DATABASE_URL": c.MigrateDatabaseURL} {
			if devCredentials(u) {
				errs = append(errs, fmt.Errorf("refusing the dev compose credentials (owletly:owletly) in %s with OWLETLY_ENV=prod", name))
			}
		}
		if u, err := url.Parse(c.PublicBaseURL); err != nil || u.Scheme != "https" || isLocalHost(u.Hostname()) {
			errs = append(errs, fmt.Errorf("OWLETLY_PUBLIC_BASE_URL must be a public https origin with OWLETLY_ENV=prod (such as https://pay.owletly.com), got %q", c.PublicBaseURL))
		}
		for _, o := range c.CORSOrigins {
			if o == "*" {
				errs = append(errs, errors.New("OWLETLY_CORS_ORIGINS=* is not allowed in prod"))
			} else if u, err := url.Parse(o); err == nil && isLocalHost(u.Hostname()) {
				errs = append(errs, fmt.Errorf("OWLETLY_CORS_ORIGINS: the dev origin %q is not allowed in prod", o))
			}
		}
		if c.OperatorMFA == OperatorMFAOptional && len(c.OpsAllowedCIDRs) == 0 {
			errs = append(errs, errors.New("OWLETLY_OPERATOR_MFA=optional with OWLETLY_ENV=prod needs OWLETLY_OPS_ALLOWED_CIDRS "+
				"(an ops network allow-list); otherwise leave it required (A-13, security.md §3.5)"))
		}
	}
	return errors.Join(errs...)
}

// devCredentials reports whether a database URL logs in with the compose dev user and password (owletly:owletly).
func devCredentials(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User == nil {
		return false
	}
	pw, _ := u.User.Password()
	return u.User.Username() == "owletly" && pw == "owletly"
}

func isLocalHost(h string) bool {
	h = strings.ToLower(strings.Trim(h, "[]"))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	a, err := netip.ParseAddr(h)
	return err == nil && (a.IsLoopback() || a.IsUnspecified())
}

// MigrateURL is the owner connection migrations use: OWLETLY_MIGRATE_DATABASE_URL, else OWLETLY_DATABASE_URL.
func (c Config) MigrateURL() string {
	if strings.TrimSpace(c.MigrateDatabaseURL) != "" {
		return c.MigrateDatabaseURL
	}
	return c.DatabaseURL
}

// LinkSecrets is OWLETLY_LINK_SECRET followed by OWLETLY_LINK_SECRET_PREVIOUS: the secrets a signed link is verified
// with, current first (BUG-0479). Links are signed with LinkSecret only.
func (c Config) LinkSecrets() []string {
	return append([]string{c.LinkSecret}, c.LinkSecretPrevious...)
}

// OperatorMFARequiredNow reports whether platform operators need a two-step session (OWLETLY_OPERATOR_MFA=required).
func (c Config) OperatorMFARequiredNow() bool { return c.OperatorMFA == OperatorMFARequired }

// ConsoleGated reports whether app.<domain> sits behind the edge sign-in gate (OWLETLY_GATE_CONSOLE=on).
func (c Config) ConsoleGated() bool { return c.GateConsole == GateConsoleOn }

// AlphaSimulator reports the internal alpha on the production system: OWLETLY_ENV=prod, simulator mode, OWLETLY_ALPHA=1.
func (c Config) AlphaSimulator() bool { return c.Env == EnvProd && c.Simulated() && c.Alpha }

// Disposable reports a deployment that can never be the internet-facing one, where the development and test levers
// may run: the ops actions' as_of time travel (payments.expire_attempts, shield.expire_advances, billing.run_dunning),
// `owletly dev prune-e2e`, and the E2E suite (which refuses any other OWLETLY_ENV=prod stack). It is OWLETLY_ENV dev
// or test, or a production configuration in simulator mode whose public origins (OWLETLY_PUBLIC_BASE_URL and, when
// set, OWLETLY_PUBLIC_API_URL) are all on a reserved test domain (RFC 6761 .test, RFC 2606 .example / .invalid): the
// workstation rehearsal and the E2E copy of the production stack (owletly.test, kb/runbooks/deploy.md §7). Such a
// domain never resolves on the internet, so the alpha on owletly.com — and anything in live mode — is never
// disposable (added 2026-12-07).
func (c Config) Disposable() bool {
	if c.Env == EnvDev || c.Env == EnvTest {
		return true
	}
	if !c.Simulated() {
		return false
	}
	for i, raw := range []string{c.PublicBaseURL, c.PublicAPIURL} {
		if raw == "" && i > 0 {
			continue // the API origin defaults to the public base URL in prod
		}
		u, err := url.Parse(raw)
		if err != nil || !reservedTestDomain(u.Hostname()) {
			return false
		}
	}
	return true
}

// reservedTestDomain reports a host under a top-level domain reserved for testing, which never resolves publicly.
func reservedTestDomain(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	for _, tld := range []string{".test", ".example", ".invalid"} {
		if strings.HasSuffix(h, tld) {
			return true
		}
	}
	return false
}

// DefaultSimStateDir is where the dev simulator keeps its state when OWLETLY_SIM_STATE_DIR is not set.
const DefaultSimStateDir = "tmp/commerce-sim"

// PublicBase is the public origin of a module's links (no trailing slash): the workspace's own setting when it has
// one, else OWLETLY_PUBLIC_BASE_URL.
func (c Config) PublicBase(setting string) string {
	if b := strings.TrimRight(strings.TrimSpace(setting), "/"); b != "" {
		return b
	}
	return strings.TrimRight(strings.TrimSpace(c.PublicBaseURL), "/")
}

// DeriveHost is the origin of one of Owletly's consoles next to base: the first label of base's host (pay, api, app or
// ops; none for a bare domain) swapped for label ("app" → https://app.<domain>, the port kept). A local base
// (localhost, *.localhost, a loopback address), an IP address, a host without a dot or an unparsable base gives
// fallback. It is the fallback of ConsoleBaseURL and OpsBaseURL only: OWLETLY_CONSOLE_URL and OWLETLY_OPS_URL name
// the consoles (WEB-4, EDGE-3).
func DeriveHost(base, label, fallback string) string {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Host == "" {
		return fallback
	}
	host := u.Hostname()
	if isLocalHost(host) || !strings.Contains(host, ".") {
		return fallback
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return fallback // no label to swap on an address
	}
	if first, rest, ok := strings.Cut(host, "."); ok && (first == "pay" || first == "api" || first == "app" || first == "ops") {
		host = rest
	}
	host = label + "." + host
	if p := u.Port(); p != "" {
		host = net.JoinHostPort(host, p)
	}
	return u.Scheme + "://" + host
}

// APIBaseURL is the public origin of owletly-core's API (no trailing slash): OWLETLY_PUBLIC_API_URL, else in dev and
// test http://localhost:<port of OWLETLY_HTTP_ADDR>, else OWLETLY_PUBLIC_BASE_URL (only a configuration that skipped
// Validate: a production start requires OWLETLY_PUBLIC_API_URL, EDGE-8).
func (c Config) APIBaseURL() string {
	if c.PublicAPIURL != "" {
		return c.PublicAPIURL
	}
	if c.Env == EnvDev || c.Env == EnvTest {
		if _, port, err := net.SplitHostPort(strings.TrimSpace(c.HTTPAddr)); err == nil && port != "" {
			return "http://localhost:" + port
		}
	}
	return c.PublicBaseURL
}

// DevConsoleURL is the merchant console's origin in development (apps/console's Vite dev server).
const DevConsoleURL = "http://localhost:5173"

// DevOpsURL is the ops console's origin in development (apps/ops's Vite dev server).
const DevOpsURL = "http://localhost:5174"

// ConsoleBaseURL is the public origin of the merchant console (no trailing slash), for every link that sends a
// merchant back into it (WEB-4, EDGE-3): OWLETLY_CONSOLE_URL, else (prod) the first OWLETLY_CORS_CREDENTIAL_ORIGINS
// entry, else app.<domain> derived from OWLETLY_PUBLIC_BASE_URL (DeriveHost: https://pay.<domain> →
// https://app.<domain>, the port kept), else the dev console when that base is local. The modules' own console settings (notify console_url, connect console_url, payments connect_return_url,
// billing console_billing_url, identity oauth consent_url) are overrides of it; unset, they use it (BUG-0464).
func (c Config) ConsoleBaseURL() string {
	if c.ConsoleURL != "" {
		return strings.TrimRight(c.ConsoleURL, "/")
	}
	if o := c.credentialConsole(); o != "" {
		return o
	}
	return DeriveHost(c.PublicBaseURL, "app", DevConsoleURL)
}

// credentialConsole is the first entry of OWLETLY_CORS_CREDENTIAL_ORIGINS with OWLETLY_ENV=prod ("" otherwise): only
// the merchant console gets credentialed CORS, so an operator who named it there named the console's origin, a
// better guess than a label of the checkout's host (the knowledge identity's consent redirect kept before WEB-4). In
// prod the list is always the operator's own (FromLookup drops the dev default there); outside prod it is not used,
// so the dev console default never replaces a derived app.<domain>. An entry that is not a public origin (local, with
// a path, unparsable; Validate refuses most of them anyway) is skipped.
func (c Config) credentialConsole() string {
	if c.Env != EnvProd {
		return ""
	}
	for _, o := range c.CORSCredentialOrigins {
		o = strings.TrimRight(strings.TrimSpace(o), "/")
		u, err := url.Parse(o)
		if err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.Path == "" && u.RawQuery == "" &&
			u.Fragment == "" && u.User == nil && !isLocalHost(u.Hostname()) {
			return o
		}
	}
	return ""
}

// OpsBaseURL is the public origin of the ops console (no trailing slash): OWLETLY_OPS_URL, else ops.<domain> derived
// from OWLETLY_PUBLIC_BASE_URL like ConsoleBaseURL, else the dev ops console.
func (c Config) OpsBaseURL() string {
	if c.OpsURL != "" {
		return strings.TrimRight(c.OpsURL, "/")
	}
	return DeriveHost(c.PublicBaseURL, "ops", DevOpsURL)
}

// URLWarnings are the start-up warnings about the public URLs (owletly-core logs each): with OWLETLY_ENV=prod, a
// console origin guessed because OWLETLY_CONSOLE_URL or OWLETLY_OPS_URL is unset (from the credentialed CORS list or
// the checkout's host). A wrong guess sends every e-mailed link, autopilot approval and provider return to a host
// that does not exist (WEB-4). None outside prod.
func (c Config) URLWarnings() []string {
	if c.Env != EnvProd {
		return nil
	}
	var out []string
	if c.ConsoleURL == "" {
		from := "OWLETLY_PUBLIC_BASE_URL"
		if c.credentialConsole() != "" {
			from = "the first entry of OWLETLY_CORS_CREDENTIAL_ORIGINS"
		}
		out = append(out, fmt.Sprintf("OWLETLY_CONSOLE_URL is not set: links into the merchant console use %s, derived from "+
			"%s; set it to the console's origin", c.ConsoleBaseURL(), from))
	}
	if c.OpsURL == "" {
		out = append(out, fmt.Sprintf("OWLETLY_OPS_URL is not set: links into the ops console use %s, derived from "+
			"OWLETLY_PUBLIC_BASE_URL; set it to the ops console's origin", c.OpsBaseURL()))
	}
	return out
}

// StaleConsoleURL reports whether raw, a module's own console setting an operator set (notify console_url, connect
// console_url, payments connect_return_url, billing console_billing_url, identity oauth consent_url), names another
// origin than OWLETLY_CONSOLE_URL. Such a setting wins over the deployment's console, so after the console moved it
// keeps sending owners to the old host; the modules' health reports it (stale_console_urls). Never without
// OWLETLY_CONSOLE_URL: a setting that corrects a derived guess is the operator's fix, not a leftover.
func (c Config) StaleConsoleURL(raw string) bool {
	return c.ConsoleURL != "" && otherOrigin(raw, c.ConsoleURL)
}

// StaleOpsURL is StaleConsoleURL for the ops console (notify ops_url against OWLETLY_OPS_URL).
func (c Config) StaleOpsURL(raw string) bool {
	return c.OpsURL != "" && otherOrigin(raw, c.OpsURL)
}

// otherOrigin reports whether the absolute URL raw is on another origin than origin (scheme and host compare without
// case, as origins do). An empty or relative raw is on none.
func otherOrigin(raw, origin string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	return !strings.EqualFold(u.Scheme+"://"+u.Host, strings.TrimRight(strings.TrimSpace(origin), "/"))
}

// UnreachableURL reports whether a public link built on raw reaches no one: a production deployment (OWLETLY_ENV=prod,
// not Disposable) whose raw names this machine (localhost, a loopback address). Only an operator's explicit setting can
// do that since the modules derive unset URLs from the deployment (APIBaseURL, ConsoleBaseURL; BUG-0464), so the
// payments and billing health report such a setting.
func (c Config) UnreachableURL(raw string) bool {
	if !c.IsProd() || c.Disposable() {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && u.Host != "" && isLocalHost(u.Hostname())
}

// IsProd reports OWLETLY_ENV=prod.
func (c Config) IsProd() bool { return c.Env == EnvProd }

// IsDev reports OWLETLY_ENV=dev.
func (c Config) IsDev() bool { return c.Env == EnvDev }

// Simulated reports whether integrations run against simulators.
func (c Config) Simulated() bool { return c.IntegrationsMode != ModeLive }

// DevExceptions reports whether development-only relaxations may apply: OWLETLY_ENV dev or test AND the simulator.
// Simulator mode alone is not enough: staging runs OWLETLY_ENV=prod with the simulator (D-026) and is reachable from
// the internet, so it must keep the SSRF guard (outbound webhooks to private addresses) and must not accept the
// simulated Meta app's public secret (2026-12-05 review).
func (c Config) DevExceptions() bool { return (c.Env == EnvDev || c.Env == EnvTest) && c.Simulated() }
