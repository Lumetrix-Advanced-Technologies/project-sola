package migrate_test

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"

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
	// platform 0001 + 0002 (coalesced job re-runs) + 0003 (idempotency secret purge) + 0004 (audit prune, BUG-0132) + 0005
	// (the deterministic default-branch id, public beta B1) + 0006 / 0007 (audit actor type agent, its CHECK validated apart;
	// beta C2), identity 0001 + 0002 (API-key scopes) + 0003 (keys created by keys) + 0004 (two-step login, access list) + 0005
	// (OAuth, key policy) + 0006 (wrong two-step codes and the lock, 2026-12-08) + 0007 (email verification, password
	// reset, durable lockout; beta E1/E2/E6) + 0008 (sign-up terms, waiting list, owner two-step; E3/E4) + 0020 (privacy
	// requests; E7) + 0021 (closure members; E16) + 0022 (membership branches and key branch limits; public beta B2) + 0023
	// (agent principals; beta C2), testmod 0001
	const want = 20
	if len(res.Applied) != 0 || res.Skipped != want {
		t.Fatalf("second Up applied %d skipped %d; want 0 and %d", len(res.Applied), res.Skipped, want)
	}
	st, err := r.Status(ctx, srcs)
	if err != nil {
		t.Fatal(err)
	}
	if migrate.Pending(st) != 0 || len(st) != want {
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
	// platform 0006 adds the audit actor-type CHECK NOT VALID (no scan under a lock that blocks audited writes) and 0007
	// validates it in its own transaction: it ends validated, with agent allowed and an unknown type refused (beta C2)
	var validated bool
	var def string
	if err := owner.Pool().QueryRow(ctx, `SELECT convalidated, pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conrelid = 'platform.audit_log'::regclass AND conname = 'audit_log_actor_type_check'`).Scan(&validated, &def); err != nil ||
		!validated || !strings.Contains(def, "'agent'") {
		t.Fatalf("audit_log_actor_type_check validated %v def %q err %v", validated, def, err)
	}
	if err := owner.Pool().QueryRow(ctx, `SELECT to_regclass('platform.audit_actor_type_at_idx') IS NOT NULL`).Scan(&ok); err != nil || !ok {
		t.Fatalf("no audit_actor_type_at_idx (err %v)", err)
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

// BUG-0657: a process detects a database migrated by a newer release (applied migrations it does not embed).
func TestUnknownMigrationsMeanANewerRelease(t *testing.T) {
	ctx := context.Background()
	mods := []module.Module{identity.New(), testmod.New()}
	database := testkit.NewDB(t, mods...)
	owner, err := db.Open(ctx, testkit.URL(database), db.Options{Admin: true, MaxConns: 1, Log: testkit.Logger()})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	srcs := migrate.Sources(testkit.Registry(t, mods...).Modules())
	if got, err := migrate.Unknown(ctx, owner.Pool(), srcs); err != nil || len(got) != 0 {
		t.Fatalf("a database of this binary is ahead: %v %v", got, err)
	}
	// the next release adds identity 0099 and a new module's first migration
	if _, err := owner.Pool().Exec(ctx, `INSERT INTO platform.schema_migrations (module, version, name, checksum, applied_at, duration_ms)
		VALUES ('identity', 99, 'next_release', '', now(), 1), ('future', 1, 'init', '', now(), 1)`); err != nil {
		t.Fatal(err)
	}
	got, err := migrate.Unknown(ctx, owner.Pool(), srcs)
	if err != nil || strings.Join(got, ",") != "future 0001_init,identity 0099_next_release" {
		t.Fatalf("unknown migrations %v %v", got, err)
	}
	// the runtime role can run the check (readiness probe, worker guard)
	if err := database.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		got, err = migrate.Unknown(ctx, tx, srcs)
		return err
	}); err != nil || len(got) != 2 {
		t.Fatalf("as owletly_app: %v %v", got, err)
	}
	// a binary with pending migrations (older database) is not "ahead"
	extra := migrate.Source{Module: "extra", FS: fstest.MapFS{"0001_init.sql": {Data: []byte(`SELECT 1`)}}}
	if got, _ := migrate.Unknown(ctx, owner.Pool(), append(srcs, extra, migrate.Source{Module: "future", FS: fstest.MapFS{
		"0001_init.sql": {Data: []byte(`SELECT 1`)}}}, migrate.Source{Module: "identity2"})); strings.Join(got, ",") != "identity 0099_next_release" {
		t.Fatalf("pending migrations reported as ahead: %v", got)
	}
}

// BUG-0094: an applied migration edited afterwards (someone's `migrate up` ran it mid-edit) never re-runs, and Up only
// logged a warning, so the database silently kept the old schema. Status reports it, Drifted lists it (`owletly migrate
// verify` fails on it) and a strict Up refuses before applying anything.
func TestChecksumDriftIsReportedAndFailsInStrictMode(t *testing.T) {
	ctx := context.Background()
	mods := []module.Module{testmod.New()}
	database := testkit.NewDB(t, mods...)
	owner, err := db.Open(ctx, testkit.URL(database), db.Options{Admin: true, MaxConns: 1, Log: testkit.Logger()})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	srcs := migrate.Sources(testkit.Registry(t, mods...).Modules())
	r := migrate.New(owner.Pool(), testkit.Logger())
	st, err := r.Status(ctx, srcs)
	if err != nil || len(migrate.Drifted(st)) != 0 {
		t.Fatalf("fresh database drifted: %v %v", migrate.Drifted(st), err)
	}
	if _, err := r.Strict(true).Up(ctx, srcs); err != nil {
		t.Fatalf("strict Up without drift: %v", err)
	}

	// platform 0001 "changed on disk" (the recorded checksum no longer matches the embedded file)
	if _, err := owner.Pool().Exec(ctx, `UPDATE platform.schema_migrations SET checksum = 'deadbeef' WHERE module = 'platform' AND version = 1`); err != nil {
		t.Fatal(err)
	}
	// a pending file in another source must not be applied by a refused strict run
	extra := migrate.Source{Module: "extra", FS: fstest.MapFS{"0001_init.sql": {Data: []byte(`CREATE SCHEMA extra; CREATE TABLE extra.t (id int);`)}}}
	srcs = append(srcs, extra)

	st, err = r.Status(ctx, srcs)
	if err != nil {
		t.Fatal(err)
	}
	drifted := migrate.Drifted(st)
	if len(drifted) != 1 || drifted[0].Module != "platform" || drifted[0].Version != 1 || drifted[0].State != "modified" {
		t.Fatalf("drifted = %+v", drifted)
	}
	_, err = migrate.New(owner.Pool(), testkit.Logger()).Strict(true).Up(ctx, srcs)
	if err == nil || !strings.Contains(err.Error(), "platform/0001_platform.sql") || !strings.Contains(err.Error(), "checksum drift") {
		t.Fatalf("strict Up over drift: %v", err)
	}
	var hasExtra bool
	if err := owner.Pool().QueryRow(ctx, `SELECT to_regnamespace('extra') IS NOT NULL`).Scan(&hasExtra); err != nil || hasExtra {
		t.Fatalf("a refused strict Up applied a pending migration (err %v)", err)
	}
	// the default stays forward-only: warn, apply what is pending, never re-run the changed file
	res, err := migrate.New(owner.Pool(), testkit.Logger()).Up(ctx, srcs)
	if err != nil || len(res.Applied) != 1 || res.Applied[0].Module != "extra" {
		t.Fatalf("non-strict Up over drift: %+v %v", res, err)
	}

	// restored, platform 0001 is fine again; an applied migration whose file is gone (deleted, or an older build) is
	// drift as well
	platformFiles, err := migrate.Load(srcs[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Pool().Exec(ctx, `UPDATE platform.schema_migrations SET checksum = $1 WHERE module = 'platform' AND version = 1`,
		platformFiles[0].Checksum); err != nil {
		t.Fatal(err)
	}
	// (two of them, listed in version order whatever the map order: verify's output is stable)
	if _, err := owner.Pool().Exec(ctx, `INSERT INTO platform.schema_migrations (module, version, name, checksum) VALUES ('extra', 2, 'more', 'x')`); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		st, err = r.Status(ctx, append(srcs[:len(srcs)-1:len(srcs)-1], migrate.Source{Module: "extra"}))
		d := migrate.Drifted(st)
		if err != nil || len(d) != 2 || d[0].Module != "extra" || d[0].State != "missing" || d[0].Version != 1 || d[1].Version != 2 {
			t.Fatalf("drift with missing files = %+v %v", d, err)
		}
	}
}
