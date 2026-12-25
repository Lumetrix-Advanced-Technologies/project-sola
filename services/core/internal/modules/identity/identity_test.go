package identity_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

const pw = "owletly-dev-password" // testkit config default OWLETLY_SEED_PASSWORD (DEV ONLY)

type session struct {
	AccessToken string `json:"access_token"`
	User        struct {
		Email           string `json:"email"`
		IsPlatformAdmin bool   `json:"is_platform_admin"`
	} `json:"user"`
	Tenant *struct {
		ID   uuid.UUID `json:"id"`
		Slug string    `json:"slug"`
	} `json:"tenant"`
	Roles   []string `json:"roles"`
	Tenants []struct {
		Slug string `json:"slug"`
	} `json:"tenants"`
}

type me struct {
	User *struct {
		Email string `json:"email"`
	} `json:"user"`
	APIKey *struct {
		Name string `json:"name"`
	} `json:"api_key"`
	Tenant *struct {
		Slug string `json:"slug"`
	} `json:"tenant"`
	Roles         []string `json:"roles"`
	Permissions   []string `json:"permissions"`
	PlatformAdmin bool     `json:"platform_admin"`
	Modules       []struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	} `json:"modules"`
}

func seeded(t *testing.T) *testkit.Env {
	t.Helper()
	env := testkit.New(t, identity.New())
	ctx := context.Background()
	if _, err := seed.Run(ctx, env.Deps); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := seed.Run(ctx, env.Deps); err != nil { // idempotent
		t.Fatalf("second seed: %v", err)
	}
	return env
}

func login(t *testing.T, env *testkit.Env, email, password string) session {
	t.Helper()
	rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": password})
	testkit.Status(t, rec, 200)
	return testkit.JSON[session](t, rec)
}

func TestLoginMeAndAPIKeys(t *testing.T) {
	env := seeded(t)

	// wrong password / unknown user → same 401
	for _, c := range [][2]string{{"owner@dhakathreads.test", "nope-nope-nope"}, {"ghost@dhakathreads.test", pw}} {
		rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": c[0], "password": c[1]})
		if rec.Code != 401 {
			t.Fatalf("login %s: %d %s", c[0], rec.Code, rec.Body)
		}
	}

	owner := login(t, env, "Owner@DhakaThreads.test", pw) // case-insensitive email
	if owner.Tenant == nil || owner.Tenant.Slug != seed.DemoTenantSlug || len(owner.Roles) != 1 || owner.Roles[0] != "owner" {
		t.Fatalf("owner session %+v", owner)
	}
	rec := env.Do(t, "GET", "/v1/identity/me", owner.AccessToken, nil)
	testkit.Status(t, rec, 200)
	m := testkit.JSON[me](t, rec)
	if m.User == nil || m.User.Email != "owner@dhakathreads.test" || m.Tenant.Slug != seed.DemoTenantSlug || m.Permissions[0] != "*" {
		t.Fatalf("me = %+v", m)
	}
	if len(m.Modules) != 1 || m.Modules[0].ID != "identity" || !m.Modules[0].Enabled {
		t.Fatalf("modules = %+v", m.Modules)
	}

	// members: 4 seeded users
	rec = env.Do(t, "GET", "/v1/identity/users?limit=3", owner.AccessToken, nil)
	testkit.Status(t, rec, 200)
	page := testkit.JSON[struct {
		Data       []identity.Member `json:"data"`
		NextCursor *string           `json:"next_cursor"`
	}](t, rec)
	if len(page.Data) != 3 || page.NextCursor == nil {
		t.Fatalf("page 1 = %+v", page)
	}
	rec = env.Do(t, "GET", "/v1/identity/users?limit=3&cursor="+*page.NextCursor, owner.AccessToken, nil)
	page2 := testkit.JSON[struct {
		Data       []identity.Member `json:"data"`
		NextCursor *string           `json:"next_cursor"`
	}](t, rec)
	if len(page2.Data) != 1 || page2.NextCursor != nil {
		t.Fatalf("page 2 = %+v", page2)
	}

	// company seeded
	rec = env.Do(t, "GET", "/v1/identity/company", owner.AccessToken, nil)
	c := testkit.JSON[identity.Company](t, rec)
	if c.ID == nil || c.Name != "Dhaka Threads Ltd." || c.BINVATRegNo == "" || c.Currency != "BDT" {
		t.Fatalf("company %+v", c)
	}
	rec = env.Do(t, "PATCH", "/v1/identity/company", owner.AccessToken, map[string]any{"fiscal_year_start_month": 13})
	if rec.Code != 400 {
		t.Fatalf("bad company patch: %d", rec.Code)
	}
	rec = env.Do(t, "PATCH", "/v1/identity/company", owner.AccessToken, map[string]any{"legal_name": "Dhaka Threads Limited (BD)"})
	if testkit.Status(t, rec, 200); testkit.JSON[identity.Company](t, rec).LegalName != "Dhaka Threads Limited (BD)" {
		t.Fatal("company patch not applied")
	}

	// API key: create (secret once), use, scope by roles, revoke
	rec = env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, map[string]any{"name": "reporting", "roles": []string{"viewer"}})
	testkit.Status(t, rec, 201)
	created := testkit.JSON[identity.CreatedKey](t, rec)
	if len(created.Secret) < 40 || created.APIKey.Prefix == "" || created.Secret[:len(created.APIKey.Prefix)] != created.APIKey.Prefix {
		t.Fatalf("created key %+v", created)
	}
	rec = env.Do(t, "GET", "/v1/identity/me", created.Secret, nil)
	testkit.Status(t, rec, 200)
	if km := testkit.JSON[me](t, rec); km.APIKey == nil || km.APIKey.Name != "reporting" || km.User != nil {
		t.Fatalf("me via api key = %+v", km)
	}
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/users", created.Secret, nil), 200)
	if rec := env.Do(t, "POST", "/v1/identity/users", created.Secret, map[string]any{"email": "x@y.test", "roles": []string{"viewer"}}); rec.Code != 403 {
		t.Fatalf("viewer key invited: %d", rec.Code)
	}
	rec = env.Do(t, "GET", "/v1/identity/api-keys", owner.AccessToken, nil)
	if keys := testkit.JSON[struct {
		Data []identity.APIKeyView `json:"data"`
	}](t, rec); len(keys.Data) != 1 {
		t.Fatalf("keys %+v", keys)
	}
	testkit.Status(t, env.Do(t, "DELETE", "/v1/identity/api-keys/"+created.APIKey.ID.String(), owner.AccessToken, nil), 204)
	if rec := env.Do(t, "GET", "/v1/identity/me", created.Secret, nil); rec.Code != 401 {
		t.Fatalf("revoked key still works: %d", rec.Code)
	}
	if rec := env.Do(t, "GET", "/v1/identity/me", "owletly_sk_notarealkey", nil); rec.Code != 401 {
		t.Fatalf("malformed key: %d", rec.Code)
	}
}

func TestPlatformAdminAndRoles(t *testing.T) {
	env := seeded(t)
	ops := login(t, env, identity.PlatformAdminEmail, pw)
	if !ops.User.IsPlatformAdmin || ops.Tenant != nil {
		t.Fatalf("ops session %+v", ops)
	}
	rec := env.Do(t, "GET", "/v1/identity/me", ops.AccessToken, nil)
	testkit.Status(t, rec, 200)
	if m := testkit.JSON[me](t, rec); !m.PlatformAdmin || m.Tenant != nil {
		t.Fatalf("ops me %+v", m)
	}
	if rec := env.Do(t, "GET", "/v1/identity/users", ops.AccessToken, nil); rec.Code != 403 {
		t.Fatalf("ops without tenant listed users: %d", rec.Code)
	}
	// support access: platform admin may switch into any workspace
	rec = env.Do(t, "POST", "/v1/identity/auth/switch-tenant", ops.AccessToken, map[string]string{"tenant_slug": seed.DemoTenantSlug})
	testkit.Status(t, rec, 200)
	sw := testkit.JSON[session](t, rec)
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/users", sw.AccessToken, nil), 200)

	// roles: accountant cannot invite; viewer-style reads are allowed
	acc := login(t, env, "accounts@dhakathreads.test", pw)
	if rec := env.Do(t, "POST", "/v1/identity/users", acc.AccessToken, map[string]any{"email": "n@dhakathreads.test", "roles": []string{"sales"}}); rec.Code != 403 {
		t.Fatalf("accountant invited: %d", rec.Code)
	}
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/users", acc.AccessToken, nil), 200)
	rec = env.Do(t, "GET", "/v1/identity/roles", acc.AccessToken, nil)
	roles := testkit.JSON[struct {
		Data []identity.RoleView `json:"data"`
	}](t, rec)
	if len(roles.Data) != 9 || roles.Data[0].Role != "owner" { // the seven, plus branch_manager and cashier (B2)
		t.Fatalf("roles %+v", roles)
	}
	for _, r := range roles.Data {
		if r.Role == "admin" {
			for _, p := range r.Permissions {
				if p == identity.PermOwnerManage {
					t.Fatal("admin must not hold identity.owner.manage")
				}
			}
		}
	}
	// a user cannot switch into a workspace they do not belong to
	other := testkit.NewTenant(t, env.DB)
	if rec := env.Do(t, "POST", "/v1/identity/auth/switch-tenant", acc.AccessToken, map[string]any{"tenant_id": other}); rec.Code != 403 {
		t.Fatalf("switch to foreign tenant: %d", rec.Code)
	}
}

func TestInviteUpdateAndOwnerRules(t *testing.T) {
	env := seeded(t)
	owner := login(t, env, "owner@dhakathreads.test", pw)
	rec := env.Do(t, "POST", "/v1/identity/users", owner.AccessToken, map[string]any{"email": "rider@dhakathreads.test", "name": "Rider", "roles": []string{"warehouse"}})
	testkit.Status(t, rec, 201)
	inv := testkit.JSON[identity.InviteResult](t, rec)
	if !inv.Created || len(inv.TemporaryPassword) != 16 {
		t.Fatalf("invite %+v", inv)
	}
	rider := login(t, env, "rider@dhakathreads.test", inv.TemporaryPassword)
	if rider.Roles[0] != "warehouse" {
		t.Fatalf("rider roles %v", rider.Roles)
	}
	if rec := env.Do(t, "POST", "/v1/identity/users", owner.AccessToken, map[string]any{"email": "rider@dhakathreads.test", "roles": []string{"sales"}}); rec.Code != 409 {
		t.Fatalf("double invite: %d", rec.Code)
	}

	// role change takes effect immediately for existing tokens (principal cache invalidated)
	rec = env.Do(t, "PATCH", "/v1/identity/users/"+inv.Member.UserID.String(), owner.AccessToken, map[string]any{"roles": []string{"viewer"}})
	testkit.Status(t, rec, 200)
	if m := testkit.JSON[me](t, env.Do(t, "GET", "/v1/identity/me", rider.AccessToken, nil)); len(m.Roles) != 1 || m.Roles[0] != "viewer" {
		t.Fatalf("roles after patch %v", m.Roles)
	}
	// disabling the membership revokes access
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+inv.Member.UserID.String(), owner.AccessToken, map[string]any{"disabled": true}), 200)
	if rec := env.Do(t, "GET", "/v1/identity/me", rider.AccessToken, nil); rec.Code != 401 {
		t.Fatalf("disabled member: %d", rec.Code)
	}

	// last owner cannot be demoted
	ownerMe := testkit.JSON[session](t, env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "owner@dhakathreads.test", "password": pw}))
	var ownerID uuid.UUID
	_ = env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT id FROM identity.users WHERE email='owner@dhakathreads.test'`).Scan(&ownerID)
	})
	rec = env.Do(t, "PATCH", "/v1/identity/users/"+ownerID.String(), ownerMe.AccessToken, map[string]any{"roles": []string{"admin"}})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "last_owner" {
		t.Fatalf("demote last owner: %d %s", rec.Code, rec.Body)
	}
	// admins cannot grant owner
	admin := testkit.JSON[identity.InviteResult](t, env.Do(t, "POST", "/v1/identity/users", owner.AccessToken,
		map[string]any{"email": "boss@dhakathreads.test", "roles": []string{"admin"}, "password": "a-strong-password"}))
	adm := login(t, env, "boss@dhakathreads.test", "a-strong-password")
	if rec := env.Do(t, "PATCH", "/v1/identity/users/"+admin.Member.UserID.String(), adm.AccessToken, map[string]any{"roles": []string{"owner"}}); rec.Code != 403 {
		t.Fatalf("admin granted owner: %d", rec.Code)
	}
}

func TestSignup(t *testing.T) {
	env := testkit.New(t, identity.New())
	body := map[string]string{"tenant_name": "Chittagong Crafts", "slug": "ctg-crafts", "email": "Founder@ctg.test", "password": "long-enough-pass", "name": "Founder"}
	rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body)
	testkit.Status(t, rec, 201)
	s := testkit.JSON[session](t, rec)
	if s.Tenant == nil || s.Tenant.Slug != "ctg-crafts" || s.Roles[0] != "owner" {
		t.Fatalf("signup session %+v", s)
	}
	// without a notifier (this env) nobody could be told, so the caller is: 409. With one, production's case, a
	// duplicate is answered like a new sign-up and the holder is emailed (TestSignupWithExistingAddressLooksLikeANewOne)
	if rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body); rec.Code != 409 {
		t.Fatalf("duplicate signup: %d %s", rec.Code, rec.Body)
	}
	body["password"] = "short"
	body["email"] = "x@ctg.test"
	if rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body); rec.Code != 400 {
		t.Fatalf("weak password: %d", rec.Code)
	}
	// the sign-up's events reach the bus (each type and its payload: TestIdentityEventsArePublished, BUG-0424)
	if n := env.Drain(t); n < 3 {
		t.Fatalf("drained %d events, want >= 3", n)
	}
	// signup can be disabled via settings
	if _, err := env.Deps.Settings.Set(context.Background(), nil, identity.ModuleID, map[string]any{"allow_self_signup": false}, "test"); err != nil {
		t.Fatal(err)
	}
	body["password"], body["slug"] = "long-enough-pass", "other-shop"
	if rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body); rec.Code != 403 {
		t.Fatalf("signup while disabled: %d", rec.Code)
	}
	// settings writes are schema-validated
	if _, err := env.Deps.Settings.Set(context.Background(), nil, identity.ModuleID, map[string]any{"session_ttl_hours": 0}, "test"); err == nil {
		t.Fatal("invalid setting accepted")
	}
}

// BUG-0422: identity.user.created carries the user id only, never the person's email or name (event-catalog §2
// rule 5, D-063), whether the account comes from a sign-up or an invite.
func TestUserCreatedEventCarriesNoPII(t *testing.T) {
	ctx := context.Background()
	env := testkit.New(t, identity.New())
	rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Khulna Crafts", "slug": "khulna-crafts",
		"email": "nasrin@khulna-crafts.test", "password": "long-enough-pass", "name": "Nasrin Akter"})
	testkit.Status(t, rec, 201)
	s := testkit.JSON[session](t, rec)
	if s.Tenant == nil {
		t.Fatalf("signup session %+v", s)
	}
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/users", s.AccessToken, map[string]any{"email": "rafiq@khulna-crafts.test",
		"name": "Rafiq Hasan", "roles": []string{"warehouse"}}), 201)
	var payloads []string
	err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT data FROM platform.outbox WHERE tenant_id = $1 AND type = $2 ORDER BY created_at, id`,
			s.Tenant.ID, identity.EventUserCreated)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var b []byte
			if err := rows.Scan(&b); err != nil {
				return err
			}
			payloads = append(payloads, string(b))
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(payloads) != 2 {
		t.Fatalf("%d user.created events (sign-up and invite expected): %v", len(payloads), payloads)
	}
	for _, raw := range payloads {
		var data map[string]any
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			t.Fatal(err)
		}
		if id, _ := data["user_id"].(string); len(data) != 1 || uuid.Validate(id) != nil {
			t.Fatalf("user.created payload is not {user_id}: %s", raw)
		}
		for _, pii := range []string{"khulna-crafts.test", "Nasrin", "Akter", "Rafiq", "Hasan", "email", "name"} {
			if strings.Contains(raw, pii) {
				t.Fatalf("user.created carries %q: %s", pii, raw)
			}
		}
	}
}

func TestOpsActions(t *testing.T) {
	ctx := context.Background()
	env := seeded(t)
	owner := login(t, env, "owner@dhakathreads.test", pw)
	key := testkit.JSON[identity.CreatedKey](t, env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, map[string]any{"name": "k", "roles": []string{"admin"}}))
	reg := env.Deps.Platform.Registry
	tid := *owner.Tenant
	res, err := reg.Invoke(ctx, moduleCall("identity.revoke_all_api_keys", &tid.ID, `{}`), env.Deps.Audit)
	if err != nil || res.(map[string]any)["revoked"].(int) != 1 {
		t.Fatalf("revoke all: %v %v", res, err)
	}
	if rec := env.Do(t, "GET", "/v1/identity/me", key.Secret, nil); rec.Code != 401 {
		t.Fatalf("key after revoke-all: %d", rec.Code)
	}
	if _, err := reg.Invoke(ctx, moduleCall("identity.disable_user", nil, `{"email":"sales@dhakathreads.test"}`), env.Deps.Audit); err != nil {
		t.Fatal(err)
	}
	rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "sales@dhakathreads.test", "password": pw})
	if rec.Code != 403 || testkit.ProblemCode(rec) != "account_disabled" {
		t.Fatalf("disabled login: %d %s", rec.Code, rec.Body)
	}
	res, err = reg.Invoke(ctx, moduleCall("identity.reset_password", nil, `{"email":"accounts@dhakathreads.test"}`), env.Deps.Audit)
	if err != nil {
		t.Fatal(err)
	}
	login(t, env, "accounts@dhakathreads.test", res.(map[string]any)["temporary_password"].(string))
}

func moduleCall(key string, tenant *uuid.UUID, input string) module.ActionCall {
	return module.ActionCall{Key: key, TenantID: tenant, Input: []byte(input), Confirm: true,
		Actor: audit.Actor{Type: audit.ActorPlatformAdmin, ID: "test", Name: "test"}}
}

// Regression (UI review 2026-12-01): the SDK addresses members by "id" and
// signs out with POST /v1/identity/auth/logout; both 404'd / were missing.
func TestMemberIDAliasAndLogout(t *testing.T) {
	env := seeded(t)
	owner := login(t, env, "owner@dhakathreads.test", pw)
	rec := env.Do(t, "GET", "/v1/identity/users?limit=10", owner.AccessToken, nil)
	testkit.Status(t, rec, 200)
	page := testkit.JSON[struct {
		Data []map[string]any `json:"data"`
	}](t, rec)
	if len(page.Data) == 0 {
		t.Fatal("no members")
	}
	for _, m := range page.Data {
		if m["id"] == nil || m["id"] != m["user_id"] {
			t.Fatalf("member id/user_id mismatch: %+v", m)
		}
	}
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/auth/logout", owner.AccessToken, nil), 204)
	if rec := env.Do(t, "POST", "/v1/identity/auth/logout", "", nil); rec.Code != 401 {
		t.Fatalf("logout without a token: %d", rec.Code)
	}
}
