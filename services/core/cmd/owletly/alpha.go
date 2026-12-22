package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/alpha"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/seed"
)

// The production-readiness commands of the internal alpha (founders' answers of 2026-12-07; kb/runbooks/alpha.md):
// operators (A-13), the console access list (A-14), tester workspaces and the demo shop (A-27), the end of the alpha
// (A-01 option 2) and the runtime database role (BUG-0015). Every write goes through a module's manifest action (the
// same code the ops console runs) and is audited with the CLI as the actor; one-time passwords are printed once and
// never written to the audit log.

// cliActor is the audit actor of CLI writes: the operating-system user who ran the command.
func cliActor() audit.Actor {
	who := strings.TrimSpace(os.Getenv("USER"))
	if who == "" {
		who = "unknown"
	}
	return audit.Actor{Type: audit.ActorSystem, ID: "owletly-cli", Name: "owletly CLI (" + who + ")"}
}

// invoke runs a manifest action as the CLI: input validated, dangerous ones confirmed, audited by the registry with the
// CLI as actor (shown-once values redacted: module.RedactShownOnce).
func invoke(ctx context.Context, a *app.App, key string, tenantID *uuid.UUID, input any) (map[string]any, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	actor := cliActor()
	res, err := a.Registry.Invoke(audit.WithActor(ctx, actor), module.ActionCall{Key: key, TenantID: tenantID, Input: raw, Confirm: true,
		Actor: actor}, a.Deps.Audit)
	if err != nil {
		return nil, problem(err)
	}
	b, _ := json.Marshal(res)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out, nil
}

// problem turns an apperr into a readable CLI error (code, message, field errors).
func problem(err error) error {
	e := apperr.From(err)
	msg := e.Message
	for _, f := range e.Fields {
		msg += fmt.Sprintf("; %s: %s", f.Field, f.Message)
	}
	return fmt.Errorf("%s (%s)", msg, e.Code)
}

func str(m map[string]any, k string) string {
	v, _ := m[k].(string)
	return v
}

// --- owletly admin ----------------------------------------------------------------------------------------------

func cmdAdmin(ctx context.Context, cfg config.Config, log *slog.Logger, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("admin: want create | list | reset-two-step")
	}
	fs := flag.NewFlagSet("admin "+args[0], flag.ContinueOnError)
	email := fs.String("email", "", "the operator's email")
	name := fs.String("name", "", "the operator's name")
	over := fs.Bool("allow-over-limit", false, "create more operators than OWLETLY_OPS_MAX_ADMINS (default 3)")
	reset := fs.Bool("reset-password", false, "give an existing account a new one-time password")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	a, err := newApp(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer a.Close()
	switch args[0] {
	case "create":
		if *email == "" || *name == "" {
			return errors.New("admin create: --email and --name are required")
		}
		res, err := invoke(ctx, a, "identity.create_platform_admin", nil, map[string]any{"email": *email, "name": *name,
			"allow_over_limit": *over, "reset_password": *reset})
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(out, res)
		}
		state := "promoted"
		if res["created"] == true {
			state = "created"
		} else if res["promoted"] != true {
			state = "already an operator"
		}
		fmt.Fprintf(out, "operator %s <%s>: %s (%v operator(s) now)\n", str(res, "name"), str(res, "email"), state, res["operators"])
		switch {
		case str(res, "temporary_password") != "":
			fmt.Fprintf(out, "one-time password (shown once, pass it on privately): %s\n", str(res, "temporary_password"))
		case res["invitation_sent"] == true:
			fmt.Fprintln(out, "the one-time password was sent by the notifications module")
		}
		if res["two_step_required"] == true {
			fmt.Fprintln(out, "next: sign in, choose a new password, then set up two-step login (kb/runbooks/alpha.md §4); ops opens after that")
		}
		return nil
	case "list":
		res, err := invoke(ctx, a, "identity.list_platform_admins", nil, map[string]any{})
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(out, res)
		}
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "EMAIL\tNAME\tTWO-STEP\tDISABLED\tLAST LOGIN")
		ops, _ := res["operators"].([]any)
		for _, o := range ops {
			m, _ := o.(map[string]any)
			last := "-"
			if s := str(m, "last_login_at"); s != "" {
				last = s
			}
			fmt.Fprintf(tw, "%s\t%s\t%v\t%v\t%s\n", str(m, "email"), str(m, "name"), m["two_step_enabled"], m["disabled"], last)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		fmt.Fprintf(out, "%d operator(s); at most %v; two-step login required: %v\n", len(ops), res["max"], res["two_step_required"])
		return nil
	case "reset-two-step":
		if *email == "" {
			return errors.New("admin reset-two-step: --email is required")
		}
		res, err := invoke(ctx, a, "identity.reset_two_step", nil, map[string]any{"email": *email})
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "two-step login of %s was reset: they sign in with their password and set it up again\n", str(res, "email"))
		switch {
		case res["was_enabled"] == false:
			fmt.Fprintln(out, "it was already off, so no security notice was sent")
		case res["notice_sent"] == true:
			fmt.Fprintln(out, "a security notice was emailed to them (with where to report it if they did not ask for this)")
		default:
			fmt.Fprintln(out, "no security notice was emailed: tell them yourself, through a channel you know is theirs")
		}
		return nil
	}
	return fmt.Errorf("admin: unknown subcommand %q (want create | list | reset-two-step)", args[0])
}

// --- owletly allowlist ------------------------------------------------------------------------------------------

func cmdAllowlist(ctx context.Context, cfg config.Config, log *slog.Logger, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("allowlist: want add | remove | list")
	}
	fs := flag.NewFlagSet("allowlist "+args[0], flag.ContinueOnError)
	note := fs.String("note", "", "who they are (shown in ops)")
	asJSON := fs.Bool("json", false, "JSON output")
	emails, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return err
	}
	a, err := newApp(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer a.Close()
	var res map[string]any
	switch args[0] {
	case "add":
		if len(emails) == 0 {
			return errors.New("allowlist add: give one or more emails")
		}
		res, err = invoke(ctx, a, "identity.access_allowlist_add", nil, map[string]any{"emails": emails, "note": *note})
	case "remove":
		if len(emails) == 0 {
			return errors.New("allowlist remove: give one or more emails")
		}
		res, err = invoke(ctx, a, "identity.access_allowlist_remove", nil, map[string]any{"emails": emails})
	case "list":
		res, err = invoke(ctx, a, "identity.access_allowlist_list", nil, map[string]any{})
	default:
		return fmt.Errorf("allowlist: unknown subcommand %q (want add | remove | list)", args[0])
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(out, res)
	}
	switch args[0] {
	case "add":
		fmt.Fprintf(out, "access list: %v new, %d given; the list is %s\n", res["added"], len(emails), onOff(res["enabled"]))
	case "remove":
		fmt.Fprintf(out, "access list: %v removed\n", res["removed"])
	case "list":
		entries, _ := res["entries"].([]any)
		tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "EMAIL\tNOTE\tADDED BY\tADDED")
		for _, e := range entries {
			m, _ := e.(map[string]any)
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", str(m, "email"), dash(str(m, "note")), dash(str(m, "added_by")), str(m, "created_at"))
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		forced := ""
		if res["forced_by_alpha"] == true {
			forced = " (forced by OWLETLY_ALPHA=1)"
		}
		fmt.Fprintf(out, "%d email(s); the list is %s%s\n", len(entries), onOff(res["enabled"]), forced)
	}
	return nil
}

func onOff(v any) string {
	if v == true {
		return "ON: only these emails and operators sign in to the console"
	}
	return "off: anyone with an account signs in"
}

// --- owletly workspace ------------------------------------------------------------------------------------------

func cmdWorkspace(ctx context.Context, cfg config.Config, log *slog.Logger, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("workspace: want create | add-member")
	}
	fs := flag.NewFlagSet("workspace "+args[0], flag.ContinueOnError)
	name := fs.String("name", "", "workspace (business) name, or the person's name for add-member")
	slug := fs.String("slug", "", "workspace slug (lowercase, digits, dashes)")
	ownerEmail := fs.String("owner-email", "", "the owner's email")
	ownerName := fs.String("owner-name", "", "the owner's name")
	profile := fs.String("profile", "shop", "team (every module) | shop (the main flow, connect and owlEDU)")
	country := fs.String("country", "BD", "ISO country of the workspace")
	note := fs.String("note", "", "a note for ops (who the tester is)")
	workspace := fs.String("workspace", "", "add-member: the workspace slug")
	email := fs.String("email", "", "add-member: the person's email")
	role := fs.String("role", "admin", "add-member: owner | admin | accountant | sales | warehouse | marketer | viewer")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	a, err := newApp(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer a.Close()
	switch args[0] {
	case "create":
		res, err := invoke(ctx, a, "ops.create_tester_workspace", nil, map[string]any{"name": *name, "slug": *slug,
			"owner_email": *ownerEmail, "owner_name": *ownerName, "profile": *profile, "country": strings.ToUpper(*country), "note": *note})
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(out, res)
		}
		t, _ := res["tenant"].(map[string]any)
		fmt.Fprintf(out, "workspace %q (%s) created: profile %s, plan %s (applied: %v)\n", str(t, "name"), str(t, "slug"), str(res, "profile"),
			str(res, "plan"), res["plan_applied"])
		if o, ok := res["owner"].(map[string]any); ok {
			fmt.Fprintf(out, "owner %s <%s>, on the access list: %v\n", str(o, "name"), str(o, "email"), res["allowlisted"])
			if p := str(o, "temporary_password"); p != "" {
				fmt.Fprintf(out, "one-time password (shown once, pass it on privately): %s\n", p)
			} else if o["invitation_sent"] == true {
				fmt.Fprintf(out, "the one-time password was emailed to %s (the notifications module)\n", str(o, "email"))
			} else if o["created"] != true {
				fmt.Fprintln(out, "the owner already had an account: they sign in with their own password")
			}
		}
		return nil
	case "add-member":
		if *workspace == "" {
			return errors.New("workspace add-member: --workspace is required")
		}
		t, err := a.Deps.Platform.Tenancy.TenantBySlug(ctx, *workspace)
		if err != nil {
			return problem(err)
		}
		res, err := invoke(ctx, a, "ops.add_workspace_member", &t.ID, map[string]any{"email": *email, "name": *name, "role": *role})
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(out, res)
		}
		fmt.Fprintf(out, "%s added to %s as %s (on the access list: %v)\n", str(res, "email"), t.Slug, str(res, "role"), res["allowlisted"] == true)
		if p := str(res, "temporary_password"); p != "" {
			fmt.Fprintf(out, "one-time password (shown once, pass it on privately): %s\n", p)
		} else if res["invitation_sent"] == true {
			fmt.Fprintf(out, "the one-time password was emailed to %s (the notifications module)\n", str(res, "email"))
		}
		return nil
	}
	return fmt.Errorf("workspace: unknown subcommand %q (want create | add-member)", args[0])
}

// --- owletly alpha ----------------------------------------------------------------------------------------------

func cmdAlpha(ctx context.Context, cfg config.Config, log *slog.Logger, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("alpha: want status | demo-shop | flag | graduate")
	}
	fs := flag.NewFlagSet("alpha "+args[0], flag.ContinueOnError)
	confirm := fs.Bool("confirm", false, "graduate: delete (without it: a dry run)")
	unflagged := fs.Bool("include-unflagged", false, "graduate: purge workspaces that are not flagged as alpha ones too")
	simDir := fs.String("sim-state-dir", os.Getenv("OWLETLY_SIM_STATE_DIR"), "graduate: the alpha's commerce simulator state directory to delete")
	var members multiFlag
	fs.Var(&members, "member", "demo-shop: email:name[:role] of a tester to add to the demo shop (repeatable; role admin by default)")
	asJSON := fs.Bool("json", false, "JSON output")
	positional, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return err
	}
	a, err := newApp(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer a.Close()
	switch args[0] {
	case "status", "graduate":
		_, roleErr := a.DB.CheckRuntimeRole(ctx)
		gates := append(alpha.PlatformGates(cfg, roleErr), alpha.ModuleGates(ctx, a.Registry)...)
		gates = append(gates, alpha.BrainGate(ctx, cfg.BrainURL, a.Deps.Integr.Brain())) // D-746, review 2026-12-08
		alpha.SortGates(gates)
		o := alpha.Options{SimStateDir: *simDir, IncludeUnflagged: *unflagged, Confirm: args[0] == "graduate" && *confirm}
		if o.Confirm {
			// the purge runs as the OWNER (OWLETLY_MIGRATE_DATABASE_URL): books' posted ledger and issued invoices are
			// immutable for the runtime role (review 2026-12-08); Graduate checks it before deleting anything
			owner, err := db.Open(ctx, cfg.MigrateURL(), db.Options{Admin: true, AppName: "owletly-cli-purge", Log: log, MaxConns: 2})
			if err != nil {
				return fmt.Errorf("alpha graduate --confirm: the owner connection (OWLETLY_MIGRATE_DATABASE_URL): %w", err)
			}
			defer owner.Close()
			o.PurgeDB = owner
		}
		rep, gerr := alpha.Graduate(ctx, a.Deps, gates, o)
		if *asJSON {
			if err := printJSON(out, rep); err != nil {
				return err
			}
		} else {
			printReport(out, cfg, rep)
		}
		if args[0] == "status" {
			return nil // a report, never an error
		}
		return gerr
	case "demo-shop":
		res, err := seed.RunAlphaDemo(ctx, a.Deps)
		if err != nil {
			return err
		}
		if a.Deps.Platform.Relay.Mode() != "nats" {
			if _, err := a.Deps.Platform.Relay.Drain(ctx); err != nil {
				log.Warn("alpha demo-shop: draining outbox", "err", err)
			}
		}
		tid := res.TenantID
		if _, err := invoke(ctx, a, "billing.set_plan", &tid, map[string]any{"plan_code": "alpha", "reason": "alpha demo shop"}); err != nil {
			log.Warn("alpha demo-shop: the alpha plan was not applied", "err", err)
		}
		fmt.Fprintf(out, "demo shop %q (%s): %s; seeders: %s\n", seed.DemoTenantName, tid, map[bool]string{true: "created", false: "updated"}[res.TenantCreated],
			strings.Join(res.Seeded, ", "))
		for _, m := range members {
			parts := strings.SplitN(m, ":", 3)
			if len(parts) < 2 {
				return fmt.Errorf("alpha demo-shop: --member %q: want email:name[:role]", m)
			}
			role := "admin"
			if len(parts) == 3 {
				role = parts[2]
			}
			r, err := invoke(ctx, a, "ops.add_workspace_member", &tid, map[string]any{"email": parts[0], "name": parts[1], "role": role})
			if err != nil {
				if strings.Contains(err.Error(), "already_member") {
					fmt.Fprintf(out, "  %s is already a member\n", parts[0])
					continue
				}
				return err
			}
			fmt.Fprintf(out, "  %s joined as %s", str(r, "email"), role)
			if p := str(r, "temporary_password"); p != "" {
				fmt.Fprintf(out, "; one-time password (shown once): %s", p)
			} else if r["invitation_sent"] == true {
				fmt.Fprint(out, "; the one-time password was emailed")
			}
			fmt.Fprintln(out)
		}
		fmt.Fprintln(out, "the demo staff accounts (…@dhakathreads.test) have random passwords nobody knows; testers use their own accounts")
		return nil
	case "flag":
		if len(positional) == 0 {
			return errors.New("alpha flag: give one or more workspace slugs")
		}
		done, err := alpha.Flag(ctx, a.Deps, positional)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "flagged as alpha (purged by graduation): %s\n", strings.Join(done, ", "))
		return nil
	}
	return fmt.Errorf("alpha: unknown subcommand %q (want status | demo-shop | flag | graduate)", args[0])
}

// parseInterspersed parses flags placed before, between or after positional arguments (`allowlist add a@b --note x`)
// and returns the positional ones.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return pos, nil
		}
		pos, args = append(pos, rest[0]), rest[1:]
	}
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func printReport(out io.Writer, cfg config.Config, rep alpha.Report) {
	mode := "simulator"
	if !cfg.Simulated() {
		mode = "live"
	}
	fmt.Fprintf(out, "configuration: OWLETLY_ENV=%s, integrations %s, OWLETLY_ALPHA=%v\n\nlive gates:\n", cfg.Env, mode, cfg.Alpha)
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	for _, g := range rep.Gates {
		st := "ok"
		switch {
		case !g.OK && g.Blocking:
			st = "BLOCKS"
		case !g.OK:
			st = "warn"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", st, g.Key, g.Title, g.Detail)
	}
	_ = tw.Flush()
	fmt.Fprintf(out, "\nalpha workspaces to purge: %d\n", len(rep.Workspaces))
	for _, w := range rep.Workspaces {
		line := fmt.Sprintf("  %s  %s (plan %s)", w.Slug, w.Name, w.Plan)
		if w.Rows > 0 {
			line += fmt.Sprintf(": %d rows deleted", w.Rows)
		}
		if w.Error != "" {
			line += ": ERROR " + w.Error
		}
		fmt.Fprintln(out, line)
	}
	if len(rep.Unflagged) > 0 {
		fmt.Fprintf(out, "workspaces NOT flagged as alpha (refuse graduation): %d\n", len(rep.Unflagged))
		for _, w := range rep.Unflagged {
			fmt.Fprintf(out, "  %s  %s (plan %s)\n", w.Slug, w.Name, w.Plan)
		}
	}
	fmt.Fprintln(out, "platform-wide simulator data:")
	for mod, counts := range rep.Platform {
		for k, v := range counts {
			fmt.Fprintf(out, "  %s.%s: %d\n", mod, k, v)
		}
	}
	fmt.Fprintf(out, "database epoch (ADR-0026): %s\n", rep.Epoch)
	if rep.SimState.Dir != "" {
		fmt.Fprintf(out, "simulator state: %s (%d files, removed: %v)\n", rep.SimState.Dir, rep.SimState.Files, rep.SimState.Removed)
		if rep.SimState.Error != "" {
			fmt.Fprintf(out, "WARNING: the simulator state was not fully removed (%s): delete what is left in %s by hand "+
				"(graduation itself is complete)\n", rep.SimState.Error, rep.SimState.Dir)
		}
	}
	switch {
	case rep.Blocked:
		fmt.Fprintln(out, "\nREFUSED:")
		for _, r := range rep.Reasons {
			fmt.Fprintln(out, "  - "+r)
		}
	case rep.Purged:
		fmt.Fprintln(out, "\ngraduated: the alpha's data is gone; start owletly-core with this live configuration")
	case rep.DryRun:
		fmt.Fprintln(out, "\ndry run: nothing was deleted (run `owletly alpha graduate --confirm`)")
	}
}

// --- owletly db -------------------------------------------------------------------------------------------------

func cmdDB(ctx context.Context, cfg config.Config, log *slog.Logger, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("db: want check-role | create-runtime-role")
	}
	fs := flag.NewFlagSet("db "+args[0], flag.ContinueOnError)
	role := fs.String("role", db.RuntimeLoginRole, "create-runtime-role: the LOGIN role to create")
	pwFile := fs.String("password-file", "", "create-runtime-role: read the password from this file, or write a generated one to it (mode 0600, keep it OUTSIDE the repository)")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "check-role":
		d, err := db.Open(ctx, cfg.DatabaseURL, db.Options{AppName: "owletly-cli", Log: log, MaxConns: 1})
		if err != nil {
			return err
		}
		defer d.Close()
		rep, cerr := d.CheckRuntimeRole(ctx)
		if *asJSON {
			if err := printJSON(out, rep); err != nil {
				return err
			}
		} else if cerr == nil {
			fmt.Fprintf(out, "runtime role OK: logs in as %q, runs as %q\n", rep.SessionUser, rep.CurrentUser)
		}
		return cerr
	case "create-runtime-role":
		if *pwFile == "" {
			return errors.New("db create-runtime-role: --password-file is required (the password is never printed)")
		}
		pw, generated, err := readOrCreatePassword(*pwFile)
		if err != nil {
			return err
		}
		conn, err := pgx.Connect(ctx, cfg.MigrateURL())
		if err != nil {
			return fmt.Errorf("db create-runtime-role: connect with the owner URL (OWLETLY_MIGRATE_DATABASE_URL): %w", err)
		}
		defer conn.Close(ctx)
		var dbname string
		if err := conn.QueryRow(ctx, `SELECT current_database()`).Scan(&dbname); err != nil {
			return err
		}
		for _, stmt := range db.CreateRuntimeLoginRoleSQL(*role, dbname) {
			if _, err := conn.Exec(ctx, stmt); err != nil {
				return fmt.Errorf("db create-runtime-role: %w", err)
			}
		}
		if err := db.SetRolePassword(ctx, conn, *role, pw); err != nil {
			return fmt.Errorf("db create-runtime-role: set password: %w", err)
		}
		src := "read from"
		if generated {
			src = "generated into"
		}
		u, _ := url.Parse(cfg.MigrateURL())
		host := ""
		if u != nil {
			host = u.Host
		}
		fmt.Fprintf(out, "role %s ready (password %s %s)\nset OWLETLY_DATABASE_URL=postgres://%s:<password>@%s/%s?sslmode=require, then run `owletly db check-role`\n",
			*role, src, *pwFile, *role, host, dbname)
		return nil
	}
	return fmt.Errorf("db: unknown subcommand %q (want check-role | create-runtime-role)", args[0])
}

func readOrCreatePassword(path string) (string, bool, error) {
	if b, err := os.ReadFile(path); err == nil {
		pw := strings.TrimSpace(string(b))
		if len(pw) < 24 {
			return "", false, fmt.Errorf("db create-runtime-role: the password in %s is shorter than 24 characters", path)
		}
		return pw, false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", false, err
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", false, err
	}
	pw := base64.RawURLEncoding.EncodeToString(b)
	if err := os.WriteFile(path, []byte(pw+"\n"), 0o600); err != nil {
		return "", false, err
	}
	return pw, true, nil
}
