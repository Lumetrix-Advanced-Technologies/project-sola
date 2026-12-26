package pulse

import (
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/platform/config"
)

// Owletly's Meta app secret comes from the server environment alone (OWLETLY_META_APP_SECRET with _APP_ID, D-1676):
// the settings carry none (json "-"), nothing configured leaves it empty whatever a decoded document once held, and
// the workspace's ads token stays its own.
func TestApplyPlatformMeta(t *testing.T) {
	cfg := Settings{MetaAdsAccessToken: "EAAB-workspace-token", MetaAppSecret: "stale-app-secret"}
	applyPlatformMeta(&cfg, config.PlatformCredentials{})
	if cfg.MetaAppSecret != "" || cfg.MetaAdsAccessToken != "EAAB-workspace-token" {
		t.Fatalf("no environment: %+v", cfg)
	}
	if creds := cfg.adCredentials(); creds[ads.CredAppSecret] != "" || creds[ads.CredAccessToken] != "EAAB-workspace-token" {
		t.Fatalf("adapter credentials without an app secret %v", creds)
	}
	applyPlatformMeta(&cfg, config.PlatformCredentials{Meta: config.MetaApp{AppSecret: "env-app-secret-0001"}})
	if cfg.MetaAppSecret != "" {
		t.Fatalf("a secret without the app id configures nothing: %+v", cfg)
	}
	applyPlatformMeta(&cfg, config.PlatformCredentials{Meta: config.MetaApp{AppID: "424242", AppSecret: "env-app-secret-0001"}})
	creds := cfg.adCredentials()
	if creds[ads.CredAppSecret] != "env-app-secret-0001" || creds[ads.CredAccessToken] != "EAAB-workspace-token" {
		t.Fatalf("adapter credentials %v", creds)
	}
	if msg := redact("boom env-app-secret-0001 EAAB-workspace-token", cfg); msg != "boom [redacted] [redacted]" {
		t.Fatalf("redact %q", msg)
	}
	props := settingsSpec().Schema["properties"].(map[string]any)
	if _, ok := props["meta_app_secret"]; ok {
		t.Error("meta_app_secret is still in the schema")
	}
	if _, ok := settingsSpec().Defaults["meta_app_secret"]; ok {
		t.Error("meta_app_secret is still a default")
	}
	if len(secretKeys) != 1 || secretKeys[0] != "meta_ads_access_token" {
		t.Errorf("secret settings %v", secretKeys)
	}
}
