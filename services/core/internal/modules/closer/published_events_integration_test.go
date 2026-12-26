package closer_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// flakyBrain is a configured owletly-brain that can be taken down: down, Understand fails and the agent falls back to
// its local heuristics; up, it answers (the heuristics' understanding, reported as owletly-brain's). Everything else
// is a client without a URL (local heuristics, no network).
type flakyBrain struct {
	brain.Client
	mu   sync.Mutex
	down bool
}

func newFlakyBrain() *flakyBrain {
	return &flakyBrain{Client: brain.New("", time.Second, testkit.Logger())}
}

func (b *flakyBrain) setDown(down bool) {
	b.mu.Lock()
	b.down = down
	b.mu.Unlock()
}

func (b *flakyBrain) Understand(ctx context.Context, req brain.UnderstandRequest) (brain.Understanding, error) {
	b.mu.Lock()
	down := b.down
	b.mu.Unlock()
	if down {
		return brain.Understanding{}, errors.New("owletly-brain (test): connection refused")
	}
	u, err := brain.NewHeuristic().Understand(ctx, req)
	u.Provider = brain.ProviderBrain
	return u, err
}

// TestBrainDegradedAndRecoveredArePublished (BUG-0424, D-054): when a configured owletly-brain stops answering, the
// first turn on the deterministic fallback publishes closer.brain.degraded (once, however many turns follow), and
// the first turn it answers again publishes closer.brain.recovered. Payload as in event-catalog.md §3.9.
func TestBrainDegradedAndRecoveredArePublished(t *testing.T) {
	// owletly-brain is configured (only then are its outages announced); the hub's client is replaced below
	h := newHarness(t, testkit.WithConfig(func(c *config.Config) { c.BrainURL = "http://owletly-brain.test" }))
	b := newFlakyBrain()
	h.env.Deps.Integr.SetBrain(b)
	count := func() (int, int) {
		return len(h.outboxEvents(t, closer.EvBrainDegraded)), len(h.outboxEvents(t, closer.EvBrainRecovered))
	}

	h.sandbox(t, "messenger", "psid-brain-424", "A2 er dam koto?", map[string]any{"name": "Rahim"})
	if d, r := count(); d != 0 || r != 0 {
		t.Fatalf("brain up: %d degraded, %d recovered", d, r)
	}
	b.setDown(true)
	h.sandbox(t, "messenger", "psid-brain-424", "A2 ache?")
	h.sandbox(t, "messenger", "psid-brain-424", "delivery charge koto?")
	deg := h.outboxEvents(t, closer.EvBrainDegraded)
	if len(deg) != 1 || deg[0]["reason"] != "brain_down" || deg[0]["fallback"] != "deterministic" {
		t.Fatalf("brain.degraded: %v", deg)
	}
	b.setDown(false)
	h.sandbox(t, "messenger", "psid-brain-424", "thik ache")
	rec := h.outboxEvents(t, closer.EvBrainRecovered)
	if len(rec) != 1 || rec[0]["reason"] != "brain_down" || rec[0]["fallback"] != "deterministic" {
		t.Fatalf("brain.recovered: %v", rec)
	}
	if d, r := count(); d != 1 || r != 1 {
		t.Fatalf("after recovery: %d degraded, %d recovered", d, r)
	}
}

// TestChannelAccountEventsArePublished (BUG-0424, D-054): connecting a channel account (by hand or one-click Meta)
// publishes closer.channel_account.connected, losing its credentials closer.channel_account.needs_attention (once),
// getting them back connected again (detail "recovered"), and disconnecting it
// closer.channel_account.disconnected. Payload as in event-catalog.md §3.9.
func TestChannelAccountEventsArePublished(t *testing.T) {
	h := newHarness(t)
	of := func(typ string, id uuid.UUID) []map[string]any {
		t.Helper()
		var out []map[string]any
		for _, ev := range h.outboxEvents(t, typ) {
			if ev["channel_account_id"] == id.String() {
				out = append(out, ev)
			}
		}
		return out
	}
	is := func(ev map[string]any, a closer.ChannelAccount, status, detail string) bool {
		return ev["channel_account_id"] == a.ID.String() && ev["channel"] == a.Channel && ev["status"] == status && ev["detail"] == detail
	}

	// by hand: a pasted page id, then disconnected by the merchant
	rec := h.env.Do(t, "POST", "/v1/closer/channel-accounts", h.env.Token(t, "owner"),
		map[string]any{"channel": "messenger", "account_id": "PAGE-0424", "name": "Dhaka Threads"})
	manual := testkit.StatusJSON[closer.ChannelAccount](t, rec, 201)
	if evs := of(closer.EvAccountConnected, manual.ID); len(evs) != 1 || !is(evs[0], manual, "connected", "") {
		t.Fatalf("channel_account.connected: %v", evs)
	}
	testkit.Status(t, h.env.Do(t, "DELETE", "/v1/closer/channel-accounts/"+manual.ID.String(), h.env.Token(t, "owner"), nil), 200)
	if evs := of(closer.EvAccountDisconnected, manual.ID); len(evs) != 1 || !is(evs[0], manual, "disconnected", "disconnected") {
		t.Fatalf("channel_account.disconnected: %v", evs)
	}

	// one-click Meta: both pages and the Instagram account
	res := h.connectFacebook(t)
	w := h.world()
	p1 := w.Pages[0]
	accts := map[string]closer.ChannelAccount{}
	for _, a := range h.accounts(t) {
		if a.Status == "connected" {
			accts[a.Channel+":"+a.AccountID] = a
		}
	}
	if len(accts) != 3 {
		t.Fatalf("connected accounts %+v", accts)
	}
	for _, a := range accts {
		if evs := of(closer.EvAccountConnected, a.ID); len(evs) != 1 || !is(evs[0], a, "connected", "meta_connect") {
			t.Fatalf("channel_account.connected of %s: %v", a.AccountID, evs)
		}
	}
	// the seller removed owletly in Meta: every account is flagged once, however often the check runs
	h.metaSim().RevokeEverything()
	for i := 0; i < 2; i++ {
		_, err := h.meta().CheckMetaTokens(h.ctx, h.env.Tenant, nil)
		must.NoErr(t, err)
	}
	for _, a := range accts {
		evs := of(closer.EvAccountNeedsAttention, a.ID)
		if len(evs) != 1 || evs[0]["channel_account_id"] != a.ID.String() || evs[0]["channel"] != a.Channel ||
			evs[0]["status"] != "needs_attention" || evs[0]["detail"] == "" || evs[0]["detail"] == nil {
			t.Fatalf("channel_account.needs_attention of %s: %v", a.AccountID, evs)
		}
	}
	// the seller allows owletly again: each account is announced connected again
	h.metaSim().Restore()
	_, err := h.meta().CheckMetaTokens(h.ctx, h.env.Tenant, nil)
	must.NoErr(t, err)
	for _, a := range accts {
		if evs := of(closer.EvAccountConnected, a.ID); len(evs) != 2 || !is(evs[1], a, "connected", "recovered") {
			t.Fatalf("channel_account.connected after recovery of %s: %v", a.AccountID, evs)
		}
	}
	// disconnecting the page takes its Instagram account along
	pa := assetOf(t, res, "messenger", p1.ID)
	_, err = h.meta().DisconnectMeta(h.ctx, h.env.Tenant, contracts.MetaDisconnectInput{AssetID: &pa.ID, Reason: "closing the page"})
	must.NoErr(t, err)
	for _, key := range []string{"messenger:" + p1.ID, "instagram:" + p1.Instagram.ID} {
		a := accts[key]
		if evs := of(closer.EvAccountDisconnected, a.ID); len(evs) != 1 || !is(evs[0], a, "disconnected", "meta_connect") {
			t.Fatalf("channel_account.disconnected of %s: %v", key, evs)
		}
	}
	if evs := of(closer.EvAccountDisconnected, accts["messenger:"+w.Pages[1].ID].ID); len(evs) != 0 {
		t.Fatalf("the other page announced disconnected: %v", evs)
	}
}
