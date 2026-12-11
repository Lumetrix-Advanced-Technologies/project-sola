package identity_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func TestNormalizeScopes(t *testing.T) {
	got, err := identity.NormalizeScopes("scopes", nil)
	if err != nil || !slices.Equal(got, []string{"read", "write"}) {
		t.Fatalf("default = %v %v", got, err)
	}
	got, err = identity.NormalizeScopes("scopes", []string{" MCP:WRITE ", "webhooks:manage", "mcp:write"})
	if err != nil || !slices.Equal(got, []string{"mcp:read", "mcp:write", "webhooks:manage"}) {
		t.Fatalf("implied + canonical = %v %v", got, err)
	}
	if _, err := identity.NormalizeScopes("scopes", []string{"admin"}); err == nil {
		t.Fatal("unknown scope accepted")
	}
	if !identity.HasScope(nil, "mcp:write") || !identity.HasScope([]string{"write"}, "read") || identity.HasScope([]string{"read"}, "write") {
		t.Fatal("HasScope")
	}
}

type scopedAuthn interface {
	AuthenticateAPIKeyScopes(ctx context.Context, secret string) (httpx.Principal, []string, rbac.Set, error)
}

func TestAPIKeyScopesAreEnforced(t *testing.T) {
	env := seeded(t)
	owner := login(t, env, "owner@dhakathreads.test", pw)
	mk := func(name string, roles, scopes []string) identity.CreatedKey {
		t.Helper()
		body := map[string]any{"name": name, "roles": roles}
		if scopes != nil {
			body["scopes"] = scopes
		}
		rec := env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, body)
		testkit.Status(t, rec, 201)
		return testkit.JSON[identity.CreatedKey](t, rec)
	}

	// default: read + write, the REST API as the roles allow (owner keys keep the owner wildcard)
	full := mk("full", []string{"owner"}, nil)
	if !slices.Equal(full.APIKey.Scopes, []string{"read", "write"}) {
		t.Fatalf("default scopes %v", full.APIKey.Scopes)
	}
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/api-keys", full.Secret, nil), 200)
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/api-keys", full.Secret, map[string]any{"name": "child", "roles": []string{"viewer"}}), 201)

	// read: GET routes only, even for an owner key (no owner wildcard on a scoped key)
	ro := mk("reader", []string{"owner"}, []string{"read"})
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/api-keys", ro.Secret, nil), 200)
	rec := env.Do(t, "POST", "/v1/identity/api-keys", ro.Secret, map[string]any{"name": "x", "roles": []string{"viewer"}})
	if rec.Code != 403 || testkit.ProblemCode(rec) != "permission_denied" {
		t.Fatalf("read key wrote: %d %s", rec.Code, rec.Body)
	}
	rec = env.Do(t, "PATCH", "/v1/identity/company", ro.Secret, map[string]any{"legal_name": "nope"})
	if rec.Code != 403 {
		t.Fatalf("read key patched the company: %d", rec.Code)
	}
	m := testkit.JSON[me](t, env.Do(t, "GET", "/v1/identity/me", ro.Secret, nil))
	if slices.Contains(m.Permissions, "*") || !slices.Contains(m.Permissions, identity.PermAPIKeyRead) || slices.Contains(m.Permissions, identity.PermAPIKeyManage) {
		t.Fatalf("read key permissions %v", m.Permissions)
	}
	if !slices.Equal(m.Roles, []string{"owner"}) {
		t.Fatalf("/me shows the key's roles: %v", m.Roles)
	}

	// MCP-only: no REST at all (and never the owner role on an assistant key: NEW-18)
	rec = env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, map[string]any{"name": "assistant", "roles": []string{"owner"}, "scopes": []string{"mcp:write"}})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "assistant_key_owner_refused" {
		t.Fatalf("an owner assistant key: %d %s", rec.Code, rec.Body)
	}
	mcp := mk("assistant", []string{"admin"}, []string{"mcp:write"})
	if !slices.Equal(mcp.APIKey.Scopes, []string{"mcp:read", "mcp:write"}) {
		t.Fatalf("mcp scopes %v", mcp.APIKey.Scopes)
	}
	if rec := env.Do(t, "GET", "/v1/identity/api-keys", mcp.Secret, nil); rec.Code != 403 {
		t.Fatalf("mcp key read REST: %d", rec.Code)
	}

	// invalid scope
	rec = env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, map[string]any{"name": "bad", "roles": []string{"viewer"}, "scopes": []string{"root"}})
	if rec.Code != 400 {
		t.Fatalf("invalid scope: %d", rec.Code)
	}

	// the listing shows scopes, never secrets
	list := testkit.JSON[struct {
		Data []identity.APIKeyView `json:"data"`
	}](t, env.Do(t, "GET", "/v1/identity/api-keys", owner.AccessToken, nil))
	found := false
	for _, k := range list.Data {
		if k.ID == mcp.APIKey.ID {
			found = slices.Equal(k.Scopes, []string{"mcp:read", "mcp:write"})
		}
	}
	if !found {
		t.Fatal("scopes missing from the listing")
	}

	// keys created before scopes existed keep full scope (migration default); simulate one
	legacy := mk("legacy", []string{"owner"}, []string{"read"})
	if err := env.DB.InPlatformTx(context.Background(), func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `UPDATE identity.api_keys SET scopes='{read,write,mcp:read,mcp:write,webhooks:manage}' WHERE id=$1`, legacy.APIKey.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_ = env.Deps.Cache.Del(context.Background(), "identity:apikey:"+auth.HashAPIKey(legacy.Secret))
	m = testkit.JSON[me](t, env.Do(t, "GET", "/v1/identity/me", legacy.Secret, nil))
	if !slices.Equal(m.Permissions, []string{"*"}) {
		t.Fatalf("legacy full key permissions %v", m.Permissions)
	}

	// the MCP authenticator: scopes + role permissions narrowed to the creator's
	authn, err := ports.Get[httpx.Authenticator](env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	sa, ok := authn.(scopedAuthn)
	if !ok {
		t.Fatal("identity's authenticator does not offer AuthenticateAPIKeyScopes")
	}
	p, scopes, perms, err := sa.AuthenticateAPIKeyScopes(context.Background(), mcp.Secret)
	if err != nil || p.APIKeyID == nil || *p.APIKeyID != mcp.APIKey.ID || !slices.Equal(scopes, []string{"mcp:read", "mcp:write"}) ||
		!perms.Allows(identity.PermAPIKeyManage) || perms.Allows(identity.PermOwnerManage) {
		t.Fatalf("scoped auth: %+v %v %v %v", p, scopes, perms.Keys(), err)
	}
	if _, _, _, err := sa.AuthenticateAPIKeyScopes(context.Background(), "owletly_sk_"+uuid.NewString()); err == nil {
		t.Fatal("garbage key accepted")
	}
}

func TestAPIKeyCreatorRBAC(t *testing.T) {
	env := seeded(t)
	owner := login(t, env, "owner@dhakathreads.test", pw)
	members := testkit.JSON[struct {
		Data []identity.Member `json:"data"`
	}](t, env.Do(t, "GET", "/v1/identity/users", owner.AccessToken, nil))
	var acct uuid.UUID
	for _, mb := range members.Data {
		if mb.Email == "accounts@dhakathreads.test" {
			acct = mb.UserID
		}
	}
	// the accountant becomes an admin and creates an admin key for an AI assistant
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+acct.String(), owner.AccessToken, map[string]any{"roles": []string{"admin"}}), 200)
	admin := login(t, env, "accounts@dhakathreads.test", pw)
	rec := env.Do(t, "POST", "/v1/identity/api-keys", admin.AccessToken, map[string]any{"name": "assistant", "roles": []string{"admin"}, "scopes": []string{"mcp:write"}})
	testkit.Status(t, rec, 201)
	key := testkit.JSON[identity.CreatedKey](t, rec)
	sa := mustScoped(t, env)
	_, _, perms, err := sa.AuthenticateAPIKeyScopes(context.Background(), key.Secret)
	if err != nil || !perms.Allows(identity.PermAPIKeyManage) {
		t.Fatalf("admin key perms %v %v", perms.Keys(), err)
	}
	// demoted to viewer: the key can only do what its creator can do now
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+acct.String(), owner.AccessToken, map[string]any{"roles": []string{"viewer"}}), 200)
	_ = env.Deps.Cache.Del(context.Background(), "identity:principal:"+acct.String()+":"+owner.Tenant.ID.String())
	_, _, perms, err = sa.AuthenticateAPIKeyScopes(context.Background(), key.Secret)
	if err != nil || perms.Allows(identity.PermAPIKeyManage) || !perms.Allows(identity.PermAPIKeyRead) {
		t.Fatalf("demoted creator: %v %v", perms.Keys(), err)
	}
	// disabled: the key stops working on the MCP surface
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+acct.String(), owner.AccessToken, map[string]any{"disabled": true}), 200)
	_ = env.Deps.Cache.Del(context.Background(), "identity:principal:"+acct.String()+":"+owner.Tenant.ID.String())
	if _, _, _, err := sa.AuthenticateAPIKeyScopes(context.Background(), key.Secret); err == nil {
		t.Fatal("a key of a disabled creator still authenticates for MCP")
	}
}

func mustScoped(t *testing.T, env *testkit.Env) scopedAuthn {
	t.Helper()
	authn, err := ports.Get[httpx.Authenticator](env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	return authn.(scopedAuthn)
}

// 2026-12-05 review: a scoped key with identity.api_key.manage must not mint a key that does more than itself, and a
// key it mints inherits its creator (MCP narrows to that person) and dies with it.
func TestAPIKeyCannotMintBroaderKey(t *testing.T) {
	env := seeded(t)
	owner := login(t, env, "owner@dhakathreads.test", pw)
	rec := env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, map[string]any{"name": "zapier", "roles": []string{"admin"}, "scopes": []string{"read", "write"}})
	testkit.Status(t, rec, 201)
	parent := testkit.JSON[identity.CreatedKey](t, rec)
	if parent.APIKey.CreatedBy == nil {
		t.Fatal("a session-created key records its creator")
	}

	// every scope at once is refused for any caller (NEW-18: no full-access keys)
	rec = env.Do(t, "POST", "/v1/identity/api-keys", parent.Secret, map[string]any{"name": "child", "roles": []string{"admin"},
		"scopes": []string{"write", "mcp:write", "webhooks:manage"}})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "full_access_key_refused" {
		t.Fatalf("a full-access key: %d %s", rec.Code, rec.Body)
	}
	// broader scopes than the calling key: refused
	for _, sc := range [][]string{{"write", "webhooks:manage"}, {"webhooks:manage"}, {"mcp:read"}} {
		rec := env.Do(t, "POST", "/v1/identity/api-keys", parent.Secret, map[string]any{"name": "child", "roles": []string{"admin"}, "scopes": sc})
		if rec.Code != 403 || testkit.ProblemCode(rec) != "scope_exceeds_key" {
			t.Fatalf("key minted broader scopes %v: %d %s", sc, rec.Code, rec.Body)
		}
	}
	// more permissions than its roles: refused (owner keys need an owner)
	if rec := env.Do(t, "POST", "/v1/identity/api-keys", parent.Secret, map[string]any{"name": "child", "roles": []string{"owner"}}); rec.Code != 403 {
		t.Fatalf("admin key minted an owner key: %d %s", rec.Code, rec.Body)
	}
	// within its own power: allowed, with the creator inherited and the parent recorded
	rec = env.Do(t, "POST", "/v1/identity/api-keys", parent.Secret, map[string]any{"name": "child", "roles": []string{"viewer"}, "scopes": []string{"read"}})
	testkit.Status(t, rec, 201)
	child := testkit.JSON[identity.CreatedKey](t, rec)
	if child.APIKey.CreatedBy == nil || *child.APIKey.CreatedBy != *parent.APIKey.CreatedBy || child.APIKey.CreatedByKey == nil ||
		*child.APIKey.CreatedByKey != parent.APIKey.ID {
		t.Fatalf("child key creator %+v (parent %+v)", child.APIKey, parent.APIKey)
	}
	rec = env.Do(t, "POST", "/v1/identity/api-keys", parent.Secret, map[string]any{"name": "child-rw", "roles": []string{"admin"}})
	testkit.Status(t, rec, 201)
	childRW := testkit.JSON[identity.CreatedKey](t, rec)
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/api-keys", child.Secret, nil), 200)

	// revoking the parent revokes what it minted
	testkit.Status(t, env.Do(t, "DELETE", "/v1/identity/api-keys/"+parent.APIKey.ID.String(), owner.AccessToken, nil), 204)
	for _, k := range []identity.CreatedKey{parent, child, childRW} {
		if rec := env.Do(t, "GET", "/v1/identity/api-keys", k.Secret, nil); rec.Code != 401 {
			t.Fatalf("key %s still works after its parent was revoked: %d", k.APIKey.Name, rec.Code)
		}
	}
}

// 2026-12-05 review: the console sends an Idempotency-Key with "create key"; the key's secret must not be kept in
// platform.idempotency_keys (plaintext, no RLS, 24 h) nor handed out again on a replay.
func TestAPIKeySecretIsNotKeptForReplay(t *testing.T) {
	env := seeded(t)
	owner := login(t, env, "owner@dhakathreads.test", pw)
	body := map[string]any{"name": "once", "roles": []string{"viewer"}}
	rec := env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, body, "Idempotency-Key", "create-once-1")
	testkit.Status(t, rec, 201)
	key := testkit.JSON[identity.CreatedKey](t, rec)
	if !strings.HasPrefix(key.Secret, "owletly_sk_") {
		t.Fatalf("secret %q", key.Secret)
	}
	// a session token at login is not kept either
	testkit.Status(t, env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "owner@dhakathreads.test", "password": pw},
		"Idempotency-Key", "login-once-1"), 200)
	var leaked int
	if err := env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.idempotency_keys WHERE response_body IS NOT NULL AND
			(position(convert_to($1, 'UTF8') IN response_body) > 0 OR position(convert_to('"access_token":"', 'UTF8') IN response_body) > 0)`,
			key.Secret).Scan(&leaked)
	}); err != nil {
		t.Fatal(err)
	}
	if leaked != 0 {
		t.Fatalf("%d idempotency rows hold a secret", leaked)
	}
	again := env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, body, "Idempotency-Key", "create-once-1")
	if again.Code != 409 || testkit.ProblemCode(again) != "idempotent_secret_not_replayable" || strings.Contains(again.Body.String(), "owletly_sk_") {
		t.Fatalf("replay %d %s", again.Code, again.Body)
	}
	list := testkit.JSON[struct {
		Data []identity.APIKeyView `json:"data"`
	}](t, env.Do(t, "GET", "/v1/identity/api-keys", owner.AccessToken, nil))
	n := 0
	for _, k := range list.Data {
		if k.Name == "once" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the replay created %d keys", n)
	}
}
