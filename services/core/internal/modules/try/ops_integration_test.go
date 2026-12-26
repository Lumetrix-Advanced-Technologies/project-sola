package try_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/try"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func TestActionValidateAssets(t *testing.T) {
	h := setup(t)
	a := h.readyAsset(t, h.hoodie.ID, "glb", glbURL)
	b := h.createAsset(t, h.hoodie.ID, "usdz", usdzURL)
	deadURL := "https://cdn.dhakathreads.test/models/dead.glb"
	h.prober.on(deadURL, failed("http_404", 404, false))
	c := h.createAsset(t, h.jacket.ID, "glb", deadURL)
	h.env.RunJobs(t, try.JobValidateAsset) // b ready, c failed
	if got := testkit.StatusJSON[try.Asset](t, h.api(t, "viewer", "GET", "/assets/"+c.ID.String(), nil), 200); got.Status != try.StatusFailed {
		t.Fatalf("setup: %+v", got)
	}
	h.prober.calls = nil

	// dry run counts and queues nothing
	res := h.action(t, "try.validate_assets", map[string]any{"dry_run": true}, false)
	if res["matched"].(float64) != 3 || res["queued"].(float64) != 0 || res["dry_run"] != true {
		t.Fatalf("dry run = %v", res)
	}
	if n := h.env.RunJobs(t, try.JobValidateAsset); n != 0 {
		t.Fatalf("a dry run queued %d jobs", n)
	}

	// re-check only the failed ones: the dead URL came back
	h.prober.on(deadURL, try.ProbeResult{OK: true, Status: 200, ContentType: "model/gltf-binary"})
	res = h.action(t, "try.validate_assets", map[string]any{"statuses": []any{"failed"}}, false)
	if res["matched"].(float64) != 1 || res["queued"].(float64) != 1 {
		t.Fatalf("failed-only = %v", res)
	}
	// queuing twice does not double the work: the job is unique per asset while pending
	res = h.action(t, "try.validate_assets", map[string]any{"statuses": []any{"failed"}}, false)
	if res["queued"].(float64) != 1 {
		t.Fatalf("second queue = %v", res)
	}
	if n := h.env.RunJobs(t, try.JobValidateAsset); n != 1 {
		t.Fatalf("jobs run = %d, want 1 (the second request was deduplicated)", n)
	}
	if got := testkit.StatusJSON[try.Asset](t, h.api(t, "viewer", "GET", "/assets/"+c.ID.String(), nil), 200); got.Status != try.StatusReady {
		t.Fatalf("recovered asset = %+v", got)
	}

	// everything of one product, oldest check first; the first asset's origin has gone away meanwhile
	h.prober.on(glbURL, failed("http_410", 410, false))
	res = h.action(t, "try.validate_assets", map[string]any{"product_id": h.hoodie.ID.String()}, false)
	if res["matched"].(float64) != 2 || res["queued"].(float64) != 2 {
		t.Fatalf("product sweep = %v", res)
	}
	h.env.RunJobs(t, try.JobValidateAsset)
	if got := testkit.StatusJSON[try.Asset](t, h.api(t, "viewer", "GET", "/assets/"+a.ID.String(), nil), 200); got.Status != try.StatusFailed || got.StatusReason == "" {
		t.Fatalf("asset after the sweep = %+v", got)
	}
	if got := testkit.StatusJSON[try.Asset](t, h.api(t, "viewer", "GET", "/assets/"+b.ID.String(), nil), 200); got.Status != try.StatusReady {
		t.Fatalf("untouched asset = %+v", got)
	}
	// the sweep published a failure for the one that broke
	if n := count(h.events(t, "try.asset."), "try.asset.failed"); n != 2 { // c failed first, then a
		t.Fatalf("failed events = %d, want 2", n)
	}

	// limit
	res = h.action(t, "try.validate_assets", map[string]any{"limit": 1}, false)
	if res["matched"].(float64) != 1 {
		t.Fatalf("limit 1 = %v", res)
	}
	h.env.RunJobs(t, try.JobValidateAsset)

	// invalid input is rejected by the manifest schema before the module sees it
	for name, in := range map[string]map[string]any{"limit 0": {"limit": 0}, "bad status": {"statuses": []any{"bogus"}}, "unknown key": {"all": true}, "bad uuid": {"product_id": "x"}} {
		if _, err := h.actionErr("try.validate_assets", in, false); err == nil || apperr.From(err).Kind != apperr.KindInvalid {
			t.Errorf("%s: err = %v, want a validation error", name, err)
		}
	}
	// with probing off nothing is queued and the operator is told why
	h.set(t, map[string]any{"probe_assets": false})
	res = h.action(t, "try.validate_assets", nil, false)
	if res["queued"].(float64) != 0 || res["probe_assets"] != false || res["note"] == "" {
		t.Fatalf("probing off = %v", res)
	}
}

func TestActionPurgeExpiredLinks(t *testing.T) {
	h := setup(t)
	mk := func(ttl int) try.ShareLink { return h.shareLink(t, h.hoodie.ID, map[string]any{"ttl_hours": ttl}) }

	old := mk(1) // expires at +1h
	oldRev := mk(100)
	testkit.Status(t, h.api(t, "admin", "POST", "/share-links/"+oldRev.ID.String()+"/revoke", nil), 200)
	h.visit(t, old.Token, map[string]any{"type": "view"}, uaIPhone)
	h.advance(40 * 24 * time.Hour) // both died 40 days ago
	recent := mk(1)
	h.advance(5 * 24 * time.Hour) // recent died 5 days ago
	live := mk(24 * 30)

	// dangerous: refuses without confirm
	_, err := h.actionErr("try.purge_expired_links", map[string]any{"dry_run": true}, false)
	if err == nil || apperr.From(err).Code != "confirmation_required" {
		t.Fatalf("without confirm: %v, want confirmation_required", err)
	}
	// default cut-off is the expired_link_retention_days setting (30)
	res := h.action(t, "try.purge_expired_links", map[string]any{"dry_run": true}, true)
	if res["would_delete"].(float64) != 2 || res["dry_run"] != true || res["older_than_days"].(float64) != 30 {
		t.Fatalf("dry run = %v", res)
	}
	if n := h.queryInt(t, `SELECT count(*) FROM try.share_links`); n != 4 {
		t.Fatalf("a dry run deleted rows: %d left", n)
	}
	res = h.action(t, "try.purge_expired_links", map[string]any{}, true)
	if res["deleted"].(float64) != 2 {
		t.Fatalf("purge = %v", res)
	}
	var left []uuid.UUID
	for _, l := range testkit.StatusJSON[httpx.Page[try.ShareLink]](t, h.api(t, "admin", "GET", "/share-links", nil), 200).Data {
		left = append(left, l.ID)
	}
	if len(left) != 2 || !(contains(left, recent.ID) && contains(left, live.ID)) {
		t.Fatalf("links left = %v", left)
	}
	// the visit of a purged link is history the merchant keeps
	if n := h.queryInt(t, `SELECT count(*) FROM try.sessions`); n != 1 {
		t.Fatalf("sessions = %d: purging links must not erase analytics", n)
	}
	an := testkit.StatusJSON[try.Analytics](t, h.api(t, "admin", "GET", "/analytics?from=2026-10-01&to=2026-12-31", nil), 200)
	if an.Totals.Views != 1 {
		t.Fatalf("analytics lost the purged link's visit: %+v", an.Totals)
	}
	// older_than_days overrides the setting; 0 = everything that stopped working
	res = h.action(t, "try.purge_expired_links", map[string]any{"older_than_days": 0}, true)
	if res["deleted"].(float64) != 1 || res["older_than_days"].(float64) != 0 {
		t.Fatalf("purge all dead = %v", res)
	}
	if n := h.queryInt(t, `SELECT count(*) FROM try.share_links`); n != 1 {
		t.Fatalf("links left = %d, want only the live one", n)
	}
	// bad input and the scope
	for _, in := range []map[string]any{{"older_than_days": -1}, {"older_than_days": 99999}, {"dry_run": "yes"}, {"x": 1}} {
		if _, err := h.actionErr("try.purge_expired_links", in, true); err == nil {
			t.Errorf("accepted %v", in)
		}
	}
	if _, err := h.env.Deps.Platform.Registry.Invoke(context.Background(), module.ActionCall{Key: "try.purge_expired_links", Confirm: true}, h.env.Deps.Audit); err == nil {
		t.Error("a tenant action ran without a tenant")
	}
	if _, err := h.env.Deps.Platform.Registry.Invoke(context.Background(), module.ActionCall{Key: "try.nope", Confirm: true}, h.env.Deps.Audit); err == nil {
		t.Error("an unknown action ran")
	}
}

func contains(ids []uuid.UUID, id uuid.UUID) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

func TestMaintenanceChain(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, map[string]any{"ttl_hours": 1})
	h.visit(t, l.Token, map[string]any{"type": "view"}, uaIPhone)

	// the chain is booked for 03:00 Dhaka (21:00 UTC of the 18th), once
	var runAt time.Time
	err := h.env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT run_at FROM platform.jobs WHERE kind = $1 AND tenant_id = $2 AND status = 'pending'`, try.JobMaintenance, h.tenant).Scan(&runAt)
	})
	if err != nil || !runAt.Equal(time.Date(2026, 11, 18, 21, 0, 0, 0, time.UTC)) {
		t.Fatalf("maintenance run_at = %v err %v", runAt, err)
	}
	if n := h.env.RunJobs(t, try.JobMaintenance); n != 0 {
		t.Fatalf("maintenance ran %d times before it was due", n)
	}

	// next night: nothing is old enough yet, but there is still history to watch: it re-books itself
	h.advance(24 * time.Hour)
	if n := h.env.RunJobs(t, try.JobMaintenance); n != 1 {
		t.Fatalf("runs = %d", n)
	}
	if h.queryInt(t, `SELECT count(*) FROM try.share_links`) != 1 || countJobs(t, h, try.JobMaintenance) != 1 {
		t.Fatal("the chain broke or deleted a link that is not old enough")
	}
	// 40 days later the link (dead for > 30 days) goes, the visit (kept for a year) stays, the chain goes on
	h.advance(40 * 24 * time.Hour)
	h.env.RunJobs(t, try.JobMaintenance)
	if h.queryInt(t, `SELECT count(*) FROM try.share_links`) != 0 || h.queryInt(t, `SELECT count(*) FROM try.sessions`) != 1 || countJobs(t, h, try.JobMaintenance) != 1 {
		t.Fatalf("links=%d sessions=%d jobs=%d", h.queryInt(t, `SELECT count(*) FROM try.share_links`), h.queryInt(t, `SELECT count(*) FROM try.sessions`), countJobs(t, h, try.JobMaintenance))
	}
	// after the retention year the visit goes too, and with nothing left to watch the chain ends
	h.advance(400 * 24 * time.Hour)
	h.env.RunJobs(t, try.JobMaintenance)
	if h.queryInt(t, `SELECT count(*) FROM try.sessions`) != 0 || countJobs(t, h, try.JobMaintenance) != 0 {
		t.Fatalf("sessions=%d jobs=%d: the chain must end when there is nothing left", h.queryInt(t, `SELECT count(*) FROM try.sessions`), countJobs(t, h, try.JobMaintenance))
	}
	// a new link starts it again
	h.shareLink(t, h.hoodie.ID, nil)
	if countJobs(t, h, try.JobMaintenance) != 1 {
		t.Fatal("a new link did not restart the chain")
	}
	// retention is a setting
	h.set(t, map[string]any{"session_retention_days": 7, "expired_link_retention_days": 0})
	v := h.visit(t, h.shareLinkToken(t), map[string]any{"type": "view"}, uaIPhone)
	_ = v
	h.advance(8 * 24 * time.Hour)
	h.env.RunJobs(t, try.JobMaintenance)
	if h.queryInt(t, `SELECT count(*) FROM try.sessions`) != 0 {
		t.Fatal("session_retention_days is ignored")
	}
}

func (h *harness) shareLinkToken(t *testing.T) string {
	t.Helper()
	return h.shareLink(t, h.hoodie.ID, nil).Token
}

func TestHealth(t *testing.T) {
	h := setup(t)
	hc, ok := h.mod.(module.HealthChecker)
	if !ok {
		t.Fatal("try must implement HealthChecker")
	}
	got := hc.Health(context.Background())
	if got.Status != module.HealthOK || got.Details["catalog_port"] != true || got.Details["links_port"] != true || got.Details["contacts_port"] != true {
		t.Fatalf("health = %+v", got)
	}

	// no stock behind it: the page cannot show a product -> degraded; missing checkout / crm only narrow features
	bare := &harness{prober: newFakeProber()}
	bare.mod = try.NewWithProber(bare.prober)
	bare.env = testkit.New(t, bare.mod)
	got = bare.mod.(module.HealthChecker).Health(context.Background())
	if got.Status != module.HealthDegraded || got.Details["catalog_port"] != false || got.Details["links_port"] != false {
		t.Fatalf("bare health = %+v", got)
	}
	// ... and the API answers 503 catalog_unavailable instead of panicking
	rec := bare.api(t, "admin", "POST", "/share-links", map[string]any{"product_id": uuid.NewString()})
	testkit.Problem(t, rec, 503, "catalog_unavailable")
}

func TestMetaAndSettings(t *testing.T) {
	h := setup(t)
	var meta struct {
		Kinds     []string            `json:"kinds"`
		Statuses  []string            `json:"statuses"`
		Events    []string            `json:"event_types"`
		Anchors   map[string][]string `json:"anchors"`
		Settings  try.Settings        `json:"settings"`
		Flags     map[string]bool     `json:"flags"`
		CanAssets bool                `json:"can_manage_assets"`
		CanLinks  bool                `json:"can_manage_links"`
	}
	meta = testkit.StatusJSON[struct {
		Kinds     []string            `json:"kinds"`
		Statuses  []string            `json:"statuses"`
		Events    []string            `json:"event_types"`
		Anchors   map[string][]string `json:"anchors"`
		Settings  try.Settings        `json:"settings"`
		Flags     map[string]bool     `json:"flags"`
		CanAssets bool                `json:"can_manage_assets"`
		CanLinks  bool                `json:"can_manage_links"`
	}](t, h.api(t, "viewer", "GET", "/meta", nil), 200)
	if len(meta.Kinds) != 6 || len(meta.Statuses) != 3 || len(meta.Events) < 4 || len(meta.Anchors["face_overlay"]) == 0 || len(meta.Anchors["image360"]) != 0 {
		t.Fatalf("meta = %+v", meta)
	}
	// the spec's defaults
	s := meta.Settings
	if s.MaxAssetMB != 20 || s.ShareLinkTTLHours != 168 || len(s.EnabledKinds) != 6 || s.ViewerTheme.Primary != "" { // BUG-0624: no owlXR indigo
		t.Fatalf("settings = %+v", s)
	}
	if !meta.Flags[try.FlagViewer3D] || meta.Flags["try.face_ar"] || meta.CanAssets || meta.CanLinks {
		t.Fatalf("flags %v canAssets %v canLinks %v: the viewer role sees but cannot manage", meta.Flags, meta.CanAssets, meta.CanLinks)
	}
	own := testkit.StatusJSON[struct {
		CanAssets bool `json:"can_manage_assets"`
		CanLinks  bool `json:"can_manage_links"`
	}](t, h.api(t, "admin", "GET", "/meta", nil), 200)
	if !own.CanAssets || !own.CanLinks {
		t.Fatal("an admin must be able to manage")
	}
	// ops writes are validated against the manifest schema
	ctx := context.Background()
	for name, bad := range map[string]map[string]any{
		"asset size zero": {"max_asset_mb": 0}, "unknown kind": {"enabled_kinds": []any{"stl"}}, "bad colour": {"viewer_theme": map[string]any{"primary": "purple"}},
		"unknown key": {"nope": 1}, "ttl too long": {"share_link_ttl_hours": 99999}, "short colour": {"viewer_theme": map[string]any{"primary": "#FFF"}},
	} {
		if err := h.env.Deps.Settings.Validate(ctx, &h.tenant, try.ModuleID, bad); err == nil {
			t.Errorf("%s: invalid settings accepted", name)
		}
	}
	// BUG-0624: clearing the accent back to none (neutral ink) is a valid write
	if err := h.env.Deps.Settings.Validate(ctx, &h.tenant, try.ModuleID, map[string]any{"viewer_theme": map[string]any{"primary": ""}}); err != nil {
		t.Errorf("an empty accent refused: %v", err)
	}
	h.set(t, map[string]any{"max_asset_mb": 5})
	var cfg try.Settings
	if err := h.env.Deps.Settings.Decode(ctx, h.tenant, try.ModuleID, &cfg); err != nil || cfg.MaxAssetMB != 5 || cfg.ShareLinkTTLHours != 168 {
		t.Fatalf("a partial override must merge into the defaults: %+v err %v", cfg, err)
	}
	// the cap flows to the checker
	h.createAsset(t, h.hoodie.ID, "glb", glbURL)
	h.env.RunJobs(t, try.JobValidateAsset)
	if got := h.prober.calls[len(h.prober.calls)-1].MaxBytes; got != 5*1024*1024 {
		t.Fatalf("probe size cap = %d, want 5 MiB (max_asset_mb)", got)
	}
}

func TestIdempotencyAndAudit(t *testing.T) {
	h := setup(t)
	tok := h.env.Token(t, "admin")
	body := map[string]any{"product_id": h.hoodie.ID, "kind": "glb", "url": glbURL}
	r1 := h.env.Do(t, "POST", apiBase+"/assets", tok, body, "Idempotency-Key", "k-1")
	a1 := testkit.StatusJSON[try.Asset](t, r1, 201)
	r2 := h.env.Do(t, "POST", apiBase+"/assets", tok, body, "Idempotency-Key", "k-1")
	a2 := testkit.StatusJSON[try.Asset](t, r2, 201)
	if a1.ID != a2.ID || r2.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay = %+v / %s", a2, r2.Header().Get("Idempotent-Replayed"))
	}
	if n := h.queryInt(t, `SELECT count(*) FROM try.assets`); n != 1 {
		t.Fatalf("assets = %d", n)
	}

	l := h.shareLink(t, h.hoodie.ID, nil)
	testkit.Status(t, h.api(t, "admin", "POST", "/share-links/"+l.ID.String()+"/revoke", nil), 200)
	h.env.RunJobs(t, try.JobValidateAsset)
	if _, err := h.actionErr("try.validate_assets", map[string]any{}, false); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(h.auditActions(t), ",")
	for _, want := range []string{"try.asset.create", "try.asset.validate", "try.share_link.create", "try.share_link.revoke", "try.validate_assets"} {
		if !strings.Contains(got, want) {
			t.Errorf("audit trail %q lacks %s", got, want)
		}
	}
	// the audit record of a link never contains its secret
	var leaked int
	err := h.env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND (after::text LIKE '%'||$2||'%' OR before::text LIKE '%'||$2||'%')`, h.tenant, l.Token).Scan(&leaked)
	})
	if err != nil || leaked != 0 {
		t.Fatalf("the share token appears in %d audit rows (err %v)", leaked, err)
	}
}

// ---- seeder ------------------------------------------------------------------------------------------

func seedHarness(t *testing.T) *harness {
	t.Helper()
	h := setup(t)
	for _, sku := range []string{"DT-JKT-001", "DT-HOOD-001", "DT-3PC-002", "DT-HJB-001"} {
		if _, ok := h.cat.bySKU[sku]; !ok {
			h.cat.add(sku, "Seed "+sku, 150000)
		}
	}
	for n, name := range map[int]string{1: "Rahim", 2: "Karim", 4: "Salma", 6: "Mina", 9: "Tania"} {
		h.crm.add(name, fmt.Sprintf("+880%s115000%02d", []string{"17", "18", "19", "15", "16", "13"}[(n-1)%6], n))
	}
	return h
}

func seed(t *testing.T, h *harness) {
	t.Helper()
	s, ok := h.mod.(module.Seeder)
	if !ok {
		t.Fatal("try must implement Seeder")
	}
	must.NoErr(t, s.Seed(context.Background(), h.env.Deps.ForModule("try"), h.tenant), "seed")
}

func TestSeed(t *testing.T) {
	h := seedHarness(t)
	seed(t, h)

	// assets: 4 products, 6 assets, public sample models, all valid by the module's own rules
	assets := testkit.StatusJSON[httpx.Page[try.Asset]](t, h.api(t, "viewer", "GET", "/assets?limit=100", nil), 200).Data
	if len(assets) != 6 {
		t.Fatalf("assets = %d, want 6", len(assets))
	}
	products := map[uuid.UUID]bool{}
	statuses := map[string]int{}
	for _, a := range assets {
		products[a.ProductID] = true
		statuses[a.Status]++
		if _, fe := try.ValidateAssetURL("url", a.URL, a.Kind, 0, nil); fe != nil {
			t.Errorf("seeded asset %s has an invalid url %q: %s", a.Name, a.URL, fe.Message)
		}
		if a.PosterURL != nil {
			if _, fe := try.ValidateAssetURL("poster_url", *a.PosterURL, a.Kind, 1, nil); fe != nil {
				t.Errorf("seeded poster %q: %s", *a.PosterURL, fe.Message)
			}
		}
		if fes := a.Metadata.Validate(a.Kind); len(fes) != 0 {
			t.Errorf("seeded metadata of %s invalid: %v", a.Name, fes)
		}
		if a.Status == try.StatusReady && (a.SizeBytes == nil || a.CheckedAt == nil || a.ContentType == "") {
			t.Errorf("a ready seeded asset has no check data: %+v", a)
		}
		if a.Status == try.StatusFailed && a.StatusReason == "" {
			t.Errorf("a failed seeded asset has no reason: %+v", a)
		}
		if a.Metadata.Note == "" && a.Status == try.StatusReady {
			t.Errorf("demo asset %s is not marked as a placeholder", a.Name)
		}
		if !strings.HasPrefix(a.URL, "https://modelviewer.dev/shared-assets/") && !strings.HasPrefix(a.URL, "https://raw.githubusercontent.com/KhronosGroup/glTF-Sample-Assets/") && a.Status == try.StatusReady {
			t.Errorf("seeded model %q is not a public sample", a.URL)
		}
	}
	if len(products) != 4 || statuses["ready"] != 5 || statuses["failed"] != 1 {
		t.Fatalf("products %d statuses %v", len(products), statuses)
	}
	if got := h.prober.probed(); len(got) != 0 {
		t.Fatalf("the seeder touched the network: %v", got)
	}

	// links and visits: 4 demo links that open + history that gives the funnel its shape
	links := testkit.StatusJSON[httpx.Page[try.ShareLink]](t, h.api(t, "admin", "GET", "/share-links?limit=100", nil), 200).Data
	if len(links) != 20 {
		t.Fatalf("links = %d, want 20", len(links))
	}
	states := map[string]int{}
	demo := 0
	for _, l := range links {
		states[l.State]++
		if l.State == try.LinkActive && strings.HasPrefix(l.Label, "Demo: ") && l.CreatedBy == "seed" {
			if rec := h.experience(t, l.Token); rec.Code != 200 {
				t.Errorf("a seeded active link does not open: %d %s", rec.Code, rec.Body.String())
			}
		}
		if l.ID == try.SeedLinkID(h.tenant, "demo-jacket-messenger") {
			demo++
			if l.ContactID == nil || l.Channel != "messenger" {
				t.Errorf("the jacket demo link should belong to the demo contact: %+v", l)
			}
		}
	}
	if demo != 1 || states[try.LinkActive] < 4 || states[try.LinkExpired] == 0 || states[try.LinkRevoked] == 0 {
		t.Fatalf("link states = %v (demo %d)", states, demo)
	}
	an := testkit.StatusJSON[try.Analytics](t, h.api(t, "viewer", "GET", "/analytics?from=2026-10-01&to=2026-11-18", nil), 200)
	tot := an.Totals
	if tot.Views < 40 || tot.ARSessions == 0 || tot.CTASessions == 0 || tot.Conversions == 0 || tot.Conversions > tot.CTASessions || tot.CTASessions > tot.Views || len(an.Products) != 4 {
		t.Fatalf("seeded funnel = %+v products %d", tot, len(an.Products))
	}
	if tot.ARRateBP <= 0 || tot.ARRateBP >= 10000 {
		t.Fatalf("ar rate = %d", tot.ARRateBP)
	}
	dev := map[string]bool{}
	for _, d := range an.Devices {
		dev[d.Key] = true
	}
	if !dev["mobile"] || !dev["desktop"] {
		t.Fatalf("devices = %v", an.Devices)
	}
	// no session is in the future, none outlives its link, durations are sane
	for _, s := range h.sessions(t) {
		if s.StartedAt.After(h.env.Clock.Now()) || s.LastEventAt.Before(s.StartedAt) || s.DurationMS <= 0 || s.DurationMS > 600000 || (s.Converted && !s.CTAClicked) || (s.ARLaunched && s.ARLaunches == 0) {
			t.Errorf("implausible seeded session: %+v", s)
		}
	}
	// the seeder is silent: no events, no network
	if ev := h.events(t, "try."); len(ev) != 0 {
		t.Fatalf("the seeder published %d events", len(ev))
	}
	// brand name for the page, and the shop's own accent (its checkout colour, never owlXR indigo: BUG-0624)
	if eff, _ := h.env.Deps.Settings.Effective(context.Background(), h.tenant, try.ModuleID); eff["viewer_theme"].(map[string]any)["brand_name"] != "Dhaka Threads" ||
		eff["viewer_theme"].(map[string]any)["primary"] != "#F26B0F" {
		t.Fatalf("theme = %v", eff["viewer_theme"])
	}
	if countJobs(t, h, try.JobMaintenance) != 1 {
		t.Fatal("the clean-up chain was not started")
	}
}

func TestSeedIsIdempotentAndRenewsDemoLinks(t *testing.T) {
	h := seedHarness(t)
	seed(t, h)
	snapshot := func() (assets, links, sessions int, urls map[uuid.UUID]string) {
		urls = map[uuid.UUID]string{}
		for _, l := range testkit.StatusJSON[httpx.Page[try.ShareLink]](t, h.api(t, "admin", "GET", "/share-links?limit=100", nil), 200).Data {
			urls[l.ID] = l.URL
		}
		return h.queryInt(t, `SELECT count(*) FROM try.assets`), h.queryInt(t, `SELECT count(*) FROM try.share_links`), h.queryInt(t, `SELECT count(*) FROM try.sessions`), urls
	}
	a1, l1, s1, urls1 := snapshot()
	seed(t, h)
	seed(t, h)
	a2, l2, s2, urls2 := snapshot()
	if a1 != a2 || l1 != l2 || s1 != s2 {
		t.Fatalf("re-seeding changed the data: assets %d->%d links %d->%d sessions %d->%d", a1, a2, l1, l2, s1, s2)
	}
	for id, u := range urls1 {
		if urls2[id] != u {
			t.Fatalf("a re-seed changed the URL of link %s", id)
		}
	}
	// a lapsed demo link is renewed in place (new life, new URL); history is left alone
	demoID := try.SeedLinkID(h.tenant, "demo-jacket-messenger")
	h.advance(45 * 24 * time.Hour)
	seed(t, h)
	a3, l3, s3, urls3 := snapshot()
	if a3 != a1 || l3 != l1 || s3 != s1 {
		t.Fatalf("renewal changed the row counts: %d/%d/%d", a3, l3, s3)
	}
	if urls3[demoID] == "" || urls3[demoID] == urls1[demoID] {
		t.Fatalf("the lapsed demo link was not renewed: %q -> %q", urls1[demoID], urls3[demoID])
	}
	link := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "GET", "/share-links/"+demoID.String(), nil), 200)
	testkit.Status(t, h.experience(t, link.Token), 200)
	if link.ViewsCount < 0 || link.State != try.LinkActive {
		t.Fatalf("renewed link = %+v", link)
	}
	// a seeded demo link someone revoked comes back too
	testkit.Status(t, h.api(t, "admin", "POST", "/share-links/"+demoID.String()+"/revoke", nil), 200)
	seed(t, h)
	if got := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "GET", "/share-links/"+demoID.String(), nil), 200); got.State != try.LinkActive || got.RevokedAt != nil {
		t.Fatalf("a revoked demo link must be renewed: %+v", got)
	}
}

func TestSeedWithoutStockOrCrm(t *testing.T) {
	// no catalog provider: nothing to attach assets to; the seeder skips quietly (it must not fail `owletly seed`)
	bare := &harness{prober: newFakeProber()}
	bare.mod = try.NewWithProber(bare.prober)
	bare.env = testkit.New(t, bare.mod)
	bare.tenant = bare.env.Tenant
	seed(t, bare)
	if n := bare.queryInt(t, `SELECT count(*) FROM try.assets`); n != 0 {
		t.Fatalf("assets = %d", n)
	}

	// a catalog without the demo SKUs: same
	empty := setup(t)
	empty.cat.bySKU = map[string]uuid.UUID{} // setup() knows two demo SKUs: forget them
	seed(t, empty)
	if n := empty.queryInt(t, `SELECT count(*) FROM try.assets`) + empty.queryInt(t, `SELECT count(*) FROM try.share_links`); n != 0 {
		t.Fatalf("rows = %d", n)
	}

	// only some of the demo products exist: those get data, the rest are skipped
	part := setup(t)
	delete(part.cat.bySKU, "DT-HOOD-001") // setup() has the jacket and the hoodie; keep only the jacket
	seed(t, part)
	if n := part.queryInt(t, `SELECT count(*) FROM try.assets`); n != 2 {
		t.Fatalf("assets = %d, want the jacket's 2", n)
	}
	if n := part.queryInt(t, `SELECT count(DISTINCT product_id) FROM try.share_links`); n != 1 {
		t.Fatalf("links for %d products, want 1", n)
	}
	// crm unavailable: links are seeded without contacts
	noCRM := &harness{cat: newFakeCatalog(), prober: newFakeProber()}
	noCRM.mod = try.NewWithProber(noCRM.prober)
	noCRM.env = testkit.New(t, noCRM.mod)
	noCRM.tenant = noCRM.env.Tenant
	ports.Replace[contracts.Catalog](noCRM.env.Deps.Ports, noCRM.cat)
	for _, sku := range []string{"DT-JKT-001", "DT-HOOD-001", "DT-3PC-002", "DT-HJB-001"} {
		noCRM.cat.add(sku, sku, 100000)
	}
	seed(t, noCRM)
	if n := noCRM.queryInt(t, `SELECT count(*) FROM try.share_links WHERE contact_id IS NOT NULL`); n != 0 {
		t.Fatalf("contacts without crm: %d", n)
	}
	if n := noCRM.queryInt(t, `SELECT count(*) FROM try.share_links`); n != 20 {
		t.Fatalf("links = %d", n)
	}
}
