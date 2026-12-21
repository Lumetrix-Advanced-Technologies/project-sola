package identity_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// NEW-18 (D-1080, alpha-plan P2p): Sales by default, no full-access keys, existing ones listed and re-issued, and a
// go-live gate.
func TestAPIKeyPolicyNEW18(t *testing.T) {
	env := seeded(t)
	ctx := context.Background()
	owner := login(t, env, "owner@dhakathreads.test", pw)

	// no roles given: Sales, for an assistant that may act and for a REST key alike
	rec := env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, map[string]any{"name": "Claude", "scopes": []string{"mcp:write"}})
	testkit.Status(t, rec, 201)
	if k := testkit.JSON[identity.CreatedKey](t, rec); !slices.Equal(k.APIKey.Roles, []string{"sales"}) || k.APIKey.FullAccess || k.APIKey.Kind != "api_key" {
		t.Fatalf("default role %+v", k.APIKey)
	}
	// Admin stays an explicit choice (publishing listings needs it); Owner never goes to an assistant
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, map[string]any{"name": "Publisher", "roles": []string{"admin"},
		"scopes": []string{"mcp:write"}}), 201)
	for _, sc := range [][]string{{"mcp:read"}, {"mcp:write"}, {"read", "mcp:read"}} {
		rec := env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, map[string]any{"name": "x", "roles": []string{"owner"}, "scopes": sc})
		if rec.Code != 422 || testkit.ProblemCode(rec) != "assistant_key_owner_refused" {
			t.Fatalf("owner assistant key %v: %d %s", sc, rec.Code, rec.Body)
		}
	}
	// a REST owner key is still allowed (not an assistant)
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, map[string]any{"name": "Books export", "roles": []string{"owner"},
		"scopes": []string{"read", "write"}}), 201)
	rec = env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, map[string]any{"name": "all", "roles": []string{"viewer"},
		"scopes": []string{"read", "write", "mcp:read", "mcp:write", "webhooks:manage"}})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "full_access_key_refused" {
		t.Fatalf("full-access key: %d %s", rec.Code, rec.Body)
	}

	// a dev-era key with every scope (made before scopes existed: migration 0002 gave them the full set)
	gen, _ := auth.GenerateAPIKey()
	if err := env.DB.InTenantTx(ctx, owner.Tenant.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO identity.api_keys (id, tenant_id, name, prefix, key_hash, roles, scopes, created_at)
			VALUES (gen_random_uuid(), $1, 'dev era', $2, $3, '{admin}', '{read,write,mcp:read,mcp:write,webhooks:manage}', now())`,
			owner.Tenant.ID, gen.Prefix, gen.Hash)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/me", gen.Secret, nil), 200)
	list := testkit.JSON[struct {
		Data []identity.APIKeyView `json:"data"`
	}](t, env.Do(t, "GET", "/v1/identity/api-keys", owner.AccessToken, nil))
	full := 0
	for _, k := range list.Data {
		if k.FullAccess {
			full++
			if k.Name != "dev era" || k.FullAccessReason != identity.FullAccessAllScopes {
				t.Fatalf("flagged %+v", k)
			}
		}
	}
	if full != 1 {
		t.Fatalf("full-access keys listed: %d", full)
	}
	// the go-live gate reports it (not blocking: alpha workspaces go at graduation anyway)
	gate := func() module.LiveGate {
		for _, m := range env.Deps.Platform.Registry.Modules() {
			if lg, ok := m.(module.LiveGater); ok && m.Manifest().ID == identity.ModuleID {
				for _, g := range lg.LiveGates(ctx) {
					if g.Key == "identity.no_full_access_keys" {
						return g
					}
				}
			}
		}
		t.Fatal("no identity.no_full_access_keys gate")
		return module.LiveGate{}
	}
	if g := gate(); g.OK || g.Blocking {
		t.Fatalf("gate with a full-access key %+v", g)
	}
	// re-issue: a dry run lists it, the real run revokes it (and the gate turns green)
	out, err := invoke(t, env, identity.ActionReissueFullAccessKeys, map[string]any{})
	if err != nil || out["dry_run"] != true || out["count"].(float64) != 1 {
		t.Fatalf("dry run %v %v", out, err)
	}
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/me", gen.Secret, nil), 200)
	out, err = invoke(t, env, identity.ActionReissueFullAccessKeys, map[string]any{"dry_run": false})
	if err != nil || out["revoked"].(float64) != 1 {
		t.Fatalf("reissue %v %v", out, err)
	}
	if rec := env.Do(t, "GET", "/v1/identity/me", gen.Secret, nil); rec.Code != 401 {
		t.Fatalf("a re-issued key kept working: %d", rec.Code)
	}
	if g := gate(); !g.OK {
		t.Fatalf("gate after re-issue %+v", g)
	}
	if !auditHas(t, env, "identity.api_key.revoked") {
		t.Fatal("re-issue not audited")
	}
	// and announced, with why (BUG-0424, event-catalog.md §3.1)
	var devEra uuid.UUID
	for _, k := range list.Data {
		if k.Name == "dev era" {
			devEra = k.ID
		}
	}
	if evs := publishedEvents(t, env, owner.Tenant.ID, identity.EventAPIKeyRevoked); len(evs) != 1 || evs[0].Subject != devEra.String() ||
		evs[0].Data["api_key_id"] != devEra.String() || evs[0].Data["reason"] != "full_access_reissue" {
		t.Fatalf("api_key.revoked on re-issue: %+v", evs)
	}
}

// A key never does more than its creator may do NOW, on the REST API too (phase-1 review, 2026-12-07): an owner key
// whose creator is no longer an owner loses the owner role; a removed creator's key stops working.
func TestAPIKeyFollowsItsCreatorOnREST(t *testing.T) {
	env := seeded(t)
	ctx := context.Background()
	owner := login(t, env, "owner@dhakathreads.test", pw)
	members := testkit.JSON[struct {
		Data []identity.Member `json:"data"`
	}](t, env.Do(t, "GET", "/v1/identity/users", owner.AccessToken, nil))
	var acct string
	for _, mb := range members.Data {
		if mb.Email == "accounts@dhakathreads.test" {
			acct = mb.UserID.String()
		}
	}
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+acct, owner.AccessToken, map[string]any{"roles": []string{"owner"}}), 200)
	second := login(t, env, "accounts@dhakathreads.test", pw)
	key := testkit.JSON[identity.CreatedKey](t, env.Do(t, "POST", "/v1/identity/api-keys", second.AccessToken,
		map[string]any{"name": "export", "roles": []string{"owner"}, "scopes": []string{"read", "write", "webhooks:manage"}}))
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/api-keys", key.Secret, map[string]any{"name": "child", "roles": []string{"viewer"}}), 201)
	// demoted to viewer: the key can only read
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+acct, owner.AccessToken, map[string]any{"roles": []string{"viewer"}}), 200)
	_ = env.Deps.Cache.Del(ctx, "identity:principal:"+acct+":"+owner.Tenant.ID.String())
	if rec := env.Do(t, "POST", "/v1/identity/api-keys", key.Secret, map[string]any{"name": "child2", "roles": []string{"viewer"}}); rec.Code != 403 {
		t.Fatalf("an owner key of a demoted creator still writes: %d %s", rec.Code, rec.Body)
	}
	m := testkit.JSON[me](t, env.Do(t, "GET", "/v1/identity/me", key.Secret, nil))
	if slices.Contains(m.Permissions, "*") || slices.Contains(m.Permissions, identity.PermAPIKeyManage) || !slices.Contains(m.Permissions, identity.PermAPIKeyRead) {
		t.Fatalf("demoted creator's key %v", m.Permissions)
	}
	// disabled in the workspace: the key stops working
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+acct, owner.AccessToken, map[string]any{"disabled": true}), 200)
	_ = env.Deps.Cache.Del(ctx, "identity:principal:"+acct+":"+owner.Tenant.ID.String())
	if rec := env.Do(t, "GET", "/v1/identity/me", key.Secret, nil); rec.Code != 401 || testkit.ProblemCode(rec) != "api_key_creator_lost_access" {
		t.Fatalf("a disabled creator's key: %d %s", rec.Code, rec.Body)
	}
}

// One-time passwords are no longer advisory (phase-1 review gap): until the person chooses their own, the session
// reaches only /me, change-password and logout.
func TestOneTimePasswordMustBeChanged(t *testing.T) {
	env := seeded(t)
	out, err := invoke(t, env, "identity.reset_password", map[string]any{"email": "sales@dhakathreads.test"})
	if err != nil || out["temporary_password"] == nil {
		t.Fatalf("reset %v %v", out, err)
	}
	temp := out["temporary_password"].(string)
	s := login(t, env, "sales@dhakathreads.test", temp)
	for _, c := range []struct{ method, path string }{{"GET", "/v1/identity/users"}, {"GET", "/v1/identity/mfa"}, {"GET", "/v1/identity/roles"},
		{"POST", "/v1/identity/api-keys"}} {
		rec := env.Do(t, c.method, c.path, s.AccessToken, map[string]any{})
		if rec.Code != 403 || testkit.ProblemCode(rec) != httpx.CodePasswordChangeRequired {
			t.Fatalf("%s %s on a one-time password: %d %s", c.method, c.path, rec.Code, rec.Body)
		}
	}
	rec := env.Do(t, "GET", "/v1/identity/me", s.AccessToken, nil)
	testkit.Status(t, rec, 200)
	rec = env.Do(t, "POST", "/v1/identity/auth/change-password", s.AccessToken, map[string]any{"current_password": temp, "new_password": "a-brand-new-password"})
	testkit.Status(t, rec, 204)
	// the same session works at once (the cached state is dropped)
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/users", s.AccessToken, nil), 200)
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/auth/logout", s.AccessToken, nil), 204)
}

func auditHas(t *testing.T, env *testkit.Env, action string) bool {
	t.Helper()
	var n int
	_ = env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.audit_log WHERE action=$1`, action).Scan(&n)
	})
	return n > 0
}
