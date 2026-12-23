package identity_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// envWith is a seeded identity environment with a config tweak.
func envWith(t *testing.T, cfg func(*config.Config)) *testkit.Env {
	t.Helper()
	env := testkit.NewWith(t, []module.Module{identity.New()}, []testkit.Option{testkit.WithConfig(cfg)})
	if _, err := seed.Run(context.Background(), env.Deps); err != nil {
		t.Fatalf("seed: %v", err)
	}
	return env
}

func invoke(t *testing.T, env *testkit.Env, key string, input any) (map[string]any, error) {
	t.Helper()
	raw, _ := json.Marshal(input)
	res, err := env.Deps.Platform.Registry.Invoke(context.Background(), module.ActionCall{Key: key, Input: raw, Confirm: true,
		Actor: audit.System("test")}, nil)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(res)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out, nil
}

func problemCode(t *testing.T, body []byte) string {
	t.Helper()
	var p struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &p)
	return p.Code
}

type challenge struct {
	MFARequired bool     `json:"mfa_required"`
	MFAToken    string   `json:"mfa_token"`
	Methods     []string `json:"mfa_methods"`
	AccessToken string   `json:"access_token"`
}

// enableTwoStep runs the self-service set-up for a signed-in person and returns the secret and recovery codes.
func enableTwoStep(t *testing.T, env *testkit.Env, token, password string) (string, []string, string) {
	t.Helper()
	rec := env.Do(t, "POST", "/v1/identity/mfa/totp/setup", token, map[string]string{"password": "wrong-password-0"})
	if rec.Code != 401 {
		t.Fatalf("set-up without the right password: %d %s", rec.Code, rec.Body)
	}
	rec = env.Do(t, "POST", "/v1/identity/mfa/totp/setup", token, map[string]string{"password": password})
	testkit.Status(t, rec, 200)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("the secret is cacheable: %q", rec.Header().Get("Cache-Control"))
	}
	setup := testkit.JSON[identity.TOTPSetup](t, rec)
	if len(setup.Secret) != 32 || !strings.HasPrefix(setup.OTPAuthURL, "otpauth://totp/Owletly:") || setup.Issuer != "Owletly" {
		t.Fatalf("setup %+v", setup)
	}
	// a wrong code does not enable it
	rec = env.Do(t, "POST", "/v1/identity/mfa/totp/enable", token, map[string]string{"code": "000000"})
	if rec.Code != 401 || problemCode(t, rec.Body.Bytes()) != "invalid_code" {
		t.Fatalf("wrong code: %d %s", rec.Code, rec.Body)
	}
	code, _ := auth.TOTPCode(setup.Secret, env.Clock.Now())
	rec = env.Do(t, "POST", "/v1/identity/mfa/totp/enable", token, map[string]string{"code": code})
	testkit.Status(t, rec, 200)
	en := testkit.JSON[identity.TOTPEnabled](t, rec)
	if len(en.RecoveryCodes) != auth.RecoveryCodeCount || en.Session.AccessToken == "" || !en.Session.MFA {
		t.Fatalf("enabled %+v", en)
	}
	return setup.Secret, en.RecoveryCodes, en.Session.AccessToken
}

// Two-step login (A-13, security.md §3.1): set-up, sign-in with a TOTP code (once per step), recovery codes (once),
// the challenge's limits, and switching it off.
func TestTwoStepLogin(t *testing.T) {
	env := seeded(t)
	const email = "owner@dhakathreads.test"
	s := login(t, env, email, pw)
	secret, codes, mfaToken := enableTwoStep(t, env, s.AccessToken, pw)
	rec := env.Do(t, "GET", "/v1/identity/mfa", mfaToken, nil)
	st := testkit.JSON[identity.MFAStatus](t, rec)
	if !st.TwoStepEnabled || !st.SessionMFA || st.RecoveryCodesLeft != 10 || st.Required {
		t.Fatalf("status %+v", st)
	}
	// the secret is sealed at rest, never stored in clear
	var sealed string
	if err := env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT totp_secret_sealed FROM identity.users WHERE email=$1`, email).Scan(&sealed)
	}); err != nil || sealed == "" || strings.Contains(sealed, secret) {
		t.Fatalf("stored secret %q %v", sealed, err)
	}

	// the password alone no longer signs in: a challenge, no token
	env.Clock.Advance(2 * time.Minute)
	rec = env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": pw})
	testkit.Status(t, rec, 200)
	ch := testkit.JSON[challenge](t, rec)
	if !ch.MFARequired || ch.AccessToken != "" || !strings.HasPrefix(ch.MFAToken, "owletly_mfa_") || len(ch.Methods) != 2 {
		t.Fatalf("challenge %+v", ch)
	}
	if strings.Contains(rec.Body.String(), "dhaka-threads") {
		t.Fatalf("the challenge leaks the account's workspaces: %s", rec.Body)
	}
	mfa := func(body map[string]string) (int, string, session) {
		rec := env.Do(t, "POST", "/public/v1/identity/auth/mfa", "", body)
		var s session
		_ = json.Unmarshal(rec.Body.Bytes(), &s)
		return rec.Code, problemCode(t, rec.Body.Bytes()), s
	}
	if c, code, _ := mfa(map[string]string{"mfa_token": ch.MFAToken, "code": "123456"}); c != 401 || code != "invalid_code" {
		t.Fatalf("wrong code: %d %s", c, code)
	}
	good, _ := auth.TOTPCode(secret, env.Clock.Now())
	c, _, sess := mfa(map[string]string{"mfa_token": ch.MFAToken, "code": good})
	if c != 200 || sess.AccessToken == "" || sess.Tenant == nil || sess.Tenant.Slug != seed.DemoTenantSlug {
		t.Fatalf("second step: %d %+v", c, sess)
	}
	me := testkit.JSON[struct {
		SessionMFA bool `json:"session_mfa"`
	}](t, env.Do(t, "GET", "/v1/identity/me", sess.AccessToken, nil))
	if !me.SessionMFA {
		t.Fatal("GET /me does not report the two-step session")
	}
	// the challenge is spent, and the same TOTP step is refused on a new challenge (replay)
	if c, code, _ := mfa(map[string]string{"mfa_token": ch.MFAToken, "code": good}); c != 401 || code != "mfa_challenge_expired" {
		t.Fatalf("spent challenge: %d %s", c, code)
	}
	ch2 := testkit.JSON[challenge](t, env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": pw}))
	if c, code, _ := mfa(map[string]string{"mfa_token": ch2.MFAToken, "code": good}); c != 401 || code != "invalid_code" {
		t.Fatalf("replayed TOTP step: %d %s", c, code)
	}
	// a recovery code works once
	if c, _, s := mfa(map[string]string{"mfa_token": ch2.MFAToken, "recovery_code": strings.ToUpper(codes[0])}); c != 200 || s.AccessToken == "" {
		t.Fatalf("recovery code: %d", c)
	}
	ch3 := testkit.JSON[challenge](t, env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": pw}))
	if c, code, _ := mfa(map[string]string{"mfa_token": ch3.MFAToken, "recovery_code": codes[0]}); c != 401 || code != "invalid_code" {
		t.Fatalf("reused recovery code: %d %s", c, code)
	}
	// both or neither code: 400; five wrong codes end the challenge
	if c, _, _ := mfa(map[string]string{"mfa_token": ch3.MFAToken, "code": good, "recovery_code": codes[1]}); c != 400 {
		t.Fatalf("two codes: %d", c)
	}
	for i := 0; i < 5; i++ {
		mfa(map[string]string{"mfa_token": ch3.MFAToken, "code": "000000"})
	}
	env.Clock.Advance(time.Minute)
	fresh, _ := auth.TOTPCode(secret, env.Clock.Now())
	if c, code, _ := mfa(map[string]string{"mfa_token": ch3.MFAToken, "code": fresh}); c != 401 || code != "mfa_challenge_expired" {
		t.Fatalf("challenge after too many codes: %d %s", c, code)
	}
	// a challenge expires after 5 minutes
	ch4 := testkit.JSON[challenge](t, env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": pw}))
	env.Clock.Advance(6 * time.Minute)
	late, _ := auth.TOTPCode(secret, env.Clock.Now())
	if c, code, _ := mfa(map[string]string{"mfa_token": ch4.MFAToken, "code": late}); c != 401 || code != "mfa_challenge_expired" {
		t.Fatalf("expired challenge: %d %s", c, code)
	}

	// new recovery codes need a current code and replace the old ones
	env.Clock.Advance(time.Minute)
	now, _ := auth.TOTPCode(secret, env.Clock.Now())
	rec = env.Do(t, "POST", "/v1/identity/mfa/recovery-codes", mfaToken, map[string]string{"code": now})
	testkit.Status(t, rec, 200)
	fresh2 := testkit.JSON[struct {
		Codes []string `json:"recovery_codes"`
	}](t, rec).Codes
	if len(fresh2) != 10 || fresh2[0] == codes[1] {
		t.Fatalf("regenerated %v", fresh2)
	}
	ch5 := testkit.JSON[challenge](t, env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": pw}))
	if c, _, _ := mfa(map[string]string{"mfa_token": ch5.MFAToken, "recovery_code": codes[2]}); c != 401 {
		t.Fatalf("an old recovery code survived regeneration: %d", c)
	}

	// switching it off needs the password and a second factor; then the password alone signs in again
	rec = env.Do(t, "POST", "/v1/identity/mfa/totp/disable", mfaToken, map[string]string{"password": pw})
	if rec.Code != 400 {
		t.Fatalf("disable without a code: %d", rec.Code)
	}
	rec = env.Do(t, "POST", "/v1/identity/mfa/totp/disable", mfaToken, map[string]string{"password": pw, "recovery_code": fresh2[0]})
	testkit.Status(t, rec, 204)
	if s := login(t, env, email, pw); s.AccessToken == "" {
		t.Fatal("password sign-in after switching two-step login off")
	}
}

// A-13: with OWLETLY_OPERATOR_MFA=required an operator's password-only session is an ordinary user's — no support
// access to other workspaces — until two-step login; operators cannot switch it off themselves.
func TestOperatorsNeedTwoStepLogin(t *testing.T) {
	env := envWith(t, func(c *config.Config) { c.OperatorMFA = config.OperatorMFARequired })
	s := login(t, env, identity.PlatformAdminEmail, pw)
	m := testkit.JSON[struct {
		PlatformAdmin       bool `json:"platform_admin"`
		OperatorMFARequired bool `json:"operator_mfa_required"`
	}](t, env.Do(t, "GET", "/v1/identity/me", s.AccessToken, nil))
	if m.PlatformAdmin || !m.OperatorMFARequired {
		t.Fatalf("operator without two-step login: %+v", m)
	}
	rec := env.Do(t, "POST", "/v1/identity/auth/switch-tenant", s.AccessToken, map[string]string{"tenant_slug": seed.DemoTenantSlug})
	if rec.Code != 403 || problemCode(t, rec.Body.Bytes()) != "mfa_required" {
		t.Fatalf("support access without two-step login: %d %s", rec.Code, rec.Body)
	}
	// support access with a token minted before (token claim pa, no mfa) is refused by the authenticator too
	tok, _, _ := env.Deps.Platform.Tokens.Issue(auth.TokenInput{UserID: userID(t, env, identity.PlatformAdminEmail), TenantID: tenantID(t, env),
		Roles: []string{"admin"}, PlatformAdmin: true})
	if rec := env.Do(t, "GET", "/v1/identity/users", tok, nil); rec.Code != 401 {
		t.Fatalf("support access with a password-only token: %d", rec.Code)
	}
	_, _, mfaTok := enableTwoStep(t, env, s.AccessToken, pw)
	m = testkit.JSON[struct {
		PlatformAdmin       bool `json:"platform_admin"`
		OperatorMFARequired bool `json:"operator_mfa_required"`
	}](t, env.Do(t, "GET", "/v1/identity/me", mfaTok, nil))
	if !m.PlatformAdmin || m.OperatorMFARequired {
		t.Fatalf("operator after two-step login: %+v", m)
	}
	rec = env.Do(t, "POST", "/v1/identity/auth/switch-tenant", mfaTok, map[string]string{"tenant_slug": seed.DemoTenantSlug})
	testkit.Status(t, rec, 200)
	if sup := testkit.JSON[session](t, rec); sup.Tenant == nil || sup.Tenant.ID != tenantID(t, env) {
		t.Fatalf("support session %+v", sup)
	}
	rec = env.Do(t, "POST", "/v1/identity/mfa/totp/disable", mfaTok, map[string]string{"password": pw, "code": "000000"})
	if rec.Code != 409 || problemCode(t, rec.Body.Bytes()) != "two_step_required" {
		t.Fatalf("operator switched two-step login off: %d %s", rec.Code, rec.Body)
	}
	// another operator resets it (lost phone)
	if out, err := invoke(t, env, identity.ActionResetTwoStep, map[string]string{"email": identity.PlatformAdminEmail}); err != nil || out["two_step_enabled"] != false {
		t.Fatalf("reset: %v %v", out, err)
	}
	if s := login(t, env, identity.PlatformAdminEmail, pw); s.AccessToken == "" {
		t.Fatal("password sign-in after the reset")
	}
}

func userID(t *testing.T, env *testkit.Env, email string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT id FROM identity.users WHERE email=$1`, email).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func tenantID(t *testing.T, env *testkit.Env) uuid.UUID {
	t.Helper()
	tn, err := env.Deps.Platform.Tenancy.TenantBySlug(context.Background(), seed.DemoTenantSlug)
	if err != nil {
		t.Fatal(err)
	}
	return tn.ID
}

// A-14: while the access list is on only listed emails and operators sign in, sign-up is closed, and a person taken
// off the list loses their session. OWLETLY_ALPHA=1 forces it on.
func TestAccessAllowlist(t *testing.T) {
	env := seeded(t)
	const owner, sales = "owner@dhakathreads.test", "sales@dhakathreads.test"
	ownerSess := login(t, env, owner, pw)
	// off by default (dev): everyone signs in, sign-up follows allow_self_signup
	list, err := invoke(t, env, identity.ActionAllowlistList, map[string]any{})
	if err != nil || list["enabled"] != false {
		t.Fatalf("list %v %v", list, err)
	}
	// on
	if _, err := env.Deps.Settings.Set(context.Background(), nil, identity.ModuleID, map[string]any{"access_allowlist": true}, "test"); err != nil {
		t.Fatal(err)
	}
	rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": sales, "password": pw})
	if rec.Code != 403 || problemCode(t, rec.Body.Bytes()) != "access_not_allowlisted" {
		t.Fatalf("unlisted sign-in: %d %s", rec.Code, rec.Body)
	}
	// sign-up creates nothing while the list is on: the address goes to the waiting list for the operators (beta E3,
	// TestSignupWhileInviteOnlyJoinsTheWaitlist)
	rec = env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "New Shop", "slug": "new-shop-al",
		"email": "new@shop.test", "password": "long-enough-password", "name": "N"})
	if rec.Code != 202 || !strings.Contains(rec.Body.String(), `"waitlisted":true`) {
		t.Fatalf("sign-up while invite-only: %d %s", rec.Code, rec.Body)
	}
	if _, err := env.Deps.Platform.Tenancy.TenantBySlug(context.Background(), "new-shop-al"); err == nil {
		t.Fatal("sign-up while invite-only created a workspace")
	}
	// operators are never blocked
	if s := login(t, env, identity.PlatformAdminEmail, pw); s.AccessToken == "" {
		t.Fatal("operator blocked by the access list")
	}
	// the owner's existing session ends (principal cache TTL), and comes back once listed
	env.Clock.Advance(time.Minute)
	if rec := env.Do(t, "GET", "/v1/identity/me", ownerSess.AccessToken, nil); rec.Code != 401 || problemCode(t, rec.Body.Bytes()) != "access_not_allowlisted" {
		t.Fatalf("unlisted session kept working: %d %s", rec.Code, rec.Body)
	}
	out, err := invoke(t, env, identity.ActionAllowlistAdd, map[string]any{"emails": []string{" OWNER@dhakathreads.test", owner, sales}, "note": "Dhaka Threads team"})
	if err != nil || out["added"].(float64) != 2 || out["enabled"] != true {
		t.Fatalf("add %v %v", out, err)
	}
	if rec := env.Do(t, "GET", "/v1/identity/me", ownerSess.AccessToken, nil); rec.Code != 200 {
		t.Fatalf("listed owner's session: %d", rec.Code)
	}
	if s := login(t, env, sales, pw); s.AccessToken == "" {
		t.Fatal("listed sales user refused")
	}
	if _, err := invoke(t, env, identity.ActionAllowlistAdd, map[string]any{"emails": []string{"not-an-email"}}); err == nil {
		t.Fatal("a bad email was listed")
	}
	if out, err := invoke(t, env, identity.ActionAllowlistRemove, map[string]any{"emails": []string{sales}}); err != nil || out["removed"].(float64) != 1 {
		t.Fatalf("remove %v %v", out, err)
	}
	if rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": sales, "password": pw}); rec.Code != 403 {
		t.Fatalf("removed email signed in: %d", rec.Code)
	}
	// API keys stop working with their creator's access (phase-1 review, 2026-12-07: a tester taken off the list used
	// to keep full API access through any key they had made) and work again when the creator is listed again
	key := testkit.JSON[identity.CreatedKey](t, env.Do(t, "POST", "/v1/identity/api-keys", ownerSess.AccessToken,
		map[string]any{"name": "shop", "roles": []string{"viewer"}}))
	if rec := env.Do(t, "GET", "/v1/identity/me", key.Secret, nil); rec.Code != 200 {
		t.Fatalf("a listed owner's key: %d", rec.Code)
	}
	if _, err := invoke(t, env, identity.ActionAllowlistRemove, map[string]any{"emails": []string{owner}}); err != nil {
		t.Fatal(err)
	}
	if rec := env.Do(t, "GET", "/v1/identity/me", key.Secret, nil); rec.Code != 401 || problemCode(t, rec.Body.Bytes()) != "api_key_creator_not_allowlisted" {
		t.Fatalf("the key of a creator taken off the list kept working: %d %s", rec.Code, rec.Body)
	}
	if _, err := invoke(t, env, identity.ActionAllowlistAdd, map[string]any{"emails": []string{owner}}); err != nil {
		t.Fatal(err)
	}
	if rec := env.Do(t, "GET", "/v1/identity/me", key.Secret, nil); rec.Code != 200 {
		t.Fatalf("the key did not come back with its creator: %d", rec.Code)
	}
	// with the list off again, keys of unlisted creators work as before (the API stays public)
	if _, err := env.Deps.Settings.Set(context.Background(), nil, identity.ModuleID, map[string]any{"access_allowlist": false}, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(t, env, identity.ActionAllowlistRemove, map[string]any{"emails": []string{owner}}); err != nil {
		t.Fatal(err)
	}
	if rec := env.Do(t, "GET", "/v1/identity/me", key.Secret, nil); rec.Code != 200 {
		t.Fatalf("list off: %d", rec.Code)
	}
}

func TestAlphaForcesTheAccessList(t *testing.T) {
	env := envWith(t, func(c *config.Config) { c.Alpha = true })
	rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "owner@dhakathreads.test", "password": pw})
	if rec.Code != 403 || problemCode(t, rec.Body.Bytes()) != "access_not_allowlisted" {
		t.Fatalf("alpha without the list: %d %s", rec.Code, rec.Body)
	}
	if _, err := env.Deps.Settings.Set(context.Background(), nil, identity.ModuleID, map[string]any{"access_allowlist": false}, "test"); err != nil {
		t.Fatal(err)
	}
	if rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "owner@dhakathreads.test", "password": pw}); rec.Code != 403 {
		t.Fatalf("the setting switched the alpha's access list off: %d", rec.Code)
	}
	list, _ := invoke(t, env, identity.ActionAllowlistList, map[string]any{})
	if list["enabled"] != true || list["forced_by_alpha"] != true {
		t.Fatalf("list %v", list)
	}
}

type fakeInvitations struct{ sent []contracts.Invitation }

func (f *fakeInvitations) SendInvitation(_ context.Context, _ uuid.UUID, in contracts.Invitation) (contracts.InvitationResult, error) {
	f.sent = append(f.sent, in)
	return contracts.InvitationResult{Sent: true, Channel: "email"}, nil
}

// A-13 / A-27: `owletly admin create` makes named operators (at most OWLETLY_OPS_MAX_ADMINS) with a one-time password
// shown once — or sent through contracts.Invitations once a notifications module provides it — that the person must
// replace.
func TestCreatePlatformAdmin(t *testing.T) {
	env := envWith(t, func(c *config.Config) { c.OpsMaxAdmins = 2 })
	out, err := invoke(t, env, identity.ActionCreatePlatformAdmin, map[string]any{"email": "Rahim@Owletly.test", "name": "Rahim"})
	if err != nil || out["created"] != true || out["operators"].(float64) != 2 {
		t.Fatalf("create: %v %v", out, err)
	}
	temp, _ := out["temporary_password"].(string)
	if len(temp) != 20 {
		t.Fatalf("one-time password %q", temp)
	}
	s := login(t, env, "rahim@owletly.test", temp)
	if !s.User.IsPlatformAdmin {
		t.Fatal("not an operator")
	}
	mustChange := testkit.JSON[struct {
		User struct {
			PasswordChangeRequired bool `json:"password_change_required"`
		} `json:"user"`
	}](t, env.Do(t, "GET", "/v1/identity/me", s.AccessToken, nil))
	if !mustChange.User.PasswordChangeRequired {
		t.Fatal("a one-time password does not ask for a new one")
	}
	rec := env.Do(t, "POST", "/v1/identity/auth/change-password", s.AccessToken, map[string]string{"current_password": temp, "new_password": "short"})
	if rec.Code != 400 {
		t.Fatalf("short new password: %d", rec.Code)
	}
	rec = env.Do(t, "POST", "/v1/identity/auth/change-password", s.AccessToken, map[string]string{"current_password": "wrong", "new_password": "a-long-new-password-1"})
	if rec.Code != 401 {
		t.Fatalf("wrong current password: %d", rec.Code)
	}
	rec = env.Do(t, "POST", "/v1/identity/auth/change-password", s.AccessToken, map[string]string{"current_password": temp, "new_password": "a-long-new-password-1"})
	testkit.Status(t, rec, 204)
	s = login(t, env, "rahim@owletly.test", "a-long-new-password-1")
	if s.AccessToken == "" {
		t.Fatal("new password refused")
	}
	// the limit (2 here, 3 by default): the seeded ops@ plus Rahim
	if _, err := invoke(t, env, identity.ActionCreatePlatformAdmin, map[string]any{"email": "third@owletly.test", "name": "Third"}); err == nil ||
		!strings.Contains(err.Error(), "operator") {
		t.Fatalf("a third operator over the limit: %v", err)
	}
	// re-running for an existing operator changes nothing and needs no slot
	if out, err := invoke(t, env, identity.ActionCreatePlatformAdmin, map[string]any{"email": "rahim@owletly.test", "name": "Rahim"}); err != nil ||
		out["created"] == true || out["temporary_password"] != nil {
		t.Fatalf("idempotent re-run: %v %v", out, err)
	}
	// with a notifications module the password is sent, not shown
	inv := &fakeInvitations{}
	ports.ProvideAs[contracts.Invitations](env.Deps.Ports, "notify-test", inv)
	out, err = invoke(t, env, identity.ActionCreatePlatformAdmin, map[string]any{"email": "fourth@owletly.test", "name": "Fourth", "allow_over_limit": true})
	if err != nil || out["invitation_sent"] != true || out["temporary_password"] != nil || len(inv.sent) != 1 ||
		inv.sent[0].Kind != contracts.InvitationPlatformAdmin || len(inv.sent[0].TemporaryPassword) != 20 {
		t.Fatalf("invited operator: %v %v %+v", out, err, inv.sent)
	}
	b, _ := json.Marshal(inv.sent[0])
	if strings.Contains(string(b), inv.sent[0].TemporaryPassword) {
		t.Fatal("an invitation serialises its password")
	}
	admins, _ := invoke(t, env, identity.ActionListPlatformAdmins, map[string]any{})
	if len(admins["operators"].([]any)) != 3 {
		t.Fatalf("operators %v", admins)
	}
}

// BUG-0852: an operator's two-step reset (identity.reset_two_step, `owletly admin reset-two-step`) is announced to the
// person through contracts.Invitations (kind two_step_reset: a "not me → security@" notice, never a password). Without
// a notifications module the reset still works and says nobody was told; resetting an account whose two-step login
// is already off announces nothing.
func TestResetTwoStepTellsThePerson(t *testing.T) {
	env := seeded(t)
	const email = "owner@dhakathreads.test"
	s := login(t, env, email, pw)
	enableTwoStep(t, env, s.AccessToken, pw)
	out, err := invoke(t, env, identity.ActionResetTwoStep, map[string]string{"email": email})
	if err != nil || out["two_step_enabled"] != false || out["was_enabled"] != true || out["notice_sent"] != false {
		t.Fatalf("reset without a notifications module: %v %v", out, err)
	}

	env.Clock.Advance(2 * time.Minute)
	s = login(t, env, email, pw) // the password alone signs in again
	enableTwoStep(t, env, s.AccessToken, pw)
	inv := &fakeInvitations{}
	ports.ProvideAs[contracts.Invitations](env.Deps.Ports, "notify-test", inv)
	out, err = invoke(t, env, identity.ActionResetTwoStep, map[string]string{"email": " Owner@DhakaThreads.test "})
	if err != nil || out["two_step_enabled"] != false || out["notice_sent"] != true || len(inv.sent) != 1 {
		t.Fatalf("reset with a notifications module: %v %v %+v", out, err, inv.sent)
	}
	if n := inv.sent[0]; n.Kind != contracts.InvitationTwoStepReset || n.Email != email || n.Name == "" || n.TemporaryPassword != "" {
		t.Fatalf("notice %+v", n)
	}
	if s := login(t, env, email, pw); s.AccessToken == "" {
		t.Fatal("password sign-in after the reset")
	}

	out, err = invoke(t, env, identity.ActionResetTwoStep, map[string]string{"email": email})
	if err != nil || out["was_enabled"] != false || out["notice_sent"] != false || len(inv.sent) != 1 {
		t.Fatalf("reset of an account without two-step login: %v %v %+v", out, err, inv.sent)
	}
}

// connect.rewrap_secrets re-seals two-step secrets too (identity provides contracts.IdentitySealedSecrets).
func TestTwoStepSecretsAreRewrapped(t *testing.T) {
	env := seeded(t)
	s := login(t, env, "owner@dhakathreads.test", pw)
	enableTwoStep(t, env, s.AccessToken, pw)
	p, err := ports.Get[contracts.IdentitySealedSecrets](env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.RewrapSealed(context.Background())
	if err != nil || res.Module != "identity" || res.Rewrapped != 0 { // already on the current key
		t.Fatalf("rewrap %+v %v", res, err)
	}
}
