package ops

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/settings"
)

// Settings is the decoded ops settings document (platform-wide: ops refuses
// a tenant layer). Every knob below is editable from the ops console itself.
type Settings struct {
	// Global maintenance mode (all /v1 and /public routes answer 503
	// maintenance, except /ops/v1, health probes and exempt modules).
	MaintenanceMode               bool     `json:"maintenance_mode" default:"false" doc:"Global maintenance mode: every /v1 and /public route answers 503 maintenance (except /ops/v1, /healthz, /readyz, /metrics and maintenance_exempt_modules)."`
	MaintenanceMessage            string   `json:"maintenance_message" min:"1" max:"500" default:"Owletly is undergoing scheduled maintenance. Please try again in a few minutes." doc:"Message returned in the 503 maintenance problem (shown by the console and checkout pages)."`
	MaintenanceUntil              string   `json:"maintenance_until" max:"40" pattern:"^$|^\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}(\\.\\d+)?(Z|[+-]\\d{2}:\\d{2})$" default:"" doc:"Optional RFC 3339 end of the window (e.g. 2026-11-22T03:00:00+06:00); maintenance ends by itself afterwards. Empty = until switched off."` // RFC 3339; "" = until switched off
	MaintenanceRetryAfterSeconds  int      `json:"maintenance_retry_after_seconds" min:"0" max:"86400" default:"300" doc:"Retry-After header (seconds) on 503 maintenance responses; 0 omits it."`
	MaintenanceExemptModules      []string `json:"maintenance_exempt_modules" max:"20" unique:"true" elem.pattern:"^[a-z][a-z0-9]{1,30}$" default:"identity" doc:"Modules that keep serving during maintenance. Must include identity (operators sign in through it to end maintenance); ops is always exempt."`
	MaintenanceAllowPlatformAdmin bool     `json:"maintenance_allow_platform_admins" default:"true" doc:"Platform admins' own /v1 requests pass during maintenance (post-maintenance smoke tests)."`
	MaintenanceBlockHooks         bool     `json:"maintenance_block_hooks" default:"false" doc:"Also answer 503 on /hooks (providers retry later). Off: webhooks keep being verified and persisted (D-059)."`
	MaintenanceAllowedTenantIDs   []string `json:"maintenance_allowed_tenant_ids" max:"50" unique:"true" elem.pattern:"^[0-9a-fA-F-]{36}$" elem.format:"uuid" default:"" doc:"Workspaces exempt from maintenance (e.g. an internal test tenant used to verify the release)."`

	// Kill switches and incidents.
	AutoIncidentOnKillSwitch     bool     `json:"auto_incident_on_kill_switch" default:"true" doc:"Engaging a kill switch without an incident code opens a DRAFT incident linked to the switch."`
	AutoIncidentSeverity         string   `json:"auto_incident_severity" enum:"sev1,sev2,sev3,sev4" default:"sev3" doc:"Severity of auto-opened draft incidents."`
	RequireIncidentForGlobalKill bool     `json:"require_incident_for_global_kill" default:"false" doc:"Global kill switches need an open incident code (incident_code or INC-NNNN in the reason) or approved_by naming a second operator (two-person rule, security.md §3.5)."`
	KillSwitchProtectedModules   []string `json:"kill_switch_protected_modules" max:"20" unique:"true" elem.pattern:"^[a-z][a-z0-9]{1,30}$" default:"" doc:"Extra modules that can never be killed or disabled. identity and ops are always protected (D-064)."`

	// Audit and privacy.
	AuditRetentionDays           int  `json:"audit_retention_days" max:"3650" doc:"How long platform.audit_log rows are kept (daily ops.audit_retention job). At least 7 years (security.md §6.3): platform.prune_audit_log never deletes younger rows."`
	AuditTenantDataReads         bool `json:"audit_tenant_data_reads" default:"true" doc:"Audit (ops.tenant_data.viewed) every operator read of one tenant's data through /ops/v1."`
	TenantReadAuditWindowSeconds int  `json:"tenant_read_audit_window_seconds" min:"0" max:"86400" default:"300" doc:"De-duplicate tenant-data read audits per operator, tenant and resource within this window (0 = audit every read)."`
	SecretMaskVisibleChars       int  `json:"secret_mask_visible_chars" min:"0" max:"4" default:"4" doc:"Trailing characters of a secret shown in masked values (only for secrets of 12+ characters)."`

	// Operators listed here (email or user id) get read-only ops permissions.
	ReadOnlyOperators []string `json:"read_only_operators" max:"200" unique:"true" elem.min:"3" elem.max:"254" default:"" doc:"Platform admins (email or user id) restricted to read-only ops permissions (ops.*.read)."`

	// Console behaviour.
	OverviewCacheSeconds     int `json:"overview_cache_seconds" min:"0" max:"300" default:"10" doc:"Cache GET /ops/v1/overview for this many seconds (0 = always live)."`
	HealthTimeoutMillis      int `json:"health_timeout_ms" min:"100" max:"30000" default:"2000" doc:"Per-module timeout for Health() in the module list and overview."`
	EventsRateWindowMinutes  int `json:"events_rate_window_minutes" min:"1" max:"60" default:"5" doc:"Window used for the overview's events/min rate."`
	KBIndexTTLSeconds        int `json:"kb_index_ttl_seconds" min:"0" max:"3600" default:"60" doc:"How long the knowledge-base index is cached (ops.reindex_kb rebuilds it now)."`
	KBMaxFileBytes           int `json:"kb_max_file_bytes" min:"1024" max:"16777216" default:"2097152" doc:"Largest knowledge-base file served."`
	KBMaxFiles               int `json:"kb_max_files" min:"10" max:"100000" default:"5000" doc:"Maximum knowledge-base entries indexed."`
	OwnerProvisioningTimeout int `json:"owner_provisioning_timeout_ms" min:"1000" max:"60000" default:"10000" doc:"Timeout of the identity call that creates a new tenant's owner."`
}

// settings loads the effective ops settings (global layer only). A store
// failure falls back to the defaults so the control plane keeps rendering;
// authorization and safety policy use loadSettings and fail closed instead.
func (s *service) settings(ctx context.Context) Settings {
	st, err := s.loadSettings(ctx)
	if err != nil {
		s.d.Log.Error("ops: settings unavailable; using defaults", "err", err)
	}
	return st
}

// loadSettings decodes the ops settings over the defaults. A stored value
// that no longer decodes (a layer written by an older build, or by hand)
// keeps its default while EVERY OTHER field keeps its stored value: dropping
// the whole document used to give read-only operators full rights and switch
// off the two-person rule, protected modules and maintenance mode. Only a
// store failure is an error (the defaults are returned with it).
func (s *service) loadSettings(ctx context.Context) (Settings, error) {
	st := defaultSettings()
	err := s.d.Settings.Decode(ctx, uuid.Nil, ModuleID, &st)
	var typeErr *json.UnmarshalTypeError
	switch {
	case err == nil:
	case errors.As(err, &typeErr):
		s.d.Log.Warn("ops: a stored ops setting does not decode; it keeps its default until the layer is repaired",
			"field", typeErr.Field, "err", err)
	default:
		return defaultSettings().normalized(), err
	}
	return st.normalized(), nil
}

// policySettings is loadSettings for decisions that must not fall back to
// permissive defaults (kill-switch policy, protected modules): 503 when the
// settings store is unavailable.
func (s *service) policySettings(ctx context.Context) (Settings, error) {
	st, err := s.loadSettings(ctx)
	if err != nil {
		return st, apperr.Unavailable("settings_unavailable", "ops settings could not be read; retry shortly").Wrap(err)
	}
	return st, nil
}

// settingsOptions add to the tags the audit floor of actions.go, and identity as a module that must stay exempt from
// maintenance (operators sign in through it to end maintenance).
var settingsOptions = []settings.Option{
	settings.Merge("audit_retention_days", map[string]any{"minimum": AuditRetentionFloorDays}),
	settings.Default("audit_retention_days", AuditRetentionFloorDays),
	settings.Merge("maintenance_exempt_modules", map[string]any{"contains": map[string]any{"const": identityModuleID}}),
}

// defaultSettings is Settings with its defaults: a fresh value each time, since Decode reuses the arrays of its slices.
func defaultSettings() Settings { return settings.DefaultsOf[Settings](settingsOptions...) }

// normalized clamps values a stale stored layer might carry outside today's schema.
func (st Settings) normalized() Settings {
	d := defaultSettings()
	if st.HealthTimeoutMillis <= 0 {
		st.HealthTimeoutMillis = d.HealthTimeoutMillis
	}
	if st.EventsRateWindowMinutes <= 0 {
		st.EventsRateWindowMinutes = d.EventsRateWindowMinutes
	}
	if st.KBMaxFileBytes <= 0 {
		st.KBMaxFileBytes = d.KBMaxFileBytes
	}
	if st.KBMaxFiles <= 0 {
		st.KBMaxFiles = d.KBMaxFiles
	}
	if st.OwnerProvisioningTimeout <= 0 {
		st.OwnerProvisioningTimeout = d.OwnerProvisioningTimeout
	}
	if st.AuditRetentionDays < AuditRetentionFloorDays { // a layer stored before the 7-year floor (BUG-0132)
		st.AuditRetentionDays = d.AuditRetentionDays
	}
	if st.AutoIncidentSeverity == "" {
		st.AutoIncidentSeverity = d.AutoIncidentSeverity
	}
	if strings.TrimSpace(st.MaintenanceMessage) == "" {
		st.MaintenanceMessage = d.MaintenanceMessage
	}
	return st
}

// maintenanceActive reports whether maintenance is on at now (honours maintenance_until).
func (st Settings) maintenanceActive(now time.Time) bool {
	if !st.MaintenanceMode {
		return false
	}
	if st.MaintenanceUntil == "" {
		return true
	}
	until, err := time.Parse(time.RFC3339, st.MaintenanceUntil)
	if err != nil {
		return true // malformed end: stay in maintenance rather than silently re-open
	}
	return now.Before(until)
}
