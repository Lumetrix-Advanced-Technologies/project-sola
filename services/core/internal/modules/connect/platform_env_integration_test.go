package connect_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// D-1676: Owletly's Meta app comes from the server environment (OWLETLY_META_*, loaded once into the integrations
// hub) and from nowhere else; connect keeps its public configuration ids, which win over closer's own meta_* settings
// for every Meta flow: connect's MetaApp port, closer's one-click start, the webhook handshake and the webhook signature.
func TestPlatformEnvMetaAppWinsEverywhere(t *testing.T) {
	const extras = `{"platform":"meta_catalog","extra":{"config_id":"3333333333"}}`
	envApp := config.PlatformCredentials{Meta: config.MetaApp{AppID: "987654321012", AppSecret: "env-meta-app-secret-0001", VerifyToken: "env-verify-0001"}}

	t.Run("live start, port and handshake", func(t *testing.T) {
		mods := []module.Module{closer.New(), connect.New()}
		database := testkit.NewDB(t, mods...)
		d := testkit.NewDeps(t, database, testkit.WithConfig(func(c *config.Config) { c.IntegrationsMode = config.ModeLive }))
		hub := integrations.NewHub(integrations.Options{Mode: config.ModeLive, Clock: d.Clock, Log: testkit.Logger()})
		d.Integr = hub
		testkit.InitModules(t, d)
		env := &testkit.Env{DB: database, Deps: d, Clock: testkit.Clock(d), Tenant: testkit.NewTenant(t, database), Handler: app.NewHandler(d, nil)}
		owner := env.Token(t, "owner")
		ctx := context.Background()

		// the development fallback of the public ids in closer's settings, and connect's configuration ids
		if _, err := env.Deps.Settings.Set(ctx, nil, "closer", map[string]any{"meta_app_id": "1111111111", "meta_login_config_id": "2222222222"}, "test"); err != nil {
			t.Fatal(err)
		}
		setMetaExtras(t, env, extras)
		hub.SetPlatformCredentials(envApp)
		p, err := ports.Get[contracts.MetaApp](d.Ports)
		if err != nil {
			t.Fatal(err)
		}
		// connect's port serves the environment's app with connect's public extras
		app, ok, err := p.MetaAppConfig(ctx)
		if err != nil || !ok {
			t.Fatalf("meta app config: %v %v", ok, err)
		}
		if app.AppID != "987654321012" || app.AppSecret != "env-meta-app-secret-0001" || app.VerifyToken != "env-verify-0001" || app.LoginConfigID != "3333333333" {
			t.Fatalf("port %+v", app)
		}
		st := testkit.JSON[contracts.MetaStart](t, env.Do(t, "POST", "/v1/connect/meta/facebook/start", owner, nil))
		if st.AppID != "987654321012" || st.ConfigID != "3333333333" {
			t.Fatalf("start %+v", st)
		}
		rec := env.Do(t, "GET", "/v1/connect/meta", owner, nil)
		if s := testkit.JSON[contracts.MetaConnectStatus](t, rec); s.AppSource != "platform_env" || !s.AppReady {
			t.Fatalf("status %+v", s)
		}
		for _, secret := range []string{"env-meta-app-secret", "env-verify"} {
			if strings.Contains(rec.Body.String(), secret) {
				t.Fatalf("a secret reached the status: %s", secret)
			}
		}
		// the handshake takes the environment's verify token and nothing else
		for tok, want := range map[string]int{"env-verify-0001": 200, "dev-verify": 403, "nope": 403} {
			rec := env.Do(t, "GET", "/hooks/closer/meta?hub.mode=subscribe&hub.verify_token="+tok+"&hub.challenge=c123", "", nil)
			if rec.Code != want || want == 200 && rec.Body.String() != "c123" {
				t.Fatalf("handshake with %q: %d %s", tok, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("webhook signatures verify with the environment's app secret only", func(t *testing.T) {
		env := testkit.New(t, closer.New(), connect.New())
		owner := env.Token(t, "owner")
		status := connectMetaSim(t, env, owner)
		var pageID string
		for _, a := range status.Assets {
			if a.Channel == "messenger" {
				pageID = a.AccountID
			}
		}
		post := func(secret, mid string) int {
			body := []byte(fmt.Sprintf(`{"object":"page","entry":[{"id":%q,"time":1764846000000,"messaging":[{"sender":{"id":"PSID-ENV"},`+
				`"recipient":{"id":%q},"timestamp":1764846000000,"message":{"mid":%q,"text":"hoodie ache?"}}]}]}`, pageID, pageID, mid))
			return env.Do(t, "POST", "/hooks/closer/meta", "", body, "X-Hub-Signature-256", channel.SignMeta(body, secret),
				"Content-Type", "application/json").Code
		}
		if code := post(channel.SimulatorAppSecret, "m.env.1"); code != 200 {
			t.Fatalf("the simulator's secret before the env is set (simulator mode): %d", code)
		}
		env.Deps.Integr.SetPlatformCredentials(envApp)
		if code := post("env-meta-app-secret-0001", "m.env.2"); code != 200 {
			t.Fatalf("the environment's app secret: %d", code)
		}
		for _, old := range []string{"some-other-secret-0001", channel.SimulatorAppSecret} {
			if code := post(old, "m.env.3"); code != 401 {
				t.Fatalf("%q still verifies once the environment holds the app: %d", old, code)
			}
		}
	})
}

// D-1676, review of 2026-12-22 (CRED-2): with NO connect.app_credentials row at all, the environment alone configures
// a platform's app — connect's MetaApp port, the owner's Meta status, the platforms list, the ops read views — and the
// one ops action on an app keeps public extras and the api_version override only (every credential field is refused
// by its schema: there is no sealing path any more).
func TestPlatformEnvConfiguresWithoutSealedRow(t *testing.T) {
	env := testkit.New(t, closer.New(), connect.New())
	owner := env.Token(t, "owner")
	ctx := context.Background()
	pc := config.PlatformCredentials{Meta: config.MetaApp{AppID: "987654321012", AppSecret: "env-meta-app-secret-0001", VerifyToken: "env-verify-0001"},
		Shopify: config.OAuthApp{ClientID: "shp-env-id", ClientSecret: "shp-env-secret-0001"}, WooCommerce: config.WooCommerceApp{WebhookSecret: "woo-master-0001"}}
	env.Deps.Integr.SetPlatformCredentials(pc)

	// the port serves the environment's app with no row to read
	app, ok, err := ports.MustGet[contracts.MetaApp](env.Deps.Ports).MetaAppConfig(ctx)
	if err != nil || !ok || app.AppID != "987654321012" || app.AppSecret != "env-meta-app-secret-0001" || app.VerifyToken != "env-verify-0001" || app.LoginConfigID != "" {
		t.Fatalf("meta app from the environment alone: %v %v %+v", ok, err, app)
	}
	rec := env.Do(t, "GET", "/v1/connect/meta", owner, nil)
	if s := testkit.JSON[contracts.MetaConnectStatus](t, rec); s.AppSource != "platform_env" || !s.AppReady {
		t.Fatalf("status %+v", s)
	}
	for _, p := range testkit.JSON[struct {
		Data []connect.PlatformView `json:"data"`
	}](t, env.Do(t, "GET", "/v1/connect/platforms", owner, nil)).Data {
		if p.Platform == commerce.PlatformShopify && p.LiveAvailable != env.Deps.Integr.CommerceLive(p.Platform) {
			t.Fatalf("shopify live availability must follow the registered adapter once the app is configured: %+v", p)
		}
	}

	// the ops read views: platform_env source, variable names and hints, never a value; unconfigured platforms list
	// their variables
	ops := ports.MustGet[contracts.ConnectOps](env.Deps.Ports)
	raw, err := ops.OpsAppCredentials(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"env-meta-app-secret", "shp-env-secret", "woo-master-0001", "env-verify-0001"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("a secret reached the ops view: %s", secret)
		}
	}
	var creds struct {
		Data []connect.OpsAppCredentialView `json:"data"`
	}
	if err := json.Unmarshal(raw, &creds); err != nil {
		t.Fatal(err)
	}
	by := map[string]connect.OpsAppCredentialView{}
	for _, c := range creds.Data {
		by[c.Platform] = c
	}
	sh := by[commerce.PlatformShopify]
	if !sh.Configured || sh.Source != "platform_env" || sh.ClientID != "shp-env-id" || sh.ClientSecret.Source != "platform_env" ||
		sh.ClientSecret.Env != "OWLETLY_SHOPIFY_CLIENT_SECRET" || sh.ClientSecret.Hint != "••••0001" ||
		sh.Env == nil || !sh.Env.Configured || sh.Env.Provider != config.ProviderShopify || len(sh.Env.Set) != 2 {
		t.Fatalf("shopify %+v env %+v", sh, sh.Env)
	}
	if woo := by[commerce.PlatformWooCommerce]; !woo.Configured || woo.WebhookSecret.Env != "OWLETLY_WOOCOMMERCE_WEBHOOK_SECRET" || woo.WebhookSecret.Hint != "••••0001" {
		t.Fatalf("woocommerce %+v", woo)
	}
	if mc := by[contracts.MetaAppPlatform]; !mc.Configured || mc.ClientID != "987654321012" || mc.ClientSecret.Env != "OWLETLY_META_APP_SECRET" ||
		mc.Extras["verify_token"].Env != "OWLETLY_META_VERIFY_TOKEN" || mc.Extras["verify_token"].Source != "platform_env" {
		t.Fatalf("meta %+v", mc)
	}
	if dz := by[commerce.PlatformDaraz]; dz.Configured || dz.Source != "none" || dz.Env == nil || dz.Env.Configured || len(dz.Env.Set) != 0 ||
		len(dz.Env.Variables) != 2 || dz.Env.Variables[0] != "OWLETLY_DARAZ_APP_KEY" {
		t.Fatalf("daraz %+v env %+v", dz, dz.Env)
	}
	raw, err = ops.OpsPlatforms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var plats struct {
		Data []connect.OpsPlatformView `json:"data"`
	}
	if err := json.Unmarshal(raw, &plats); err != nil {
		t.Fatal(err)
	}
	for _, p := range plats.Data {
		if want := p.Platform == commerce.PlatformShopify || p.Platform == commerce.PlatformWooCommerce || p.Platform == contracts.MetaAppPlatform; p.AppConfigured != want {
			t.Fatalf("%s app_configured=%v, want %v", p.Platform, p.AppConfigured, want)
		}
	}

	// the action: no credential field exists any more (the schema refuses client_id and every *_env field, env-held app
	// or not); public extras go in and reach the port at once; a platform may get its extras before its variables
	invoke := func(in string) error {
		_, err := env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: connect.ActionSetAppExtras, Confirm: true, Input: []byte(in), Actor: audit.System("test")}, nil)
		return err
	}
	for _, in := range []string{`{"platform":"shopify","client_id":"shp-db-id"}`, `{"platform":"shopify","client_secret_env":"OWLETLY_CONNECT_SHOPIFY_SECRET"}`,
		`{"platform":"meta_catalog","extra_secret_env":{"verify_token":"OWLETLY_CONNECT_SHOPIFY_SECRET"}}`,
		`{"platform":"daraz","client_id":"500123","client_secret_env":"OWLETLY_CONNECT_SHOPIFY_SECRET"}`} {
		if err := invoke(in); err == nil || apperr.From(err).Code != "validation_failed" {
			t.Fatalf("%s: %v", in, err)
		}
	}
	if err := invoke(`{"platform":"meta_catalog","extra":{"config_id":"3333333333"},"api_version":"v26.0"}`); err != nil {
		t.Fatalf("public extras for an environment-held app: %v", err)
	}
	if app, ok, err := ports.MustGet[contracts.MetaApp](env.Deps.Ports).MetaAppConfig(ctx); err != nil || !ok || app.LoginConfigID != "3333333333" ||
		app.AppID != "987654321012" || app.AppSecret != "env-meta-app-secret-0001" || app.GraphVersion != "v26.0" {
		t.Fatalf("extras merged under the environment's app: %v %v %+v", ok, err, app)
	}
	if err := invoke(`{"platform":"daraz","extra":{"pii_role":"x"}}`); err != nil {
		t.Fatalf("extras before the platform's variables: %v", err)
	}
	raw, _ = ops.OpsAppCredentials(ctx)
	if err := json.Unmarshal(raw, &creds); err != nil {
		t.Fatal(err)
	}
	for _, c := range creds.Data {
		if c.Platform == commerce.PlatformDaraz && (c.Configured || c.Source != "none" || !c.Extras["pii_role"].Set || c.Extras["pii_role"].Source != "db") {
			t.Fatalf("daraz with extras but no app: %+v", c)
		}
	}
}

// D-1676 (CRED-2 review of 2026-12-22): Whop signs its deliveries with the ws_… webhook secret shown once when the
// webhook is created, not with the client secret, so the secret lives in the environment as OWLETLY_WHOP_WEBHOOK_SECRET
// and reaches connect's verifier through applyPlatformApp. Before the environment holds the app a live Whop webhook
// is refused; with it, the webhook secret verifies (the client secret too, the documented rotation fallback, whop.md
// §7) and any other key is refused. The account is unknown, so a verified delivery is acknowledged as ignored.
func TestPlatformEnvWhopWebhookSecret(t *testing.T) {
	env := testkit.NewWith(t, []module.Module{connect.New()}, []testkit.Option{testkit.WithIntegrationsMode(config.ModeLive)})
	body := []byte(`{"id":"msg_env01","type":"payment.succeeded","timestamp":"2026-12-22T10:00:00Z","account_id":"biz_unknown_env","data":{"id":"pay_env01"}}`)
	post := func(secret, id string) *httptest.ResponseRecorder {
		ts := strconv.FormatInt(env.Clock.Now().Unix(), 10)
		m := hmac.New(sha256.New, []byte(secret)) // a ws_… secret keys the HMAC as given (whop.md §7)
		m.Write([]byte(id + "." + ts + "."))
		m.Write(body)
		sig := "v1," + base64.StdEncoding.EncodeToString(m.Sum(nil))
		return env.Do(t, "POST", "/hooks/connect/whop", "", body, "webhook-id", id, "webhook-timestamp", ts, "webhook-signature", sig, "Content-Type", "application/json")
	}
	if rec := post("ws_env-whop-signing-0001", "msg_env01"); rec.Code != 401 {
		t.Fatalf("a Whop webhook before the environment holds the app: %d %s", rec.Code, rec.Body)
	}
	env.Deps.Integr.SetPlatformCredentials(config.PlatformCredentials{Whop: config.WhopApp{
		OAuthApp: config.OAuthApp{ClientID: "app_env", ClientSecret: "whop-client-secret-0001"}, WebhookSecret: "ws_env-whop-signing-0001"}})
	if rec := post("ws_env-whop-signing-0001", "msg_env02"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ignored"`) {
		t.Fatalf("signed with OWLETLY_WHOP_WEBHOOK_SECRET: %d %s", rec.Code, rec.Body)
	}
	if rec := post("whop-client-secret-0001", "msg_env03"); rec.Code != 200 {
		t.Fatalf("signed with the client secret (rotation fallback): %d %s", rec.Code, rec.Body)
	}
	for _, wrong := range []string{"ws_some-other-secret-0001", "", "app_env"} {
		if rec := post(wrong, "msg_env04"); rec.Code != 401 {
			t.Fatalf("signed with %q: %d %s", wrong, rec.Code, rec.Body)
		}
	}
	// the ops view names the variable and hints the secret, never shows it
	raw, err := ports.MustGet[contracts.ConnectOps](env.Deps.Ports).OpsAppCredentials(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "env-whop-signing") || strings.Contains(string(raw), "whop-client-secret") {
		t.Fatalf("a Whop secret reached the ops view: %s", raw)
	}
	var creds struct {
		Data []connect.OpsAppCredentialView `json:"data"`
	}
	if err := json.Unmarshal(raw, &creds); err != nil {
		t.Fatal(err)
	}
	for _, c := range creds.Data {
		if c.Platform == commerce.PlatformWhop && (!c.Configured || c.WebhookSecret.Env != "OWLETLY_WHOP_WEBHOOK_SECRET" || c.WebhookSecret.Hint != "••••0001" || c.WebhookSecret.Source != "platform_env") {
			t.Fatalf("whop ops view %+v", c)
		}
	}
}
