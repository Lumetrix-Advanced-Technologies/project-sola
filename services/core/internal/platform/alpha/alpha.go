// Package alpha runs the end of the internal alpha on the production system (founders' A-01 option 2, 2026-12-07:
// "run it on the future production system and switch to live later"; kb/runbooks/alpha.md).
//
// During the alpha the system runs OWLETLY_ENV=prod with the integration simulators (OWLETLY_INTEGRATIONS_MODE=simulator,
// acknowledged by OWLETLY_ALPHA=1): no real money, no real platforms, made-up data (A-09). Before the same system goes
// live, `owletly alpha graduate` removes everything the alpha produced:
//
//   - every alpha workspace — flagged metadata.alpha=true (every workspace created while OWLETLY_ALPHA=1 is, and so is
//     the demo shop), or on the alpha / demo plan — with every row in every schema (its TEST orders, TEST payouts,
//     TEST payment links and sessions, simulated channel connections, invoices on the simulator rail …);
//   - the platform-wide simulator-only rows modules report through module.AlphaPurger (accounts left without a
//     workspace and the access list, invoice number sequences, the shared fraud network built from made-up phones …);
//   - the commerce simulator's state directory's contents (OWLETLY_SIM_STATE_DIR of the alpha; the directory itself
//     is a volume's mount point and stays).
//
// The workspace purge runs on the OWNER connection (Options.PurgeDB, OWLETLY_MIGRATE_DATABASE_URL): books' posted
// journal lines and issued invoices are immutable for the runtime role and deletable only inside a marked
// whole-workspace purge (books migration 0042, review 2026-12-08). The procedure of record for the live epoch is
// still ADR-0026's fresh data plane (deploy.md §9, D-1070); this in-place purge serves disposable copies.
//
// Operators, platform settings, the owlEDU academy, the audit log and incidents stay. A completed purge also flips the
// database's epoch marker to live (epoch.go, ADR-0026 §1), so owletly-core may start in live mode on that database, and
// brings the modules' platform-wide state into the live epoch (module.LiveEpochStarter: shield switches
// shield.network_sharing off unless the shopper notice the pages show is recorded, D-1686) — as the first migrate of a
// fresh data plane does.
//
// It refuses (nothing is deleted) unless every blocking live gate passes — the platform's (live mode, no alpha
// acknowledgement, a safe database role, owletly-brain without AI backends that may train on prompts) and each module's (module.LiveGater: operators' two-step login, billing's
// live mode and collection credentials …) — and unless every workspace is an alpha one (or IncludeUnflagged says to
// purge the others too). Without Confirm it only reports what it would do (dry run).
package alpha

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/devprune"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Options of an inspection or a graduation.
type Options struct {
	// SimStateDir is the alpha's simulator state directory to empty (commerce and payment simulators; "" = none).
	SimStateDir string
	// IncludeUnflagged purges workspaces that are not flagged as alpha ones too (they were still created on the
	// simulator); without it their presence refuses graduation.
	IncludeUnflagged bool
	// Confirm deletes; without it nothing changes (dry run).
	Confirm bool
	// PurgeDB is the owner connection the workspace purge runs on (db.Options{Admin: true} on
	// OWLETLY_MIGRATE_DATABASE_URL). nil = d.DB, which Confirm refuses before deleting anything unless it can act as
	// the owner of every workspace table (devprune.CheckOwner).
	PurgeDB *db.DB
}

// Workspace is one workspace graduation looked at.
type Workspace struct {
	ID        uuid.UUID `json:"id"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	Plan      string    `json:"plan"`
	CreatedAt time.Time `json:"created_at"`
	Flagged   bool      `json:"flagged"`
	Rows      int64     `json:"rows_deleted,omitempty"`
	Error     string    `json:"error,omitempty"`
}

// Report is what graduation found (and, confirmed, did).
type Report struct {
	DryRun     bool                        `json:"dry_run"`
	Gates      []module.LiveGate           `json:"gates"`
	Workspaces []Workspace                 `json:"workspaces"` // to purge
	Unflagged  []Workspace                 `json:"unflagged"`  // not flagged: refuse unless IncludeUnflagged
	Platform   map[string]map[string]int64 `json:"platform"`   // module → kind → rows (module.AlphaPurger)
	SimState   SimState                    `json:"sim_state"`
	Epoch      *Epoch                      `json:"epoch,omitempty"` // the database's epoch marker (ADR-0026 §1; nil: none yet)
	Blocked    bool                        `json:"blocked"`
	Reasons    []string                    `json:"reasons,omitempty"`
	// LiveEpoch is what the modules changed as the database entered the live epoch (module.LiveEpochStarter; a
	// confirmed graduation only): module → kind → count, e.g. shield.network_sharing switched off (D-1686).
	LiveEpoch map[string]map[string]int64 `json:"live_epoch,omitempty"`
	Purged    bool                        `json:"purged"`
	Failed    int                         `json:"failed"`
}

// SimState describes the simulator state directory.
type SimState struct {
	Dir     string `json:"dir,omitempty"`
	Files   int    `json:"files"`
	Removed bool   `json:"removed"`
	// Error is why its contents were not (all) removed; graduation is complete regardless (the marker is written
	// first) and the operator deletes what is left by hand.
	Error string `json:"error,omitempty"`
}

// ErrBlocked refuses a graduation (see Report.Reasons).
var ErrBlocked = errors.New("alpha graduate: refused")

// PlatformGates are the platform's own live gates for cfg, plus the database role check result (roleErr nil = safe).
func PlatformGates(cfg config.Config, roleErr error) []module.LiveGate {
	g := []module.LiveGate{
		{Key: "env.prod", Module: "platform", Title: "OWLETLY_ENV=prod", OK: cfg.IsProd(), Blocking: true,
			Detail: "graduate with the production configuration the live system will start with"},
		{Key: "env.live_mode", Module: "platform", Title: "OWLETLY_INTEGRATIONS_MODE=live", OK: cfg.IntegrationsMode == config.ModeLive, Blocking: true,
			Detail: "live adapters instead of the simulators (live payment rails and platforms still open one by one behind their own gates)"},
		{Key: "env.alpha_unset", Module: "platform", Title: "OWLETLY_ALPHA unset", OK: !cfg.Alpha, Blocking: true,
			Detail: "the alpha acknowledgement is removed (it also lifts the forced console access list)"},
		{Key: "env.operator_mfa", Module: "platform", Title: "OWLETLY_OPERATOR_MFA=required", OK: cfg.OperatorMFARequiredNow(), Blocking: true,
			Detail: "operators reach ops only after two-step login"},
	}
	role := module.LiveGate{Key: "db.runtime_role", Module: "platform", Title: "Runtime database role (BUG-0015)", OK: roleErr == nil, Blocking: true}
	if roleErr != nil {
		role.Detail = roleErr.Error()
	} else {
		role.Detail = "the runtime pool logs in as a dedicated non-owner role"
	}
	return append(g, role)
}

// BrainGate is the live gate on owletly-brain's AI data policy (review 2026-12-08; D-746, WhatsApp Business terms,
// privacy policy §6.2-§6.3). Live mode sends real shoppers' Messenger, Instagram and WhatsApp messages to brain, so
// graduation refuses while brain still lets in an AI backend whose terms let it train on prompts — the alpha-only
// OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN left on, or a free tier configured — or cannot say (unreachable, or older than
// its data-policy report). Brain also skips such backends for every request a live core marks (brain.WithLiveData);
// this gate makes the configuration itself clean before launch. brainURL "" (no brain: core's heuristics) passes.
func BrainGate(ctx context.Context, brainURL string, c brain.Client) module.LiveGate {
	g := module.LiveGate{Key: "brain.no_training_backends", Module: "platform", Blocking: true,
		Title: "AI: no backend that may train on prompts (OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN off)"}
	if strings.TrimSpace(brainURL) == "" {
		g.OK, g.Detail = true, "no owletly-brain configured: replies use owletly-core's heuristics, no AI backend"
		return g
	}
	rep, ok := c.(brain.DataPolicyReporter)
	if !ok {
		g.Detail = "the brain client cannot report owletly-brain's data policy"
		return g
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	dp, err := rep.DataPolicy(ctx)
	switch {
	case err != nil:
		g.Detail = "owletly-brain's data policy could not be read (GET /v1/info): " + err.Error()
	case dp.AllowMayTrain || len(dp.MayTrainBackends) > 0:
		names := "none configured"
		if len(dp.MayTrainBackends) > 0 {
			names = strings.Join(dp.MayTrainBackends, ", ")
		}
		g.Detail = fmt.Sprintf("owletly-brain allows backends that may train on prompts (OWLETLY_BRAIN_LLM_ALLOW_MAY_TRAIN=%v; "+
			"such backends: %s): remove the switch from .env.brain and use paid no-training tiers or the self-hosted model "+
			"(kb/runbooks/ai-models.md), then restart brain", dp.AllowMayTrain, names)
	default:
		g.OK, g.Detail = true, "owletly-brain uses no backend that may train on prompts"
	}
	return g
}

// ModuleGates collects every module's live gates (module.LiveGater), in registry order.
func ModuleGates(ctx context.Context, reg *module.Registry) []module.LiveGate {
	var out []module.LiveGate
	for _, m := range reg.Modules() {
		if lg, ok := m.(module.LiveGater); ok {
			for _, g := range lg.LiveGates(ctx) {
				if g.Module == "" {
					g.Module = m.Manifest().ID
				}
				out = append(out, g)
			}
		}
	}
	return out
}

// Graduate inspects and (Confirm) purges. d must be the live configuration's deps (cmd/owletly builds them).
func Graduate(ctx context.Context, d *module.Deps, gates []module.LiveGate, o Options) (Report, error) {
	rep := Report{DryRun: !o.Confirm, Gates: gates, Workspaces: []Workspace{}, Unflagged: []Workspace{}, Platform: map[string]map[string]int64{}}
	for _, g := range gates {
		if g.Blocking && !g.OK {
			rep.Reasons = append(rep.Reasons, fmt.Sprintf("live gate %s (%s) is not met: %s", g.Key, g.Title, g.Detail))
		}
	}
	// graduation runs once (review 2026-12-07): after launch every platform gate passes, so a second run would empty
	// the live fraud network and the access list, delete accounts left without a workspace and, with
	// --include-unflagged, every real workspace. The marker is written only by a completed graduation.
	done, err := graduatedAt(ctx, d)
	if err != nil {
		return rep, err
	}
	once := module.LiveGate{Key: "platform.not_graduated", Module: "platform", Title: "Graduation has not run yet", OK: done == nil, Blocking: true,
		Detail: "graduation runs once, before launch"}
	if done != nil {
		once.Detail = "the alpha graduated on " + done.UTC().Format(time.RFC3339) + "; graduation runs once: run again it would purge live data"
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("live gate %s (%s) is not met: %s", once.Key, once.Title, once.Detail))
	}
	// the database's epoch (ADR-0026 §1): reported, and the live epoch is what a completed purge writes (markGraduated)
	epoch, eerr := ReadEpoch(ctx, d.DB)
	rep.Epoch = epoch
	eg := EpochGate(d.Config, epoch, eerr)
	if eg.Blocking && !eg.OK {
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("live gate %s (%s) is not met: %s", eg.Key, eg.Title, eg.Detail))
	}
	rep.Gates = append(append([]module.LiveGate{}, gates...), once, eg)
	all, err := listWorkspaces(ctx, d)
	if err != nil {
		return rep, err
	}
	for _, w := range all {
		if w.Flagged || o.IncludeUnflagged {
			rep.Workspaces = append(rep.Workspaces, w)
		} else {
			rep.Unflagged = append(rep.Unflagged, w)
		}
	}
	if len(rep.Unflagged) > 0 {
		slugs := make([]string, 0, len(rep.Unflagged))
		for _, w := range rep.Unflagged {
			slugs = append(slugs, w.Slug)
		}
		rep.Reasons = append(rep.Reasons, fmt.Sprintf("%d workspace(s) are not flagged as alpha ones (%s): they were created on the simulator too; "+
			"flag them (`owletly alpha flag <slug>`) or pass --include-unflagged", len(rep.Unflagged), strings.Join(slugs, ", ")))
	}
	rep.SimState = inspectSimState(o.SimStateDir)
	purgers := purgersOf(d.Platform.Registry)
	// what the modules would purge (dry run first, also before a confirmed run: the report shows it)
	for _, p := range purgers {
		counts, err := p.purger.PurgeAlpha(ctx, true)
		if err != nil {
			return rep, fmt.Errorf("alpha graduate: %s: %w", p.id, err)
		}
		rep.Platform[p.id] = counts
	}
	rep.Blocked = len(rep.Reasons) > 0
	if rep.Blocked {
		return rep, fmt.Errorf("%w: %s", ErrBlocked, strings.Join(rep.Reasons, "; "))
	}
	if !o.Confirm {
		return rep, nil
	}
	purgeDB := o.PurgeDB
	if purgeDB == nil {
		purgeDB = d.DB
	}
	if err := devprune.CheckOwner(ctx, purgeDB); err != nil { // before anything is deleted
		return rep, fmt.Errorf("alpha graduate --confirm: %w", err)
	}
	for i, w := range rep.Workspaces {
		n, err := devprune.DeleteWorkspace(ctx, purgeDB, w.ID)
		rep.Workspaces[i].Rows = n
		if err != nil {
			rep.Workspaces[i].Error = err.Error()
			rep.Failed++
		}
	}
	if rep.Failed > 0 {
		return rep, fmt.Errorf("alpha graduate: %d workspace(s) could not be deleted; nothing platform-wide was purged, run it again", rep.Failed)
	}
	d.Platform.Tenancy.Invalidate()
	for _, p := range purgers {
		counts, err := p.purger.PurgeAlpha(ctx, false)
		if err != nil {
			return rep, fmt.Errorf("alpha graduate: %s: %w", p.id, err)
		}
		rep.Platform[p.id] = counts
	}
	rep.Purged = true
	// the run-once marker before any best-effort file cleanup (review 2026-12-08): a file system error must never leave
	// a completed purge without it — a re-run after launch would purge live data. The same transaction flips the epoch
	// marker to live (ADR-0026 §1): the alpha's data is gone, and owletly-core may now start in live mode here
	if err := markGraduated(ctx, d, &rep); err != nil {
		return rep, fmt.Errorf("alpha graduate: the alpha's data is gone but the run-once marker was not written: %w", err)
	}
	if rep.Epoch, err = ReadEpoch(ctx, d.DB); err != nil {
		return rep, err
	}
	if rep.SimState.Dir != "" {
		if err := clearDir(rep.SimState.Dir); err != nil {
			rep.SimState.Error = err.Error()
			if d.Log != nil {
				d.Log.Warn("alpha graduate: the simulator state was not fully removed; delete what is left by hand",
					"dir", rep.SimState.Dir, "err", err)
			}
		} else {
			rep.SimState.Removed = true
		}
	}
	return rep, nil
}

// clearDir removes everything inside dir but not dir itself: in the stack it is the sim_state volume's mount point,
// whose parent is root-owned on a read-only root file system (review 2026-12-08: removing the directory itself failed
// with permission denied after every row was already purged). A missing dir is already clear.
func clearDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// graduationMarker is the platform.module_settings row (global scope) a completed graduation writes. No module has
// this id, so the ops settings screens never show or reset it.
const graduationMarker = "platform.alpha_graduation"

// graduatedAt answers when the alpha graduated (nil: never).
func graduatedAt(ctx context.Context, d *module.Deps) (*time.Time, error) {
	var at *time.Time
	err := d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT (data->>'graduated_at')::timestamptz FROM platform.module_settings
			WHERE module_id = $1 AND tenant_id IS NULL`, graduationMarker).Scan(&at)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("alpha graduate: read the run-once marker: %w", err)
	}
	return at, nil
}

// markGraduated writes the run-once marker, flips the epoch marker to live (ADR-0026 §1), runs the modules' live-epoch
// starters (StartLiveEpoch; rep.LiveEpoch) and audits the graduation (platform.audit_log is append-only), in one
// transaction.
func markGraduated(ctx context.Context, d *module.Deps, rep *Report) error {
	now := d.Clock.Now().UTC()
	slugs := make([]string, 0, len(rep.Workspaces))
	for _, w := range rep.Workspaces {
		slugs = append(slugs, w.Slug)
	}
	err := d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data, updated_by, updated_at)
			VALUES ($1, NULL, jsonb_build_object('graduated_at', $2::timestamptz), 'owletly alpha graduate', $2)
			ON CONFLICT ON CONSTRAINT module_settings_scope_uq DO NOTHING`, graduationMarker, now); err != nil {
			return err
		}
		if err := markLiveEpoch(ctx, tx, now, d.Config.Version); err != nil {
			return err
		}
		// the modules' platform-wide state enters the live epoch with the marker (shield: network sharing off unless the
		// shopper notice is recorded, D-1686)
		live, err := StartLiveEpoch(ctx, d.Platform.Registry.Modules(), tx)
		if err != nil {
			return err
		}
		rep.LiveEpoch = live
		return d.Audit.Record(ctx, tx, audit.Entry{Actor: audit.System("alpha.graduate"), Action: "platform.alpha.graduated",
			Resource: "platform", ResourceID: graduationMarker, After: map[string]any{"workspaces": slugs, "platform": rep.Platform,
				"sim_state_dir": rep.SimState.Dir, "sim_state_files": rep.SimState.Files, "epoch": EpochLive, "live_epoch": live}})
	})
	if err == nil && d.Flags != nil {
		d.Flags.Invalidate() // a module may have changed a flag (cachesync tells the other processes)
	}
	return err
}

type namedPurger struct {
	id     string
	purger module.AlphaPurger
}

func purgersOf(reg *module.Registry) []namedPurger {
	var out []namedPurger
	for _, m := range reg.Modules() {
		if p, ok := m.(module.AlphaPurger); ok {
			out = append(out, namedPurger{id: m.Manifest().ID, purger: p})
		}
	}
	return out
}

// Flagged reports whether a tenant row is an alpha workspace: metadata.alpha, or the alpha / demo plan.
const flaggedSQL = `(coalesce(t.metadata->>'alpha', '') = 'true' OR t.plan IN ('alpha', 'demo'))`

func listWorkspaces(ctx context.Context, d *module.Deps) ([]Workspace, error) {
	var out []Workspace
	err := d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT t.id, t.slug::text, t.name, t.plan, t.created_at, `+flaggedSQL+`
			FROM platform.tenants t ORDER BY t.created_at, t.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var w Workspace
			if err := rows.Scan(&w.ID, &w.Slug, &w.Name, &w.Plan, &w.CreatedAt, &w.Flagged); err != nil {
				return err
			}
			out = append(out, w)
		}
		return rows.Err()
	})
	return out, err
}

// Flag marks workspaces (by slug) as alpha ones, so graduation purges them.
func Flag(ctx context.Context, d *module.Deps, slugs []string) ([]string, error) {
	var done []string
	err := d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		for _, s := range slugs {
			s = strings.ToLower(strings.TrimSpace(s))
			tag, err := tx.Exec(ctx, `UPDATE platform.tenants SET metadata = coalesce(metadata, '{}'::jsonb) || '{"alpha": true}'::jsonb,
				updated_at = now() WHERE slug = $1`, s)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return fmt.Errorf("alpha flag: no workspace %q", s)
			}
			done = append(done, s)
		}
		return nil
	})
	if err == nil {
		d.Platform.Tenancy.Invalidate()
	}
	return done, err
}

func inspectSimState(dir string) SimState {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return SimState{}
	}
	st := SimState{Dir: filepath.Clean(dir)}
	_ = filepath.WalkDir(st.Dir, func(_ string, de os.DirEntry, err error) error {
		if err == nil && !de.IsDir() {
			st.Files++
		}
		return nil
	})
	return st
}

// SortGates orders gates: failing blocking ones first, then by module and key (stable output for the CLI).
func SortGates(g []module.LiveGate) {
	sort.SliceStable(g, func(i, j int) bool {
		bi, bj := g[i].Blocking && !g[i].OK, g[j].Blocking && !g[j].OK
		if bi != bj {
			return bi
		}
		if g[i].Module != g[j].Module {
			return g[i].Module < g[j].Module
		}
		return g[i].Key < g[j].Key
	})
}
