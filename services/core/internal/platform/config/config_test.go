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
		"SOLA_ENV": "TEST", "SOLA_CORS_ORIGINS": " http://a.test , http://b.test ,", "SOLA_WORKER_CONCURRENCY": "3",
		"SOLA_SHUTDOWN_TIMEOUT": "5s", "SOLA_PUBLIC_BASE_URL": "https://pay.sola.test/", "SOLA_INTEGRATIONS_MODE": "LIVE",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Env != EnvTest || len(c.CORSOrigins) != 2 || c.CORSOrigins[1] != "http://b.test" || c.WorkerConcurrency != 3 ||
		c.ShutdownTimeout != 5*time.Second || c.PublicBaseURL != "https://pay.sola.test" || c.Simulated() {
		t.Fatalf("%+v", c)
	}
}

func TestValidationErrors(t *testing.T) {
	cases := map[string]map[string]string{
		"SOLA_ENV":                {"SOLA_ENV": "staging"},
		"SOLA_INTEGRATIONS_MODE":  {"SOLA_INTEGRATIONS_MODE": "mock"},
		"SOLA_JWT_SECRET":         {"SOLA_JWT_SECRET": "short"},
		"SOLA_WORKER_CONCURRENCY": {"SOLA_WORKER_CONCURRENCY": "zero"},
		"refusing dev secrets":    {"SOLA_ENV": "prod"},
		"not allowed in prod": {"SOLA_ENV": "prod", "SOLA_CORS_ORIGINS": "*", "SOLA_JWT_SECRET": strings.Repeat("j", 40),
			"SOLA_PII_PEPPER": strings.Repeat("p", 40), "SOLA_LINK_SECRET": strings.Repeat("l", 40)},
	}
	for want, env := range cases {
		_, err := FromLookup(lookup(env))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: err = %v, want mention of %q", env, err, want)
		}
	}
}
