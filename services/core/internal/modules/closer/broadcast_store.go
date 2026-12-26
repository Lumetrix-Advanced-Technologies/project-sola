package closer

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// ---------------------------------------------------------------------------------------------
// store
// ---------------------------------------------------------------------------------------------

const bcCols = `id, name, segment_id, audience, channel, template_name, template_language, template_params, body, scheduled_at,
 status, stats, source, source_ref, created_by, started_at, finished_at, version, created_at, updated_at`

func scanBroadcast(row pgx.Row) (Broadcast, error) {
	var b Broadcast
	var aud, params, stats []byte
	err := row.Scan(&b.ID, &b.Name, &b.SegmentID, &aud, &b.Channel, &b.TemplateName, &b.TemplateLanguage, &params, &b.Body,
		&b.ScheduledAt, &b.Status, &stats, &b.Source, &b.SourceRef, &b.CreatedBy, &b.StartedAt, &b.FinishedAt, &b.Version,
		&b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		return b, err
	}
	_ = json.Unmarshal(aud, &b.Audience)
	_ = json.Unmarshal(params, &b.TemplateParams)
	_ = json.Unmarshal(stats, &b.Stats)
	if b.TemplateParams == nil {
		b.TemplateParams = []string{}
	}
	if b.Stats == nil {
		b.Stats = map[string]any{}
	}
	return b, nil
}

func (store) insertBroadcast(ctx context.Context, tx pgx.Tx, tid uuid.UUID, b Broadcast, ignoreDup bool) (bool, error) {
	if b.TemplateParams == nil {
		b.TemplateParams = []string{}
	}
	if b.Stats == nil {
		b.Stats = map[string]any{}
	}
	q := `INSERT INTO closer.broadcasts (id, tenant_id, name, segment_id, audience, channel, template_name, template_language,
		template_params, body, scheduled_at, status, stats, source, source_ref, created_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$17)`
	if ignoreDup {
		q += ` ON CONFLICT (tenant_id, source_ref) WHERE source_ref IS NOT NULL DO NOTHING`
	}
	tag, err := tx.Exec(ctx, q, b.ID, tid, b.Name, b.SegmentID, mustJSON(b.Audience), b.Channel, b.TemplateName, b.TemplateLanguage,
		mustJSON(b.TemplateParams), b.Body, b.ScheduledAt, b.Status, mustJSON(b.Stats), b.Source, b.SourceRef, b.CreatedBy, b.CreatedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (store) getBroadcast(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Broadcast, error) {
	q := `SELECT ` + bcCols + ` FROM closer.broadcasts WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	b, err := scanBroadcast(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return b, apperr.NotFound("broadcast", id)
	}
	return b, err
}

func (store) updateBroadcast(ctx context.Context, tx pgx.Tx, b *Broadcast) error {
	return tx.QueryRow(ctx, `UPDATE closer.broadcasts SET name=$2, segment_id=$3, audience=$4, channel=$5, template_name=$6,
		template_language=$7, template_params=$8, body=$9, scheduled_at=$10, status=$11, stats=$12, started_at=$13, finished_at=$14,
		version = version + 1 WHERE id = $1 RETURNING version, updated_at`,
		b.ID, b.Name, b.SegmentID, mustJSON(b.Audience), b.Channel, b.TemplateName, b.TemplateLanguage, mustJSON(b.TemplateParams),
		b.Body, b.ScheduledAt, b.Status, mustJSON(b.Stats), b.StartedAt, b.FinishedAt).Scan(&b.Version, &b.UpdatedAt)
}

func (store) listBroadcasts(ctx context.Context, tx pgx.Tx, status string, afterAt *time.Time, afterID uuid.UUID, limit int) ([]Broadcast, error) {
	args := []any{status, limit}
	q := `SELECT ` + bcCols + ` FROM closer.broadcasts WHERE ($1 = '' OR status = $1)`
	if afterAt != nil {
		q += ` AND (created_at, id) < ($3, $4)`
		args = append(args, *afterAt, afterID)
	}
	q += ` ORDER BY created_at DESC, id DESC LIMIT $2`
	return db.All(ctx, tx, scanBroadcast, q, args...)
}

func (store) insertRecipients(ctx context.Context, tx pgx.Tx, tid, broadcastID uuid.UUID, contacts []uuid.UUID, at time.Time) (int, error) {
	n := 0
	for _, c := range contacts {
		tag, err := tx.Exec(ctx, `INSERT INTO closer.broadcast_recipients (id, tenant_id, broadcast_id, contact_id, status, created_at, updated_at)
			VALUES ($1,$2,$3,$4,'pending',$5,$5) ON CONFLICT (tenant_id, broadcast_id, contact_id) DO NOTHING`, ids.New(), tid, broadcastID, c, at)
		if err != nil {
			return n, err
		}
		n += int(tag.RowsAffected())
	}
	return n, nil
}

const rcCols = `id, contact_id, conversation_id, status, skip_reason, message_id, error, sent_at, created_at`

func scanRecipient(row pgx.Row) (Recipient, error) {
	var r Recipient
	err := row.Scan(&r.ID, &r.ContactID, &r.ConversationID, &r.Status, &r.SkipReason, &r.MessageID, &r.Error, &r.SentAt, &r.CreatedAt)
	return r, err
}

func (store) pendingRecipients(ctx context.Context, tx pgx.Tx, broadcastID uuid.UUID, limit int) ([]Recipient, error) {
	return db.All(ctx, tx, scanRecipient, `SELECT `+rcCols+` FROM closer.broadcast_recipients WHERE broadcast_id = $1 AND status = 'pending'
		ORDER BY created_at, id LIMIT $2`, broadcastID, limit)
}

func (store) listRecipients(ctx context.Context, tx pgx.Tx, broadcastID uuid.UUID, status string, afterAt *time.Time, afterID uuid.UUID, limit int) ([]Recipient, error) {
	args := []any{broadcastID, status, limit}
	q := `SELECT ` + rcCols + ` FROM closer.broadcast_recipients WHERE broadcast_id = $1 AND ($2 = '' OR status = $2)`
	if afterAt != nil {
		q += ` AND (created_at, id) > ($4, $5)`
		args = append(args, *afterAt, afterID)
	}
	q += ` ORDER BY created_at, id LIMIT $3`
	return db.All(ctx, tx, scanRecipient, q, args...)
}

func (store) setRecipient(ctx context.Context, tx pgx.Tx, r Recipient) error {
	_, err := tx.Exec(ctx, `UPDATE closer.broadcast_recipients SET status=$2, skip_reason=$3, conversation_id=$4, message_id=$5,
		error=$6, sent_at=$7 WHERE id = $1`, r.ID, r.Status, r.SkipReason, r.ConversationID, r.MessageID, r.Error, r.SentAt)
	return err
}

// recipientStats counts recipients by status and skip reason.
func (store) recipientStats(ctx context.Context, tx pgx.Tx, broadcastID uuid.UUID) (map[string]any, error) {
	rows, err := tx.Query(ctx, `SELECT status, coalesce(skip_reason, ''), count(*) FROM closer.broadcast_recipients
		WHERE broadcast_id = $1 GROUP BY 1, 2`, broadcastID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]any{"recipients": 0, "pending": 0, "sent": 0, "failed": 0, "skipped": 0}
	skips := map[string]any{}
	total := 0
	for rows.Next() {
		var st, reason string
		var n int
		if err := rows.Scan(&st, &reason, &n); err != nil {
			return nil, err
		}
		total += n
		out[st] = out[st].(int) + n
		if reason != "" {
			skips[reason] = n
		}
	}
	out["recipients"] = total
	out["skip_reasons"] = skips
	return out, rows.Err()
}
