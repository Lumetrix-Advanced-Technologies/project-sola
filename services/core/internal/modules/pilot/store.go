package pilot

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/patihash/owletly/core/internal/platform/db"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// store reads and writes pilot's own tables (schema pilot) inside the caller's tenant transaction (RLS).
type store struct{}

const policyCols = `id, action, branch_id, mode, currency, max_amount_minor, daily_count, daily_amount_minor, quiet_start, quiet_end,
	dry_run_started_at, dry_run_ended_at, act_override_at, act_override_by, owner_held, version, updated_by, created_at, updated_at,
	paused_at, paused_reason, paused_detail, paused_incident`

func scanPolicy(row pgx.Row) (Policy, error) {
	var p Policy
	var id uuid.UUID
	var qs, qe *string
	var detail []byte
	err := row.Scan(&id, &p.Action, &p.BranchID, &p.Mode, &p.Currency, &p.MaxAmountMinor, &p.DailyCount, &p.DailyAmountMinor, &qs, &qe,
		&p.DryRunStartedAt, &p.DryRunEndedAt, &p.ActOverrideAt, &p.ActOverrideBy, &p.OwnerHeld, &p.Version, &p.UpdatedBy, &p.CreatedAt, &p.UpdatedAt,
		&p.PausedAt, &p.PausedReason, &detail, &p.PausedIncident)
	if err != nil {
		return Policy{}, err
	}
	if len(detail) > 0 && string(detail) != "null" {
		if err := json.Unmarshal(detail, &p.PausedDetail); err != nil {
			return Policy{}, err
		}
	}
	p.ID = &id
	if qs != nil && qe != nil {
		p.QuietHours = &QuietHours{Start: *qs, End: *qe}
	}
	return p, nil
}

// policies lists the workspace's policy rows, the workspace's first, then by branch.
func (store) policies(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) ([]Policy, error) {
	return db.AllOrEmpty(ctx, tx, scanPolicy, `SELECT `+policyCols+` FROM pilot.policies WHERE tenant_id=$1
		ORDER BY action, branch_id NULLS FIRST`, tenantID)
}

// policy reads one row (ok false: none, the action's default applies).
func (store) policy(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, action string, branchID *uuid.UUID, forUpdate bool) (Policy, bool, error) {
	q := `SELECT ` + policyCols + ` FROM pilot.policies WHERE tenant_id=$1 AND action=$2 AND branch_id IS NOT DISTINCT FROM $3`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	p, err := scanPolicy(tx.QueryRow(ctx, q, tenantID, action, branchID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Policy{}, false, nil
	}
	return p, err == nil, err
}

// lockPolicies serialises the policy writes of a workspace: a change reads every policy to know which actions the agent
// principal must hold afterwards.
func (store) lockPolicies(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "pilot.policies:"+tenantID.String())
	return err
}

// lockedPolicies takes the workspace's policy lock (lockPolicies), then reads every policy.
func (st store) lockedPolicies(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) ([]Policy, error) {
	if err := st.lockPolicies(ctx, tx, tenantID); err != nil {
		return nil, err
	}
	return st.policies(ctx, tx, tenantID)
}

// insertPolicy writes a new row (its id, version and timestamps already set; the advisory lock makes it the only one).
func (store) insertPolicy(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p Policy, by *uuid.UUID) error {
	qs, qe := quietCols(p)
	_, err := tx.Exec(ctx, `INSERT INTO pilot.policies (id, tenant_id, action, branch_id, mode, currency, max_amount_minor, daily_count,
			daily_amount_minor, quiet_start, quiet_end, dry_run_started_at, dry_run_ended_at, act_override_at, act_override_by, owner_held,
			version, created_by, updated_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$18,$19,$19)`,
		*p.ID, tenantID, p.Action, p.BranchID, p.Mode, p.Currency, p.MaxAmountMinor, p.DailyCount, p.DailyAmountMinor, qs, qe,
		p.DryRunStartedAt, p.DryRunEndedAt, p.ActOverrideAt, p.ActOverrideBy, p.OwnerHeld, p.Version, by, *p.UpdatedAt)
	return err
}

// updatePolicy rewrites a row read FOR UPDATE (the anomaly stop's pause included: a write keeps it, a resume clears it).
func (store) updatePolicy(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p Policy, by *uuid.UUID) error {
	qs, qe := quietCols(p)
	var detail []byte
	if p.PausedDetail != nil {
		b, err := json.Marshal(p.PausedDetail)
		if err != nil {
			return err
		}
		detail = b
	}
	_, err := tx.Exec(ctx, `UPDATE pilot.policies SET mode=$3, currency=$4, max_amount_minor=$5, daily_count=$6, daily_amount_minor=$7,
			quiet_start=$8, quiet_end=$9, dry_run_started_at=$10, dry_run_ended_at=$11, act_override_at=$12, act_override_by=$13,
			owner_held=$14, version=$15, updated_by=$16, updated_at=$17, paused_at=$18, paused_reason=$19, paused_detail=$20,
			paused_incident=$21
		WHERE tenant_id=$1 AND id=$2`,
		tenantID, *p.ID, p.Mode, p.Currency, p.MaxAmountMinor, p.DailyCount, p.DailyAmountMinor, qs, qe,
		p.DryRunStartedAt, p.DryRunEndedAt, p.ActOverrideAt, p.ActOverrideBy, p.OwnerHeld, p.Version, by, *p.UpdatedAt,
		p.PausedAt, p.PausedReason, detail, p.PausedIncident)
	return err
}

func quietCols(p Policy) (*string, *string) {
	if p.QuietHours == nil {
		return nil, nil
	}
	return &p.QuietHours.Start, &p.QuietHours.End
}

// deletePolicy removes a branch's own policy (the workspace's applies to the branch again).
func (store) deletePolicy(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, action string, branchID uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM pilot.policies WHERE tenant_id=$1 AND action=$2 AND branch_id=$3`, tenantID, action, branchID)
	return err
}
