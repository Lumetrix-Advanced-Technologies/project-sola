// Package config loads and validates owletly-core configuration from OWLETLY_*
// environment variables (contract §3). Every variable is documented in the
// repository-root .env.example.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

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
)

// Config is the fully parsed configuration.
type Config struct {
	Env               string        // OWLETLY_ENV: dev | test | prod
	HTTPAddr          string        // OWLETLY_HTTP_ADDR (default :8080)
	DatabaseURL       string        // OWLETLY_DATABASE_URL (connects as owner; runtime does SET ROLE owletly_app)
	TestDatabaseURL   string        // OWLETLY_TEST_DATABASE_URL (admin URL for throw-away test DBs)
	NATSURL           string        // OWLETLY_NATS_URL (empty = in-process event bus)
	RedisURL          string        // OWLETLY_REDIS_URL (empty = in-memory cache)
	JWTSecret         string        // OWLETLY_JWT_SECRET (HS256)
	PIIPepper         string        // OWLETLY_PII_PEPPER (HMAC key for phone hashing)
	LinkSecret        string        // OWLETLY_LINK_SECRET (signed public links)
	BrainURL          string        // OWLETLY_BRAIN_URL (empty = local heuristic brain)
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
	// PublicAPIURL is OWLETLY_PUBLIC_API_URL: the public origin of owletly-core's own API (e.g. https://api.owletly.com),
	// announced to external clients such as AI assistants (the MCP endpoint <PublicAPIURL>/mcp). "" = derived:
	// dev/test → http://localhost:<OWLETLY_HTTP_ADDR port>, prod → OWLETLY_PUBLIC_BASE_URL (APIBaseURL).
	PublicAPIURL string
	// SimStateDir is OWLETLY_SIM_STATE_DIR: where the commerce simulator keeps its simulated channels (orders,
	// listings with prices, payouts) across restarts — simulator mode and dev/test only, never live. "" = in memory
	// only; default in dev with the simulator: tmp/commerce-sim (relative to the working directory).
	SimStateDir string
	// CORSCredentialOrigins is OWLETLY_CORS_CREDENTIAL_ORIGINS (comma separated, exact origins; never "*"): the
	// console's origins. Only these get credentialed CORS (Access-Control-Allow-Credentials: true), so a console served
	// from another origin than the API (VITE_OWLETLY_API_URL) can receive connect's consent-binding cookie on Start
	// (connect.md §10, security.md §3.7). They are allowed CORS origins too. Default: the dev console.
	CORSCredentialOrigins []string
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
	str("OWLETLY_DATABASE_URL", &c.DatabaseURL)
	str("OWLETLY_TEST_DATABASE_URL", &c.TestDatabaseURL)
	str("OWLETLY_NATS_URL", &c.NATSURL)
	str("OWLETLY_REDIS_URL", &c.RedisURL)
	str("OWLETLY_JWT_SECRET", &c.JWTSecret)
	str("OWLETLY_PII_PEPPER", &c.PIIPepper)
	str("OWLETLY_LINK_SECRET", &c.LinkSecret)
	str("OWLETLY_BRAIN_URL", &c.BrainURL)
	str("OWLETLY_KB_DIR", &c.KBDir)
	str("OWLETLY_PUBLIC_BASE_URL", &c.PublicBaseURL)
	str("OWLETLY_PUBLIC_API_URL", &c.PublicAPIURL)
	simDirSet := false
	if v, ok := lookup("OWLETLY_SIM_STATE_DIR"); ok {
		c.SimStateDir, simDirSet = strings.TrimSpace(v), true
	}
	str("OWLETLY_INTEGRATIONS_MODE", &c.IntegrationsMode)
	str("OWLETLY_SEED_PASSWORD", &c.SeedPassword)
	str("OWLETLY_LOG_LEVEL", &c.LogLevel)
	str("OWLETLY_LOG_FORMAT", &c.LogFormat)
	str("OWLETLY_VAULT_KEY", &c.VaultKey)
	if v, ok := lookup("OWLETLY_VAULT_OLD_KEYS"); ok {
		c.VaultOldKeys = splitList(v)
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
	var errs []error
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
	c.Env = strings.ToLower(c.Env)
	c.IntegrationsMode = strings.ToLower(c.IntegrationsMode)
	c.PublicBaseURL = strings.TrimRight(c.PublicBaseURL, "/")
	c.PublicAPIURL = strings.TrimRight(c.PublicAPIURL, "/")
	c.BrainURL = strings.TrimRight(c.BrainURL, "/")
	if !simDirSet && c.Env == EnvDev && c.IntegrationsMode == ModeSimulator {
		c.SimStateDir = DefaultSimStateDir
	}
	if c.IntegrationsMode == ModeLive || c.Env == EnvProd {
		c.SimStateDir = "" // never outside dev/test simulator mode
	}
	if !credSet && c.Env == EnvProd {
		c.CORSCredentialOrigins = nil // the dev console default never applies in prod: name the console's origin
	}
	if err := c.Validate(); err != nil {
		errs = append(errs, err)
	}
	return c, errors.Join(errs...)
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
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("OWLETLY_DATABASE_URL is required"))
	}
	if c.PublicAPIURL != "" {
		if u, err := url.Parse(c.PublicAPIURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" {
			errs = append(errs, fmt.Errorf("OWLETLY_PUBLIC_API_URL must be an absolute http(s) origin, got %q", c.PublicAPIURL))
		} else if c.Env == EnvProd && u.Scheme != "https" {
			errs = append(errs, errors.New("OWLETLY_PUBLIC_API_URL must be https with OWLETLY_ENV=prod"))
		}
	}
	if c.HTTPAddr == "" {
		errs = append(errs, errors.New("OWLETLY_HTTP_ADDR is required"))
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
	for name, v := range map[string]string{"OWLETLY_JWT_SECRET": c.JWTSecret, "OWLETLY_PII_PEPPER": c.PIIPepper, "OWLETLY_LINK_SECRET": c.LinkSecret} {
		if len(v) < 32 {
			errs = append(errs, fmt.Errorf("%s must be at least 32 characters", name))
		}
	}
	if _, err := vault.New(c.VaultKey, c.VaultOldKeys...); err != nil {
		// never echo the key: only the parse problem
		errs = append(errs, fmt.Errorf("OWLETLY_VAULT_KEY / OWLETLY_VAULT_OLD_KEYS: %w", err))
	}
	if c.Env == EnvProd {
		if strings.TrimSpace(c.VaultKey) == "" || vault.IsDevKey(c.VaultKey) {
			errs = append(errs, errors.New("refusing a missing or dev OWLETLY_VAULT_KEY with OWLETLY_ENV=prod"))
		}
		if c.JWTSecret == DevJWTSecret || c.PIIPepper == DevPIIPepper || c.LinkSecret == DevLinkSecret {
			errs = append(errs, errors.New("refusing dev secrets with OWLETLY_ENV=prod"))
		}
		for _, o := range c.CORSOrigins {
			if o == "*" {
				errs = append(errs, errors.New("OWLETLY_CORS_ORIGINS=* is not allowed in prod"))
			}
		}
	}
	return errors.Join(errs...)
}

// DefaultSimStateDir is where the dev simulator keeps its state when OWLETLY_SIM_STATE_DIR is not set.
const DefaultSimStateDir = "tmp/commerce-sim"

// APIBaseURL is the public origin of owletly-core's API (no trailing slash): OWLETLY_PUBLIC_API_URL, else in dev and
// test http://localhost:<port of OWLETLY_HTTP_ADDR>, else OWLETLY_PUBLIC_BASE_URL.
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
