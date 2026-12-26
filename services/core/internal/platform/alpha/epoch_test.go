package alpha

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// ADR-0026 §1: in prod the integrations mode must be the database's epoch; dev and test only record it; no marker
// refuses nothing. The refusal names the checklist step that drops the alpha's data plane.
func TestCheckEpoch(t *testing.T) {
	born := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	sim := &Epoch{Mode: EpochSimulator, CreatedAt: born, Version: "v0.7.3"}
	live := &Epoch{Mode: EpochLive, CreatedAt: born, Version: "v0.8.0"}
	cfg := func(env, mode string) config.Config {
		c := config.Default()
		c.Env, c.IntegrationsMode = env, mode
		return c
	}
	cases := []struct {
		name  string
		cfg   config.Config
		epoch *Epoch
		want  string // "" = allowed
	}{
		{"prod live on a simulator epoch", cfg(config.EnvProd, config.ModeLive), sim, "refusing OWLETLY_INTEGRATIONS_MODE=live"},
		{"prod simulator on a live epoch", cfg(config.EnvProd, config.ModeSimulator), live, "refusing OWLETLY_INTEGRATIONS_MODE=simulator"},
		{"prod live on a live epoch", cfg(config.EnvProd, config.ModeLive), live, ""},
		{"the alpha: prod simulator on a simulator epoch", cfg(config.EnvProd, config.ModeSimulator), sim, ""},
		{"prod without a marker", cfg(config.EnvProd, config.ModeLive), nil, ""},
		{"dev live on a simulator epoch", cfg(config.EnvDev, config.ModeLive), sim, ""},
		{"test simulator on a live epoch", cfg(config.EnvTest, config.ModeSimulator), live, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckEpoch(tc.cfg, tc.epoch)
			if tc.want == "" {
				must.NoErr(t, err, "refused")
				return
			}
			if !errors.Is(err, ErrEpochMismatch) {
				t.Fatalf("not refused as an epoch mismatch: %v", err)
			}
			for _, s := range []string{tc.want, "alpha-go-live-checklist.md §10 step 6", "ADR-0026", tc.epoch.Mode + " epoch, created 2026-12-22T08:00:00Z"} {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("the refusal does not say %q: %v", s, err)
				}
			}
		})
	}
}

// The db.epoch gate: blocks without a marker, passes on a live epoch and on a simulator epoch the in-place graduation
// is about to flip; the detail carries the marker's one-line form.
func TestEpochGate(t *testing.T) {
	born := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	liveCfg := config.Default()
	liveCfg.Env, liveCfg.IntegrationsMode = config.EnvProd, config.ModeLive
	alphaCfg := config.Default()
	alphaCfg.Env, alphaCfg.Alpha = config.EnvProd, true

	g := EpochGate(liveCfg, nil, nil)
	if g.Key != "db.epoch" || !g.Blocking || g.OK || !strings.Contains(g.Detail, "owletly migrate up") {
		t.Fatalf("no marker: %+v", g)
	}
	g = EpochGate(liveCfg, nil, errors.New("connection reset"))
	if g.OK || !strings.Contains(g.Detail, "connection reset") {
		t.Fatalf("unreadable marker: %+v", g)
	}
	g = EpochGate(liveCfg, &Epoch{Mode: EpochSimulator, CreatedAt: born, Version: "v0.7.3"}, nil)
	if !g.OK || !strings.Contains(g.Detail, "simulator epoch, created 2026-12-22T08:00:00Z by v0.7.3") || !strings.Contains(g.Detail, "graduate --confirm") {
		t.Fatalf("simulator epoch under the live configuration: %+v", g)
	}
	g = EpochGate(alphaCfg, &Epoch{Mode: EpochSimulator, CreatedAt: born}, nil)
	if !g.OK || !strings.Contains(g.Detail, "until graduation") || !strings.Contains(g.Detail, "an unknown build") {
		t.Fatalf("the alpha's own configuration: %+v", g)
	}
	at := born.Add(time.Hour)
	g = EpochGate(liveCfg, &Epoch{Mode: EpochLive, CreatedAt: born, Version: "v0.7.3", LiveAt: &at, LiveVersion: "v0.8.0"}, nil)
	if !g.OK || !strings.Contains(g.Detail, "live since 2026-12-22T09:00:00Z (in-place graduation, v0.8.0)") {
		t.Fatalf("live epoch: %+v", g)
	}
	if s := (*Epoch)(nil).String(); !strings.Contains(s, "none") {
		t.Fatalf("nil epoch prints %q", s)
	}
}

// fakeRow is a pgx.Row whose Scan answers err.
type fakeRow struct{ err error }

func (r fakeRow) Scan(...any) error { return r.err }

// fakeQuerier answers every QueryRow with the same row.
type fakeQuerier struct{ row fakeRow }

func (q fakeQuerier) QueryRow(context.Context, string, ...any) pgx.Row { return q.row }

// A database without platform.module_settings (never migrated) reads as "no marker" only on the migrate path, which
// runs before platform 0001 creates the table on an empty data plane; on the runtime path (owletly-core's start, the
// db.epoch gate) it is an error, so a production process never mistakes an unmigrated database for one without a
// marker (review 2026-12-22). No row is "no marker" on both paths; any other error is returned on both.
func TestReadEpochMissingTableOnlyTolerableBeforeMigrate(t *testing.T) {
	ctx := context.Background()
	for _, code := range []string{"42P01", "3F000"} { // undefined_table, invalid_schema_name
		q := fakeQuerier{fakeRow{&pgconn.PgError{Code: code, Message: "relation does not exist"}}}
		if e, err := readEpoch(ctx, q, true); err != nil || e != nil {
			t.Fatalf("%s before migrate: %+v %v", code, e, err)
		}
		if e, err := readEpoch(ctx, q, false); err == nil || e != nil || !strings.Contains(err.Error(), "read the marker") {
			t.Fatalf("%s at run time: %+v %v", code, e, err)
		}
		if _, err := ReadEpochOwner(ctx, q); err != nil {
			t.Fatalf("%s owner read before migrate: %v", code, err)
		}
	}
	none := fakeQuerier{fakeRow{pgx.ErrNoRows}}
	for _, before := range []bool{true, false} {
		if e, err := readEpoch(ctx, none, before); err != nil || e != nil {
			t.Fatalf("no row (beforeMigrate=%v): %+v %v", before, e, err)
		}
	}
	denied := fakeQuerier{fakeRow{&pgconn.PgError{Code: "42501", Message: "permission denied"}}}
	for _, before := range []bool{true, false} {
		if _, err := readEpoch(ctx, denied, before); err == nil {
			t.Fatalf("permission denied swallowed (beforeMigrate=%v)", before)
		}
	}
}
