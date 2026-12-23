package identity_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type meBranches struct {
	Roles     []string    `json:"roles"`
	BranchIDs []uuid.UUID `json:"branch_ids"`
}

type membersPage struct {
	Data []identity.Member `json:"data"`
}

// Branch-scoped roles (public beta, track B2): a membership narrowed to branches carries them on the session and in
// /me; owners and admins are never narrowed; a branch manager sees and shapes only the staff of their branches and
// grants branch roles only; the role catalogue lists the two new roles.
func TestBranchScopedMembers(t *testing.T) {
	env := seeded(t)
	owner := login(t, env, "owner@dhakathreads.test", pw)
	a, b, c := uuid.New(), uuid.New(), uuid.New()

	roles := testkit.JSON[struct {
		Data []identity.RoleView `json:"data"`
	}](t, env.Do(t, "GET", "/v1/identity/roles", owner.AccessToken, nil))
	var names []string
	for _, r := range roles.Data {
		names = append(names, r.Role)
	}
	if !slices.Contains(names, "cashier") || !slices.Contains(names, "branch_manager") {
		t.Fatalf("roles = %v", names)
	}

	// a cashier of branch A: the session and /me carry the branch
	inv := testkit.JSON[identity.InviteResult](t, env.Do(t, "POST", "/v1/identity/users", owner.AccessToken,
		map[string]any{"email": "till@dhakathreads.test", "name": "Till", "roles": []string{"cashier"}, "branch_ids": []uuid.UUID{a, a}, "password": "a-strong-password"}))
	if !slices.Equal(inv.Member.BranchIDs, []uuid.UUID{a}) {
		t.Fatalf("invited cashier branches = %v", inv.Member.BranchIDs)
	}
	till := login(t, env, "till@dhakathreads.test", "a-strong-password")
	if m := testkit.JSON[meBranches](t, env.Do(t, "GET", "/v1/identity/me", till.AccessToken, nil)); !slices.Equal(m.BranchIDs, []uuid.UUID{a}) {
		t.Fatalf("cashier /me branch_ids = %v", m.BranchIDs)
	}
	// a cashier reads nothing of the workspace's members (no viewer rule)
	if rec := env.Do(t, "GET", "/v1/identity/users", till.AccessToken, nil); rec.Code != 403 {
		t.Fatalf("cashier lists members: %d %s", rec.Code, rec.Body)
	}

	// owners and admins are never narrowed: branches on them are refused, and a promotion drops them
	if rec := env.Do(t, "POST", "/v1/identity/users", owner.AccessToken,
		map[string]any{"email": "boss2@dhakathreads.test", "roles": []string{"admin"}, "branch_ids": []uuid.UUID{a}}); rec.Code != 422 || testkit.ProblemCode(rec) != "branch_scope_not_applicable" {
		t.Fatalf("admin with branches: %d %s", rec.Code, rec.Body)
	}
	mgr := testkit.JSON[identity.InviteResult](t, env.Do(t, "POST", "/v1/identity/users", owner.AccessToken,
		map[string]any{"email": "mgr@dhakathreads.test", "name": "Manager", "roles": []string{"branch_manager"}, "branch_ids": []uuid.UUID{b, a}, "password": "a-strong-password"}))
	if !slices.Equal(mgr.Member.BranchIDs, normalised(a, b)) {
		t.Fatalf("manager branches = %v", mgr.Member.BranchIDs)
	}
	mgrPath := "/v1/identity/users/" + mgr.Member.UserID.String()
	if rec := env.Do(t, "PATCH", mgrPath, owner.AccessToken, map[string]any{"roles": []string{"admin"}, "branch_ids": []uuid.UUID{a}}); rec.Code != 422 {
		t.Fatalf("admin keeping branches: %d %s", rec.Code, rec.Body)
	}
	promoted := testkit.JSON[identity.Member](t, env.Do(t, "PATCH", mgrPath, owner.AccessToken, map[string]any{"roles": []string{"admin"}}))
	if promoted.BranchIDs != nil {
		t.Fatalf("a promoted admin kept branches %v", promoted.BranchIDs)
	}
	// and back to a branch manager of A and B; [] clears, a list sets
	back := testkit.JSON[identity.Member](t, env.Do(t, "PATCH", mgrPath, owner.AccessToken, map[string]any{"roles": []string{"branch_manager"}, "branch_ids": []uuid.UUID{a, b}}))
	if !slices.Equal(back.BranchIDs, normalised(a, b)) {
		t.Fatalf("manager branches after PATCH = %v", back.BranchIDs)
	}
	cleared := testkit.JSON[identity.Member](t, env.Do(t, "PATCH", mgrPath, owner.AccessToken, map[string]any{"branch_ids": []uuid.UUID{}}))
	if cleared.BranchIDs != nil {
		t.Fatalf("[] did not clear the branches: %v", cleared.BranchIDs)
	}
	testkit.Status(t, env.Do(t, "PATCH", mgrPath, owner.AccessToken, map[string]any{"branch_ids": []uuid.UUID{a, b}}), 200)
	manager := login(t, env, "mgr@dhakathreads.test", "a-strong-password")
	if m := testkit.JSON[meBranches](t, env.Do(t, "GET", "/v1/identity/me", manager.AccessToken, nil)); !slices.Equal(m.BranchIDs, normalised(a, b)) {
		t.Fatalf("manager /me branch_ids = %v", m.BranchIDs)
	}

	// the manager lists the staff of A and B only: the cashier, not the owner or the other seeded members
	page := testkit.JSON[membersPage](t, env.Do(t, "GET", "/v1/identity/users", manager.AccessToken, nil))
	if len(page.Data) != 2 || page.Data[0].Email != "till@dhakathreads.test" && page.Data[1].Email != "till@dhakathreads.test" {
		t.Fatalf("manager sees %+v", page.Data)
	}
	for _, m := range page.Data {
		if m.BranchIDs == nil {
			t.Fatalf("manager sees an unscoped member %s", m.Email)
		}
	}
	tillPath := "/v1/identity/users/" + inv.Member.UserID.String()
	// grants branch roles only, within their branches, never without branches
	for _, c := range []struct {
		body map[string]any
		want string
	}{
		{map[string]any{"roles": []string{"admin"}}, "permission_denied"},
		{map[string]any{"roles": []string{"accountant"}}, "permission_denied"},
		{map[string]any{"branch_ids": []uuid.UUID{c}}, "branch_forbidden"},
		{map[string]any{"branch_ids": []uuid.UUID{}}, "branch_forbidden"},
	} {
		if rec := env.Do(t, "PATCH", tillPath, manager.AccessToken, c.body); rec.Code != 403 || testkit.ProblemCode(rec) != c.want {
			t.Fatalf("manager PATCH %v: %d %s, want 403 %s", c.body, rec.Code, rec.Body, c.want)
		}
	}
	moved := testkit.JSON[identity.Member](t, env.Do(t, "PATCH", tillPath, manager.AccessToken, map[string]any{"branch_ids": []uuid.UUID{b}}))
	if !slices.Equal(moved.BranchIDs, []uuid.UUID{b}) {
		t.Fatalf("manager moved the cashier to %v", moved.BranchIDs)
	}
	// the owner is not the manager's staff
	ownerID := userID(t, env, "owner@dhakathreads.test")
	if rec := env.Do(t, "PATCH", "/v1/identity/users/"+ownerID.String(), manager.AccessToken, map[string]any{"roles": []string{"viewer"}}); rec.Code != 403 || testkit.ProblemCode(rec) != "branch_forbidden" {
		t.Fatalf("manager edits the owner: %d %s", rec.Code, rec.Body)
	}
	// inviting: branches required, within A and B, branch roles only
	if rec := env.Do(t, "POST", "/v1/identity/users", manager.AccessToken, map[string]any{"email": "x1@dhakathreads.test", "roles": []string{"cashier"}}); rec.Code != 403 {
		t.Fatalf("manager invites without branches: %d %s", rec.Code, rec.Body)
	}
	if rec := env.Do(t, "POST", "/v1/identity/users", manager.AccessToken, map[string]any{"email": "x2@dhakathreads.test", "roles": []string{"cashier"}, "branch_ids": []uuid.UUID{c}}); rec.Code != 403 {
		t.Fatalf("manager invites into C: %d %s", rec.Code, rec.Body)
	}
	if rec := env.Do(t, "POST", "/v1/identity/users", manager.AccessToken, map[string]any{"email": "x3@dhakathreads.test", "roles": []string{"marketer"}, "branch_ids": []uuid.UUID{a}}); rec.Code != 403 {
		t.Fatalf("manager invites a marketer: %d %s", rec.Code, rec.Body)
	}
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/users", manager.AccessToken, map[string]any{"email": "x4@dhakathreads.test", "roles": []string{"cashier"}, "branch_ids": []uuid.UUID{a}}), 201)
	// the cashier's session follows the move within the cache window
	_ = env.Deps.Cache.Del(context.Background(), "identity:principal:"+inv.Member.UserID.String()+":"+owner.Tenant.ID.String())
	if m := testkit.JSON[meBranches](t, env.Do(t, "GET", "/v1/identity/me", till.AccessToken, nil)); !slices.Equal(m.BranchIDs, []uuid.UUID{b}) {
		t.Fatalf("cashier /me after the move = %v", m.BranchIDs)
	}
}

// An API key may be limited to branches: the limit rides on its principal, a key creates no key reaching further,
// and the key never reaches a branch its creator cannot (the creator's current branches narrow it on every use).
func TestBranchScopedAPIKeys(t *testing.T) {
	env := seeded(t)
	ctx := context.Background()
	owner := login(t, env, "owner@dhakathreads.test", pw)
	a, b, c := uuid.New(), uuid.New(), uuid.New()

	// a second owner creates the keys, so demoting them later does not touch the last owner
	acct := userID(t, env, "accounts@dhakathreads.test")
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+acct.String(), owner.AccessToken, map[string]any{"roles": []string{"owner"}}), 200)
	second := login(t, env, "accounts@dhakathreads.test", pw)

	key := testkit.JSON[identity.CreatedKey](t, env.Do(t, "POST", "/v1/identity/api-keys", second.AccessToken,
		map[string]any{"name": "till A+B", "roles": []string{"admin"}, "scopes": []string{"read", "write"}, "branch_ids": []uuid.UUID{b, a}}))
	if !slices.Equal(key.APIKey.BranchIDs, normalised(a, b)) {
		t.Fatalf("key branches = %v", key.APIKey.BranchIDs)
	}
	if m := testkit.JSON[meBranches](t, env.Do(t, "GET", "/v1/identity/me", key.Secret, nil)); !slices.Equal(m.BranchIDs, normalised(a, b)) {
		t.Fatalf("key /me branch_ids = %v", m.BranchIDs)
	}
	listed := testkit.JSON[struct {
		Data []identity.APIKeyView `json:"data"`
	}](t, env.Do(t, "GET", "/v1/identity/api-keys", second.AccessToken, nil))
	if i := slices.IndexFunc(listed.Data, func(k identity.APIKeyView) bool { return k.ID == key.APIKey.ID }); i < 0 || !slices.Equal(listed.Data[i].BranchIDs, normalised(a, b)) {
		t.Fatalf("listed keys = %+v", listed.Data)
	}
	// a key limited to A and B mints keys within A and B only, and never an unlimited one
	if rec := env.Do(t, "POST", "/v1/identity/api-keys", key.Secret, map[string]any{"name": "child", "roles": []string{"viewer"}, "branch_ids": []uuid.UUID{c}}); rec.Code != 403 || testkit.ProblemCode(rec) != "branch_forbidden" {
		t.Fatalf("child key into C: %d %s", rec.Code, rec.Body)
	}
	if rec := env.Do(t, "POST", "/v1/identity/api-keys", key.Secret, map[string]any{"name": "child", "roles": []string{"viewer"}}); rec.Code != 403 {
		t.Fatalf("unlimited child key: %d %s", rec.Code, rec.Body)
	}
	child := testkit.JSON[identity.CreatedKey](t, env.Do(t, "POST", "/v1/identity/api-keys", key.Secret, map[string]any{"name": "child", "roles": []string{"viewer"}, "branch_ids": []uuid.UUID{a}}))
	if !slices.Equal(child.APIKey.BranchIDs, []uuid.UUID{a}) {
		t.Fatalf("child key branches = %v", child.APIKey.BranchIDs)
	}
	// an unlimited key by an unscoped owner reaches every branch
	wide := testkit.JSON[identity.CreatedKey](t, env.Do(t, "POST", "/v1/identity/api-keys", second.AccessToken, map[string]any{"name": "wide", "roles": []string{"viewer"}}))
	if m := testkit.JSON[meBranches](t, env.Do(t, "GET", "/v1/identity/me", wide.Secret, nil)); m.BranchIDs != nil {
		t.Fatalf("unlimited key /me branch_ids = %v", m.BranchIDs)
	}

	// the creator becomes a branch manager of A alone: the A+B key reaches A, the wide key reaches A, the child still A
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+acct.String(), owner.AccessToken, map[string]any{"roles": []string{"branch_manager"}, "branch_ids": []uuid.UUID{a}}), 200)
	_ = env.Deps.Cache.Del(ctx, "identity:principal:"+acct.String()+":"+owner.Tenant.ID.String())
	for name, secret := range map[string]string{"A+B key": key.Secret, "wide key": wide.Secret, "child": child.Secret} {
		if m := testkit.JSON[meBranches](t, env.Do(t, "GET", "/v1/identity/me", secret, nil)); !slices.Equal(m.BranchIDs, []uuid.UUID{a}) {
			t.Fatalf("%s after the creator was scoped to A: %v", name, m.BranchIDs)
		}
	}
	// scoped to B instead: the child (A only) reaches nothing — lists are refused rather than empty
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+acct.String(), owner.AccessToken, map[string]any{"branch_ids": []uuid.UUID{b}}), 200)
	_ = env.Deps.Cache.Del(ctx, "identity:principal:"+acct.String()+":"+owner.Tenant.ID.String())
	if m := testkit.JSON[meBranches](t, env.Do(t, "GET", "/v1/identity/me", child.Secret, nil)); m.BranchIDs == nil || len(m.BranchIDs) != 0 {
		t.Fatalf("child key of a creator who lost A: %v", m.BranchIDs)
	}
	if rec := env.Do(t, "GET", "/v1/identity/users", child.Secret, nil); rec.Code != 403 || testkit.ProblemCode(rec) != "branch_forbidden" {
		t.Fatalf("members list for a key that reaches no branch: %d %s, want 403 branch_forbidden", rec.Code, rec.Body)
	}
}

func normalised(ids ...uuid.UUID) []uuid.UUID {
	out := slices.Clone(ids)
	slices.SortFunc(out, func(x, y uuid.UUID) int { return slices.Compare(x[:], y[:]) })
	return out
}
