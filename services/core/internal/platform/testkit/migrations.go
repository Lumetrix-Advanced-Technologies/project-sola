package testkit

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/migrate"
	"github.com/patihash/owletly/core/internal/platform/migrations"
)

// EmptyDB creates a throw-away database with no migration applied and returns an owner (superuser) pool on it, closed
// and the database dropped on cleanup: for a migration's own test, which applies the migrations step by step
// (MigrationsBefore, MigrateModule) around the data it seeds in between.
func EmptyDB(t testing.TB) *db.DB {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	owner, err := db.Open(ctx, scratchDB(t), db.Options{Admin: true, MaxConns: 2, AppName: "testkit-migration", Log: Logger()})
	if err != nil {
		t.Fatalf("testkit: open owner pool: %v", err)
	}
	t.Cleanup(owner.Close) // registered after the DROP, so it runs first
	return owner
}

// MigrationsBefore is the part of a module's migrations (fsys holds them under migrations/, as Module.Migrations
// does) whose files sort before first: the schema as it was before that migration.
func MigrationsBefore(t testing.TB, fsys fs.FS, first string) fs.FS {
	t.Helper()
	entries, err := fs.ReadDir(fsys, "migrations")
	if err != nil {
		t.Fatalf("testkit: migrations: %v", err)
	}
	partial := fstest.MapFS{}
	for _, en := range entries {
		if en.Name() >= first {
			continue
		}
		b, err := fs.ReadFile(fsys, "migrations/"+en.Name())
		if err != nil {
			t.Fatalf("testkit: migrations: %v", err)
		}
		partial["migrations/"+en.Name()] = &fstest.MapFile{Data: b}
	}
	return partial
}

// MigrateModule applies the platform's migrations, then moduleID's from fsys, to the owner pool (what is applied
// already is skipped, as on a deployment).
func MigrateModule(t testing.TB, owner *db.DB, moduleID string, fsys fs.FS) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := migrate.New(owner.Pool(), Logger()).Up(ctx, []migrate.Source{
		{Module: migrate.PlatformModule, FS: migrations.FS}, {Module: moduleID, FS: fsys}}); err != nil {
		t.Fatalf("testkit: migrate: %v", err)
	}
}
