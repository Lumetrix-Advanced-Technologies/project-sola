package settings_test

import (
	"context"
	"testing"

	"github.com/patihash/sola/core/internal/platform/testkit"
	"github.com/patihash/sola/core/internal/platform/testkit/testmod"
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
