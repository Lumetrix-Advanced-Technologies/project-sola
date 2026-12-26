package notify

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// contracts.SMSReach (public beta C9: the autopilot's live gate pilot.owner_phone_verified_for_money_out): a member is
// reachable by SMS for alerts only with a number verified by its code, SMS alerts on and the number not suppressed (a
// STOP reply, an operator's block); a member without settings,
// or with an unverified number, is not; another workspace's settings never answer; the answer carries no number.
func TestSMSReachOfMembers(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	uid := h.owner(tid, "own@example.com")
	stranger := uuid.New()
	reach, err := ports.Get[contracts.SMSReach](h.env.Deps.Ports)
	must.NoErr(t, err)
	ask := func() map[uuid.UUID]contracts.SMSReachability {
		t.Helper()
		got, err := reach.SMSReachable(h.ctx, tid, []uuid.UUID{uid, stranger})
		if err != nil || len(got) != 2 {
			t.Fatalf("reach %v %v", got, err)
		}
		raw, _ := json.Marshal(got)
		if strings.Contains(string(raw), "1711000123") {
			t.Fatalf("the number in the answer: %s", raw)
		}
		return got
	}
	if got := ask(); got[uid] != (contracts.SMSReachability{}) || got[stranger] != (contracts.SMSReachability{}) {
		t.Fatalf("before any settings %+v", got)
	}

	tok := h.env.TokenFor(t, tid, uid, "owner")
	if rec := h.env.Do(t, "POST", "/v1/notify/preferences/phone", tok, map[string]any{"phone": "01711000123"}); rec.Code != 202 {
		t.Fatalf("start phone %d %s", rec.Code, rec.Body)
	}
	if got := ask(); got[uid].Verified || got[uid].Alerts { // a number waiting for its code is not verified
		t.Fatalf("pending number %+v", got[uid])
	}
	sms := h.m.svc.tr.smsSim.Sent()
	code := strings.TrimSuffix(strings.SplitN(strings.TrimPrefix(sms[len(sms)-1].Text, "Owletly code: "), ".", 2)[0], ".")
	if rec := h.env.Do(t, "POST", "/v1/notify/preferences/phone/verify", tok, map[string]any{"code": code}); rec.Code != 200 {
		t.Fatalf("verify %d %s", rec.Code, rec.Body)
	}
	if got := ask(); !got[uid].Verified || got[uid].Alerts {
		t.Fatalf("verified, alerts off %+v", got[uid])
	}
	if rec := h.env.Do(t, "PUT", "/v1/notify/preferences", tok, map[string]any{"sms": map[string]any{"alerts": true}}); rec.Code != 200 {
		t.Fatalf("sms on %d %s", rec.Code, rec.Body)
	}
	if got := ask(); got[uid] != (contracts.SMSReachability{Verified: true, Alerts: true}) || got[stranger] != (contracts.SMSReachability{}) {
		t.Fatalf("reachable %+v", got)
	}
	// the number replied STOP (or an operator blocked it): an alert SMS would be suppressed, so it is not reachable for
	// alerts whatever the settings say; START (the suppression lifted) makes it reachable again
	for _, reason := range []string{"unsubscribe", "manual"} {
		_, err := h.m.svc.suppressAddr(h.ctx, ChannelSMS, "+8801711000123", reason, "test", nil)
		must.NoErr(t, err)
		if got := ask(); got[uid] != (contracts.SMSReachability{Verified: true, Suppressed: true}) {
			t.Fatalf("suppressed (%s) %+v", reason, got[uid])
		}
		_, err = h.m.svc.unsuppress(h.ctx, ChannelSMS, "01711000123")
		must.NoErr(t, err)
		if got := ask(); got[uid] != (contracts.SMSReachability{Verified: true, Alerts: true}) {
			t.Fatalf("after START %+v", got[uid])
		}
	}
	// another number's suppression does not touch this one
	_, err = h.m.svc.suppressAddr(h.ctx, ChannelSMS, "+8801711000999", "unsubscribe", "test", nil)
	must.NoErr(t, err)
	if got := ask(); got[uid] != (contracts.SMSReachability{Verified: true, Alerts: true}) {
		t.Fatalf("another number suppressed %+v", got[uid])
	}
	// another workspace asking about the same person finds nothing of this workspace's settings
	other := testkit.NewTenant(t, h.env.DB)
	if got, err := reach.SMSReachable(h.ctx, other, []uuid.UUID{uid}); err != nil || got[uid] != (contracts.SMSReachability{}) {
		t.Fatalf("another workspace %+v %v", got, err)
	}
	if got, err := reach.SMSReachable(h.ctx, uuid.Nil, []uuid.UUID{uid}); err != nil || len(got) != 0 {
		t.Fatalf("no workspace %+v %v", got, err)
	}
}
