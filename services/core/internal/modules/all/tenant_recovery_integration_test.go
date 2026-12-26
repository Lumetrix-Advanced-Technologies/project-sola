package all

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// BUG-0133: ops.finish_tenant_creation decides between finishing and rolling back an interrupted tenant creation by
// asking identity for the tenant's owners (contracts.Workspace.Owners). This runs it against the real identity module:
// a tenant whose owner exists is announced, one without is removed. (ops' own tests cover the crash points with a fake
// identity.)
func TestTenantRecoveryAsksTheRealIdentity(t *testing.T) {
	ctx := context.Background()
	env := testkit.NewWith(t, []module.Module{identity.New(), ops.New()}, nil)
	withOwner, ownerless := testkit.NewTenant(t, env.DB), testkit.NewTenant(t, env.DB) // created, never announced
	raw, _ := json.Marshal(map[string]any{"email": "owner@recovered.test", "name": "Owner", "role": "owner"})
	_, err := env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: ops.ActionAddWorkspaceMember, TenantID: &withOwner, Input: raw,
		Confirm: true, Actor: audit.System("test")}, nil)
	must.NoErr(t, err)
	for _, id := range []uuid.UUID{withOwner, ownerless} {
		payload, _ := json.Marshal(map[string]any{"tenant_id": id, "actor": "platform_admin:test", "owner_requested": true})
		_, err := env.Deps.Jobs.Enqueue(ctx, jobs.Job{Kind: ops.JobFinishTenantCreation, Payload: payload})
		must.NoErr(t, err)
	}
	if n := env.RunJobs(t, ops.JobFinishTenantCreation); n != 2 {
		t.Fatalf("recovery job runs = %d", n)
	}
	var announced, ownerlessLeft int
	var after []byte
	must.NoErr(t, env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*), max(after::text) FROM platform.audit_log WHERE action = 'ops.tenant.created' AND resource_id = $1`,
			withOwner.String()).Scan(&announced, &after); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.tenants WHERE id = $1`, ownerless).Scan(&ownerlessLeft)
	}))
	var rec struct {
		Recovered bool `json:"recovered"`
		Owner     struct {
			Email string `json:"email"`
		} `json:"owner"`
	}
	if announced != 1 || json.Unmarshal(after, &rec) != nil || !rec.Recovered || rec.Owner.Email != "owner@recovered.test" {
		t.Fatalf("tenant with an owner: %d announcements, after %s", announced, after)
	}
	if ownerlessLeft != 0 {
		t.Fatal("a tenant without its requested owner must be rolled back")
	}
}
