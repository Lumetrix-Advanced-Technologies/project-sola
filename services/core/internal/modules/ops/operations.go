package ops

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/incidents"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// ---------------------------------------------------------------------------
// Jobs
// ---------------------------------------------------------------------------

func (s *service) retryJob(ctx context.Context, id uuid.UUID, reason string) (jobs.Job, error) {
	if err := validReason("reason", reason); err != nil {
		return jobs.Job{}, err
	}
	before, err := s.d.Jobs.Get(ctx, id)
	if err != nil {
		return jobs.Job{}, err
	}
	after, err := s.d.Jobs.Retry(ctx, id)
	if err != nil {
		return jobs.Job{}, err
	}
	// The retry happened: record it even if the client has gone meanwhile.
	err = s.d.Audit.RecordStandalone(context.WithoutCancel(ctx), audit.Entry{TenantID: before.TenantID, Action: "ops.job.retried", Resource: "platform.job",
		ResourceID: id.String(), Before: jobAuditView(before), After: map[string]any{"job": jobAuditView(after), "reason": reason}})
	return after, err
}

func (s *service) cancelJob(ctx context.Context, id uuid.UUID, reason string) (jobs.Job, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return jobs.Job{}, apperr.Invalid("reason required", apperr.Field("reason", "required", "say why the job is cancelled"))
	}
	if err := validReason("reason", reason); err != nil {
		return jobs.Job{}, err
	}
	before, err := s.d.Jobs.Get(ctx, id)
	if err != nil {
		return jobs.Job{}, err
	}
	after, err := s.d.Jobs.Cancel(ctx, id, reason+" (by "+actorString(ctx)+")")
	if err != nil {
		return jobs.Job{}, err
	}
	err = s.d.Audit.RecordStandalone(context.WithoutCancel(ctx), audit.Entry{TenantID: before.TenantID, Action: "ops.job.cancelled", Resource: "platform.job",
		ResourceID: id.String(), Before: jobAuditView(before), After: map[string]any{"job": jobAuditView(after), "reason": reason}})
	return after, err
}

// maxJobFetch is the platform queue's List cap: above it, jobs.Queue.List
// silently falls back to 50 rows.
const maxJobFetch = 200

// jobFetchLimit is how many rows to ask the queue for: one more than the page
// (to detect a next page), but never above maxJobFetch.
func jobFetchLimit(limit int) int {
	if limit+1 > maxJobFetch {
		return maxJobFetch
	}
	return limit + 1
}

// jobPage returns one page of jobs (newest first) and the next cursor ("" =
// last page). Asking for limit+1 = 201 rows made the queue return 50, so a
// limit=200 page showed 50 jobs and no cursor; at the cap a one-row probe
// decides whether another page exists.
func (s *service) jobPage(ctx context.Context, f jobs.Filter, limit int) ([]jobs.Job, string, error) {
	f.Limit = jobFetchLimit(limit)
	list, err := s.d.Jobs.List(ctx, f)
	if err != nil {
		return nil, "", err
	}
	if len(list) > limit {
		return list[:limit], encodeIDCursor(list[limit-1].ID), nil
	}
	if len(list) == limit && f.Limit == limit {
		probe := f
		probe.Limit, probe.Before = 1, list[limit-1].ID
		more, err := s.d.Jobs.List(ctx, probe)
		if err != nil {
			return nil, "", err
		}
		if len(more) > 0 {
			return list, encodeIDCursor(list[limit-1].ID), nil
		}
	}
	if list == nil {
		list = []jobs.Job{}
	}
	return list, "", nil
}

// validJobStatus reports whether s is "" or a job status.
func validJobStatus(s string) bool {
	switch s {
	case "", jobs.StatusPending, jobs.StatusRunning, jobs.StatusDone, jobs.StatusFailed, jobs.StatusDead:
		return true
	}
	return false
}

func errJobStatus() error {
	return apperr.Invalid("invalid status", apperr.Field("status", "invalid", "pending|running|done|failed|dead"))
}

// jobAuditView drops the payload (tenant data) from audit snapshots.
func jobAuditView(j jobs.Job) map[string]any {
	return map[string]any{"id": j.ID, "kind": j.Kind, "status": j.Status, "attempts": j.Attempts, "max_attempts": j.MaxAttempts,
		"run_at": j.RunAt, "last_error": j.LastError}
}

// ---------------------------------------------------------------------------
// Outbox
// ---------------------------------------------------------------------------

// OutboxView is GET /ops/v1/outbox.
type OutboxView struct {
	events.OutboxStatus
	Failed          int64                `json:"failed"` // = retrying (rows that failed at least once)
	LagSeconds      float64              `json:"lag_seconds"`
	OldestPendingAt *time.Time           `json:"oldest_pending_at"`
	Failures        []events.OutboxError `json:"failures"`
	DeadLetterList  []events.DeadLetter  `json:"dead_letter_list"`
}

func (s *service) outbox(ctx context.Context) (OutboxView, error) {
	st, err := s.d.Platform.Relay.Status(ctx)
	if err != nil {
		return OutboxView{}, err
	}
	dl, err := s.d.Platform.Relay.DeadLetters(ctx, "", 20)
	if err != nil {
		return OutboxView{}, err
	}
	if dl == nil {
		dl = []events.DeadLetter{}
	}
	v := OutboxView{OutboxStatus: st, Failed: st.Retrying, LagSeconds: st.OldestPendingSec, Failures: st.LastErrors, DeadLetterList: dl}
	if st.Pending > 0 {
		at := s.now().Add(-time.Duration(st.OldestPendingSec * float64(time.Second)))
		v.OldestPendingAt = &at
	}
	return v, nil
}

// ReplayInput is POST /ops/v1/outbox/replay.
type ReplayInput struct {
	Consumer     string      `json:"consumer,omitempty"`
	EventID      *uuid.UUID  `json:"event_id,omitempty"`
	IDs          []uuid.UUID `json:"ids,omitempty"`
	All          bool        `json:"all,omitempty"`           // every dead letter (of consumer, if set)
	RetryFailing bool        `json:"retry_failing,omitempty"` // make failing outbox rows due now
	Type         string      `json:"type,omitempty"`          // type prefix for retry_failing
	Reason       string      `json:"reason,omitempty"`
}

// ReplayResult reports what was re-queued.
type ReplayResult struct {
	Replayed      int64       `json:"replayed"`       // dead letters re-queued
	Missing       []uuid.UUID `json:"missing"`        // ids that were not dead letters
	RetriedNow    int64       `json:"retried_now"`    // failing outbox rows made due
	ConsumerScope string      `json:"consumer_scope"` // "" = all consumers
}

var consumerRe = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}__[a-z][a-z0-9_]{0,62}$`)

func (s *service) replay(ctx context.Context, in ReplayInput) (ReplayResult, error) {
	in.Consumer = strings.TrimSpace(in.Consumer)
	var fes []apperr.FieldError
	if in.Consumer != "" && !consumerRe.MatchString(in.Consumer) {
		fes = append(fes, apperr.Field("consumer", "invalid", "consumer names look like <module>__<handler>"))
	}
	if in.EventID == nil && len(in.IDs) == 0 && !in.All && !in.RetryFailing {
		fes = append(fes, apperr.Field("ids", "required", "give event_id, ids, all=true (every dead letter) or retry_failing=true"))
	}
	if len(in.IDs) > 500 {
		fes = append(fes, apperr.Field("ids", "too_many", "at most 500 ids per call"))
	}
	if len(in.Reason) > 500 {
		fes = append(fes, apperr.Field("reason", "too_long", "at most 500 characters"))
	}
	if len(fes) > 0 {
		return ReplayResult{}, apperr.Invalid("invalid replay request", fes...)
	}
	res := ReplayResult{Missing: []uuid.UUID{}, ConsumerScope: in.Consumer}
	targets := append([]uuid.UUID(nil), in.IDs...)
	if in.EventID != nil {
		targets = append(targets, *in.EventID)
	}
	for _, id := range targets {
		n, err := s.d.Platform.Relay.Replay(ctx, in.Consumer, id)
		if apperr.IsNotFound(err) {
			res.Missing = append(res.Missing, id)
			continue
		}
		if err != nil {
			return res, err
		}
		res.Replayed += n
	}
	if in.All {
		n, err := s.d.Platform.Relay.Replay(ctx, in.Consumer, uuid.Nil)
		if err != nil && !apperr.IsNotFound(err) {
			return res, err
		}
		res.Replayed += n
	}
	// Replays above already committed: audit them even if the client is gone.
	ctx = context.WithoutCancel(ctx)
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if in.RetryFailing {
			n, err := s.st.retryFailingOutbox(ctx, tx, strings.TrimSpace(in.Type), s.now())
			if err != nil {
				return err
			}
			res.RetriedNow = n
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "ops.outbox.replayed", Resource: "platform.outbox",
			ResourceID: in.Consumer, Before: map[string]any{"request": in}, After: res})
	})
	return res, err
}

// ---------------------------------------------------------------------------
// Incidents
// ---------------------------------------------------------------------------

func (s *service) createIncident(ctx context.Context, in IncidentInput) (Incident, error) {
	if err := in.validate(s.knownModule); err != nil {
		return Incident{}, err
	}
	actor := actorString(ctx)
	now := s.now()
	inc := Incident{Source: "manual"}
	inc.Incident = incidents.Incident{ID: ids.New(), TenantID: in.TenantID, Title: in.Title, Severity: in.Severity,
		Status: incidents.StatusInvestigating, ModuleID: in.ModuleID, Summary: in.Summary,
		Timeline: []incidents.TimelineEntry{{At: now, Author: actor, Status: incidents.StatusInvestigating, Note: "incident opened"}},
		OpenedBy: actor, OpenedAt: now, UpdatedAt: now}
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.requireTenant(ctx, tx, in.TenantID); err != nil {
			return err
		}
		var err error
		if inc, err = s.st.insertIncident(ctx, tx, inc, "", nil, now); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: in.TenantID, Action: "ops.incident.opened",
			Resource: "platform.incident", ResourceID: inc.ID.String(), After: inc}); err != nil {
			return err
		}
		return s.publish(ctx, tx, tenantOrNil(in.TenantID), EventIncidentOpened, inc.ID.String(), incidentData(inc))
	})
	if err != nil {
		return Incident{}, err
	}
	s.incidentsTotal.WithLabelValues("opened").Inc()
	s.dropOverview()
	return inc, nil
}

func (s *service) getIncident(ctx context.Context, idOrCode string) (Incident, error) {
	var out Incident
	err := s.inReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.getIncident(ctx, tx, idOrCode, false)
		return err
	})
	return out, err
}

func (s *service) listIncidents(ctx context.Context, f incidentFilter) ([]Incident, error) {
	if f.Status != "" && f.Status != "open" && !validStatus(f.Status) {
		return nil, apperr.Invalid("invalid status", apperr.Field("status", "invalid", "open|"+strings.Join(statuses, "|")))
	}
	if f.Severity != "" && !validSeverity(f.Severity) {
		return nil, apperr.Invalid("invalid severity", apperr.Field("severity", "invalid", strings.Join(severities, "|")))
	}
	var out []Incident
	err := s.inReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listIncidents(ctx, tx, f)
		return err
	})
	return out, err
}

// patchIncident applies p atomically (row lock; timeline appends never race).
func (s *service) patchIncident(ctx context.Context, idOrCode string, p IncidentPatch) (Incident, error) {
	actor := actorString(ctx)
	now := s.now()
	var out Incident
	var evType string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := s.st.getIncident(ctx, tx, idOrCode, true)
		if err != nil {
			return err
		}
		next, changed, err := applyIncidentPatch(cur, p, now, actor, s.knownModule)
		if err != nil {
			return err
		}
		out = next
		if !changed {
			return nil
		}
		if err := s.st.updateIncident(ctx, tx, next, now); err != nil {
			return err
		}
		evType = incidentEventType(cur, next)
		action := "ops.incident.updated"
		if evType == EventIncidentResolved {
			action = "ops.incident.resolved"
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: next.TenantID, Action: action, Resource: "platform.incident",
			ResourceID: next.ID.String(), Before: cur, After: next}); err != nil {
			return err
		}
		return s.publish(ctx, tx, tenantOrNil(next.TenantID), evType, next.ID.String(), incidentData(next))
	})
	if err != nil {
		return Incident{}, err
	}
	if evType != "" {
		s.incidentsTotal.WithLabelValues(strings.TrimPrefix(evType, "ops.incident.")).Inc()
		s.dropOverview()
	}
	return out, nil
}

func (s *service) appendTimeline(ctx context.Context, idOrCode string, in TimelineInput) (Incident, error) {
	note := strings.TrimSpace(in.Note)
	if note == "" {
		return Incident{}, apperr.Invalid("note required", apperr.Field("note", "required", "what happened, what was done"))
	}
	p := IncidentPatch{Note: note}
	if st := strings.TrimSpace(in.Status); st != "" {
		p.Status = &st
	}
	return s.patchIncident(ctx, idOrCode, p)
}

// ResolveInput is POST /ops/v1/incidents/{id}/resolve.
type ResolveInput struct {
	RootCause string `json:"root_cause,omitempty"`
	Note      string `json:"note,omitempty"`
}

func (s *service) resolveIncident(ctx context.Context, idOrCode string, in ResolveInput) (Incident, error) {
	resolved := incidents.StatusResolved
	p := IncidentPatch{Status: &resolved, Note: in.Note}
	if strings.TrimSpace(in.RootCause) != "" {
		rc := strings.TrimSpace(in.RootCause)
		p.RootCause = &rc
	}
	return s.patchIncident(ctx, idOrCode, p)
}

// deleteIncident removes a DRAFT incident (auto-opened, never confirmed).
// Confirmed incidents are permanent records: resolve them instead.
func (s *service) deleteIncident(ctx context.Context, idOrCode string) error {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := s.st.getIncident(ctx, tx, idOrCode, true)
		if err != nil {
			return err
		}
		if !cur.Draft {
			return apperr.Unprocessable("incident_not_draft", "only draft incidents can be deleted; resolve "+cur.Code+" instead")
		}
		if err := s.st.deleteIncident(ctx, tx, cur.ID); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: cur.TenantID, Action: "ops.incident.deleted",
			Resource: "platform.incident", ResourceID: cur.ID.String(), Before: cur}); err != nil {
			return err
		}
		d := incidentData(cur)
		d.Status, d.Dismissed = incidents.StatusResolved, true
		return s.publish(ctx, tx, tenantOrNil(cur.TenantID), EventIncidentResolved, cur.ID.String(), d)
	})
	if err == nil {
		s.incidentsTotal.WithLabelValues("deleted").Inc()
		s.dropOverview()
	}
	return err
}

// ---------------------------------------------------------------------------
// Actions
// ---------------------------------------------------------------------------

// RunActionInput is POST /ops/v1/modules/{id}/actions/{key}.
type RunActionInput struct {
	Input    json.RawMessage `json:"input,omitempty"`
	TenantID *uuid.UUID      `json:"tenant_id,omitempty" ts:"null"`
	Confirm  bool            `json:"confirm,omitempty"`
	Reason   string          `json:"reason,omitempty"`
}

// ActionResult is the outcome of a successful action.
type ActionResult struct {
	Action     string     `json:"action"`
	ModuleID   string     `json:"module_id"`
	OK         bool       `json:"ok"`
	Result     any        `json:"result" ts:"?"`
	TenantID   *uuid.UUID `json:"tenant_id"`
	Dangerous  bool       `json:"dangerous"`
	DurationMS int64      `json:"duration_ms"`
}

// ActionView is one action with its last run.
type ActionView struct {
	module.ActionSpec
	Runnable bool       `json:"runnable"`
	LastRun  *ActionRun `json:"last_run"`
}

var (
	actionSchemaMu sync.Mutex
	actionSchemas  = map[string]*jsonschemax.Schema{}
)

func compiledActionSchema(spec module.ActionSpec) (*jsonschemax.Schema, error) {
	actionSchemaMu.Lock()
	defer actionSchemaMu.Unlock()
	if sc, ok := actionSchemas[spec.Key]; ok {
		return sc, nil
	}
	sc, err := jsonschemax.Compile("ops-actions/"+spec.Key, spec.InputSchema)
	if err != nil {
		return nil, err
	}
	actionSchemas[spec.Key] = sc
	return sc, nil
}

// sensitiveKeyRe matches input/result keys whose values must never reach the
// audit log (Registry.Invoke audits raw input/result; ops does not). A token is
// a credential when its key ENDS in token (token, access_token, bot_token,
// accessToken, ...): counts of action tokens (tokens, tokens_left,
// top_up_tokens, ...) are kept, so the audit of billing.grant_tokens records
// how many were granted (review 2026-12-11).
var sensitiveKeyRe = regexp.MustCompile(`(?i)(password|passphrase|secret|token$|api_?key|private_?key|credential|otp|pin$)`)

// redactSensitive masks secret-looking keys and schema-marked secrets in v.
func redactSensitive(v any, schema map[string]any) any {
	doc := v
	if raw, ok := v.(json.RawMessage); ok {
		if len(raw) == 0 {
			return nil
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return "[unparseable input]"
		}
	} else {
		b, err := json.Marshal(v)
		if err != nil {
			return "[unserialisable]"
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			return "[unserialisable]"
		}
	}
	var walk func(x any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if sensitiveKeyRe.MatchString(k) {
					if s, ok := val.(string); ok && s == "" {
						continue
					}
					t[k] = maskDots
					continue
				}
				t[k] = walk(val)
			}
			return t
		case []any:
			for i := range t {
				t[i] = walk(t[i])
			}
			return t
		}
		return x
	}
	doc = walk(doc)
	if m, ok := doc.(map[string]any); ok && schema != nil {
		doc = maskDoc(m, secretPaths(schema), 0)
	}
	return doc
}

func (s *service) listActions(ctx context.Context, moduleID string) ([]ActionView, error) {
	man, err := s.manifest(moduleID)
	if err != nil {
		return nil, err
	}
	m, _ := s.reg.Get(moduleID)
	_, runnable := m.(module.ActionRunner)
	keys := make([]string, 0, len(man.Actions))
	for _, a := range man.Actions {
		keys = append(keys, a.Key)
	}
	var runs map[string]ActionRun
	if err := s.inReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		runs, err = s.st.lastActionRuns(ctx, tx, keys)
		return err
	}); err != nil {
		return nil, err
	}
	out := make([]ActionView, 0, len(man.Actions))
	for _, a := range man.Actions {
		v := ActionView{ActionSpec: a, Runnable: runnable}
		if r, ok := runs[a.Key]; ok {
			r := r
			v.LastRun = &r
		}
		out = append(out, v)
	}
	return out, nil
}

// runAction validates and runs a manifest action, then audits the call and
// publishes ops.action.executed in one transaction (also for failures).
func (s *service) runAction(ctx context.Context, moduleID, key string, in RunActionInput) (ActionResult, error) {
	m, spec, ok := s.reg.Action(key)
	if !ok || m.Manifest().ID != moduleID {
		return ActionResult{}, apperr.NotFound("action", key)
	}
	if _, ok := m.(module.ActionRunner); !ok {
		return ActionResult{}, apperr.Unprocessable("action_not_runnable", "module "+moduleID+" does not implement actions")
	}
	if err := validReason("reason", in.Reason); err != nil {
		return ActionResult{}, err
	}
	switch spec.Scope {
	case module.ScopeTenant:
		if in.TenantID == nil {
			return ActionResult{}, apperr.Invalid("tenant required", apperr.Field("tenant_id", "required", "this action is tenant-scoped"))
		}
	case module.ScopeGlobal:
		if in.TenantID != nil {
			return ActionResult{}, apperr.Invalid("global action", apperr.Field("tenant_id", "not_allowed", "this action is global"))
		}
	}
	input := in.Input
	if len(input) == 0 || string(input) == "null" {
		input = json.RawMessage(`{}`)
	}
	if spec.InputSchema != nil {
		sc, err := compiledActionSchema(spec)
		if err != nil {
			return ActionResult{}, apperr.Internal(err)
		}
		if err := sc.ValidateJSON(input); err != nil {
			return ActionResult{}, err
		}
	}
	if spec.Dangerous && !in.Confirm {
		return ActionResult{}, apperr.Unprocessable("confirmation_required", "action "+key+" is dangerous; resend with confirm=true")
	}
	if in.TenantID != nil {
		if err := s.inReadTx(ctx, func(tx pgx.Tx) error { return s.requireTenant(ctx, tx, in.TenantID) }); err != nil {
			return ActionResult{}, err
		}
	}
	actor := audit.ActorFrom(ctx)
	call := module.ActionCall{Key: key, TenantID: in.TenantID, Input: input, Actor: actor, Confirm: in.Confirm}
	start := time.Now()
	res, runErr := s.reg.Invoke(ctx, call, nil) // ops audits below (with the reason, secrets redacted)
	dur := time.Since(start).Milliseconds()
	outcome := "ok"
	after := map[string]any{"ok": runErr == nil, "duration_ms": dur}
	if runErr != nil {
		outcome = "failed"
		ae := apperr.From(runErr)
		after["error"] = map[string]any{"code": ae.Code, "message": ae.Message}
	} else if res != nil {
		after["result"] = redactSensitive(res, nil)
	}
	// The action has run (its effects are committed): the audit row and
	// ops.action.executed must not depend on the client staying connected.
	// Every statement below uses actx — a tx begun with a detached context
	// still fails each Exec that is handed the cancelled request context.
	actx := context.WithoutCancel(ctx)
	auditErr := s.inTx(actx, func(tx pgx.Tx) error {
		if err := s.d.Audit.Record(actx, tx, audit.Entry{TenantID: in.TenantID, Actor: actor, Action: key, Resource: "action",
			ResourceID: key, Before: map[string]any{"input": redactSensitive(input, spec.InputSchema), "confirm": in.Confirm, "reason": in.Reason},
			After: after}); err != nil {
			return err
		}
		return s.publish(actx, tx, tenantOrNil(in.TenantID), EventActionExecuted, key, actionExecutedData{
			ModuleID: moduleID, ActionKey: key, Scope: spec.Scope, TenantID: in.TenantID, Dangerous: spec.Dangerous,
			Actor: actor.String(), Outcome: outcome})
	})
	s.actions.WithLabelValues(moduleID, key, outcome).Inc()
	if runErr != nil {
		return ActionResult{}, runErr
	}
	if auditErr != nil {
		return ActionResult{}, apperr.Internal(auditErr).WithMessage("action %s ran but its audit failed", key)
	}
	return ActionResult{Action: key, ModuleID: moduleID, OK: true, Result: res, TenantID: in.TenantID,
		Dangerous: spec.Dangerous, DurationMS: dur}, nil
}
