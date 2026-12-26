package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// BUG-0094: checksum drift (an applied migration edited afterwards) was only a WARN line in `migrate up`, so a dev
// database silently kept the old schema. `owletly migrate verify` now exits non-zero on it, and `migrate up --strict`
// (or OWLETLY_MIGRATE_STRICT=1) refuses to run before applying anything.
func TestMigrateVerifyAndStrict(t *testing.T) {
	ctx := context.Background()
	database := testkit.NewDB(t) // the platform schema only: every module's files are pending, which is not drift
	cli := devCLI(t, database, "OWLETLY_MIGRATE_STRICT", "")
	owner := testkit.OwnerDB(t, database)

	if out, err := cli("migrate", "verify"); err != nil || !strings.Contains(out, "migrate verify: 0 changed or missing") {
		t.Fatalf("verify on a clean database: %v\n%s", err, out)
	}
	if _, err := owner.Pool().Exec(ctx, `UPDATE platform.schema_migrations SET checksum = 'deadbeef' WHERE module = 'platform' AND version = 1`); err != nil {
		t.Fatal(err)
	}
	out, err := cli("migrate", "verify")
	if err == nil || !strings.Contains(out, "modified platform   0001_platform") || !strings.Contains(out, "1 changed or missing") {
		t.Fatalf("verify over drift: %v\n%s", err, out)
	}
	out, err = cli("migrate", "verify", "--json")
	var js struct {
		Drifted []struct {
			Module  string `json:"module"`
			Version int    `json:"version"`
			State   string `json:"state"`
		} `json:"drifted"`
		Pending int `json:"pending"`
	}
	if err == nil || json.Unmarshal([]byte(out), &js) != nil || len(js.Drifted) != 1 || js.Drifted[0].State != "modified" || js.Pending == 0 {
		t.Fatalf("verify --json over drift: %v\n%s", err, out)
	}

	applied := func() int {
		var n int
		must.NoErr(t, owner.Pool().QueryRow(ctx, `SELECT count(*) FROM platform.schema_migrations WHERE module <> 'platform'`).Scan(&n))
		return n
	}
	if _, err := cli("migrate", "up", "--strict"); err == nil || !strings.Contains(err.Error(), "platform/0001_platform.sql") {
		t.Fatalf("migrate up --strict over drift: %v", err)
	}
	t.Setenv("OWLETLY_MIGRATE_STRICT", "1")
	if _, err := cli("migrate", "up"); err == nil || !strings.Contains(err.Error(), "checksum drift") {
		t.Fatalf("OWLETLY_MIGRATE_STRICT=1 migrate up over drift: %v", err)
	}
	if n := applied(); n != 0 {
		t.Fatalf("a refused strict run applied %d module migrations", n)
	}
}
