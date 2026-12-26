package live

import (
	"testing"

	"github.com/patihash/owletly/core/internal/platform/config"
)

// Owletly's Meta app secret and verify token come from the server environment alone (OWLETLY_META_*, D-1676): the
// settings carry none (json "-"), a secret without the app id configures nothing, nothing configured leaves them empty
// whatever a decoded document once held, and the settings view reports presence only.
func TestApplyPlatformMeta(t *testing.T) {
	cfg := Settings{MetaAppSecret: "stale-app-secret", MetaVerifyToken: "stale-verify"}
	applyPlatformMeta(&cfg, config.PlatformCredentials{})
	if cfg.MetaAppSecret != "" || cfg.MetaVerifyToken != "" {
		t.Fatalf("no environment: a stale value survived %+v", cfg)
	}
	applyPlatformMeta(&cfg, config.PlatformCredentials{Meta: config.MetaApp{AppSecret: "env-app-secret-0001"}})
	if cfg.MetaAppSecret != "" {
		t.Fatalf("a secret without the app id configures nothing: %+v", cfg)
	}
	applyPlatformMeta(&cfg, config.PlatformCredentials{Meta: config.MetaApp{AppID: "424242", AppSecret: "env-app-secret-0001"}})
	if cfg.MetaAppSecret != "env-app-secret-0001" || cfg.MetaVerifyToken != "" {
		t.Fatalf("app without a verify token: %+v", cfg)
	}
	applyPlatformMeta(&cfg, config.PlatformCredentials{Meta: config.MetaApp{AppID: "424242", AppSecret: "env-app-secret-0002", VerifyToken: "env-verify"}})
	if cfg.MetaAppSecret != "env-app-secret-0002" || cfg.MetaVerifyToken != "env-verify" {
		t.Fatalf("both: %+v", cfg)
	}
	v := settingsViewOf(cfg)
	if !v.MetaAppSecretSet || !v.MetaVerifyTokenSet {
		t.Fatalf("view hides presence: %+v", v)
	}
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
