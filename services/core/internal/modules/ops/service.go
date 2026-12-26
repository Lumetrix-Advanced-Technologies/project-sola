package ops

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/flags"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/settings"
)

// service implements the ops use-cases. Every mutation runs in ONE platform
// transaction that also writes its audit row (before/after, secrets masked)
// and publishes its ops.* event, so the change, the audit and the event exist
// together or not at all. Caches of the platform stores are invalidated
// again AFTER commit (the stores invalidate inside the tx, i.e. before
// commit, which lets a concurrent reader re-cache the old value).
type service struct {
	d      *module.Deps
	st     store
	reg    *module.Registry
	kb     *kb
	guard  *Guard
	owners ownerProvisioner
	crash  func(stage string) error // tests only: createTenant stops at stage as if the process died (BUG-0133)

	actions               *prometheus.CounterVec
	killChanges           *prometheus.CounterVec
	settingsWrites        *prometheus.CounterVec
	flagWrites            *prometheus.CounterVec
	tenantChanges         *prometheus.CounterVec
	maintenanceRejections *prometheus.CounterVec
	maintenanceGauge      *prometheus.GaugeVec
	kbRequests            *prometheus.CounterVec
	tenantViews           *prometheus.CounterVec
	incidentsTotal        *prometheus.CounterVec
	auditPastRetention    *prometheus.GaugeVec

	overviewMu sync.Mutex
	overview   *Overview
	overviewAt time.Time
}

func newService(d *module.Deps) *service {
	m := d.Metrics
	s := &service{
		d:                     d,
		reg:                   d.Platform.Registry,
		actions:               m.Counter(ModuleID, "actions_total", "Module actions run from ops", "module", "action", "outcome"),
		killChanges:           m.Counter(ModuleID, "kill_switch_changes_total", "Kill switches engaged/released", "module", "change", "scope"),
		settingsWrites:        m.Counter(ModuleID, "settings_writes_total", "Settings layers written or reset", "module", "scope"),
		flagWrites:            m.Counter(ModuleID, "flag_writes_total", "Flag overrides set or cleared", "scope", "change"),
		tenantChanges:         m.Counter(ModuleID, "tenant_changes_total", "Tenant lifecycle changes", "change"),
		maintenanceRejections: m.Counter(ModuleID, "maintenance_rejections_total", "Requests refused with 503 maintenance", "module"),
		maintenanceGauge:      m.Gauge(ModuleID, "maintenance_mode", "1 while global maintenance mode is active"),
		kbRequests:            m.Counter(ModuleID, "kb_requests_total", "Knowledge-base reads", "outcome"),
		tenantViews:           m.Counter(ModuleID, "tenant_data_views_total", "Audited operator reads of tenant data", "resource"),
		incidentsTotal:        m.Counter(ModuleID, "incidents_total", "Incident lifecycle events", "event"),
		auditPastRetention:    m.Gauge(ModuleID, "audit_rows_past_retention", "platform.audit_log rows older than audit_retention_days"),
	}
	s.kb = &kb{dir: func() string { return d.Config.KBDir }}
	return s
}

// actorString renders the acting principal ("platform_admin:<id> (Name)").
func actorString(ctx context.Context) string { return audit.ActorFrom(ctx).String() }

func (s *service) now() time.Time { return s.d.Clock.Now() }

// inTx runs fn in a platform transaction.
func (s *service) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return s.d.DB.InPlatformTx(ctx, fn)
}

func (s *service) inReadTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return s.d.DB.InPlatformReadTx(ctx, fn)
}

func (s *service) knownModule(id string) bool {
	_, ok := s.reg.Get(id)
	return ok
}

func (s *service) manifest(id string) (module.Manifest, error) {
	man, ok := s.reg.Manifest(id)
	if !ok {
		return module.Manifest{}, apperr.NotFound("module", id)
	}
	return man, nil
}

func (s *service) requireTenant(ctx context.Context, tx pgx.Tx, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	ok, err := s.st.tenantExists(ctx, tx, *id)
	if err != nil {
		return err
	}
	if !ok {
		return apperr.NotFound("tenant", *id)
	}
	return nil
}

func validReason(field, reason string) error {
	if len(reason) > 500 {
		return apperr.Invalid("reason too long", apperr.Field(field, "too_long", "at most 500 characters"))
	}
	return nil
}

// ---------------------------------------------------------------------------
// Settings
// ---------------------------------------------------------------------------

// SettingsView is GET/PUT /ops/v1/modules/{id}/settings. Every secret is masked.
type SettingsView struct {
	ModuleID        string         `json:"module_id"`
	TenantID        *uuid.UUID     `json:"tenant_id"`
	Schema          map[string]any `json:"schema" ts:"JsonSchema"`
	Defaults        map[string]any `json:"defaults"`
	Global          map[string]any `json:"global" ts:"null"` // null when no global override
	Tenant          map[string]any `json:"tenant" ts:"null"` // null unless a tenant was asked and overrides
	Effective       map[string]any `json:"effective"`
	GlobalMeta      layerMeta      `json:"global_meta"`
	TenantMeta      *layerMeta     `json:"tenant_meta,omitempty"`
	Secrets         []SecretField  `json:"secrets"`
	SecretPaths     []string       `json:"secret_paths"`
	TenantOverrides int            `json:"tenant_overrides"`
	GlobalOnly      bool           `json:"global_only"`
	// GlobalOnlyPaths are settings only the platform-wide layer may set ("x-global-only" in the schema; a workspace
	// value is refused with 422 settings_invalid / global_only).
	GlobalOnlyPaths []string `json:"global_only_paths" ts:"?"`
}

// PutSettingsInput is PUT (replace layer) / PATCH (merge into layer).
type PutSettingsInput struct {
	Values          map[string]any `json:"values"`
	Reason          string         `json:"reason,omitempty"`
	ExpectedVersion *int           `json:"expected_version,omitempty"`
}

func (s *service) spec(moduleID string) (settings.Spec, []secretPath, error) {
	sp, ok := s.d.Settings.Spec(moduleID)
	if !ok {
		return settings.Spec{}, nil, apperr.NotFound("module", moduleID)
	}
	return sp, secretPaths(sp.Schema), nil
}

func pathStrings(ps []secretPath) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.String()
	}
	return out
}

func (s *service) getSettings(ctx context.Context, moduleID string, tenantID *uuid.UUID) (SettingsView, error) {
	sp, paths, err := s.spec(moduleID)
	if err != nil {
		return SettingsView{}, err
	}
	vis := s.settings(ctx).SecretMaskVisibleChars
	v := SettingsView{ModuleID: moduleID, TenantID: tenantID, Schema: sp.Schema, GlobalOnly: moduleID == ModuleID,
		SecretPaths: pathStrings(paths), GlobalOnlyPaths: append([]string{}, sp.GlobalOnly...)}
	err = s.inReadTx(ctx, func(tx pgx.Tx) error {
		if err := s.requireTenant(ctx, tx, tenantID); err != nil {
			return err
		}
		global, err := s.st.settingsLayer(ctx, tx, moduleID, nil)
		if err != nil {
			return err
		}
		if v.GlobalMeta, err = s.st.settingsMeta(ctx, tx, moduleID, nil, false); err != nil {
			return err
		}
		eff := settings.DeepMerge(sp.Defaults, global)
		if tenantID != nil {
			tl, err := s.st.settingsLayer(ctx, tx, moduleID, tenantID)
			if err != nil {
				return err
			}
			tm, err := s.st.settingsMeta(ctx, tx, moduleID, tenantID, false)
			if err != nil {
				return err
			}
			v.TenantMeta = &tm
			v.Tenant = maskDoc(tl, paths, vis)
			eff = settings.DeepMerge(eff, tl)
		}
		counts, err := s.st.settingsOverrideCounts(ctx, tx)
		if err != nil {
			return err
		}
		v.TenantOverrides = counts[moduleID]
		v.Global = maskDoc(global, paths, vis)
		v.Defaults = maskDoc(sp.Defaults, paths, vis)
		v.Effective = maskDoc(eff, paths, vis)
		v.Secrets = secretFields(eff, paths)
		return nil
	})
	if v.Secrets == nil {
		v.Secrets = []SecretField{}
	}
	return v, err
}

// putSettings writes one layer (merge=true merges into the stored layer).
func (s *service) putSettings(ctx context.Context, moduleID string, tenantID *uuid.UUID, in PutSettingsInput, merge bool) (SettingsView, error) {
	if moduleID == ModuleID && tenantID != nil {
		return SettingsView{}, apperr.Unprocessable("global_only", "ops settings are platform-wide; omit tenant_id")
	}
	if in.Values == nil {
		return SettingsView{}, apperr.Invalid("values required", apperr.Field("values", "required", "a JSON object of settings"))
	}
	if err := validReason("reason", in.Reason); err != nil {
		return SettingsView{}, err
	}
	_, paths, err := s.spec(moduleID)
	if err != nil {
		return SettingsView{}, err
	}
	vis := s.settings(ctx).SecretMaskVisibleChars
	actor := actorString(ctx)
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.requireTenant(ctx, tx, tenantID); err != nil {
			return err
		}
		// Serialise writers of this layer: FOR UPDATE alone cannot lock a
		// layer that does not exist yet, so two first writes both passed
		// expected_version=0 and the second silently overwrote the first.
		if err := s.st.lock(ctx, tx, "settings:"+settingsResourceID(moduleID, tenantID)); err != nil {
			return err
		}
		meta, err := s.st.settingsMeta(ctx, tx, moduleID, tenantID, true)
		if err != nil {
			return err
		}
		if in.ExpectedVersion != nil && *in.ExpectedVersion != meta.Version {
			return apperr.Conflict("settings_version_conflict",
				fmt.Sprintf("settings changed meanwhile (version %d, you edited %d); reload and retry", meta.Version, *in.ExpectedVersion)).
				WithMeta("current_version", meta.Version)
		}
		old, err := s.st.settingsLayer(ctx, tx, moduleID, tenantID)
		if err != nil {
			return err
		}
		incoming, _ := deepCopy(in.Values).(map[string]any)
		if merge {
			incoming = settings.DeepMerge(old, incoming)
		}
		incoming = restorePlaceholders(incoming, old, paths)
		if err := contingencySettingsGuard(moduleID, old, incoming, in.Reason); err != nil {
			return err
		}
		if err := s.d.Settings.SetTx(ctx, tx, tenantID, moduleID, incoming, actor); err != nil {
			return settingsInvalid(err)
		}
		next, err := s.st.settingsMeta(ctx, tx, moduleID, tenantID, false)
		if err != nil {
			return err
		}
		changed := changedKeys(old, incoming)
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: tenantID, Action: "ops.settings.updated",
			Resource: "platform.module_settings", ResourceID: settingsResourceID(moduleID, tenantID),
			Before: map[string]any{"values": maskDoc(old, paths, vis), "version": meta.Version},
			After: map[string]any{"values": maskDoc(incoming, paths, vis), "version": next.Version, "changed_keys": changed,
				"reason": in.Reason, "merge": merge}}); err != nil {
			return err
		}
		return s.publish(ctx, tx, tenantOrNil(tenantID), EventSettingUpdated, moduleID,
			settingUpdatedData{ModuleID: moduleID, TenantID: tenantID, Version: next.Version, ChangedKeys: changed})
	})
	if err != nil {
		return SettingsView{}, err
	}
	s.afterSettingsWrite(moduleID)
	s.settingsWrites.WithLabelValues(moduleID, scopeOf(tenantID)).Inc()
	return s.getSettings(ctx, moduleID, tenantID)
}

// resetSettings deletes one layer (back to the layer below).
func (s *service) resetSettings(ctx context.Context, moduleID string, tenantID *uuid.UUID, reason string) (SettingsView, error) {
	if err := validReason("reason", reason); err != nil {
		return SettingsView{}, err
	}
	_, paths, err := s.spec(moduleID)
	if err != nil {
		return SettingsView{}, err
	}
	vis := s.settings(ctx).SecretMaskVisibleChars
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.requireTenant(ctx, tx, tenantID); err != nil {
			return err
		}
		if err := s.st.lock(ctx, tx, "settings:"+settingsResourceID(moduleID, tenantID)); err != nil {
			return err
		}
		meta, err := s.st.settingsMeta(ctx, tx, moduleID, tenantID, true)
		if err != nil {
			return err
		}
		if !meta.Exists {
			return nil
		}
		old, err := s.st.settingsLayer(ctx, tx, moduleID, tenantID)
		if err != nil {
			return err
		}
		if _, err := s.st.deleteSettingsLayer(ctx, tx, moduleID, tenantID); err != nil {
			return err
		}
		changed := changedKeys(old, map[string]any{})
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: tenantID, Action: "ops.settings.reset",
			Resource: "platform.module_settings", ResourceID: settingsResourceID(moduleID, tenantID),
			Before: map[string]any{"values": maskDoc(old, paths, vis), "version": meta.Version},
			After:  map[string]any{"values": nil, "changed_keys": changed, "reason": reason}}); err != nil {
			return err
		}
		return s.publish(ctx, tx, tenantOrNil(tenantID), EventSettingUpdated, moduleID,
			settingUpdatedData{ModuleID: moduleID, TenantID: tenantID, Version: meta.Version, ChangedKeys: changed, Reset: true})
	})
	if err != nil {
		return SettingsView{}, err
	}
	s.afterSettingsWrite(moduleID)
	s.settingsWrites.WithLabelValues(moduleID, scopeOf(tenantID)).Inc()
	return s.getSettings(ctx, moduleID, tenantID)
}

func (s *service) afterSettingsWrite(moduleID string) {
	s.d.Settings.Invalidate(moduleID)
	if moduleID == ModuleID {
		if s.guard != nil {
			s.guard.invalidate()
		}
		s.dropOverview()
	}
}

func settingsResourceID(moduleID string, tenantID *uuid.UUID) string {
	if tenantID == nil {
		return moduleID + ":global"
	}
	return moduleID + ":" + tenantID.String()
}

// ---------------------------------------------------------------------------
// Flags
// ---------------------------------------------------------------------------

// FlagDetail is GET /ops/v1/flags/{key}: the flag plus every override.
type FlagDetail struct {
	flags.State
	Overrides []FlagOverride `json:"overrides"`
}

// PutFlagInput is PUT /ops/v1/flags (key in the body) or /flags/{key}.
type PutFlagInput struct {
	Key      string     `json:"key,omitempty" ts:"!"`
	Value    *bool      `json:"value" ts:"! null"` // null clears the override at this scope
	TenantID *uuid.UUID `json:"tenant_id,omitempty" ts:"null"`
	Reason   string     `json:"reason,omitempty"`
}

func (s *service) flagDef(key string) (flags.Def, error) {
	for _, d := range s.d.Flags.Defs() {
		if d.Key == key {
			return d, nil
		}
	}
	return flags.Def{}, apperr.NotFound("flag", key)
}

func (s *service) listFlags(ctx context.Context, moduleID string, tenantID *uuid.UUID) ([]flags.State, error) {
	if moduleID != "" {
		if _, err := s.manifest(moduleID); err != nil {
			return nil, err
		}
	}
	if tenantID != nil {
		if err := s.inReadTx(ctx, func(tx pgx.Tx) error { return s.requireTenant(ctx, tx, tenantID) }); err != nil {
			return nil, err
		}
	}
	all, err := s.d.Flags.List(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := []flags.State{}
	for _, f := range all {
		if moduleID == "" || f.Module == moduleID {
			out = append(out, f)
		}
	}
	return out, nil
}

func (s *service) flagState(ctx context.Context, key string, tenantID *uuid.UUID) (flags.State, error) {
	all, err := s.d.Flags.List(ctx, tenantID)
	if err != nil {
		return flags.State{}, err
	}
	for _, f := range all {
		if f.Key == key {
			return f, nil
		}
	}
	return flags.State{}, apperr.NotFound("flag", key)
}

func (s *service) getFlag(ctx context.Context, key string) (FlagDetail, error) {
	if _, err := s.flagDef(key); err != nil {
		return FlagDetail{}, err
	}
	st, err := s.flagState(ctx, key, nil)
	if err != nil {
		return FlagDetail{}, err
	}
	out := FlagDetail{State: st}
	err = s.inReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		out.Overrides, err = s.st.flagOverrides(ctx, tx, key)
		return err
	})
	return out, err
}

func (s *service) putFlag(ctx context.Context, in PutFlagInput) (flags.State, error) {
	def, err := s.flagDef(in.Key)
	if err != nil {
		return flags.State{}, err
	}
	if err := validReason("reason", in.Reason); err != nil {
		return flags.State{}, err
	}
	// the Bangladesh card contingency's counsel gate (contingency.go): refused in live mode without clearance
	gate, err := s.contingencyFlagGuard(ctx, in)
	if err != nil {
		return flags.State{}, err
	}
	actor := actorString(ctx)
	change := "set"
	if in.Value == nil {
		change = "cleared"
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.requireTenant(ctx, tx, in.TenantID); err != nil {
			return err
		}
		if err := s.st.lock(ctx, tx, "flag:"+in.Key+":"+scopeKey(in.TenantID)); err != nil {
			return err
		}
		before, err := s.st.flagValue(ctx, tx, in.Key, in.TenantID)
		if err != nil {
			return err
		}
		if in.Value == nil {
			if before == nil {
				return nil // nothing to clear
			}
			if _, err := s.st.clearFlag(ctx, tx, in.Key, in.TenantID); err != nil {
				return err
			}
		} else {
			if before != nil && *before == *in.Value {
				return nil // unchanged
			}
			if err := s.d.Flags.SetTx(ctx, tx, in.TenantID, in.Key, *in.Value, actor); err != nil {
				return err
			}
		}
		// The value now in force at this scope: tenant > global > default.
		eff := def.Default
		g, err := s.st.flagValue(ctx, tx, in.Key, nil)
		if err != nil {
			return err
		}
		if g != nil {
			eff = *g
		}
		if in.TenantID != nil {
			if t, err := s.st.flagValue(ctx, tx, in.Key, in.TenantID); err != nil {
				return err
			} else if t != nil {
				eff = *t
			}
		}
		after := map[string]any{"value": in.Value, "effective": eff, "reason": in.Reason}
		if gate != nil {
			after["counsel"] = gate
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: in.TenantID, Action: "ops.flag." + change,
			Resource: "platform.feature_flags", ResourceID: in.Key,
			Before: map[string]any{"value": before}, After: after}); err != nil {
			return err
		}
		return s.publish(ctx, tx, tenantOrNil(in.TenantID), EventFlagChanged, in.Key,
			flagChangedData{Key: in.Key, TenantID: in.TenantID, Enabled: eff, Cleared: in.Value == nil})
	})
	if err != nil {
		return flags.State{}, err
	}
	s.d.Flags.Invalidate()
	s.flagWrites.WithLabelValues(scopeOf(in.TenantID), change).Inc()
	return s.flagState(ctx, in.Key, in.TenantID)
}

// ---------------------------------------------------------------------------
// Tenant data reads (security.md §2.2, §10)
// ---------------------------------------------------------------------------

var reasonSanitizer = regexp.MustCompile(`[\x00-\x1f\x7f]`)

// reasonMaxRunes bounds the operator-supplied reason of a tenant-data read.
const reasonMaxRunes = 200

// cleanReason normalises a read reason: control characters become spaces,
// whitespace runs collapse, empty becomes "ops console", and long reasons
// are cut at reasonMaxRunes RUNES (Bengali text is 3 bytes per rune; a byte
// cut split runes and stored U+FFFD in the audit log).
func cleanReason(reason string) string {
	reason = strings.Join(strings.Fields(reasonSanitizer.ReplaceAllString(reason, " ")), " ")
	if reason == "" {
		return "ops console"
	}
	if r := []rune(reason); len(r) > reasonMaxRunes {
		reason = strings.TrimSpace(string(r[:reasonMaxRunes]))
	}
	return reason
}

// viewedTenantData audits an operator read of one tenant's data
// (ops.tenant_data.viewed), de-duplicated per operator+tenant+resource within
// tenant_read_audit_window_seconds.
func (s *service) viewedTenantData(ctx context.Context, tenantID uuid.UUID, resource, resourceID, reason string) error {
	st := s.settings(ctx)
	if !st.AuditTenantDataReads || tenantID == uuid.Nil {
		return nil
	}
	actor := audit.ActorFrom(ctx)
	dedupeKey := ""
	if st.TenantReadAuditWindowSeconds > 0 {
		key := "ops:viewed:" + actor.Type + ":" + actor.ID + ":" + tenantID.String() + ":" + resource + ":" + resourceID
		n, err := s.d.Cache.Incr(ctx, key, time.Duration(st.TenantReadAuditWindowSeconds)*time.Second)
		if err == nil && n > 1 {
			return nil
		}
		if err == nil {
			dedupeKey = key
		}
	}
	reason = cleanReason(reason)
	publishEvent := s.d.Flags.Enabled(ctx, uuid.Nil, FlagTenantDataViewEvents)
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tenantID, Action: "ops.tenant_data.viewed",
			Resource: resource, ResourceID: resourceID, After: map[string]any{"reason": reason}}); err != nil {
			return err
		}
		if !publishEvent {
			return nil
		}
		return s.publish(ctx, tx, tenantID, EventTenantDataViewed, tenantID.String(),
			tenantDataViewedData{TenantID: tenantID, Actor: actor.String(), Resource: resource, ResourceID: resourceID, Reason: reason})
	})
	if err != nil {
		// No audit row: forget the dedupe mark, or the retry inside the window
		// would be served without one.
		if dedupeKey != "" {
			if derr := s.d.Cache.Del(context.WithoutCancel(ctx), dedupeKey); derr != nil {
				s.d.Log.Error("ops: tenant read audit failed and its dedupe key could not be cleared", "err", derr)
			}
		}
		return err
	}
	s.tenantViews.WithLabelValues(resource).Inc()
	return nil
}
