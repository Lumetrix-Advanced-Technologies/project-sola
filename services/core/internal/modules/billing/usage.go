package billing

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Usage counters with warn-first limits (founders' P2-14, D-1059; alpha-plan P2a "usage counters (warn first, enforce
// with the first paid plans)"; billing.md §3.11.8). The limits are published per plan and per module
// (Entitlements.Limits: seats, orders_per_month, ai_conversations, shield_checks, locations, pos_outlets) and COUNTED by
// the module that owns the data — identity (seats), sales (orders), shield (checks), closer (AI conversations), stock
// (locations), pos (POS outlets) — through
// contracts.UsageCounter, an optional extension of the port each already provides. Billing only compares:
//
//   - GET /v1/billing/usage shows each limit's use this month (the workspace's time zone; seats, locations and POS outlets now), its limit
//     (absent = unlimited) and a state: ok | near (at or above usage.warn_percent; never for POS outlets, noNearWarning)
//     | over | unlimited | unknown (the counting module is not running or failed: never a guess).
//   - Job billing.usage_check (hourly) tells the owner in billing's notices when a limit is near and when it is
//     exceeded, once per limit, level and month (setting usage.notify).
//   - NOTHING IS REFUSED: enforcement comes with the first paid plans (P2-14 recommendation); the view says
//     enforced=false. When it comes, the modules that count refuse at their own boundary, asking billing for the limit.

// JobUsage is the hourly usage check (warn-first notices).
const JobUsage = "billing.usage_check"

// UsageInterval is how often the usage check runs.
const UsageInterval = time.Hour

// Usage states.
const (
	UsageOK        = "ok"
	UsageNear      = "near"      // at or above usage.warn_percent of the limit
	UsageOver      = "over"      // above the limit (warned; never refused while limits are not enforced)
	UsageUnlimited = "unlimited" // no limit: the key is absent from the entitlements
	UsageUnknown   = "unknown"   // the counting module is not running, or its count failed
)

// UsageSettings is billing's settings object "usage".
type UsageSettings struct {
	// WarnPercent: the owner is warned when a limit's use reaches this share of it (default 80).
	WarnPercent int `json:"warn_percent"`
	// Notify: notices to the owner when a limit is near or exceeded (default true). Off: the counts are still shown.
	Notify bool `json:"notify"`
}

func usageSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "x-global-only": true,
		"description": "Usage of the plan and module limits (seats, orders, AI conversations, shield checks, locations, POS outlets; P2-14): counted by the modules that own the data and WARNED about, never enforced yet.",
		"properties": map[string]any{
			"warn_percent": map[string]any{"type": "integer", "minimum": 1, "maximum": 100,
				"description": "The owner is warned when a limit's use reaches this share of it (percent)."},
			"notify": map[string]any{"type": "boolean",
				"description": "Tell the owner in billing's notices when a limit is near and when it is exceeded (once per limit, level and month)."},
		}}
}

func usageDefaults() map[string]any { return map[string]any{"warn_percent": 80, "notify": true} }

func (u UsageSettings) warnPercent() int {
	if u.WarnPercent <= 0 || u.WarnPercent > 100 {
		return 80
	}
	return u.WarnPercent
}

// UsageItem is one limit's use.
type UsageItem struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// Period: month (counted from the start of the month in the workspace's time zone) or now (seats, locations, POS outlets).
	Period string `json:"period"`
	Used   int64  `json:"used"`
	// Limit is absent when unlimited.
	Limit *int64 `json:"limit,omitempty"`
	// Percent is Used / Limit (floor; 0 when unlimited or unknown).
	Percent int    `json:"percent"`
	State   string `json:"state"`
}

// UsageView answers GET /v1/billing/usage.
type UsageView struct {
	Plan        string    `json:"plan"`
	PeriodStart time.Time `json:"period_start"`
	PeriodEnd   time.Time `json:"period_end"`
	Timezone    string    `json:"timezone"`
	WarnPercent int       `json:"warn_percent"`
	// Enforced is false: limits are counted and warned about, never refused yet (P2-14: warn first).
	Enforced bool        `json:"enforced"`
	Items    []UsageItem `json:"items"`
}

// usageKeys are the limits billing knows, in display order, with the period each is counted over.
var usageKeys = []struct{ key, label, period string }{
	{LimitSeats, "Seats", "now"},
	{LimitOrdersPerMonth, "Orders this month", "month"},
	{LimitAIConversations, "AI conversations this month", "month"},
	{LimitShieldChecks, "Shield checks this month", "month"},
	{LimitLocations, "Branches and warehouses", "now"},
	{LimitPOSOutlets, "POS outlets", "now"},
}

// noNearWarning are the limits whose use is never "near": a POS outlet is opened deliberately, one shop at a time, and
// bought one by one (ERP Pro includes one), so a workspace running the outlets it has is using its plan, not running
// out of it (track B9 review). It is ok up to the limit, at 100 %, and over (warned) once an outlet past it has a
// register.
var noNearWarning = map[string]bool{LimitPOSOutlets: true}

// usageCounter resolves the module that counts key (nil when it is not running or does not count).
func (s *service) usageCounter(key string) contracts.UsageCounter {
	var impl any
	var err error
	switch key {
	case LimitSeats:
		impl, err = ports.Get[contracts.Workspace](s.d.Ports)
	case LimitOrdersPerMonth:
		impl, err = ports.Get[contracts.Orders](s.d.Ports)
	case LimitShieldChecks:
		impl, err = ports.Get[contracts.Risk](s.d.Ports)
	case LimitAIConversations:
		impl, err = ports.Get[contracts.Messenger](s.d.Ports)
	case LimitLocations:
		impl, err = ports.Get[contracts.Branches](s.d.Ports)
	case LimitPOSOutlets:
		impl, err = ports.Get[contracts.POSDays](s.d.Ports)
	}
	if err != nil || impl == nil {
		return nil
	}
	c, _ := impl.(contracts.UsageCounter)
	return c
}

// usageMonth is the calendar month containing now in the workspace's time zone (UTC when it has none or it is invalid).
func usageMonth(now time.Time, tz string) (time.Time, time.Time, string) {
	loc, err := time.LoadLocation(tz)
	if tz == "" || err != nil {
		loc, tz = time.UTC, "UTC"
	}
	local := now.In(loc)
	start := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc)
	return start, start.AddDate(0, 1, 0), tz
}

// usageState rates a count against a limit (a zero limit allows none: any use is over it).
func usageState(used int64, limit *int64, warnPercent int) (string, int) {
	if limit == nil {
		return UsageUnlimited, 0
	}
	l := *limit
	switch {
	case used > l && l > 0:
		return UsageOver, int(min(used*100/l, 10_000))
	case used > l:
		return UsageOver, 100
	case l == 0:
		return UsageOK, 0
	}
	pct := int(used * 100 / l)
	if used*100 >= int64(warnPercent)*l {
		return UsageNear, pct
	}
	return UsageOK, pct
}

// usage builds a workspace's usage view (counts asked from the modules that own the data; a failing count is unknown).
func (s *service) usage(ctx context.Context, tenantID uuid.UUID) (UsageView, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return UsageView{}, err
	}
	ent, err := (port{s: s}).Entitlements(ctx, tenantID)
	if err != nil {
		return UsageView{}, err
	}
	tz := ""
	if prof, err := s.profile(ctx, tenantID); err == nil {
		tz = prof.Timezone
	}
	from, to, tz := usageMonth(s.now(), tz)
	v := UsageView{Plan: ent.Plan, PeriodStart: from, PeriodEnd: to, Timezone: tz, WarnPercent: cfg.Usage.warnPercent(), Items: []UsageItem{}}
	keys := slices.Clone(usageKeys)
	var extra []string
	for k := range ent.Limits {
		if !slices.ContainsFunc(usageKeys, func(u struct{ key, label, period string }) bool { return u.key == k }) {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	for _, k := range extra { // a limit an operator added that no module counts yet
		keys = append(keys, struct{ key, label, period string }{k, k, "month"})
	}
	for _, k := range keys {
		it := UsageItem{Key: k.key, Label: k.label, Period: k.period, State: UsageUnknown}
		if l, ok := ent.Limit(k.key); ok {
			it.Limit = &l
		}
		c := s.usageCounter(k.key)
		if c == nil {
			v.Items = append(v.Items, it)
			continue
		}
		n, ok, err := c.CountUsage(ctx, tenantID, k.key, from, to)
		if err != nil {
			s.d.Log.Warn("billing: usage count", "tenant_id", tenantID, "key", k.key, "err", err)
		}
		if err != nil || !ok {
			v.Items = append(v.Items, it)
			continue
		}
		it.Used = n
		it.State, it.Percent = usageState(n, it.Limit, v.WarnPercent)
		if it.State == UsageNear && noNearWarning[k.key] {
			it.State = UsageOK // all of what was bought in use: told only when one more goes past it
		}
		v.Items = append(v.Items, it)
	}
	return v, nil
}

// getUsage is GET /v1/billing/usage (read: owner, admin, accountant).
func (m *Module) getUsage(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.usage(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// Usage is a port extension (asserted by callers: ops, the modules that will enforce): a workspace's usage view.
func (p port) Usage(ctx context.Context, tenantID uuid.UUID) (UsageView, error) {
	return p.s.usage(ctx, tenantID)
}

// runUsageJob is job billing.usage_check: every workspace with a live subscription is checked; a near or exceeded limit
// becomes one owner notice per limit, level and month. One workspace's failure never stops the others.
func (s *service) runUsageJob(ctx context.Context, _ jobs.Job) error {
	cfg, err := s.settings(ctx)
	if err != nil {
		return err
	}
	if !cfg.Usage.Notify {
		return nil
	}
	var tenants []uuid.UUID
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id FROM billing.subscriptions WHERE status IN ('trialing','active','past_due','grace')
			ORDER BY tenant_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			tenants = append(tenants, id)
		}
		return rows.Err()
	}); err != nil {
		return err
	}
	for _, tid := range tenants {
		if _, err := s.warnUsage(ctx, cfg, tid); err != nil {
			s.d.Log.Warn("billing: usage check", "tenant_id", tid, "err", err)
		}
	}
	return nil
}

// warnUsage notifies the owner of a workspace's near and exceeded limits (deduplicated per limit, level and month);
// it returns the notices created now.
func (s *service) warnUsage(ctx context.Context, cfg Settings, tenantID uuid.UUID) (int, error) {
	v, err := s.usage(ctx, tenantID)
	if err != nil {
		return 0, err
	}
	if !slices.ContainsFunc(v.Items, func(it UsageItem) bool { return it.State == UsageNear || it.State == UsageOver }) {
		return 0, nil // nothing to tell: no transaction
	}
	month := v.PeriodStart.Format("2006-01")
	created := 0
	err = s.transition(ctx, tenantID, cfg, func(t *txn) error {
		for _, it := range v.Items {
			if (it.State != UsageNear && it.State != UsageOver) || it.Limit == nil {
				continue
			}
			what := it.Label
			if it.Period == "month" {
				what = fmt.Sprintf("%s (since %s)", it.Label, v.PeriodStart.Format("2 January"))
			}
			kind, sev, title := "usage_near", SeverityInfo, "You are close to a plan limit"
			body := fmt.Sprintf("%s: %d of %d (%d%%). Nothing is blocked: Owletly only tells you for now. Add the module or plan that covers more in Billing when you need it.",
				what, it.Used, *it.Limit, it.Percent)
			if it.State == UsageOver {
				kind, sev, title = "usage_over", SeverityWarning, "You went over a plan limit"
				body = fmt.Sprintf("%s: %d of %d. Nothing is blocked yet: Owletly only tells you for now, and limits will apply with the paid plans. Add the module or plan that covers more in Billing.",
					what, it.Used, *it.Limit)
			}
			n, err := t.s.st.insertNotification(t.ctx, t.tx, t.tid, Notification{Kind: kind, Severity: sev, Title: title, Body: body,
				Recipients: t.owners, CreatedAt: t.now, dedupe: "usage:" + it.Key + ":" + it.State + ":" + month, ID: ids.New()})
			if err != nil {
				return err
			}
			if n {
				created++
				if err := t.audit("billing.usage."+it.State, "billing.usage", it.Key, nil,
					map[string]any{"key": it.Key, "used": it.Used, "limit": *it.Limit, "percent": it.Percent, "month": month, "enforced": false}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return created, err
}
