package identity_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type auditPage struct {
	Data       []identity.AuditEvent `json:"data"`
	NextCursor *string               `json:"next_cursor"`
}

// Beta E17: GET /v1/identity/audit shows a workspace's owners and admins what was done in it — their own rows of
// platform.audit_log only (the table has no RLS; the scope is the principal's tenant, never a parameter), newest
// first with cursor pagination and the actor and action filters, projected without payloads, client addresses or
// request ids; an operator appears as "Owletly support". Staff, API keys and assistants are refused.
func TestWorkspaceActivityLog(t *testing.T) {
	env := seeded(t)
	ctx := context.Background()
	owner := login(t, env, "owner@dhakathreads.test", pw)
	dhaka := owner.Tenant.ID
	ownerID := userID(t, env, "owner@dhakathreads.test")

	// rows of this workspace: an admin and a sales member invited, a key created and revoked
	rec := env.Do(t, "POST", "/v1/identity/users", owner.AccessToken, map[string]any{"email": "admin@dhakathreads.test", "name": "Admin Person", "roles": []string{"admin"}})
	testkit.Status(t, rec, 201)
	adminInv := testkit.JSON[identity.InviteResult](t, rec)
	key := testkit.JSON[identity.CreatedKey](t, env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, map[string]any{"name": "reporting", "roles": []string{"admin"}}))
	testkit.Status(t, env.Do(t, "DELETE", "/v1/identity/api-keys/"+key.APIKey.ID.String(), owner.AccessToken, nil), 204)
	// a support read by an operator, as ops records it: a platform_admin actor with a name, a client address and a payload
	if err := env.Deps.Audit.RecordStandalone(ctx, audit.Entry{TenantID: &dhaka, Actor: audit.Actor{Type: audit.ActorPlatformAdmin, ID: uuid.New().String(), Name: "Ops Lead"},
		Action: "ops.tenant.data_viewed", Resource: "platform.audit_log", IP: "203.0.113.9", RequestID: "req-support-1",
		After: map[string]any{"reason": "ticket 42", "email": "secret-payload@dhakathreads.test"}}); err != nil {
		t.Fatal(err)
	}
	// another workspace with rows of its own
	rec = env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Chittagong Crafts", "slug": "ctg-crafts",
		"email": "founder@ctg.test", "password": "long-enough-pass", "name": "Founder"})
	testkit.Status(t, rec, 201)
	ctg := testkit.JSON[session](t, rec)
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/api-keys", ctg.AccessToken, map[string]any{"name": "ctg-key"}), 201)

	countRows := func(tid uuid.UUID) int {
		t.Helper()
		var n int
		if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM platform.audit_log WHERE tenant_id=$1`, tid).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	list := func(token, query string) (auditPage, string) {
		t.Helper()
		rec := env.Do(t, "GET", "/v1/identity/audit"+query, token, nil)
		testkit.Status(t, rec, 200)
		return testkit.JSON[auditPage](t, rec), rec.Body.String()
	}

	// the owner sees every row of the workspace and nothing of the other one
	page, raw := list(owner.AccessToken, "?limit=200")
	if len(page.Data) != countRows(dhaka) || page.NextCursor != nil {
		t.Fatalf("owner sees %d rows, the workspace has %d (next %v)", len(page.Data), countRows(dhaka), page.NextCursor)
	}
	var sawSupport, sawKey bool
	for i, e := range page.Data {
		if i > 0 && e.At.After(page.Data[i-1].At) {
			t.Fatalf("not newest first at %d", i)
		}
		switch e.Action {
		case "ops.tenant.data_viewed":
			sawSupport = true
			if e.Actor.Type != audit.ActorPlatformAdmin || e.Actor.ID != "" || e.Actor.Name != "Owletly support" {
				t.Fatalf("operator shown as %+v", e.Actor)
			}
		case "identity.api_key.revoked":
			sawKey = true
			if e.Actor.Type != audit.ActorUser || e.Actor.ID != ownerID.String() || e.Resource == "" || e.ResourceID != key.APIKey.ID.String() {
				t.Fatalf("key revocation shown as %+v", e)
			}
		}
	}
	if !sawSupport || !sawKey {
		t.Fatalf("rows missing: support %v, key %v in %s", sawSupport, sawKey, raw)
	}
	// the projection carries no payloads, client addresses, request ids or operator names
	for _, leak := range []string{"203.0.113.9", "req-support-1", "secret-payload", "Ops Lead", "ticket 42", `"after"`, `"before"`, `"ip"`, `"request_id"`, "ctg-key", "ctg-crafts"} {
		if strings.Contains(raw, leak) {
			t.Fatalf("the merchant's log carries %q: %s", leak, raw)
		}
	}

	// cursor pagination: two at a time, no overlap, the same rows
	var ids []uuid.UUID
	cursor := ""
	for pages := 0; ; pages++ {
		p, _ := list(owner.AccessToken, "?limit=2"+cursor)
		for _, e := range p.Data {
			ids = append(ids, e.ID)
		}
		if p.NextCursor == nil {
			break
		}
		if len(p.Data) != 2 || pages > 50 {
			t.Fatalf("page %d: %d rows", pages, len(p.Data))
		}
		cursor = "&cursor=" + *p.NextCursor
	}
	seen := map[uuid.UUID]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Fatalf("row %s twice across pages", id)
		}
		seen[id] = true
	}
	if len(ids) != len(page.Data) {
		t.Fatalf("paged %d rows, listed %d", len(ids), len(page.Data))
	}
	if rec := env.Do(t, "GET", "/v1/identity/audit?cursor=not-a-cursor", owner.AccessToken, nil); rec.Code != 400 || problemCode(t, rec.Body.Bytes()) != "invalid_cursor" {
		t.Fatalf("malformed cursor: %d %s", rec.Code, rec.Body)
	}

	// filters: by actor id and by action prefix; a bad action filter is 400
	p, _ := list(owner.AccessToken, "?actor="+ownerID.String())
	if len(p.Data) == 0 {
		t.Fatal("no rows for the owner's actor id")
	}
	for _, e := range p.Data {
		if e.Actor.ID != ownerID.String() {
			t.Fatalf("actor filter let through %+v", e.Actor)
		}
	}
	p, _ = list(owner.AccessToken, "?action=identity.api_key.")
	if len(p.Data) != 2 {
		t.Fatalf("action prefix filter: %d rows", len(p.Data))
	}
	for _, e := range p.Data {
		if !strings.HasPrefix(e.Action, "identity.api_key.") {
			t.Fatalf("action filter let through %s", e.Action)
		}
	}
	if rec := env.Do(t, "GET", "/v1/identity/audit?action=DROP%20TABLE", owner.AccessToken, nil); rec.Code != 400 {
		t.Fatalf("bad action filter: %d %s", rec.Code, rec.Body)
	}
	// the scope is the session's workspace: a tenant_id parameter changes nothing
	p, raw = list(owner.AccessToken, "?tenant_id="+ctg.Tenant.ID.String()+"&limit=200")
	if len(p.Data) != countRows(dhaka) || strings.Contains(raw, "ctg-key") {
		t.Fatalf("tenant_id parameter widened the read: %d rows %s", len(p.Data), raw)
	}
	// ...and the other owner sees only their own
	p, raw = list(ctg.AccessToken, "?limit=200")
	if len(p.Data) != countRows(ctg.Tenant.ID) || strings.Contains(raw, "reporting") || strings.Contains(raw, ownerID.String()) {
		t.Fatalf("the other workspace's owner sees %d rows: %s", len(p.Data), raw)
	}

	// an admin reads it too; a sales member and an API key do not
	admin := login(t, env, "admin@dhakathreads.test", adminInv.TemporaryPassword)
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/auth/change-password", admin.AccessToken,
		map[string]string{"current_password": adminInv.TemporaryPassword, "new_password": "a-real-password-1"}), 204)
	admin = login(t, env, "admin@dhakathreads.test", "a-real-password-1")
	if p, _ = list(admin.AccessToken, ""); len(p.Data) == 0 {
		t.Fatal("the admin sees nothing")
	}
	sales := login(t, env, "sales@dhakathreads.test", pw)
	if rec := env.Do(t, "GET", "/v1/identity/audit", sales.AccessToken, nil); rec.Code != 403 || problemCode(t, rec.Body.Bytes()) != "owner_or_admin_required" {
		t.Fatalf("sales member: %d %s", rec.Code, rec.Body)
	}
	adminKey := testkit.JSON[identity.CreatedKey](t, env.Do(t, "POST", "/v1/identity/api-keys", owner.AccessToken, map[string]any{"name": "assistant", "roles": []string{"admin"}}))
	if rec := env.Do(t, "GET", "/v1/identity/audit", adminKey.Secret, nil); rec.Code != 403 || problemCode(t, rec.Body.Bytes()) != "user_required" {
		t.Fatalf("API key: %d %s", rec.Code, rec.Body)
	}
}
