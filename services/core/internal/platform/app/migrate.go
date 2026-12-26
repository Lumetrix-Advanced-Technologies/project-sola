package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/alpha"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/migrate"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Migrate applies platform migrations then every module's (topological
// order) using an OWNER connection (no SET ROLE): OWLETLY_MIGRATE_DATABASE_URL, else OWLETLY_DATABASE_URL
// (config.MigrateURL; in prod the runtime URL is a non-owner login role, BUG-0015). Idempotent. With
// cfg.MigrateStrict (OWLETLY_MIGRATE_STRICT, `owletly migrate up --strict`) an applied file that changed on disk fails
// the run before anything is applied (BUG-0094).
//
// The first run on a database also writes its epoch marker (ADR-0026 §1, alpha.WriteEpoch): simulator or live, from
// cfg.IntegrationsMode. A later run in prod with the other mode is refused before anything is applied
// (alpha.CheckEpoch), so core-migrate stops a deploy that would run live on the alpha's data or the simulators on live
// data; dev and test only record the epoch. A database born live also runs every module.LiveEpochStarter in the
// transaction that writes its marker (alpha.StartLiveEpoch).
func Migrate(ctx context.Context, cfg config.Config, mods []module.Module, log *slog.Logger) (migrate.Result, error) {
	reg, err := module.NewRegistry(mods...)
	if err != nil {
		return migrate.Result{}, err
	}
	owner, err := db.Open(ctx, cfg.MigrateURL(), db.Options{Admin: true, MaxConns: 2, AppName: "owletly-migrate", Log: log})
	if err != nil {
		return migrate.Result{}, err
	}
	defer owner.Close()
	epoch, err := alpha.ReadEpochOwner(ctx, owner.Pool())
	if err != nil {
		return migrate.Result{}, err
	}
	if err := alpha.CheckEpoch(cfg, epoch); err != nil {
		return migrate.Result{}, fmt.Errorf("migrate: %w", err)
	}
	res, err := migrate.New(owner.Pool(), log).Strict(cfg.MigrateStrict).Up(ctx, migrate.Sources(reg.Modules()))
	if err != nil {
		return res, err
	}
	if epoch == nil {
		// A database migrated by a build from before the marker has no epoch, and `res.SkippedModules > 0` says so (a fresh
		// data plane skips the platform's own files at most, never a module's). In prod it
		// is adopted only in the mode it has been running in: a live env file over the alpha's data would otherwise be
		// born `live` (ADR-0026 §1 option 3, the very thing the marker refuses).
		if cfg.IsProd() && cfg.IntegrationsMode == config.ModeLive && res.SkippedModules > 0 {
			return res, fmt.Errorf("migrate: this database predates the epoch marker: migrate it once in the mode it ran in " +
				"(OWLETLY_INTEGRATIONS_MODE=simulator), or graduate to a fresh data plane (kb/runbooks/deploy.md §9)")
		}
		// a database born live brings the modules' platform-wide state into the live epoch in the same transaction
		// (module.LiveEpochStarter; shield: network sharing off until the shopper notice is recorded, D-1686)
		var live map[string]map[string]int64
		err = pgx.BeginFunc(ctx, owner.Pool(), func(tx pgx.Tx) error {
			var err error
			if epoch, err = alpha.WriteEpoch(ctx, tx, cfg, time.Now()); err != nil {
				return err
			}
			if epoch.Mode == alpha.EpochLive && epoch.LiveAt == nil {
				live, err = alpha.StartLiveEpoch(ctx, reg.Modules(), tx)
			}
			return err
		})
		if err != nil {
			return res, err
		}
		log.Info("database epoch written (ADR-0026)", "epoch", epoch.Mode, "version", cfg.Version)
		for id, counts := range live {
			log.Info("live epoch: module state changed", "module", id, "changes", counts)
		}
	}
	return res, nil
}

// MigrationStatus lists every migration file and whether it is applied.
func MigrationStatus(ctx context.Context, cfg config.Config, mods []module.Module, log *slog.Logger) ([]migrate.FileStatus, error) {
	reg, err := module.NewRegistry(mods...)
	if err != nil {
		return nil, err
	}
	owner, err := db.Open(ctx, cfg.MigrateURL(), db.Options{Admin: true, MaxConns: 2, AppName: "owletly-migrate", Log: log})
	if err != nil {
		return nil, err
	}
	defer owner.Close()
	return migrate.New(owner.Pool(), log).Status(ctx, migrate.Sources(reg.Modules()))
}
