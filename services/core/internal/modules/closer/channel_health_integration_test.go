package closer_test

import (
	"encoding/json"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/closer"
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
	Error string `json:"error"`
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
