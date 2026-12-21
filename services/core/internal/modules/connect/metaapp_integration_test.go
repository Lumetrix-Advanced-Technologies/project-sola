package connect_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func setMetaApp(t *testing.T, env *testkit.Env, input string) {
	t.Helper()
	if _, err := env.Deps.Platform.Registry.Invoke(context.Background(), module.ActionCall{Key: connect.ActionSetAppCreds, Confirm: true,
		Input: []byte(input), Actor: audit.System("test")}, nil); err != nil {
		t.Fatal(err)
	}
}

// One Meta app (follow-up, 2026-12-04): the operator configures owletly's Meta app once, in connect's app credentials
// for meta_catalog (app id, secret, Facebook Login for Business config_id, whatsapp_config_id, verify_token); closer's
// one-click connect, webhook handshake and signatures read it there, and closer's own meta_* settings are only the
// development fallback.
func TestOneMetaAppConfiguration(t *testing.T) {
	t.Setenv("OWLETLY_CONNECT_META_APP_SECRET", "connect-meta-app-secret-0001")
	t.Setenv("OWLETLY_CONNECT_META_VERIFY_TOKEN", "connect-verify-token-0001")
	const metaApp = `{"platform":"meta_catalog","client_id":"424242","client_secret_env":"OWLETLY_CONNECT_META_APP_SECRET",
		"extra":{"config_id":"3333333333","whatsapp_config_id":"4444444444"},"extra_secret_env":{"verify_token":"OWLETLY_CONNECT_META_VERIFY_TOKEN"}}`

	t.Run("live start reads the app from connect", func(t *testing.T) {
		mods := []module.Module{closer.New(), connect.New()}
		database := testkit.NewDB(t, mods...)
		d := testkit.NewDeps(t, database, testkit.WithConfig(func(c *config.Config) { c.IntegrationsMode = config.ModeLive }))
		d.Integr = integrations.NewHub(integrations.Options{Mode: config.ModeLive, Clock: d.Clock, Log: testkit.Logger()})
		testkit.InitModules(t, d)
		env := &testkit.Env{DB: database, Deps: d, Clock: testkit.Clock(d), Tenant: testkit.NewTenant(t, database), Handler: app.NewHandler(d, nil)}
		owner := env.Token(t, "owner")
		if rec := env.Do(t, "POST", "/v1/connect/meta/facebook/start", owner, nil); rec.Code != 422 || testkit.ProblemCode(rec) != "meta_app_not_configured" {
			t.Fatalf("no app anywhere: %d %s", rec.Code, rec.Body.String())
		}
		// the development fallback: closer's own settings
		if _, err := env.Deps.Settings.Set(context.Background(), nil, "closer", map[string]any{"meta_app_id": "1111111111",
			"meta_app_secret": "dev-app-secret-0001", "meta_login_config_id": "2222222222", "meta_verify_token": "dev-verify"}, "test"); err != nil {
			t.Fatal(err)
		}
		st := testkit.JSON[contracts.MetaStart](t, env.Do(t, "POST", "/v1/connect/meta/facebook/start", owner, nil))
		if st.AppID != "1111111111" || st.ConfigID != "2222222222" {
			t.Fatalf("fallback start %+v", st)
		}
		if s := testkit.JSON[contracts.MetaConnectStatus](t, env.Do(t, "GET", "/v1/connect/meta", owner, nil)); s.AppSource != "closer_settings" || !s.AppReady {
			t.Fatalf("fallback status %+v", s)
		}
		// the operator's one Meta app in connect wins over the fallback for every Meta flow
		setMetaApp(t, env, metaApp)
		st = testkit.JSON[contracts.MetaStart](t, env.Do(t, "POST", "/v1/connect/meta/facebook/start", owner, nil))
		if st.AppID != "424242" || st.ConfigID != "3333333333" || st.LoginOptions["config_id"] != "3333333333" {
			t.Fatalf("facebook start %+v", st)
		}
		wa := testkit.JSON[contracts.MetaStart](t, env.Do(t, "POST", "/v1/connect/meta/whatsapp/start", owner, nil))
		if wa.AppID != "424242" || wa.ConfigID != "4444444444" {
			t.Fatalf("whatsapp start %+v", wa)
		}
		rec := env.Do(t, "GET", "/v1/connect/meta", owner, nil)
		if s := testkit.JSON[contracts.MetaConnectStatus](t, rec); s.AppSource != "connect_app_credentials" || !s.AppReady {
			t.Fatalf("status %+v", s)
		}
		for _, secret := range []string{"connect-meta-app-secret", "connect-verify-token", "dev-app-secret"} {
			if strings.Contains(rec.Body.String(), secret) {
				t.Fatalf("a secret reached the status: %s", secret)
			}
		}
		// the webhook handshake accepts connect's verify token (and still the fallback one)
		for tok, want := range map[string]int{"connect-verify-token-0001": 200, "dev-verify": 200, "nope": 403} {
			rec := env.Do(t, "GET", "/hooks/closer/meta?hub.mode=subscribe&hub.verify_token="+tok+"&hub.challenge=c123", "", nil)
			if rec.Code != want || want == 200 && rec.Body.String() != "c123" {
				t.Fatalf("handshake with %q: %d %s", tok, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("webhook signatures use connect's app secret", func(t *testing.T) {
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
			body := []byte(fmt.Sprintf(`{"object":"page","entry":[{"id":%q,"time":1764846000000,"messaging":[{"sender":{"id":"PSID-SIG"},`+
				`"recipient":{"id":%q},"timestamp":1764846000000,"message":{"mid":%q,"text":"hoodie ache?"}}]}]}`, pageID, pageID, mid))
			return env.Do(t, "POST", "/hooks/closer/meta", "", body, "X-Hub-Signature-256", channel.SignMeta(body, secret),
				"Content-Type", "application/json").Code
		}
		if code := post(channel.SimulatorAppSecret, "m.sig.1"); code != 200 {
			t.Fatalf("simulator secret before an app is configured: %d", code)
		}
		setMetaApp(t, env, metaApp)
		if code := post(channel.SimulatorAppSecret, "m.sig.2"); code != 401 {
			t.Fatalf("the simulator secret still verifies once the app is configured: %d", code)
		}
		if code := post("connect-meta-app-secret-0001", "m.sig.3"); code != 200 {
			t.Fatalf("connect's app secret: %d", code)
		}
	})
}
