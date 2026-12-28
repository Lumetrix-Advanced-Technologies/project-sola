// Command owletly-core is the Owletly modular monolith: HTTP API and background
// workers in one binary.
//
//	owletly-core --role=all      # api + worker (default; dev)
//	owletly-core --role=api      # HTTP only (/v1, /public/v1, /hooks, /ops/v1, /healthz, /readyz, /metrics;
//	                             # /readyz and /metrics on OWLETLY_ADMIN_ADDR instead when it is set)
//	owletly-core --role=worker   # outbox relay + job workers + event consumers + module Starters
//	owletly-core --migrate       # apply pending migrations first (dev convenience)
//
// Configuration comes from OWLETLY_* environment variables (see .env.example).
// SIGINT/SIGTERM trigger a graceful shutdown bounded by OWLETLY_SHUTDOWN_TIMEOUT, after OWLETLY_DRAIN_DELAY of /readyz
// answering 503 "draining" (the api role; default 0).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/patihash/owletly/core/internal/modules/all"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/migrate"
)

// version is set at build time: -ldflags "-X main.version=1.2.3".
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "owletly-core:", err)
		os.Exit(1)
	}
}

func run() error {
	role := flag.String("role", app.RoleAll, "process role: all | api | worker")
	migrateFirst := flag.Bool("migrate", false, "apply pending migrations before starting")
	flag.Parse()
	if !app.ValidRole(*role) {
		return fmt.Errorf("invalid --role %q (want all|api|worker)", *role)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.Version = version
	log := app.NewLogger(cfg)
	for _, w := range cfg.URLWarnings() { // a console origin guessed from the checkout's host (WEB-4)
		log.Warn(w)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	mods := all.Modules()
	if *migrateFirst {
		res, err := app.Migrate(ctx, cfg, mods, log)
		if err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
		log.Info("migrations applied", "applied", len(res.Applied), "skipped", res.Skipped)
	} else if st, err := app.MigrationStatus(ctx, cfg, mods, log); err == nil {
		if n := migrate.Pending(st); n > 0 {
			log.Warn("database has pending migrations; run `make migrate` (or start with --migrate)", "pending", n)
		}
	}

	a, err := app.New(ctx, cfg, app.Options{Modules: mods, Role: *role, Log: log})
	if err != nil {
		return err
	}
	defer a.Close()
	if err := a.Init(ctx); err != nil {
		return err
	}
	log.Info("owletly-core starting", "role", *role, "version", version, "env", cfg.Env, "modules", len(a.Registry.IDs()),
		"events", a.Deps.Platform.Relay.Mode(), "integrations", cfg.IntegrationsMode)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	errc := make(chan error, 2)
	start := func(name string, fn func(context.Context) error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(runCtx); err != nil {
				errc <- fmt.Errorf("%s: %w", name, err)
				cancel() // one role failing stops the process
			}
		}()
	}
	if *role == app.RoleAll || *role == app.RoleAPI {
		start("api", a.ServeHTTP)
	}
	if *role == app.RoleAll || *role == app.RoleWorker {
		start("worker", a.RunWorker)
	}
	wg.Wait()
	close(errc)
	var errs []error
	for err := range errc {
		errs = append(errs, err)
	}
	log.Info("owletly-core stopped")
	return errors.Join(errs...)
}
