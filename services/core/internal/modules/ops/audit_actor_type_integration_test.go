package ops_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The ops audit page filters by actor type (public beta, track C2): ?actor_type=agent lists only what the autopilot's
// agent principal did (every row the agent's call wrote, with its request id "pilot:<proposal id>"), for one tenant or
// all; an unknown type is 400. platform.audit_log accepts the "agent" type (platform migration 0006).
func TestAuditFiltersByActorType(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	tid := h.Tenant
	agentID, proposal := ids.New().String(), ids.New().String()
	rows := []audit.Entry{
		{Actor: audit.Actor{Type: audit.ActorAgent, ID: agentID, Name: "pilot@shop"}, Action: "sales.order.confirmed",
			Resource: "sales.order", ResourceID: ids.New().String(), RequestID: "pilot:" + proposal},
		{Actor: audit.Actor{Type: audit.ActorUser, ID: ids.New().String(), Name: "Owner"}, Action: "sales.order.cancelled",
			Resource: "sales.order", ResourceID: ids.New().String()},
		{Actor: audit.System("sales"), Action: "sales.order.expired", Resource: "sales.order", ResourceID: ids.New().String()},
	}
	must.NoErr(t, h.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		for _, e := range rows {
			if err := h.Deps.Audit.Record(ctx, tx, e); err != nil {
				return err
			}
		}
		return nil
	}))

	got := decode[httpx.Page[audit.Record]](t, h.do(t, "GET", "/ops/v1/audit?actor_type=agent&tenant_id="+tid.String()+"&reason=autopilot+review",
		h.admin, nil, http.StatusOK))
	if len(got.Data) != 1 {
		t.Fatalf("agent rows %d, want 1: %+v", len(got.Data), got.Data)
	}
	r := got.Data[0]
	if r.Actor.Type != audit.ActorAgent || r.Actor.ID != agentID || r.Actor.String() != "agent:"+agentID+" (pilot@shop)" ||
		r.RequestID != "pilot:"+proposal {
		t.Fatalf("agent row %+v", r)
	}
	all := decode[httpx.Page[audit.Record]](t, h.do(t, "GET", "/ops/v1/audit?actor_type=agent", h.admin, nil, http.StatusOK))
	if len(all.Data) != 1 {
		t.Fatalf("agent rows of every tenant %d, want 1", len(all.Data))
	}
	users := decode[httpx.Page[audit.Record]](t, h.do(t, "GET", "/ops/v1/audit?actor_type=user&tenant_id="+tid.String()+"&reason=autopilot+review",
		h.admin, nil, http.StatusOK))
	for _, u := range users.Data {
		if u.Actor.Type != audit.ActorUser {
			t.Fatalf("actor_type=user returned %+v", u.Actor)
		}
	}
	if len(users.Data) == 0 {
		t.Fatal("no user rows")
	}
	h.do(t, "GET", "/ops/v1/audit?actor_type=robot", h.admin, nil, http.StatusBadRequest)
}
