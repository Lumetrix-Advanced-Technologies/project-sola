package settings_test

import (
	"context"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/settings"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Regression (E2E suite 2026-12-02): a read of a settings layer that overlapped a write (it read the old row, the
// write committed and invalidated, then the read stored what it had read) kept the old layer in the cache for the
// whole TTL. A read that overlapped an invalidation must not be cached.
func TestSettingsReadOverlappingAWriteIsNotCached(t *testing.T) {
	database := testkit.NewDB(t)
	tenant := testkit.NewTenant(t, database)
	ctx := context.Background()
	st := settings.NewStore(database, nil, time.Hour) // a long TTL: a stale entry would survive the whole test
	schema := map[string]any{"type": "object", "properties": map[string]any{"n": map[string]any{"type": "integer"}}}
	must.NoErr(t, st.Register("probe", schema, map[string]any{"n": 1}))
	wrote := false
	settings.SetTestHookLoaded(func() {
		settings.SetTestHookLoaded(nil) // once: the write below reads too
		if _, err := st.Set(ctx, &tenant, "probe", map[string]any{"n": 2}, "test"); err != nil {
			t.Errorf("set during the read: %v", err)
		}
		wrote = true
	})
	t.Cleanup(func() { settings.SetTestHookLoaded(nil) })

	if _, err := st.Get(ctx, &tenant, "probe"); err != nil { // began before the write
		t.Fatal(err)
	}
	if !wrote {
		t.Fatal("the hook did not run: the read was served from the cache")
	}
	var v struct {
		N int `json:"n"`
	}
	must.NoErr(t, st.Decode(ctx, tenant, "probe", &v))
	if v.N != 2 {
		t.Fatalf("the read that overlapped the write cached the old layer: n = %d, want 2", v.N)
	}
}
