package connect

import (
	"context"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// OWLETLY_<PLATFORM>_* (D-1676) wins over the sealed app credentials and configures a platform on its own; the sealed
// row's public extras are kept; an unconfigured platform is untouched.
func TestApplyPlatformApp(t *testing.T) {
	pc := config.PlatformCredentials{
		Meta:        config.MetaApp{AppID: "424242", AppSecret: "env-meta-secret", VerifyToken: "env-verify"},
		Shopify:     config.OAuthApp{ClientID: "shp-id", ClientSecret: "shp-secret"},
		Daraz:       config.OAuthApp{ClientID: "500123", ClientSecret: "drz-secret"},
		Amazon:      config.AmazonApp{AppID: "amzn1.sp.solution.x", ClientID: "amzn-client", ClientSecret: "amzn-secret"},
		Whop:        config.WhopApp{OAuthApp: config.OAuthApp{ClientID: "app_x", ClientSecret: "whop-secret"}, WebhookSecret: "ws_whop-signing"},
		Google:      config.OAuthApp{ClientID: "x.apps.googleusercontent.com", ClientSecret: "GOCSPX-x"},
		AliExpress:  config.OAuthApp{ClientID: "34567", ClientSecret: "ali-secret"},
		WooCommerce: config.WooCommerceApp{WebhookSecret: "woo-master"},
	}
	// every platform from the environment alone
	want := map[string]commerce.AppCredentials{
		commerce.PlatformShopify:        {ClientID: "shp-id", ClientSecret: "shp-secret"},
		commerce.PlatformDaraz:          {ClientID: "500123", ClientSecret: "drz-secret"},
		commerce.PlatformAmazon:         {ClientID: "amzn-client", ClientSecret: "amzn-secret", Extra: map[string]string{"application_id": "amzn1.sp.solution.x"}},
		commerce.PlatformWhop:           {ClientID: "app_x", ClientSecret: "whop-secret", WebhookSecret: "ws_whop-signing"},
		commerce.PlatformGoogleMerchant: {ClientID: "x.apps.googleusercontent.com", ClientSecret: "GOCSPX-x"},
		commerce.PlatformAliExpress:     {ClientID: "34567", ClientSecret: "ali-secret"},
		commerce.PlatformWooCommerce:    {WebhookSecret: "woo-master"},
		contracts.MetaAppPlatform:       {ClientID: "424242", ClientSecret: "env-meta-secret", Extra: map[string]string{"verify_token": "env-verify"}},
	}
	for platform, w := range want {
		var app commerce.AppCredentials
		if ok := applyPlatformApp(&app, platform, pc); !ok {
			t.Errorf("%s: not configured from the environment", platform)
			continue
		}
		if w.Extra == nil {
			w.Extra = map[string]string{}
		}
		if app.ClientID != w.ClientID || app.ClientSecret != w.ClientSecret || app.WebhookSecret != w.WebhookSecret || len(app.Extra) != len(w.Extra) {
			t.Errorf("%s: %+v, want %+v", platform, app, w)
		}
		for k, v := range w.Extra {
			if app.Extra[k] != v {
				t.Errorf("%s: extra %s = %q, want %q", platform, k, app.Extra[k], v)
			}
		}
	}
	// the environment wins over a sealed row, whose public extras stay
	sealed := commerce.AppCredentials{ClientID: "db-id", ClientSecret: "db-secret", APIVersion: "v26.0", Extra: map[string]string{"config_id": "3333", "verify_token": "db-verify"}}
	if ok := applyPlatformApp(&sealed, contracts.MetaAppPlatform, pc); !ok || sealed.ClientID != "424242" || sealed.ClientSecret != "env-meta-secret" ||
		sealed.Extra["verify_token"] != "env-verify" || sealed.Extra["config_id"] != "3333" || sealed.APIVersion != "v26.0" {
		t.Fatalf("meta over a sealed row: %+v", sealed)
	}
	// Meta: the environment holds the whole app (config.MetaApp: the id is required with the secret), so a secret
	// alone configures nothing and the sealed row is left as it is
	app := commerce.AppCredentials{ClientID: "db-id", ClientSecret: "db-secret"}
	only := config.PlatformCredentials{Meta: config.MetaApp{AppSecret: "env-meta-secret"}}
	if ok := applyPlatformApp(&app, contracts.MetaAppPlatform, only); ok || app.ClientID != "db-id" || app.ClientSecret != "db-secret" {
		t.Fatalf("meta secret without an app id: %v %+v", ok, app)
	}
	// the environment's verify token is optional: without it the sealed row's stays
	noToken := commerce.AppCredentials{Extra: map[string]string{"verify_token": "db-verify"}}
	if ok := applyPlatformApp(&noToken, contracts.MetaAppPlatform, config.PlatformCredentials{Meta: config.MetaApp{AppID: "424242", AppSecret: "env-meta-secret"}}); !ok ||
		noToken.ClientID != "424242" || noToken.Extra["verify_token"] != "db-verify" {
		t.Fatalf("meta without an env verify token: %v %+v", ok, noToken)
	}
	// Whop without a webhook secret (optional): the client is configured, the verifier has only the client secret
	whopOnly := config.PlatformCredentials{Whop: config.WhopApp{OAuthApp: config.OAuthApp{ClientID: "app_x", ClientSecret: "whop-secret"}}}
	var whop commerce.AppCredentials
	if ok := applyPlatformApp(&whop, commerce.PlatformWhop, whopOnly); !ok || whop.ClientSecret != "whop-secret" || whop.WebhookSecret != "" {
		t.Fatalf("whop without a webhook secret: %v %+v", ok, whop)
	}
	// nothing configured: untouched, not configured
	sealed = commerce.AppCredentials{ClientID: "db-id", ClientSecret: "db-secret"}
	if ok := applyPlatformApp(&sealed, commerce.PlatformShopify, config.PlatformCredentials{}); ok || sealed.ClientSecret != "db-secret" {
		t.Fatalf("shopify without env: %v %+v", ok, sealed)
	}
}

// D-1676 (CRED-2): the one ops action on Owletly's app at a platform carries no credential field at all — platform,
// api_version and public extras only (the schema refuses anything else) — and the row has nowhere to put one.
func TestSetAppExtrasHasNoCredentialFields(t *testing.T) {
	var spec module.ActionSpec
	for _, a := range actionSpecs() {
		if a.Key == ActionSetAppExtras {
			spec = a
		}
	}
	if spec.Key == "" || spec.Scope != module.ScopeGlobal {
		t.Fatalf("action %+v", spec)
	}
	props := spec.InputSchema["properties"].(map[string]any)
	for _, k := range []string{"platform", "api_version", "extra"} {
		if _, ok := props[k]; !ok {
			t.Errorf("%s missing from the input schema", k)
		}
	}
	for _, k := range []string{"client_id", "client_secret_env", "webhook_secret_env", "extra_secret_env"} {
		if _, ok := props[k]; ok {
			t.Errorf("%s is still accepted", k)
		}
	}
	if spec.InputSchema["additionalProperties"] != false || len(props) != 3 {
		t.Fatalf("schema %v", spec.InputSchema)
	}
	s := &service{d: &module.Deps{Config: config.Config{Env: config.EnvProd}}}
	if _, err := s.setAppExtras(context.Background(), module.ActionCall{Key: ActionSetAppExtras, Input: []byte(`{"platform":"shopify","extra":{"Bad-Name":"x"}}`)}); err == nil ||
		apperr.From(err).Code != "validation_failed" {
		t.Fatalf("extra names are snake_case: %v", err)
	}
	for _, platform := range []string{commerce.PlatformShopify, contracts.MetaAppPlatform} {
		if got := platformProvider(platform); got == "" {
			t.Fatalf("%s has no credentials section", platform)
		}
	}
	if platformProvider("nonesuch") != "" {
		t.Fatal("unknown platform has a section")
	}
}
