package migrate_test

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/migrate"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/testmod"
)

func TestMigrationsIdempotent(t *testing.T) {
	ctx := context.Background()
	mods := []module.Module{identity.New(), testmod.New()}
	database := testkit.NewDB(t, mods...) // first run happens here
	owner, err := db.Open(ctx, testkit.URL(database), db.Options{Admin: true, MaxConns: 1, Log: testkit.Logger()})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	reg := testkit.Registry(t, mods...)
	srcs := migrate.Sources(reg.Modules())
	r := migrate.New(owner.Pool(), testkit.Logger())

	res, err := r.Up(ctx, srcs)
	if err != nil {
		t.Fatalf("second Up: %v", err)
	}
	if len(res.Applied) != 0 || res.Skipped != 3 {
		t.Fatalf("second Up applied %d skipped %d; want 0 and 3", len(res.Applied), res.Skipped)
	}
	st, err := r.Status(ctx, srcs)
	if err != nil {
		t.Fatal(err)
	}
	if migrate.Pending(st) != 0 || len(st) != 3 {
		t.Fatalf("status = %+v", st)
	}
	for _, s := range st {
		if s.State != "applied" {
			t.Fatalf("%s/%04d state %s", s.Module, s.Version, s.State)
		}
	}

	// owletly_app got DML grants on the module schema
	var ok bool
	if err := owner.Pool().QueryRow(ctx, `SELECT has_table_privilege('owletly_app', 'testmod.items', 'INSERT')`).Scan(&ok); err != nil || !ok {
		t.Fatalf("owletly_app lacks INSERT on testmod.items (err %v)", err)
	}
	if err := owner.Pool().QueryRow(ctx, `SELECT has_table_privilege('owletly_app', 'platform.audit_log', 'UPDATE')`).Scan(&ok); err != nil || ok {
		t.Fatalf("owletly_app may UPDATE platform.audit_log (err %v)", err)
	}
	var forced bool
	if err := owner.Pool().QueryRow(ctx, `SELECT relforcerowsecurity FROM pg_class WHERE oid = 'testmod.items'::regclass`).Scan(&forced); err != nil || !forced {
		t.Fatalf("RLS not forced on testmod.items (err %v)", err)
	}

	// a new file is picked up, and a broken file fails atomically
	extra := migrate.Source{Module: "extra", FS: fstest.MapFS{
		"0001_init.sql": {Data: []byte(`CREATE SCHEMA extra; CREATE TABLE extra.t (id int);`)},
		"0002_bad.sql":  {Data: []byte(`CREATE TABLE extra.u (id int); SELECT * FROM does_not_exist;`)},
	}}
	_, err = r.Up(ctx, append(srcs, extra))
	if err == nil || !strings.Contains(err.Error(), "0002_bad") {
		t.Fatalf("broken migration err = %v", err)
	}
	var hasU bool
	_ = owner.Pool().QueryRow(ctx, `SELECT to_regclass('extra.u') IS NOT NULL`).Scan(&hasU)
	if hasU {
		t.Fatal("failed migration was not rolled back")
	}
	st, _ = r.Status(ctx, append(srcs, extra))
	if migrate.Pending(st) != 1 {
		t.Fatalf("pending = %d, want 1 (0002_bad)", migrate.Pending(st))
	}
}

func TestLoadRejectsBadNames(t *testing.T) {
	_, err := migrate.Load(migrate.Source{Module: "x", FS: fstest.MapFS{"1_init.sql": {Data: []byte("")}}})
	if err == nil {
		t.Fatal("expected error for bad file name")
	}
	_, err = migrate.Load(migrate.Source{Module: "x", FS: fstest.MapFS{
		"0001_a.sql": {Data: []byte("")}, "0001_b.sql": {Data: []byte("")}}})
	if err == nil {
		t.Fatal("expected error for duplicate version")
	}
	files, err := migrate.Load(migrate.Source{Module: "x", FS: fstest.MapFS{
		"migrations/0002_b.sql": {Data: []byte("b")}, "migrations/0001_a.sql": {Data: []byte("a")}}})
	if err != nil || len(files) != 2 || files[0].Version != 1 {
		t.Fatalf("nested migrations dir: %v %+v", err, files)
	}
}
