package ops

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/incidents"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/settings"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

// ---------------------------------------------------------------------------
// Kill switches
// ---------------------------------------------------------------------------

// KillSwitchView is an engaged switch with its scope and incident.
type KillSwitchView struct {
	tenancy.KillSwitch
	Scope        string     `json:"scope"`
	IncidentCode string     `json:"incident_code,omitempty"`
	IncidentID   *uuid.UUID `json:"incident_id,omitempty"`
	IncidentNew  bool       `json:"incident_created,omitempty"` // a draft incident was auto-opened
}

// ReleaseResult is DELETE /ops/v1/modules/{id}/kill-switch.
type ReleaseResult struct {
	Released      bool                `json:"released"`
	KillSwitch    *tenancy.KillSwitch `json:"kill_switch"`
	IncidentCodes []string            `json:"incident_codes"`
}

// engageKill engages (or re-engages with a new reason) a kill switch.
func (s *service) engageKill(ctx context.Context, moduleID string, in KillSwitchInput) (KillSwitchView, bool, error) {
	man, err := s.manifest(moduleID)
	if err != nil {
		return KillSwitchView{}, false, err
	}
	st, err := s.policySettings(ctx)
	if err != nil {
		return KillSwitchView{}, false, err
	}
	actor := actorString(ctx)
	me, ok := httpx.PrincipalFrom(ctx)
	if !ok { // not an HTTP call: judge self-approval by the audit actor
		a := audit.ActorFrom(ctx)
		me = httpx.Principal{Name: a.Name}
		me.UserID, _ = uuid.Parse(a.ID)
	}
	if err := validateKill(moduleID, in, st, me); err != nil {
		return KillSwitchView{}, false, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	explicit := normalizeIncidentCode(in.IncidentCode)
	timelineSync := s.d.Flags.Enabled(ctx, uuid.Nil, FlagIncidentTimelineSync)
	now := s.now()
	var view KillSwitchView
	created := false
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.requireTenant(ctx, tx, in.TenantID); err != nil {
			return err
		}
		// Serialise engage/release of this switch: with no row to lock yet,
		// concurrent engages each saw "new switch" and each opened a draft.
		if err := s.st.lock(ctx, tx, "kill:"+moduleID+":"+scopeKey(in.TenantID)); err != nil {
			return err
		}
		prev, err := s.st.killSwitchAt(ctx, tx, moduleID, in.TenantID, true)
		if err != nil {
			return err
		}
		created = prev == nil
		// Resolve the incident this switch belongs to.
		var inc *Incident
		code := explicit
		if code == "" {
			code = incidentCodeIn(in.Reason)
		}
		if code != "" {
			got, err := s.st.getIncident(ctx, tx, code, true)
			switch {
			case err == nil:
				inc = &got
			case apperr.IsNotFound(err) && explicit != "":
				return apperr.NotFound("incident", explicit)
			case !apperr.IsNotFound(err):
				return err
			}
		}
		if inc == nil && !created {
			linked, err := s.st.openKillSwitchIncidents(ctx, tx, moduleID, in.TenantID)
			if err != nil {
				return err
			}
			if len(linked) > 0 {
				got, err := s.st.getIncident(ctx, tx, linked[0], true)
				if err != nil {
					return err
				}
				inc = &got
			}
		}
		if in.TenantID == nil && st.RequireIncidentForGlobalKill {
			approver := strings.TrimSpace(in.ApprovedBy)
			hasApprover := approver != "" && !selfApproval(approver, me)
			if !hasApprover && (inc == nil || inc.Status == incidents.StatusResolved) {
				return apperr.Unprocessable("global_kill_needs_approval",
					"a global kill switch needs an OPEN incident (incident_code or INC-NNNN in the reason) or approved_by naming a second operator")
			}
		}
		ks, err := s.d.Platform.Tenancy.KillTx(ctx, tx, moduleID, in.TenantID, in.Reason, actor)
		if err != nil {
			return err
		}
		view = KillSwitchView{KillSwitch: ks, Scope: scopeOf(in.TenantID)}
		note := fmt.Sprintf("Kill switch engaged (%s%s) by %s: %s", scopeOf(in.TenantID), tenantSuffix(in.TenantID), actor, in.Reason)
		if !created {
			note = fmt.Sprintf("Kill switch reason updated (%s%s) by %s: %s", scopeOf(in.TenantID), tenantSuffix(in.TenantID), actor, in.Reason)
		}
		switch {
		case inc != nil:
			if timelineSync {
				inc.Timeline = append(inc.Timeline, incidents.TimelineEntry{At: now, Author: actor, Note: note})
				inc.UpdatedAt = now
				if err := s.st.updateIncident(ctx, tx, *inc, now); err != nil {
					return err
				}
			}
			if err := s.st.linkIncidentToKillSwitch(ctx, tx, inc.ID, inc.Source, moduleID, in.TenantID, now); err != nil {
				return err
			}
			if timelineSync {
				if err := s.publish(ctx, tx, tenantOrNil(inc.TenantID), EventIncidentUpdated, inc.ID.String(), incidentData(*inc)); err != nil {
					return err
				}
			}
		case created && st.AutoIncidentOnKillSwitch:
			draft := Incident{Draft: true, Source: "kill_switch"}
			draft.Incident = incidents.Incident{ID: ids.New(), TenantID: in.TenantID,
				Title:    fmt.Sprintf("Kill switch engaged: %s (%s%s)", man.Name, scopeOf(in.TenantID), tenantSuffix(in.TenantID)),
				Severity: st.AutoIncidentSeverity, Status: incidents.StatusInvestigating, ModuleID: moduleID,
				Summary: "DRAFT opened automatically when the kill switch was engaged. Reason: " + in.Reason +
					"\nConfirm (PATCH draft=false), update or resolve it; see kb/runbooks/kill-switch.md.",
				Timeline: []incidents.TimelineEntry{
					{At: now, Author: actor, Status: incidents.StatusInvestigating, Note: "draft incident opened automatically"},
					{At: now, Author: actor, Note: note},
				},
				OpenedBy: actor, OpenedAt: now, UpdatedAt: now}
			got, err := s.st.insertIncident(ctx, tx, draft, moduleID, in.TenantID, now)
			if err != nil {
				return err
			}
			inc = &got
			view.IncidentNew = true
			if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: in.TenantID, Action: "ops.incident.opened",
				Resource: "platform.incident", ResourceID: got.ID.String(), After: got}); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, tenantOrNil(in.TenantID), EventIncidentOpened, got.ID.String(), incidentData(got)); err != nil {
				return err
			}
		}
		if inc != nil {
			view.IncidentCode, view.IncidentID = inc.Code, &inc.ID
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: in.TenantID, Action: "ops.kill_switch.engaged",
			Resource: "platform.kill_switch", ResourceID: ks.ID.String(), Before: prev,
			After: map[string]any{"kill_switch": ks, "scope": view.Scope, "incident_code": view.IncidentCode,
				"approved_by": strings.TrimSpace(in.ApprovedBy)}}); err != nil {
			return err
		}
		return s.publish(ctx, tx, tenantOrNil(in.TenantID), EventKillSwitchEngaged, ks.ID.String(), killSwitchEngagedData{
			ModuleID: moduleID, Scope: view.Scope, TenantID: in.TenantID, Reason: in.Reason, IncidentCode: view.IncidentCode,
			EngagedBy: actor, EngagedAt: ks.EngagedAt})
	})
	if err != nil {
		return KillSwitchView{}, false, err
	}
	s.d.Platform.Tenancy.Invalidate()
	s.dropOverview()
	change := "engaged"
	if !created {
		change = "updated"
	}
	s.killChanges.WithLabelValues(moduleID, change, view.Scope).Inc()
	if view.IncidentNew {
		s.incidentsTotal.WithLabelValues("opened").Inc()
	}
	return view, created, nil
}

func tenantSuffix(t *uuid.UUID) string {
	if t == nil {
		return ""
	}
	return " " + t.String()
}

// releaseKill releases a kill switch (the row is deleted, D-064).
func (s *service) releaseKill(ctx context.Context, moduleID string, tenantID *uuid.UUID, reason string) (ReleaseResult, error) {
	if _, err := s.manifest(moduleID); err != nil {
		return ReleaseResult{}, err
	}
	if err := validReason("reason", reason); err != nil {
		return ReleaseResult{}, err
	}
	actor := actorString(ctx)
	now := s.now()
	timelineSync := s.d.Flags.Enabled(ctx, uuid.Nil, FlagIncidentTimelineSync)
	res := ReleaseResult{IncidentCodes: []string{}}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.requireTenant(ctx, tx, tenantID); err != nil {
			return err
		}
		if err := s.st.lock(ctx, tx, "kill:"+moduleID+":"+scopeKey(tenantID)); err != nil {
			return err
		}
		prev, err := s.st.killSwitchAt(ctx, tx, moduleID, tenantID, true)
		if err != nil || prev == nil {
			return err // nothing engaged at this scope: idempotent no-op
		}
		if _, err := s.d.Platform.Tenancy.ReviveTx(ctx, tx, moduleID, tenantID); err != nil {
			return err
		}
		res.Released, res.KillSwitch = true, prev
		linked, err := s.st.openKillSwitchIncidents(ctx, tx, moduleID, tenantID)
		if err != nil {
			return err
		}
		for _, id := range linked {
			inc, err := s.st.getIncident(ctx, tx, id, true)
			if err != nil {
				return err
			}
			res.IncidentCodes = append(res.IncidentCodes, inc.Code)
			if !timelineSync {
				continue
			}
			note := fmt.Sprintf("Kill switch released (%s%s) by %s", scopeOf(tenantID), tenantSuffix(tenantID), actor)
			if reason != "" {
				note += ": " + reason
			}
			inc.Timeline = append(inc.Timeline, incidents.TimelineEntry{At: now, Author: actor, Note: note})
			inc.UpdatedAt = now
			if err := s.st.updateIncident(ctx, tx, inc, now); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, tenantOrNil(inc.TenantID), EventIncidentUpdated, inc.ID.String(), incidentData(inc)); err != nil {
				return err
			}
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: tenantID, Action: "ops.kill_switch.released",
			Resource: "platform.kill_switch", ResourceID: prev.ID.String(), Before: prev,
			After: map[string]any{"released": true, "reason": reason, "incident_codes": res.IncidentCodes}}); err != nil {
			return err
		}
		return s.publish(ctx, tx, tenantOrNil(tenantID), EventKillSwitchReleased, prev.ID.String(), killSwitchReleasedData{
			ModuleID: moduleID, Scope: scopeOf(tenantID), TenantID: tenantID, ReleasedBy: actor, ReleasedAt: now})
	})
	if err != nil {
		return ReleaseResult{}, err
	}
	s.d.Platform.Tenancy.Invalidate()
	s.dropOverview()
	if res.Released {
		s.killChanges.WithLabelValues(moduleID, "released", scopeOf(tenantID)).Inc()
	}
	return res, nil
}

// killSwitches lists engaged switches with their scope (moduleID "" = all).
func (s *service) killSwitches(ctx context.Context, moduleID string) ([]KillSwitchView, error) {
	ks, err := s.d.Platform.Tenancy.KillSwitches(ctx, moduleID)
	if err != nil {
		return nil, err
	}
	out := make([]KillSwitchView, 0, len(ks))
	for _, k := range ks {
		out = append(out, KillSwitchView{KillSwitch: k, Scope: scopeOf(k.TenantID)})
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Tenants
// ---------------------------------------------------------------------------

// TenantModule is one module's state for a tenant.
type TenantModule struct {
	ModuleID  string   `json:"module_id"`
	Name      string   `json:"name"`
	Tier      string   `json:"tier"`
	Enabled   bool     `json:"enabled"`
	Killed    bool     `json:"killed"`
	KilledBy  string   `json:"killed_scope,omitempty"` // global | tenant
	DependsOn []string `json:"depends_on"`
}

// TenantDetail is GET /ops/v1/tenants/{id}.
type TenantDetail struct {
	tenancy.Tenant
	Modules      map[string]bool  `json:"modules"`
	ModuleStates []TenantModule   `json:"module_states"`
	KillSwitches []KillSwitchView `json:"kill_switches"`
	Usage        TenantUsage      `json:"usage"`
}

// CreatedTenant is POST /ops/v1/tenants.
type CreatedTenant struct {
	Tenant  tenancy.Tenant  `json:"tenant"`
	Modules map[string]bool `json:"modules"`
	Owner   *OwnerResult    `json:"owner"`
}

// moduleState computes the full module map of a tenant (rows + defaults).
func (s *service) moduleState(rows map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, id := range s.reg.IDs() {
		out[id] = isOn(rows, id)
	}
	return out
}

func (s *service) createTenant(ctx context.Context, in CreateTenantInput) (CreatedTenant, error) {
	if !s.d.Flags.Enabled(ctx, uuid.Nil, FlagTenantCreation) {
		return CreatedTenant{}, apperr.Forbidden("feature_disabled", "tenant creation is switched off (flag ops.tenant_creation)")
	}
	if err := in.validate(); err != nil {
		return CreatedTenant{}, err
	}
	if err := validReason("reason", in.Reason); err != nil {
		return CreatedTenant{}, err
	}
	st, err := s.policySettings(ctx)
	if err != nil {
		return CreatedTenant{}, err
	}
	mans := s.reg.Manifests()
	state := map[string]bool{}
	for id, on := range in.Modules {
		if !s.knownModule(id) {
			return CreatedTenant{}, apperr.Invalid("unknown module", apperr.Field("modules."+id, "unknown_module", "no module "+id))
		}
		state[id] = on
	}
	// Every requested state must be reachable: platform modules stay on, enabled modules need their dependencies.
	for id, on := range state {
		if err := enablementProblem(mans, id, on, false, state, st); err != nil {
			if on {
				return CreatedTenant{}, err
			}
			if ae := apperr.From(err); ae.Code == "module_protected" {
				return CreatedTenant{}, err
			}
		}
	}
	for _, m := range mans {
		if isOn(state, m.ID) {
			if err := enablementProblem(mans, m.ID, true, false, state, st); err != nil {
				return CreatedTenant{}, err
			}
		}
	}
	actor := actorString(ctx)
	var t tenancy.Tenant
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		t, err = s.d.Platform.Tenancy.CreateTenantTx(ctx, tx, tenancy.NewTenant{Slug: in.Slug, Name: in.Name, Country: in.Country,
			Currency: in.Currency, Timezone: in.Timezone, Locale: in.Locale, Plan: in.Plan})
		if err != nil {
			return err
		}
		for id, on := range state {
			if !on {
				if err := s.d.Platform.Tenancy.SetModuleEnabledTx(ctx, tx, t.ID, id, false, actor); err != nil {
					return err
				}
			}
		}
		if s.d.Config.Alpha { // A-01 option 2: everything created on the alpha is purged by `owletly alpha graduate`
			if in.Metadata == nil {
				in.Metadata = map[string]any{}
			}
			in.Metadata["alpha"] = true
		}
		if len(in.Metadata) > 0 {
			md := in.Metadata
			if _, t, err = s.d.Platform.Tenancy.UpdateTenantTx(ctx, tx, t.ID, tenancy.TenantPatch{Metadata: md}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return CreatedTenant{}, err
	}
	s.d.Platform.Tenancy.Invalidate()
	var owner *OwnerResult
	if in.Owner != nil {
		p, _ := httpx.PrincipalFrom(ctx)
		res, oerr := s.owners.ProvisionOwner(ctx, t.ID, *in.Owner, p)
		if oerr != nil {
			// Compensate: nothing was announced yet, so the tenant can go. The
			// request may be what failed (client gone, timeout): the delete
			// must not use its context, or the tenant is left orphaned.
			dctx := context.WithoutCancel(ctx)
			if derr := s.inTx(dctx, func(tx pgx.Tx) error { return s.st.deleteTenant(dctx, tx, t.ID) }); derr != nil {
				s.d.Log.Error("ops: delete tenant after failed owner provisioning", "tenant_id", t.ID, "err", derr)
			}
			s.d.Platform.Tenancy.Invalidate()
			return CreatedTenant{}, oerr
		}
		owner = &res
	}
	modules := s.moduleState(state)
	// The tenant (and its owner) exist now: finish the audit and the
	// ops.tenant.created announcement even if the client disconnects.
	ctx = context.WithoutCancel(ctx)
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		after := map[string]any{"tenant": t, "modules": modules, "reason": in.Reason}
		if owner != nil {
			after["owner"] = map[string]any{"user_id": owner.UserID, "email": owner.Email, "created": owner.Created}
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &t.ID, Action: "ops.tenant.created",
			Resource: "platform.tenant", ResourceID: t.ID.String(), After: after}); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, t.ID, EventTenantCreated, t.ID.String(), tenantCreatedData{TenantID: t.ID, Slug: t.Slug,
			Country: t.Country, Currency: t.Currency, Timezone: t.Timezone, Plan: t.Plan}); err != nil {
			return err
		}
		for _, id := range s.reg.IDs() {
			if !modules[id] {
				if err := s.publish(ctx, tx, t.ID, EventModuleDisabled, t.ID.String(),
					moduleToggledData{TenantID: t.ID, ModuleID: id, By: actor}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return CreatedTenant{}, fmt.Errorf("ops: tenant %s created but its audit/event failed: %w", t.Slug, err)
	}
	s.tenantChanges.WithLabelValues("created").Inc()
	s.dropOverview()
	return CreatedTenant{Tenant: t, Modules: modules, Owner: owner}, nil
}

func (s *service) updateTenant(ctx context.Context, id uuid.UUID, p TenantPatchInput) (tenancy.Tenant, error) {
	if err := p.validate(); err != nil {
		return tenancy.Tenant{}, err
	}
	var before, after tenancy.Tenant
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := scanTenant(tx.QueryRow(ctx, `SELECT `+tenantCols+` FROM platform.tenants t WHERE t.id = $1 FOR UPDATE`, id))
		if err != nil {
			return err
		}
		patch := tenancy.TenantPatch{Name: p.Name, Status: p.Status, Plan: p.Plan, Timezone: p.Timezone, Locale: p.Locale}
		if p.Metadata != nil {
			patch.Metadata = settings.DeepMerge(cur.Metadata, p.Metadata) // null removes a key
		}
		if before, after, err = s.d.Platform.Tenancy.UpdateTenantTx(ctx, tx, id, patch); err != nil {
			return err
		}
		action := "ops.tenant.updated"
		if before.Status != after.Status {
			action = "ops.tenant.status_changed"
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &id, Action: action, Resource: "platform.tenant",
			ResourceID: id.String(), Before: before, After: map[string]any{"tenant": after, "reason": p.Reason}}); err != nil {
			return err
		}
		if before.Status != after.Status {
			return s.publish(ctx, tx, id, EventTenantStatusChanged, id.String(), tenantStatusChangedData{
				TenantID: id, From: before.Status, To: after.Status, Reason: p.Reason})
		}
		return nil
	})
	if err != nil {
		return tenancy.Tenant{}, err
	}
	s.d.Platform.Tenancy.Invalidate()
	s.dropOverview()
	if before.Status != after.Status {
		s.tenantChanges.WithLabelValues("status_" + after.Status).Inc()
	} else {
		s.tenantChanges.WithLabelValues("updated").Inc()
	}
	return after, nil
}

// SetModuleInput is PUT /ops/v1/tenants/{id}/modules/{module}.
type SetModuleInput struct {
	Enabled bool   `json:"enabled"`
	Force   bool   `json:"force,omitempty"` // disable even though enabled modules depend on it
	Reason  string `json:"reason,omitempty"`
}

// SetModuleResult is the enablement outcome.
type SetModuleResult struct {
	TenantID uuid.UUID `json:"tenant_id"`
	ModuleID string    `json:"module_id"`
	Enabled  bool      `json:"enabled"`
	Changed  bool      `json:"changed"`
}

func (s *service) setTenantModule(ctx context.Context, tenantID uuid.UUID, moduleID string, in SetModuleInput) (SetModuleResult, error) {
	if _, err := s.manifest(moduleID); err != nil {
		return SetModuleResult{}, err
	}
	if err := validReason("reason", in.Reason); err != nil {
		return SetModuleResult{}, err
	}
	st, err := s.policySettings(ctx)
	if err != nil {
		return SetModuleResult{}, err
	}
	actor := actorString(ctx)
	res := SetModuleResult{TenantID: tenantID, ModuleID: moduleID, Enabled: in.Enabled}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.requireTenant(ctx, tx, &tenantID); err != nil {
			return err
		}
		// The dependency check reads the tenant's whole module set: serialise
		// enablement changes per tenant, or disabling a dependency while a
		// dependent is being enabled leaves the dependent on alone.
		if err := s.st.lock(ctx, tx, "modules:"+tenantID.String()); err != nil {
			return err
		}
		rows, err := s.st.tenantModules(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		state := s.moduleState(rows)
		if state[moduleID] == in.Enabled {
			return nil
		}
		if err := enablementProblem(s.reg.Manifests(), moduleID, in.Enabled, in.Force, state, st); err != nil {
			return err
		}
		if err := s.d.Platform.Tenancy.SetModuleEnabledTx(ctx, tx, tenantID, moduleID, in.Enabled, actor); err != nil {
			return err
		}
		res.Changed = true
		typ, verb := EventModuleDisabled, "disabled"
		if in.Enabled {
			typ, verb = EventModuleEnabled, "enabled"
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tenantID, Action: "ops.tenant_module." + verb,
			Resource: "platform.tenant_module", ResourceID: tenantID.String() + ":" + moduleID,
			Before: map[string]any{"enabled": !in.Enabled}, After: map[string]any{"enabled": in.Enabled, "force": in.Force, "reason": in.Reason}}); err != nil {
			return err
		}
		return s.publish(ctx, tx, tenantID, typ, tenantID.String(), moduleToggledData{TenantID: tenantID, ModuleID: moduleID, By: actor})
	})
	if err != nil {
		return SetModuleResult{}, err
	}
	if res.Changed {
		s.d.Platform.Tenancy.Invalidate()
		s.tenantChanges.WithLabelValues("module_" + map[bool]string{true: "enabled", false: "disabled"}[in.Enabled]).Inc()
	}
	return res, nil
}

func (s *service) tenantModuleStates(ctx context.Context, tenantID uuid.UUID, rows map[string]bool, ks []KillSwitchView) []TenantModule {
	out := make([]TenantModule, 0, len(rows))
	for _, m := range s.reg.Manifests() {
		tm := TenantModule{ModuleID: m.ID, Name: m.Name, Tier: m.Tier, Enabled: isOn(rows, m.ID), DependsOn: append([]string{}, m.DependsOn...)}
		for _, k := range ks {
			if k.ModuleID != m.ID {
				continue
			}
			if k.TenantID == nil {
				tm.Killed, tm.KilledBy = true, ScopeGlobal
			} else if *k.TenantID == tenantID && !tm.Killed {
				tm.Killed, tm.KilledBy = true, ScopeTenant
			}
		}
		out = append(out, tm)
	}
	return out
}

func (s *service) getTenant(ctx context.Context, id uuid.UUID, reason string) (TenantDetail, error) {
	var out TenantDetail
	all, err := s.killSwitches(ctx, "")
	if err != nil {
		return out, err
	}
	err = s.inReadTx(ctx, func(tx pgx.Tx) error {
		t, err := s.st.tenant(ctx, tx, id)
		if err != nil {
			return err
		}
		rows, err := s.st.tenantModules(ctx, tx, id)
		if err != nil {
			return err
		}
		loc, lerr := time.LoadLocation(t.Timezone)
		if lerr != nil {
			loc = clock.Dhaka
		}
		now := s.now()
		y, mo, d := now.In(loc).Date()
		usage, err := s.st.tenantUsage(ctx, tx, id, time.Date(y, mo, d, 0, 0, 0, 0, loc), now)
		if err != nil {
			return err
		}
		out = TenantDetail{Tenant: t, Modules: s.moduleState(rows), Usage: usage, KillSwitches: []KillSwitchView{}}
		for _, k := range all {
			if k.TenantID != nil && *k.TenantID == id {
				out.KillSwitches = append(out.KillSwitches, k)
			}
		}
		out.ModuleStates = s.tenantModuleStates(ctx, id, rows, all)
		return nil
	})
	if err != nil {
		return TenantDetail{}, err
	}
	return out, s.viewedTenantData(ctx, id, "platform.tenant", id.String(), reason)
}

// tenantModulesView lists every module's state for a tenant.
func (s *service) tenantModulesView(ctx context.Context, id uuid.UUID) ([]TenantModule, error) {
	all, err := s.killSwitches(ctx, "")
	if err != nil {
		return nil, err
	}
	var rows map[string]bool
	err = s.inReadTx(ctx, func(tx pgx.Tx) error {
		if err := s.requireTenant(ctx, tx, &id); err != nil {
			return err
		}
		var err error
		rows, err = s.st.tenantModules(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.tenantModuleStates(ctx, id, rows, all), nil
}

func (s *service) listTenants(ctx context.Context, q, status string, after *tenantCursor, limit int) ([]TenantRow, error) {
	status = strings.ToLower(strings.TrimSpace(status))
	if status != "" && !slices.Contains([]string{tenancy.StatusActive, tenancy.StatusSuspended, tenancy.StatusArchived}, status) {
		return nil, apperr.Invalid("invalid status", apperr.Field("status", "invalid", "active|suspended|archived"))
	}
	var out []TenantRow
	err := s.inReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listTenants(ctx, tx, likeEscape(strings.TrimSpace(q)), status, after, limit)
		return err
	})
	return out, err
}

// manifestFor masks secret defaults of a manifest for display.
func (s *service) manifestFor(man module.Manifest, vis int) module.Manifest {
	paths := secretPaths(man.Settings.Schema)
	if len(paths) > 0 {
		man.Settings.Defaults = maskDoc(man.Settings.Defaults, paths, vis)
	}
	return man
}
