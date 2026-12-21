package ops

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Settings is the decoded ops settings document (platform-wide: ops refuses
// a tenant layer). Every knob below is editable from the ops console itself.
type Settings struct {
	// Global maintenance mode (all /v1 and /public routes answer 503
	// maintenance, except /ops/v1, health probes and exempt modules).
	MaintenanceMode               bool     `json:"maintenance_mode"`
	MaintenanceMessage            string   `json:"maintenance_message"`
	MaintenanceUntil              string   `json:"maintenance_until"` // RFC 3339; "" = until switched off
	MaintenanceRetryAfterSeconds  int      `json:"maintenance_retry_after_seconds"`
	MaintenanceExemptModules      []string `json:"maintenance_exempt_modules"`
	MaintenanceAllowPlatformAdmin bool     `json:"maintenance_allow_platform_admins"`
	MaintenanceBlockHooks         bool     `json:"maintenance_block_hooks"`
	MaintenanceAllowedTenantIDs   []string `json:"maintenance_allowed_tenant_ids"`

	// Kill switches and incidents.
	AutoIncidentOnKillSwitch     bool     `json:"auto_incident_on_kill_switch"`
	AutoIncidentSeverity         string   `json:"auto_incident_severity"`
	RequireIncidentForGlobalKill bool     `json:"require_incident_for_global_kill"`
	KillSwitchProtectedModules   []string `json:"kill_switch_protected_modules"`

	// Audit and privacy.
	AuditRetentionDays           int  `json:"audit_retention_days"`
	AuditTenantDataReads         bool `json:"audit_tenant_data_reads"`
	TenantReadAuditWindowSeconds int  `json:"tenant_read_audit_window_seconds"`
	SecretMaskVisibleChars       int  `json:"secret_mask_visible_chars"`

	// Operators listed here (email or user id) get read-only ops permissions.
	ReadOnlyOperators []string `json:"read_only_operators"`

	// Console behaviour.
	OverviewCacheSeconds     int `json:"overview_cache_seconds"`
	HealthTimeoutMillis      int `json:"health_timeout_ms"`
	EventsRateWindowMinutes  int `json:"events_rate_window_minutes"`
	KBIndexTTLSeconds        int `json:"kb_index_ttl_seconds"`
	KBMaxFileBytes           int `json:"kb_max_file_bytes"`
	KBMaxFiles               int `json:"kb_max_files"`
	OwnerProvisioningTimeout int `json:"owner_provisioning_timeout_ms"`
}

// Defaults (manifest Settings.Defaults). They must satisfy settingsSchema —
// the platform refuses to start otherwise (settings.Store.Register).
var settingsDefaults = map[string]any{
	"maintenance_mode":                  false,
	"maintenance_message":               "Owletly is undergoing scheduled maintenance. Please try again in a few minutes.",
	"maintenance_until":                 "",
	"maintenance_retry_after_seconds":   300,
	"maintenance_exempt_modules":        []any{"identity"},
	"maintenance_allow_platform_admins": true,
	"maintenance_block_hooks":           false,
	"maintenance_allowed_tenant_ids":    []any{},

	"auto_incident_on_kill_switch":     true,
	"auto_incident_severity":           "sev3",
	"require_incident_for_global_kill": false,
	"kill_switch_protected_modules":    []any{},

	"audit_retention_days":             AuditRetentionFloorDays,
	"audit_tenant_data_reads":          true,
	"tenant_read_audit_window_seconds": 300,
	"secret_mask_visible_chars":        4,

	"read_only_operators": []any{},

	"overview_cache_seconds":        10,
	"health_timeout_ms":             2000,
	"events_rate_window_minutes":    5,
	"kb_index_ttl_seconds":          60,
	"kb_max_file_bytes":             2 << 20,
	"kb_max_files":                  5000,
	"owner_provisioning_timeout_ms": 10000,
}

var moduleIDPattern = "^[a-z][a-z0-9]{1,30}$"

func boolS(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }

func intS(min, max int64, desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": min, "maximum": max, "description": desc}
}

var settingsSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"properties": map[string]any{
		"maintenance_mode": boolS("Global maintenance mode: every /v1 and /public route answers 503 maintenance " +
			"(except /ops/v1, /healthz, /readyz, /metrics and maintenance_exempt_modules)."),
		"maintenance_message": map[string]any{"type": "string", "minLength": 1, "maxLength": 500,
			"description": "Message returned in the 503 maintenance problem (shown by the console and checkout pages)."},
		"maintenance_until": map[string]any{"type": "string", "maxLength": 40,
			"pattern":     `^$|^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$`,
			"description": "Optional RFC 3339 end of the window (e.g. 2026-11-22T03:00:00+06:00); maintenance ends by itself afterwards. Empty = until switched off."},
		"maintenance_retry_after_seconds": intS(0, 86400, "Retry-After header (seconds) on 503 maintenance responses; 0 omits it."),
		"maintenance_exempt_modules": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 20,
			"items":       map[string]any{"type": "string", "pattern": moduleIDPattern},
			"contains":    map[string]any{"const": identityModuleID},
			"description": "Modules that keep serving during maintenance. Must include identity (operators sign in through it to end maintenance); ops is always exempt."},
		"maintenance_allow_platform_admins": boolS("Platform admins' own /v1 requests pass during maintenance (post-maintenance smoke tests)."),
		"maintenance_block_hooks":           boolS("Also answer 503 on /hooks (providers retry later). Off: webhooks keep being verified and persisted (D-059)."),
		"maintenance_allowed_tenant_ids": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 50,
			"items":       map[string]any{"type": "string", "format": "uuid", "pattern": "^[0-9a-fA-F-]{36}$"},
			"description": "Workspaces exempt from maintenance (e.g. an internal test tenant used to verify the release)."},

		"auto_incident_on_kill_switch": boolS("Engaging a kill switch without an incident code opens a DRAFT incident linked to the switch."),
		"auto_incident_severity": map[string]any{"type": "string", "enum": []any{"sev1", "sev2", "sev3", "sev4"},
			"description": "Severity of auto-opened draft incidents."},
		"require_incident_for_global_kill": boolS("Global kill switches need an open incident code (incident_code or INC-NNNN in the reason) " +
			"or approved_by naming a second operator (two-person rule, security.md §3.5)."),
		"kill_switch_protected_modules": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 20,
			"items":       map[string]any{"type": "string", "pattern": moduleIDPattern},
			"description": "Extra modules that can never be killed or disabled. identity and ops are always protected (D-064)."},

		"audit_retention_days": intS(AuditRetentionFloorDays, 3650, "How long platform.audit_log rows are kept (daily ops.audit_retention "+
			"job). At least 7 years (security.md §6.3): platform.prune_audit_log never deletes younger rows."),
		"audit_tenant_data_reads": boolS("Audit (ops.tenant_data.viewed) every operator read of one tenant's data through /ops/v1."),
		"tenant_read_audit_window_seconds": intS(0, 86400,
			"De-duplicate tenant-data read audits per operator, tenant and resource within this window (0 = audit every read)."),
		"secret_mask_visible_chars": intS(0, 4, "Trailing characters of a secret shown in masked values (only for secrets of 12+ characters)."),

		"read_only_operators": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 200,
			"items":       map[string]any{"type": "string", "minLength": 3, "maxLength": 254},
			"description": "Platform admins (email or user id) restricted to read-only ops permissions (ops.*.read)."},

		"overview_cache_seconds":        intS(0, 300, "Cache GET /ops/v1/overview for this many seconds (0 = always live)."),
		"health_timeout_ms":             intS(100, 30000, "Per-module timeout for Health() in the module list and overview."),
		"events_rate_window_minutes":    intS(1, 60, "Window used for the overview's events/min rate."),
		"kb_index_ttl_seconds":          intS(0, 3600, "How long the knowledge-base index is cached (ops.reindex_kb rebuilds it now)."),
		"kb_max_file_bytes":             intS(1024, 16<<20, "Largest knowledge-base file served."),
		"kb_max_files":                  intS(10, 100000, "Maximum knowledge-base entries indexed."),
		"owner_provisioning_timeout_ms": intS(1000, 60000, "Timeout of the identity call that creates a new tenant's owner."),
	},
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

func defaultSettings() Settings {
	return Settings{
		MaintenanceMessage: settingsDefaults["maintenance_message"].(string), MaintenanceRetryAfterSeconds: 300,
		MaintenanceExemptModules: []string{"identity"}, MaintenanceAllowPlatformAdmin: true,
		AutoIncidentOnKillSwitch: true, AutoIncidentSeverity: "sev3", AuditRetentionDays: AuditRetentionFloorDays,
		AuditTenantDataReads: true, TenantReadAuditWindowSeconds: 300, SecretMaskVisibleChars: 4,
		OverviewCacheSeconds: 10, HealthTimeoutMillis: 2000, EventsRateWindowMinutes: 5, KBIndexTTLSeconds: 60,
		KBMaxFileBytes: 2 << 20, KBMaxFiles: 5000, OwnerProvisioningTimeout: 10000,
	}
}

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
