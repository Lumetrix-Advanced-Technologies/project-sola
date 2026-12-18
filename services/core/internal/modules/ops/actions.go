package ops

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Manifest actions of ops itself. Registry.Invoke already validated the input
// against InputSchema and enforced confirm for dangerous ones.

var actionSpecs = []module.ActionSpec{
	{Key: ActionVacuumIdempotency, Title: "Vacuum idempotency keys",
		Description: "Deletes expired Idempotency-Key records and in-progress records stuck longer than stale_in_progress_minutes " +
			"(a crashed request leaves its key 'in progress', blocking client retries with that key for 24 h). dry_run only counts.",
		Scope: module.ScopeGlobal,
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
			"dry_run":                   map[string]any{"type": "boolean"},
			"stale_in_progress_minutes": map[string]any{"type": "integer", "minimum": 1, "maximum": 1440},
		}}},
	{Key: ActionPruneEvents, Title: "Prune events buffer",
		Description: "Deletes published outbox rows and processed inbox rows older than older_than_hours (dead letters are kept). " +
			"Shrinks platform.outbox but removes replay history for that window. dry_run only counts.",
		Dangerous: true, Scope: module.ScopeGlobal,
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
			"older_than_hours": map[string]any{"type": "integer", "minimum": 1, "maximum": 720},
			"dry_run":          map[string]any{"type": "boolean"},
		}}},
	{Key: ActionReindexKB, Title: "Re-index knowledge base",
		Description: "Rebuilds the knowledge-base tree and search index from OWLETLY_KB_DIR now (on the replica that runs the action).",
		Scope:       module.ScopeGlobal,
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}}},
	{Key: ActionAuditRetention, Title: "Enforce audit retention",
		Description: "Removes platform.audit_log rows older than audit_retention_days through platform.prune_audit_log " +
			"(audit_log is append-only otherwise). Rows younger than 7 years are always kept; a run that deletes rows audits it " +
			"(ops.audit_log.pruned). dry_run only counts.",
		Dangerous: true, Scope: module.ScopeGlobal,
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
			"dry_run": map[string]any{"type": "boolean"},
		}}},
	{Key: ActionInvalidateCaches, Title: "Invalidate control-plane caches",
		Description: "Drops this replica's cached settings, flags, tenancy guard state, overview and KB index (other replicas converge within their TTLs).",
		Scope:       module.ScopeGlobal,
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}}},
}

func init() { actionSpecs = append(actionSpecs, alphaActionSpecs...) }

// RunAction implements module.ActionRunner.
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	s := m.svc
	switch call.Key {
	case ActionVacuumIdempotency:
		in := struct {
			DryRun       bool `json:"dry_run"`
			StaleMinutes *int `json:"stale_in_progress_minutes"`
		}{}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		stale := 15
		if in.StaleMinutes != nil {
			stale = *in.StaleMinutes
		}
		return s.vacuumIdempotency(ctx, in.DryRun, time.Duration(stale)*time.Minute)
	case ActionPruneEvents:
		in := struct {
			Hours  *int `json:"older_than_hours"`
			DryRun bool `json:"dry_run"`
		}{}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		hours := 168
		if in.Hours != nil {
			hours = *in.Hours
		}
		return s.pruneEvents(ctx, time.Duration(hours)*time.Hour, in.DryRun)
	case ActionReindexKB:
		return s.reindexKB(ctx)
	case ActionAuditRetention:
		in := struct {
			DryRun bool `json:"dry_run"`
		}{}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.auditRetention(ctx, in.DryRun)
	case ActionInvalidateCaches:
		s.invalidateCaches()
		return map[string]any{"invalidated": []string{"settings", "flags", "tenancy", "overview", "kb", "guard"}}, nil
	case ActionCreateTesterWorkspace:
		var in TesterWorkspaceInput
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.createTesterWorkspace(ctx, in)
	case ActionAddWorkspaceMember:
		var in AddMemberInput
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.addWorkspaceMember(ctx, *call.TenantID, in)
	}
	return nil, apperr.NotFound("action", call.Key)
}

func (s *service) vacuumIdempotency(ctx context.Context, dryRun bool, stale time.Duration) (map[string]any, error) {
	now := s.now()
	var c IdempotencyCounts
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		if dryRun {
			c, err = s.st.idempotencyCounts(ctx, tx, now, now.Add(-stale))
			return err
		}
		c, err = s.st.vacuumIdempotency(ctx, tx, now, now.Add(-stale))
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"dry_run": dryRun, "expired": c.Expired, "stale_in_progress": c.StaleInProgress, "remaining": c.Remaining,
		"stale_in_progress_minutes": int(stale.Minutes())}, nil
}

func (s *service) pruneEvents(ctx context.Context, olderThan time.Duration, dryRun bool) (map[string]any, error) {
	cut := s.now().Add(-olderThan)
	out := map[string]any{"dry_run": dryRun, "older_than_hours": int(olderThan.Hours()), "cutoff": cut}
	if dryRun {
		var ob, ib int64
		err := s.inReadTx(ctx, func(tx pgx.Tx) error {
			var err error
			ob, ib, err = s.st.publishedOutboxOlderThan(ctx, tx, cut)
			return err
		})
		if err != nil {
			return nil, err
		}
		out["outbox_rows"], out["inbox_rows"] = ob, ib
		return out, nil
	}
	n, err := s.d.Platform.Relay.Prune(ctx, olderThan)
	if err != nil {
		return nil, err
	}
	out["deleted"] = n
	return out, nil
}

func (s *service) reindexKB(ctx context.Context) (map[string]any, error) {
	st := s.settings(ctx)
	start := time.Now()
	s.kb.invalidate()
	entries, docs, err := s.kb.index(s.now(), time.Duration(st.KBIndexTTLSeconds)*time.Second, st.KBMaxFiles, int64(st.KBMaxFileBytes))
	if err != nil {
		return nil, err
	}
	files, dirs := 0, 0
	var bytes int64
	for _, e := range entries {
		if e.Kind == "dir" {
			dirs++
		} else {
			files++
			bytes += e.Size
		}
	}
	return map[string]any{"files": files, "dirs": dirs, "documents": len(docs), "bytes": bytes,
		"took_ms": time.Since(start).Milliseconds()}, nil
}

// AuditRetentionFloorDays is the shortest audit retention, 7 years (security.md §6.3; BUG-0132). The database enforces
// the same floor (platform.prune_audit_log and the audit_log trigger never delete rows younger than now() - 7 years).
const AuditRetentionFloorDays = 7 * 365

// auditLogPruned is the audit action of a retention run that deleted audit rows (how many, the cutoff).
const auditLogPruned = "ops.audit_log.pruned"

// auditRetention counts and prunes (platform.prune_audit_log, platform migration 0004) audit rows older than
// audit_retention_days, never younger than 7 years.
func (s *service) auditRetention(ctx context.Context, dryRun bool) (map[string]any, error) {
	st := s.settings(ctx)
	now := s.now()
	cut := now.AddDate(0, 0, -st.AuditRetentionDays)
	if floor := now.AddDate(-7, 0, 0); floor.Before(cut) {
		cut = floor // what the database deletes at most, so the dry run counts the same rows
	}
	out := map[string]any{"dry_run": dryRun, "retention_days": st.AuditRetentionDays, "cutoff": cut}
	var counted bool
	var past, pruned int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		counted, pruned = false, 0
		n, err := s.st.auditOlderThan(ctx, tx, cut)
		if err != nil {
			return err
		}
		out["past_retention"] = n
		past, counted = n, true
		has, err := s.st.auditPruneFunction(ctx, tx)
		if err != nil {
			return err
		}
		out["prune_function"] = has
		if dryRun || n == 0 {
			out["deleted"] = int64(0)
			return nil
		}
		if !has {
			out["deleted"] = int64(0)
			out["note"] = "platform.prune_audit_log(timestamptz) is missing: run the platform migrations (0004_audit_prune)"
			return nil
		}
		deleted, err := s.st.pruneAudit(ctx, tx, cut)
		if err != nil {
			return err
		}
		out["deleted"] = deleted
		if deleted > 0 { // deleting audit rows leaves its own trace, committed with the delete (the daily job included)
			if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: auditLogPruned, Resource: "platform.audit_log",
				After: map[string]any{"deleted": deleted, "cutoff": cut, "retention_days": st.AuditRetentionDays}}); err != nil {
				return err
			}
		}
		pruned = deleted
		return nil
	})
	// The gauge reports what is committed (BUG-0132 review): set inside the transaction, a prune that then rolled back
	// (its audit row failing) showed its rows as gone until the next run. A rolled-back prune deleted nothing.
	if counted {
		if err != nil {
			pruned = 0
		}
		s.auditPastRetention.WithLabelValues().Set(float64(past - pruned))
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *service) invalidateCaches() {
	s.d.Settings.Invalidate("")
	s.d.Flags.Invalidate()
	s.d.Platform.Tenancy.Invalidate()
	s.dropOverview()
	s.kb.invalidate()
	if s.guard != nil {
		s.guard.invalidate()
	}
}

// runAuditRetentionJob is the daily ops.audit_retention job.
func (s *service) runAuditRetentionJob(ctx context.Context, _ jobs.Job) error {
	ctx = audit.WithActor(ctx, audit.System(JobAuditRetention))
	res, err := s.auditRetention(ctx, false)
	if err != nil {
		return err
	}
	if n, _ := res["past_retention"].(int64); n > 0 {
		if has, _ := res["prune_function"].(bool); !has {
			s.d.Log.Warn("ops: audit rows past retention cannot be pruned: platform.prune_audit_log is missing (run the platform migrations)",
				"rows", n, "retention_days", res["retention_days"])
			return nil
		}
	}
	s.d.Log.Info("ops: audit retention", "result", fmt.Sprint(res))
	return nil
}
