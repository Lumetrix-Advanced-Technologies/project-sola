package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/incidents"
)

// ---------------------------------------------------------------------------
// Incidents (platform.incidents + ops.incident_meta)
// ---------------------------------------------------------------------------

const incidentCols = `i.id, i.tenant_id, i.code, i.title, i.severity, i.status, i.module_id, i.summary, i.timeline, i.root_cause,
	i.opened_by, i.opened_at, i.resolved_at, i.updated_at, coalesce(m.draft, false), coalesce(m.source, 'manual')`

const incidentFrom = ` FROM platform.incidents i LEFT JOIN ops.incident_meta m ON m.incident_id = i.id`

func scanIncident(row pgx.Row) (Incident, error) {
	var in Incident
	var tl []byte
	err := row.Scan(&in.ID, &in.TenantID, &in.Code, &in.Title, &in.Severity, &in.Status, &in.ModuleID, &in.Summary,
		&tl, &in.RootCause, &in.OpenedBy, &in.OpenedAt, &in.ResolvedAt, &in.UpdatedAt, &in.Draft, &in.Source)
	if errors.Is(err, pgx.ErrNoRows) {
		return Incident{}, apperr.NotFound("incident", nil)
	}
	if err != nil {
		return Incident{}, err
	}
	if len(tl) > 0 {
		if err := json.Unmarshal(tl, &in.Timeline); err != nil {
			return Incident{}, err
		}
	}
	if in.Timeline == nil {
		in.Timeline = []incidents.TimelineEntry{}
	}
	return in, nil
}

// getIncident loads by id or code ("INC-0007"); lock takes a row lock.
func (store) getIncident(ctx context.Context, tx pgx.Tx, idOrCode string, lock bool) (Incident, error) {
	suffix := ""
	if lock {
		suffix = ` FOR UPDATE OF i`
	}
	if id, err := uuid.Parse(idOrCode); err == nil {
		return scanIncident(tx.QueryRow(ctx, `SELECT `+incidentCols+incidentFrom+` WHERE i.id = $1`+suffix, id))
	}
	return scanIncident(tx.QueryRow(ctx, `SELECT `+incidentCols+incidentFrom+` WHERE i.code = $1`+suffix, strings.ToUpper(strings.TrimSpace(idOrCode))))
}

func (store) insertIncident(ctx context.Context, tx pgx.Tx, in Incident, killModule string, targetTenant *uuid.UUID, now time.Time) (Incident, error) {
	tl, err := json.Marshal(in.Timeline)
	if err != nil {
		return Incident{}, err
	}
	var code string
	if err := tx.QueryRow(ctx, `INSERT INTO platform.incidents
			(id, tenant_id, title, severity, status, module_id, summary, timeline, root_cause, opened_by, opened_at, resolved_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING code`,
		in.ID, in.TenantID, in.Title, in.Severity, in.Status, in.ModuleID, in.Summary, tl, in.RootCause, in.OpenedBy,
		in.OpenedAt, in.ResolvedAt, in.UpdatedAt).Scan(&code); err != nil {
		return Incident{}, err
	}
	in.Code = code
	if _, err := tx.Exec(ctx, `INSERT INTO ops.incident_meta (incident_id, draft, source, kill_switch_module, target_tenant_id, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$6)`, in.ID, in.Draft, in.Source, killModule, targetTenant, now); err != nil {
		return Incident{}, err
	}
	return in, nil
}

func (store) updateIncident(ctx context.Context, tx pgx.Tx, in Incident, now time.Time) error {
	tl, err := json.Marshal(in.Timeline)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE platform.incidents SET title=$2, severity=$3, status=$4, module_id=$5, summary=$6,
		root_cause=$7, timeline=$8, resolved_at=$9, updated_at=$10 WHERE id=$1`,
		in.ID, in.Title, in.Severity, in.Status, in.ModuleID, in.Summary, in.RootCause, tl, in.ResolvedAt, in.UpdatedAt); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO ops.incident_meta (incident_id, draft, source, created_at, updated_at) VALUES ($1,$2,$3,$4,$4)
		ON CONFLICT (incident_id) DO UPDATE SET draft = EXCLUDED.draft, updated_at = EXCLUDED.updated_at`,
		in.ID, in.Draft, in.Source, now)
	return err
}

func (store) deleteIncident(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM platform.incidents WHERE id = $1`, id)
	return err
}

// incidentFilter narrows listIncidents.
type incidentFilter struct {
	Status   string // "" | "open" | a status
	ModuleID string
	Severity string
	TenantID *uuid.UUID
	Draft    *bool
	After    *tenantCursor
	Limit    int
}

func (store) listIncidents(ctx context.Context, tx pgx.Tx, f incidentFilter) ([]Incident, error) {
	args := []any{f.Status, f.ModuleID, f.Severity, f.Limit}
	cond := ""
	if f.TenantID != nil {
		args = append(args, *f.TenantID)
		cond += fmt.Sprintf(` AND i.tenant_id = $%d`, len(args))
	}
	if f.Draft != nil {
		args = append(args, *f.Draft)
		cond += fmt.Sprintf(` AND coalesce(m.draft, false) = $%d`, len(args))
	}
	if f.After != nil {
		args = append(args, f.After.At, f.After.ID)
		cond += fmt.Sprintf(` AND (i.opened_at, i.id) < ($%d, $%d)`, len(args)-1, len(args))
	}
	return db.All(ctx, tx, scanIncident, `SELECT `+incidentCols+incidentFrom+`
		WHERE ($1 = '' OR ($1 = 'open' AND i.status <> 'resolved') OR i.status = $1)
		  AND ($2 = '' OR i.module_id = $2) AND ($3 = '' OR i.severity = $3)`+cond+`
		ORDER BY i.opened_at DESC, i.id DESC LIMIT $4`, args...)
}

// openKillSwitchIncidents finds unresolved incidents opened by (or linked to)
// the kill switch of module at the given scope.
func (store) openKillSwitchIncidents(ctx context.Context, tx pgx.Tx, moduleID string, tenantID *uuid.UUID) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT i.id::text FROM ops.incident_meta m JOIN platform.incidents i ON i.id = m.incident_id
		WHERE m.kill_switch_module = $1 AND m.target_tenant_id IS NOT DISTINCT FROM $2 AND i.status <> 'resolved'
		ORDER BY i.opened_at`, moduleID, tenantID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// linkIncidentToKillSwitch records that a manual incident tracks a switch.
func (store) linkIncidentToKillSwitch(ctx context.Context, tx pgx.Tx, incidentID uuid.UUID, source, moduleID string, tenantID *uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO ops.incident_meta (incident_id, draft, source, kill_switch_module, target_tenant_id, created_at, updated_at)
		VALUES ($1, false, $2, $3, $4, $5, $5)
		ON CONFLICT (incident_id) DO UPDATE SET kill_switch_module = EXCLUDED.kill_switch_module,
			target_tenant_id = EXCLUDED.target_tenant_id, updated_at = EXCLUDED.updated_at`,
		incidentID, source, moduleID, tenantID, now)
	return err
}

// ---------------------------------------------------------------------------
// Audit / actions / maintenance
// ---------------------------------------------------------------------------

// ActionRun is the latest run of an action (from the audit log).
type ActionRun struct {
	At    time.Time `json:"at"`
	Actor string    `json:"actor"`
	OK    bool      `json:"ok"`
}

func (store) lastActionRuns(ctx context.Context, tx pgx.Tx, keys []string) (map[string]ActionRun, error) {
	out := map[string]ActionRun{}
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (action) action, at, actor_type || ':' || actor_id, coalesce((after->>'ok')::boolean, false)
		FROM platform.audit_log WHERE resource = 'action' AND action = ANY($1) ORDER BY action, at DESC`, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var r ActionRun
		if err := rows.Scan(&k, &r.At, &r.Actor, &r.OK); err != nil {
			return nil, err
		}
		out[k] = r
	}
	return out, rows.Err()
}

func (store) auditOlderThan(ctx context.Context, tx pgx.Tx, cutoff time.Time) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.audit_log WHERE at < $1`, cutoff).Scan(&n)
	return n, err
}

// auditPruneFunction reports whether the retention function platform.prune_audit_log(timestamptz) exists (platform
// migration 0004, BUG-0132; false only on a database not migrated since). audit_log is append-only for owletly_app:
// its triggers reject DELETE outside that function, so ops cannot prune by itself.
func (store) auditPruneFunction(ctx context.Context, tx pgx.Tx) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT to_regprocedure('platform.prune_audit_log(timestamptz)') IS NOT NULL`).Scan(&ok)
	return ok, err
}

func (store) pruneAudit(ctx context.Context, tx pgx.Tx, cutoff time.Time) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT platform.prune_audit_log($1)`, cutoff).Scan(&n)
	return n, err
}

// IdempotencyCounts reports platform.idempotency_keys housekeeping.
type IdempotencyCounts struct {
	Expired         int64 `json:"expired"`
	StaleInProgress int64 `json:"stale_in_progress"`
	Remaining       int64 `json:"remaining"`
}

func (store) idempotencyCounts(ctx context.Context, tx pgx.Tx, now, staleBefore time.Time) (IdempotencyCounts, error) {
	var c IdempotencyCounts
	err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE expires_at <= $1),
			count(*) FILTER (WHERE expires_at > $1 AND status_code = 0 AND created_at < $2),
			count(*) FROM platform.idempotency_keys`, now, staleBefore).Scan(&c.Expired, &c.StaleInProgress, &c.Remaining)
	return c, err
}

func (store) vacuumIdempotency(ctx context.Context, tx pgx.Tx, now, staleBefore time.Time) (IdempotencyCounts, error) {
	var c IdempotencyCounts
	t1, err := tx.Exec(ctx, `DELETE FROM platform.idempotency_keys WHERE expires_at <= $1`, now)
	if err != nil {
		return c, err
	}
	t2, err := tx.Exec(ctx, `DELETE FROM platform.idempotency_keys WHERE status_code = 0 AND created_at < $1`, staleBefore)
	if err != nil {
		return c, err
	}
	c.Expired, c.StaleInProgress = t1.RowsAffected(), t2.RowsAffected()
	err = tx.QueryRow(ctx, `SELECT count(*) FROM platform.idempotency_keys`).Scan(&c.Remaining)
	return c, err
}

func (store) publishedOutboxOlderThan(ctx context.Context, tx pgx.Tx, cutoff time.Time) (int64, int64, error) {
	var outbox, inbox int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.outbox WHERE published_at < $1
		AND NOT EXISTS (SELECT 1 FROM platform.inbox i WHERE i.event_id = platform.outbox.id AND i.status = 'dead')`, cutoff).Scan(&outbox); err != nil {
		return 0, 0, err
	}
	err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.inbox WHERE status = 'processed' AND processed_at < $1`, cutoff).Scan(&inbox)
	return outbox, inbox, err
}

// Migration is one applied migration of a module.
type Migration struct {
	Version    int       `json:"version"`
	Name       string    `json:"name" ts:"?"`
	AppliedAt  time.Time `json:"applied_at" ts:"Timestamp | null"`
	DurationMS int       `json:"duration_ms" ts:"?"`
}

func (store) migrations(ctx context.Context, tx pgx.Tx, moduleID string) ([]Migration, error) {
	return db.AllOrEmpty(ctx, tx, func(row pgx.Row) (m Migration, err error) {
		err = row.Scan(&m.Version, &m.Name, &m.AppliedAt, &m.DurationMS)
		return m, err
	}, `SELECT version, name, applied_at, duration_ms FROM platform.schema_migrations WHERE module = $1 ORDER BY version`, moduleID)
}
