package closer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// Broadcast statuses.
const (
	BroadcastDraft     = "draft"
	BroadcastScheduled = "scheduled"
	BroadcastSending   = "sending"
	BroadcastSent      = "sent"
	BroadcastCancelled = "cancelled"
	BroadcastFailed    = "failed"
)

// Audience kinds.
const (
	AudiencePastBuyers    = "past_buyers"   // contacts who bought a category / product (closer.purchases)
	AudienceContacts      = "contacts"      // an explicit list
	AudienceConversations = "conversations" // everyone who chatted within since_days
	AudienceSegment       = "segment"       // a crm segment (needs crm to expose segment members)
)

const maxAudience = 5000

// Audience selects broadcast recipients.
type Audience struct {
	Kind       string      `json:"kind"`
	CategoryID *uuid.UUID  `json:"category_id,omitempty"`
	Category   string      `json:"category,omitempty"`
	ProductID  *uuid.UUID  `json:"product_id,omitempty"`
	ContactIDs []uuid.UUID `json:"contact_ids,omitempty"`
	SinceDays  int         `json:"since_days,omitempty"`
	SegmentID  *uuid.UUID  `json:"segment_id,omitempty"`
}

// Broadcast is an opt-in marketing / re-engagement message to many contacts.
type Broadcast struct {
	ID               uuid.UUID      `json:"id"`
	Name             string         `json:"name"`
	SegmentID        *uuid.UUID     `json:"segment_id"`
	Audience         Audience       `json:"audience"`
	Channel          string         `json:"channel"` // any | messenger | instagram | whatsapp
	TemplateName     string         `json:"template_name"`
	TemplateLanguage string         `json:"template_language"`
	TemplateParams   []string       `json:"template_params"`
	Body             string         `json:"body"`
	ScheduledAt      *time.Time     `json:"scheduled_at"`
	Status           string         `json:"status"`
	Stats            map[string]any `json:"stats"`
	Source           string         `json:"source"`
	SourceRef        *string        `json:"source_ref"`
	CreatedBy        string         `json:"created_by"`
	StartedAt        *time.Time     `json:"started_at"`
	FinishedAt       *time.Time     `json:"finished_at"`
	Version          int            `json:"version"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
}

// Recipient is one broadcast target.
type Recipient struct {
	ID             uuid.UUID  `json:"id"`
	ContactID      uuid.UUID  `json:"contact_id"`
	ConversationID *uuid.UUID `json:"conversation_id"`
	Status         string     `json:"status"`
	SkipReason     *string    `json:"skip_reason"`
	MessageID      *uuid.UUID `json:"message_id"`
	Error          *string    `json:"error"`
	SentAt         *time.Time `json:"sent_at"`
	CreatedAt      time.Time  `json:"created_at"`
}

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
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Broadcast
	for rows.Next() {
		b, err := scanBroadcast(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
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
	rows, err := tx.Query(ctx, `SELECT `+rcCols+` FROM closer.broadcast_recipients WHERE broadcast_id = $1 AND status = 'pending'
		ORDER BY created_at, id LIMIT $2`, broadcastID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Recipient
	for rows.Next() {
		r, err := scanRecipient(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (store) listRecipients(ctx context.Context, tx pgx.Tx, broadcastID uuid.UUID, status string, afterAt *time.Time, afterID uuid.UUID, limit int) ([]Recipient, error) {
	args := []any{broadcastID, status, limit}
	q := `SELECT ` + rcCols + ` FROM closer.broadcast_recipients WHERE broadcast_id = $1 AND ($2 = '' OR status = $2)`
	if afterAt != nil {
		q += ` AND (created_at, id) > ($4, $5)`
		args = append(args, *afterAt, afterID)
	}
	q += ` ORDER BY created_at, id LIMIT $3`
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Recipient
	for rows.Next() {
		r, err := scanRecipient(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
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

// ---------------------------------------------------------------------------------------------
// service
// ---------------------------------------------------------------------------------------------

// BroadcastInput creates or edits a broadcast.
type BroadcastInput struct {
	Name             *string    `json:"name"`
	Audience         *Audience  `json:"audience"`
	SegmentID        *uuid.UUID `json:"segment_id"`
	Channel          *string    `json:"channel"`
	TemplateName     *string    `json:"template_name"`
	TemplateLanguage *string    `json:"template_language"`
	TemplateParams   []string   `json:"template_params"`
	Body             *string    `json:"body"`
	ScheduledAt      *time.Time `json:"scheduled_at"`
}

func (in BroadcastInput) apply(b *Broadcast) error {
	if in.Name != nil {
		b.Name = strings.TrimSpace(*in.Name)
	}
	if in.Audience != nil {
		b.Audience = *in.Audience
	}
	if in.SegmentID != nil {
		b.SegmentID = in.SegmentID
		if b.Audience.Kind == "" {
			b.Audience = Audience{Kind: AudienceSegment, SegmentID: in.SegmentID}
		}
	}
	if b.Audience.Kind == AudienceSegment && b.Audience.SegmentID != nil {
		b.SegmentID = b.Audience.SegmentID
	}
	if in.Channel != nil {
		b.Channel = *in.Channel
	}
	if in.TemplateName != nil {
		b.TemplateName = strings.TrimSpace(*in.TemplateName)
	}
	if in.TemplateLanguage != nil {
		b.TemplateLanguage = strings.TrimSpace(*in.TemplateLanguage)
	}
	if in.TemplateParams != nil {
		b.TemplateParams = in.TemplateParams
	}
	if in.Body != nil {
		b.Body = strings.TrimSpace(*in.Body)
	}
	if in.ScheduledAt != nil {
		b.ScheduledAt = in.ScheduledAt
	}
	var fes []apperr.FieldError
	if b.Name == "" || len([]rune(b.Name)) > 160 {
		fes = append(fes, apperr.Field("name", "invalid", "1–160 characters"))
	}
	if b.Channel != "any" && !ValidChannel(b.Channel) {
		fes = append(fes, apperr.Field("channel", "invalid", "use any, messenger, instagram or whatsapp"))
	}
	if b.Body == "" && b.TemplateName == "" {
		fes = append(fes, apperr.Field("body", "required", "a body or a WhatsApp template is required"))
	}
	if len([]rune(b.Body)) > 2000 {
		fes = append(fes, apperr.Field("body", "too_long", "at most 2000 characters"))
	}
	switch b.Audience.Kind {
	case AudiencePastBuyers:
	case AudienceContacts:
		if len(b.Audience.ContactIDs) == 0 || len(b.Audience.ContactIDs) > maxAudience {
			fes = append(fes, apperr.Field("audience.contact_ids", "invalid",
				fmt.Sprintf("pick between 1 and %d contacts for a contacts audience (got %d)", maxAudience, len(b.Audience.ContactIDs))))
		}
	case AudienceConversations:
		if b.Audience.SinceDays < 0 || b.Audience.SinceDays > 3650 {
			fes = append(fes, apperr.Field("audience.since_days", "invalid", "0–3650"))
		}
	case AudienceSegment:
		if b.Audience.SegmentID == nil {
			fes = append(fes, apperr.Field("audience.segment_id", "required", "segment_id is required"))
		}
	default:
		fes = append(fes, apperr.Field("audience.kind", "invalid", "use past_buyers, contacts, conversations or segment"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid broadcast", fes...)
	}
	if b.TemplateParams == nil {
		b.TemplateParams = []string{}
	}
	return nil
}

// CreateBroadcast creates a draft broadcast.
func (s *service) CreateBroadcast(ctx context.Context, tid uuid.UUID, in BroadcastInput) (Broadcast, error) {
	b := Broadcast{ID: ids.New(), Channel: "any", Status: BroadcastDraft, Source: "manual", CreatedBy: actorName(ctx), CreatedAt: s.now()}
	if err := in.apply(&b); err != nil {
		return b, err
	}
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := s.st.insertBroadcast(ctx, tx, tid, b, false); err != nil {
			return err
		}
		b.UpdatedAt, b.Version, b.Stats = b.CreatedAt, 1, map[string]any{}
		return s.audit(ctx, tx, "closer.broadcast.created", "closer.broadcast", b.ID.String(), nil, b)
	})
	return b, err
}

// GetBroadcast returns a broadcast with live recipient stats.
func (s *service) GetBroadcast(ctx context.Context, tid, id uuid.UUID) (Broadcast, error) {
	var b Broadcast
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if b, err = s.st.getBroadcast(ctx, tx, id, false); err != nil {
			return err
		}
		stats, err := s.st.recipientStats(ctx, tx, id)
		if err != nil {
			return err
		}
		for k, v := range stats {
			b.Stats[k] = v
		}
		return nil
	})
	return b, err
}

// ListBroadcasts returns broadcasts newest first.
func (s *service) ListBroadcasts(ctx context.Context, tid uuid.UUID, status string, afterAt *time.Time, afterID uuid.UUID, limit int) ([]Broadcast, error) {
	var out []Broadcast
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listBroadcasts(ctx, tx, status, afterAt, afterID, limit)
		return err
	})
	return out, err
}

// UpdateBroadcast edits a draft or scheduled broadcast.
func (s *service) UpdateBroadcast(ctx context.Context, tid, id uuid.UUID, in BroadcastInput) (Broadcast, error) {
	var out Broadcast
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		b, err := s.st.getBroadcast(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if b.Status != BroadcastDraft && b.Status != BroadcastScheduled {
			return apperr.Conflict("broadcast_locked", "only draft or scheduled broadcasts can be edited")
		}
		before := b
		if err := in.apply(&b); err != nil {
			return err
		}
		if err := s.st.updateBroadcast(ctx, tx, &b); err != nil {
			return err
		}
		out = b
		return s.audit(ctx, tx, "closer.broadcast.updated", "closer.broadcast", id.String(), before, b)
	})
	return out, err
}

// SendBroadcast starts (or schedules) a broadcast. Needs the closer.broadcasts flag.
func (s *service) SendBroadcast(ctx context.Context, tid, id uuid.UUID, at *time.Time) (Broadcast, error) {
	if !s.d.Flags.Enabled(ctx, tid, FlagBroadcasts) {
		return Broadcast{}, apperr.Forbidden("broadcasts_disabled", "broadcasts are switched off for this workspace (flag closer.broadcasts)")
	}
	var out Broadcast
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		b, err := s.st.getBroadcast(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if b.Status != BroadcastDraft && b.Status != BroadcastScheduled {
			return apperr.Conflict("broadcast_not_sendable", "broadcast is "+b.Status)
		}
		now := s.now()
		runAt := now
		if at == nil {
			at = b.ScheduledAt
		}
		if at != nil && at.After(now.Add(time.Minute)) {
			b.Status, b.ScheduledAt, runAt = BroadcastScheduled, at, *at
		} else {
			b.Status, b.StartedAt = BroadcastSending, &now
		}
		if err := s.st.updateBroadcast(ctx, tx, &b); err != nil {
			return err
		}
		if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobBroadcastSend, RunAt: runAt,
			UniqueKey: "closer:broadcast:" + id.String() + ":" + runAt.Format(time.RFC3339),
			Payload:   jobs.MustJSON(map[string]any{"broadcast_id": id, "batch": 0})}); err != nil {
			return err
		}
		out = b
		return s.audit(ctx, tx, "closer.broadcast.sent", "closer.broadcast", id.String(), nil, map[string]any{"status": b.Status, "run_at": runAt})
	})
	return out, err
}

// CancelBroadcast stops a draft, scheduled or sending broadcast (sent recipients stay sent).
func (s *service) CancelBroadcast(ctx context.Context, tid, id uuid.UUID) (Broadcast, error) {
	var out Broadcast
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		b, err := s.st.getBroadcast(ctx, tx, id, true)
		if err != nil {
			return err
		}
		switch b.Status {
		case BroadcastDraft, BroadcastScheduled, BroadcastSending:
		default:
			return apperr.Conflict("broadcast_not_cancellable", "broadcast is "+b.Status)
		}
		now := s.now()
		b.Status, b.FinishedAt = BroadcastCancelled, &now
		if err := s.st.updateBroadcast(ctx, tx, &b); err != nil {
			return err
		}
		out = b
		return s.audit(ctx, tx, "closer.broadcast.cancelled", "closer.broadcast", id.String(), nil, map[string]any{"status": b.Status})
	})
	if err == nil {
		s.settleBroadcast(ctx, tid, out) // action tokens (usage.go): what was sent before the cancel
	}
	return out, err
}

// DeleteBroadcast removes a draft or cancelled broadcast that never reached anyone (sent history is kept).
func (s *service) DeleteBroadcast(ctx context.Context, tid, id uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		b, err := s.st.getBroadcast(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if b.Status != BroadcastDraft && b.Status != BroadcastCancelled {
			return apperr.Conflict("broadcast_not_deletable", "only draft or cancelled broadcasts can be deleted (broadcast is "+b.Status+")")
		}
		var sent int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM closer.broadcast_recipients WHERE broadcast_id = $1 AND status = 'sent'`, id).
			Scan(&sent); err != nil {
			return err
		}
		if sent > 0 {
			return apperr.Conflict("broadcast_not_deletable", "this broadcast already reached customers; cancel it instead")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM closer.broadcast_recipients WHERE broadcast_id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM closer.broadcasts WHERE id = $1`, id); err != nil {
			return err
		}
		return s.audit(ctx, tx, "closer.broadcast.deleted", "closer.broadcast", id.String(), map[string]any{"name": b.Name, "status": b.Status}, nil)
	})
}

// ListRecipients returns a page of recipients.
func (s *service) ListRecipients(ctx context.Context, tid, id uuid.UUID, status string, afterAt *time.Time, afterID uuid.UUID, limit int) ([]Recipient, error) {
	var out []Recipient
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := s.st.getBroadcast(ctx, tx, id, false); err != nil {
			return err
		}
		var err error
		out, err = s.st.listRecipients(ctx, tx, id, status, afterAt, afterID, limit)
		return err
	})
	return out, err
}

// segmentMembers is an optional capability of the crm Contacts provider (not in the contract yet).
type segmentMembers interface {
	SegmentMembers(ctx context.Context, tenantID, segmentID uuid.UUID, limit int) ([]uuid.UUID, error)
}

// ResolveAudience lists the contact ids an audience selects (capped at 5000).
func (s *service) ResolveAudience(ctx context.Context, tid uuid.UUID, a Audience) ([]uuid.UUID, error) {
	var out []uuid.UUID
	switch a.Kind {
	case AudienceContacts:
		seen := map[uuid.UUID]bool{}
		for _, c := range a.ContactIDs {
			if !seen[c] && c != uuid.Nil {
				seen[c] = true
				out = append(out, c)
			}
		}
	case AudiencePastBuyers:
		err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			var err error
			out, err = s.st.pastBuyers(ctx, tx, a.CategoryID, a.ProductID, a.Category, maxAudience)
			return err
		})
		if err != nil {
			return nil, err
		}
	case AudienceConversations:
		days := a.SinceDays
		if days == 0 {
			days = 90
		}
		since := s.now().AddDate(0, 0, -days)
		err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT contact_id FROM closer.conversations WHERE contact_id IS NOT NULL AND NOT sandbox
				AND last_inbound_at >= $1 GROUP BY contact_id ORDER BY max(last_inbound_at) DESC LIMIT $2`, since, maxAudience)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id uuid.UUID
				if err := rows.Scan(&id); err != nil {
					return err
				}
				out = append(out, id)
			}
			return rows.Err()
		})
		if err != nil {
			return nil, err
		}
	case AudienceSegment:
		cp, ok := s.contacts()
		sm, ok2 := cp.(segmentMembers)
		if !ok || !ok2 || a.SegmentID == nil {
			return nil, apperr.Unprocessable("segment_unavailable", "crm does not expose segment members yet; use past_buyers, contacts or conversations")
		}
		return sm.SegmentMembers(ctx, tid, *a.SegmentID, maxAudience)
	default:
		return nil, apperr.Invalid("invalid audience", apperr.Field("audience.kind", "invalid", "unknown audience kind"))
	}
	if len(out) > maxAudience {
		out = out[:maxAudience]
	}
	return out, nil
}

// runBroadcastJob sends one batch of a broadcast and re-queues itself until done.
func (s *service) runBroadcastJob(ctx context.Context, j jobs.Job) error {
	var p struct {
		BroadcastID uuid.UUID `json:"broadcast_id"`
		Batch       int       `json:"batch"`
	}
	if err := j.Decode(&p); err != nil || j.TenantID == nil {
		return jobs.Permanent(fmt.Errorf("closer: bad broadcast payload: %v", err))
	}
	tid := *j.TenantID
	if s.killed(ctx, tid) {
		return jobs.RetryAfter(errKilled, 5*time.Minute)
	}
	_, err := s.RunBroadcastBatch(ctx, tid, p.BroadcastID, p.Batch)
	if apperr.IsNotFound(err) {
		return jobs.Permanent(err)
	}
	return err
}

// RunBroadcastBatch resolves the audience once, then sends up to broadcast_batch_size messages.
// It returns the number processed in this batch.
func (s *service) RunBroadcastBatch(ctx context.Context, tid, id uuid.UUID, batch int) (int, error) {
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return 0, err
	}
	var b Broadcast
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		b, err = s.st.getBroadcast(ctx, tx, id, false)
		return err
	}); err != nil {
		return 0, err
	}
	switch b.Status {
	case BroadcastScheduled, BroadcastSending:
	default:
		return 0, nil // cancelled / sent / draft: nothing to do
	}
	if resolved, _ := b.Stats["resolved"].(bool); !resolved {
		contacts, err := s.ResolveAudience(ctx, tid, b.Audience)
		if err != nil {
			if apperr.HasCode(err, "segment_unavailable") {
				return 0, s.finishBroadcast(ctx, tid, id, BroadcastFailed, err.Error())
			}
			return 0, err
		}
		if err := s.reserveBroadcast(ctx, tid, b, len(contacts)); err != nil { // action tokens (usage.go): never half-sent
			return 0, s.finishBroadcast(ctx, tid, id, BroadcastFailed, contracts.ErrCodeTokensExhausted)
		}
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			cur, err := s.st.getBroadcast(ctx, tx, id, true)
			if err != nil {
				return err
			}
			if _, err := s.st.insertRecipients(ctx, tx, tid, id, contacts, s.now()); err != nil {
				return err
			}
			now := s.now()
			cur.Stats["resolved"], cur.Stats["audience_size"] = true, len(contacts)
			if cur.Status == BroadcastScheduled {
				cur.Status, cur.StartedAt = BroadcastSending, &now
			}
			return s.st.updateBroadcast(ctx, tx, &cur)
		}); err != nil {
			return 0, err
		}
	}
	var pending []Recipient
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		pending, err = s.st.pendingRecipients(ctx, tx, id, cfg.BroadcastBatchSize)
		return err
	}); err != nil {
		return 0, err
	}
	for _, r := range pending {
		if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error { // stop promptly when cancelled
			cur, err := s.st.getBroadcast(ctx, tx, id, false)
			if err == nil && cur.Status == BroadcastCancelled {
				return errCancelled
			}
			return err
		}); err != nil {
			if errors.Is(err, errCancelled) {
				return 0, nil
			}
			return 0, err
		}
		r = s.sendRecipient(ctx, tid, cfg, b, r)
		inc(s.m.broadcasts, r.Status)
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return s.st.setRecipient(ctx, tx, r) }); err != nil {
			return 0, err
		}
	}
	if len(pending) == cfg.BroadcastBatchSize {
		next := batch + 1
		err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobBroadcastSend, RunAt: s.now().Add(time.Second),
				UniqueKey: fmt.Sprintf("closer:broadcast:%s:batch:%d", id, next),
				Payload:   jobs.MustJSON(map[string]any{"broadcast_id": id, "batch": next})})
			return err
		})
		return len(pending), err
	}
	if err := s.finishBroadcast(ctx, tid, id, BroadcastSent, ""); err != nil {
		return len(pending), err
	}
	s.settleBroadcast(ctx, tid, b) // action tokens (usage.go)
	return len(pending), nil
}

var errCancelled = errors.New("closer: broadcast cancelled")

func (s *service) finishBroadcast(ctx context.Context, tid, id uuid.UUID, status, reason string) error {
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		b, err := s.st.getBroadcast(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if b.Status == BroadcastCancelled || b.Status == BroadcastSent {
			return nil
		}
		stats, err := s.st.recipientStats(ctx, tx, id)
		if err != nil {
			return err
		}
		for k, v := range stats {
			b.Stats[k] = v
		}
		if reason != "" {
			b.Stats["error"] = reason
		}
		now := s.now()
		b.Status, b.FinishedAt = status, &now
		return s.st.updateBroadcast(ctx, tx, &b)
	})
}

// sendRecipient applies consent and channel rules, then sends one broadcast message.
func (s *service) sendRecipient(ctx context.Context, tid uuid.UUID, cfg Settings, b Broadcast, r Recipient) Recipient {
	skip := func(reason string) Recipient {
		r.Status, r.SkipReason = "skipped", &reason
		return r
	}
	cp, ok := s.contacts()
	if !ok {
		return skip("crm_unavailable")
	}
	ct, err := cp.GetContact(ctx, tid, r.ContactID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return skip("contact_not_found")
		}
		e := err.Error()
		r.Status, r.Error = "failed", &e
		return r
	}
	switch {
	case ct.Blocked:
		return skip("blocked")
	case !ct.MarketingOptIn:
		return skip("no_opt_in")
	}
	conv, err := s.conversationForContact(ctx, tid, cfg, ct, b.Channel)
	if err != nil {
		return skip("no_identity")
	}
	r.ConversationID = &conv.ID
	ob := outbound{ConvID: conv.ID, Sender: SenderSystem, Body: b.Body, Purpose: contracts.PurposeMarketing, TextProvider: "broadcast",
		IdempotencyKey: "broadcast:" + b.ID.String() + ":" + r.ContactID.String()}
	if b.TemplateName != "" && conv.Channel == string(contracts.ChannelWhatsApp) {
		ob.Template, ob.TemplateLang, ob.TemplateParams = b.TemplateName, firstNonEmpty(b.TemplateLanguage, cfg.WhatsAppTemplateLanguage), b.TemplateParams
	}
	if ob.Body == "" && ob.Template == "" {
		return skip("no_template_for_channel")
	}
	m, err := s.deliver(ctx, tid, cfg, ob)
	now := s.now()
	switch {
	case apperr.HasCode(err, "outside_messaging_window"):
		return skip("outside_window")
	case err != nil:
		e := truncate(err.Error(), 300)
		r.Status, r.Error = "failed", &e
		if m.ID != uuid.Nil {
			r.MessageID = &m.ID
		}
		return r
	}
	r.Status, r.MessageID, r.SentAt = "sent", &m.ID, &now
	return r
}

// conversationForContact finds the contact's thread on channel ("any" / "" = their latest), or
// opens one from a crm channel identity (WhatsApp: the phone number is the wa_id).
func (s *service) conversationForContact(ctx context.Context, tid uuid.UUID, cfg Settings, ct contracts.Contact, ch string) (Conversation, error) {
	if ch == "any" {
		ch = ""
	}
	var found *Conversation
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		cs, err := s.st.contactConversations(ctx, tx, ct.ID, ch, false)
		if err == nil && len(cs) > 0 {
			found = &cs[0]
		}
		return err
	}); err != nil {
		return Conversation{}, err
	}
	if found != nil {
		return *found, nil
	}
	// open a thread from a known identity
	idents := append([]contracts.ChannelIdentity(nil), ct.Identities...)
	sort.SliceStable(idents, func(i, j int) bool { return idents[i].Channel < idents[j].Channel })
	var pick *contracts.ChannelIdentity
	for i := range idents {
		if !ValidChannel(string(idents[i].Channel)) || idents[i].ExternalID == "" {
			continue
		}
		if ch == "" || string(idents[i].Channel) == ch {
			pick = &idents[i]
			break
		}
	}
	if pick == nil && (ch == "" || ch == string(contracts.ChannelWhatsApp)) && ct.Phone != "" {
		pick = &contracts.ChannelIdentity{Channel: contracts.ChannelWhatsApp, ExternalID: strings.TrimPrefix(ct.Phone, "+"),
			AccountID: cfg.WhatsAppPhoneNumberID}
	}
	if pick == nil {
		return Conversation{}, contracts.ErrNoChannelIdentity
	}
	var out Conversation
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		account := pick.AccountID
		if account == "" {
			if accts, err := s.st.listAccounts(ctx, tx); err == nil {
				for _, a := range accts {
					if a.Channel == string(pick.Channel) && a.Status == AccountConnected {
						account = a.AccountID
						break
					}
				}
			}
		}
		c, ok, err := s.st.findConversation(ctx, tx, string(pick.Channel), account, pick.ExternalID, true)
		if err != nil {
			return err
		}
		if ok {
			out = c
			return nil
		}
		id := ct.ID
		out = Conversation{ID: ids.New(), ContactID: &id, Channel: string(pick.Channel), AccountID: account, ExternalThreadID: pick.ExternalID,
			CustomerName: truncate(ct.Name, 120), Status: StatusClosed, Autopilot: cfg.AutopilotDefault, Stage: StageBrowsing,
			Source: SourceBroadcast, CreatedAt: s.now()}
		return s.st.insertConversation(ctx, tx, tid, out)
	})
	return out, err
}

// sendToContact is the Messenger port implementation.
func (s *service) sendToContact(ctx context.Context, tid, contactID uuid.UUID, ch contracts.Channel, msg contracts.Message) (contracts.SentMessage, error) {
	text := strings.TrimSpace(msg.Text)
	if msg.Link != "" && !strings.Contains(text, msg.Link) {
		text = strings.TrimSpace(text + "\n" + msg.Link)
	}
	if text == "" && msg.Template == "" {
		return contracts.SentMessage{}, apperr.Invalid("invalid message", apperr.Field("text", "required", "text or template is required"))
	}
	if ch != "" && !ValidChannel(string(ch)) {
		return contracts.SentMessage{}, contracts.ErrNoChannelIdentity.WithMessage("closer cannot message on channel %s", ch)
	}
	purpose := msg.Purpose
	if purpose == "" {
		purpose = contracts.PurposeTransactional
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return contracts.SentMessage{}, err
	}
	cp, ok := s.contacts()
	if !ok {
		return contracts.SentMessage{}, apperr.Unavailable("crm_unavailable", "owlKEEPER CRM (contracts.Contacts) is not available")
	}
	ct, err := cp.GetContact(ctx, tid, contactID)
	if err != nil {
		return contracts.SentMessage{}, err
	}
	if ct.Blocked {
		return contracts.SentMessage{}, apperr.Unprocessable("contact_blocked", "the contact is blocked")
	}
	if purpose == contracts.PurposeMarketing && !ct.MarketingOptIn {
		return contracts.SentMessage{}, contracts.ErrNoMarketingConsent
	}
	conv, err := s.conversationForContact(ctx, tid, cfg, ct, string(ch))
	if err != nil {
		return contracts.SentMessage{}, err
	}
	var params []string
	if len(msg.TemplateParams) > 0 {
		keys := make([]string, 0, len(msg.TemplateParams))
		for k := range msg.TemplateParams {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			params = append(params, msg.TemplateParams[k])
		}
	}
	key := ""
	if msg.IdempotencyKey != "" {
		key = "port:" + msg.IdempotencyKey
	}
	typ := TypeText
	if msg.Link != "" {
		typ = TypeLink
	}
	m, err := s.deliver(ctx, tid, cfg, outbound{ConvID: conv.ID, Sender: SenderSystem, Type: typ, Body: text, QuickReplies: msg.QuickReplies,
		Template: msg.Template, TemplateLang: cfg.WhatsAppTemplateLanguage, TemplateParams: params, Purpose: purpose,
		IdempotencyKey: key, TextProvider: "port"})
	out := contracts.SentMessage{MessageID: m.ID.String(), ConversationID: conv.ID.String(), Channel: contracts.Channel(conv.Channel),
		SentAt: m.CreatedAt}
	return out, err
}
