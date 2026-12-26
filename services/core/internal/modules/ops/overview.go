package ops

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/flags"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/sysinfo"
	"github.com/patihash/owletly/core/internal/platform/telemetry"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

// ---------------------------------------------------------------------------
// Module health
// ---------------------------------------------------------------------------

// healthAll runs every module's Health concurrently with a per-module timeout.
// Modules without a HealthChecker report ok ("no health checker").
func (s *service) healthAll(ctx context.Context) map[string]module.Health {
	timeout := time.Duration(s.settings(ctx).HealthTimeoutMillis) * time.Millisecond
	out := map[string]module.Health{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, m := range s.reg.Modules() {
		id := m.Manifest().ID
		hc, ok := m.(module.HealthChecker)
		if !ok {
			out[id] = module.Health{Status: module.HealthOK, Details: map[string]any{"note": "no health checker"}}
			continue
		}
		wg.Add(1)
		go func(id string, hc module.HealthChecker) {
			defer wg.Done()
			h := s.healthOf(ctx, id, hc, timeout)
			mu.Lock()
			out[id] = h
			mu.Unlock()
		}(id, hc)
	}
	wg.Wait()
	return out
}

func (s *service) healthOf(ctx context.Context, id string, hc module.HealthChecker, timeout time.Duration) (h module.Health) {
	hctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	done := make(chan module.Health, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				done <- module.Health{Status: module.HealthDown, Details: map[string]any{"error": "health check panicked"}}
			}
		}()
		done <- hc.Health(hctx)
	}()
	select {
	case h = <-done:
	case <-hctx.Done():
		h = module.Health{Status: module.HealthDegraded, Details: map[string]any{"error": "health check timed out"}}
	}
	if h.Status == "" {
		h.Status = module.HealthOK
	}
	return h
}

// ---------------------------------------------------------------------------
// Modules
// ---------------------------------------------------------------------------

// ModuleSummary is one row of GET /ops/v1/modules.
type ModuleSummary struct {
	Manifest          module.Manifest       `json:"manifest"`
	Health            module.Health         `json:"health"`
	Enablement        tenancy.ModuleCount   `json:"enablement"`
	KillSwitches      []KillSwitchView      `json:"kill_switches"`
	Capabilities      module.Capabilities   `json:"capabilities" ts:"?"`
	SettingsOverrides int                   `json:"settings_overrides" ts:"?"`
	Consumers         []events.ConsumerInfo `json:"consumers" ts:"?"`
	Ports             []string              `json:"ports" ts:"?"`
	Protected         bool                  `json:"protected" ts:"?"`
}

// ModuleDetail is GET /ops/v1/modules/{id}.
type ModuleDetail struct {
	ModuleSummary
	Migrations []Migration      `json:"migrations"`
	JobKinds   []jobs.KindInfo  `json:"job_kinds"`
	Flags      []flags.State    `json:"flags"`
	Actions    []ActionView     `json:"actions"`
	Events     ModuleEventStats `json:"event_stats"`
	Jobs       map[string]int64 `json:"jobs"`
}

func (s *service) moduleSummaries(ctx context.Context, only string) ([]ModuleSummary, error) {
	counts, err := s.d.Platform.Tenancy.EnablementCounts(ctx)
	if err != nil {
		return nil, err
	}
	ks, err := s.killSwitches(ctx, "")
	if err != nil {
		return nil, err
	}
	var overrides map[string]int
	if err := s.inReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		overrides, err = s.st.settingsOverrideCounts(ctx, tx)
		return err
	}); err != nil {
		return nil, err
	}
	var health map[string]module.Health
	st := s.settings(ctx)
	if only == "" {
		health = s.healthAll(ctx)
	} else {
		m, ok := s.reg.Get(only)
		if !ok {
			return nil, apperr.NotFound("module", only)
		}
		health = map[string]module.Health{}
		if hc, ok := m.(module.HealthChecker); ok {
			health[only] = s.healthOf(ctx, only, hc, time.Duration(st.HealthTimeoutMillis)*time.Millisecond)
		} else {
			health[only] = module.Health{Status: module.HealthOK, Details: map[string]any{"note": "no health checker"}}
		}
	}
	consumers := s.d.Platform.Relay.Consumers()
	portList := s.d.Ports.List()
	protected := protectedModules(st)
	var out []ModuleSummary
	for _, m := range s.reg.Modules() {
		man := m.Manifest()
		if only != "" && man.ID != only {
			continue
		}
		sum := ModuleSummary{Manifest: s.manifestFor(man, st.SecretMaskVisibleChars), Health: health[man.ID],
			Enablement: counts[man.ID], KillSwitches: []KillSwitchView{}, Capabilities: module.CapabilitiesOf(m),
			SettingsOverrides: overrides[man.ID], Consumers: []events.ConsumerInfo{}, Ports: []string{},
			Protected: man.Tier == module.TierPlatform || contains(protected, man.ID)}
		for _, k := range ks {
			if k.ModuleID == man.ID {
				sum.KillSwitches = append(sum.KillSwitches, k)
			}
		}
		for _, c := range consumers {
			if c.Module == man.ID {
				sum.Consumers = append(sum.Consumers, c)
			}
		}
		for _, p := range portList {
			if p.Provider == man.ID {
				sum.Ports = append(sum.Ports, p.Port)
			}
		}
		out = append(out, sum)
	}
	return out, nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (s *service) moduleDetail(ctx context.Context, id string) (ModuleDetail, error) {
	sums, err := s.moduleSummaries(ctx, id)
	if err != nil {
		return ModuleDetail{}, err
	}
	d := ModuleDetail{ModuleSummary: sums[0], JobKinds: []jobs.KindInfo{}, Jobs: map[string]int64{}}
	for _, k := range s.d.Jobs.Kinds() {
		if strings.HasPrefix(k.Kind, id+".") {
			d.JobKinds = append(d.JobKinds, k)
		}
	}
	if d.Flags, err = s.listFlags(ctx, id, nil); err != nil {
		return ModuleDetail{}, err
	}
	if d.Actions, err = s.listActions(ctx, id); err != nil {
		return ModuleDetail{}, err
	}
	err = s.inReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		if d.Migrations, err = s.st.migrations(ctx, tx, id); err != nil {
			return err
		}
		if d.Events, err = s.st.moduleEventStats(ctx, tx, id, s.now().Add(-24*time.Hour)); err != nil {
			return err
		}
		byModule, err := s.st.jobsByModule(ctx, tx)
		if err != nil {
			return err
		}
		for st, n := range byModule[id] {
			d.Jobs[st] = n
		}
		return nil
	})
	return d, err
}

// ModuleJobs is GET /ops/v1/modules/{id}/jobs.
type ModuleJobs struct {
	Data       []jobs.Job       `json:"data"`
	NextCursor *string          `json:"next_cursor"`
	Stats      []jobs.KindStats `json:"stats"`
	Kinds      []jobs.KindInfo  `json:"kinds"`
}

func (s *service) moduleJobs(ctx context.Context, id, status, kind string, tenantID *uuid.UUID, before uuid.UUID, limit int) (ModuleJobs, error) {
	if _, err := s.manifest(id); err != nil {
		return ModuleJobs{}, err
	}
	if kind == "" {
		kind = id + "."
	} else if !strings.HasPrefix(kind, id+".") {
		return ModuleJobs{}, apperr.Invalid("kind outside module", apperr.Field("kind", "invalid", "job kinds of "+id+" start with "+id+"."))
	}
	if !validJobStatus(status) {
		return ModuleJobs{}, errJobStatus()
	}
	list, next, err := s.jobPage(ctx, jobs.Filter{Status: status, Kind: kind, TenantID: tenantID, Before: before}, limit)
	if err != nil {
		return ModuleJobs{}, err
	}
	out := ModuleJobs{Data: list, Stats: []jobs.KindStats{}, Kinds: []jobs.KindInfo{}}
	if next != "" {
		out.NextCursor = &next
	}
	stats, err := s.d.Jobs.Stats(ctx)
	if err != nil {
		return ModuleJobs{}, err
	}
	for _, k := range stats.ByKind {
		if strings.HasPrefix(k.Kind, id+".") {
			out.Stats = append(out.Stats, k)
		}
	}
	for _, k := range stats.RegisteredKinds {
		if strings.HasPrefix(k.Kind, id+".") {
			out.Kinds = append(out.Kinds, k)
		}
	}
	return out, nil
}

// ModuleMetrics is GET /ops/v1/modules/{id}/metrics.
type ModuleMetrics struct {
	ModuleID    string             `json:"module_id"`
	Declared    []string           `json:"declared"`
	Process     []telemetry.Sample `json:"process"` // this process's Prometheus samples "<id>_*"
	HTTP        []telemetry.Sample `json:"http"`    // http_requests_total{module=<id>}
	Events      ModuleEventStats   `json:"events"`  // DB-derived, cluster-wide
	Jobs        map[string]int64   `json:"jobs"`
	GeneratedAt time.Time          `json:"generated_at"`
	Note        string             `json:"note"`
}

func (s *service) moduleMetrics(ctx context.Context, id string) (ModuleMetrics, error) {
	man, err := s.manifest(id)
	if err != nil {
		return ModuleMetrics{}, err
	}
	out := ModuleMetrics{ModuleID: id, Declared: append([]string{}, man.Metrics...), Process: []telemetry.Sample{},
		HTTP: []telemetry.Sample{}, Jobs: map[string]int64{}, GeneratedAt: s.now(),
		Note: "process/http are this API replica's Prometheus counters since start; events/jobs come from the database (all replicas)"}
	samples, err := s.d.Metrics.Summary(id+"_", "http_requests_total")
	if err != nil {
		return ModuleMetrics{}, err
	}
	for _, smp := range samples {
		if strings.HasPrefix(smp.Name, id+"_") {
			out.Process = append(out.Process, smp)
		} else if smp.Labels["module"] == id {
			out.HTTP = append(out.HTTP, smp)
		}
	}
	err = s.inReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		if out.Events, err = s.st.moduleEventStats(ctx, tx, id, s.now().Add(-24*time.Hour)); err != nil {
			return err
		}
		byModule, err := s.st.jobsByModule(ctx, tx)
		if err != nil {
			return err
		}
		for st, n := range byModule[id] {
			out.Jobs[st] = n
		}
		return nil
	})
	return out, err
}

// ---------------------------------------------------------------------------
// Overview
// ---------------------------------------------------------------------------

// Overview is GET /ops/v1/overview.
type Overview struct {
	GeneratedAt  time.Time         `json:"generated_at"`
	Tenants      map[string]int    `json:"tenants"` // status -> count, plus "total"
	OrdersToday  OrdersToday       `json:"orders_today"`
	Events       EventRate         `json:"events"`
	Outbox       OutboxSummary     `json:"outbox"`
	Jobs         JobSummary        `json:"jobs"`
	Modules      []ModuleHealthRow `json:"modules"`
	Integrations IntegrationModes  `json:"integrations"`
	Maintenance  MaintenanceView   `json:"maintenance"`
	KillSwitches int               `json:"kill_switches"`
	Incidents    map[string]int64  `json:"open_incidents"` // severity -> count, plus "total"
	System       sysinfo.Report    `json:"system"`
	// Billing is platform billing (ADR-0021 Flow A) through contracts.Billing; absent without the billing module.
	Billing *BillingOverview `json:"billing,omitempty"`
}

// EventRate is the outbox write rate.
type EventRate struct {
	PerMinute     float64 `json:"per_minute"`
	WindowMinutes int     `json:"window_minutes"`
	InWindow      int64   `json:"in_window"`
	Last24h       int64   `json:"last_24h"`
}

// OutboxSummary is the overview's outbox block.
type OutboxSummary struct {
	Mode              string  `json:"mode"`
	Pending           int64   `json:"pending"`
	Failed            int64   `json:"failed"`
	DeadLetters       int64   `json:"dead_letters"`
	OldestPendingSec  float64 `json:"oldest_pending_seconds"`
	PublishedLastHour int64   `json:"published_last_hour"`
}

// JobSummary is the overview's job block.
type JobSummary struct {
	Pending          int     `json:"pending"`
	Running          int     `json:"running"`
	Failed           int     `json:"failed"`
	Dead             int     `json:"dead"`
	OldestDueSeconds float64 `json:"oldest_due_seconds"`
}

// ModuleHealthRow is one row of the module health matrix.
type ModuleHealthRow struct {
	ID                string         `json:"id"`
	Name              string         `json:"name"`
	Product           string         `json:"product"`
	Tier              module.Tier    `json:"tier"`
	Color             string         `json:"color"`
	Status            string         `json:"status" ts:"HealthStatus"`
	Details           map[string]any `json:"details,omitempty"`
	Enabled           int            `json:"enabled_tenants"`
	Disabled          int            `json:"disabled_tenants"`
	KilledGlobal      bool           `json:"killed_global"`
	KilledTenants     int            `json:"killed_tenants"`
	DeadLetters       int64          `json:"dead_letters"`
	JobsFailed        int64          `json:"jobs_failed"`
	JobsDead          int64          `json:"jobs_dead"`
	JobsPending       int64          `json:"jobs_pending"`
	MaintenanceExempt bool           `json:"maintenance_exempt"`
}

// IntegrationModes is the overview's integration block.
type IntegrationModes struct {
	Mode            string                  `json:"mode" ts:"'simulator' | 'live' | (string & {})"`
	Simulated       bool                    `json:"simulated"`
	BrainConfigured bool                    `json:"brain_configured"`
	Kinds           []integrations.KindInfo `json:"kinds"`
}

func (s *service) dropOverview() {
	s.overviewMu.Lock()
	s.overview = nil
	s.overviewMu.Unlock()
}

func (s *service) getOverview(ctx context.Context, fresh bool) (Overview, error) {
	st := s.settings(ctx)
	ttl := time.Duration(st.OverviewCacheSeconds) * time.Second
	now := time.Now()
	s.overviewMu.Lock()
	if !fresh && s.overview != nil && ttl > 0 && now.Sub(s.overviewAt) < ttl {
		ov := *s.overview
		s.overviewMu.Unlock()
		return ov, nil
	}
	s.overviewMu.Unlock()
	ov, err := s.buildOverview(ctx, st)
	if err != nil {
		return Overview{}, err
	}
	s.overviewMu.Lock()
	s.overview, s.overviewAt = &ov, now
	s.overviewMu.Unlock()
	return ov, nil
}

func (s *service) buildOverview(ctx context.Context, st Settings) (Overview, error) {
	now := s.now()
	ov := Overview{GeneratedAt: now, Incidents: map[string]int64{}}
	var deadBy map[string]int64
	var jobsBy map[string]map[string]int64
	err := s.inReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		if ov.Tenants, err = s.st.tenantCounts(ctx, tx); err != nil {
			return err
		}
		total := 0
		for _, n := range ov.Tenants {
			total += n
		}
		ov.Tenants["total"] = total
		if ov.OrdersToday, err = s.st.ordersSince(ctx, tx, clock.StartOfDayDhaka(now)); err != nil {
			return err
		}
		win := st.EventsRateWindowMinutes
		ov.Events.WindowMinutes = win
		if ov.Events.InWindow, err = s.st.eventsSince(ctx, tx, now.Add(-time.Duration(win)*time.Minute)); err != nil {
			return err
		}
		ov.Events.PerMinute = float64(ov.Events.InWindow) / float64(win)
		if ov.Events.Last24h, err = s.st.eventsSince(ctx, tx, now.Add(-24*time.Hour)); err != nil {
			return err
		}
		if deadBy, err = s.st.deadLettersByModule(ctx, tx); err != nil {
			return err
		}
		if jobsBy, err = s.st.jobsByModule(ctx, tx); err != nil {
			return err
		}
		inc, err := s.st.openIncidents(ctx, tx)
		if err != nil {
			return err
		}
		var tot int64
		for k, n := range inc {
			ov.Incidents[k] = n
			tot += n
		}
		ov.Incidents["total"] = tot
		return nil
	})
	if err != nil {
		return Overview{}, err
	}
	ob, err := s.d.Platform.Relay.Status(ctx)
	if err != nil {
		return Overview{}, err
	}
	ov.Outbox = OutboxSummary{Mode: ob.Mode, Pending: ob.Pending, Failed: ob.Retrying, DeadLetters: ob.DeadLetters,
		OldestPendingSec: ob.OldestPendingSec, PublishedLastHour: ob.PublishedLastHour}
	js, err := s.d.Jobs.Stats(ctx)
	if err != nil {
		return Overview{}, err
	}
	ov.Jobs = JobSummary{Pending: js.ByStatus[jobs.StatusPending], Running: js.ByStatus[jobs.StatusRunning],
		Failed: js.ByStatus[jobs.StatusFailed], Dead: js.ByStatus[jobs.StatusDead], OldestDueSeconds: js.OldestDueSeconds}
	sums, err := s.moduleSummaries(ctx, "")
	if err != nil {
		return Overview{}, err
	}
	for _, sm := range sums {
		man := sm.Manifest
		row := ModuleHealthRow{ID: man.ID, Name: man.Name, Product: man.Product, Tier: man.Tier, Color: man.Color,
			Status: sm.Health.Status, Details: sm.Health.Details, Enabled: sm.Enablement.Enabled, Disabled: sm.Enablement.Disabled,
			DeadLetters: deadBy[man.ID], JobsFailed: jobsBy[man.ID][jobs.StatusFailed], JobsDead: jobsBy[man.ID][jobs.StatusDead],
			JobsPending: jobsBy[man.ID][jobs.StatusPending], MaintenanceExempt: maintenanceExempt(st, man.ID)}
		for _, k := range sm.KillSwitches {
			if k.TenantID == nil {
				row.KilledGlobal = true
			} else {
				row.KilledTenants++
			}
			ov.KillSwitches++
		}
		ov.Modules = append(ov.Modules, row)
	}
	ov.Integrations = s.integrationModes()
	ov.Maintenance = s.maintenanceView(st)
	ov.System = s.d.Platform.System.Check(ctx)
	if ov.Billing, err = s.billingOverview(ctx); err != nil {
		s.d.Log.Warn("ops: billing overview unavailable", "err", err) // the overview never fails for one block
		ov.Billing = nil
	}
	return ov, nil
}

func (s *service) integrationModes() IntegrationModes {
	return IntegrationModes{Mode: s.d.Integr.Mode(), Simulated: s.d.Integr.Simulated(), BrainConfigured: s.d.Config.BrainURL != "",
		Kinds: s.d.Integr.Kinds()}
}
