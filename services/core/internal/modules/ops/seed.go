package ops

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/incidents"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

// seedNamespace derives deterministic ids for ops demo data (UUIDv5), so a
// second `owletly seed` finds and skips what the first one inserted.
var seedNamespace = uuid.MustParse("6f0c1b9e-3a51-5c1e-9f4e-0b5d0e7a0001")

func seedID(key string) uuid.UUID { return uuid.NewSHA1(seedNamespace, []byte("ops:"+key)) }

// seedIncident is one demo incident; offsets are relative to the first seed run.
type seedIncident struct {
	key, title, severity, status, module, summary, rootCause string
	tenantScoped                                             bool
	openedAgo                                                time.Duration
	timeline                                                 []seedEntry
}

type seedEntry struct {
	after  time.Duration // after opening
	status string
	note   string
}

var demoIncidents = []seedIncident{
	{key: "inc-steadfast-webhooks", title: "Steadfast status webhooks delayed ~40 minutes", severity: incidents.Sev2,
		status: incidents.StatusResolved, module: "shield", openedAgo: 9 * 24 * time.Hour,
		summary: "Delivered/refused updates from Steadfast arrived 30-45 minutes late for every merchant; COD reconciliation and " +
			"customer notifications lagged.",
		rootCause: "Steadfast queued callbacks during an unannounced maintenance window on their side. Our hourly tracking poll " +
			"(tracking_poll_minutes = 60) hid the gap. Mitigation: poll every 30 minutes during their published windows; alert " +
			"when no webhook arrives for 20 minutes during business hours.",
		timeline: []seedEntry{
			{0, incidents.StatusInvestigating, "Alert: no Steadfast webhooks for 25 minutes (14:05 +06:00)."},
			{25 * time.Minute, incidents.StatusIdentified, "Steadfast support confirms a queue backlog on their side."},
			{65 * time.Minute, incidents.StatusMonitoring, "Backlog draining; tracking poll temporarily set to 15 minutes."},
			{160 * time.Minute, incidents.StatusResolved, "All delayed callbacks received and reconciled; poll back to 30 minutes."},
		}},
	{key: "inc-closer-language", title: "AI agent replied in English to Bengali chats (Dhaka Threads)", severity: incidents.Sev3,
		status: incidents.StatusResolved, module: "closer", tenantScoped: true, openedAgo: 4 * 24 * time.Hour,
		summary: "For about two hours the sales agent answered Bengali Messenger chats in English for one workspace.",
		rootCause: "A tenant settings edit replaced closer.reply_languages with [\"en\"]. Fixed the override and added the " +
			"settings diff (changed_keys) to the ops audit view so such edits are visible at a glance.",
		timeline: []seedEntry{
			{0, incidents.StatusInvestigating, "Merchant reports English replies to Bengali customers."},
			{20 * time.Minute, incidents.StatusIdentified, "Tenant override reply_languages=[\"en\"] found in the audit log."},
			{35 * time.Minute, incidents.StatusResolved, "Override corrected to [\"bn\",\"banglish\",\"en\"]; replies verified."},
		}},
	{key: "inc-meta-ads-lag", title: "Meta Ads spend sync lagging ~2 hours", severity: incidents.Sev4,
		status: incidents.StatusMonitoring, module: "pulse", openedAgo: 6 * time.Hour,
		summary: "Ad spend in the profit dashboard trails Meta Ads Manager by up to two hours; orders and attribution are unaffected.",
		timeline: []seedEntry{
			{0, incidents.StatusInvestigating, "Spend for today stuck at the 10:00 figure for several workspaces."},
			{40 * time.Minute, incidents.StatusIdentified, "Marketing API rate limit (user request limit reached) during backfill."},
			{90 * time.Minute, incidents.StatusMonitoring, "Backfill window reduced; watching the next two sync cycles."},
		}},
}

// demoMetadata is merged into the demo tenant's metadata (missing keys only).
var demoMetadata = map[string]any{
	"segment":         "fashion f-commerce",
	"account_manager": "Owletly Ops",
	"channels":        []any{"facebook", "instagram", "whatsapp"},
	"onboarded_via":   "owletly seed",
}

// Seed implements module.Seeder: demo incidents (one tenant-scoped to the demo
// tenant) and tenant metadata for the ops console. Idempotent.
func (m *Module) Seed(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	s := m.svc
	now := d.Clock.Now()
	const author = "system:seed (Owletly Ops)"
	return d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		t, err := s.st.tenant(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		for _, si := range demoIncidents {
			id := seedID(si.key)
			if _, err := s.st.getIncident(ctx, tx, id.String(), false); err == nil {
				continue
			} else if !apperr.IsNotFound(err) {
				return err
			}
			opened := now.Add(-si.openedAgo).Truncate(time.Minute)
			inc := Incident{Source: "seed"}
			inc.Incident = incidents.Incident{ID: id, Title: si.title, Severity: si.severity, Status: si.status, ModuleID: si.module,
				Summary: si.summary, RootCause: si.rootCause, OpenedBy: author, OpenedAt: opened, UpdatedAt: opened}
			if si.tenantScoped {
				inc.TenantID = &t.ID
			}
			for _, e := range si.timeline {
				at := opened.Add(e.after)
				inc.Timeline = append(inc.Timeline, incidents.TimelineEntry{At: at, Author: author, Status: e.status, Note: e.note})
				inc.UpdatedAt = at
				if e.status == incidents.StatusResolved {
					r := at
					inc.ResolvedAt = &r
				}
			}
			if _, err := s.st.insertIncident(ctx, tx, inc, "", nil, now); err != nil {
				return err
			}
		}
		md := map[string]any{}
		for k, v := range t.Metadata {
			md[k] = v
		}
		changed := false
		for k, v := range demoMetadata {
			if _, ok := md[k]; !ok {
				md[k], changed = v, true
			}
		}
		if changed {
			if _, _, err := d.Platform.Tenancy.UpdateTenantTx(ctx, tx, t.ID, tenancy.TenantPatch{Metadata: md}); err != nil {
				return err
			}
		}
		return nil
	})
}
