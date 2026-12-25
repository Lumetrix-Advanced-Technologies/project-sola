package notify

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// store holds the SQL. Every statement runs inside the caller's transaction (tenant or platform), so RLS applies.
type store struct{}

const msgCols = `id, tenant_id, channel, template, category, locale, recipient, recipient_hash, recipient_user_id, subject,
	body_text, body_html, status, status_reason, provider, provider_ref, segments, attempts, coalesce(dedupe_key,''),
	not_before, source_event, created_at, updated_at, sent_at, delivered_at, links`

func scanMessage(row pgx.Row) (Message, error) {
	var m Message
	var links []byte
	err := row.Scan(&m.ID, &m.TenantID, &m.Channel, &m.Template, &m.Category, &m.Locale, &m.Recipient, &m.recipientHash,
		&m.RecipientUserID, &m.Subject, &m.BodyText, &m.BodyHTML, &m.Status, &m.StatusReason, &m.Provider, &m.ProviderRef,
		&m.Segments, &m.Attempts, &m.DedupeKey, &m.NotBefore, &m.SourceEvent, &m.CreatedAt, &m.UpdatedAt, &m.SentAt, &m.DeliveredAt, &links)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, apperr.NotFound("message", "")
	}
	if err == nil && len(links) > 0 {
		err = json.Unmarshal(links, &m.links)
	}
	return m, err
}

// linksJSON is what notify.messages.links keeps of m: its Links values while it may still be sent, else nothing.
func linksJSON(m Message) ([]byte, error) {
	if len(m.links) == 0 || final(m.Status) {
		return nil, nil
	}
	return json.Marshal(m.links)
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// insertMessage stores m unless a message with the same (scope, channel, dedupe key) exists; it returns the stored
// row and whether it was new.
func (store) insertMessage(ctx context.Context, tx pgx.Tx, m Message) (Message, bool, error) {
	links, err := linksJSON(m)
	if err != nil {
		return Message{}, false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO notify.messages (id, tenant_id, channel, template, category, locale, recipient,
		recipient_hash, recipient_user_id, subject, body_text, body_html, status, status_reason, provider, provider_ref, segments,
		attempts, dedupe_key, not_before, source_event, created_at, updated_at, sent_at, delivered_at, links)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$22,$23,$24,$25)
		ON CONFLICT DO NOTHING`,
		m.ID, m.TenantID, m.Channel, m.Template, m.Category, m.Locale, m.Recipient, m.recipientHash, m.RecipientUserID,
		m.Subject, m.BodyText, m.BodyHTML, m.Status, m.StatusReason, m.Provider, m.ProviderRef, m.Segments, m.Attempts,
		nullable(m.DedupeKey), m.NotBefore, m.SourceEvent, m.CreatedAt, m.SentAt, m.DeliveredAt, links)
	if err != nil {
		return Message{}, false, err
	}
	if tag.RowsAffected() == 1 {
		return m, true, nil
	}
	existing, err := scanMessage(tx.QueryRow(ctx, `SELECT `+msgCols+` FROM notify.messages
		WHERE coalesce(tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) = coalesce($1, '00000000-0000-0000-0000-000000000000'::uuid)
		AND channel = $2 AND dedupe_key = $3`, m.TenantID, m.Channel, m.DedupeKey))
	return existing, false, err
}

func (store) message(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Message, error) {
	q := `SELECT ` + msgCols + ` FROM notify.messages WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanMessage(tx.QueryRow(ctx, q, id))
}

func (store) messageByRef(ctx context.Context, tx pgx.Tx, provider, ref string) (Message, error) {
	return scanMessage(tx.QueryRow(ctx, `SELECT `+msgCols+` FROM notify.messages WHERE provider = $1 AND provider_ref = $2
		ORDER BY created_at DESC LIMIT 1`, provider, ref))
}

// updateMessage writes the delivery fields; a final status drops the Links values (linksJSON).
func (store) updateMessage(ctx context.Context, tx pgx.Tx, m Message, now time.Time) error {
	links, err := linksJSON(m)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE notify.messages SET status=$2, status_reason=$3, provider=$4, provider_ref=$5, segments=$6,
		attempts=$7, sent_at=$8, delivered_at=$9, not_before=$10, updated_at=$11, links=$12 WHERE id=$1`,
		m.ID, m.Status, clip(m.StatusReason, 300), m.Provider, m.ProviderRef, m.Segments, m.Attempts, m.SentAt, m.DeliveredAt, m.NotBefore, now, links)
	return err
}

// MessageFilter filters a delivery log.
type MessageFilter struct {
	Channel  string
	Status   string
	Template string
	Before   *time.Time // keyset: created_at < Before (newest first)
	BeforeID uuid.UUID
	Limit    int
}

func (store) listMessages(ctx context.Context, tx pgx.Tx, f MessageFilter) ([]Message, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	rows, err := tx.Query(ctx, `SELECT `+msgCols+` FROM notify.messages
		WHERE ($1 = '' OR channel = $1) AND ($2 = '' OR status = $2) AND ($3 = '' OR template = $3)
		AND ($4::timestamptz IS NULL OR (created_at, id) < ($4, $5))
		ORDER BY created_at DESC, id DESC LIMIT $6`, f.Channel, f.Status, f.Template, f.Before, f.BeforeID, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// --- suppressions --------------------------------------------------------------------------------------------

// Suppression is an address Owletly must not send to on a channel.
type Suppression struct {
	ID        uuid.UUID  `json:"id"`
	Channel   string     `json:"channel"`
	Hint      string     `json:"address_hint"`
	Reason    string     `json:"reason"`
	Detail    string     `json:"detail,omitempty"`
	CreatedBy string     `json:"created_by,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

func (store) suppressed(ctx context.Context, tx pgx.Tx, channel, hash string, now time.Time) (string, bool, error) {
	var reason string
	err := tx.QueryRow(ctx, `SELECT reason FROM notify.suppressions WHERE channel=$1 AND address_hash=$2
		AND (expires_at IS NULL OR expires_at > $3)`, channel, hash, now).Scan(&reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return reason, err == nil, err
}

// suppress adds (or refreshes) a suppression; a complaint or a hard bounce is never downgraded by a later
// unsubscribe.
func (store) suppress(ctx context.Context, tx pgx.Tx, id uuid.UUID, channel, hash, hint, reason, detail, by string, now time.Time, expires *time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO notify.suppressions (id, channel, address_hash, address_hint, reason, detail, created_by, created_at, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (channel, address_hash) DO UPDATE SET reason = EXCLUDED.reason, detail = EXCLUDED.detail,
			created_by = EXCLUDED.created_by, created_at = EXCLUDED.created_at, expires_at = EXCLUDED.expires_at
		WHERE notify.suppressions.expires_at IS NOT NULL AND notify.suppressions.expires_at <= EXCLUDED.created_at
		   OR notify.suppressions.reason IN ('unsubscribe','manual','invalid') AND EXCLUDED.reason IN ('hard_bounce','complaint')`,
		id, channel, hash, hint, reason, clip(detail, 300), by, now, expires)
	return err == nil && tag.RowsAffected() == 1, err
}

func (store) unsuppress(ctx context.Context, tx pgx.Tx, channel, hash string) (int64, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM notify.suppressions WHERE channel=$1 AND address_hash=$2`, channel, hash)
	return tag.RowsAffected(), err
}

func (store) listSuppressions(ctx context.Context, tx pgx.Tx, channel string, limit int) ([]Suppression, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := tx.Query(ctx, `SELECT id, channel, address_hint, reason, detail, created_by, created_at, expires_at
		FROM notify.suppressions WHERE ($1 = '' OR channel = $1) ORDER BY created_at DESC, id DESC LIMIT $2`, channel, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Suppression{}
	for rows.Next() {
		var s Suppression
		if err := rows.Scan(&s.ID, &s.Channel, &s.Hint, &s.Reason, &s.Detail, &s.CreatedBy, &s.CreatedAt, &s.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// --- preferences ---------------------------------------------------------------------------------------------

func (store) preferences(ctx context.Context, tx pgx.Tx, tenantID, userID uuid.UUID) (Preferences, bool, error) {
	p := DefaultPreferences()
	var updated time.Time
	err := tx.QueryRow(ctx, `SELECT email_alerts, email_billing, email_privacy, email_feedback, sms_alerts, sms_billing,
		sms_phone, sms_phone_verified_at, pending_phone, pending_code_hash, pending_expires_at, pending_attempts,
		quiet_enabled, quiet_start, quiet_end, quiet_email, urgent_bypass, locale, updated_at
		FROM notify.preferences WHERE tenant_id=$1 AND user_id=$2`, tenantID, userID).Scan(
		&p.Email.Alerts, &p.Email.Billing, &p.Email.Privacy, &p.Email.Feedback, &p.SMS.Alerts, &p.SMS.Billing,
		&p.SMSPhone, &p.SMSPhoneVerifiedAt, &p.PendingPhone, &p.pendingCodeHash, &p.pendingExpiresAt, &p.pendingAttempts,
		&p.QuietHours.Enabled, &p.QuietHours.Start, &p.QuietHours.End, &p.QuietHours.Email, &p.UrgentBypass, &p.Locale, &updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultPreferences(), false, nil
	}
	if err != nil {
		return p, false, err
	}
	p.UpdatedAt = &updated
	return p, true, nil
}

func (store) savePreferences(ctx context.Context, tx pgx.Tx, id, tenantID, userID uuid.UUID, p Preferences, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO notify.preferences (id, tenant_id, user_id, email_alerts, email_billing, email_privacy,
		email_feedback, sms_alerts, sms_billing, sms_phone, sms_phone_verified_at, pending_phone, pending_code_hash,
		pending_expires_at, pending_attempts, quiet_enabled, quiet_start, quiet_end, quiet_email, urgent_bypass, locale,
		created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$22)
		ON CONFLICT (tenant_id, user_id) DO UPDATE SET email_alerts=EXCLUDED.email_alerts, email_billing=EXCLUDED.email_billing,
			email_privacy=EXCLUDED.email_privacy, email_feedback=EXCLUDED.email_feedback, sms_alerts=EXCLUDED.sms_alerts,
			sms_billing=EXCLUDED.sms_billing, sms_phone=EXCLUDED.sms_phone, sms_phone_verified_at=EXCLUDED.sms_phone_verified_at,
			pending_phone=EXCLUDED.pending_phone, pending_code_hash=EXCLUDED.pending_code_hash,
			pending_expires_at=EXCLUDED.pending_expires_at, pending_attempts=EXCLUDED.pending_attempts,
			quiet_enabled=EXCLUDED.quiet_enabled, quiet_start=EXCLUDED.quiet_start, quiet_end=EXCLUDED.quiet_end,
			quiet_email=EXCLUDED.quiet_email, urgent_bypass=EXCLUDED.urgent_bypass, locale=EXCLUDED.locale,
			updated_at=EXCLUDED.updated_at`,
		id, tenantID, userID, p.Email.Alerts, p.Email.Billing, p.Email.Privacy, p.Email.Feedback, p.SMS.Alerts, p.SMS.Billing,
		p.SMSPhone, p.SMSPhoneVerifiedAt, p.PendingPhone, p.pendingCodeHash, p.pendingExpiresAt, p.pendingAttempts,
		p.QuietHours.Enabled, p.QuietHours.Start, p.QuietHours.End, p.QuietHours.Email, p.UrgentBypass, p.Locale, now)
	return err
}

// --- feedback ------------------------------------------------------------------------------------------------

const fbCols = `f.id, f.tenant_id, f.user_id, f.user_name, f.user_email, f.kind, f.severity, f.text, f.page_url, f.app,
	f.app_version, f.locale, f.user_agent, f.status, f.assignee, f.bug_ref, f.triage_note, f.triaged_by, f.triaged_at,
	EXISTS (SELECT 1 FROM notify.feedback_screenshots s WHERE s.id = f.id), f.forwarded_at, f.created_at, f.updated_at,
	f.reported_kind, f.reported_severity, f.area, f.team, f.severity_reasons, f.cluster_id, f.duplicate_of, f.similarity,
	f.triage_source, f.context, f.auto_triaged_at, f.fixed_at, f.released_at, f.released_in, f.tester_update,
	f.tester_update_at, f.tester_seen_at`

func scanFeedback(row pgx.Row) (contracts.FeedbackItem, error) {
	var f contracts.FeedbackItem
	var sim float32
	var update string
	var updateAt, seenAt *time.Time
	err := row.Scan(&f.ID, &f.TenantID, &f.UserID, &f.UserName, &f.UserEmail, &f.Kind, &f.Severity, &f.Text, &f.PageURL, &f.App,
		&f.AppVersion, &f.Locale, &f.UserAgent, &f.Status, &f.Assignee, &f.BugRef, &f.TriageNote, &f.TriagedBy, &f.TriagedAt,
		&f.HasScreenshot, &f.ForwardedAt, &f.CreatedAt, &f.UpdatedAt,
		&f.ReportedKind, &f.ReportedSeverity, &f.Area, &f.Team, &f.SeverityReasons, &f.ClusterID, &f.DuplicateOf, &sim,
		&f.TriageSource, &f.Context, &f.AutoTriagedAt, &f.FixedAt, &f.ReleasedAt, &f.ReleasedIn, &update, &updateAt, &seenAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return f, apperr.NotFound("feedback", "")
	}
	f.Similarity = float64(sim)
	if f.Area != "" {
		f.AreaLabel, f.TeamLabel = areaLabel(f.Area, "en"), teamLabel(f.Team, "en")
	}
	f.Update = testerUpdate(f, update, updateAt, seenAt)
	return f, err
}

func (store) insertFeedback(ctx context.Context, tx pgx.Tx, f contracts.FeedbackItem) error {
	reasons := f.SeverityReasons
	if reasons == nil {
		reasons = []string{}
	}
	fctx := f.Context
	if fctx == nil {
		fctx = map[string]any{}
	}
	_, err := tx.Exec(ctx, `INSERT INTO notify.feedback (id, tenant_id, user_id, user_name, user_email, kind, severity, text,
		page_url, app, app_version, locale, user_agent, status, created_at, updated_at, reported_kind, reported_severity, area,
		team, severity_reasons, triage_source, context, tester_update, tester_update_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'new',$14,$14,$15,$16,$17,$18,$19,$20,$21,'received',$14)`,
		f.ID, f.TenantID, f.UserID, f.UserName, f.UserEmail, f.Kind, f.Severity, f.Text, f.PageURL, f.App, f.AppVersion,
		f.Locale, f.UserAgent, f.CreatedAt, f.ReportedKind, f.ReportedSeverity, f.Area, f.Team, reasons, f.TriageSource, fctx)
	return err
}

func (store) feedback(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (contracts.FeedbackItem, error) {
	q := `SELECT ` + fbCols + ` FROM notify.feedback f WHERE f.id = $1`
	if forUpdate {
		q += ` FOR UPDATE OF f`
	}
	return scanFeedback(tx.QueryRow(ctx, q, id))
}

// feedbackQuery lists reports newest first; userID filters one author (a member's own list).
func (store) listFeedback(ctx context.Context, tx pgx.Tx, q contracts.FeedbackQuery, userID *uuid.UUID, before *time.Time, beforeID uuid.UUID) ([]contracts.FeedbackItem, error) {
	if q.Limit <= 0 || q.Limit > 200 {
		q.Limit = 50
	}
	status := q.Status
	if status == nil {
		status = []string{}
	}
	rows, err := tx.Query(ctx, `SELECT `+fbCols+` FROM notify.feedback f
		WHERE (cardinality($1::text[]) = 0 OR f.status = ANY($1)) AND ($2 = '' OR f.severity = $2)
		AND ($3::uuid IS NULL OR f.tenant_id = $3) AND ($4::uuid IS NULL OR f.user_id = $4)
		AND ($5::timestamptz IS NULL OR (f.created_at, f.id) < ($5, $6))
		ORDER BY f.created_at DESC, f.id DESC LIMIT $7`, status, q.Severity, q.TenantID, userID, before, beforeID, q.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contracts.FeedbackItem{}
	for rows.Next() {
		f, err := scanFeedback(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// triageFeedback saves a person's triage (and its automatic consequences: fixed_at, released_at, the tester's update;
// update "" keeps the tester's latest update).
func (store) triageFeedback(ctx context.Context, tx pgx.Tx, f contracts.FeedbackItem, update string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE notify.feedback SET status=$2, assignee=$3, bug_ref=$4, triage_note=$5, triaged_by=$6,
		triaged_at=$7, updated_at=$7, kind=$8, severity=$9, area=$10, team=$11, triage_source=$12, fixed_at=$13, released_at=$14,
		released_in=$15, tester_update = CASE WHEN $16 = '' THEN tester_update ELSE $16 END,
		tester_update_at = CASE WHEN $16 = '' THEN tester_update_at ELSE $7 END WHERE id=$1`,
		f.ID, f.Status, f.Assignee, f.BugRef, f.TriageNote, f.TriagedBy, now, f.Kind, f.Severity, f.Area, f.Team, f.TriageSource,
		f.FixedAt, f.ReleasedAt, f.ReleasedIn, update)
	return err
}

func (store) markForwarded(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE notify.feedback SET forwarded_at = coalesce(forwarded_at, $2) WHERE id=$1`, id, now)
	return err
}

func (store) putScreenshot(ctx context.Context, tx pgx.Tx, id uuid.UUID, tenantID *uuid.UUID, contentType string, data []byte, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO notify.feedback_screenshots (id, tenant_id, content_type, size_bytes, data, created_at)
		VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (id) DO NOTHING`, id, tenantID, contentType, len(data), data, now)
	return tag.RowsAffected() == 1, err
}

func (store) screenshot(ctx context.Context, tx pgx.Tx, id uuid.UUID) (contracts.FeedbackScreenshot, error) {
	var s contracts.FeedbackScreenshot
	err := tx.QueryRow(ctx, `SELECT content_type, data FROM notify.feedback_screenshots WHERE id=$1`, id).Scan(&s.ContentType, &s.Data)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, apperr.NotFound("screenshot", id)
	}
	return s, err
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// never cut a UTF-8 sequence in half
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}
