package config

import (
	"strings"
	"testing"
	"time"
)

func lookup(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestDefaultsAreValidDev(t *testing.T) {
	c, err := FromLookup(lookup(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !c.IsDev() || !c.Simulated() || c.HTTPAddr != ":8080" || c.NATSURL != "" {
		t.Fatalf("defaults %+v", c)
	}
}

func TestParsing(t *testing.T) {
	c, err := FromLookup(lookup(map[string]string{
		"OWLETLY_ENV": "TEST", "OWLETLY_CORS_ORIGINS": " http://a.test , http://b.test ,", "OWLETLY_WORKER_CONCURRENCY": "3",
		"OWLETLY_SHUTDOWN_TIMEOUT": "5s", "OWLETLY_PUBLIC_BASE_URL": "https://pay.owletly.test/", "OWLETLY_INTEGRATIONS_MODE": "LIVE",
	}))
	if err != nil {
		t.Fatal(err)
	}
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
	prod := map[string]string{"OWLETLY_ENV": "prod", "OWLETLY_JWT_SECRET": strings.Repeat("j", 40),
		"OWLETLY_PII_PEPPER": strings.Repeat("p", 40), "OWLETLY_LINK_SECRET": strings.Repeat("l", 40)}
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
	m := map[string]string{"OWLETLY_ENV": "PROD", "OWLETLY_JWT_SECRET": strings.Repeat("j", 40), "OWLETLY_PII_PEPPER": strings.Repeat("p", 40),
		"OWLETLY_LINK_SECRET": strings.Repeat("l", 40), "OWLETLY_VAULT_KEY": "k1:YWJjZGVmMDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODk="}
	c, err := FromLookup(lookup(m))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.CORSCredentialOrigins) != 0 {
		t.Fatalf("prod default credential origins %v", c.CORSCredentialOrigins)
	}
	m["OWLETLY_CORS_CREDENTIAL_ORIGINS"] = "https://app.owletly.com"
	if c, err = FromLookup(lookup(m)); err != nil || len(c.CORSCredentialOrigins) != 1 {
		t.Fatalf("prod credential origins %v %v", c.CORSCredentialOrigins, err)
	}
}
