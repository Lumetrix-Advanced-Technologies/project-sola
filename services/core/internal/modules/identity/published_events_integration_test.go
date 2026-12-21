package identity_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// publishedEvent is one outbox row: its subject, raw payload and decoded payload.
type publishedEvent struct {
	Subject string
	Raw     string
	Data    map[string]any
}

// publishedEvents returns the events of type typ written for tenant, oldest first.
func publishedEvents(t *testing.T, env *testkit.Env, tenant uuid.UUID, typ string) []publishedEvent {
	t.Helper()
	var out []publishedEvent
	ctx := context.Background()
	err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT subject, data FROM platform.outbox WHERE tenant_id = $1 AND type = $2 ORDER BY created_at, id`, tenant, typ)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p publishedEvent
			var b []byte
			if err := rows.Scan(&p.Subject, &b); err != nil {
				return err
			}
			p.Raw = string(b)
			if err := json.Unmarshal(b, &p.Data); err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("outbox %s: %v", typ, err)
	}
	return out
}

// jsonStrings reads a JSON array of strings from a payload.
func jsonStrings(v any) []string {
	raw, _ := v.([]any)
	out := make([]string, 0, len(raw))
	for _, x := range raw {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

// TestIdentityEventsArePublished (BUG-0424, D-054): sign-up publishes identity.tenant.created, identity.user.created
// and identity.membership.created; an invite user.created (new person) and membership.created; a role change or a
// disable identity.membership.updated; an API key identity.api_key.created (never the secret) and, revoked,
// identity.api_key.revoked. Payloads as in event-catalog.md §3.1 (user.created is user_id only, never the person's
// email or name: BUG-0422, TestUserCreatedEventCarriesNoPII).
func TestIdentityEventsArePublished(t *testing.T) {
	env := testkit.New(t, identity.New())
	rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Sylhet Tea House", "slug": "sylhet-tea",
		"email": "founder@sylhet-tea.test", "password": "long-enough-pass", "name": "Founder"})
	testkit.Status(t, rec, 201)
	s := testkit.JSON[session](t, rec)
	if s.Tenant == nil {
		t.Fatalf("signup session %+v", s)
	}
	tid := s.Tenant.ID
	one := func(typ string) publishedEvent {
		t.Helper()
		evs := publishedEvents(t, env, tid, typ)
		if len(evs) != 1 {
			t.Fatalf("%d %s events: %+v", len(evs), typ, evs)
		}
		return evs[0]
	}
	members := testkit.JSON[struct {
		Data []identity.Member `json:"data"`
	}](t, env.Do(t, "GET", "/v1/identity/users", s.AccessToken, nil)).Data
	if len(members) != 1 {
		t.Fatalf("members %+v", members)
	}
	owner := members[0].UserID

	tc := one(identity.EventTenantCreated)
	if d := tc.Data; tc.Subject != tid.String() || d["tenant_id"] != tid.String() || d["slug"] != "sylhet-tea" || d["name"] != "Sylhet Tea House" ||
		d["country"] == "" || d["currency"] == "" || d["timezone"] == "" || d["country"] == nil || d["currency"] == nil || d["timezone"] == nil {
		t.Fatalf("tenant.created: %+v", tc)
	}
	if uc := one(identity.EventUserCreated); uc.Subject != owner.String() || uc.Data["user_id"] != owner.String() || len(uc.Data) != 1 {
		t.Fatalf("user.created on sign-up: %+v", uc)
	}
	if mc := one(identity.EventMembershipCreated); mc.Subject != owner.String() || mc.Data["user_id"] != owner.String() ||
		!slices.Equal(jsonStrings(mc.Data["roles"]), []string{"owner"}) {
		t.Fatalf("membership.created on sign-up: %+v", mc)
	}

	// an invite: a new person and their membership
	rec = env.Do(t, "POST", "/v1/identity/users", s.AccessToken, map[string]any{"email": "packer@sylhet-tea.test", "name": "Packer",
		"roles": []string{"warehouse"}})
	testkit.Status(t, rec, 201)
	inv := testkit.JSON[identity.InviteResult](t, rec)
	packer := inv.Member.UserID
	if users := publishedEvents(t, env, tid, identity.EventUserCreated); len(users) != 2 || users[1].Data["user_id"] != packer.String() {
		t.Fatalf("user.created on invite: %+v", users)
	}
	if mems := publishedEvents(t, env, tid, identity.EventMembershipCreated); len(mems) != 2 || mems[1].Data["user_id"] != packer.String() ||
		!slices.Equal(jsonStrings(mems[1].Data["roles"]), []string{"warehouse"}) {
		t.Fatalf("membership.created on invite: %+v", mems)
	}

	// a role change, then a disable
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+packer.String(), s.AccessToken, map[string]any{"roles": []string{"viewer"}}), 200)
	testkit.Status(t, env.Do(t, "PATCH", "/v1/identity/users/"+packer.String(), s.AccessToken, map[string]any{"disabled": true}), 200)
	upd := publishedEvents(t, env, tid, identity.EventMembershipUpdated)
	if len(upd) != 2 {
		t.Fatalf("%d membership.updated events: %+v", len(upd), upd)
	}
	for i, disabled := range []bool{false, true} {
		if d := upd[i].Data; upd[i].Subject != packer.String() || d["user_id"] != packer.String() || !slices.Equal(jsonStrings(d["roles"]), []string{"viewer"}) ||
			d["disabled"] != disabled {
			t.Fatalf("membership.updated %d: %+v", i, upd[i])
		}
	}

	// an API key: created (never the key itself), revoked
	rec = env.Do(t, "POST", "/v1/identity/api-keys", s.AccessToken, map[string]any{"name": "courier sync", "roles": []string{"viewer"}})
	testkit.Status(t, rec, 201)
	key := testkit.JSON[identity.CreatedKey](t, rec)
	kc := one(identity.EventAPIKeyCreated)
	if d := kc.Data; kc.Subject != key.APIKey.ID.String() || d["api_key_id"] != key.APIKey.ID.String() || d["name"] != "courier sync" ||
		!slices.Equal(jsonStrings(d["roles"]), []string{"viewer"}) || !slices.Equal(jsonStrings(d["scopes"]), key.APIKey.Scopes) || len(key.APIKey.Scopes) == 0 {
		t.Fatalf("api_key.created: %+v (key %+v)", kc, key.APIKey)
	}
	if key.Secret == "" || strings.Contains(kc.Raw, key.Secret) || strings.Contains(kc.Raw, key.Secret[len(key.APIKey.Prefix):]) {
		t.Fatal("api_key.created carries the key")
	}
	testkit.Status(t, env.Do(t, "DELETE", "/v1/identity/api-keys/"+key.APIKey.ID.String(), s.AccessToken, nil), 204)
	if kr := one(identity.EventAPIKeyRevoked); kr.Subject != key.APIKey.ID.String() || kr.Data["api_key_id"] != key.APIKey.ID.String() {
		t.Fatalf("api_key.revoked: %+v", kr)
	}
}
