package closer

import (
	"testing"

	"github.com/patihash/owletly/core/internal/platform/config"
)

// Owletly's Meta app secret and verify token come from the server environment alone (OWLETLY_META_*, D-1676): the
// settings carry none (json "-"), a secret without the app id configures nothing, and nothing configured leaves them
// empty whatever a decoded document once held.
func TestApplyPlatformMeta(t *testing.T) {
	cfg := Settings{MetaAppID: "1111111111", MetaAppSecret: "stale-app-secret", MetaVerifyToken: "stale-verify", MetaAppSource: metaAppFromSettings}
	applyPlatformMeta(&cfg, config.PlatformCredentials{})
	if cfg.MetaAppSecret != "" || cfg.MetaVerifyToken != "" || cfg.MetaAppID != "1111111111" || cfg.MetaAppSource != metaAppFromSettings {
		t.Fatalf("no environment: %+v", cfg)
	}
	// the environment holds the whole app (config.MetaApp): a secret alone configures nothing
	applyPlatformMeta(&cfg, config.PlatformCredentials{Meta: config.MetaApp{AppSecret: "env-app-secret-0001"}})
	if cfg.MetaAppSecret != "" || cfg.MetaAppID != "1111111111" || cfg.MetaAppSource != metaAppFromSettings {
		t.Fatalf("secret alone: %+v", cfg)
	}
	applyPlatformMeta(&cfg, config.PlatformCredentials{Meta: config.MetaApp{AppID: "424242", AppSecret: "env-app-secret-0001"}})
	if cfg.MetaAppSecret != "env-app-secret-0001" || cfg.MetaAppID != "424242" || cfg.MetaVerifyToken != "" || cfg.MetaAppSource != metaAppFromEnv {
		t.Fatalf("id and secret, no verify token: %+v", cfg)
	}
	applyPlatformMeta(&cfg, config.PlatformCredentials{Meta: config.MetaApp{AppID: "424242", AppSecret: "env-app-secret-0002", VerifyToken: "env-verify"}})
	if cfg.MetaAppSecret != "env-app-secret-0002" || cfg.MetaAppID != "424242" || cfg.MetaVerifyToken != "env-verify" {
		t.Fatalf("full app: %+v", cfg)
	}
	if c := cfg.MetaCredentials("messenger"); c["app_secret"] != "env-app-secret-0002" {
		t.Fatalf("adapter credentials %v", c)
	}
	// the schema and defaults know neither field
	props := settingsSpec().Schema["properties"].(map[string]any)
	for _, k := range []string{"meta_app_secret", "meta_verify_token"} {
		if _, ok := props[k]; ok {
			t.Errorf("%s is still in the schema", k)
		}
		if _, ok := settingsSpec().Defaults[k]; ok {
			t.Errorf("%s is still a default", k)
		}
	}
}
