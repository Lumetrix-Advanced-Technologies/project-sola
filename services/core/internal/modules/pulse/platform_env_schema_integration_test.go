package pulse_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/modules/pulse"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// D-1676 / CRED-2: Owletly's Meta app secret comes from the server environment only. The settings schema refuses the
// old meta_app_secret key on the global layer and on a workspace layer alike (what the ops settings editor answers as
// 400 validation_failed); the per-workspace meta_ads_access_token stays a (sealed) setting.
func TestPlatformMetaSecretRefusedBySchema(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	ctx := context.Background()
	tid := h.env.Tenant
	for _, layer := range []*uuid.UUID{nil, &tid} {
		values := map[string]any{"meta_app_secret": "own-meta-app-secret-0001"}
		if _, err := h.env.Deps.Settings.Set(ctx, layer, pulse.ModuleID, values, "test"); err == nil || apperr.From(err).Code != "validation_failed" {
			t.Fatalf("layer %v accepted %v: %v", layer, values, err)
		}
	}
	_, err := h.env.Deps.Settings.Set(ctx, &tid, pulse.ModuleID, map[string]any{"meta_ads_access_token": "EAAB-workspace-token-fixture"}, "test")
	must.NoErr(t, err, "the workspace ads token is refused too")
}
