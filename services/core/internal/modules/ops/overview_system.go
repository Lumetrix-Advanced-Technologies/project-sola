package ops

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/sysinfo"
	"github.com/patihash/owletly/core/internal/platform/telemetry"
)

// ---------------------------------------------------------------------------
// System & metrics
// ---------------------------------------------------------------------------

// SystemView is GET /ops/v1/system.
type SystemView struct {
	sysinfo.Report
	RelayMode        string                `json:"relay_mode" ts:"?"`
	IntegrationsMode string                `json:"integrations_mode" ts:"?"`
	Modules          []string              `json:"modules" ts:"?"`
	Ports            []ports.Info          `json:"ports" ts:"?"`
	JobKinds         []jobs.KindInfo       `json:"job_kinds" ts:"?"`
	Consumers        []events.ConsumerInfo `json:"consumers" ts:"?"`
	Maintenance      MaintenanceView       `json:"maintenance" ts:"?"`
	KBAvailable      bool                  `json:"kb_available" ts:"?"`
	// Env is OWLETLY_ENV, Alpha the OWLETLY_ALPHA acknowledgement, and Disposable reports a stack that can never be
	// the internet-facing one (config.Disposable: dev/test, or a production copy in simulator mode on a reserved test
	// domain). The E2E suite refuses an OWLETLY_ENV=prod stack that is not disposable (kb/runbooks/e2e.md, 2026-12-07).
	Env        string `json:"env" ts:"?"`
	Alpha      bool   `json:"alpha" ts:"?"`
	Disposable bool   `json:"disposable" ts:"?"`
	// AI is what owletly-brain reports it runs (beta D4): the server's AI profile and the committed model review
	// behind it, so the operator sees whether llm_enabled may be switched on for a consenting workspace.
	AI AIDeployment `json:"ai" ts:"?"`
}

// AIDeployment is SystemView.ai: owletly-brain's deployment report (GET /v1/info → deployment), or why there is none.
type AIDeployment struct {
	BrainConfigured bool `json:"brain_configured"`
	brain.Deployment
	// ModelReviewAccepted: a valid accepted review exists for the profile the server runs (brain.Deployment.ReviewAccepted:
	// never without a profile, never another profile's; kb/runbooks/ai-models.md §4.6).
	ModelReviewAccepted bool   `json:"model_review_accepted" ts:"?"`
	Error               string `json:"error,omitempty"`
}

// aiDeploymentTimeout bounds the brain call of GET /ops/v1/system (the page refreshes every 15 s).
const aiDeploymentTimeout = 3 * time.Second

func (s *service) aiDeployment(ctx context.Context) AIDeployment {
	out := AIDeployment{BrainConfigured: s.d.Config.BrainURL != ""}
	if !out.BrainConfigured || s.d.Integr == nil {
		return out
	}
	rep, ok := s.d.Integr.Brain().(brain.DeploymentReporter)
	if !ok {
		out.Error = "the brain client cannot report owletly-brain's deployment"
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, aiDeploymentTimeout)
	defer cancel()
	d, err := rep.Deployment(ctx)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	out.Deployment, out.ModelReviewAccepted = d, d.ReviewAccepted()
	return out
}

func (s *service) system(ctx context.Context) SystemView {
	_, kbErr := s.kb.rootDir()
	consumers := s.d.Platform.Relay.Consumers()
	if consumers == nil {
		consumers = []events.ConsumerInfo{}
	}
	return SystemView{Report: s.d.Platform.System.Check(ctx), RelayMode: s.d.Platform.Relay.Mode(), IntegrationsMode: s.d.Integr.Mode(),
		Modules: s.reg.IDs(), Ports: s.d.Ports.List(), JobKinds: s.d.Jobs.Kinds(), Consumers: consumers,
		Maintenance: s.maintenanceView(s.settings(ctx)), KBAvailable: kbErr == nil,
		Env: s.d.Config.Env, Alpha: s.d.Config.Alpha, Disposable: s.d.Config.Disposable(), AI: s.aiDeployment(ctx)}
}

// MetricsSummary is GET /ops/v1/metrics/summary.
type MetricsSummary struct {
	GeneratedAt time.Time          `json:"generated_at"`
	Samples     []telemetry.Sample `json:"samples"`
	Totals      map[string]float64 `json:"totals"` // metric name -> sum over label sets
}

func (s *service) metricsSummary(prefixes []string) (MetricsSummary, error) {
	samples, err := s.d.Metrics.Summary(prefixes...)
	if err != nil {
		return MetricsSummary{}, err
	}
	if samples == nil {
		samples = []telemetry.Sample{}
	}
	tot := map[string]float64{}
	for _, smp := range samples {
		tot[smp.Name] += smp.Value
	}
	return MetricsSummary{GeneratedAt: s.now(), Samples: samples, Totals: tot}, nil
}

// ---------------------------------------------------------------------------
// Maintenance
// ---------------------------------------------------------------------------

// MaintenanceView is the maintenance state.
type MaintenanceView struct {
	Enabled             bool     `json:"enabled"` // the setting
	Active              bool     `json:"active"`  // enabled and not past maintenance_until
	Message             string   `json:"message"`
	Until               string   `json:"until"`
	RetryAfterSeconds   int      `json:"retry_after_seconds"`
	ExemptModules       []string `json:"exempt_modules"`
	AllowPlatformAdmins bool     `json:"allow_platform_admins"`
	BlockHooks          bool     `json:"block_hooks"`
	AllowedTenantIDs    []string `json:"allowed_tenant_ids"`
	// Enforcement: authenticated /v1 traffic is always covered (authenticator
	// decorator); /public and /hooks only once the platform router calls the
	// ops guard (guard_wired becomes true on its first such call).
	GuardWired bool `json:"guard_wired"`
}

func (s *service) maintenanceView(st Settings) MaintenanceView {
	v := MaintenanceView{Enabled: st.MaintenanceMode, Active: st.maintenanceActive(s.now()), Message: st.MaintenanceMessage,
		Until: st.MaintenanceUntil, RetryAfterSeconds: st.MaintenanceRetryAfterSeconds,
		ExemptModules: append([]string{}, st.MaintenanceExemptModules...), AllowPlatformAdmins: st.MaintenanceAllowPlatformAdmin,
		BlockHooks: st.MaintenanceBlockHooks, AllowedTenantIDs: append([]string{}, st.MaintenanceAllowedTenantIDs...)}
	if s.guard != nil {
		v.GuardWired = s.guard.wired.Load()
	}
	if v.Active {
		s.maintenanceGauge.WithLabelValues().Set(1)
	} else {
		s.maintenanceGauge.WithLabelValues().Set(0)
	}
	return v
}

// MaintenanceInput is PUT /ops/v1/maintenance.
type MaintenanceInput struct {
	// Enabled is required: as a plain bool, a body that only changed the
	// message switched maintenance off for everyone.
	Enabled           *bool   `json:"enabled" ts:"!"`
	Message           *string `json:"message,omitempty"`
	Until             *string `json:"until,omitempty"`
	RetryAfterSeconds *int    `json:"retry_after_seconds,omitempty"`
	Reason            string  `json:"reason,omitempty"`
}

func (s *service) setMaintenance(ctx context.Context, in MaintenanceInput) (MaintenanceView, error) {
	if in.Enabled == nil {
		return MaintenanceView{}, apperr.Invalid("enabled required",
			apperr.Field("enabled", "required", "true to switch maintenance on (or keep it on), false to switch it off"))
	}
	vals := map[string]any{"maintenance_mode": *in.Enabled}
	if in.Message != nil {
		vals["maintenance_message"] = *in.Message
	}
	if in.Until != nil {
		vals["maintenance_until"] = *in.Until
	}
	if in.RetryAfterSeconds != nil {
		vals["maintenance_retry_after_seconds"] = *in.RetryAfterSeconds
	}
	if _, err := s.putSettings(ctx, ModuleID, nil, PutSettingsInput{Values: vals, Reason: in.Reason}, true); err != nil {
		return MaintenanceView{}, err
	}
	return s.maintenanceView(s.settings(ctx)), nil
}

// ---------------------------------------------------------------------------
// Integrations
// ---------------------------------------------------------------------------

// ProviderStatus is one declared integration for a scope.
type ProviderStatus struct {
	Key         string         `json:"key"` // "courier.steadfast"
	Kind        string         `json:"kind"`
	Name        string         `json:"name"`
	Mode        string         `json:"mode" ts:"'simulator' | 'live' | 'not_configured' | 'local' | (string & {})"` // simulator | live | not_configured | local
	Configured  bool           `json:"configured"`
	Credentials []MaskedSecret `json:"credentials"`
}

// MaskedSecret is a credential's presence and masked value.
type MaskedSecret struct {
	Path       string `json:"path"`
	Configured bool   `json:"configured"`
	Masked     string `json:"masked,omitempty"`
}

// ModuleIntegrations lists a module's declared integrations.
type ModuleIntegrations struct {
	ModuleID         string           `json:"module_id"`
	Providers        []ProviderStatus `json:"providers"`
	OtherCredentials []MaskedSecret   `json:"other_credentials"`
}

// TenantIntegrations is one row of the per-tenant matrix.
type TenantIntegrations struct {
	TenantID  uuid.UUID         `json:"tenant_id"`
	Slug      string            `json:"slug"`
	Name      string            `json:"name"`
	Status    string            `json:"status"`
	Providers map[string]string `json:"providers"` // key -> mode
	// Payments is each payment provider's state for the tenant: "ready (<mode>)" or why it cannot take a payment
	// (contracts.PaymentReason*). Absent without the payments module.
	Payments map[string]string `json:"payments,omitempty"`
}

// IntegrationsView is GET /ops/v1/integrations.
type IntegrationsView struct {
	IntegrationModes
	TenantID   *uuid.UUID           `json:"tenant_id"`
	Modules    []ModuleIntegrations `json:"modules"`
	Tenants    []TenantIntegrations `json:"tenants,omitempty"`
	NextCursor *string              `json:"next_cursor,omitempty" ts:"null"`
	// PaymentProviders (tenant view only): country-pack availability, enablement, readiness, mode and the masked
	// presence of the merchant's credentials per payment provider (ADR-0021 §10).
	PaymentProviders []PaymentProviderView `json:"payment_providers,omitempty" ts:"OpsPaymentProvider[]"`
	// PaymentProviderOverride (tenant view only, when payments offers contracts.PaymentProviderOverrides): the
	// operator's override of the tenant's payment providers and the providers an override may keep (its country
	// pack's, never others). Set and cleared with payments' actions payments.set_provider_override /
	// payments.clear_provider_override (a reason each). Added 2026-12-18 (BUG-0481).
	PaymentProviderOverride *contracts.PaymentProviderOverride `json:"payment_provider_override,omitempty"`
}

// providerAliases are extra tokens that tie a secret to a provider.
var providerAliases = map[string][]string{
	"messenger": {"meta", "page", "messenger"},
	"instagram": {"meta", "instagram", "ig"},
	"whatsapp":  {"whatsapp", "wa"},
	"meta":      {"meta", "ads"},
	"gateway":   {"gateway", "telephony"},
}

func secretMatchesProvider(path, provider string) bool {
	tokens := strings.FieldsFunc(strings.ToLower(path), func(r rune) bool { return r == '.' || r == '_' || r == '-' })
	names := append([]string{strings.ToLower(provider)}, providerAliases[strings.ToLower(provider)]...)
	for _, t := range tokens {
		for _, n := range names {
			if t == n {
				return true
			}
		}
	}
	return false
}

// moduleIntegrations evaluates one module's integrations for an effective doc.
func (s *service) moduleIntegrations(man module.Manifest, eff map[string]any, vis int) ModuleIntegrations {
	paths := secretPaths(man.Settings.Schema)
	fields := secretFields(eff, paths)
	masked := maskDoc(eff, paths, vis)
	maskedOf := func(path string) string {
		var cur any = masked
		for _, seg := range strings.Split(path, ".") {
			m, ok := cur.(map[string]any)
			if !ok {
				return ""
			}
			cur = m[seg]
		}
		v, _ := cur.(string)
		return v
	}
	used := map[string]bool{}
	mi := ModuleIntegrations{ModuleID: man.ID, Providers: []ProviderStatus{}, OtherCredentials: []MaskedSecret{}}
	for _, key := range man.Integrations {
		kind, name, _ := strings.Cut(key, ".")
		ps := ProviderStatus{Key: key, Kind: kind, Name: name, Credentials: []MaskedSecret{}}
		for _, f := range fields {
			if secretMatchesProvider(f.Path, name) {
				used[f.Path] = true
				ps.Credentials = append(ps.Credentials, MaskedSecret{Path: f.Path, Configured: f.Configured, Masked: maskedOf(f.Path)})
				if f.Configured {
					ps.Configured = true
				}
			}
		}
		switch {
		case kind == integrations.KindBrain:
			ps.Mode = "local"
			if s.d.Config.BrainURL != "" {
				ps.Mode, ps.Configured = "live", true
			}
		case s.d.Integr.Simulated():
			ps.Mode = "simulator"
		case ps.Configured:
			ps.Mode = "live"
		default:
			ps.Mode = "not_configured"
		}
		mi.Providers = append(mi.Providers, ps)
	}
	for _, f := range fields {
		if !used[f.Path] {
			mi.OtherCredentials = append(mi.OtherCredentials, MaskedSecret{Path: f.Path, Configured: f.Configured, Masked: maskedOf(f.Path)})
		}
	}
	return mi
}

func (s *service) integrationsView(ctx context.Context, tenantID *uuid.UUID, after *tenantCursor, limit int, reason string) (IntegrationsView, error) {
	st := s.settings(ctx)
	v := IntegrationsView{IntegrationModes: s.integrationModes(), TenantID: tenantID, Modules: []ModuleIntegrations{}}
	scope := uuid.Nil
	if tenantID != nil {
		if err := s.inReadTx(ctx, func(tx pgx.Tx) error { return s.requireTenant(ctx, tx, tenantID) }); err != nil {
			return v, err
		}
		scope = *tenantID
	}
	mans := s.reg.Manifests()
	for _, man := range mans {
		if len(man.Integrations) == 0 {
			continue
		}
		eff, err := s.d.Settings.Effective(ctx, scope, man.ID)
		if err != nil {
			return v, err
		}
		v.Modules = append(v.Modules, s.moduleIntegrations(man, eff, st.SecretMaskVisibleChars))
	}
	if tenantID != nil {
		v.PaymentProviders = s.paymentProviders(ctx, *tenantID, v.Modules)
		v.PaymentProviderOverride = s.paymentProviderOverride(ctx, *tenantID)
		return v, s.viewedTenantData(ctx, *tenantID, "integrations", "", reason)
	}
	rows, err := s.listTenants(ctx, "", "", after, limit+1)
	if err != nil {
		return v, err
	}
	if len(rows) > limit {
		c := encodeTenantCursor(rows[limit-1].CreatedAt, rows[limit-1].ID)
		v.NextCursor = &c
		rows = rows[:limit]
	}
	v.Tenants = []TenantIntegrations{}
	for _, t := range rows {
		ti := TenantIntegrations{TenantID: t.ID, Slug: t.Slug, Name: t.Name, Status: t.Status, Providers: map[string]string{}}
		for _, man := range mans {
			if len(man.Integrations) == 0 {
				continue
			}
			eff, err := s.d.Settings.Effective(ctx, t.ID, man.ID)
			if err != nil {
				return v, err
			}
			for _, p := range s.moduleIntegrations(man, eff, 0).Providers {
				ti.Providers[p.Key] = p.Mode
			}
		}
		ti.Payments = s.paymentStates(ctx, t.ID)
		v.Tenants = append(v.Tenants, ti)
	}
	sort.SliceStable(v.Modules, func(i, j int) bool { return v.Modules[i].ModuleID < v.Modules[j].ModuleID })
	return v, nil
}
