package flags_test

import (
	"context"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/flags"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Regression (E2E suite 2026-12-02, TestPaymentsOps/provider_kill_flag): a background consumer read a tenant's
// flags just before an operator's kill switch was committed and stored them in the cache just after the write
// invalidated it, so the old value ("enabled") was served for the whole TTL and the kill switch did not take effect.
// A read that overlapped an invalidation must not be cached.
func TestFlagReadOverlappingAWriteIsNotCached(t *testing.T) {
	database := testkit.NewDB(t)
	tenant := testkit.NewTenant(t, database)
	ctx := context.Background()
	st := flags.NewStore(database, nil, nil, time.Hour) // a long TTL: a stale entry would survive the whole test
	const key = "probe.provider.enabled"
	st.Register(flags.Def{Key: key, Module: "probe", Default: true})

	wrote := false
	flags.SetTestHookLoaded(func() {
		flags.SetTestHookLoaded(nil) // once: the write below reads too
		if err := st.Set(ctx, &tenant, key, false, "test"); err != nil {
			t.Errorf("set during the read: %v", err)
		}
		wrote = true
	})
	t.Cleanup(func() { flags.SetTestHookLoaded(nil) })

	// this read began before the write: it may answer the old value, but it must not keep it
	_ = st.Enabled(ctx, tenant, key)
	if !wrote {
		t.Fatal("the hook did not run: the read was served from the cache")
	}
	if st.Enabled(ctx, tenant, key) {
		t.Fatal("the read that overlapped the write cached the old value: the tenant override is not in force")
	}
	// the global scope too
	flags.SetTestHookLoaded(func() {
		flags.SetTestHookLoaded(nil)
		if err := st.Set(ctx, nil, key, false, "test"); err != nil {
			t.Errorf("set global during the read: %v", err)
		}
	})
	other := testkit.NewTenant(t, database)
	st.Invalidate()
	_ = st.Enabled(ctx, other, key)
	if st.Enabled(ctx, other, key) {
		t.Fatal("the global override written during a read is not in force")
	}
}
