package config

import (
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"strings"
	"testing"
)

// The staging set (deploy.md §7.3): prod + live on staging origins only. The alpha, the production names, a look-alike
// label and a public API origin outside the staging names are not one; dev and test never are.
func TestStagingSet(t *testing.T) {
	staging := with(prodEnv(), "OWLETLY_PUBLIC_BASE_URL", "https://pay.staging.owletly.com", "OWLETLY_PUBLIC_API_URL", "https://api.staging.owletly.com",
		"OWLETLY_CORS_ORIGINS", "https://app.staging.owletly.com")
	workstation := with(prodEnv(), "OWLETLY_PUBLIC_BASE_URL", "https://pay.staging.owletly.test:28443", "OWLETLY_PUBLIC_API_URL", "https://api.staging.owletly.test:28443")
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"the staging VPS", staging, true},
		{"the workstation staging set", workstation, true},
		{"a staging label at the top", with(prodEnv(), "OWLETLY_PUBLIC_BASE_URL", "https://staging.example.org", "OWLETLY_PUBLIC_API_URL", "https://api.staging.example.org"), true},
		{"live production", prodEnv(), false},
		{"the alpha on owletly.com", with(prodEnv(), "OWLETLY_INTEGRATIONS_MODE", "simulator", "OWLETLY_ALPHA", "1"), false},
		{"the simulator rehearsal on owletly.test", with(prodEnv(), "OWLETLY_INTEGRATIONS_MODE", "simulator", "OWLETLY_ALPHA", "1", "OWLETLY_PUBLIC_BASE_URL", "https://pay.owletly.test"), false},
		{"a look-alike label", with(prodEnv(), "OWLETLY_PUBLIC_BASE_URL", "https://pay.owletly-staging.com"), false},
		{"a public API origin outside the staging names", with(staging, "OWLETLY_PUBLIC_API_URL", "https://api.owletly.com"), false},
	}
	for _, tc := range cases {
		c, err := FromLookup(lookup(tc.env))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := c.StagingSet(); got != tc.want {
			t.Errorf("%s: StagingSet() = %v, want %v", tc.name, got, tc.want)
		}
		if c.StagingSet() && c.Disposable() {
			t.Errorf("%s: a staging set (live mode) is disposable", tc.name)
		}
	}
	for _, env := range []map[string]string{{"OWLETLY_INTEGRATIONS_MODE": "live", "OWLETLY_PUBLIC_BASE_URL": "https://pay.staging.owletly.test"},
		{"OWLETLY_ENV": "test", "OWLETLY_INTEGRATIONS_MODE": "live", "OWLETLY_PUBLIC_BASE_URL": "https://pay.staging.owletly.test"}} {
		if c, err := FromLookup(lookup(env)); err != nil || c.StagingSet() {
			t.Fatalf("%s is a staging set: %v", env["OWLETLY_ENV"], err)
		}
	}
}

// D-1676 / accounts-and-secrets.md §1.4: the staging set takes TEST credentials — the sandbox values a live server
// refuses pass here, and the live Stripe keys a live server needs are refused; a live server on the production names
// keeps refusing the test values (TestCredentialsLiveRefusesTestValues).
func TestStagingSetTakesTestCredentialsOnly(t *testing.T) {
	staging := with(prodEnv(), "OWLETLY_PUBLIC_BASE_URL", "https://pay.staging.owletly.com", "OWLETLY_PUBLIC_API_URL", "https://api.staging.owletly.com")
	sandbox := map[string]string{"OWLETLY_STRIPE_SECRET_KEY": "sk_test_Qm9ndXNLZXlGb3JUZXN0cw", "OWLETLY_STRIPE_PUBLISHABLE_KEY": "pk_test_Qm9ndXNLZXlGb3JUZXN0cw",
		"OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET": "whsec_Qm9ndXNDb25uZWN0", "OWLETLY_META_APP_ID": "123456789012", "OWLETLY_META_APP_SECRET": "test-app-secret-0001",
		"OWLETLY_BKASH_APP_KEY": "sandbox-9z4k2m", "OWLETLY_BKASH_APP_SECRET": "sandbox-s3cr3t", "OWLETLY_BKASH_USERNAME": "sandboxTokenizedUser02", "OWLETLY_BKASH_PASSWORD": "sandbox-pass"}
	env := with(staging)
	for k, v := range sandbox {
		env[k] = v
	}
	c, err := FromLookup(lookup(env))
	must.NoErr(t, err, "the staging set with sandbox values")
	if !c.StagingSet() || c.Credentials.Stripe.Mode() != "test" || !c.Credentials.Configured(ProviderBkash) {
		t.Fatalf("staging=%v stripe=%s bkash=%v", c.StagingSet(), c.Credentials.Stripe.Mode(), c.Credentials.Configured(ProviderBkash))
	}
	// the same values on the production names: still refused
	prod := with(env, "OWLETLY_PUBLIC_BASE_URL", "https://pay.owletly.com", "OWLETLY_PUBLIC_API_URL", "https://api.owletly.com")
	if _, err := FromLookup(lookup(prod)); err == nil || !strings.Contains(err.Error(), "OWLETLY_STRIPE_SECRET_KEY is a test key") {
		t.Fatalf("live production accepted test values: %v", err)
	}
	// a live key never reaches the staging set; the error names the variable, never the key
	for name, kv := range map[string][]string{
		"OWLETLY_STRIPE_SECRET_KEY is a LIVE key":      {"OWLETLY_STRIPE_SECRET_KEY", "sk_live_Qm9ndXNLZXlGb3JUZXN0cw"},
		"OWLETLY_STRIPE_PUBLISHABLE_KEY is a LIVE key": {"OWLETLY_STRIPE_PUBLISHABLE_KEY", "pk_live_Qm9ndXNLZXlGb3JUZXN0cw"},
	} {
		_, err := FromLookup(lookup(with(env, kv[0], kv[1])))
		if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "accounts-and-secrets.md §1.4") {
			t.Errorf("%s: %v", name, err)
		} else if strings.Contains(err.Error(), kv[1]) {
			t.Errorf("%s: the error echoes the key", name)
		}
	}
	// formats and all-or-nothing still hold on the staging set
	for _, bad := range [][]string{{"OWLETLY_STRIPE_SECRET_KEY", "not-a-key"}, {"OWLETLY_BKASH_PASSWORD", ""}} {
		if _, err := FromLookup(lookup(with(env, bad[0], bad[1]))); err == nil || !strings.Contains(err.Error(), bad[0]) {
			t.Errorf("%s=%q on the staging set: %v", bad[0], bad[1], err)
		}
	}
}
