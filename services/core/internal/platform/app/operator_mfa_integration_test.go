package app_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// A-13 (founders, 2026-12-07): the ops console needs a named operator whose session passed two-step login
// (OWLETLY_OPERATOR_MFA=required, the prod default), and optionally a client network on OWLETLY_OPS_ALLOWED_CIDRS.
func TestOpsConsoleNeedsOperatorTwoStepLogin(t *testing.T) {
	env := testkit.NewWith(t, []module.Module{identity.New(), ops.New()}, []testkit.Option{testkit.WithConfig(func(c *config.Config) {
		c.OperatorMFA = config.OperatorMFARequired
	})})
	if _, err := seed.Run(context.Background(), env.Deps); err != nil {
		t.Fatal(err)
	}
	const pw = "owletly-dev-password"
	code := func(body []byte) string {
		var p struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(body, &p)
		return p.Code
	}
	rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": identity.PlatformAdminEmail, "password": pw})
	testkit.Status(t, rec, 200)
	pwOnly := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
	}](t, rec).AccessToken
	rec = env.Do(t, "GET", "/ops/v1/system", pwOnly, nil)
	if rec.Code != 403 || code(rec.Body.Bytes()) != "mfa_required" {
		t.Fatalf("ops with a password-only operator session: %d %s", rec.Code, rec.Body)
	}
	// a workspace owner never reaches ops, with or without two-step login
	rec = env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "owner@dhakathreads.test", "password": pw})
	owner := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
	}](t, rec).AccessToken
	if rec := env.Do(t, "GET", "/ops/v1/system", owner, nil); rec.Code != 403 || code(rec.Body.Bytes()) != "platform_admin_required" {
		t.Fatalf("owner on ops: %d %s", rec.Code, rec.Body)
	}
	// set up two-step login, then ops opens
	rec = env.Do(t, "POST", "/v1/identity/mfa/totp/setup", pwOnly, map[string]string{"password": pw})
	testkit.Status(t, rec, 200)
	secret := testkit.JSON[identity.TOTPSetup](t, rec).Secret
	c, _ := auth.TOTPCode(secret, env.Clock.Now())
	rec = env.Do(t, "POST", "/v1/identity/mfa/totp/enable", pwOnly, map[string]string{"code": c})
	testkit.Status(t, rec, 200)
	mfa := testkit.JSON[identity.TOTPEnabled](t, rec).Session.AccessToken
	testkit.Status(t, env.Do(t, "GET", "/ops/v1/system", mfa, nil), 200)
	// the password-only session stays locked out
	if rec := env.Do(t, "GET", "/ops/v1/system", pwOnly, nil); rec.Code != 403 {
		t.Fatalf("password-only session after set-up: %d", rec.Code)
	}

	// OWLETLY_OPS_ALLOWED_CIDRS: outside the allowed network ops answers 403 before authentication
	env.Deps.Config.OpsAllowedCIDRs = []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")}
	h := app.NewHandler(env.Deps, nil)
	get := func(forwarded string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/ops/v1/system", nil)
		req.RemoteAddr = "127.0.0.1:40000" // the local reverse proxy (Caddy)
		req.Header.Set("Authorization", "Bearer "+mfa)
		req.Header.Set("X-Forwarded-For", forwarded)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := get("198.51.100.4"); rec.Code != 403 || code(rec.Body.Bytes()) != "network_not_allowed" {
		t.Fatalf("ops from outside the allowed network: %d %s", rec.Code, rec.Body)
	}
	testkit.Status(t, get("203.0.113.20"), 200)
}
