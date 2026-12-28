package config

import (
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"strings"
	"testing"
	"time"
)

func lookup(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestDefaultsAreValidDev(t *testing.T) {
	c, err := FromLookup(lookup(nil))
	must.NoErr(t, err)
	if !c.IsDev() || !c.Simulated() || c.HTTPAddr != ":8080" || c.NATSURL != "" {
		t.Fatalf("defaults %+v", c)
	}
}

func TestParsing(t *testing.T) {
	c, err := FromLookup(lookup(map[string]string{
		"OWLETLY_ENV": "TEST", "OWLETLY_CORS_ORIGINS": " http://a.test , http://b.test ,", "OWLETLY_WORKER_CONCURRENCY": "3",
		"OWLETLY_SHUTDOWN_TIMEOUT": "5s", "OWLETLY_PUBLIC_BASE_URL": "https://pay.owletly.test/", "OWLETLY_INTEGRATIONS_MODE": "LIVE",
	}))
	must.NoErr(t, err)
	if c.Env != EnvTest || len(c.CORSOrigins) != 2 || c.CORSOrigins[1] != "http://b.test" || c.WorkerConcurrency != 3 ||
		c.ShutdownTimeout != 5*time.Second || c.PublicBaseURL != "https://pay.owletly.test" || c.Simulated() {
		t.Fatalf("%+v", c)
	}
}

func TestValidationErrors(t *testing.T) {
	cases := map[string]map[string]string{
		"OWLETLY_ENV":                {"OWLETLY_ENV": "staging"},
		"OWLETLY_INTEGRATIONS_MODE":  {"OWLETLY_INTEGRATIONS_MODE": "mock"},
		"OWLETLY_JWT_SECRET":         {"OWLETLY_JWT_SECRET": "short"},
		"OWLETLY_WORKER_CONCURRENCY": {"OWLETLY_WORKER_CONCURRENCY": "zero"},
		"refusing dev secrets":       {"OWLETLY_ENV": "prod"},
		"not allowed in prod": {"OWLETLY_ENV": "prod", "OWLETLY_CORS_ORIGINS": "*", "OWLETLY_JWT_SECRET": strings.Repeat("j", 40),
			"OWLETLY_PII_PEPPER": strings.Repeat("p", 40), "OWLETLY_LINK_SECRET": strings.Repeat("l", 40)},
	}
	for want, env := range cases {
		_, err := FromLookup(lookup(env))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: err = %v, want mention of %q", env, err, want)
		}
	}
}

func TestVaultKey(t *testing.T) {
	good := "ops1:" + "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // 32 bytes
	prod := prodEnv()
	delete(prod, "OWLETLY_VAULT_KEY")
	// prod without a vault key (dev default) is refused, and so is the dev key set explicitly or emptied
	for _, v := range []*string{nil, ptr("ZGV2LW9ubHktaW5zZWN1cmUtdmF1bHQta2V5LTAwMDA="), ptr("")} {
		env := map[string]string{}
		for k, x := range prod {
			env[k] = x
		}
		if v != nil {
			env["OWLETLY_VAULT_KEY"] = *v
		}
		if _, err := FromLookup(lookup(env)); err == nil || !strings.Contains(err.Error(), "OWLETLY_VAULT_KEY") {
			t.Fatalf("prod vault key %v: err = %v", v, err)
		}
	}
	prod["OWLETLY_VAULT_KEY"] = good
	prod["OWLETLY_VAULT_OLD_KEYS"] = " old1:" + "YWJjZGVmMDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODk=" + " ,"
	c, err := FromLookup(lookup(prod))
	if err != nil || c.VaultKey != good || len(c.VaultOldKeys) != 1 {
		t.Fatalf("%+v %v", c.VaultOldKeys, err)
	}
	// malformed keys are refused in every environment, without echoing the value
	_, err = FromLookup(lookup(map[string]string{"OWLETLY_VAULT_KEY": "c2hvcnQ="}))
	if err == nil || !strings.Contains(err.Error(), "32 bytes") || strings.Contains(err.Error(), "c2hvcnQ") {
		t.Fatalf("short key: %v", err)
	}
	// dev default works
	if c, err := FromLookup(lookup(nil)); err != nil || c.VaultKey == "" {
		t.Fatalf("dev default: %v", err)
	}
}

func ptr(s string) *string { return &s }

func TestPublicAPIURLAndSimStateDir(t *testing.T) {
	env := func(kv ...string) func(string) (string, bool) {
		m := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
	}
	c, err := FromLookup(env())
	if err != nil || c.APIBaseURL() != "http://localhost:8080" || c.SimStateDir != DefaultSimStateDir {
		t.Fatalf("dev defaults %q %q %v", c.APIBaseURL(), c.SimStateDir, err)
	}
	c, err = FromLookup(env("OWLETLY_PUBLIC_API_URL", "https://api.owletly.test/", "OWLETLY_SIM_STATE_DIR", ""))
	if err != nil || c.APIBaseURL() != "https://api.owletly.test" || c.SimStateDir != "" {
		t.Fatalf("explicit %q %q %v", c.APIBaseURL(), c.SimStateDir, err)
	}
	if _, err := FromLookup(env("OWLETLY_PUBLIC_API_URL", "api.owletly.test")); err == nil {
		t.Fatal("a relative public API URL was accepted")
	}
	c, _ = FromLookup(env("OWLETLY_INTEGRATIONS_MODE", "live", "OWLETLY_SIM_STATE_DIR", "/tmp/x"))
	if c.SimStateDir != "" {
		t.Fatal("simulator state in live mode")
	}
	c, _ = FromLookup(env("OWLETLY_ENV", "test"))
	if c.SimStateDir != "" || c.APIBaseURL() != "http://localhost:8080" {
		t.Fatalf("test env %q %q", c.SimStateDir, c.APIBaseURL())
	}
}

// 2026-12-05 review: development relaxations (SSRF exception for outbound webhooks, the simulated Meta app's public
// secret) follow the environment, not the integrations mode: staging runs OWLETLY_ENV=prod with the simulator.
func TestDevExceptionsNeedDevOrTest(t *testing.T) {
	for _, c := range []struct {
		env, mode string
		want      bool
	}{
		{EnvDev, ModeSimulator, true},
		{EnvTest, ModeSimulator, true},
		{EnvProd, ModeSimulator, false},
		{EnvDev, ModeLive, false},
		{EnvProd, ModeLive, false},
	} {
		cfg := Default()
		cfg.Env, cfg.IntegrationsMode = c.env, c.mode
		if got := cfg.DevExceptions(); got != c.want {
			t.Errorf("DevExceptions(env=%s, mode=%s) = %v, want %v", c.env, c.mode, got, c.want)
		}
	}
}

// OWLETLY_CORS_CREDENTIAL_ORIGINS (2026-12-05): exact console origins for credentialed CORS; never "*", https in prod.
func TestCORSCredentialOrigins(t *testing.T) {
	c, err := FromLookup(lookup(nil))
	if err != nil || len(c.CORSCredentialOrigins) != 1 || c.CORSCredentialOrigins[0] != "http://localhost:5173" {
		t.Fatalf("default credential origins %v %v", c.CORSCredentialOrigins, err)
	}
	c, err = FromLookup(lookup(map[string]string{"OWLETLY_CORS_CREDENTIAL_ORIGINS": " https://app.owletly.test/ , http://localhost:5173"}))
	if err != nil || len(c.CORSCredentialOrigins) != 2 || c.CORSCredentialOrigins[0] != "https://app.owletly.test" {
		t.Fatalf("parsed %v %v", c.CORSCredentialOrigins, err)
	}
	for _, bad := range []string{"*", "app.owletly.test", "https://app.owletly.test/console", "ftp://x.test", "https://u:p@x.test"} {
		if _, err := FromLookup(lookup(map[string]string{"OWLETLY_CORS_CREDENTIAL_ORIGINS": bad})); err == nil ||
			!strings.Contains(err.Error(), "OWLETLY_CORS_CREDENTIAL_ORIGINS") {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
	prod := map[string]string{"OWLETLY_ENV": "prod", "OWLETLY_CORS_CREDENTIAL_ORIGINS": "http://app.owletly.test"}
	if _, err := FromLookup(lookup(prod)); err == nil || !strings.Contains(err.Error(), "must be https") {
		t.Fatalf("http credential origin accepted in prod: %v", err)
	}
}

// In prod the dev console default does not apply: without OWLETLY_CORS_CREDENTIAL_ORIGINS no origin gets credentials.
func TestCORSCredentialOriginsProdDefault(t *testing.T) {
	m := prodEnv()
	m["OWLETLY_ENV"] = "PROD"
	c, err := FromLookup(lookup(m))
	must.NoErr(t, err)
	if len(c.CORSCredentialOrigins) != 0 {
		t.Fatalf("prod default credential origins %v", c.CORSCredentialOrigins)
	}
	m["OWLETLY_CORS_CREDENTIAL_ORIGINS"] = "https://app.owletly.com"
	if c, err = FromLookup(lookup(m)); err != nil || len(c.CORSCredentialOrigins) != 1 {
		t.Fatalf("prod credential origins %v %v", c.CORSCredentialOrigins, err)
	}
}

// prodEnv is a valid production configuration (live mode, no dev default anywhere).
func prodEnv() map[string]string {
	return map[string]string{"OWLETLY_ENV": "prod", "OWLETLY_INTEGRATIONS_MODE": "live",
		"OWLETLY_JWT_SECRET": strings.Repeat("j", 40), "OWLETLY_PII_PEPPER": strings.Repeat("p", 40),
		"OWLETLY_LINK_SECRET": strings.Repeat("l", 40), "OWLETLY_VAULT_KEY": "k1:YWJjZGVmMDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODk=",
		"OWLETLY_DATABASE_URL":    "postgres://owletly_app_login:s3cret@db.internal:5432/owletly?sslmode=require",
		"OWLETLY_PUBLIC_BASE_URL": "https://pay.owletly.com", "OWLETLY_PUBLIC_API_URL": "https://api.owletly.com",
		"OWLETLY_CORS_ORIGINS": "https://app.owletly.com,https://ops.owletly.com",
	}
}

func with(m map[string]string, kv ...string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = kv[i+1]
	}
	return out
}

func without(m map[string]string, keys ...string) map[string]string {
	out := with(m)
	for _, k := range keys {
		delete(out, k)
	}
	return out
}

// A-01 option 2 (founders, 2026-12-07): the alpha runs on the production system in simulator mode. Prod accepts the
// simulator only with the explicit OWLETLY_ALPHA=1 acknowledgement, and the acknowledgement refuses live mode.
func TestProdSimulatorNeedsTheAlphaAcknowledgement(t *testing.T) {
	if _, err := FromLookup(lookup(prodEnv())); err != nil {
		t.Fatalf("a valid live prod configuration was refused: %v", err)
	}
	sim := with(prodEnv(), "OWLETLY_INTEGRATIONS_MODE", "simulator")
	if _, err := FromLookup(lookup(sim)); err == nil || !strings.Contains(err.Error(), "OWLETLY_ALPHA=1") {
		t.Fatalf("prod + simulator without the acknowledgement: %v", err)
	}
	// the default mode is the simulator: the same refusal when the mode is left out
	if _, err := FromLookup(lookup(without(prodEnv(), "OWLETLY_INTEGRATIONS_MODE"))); err == nil || !strings.Contains(err.Error(), "OWLETLY_ALPHA=1") {
		t.Fatalf("prod with the default (simulator) mode: %v", err)
	}
	c, err := FromLookup(lookup(with(sim, "OWLETLY_ALPHA", "1")))
	if err != nil || !c.Alpha || !c.AlphaSimulator() || !c.Simulated() || c.DevExceptions() {
		t.Fatalf("alpha on prod: %+v %v", c, err)
	}
	if _, err := FromLookup(lookup(with(prodEnv(), "OWLETLY_ALPHA", "true"))); err == nil || !strings.Contains(err.Error(), "alpha graduate") {
		t.Fatalf("alpha acknowledgement with live mode: %v", err)
	}
	if _, err := FromLookup(lookup(with(sim, "OWLETLY_ALPHA", "maybe"))); err == nil || !strings.Contains(err.Error(), "OWLETLY_ALPHA") {
		t.Fatalf("unparseable acknowledgement: %v", err)
	}
	// dev keeps working without it
	if c, err := FromLookup(lookup(nil)); err != nil || c.Alpha || c.AlphaSimulator() {
		t.Fatalf("dev: %+v %v", c, err)
	}
}

// The alpha acknowledgement never relaxes the secrets: every dev default is refused on prod + simulator too.
func TestAlphaRefusesEveryDevDefault(t *testing.T) {
	alpha := with(prodEnv(), "OWLETLY_INTEGRATIONS_MODE", "simulator", "OWLETLY_ALPHA", "1")
	_, err := FromLookup(lookup(alpha))
	must.NoErr(t, err, "valid alpha configuration refused")
	cases := map[string]map[string]string{
		"OWLETLY_JWT_SECRET":        with(alpha, "OWLETLY_JWT_SECRET", DevJWTSecret),
		"OWLETLY_PII_PEPPER":        with(alpha, "OWLETLY_PII_PEPPER", DevPIIPepper),
		"OWLETLY_LINK_SECRET":       with(alpha, "OWLETLY_LINK_SECRET", DevLinkSecret),
		"dev-only prefix":           with(alpha, "OWLETLY_JWT_SECRET", "dev-only-but-a-different-secret-0000000"),
		"three different secrets":   with(alpha, "OWLETLY_PII_PEPPER", strings.Repeat("j", 40)),
		"OWLETLY_VAULT_KEY":         without(alpha, "OWLETLY_VAULT_KEY"),
		"OWLETLY_SEED_PASSWORD":     with(alpha, "OWLETLY_SEED_PASSWORD", DevSeedPassword),
		"OWLETLY_DATABASE_URL":      without(alpha, "OWLETLY_DATABASE_URL"),
		"MIGRATE_DATABASE_URL":      with(alpha, "OWLETLY_MIGRATE_DATABASE_URL", DevDatabaseURL),
		"OWLETLY_PUBLIC_BASE_URL":   without(alpha, "OWLETLY_PUBLIC_BASE_URL"),
		"https origin":              with(alpha, "OWLETLY_PUBLIC_BASE_URL", "http://pay.owletly.com"),
		"OWLETLY_CORS_ORIGINS":      without(alpha, "OWLETLY_CORS_ORIGINS"),
		"OWLETLY_OPS_ALLOWED_CIDRS": with(alpha, "OWLETLY_OPERATOR_MFA", "optional"),
	}
	for name, env := range cases {
		dev := name
		if dev == "dev-only prefix" {
			dev = "OWLETLY_JWT_SECRET"
		}
		if dev == "MIGRATE_DATABASE_URL" {
			dev = "OWLETLY_MIGRATE_DATABASE_URL"
		}
		if _, err := FromLookup(lookup(env)); err == nil || !strings.Contains(err.Error(), dev) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// a dev seed password that was never set is dropped in prod, not refused
	if c, err := FromLookup(lookup(alpha)); err != nil || c.SeedPassword != "" {
		t.Fatalf("seed password in prod: %q %v", c.SeedPassword, err)
	}
}

// Operators' two-step login (A-13): required by default in prod, optional elsewhere; optional in prod only behind an
// ops network allow-list.
func TestOperatorMFAAndOpsNetwork(t *testing.T) {
	c, err := FromLookup(lookup(prodEnv()))
	if err != nil || !c.OperatorMFARequiredNow() || c.OpsMaxAdmins != 3 {
		t.Fatalf("prod default: %+v %v", c, err)
	}
	if c, err := FromLookup(lookup(nil)); err != nil || c.OperatorMFARequiredNow() {
		t.Fatalf("dev default: %v %v", c.OperatorMFA, err)
	}
	if c, err := FromLookup(lookup(map[string]string{"OWLETLY_OPERATOR_MFA": "REQUIRED"})); err != nil || !c.OperatorMFARequiredNow() {
		t.Fatalf("dev required: %v %v", c.OperatorMFA, err)
	}
	if _, err := FromLookup(lookup(map[string]string{"OWLETLY_OPERATOR_MFA": "sometimes"})); err == nil {
		t.Fatal("bad OWLETLY_OPERATOR_MFA accepted")
	}
	c, err = FromLookup(lookup(with(prodEnv(), "OWLETLY_OPERATOR_MFA", "optional", "OWLETLY_OPS_ALLOWED_CIDRS", "203.0.113.0/24, 198.51.100.7")))
	if err != nil || c.OperatorMFARequiredNow() || len(c.OpsAllowedCIDRs) != 2 || c.OpsAllowedCIDRs[1].Bits() != 32 {
		t.Fatalf("optional behind an allow-list: %+v %v", c.OpsAllowedCIDRs, err)
	}
	if _, err := FromLookup(lookup(map[string]string{"OWLETLY_OPS_ALLOWED_CIDRS": "office"})); err == nil {
		t.Fatal("bad CIDR accepted")
	}
	if _, err := FromLookup(lookup(map[string]string{"OWLETLY_OPS_MAX_ADMINS": "0"})); err == nil {
		t.Fatal("OWLETLY_OPS_MAX_ADMINS=0 accepted")
	}
}

// E3 / E5: OWLETLY_GATE_CONSOLE is the edge switch Caddy reads; core parses the same value. Default on; off is refused
// while the alpha acknowledgement is set in prod (the alpha admits allow-listed testers only, A-14).
func TestGateConsole(t *testing.T) {
	c, err := FromLookup(lookup(nil))
	if err != nil || !c.ConsoleGated() {
		t.Fatalf("default: %q %v", c.GateConsole, err)
	}
	if c, err := FromLookup(lookup(map[string]string{"OWLETLY_GATE_CONSOLE": " OFF "})); err != nil || c.ConsoleGated() {
		t.Fatalf("dev off: %q %v", c.GateConsole, err)
	}
	if _, err := FromLookup(lookup(map[string]string{"OWLETLY_GATE_CONSOLE": "yes"})); err == nil || !strings.Contains(err.Error(), "OWLETLY_GATE_CONSOLE must be on|off") {
		t.Fatalf("bad value accepted: %v", err)
	}
	// the alpha (prod, simulator, OWLETLY_ALPHA=1) must keep the gate on
	alpha := with(prodEnv(), "OWLETLY_INTEGRATIONS_MODE", "simulator", "OWLETLY_ALPHA", "1")
	if _, err := FromLookup(lookup(with(alpha, "OWLETLY_GATE_CONSOLE", "off"))); err == nil || !strings.Contains(err.Error(), "OWLETLY_ALPHA set") {
		t.Fatalf("alpha with the console ungated accepted: %v", err)
	}
	if c, err := FromLookup(lookup(with(alpha, "OWLETLY_GATE_CONSOLE", "on"))); err != nil || !c.ConsoleGated() {
		t.Fatalf("alpha gated: %q %v", c.GateConsole, err)
	}
	// graduated (live mode, OWLETLY_ALPHA unset): off is the public beta
	if c, err := FromLookup(lookup(with(prodEnv(), "OWLETLY_GATE_CONSOLE", "off"))); err != nil || c.ConsoleGated() {
		t.Fatalf("public beta ungated: %q %v", c.GateConsole, err)
	}
}

// BUG-0015: in prod the runtime URL is a non-owner login role, so migrations use their own owner URL.
func TestMigrateURL(t *testing.T) {
	c, _ := FromLookup(lookup(nil))
	if c.MigrateURL() != c.DatabaseURL || c.DatabaseURL != DevDatabaseURL {
		t.Fatalf("dev migrate URL %q", c.MigrateURL())
	}
	owner := "postgres://owletly_owner:x@db.internal:5432/owletly"
	c, err := FromLookup(lookup(with(prodEnv(), "OWLETLY_MIGRATE_DATABASE_URL", owner)))
	if err != nil || c.MigrateURL() != owner || c.DatabaseURL == owner {
		t.Fatalf("prod migrate URL %q %v", c.MigrateURL(), err)
	}
}

// BUG-0094: OWLETLY_MIGRATE_STRICT turns checksum drift into a migrate error; off by default.
func TestMigrateStrict(t *testing.T) {
	if c, err := FromLookup(lookup(nil)); err != nil || c.MigrateStrict {
		t.Fatalf("default strict %v %v", c.MigrateStrict, err)
	}
	if c, err := FromLookup(lookup(map[string]string{"OWLETLY_MIGRATE_STRICT": "1"})); err != nil || !c.MigrateStrict {
		t.Fatalf("OWLETLY_MIGRATE_STRICT=1: %v %v", c.MigrateStrict, err)
	}
	if _, err := FromLookup(lookup(map[string]string{"OWLETLY_MIGRATE_STRICT": "maybe"})); err == nil {
		t.Fatal("OWLETLY_MIGRATE_STRICT=maybe accepted")
	}
}

// The commerce simulator's state survives restarts on the alpha only when OWLETLY_SIM_STATE_DIR is set explicitly.
func TestAlphaSimStateDir(t *testing.T) {
	alpha := with(prodEnv(), "OWLETLY_INTEGRATIONS_MODE", "simulator", "OWLETLY_ALPHA", "1")
	if c, err := FromLookup(lookup(alpha)); err != nil || c.SimStateDir != "" {
		t.Fatalf("alpha default %q %v", c.SimStateDir, err)
	}
	if c, err := FromLookup(lookup(with(alpha, "OWLETLY_SIM_STATE_DIR", "/var/lib/owletly/sim"))); err != nil || c.SimStateDir != "/var/lib/owletly/sim" {
		t.Fatalf("alpha explicit %q %v", c.SimStateDir, err)
	}
	if c, _ := FromLookup(lookup(with(prodEnv(), "OWLETLY_SIM_STATE_DIR", "/var/lib/owletly/sim"))); c.SimStateDir != "" {
		t.Fatalf("live prod kept simulator state %q", c.SimStateDir)
	}
}

// A disposable deployment (the rehearsal and the E2E copy of the production stack, kb/runbooks/deploy.md §7) may run
// the development and test levers (ops actions' as_of, `owletly dev prune-e2e`, the E2E suite): dev and test always;
// prod only in simulator mode with every public origin on a reserved test domain (RFC 6761 .test, RFC 2606 .example /
// .invalid). The alpha on owletly.com, and anything in live mode, never is.
func TestDisposable(t *testing.T) {
	if c, err := FromLookup(lookup(nil)); err != nil || !c.Disposable() {
		t.Fatalf("dev is disposable: %v", err)
	}
	if c, err := FromLookup(lookup(map[string]string{"OWLETLY_ENV": "test"})); err != nil || !c.Disposable() {
		t.Fatalf("test is disposable: %v", err)
	}
	alpha := with(prodEnv(), "OWLETLY_INTEGRATIONS_MODE", "simulator", "OWLETLY_ALPHA", "1")
	rehearsal := with(alpha, "OWLETLY_PUBLIC_BASE_URL", "https://pay.owletly.test:18443", "OWLETLY_PUBLIC_API_URL", "https://api.owletly.test:18443",
		"OWLETLY_CORS_ORIGINS", "https://app.owletly.test:18443")
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"the alpha on owletly.com", alpha, false},
		{"live production", prodEnv(), false},
		{"the rehearsal on owletly.test", rehearsal, true},
		{"an .example copy", with(alpha, "OWLETLY_PUBLIC_BASE_URL", "https://pay.example", "OWLETLY_PUBLIC_API_URL", "https://api.example"), true},
		{"a look-alike domain", with(alpha, "OWLETLY_PUBLIC_BASE_URL", "https://pay.owletly.test.owletly.com"), false},
		{"a public API origin outside the test domain", with(rehearsal, "OWLETLY_PUBLIC_API_URL", "https://api.owletly.com"), false},
	}
	for _, tc := range cases {
		c, err := FromLookup(lookup(tc.env))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := c.Disposable(); got != tc.want {
			t.Errorf("%s: Disposable() = %v, want %v", tc.name, got, tc.want)
		}
	}
	// live mode on a test domain is still never disposable (Validate refuses nothing here: a live dry run)
	live := with(prodEnv(), "OWLETLY_PUBLIC_BASE_URL", "https://pay.owletly.test")
	if c, err := FromLookup(lookup(live)); err != nil || c.Disposable() {
		t.Fatalf("live mode on a test domain: disposable=%v err=%v", c.Disposable(), err)
	}
}

// EDGE-8, EDGE-13: production names the API's own origin, and the API sits at the root of it (no path), in every
// environment.
func TestPublicAPIURLRequiredInProdAndNoPath(t *testing.T) {
	_, err := FromLookup(lookup(without(prodEnv(), "OWLETLY_PUBLIC_API_URL")))
	if err == nil || !strings.Contains(err.Error(), "OWLETLY_PUBLIC_API_URL is required with OWLETLY_ENV=prod") {
		t.Fatalf("prod without OWLETLY_PUBLIC_API_URL: %v", err)
	}
	must.NoErr(t, func() error { _, err := FromLookup(lookup(prodEnv())); return err }())
	for _, env := range []map[string]string{nil, prodEnv()} {
		for _, bad := range []string{"https://owletly.com/api", "https://api.owletly.com/v1/", "https://api.owletly.com#x", "https://u@api.owletly.com"} {
			_, err := FromLookup(lookup(with(env, "OWLETLY_PUBLIC_API_URL", bad)))
			if err == nil || !strings.Contains(err.Error(), "OWLETLY_PUBLIC_API_URL must be an origin with no path") {
				t.Errorf("env %v: %q accepted: %v", env["OWLETLY_ENV"], bad, err)
			}
		}
	}
	// production: public https only, like every other public origin (the docs promise "https and not local")
	for _, bad := range []string{"http://api.owletly.com", "https://api.localhost", "https://localhost:8443", "https://127.0.0.1", "https://[::1]:8443"} {
		_, err := FromLookup(lookup(with(prodEnv(), "OWLETLY_PUBLIC_API_URL", bad)))
		if err == nil || !strings.Contains(err.Error(), "OWLETLY_PUBLIC_API_URL must be a public https origin with OWLETLY_ENV=prod") {
			t.Errorf("prod OWLETLY_PUBLIC_API_URL=%q accepted: %v", bad, err)
		}
		if _, err := FromLookup(lookup(map[string]string{"OWLETLY_PUBLIC_API_URL": bad})); err != nil {
			t.Errorf("dev OWLETLY_PUBLIC_API_URL=%q refused: %v", bad, err)
		}
	}
	// a trailing slash is no path
	c, err := FromLookup(lookup(with(prodEnv(), "OWLETLY_PUBLIC_API_URL", "https://api.owletly.com/")))
	if err != nil || c.APIBaseURL() != "https://api.owletly.com" {
		t.Fatalf("trailing slash: %q %v", c.APIBaseURL(), err)
	}
}

// WEB-4, EDGE-3: OWLETLY_CONSOLE_URL and OWLETLY_OPS_URL name the consoles; derivation from the checkout's host is the
// fallback only, and production warns about it.
func TestConsoleAndOpsURLs(t *testing.T) {
	c, err := FromLookup(lookup(nil))
	must.NoErr(t, err)
	if c.ConsoleBaseURL() != DevConsoleURL || c.OpsBaseURL() != DevOpsURL || c.URLWarnings() != nil {
		t.Fatalf("dev defaults %q %q %v", c.ConsoleBaseURL(), c.OpsBaseURL(), c.URLWarnings())
	}
	// today's production: unset, derived from pay.<domain>, and warned about
	c, err = FromLookup(lookup(prodEnv()))
	must.NoErr(t, err)
	if c.ConsoleBaseURL() != "https://app.owletly.com" || c.OpsBaseURL() != "https://ops.owletly.com" {
		t.Fatalf("derived %q %q", c.ConsoleBaseURL(), c.OpsBaseURL())
	}
	if w := c.URLWarnings(); len(w) != 2 || !strings.Contains(w[0], "OWLETLY_CONSOLE_URL is not set") || !strings.Contains(w[0], "https://app.owletly.com") ||
		!strings.Contains(w[1], "OWLETLY_OPS_URL is not set") {
		t.Fatalf("warnings %q", w)
	}
	// a console on its own host (a CDN or Vercel domain): set, listed for credentialed CORS, used everywhere
	split := with(prodEnv(), "OWLETLY_CONSOLE_URL", "https://console.example.net/", "OWLETLY_OPS_URL", "https://ops-admin.example.org",
		"OWLETLY_CORS_CREDENTIAL_ORIGINS", "https://console.example.net")
	c, err = FromLookup(lookup(split))
	must.NoErr(t, err)
	if c.ConsoleBaseURL() != "https://console.example.net" || c.OpsBaseURL() != "https://ops-admin.example.org" || c.URLWarnings() != nil {
		t.Fatalf("configured %q %q %v", c.ConsoleBaseURL(), c.OpsBaseURL(), c.URLWarnings())
	}
	// not listed for credentialed CORS: refused (every API call from it would fail CORS)
	_, err = FromLookup(lookup(without(split, "OWLETLY_CORS_CREDENTIAL_ORIGINS")))
	if err == nil || !strings.Contains(err.Error(), `OWLETLY_CONSOLE_URL "https://console.example.net" is not in OWLETLY_CORS_CREDENTIAL_ORIGINS`) {
		t.Fatalf("unlisted console origin: %v", err)
	}
	// the console on the API's own origin needs no CORS at all
	_, err = FromLookup(lookup(with(prodEnv(), "OWLETLY_CONSOLE_URL", "https://api.owletly.com")))
	must.NoErr(t, err)
	for _, name := range []string{"OWLETLY_CONSOLE_URL", "OWLETLY_OPS_URL"} {
		for _, bad := range []string{"app.owletly.com", "https://app.owletly.com/console", "https://app.owletly.com?x=1", "ftp://app.owletly.com"} {
			if _, err := FromLookup(lookup(map[string]string{name: bad})); err == nil || !strings.Contains(err.Error(), name+" must be an origin") {
				t.Errorf("%s=%q accepted: %v", name, bad, err)
			}
		}
		for _, bad := range []string{"http://app.owletly.com", "https://localhost:5173"} {
			m := with(prodEnv(), name, bad, "OWLETLY_CORS_CREDENTIAL_ORIGINS", "https://app.owletly.com")
			if _, err := FromLookup(lookup(m)); err == nil || !strings.Contains(err.Error(), name+" must be a public https origin") {
				t.Errorf("prod %s=%q accepted: %v", name, bad, err)
			}
		}
		// dev takes a local console
		if _, err := FromLookup(lookup(map[string]string{name: "http://localhost:3000"})); err != nil {
			t.Errorf("dev %s: %v", name, err)
		}
	}
}

// Without OWLETLY_CONSOLE_URL, a production server takes the console's origin from the credentialed CORS list before
// guessing a label of the checkout's host (identity's consent redirect knew this before WEB-4). Outside prod the dev
// default list never replaces the derivation.
func TestConsoleFallsBackToTheCredentialOrigin(t *testing.T) {
	shop := with(prodEnv(), "OWLETLY_PUBLIC_BASE_URL", "https://shop.example.net", "OWLETLY_CORS_CREDENTIAL_ORIGINS", " https://console.example.net/ ,https://second.example.net")
	c, err := FromLookup(lookup(shop))
	must.NoErr(t, err)
	if c.ConsoleBaseURL() != "https://console.example.net" {
		t.Fatalf("console %q", c.ConsoleBaseURL())
	}
	if w := c.URLWarnings(); len(w) != 2 || !strings.Contains(w[0], "https://console.example.net") || !strings.Contains(w[0], "OWLETLY_CORS_CREDENTIAL_ORIGINS") {
		t.Fatalf("warnings %q", w)
	}
	// OWLETLY_CONSOLE_URL still wins, and the ops console is never taken from the list
	c, err = FromLookup(lookup(with(shop, "OWLETLY_CONSOLE_URL", "https://second.example.net")))
	must.NoErr(t, err)
	if c.ConsoleBaseURL() != "https://second.example.net" || c.OpsBaseURL() != "https://ops.shop.example.net" {
		t.Fatalf("set %q %q", c.ConsoleBaseURL(), c.OpsBaseURL())
	}
	// a local entry (never a public link) is skipped
	c = Config{Env: EnvProd, PublicBaseURL: "https://pay.owletly.com", CORSCredentialOrigins: []string{"http://localhost:5173", "https://127.0.0.1", "https://x.example.net/path", "*", "https://console.example.net"}}
	if c.ConsoleBaseURL() != "https://console.example.net" {
		t.Fatalf("local entries %q", c.ConsoleBaseURL())
	}
	c.CORSCredentialOrigins = []string{"http://localhost:5173"}
	if c.ConsoleBaseURL() != "https://app.owletly.com" {
		t.Fatalf("only local entries %q", c.ConsoleBaseURL())
	}
	// no credential list: the label guess, as before
	c, err = FromLookup(lookup(without(shop, "OWLETLY_CORS_CREDENTIAL_ORIGINS")))
	must.NoErr(t, err)
	if c.ConsoleBaseURL() != "https://app.shop.example.net" || !strings.Contains(c.URLWarnings()[0], "OWLETLY_PUBLIC_BASE_URL") {
		t.Fatalf("derived %q %q", c.ConsoleBaseURL(), c.URLWarnings())
	}
	// dev: the list (default or set) is not the console's name; the derivation stays
	c, err = FromLookup(lookup(map[string]string{"OWLETLY_PUBLIC_BASE_URL": "https://pay.example.net", "OWLETLY_CORS_CREDENTIAL_ORIGINS": "http://localhost:3000"}))
	must.NoErr(t, err)
	if c.ConsoleBaseURL() != "https://app.example.net" {
		t.Fatalf("dev %q", c.ConsoleBaseURL())
	}
}

// A module's own console setting that names another origin than OWLETLY_CONSOLE_URL (a value set by hand before the
// console moved) is stale; nothing is stale without OWLETLY_CONSOLE_URL, and the ops console has its own check.
func TestStaleConsoleAndOpsURLs(t *testing.T) {
	c := Config{ConsoleURL: "https://console.example.net", OpsURL: "https://ops.example.net"}
	for raw, want := range map[string]bool{
		"https://app.owletly.com/apps":             true,
		"https://app.owletly.com":                  true,
		"http://console.example.net/apps":          true, // another scheme is another origin
		"https://console.example.net:8443/billing": true,
		"https://console.example.net/apps":         false,
		"https://Console.Example.net/":             false, // origins compare without case
		"":                                         false,
		"/payments/providers":                      false,
	} {
		if got := c.StaleConsoleURL(raw); got != want {
			t.Errorf("StaleConsoleURL(%q) = %v, want %v", raw, got, want)
		}
	}
	if !c.StaleOpsURL("https://ops.owletly.com") || c.StaleOpsURL("https://ops.example.net/x") || c.StaleOpsURL("") {
		t.Fatal("StaleOpsURL")
	}
	if (Config{}).StaleConsoleURL("https://app.owletly.com") || (Config{}).StaleOpsURL("https://ops.owletly.com") {
		t.Fatal("stale without OWLETLY_CONSOLE_URL or OWLETLY_OPS_URL")
	}
}

// DeriveHost, the fallback of ConsoleBaseURL and OpsBaseURL: one algorithm for both (it was three, EDGE-3).
func TestDeriveHost(t *testing.T) {
	for _, tc := range []struct{ base, label, want string }{
		{"https://pay.owletly.com", "app", "https://app.owletly.com"},
		{"https://pay.staging.owletly.com:8443", "ops", "https://ops.staging.owletly.com:8443"},
		{" https://api.owletly.com/ ", "app", "https://app.owletly.com"},
		{"https://shop.example.net", "app", "https://app.shop.example.net"},
		{"https://owletly.com", "ops", "https://ops.owletly.com"},
		{"http://localhost:5175", "app", "fb"},
		{"http://checkout.localhost:5175", "app", "fb"},
		{"http://127.0.0.1:5175", "app", "fb"},
		{"http://10.0.0.5:5175", "app", "fb"},
		{"http://[::1]:5175", "app", "fb"},
		{"http://checkout:5175", "app", "fb"},
		{"", "app", "fb"},
	} {
		if got := DeriveHost(tc.base, tc.label, "fb"); got != tc.want {
			t.Errorf("DeriveHost(%q, %q) = %q, want %q", tc.base, tc.label, got, tc.want)
		}
	}
}

// BUG-0464: the console's public origin for links back into it (payments connect_return_url, billing
// console_billing_url left unset): app.<domain> of OWLETLY_PUBLIC_BASE_URL, the dev console when that base is local.
func TestConsoleBaseURL(t *testing.T) {
	for base, want := range map[string]string{
		"http://localhost:5175":          DevConsoleURL,
		"http://127.0.0.1:5175":          DevConsoleURL,
		"http://checkout:5175":           DevConsoleURL,
		"":                               DevConsoleURL,
		"https://pay.owletly.com":        "https://app.owletly.com",
		"https://pay.owletly.test:18443": "https://app.owletly.test:18443",
		"https://api.owletly.com/":       "https://app.owletly.com",
		"https://owletly.com":            "https://app.owletly.com",
	} {
		c := Default()
		c.PublicBaseURL = base
		if got := c.ConsoleBaseURL(); got != want {
			t.Errorf("%q: %q, want %q", base, got, want)
		}
	}
}

// BUG-0464: a link on this machine reaches no one on a production deployment (the alpha on owletly.com); development,
// tests and a disposable rehearsal are exempt.
func TestUnreachableURL(t *testing.T) {
	alpha, err := FromLookup(lookup(with(prodEnv(), "OWLETLY_INTEGRATIONS_MODE", "simulator", "OWLETLY_ALPHA", "1")))
	must.NoErr(t, err)
	rehearsal := alpha
	rehearsal.PublicBaseURL, rehearsal.PublicAPIURL = "https://pay.owletly.test:18443", "https://api.owletly.test:18443"
	for _, tc := range []struct {
		c    Config
		raw  string
		want bool
	}{
		{alpha, "http://localhost:8080", true},
		{alpha, " http://127.0.0.1:5173/billing", true},
		{alpha, "http://[::1]:8080", true},
		{alpha, "http://app.localhost:5173/payments/providers", true},
		{alpha, "https://api.owletly.com", false},
		{alpha, "", false},
		{rehearsal, "http://localhost:8080", false},
		{Default(), "http://localhost:8080", false},
	} {
		if got := tc.c.UnreachableURL(tc.raw); got != tc.want {
			t.Errorf("%s %q: %v, want %v", tc.c.PublicBaseURL, tc.raw, got, tc.want)
		}
	}
}

// OWLETLY_JWT_SECRET as a ring (beta E10, D-1687): "<kid>:<secret>,<old kid>:<old secret>" is accepted and its ids
// are readable; every entry is held to the bar of a secret; a malformed ring is refused without echoing a value.
func TestJWTSecretRing(t *testing.T) {
	env := with(prodEnv(), "OWLETLY_JWT_SECRET", "k2:"+strings.Repeat("n", 40)+",k1:"+strings.Repeat("o", 40))
	c, err := FromLookup(lookup(env))
	must.NoErr(t, err, "ring refused")
	if got := strings.Join(c.JWTKeyIDs(), ","); got != "k2,k1" {
		t.Fatalf("key ids = %s", got)
	}
	if got := strings.Join(FromLookupMust(t, prodEnv()).JWTKeyIDs(), ","); got != "" {
		t.Fatalf("a plain secret has the empty id, got %q", got)
	}
	cases := map[string]map[string]string{
		"entry 2 must be at least 32 characters": with(prodEnv(), "OWLETLY_JWT_SECRET", "k2:"+strings.Repeat("n", 40)+",k1:short"),
		"repeats the id k1":                      with(prodEnv(), "OWLETLY_JWT_SECRET", "k1:"+strings.Repeat("n", 40)+",k1:"+strings.Repeat("o", 40)),
		"is not <kid>:<secret>":                  with(prodEnv(), "OWLETLY_JWT_SECRET", "k2:"+strings.Repeat("n", 40)+",bare"),
		"refusing dev secrets":                   with(prodEnv(), "OWLETLY_JWT_SECRET", "k2:"+strings.Repeat("n", 40)+",k1:"+DevJWTSecret),
		"no ring may repeat a secret":            with(prodEnv(), "OWLETLY_JWT_SECRET", "k2:"+strings.Repeat("n", 40)+",k1:"+strings.Repeat("n", 40)),
	}
	for want, env := range cases {
		_, err := FromLookup(lookup(env))
		want = strings.ReplaceAll(want, "<kid>", "<id>")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v", want, err)
		}
		if err != nil && strings.Contains(err.Error(), strings.Repeat("n", 40)) {
			t.Errorf("%s: the error echoes a secret", want)
		}
	}
}

// OWLETLY_PII_PEPPER as a ring (ADR-0010 §4): the first entry is the current pepper and its id the pepper_version;
// a plain value is version 1; retired versions stay readable through PepperFor; versions are integers, distinct.
func TestPIIPepperRing(t *testing.T) {
	newP, oldP := strings.Repeat("P", 40), strings.Repeat("Q", 40)
	c := FromLookupMust(t, with(prodEnv(), "OWLETLY_PII_PEPPER", "2:"+newP+",1:"+oldP))
	if c.PIIPepper != newP || c.PIIPepperVersion != 2 || len(c.PIIPeppers) != 2 {
		t.Fatalf("current pepper/version = %d %+v", c.PIIPepperVersion, c.PIIPeppers)
	}
	if p, ok := c.PepperFor(1); !ok || p != oldP {
		t.Fatalf("PepperFor(1) = %q %v", p, ok)
	}
	if _, ok := c.PepperFor(3); ok {
		t.Fatal("an unknown version has a pepper")
	}
	plain := FromLookupMust(t, prodEnv())
	if plain.PIIPepperVersion != 1 || len(plain.PIIPeppers) != 1 || plain.PIIPeppers[0].Secret != plain.PIIPepper {
		t.Fatalf("plain pepper = %d %+v", plain.PIIPepperVersion, plain.PIIPeppers)
	}
	if d := Default(); d.PIIPepperVersion != 1 || d.PIIPeppers[0].Secret != DevPIIPepper {
		t.Fatalf("default pepper = %+v", d.PIIPeppers)
	}
	cases := map[string]map[string]string{
		"must be the pepper's version":                                    with(prodEnv(), "OWLETLY_PII_PEPPER", "v2:"+newP+",v1:"+oldP),
		"share the version 1":                                             with(prodEnv(), "OWLETLY_PII_PEPPER", "01:"+newP+",1:"+oldP),
		"entry 2 must be at least 32 characters":                          with(prodEnv(), "OWLETLY_PII_PEPPER", "2:"+newP+",1:short"),
		"refusing dev secrets with OWLETLY_ENV=prod (OWLETLY_PII_PEPPER)": with(prodEnv(), "OWLETLY_PII_PEPPER", "2:"+newP+",1:"+DevPIIPepper),
		"no ring may repeat a secret":                                     with(prodEnv(), "OWLETLY_PII_PEPPER", "2:"+newP+",1:"+newP),
		"three different secrets":                                         with(prodEnv(), "OWLETLY_PII_PEPPER", "2:"+newP+",1:"+strings.Repeat("j", 40)),
	}
	for want, env := range cases {
		_, err := FromLookup(lookup(env))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v", want, err)
		}
		if err != nil && (strings.Contains(err.Error(), newP) || strings.Contains(err.Error(), oldP)) {
			t.Errorf("%s: the error echoes a pepper", want)
		}
	}
	// a half-read ring never becomes the pepper: the raw value stays (and is refused), version 1
	if c, err := FromLookup(lookup(with(prodEnv(), "OWLETLY_PII_PEPPER", "v2:"+newP))); err == nil || c.PIIPepper != "v2:"+newP || c.PIIPepperVersion != 1 {
		t.Fatalf("malformed ring: %v %d", err, c.PIIPepperVersion)
	}
}

func FromLookupMust(t *testing.T, env map[string]string) Config {
	t.Helper()
	c, err := FromLookup(lookup(env))
	must.NoErr(t, err)
	return c
}

// OWLETLY_TRAINING_EXPORT_PEPPER (beta D5): optional (unset = no training export); when set, 32 characters or more and
// in prod its own secret, so an export's pseudonyms can never be joined with the phone hashes of OWLETLY_PII_PEPPER.
func TestTrainingExportPepper(t *testing.T) {
	if c, err := FromLookup(lookup(prodEnv())); err != nil || c.TrainingExportPepper != "" {
		t.Fatalf("unset: %q %v", c.TrainingExportPepper, err)
	}
	own := strings.Repeat("t", 48)
	if c, err := FromLookup(lookup(with(prodEnv(), "OWLETLY_TRAINING_EXPORT_PEPPER", own))); err != nil || c.TrainingExportPepper != own {
		t.Fatalf("own pepper: %v", err)
	}
	pii := prodEnv()["OWLETLY_PII_PEPPER"]
	for name, v := range map[string]string{"short": "too-short", "the PII pepper": pii, "dev": "dev-only-training-pepper-0123456789abcdef"} {
		if _, err := FromLookup(lookup(with(prodEnv(), "OWLETLY_TRAINING_EXPORT_PEPPER", v))); err == nil ||
			!strings.Contains(err.Error(), "OWLETLY_TRAINING_EXPORT_PEPPER") || strings.Contains(err.Error(), v) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
