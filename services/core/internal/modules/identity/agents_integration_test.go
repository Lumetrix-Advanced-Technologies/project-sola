package identity_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil || apperr.From(err).Code != code {
		t.Fatalf("error %v, want %s", err, code)
	}
}

// The autopilot's agent principal (public beta, track C2; contracts.AgentPrincipals): an API-key row with no secret
// and no role that holds exactly the permissions it was given — never an owner-only one, never one its giver lacks —
// listed and revocable on the API keys page, narrowed to its creator's current access on every use, and never revived
// once revoked.
func TestAgentPrincipals(t *testing.T) {
	env := seeded(t)
	ctx := context.Background()
	owner := login(t, env, "owner@dhakathreads.test", pw)
	tid := owner.Tenant.ID
	ownerID, accountsID := userID(t, env, "owner@dhakathreads.test"), userID(t, env, "accounts@dhakathreads.test")
	ap := ports.MustGet[contracts.AgentPrincipals](env.Deps.Ports)
	sync := func(by uuid.UUID, perms ...string) (contracts.AgentPrincipal, bool, error) {
		return ap.SyncAgent(ctx, tid, contracts.AgentSync{Agent: "pilot", Permissions: perms, By: &by, Reason: "test"})
	}

	// refused: owner-only rights, unknown permissions, and rights the giver does not hold
	_, _, err := sync(ownerID, identity.PermOwnerManage)
	wantCode(t, err, "validation_failed")
	_, _, err = sync(ownerID, "nope.thing.manage")
	wantCode(t, err, "validation_failed")
	_, _, err = sync(accountsID, identity.PermCompanyManage)
	wantCode(t, err, "permission_denied")
	_, err = ap.ActiveAgent(ctx, tid, "pilot")
	wantCode(t, err, "agent_not_set_up")
	// nothing enabled and no principal: none is made
	if _, ok, err := sync(ownerID); err != nil || ok {
		t.Fatalf("empty sync: ok %v err %v", ok, err)
	}

	a, ok, err := sync(ownerID, identity.PermUserRead, identity.PermCompanyManage, identity.PermUserRead)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if a.Name != "pilot@"+owner.Tenant.Slug || a.Agent != "pilot" || !slices.Equal(a.Permissions, []string{identity.PermCompanyManage, identity.PermUserRead}) ||
		a.CreatedBy == nil || *a.CreatedBy != ownerID || a.RevokedAt != nil {
		t.Fatalf("created %+v", a)
	}
	// the row: no role, no usable secret, and the database refuses a role on it
	var roles []string
	var hash string
	if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT roles, key_hash FROM identity.api_keys WHERE id=$1`, a.ID).Scan(&roles, &hash)
	}); err != nil || len(roles) != 0 || hash[:6] != "agent:" {
		t.Fatalf("row roles %v hash %q err %v", roles, hash, err)
	}
	if err := env.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE identity.api_keys SET roles='{owner}' WHERE id=$1`, a.ID)
		return err
	}); err == nil {
		t.Fatal("an agent principal took the owner role")
	}

	// listed on the API keys page, kind agent
	list := testkit.JSON[struct {
		Data []identity.APIKeyView `json:"data"`
	}](t, env.Do(t, "GET", "/v1/identity/api-keys", owner.AccessToken, nil))
	var row *identity.APIKeyView
	for i := range list.Data {
		if list.Data[i].ID == a.ID {
			row = &list.Data[i]
		}
	}
	if row == nil || row.Kind != identity.KeyKindAgent || row.Agent != "pilot" || len(row.Roles) != 0 || row.FullAccess ||
		!slices.Equal(row.AgentPermissions, a.Permissions) {
		t.Fatalf("listed %+v", row)
	}

	got, err := ap.ActiveAgent(ctx, tid, "pilot")
	if err != nil || got.ID != a.ID || !slices.Equal(got.Permissions, a.Permissions) {
		t.Fatalf("active %+v %v", got, err)
	}
	// the same permissions again change nothing; new ones update the same principal
	if b, _, err := sync(ownerID, identity.PermCompanyManage, identity.PermUserRead); err != nil || b.ID != a.ID || b.UpdatedAt == nil || !b.UpdatedAt.Equal(*a.UpdatedAt) {
		t.Fatalf("resync %+v %v", b, err)
	}
	b, _, err := sync(ownerID, identity.PermUserRead)
	if err != nil || b.ID != a.ID || !slices.Equal(b.Permissions, []string{identity.PermUserRead}) {
		t.Fatalf("narrowed %+v %v", b, err)
	}
	var created, changed int
	if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE action='identity.agent.created'), count(*) FILTER (WHERE action='identity.agent.permissions_changed')
			FROM platform.audit_log WHERE tenant_id=$1 AND resource_id=$2`, tid, a.ID.String()).Scan(&created, &changed)
	}); err != nil || created != 1 || changed != 1 {
		t.Fatalf("audit created %d changed %d err %v", created, changed, err)
	}

	// revoked on the keys page: the agent can do nothing, and is never revived
	testkit.Status(t, env.Do(t, "DELETE", "/v1/identity/api-keys/"+a.ID.String(), owner.AccessToken, nil), 204)
	_, err = ap.ActiveAgent(ctx, tid, "pilot")
	wantCode(t, err, "agent_revoked")
	if l, ok, err := ap.LatestAgent(ctx, tid, "pilot"); err != nil || !ok || l.ID != a.ID || l.RevokedAt == nil {
		t.Fatalf("latest %+v %v %v", l, ok, err)
	}

	// a new principal (a new id) only when a person enables an action again; this one is narrowed to its creator
	c, ok, err := sync(accountsID, identity.PermCompanyRead)
	if err != nil || !ok || c.ID == a.ID || *c.CreatedBy != accountsID {
		t.Fatalf("new principal %+v %v %v", c, ok, err)
	}
	if got, err := ap.ActiveAgent(ctx, tid, "pilot"); err != nil || !slices.Equal(got.Permissions, []string{identity.PermCompanyRead}) {
		t.Fatalf("active %+v %v", got, err)
	}
	// the creator becomes a cashier (no company read): the principal loses it on the next use
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+accountsID.String(), owner.AccessToken, map[string]any{"roles": []string{"cashier"}}), 200)
	if got, err := ap.ActiveAgent(ctx, tid, "pilot"); err != nil || len(got.Permissions) != 0 {
		t.Fatalf("narrowed to the creator: %+v %v", got, err)
	}
	// the creator is disabled: the principal stops
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+accountsID.String(), owner.AccessToken, map[string]any{"disabled": true}), 200)
	_, err = ap.ActiveAgent(ctx, tid, "pilot")
	wantCode(t, err, "agent_creator_lost_access")
}

// The agent principal follows its LAST giver (contracts.AgentPrincipals): it reaches exactly that person's current
// branches (B2) and is narrowed to their permissions; when that person loses access, a sync by a current owner makes
// the same principal work again under the owner, and a sync by an operator tool (no person) keeps the giver.
func TestAgentPrincipalFollowsItsGiver(t *testing.T) {
	env := seeded(t)
	ctx := context.Background()
	owner := login(t, env, "owner@dhakathreads.test", pw)
	tid := owner.Tenant.ID
	ownerID, acct := userID(t, env, "owner@dhakathreads.test"), userID(t, env, "accounts@dhakathreads.test")
	ap := ports.MustGet[contracts.AgentPrincipals](env.Deps.Ports)
	sync := func(by *uuid.UUID, perms ...string) contracts.AgentPrincipal {
		t.Helper()
		a, ok, err := ap.SyncAgent(ctx, tid, contracts.AgentSync{Agent: "pilot", Permissions: perms, By: by, Reason: "test"})
		if err != nil || !ok {
			t.Fatalf("sync by %v: %v %v", by, ok, err)
		}
		return a
	}
	dropCache := func(u uuid.UUID) { _ = env.Deps.Cache.Del(ctx, "identity:principal:"+u.String()+":"+tid.String()) }
	a, b := uuid.New(), uuid.New()

	// a branch manager of A and B gives the agent its rights: it reaches A and B only
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+acct.String(), owner.AccessToken,
		map[string]any{"roles": []string{"branch_manager"}, "branch_ids": []uuid.UUID{b, a}}), 200)
	dropCache(acct)
	first := sync(&acct, identity.PermUserRead)
	got, err := ap.ActiveAgent(ctx, tid, "pilot")
	if err != nil || !slices.Equal(got.BranchIDs, normalised(a, b)) || !slices.Equal(got.Permissions, []string{identity.PermUserRead}) {
		t.Fatalf("scoped giver: %+v %v", got, err)
	}
	if l, ok, err := ap.LatestAgent(ctx, tid, "pilot"); err != nil || !ok || !slices.Equal(l.BranchIDs, normalised(a, b)) {
		t.Fatalf("latest of a scoped giver: %+v %v %v", l, ok, err)
	}
	// the giver is narrowed to B: so is the agent, on its next use
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+acct.String(), owner.AccessToken, map[string]any{"branch_ids": []uuid.UUID{b}}), 200)
	dropCache(acct)
	if got, err := ap.ActiveAgent(ctx, tid, "pilot"); err != nil || !slices.Equal(got.BranchIDs, []uuid.UUID{b}) {
		t.Fatalf("giver narrowed to B: %+v %v", got, err)
	}

	// the giver is disabled: the agent stops ...
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+acct.String(), owner.AccessToken, map[string]any{"disabled": true}), 200)
	dropCache(acct)
	_, err = ap.ActiveAgent(ctx, tid, "pilot")
	wantCode(t, err, "agent_creator_lost_access")
	// ... and an operator tool's sync (no person) keeps that giver, so it stays stopped
	if op := sync(nil, identity.PermUserRead); op.ID != first.ID || op.CreatedBy == nil || *op.CreatedBy != acct {
		t.Fatalf("operator sync %+v", op)
	}
	_, err = ap.ActiveAgent(ctx, tid, "pilot")
	wantCode(t, err, "agent_creator_lost_access")
	// the owner syncs the SAME permissions: the same principal, now narrowed to the owner (every branch) and working
	again := sync(&ownerID, identity.PermUserRead)
	if again.ID != first.ID || again.CreatedBy == nil || *again.CreatedBy != ownerID || again.BranchIDs != nil {
		t.Fatalf("owner re-sync %+v", again)
	}
	got, err = ap.ActiveAgent(ctx, tid, "pilot")
	if err != nil || got.ID != first.ID || got.BranchIDs != nil || !slices.Equal(got.Permissions, []string{identity.PermUserRead}) {
		t.Fatalf("recovered: %+v %v", got, err)
	}
	// an action the owner switches on later is not cut back to the earlier giver's role (a branch manager holds no
	// company.manage)
	sync(&ownerID, identity.PermUserRead, identity.PermCompanyManage)
	if got, err := ap.ActiveAgent(ctx, tid, "pilot"); err != nil || !slices.Contains(got.Permissions, identity.PermCompanyManage) {
		t.Fatalf("owner's later action: %+v %v", got, err)
	}
	var givers int
	if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.audit_log WHERE tenant_id=$1 AND resource_id=$2
			AND action='identity.agent.permissions_changed' AND after->>'given_by'=$3`, tid, first.ID.String(), ownerID.String()).Scan(&givers)
	}); err != nil || givers != 2 {
		t.Fatalf("audited giver changes %d %v", givers, err)
	}
	// a sync back after a rolled-back change (pilot's reconcile) puts back the giver it replaced, unchecked: here the
	// disabled branch manager, so the agent stops again, as it was before the owner's sync
	back, ok, err := ap.SyncAgent(ctx, tid, contracts.AgentSync{Agent: "pilot", Permissions: []string{identity.PermUserRead}, Giver: &acct, Reason: "rolled back"})
	if err != nil || !ok || back.ID != first.ID || back.CreatedBy == nil || *back.CreatedBy != acct {
		t.Fatalf("sync back %+v %v %v", back, ok, err)
	}
	_, err = ap.ActiveAgent(ctx, tid, "pilot")
	wantCode(t, err, "agent_creator_lost_access")
	// a person's sync wins over a Giver
	if p, _, err := ap.SyncAgent(ctx, tid, contracts.AgentSync{Agent: "pilot", Permissions: []string{identity.PermUserRead}, By: &ownerID, Giver: &acct}); err != nil ||
		p.CreatedBy == nil || *p.CreatedBy != ownerID {
		t.Fatalf("By and Giver %+v %v", p, err)
	}
}
