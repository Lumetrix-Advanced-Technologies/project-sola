package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/keyring"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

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
