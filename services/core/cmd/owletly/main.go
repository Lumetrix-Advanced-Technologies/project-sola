// Command owletly is the Owletly operator CLI.
//
//	owletly migrate up [--strict]      apply pending migrations (platform, then modules in dependency order)
//	owletly migrate status [--json]    list every migration file and its state
//	owletly migrate verify [--json]    fail when an applied migration changed on disk or is missing (BUG-0094)
//	owletly seed                       idempotent demo data (tenant "dhaka-threads", demo users, module seeders)
//	owletly modules [--json]           print module manifests
//	owletly outbox status [--json]     outbox lag, failures, consumers
//	owletly jobs list [--status=s] [--kind=k] [--limit=n] [--json]
//	owletly dev prune-e2e [--older-than=7] [--dry-run] [--json]   dev or a disposable copy only: delete old `make e2e` workspaces
//	owletly admin create|list|reset-two-step                       platform operators (A-13)
//	owletly allowlist add|remove|list                              the console access list (A-14)
//	owletly workspace create|add-member                            tester workspaces (A-27)
//	owletly alpha status|demo-shop|flag|graduate                   the internal alpha on the production system (A-01)
//	owletly db check-role|create-runtime-role                      the runtime database role (BUG-0015)
//	owletly version
//
// Configuration comes from OWLETLY_* environment variables (see .env.example);
// the database defaults to postgres://owletly:owletly@localhost:55432/owletly.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/all"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/devprune"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/migrate"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/seed"
)

var version = "dev"

const usage = `usage: owletly <command> [args]

commands:
  migrate up [--strict]           apply pending migrations (--strict, OWLETLY_MIGRATE_STRICT=1: refuse
                                  when an applied file changed on disk)
  migrate status [--json]         show migration state
  migrate verify [--json]         exit 1 when an applied migration changed on disk or is missing
  seed                            load idempotent demo data
  modules [--json]                list module manifests
  outbox status [--json]          outbox lag / failures / consumers
  jobs list [--status=] [--kind=] [--limit=] [--json]
  dev prune-e2e [--older-than=7] [--dry-run] [--json]
                                  dev / disposable copy only: delete make e2e workspaces older than N days
  admin create --email E --name N [--allow-over-limit] [--reset-password]
                                  create a platform operator (one-time password shown once)
  admin list | admin reset-two-step --email E
  allowlist add EMAIL... [--note] | allowlist remove EMAIL... | allowlist list
                                  the console access list (always on while OWLETLY_ALPHA=1)
  workspace create --name --slug --owner-email --owner-name [--profile team|shop] [--country BD] [--note]
                                  a tester workspace on the alpha plan (owner's one-time password shown once)
  workspace add-member --workspace SLUG --email E --name N [--role admin]
  alpha status                    live gates, the database epoch (ADR-0026) and what graduation would purge (read only)
  alpha demo-shop [--member email:name[:role]]...
                                  the shared demo shop (simulator mode only; no published password)
  alpha flag SLUG...              mark workspaces as alpha ones (purged by graduation)
  alpha graduate [--confirm] [--include-unflagged] [--sim-state-dir DIR]
                                  purge the alpha's data before going live (dry run without --confirm)
  db check-role                   verify the runtime database role (BUG-0015)
  db create-runtime-role --password-file PATH [--role owletly_app_login]
                                  create the runtime LOGIN role with the owner URL
  version                         print version
`

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "owletly:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(out, usage)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "version":
		fmt.Fprintln(out, "owletly", version)
		return nil
	case "modules":
		return cmdModules(rest, out)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.Version = version
	if cfg.LogFormat == "json" && os.Getenv("OWLETLY_LOG_FORMAT") == "" {
		cfg.LogFormat = "text" // friendlier default for a CLI
	}
	log := app.NewLogger(cfg)
	switch cmd {
	case "migrate":
		return cmdMigrate(ctx, cfg, log, rest, out)
	case "seed":
		return cmdSeed(ctx, cfg, log, out)
	case "outbox":
		return cmdOutbox(ctx, cfg, log, rest, out)
	case "jobs":
		return cmdJobs(ctx, cfg, log, rest, out)
	case "dev":
		return cmdDev(ctx, cfg, log, rest, out)
	case "admin":
		return cmdAdmin(ctx, cfg, log, rest, out)
	case "allowlist":
		return cmdAllowlist(ctx, cfg, log, rest, out)
	case "workspace":
		return cmdWorkspace(ctx, cfg, log, rest, out)
	case "alpha":
		return cmdAlpha(ctx, cfg, log, rest, out)
	case "db":
		return cmdDB(ctx, cfg, log, rest, out)
	}
	return fmt.Errorf("unknown command %q\n%s", cmd, usage)
}

func printJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func cmdMigrate(ctx context.Context, cfg config.Config, log *slog.Logger, args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("migrate: want up | status | verify")
	}
	fs := flag.NewFlagSet("migrate "+args[0], flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "JSON output")
	strict := fs.Bool("strict", false, "up: refuse to run when an applied migration changed on disk (OWLETLY_MIGRATE_STRICT)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	mods := all.Modules()
	switch args[0] {
	case "up":
		if *strict {
			cfg.MigrateStrict = true
		}
		res, err := app.Migrate(ctx, cfg, mods, log)
		if err != nil {
			return err
		}
		for _, f := range res.Applied {
			fmt.Fprintf(out, "applied  %-10s %04d_%s\n", f.Module, f.Version, f.Name)
		}
		fmt.Fprintf(out, "migrate up: %d applied, %d already applied\n", len(res.Applied), res.Skipped)
		return nil
	case "status":
		st, err := app.MigrationStatus(ctx, cfg, mods, log)
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(out, st)
		}
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "MODULE\tVERSION\tNAME\tSTATE\tAPPLIED AT")
		for _, s := range st {
			at := ""
			if s.AppliedAt != nil {
				at = s.AppliedAt.Format("2006-01-02 15:04:05Z07:00")
			}
			fmt.Fprintf(tw, "%s\t%04d\t%s\t%s\t%s\n", s.Module, s.Version, s.Name, s.State, at)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		fmt.Fprintf(out, "%d pending\n", migrate.Pending(st))
		return nil
	case "verify":
		st, err := app.MigrationStatus(ctx, cfg, mods, log)
		if err != nil {
			return err
		}
		return verifyMigrations(out, st, *asJSON)
	}
	return fmt.Errorf("migrate: unknown subcommand %q (want up | status | verify)", args[0])
}

// verifyMigrations prints the applied migrations that no longer match this binary (changed on disk or missing) and
// fails when there is any (BUG-0094: drift is otherwise only a warning in `migrate up`). Pending files are fine.
func verifyMigrations(out io.Writer, st []migrate.FileStatus, asJSON bool) error {
	drifted := migrate.Drifted(st)
	if asJSON {
		if drifted == nil {
			drifted = []migrate.FileStatus{}
		}
		if err := printJSON(out, map[string]any{"drifted": drifted, "pending": migrate.Pending(st)}); err != nil {
			return err
		}
	} else {
		for _, s := range drifted {
			fmt.Fprintf(out, "%-8s %-10s %04d_%s\n", s.State, s.Module, s.Version, s.Name)
		}
		fmt.Fprintf(out, "migrate verify: %d changed or missing, %d pending\n", len(drifted), migrate.Pending(st))
	}
	if len(drifted) > 0 {
		return fmt.Errorf("migrate verify: %d applied migration(s) differ from this build: restore the applied text "+
			"(a change goes in a new migration), or rebuild the dev database", len(drifted))
	}
	return nil
}

func newApp(ctx context.Context, cfg config.Config, log *slog.Logger) (*app.App, error) {
	a, err := app.New(ctx, cfg, app.Options{Modules: all.Modules(), Role: app.RoleCLI, Log: log})
	if err != nil {
		return nil, err
	}
	if err := a.Init(ctx); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

// parseAndOpen parses a command's args into fs, then opens the app it runs against.
func parseAndOpen(ctx context.Context, cfg config.Config, log *slog.Logger, fs *flag.FlagSet, args []string) (*app.App, error) {
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	return newApp(ctx, cfg, log)
}

func cmdSeed(ctx context.Context, cfg config.Config, log *slog.Logger, out io.Writer) error {
	if cfg.IsProd() {
		return fmt.Errorf("seed: refusing to load demo data with OWLETLY_ENV=prod")
	}
	a, err := newApp(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer a.Close()
	res, err := seed.Run(ctx, a.Deps)
	if err != nil {
		return err
	}
	// In-process mode: deliver events emitted while seeding (worker may not run).
	if a.Deps.Platform.Relay.Mode() != "nats" {
		if _, err := a.Deps.Platform.Relay.Drain(ctx); err != nil {
			log.Warn("seed: draining outbox", "err", err)
		}
	}
	state := "existing"
	if res.TenantCreated {
		state = "created"
	}
	fmt.Fprintf(out, "seed: demo tenant %q (%s, %s); seeders: %s\n", seed.DemoTenantSlug, res.TenantID, state, strings.Join(res.Seeded, ", "))
	fmt.Fprintf(out, "      log in as owner@dhakathreads.test or ops@owletly.local with OWLETLY_SEED_PASSWORD (DEV ONLY)\n")
	if cfg.Alpha {
		fmt.Fprintf(out, "      OWLETLY_ALPHA=1: the console access list is on; add people with `owletly allowlist add`\n")
	}
	return nil
}

type moduleRow struct {
	module.Manifest
	Capabilities module.Capabilities `json:"capabilities"`
}

func cmdModules(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("modules", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	reg, err := module.NewRegistry(all.Modules()...)
	if err != nil {
		return err
	}
	if *asJSON {
		rows := []moduleRow{}
		for _, m := range reg.Modules() {
			rows = append(rows, moduleRow{Manifest: m.Manifest(), Capabilities: module.CapabilitiesOf(m)})
		}
		return printJSON(out, rows)
	}
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tPRODUCT\tNAME\tTIER\tVERSION\tDEPENDS ON\tPERMS\tSETTINGS\tFLAGS\tACTIONS\tCAPABILITIES")
	for _, m := range reg.Modules() {
		man := m.Manifest()
		nSettings := 0
		if props, ok := man.Settings.Schema["properties"].(map[string]any); ok {
			nSettings = len(props)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%d\t%d\t%d\t%d\t%s\n", man.ID, man.Product, man.Name, man.Tier, man.Version,
			dash(strings.Join(man.DependsOn, ",")), len(man.Permissions), nSettings, len(man.Flags), len(man.Actions), caps(module.CapabilitiesOf(m)))
	}
	return tw.Flush()
}

func caps(c module.Capabilities) string {
	var out []string
	add := func(ok bool, s string) {
		if ok {
			out = append(out, s)
		}
	}
	add(c.Router, "router")
	add(c.PublicRouter, "public")
	add(c.HookRouter, "hooks")
	add(c.Subscriber, "subscriber")
	add(c.ActionRunner, "actions")
	add(c.HealthChecker, "health")
	add(c.Starter, "starter")
	add(c.Seeder, "seeder")
	return dash(strings.Join(out, ","))
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func cmdOutbox(ctx context.Context, cfg config.Config, log *slog.Logger, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "status" {
		return fmt.Errorf("outbox: want status")
	}
	fs := flag.NewFlagSet("outbox status", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "JSON output")
	a, err := parseAndOpen(ctx, cfg, log, fs, args[1:])
	if err != nil {
		return err
	}
	defer a.Close()
	st, err := a.Deps.Platform.Relay.Status(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(out, st)
	}
	fmt.Fprintf(out, "pending: %d (retrying %d, oldest %.0fs)\npublished last hour: %d\ndead letters: %d\nconsumers: %d\n",
		st.Pending, st.Retrying, st.OldestPendingSec, st.PublishedLastHour, st.DeadLetters, len(st.Consumers))
	for _, e := range st.LastErrors {
		fmt.Fprintf(out, "  error %s %s attempts=%d next=%s: %s\n", e.ID, e.Type, e.Attempts, e.NextAt.Format("15:04:05"), e.LastError)
	}
	return nil
}

func cmdJobs(ctx context.Context, cfg config.Config, log *slog.Logger, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "list" {
		return fmt.Errorf("jobs: want list")
	}
	fs := flag.NewFlagSet("jobs list", flag.ContinueOnError)
	status := fs.String("status", "", "pending|running|done|failed|dead")
	kind := fs.String("kind", "", "kind, or prefix ending in '.' or '*'")
	limit := fs.Int("limit", 50, "max rows (<=200)")
	asJSON := fs.Bool("json", false, "JSON output")
	a, err := parseAndOpen(ctx, cfg, log, fs, args[1:])
	if err != nil {
		return err
	}
	defer a.Close()
	list, err := a.Deps.Jobs.List(ctx, jobs.Filter{Status: *status, Kind: *kind, Limit: *limit})
	if err != nil {
		return err
	}
	if *asJSON {
		if list == nil {
			list = []jobs.Job{}
		}
		return printJSON(out, list)
	}
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tKIND\tSTATUS\tATTEMPTS\tRUN AT\tTENANT\tLAST ERROR")
	for _, j := range list {
		tenant := "-"
		if j.TenantID != nil {
			tenant = j.TenantID.String()
		}
		le := j.LastError
		if len(le) > 60 {
			le = le[:60] + "…"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d/%d\t%s\t%s\t%s\n", j.ID, j.Kind, j.Status, j.Attempts, j.MaxAttempts,
			j.RunAt.Format("2006-01-02 15:04:05"), tenant, dash(le))
	}
	return tw.Flush()
}

// cmdDev runs development-only maintenance (refused unless OWLETLY_ENV=dev or the stack is disposable, config.Disposable).
func cmdDev(ctx context.Context, cfg config.Config, log *slog.Logger, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "prune-e2e" {
		return fmt.Errorf("dev: want prune-e2e")
	}
	fs := flag.NewFlagSet("dev prune-e2e", flag.ContinueOnError)
	days := fs.Int("older-than", 7, "delete E2E workspaces created more than this many days ago (>= 1)")
	dry := fs.Bool("dry-run", false, "list what would be deleted, delete nothing")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if cfg.Env != config.EnvDev && !cfg.Disposable() {
		return devprune.ErrNotDev
	}
	// the OWNER connection: books' posted ledger and issued invoices are deletable only by the owner inside a marked
	// whole-workspace purge (books migration 0042; in dev OWLETLY_MIGRATE_DATABASE_URL is empty and this is the
	// compose superuser of OWLETLY_DATABASE_URL)
	database, err := db.Open(ctx, cfg.MigrateURL(), db.Options{Admin: true, AppName: "owletly-cli-purge", Log: log, MaxConns: 2})
	if err != nil {
		return err
	}
	defer database.Close()
	res, err := devprune.Prune(ctx, database, devprune.Options{Env: cfg.Env, Disposable: cfg.Disposable(), OlderThan: *days, DryRun: *dry})
	if err != nil {
		return err
	}
	// the payment simulators drop the deleted workspaces' sessions, subscriptions and connected accounts too: nothing
	// asks about them again, and on a dev stack they are most of <OWLETLY_SIM_STATE_DIR>/payment (BUG-0995)
	simSessions := 0
	if !res.DryRun && cfg.SimStateDir != "" {
		var gone []uuid.UUID
		for _, w := range res.Workspaces {
			if w.Error == "" {
				gone = append(gone, w.ID)
			}
		}
		if simSessions, err = payment.ForgetSimulatorTenants(cfg.SimStateDir, gone, log); err != nil {
			log.Warn("dev prune-e2e: the payment simulators kept the deleted workspaces' sessions (the retention drops them later)", "err", err)
		}
	}
	if *asJSON {
		return printJSON(out, struct {
			devprune.Result
			SimulatorSessions int `json:"simulator_sessions_dropped"`
		}{res, simSessions})
	}
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSLUG\tNAME\tCREATED\tROWS\tERROR")
	for _, w := range res.Workspaces {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n", w.ID, w.Slug, w.Name, w.CreatedAt.Format("2006-01-02 15:04"), w.Rows, dash(w.Error))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	verb := "deleted"
	if res.DryRun {
		verb = "would delete"
	}
	n := res.Deleted
	if res.DryRun {
		n = len(res.Workspaces)
	}
	fmt.Fprintf(out, "dev prune-e2e: %s %d E2E workspace(s) created before %s; %d failed; %d orphan E2E user(s) deleted\n",
		verb, n, res.Cutoff.Format("2006-01-02 15:04"), res.Failed, res.UsersDeleted)
	if simSessions > 0 {
		fmt.Fprintf(out, "dev prune-e2e: dropped their %d payment simulator session(s) from %s\n", simSessions, cfg.SimStateDir)
	}
	if res.Failed > 0 {
		return fmt.Errorf("dev prune-e2e: %d workspace(s) could not be deleted", res.Failed)
	}
	return nil
}
