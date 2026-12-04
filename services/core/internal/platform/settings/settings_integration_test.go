package settings_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/flags"
	"github.com/patihash/owletly/core/internal/platform/settings"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/testmod"
)

func TestEffectiveLayeringAndFlags(t *testing.T) {
	ctx := context.Background()
	env := testkit.New(t, testmod.New())
	st, fl := env.Deps.Settings, env.Deps.Flags
	other := testkit.NewTenant(t, env.DB)

	eff, err := st.Effective(ctx, env.Tenant, testmod.ID)
	if err != nil || eff["greeting"] != "hello" {
		t.Fatalf("defaults: %v %v", eff, err)
	}
	if _, err := st.Set(ctx, nil, testmod.ID, map[string]any{"greeting": "salam"}, "test"); err != nil {
		t.Fatal(err)
	}
	tid := env.Tenant
	if _, err := st.Set(ctx, &tid, testmod.ID, map[string]any{"max_items": 5}, "test"); err != nil {
		t.Fatal(err)
	}
	var s testmod.Settings
	if err := st.Decode(ctx, env.Tenant, testmod.ID, &s); err != nil || s.Greeting != "salam" || s.MaxItems != 5 {
		t.Fatalf("tenant effective = %+v %v", s, err)
	}
	if err := st.Decode(ctx, other, testmod.ID, &s); err != nil || s.Greeting != "salam" || s.MaxItems != 100 {
		t.Fatalf("other tenant effective = %+v %v", s, err)
	}
	if _, err := st.Set(ctx, &tid, testmod.ID, map[string]any{"max_items": 0}, "test"); err == nil {
		t.Fatal("schema-invalid tenant override accepted")
	}

	if fl.Enabled(ctx, env.Tenant, testmod.FlagFancy) {
		t.Fatal("flag default should be false")
	}
	if err := fl.Set(ctx, nil, testmod.FlagFancy, true, "test"); err != nil {
		t.Fatal(err)
	}
	if err := fl.Set(ctx, &tid, testmod.FlagFancy, false, "test"); err != nil {
		t.Fatal(err)
	}
	if fl.Enabled(ctx, env.Tenant, testmod.FlagFancy) || !fl.Enabled(ctx, other, testmod.FlagFancy) {
		t.Fatal("tenant override must beat global; other tenants see global")
	}
	if fl.Enabled(ctx, env.Tenant, "testmod.undeclared") {
		t.Fatal("undeclared flag enabled")
	}
}

// Regression (E2E suite, 12 concurrent checkouts on a 12-connection pool): reading settings or flags while the
// caller holds a transaction (db.WithTx) must not wait for a second pool connection. With a one-connection pool
// the old code blocked until the context deadline.
func TestSettingsAndFlagsReadThroughTheCallersTransaction(t *testing.T) {
	base := testkit.NewDB(t)
	tenant := testkit.NewTenant(t, base)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	one, err := db.Open(ctx, testkit.URL(base), db.Options{MaxConns: 1, AppName: "settings-ambient-test"})
	if err != nil {
		t.Fatal(err)
	}
	defer one.Close()
	st := settings.NewStore(one, nil, time.Minute)
	schema := map[string]any{"type": "object", "properties": map[string]any{"n": map[string]any{"type": "integer"}}}
	if err := st.Register("probe", schema, map[string]any{"n": 1}); err != nil {
		t.Fatal(err)
	}
	fl := flags.NewStore(one, nil, nil, time.Minute)
	fl.Register(flags.Def{Key: "probe.on", Default: true})

	tctx, tcancel := context.WithTimeout(ctx, 3*time.Second)
	defer tcancel()
	start := time.Now()
	err = one.InTenantTx(tctx, tenant, func(tx pgx.Tx) error {
		in := db.WithTx(tctx, tx)
		var v struct {
			N int `json:"n"`
		}
		if err := st.Decode(in, tenant, "probe", &v); err != nil { // cold cache: must read through tx
			return err
		}
		if v.N != 1 {
			t.Errorf("decoded %+v", v)
		}
		if !fl.Enabled(in, tenant, "probe.on") {
			t.Error("flag default lost")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("settings read inside a transaction on a 1-connection pool: %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("reads inside the transaction waited %s for a second connection", d)
	}
	// reads through a tenant transaction are cached: outside any transaction no connection is needed either
	var v map[string]any
	if err := st.Decode(context.Background(), tenant, "probe", &v); err != nil || v["n"] == nil {
		t.Fatalf("after: %v %v", v, err)
	}
}
