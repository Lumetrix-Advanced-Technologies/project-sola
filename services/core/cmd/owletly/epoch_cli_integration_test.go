package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/patihash/owletly/core/internal/modules/all"
	"github.com/patihash/owletly/core/internal/platform/alpha"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// The epoch marker of ADR-0026 §1 through the operator's commands: `owletly migrate up` writes it once (a second run
// changes nothing), `owletly alpha status` prints it as the live gate db.epoch, and a production migrate with the
// other integrations mode is refused before it applies anything — which is where core-migrate stops a wrong deploy.
func TestMigrateWritesTheEpochOnceAndRefusesTheOtherModeInProd(t *testing.T) {
	ctx := context.Background()
	database := testkit.NewDB(t, all.Modules()...) // every file applied by the plain runner: no marker yet
	t.Setenv("OWLETLY_DATABASE_URL", testkit.URL(database))
	t.Setenv("OWLETLY_MIGRATE_DATABASE_URL", "")
	t.Setenv("OWLETLY_MIGRATE_STRICT", "")
	t.Setenv("OWLETLY_ENV", "dev")
	t.Setenv("OWLETLY_INTEGRATIONS_MODE", "simulator")
	t.Setenv("OWLETLY_NATS_URL", "")
	t.Setenv("OWLETLY_REDIS_URL", "")
	t.Setenv("OWLETLY_BRAIN_URL", "")
	t.Setenv("OWLETLY_KB_DIR", "")
	t.Setenv("OWLETLY_LOG_LEVEL", "error")
	t.Setenv("OWLETLY_SIM_STATE_DIR", "")
	cli := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(args, &out)
		return out.String(), err
	}

	if e, err := alpha.ReadEpoch(ctx, database); err != nil || e != nil {
		t.Fatalf("marker before the first migrate: %+v %v", e, err)
	}
	// a database migrated by a pre-marker build (every file applied, no marker) is never adopted as live by a
	// production migrate in live mode: that would be ADR-0026 §1 option 3 by accident (the verifier's finding, 2026-12-22)
	{
		preMarker := config.Default()
		preMarker.Env, preMarker.IntegrationsMode, preMarker.DatabaseURL, preMarker.Version = config.EnvProd, config.ModeLive, testkit.URL(database), "v0.8.0"
		if _, err := app.Migrate(ctx, preMarker, all.Modules(), testkit.Logger()); err == nil || !strings.Contains(err.Error(), "predates the epoch marker") {
			t.Fatalf("prod live migrate on a pre-marker database: want a refusal, got %v", err)
		}
		if e, err := alpha.ReadEpoch(ctx, database); err != nil || e != nil {
			t.Fatalf("the refused pre-marker migrate wrote a marker: %+v %v", e, err)
		}
	}
	if out, err := cli("migrate", "up"); err != nil || !strings.Contains(out, "0 applied") {
		t.Fatalf("migrate up: %v\n%s", err, out)
	}
	first, err := alpha.ReadEpoch(ctx, database)
	if err != nil || first == nil || first.Mode != alpha.EpochSimulator || first.Version != version {
		t.Fatalf("marker after the first migrate: %+v %v", first, err)
	}
	if _, err := cli("migrate", "up"); err != nil {
		t.Fatal(err)
	}
	if again, err := alpha.ReadEpoch(ctx, database); err != nil || *again != *first {
		t.Fatalf("a second migrate moved the marker: %+v → %+v (%v)", first, again, err)
	}

	// the live gates report it
	out, err := cli("alpha", "status", "--json")
	if err != nil {
		t.Fatalf("alpha status: %v\n%s", err, out)
	}
	var rep alpha.Report
	if err := json.Unmarshal([]byte(out), &rep); err != nil || rep.Epoch == nil || rep.Epoch.Mode != alpha.EpochSimulator {
		t.Fatalf("alpha status --json: %v\n%s", err, out)
	}
	sawGate := false
	for _, g := range rep.Gates {
		if g.Key == "db.epoch" {
			sawGate = g.OK && strings.Contains(g.Detail, "simulator epoch")
		}
	}
	if !sawGate {
		t.Fatalf("no passing db.epoch gate in %s", out)
	}
	if out, err := cli("alpha", "status"); err != nil || !strings.Contains(out, "database epoch (ADR-0026): simulator epoch, created ") {
		t.Fatalf("alpha status: %v\n%s", err, out)
	}

	// a production migrate in live mode on this (simulator) database is refused before anything is applied;
	// config.Load would refuse the test database's login in prod, so app.Migrate — what `migrate up` and
	// `owletly-core --migrate` call — is driven directly
	prod := config.Default()
	prod.Env, prod.IntegrationsMode, prod.DatabaseURL, prod.Version = config.EnvProd, config.ModeLive, testkit.URL(database), "v0.8.0"
	_, err = app.Migrate(ctx, prod, all.Modules(), testkit.Logger())
	if !errors.Is(err, alpha.ErrEpochMismatch) || !strings.Contains(err.Error(), "alpha-go-live-checklist.md §10 step 6") {
		t.Fatalf("prod live migrate on a simulator epoch: %v", err)
	}
	if e, err := alpha.ReadEpoch(ctx, database); err != nil || *e != *first {
		t.Fatalf("the refused migrate changed the marker: %+v (%v)", e, err)
	}
	// the alpha's own production configuration migrates on
	prod.IntegrationsMode, prod.Alpha = config.ModeSimulator, true
	if _, err := app.Migrate(ctx, prod, all.Modules(), testkit.Logger()); err != nil {
		t.Fatalf("the alpha's migrate on its own epoch: %v", err)
	}

	// a fresh data plane migrated in live mode is born live (deploy.md §9 step 5), and then refuses the simulators.
	// It is an EMPTY database — what core-migrate meets after checklist §10 step 6 — not a testkit.NewDB one, whose
	// platform files are already applied and which the pre-marker rule above therefore refuses to adopt as live
	freshURL := emptyDatabase(t)
	live := config.Default()
	live.Env, live.IntegrationsMode, live.DatabaseURL, live.Version = config.EnvProd, config.ModeLive, freshURL, "v0.8.0"
	if _, err := app.Migrate(ctx, live, all.Modules(), testkit.Logger()); err != nil {
		t.Fatalf("the live epoch's first migrate: %v", err)
	}
	fresh, err := db.Open(ctx, freshURL, db.Options{MaxConns: 2, AppName: "epoch-test", Log: testkit.Logger()})
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if e, err := alpha.ReadEpoch(ctx, fresh); err != nil || e == nil || e.Mode != alpha.EpochLive || e.Version != "v0.8.0" || e.LiveAt != nil {
		t.Fatalf("a fresh live data plane: %+v %v", e, err)
	}
	// born live, nothing recorded yet: shield.network_sharing is off from the start (beta plan D1, D-1686: "otherwise
	// the flag flips to false at graduation"), written with the marker by the first migrate; a second one keeps it
	networkOff := func() bool {
		t.Helper()
		var on *bool
		if err := fresh.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			err := tx.QueryRow(ctx, `SELECT enabled FROM platform.feature_flags WHERE key = 'shield.network_sharing' AND tenant_id IS NULL`).Scan(&on)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return on != nil && !*on
	}
	if !networkOff() {
		t.Fatal("a fresh live data plane left shield.network_sharing on without a recorded shopper notice")
	}
	if _, err := app.Migrate(ctx, live, all.Modules(), testkit.Logger()); err != nil || !networkOff() {
		t.Fatalf("a second live migrate: %v", err)
	}
	live.IntegrationsMode, live.Alpha = config.ModeSimulator, true
	if _, err := app.Migrate(ctx, live, all.Modules(), testkit.Logger()); !errors.Is(err, alpha.ErrEpochMismatch) {
		t.Fatalf("the simulators on a live epoch in prod: %v", err)
	}
}

// emptyDatabase creates a database with NOTHING applied yet — the fresh data plane of deploy.md §9 as core-migrate
// meets it (testkit.NewDB applies the platform files itself) — and returns its URL; it is dropped with the test.
func emptyDatabase(t *testing.T) string {
	t.Helper()
	admin := testkit.AdminURL(t)
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatalf("%s is not a URL", testkit.EnvDatabaseURL)
	}
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	name := pgx.Identifier{"owletly_t_" + hex.EncodeToString(suffix)}.Sanitize()
	exec := func(sql string) error {
		var err error
		for attempt := 0; attempt < 5; attempt++ { // 55006 object_in_use: template1 briefly busy (testkit.adminExec)
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			var conn *pgx.Conn
			if conn, err = pgx.Connect(ctx, admin); err == nil {
				_, err = conn.Exec(ctx, sql)
				_ = conn.Close(ctx)
			}
			cancel()
			var pg *pgconn.PgError
			if err == nil || !errors.As(err, &pg) || pg.Code != "55006" {
				return err
			}
			time.Sleep(time.Duration(200*(attempt+1)) * time.Millisecond)
		}
		return err
	}
	if err := exec(`CREATE DATABASE ` + name + ` TEMPLATE template1`); err != nil {
		t.Fatalf("create the empty database: %v", err)
	}
	t.Cleanup(func() {
		if err := exec(`DROP DATABASE IF EXISTS ` + name + ` WITH (FORCE)`); err != nil {
			t.Logf("drop %s: %v", name, err)
		}
	})
	u.Path = "/" + strings.Trim(name, `"`)
	return u.String()
}
