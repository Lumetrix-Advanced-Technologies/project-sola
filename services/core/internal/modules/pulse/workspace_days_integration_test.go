package pulse_test

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/modules/pulse"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// zoneWorkspace stands in for identity's contracts.Workspace with a time zone ops may change (embedded: a new method
// panics instead of compiling silently).
type zoneWorkspace struct {
	contracts.Workspace
	mu sync.Mutex
	tz string
}

func (w *zoneWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return contracts.WorkspaceProfile{TenantID: tenantID, Currency: "BDT", Timezone: w.tz}, nil
}

func (w *zoneWorkspace) set(tz string) {
	w.mu.Lock()
	w.tz = tz
	w.mu.Unlock()
}

func zoneHarness(t *testing.T, tz string, now time.Time) (*harness, *zoneWorkspace) {
	t.Helper()
	h := newHarness(t)
	ws := &zoneWorkspace{tz: tz}
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, ws)
	h.env.Clock.Set(now)
	h.tok = h.env.Token(t, "owner") // minted at the new time
	return h, ws
}

// sunday0030 is 00:30 on Sunday 13 Dec 2026 in Sydney (AEDT, UTC+11): 19:30 on Saturday 12 Dec in Dhaka.
var sunday0030 = time.Date(2026, 12, 12, 13, 30, 0, 0, time.UTC)

type rangeEcho struct {
	Range struct {
		From     string `json:"from"`
		To       string `json:"to"`
		Timezone string `json:"timezone"`
	} `json:"range"`
}

// funnelTop places an order (created 13:20 UTC, confirmed 13:22) with a conversation (13:05) and a checkout link
// (13:10) on 12 Dec 2026: Saturday evening in Dhaka, just after midnight on Sunday in Sydney.
func (h *harness) funnelTop(adRef, campaignRef string) *order {
	h.t.Helper()
	contact, conv := uuid.New(), uuid.New()
	h.conversationStarted(conv, contact, time.Date(2026, 12, 12, 13, 5, 0, 0, time.UTC), adRef, campaignRef, false)
	o := newOrder(time.Date(2026, 12, 12, 13, 20, 0, 0, time.UTC), 100000, 0, 30000)
	o.Contact, o.Conv, o.AdRef, o.CampaignRef = &contact, conv.String(), adRef, campaignRef
	h.emit("checkout.link.issued", uuid.NewString(), map[string]any{"jti": uuid.New(), "purpose": "order", "channel": "messenger",
		"conversation_id": conv.String(), "contact_id": contact, "currency": "BDT"}, time.Date(2026, 12, 12, 13, 10, 0, 0, time.UTC))
	h.place(o)
	return o
}

// days are the stored days of everything funnelTop wrote: conversation, cart, order (placed) and attribution.
func (h *harness) storedDays(o *order) (conv, cart, placed, attributed int64) {
	h.t.Helper()
	day := func(q string, args ...any) int64 { return h.sqlInt(q, args...) }
	conv = day(`SELECT coalesce(max(extract(day FROM started_on)), 0)::bigint FROM pulse.conversations`)
	cart = day(`SELECT coalesce(max(extract(day FROM issued_on)), 0)::bigint FROM pulse.carts`)
	placed = day(`SELECT coalesce(max(extract(day FROM placed_on)), 0)::bigint FROM pulse.order_economics WHERE order_id = $1`, o.ID)
	attributed = day(`SELECT coalesce(max(extract(day FROM order_on)), 0)::bigint FROM pulse.attributions WHERE order_id = $1`, o.ID)
	return
}

func (h *harness) dayZoneRow() string {
	h.t.Helper()
	var z string
	if err := h.env.Deps.DB.InTenantReadTx(context.Background(), h.tid, func(tx pgxTx) error {
		return tx.QueryRow(context.Background(), `SELECT timezone FROM pulse.day_zones`).Scan(&z)
	}); err != nil {
		h.t.Fatalf("day_zones: %v", err)
	}
	return z
}

func (h *harness) rezoneJobs(status string) int64 {
	h.t.Helper()
	var n int64
	if err := h.env.Deps.DB.InPlatformReadTx(context.Background(), func(tx pgxTx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.jobs WHERE kind = $1 AND tenant_id = $2 AND status = $3`,
			pulse.JobRezone, h.tid, status).Scan(&n)
	}); err != nil {
		h.t.Fatalf("jobs: %v", err)
	}
	return n
}

// BUG-1043: an Australian workspace's "today", its default range and every stored day are Sydney days. Between
// 00:00 and 05:00 in Sydney the Dhaka day is still the day before, and the figures were filed there.
func TestSydneyWorkspaceCountsItsOwnDays(t *testing.T) {
	h, _ := zoneHarness(t, "Australia/Sydney", sunday0030)
	o := h.funnelTop("", "")
	if conv, cart, placed, _ := h.storedDays(o); conv != 13 || cart != 13 || placed != 13 {
		t.Fatalf("stored days conversation %d cart %d placed %d, want 13 Dec (Sydney)", conv, cart, placed)
	}
	echo := testkit.StatusJSON[rangeEcho](t, h.get("/overview"), 200)
	if echo.Range.To != "2026-12-13" || echo.Range.From != "2026-11-14" || echo.Range.Timezone != "Australia/Sydney" {
		t.Fatalf("default range %+v, want the 30 Sydney days to Sunday 13 Dec", echo.Range)
	}
	sun := h.overview("2026-12-13", "2026-12-13")
	sat := h.overview("2026-12-12", "2026-12-12")
	if sun.Totals.Orders != 1 || sun.Totals.Conversations != 1 || sat.Totals.Orders != 0 || sat.Totals.Conversations != 0 {
		t.Fatalf("Sunday %+v, Saturday %+v: the order and its conversation belong to Sunday in Sydney", sun.Totals, sat.Totals)
	}
	f := testkit.StatusJSON[map[string]any](t, h.get("/funnel?from=2026-12-13&to=2026-12-13"), 200)
	if steps, _ := f["steps"].([]any); len(steps) < 2 || steps[0].(map[string]any)["count"] != float64(1) || steps[1].(map[string]any)["count"] != float64(1) {
		t.Fatalf("Sunday funnel %v", f["steps"])
	}
	if z := h.dayZoneRow(); z != "Australia/Sydney" {
		t.Fatalf("day zone %q", z)
	}
	if n := h.rezoneJobs("pending"); n != 0 {
		t.Fatalf("%d rezone jobs for a workspace whose days were always its own", n)
	}
}

// BUG-1043: a Bangladeshi workspace's figures do not change: the same instant is Saturday 12 Dec in Dhaka.
func TestDhakaWorkspaceDaysUnchanged(t *testing.T) {
	for _, tz := range []string{"Asia/Dhaka", ""} {
		h, _ := zoneHarness(t, tz, sunday0030)
		o := h.funnelTop("", "")
		if conv, cart, placed, _ := h.storedDays(o); conv != 12 || cart != 12 || placed != 12 {
			t.Fatalf("%q: stored days conversation %d cart %d placed %d, want 12 Dec (Dhaka)", tz, conv, cart, placed)
		}
		echo := testkit.StatusJSON[rangeEcho](t, h.get("/overview"), 200)
		if echo.Range.To != "2026-12-12" || echo.Range.Timezone != "Asia/Dhaka" {
			t.Fatalf("%q: default range %+v", tz, echo.Range)
		}
		if sat := h.overview("2026-12-12", "2026-12-12"); sat.Totals.Orders != 1 || sat.Totals.Conversations != 1 {
			t.Fatalf("%q: Saturday %+v", tz, sat.Totals)
		}
		if z := h.dayZoneRow(); z != "Asia/Dhaka" {
			t.Fatalf("%q: day zone %q", tz, z)
		}
	}
}

// BUG-1043: days stored in another zone (every row before the fix was a Dhaka day; ops may correct a workspace's
// zone) are recomputed by pulse.rezone: conversations, carts, the order's timeline and attribution day move to the
// workspace's day, the ad cost is re-split over the day the order moved to, the KPIs follow, and a sweep runs once
// more after the profile cache has expired everywhere. Running it again changes nothing.
func TestRezoneMovesStoredDaysToTheWorkspaceZone(t *testing.T) {
	h, ws := zoneHarness(t, "Asia/Dhaka", time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC))
	acct := h.connect("act_test")
	h.simulator().SetSpend("act_test", []ads.SpendRow{row("2026-12-12", "camp-1", "ad-1", 8000), row("2026-12-13", "camp-1", "ad-1", 6000)})
	h.syncNow(acct)
	o := h.funnelTop("ad-1", "camp-1")
	if conv, cart, placed, attr := h.storedDays(o); conv != 12 || cart != 12 || placed != 12 || attr != 12 {
		t.Fatalf("Dhaka days before: %d %d %d %d", conv, cart, placed, attr)
	}
	if e := h.econ(o); e.AdCostAllocatedMinor != 8000 {
		t.Fatalf("Dhaka allocation %d, want Saturday's spend", e.AdCostAllocatedMinor)
	}

	ws.set("Australia/Sydney") // ops corrects the workspace's zone
	pulse.ForgetWorkspaceCaches(h.tid)
	testkit.StatusJSON[rangeEcho](t, h.get("/overview"), 200) // any pulse call notices the stored days are in another zone
	if n := h.rezoneJobs("pending"); n != 1 {
		t.Fatalf("%d rezone jobs queued, want 1", n)
	}
	if n := h.env.RunJobs(t, pulse.JobRezone); n != 1 {
		t.Fatalf("ran %d rezone jobs", n)
	}
	h.env.Drain(t)
	check := func(when string) {
		t.Helper()
		if conv, cart, placed, attr := h.storedDays(o); conv != 13 || cart != 13 || placed != 13 || attr != 13 {
			t.Fatalf("%s: Sydney days conversation %d cart %d placed %d attribution %d, want 13", when, conv, cart, placed, attr)
		}
		if e := h.econ(o); e.AdCostAllocatedMinor != 6000 {
			t.Fatalf("%s: allocation %d, want Sunday's spend", when, e.AdCostAllocatedMinor)
		}
		sun, sat := h.overview("2026-12-13", "2026-12-13"), h.overview("2026-12-12", "2026-12-12")
		if sun.Totals.Orders != 1 || sun.Totals.Conversations != 1 || sat.Totals.Orders != 0 || sat.Totals.Conversations != 0 {
			t.Fatalf("%s: Sunday %+v Saturday %+v", when, sun.Totals, sat.Totals)
		}
		if sun.Totals.AdSpendMinor != 6000 || sat.Totals.AdSpendMinor != 8000 {
			t.Fatalf("%s: ad spend days moved: Sunday %d Saturday %d", when, sun.Totals.AdSpendMinor, sat.Totals.AdSpendMinor)
		}
		if z := h.dayZoneRow(); z != "Australia/Sydney" {
			t.Fatalf("%s: day zone %q", when, z)
		}
	}
	check("after the rezone")
	if n := h.rezoneJobs("pending"); n != 1 {
		t.Fatalf("%d sweep runs pending, want 1", n)
	}
	h.env.Clock.Advance(12 * time.Minute)
	h.tok = h.env.Token(t, "owner")
	if n := h.env.RunJobs(t, pulse.JobRezone); n != 1 {
		t.Fatalf("ran %d sweep runs", n)
	}
	h.env.Drain(t)
	check("after the sweep")
	if n := h.rezoneJobs("pending"); n != 0 {
		t.Fatalf("%d rezone jobs still pending after the sweep", n)
	}
}

// BUG-1043, migration 0005: every workspace with stored pulse days starts at Asia/Dhaka (they were all Dhaka days),
// and the ones whose zone is not Asia/Dhaka get pulse.rezone queued at deploy. A Dhaka workspace gets no job and its
// days stay. (The backfill statements of the migration are replayed on a database where they already ran once: they
// are idempotent, as a forward-only backfill must be.)
func TestMigrationQueuesRezoneForOtherZones(t *testing.T) {
	h, ws := zoneHarness(t, "Asia/Dhaka", time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC))
	o := h.funnelTop("", "")
	dhaka := testkit.NewTenant(t, h.env.DB)
	h.emitFor(dhaka, "closer.conversation.started", uuid.NewString(), map[string]any{"conversation_id": uuid.New(), "channel": "messenger",
		"source": "organic", "sandbox": false}, time.Date(2026, 12, 12, 13, 5, 0, 0, time.UTC))

	// the state before 0005: no day_zones rows; the workspace's zone (platform.tenants) is Sydney, its rows Dhaka days
	ctx := context.Background()
	if err := h.env.Deps.DB.InPlatformTx(ctx, func(tx pgxTx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM pulse.day_zones`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE platform.tenants SET timezone = 'Australia/Sydney' WHERE id = $1`, h.tid)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ws.set("Australia/Sydney")
	pulse.ForgetWorkspaceCaches(h.tid)
	raw, err := os.ReadFile("migrations/0005_workspace_days.sql")
	if err != nil {
		t.Fatal(err)
	}
	backfill := string(raw)[strings.Index(string(raw), "INSERT INTO pulse.day_zones"):]
	if err := h.env.Deps.DB.InPlatformTx(ctx, func(tx pgxTx) error { _, err := tx.Exec(ctx, backfill); return err }); err != nil {
		t.Fatalf("migration backfill: %v", err)
	}
	if z := h.dayZoneRow(); z != "Asia/Dhaka" {
		t.Fatalf("day zone after the migration %q, want Asia/Dhaka (what the rows are in)", z)
	}
	if n := h.rezoneJobs("pending"); n != 1 {
		t.Fatalf("%d rezone jobs queued by the migration, want 1", n)
	}
	var dhakaJobs int64
	var dhakaZone string
	if err := h.env.Deps.DB.InPlatformReadTx(ctx, func(tx pgxTx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.jobs WHERE kind = $1 AND tenant_id = $2`, pulse.JobRezone, dhaka).Scan(&dhakaJobs); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT timezone FROM pulse.day_zones WHERE tenant_id = $1`, dhaka).Scan(&dhakaZone)
	}); err != nil {
		t.Fatal(err)
	}
	if dhakaJobs != 0 || dhakaZone != "Asia/Dhaka" {
		t.Fatalf("Dhaka workspace: %d jobs, day zone %q", dhakaJobs, dhakaZone)
	}
	// the migration queues it at the database's now(); the test clock is in the past of it
	if err := h.env.Deps.DB.InPlatformTx(ctx, func(tx pgxTx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.jobs SET run_at = $2 WHERE kind = $1`, pulse.JobRezone, h.now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := h.env.RunJobs(t, pulse.JobRezone); n != 1 {
		t.Fatalf("ran %d rezone jobs", n)
	}
	h.env.Drain(t)
	if conv, cart, placed, _ := h.storedDays(o); conv != 13 || cart != 13 || placed != 13 {
		t.Fatalf("days after the migration's rezone: conversation %d cart %d placed %d, want 13", conv, cart, placed)
	}
}
