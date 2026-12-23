package identity_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Public sign-up and the owner two-step policy (beta E3, E4; D-1682, D-1691).

type meView struct {
	Roles        []string                   `json:"roles"`
	Terms        *identity.TermsView        `json:"terms"`
	OwnerTwoStep *identity.OwnerTwoStepView `json:"owner_two_step"`
}

func meOf(t *testing.T, env *testkit.Env, token string) meView {
	t.Helper()
	rec := env.Do(t, "GET", "/v1/identity/me", token, nil)
	testkit.Status(t, rec, 200)
	return testkit.JSON[meView](t, rec)
}

func setIdentity(t *testing.T, env *testkit.Env, tenant *uuid.UUID, values map[string]any) {
	t.Helper()
	if _, err := env.Deps.Settings.Set(context.Background(), tenant, identity.ModuleID, values, "test"); err != nil {
		t.Fatalf("settings %v: %v", values, err)
	}
}

func signupBody(slug, email string) map[string]string {
	return map[string]string{"tenant_name": "Shop " + slug, "slug": slug, "email": email, "password": "long-enough-pass", "name": "Founder"}
}

type fieldProblem struct {
	Code   string `json:"code"`
	Errors []struct {
		Field string `json:"field"`
		Code  string `json:"code"`
	} `json:"errors"`
	CurrentTermsVersion string   `json:"current_terms_version"`
	Countries           []string `json:"countries"`
}

// seededWith is seeded with the module in hand (identity.WaitBackground needs it).
func seededWith(t *testing.T) (*testkit.Env, module.Module) {
	t.Helper()
	mod := identity.New()
	env := testkit.New(t, mod)
	if _, err := seed.Run(context.Background(), env.Deps); err != nil {
		t.Fatalf("seed: %v", err)
	}
	return env, mod
}

func waitlistRows(t *testing.T, env *testkit.Env) []identity.WaitlistEntry {
	t.Helper()
	out, err := invoke(t, env, identity.ActionWaitlistList, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out["entries"])
	var entries []identity.WaitlistEntry
	_ = json.Unmarshal(b, &entries)
	return entries
}

// E3: while a terms version is in force a sign-up must accept it (the field is required and must be that version),
// the acceptance is kept on the owner's membership and audited, and a later version shows the owner — never the
// staff — the first-login banner (GET /me terms.acceptance_required) until POST /terms/accept records the new one.
func TestSignupTermsVersion(t *testing.T) {
	ctx := context.Background()
	env := testkit.New(t, identity.New())
	setIdentity(t, env, nil, map[string]any{"current_terms_version": "2026-12-23"})

	info := testkit.JSON[identity.SignupInfo](t, env.Do(t, "GET", "/public/v1/identity/signup", "", nil))
	if !info.Open || info.InviteOnly || info.TermsVersion != "2026-12-23" || info.PasswordMinLength != 10 ||
		len(info.Countries) != 2 || info.Countries[0].Code != "BD" || info.Countries[0].Name != "Bangladesh" || info.Countries[1].Code != "AU" || info.Countries[1].Name != "Australia" {
		t.Fatalf("sign-up info %+v", info)
	}

	body := signupBody("terms-shop", "mina@terms-shop.test")
	rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body)
	testkit.Status(t, rec, 400)
	p := testkit.JSON[fieldProblem](t, rec)
	if len(p.Errors) != 1 || p.Errors[0].Field != "accepted_terms_version" || p.Errors[0].Code != "required" || p.CurrentTermsVersion != "2026-12-23" {
		t.Fatalf("sign-up without the terms: %s", rec.Body)
	}
	body["accepted_terms_version"] = "2026-12-01"
	rec = env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body)
	testkit.Status(t, rec, 400)
	if p = testkit.JSON[fieldProblem](t, rec); len(p.Errors) != 1 || p.Errors[0].Code != "terms_version_outdated" || p.CurrentTermsVersion != "2026-12-23" {
		t.Fatalf("sign-up with old terms: %s", rec.Body)
	}
	if _, err := env.Deps.Platform.Tenancy.TenantBySlug(ctx, "terms-shop"); !apperr.IsNotFound(err) {
		t.Fatalf("a refused sign-up created the workspace (%v)", err)
	}
	body["accepted_terms_version"] = " 2026-12-23 "
	rec = env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body)
	testkit.Status(t, rec, 201)
	s := testkit.JSON[session](t, rec)
	owner := userID(t, env, "mina@terms-shop.test")

	var version string
	var at *time.Time
	if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT accepted_terms_version, accepted_terms_at FROM identity.memberships WHERE tenant_id=$1 AND user_id=$2`,
			s.Tenant.ID, owner).Scan(&version, &at)
	}); err != nil || version != "2026-12-23" || at == nil {
		t.Fatalf("membership terms %q %v %v", version, at, err)
	}
	if n := auditCount(t, env, "identity.terms.accepted", owner); n != 1 {
		t.Fatalf("acceptance audited %d times", n)
	}
	m := meOf(t, env, s.AccessToken)
	if m.Terms == nil || m.Terms.CurrentVersion != "2026-12-23" || m.Terms.AcceptedVersion != "2026-12-23" || m.Terms.AcceptedAt == nil || m.Terms.AcceptanceRequired {
		t.Fatalf("owner terms after sign-up %+v", m.Terms)
	}

	// staff invited under the terms are never asked
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/users", s.AccessToken, map[string]any{"email": "rafiq@terms-shop.test", "name": "Rafiq",
		"roles": []string{"sales"}, "password": "long-enough-pass"}), 201)
	staff := login(t, env, "rafiq@terms-shop.test", "long-enough-pass")
	if m := meOf(t, env, staff.AccessToken); m.Terms == nil || m.Terms.AcceptedVersion != "" || m.Terms.AcceptanceRequired || m.OwnerTwoStep != nil {
		t.Fatalf("staff terms %+v two-step %+v", m.Terms, m.OwnerTwoStep)
	}

	// the terms change: the owner sees the banner until they accept the new version (the old one is refused)
	setIdentity(t, env, nil, map[string]any{"current_terms_version": "2027-01-10"})
	if m := meOf(t, env, s.AccessToken); !m.Terms.AcceptanceRequired || m.Terms.CurrentVersion != "2027-01-10" || m.Terms.AcceptedVersion != "2026-12-23" {
		t.Fatalf("owner terms after a change %+v", m.Terms)
	}
	if m := meOf(t, env, staff.AccessToken); m.Terms.AcceptanceRequired {
		t.Fatalf("staff asked to accept %+v", m.Terms)
	}
	rec = env.Do(t, "POST", "/v1/identity/terms/accept", s.AccessToken, map[string]string{"version": "2026-12-23"})
	if rec.Code != 400 || !slices.ContainsFunc(testkit.JSON[fieldProblem](t, rec).Errors, func(e struct {
		Field string `json:"field"`
		Code  string `json:"code"`
	}) bool {
		return e.Field == "version" && e.Code == "terms_version_outdated"
	}) {
		t.Fatalf("accepting the old version: %d %s", rec.Code, rec.Body)
	}
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/terms/accept", s.AccessToken, map[string]string{"version": "2027-01-10"}), 204)
	if m := meOf(t, env, s.AccessToken); m.Terms.AcceptanceRequired || m.Terms.AcceptedVersion != "2027-01-10" {
		t.Fatalf("owner terms after accepting %+v", m.Terms)
	}
	if n := auditCount(t, env, "identity.terms.accepted", owner); n != 2 {
		t.Fatalf("acceptance audited %d times", n)
	}
	// an API key cannot accept for anyone; without a version in force there is nothing to accept
	rec = env.Do(t, "POST", "/v1/identity/api-keys", s.AccessToken, map[string]any{"name": "k", "roles": []string{"owner"}, "scopes": []string{"write"}})
	testkit.Status(t, rec, 201)
	key := testkit.JSON[struct {
		Secret string `json:"secret"`
	}](t, rec).Secret
	if rec := env.Do(t, "POST", "/v1/identity/terms/accept", key, map[string]string{"version": "2027-01-10"}); rec.Code != 403 {
		t.Fatalf("API key accepting the terms: %d %s", rec.Code, rec.Body)
	}
	setIdentity(t, env, nil, map[string]any{"current_terms_version": ""})
	if rec := env.Do(t, "POST", "/v1/identity/terms/accept", s.AccessToken, map[string]string{"version": "x"}); rec.Code != 409 || problemCode(t, rec.Body.Bytes()) != "terms_not_versioned" {
		t.Fatalf("accepting with no version in force: %d %s", rec.Code, rec.Body)
	}
	if m := meOf(t, env, s.AccessToken); m.Terms.CurrentVersion != "" || m.Terms.AcceptanceRequired {
		t.Fatalf("owner terms with none in force %+v", m.Terms)
	}
}

// E3, D-1691: sign-up is open to Bangladesh and Australia; another country is refused with the list of open ones
// and the person leaves an address on the waiting list, which answers 202 for every address (limited per address
// and per client) and which operators list and prune; the setting widens the list without a deploy.
func TestSignupCountriesAndWaitlist(t *testing.T) {
	ctx := context.Background()
	mod := identity.New()
	env := testkit.New(t, mod)
	ip := nextIP()

	body := signupBody("nairobi-shop", "amina@nairobi-shop.test")
	body["country"] = "ke"
	rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body)
	if rec.Code != 403 || problemCode(t, rec.Body.Bytes()) != "signup_country_closed" {
		t.Fatalf("sign-up from Kenya: %d %s", rec.Code, rec.Body)
	}
	if p := testkit.JSON[fieldProblem](t, rec); !slices.Equal(p.Countries, []string{"BD", "AU"}) {
		t.Fatalf("open countries %v", p.Countries)
	}
	if _, err := env.Deps.Platform.Tenancy.TenantBySlug(ctx, "nairobi-shop"); !apperr.IsNotFound(err) {
		t.Fatalf("a refused sign-up created the workspace (%v)", err)
	}

	// the waiting list: the same 202 twice; the row counts both
	for i := 0; i < 2; i++ {
		rec = doFrom(t, env, ip(), "POST", "/public/v1/identity/waitlist", map[string]string{"email": "Amina@Nairobi-Shop.test", "country": "KE",
			"tenant_name": "Nairobi Shop", "name": "Amina"})
		if rec.Code != 202 || rec.Body.String() != `{"accepted":true}`+"\n" {
			t.Fatalf("waitlist %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	identity.WaitBackground(mod)
	rows := waitlistRows(t, env)
	if len(rows) != 1 || rows[0].Email != "amina@nairobi-shop.test" || rows[0].Country != "KE" || rows[0].Reason != "country_closed" ||
		rows[0].TenantName != "Nairobi Shop" || rows[0].Name != "Amina" || rows[0].Requests != 2 {
		t.Fatalf("waiting list %+v", rows)
	}
	// malformed input is refused before anything is written; the address limit holds (3 an hour per address)
	if rec := doFrom(t, env, ip(), "POST", "/public/v1/identity/waitlist", map[string]string{"email": "not an address"}); rec.Code != 400 {
		t.Fatalf("malformed address: %d %s", rec.Code, rec.Body)
	}
	if rec := doFrom(t, env, ip(), "POST", "/public/v1/identity/waitlist", map[string]string{"email": "x@y.test", "country": "XX"}); rec.Code != 400 {
		t.Fatalf("unknown country: %d %s", rec.Code, rec.Body)
	}
	if rec := doFrom(t, env, ip(), "POST", "/public/v1/identity/waitlist", map[string]string{"email": "amina@nairobi-shop.test"}); rec.Code != 202 {
		t.Fatalf("third request: %d %s", rec.Code, rec.Body)
	}
	rec = doFrom(t, env, ip(), "POST", "/public/v1/identity/waitlist", map[string]string{"email": "amina@nairobi-shop.test"})
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("fourth request in the hour: %d %s %q", rec.Code, rec.Body, rec.Header().Get("Retry-After"))
	}
	// and the client limit (3 an hour per client address)
	one := ip()
	for i := 0; i < 3; i++ {
		if rec := doFrom(t, env, one, "POST", "/public/v1/identity/waitlist", map[string]string{"email": "p" + string(rune('a'+i)) + "@nairobi-shop.test"}); rec.Code != 202 {
			t.Fatalf("client request %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	if rec := doFrom(t, env, one, "POST", "/public/v1/identity/waitlist", map[string]string{"email": "pz@nairobi-shop.test"}); rec.Code != 429 {
		t.Fatalf("fourth request from one client: %d %s", rec.Code, rec.Body)
	}
	identity.WaitBackground(mod)

	// opening Kenya: the sign-up page lists it and the sign-up goes through
	setIdentity(t, env, nil, map[string]any{"signup_countries": []string{"BD", "AU", "KE"}})
	info := testkit.JSON[identity.SignupInfo](t, env.Do(t, "GET", "/public/v1/identity/signup", "", nil))
	if len(info.Countries) != 3 || info.Countries[2].Code != "KE" || info.TermsVersion != "" {
		t.Fatalf("sign-up info %+v", info)
	}
	rec = env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body)
	testkit.Status(t, rec, 201)
	if tn, err := env.Deps.Platform.Tenancy.TenantBySlug(ctx, "nairobi-shop"); err != nil || tn.Country != "KE" || tn.Currency != "USD" {
		t.Fatalf("Kenyan workspace %+v %v", tn, err)
	}
	// operators take invited addresses off the list
	out, err := invoke(t, env, identity.ActionWaitlistRemove, map[string]any{"emails": []string{"amina@nairobi-shop.test", "nobody@nairobi-shop.test"}})
	if err != nil || out["removed"] != float64(1) {
		t.Fatalf("remove %v %v", out, err)
	}
	if rows := waitlistRows(t, env); len(rows) != 3 || slices.ContainsFunc(rows, func(e identity.WaitlistEntry) bool { return e.Email == "amina@nairobi-shop.test" }) {
		t.Fatalf("waiting list after removal %+v", rows)
	}
}

// E3, A-14: the access list stays the master switch. While it is on a sign-up creates nothing and answers 202 the
// same way for every address (an existing account's included); the address goes to the waiting list for the
// operators. allow_self_signup=false still closes sign-up outright.
func TestSignupWhileInviteOnlyJoinsTheWaitlist(t *testing.T) {
	ctx := context.Background()
	env, mod := seededWith(t)
	setIdentity(t, env, nil, map[string]any{"access_allowlist": true})

	for _, email := range []string{"new@shop.test", "owner@dhakathreads.test"} {
		body := signupBody("new-shop-wl", email)
		body["country"] = "AU"
		rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body)
		if rec.Code != 202 {
			t.Fatalf("sign-up while invite-only (%s): %d %s", email, rec.Code, rec.Body)
		}
		if a := testkit.JSON[identity.SignupAccepted](t, rec); !a.Accepted || !a.Waitlisted || a.Reason != "access_allowlist" {
			t.Fatalf("answer %+v", a)
		}
	}
	if _, err := env.Deps.Platform.Tenancy.TenantBySlug(ctx, "new-shop-wl"); !apperr.IsNotFound(err) {
		t.Fatalf("a workspace was created while invite-only (%v)", err)
	}
	identity.WaitBackground(mod)
	rows := waitlistRows(t, env)
	if len(rows) != 2 || rows[0].Reason != "access_allowlist" || rows[0].Country != "AU" || rows[0].TenantName != "Shop new-shop-wl" {
		t.Fatalf("waiting list %+v", rows)
	}
	// a bad request is still a bad request, and a closed country still a closed country
	body := signupBody("bad", "x@shop.test")
	body["password"] = "short"
	if rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body); rec.Code != 400 {
		t.Fatalf("invalid sign-up while invite-only: %d", rec.Code)
	}
	body = signupBody("ke-shop", "x@shop.test")
	body["country"] = "KE"
	if rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body); rec.Code != 403 || problemCode(t, rec.Body.Bytes()) != "signup_country_closed" {
		t.Fatalf("closed country while invite-only: %d %s", rec.Code, rec.Body)
	}
	// the sign-up page says so
	if info := testkit.JSON[identity.SignupInfo](t, env.Do(t, "GET", "/public/v1/identity/signup", "", nil)); !info.InviteOnly || !info.Open {
		t.Fatalf("sign-up info %+v", info)
	}
	setIdentity(t, env, nil, map[string]any{"allow_self_signup": false})
	if rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", signupBody("closed", "y@shop.test")); rec.Code != 403 || problemCode(t, rec.Body.Bytes()) != "signup_disabled" {
		t.Fatalf("sign-up switched off: %d %s", rec.Code, rec.Body)
	}
}

// E4 (D-1682): owner_two_step is optional by default. Required (globally, or for one workspace) gives an owner
// without two-step login a 7-day grace shown in GET /me; after it an owner session without two-step login keeps no
// role of the workspace until two-step login is set up (the set-up routes still answer), owners cannot switch it off,
// staff and operators are untouched, a workspace override lifts it, and the operator's reset restarts the grace.
func TestOwnerTwoStepPolicy(t *testing.T) {
	env := seeded(t)
	const owner, sales = "owner@dhakathreads.test", "sales@dhakathreads.test"
	tid := tenantID(t, env)
	s := login(t, env, owner, pw)

	m := meOf(t, env, s.AccessToken)
	if m.OwnerTwoStep == nil || m.OwnerTwoStep.Policy != "optional" || m.OwnerTwoStep.Required || m.OwnerTwoStep.GraceUntil != nil || m.OwnerTwoStep.Enforced {
		t.Fatalf("default policy %+v", m.OwnerTwoStep)
	}
	staff := login(t, env, sales, pw)
	if m := meOf(t, env, staff.AccessToken); m.OwnerTwoStep != nil {
		t.Fatalf("staff see a policy %+v", m.OwnerTwoStep)
	}

	// required: the grace starts at the first look and the console keeps working for a week
	setIdentity(t, env, nil, map[string]any{"owner_two_step": "required"})
	start := env.Clock.Now()
	m = meOf(t, env, s.AccessToken)
	if m.OwnerTwoStep.Policy != "required" || !m.OwnerTwoStep.Required || m.OwnerTwoStep.Enforced || m.OwnerTwoStep.GraceUntil == nil ||
		!m.OwnerTwoStep.GraceUntil.Equal(start.Add(7*24*time.Hour)) || !slices.Contains(m.Roles, "owner") {
		t.Fatalf("policy just required %+v roles %v", m.OwnerTwoStep, m.Roles)
	}
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/users", s.AccessToken, nil), 200)
	env.Clock.Advance(6 * 24 * time.Hour)
	s = login(t, env, owner, pw) // the grace does not restart with a new sign-in
	if m := meOf(t, env, s.AccessToken); m.OwnerTwoStep.Enforced || !m.OwnerTwoStep.GraceUntil.Equal(start.Add(7*24*time.Hour)) {
		t.Fatalf("policy on day 6 %+v", m.OwnerTwoStep)
	}
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/users", s.AccessToken, nil), 200)

	// after the grace: no role in the workspace until two-step login is set up; staff and operators are untouched
	env.Clock.Advance(24*time.Hour + time.Minute)
	s = login(t, env, owner, pw)
	m = meOf(t, env, s.AccessToken)
	if !m.OwnerTwoStep.Enforced || !m.OwnerTwoStep.Required || len(m.Roles) != 0 {
		t.Fatalf("policy after the grace %+v roles %v", m.OwnerTwoStep, m.Roles)
	}
	if rec := env.Do(t, "GET", "/v1/identity/users", s.AccessToken, nil); rec.Code != 403 || problemCode(t, rec.Body.Bytes()) != "permission_denied" {
		t.Fatalf("owner without two-step login after the grace: %d %s", rec.Code, rec.Body)
	}
	staff = login(t, env, sales, pw)
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/users", staff.AccessToken, nil), 200)
	op := login(t, env, identity.PlatformAdminEmail, pw)
	rec := env.Do(t, "POST", "/v1/identity/auth/switch-tenant", op.AccessToken, map[string]string{"tenant_slug": seed.DemoTenantSlug})
	testkit.Status(t, rec, 200)
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/users", testkit.JSON[session](t, rec).AccessToken, nil), 200)
	// the owner sets it up from the gate: the set-up routes carry no permission, and the new session is a two-step one
	secret, _, mfaTok := enableTwoStep(t, env, s.AccessToken, pw)
	m = meOf(t, env, mfaTok)
	if m.OwnerTwoStep.Enforced || m.OwnerTwoStep.Required || !m.OwnerTwoStep.SessionMFA || !slices.Contains(m.Roles, "owner") {
		t.Fatalf("policy with two-step login %+v roles %v", m.OwnerTwoStep, m.Roles)
	}
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/users", mfaTok, nil), 200)
	// the old password-only session stays without roles (an older session of an account with two-step login)
	if rec := env.Do(t, "GET", "/v1/identity/users", s.AccessToken, nil); rec.Code != 403 {
		t.Fatalf("password-only session after set-up: %d %s", rec.Code, rec.Body)
	}
	// and the owner cannot switch it off
	st := testkit.JSON[identity.MFAStatus](t, env.Do(t, "GET", "/v1/identity/mfa", mfaTok, nil))
	if !st.Required || !st.TwoStepEnabled {
		t.Fatalf("status %+v", st)
	}
	env.Clock.Advance(time.Minute)
	code, _ := auth.TOTPCode(secret, env.Clock.Now())
	rec = env.Do(t, "POST", "/v1/identity/mfa/totp/disable", mfaTok, map[string]string{"password": pw, "code": code})
	if rec.Code != 409 || problemCode(t, rec.Body.Bytes()) != "two_step_required" {
		t.Fatalf("owner switching two-step login off: %d %s", rec.Code, rec.Body)
	}

	// a workspace override lifts the policy for this workspace only
	setIdentity(t, env, &tid, map[string]any{"owner_two_step": "optional"})
	if st := testkit.JSON[identity.MFAStatus](t, env.Do(t, "GET", "/v1/identity/mfa", mfaTok, nil)); st.Required {
		t.Fatalf("status under the override %+v", st)
	}
	if m := meOf(t, env, mfaTok); m.OwnerTwoStep.Policy != "optional" {
		t.Fatalf("policy under the override %+v", m.OwnerTwoStep)
	}
	env.Clock.Advance(time.Minute)
	code, _ = auth.TOTPCode(secret, env.Clock.Now())
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/mfa/totp/disable", mfaTok, map[string]string{"password": pw, "code": code}), 204)
	// the override gone, the grace already ran out: enforced at once...
	if err := env.Deps.Settings.Reset(context.Background(), &tid, identity.ModuleID); err != nil {
		t.Fatal(err)
	}
	env.Clock.Advance(time.Minute)
	s = login(t, env, owner, pw)
	if m := meOf(t, env, s.AccessToken); !m.OwnerTwoStep.Enforced || len(m.Roles) != 0 {
		t.Fatalf("policy after the override was removed %+v roles %v", m.OwnerTwoStep, m.Roles)
	}
	// ...until the operator's reset restarts the grace (the recovery after a lost phone)
	out, err := invoke(t, env, identity.ActionResetTwoStep, map[string]string{"email": owner})
	if err != nil || out["grace_restarted"] != true {
		t.Fatalf("reset %v %v", out, err)
	}
	env.Clock.Advance(time.Minute)
	s = login(t, env, owner, pw)
	m = meOf(t, env, s.AccessToken)
	if m.OwnerTwoStep.Enforced || !m.OwnerTwoStep.Required || m.OwnerTwoStep.GraceUntil == nil || !m.OwnerTwoStep.GraceUntil.Equal(env.Clock.Now().Add(7*24*time.Hour)) ||
		!slices.Contains(m.Roles, "owner") {
		t.Fatalf("policy after the reset %+v roles %v", m.OwnerTwoStep, m.Roles)
	}
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/users", s.AccessToken, nil), 200)
}

// E3 (review): a sign-up with an address that has an account already is answered exactly like a new one — 201, no
// token, email_verification_required, the workspace and owner as asked for — so the public endpoint never says
// whether an address has an account. Nothing is created; the holder is emailed signup_existing_account (not a
// verification link), limited like the recovery routes, and the attempt is audited on the account. A taken slug is
// refused the same way whether or not the address has an account.
func TestSignupWithExistingAddressLooksLikeANewOne(t *testing.T) {
	ctx := context.Background()
	env, mod, notes := recoveryEnv(t)
	type answer struct {
		AccessToken               string `json:"access_token"`
		EmailVerificationRequired bool   `json:"email_verification_required"`
		User                      struct {
			ID            uuid.UUID `json:"id"`
			Email         string    `json:"email"`
			EmailVerified bool      `json:"email_verified"`
		} `json:"user"`
		Tenant *struct {
			ID    uuid.UUID `json:"id"`
			Slug  string    `json:"slug"`
			Roles []string  `json:"roles"`
		} `json:"tenant"`
	}
	signup := func(slug, email string) (int, answer, string) {
		rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", signupBody(slug, email))
		var a answer
		_ = json.Unmarshal(rec.Body.Bytes(), &a)
		return rec.Code, a, rec.Body.String()
	}

	code, fresh, body := signup("fresh-shop", "nasrin@khulna-crafts.test")
	if code != 201 || fresh.AccessToken != "" || !fresh.EmailVerificationRequired || fresh.User.EmailVerified || fresh.Tenant == nil {
		t.Fatalf("new sign-up: %d %s", code, body)
	}
	identity.WaitBackground(mod)

	// the seeded owner's address (verified, with a workspace) and the unconfirmed one from above: both answered as new
	for _, email := range []string{"owner@dhakathreads.test", "nasrin@khulna-crafts.test"} {
		code, again, body := signup("second-shop-"+email[:5], email)
		if code != 201 || again.AccessToken != "" || !again.EmailVerificationRequired || again.User.EmailVerified || again.User.Email != email ||
			again.Tenant == nil || again.Tenant.Slug != "second-shop-"+email[:5] || again.Tenant.Roles[0] != "owner" {
			t.Fatalf("sign-up with the address of an account (%s): %d %s", email, code, body)
		}
		if again.User.ID == fresh.User.ID || again.Tenant.ID == fresh.Tenant.ID {
			t.Fatalf("the answer named an existing account or workspace: %s", body)
		}
		if _, err := env.Deps.Platform.Tenancy.TenantBySlug(ctx, "second-shop-"+email[:5]); !apperr.IsNotFound(err) {
			t.Fatalf("a workspace was created for an address with an account (%v)", err)
		}
	}
	identity.WaitBackground(mod)
	var users int
	if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM identity.users WHERE email IN ('owner@dhakathreads.test', 'nasrin@khulna-crafts.test')`).Scan(&users)
	}); err != nil {
		t.Fatal(err)
	}
	if users != 2 {
		t.Fatalf("%d accounts for the two addresses, want 2", users)
	}
	// one verification link went out (the new account's); each holder got the notice, with the way back in
	if n := len(notes.of("email_verify")); n != 1 {
		t.Fatalf("%d verification links, want 1", n)
	}
	told := notes.of("signup_existing_account")
	if len(told) != 2 || told[0].Email != "owner@dhakathreads.test" || told[1].Email != "nasrin@khulna-crafts.test" || told[0].Audience != contracts.NoticeEmail ||
		told[0].Data["action_url"] != "http://localhost:5173/login" || told[0].Name == "" {
		t.Fatalf("existing-account notices %+v", told)
	}
	var audited int
	var notified bool
	if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*), bool_and((after->>'notified')::bool) FROM platform.audit_log WHERE action='identity.signup.address_in_use'`).Scan(&audited, &notified)
	}); err != nil {
		t.Fatal(err)
	}
	if audited != 2 || !notified {
		t.Fatalf("audit rows %d (notified %v), want 2 notified", audited, notified)
	}

	// a taken slug is said first, for an address with an account exactly as for a new one
	for _, email := range []string{"brand-new@shop.test", "owner@dhakathreads.test"} {
		if code, _, body := signup("dhaka-threads", email); code != 409 || problemCode(t, []byte(body)) != "slug_taken" {
			t.Fatalf("taken slug (%s): %d %s", email, code, body)
		}
	}

	// the notice is limited like the recovery routes (3 an hour per address and per client), silently: the answer
	// stays the same. Each repeat comes from its own client address, so the per-address bucket is what refuses.
	ip := nextIP()
	for i := 0; i < 3; i++ {
		if rec := doFrom(t, env, ip(), "POST", "/public/v1/identity/auth/signup", signupBody("yet-another", "owner@dhakathreads.test")); rec.Code != 201 {
			t.Fatalf("repeat %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	identity.WaitBackground(mod)
	if n := len(notes.of("signup_existing_account")); n != 4 { // the two above, then two more before the owner's third-in-an-hour
		t.Fatalf("%d notices after the repeats, want 4 in all", n)
	}
	if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.audit_log WHERE action='identity.signup.address_in_use' AND (after->>'notified')::bool = false`).Scan(&audited)
	}); err != nil {
		t.Fatal(err)
	}
	if audited != 1 {
		t.Fatalf("%d silent (rate-limited) attempts audited, want 1", audited)
	}
}
