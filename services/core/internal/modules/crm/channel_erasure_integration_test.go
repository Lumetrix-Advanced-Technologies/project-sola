package crm_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// EraseChannelContacts erases only the contacts whose every order is in the channel's set and that have no other
// footprint (a marketplace-created contact); a contact with another order or a messaging identity is kept.
func TestEraseChannelContacts(t *testing.T) {
	env := newEnv(t)
	cp := contactsPort(t, env)
	er, err := ports.Get[contracts.ChannelContactErasure](env.Deps.Ports)
	must.NoErr(t, err)
	t0 := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	only, err := cp.UpsertByPhone(ctx, env.Tenant, contracts.UpsertContactInput{Phone: "+8801711000801", Name: "Channel Only", Source: contracts.ChannelMarketplace})
	must.NoErr(t, err)
	mixed, _ := cp.UpsertByPhone(ctx, env.Tenant, contracts.UpsertContactInput{Phone: "+8801711000802", Name: "Also Messenger", Source: contracts.ChannelMarketplace})
	chat, _ := cp.UpsertByChannelIdentity(ctx, env.Tenant, contracts.ChannelMessenger, "psid-803", contracts.Profile{Name: "Chat Buyer", Phone: "+8801711000803"})
	o1, o2, o3, o4 := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	publish(t, env, env.Tenant, "sales.order.created", t0, orderEvent(o1, &only.ID, "SO-1", 1000, map[string]any{"channel": "marketplace"}))
	publish(t, env, env.Tenant, "sales.order.created", t0, orderEvent(o2, &mixed.ID, "SO-2", 1000, map[string]any{"channel": "marketplace"}))
	publish(t, env, env.Tenant, "sales.order.created", t0, orderEvent(o3, &mixed.ID, "SO-3", 1000, nil)) // another order outside the channel
	publish(t, env, env.Tenant, "sales.order.created", t0, orderEvent(o4, &chat.ID, "SO-4", 1000, map[string]any{"channel": "marketplace"}))
	res, err := er.EraseChannelContacts(ctx, env.Tenant, contracts.EraseChannelContactsInput{OrderIDs: []uuid.UUID{o1, o2, o4}, Reason: "test disconnect"})
	must.NoErr(t, err)
	if len(res.Erased) != 1 || res.Erased[0] != only.ID || res.Kept != 2 {
		t.Fatalf("erasure %+v", res)
	}
	if _, err := cp.FindByPhone(ctx, env.Tenant, "+8801711000801"); err == nil {
		t.Fatal("the channel-only contact was not erased")
	}
	for _, p := range []string{"+8801711000802", "+8801711000803"} {
		if _, err := cp.FindByPhone(ctx, env.Tenant, p); err != nil {
			t.Fatalf("%s erased: %v", p, err)
		}
	}
	if evs := outbox(t, env, env.Tenant, "crm.contact.archived"); len(evs) != 1 || evs[0]["reason"] != "erasure" {
		t.Fatalf("archived events %+v", evs)
	}
	again, err := er.EraseChannelContacts(ctx, env.Tenant, contracts.EraseChannelContactsInput{OrderIDs: []uuid.UUID{o1}})
	if err != nil || len(again.Erased) != 0 {
		t.Fatalf("idempotent %+v %v", again, err)
	}
	if res, err := er.EraseChannelContacts(ctx, env.Tenant, contracts.EraseChannelContactsInput{}); err != nil || len(res.Erased) != 0 {
		t.Fatalf("empty %+v %v", res, err)
	}
}
