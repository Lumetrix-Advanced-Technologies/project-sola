package alpha_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/billing"
	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/alpha"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/devprune"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func invoke(t *testing.T, env *testkit.Env, key string, tenant *uuid.UUID, input any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(input)
	res, err := env.Deps.Platform.Registry.Invoke(context.Background(), module.ActionCall{Key: key, TenantID: tenant, Input: raw, Confirm: true,
		Actor: audit.System("test")}, nil)
	if err != nil {
		t.Fatalf("%s: %v", key, err)
	}
	b, _ := json.Marshal(res)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func count(t *testing.T, env *testkit.Env, q string, args ...any) int {
	t.Helper()
	var n int
	if err := env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error { return tx.QueryRow(context.Background(), q, args...).Scan(&n) }); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

// liveStarter is a module.LiveEpochStarter that counts its runs and writes nothing.
type liveStarter struct{ runs int }

func (*liveStarter) Manifest() module.Manifest {
	return module.Manifest{ID: "livetest", Product: "platform", Name: "live epoch test", Version: "0.1.0", Tier: module.TierPlatform}
}
func (*liveStarter) Migrations() fs.FS                        { return nil }
func (*liveStarter) Init(context.Context, *module.Deps) error { return nil }
func (l *liveStarter) StartLiveEpoch(ctx context.Context, tx pgx.Tx) (map[string]int64, error) {
	var one int
	if err := tx.QueryRow(ctx, `SELECT 1`).Scan(&one); err != nil {
		return nil, err
	}
	l.runs++
	return map[string]int64{"changed": 1}, nil
}

func okGates() []module.LiveGate {
	return []module.LiveGate{{Key: "test.ok", Module: "platform", Title: "every gate passes", OK: true, Blocking: true}}
}

// A-27: a tester workspace is flagged as an alpha one, on the free admin-only alpha plan, with its owner on the access
// list and a one-time password shown once; the shop profile enables the main flow, connect and owlEDU only.
// A-01 option 2: `owletly alpha graduate` refuses until every live gate passes and every workspace is an alpha one,
// is a dry run without --confirm, and then deletes the alpha's workspaces, the testers' accounts, the access list,
// the invoice series and the simulator state — operators stay.
func TestTesterWorkspacesAndGraduation(t *testing.T) {
	ctx := context.Background()
	// books too: a tester's workspace holds posted journal lines and issued invoices, immutable by trigger for the
	// runtime role (review 2026-12-08: graduation stopped on BK002 for every workspace that ever posted)
	starter := &liveStarter{}
	env := testkit.NewWith(t, []module.Module{identity.New(), ops.New(), billing.New(), books.New(), starter},
		[]testkit.Option{testkit.WithConfig(func(c *config.Config) { c.Alpha = true })})
	if _, err := seed.Run(ctx, env.Deps); err != nil { // the dev seed: ops@owletly.local and the demo tenant (plan demo)
		t.Fatal(err)
	}
	// the alpha's database carries the simulator epoch its first migrate wrote (ADR-0026 §1); the testkit's plain
	// runner writes none, so this stands in for `owletly migrate up`
	ownerDB, err := db.Open(ctx, testkit.URL(env.DB), db.Options{Admin: true, MaxConns: 2, AppName: "alpha-test-owner"})
	if err != nil {
		t.Fatal(err)
	}
	defer ownerDB.Close()
	if e, err := alpha.WriteEpoch(ctx, ownerDB.Pool(), env.Deps.Config, env.Deps.Clock.Now()); err != nil || e.Mode != alpha.EpochSimulator {
		t.Fatalf("the alpha's epoch: %+v %v", e, err)
	}
	// and the runtime pool — what Graduate and owletly-core read through — sees it at once (review 2026-12-22: one
	// unexplained "no epoch marker" at step 3; a recurrence now fails here, at the write, or there, after the steps between)
	if e, err := alpha.ReadEpoch(ctx, env.DB); err != nil || e == nil || e.Mode != alpha.EpochSimulator {
		t.Fatalf("the alpha's epoch on the runtime pool: %+v %v", e, err)
	}

	res := invoke(t, env, ops.ActionCreateTesterWorkspace, nil, map[string]any{"name": "Rangpur Crafts", "slug": "rangpur-crafts",
		"owner_email": "Mina@Rangpur.test", "owner_name": "Mina", "profile": "shop", "note": "friendly shop 1"})
	tn, _ := res["tenant"].(map[string]any)
	owner, _ := res["owner"].(map[string]any)
	if res["plan"] != "alpha" || res["plan_applied"] != true || res["allowlisted"] != true || owner["email"] != "mina@rangpur.test" ||
		len(owner["temporary_password"].(string)) < 12 {
		t.Fatalf("tester workspace %v", res)
	}
	md, _ := tn["metadata"].(map[string]any)
	if md["alpha"] != true || md["tester_profile"] != "shop" {
		t.Fatalf("metadata %v", md)
	}
	mods, _ := res["modules"].(map[string]any)
	if mods["identity"] != true || mods["billing"] != true {
		t.Fatalf("modules %v", mods)
	}
	tid := uuid.MustParse(tn["id"].(string))
	if n := count(t, env, `SELECT count(*) FROM billing.subscriptions WHERE tenant_id=$1 AND plan_code='alpha' AND status='active'`, tid); n != 1 {
		t.Fatalf("alpha subscription rows %d", n)
	}
	// the owner signs in with the one-time password (the access list is forced on by OWLETLY_ALPHA)
	rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "mina@rangpur.test", "password": owner["temporary_password"].(string)})
	testkit.Status(t, rec, 200)
	tok := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
	}](t, rec).AccessToken
	// a one-time password must be replaced before anything else (2026-12-07: enforced, no longer advisory)
	if rec := env.Do(t, "GET", "/v1/billing/plans", tok, nil); rec.Code != 403 {
		t.Fatalf("a one-time password session reached the API: %d", rec.Code)
	}
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/auth/change-password", tok, map[string]string{
		"current_password": owner["temporary_password"].(string), "new_password": "mina-own-password-1"}), 204)
	rec = env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "mina@rangpur.test", "password": "mina-own-password-1"})
	testkit.Status(t, rec, 200)
	tok = testkit.JSON[struct {
		AccessToken string `json:"access_token"`
	}](t, rec).AccessToken
	// the tester sells something: a posted invoice and its journal entry (books' immutable ledger)
	testkit.Status(t, env.Do(t, "POST", "/v1/books/invoices", tok, map[string]any{"kind": "out_invoice", "partner_name": "Test Buyer",
		"issue_date": "2026-11-10", "post": true,
		"lines": []map[string]any{{"description": "Nakshi kantha", "qty": "1", "unit_price_minor": 250000, "tax_code": "VAT15"}}}), 201)
	if n := count(t, env, `SELECT count(*) FROM books.journal_lines WHERE tenant_id=$1`, tid); n == 0 {
		t.Fatal("fixture: the tester's workspace has no posted journal lines")
	}
	// the alpha plan is not offered to other workspaces and not shown as a choice
	plans := testkit.JSON[struct {
		Data []struct {
			Code    string `json:"code"`
			Current bool   `json:"current"`
		} `json:"data"`
	}](t, env.Do(t, "GET", "/v1/billing/plans", tok, nil)).Data
	sawAlpha := false
	for _, p := range plans {
		if p.Code == "alpha" {
			sawAlpha = p.Current
		}
	}
	if !sawAlpha {
		t.Fatalf("the workspace on the alpha plan does not see it as current: %+v", plans)
	}
	// a second tester joins the same workspace
	add := invoke(t, env, ops.ActionAddWorkspaceMember, &tid, map[string]any{"email": "rafi@rangpur.test", "name": "Rafi", "role": "sales"})
	if add["allowlisted"] != true || add["role"] != "sales" || add["temporary_password"] == nil {
		t.Fatalf("member %v", add)
	}
	// a workspace nobody flagged (made outside the alpha paths)
	other := testkit.NewTenant(t, env.DB)

	// the simulator state directory is a volume's mount point in the stack: its parent is not writable (root-owned, on
	// a read-only root file system), so the directory itself can never be removed — only its contents (review
	// 2026-12-08: graduation removed the directory, failed after purging everything and never wrote its marker)
	dir := t.TempDir()
	simDir := filepath.Join(dir, "commerce-sim")
	if err := os.MkdirAll(filepath.Join(simDir, "channels"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(simDir, "orders.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(simDir, "channels", "meta.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	// 1. the alpha's own configuration fails the platform gates
	cfg := env.Deps.Config
	cfg.Env = config.EnvProd
	rep, err := alpha.Graduate(ctx, env.Deps, alpha.PlatformGates(cfg, errors.New("superuser login")), alpha.Options{SimStateDir: simDir, Confirm: true})
	if !errors.Is(err, alpha.ErrBlocked) || rep.Purged {
		t.Fatalf("graduation with failing gates: %v %+v", err, rep)
	}
	for _, want := range []string{"env.live_mode", "env.alpha_unset", "db.runtime_role", "not flagged"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal does not name %s: %v", want, err)
		}
	}
	// 2. gates pass, but a workspace is not flagged
	if _, err := alpha.Graduate(ctx, env.Deps, okGates(), alpha.Options{Confirm: true}); !errors.Is(err, alpha.ErrBlocked) {
		t.Fatalf("an unflagged workspace did not block: %v", err)
	}
	// the testkit's own tenant, the dev demo tenant (its billing seed put it on paid product tiers) and `other`
	var slugs []string
	if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT slug::text FROM platform.tenants WHERE id = ANY($1) OR slug = 'dhaka-threads'`, []uuid.UUID{other, env.Tenant})
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			slugs = append(slugs, s)
		}
		return rows.Err()
	}); err != nil || len(slugs) != 3 {
		t.Fatalf("slugs %v %v", slugs, err)
	}
	if _, err := alpha.Flag(ctx, env.Deps, slugs); err != nil {
		t.Fatal(err)
	}
	if _, err := alpha.Flag(ctx, env.Deps, []string{"no-such-shop"}); err == nil {
		t.Fatal("flagging an unknown slug succeeded")
	}
	// 3. dry run: the report, nothing deleted
	before := count(t, env, `SELECT count(*) FROM platform.tenants`)
	rep, err = alpha.Graduate(ctx, env.Deps, okGates(), alpha.Options{SimStateDir: simDir})
	if err != nil || !rep.DryRun || rep.Purged || len(rep.Workspaces) != before || rep.SimState.Files != 2 {
		t.Fatalf("dry run %v %+v", err, rep)
	}
	if rep.Platform["identity"]["access_list_entries"] != 2 || count(t, env, `SELECT count(*) FROM platform.tenants`) != before {
		t.Fatalf("dry run counts %+v", rep.Platform)
	}
	// 4. confirmed
	if count(t, env, `SELECT count(*) FROM billing.invoice_sequences`) == 0 {
		if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO billing.invoice_sequences (prefix, year, last_value) VALUES ('OWL-BD', 2026, 7)`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	// on the runtime pool it refuses before deleting anything: the purge needs the owner connection
	rep, err = alpha.Graduate(ctx, env.Deps, okGates(), alpha.Options{SimStateDir: simDir, Confirm: true})
	if !errors.Is(err, devprune.ErrNotOwner) || rep.Purged || count(t, env, `SELECT count(*) FROM platform.tenants`) != before {
		t.Fatalf("graduation on the runtime pool: %v %+v", err, rep)
	}
	rep, err = alpha.Graduate(ctx, env.Deps, okGates(), alpha.Options{SimStateDir: simDir, Confirm: true, PurgeDB: ownerDB})
	if err != nil || !rep.Purged || rep.Failed != 0 {
		t.Fatalf("graduation %v %+v", err, rep)
	}
	// the completed purge flipped the epoch to live: owletly-core may start in live mode on this database now
	if e, err := alpha.ReadEpoch(ctx, env.DB); err != nil || e == nil || e.Mode != alpha.EpochLive || e.LiveAt == nil || e.Version != env.Deps.Config.Version {
		t.Fatalf("the epoch after graduation: %+v %v", e, err)
	} else if rep.Epoch == nil || rep.Epoch.Mode != alpha.EpochLive {
		t.Fatalf("the report does not carry the live epoch: %+v", rep.Epoch)
	}
	liveCfg := env.Deps.Config
	liveCfg.Env, liveCfg.IntegrationsMode, liveCfg.Alpha = config.EnvProd, config.ModeLive, false
	if err := alpha.CheckDatabaseEpoch(ctx, liveCfg, env.DB, testkit.Logger()); err != nil {
		t.Fatalf("live mode refused after graduation: %v", err)
	}
	// the modules' live-epoch starters ran once, in the graduation's transaction, and the report and the audit carry
	// what they changed (shield switches network sharing off there, D-1686; its own test covers that)
	if starter.runs != 1 || rep.LiveEpoch["livetest"]["changed"] != 1 {
		t.Fatalf("live-epoch starters: %d runs, report %+v", starter.runs, rep.LiveEpoch)
	}
	if count(t, env, `SELECT count(*) FROM platform.audit_log WHERE action = 'platform.alpha.graduated' AND after #>> '{live_epoch,livetest,changed}' = '1'`) != 1 {
		t.Fatal("the graduation's audit entry does not carry the live-epoch changes")
	}
	if n := count(t, env, `SELECT count(*) FROM books.journal_lines`) + count(t, env, `SELECT count(*) FROM books.invoices`); n != 0 {
		t.Fatalf("%d ledger rows of the alpha left", n)
	}
	if n := count(t, env, `SELECT count(*) FROM platform.tenants`); n != 0 {
		t.Fatalf("%d workspaces left", n)
	}
	if n := count(t, env, `SELECT count(*) FROM identity.users WHERE NOT is_platform_admin`); n != 0 {
		t.Fatalf("%d tester accounts left", n)
	}
	if n := count(t, env, `SELECT count(*) FROM identity.users WHERE is_platform_admin`); n != 1 {
		t.Fatalf("operators: %d", n)
	}
	if count(t, env, `SELECT count(*) FROM identity.access_allowlist`) != 0 || count(t, env, `SELECT count(*) FROM billing.invoice_sequences`) != 0 {
		t.Fatal("the access list or the invoice series survived")
	}
	if left, err := os.ReadDir(simDir); err != nil || len(left) != 0 || !rep.SimState.Removed || rep.SimState.Error != "" {
		t.Fatalf("simulator state: %v left, %v, %+v", left, err, rep.SimState)
	}
	// the audit log keeps the alpha's history
	if count(t, env, `SELECT count(*) FROM platform.audit_log`) == 0 {
		t.Fatal("the audit log was emptied")
	}
	if count(t, env, `SELECT count(*) FROM platform.audit_log WHERE action = 'platform.alpha.graduated'`) != 1 {
		t.Fatal("the graduation was not audited")
	}

	// 5. graduation runs once (review 2026-12-07): after launch every platform gate passes, so a second run would
	// empty the live fraud network and the access list and delete accounts without a workspace — and with
	// --include-unflagged every real workspace. It is refused, dry run or not, and nothing is touched.
	testkit.NewTenant(t, env.DB) // a real shop, after launch
	if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO identity.access_allowlist (email, note, created_at) VALUES ('real@shop.test', 'after launch', now())`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rep, err = alpha.Graduate(ctx, env.Deps, okGates(), alpha.Options{IncludeUnflagged: true, Confirm: true})
	if !errors.Is(err, alpha.ErrBlocked) || rep.Purged || !strings.Contains(err.Error(), "platform.not_graduated") {
		t.Fatalf("a second graduation was not refused: %v %+v", err, rep)
	}
	if count(t, env, `SELECT count(*) FROM platform.tenants`) != 1 || count(t, env, `SELECT count(*) FROM identity.access_allowlist`) != 1 {
		t.Fatal("a refused second graduation deleted data")
	}
	rep, err = alpha.Graduate(ctx, env.Deps, okGates(), alpha.Options{})
	if !errors.Is(err, alpha.ErrBlocked) || !rep.Blocked {
		t.Fatalf("the status after graduation does not show the run-once gate: %v %+v", err, rep)
	}
}

// The demo shop of the alpha loads only in simulator mode, never creates the dev platform admin, gives the demo staff
// random passwords and lands on the alpha plan.
func TestAlphaDemoShop(t *testing.T) {
	ctx := context.Background()
	env := testkit.NewWith(t, []module.Module{identity.New(), ops.New(), billing.New()},
		[]testkit.Option{testkit.WithConfig(func(c *config.Config) { c.Env, c.Alpha, c.SeedPassword = config.EnvProd, true, "" })})
	res, err := seed.RunAlphaDemo(ctx, env.Deps)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(res.Seeded, ","), "ops") || strings.Contains(strings.Join(res.Seeded, ","), "billing") {
		t.Fatalf("seeders %v", res.Seeded)
	}
	if n := count(t, env, `SELECT count(*) FROM identity.users WHERE is_platform_admin`); n != 0 {
		t.Fatalf("the demo shop created %d platform admin(s)", n)
	}
	if n := count(t, env, `SELECT count(*) FROM platform.tenants WHERE slug='dhaka-threads' AND plan='alpha' AND metadata->>'alpha'='true'`); n != 1 {
		t.Fatal("the demo shop is not flagged as an alpha workspace")
	}
	rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "owner@dhakathreads.test", "password": "owletly-dev-password"})
	if rec.Code != 401 {
		t.Fatalf("the dev password opens the alpha's demo shop: %d", rec.Code)
	}
	if _, err := seed.RunAlphaDemo(ctx, env.Deps); err != nil { // idempotent
		t.Fatal(err)
	}
	live := testkit.NewWith(t, []module.Module{identity.New()}, []testkit.Option{testkit.WithIntegrationsMode(config.ModeLive)})
	if _, err := seed.RunAlphaDemo(ctx, live.Deps); !errors.Is(err, seed.ErrNotSimulated) {
		t.Fatalf("demo shop in live mode: %v", err)
	}
}
