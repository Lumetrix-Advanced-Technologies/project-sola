package crm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// pipelines and stages
// ---------------------------------------------------------------------------

const stageCols = `s.id, s.pipeline_id, s.name, s.probability, s.position, s.is_won, s.is_lost, s.created_at, s.updated_at`

func scanStage(row pgx.Row) (Stage, error) {
	var s Stage
	err := row.Scan(&s.ID, &s.PipelineID, &s.Name, &s.Probability, &s.Position, &s.IsWon, &s.IsLost, &s.CreatedAt, &s.UpdatedAt)
	return s, err
}

func (store) pipelines(ctx context.Context, tx pgx.Tx, includeArchived bool) ([]Pipeline, error) {
	q := `SELECT id, name, position, archived_at, created_at, updated_at FROM crm.pipelines`
	if !includeArchived {
		q += ` WHERE archived_at IS NULL`
	}
	rows, err := tx.Query(ctx, q+` ORDER BY position, created_at, id`)
	if err != nil {
		return nil, err
	}
	var out []Pipeline
	var ids []uuid.UUID
	for rows.Next() {
		var p Pipeline
		if err := rows.Scan(&p.ID, &p.Name, &p.Position, &p.ArchivedAt, &p.CreatedAt, &p.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		p.Stages = []Stage{}
		out = append(out, p)
		ids = append(ids, p.ID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []Pipeline{}, nil
	}
	srows, err := tx.Query(ctx, `SELECT `+stageCols+` FROM crm.stages s WHERE s.pipeline_id = ANY($1) AND s.archived_at IS NULL
		ORDER BY s.position, s.created_at, s.id`, ids)
	if err != nil {
		return nil, err
	}
	defer srows.Close()
	idx := map[uuid.UUID]int{}
	for i, p := range out {
		idx[p.ID] = i
	}
	for srows.Next() {
		s, err := scanStage(srows)
		if err != nil {
			return nil, err
		}
		out[idx[s.PipelineID]].Stages = append(out[idx[s.PipelineID]].Stages, s)
	}
	return out, srows.Err()
}

func (st store) pipelineByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Pipeline, error) {
	all, err := st.pipelines(ctx, tx, true)
	if err != nil {
		return Pipeline{}, err
	}
	for _, p := range all {
		if p.ID == id {
			return p, nil
		}
	}
	return Pipeline{}, errPipelineNotFound.WithMessage("pipeline %s not found", id)
}

func (store) insertPipeline(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p Pipeline) error {
	_, err := tx.Exec(ctx, `INSERT INTO crm.pipelines (id, tenant_id, name, position, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$5)`,
		p.ID, tenantID, p.Name, p.Position, p.CreatedAt)
	return err
}

func (store) updatePipeline(ctx context.Context, tx pgx.Tx, p Pipeline, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE crm.pipelines SET name=$2, position=$3, archived_at=$4, updated_at=$5 WHERE id=$1`,
		p.ID, p.Name, p.Position, p.ArchivedAt, now)
	return err
}

func (store) insertStage(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, s Stage) error {
	_, err := tx.Exec(ctx, `INSERT INTO crm.stages (id, tenant_id, pipeline_id, name, probability, position, is_won, is_lost, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$9)`, s.ID, tenantID, s.PipelineID, s.Name, s.Probability, s.Position, s.IsWon, s.IsLost, s.CreatedAt)
	return err
}

func (store) stageByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Stage, error) {
	s, err := scanStage(tx.QueryRow(ctx, `SELECT `+stageCols+` FROM crm.stages s WHERE s.id=$1 AND s.archived_at IS NULL`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, errStageNotFound.WithMessage("stage %s not found", id)
	}
	return s, err
}

func (store) updateStage(ctx context.Context, tx pgx.Tx, s Stage, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE crm.stages SET name=$2, probability=$3, position=$4, is_won=$5, is_lost=$6, updated_at=$7 WHERE id=$1`,
		s.ID, s.Name, s.Probability, s.Position, s.IsWon, s.IsLost, now)
	return err
}

func (store) archiveStage(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE crm.stages SET archived_at=$2, updated_at=$2 WHERE id=$1`, id, now)
	return err
}

func (store) setStagePosition(ctx context.Context, tx pgx.Tx, id uuid.UUID, pos int, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE crm.stages SET position=$2, updated_at=$3 WHERE id=$1`, id, pos, now)
	return err
}

func (store) countDeals(ctx context.Context, tx pgx.Tx, col string, id uuid.UUID, openOnly bool) (int, error) {
	// col is one of two constants (never user input).
	if col != "stage_id" && col != "pipeline_id" {
		return 0, errors.New("crm: bad column")
	}
	q := `SELECT count(*) FROM crm.deals WHERE archived_at IS NULL AND ` + col + ` = $1`
	if openOnly {
		q += ` AND status = 'open'`
	}
	var n int
	err := tx.QueryRow(ctx, q, id).Scan(&n)
	return n, err
}

func (store) moveDealsToStage(ctx context.Context, tx pgx.Tx, from uuid.UUID, to Stage, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE crm.deals SET stage_id=$2, pipeline_id=$3, stage_entered_at=$4, updated_at=$4, version=version+1 WHERE stage_id=$1`,
		from, to.ID, to.PipelineID, now)
	return tag.RowsAffected(), err
}

// ---------------------------------------------------------------------------
// deals
// ---------------------------------------------------------------------------

const dealCols = `d.id, d.contact_id, ct.name, coalesce(ct.phone_e164, ''), d.pipeline_id, d.stage_id, s.name, s.probability, d.title,
	d.value_minor, d.currency, d.expected_close, d.owner_user_id, d.source, coalesce(d.source_ref, ''), d.status,
	coalesce(d.lost_reason, ''), d.notes, d.stage_entered_at, d.last_activity_at, d.closed_at, d.archived_at, d.version,
	d.created_at, d.updated_at`

const dealFrom = ` FROM crm.deals d JOIN crm.stages s ON s.id = d.stage_id JOIN crm.contacts ct ON ct.id = d.contact_id`

func scanDeal(row pgx.Row) (Deal, error) {
	var d Deal
	var ref ContactRef
	var src []byte
	var exp *time.Time
	err := row.Scan(&d.ID, &d.ContactID, &ref.Name, &ref.Phone, &d.PipelineID, &d.StageID, &d.StageName, &d.Probability, &d.Title,
		&d.ValueMinor, &d.Currency, &exp, &d.OwnerUserID, &src, &d.SourceRef, &d.Status,
		&d.LostReason, &d.Notes, &d.StageEnteredAt, &d.LastActivityAt, &d.ClosedAt, &d.ArchivedAt, &d.Version,
		&d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return d, err
	}
	d.Currency = strings.TrimSpace(d.Currency)
	ref.ID = d.ContactID
	d.Contact = &ref
	if exp != nil {
		s := exp.Format("2006-01-02")
		d.ExpectedClose = &s
	}
	return d, json.Unmarshal(src, &d.Source)
}

func collectDeals(rows pgx.Rows, err error) ([]Deal, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Deal{}
	for rows.Next() {
		d, err := scanDeal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (store) dealByID(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Deal, error) {
	lock := ""
	if forUpdate {
		lock = " FOR UPDATE OF d"
	}
	d, err := scanDeal(tx.QueryRow(ctx, `SELECT `+dealCols+dealFrom+` WHERE d.id=$1`+lock, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return d, errDealNotFound.WithMessage("deal %s not found", id)
	}
	return d, err
}

func (store) dealBySourceRef(ctx context.Context, tx pgx.Tx, ref string) (Deal, error) {
	d, err := scanDeal(tx.QueryRow(ctx, `SELECT `+dealCols+dealFrom+` WHERE d.source_ref=$1`, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return d, errDealNotFound
	}
	return d, err
}

func dateArg(s *string) (any, error) {
	if s == nil || *s == "" {
		return nil, nil
	}
	t, err := time.Parse("2006-01-02", *s)
	if err != nil {
		return nil, err
	}
	return t, nil
}

// insertDeal inserts d; with a SourceRef that already exists nothing is
// inserted (inserted=false) — automated deals are idempotent.
func (store) insertDeal(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, d Deal) (bool, error) {
	exp, err := dateArg(d.ExpectedClose)
	if err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO crm.deals (id, tenant_id, contact_id, pipeline_id, stage_id, title, value_minor, currency,
			expected_close, owner_user_id, source, source_ref, status, lost_reason, notes, stage_entered_at, last_activity_at, closed_at,
			created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$19)
		ON CONFLICT (tenant_id, source_ref) WHERE source_ref IS NOT NULL DO NOTHING`,
		d.ID, tenantID, d.ContactID, d.PipelineID, d.StageID, d.Title, d.ValueMinor, d.Currency,
		exp, d.OwnerUserID, mustJSON(d.Source), nullStr(d.SourceRef), d.Status, nullStr(d.LostReason), d.Notes,
		d.StageEnteredAt, d.LastActivityAt, d.ClosedAt, d.CreatedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (store) updateDeal(ctx context.Context, tx pgx.Tx, d Deal, now time.Time) (int, error) {
	exp, err := dateArg(d.ExpectedClose)
	if err != nil {
		return 0, err
	}
	var v int
	err = tx.QueryRow(ctx, `UPDATE crm.deals SET contact_id=$2, pipeline_id=$3, stage_id=$4, title=$5, value_minor=$6, currency=$7,
			expected_close=$8, owner_user_id=$9, source=$10, status=$11, lost_reason=$12, notes=$13, stage_entered_at=$14,
			last_activity_at=$15, closed_at=$16, archived_at=$17, version=version+1, updated_at=$18
		WHERE id=$1 RETURNING version`,
		d.ID, d.ContactID, d.PipelineID, d.StageID, d.Title, d.ValueMinor, d.Currency, exp, d.OwnerUserID, mustJSON(d.Source),
		d.Status, nullStr(d.LostReason), d.Notes, d.StageEnteredAt, d.LastActivityAt, d.ClosedAt, d.ArchivedAt, now).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errDealNotFound
	}
	return v, err
}

func (store) touchDealActivity(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE crm.deals SET last_activity_at = greatest(coalesce(last_activity_at, $2), $2) WHERE id=$1`, id, at)
	return err
}

func (store) insertStageHistory(ctx context.Context, tx pgx.Tx, tenantID, id, dealID uuid.UUID, from *uuid.UUID, to uuid.UUID, actor string, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO crm.deal_stage_history (id, tenant_id, deal_id, from_stage_id, to_stage_id, actor, at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, tenantID, dealID, from, to, actor, at)
	return err
}

// dealFilter narrows GET /deals.
type dealFilter struct {
	PipelineID      *uuid.UUID
	StageID         *uuid.UUID
	ContactID       *uuid.UUID
	OwnerID         *uuid.UUID
	Status          DealStatus
	Q               string
	IncludeArchived bool
}

type dealCursor struct {
	CreatedAt time.Time `json:"c"`
	ID        uuid.UUID `json:"i"`
}

func (store) listDeals(ctx context.Context, tx pgx.Tx, f dealFilter, after *dealCursor, limit int) ([]Deal, error) {
	a := &sqlArgs{}
	conds := []string{"true"}
	if !f.IncludeArchived {
		conds = append(conds, "d.archived_at IS NULL")
	}
	if f.PipelineID != nil {
		conds = append(conds, "d.pipeline_id = "+a.add(*f.PipelineID))
	}
	if f.StageID != nil {
		conds = append(conds, "d.stage_id = "+a.add(*f.StageID))
	}
	if f.ContactID != nil {
		conds = append(conds, "d.contact_id = "+a.add(*f.ContactID))
	}
	if f.OwnerID != nil {
		conds = append(conds, "d.owner_user_id = "+a.add(*f.OwnerID))
	}
	if f.Status != "" {
		conds = append(conds, "d.status = "+a.add(string(f.Status)))
	}
	if q := strings.TrimSpace(f.Q); q != "" {
		p := a.add("%" + escapeLike(q) + "%")
		conds = append(conds, "(d.title ILIKE "+p+" OR ct.name ILIKE "+p+")")
	}
	if after != nil {
		conds = append(conds, "(d.created_at, d.id) < ("+a.add(after.CreatedAt)+"::timestamptz, "+a.add(after.ID)+"::uuid)")
	}
	q := `SELECT ` + dealCols + dealFrom + ` WHERE ` + strings.Join(conds, " AND ") + ` ORDER BY d.created_at DESC, d.id DESC LIMIT ` + a.add(limit)
	return collectDeals(tx.Query(ctx, q, a.args...))
}

// boardDeals returns the deals of one stage for the kanban (open first by
// stage entry, closed by close time), up to limit.
func (store) boardDeals(ctx context.Context, tx pgx.Tx, stageID uuid.UUID, limit int) ([]Deal, error) {
	return collectDeals(tx.Query(ctx, `SELECT `+dealCols+dealFrom+` WHERE d.stage_id=$1 AND d.archived_at IS NULL
		ORDER BY coalesce(d.closed_at, d.stage_entered_at) DESC, d.id DESC LIMIT $2`, stageID, limit))
}

func (store) stageTotals(ctx context.Context, tx pgx.Tx, pipelineID uuid.UUID) (map[uuid.UUID][2]int64, error) {
	rows, err := tx.Query(ctx, `SELECT stage_id, count(*), coalesce(sum(value_minor), 0) FROM crm.deals
		WHERE pipeline_id=$1 AND archived_at IS NULL GROUP BY stage_id`, pipelineID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][2]int64{}
	for rows.Next() {
		var id uuid.UUID
		var n, v int64
		if err := rows.Scan(&id, &n, &v); err != nil {
			return nil, err
		}
		out[id] = [2]int64{n, v}
	}
	return out, rows.Err()
}
