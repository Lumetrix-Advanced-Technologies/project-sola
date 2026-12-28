package identity_test

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// WEB-4, EDGE-3: with OWLETLY_CONSOLE_URL set (a console on its own host, not app.<the checkout's domain>), the
// e-mailed links and the MCP OAuth consent redirect open that origin, not one guessed from OWLETLY_PUBLIC_BASE_URL.
func TestLinksFollowTheConsoleURL(t *testing.T) {
	const console = "https://console.example.net"
	mod := identity.New()
	env := testkit.NewWith(t, []module.Module{mod}, []testkit.Option{testkit.WithConfig(func(c *config.Config) {
		c.PublicBaseURL, c.ConsoleURL = "https://pay.owletly.test", console
	})})
	_, err := seed.Run(context.Background(), env.Deps)
	must.NoErr(t, err)
	notes := &recordingNotifier{}
	ports.ProvideAs[contracts.Notifier](env.Deps.Ports, "notify-test", notes)

	// the e-mail verification link of a self sign-up
	body := map[string]string{"tenant_name": "Sylhet Tea", "slug": "sylhet-tea", "email": "rumana@sylhet-tea.test", "password": "long-enough-pass", "name": "Rumana"}
	doFrom(t, env, nextIP()(), "POST", "/public/v1/identity/auth/signup", body)
	identity.WaitBackground(mod)
	sent := notes.of("email_verify")
	if len(sent) != 1 || !strings.HasPrefix(sent[0].Data["action_url"], console+"/verify?token=") {
		t.Fatalf("verification link %+v", sent)
	}

	// the consent screen of an MCP client's authorization
	e := &oauthEnv{Env: env, t: t, mod: mod.(*identity.Module), sa: mustScoped(t, env)}
	client := e.register(map[string]any{"redirect_uris": []string{claudeCallback}, "token_endpoint_auth_method": "none"})["client_id"].(string)
	p := newPKCE()
	q := url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {claudeCallback}, "state": {"st-1"},
		"code_challenge": {p.challenge}, "code_challenge_method": {"S256"}, "resource": {env.Deps.Config.APIBaseURL() + "/mcp"}}
	rec := e.Do(t, "GET", "/oauth/authorize?"+q.Encode(), "", nil)
	if loc := rec.Header().Get("Location"); rec.Code != 302 || !strings.HasPrefix(loc, console+"/oauth/consent?request=") {
		t.Fatalf("authorize: %d %q", rec.Code, loc)
	}
	health := func() module.Health { return mod.(module.HealthChecker).Health(context.Background()) }
	if h := health(); h.Status != module.HealthOK || h.Details["stale_console_urls"] != nil {
		t.Fatalf("health before: %+v", h)
	}

	// deploy §1.7: an oauth consent_url set by hand before the console moved still wins, and health names it
	_, err = env.Deps.Settings.Set(context.Background(), nil, identity.ModuleID, map[string]any{"oauth": map[string]any{"consent_url": "https://app.owletly.test"}}, "test")
	must.NoErr(t, err)
	rec = e.Do(t, "GET", "/oauth/authorize?"+q.Encode(), "", nil)
	if loc := rec.Header().Get("Location"); rec.Code != 302 || !strings.HasPrefix(loc, "https://app.owletly.test/oauth/consent?request=") {
		t.Fatalf("authorize with the override: %d %q", rec.Code, loc)
	}
	if h := health(); h.Status != module.HealthDegraded || fmt.Sprint(h.Details["stale_console_urls"]) != "[oauth.consent_url]" {
		t.Fatalf("health with the stale override: %+v", h)
	}
}
