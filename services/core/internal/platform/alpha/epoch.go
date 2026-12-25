package alpha

// The epoch marker of ADR-0026 §1 ("one production deployment, two epochs"). A database is born in one epoch —
// `simulator` (the alpha: TEST orders, simulated payouts, made-up phones) or `live` (real shops, real money) — and the
// two never mix: the marker is written once, at the first `owletly migrate up` on the database (core-migrate on the
// stack, `owletly-core --migrate` in dev), with the integrations mode that migrate ran with, and from then on a
// production process (OWLETLY_ENV=prod) refuses to run live on a simulator epoch or the simulators on a live epoch
// (CheckEpoch: core-migrate stops the deploy before a migration is applied; owletly-core refuses to start, app.New).
// Dev and test only record the epoch (a developer's database switches modes freely).
//
// The live epoch is reached two ways: the procedure of record is a fresh data plane whose first migrate runs with
// OWLETLY_INTEGRATIONS_MODE=live (go-live checklist §10 step 6 drops the alpha's data plane, step 9 migrates; deploy.md
// §9), so the marker says `live` from the start; on a disposable copy the in-place purge (`owletly alpha graduate
// --confirm`, alpha.md §10.1) flips the marker to live in the same transaction as its run-once marker, after the
// alpha's data is gone. `owletly alpha status` shows the epoch as the live gate db.epoch.
//
// The marker is a platform.module_settings row (global scope, module id platform.epoch) like the graduation marker:
// no module has that id, so the ops settings screens never show or reset it, and the table exists from platform
// migration 0001 on, so no migration was needed.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Epoch modes: the integrations mode the database was born in (config.ModeSimulator | config.ModeLive).
const (
	EpochSimulator = config.ModeSimulator
	EpochLive      = config.ModeLive
)

// epochMarker is the platform.module_settings row (global scope) that holds the epoch.
const epochMarker = "platform.epoch"

// ErrEpochMismatch refuses a production process whose integrations mode is not its database's epoch (ADR-0026 §1).
var ErrEpochMismatch = errors.New("the database's epoch does not match OWLETLY_INTEGRATIONS_MODE")

// Epoch is the marker: which epoch the database was born in, when and by which build; LiveAt is set only when the
// in-place purge of a disposable copy flipped a simulator epoch to live (the fresh data plane is born live).
type Epoch struct {
	Mode        string     `json:"mode"`
	CreatedAt   time.Time  `json:"created_at"`
	Version     string     `json:"version"`
	LiveAt      *time.Time `json:"live_at,omitempty"`
	LiveVersion string     `json:"live_version,omitempty"`
}

// String is the one-line form the CLI and the start-up log print.
func (e *Epoch) String() string {
	if e == nil {
		return "none (written by the first `owletly migrate up`)"
	}
	s := fmt.Sprintf("%s epoch, created %s by %s", e.Mode, e.CreatedAt.UTC().Format(time.RFC3339), dashIfEmpty(e.Version))
	if e.LiveAt != nil {
		s += fmt.Sprintf("; live since %s (in-place graduation, %s)", e.LiveAt.UTC().Format(time.RFC3339), dashIfEmpty(e.LiveVersion))
	}
	return s
}

func dashIfEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "an unknown build"
	}
	return s
}

// rowQuerier is what reading the marker needs: a pgx.Tx, a *pgxpool.Pool or a *pgxpool.Conn.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// execer is what writing the marker needs (the same three types).
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// readEpoch reads the marker with q (nil, nil: no marker yet). Only the migrate path (beforeMigrate: ReadEpochOwner,
// which runs before anything is applied) also reads a database so new that platform migration 0001 has not created
// the table as "no marker yet" — the first migrate on an empty data plane. On the runtime path (owletly-core's start,
// the db.epoch gate) a missing table or schema is an error like any other: a production process never passes a
// database that was never migrated off as one with no marker (review 2026-12-22).
func readEpoch(ctx context.Context, q rowQuerier, beforeMigrate bool) (*Epoch, error) {
	var raw []byte
	err := q.QueryRow(ctx, `SELECT data FROM platform.module_settings WHERE module_id = $1 AND tenant_id IS NULL`, epochMarker).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	var pgErr *pgconn.PgError
	if beforeMigrate && errors.As(err, &pgErr) && (pgErr.Code == "42P01" || pgErr.Code == "3F000") { // undefined_table, invalid_schema_name
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("epoch: read the marker: %w", err)
	}
	var e Epoch
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil, fmt.Errorf("epoch: the marker is not readable: %w", err)
	}
	if e.Mode != EpochSimulator && e.Mode != EpochLive {
		return nil, fmt.Errorf("epoch: the marker names an unknown epoch %q", e.Mode)
	}
	return &e, nil
}

// ReadEpochOwner reads the marker over an owner connection before the migrations run (app.Migrate; the pool of
// db.Options{Admin: true}): an empty data plane without the table yet reads as "no marker".
func ReadEpochOwner(ctx context.Context, q rowQuerier) (*Epoch, error) {
	return readEpoch(ctx, q, true)
}

// ReadEpoch reads the marker over the runtime pool (owletly-core, the CLI).
func ReadEpoch(ctx context.Context, d *db.DB) (*Epoch, error) {
	var e *Epoch
	err := d.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		e, err = readEpoch(ctx, tx, false)
		return err
	})
	return e, err
}

// WriteEpoch writes the marker once: the epoch is cfg's integrations mode, created now by cfg.Version. A marker that
// is already there is left as it is (ON CONFLICT DO NOTHING) and returned unchanged, so a second migrate never moves
// the epoch. Callers run it right after the migrations (the table must exist) on the owner connection.
func WriteEpoch(ctx context.Context, x interface {
	rowQuerier
	execer
}, cfg config.Config, now time.Time) (*Epoch, error) {
	mode := EpochSimulator
	if cfg.IntegrationsMode == config.ModeLive {
		mode = EpochLive
	}
	e := Epoch{Mode: mode, CreatedAt: now.UTC(), Version: cfg.Version}
	data, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	if _, err := x.Exec(ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data, updated_by, updated_at)
		VALUES ($1, NULL, $2::jsonb, 'owletly migrate', $3)
		ON CONFLICT ON CONSTRAINT module_settings_scope_uq DO NOTHING`, epochMarker, data, now.UTC()); err != nil {
		return nil, fmt.Errorf("epoch: write the marker: %w", err)
	}
	return readEpoch(ctx, x, false)
}

// markLiveEpoch flips the marker to live inside a completed in-place graduation (same transaction as the run-once
// marker, markGraduated). A database without a marker gets one born live: nothing of the alpha is left in it.
func markLiveEpoch(ctx context.Context, x execer, now time.Time, version string) error {
	patch, err := json.Marshal(map[string]any{"mode": EpochLive, "live_at": now.UTC(), "live_version": version})
	if err != nil {
		return err
	}
	born, err := json.Marshal(Epoch{Mode: EpochLive, CreatedAt: now.UTC(), Version: version})
	if err != nil {
		return err
	}
	_, err = x.Exec(ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data, updated_by, updated_at)
		VALUES ($1, NULL, $2::jsonb, 'owletly alpha graduate', $3)
		ON CONFLICT ON CONSTRAINT module_settings_scope_uq DO UPDATE
		SET data = platform.module_settings.data || $4::jsonb, updated_by = 'owletly alpha graduate', updated_at = $3`,
		epochMarker, born, now.UTC(), patch)
	if err != nil {
		return fmt.Errorf("epoch: write the live epoch: %w", err)
	}
	return nil
}

// StartLiveEpoch runs every module's module.LiveEpochStarter in tx, in registry order: the moment a database becomes
// live (the first migrate of a fresh data plane born live, app.Migrate; a completed in-place graduation,
// markGraduated). It answers the counts per module (modules that changed nothing are left out).
func StartLiveEpoch(ctx context.Context, mods []module.Module, tx pgx.Tx) (map[string]map[string]int64, error) {
	out := map[string]map[string]int64{}
	for _, m := range mods {
		st, ok := m.(module.LiveEpochStarter)
		if !ok {
			continue
		}
		counts, err := st.StartLiveEpoch(ctx, tx)
		if err != nil {
			return nil, fmt.Errorf("live epoch: %s: %w", m.Manifest().ID, err)
		}
		for _, n := range counts {
			if n != 0 {
				out[m.Manifest().ID] = counts
				break
			}
		}
	}
	return out, nil
}

// CheckEpoch refuses a production configuration whose integrations mode is not the database's epoch (ADR-0026 §1):
// live on a simulator epoch (the alpha's data would meet real money) or the simulators on a live epoch (TEST orders
// and simulated payouts would land in live books). No marker yet, or OWLETLY_ENV dev or test: nothing to refuse.
func CheckEpoch(cfg config.Config, e *Epoch) error {
	if e == nil || !cfg.IsProd() {
		return nil
	}
	want := EpochSimulator
	if cfg.IntegrationsMode == config.ModeLive {
		want = EpochLive
	}
	if e.Mode == want {
		return nil
	}
	const fix = "the two never share a database (ADR-0026 §1). Graduate first: drop the alpha's data plane and migrate " +
		"again with OWLETLY_INTEGRATIONS_MODE=live (kb/runbooks/alpha-go-live-checklist.md §10 step 6, deploy.md §9); a " +
		"disposable copy may instead run `owletly alpha graduate --confirm` (alpha.md §10.1)"
	if e.Mode == EpochSimulator {
		return fmt.Errorf("%w: refusing OWLETLY_INTEGRATIONS_MODE=live on a database that ran the simulators (%s): %s",
			ErrEpochMismatch, e, fix)
	}
	return fmt.Errorf("%w: refusing OWLETLY_INTEGRATIONS_MODE=simulator on a live database (%s): the simulators never run on "+
		"live data (ADR-0026 §1). A live server stays live; a rehearsal, a demo or the E2E copy gets its own data plane "+
		"(kb/runbooks/alpha-go-live-checklist.md §10 step 6, deploy.md §7)", ErrEpochMismatch, e)
}

// CheckDatabaseEpoch is the start-up check of owletly-core (app.New, every role but the CLI: `owletly alpha status`
// and `alpha graduate` run the live configuration against the alpha's database on purpose). In prod it logs the epoch
// and refuses a mismatch; a database without a marker (never migrated by a build that writes it) is only warned
// about, since core-migrate writes it on the next deploy.
func CheckDatabaseEpoch(ctx context.Context, cfg config.Config, d *db.DB, log *slog.Logger) error {
	e, err := ReadEpoch(ctx, d)
	if err != nil {
		// Outside prod an unmigrated database is the ordinary first run (`make migrate` is the next step), not a refusal;
		// in prod the marker's table must exist, so the error stands.
		var pgErr *pgconn.PgError
		if !cfg.IsProd() && errors.As(err, &pgErr) && (pgErr.Code == "42P01" || pgErr.Code == "3F000") {
			if log != nil {
				log.Warn("database epoch: not migrated yet; run `owletly migrate up`", "err", err)
			}
			return nil
		}
		return fmt.Errorf("refusing to start: %w", err)
	}
	if err := CheckEpoch(cfg, e); err != nil {
		return fmt.Errorf("refusing to start: %w", err)
	}
	if !cfg.IsProd() || log == nil {
		return nil
	}
	if e == nil {
		log.Warn("database epoch: no marker yet (ADR-0026); `owletly migrate up` writes it", "integrations", cfg.IntegrationsMode)
		return nil
	}
	log.Info("database epoch check passed", "epoch", e.Mode, "created_at", e.CreatedAt.UTC().Format(time.RFC3339), "version", e.Version)
	return nil
}

// EpochGate is the live gate db.epoch for `owletly alpha status`: the database's epoch (ADR-0026 §1). It passes on a
// live epoch and on a simulator epoch that graduation is about to flip (the in-place purge of a disposable copy); it
// blocks when the marker is missing (the database was never migrated by a build that writes it) or unreadable.
func EpochGate(cfg config.Config, e *Epoch, err error) module.LiveGate {
	g := module.LiveGate{Key: "db.epoch", Module: "platform", Title: "Database epoch (ADR-0026)", Blocking: true}
	switch {
	case err != nil:
		g.Detail = "the epoch marker could not be read: " + err.Error()
	case e == nil:
		g.Detail = "no epoch marker: run `owletly migrate up` (core-migrate) with this configuration; it writes the epoch " +
			"the database starts in (simulator or live)"
	case e.Mode == EpochLive:
		g.OK, g.Detail = true, e.String()
	case cfg.IntegrationsMode == config.ModeLive:
		g.OK = true
		g.Detail = e.String() + "; the fresh data plane of deploy.md §9 is born live, or `owletly alpha graduate --confirm` " +
			"flips a disposable copy to live after the purge"
	default:
		g.OK, g.Detail = true, e.String()+"; the alpha runs here until graduation"
	}
	return g
}
