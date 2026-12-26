package closer_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// D-1676 / CRED-2: Owletly's Meta app secret and verify token come from the server environment only. The settings
// schema refuses the old meta_app_secret / meta_verify_token keys on the global layer and on a workspace layer alike
// (what the ops settings editor answers as 400 validation_failed); the public meta_app_id is still a setting.
func TestPlatformMetaSecretsRefusedBySchema(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	tid := h.env.Tenant
	for _, layer := range []*uuid.UUID{nil, &tid} {
		for _, values := range []map[string]any{{"meta_app_secret": "own-meta-app-secret-0001"}, {"meta_verify_token": "own-verify-0001"}} {
			if _, err := h.env.Deps.Settings.Set(h.ctx, layer, closer.ModuleID, values, "test"); err == nil || apperr.From(err).Code != "validation_failed" {
				t.Fatalf("layer %v accepted %v: %v", layer, values, err)
			}
		}
	}
	_, err := h.env.Deps.Settings.Set(h.ctx, nil, closer.ModuleID, map[string]any{"meta_app_id": "123456789012"}, "test")
	must.NoErr(t, err, "the public meta_app_id is refused too")
}
