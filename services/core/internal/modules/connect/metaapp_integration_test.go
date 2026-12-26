package connect_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// setMetaExtras stores the public configuration of Owletly's Meta app in connect (connect.set_app_extras for
// meta_catalog): the Facebook Login for Business and WhatsApp Embedded Signup configuration ids, an api_version.
func setMetaExtras(t *testing.T, env *testkit.Env, input string) {
	t.Helper()
	_, err := env.Deps.Platform.Registry.Invoke(context.Background(), module.ActionCall{Key: connect.ActionSetAppExtras, Confirm: true,
		Input: []byte(input), Actor: audit.System("test")}, nil)
	must.NoErr(t, err)
}

// metaEnvApp is Owletly's Meta app as the server environment holds it (OWLETLY_META_*, D-1676).
var metaEnvApp = config.PlatformCredentials{Meta: config.MetaApp{AppID: "424242", AppSecret: "env-meta-app-secret-0001", VerifyToken: "env-verify-token-0001"}}

// One Meta app (2026-12-04; D-1676 since 2026-12-22): the app itself — id, secret, verify token — comes from the
// server environment and from nowhere else; connect keeps its public configuration ids (connect.set_app_extras for
// meta_catalog), which win over closer's own meta_login_config_id / whatsapp_signup_config_id development fallback.
// closer's one-click connect, webhook handshake and signatures read the one app.
func TestOneMetaAppConfiguration(t *testing.T) {
	const metaExtras = `{"platform":"meta_catalog","extra":{"config_id":"3333333333","whatsapp_config_id":"4444444444"}}`

	t.Run("live start reads the app from the environment and the configuration from connect", func(t *testing.T) {
		mods := []module.Module{closer.New(), connect.New()}
		database := testkit.NewDB(t, mods...)
		env := testkit.Start(t, database, testkit.NewDeps(t, database, testkit.WithIntegrationsMode(config.ModeLive)))
		d := env.Deps
		owner := env.Token(t, "owner")
		if rec := env.Do(t, "POST", "/v1/connect/meta/facebook/start", owner, nil); rec.Code != 422 || testkit.ProblemCode(rec) != "meta_app_not_configured" {
			t.Fatalf("no app anywhere: %d %s", rec.Code, rec.Body.String())
		}
		// closer's own settings hold a public app id and configuration id, but no secret can live there: still no app
		_, err := env.Deps.Settings.Set(context.Background(), nil, "closer", map[string]any{"meta_app_id": "1111111111", "meta_login_config_id": "2222222222"}, "test")
		must.NoErr(t, err)
		if rec := env.Do(t, "POST", "/v1/connect/meta/facebook/start", owner, nil); rec.Code != 422 || testkit.ProblemCode(rec) != "meta_app_not_configured" {
			t.Fatalf("closer settings without the environment's app: %d %s", rec.Code, rec.Body.String())
		}
		// the environment's app: closer's configuration id is the fallback while connect holds none
		d.Integr.SetPlatformCredentials(metaEnvApp)
		st := testkit.JSON[contracts.MetaStart](t, env.Do(t, "POST", "/v1/connect/meta/facebook/start", owner, nil))
		if st.AppID != "424242" || st.ConfigID != "2222222222" {
			t.Fatalf("environment app with closer's configuration %+v", st)
		}
		// connect's configuration ids win for every Meta flow
		setMetaExtras(t, env, metaExtras)
		st = testkit.JSON[contracts.MetaStart](t, env.Do(t, "POST", "/v1/connect/meta/facebook/start", owner, nil))
		if st.AppID != "424242" || st.ConfigID != "3333333333" || st.LoginOptions["config_id"] != "3333333333" {
			t.Fatalf("facebook start %+v", st)
		}
		wa := testkit.JSON[contracts.MetaStart](t, env.Do(t, "POST", "/v1/connect/meta/whatsapp/start", owner, nil))
		if wa.AppID != "424242" || wa.ConfigID != "4444444444" {
			t.Fatalf("whatsapp start %+v", wa)
		}
		rec := env.Do(t, "GET", "/v1/connect/meta", owner, nil)
		if s := testkit.JSON[contracts.MetaConnectStatus](t, rec); s.AppSource != "platform_env" || !s.AppReady {
			t.Fatalf("status %+v", s)
		}
		for _, secret := range []string{"env-meta-app-secret", "env-verify-token"} {
			if strings.Contains(rec.Body.String(), secret) {
				t.Fatalf("a secret reached the status: %s", secret)
			}
		}
		// the webhook handshake accepts the environment's verify token and nothing else
		verifyHandshake(t, env, "env-verify-token-0001")
	})

	t.Run("webhook signatures use the environment's app secret", func(t *testing.T) {
		env := testkit.New(t, closer.New(), connect.New())
		owner := env.Token(t, "owner")
		status := connectMetaSim(t, env, owner)
		post := metaHookPost(t, env, status, "PSID-SIG")
		if code := post(channel.SimulatorAppSecret, "m.sig.1"); code != 200 {
			t.Fatalf("simulator secret before an app is configured: %d", code)
		}
		env.Deps.Integr.SetPlatformCredentials(metaEnvApp)
		if code := post(channel.SimulatorAppSecret, "m.sig.2"); code != 401 {
			t.Fatalf("the simulator secret still verifies once the app is configured: %d", code)
		}
		if code := post("env-meta-app-secret-0001", "m.sig.3"); code != 200 {
			t.Fatalf("the environment's app secret: %d", code)
		}
	})
}

// metaHookPost posts a Messenger message from sender to the connected page's webhook, signed with a secret, and answers
// the status of the hook's reply.
func metaHookPost(t *testing.T, env *testkit.Env, status contracts.MetaConnectStatus, sender string) func(secret, mid string) int {
	var pageID string
	for _, a := range status.Assets {
		if a.Channel == "messenger" {
			pageID = a.AccountID
		}
	}
	return func(secret, mid string) int {
		body := []byte(fmt.Sprintf(`{"object":"page","entry":[{"id":%q,"time":1764846000000,"messaging":[{"sender":{"id":%q},`+
			`"recipient":{"id":%q},"timestamp":1764846000000,"message":{"mid":%q,"text":"hoodie ache?"}}]}]}`, pageID, sender, pageID, mid))
		return env.Do(t, "POST", "/hooks/closer/meta", "", body, "X-Hub-Signature-256", channel.SignMeta(body, secret),
			"Content-Type", "application/json").Code
	}
}

// verifyHandshake checks Meta's subscription handshake takes the verify token ok and refuses any other.
func verifyHandshake(t *testing.T, env *testkit.Env, ok string) {
	t.Helper()
	for tok, want := range map[string]int{ok: 200, "dev-verify": 403, "nope": 403} {
		rec := env.Do(t, "GET", "/hooks/closer/meta?hub.mode=subscribe&hub.verify_token="+tok+"&hub.challenge=c123", "", nil)
		if rec.Code != want || want == 200 && rec.Body.String() != "c123" {
			t.Fatalf("handshake with %q: %d %s", tok, rec.Code, rec.Body.String())
		}
	}
}
