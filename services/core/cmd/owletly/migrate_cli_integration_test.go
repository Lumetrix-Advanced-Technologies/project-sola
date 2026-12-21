package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-0094: checksum drift (an applied migration edited afterwards) was only a WARN line in `migrate up`, so a dev
// database silently kept the old schema. `owletly migrate verify` now exits non-zero on it, and `migrate up --strict`
// (or OWLETLY_MIGRATE_STRICT=1) refuses to run before applying anything.
func TestMigrateVerifyAndStrict(t *testing.T) {
	ctx := context.Background()
	database := testkit.NewDB(t) // the platform schema only: every module's files are pending, which is not drift
	t.Setenv("OWLETLY_DATABASE_URL", testkit.URL(database))
	t.Setenv("OWLETLY_MIGRATE_DATABASE_URL", "")
	t.Setenv("OWLETLY_MIGRATE_STRICT", "")
	t.Setenv("OWLETLY_ENV", "dev")
	t.Setenv("OWLETLY_NATS_URL", "")
	t.Setenv("OWLETLY_REDIS_URL", "")
	t.Setenv("OWLETLY_LOG_LEVEL", "error")
	cli := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(args, &out)
		return out.String(), err
	}
	owner, err := db.Open(ctx, testkit.URL(database), db.Options{Admin: true, MaxConns: 1, Log: testkit.Logger()})
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()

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
		if err := owner.Pool().QueryRow(ctx, `SELECT count(*) FROM platform.schema_migrations WHERE module <> 'platform'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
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
