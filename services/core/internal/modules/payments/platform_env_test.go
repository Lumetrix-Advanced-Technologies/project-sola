package payments

import (
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/config"
)

// The Lumetrix Stripe account's keys come from the server environment alone (OWLETLY_STRIPE_*, D-1676): nothing
// configured leaves them empty whatever a settings layer once held, the mode follows the key, and the settings that
// are not credentials (API version, endpoint override, Connect client id) stay.
func TestApplyPlatformStripe(t *testing.T) {
	p := StripePlatform{SecretKey: "sk_test_stale", PublishableKey: "pk_test_stale", ConnectWebhookSecret: "whsec_stale", Mode: "live",
		APIVersion: "2026-01-01", BaseURL: "http://127.0.0.1:1", ConnectClientID: "ca_x"}
	applyPlatformStripe(&p, config.PlatformCredentials{})
	if p.SecretKey != "" || p.PublishableKey != "" || p.ConnectWebhookSecret != "" || p.Mode != "test" || p.Configured() {
		t.Fatalf("no environment: a stale key survived %+v", p)
	}
	if p.APIVersion != "2026-01-01" || p.BaseURL != "http://127.0.0.1:1" || p.ConnectClientID != "ca_x" {
		t.Fatalf("the non-credential settings changed: %+v", p)
	}
	// the secret key alone: Flow B is not configured and the missing variable is named
	applyPlatformStripe(&p, config.PlatformCredentials{Stripe: config.StripeAccount{SecretKey: "sk_live_Qm9ndXNLZXlGb3JUZXN0cw"}})
	if p.SecretKey != "sk_live_Qm9ndXNLZXlGb3JUZXN0cw" || p.Mode != "live" || p.Configured() || len(p.Missing()) != 1 || p.Missing()[0] != "OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET" {
		t.Fatalf("secret key alone: %+v missing=%v", p, p.Missing())
	}
	if m := (StripePlatform{}).Missing(); len(m) != 2 || m[0] != "OWLETLY_STRIPE_SECRET_KEY" {
		t.Fatalf("nothing set: %v", m)
	}
	applyPlatformStripe(&p, config.PlatformCredentials{Stripe: config.StripeAccount{SecretKey: "sk_test_Qm9ndXNLZXlGb3JUZXN0cw",
		PublishableKey: "pk_test_Qm9ndXNLZXlGb3JUZXN0cw", ConnectWebhookSecret: "whsec_Qm9ndXNDb25uZWN0"}})
	if p.SecretKey != "sk_test_Qm9ndXNLZXlGb3JUZXN0cw" || p.Mode != "test" || p.PublishableKey != "pk_test_Qm9ndXNLZXlGb3JUZXN0cw" ||
		p.ConnectWebhookSecret != "whsec_Qm9ndXNDb25uZWN0" || p.APIVersion != "2026-01-01" || p.BaseURL != "http://127.0.0.1:1" || p.ConnectClientID != "ca_x" || !p.Configured() {
		t.Fatalf("full: %+v", p)
	}
	s := &service{}
	if c := s.stripeCreds(p); c[payment.CredSecretKey] != p.SecretKey || c[payment.CredWebhookSecret] != p.ConnectWebhookSecret || c[payment.CredAPIVersion] != "2026-01-01" {
		t.Fatalf("adapter credentials %v", c)
	}
}

// The keys are no settings: the settings document never carries them (json "-"), so neither a settings read nor the
// ops settings editor can show or store one; the schema has no such property either.
func TestStripeKeysAreNotSettings(t *testing.T) {
	props := settingsSpec().Schema["properties"].(map[string]any)["stripe"].(map[string]any)["properties"].(map[string]any)
	for _, k := range []string{"secret_key", "publishable_key", "connect_webhook_secret", "mode"} {
		if _, ok := props[k]; ok {
			t.Errorf("stripe.%s is still a setting", k)
		}
	}
	for _, k := range []string{"api_version", "base_url", "connect_client_id"} {
		if _, ok := props[k]; !ok {
			t.Errorf("stripe.%s went missing", k)
		}
	}
	if d := settingsSpec().Defaults["stripe"].(map[string]any); len(d) != 0 {
		t.Errorf("stripe defaults carry %v", d)
	}
}
