package identity_test

import (
	"context"
	"slices"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func workspacePort(t *testing.T, env *testkit.Env) contracts.Workspace {
	t.Helper()
	ws, err := ports.Get[contracts.Workspace](env.Deps.Ports)
	if err != nil {
		t.Fatalf("identity must provide contracts.Workspace: %v", err)
	}
	return ws
}

func TestWorkspaceProfileAndOwners(t *testing.T) {
	ctx := context.Background()
	env := seeded(t)
	ws := workspacePort(t, env)
	demo, err := env.Deps.Platform.Tenancy.TenantBySlug(ctx, seed.DemoTenantSlug)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ws.Profile(ctx, demo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.TenantID != demo.ID || p.Slug != seed.DemoTenantSlug || p.Name != seed.DemoTenantName || p.Country != "BD" ||
		p.Currency != "BDT" || p.Timezone != "Asia/Dhaka" || p.Status != contracts.WorkspaceActive || p.Plan == "" {
		t.Fatalf("profile %+v", p)
	}
	if p.Pack.Code != countrypack.CodeBD || p.Pack.DefaultCheckoutProvider() != countrypack.ProviderBkash ||
		p.Pack.DefaultCheckoutMethod() != countrypack.MethodCOD || p.Pack.BillingRail != countrypack.RailBkash {
		t.Fatalf("BD pack %+v", p.Pack)
	}
	if _, err := ws.Profile(ctx, ids.New()); !apperr.IsNotFound(err) {
		t.Fatalf("unknown tenant: %v", err)
	}

	owners, err := ws.Owners(ctx, demo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(owners) != 1 || owners[0].Email != identity.SeedEmail("owner", seed.DemoTenantSlug) || owners[0].Name == "" || owners[0].ID == [16]byte{} {
		t.Fatalf("owners %+v", owners)
	}

	// a second owner appears; a disabled owner membership does not
	owner := login(t, env, owners[0].Email, pw)
	admin := identity.SeedEmail("accounts", seed.DemoTenantSlug)
	var adminID string
	for _, m := range testkit.JSON[struct {
		Data []identity.Member `json:"data"`
	}](t, env.Do(t, "GET", "/v1/identity/users", owner.AccessToken, nil)).Data {
		if m.Email == admin {
			adminID = m.UserID.String()
		}
	}
	if adminID == "" {
		t.Fatal("seeded accountant not found")
	}
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+adminID, owner.AccessToken, map[string]any{"roles": []string{"owner"}}), 200)
	if owners, _ = ws.Owners(ctx, demo.ID); len(owners) != 2 {
		t.Fatalf("after promotion: %+v", owners)
	}
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+adminID, owner.AccessToken, map[string]any{"disabled": true}), 200)
	if owners, _ = ws.Owners(ctx, demo.ID); len(owners) != 1 || owners[0].Email == admin {
		t.Fatalf("disabled owner listed: %+v", owners)
	}

	// another tenant: RLS scopes the list
	other := testkit.NewTenant(t, env.DB)
	if owners, err := ws.Owners(ctx, other); err != nil || len(owners) != 0 {
		t.Fatalf("other tenant owners %+v %v", owners, err)
	}
}

func TestSignupCountry(t *testing.T) {
	ctx := context.Background()
	env := testkit.New(t, identity.New())
	ws := workspacePort(t, env)
	base := func(slug, email string) map[string]string {
		return map[string]string{"tenant_name": "Shop " + slug, "slug": slug, "email": email, "password": "long-enough-pass", "name": "Founder"}
	}
	profileOf := func(slug string) contracts.WorkspaceProfile {
		t.Helper()
		tn, err := env.Deps.Platform.Tenancy.TenantBySlug(ctx, slug)
		if err != nil {
			t.Fatal(err)
		}
		p, err := ws.Profile(ctx, tn.ID)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	// default: Bangladesh
	testkit.Status(t, env.Do(t, "POST", "/public/v1/identity/auth/signup", "", base("bd-shop", "a@bd.test")), 201)
	if p := profileOf("bd-shop"); p.Country != "BD" || p.Currency != "BDT" || p.Timezone != "Asia/Dhaka" || p.Locale != "bn-BD" || p.Pack.Code != countrypack.CodeBD {
		t.Fatalf("default country: %+v", p)
	}

	// an Australian shop gets the INTL pack with AUD, Sydney time and AUD billing (lower-case input accepted)
	body := base("au-shop", "a@au.test")
	body["country"] = "au"
	rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body)
	testkit.Status(t, rec, 201)
	p := profileOf("au-shop")
	if p.Country != "AU" || p.Currency != "AUD" || p.Timezone != "Australia/Sydney" || p.Locale != "en-AU" ||
		p.Pack.Code != countrypack.CodeINTL || p.Pack.BillingCurrency != "AUD" || p.Pack.DefaultCheckoutProvider() != countrypack.ProviderStripe {
		t.Fatalf("AU signup: %+v", p)
	}
	// the company record follows the tenant
	tok := testkit.JSON[session](t, rec).AccessToken
	company := testkit.JSON[identity.Company](t, env.Do(t, "GET", "/v1/identity/company", tok, nil))
	if company.Country != "AU" || company.Currency != "AUD" || company.Timezone != "Australia/Sydney" {
		t.Fatalf("company %+v", company)
	}

	// a country without INTL defaults: USD / UTC — once sign-up is opened to it (D-1691: Bangladesh and Australia by
	// default; TestSignupCountriesAndWaitlist)
	body = base("ke-shop", "a@ke.test")
	body["country"] = "KE"
	if rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body); rec.Code != 403 || testkit.ProblemCode(rec) != "signup_country_closed" {
		t.Fatalf("KE sign-up while closed: %d %s", rec.Code, rec.Body)
	}
	if _, err := env.Deps.Settings.Set(ctx, nil, identity.ModuleID, map[string]any{"signup_countries": []string{"BD", "AU", "KE"}}, "test"); err != nil {
		t.Fatal(err)
	}
	testkit.Status(t, env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body), 201)
	if p := profileOf("ke-shop"); p.Currency != "USD" || p.Timezone != "UTC" || p.Pack.Code != countrypack.CodeINTL {
		t.Fatalf("KE signup: %+v", p)
	}

	// invalid codes are rejected with a field error and create nothing
	for _, bad := range []string{"XX", "UK", "BGD", "1"} {
		body = base("bad-"+map[string]string{"XX": "xx", "UK": "uk", "BGD": "bgd", "1": "one"}[bad], "bad-"+bad+"@x.test")
		body["country"] = bad
		rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body)
		testkit.Status(t, rec, 400)
		prob := testkit.JSON[struct {
			Errors []struct {
				Field string `json:"field"`
				Code  string `json:"code"`
			} `json:"errors"`
		}](t, rec)
		if len(prob.Errors) != 1 || prob.Errors[0].Field != "country" || prob.Errors[0].Code != "invalid_country" {
			t.Fatalf("country %q: %s", bad, rec.Body)
		}
		if _, err := env.Deps.Platform.Tenancy.TenantBySlug(ctx, body["slug"]); !apperr.IsNotFound(err) {
			t.Fatalf("country %q: tenant created (%v)", bad, err)
		}
	}
}

// contracts.WorkspaceMembers (public beta C5): active members by id and by role, with their roles and branches, so
// notify reaches an admin approver; a disabled membership and another workspace's member are not members.
func TestWorkspaceMembersByIDAndRole(t *testing.T) {
	ctx := context.Background()
	env := seeded(t)
	wm, err := ports.Get[contracts.WorkspaceMembers](env.Deps.Ports)
	if err != nil {
		t.Fatalf("identity must provide contracts.WorkspaceMembers: %v", err)
	}
	demo, err := env.Deps.Platform.Tenancy.TenantBySlug(ctx, seed.DemoTenantSlug)
	if err != nil {
		t.Fatal(err)
	}
	owners, err := wm.MembersWithRole(ctx, demo.ID, rbac.Owner)
	if err != nil || len(owners) != 1 || owners[0].Email != identity.SeedEmail("owner", seed.DemoTenantSlug) ||
		!slices.Contains(owners[0].Roles, rbac.Owner) || owners[0].BranchIDs != nil {
		t.Fatalf("owners %+v %v", owners, err)
	}
	accountant := identity.SeedEmail("accounts", seed.DemoTenantSlug)
	acc, err := wm.MembersWithRole(ctx, demo.ID, rbac.Accountant, rbac.Admin)
	if err != nil || len(acc) != 1 || acc[0].Email != accountant || !slices.Contains(acc[0].Roles, rbac.Accountant) {
		t.Fatalf("accountants and admins %+v %v", acc, err)
	}
	if none, err := wm.MembersWithRole(ctx, demo.ID); err != nil || len(none) != 0 {
		t.Fatalf("no role asked: %+v %v", none, err)
	}
	m, ok, err := wm.Member(ctx, demo.ID, acc[0].ID)
	if err != nil || !ok || m.Email != accountant || m.Name == "" || m.ID != acc[0].ID {
		t.Fatalf("member %+v %v %v", m, ok, err)
	}
	if _, ok, err := wm.Member(ctx, demo.ID, ids.New()); err != nil || ok {
		t.Fatalf("unknown member: %v %v", ok, err)
	}
	other := testkit.NewTenant(t, env.DB)
	if _, ok, err := wm.Member(ctx, other, acc[0].ID); err != nil || ok {
		t.Fatalf("a member of another workspace: %v %v", ok, err)
	}

	// a disabled membership is no member
	owner := login(t, env, owners[0].Email, pw)
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+acc[0].ID.String(), owner.AccessToken, map[string]any{"disabled": true}), 200)
	if _, ok, err := wm.Member(ctx, demo.ID, acc[0].ID); err != nil || ok {
		t.Fatalf("a disabled member: %v %v", ok, err)
	}
	if acc, err := wm.MembersWithRole(ctx, demo.ID, rbac.Accountant); err != nil || len(acc) != 0 {
		t.Fatalf("a disabled member listed: %+v %v", acc, err)
	}
}
