package closer_test

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type channelHealth struct {
	Workspaces []struct {
		TenantID       string `json:"tenant_id"`
		Messenger      int64  `json:"messenger"`
		Instagram      int64  `json:"instagram"`
		WhatsApp       int64  `json:"whatsapp"`
		NeedsAttention int64  `json:"needs_attention"`
	} `json:"workspaces"`
	Truncated bool   `json:"truncated"`
	Error     string `json:"error"`
}

// healthDetail decodes one entry of closer's health details the way ops reads it (JSON).
func healthDetail[T any](t *testing.T, h *harness, key string) (module.Health, T) {
	t.Helper()
	hl := h.mod.(module.HealthChecker).Health(h.ctx)
	var out T
	raw, err := json.Marshal(hl.Details[key])
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s: %v (%s)", key, err, raw)
	}
	return hl, out
}

// N-08: the ops tenant page read only the one-click Meta assets and said "No Facebook, Instagram or WhatsApp
// connected" for the demo shop, whose inbox lists three seeded channels. closer's health now carries every
// connected channel account per workspace (ids and counts only).
func TestHealthCountsConnectedChannelsBeyondOneClickAssets(t *testing.T) {
	h := newHarness(t)
	if err := h.mod.(module.Seeder).Seed(h.ctx, h.env.Deps, h.env.Tenant); err != nil {
		t.Fatal(err)
	}
	hl, ch := healthDetail[channelHealth](t, h, "channels")
	if hl.Status == module.HealthDown || ch.Error != "" || len(ch.Workspaces) != 1 {
		t.Fatalf("health %s, channels %+v", hl.Status, ch)
	}
	w := ch.Workspaces[0]
	if w.TenantID != h.env.Tenant.String() || w.Messenger != 1 || w.Instagram != 1 || w.WhatsApp != 1 || w.NeedsAttention != 0 {
		t.Fatalf("seeded channels %+v", w)
	}
	// the one-click view has nothing for this workspace: that is what the ops page read before
	_, meta := healthDetail[struct {
		Workspaces []struct {
			TenantID string `json:"tenant_id"`
			Assets   int64  `json:"assets"`
		} `json:"workspaces"`
	}](t, h, "meta_connect")
	for _, m := range meta.Workspaces {
		if m.TenantID == h.env.Tenant.String() && m.Assets != 0 {
			t.Fatalf("seeded channels counted as one-click assets: %+v", m)
		}
	}

	// a disconnected channel no longer counts
	accts := testkit.JSON[struct {
		Data []closer.ChannelAccount `json:"data"`
	}](t, h.env.Do(t, "GET", "/v1/closer/channel-accounts", h.env.Token(t, "viewer"), nil)).Data
	for _, a := range accts {
		if a.Channel == "whatsapp" {
			testkit.Status(t, h.env.Do(t, "DELETE", "/v1/closer/channel-accounts/"+a.ID.String(), h.env.Token(t, "admin"), nil), 200)
		}
	}
	if _, ch = healthDetail[channelHealth](t, h, "channels"); len(ch.Workspaces) != 1 || ch.Workspaces[0].WhatsApp != 0 || ch.Workspaces[0].Messenger != 1 {
		t.Fatalf("after disconnecting WhatsApp: %+v", ch)
	}
}

// BUG-1028: closer.channel_health() stops at 1500 workspace × channel rows and closer.meta_health() at 500 workspaces,
// and neither list said so: ops read a capped list without a workspace as "No Facebook, Instagram or WhatsApp
// connected". A list that reaches its cap now says truncated, and the channel list leaves out the last workspace, whose
// channels the cap may have cut, instead of under-counting it.
func TestHealthListsSayWhenTruncated(t *testing.T) {
	h := newHarness(t)
	other := testkit.NewTenant(t, h.env.DB)
	// this workspace: Messenger, Instagram and WhatsApp (3 rows); the other: Messenger and Instagram (2 rows)
	for _, ch := range []string{"messenger", "instagram", "whatsapp"} {
		h.connect(t, ch, "cap-"+ch)
	}
	tok := h.env.TokenFor(t, other, ids.New(), "admin")
	for _, ch := range []string{"messenger", "instagram"} {
		rec := h.env.Do(t, "POST", "/v1/closer/channel-accounts", tok, map[string]any{"channel": ch, "account_id": "cap-other-" + ch, "name": "Other " + ch})
		testkit.Status(t, rec, 201)
	}
	// the list is ordered by workspace id
	first, second, firstRows := h.env.Tenant, other, 3
	if other.String() < h.env.Tenant.String() {
		first, second, firstRows = other, h.env.Tenant, 2
	}

	if _, ch := healthDetail[channelHealth](t, h, "channels"); ch.Truncated || len(ch.Workspaces) != 2 {
		t.Fatalf("under the cap: %+v", ch)
	}
	// the cap cuts into the second workspace: the first is complete, the second is left out, and the list says so
	closer.SetHealthCapsForTest(t, firstRows+1, 500)
	_, ch := healthDetail[channelHealth](t, h, "channels")
	if !ch.Truncated || len(ch.Workspaces) != 1 || ch.Workspaces[0].TenantID != first.String() {
		t.Fatalf("capped channel list %+v (first %s, second %s)", ch, first, second)
	}
	if w := ch.Workspaces[0]; w.Messenger+w.Instagram+w.WhatsApp != int64(firstRows) {
		t.Fatalf("the listed workspace was under-counted: %+v", w)
	}

	// meta_connect: both workspaces have Conversions API events in the last 24 h
	for _, tid := range []uuid.UUID{h.env.Tenant, other} {
		if err := h.env.DB.InTenantTx(h.ctx, tid, func(tx pgx.Tx) error {
			_, err := tx.Exec(h.ctx, `INSERT INTO closer.capi_events (id, tenant_id, event_id, event_name, event_time, status, last_attempt_at)
				VALUES ($1, $2, 'cap-1', 'Purchase', $3, 'sent', $3)`, ids.New(), tid, h.env.Clock.Now())
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	type metaHealth struct {
		Workspaces []struct {
			TenantID string `json:"tenant_id"`
		} `json:"workspaces"`
		Truncated bool `json:"truncated"`
	}
	closer.SetHealthCapsForTest(t, 1500, 500)
	if _, m := healthDetail[metaHealth](t, h, "meta_connect"); m.Truncated || len(m.Workspaces) != 2 {
		t.Fatalf("under the cap: %+v", m)
	}
	closer.SetHealthCapsForTest(t, 1500, 1)
	if _, m := healthDetail[metaHealth](t, h, "meta_connect"); !m.Truncated || len(m.Workspaces) != 1 || m.Workspaces[0].TenantID != first.String() {
		t.Fatalf("capped meta list %+v (first %s)", m, first)
	}
}
