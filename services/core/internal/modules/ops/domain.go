package ops

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/incidents"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

// ModuleID is ops's module id.
const ModuleID = "ops"

// Permissions. /ops/v1 is already platform-admin only (router); these keys
// let ops grant read-only operators (setting read_only_operators) a subset.
// Read keys end in ".read" so rbac treats them as read-only.
const (
	PermOverviewRead    = "ops.overview.read"
	PermModuleRead      = "ops.module.read"
	PermSettingsRead    = "ops.settings.read"
	PermSettingsWrite   = "ops.settings.write"
	PermFlagRead        = "ops.flag.read"
	PermFlagWrite       = "ops.flag.write"
	PermActionRun       = "ops.action.run"
	PermKillSwitch      = "ops.kill_switch.manage"
	PermMaintenance     = "ops.maintenance.manage"
	PermTenantRead      = "ops.tenant.read"
	PermTenantManage    = "ops.tenant.manage"
	PermJobRead         = "ops.job.read"
	PermJobManage       = "ops.job.manage"
	PermEventRead       = "ops.event.read"
	PermEventReplay     = "ops.event.replay"
	PermAuditRead       = "ops.audit.read"
	PermIncidentRead    = "ops.incident.read"
	PermIncidentManage  = "ops.incident.manage"
	PermKBRead          = "ops.kb.read"
	PermSystemRead      = "ops.system.read"
	PermIntegrationRead = "ops.integration.read"
)

var permissions = []module.Permission{
	{Key: PermOverviewRead, Description: "View the platform overview (tenants, orders, events, queues, module health)"},
	{Key: PermModuleRead, Description: "View module manifests, health, events, jobs and metrics"},
	{Key: PermSettingsRead, Description: "View module settings (secrets always masked)"},
	{Key: PermSettingsWrite, Description: "Change module settings (global or per tenant)"},
	{Key: PermFlagRead, Description: "View feature flags"},
	{Key: PermFlagWrite, Description: "Set or clear feature flag overrides"},
	{Key: PermActionRun, Description: "Run module actions (dangerous ones need confirm=true)"},
	{Key: PermKillSwitch, Description: "Engage and release module kill switches"},
	{Key: PermMaintenance, Description: "Switch global maintenance mode on or off"},
	{Key: PermTenantRead, Description: "View tenants, their modules and usage"},
	{Key: PermTenantManage, Description: "Create tenants, suspend/reactivate them and toggle their modules"},
	{Key: PermBillingRead, Description: "View Owletly's own subscription revenue by holder account and the VAT / GST on it (reports, CSV)"},
	{Key: PermJobRead, Description: "View background jobs"},
	{Key: PermJobManage, Description: "Retry or cancel background jobs"},
	{Key: PermEventRead, Description: "View the outbox, dead letters and recent events"},
	{Key: PermEventReplay, Description: "Replay dead-lettered events and retry failing outbox rows"},
	{Key: PermAuditRead, Description: "Read the audit log"},
	{Key: PermIncidentRead, Description: "View incidents"},
	{Key: PermIncidentManage, Description: "Open, update and resolve incidents"},
	{Key: PermKBRead, Description: "Read the knowledge base"},
	{Key: PermSystemRead, Description: "View system status and metrics"},
	{Key: PermIntegrationRead, Description: "View integration modes and credential presence (masked)"},
	{Key: PermEduRead, Description: "View the owlEDU academy content (drafts included) and learning statistics"},
	{Key: PermTrainingExport, Description: "Run the de-identified training-data export (consented first-party records of opted-in workspaces only; audited, at most 3 a day)"},
	{Key: PermEduManage, Description: "Author the owlEDU academy: create, edit, publish, reorder and delete courses and lessons; install the starter academy"},
}

// Flags.
const (
	FlagTenantDataViewEvents = "ops.tenant_data_view_events"
	FlagIncidentTimelineSync = "ops.incident_timeline_sync"
	FlagTenantCreation       = "ops.tenant_creation"
)

// Actions.
const (
	ActionVacuumIdempotency = "ops.vacuum_idempotency_keys"
	ActionPruneEvents       = "ops.prune_events_buffer"
	ActionReindexKB         = "ops.reindex_kb"
	ActionAuditRetention    = "ops.enforce_audit_retention"
	ActionInvalidateCaches  = "ops.invalidate_caches"
)

// Job kinds.
const (
	JobAuditRetention       = "ops.audit_retention"
	JobFinishTenantCreation = "ops.finish_tenant_creation" // BUG-0133: finishes or rolls back an interrupted tenant creation
)

// Events published by ops (kb/architecture/event-catalog.md §3.1).
const (
	EventKillSwitchEngaged   = "ops.kill_switch.engaged"
	EventKillSwitchReleased  = "ops.kill_switch.released"
	EventSettingUpdated      = "ops.setting.updated"
	EventFlagChanged         = "ops.flag.changed"
	EventModuleEnabled       = "ops.module.enabled"
	EventModuleDisabled      = "ops.module.disabled"
	EventActionExecuted      = "ops.action.executed"
	EventTenantCreated       = "ops.tenant.created"
	EventTenantStatusChanged = "ops.tenant.status_changed"
	EventIncidentOpened      = "ops.incident.opened"
	EventIncidentUpdated     = "ops.incident.updated"
	EventIncidentResolved    = "ops.incident.resolved"
	EventTenantDataViewed    = "ops.tenant_data.viewed"
)

var publishedEvents = []string{
	EventKillSwitchEngaged, EventKillSwitchReleased, EventSettingUpdated, EventFlagChanged,
	EventModuleEnabled, EventModuleDisabled, EventActionExecuted, EventTenantCreated, EventTenantStatusChanged,
	EventIncidentOpened, EventIncidentUpdated, EventIncidentResolved, EventTenantDataViewed,
}

// Metrics (Prometheus, "<module>_<name>").
var metricNames = []string{
	"ops_actions_total", "ops_kill_switch_changes_total", "ops_settings_writes_total", "ops_flag_writes_total",
	"ops_tenant_changes_total", "ops_maintenance_rejections_total", "ops_maintenance_mode", "ops_kb_requests_total",
	"ops_tenant_data_views_total", "ops_incidents_total", "ops_audit_rows_past_retention",
}

// alwaysProtected modules can never be killed or disabled (D-064): killing
// them would lock operators out of the tool that releases the switch.
var alwaysProtected = []string{"identity", ModuleID}

// Scopes of a kill switch / setting / flag.
const (
	ScopeGlobal = "global"
	ScopeTenant = "tenant"
)

func scopeOf(tenantID *uuid.UUID) string {
	if tenantID == nil {
		return ScopeGlobal
	}
	return ScopeTenant
}

// ---------------------------------------------------------------------------
// Kill switch policy
// ---------------------------------------------------------------------------

// KillSwitchInput is POST /ops/v1/modules/{id}/kill-switch.
type KillSwitchInput struct {
	Reason       string     `json:"reason" ts:"!"`
	TenantID     *uuid.UUID `json:"tenant_id" ts:"null"`
	IncidentCode string     `json:"incident_code,omitempty"`
	ApprovedBy   string     `json:"approved_by,omitempty"`
}

var incidentCodeRe = regexp.MustCompile(`(?i)\bINC-(\d{4,})\b`)

// incidentCodeIn extracts the first INC-NNNN mentioned in s ("" if none).
func incidentCodeIn(s string) string {
	m := incidentCodeRe.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	return "INC-" + m[1]
}

// normalizeIncidentCode upper-cases "inc-0007" → "INC-0007" ("" when not a code).
func normalizeIncidentCode(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if m := incidentCodeRe.FindStringSubmatch(s); m != nil && len(m[0]) == len(s) {
		return "INC-" + m[1]
	}
	return ""
}

// protectedModules is alwaysProtected ∪ the setting's extras.
func protectedModules(st Settings) []string {
	out := append([]string(nil), alwaysProtected...)
	for _, m := range st.KillSwitchProtectedModules {
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

// selfApproval reports whether approver names the operator themselves: their
// user id, display name or email (case-insensitive). The two-person rule
// needs approved_by to name a DIFFERENT operator; comparing only the id let
// an operator approve their own global kill switch with their email.
func selfApproval(approver string, me httpx.Principal) bool {
	approver = strings.TrimSpace(approver)
	if approver == "" {
		return false
	}
	for _, own := range []string{me.Name, me.Email} {
		if own = strings.TrimSpace(own); own != "" && strings.EqualFold(approver, own) {
			return true
		}
	}
	return me.UserID != uuid.Nil && strings.EqualFold(approver, me.UserID.String())
}

// incidentForGlobalKillInProd are the modules whose GLOBAL kill switch needs an open incident (or a second operator's
// approval) in production whatever require_incident_for_global_kill says: the autopilot (public beta C7, ADR-0030 §7),
// since a global kill stops the owner-controlled autopilot of every workspace at once and must be traceable to an
// incident. A workspace's own stop (pilot's POST /v1/pilot/stop) and a per-tenant kill switch are not affected.
var incidentForGlobalKillInProd = []string{"pilot"}

// killPolicyFor is the kill-switch policy for one module in the environment env: the settings, with
// require_incident_for_global_kill on for the modules of incidentForGlobalKillInProd in production.
func killPolicyFor(moduleID, env string, st Settings) Settings {
	if env == config.EnvProd && slices.Contains(incidentForGlobalKillInProd, moduleID) {
		st.RequireIncidentForGlobalKill = true
	}
	return st
}

// validateKill checks a kill-switch request against policy. me is the
// engaging operator (approved_by must name someone else).
func validateKill(moduleID string, in KillSwitchInput, st Settings, me httpx.Principal) error {
	if slices.Contains(protectedModules(st), moduleID) {
		return apperr.Unprocessable("kill_switch_forbidden",
			"module "+moduleID+" is protected and can never be killed (it would lock operators out; D-064)")
	}
	reason := strings.TrimSpace(in.Reason)
	var fes []apperr.FieldError
	if len(reason) < 3 || len(reason) > 500 {
		fes = append(fes, apperr.Field("reason", "required", "say why (3-500 characters), ideally with the incident code: \"INC-0007: closer quoting wrong price\""))
	}
	if in.IncidentCode != "" && normalizeIncidentCode(in.IncidentCode) == "" {
		fes = append(fes, apperr.Field("incident_code", "invalid", "incident codes look like INC-0007"))
	}
	if len(in.ApprovedBy) > 254 {
		fes = append(fes, apperr.Field("approved_by", "too_long", "at most 254 characters"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid kill switch request", fes...)
	}
	if in.TenantID == nil && st.RequireIncidentForGlobalKill {
		code := normalizeIncidentCode(in.IncidentCode)
		if code == "" {
			code = incidentCodeIn(reason)
		}
		approver := strings.TrimSpace(in.ApprovedBy)
		if code == "" && (approver == "" || selfApproval(approver, me)) {
			return apperr.Unprocessable("global_kill_needs_approval",
				"a global kill switch needs an open incident (incident_code or INC-NNNN in the reason) or approved_by naming a second operator")
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Module enablement
// ---------------------------------------------------------------------------

// enablementProblem checks dependency rules when module id is switched to
// enabled for a tenant whose current enablement is state. Platform-tier and
// protected modules can never be disabled; enabling needs every dependency
// enabled; disabling is refused while enabled modules depend on it (unless
// force). Returns nil when the change is allowed.
func enablementProblem(reg []module.Manifest, id string, enabled, force bool, state map[string]bool, st Settings) error {
	var target *module.Manifest
	for i := range reg {
		if reg[i].ID == id {
			target = &reg[i]
		}
	}
	if target == nil {
		return apperr.NotFound("module", id)
	}
	if !enabled {
		if target.Tier == module.TierPlatform || slices.Contains(protectedModules(st), id) {
			return apperr.Unprocessable("module_protected", "module "+id+" cannot be disabled")
		}
		if force {
			return nil
		}
		var dependents []string
		for _, m := range reg {
			if m.ID == id || !isOn(state, m.ID) {
				continue
			}
			if slices.Contains(m.DependsOn, id) {
				dependents = append(dependents, m.ID)
			}
		}
		if len(dependents) > 0 {
			sort.Strings(dependents)
			return apperr.Unprocessable("dependents_enabled",
				"disable "+strings.Join(dependents, ", ")+" first (they depend on "+id+"), or resend with force=true").
				WithMeta("dependents", dependents)
		}
		return nil
	}
	var missing []string
	for _, dep := range target.DependsOn {
		if !knownModule(reg, dep) {
			continue // dependency not registered in this build
		}
		if !isOn(state, dep) {
			missing = append(missing, dep)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return apperr.Unprocessable("dependency_disabled",
			"enable "+strings.Join(missing, ", ")+" first ("+id+" depends on them)").WithMeta("dependencies", missing)
	}
	return nil
}

func isOn(state map[string]bool, id string) bool {
	v, ok := state[id]
	return !ok || v // no row = enabled (tenancy semantics)
}

func knownModule(reg []module.Manifest, id string) bool {
	for _, m := range reg {
		if m.ID == id {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Tenants
// ---------------------------------------------------------------------------

// CreateTenantInput is POST /ops/v1/tenants.
type CreateTenantInput struct {
	Slug     string          `json:"slug" ts:"!"`
	Name     string          `json:"name" ts:"!"`
	Country  string          `json:"country,omitempty"`
	Currency string          `json:"currency,omitempty"`
	Timezone string          `json:"timezone,omitempty"`
	Locale   string          `json:"locale,omitempty"`
	Plan     string          `json:"plan,omitempty" ts:"'demo' | 'enterprise' | 'growth' | 'internal' | 'scale' | 'starter' | 'trial'"`
	Metadata map[string]any  `json:"metadata,omitempty"`
	Modules  map[string]bool `json:"modules,omitempty"` // initial enablement (default: every module on)
	Owner    *OwnerInput     `json:"owner,omitempty"`
	Reason   string          `json:"reason,omitempty"`
}

// OwnerInput is the first owner of a new tenant.
type OwnerInput struct {
	Email    string `json:"email" ts:"!"`
	Name     string `json:"name"`
	Password string `json:"password,omitempty"` // optional; identity generates a temporary one otherwise

	roles []string // internal: another role than owner (ops.add_workspace_member)
}

// OwnerResult is what identity reported for the owner invite.
type OwnerResult struct {
	UserID            uuid.UUID `json:"user_id"`
	Email             string    `json:"email"`
	Name              string    `json:"name"`
	Created           bool      `json:"created"` // false = existing account added as owner
	TemporaryPassword string    `json:"temporary_password,omitempty"`
	// InvitationSent: the notifications module emailed the one-time password (contracts.Invitations), so it is not
	// shown here; the operator tells the person to look in their mailbox (A-27).
	InvitationSent bool `json:"invitation_sent,omitempty" ts:"-"`
}

var emailRe = regexp.MustCompile(`^[^\s@<>]+@[^\s@<>]+\.[^\s@<>]+$`)

// ISO 3166-1 alpha-2, ISO 4217 and BCP 47 shapes (country packs, money
// formatting and translations key on them; length checks let "B1" or a
// 3-byte "৳" through).
var (
	countryRe  = regexp.MustCompile(`^[A-Z]{2}$`)
	currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)
	localeRe   = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,3}$`)
)

// validTimezone reports whether tz is an IANA zone name. time.LoadLocation
// also accepts "" (UTC) and "Local" (the server's zone); neither is a tenant
// time zone, and storing them silently moved day boundaries off Asia/Dhaka.
func validTimezone(tz string) bool {
	if tz == "" || tz == "Local" {
		return false
	}
	_, err := time.LoadLocation(tz)
	return err == nil
}

var plans = []string{"trial", "demo", "starter", "growth", "scale", "enterprise", "internal", "alpha"} // alpha: tester workspaces of the internal alpha (A-27)

func (in *CreateTenantInput) validate() error {
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	in.Name = strings.TrimSpace(in.Name)
	in.Country = strings.ToUpper(strings.TrimSpace(in.Country))
	in.Currency = strings.ToUpper(strings.TrimSpace(in.Currency))
	in.Timezone = strings.TrimSpace(in.Timezone)
	in.Plan = strings.ToLower(strings.TrimSpace(in.Plan))
	var fes []apperr.FieldError
	if !tenancy.ValidSlug(in.Slug) {
		fes = append(fes, apperr.Field("slug", "invalid_slug", "2-63 lowercase letters, digits or dashes"))
	}
	if in.Name == "" || len(in.Name) > 200 {
		fes = append(fes, apperr.Field("name", "required", "name is required (max 200 chars)"))
	}
	in.Locale = strings.TrimSpace(in.Locale)
	if in.Country != "" && !countryRe.MatchString(in.Country) {
		fes = append(fes, apperr.Field("country", "invalid", "ISO 3166-1 alpha-2, e.g. BD"))
	}
	if in.Currency != "" && !currencyRe.MatchString(in.Currency) {
		fes = append(fes, apperr.Field("currency", "invalid", "ISO 4217, e.g. BDT"))
	}
	// a country's workspace takes its currency, time zone and locale unless given, as public sign-up does
	// (countrypack); without a country tenancy keeps Bangladesh's (2026-12-07: AU workspaces were made in BDT)
	if in.Country != "" && countryRe.MatchString(in.Country) {
		pack := countrypack.For(in.Country)
		if in.Currency == "" {
			in.Currency = pack.Currency
		}
		if in.Timezone == "" {
			in.Timezone = pack.Timezone
		}
		if in.Locale == "" {
			in.Locale = pack.Locale
		}
	}
	if in.Locale != "" && !localeRe.MatchString(in.Locale) {
		fes = append(fes, apperr.Field("locale", "invalid", "a BCP 47 tag such as bn-BD"))
	}
	if in.Timezone != "" && !validTimezone(in.Timezone) {
		fes = append(fes, apperr.Field("timezone", "invalid", "IANA time zone, e.g. Asia/Dhaka"))
	}
	if in.Plan != "" && !slices.Contains(plans, in.Plan) {
		fes = append(fes, apperr.Field("plan", "invalid", strings.Join(plans, "|")))
	}
	if in.Owner != nil {
		in.Owner.Email = strings.ToLower(strings.TrimSpace(in.Owner.Email))
		in.Owner.Name = strings.TrimSpace(in.Owner.Name)
		if !emailRe.MatchString(in.Owner.Email) || len(in.Owner.Email) > 254 {
			fes = append(fes, apperr.Field("owner.email", "invalid_email", "a valid email address is required"))
		}
		if len(in.Owner.Name) > 200 {
			fes = append(fes, apperr.Field("owner.name", "too_long", "at most 200 characters"))
		}
		if in.Owner.Password != "" && (len(in.Owner.Password) < 8 || len(in.Owner.Password) > 256) {
			fes = append(fes, apperr.Field("owner.password", "invalid", "8-256 characters (or omit it for a temporary password)"))
		}
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid tenant", fes...)
	}
	return nil
}

// TenantPatchInput is PATCH /ops/v1/tenants/{id}.
type TenantPatchInput struct {
	Name     *string                    `json:"name,omitempty"`
	Status   *contracts.WorkspaceStatus `json:"status,omitempty"`
	Plan     *string                    `json:"plan,omitempty"`
	Timezone *string                    `json:"timezone,omitempty"`
	Locale   *string                    `json:"locale,omitempty"`
	Metadata map[string]any             `json:"metadata,omitempty"`
	Reason   string                     `json:"reason,omitempty"`
}

func (p *TenantPatchInput) validate() error {
	var fes []apperr.FieldError
	if p.Name != nil {
		n := strings.TrimSpace(*p.Name)
		p.Name = &n
		if n == "" || len(n) > 200 {
			fes = append(fes, apperr.Field("name", "required", "name is required (max 200 chars)"))
		}
	}
	if p.Status != nil {
		s := strings.ToLower(strings.TrimSpace(*p.Status))
		p.Status = &s
		if s != tenancy.StatusActive && s != tenancy.StatusSuspended && s != tenancy.StatusArchived {
			fes = append(fes, apperr.Field("status", "invalid", "active|suspended|archived"))
		}
	}
	if p.Plan != nil {
		pl := strings.ToLower(strings.TrimSpace(*p.Plan))
		p.Plan = &pl
		if !slices.Contains(plans, pl) {
			fes = append(fes, apperr.Field("plan", "invalid", strings.Join(plans, "|")))
		}
	}
	if p.Timezone != nil {
		tz := strings.TrimSpace(*p.Timezone)
		p.Timezone = &tz
		if !validTimezone(tz) {
			fes = append(fes, apperr.Field("timezone", "invalid", "IANA time zone, e.g. Asia/Dhaka"))
		}
	}
	if p.Locale != nil {
		l := strings.TrimSpace(*p.Locale)
		p.Locale = &l
		if !localeRe.MatchString(l) {
			fes = append(fes, apperr.Field("locale", "invalid", "a BCP 47 tag such as bn-BD"))
		}
	}
	if len(p.Reason) > 500 {
		fes = append(fes, apperr.Field("reason", "too_long", "at most 500 characters"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid tenant update", fes...)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Incidents
// ---------------------------------------------------------------------------

// Incident is a platform incident plus ops metadata.
type Incident struct {
	incidents.Incident
	Draft  bool   `json:"draft"`
	Source string `json:"source" ts:"'manual' | 'kill_switch' | 'seed' | 'module' | (string & {})"`
}

// IncidentInput is POST /ops/v1/incidents.
type IncidentInput struct {
	Title    string                     `json:"title" ts:"!"`
	Severity incidents.IncidentSeverity `json:"severity" ts:"!"`
	ModuleID string                     `json:"module_id,omitempty"`
	TenantID *uuid.UUID                 `json:"tenant_id,omitempty" ts:"null"`
	Summary  string                     `json:"summary,omitempty"`
}

// IncidentPatch is PATCH /ops/v1/incidents/{id}.
type IncidentPatch struct {
	Title     *string `json:"title,omitempty"`
	Severity  *string `json:"severity,omitempty" ts:"'sev1' | 'sev2' | 'sev3' | 'sev4'"`
	Status    *string `json:"status,omitempty" ts:"'identified' | 'investigating' | 'monitoring' | 'resolved'"`
	ModuleID  *string `json:"module_id,omitempty"`
	Summary   *string `json:"summary,omitempty"`
	RootCause *string `json:"root_cause,omitempty"`
	Note      string  `json:"note,omitempty"`
	Draft     *bool   `json:"draft,omitempty" ts:"false"` // false confirms an auto-opened draft
}

// TimelineInput is POST /ops/v1/incidents/{id}/timeline.
type TimelineInput struct {
	Note   string `json:"note" ts:"!"`
	Status string `json:"status,omitempty" ts:"'identified' | 'investigating' | 'monitoring' | 'resolved'"`
}

var (
	severities = []string{incidents.Sev1, incidents.Sev2, incidents.Sev3, incidents.Sev4}
	statuses   = []string{incidents.StatusInvestigating, incidents.StatusIdentified, incidents.StatusMonitoring, incidents.StatusResolved}
)

func validSeverity(s string) bool { return slices.Contains(severities, s) }
func validStatus(s string) bool   { return slices.Contains(statuses, s) }

func (in *IncidentInput) validate(knownModule func(string) bool) error {
	in.Title = strings.TrimSpace(in.Title)
	in.Severity = strings.ToLower(strings.TrimSpace(in.Severity))
	in.ModuleID = strings.TrimSpace(in.ModuleID)
	if in.Severity == "" {
		in.Severity = incidents.Sev3
	}
	var fes []apperr.FieldError
	if in.Title == "" || len(in.Title) > 200 {
		fes = append(fes, apperr.Field("title", "required", "title is required (max 200 chars)"))
	}
	if !validSeverity(in.Severity) {
		fes = append(fes, apperr.Field("severity", "invalid", "sev1|sev2|sev3|sev4"))
	}
	if in.ModuleID != "" && !knownModule(in.ModuleID) {
		fes = append(fes, apperr.Field("module_id", "unknown_module", "no module "+in.ModuleID))
	}
	if len(in.Summary) > 5000 {
		fes = append(fes, apperr.Field("summary", "too_long", "at most 5000 characters"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid incident", fes...)
	}
	return nil
}

// applyIncidentPatch applies p to cur (a copy) at now by author. It returns
// the next state and whether anything changed. Status changes and notes add
// a timeline entry; resolving stamps resolved_at, reopening clears it.
func applyIncidentPatch(cur Incident, p IncidentPatch, now time.Time, author string, knownModule func(string) bool) (Incident, bool, error) {
	next := cur
	next.Timeline = append([]incidents.TimelineEntry(nil), cur.Timeline...)
	var fes []apperr.FieldError
	changed := false
	if p.Title != nil {
		t := strings.TrimSpace(*p.Title)
		if t == "" || len(t) > 200 {
			fes = append(fes, apperr.Field("title", "required", "title is required (max 200 chars)"))
		} else if t != cur.Title {
			next.Title, changed = t, true
		}
	}
	if p.Severity != nil {
		s := strings.ToLower(strings.TrimSpace(*p.Severity))
		if !validSeverity(s) {
			fes = append(fes, apperr.Field("severity", "invalid", "sev1|sev2|sev3|sev4"))
		} else if s != cur.Severity {
			next.Severity, changed = s, true
		}
	}
	if p.ModuleID != nil {
		mid := strings.TrimSpace(*p.ModuleID)
		if mid != "" && !knownModule(mid) {
			fes = append(fes, apperr.Field("module_id", "unknown_module", "no module "+mid))
		} else if mid != cur.ModuleID {
			next.ModuleID, changed = mid, true
		}
	}
	if p.Summary != nil {
		if len(*p.Summary) > 5000 {
			fes = append(fes, apperr.Field("summary", "too_long", "at most 5000 characters"))
		} else if *p.Summary != cur.Summary {
			next.Summary, changed = *p.Summary, true
		}
	}
	if p.RootCause != nil {
		if len(*p.RootCause) > 5000 {
			fes = append(fes, apperr.Field("root_cause", "too_long", "at most 5000 characters"))
		} else if *p.RootCause != cur.RootCause {
			next.RootCause, changed = *p.RootCause, true
		}
	}
	note := strings.TrimSpace(p.Note)
	if len(note) > 2000 {
		fes = append(fes, apperr.Field("note", "too_long", "at most 2000 characters"))
	}
	statusChanged := false
	if p.Status != nil {
		s := strings.ToLower(strings.TrimSpace(*p.Status))
		if !validStatus(s) {
			fes = append(fes, apperr.Field("status", "invalid", strings.Join(statuses, "|")))
		} else if s != cur.Status {
			next.Status, statusChanged, changed = s, true, true
			if s == incidents.StatusResolved {
				at := now
				next.ResolvedAt = &at
			} else {
				next.ResolvedAt = nil
			}
		}
	}
	if p.Draft != nil && *p.Draft != cur.Draft {
		if *p.Draft {
			fes = append(fes, apperr.Field("draft", "invalid", "an incident cannot be turned back into a draft"))
		} else {
			next.Draft, changed = false, true
		}
	}
	if len(fes) > 0 {
		return cur, false, apperr.Invalid("invalid incident update", fes...)
	}
	if statusChanged || note != "" {
		e := incidents.TimelineEntry{At: now, Author: author, Note: note}
		if statusChanged {
			e.Status = next.Status
			if e.Note == "" {
				e.Note = "status changed " + cur.Status + " -> " + next.Status
			}
		}
		next.Timeline = append(next.Timeline, e)
		changed = true
	}
	// Resolving or confirming a draft makes it a real incident.
	if next.Status == incidents.StatusResolved || statusChanged {
		next.Draft = false
	}
	if changed {
		next.UpdatedAt = now
	}
	return next, changed, nil
}

// incidentEventType picks ops.incident.updated or .resolved for a transition.
func incidentEventType(before, after Incident) string {
	if after.Status == incidents.StatusResolved && before.Status != incidents.StatusResolved {
		return EventIncidentResolved
	}
	return EventIncidentUpdated
}

// ---------------------------------------------------------------------------
// Operators
// ---------------------------------------------------------------------------

// readOnlyOperator reports whether the platform admin (email / user id) is
// listed in read_only_operators.
func readOnlyOperator(st Settings, email string, userID uuid.UUID) bool {
	for _, o := range st.ReadOnlyOperators {
		o = strings.TrimSpace(o)
		if o == "" {
			continue
		}
		if email != "" && strings.EqualFold(o, email) {
			return true
		}
		if userID != uuid.Nil && strings.EqualFold(o, userID.String()) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Settings writes
// ---------------------------------------------------------------------------

// settingsInvalid converts a schema validation failure (400 validation_failed
// from the settings store) into the 422 settings_invalid problem ADR-0014
// specifies, keeping the per-field errors.
func settingsInvalid(err error) error {
	ae := apperr.From(err)
	if ae.Kind != apperr.KindInvalid || ae.Code != "validation_failed" {
		return err
	}
	return &apperr.Error{Kind: apperr.KindUnprocessable, Code: "settings_invalid",
		Message: "settings do not satisfy the module's schema", Fields: ae.Fields, Err: err}
}
