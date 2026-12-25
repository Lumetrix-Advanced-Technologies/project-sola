package closer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// store holds closer's SQL. Every method runs inside a tenant transaction
// (RLS scopes rows to the tenant); parameterised SQL only.
type store struct{}

func jsonb(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// ---------------------------------------------------------------------------------------------
// conversations
// ---------------------------------------------------------------------------------------------

const convCols = `c.id, c.contact_id, c.channel, c.account_id, c.external_thread_id, c.sandbox, c.customer_name, c.status,
 c.assignee_user_id, c.autopilot, c.stage, c.context, c.ad_referral, c.source, c.language, c.handoff_reason, c.handed_off_at,
 c.outcome, c.order_id, c.last_message_at, c.last_inbound_at, c.last_outbound_at, c.unread_count, c.closed_at, c.version,
 c.created_at, c.updated_at`

func scanConversation(row pgx.Row, extra ...any) (Conversation, error) {
	var c Conversation
	var ctxRaw, refRaw []byte
	dest := []any{&c.ID, &c.ContactID, &c.Channel, &c.AccountID, &c.ExternalThreadID, &c.Sandbox, &c.CustomerName, &c.Status,
		&c.AssigneeUserID, &c.Autopilot, &c.Stage, &ctxRaw, &refRaw, &c.Source, &c.Language, &c.HandoffReason, &c.HandedOffAt,
		&c.Outcome, &c.OrderID, &c.LastMessageAt, &c.LastInboundAt, &c.LastOutboundAt, &c.UnreadCount, &c.ClosedAt, &c.Version,
		&c.CreatedAt, &c.UpdatedAt}
	if err := row.Scan(append(dest, extra...)...); err != nil {
		return c, err
	}
	if len(ctxRaw) > 0 {
		if err := json.Unmarshal(ctxRaw, &c.Context); err != nil {
			return c, fmt.Errorf("closer: conversation %s context: %w", c.ID, err)
		}
	}
	if len(refRaw) > 0 && string(refRaw) != "null" {
		_ = json.Unmarshal(refRaw, &c.AdReferral)
	}
	return c, nil
}

func (store) getConversation(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Conversation, error) {
	q := `SELECT ` + convCols + ` FROM closer.conversations c WHERE c.id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	c, err := scanConversation(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, apperr.NotFound("conversation", id)
	}
	return c, err
}

func (store) findConversation(ctx context.Context, tx pgx.Tx, ch, account, thread string, forUpdate bool) (Conversation, bool, error) {
	q := `SELECT ` + convCols + ` FROM closer.conversations c WHERE c.channel = $1 AND c.account_id = $2 AND c.external_thread_id = $3`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	c, err := scanConversation(tx.QueryRow(ctx, q, ch, account, thread))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, false, nil
	}
	return c, err == nil, err
}

// contactConversations returns the contact's conversations, most recently active first.
func (store) contactConversations(ctx context.Context, tx pgx.Tx, contactID uuid.UUID, ch string, includeSandbox bool) ([]Conversation, error) {
	rows, err := tx.Query(ctx, `SELECT `+convCols+` FROM closer.conversations c
		WHERE c.contact_id = $1 AND ($2 = '' OR c.channel = $2) AND ($3 OR NOT c.sandbox)
		ORDER BY c.last_inbound_at DESC NULLS LAST, c.last_message_at DESC NULLS LAST, c.created_at DESC LIMIT 20`, contactID, ch, includeSandbox)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (store) insertConversation(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, c Conversation) error {
	ref, err := jsonb(c.AdReferral)
	if err != nil {
		return err
	}
	if c.AdReferral == nil {
		ref = nil
	}
	// training provenance and consent (beta D5): always from the shared rule, never from the caller; only the
	// sandbox a person drives is first-party (its own account: sandboxAccountFor), and it is consented when the
	// workspace had opted in as the conversation began
	prov := contracts.ConversationProvenance(c.Channel, c.Sandbox, c.AccountID != sandboxAPIAccount)
	_, err = tx.Exec(ctx, `INSERT INTO closer.conversations (id, tenant_id, contact_id, channel, account_id, external_thread_id, sandbox,
		customer_name, status, assignee_user_id, autopilot, stage, context, ad_referral, source, language, last_message_at, last_inbound_at,
		last_outbound_at, unread_count, created_at, updated_at, provenance, training_consent)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$21,$22,$23)`,
		c.ID, tenantID, c.ContactID, c.Channel, c.AccountID, c.ExternalThreadID, c.Sandbox, c.CustomerName, c.Status, c.AssigneeUserID,
		c.Autopilot, c.Stage, mustJSON(c.Context), ref, c.Source, c.Language, c.LastMessageAt, c.LastInboundAt, c.LastOutboundAt,
		c.UnreadCount, c.CreatedAt, prov, contracts.TrainingConsentFor(prov, c.trainingOptIn))
	return err
}

// updateConversation writes every mutable field and bumps version.
func (store) updateConversation(ctx context.Context, tx pgx.Tx, c *Conversation) error {
	var ref []byte
	if c.AdReferral != nil {
		ref = mustJSON(c.AdReferral)
	}
	err := tx.QueryRow(ctx, `UPDATE closer.conversations SET contact_id=$2, customer_name=$3, status=$4, assignee_user_id=$5,
		autopilot=$6, stage=$7, context=$8, ad_referral=$9, source=$10, language=$11, handoff_reason=$12, handed_off_at=$13,
		outcome=$14, order_id=$15, last_message_at=$16, last_inbound_at=$17, last_outbound_at=$18, unread_count=$19, closed_at=$20,
		version = version + 1
		WHERE id = $1 RETURNING version, updated_at`,
		c.ID, c.ContactID, c.CustomerName, c.Status, c.AssigneeUserID, c.Autopilot, c.Stage, mustJSON(c.Context), ref, c.Source,
		c.Language, c.HandoffReason, c.HandedOffAt, c.Outcome, c.OrderID, c.LastMessageAt, c.LastInboundAt, c.LastOutboundAt,
		c.UnreadCount, c.ClosedAt).Scan(&c.Version, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.NotFound("conversation", c.ID)
	}
	return err
}

// ConversationFilter selects inbox rows.
type ConversationFilter struct {
	Status     string
	Stage      string
	Channel    string
	AssigneeID *uuid.UUID
	Unassigned bool
	UnreadOnly bool
	ContactID  *uuid.UUID
	Search     string
	Sandbox    *bool // nil = exclude sandbox conversations
	AfterAt    *time.Time
	AfterID    uuid.UUID
}

func (store) listConversations(ctx context.Context, tx pgx.Tx, f ConversationFilter, limit int) ([]Conversation, error) {
	var where []string
	var args []any
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if f.Status != "" {
		where = append(where, "c.status = "+arg(f.Status))
	}
	if f.Stage != "" {
		where = append(where, "c.stage = "+arg(f.Stage))
	}
	if f.Channel != "" {
		where = append(where, "c.channel = "+arg(f.Channel))
	}
	if f.AssigneeID != nil {
		where = append(where, "c.assignee_user_id = "+arg(*f.AssigneeID))
	}
	if f.Unassigned {
		where = append(where, "c.assignee_user_id IS NULL")
	}
	if f.UnreadOnly {
		where = append(where, "c.unread_count > 0")
	}
	if f.ContactID != nil {
		where = append(where, "c.contact_id = "+arg(*f.ContactID))
	}
	if f.Sandbox == nil {
		where = append(where, "NOT c.sandbox")
	} else {
		where = append(where, "c.sandbox = "+arg(*f.Sandbox))
	}
	if s := strings.TrimSpace(f.Search); s != "" {
		p := arg("%" + escapeLike(s) + "%")
		where = append(where, fmt.Sprintf(`(c.customer_name ILIKE %[1]s OR c.external_thread_id ILIKE %[1]s OR EXISTS (
			SELECT 1 FROM closer.messages m WHERE m.conversation_id = c.id AND m.body ILIKE %[1]s))`, p))
	}
	if f.AfterAt != nil {
		where = append(where, fmt.Sprintf("(coalesce(c.last_message_at, c.created_at), c.id) < (%s, %s)", arg(*f.AfterAt), arg(f.AfterID)))
	}
	q := `SELECT ` + convCols + `, lm.direction, lm.sender, lm.type, lm.body, lm.created_at
		FROM closer.conversations c
		LEFT JOIN LATERAL (SELECT m.direction, m.sender, m.type, m.body, m.created_at FROM closer.messages m
		  WHERE m.conversation_id = c.id ORDER BY m.created_at DESC, m.id DESC LIMIT 1) lm ON true`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY coalesce(c.last_message_at, c.created_at) DESC, c.id DESC LIMIT " + arg(limit)
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		var dir, sender, typ, body *string
		var at *time.Time
		c, err := scanConversation(rows, &dir, &sender, &typ, &body, &at)
		if err != nil {
			return nil, err
		}
		if dir != nil {
			c.LastMessage = &MessagePreview{Direction: *dir, Sender: deref(sender), Type: deref(typ), Body: truncate(deref(body), 140), CreatedAt: *at}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// conversationCounts returns inbox counters for the console.
func (store) conversationCounts(ctx context.Context, tx pgx.Tx) (map[string]int, error) {
	out := map[string]int{}
	var open, pending, closed, unread, handoff, autopilotOff int
	err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='open'), count(*) FILTER (WHERE status='pending'),
		count(*) FILTER (WHERE status='closed'), count(*) FILTER (WHERE unread_count > 0 AND status <> 'closed'),
		count(*) FILTER (WHERE stage='handoff' AND status <> 'closed'), count(*) FILTER (WHERE NOT autopilot AND status <> 'closed')
		FROM closer.conversations WHERE NOT sandbox`).Scan(&open, &pending, &closed, &unread, &handoff, &autopilotOff)
	out["open"], out["pending"], out["closed"], out["unread"], out["handoff"], out["autopilot_off"] = open, pending, closed, unread, handoff, autopilotOff
	return out, err
}

// ---------------------------------------------------------------------------------------------
// messages
// ---------------------------------------------------------------------------------------------

const msgCols = `id, conversation_id, channel, direction, sender, sender_user_id, type, body, attachments, payload, intent,
 confidence, entities, language, provider, provider_message_id, status, error, reply_to_message_id, idempotency_key, flags,
 created_at, updated_at`

func scanMessage(row pgx.Row) (Message, error) {
	var m Message
	var att, payload, ents []byte
	var conf *float32
	if err := row.Scan(&m.ID, &m.ConversationID, &m.Channel, &m.Direction, &m.Sender, &m.SenderUserID, &m.Type, &m.Body, &att,
		&payload, &m.Intent, &conf, &ents, &m.Language, &m.Provider, &m.ProviderMessageID, &m.Status, &m.Error, &m.ReplyToMessageID,
		&m.IdempotencyKey, &m.Flags, &m.CreatedAt, &m.UpdatedAt); err != nil {
		return m, err
	}
	if conf != nil {
		v := float64(*conf)
		m.Confidence = &v
	}
	_ = json.Unmarshal(att, &m.Attachments)
	if m.Attachments == nil {
		m.Attachments = []Attachment{}
	}
	if len(payload) > 0 {
		_ = json.Unmarshal(payload, &m.Payload)
	}
	if len(ents) > 0 {
		_ = json.Unmarshal(ents, &m.Entities)
	}
	if m.Flags == nil {
		m.Flags = []string{}
	}
	return m, nil
}

// Conflict targets for insertMessage.
const (
	conflictNone        = ""
	conflictProvider    = "provider"    // inbound dedupe by provider message id
	conflictReplyTo     = "reply_to"    // one AI reply per inbound
	conflictIdempotency = "idempotency" // Messenger port / notifications / broadcasts
)

// insertMessage inserts m; with a conflict target a duplicate is a no-op and inserted=false.
func (store) insertMessage(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, m Message, conflict string) (bool, error) {
	if m.Attachments == nil {
		m.Attachments = []Attachment{}
	}
	if m.Flags == nil {
		m.Flags = []string{}
	}
	var payload, ents []byte
	if m.Payload != nil {
		payload = mustJSON(m.Payload)
	}
	if m.Entities != nil {
		ents = mustJSON(m.Entities)
	}
	var conf *float32
	if m.Confidence != nil {
		v := float32(*m.Confidence)
		conf = &v
	}
	// training provenance and consent (beta D5): the conversation's provenance, unless a model Owletly does not run
	// wrote the text, or a "human" message came from no signed-in person (an API key, an OAuth or MCP client:
	// contracts.MessageProvenance; never consented); a first-party message is consented when the workspace was opted
	// in as it was written (m.trainingOptIn)
	writer := contracts.MessageWriterProvenance(m.Sender, deref(m.Provider), m.SenderUserID != nil)
	q := `INSERT INTO closer.messages (id, tenant_id, conversation_id, channel, direction, sender, sender_user_id, type, body,
		attachments, payload, intent, confidence, entities, language, provider, provider_message_id, status, error, reply_to_message_id,
		idempotency_key, flags, created_at, updated_at, provenance, training_consent)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$23,
		CASE WHEN $24 <> '' THEN $24 ELSE coalesce((SELECT c.provenance FROM closer.conversations c WHERE c.id = $3), 'unknown') END,
		CASE WHEN $24 <> '' THEN 'never'
		     WHEN (SELECT c.provenance FROM closer.conversations c WHERE c.id = $3) = 'owletly' THEN CASE WHEN $25 THEN 'granted' ELSE 'withheld' END
		     ELSE 'never' END)`
	switch conflict {
	case conflictProvider:
		q += ` ON CONFLICT (tenant_id, channel, provider_message_id) WHERE direction = 'in' AND provider_message_id IS NOT NULL DO NOTHING`
	case conflictReplyTo:
		q += ` ON CONFLICT (tenant_id, reply_to_message_id) WHERE sender = 'ai' AND reply_to_message_id IS NOT NULL DO NOTHING`
	case conflictIdempotency:
		q += ` ON CONFLICT (tenant_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING`
	}
	tag, err := tx.Exec(ctx, q, m.ID, tenantID, m.ConversationID, m.Channel, m.Direction, m.Sender, m.SenderUserID, m.Type, m.Body,
		mustJSON(m.Attachments), payload, m.Intent, conf, ents, m.Language, m.Provider, m.ProviderMessageID, m.Status, m.Error,
		m.ReplyToMessageID, m.IdempotencyKey, m.Flags, m.CreatedAt, writer, m.trainingOptIn)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (store) getMessage(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Message, error) {
	m, err := scanMessage(tx.QueryRow(ctx, `SELECT `+msgCols+` FROM closer.messages WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return m, apperr.NotFound("message", id)
	}
	return m, err
}

func (store) messageByIdempotencyKey(ctx context.Context, tx pgx.Tx, key string) (Message, bool, error) {
	m, err := scanMessage(tx.QueryRow(ctx, `SELECT `+msgCols+` FROM closer.messages WHERE idempotency_key = $1`, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return m, false, nil
	}
	return m, err == nil, err
}

func (store) inboundByProviderID(ctx context.Context, tx pgx.Tx, ch, providerID string) (Message, bool, error) {
	m, err := scanMessage(tx.QueryRow(ctx, `SELECT `+msgCols+` FROM closer.messages
		WHERE channel = $1 AND provider_message_id = $2 AND direction = 'in'`, ch, providerID))
	if errors.Is(err, pgx.ErrNoRows) {
		return m, false, nil
	}
	return m, err == nil, err
}

// aiReplyFor returns the AI reply that answers inbound message id (one per inbound).
func (store) aiReplyFor(ctx context.Context, tx pgx.Tx, inboundID uuid.UUID) (Message, bool, error) {
	m, err := scanMessage(tx.QueryRow(ctx, `SELECT `+msgCols+` FROM closer.messages
		WHERE reply_to_message_id = $1 AND sender = 'ai'`, inboundID))
	if errors.Is(err, pgx.ErrNoRows) {
		return m, false, nil
	}
	return m, err == nil, err
}

// detachAIReply frees the one-reply-per-inbound slot so an inbound can be reprocessed.
func (store) detachAIReply(ctx context.Context, tx pgx.Tx, inboundID uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE closer.messages SET reply_to_message_id = NULL,
		flags = array_append(flags, 'reprocessed') WHERE reply_to_message_id = $1 AND sender = 'ai'`, inboundID)
	return err
}

// listMessages returns messages of a conversation, newest first, before the cursor.
func (store) listMessages(ctx context.Context, tx pgx.Tx, convID uuid.UUID, beforeAt *time.Time, beforeID uuid.UUID, limit int) ([]Message, error) {
	args := []any{convID, limit}
	q := `SELECT ` + msgCols + ` FROM closer.messages WHERE conversation_id = $1`
	if beforeAt != nil {
		q += ` AND (created_at, id) < ($3, $4)`
		args = append(args, *beforeAt, beforeID)
	}
	q += ` ORDER BY created_at DESC, id DESC LIMIT $2`
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// recentTurns returns the last n text messages of a conversation in chronological order (reply context).
func (store) recentTurns(ctx context.Context, tx pgx.Tx, convID uuid.UUID, n int) ([]Message, error) {
	rows, err := tx.Query(ctx, `SELECT `+msgCols+` FROM (SELECT * FROM closer.messages WHERE conversation_id = $1
		ORDER BY created_at DESC, id DESC LIMIT $2) x ORDER BY created_at, id`, convID, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (store) setUnderstanding(ctx context.Context, tx pgx.Tx, m Message) error {
	var ents []byte
	if m.Entities != nil {
		ents = mustJSON(m.Entities)
	}
	var conf *float32
	if m.Confidence != nil {
		v := float32(*m.Confidence)
		conf = &v
	}
	_, err := tx.Exec(ctx, `UPDATE closer.messages SET intent=$2, confidence=$3, entities=$4, language=$5, body=$6, flags=$7
		WHERE id = $1`, m.ID, m.Intent, conf, ents, m.Language, m.Body, m.Flags)
	return err
}

// setDelivery records the send outcome and returns the row's updated_at (messages_touch trigger), so the message
// returned to the caller carries it instead of a zero time. The channel provider goes to delivery_provider: provider
// keeps who wrote the text (BUG-1483).
func (store) setDelivery(ctx context.Context, tx pgx.Tx, id uuid.UUID, status, provider, providerID, errText string) (time.Time, error) {
	var at time.Time
	err := tx.QueryRow(ctx, `UPDATE closer.messages SET status=$2, delivery_provider=coalesce(nullif($3,''), delivery_provider),
		provider_message_id=coalesce(nullif($4,''), provider_message_id), error=nullif($5,'') WHERE id = $1 RETURNING updated_at`,
		id, status, provider, providerID, errText).Scan(&at)
	return at, err
}

// statusRank orders delivery statuses; updates never move backwards.
const statusRankSQL = `CASE status WHEN 'queued' THEN 0 WHEN 'sent' THEN 1 WHEN 'delivered' THEN 2 WHEN 'read' THEN 3 ELSE 4 END`

func rank(status string) int {
	switch status {
	case MsgQueued:
		return 0
	case MsgSent:
		return 1
	case MsgDelivered:
		return 2
	case MsgRead:
		return 3
	}
	return 4
}

// advanceStatusByProviderIDs moves outbound messages forward (delivered/read/failed) by provider id.
// Statuses never move backwards (a late "delivered" cannot undo "read"); failed only replaces queued/sent.
func (store) advanceStatusByProviderIDs(ctx context.Context, tx pgx.Tx, ch string, ids []string, status, errText string) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	if status == MsgFailed {
		tag, err := tx.Exec(ctx, `UPDATE closer.messages SET status = 'failed', error = coalesce(nullif($3,''), error)
			WHERE channel = $1 AND provider_message_id = ANY($2) AND direction = 'out' AND status IN ('queued','sent')`, ch, ids, errText)
		return tag.RowsAffected(), err
	}
	tag, err := tx.Exec(ctx, `UPDATE closer.messages SET status = $3
		WHERE channel = $1 AND provider_message_id = ANY($2) AND direction = 'out' AND status <> 'failed' AND `+statusRankSQL+` < $4`,
		ch, ids, status, rank(status))
	return tag.RowsAffected(), err
}

// markReadUntil marks outbound messages of a conversation read up to watermark (Messenger read receipts).
func (store) markReadUntil(ctx context.Context, tx pgx.Tx, convID uuid.UUID, watermark time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE closer.messages SET status = 'read' WHERE conversation_id = $1 AND direction = 'out'
		AND status IN ('sent','delivered') AND created_at <= $2`, convID, watermark)
	return tag.RowsAffected(), err
}

// ---------------------------------------------------------------------------------------------
// quick replies
// ---------------------------------------------------------------------------------------------

const qrCols = `id, shortcut, title, body, language, tags, usage_count, created_by, created_at, updated_at`

func scanQR(row pgx.Row) (QuickReply, error) {
	var q QuickReply
	err := row.Scan(&q.ID, &q.Shortcut, &q.Title, &q.Body, &q.Language, &q.Tags, &q.UsageCount, &q.CreatedBy, &q.CreatedAt, &q.UpdatedAt)
	if q.Tags == nil {
		q.Tags = []string{}
	}
	return q, err
}

func (store) listQuickReplies(ctx context.Context, tx pgx.Tx, search string) ([]QuickReply, error) {
	rows, err := tx.Query(ctx, `SELECT `+qrCols+` FROM closer.quick_replies
		WHERE $1 = '' OR shortcut ILIKE $2 OR title ILIKE $2 OR body ILIKE $2
		ORDER BY usage_count DESC, shortcut LIMIT $3`, search, "%"+escapeLike(search)+"%", maxQuickReplies)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []QuickReply
	for rows.Next() {
		q, err := scanQR(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (store) getQuickReply(ctx context.Context, tx pgx.Tx, id uuid.UUID) (QuickReply, error) {
	q, err := scanQR(tx.QueryRow(ctx, `SELECT `+qrCols+` FROM closer.quick_replies WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return q, apperr.NotFound("quick_reply", id)
	}
	return q, err
}

func (store) insertQuickReply(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, q QuickReply, ignoreDup bool) (bool, error) {
	sql := `INSERT INTO closer.quick_replies (id, tenant_id, shortcut, title, body, language, tags, created_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$9)`
	if ignoreDup {
		sql += ` ON CONFLICT (tenant_id, shortcut) DO NOTHING`
	}
	tag, err := tx.Exec(ctx, sql, q.ID, tenantID, q.Shortcut, q.Title, q.Body, q.Language, q.Tags, q.CreatedBy, q.CreatedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (store) updateQuickReply(ctx context.Context, tx pgx.Tx, q QuickReply) error {
	_, err := tx.Exec(ctx, `UPDATE closer.quick_replies SET shortcut=$2, title=$3, body=$4, language=$5, tags=$6 WHERE id=$1`,
		q.ID, q.Shortcut, q.Title, q.Body, q.Language, q.Tags)
	return err
}

func (store) deleteQuickReply(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM closer.quick_replies WHERE id = $1`, id)
	return tag.RowsAffected() == 1, err
}

func (store) useQuickReply(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE closer.quick_replies SET usage_count = usage_count + 1 WHERE id = $1`, id)
	return err
}

// ---------------------------------------------------------------------------------------------
// channel accounts and routes
// ---------------------------------------------------------------------------------------------

const acctCols = `id, channel, account_id, name, status, detail, last_webhook_at, connected_at, created_at, updated_at`

func scanAccount(row pgx.Row) (ChannelAccount, error) {
	var a ChannelAccount
	err := row.Scan(&a.ID, &a.Channel, &a.AccountID, &a.Name, &a.Status, &a.Detail, &a.LastWebhookAt, &a.ConnectedAt, &a.CreatedAt, &a.UpdatedAt)
	return a, err
}

func (store) listAccounts(ctx context.Context, tx pgx.Tx) ([]ChannelAccount, error) {
	rows, err := tx.Query(ctx, `SELECT `+acctCols+` FROM closer.channel_accounts ORDER BY channel, account_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChannelAccount
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (store) getAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID) (ChannelAccount, error) {
	a, err := scanAccount(tx.QueryRow(ctx, `SELECT `+acctCols+` FROM closer.channel_accounts WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return a, apperr.NotFound("channel_account", id)
	}
	return a, err
}

func (store) accountByRef(ctx context.Context, tx pgx.Tx, ch, account string) (ChannelAccount, bool, error) {
	a, err := scanAccount(tx.QueryRow(ctx, `SELECT `+acctCols+` FROM closer.channel_accounts WHERE channel = $1 AND account_id = $2`, ch, account))
	if errors.Is(err, pgx.ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

func tokenHash(token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// upsertAccount connects (or re-connects) an account and claims its webhook route.
func (store) upsertAccount(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a ChannelAccount, verifyHash string) (ChannelAccount, error) {
	var claimed bool
	if err := tx.QueryRow(ctx, `SELECT closer.route_claim($1, $2, $3, $4)`, a.Channel, a.AccountID, tenantID, verifyHash).Scan(&claimed); err != nil {
		return a, err
	}
	if !claimed {
		return a, apperr.Conflict("account_taken", "this "+a.Channel+" account is connected to another workspace")
	}
	out, err := scanAccount(tx.QueryRow(ctx, `INSERT INTO closer.channel_accounts (id, tenant_id, channel, account_id, name, status, detail,
		verify_token_hash, connected_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,'connected','',$6,$7,$7,$7)
		ON CONFLICT (tenant_id, channel, account_id) DO UPDATE SET name = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name ELSE closer.channel_accounts.name END,
		  status = 'connected', detail = '', verify_token_hash = EXCLUDED.verify_token_hash, connected_at = EXCLUDED.connected_at
		RETURNING `+acctCols, a.ID, tenantID, a.Channel, a.AccountID, a.Name, verifyHash, a.CreatedAt))
	return out, err
}

func (store) setAccountStatus(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, id uuid.UUID, status, detail string) (ChannelAccount, error) {
	a, err := scanAccount(tx.QueryRow(ctx, `UPDATE closer.channel_accounts SET status = $2, detail = $3 WHERE id = $1 RETURNING `+acctCols,
		id, status, detail))
	if errors.Is(err, pgx.ErrNoRows) {
		return a, apperr.NotFound("channel_account", id)
	}
	if err != nil {
		return a, err
	}
	if status == AccountDisconnected {
		_, err = tx.Exec(ctx, `SELECT closer.route_release($1, $2, $3)`, a.Channel, a.AccountID, tenantID)
	}
	return a, err
}

func (store) touchAccountWebhook(ctx context.Context, tx pgx.Tx, ch, account string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE closer.channel_accounts SET last_webhook_at = $3 WHERE channel = $1 AND account_id = $2`, ch, account, at)
	return err
}

// ---------------------------------------------------------------------------------------------
// agent state
// ---------------------------------------------------------------------------------------------

// AgentState is the tenant-wide agent switchboard.
type AgentState struct {
	AutopilotPaused bool       `json:"autopilot_paused"`
	PausedReason    string     `json:"paused_reason"`
	PausedBy        string     `json:"paused_by"`
	PausedAt        *time.Time `json:"paused_at"`
	BrainDegraded   bool       `json:"brain_degraded"`
	BrainDegradedAt *time.Time `json:"brain_degraded_at"`
}

func (store) agentState(ctx context.Context, tx pgx.Tx, forUpdate bool) (AgentState, error) {
	var a AgentState
	q := `SELECT autopilot_paused, paused_reason, paused_by, paused_at, brain_degraded, brain_degraded_at FROM closer.agent_state`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	err := tx.QueryRow(ctx, q).Scan(&a.AutopilotPaused, &a.PausedReason, &a.PausedBy, &a.PausedAt, &a.BrainDegraded, &a.BrainDegradedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentState{}, nil
	}
	return a, err
}

func (store) saveAgentState(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, id uuid.UUID, a AgentState) error {
	_, err := tx.Exec(ctx, `INSERT INTO closer.agent_state (id, tenant_id, autopilot_paused, paused_reason, paused_by, paused_at,
		brain_degraded, brain_degraded_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (tenant_id) DO UPDATE SET autopilot_paused=EXCLUDED.autopilot_paused, paused_reason=EXCLUDED.paused_reason,
		paused_by=EXCLUDED.paused_by, paused_at=EXCLUDED.paused_at, brain_degraded=EXCLUDED.brain_degraded,
		brain_degraded_at=EXCLUDED.brain_degraded_at`,
		id, tenantID, a.AutopilotPaused, a.PausedReason, a.PausedBy, a.PausedAt, a.BrainDegraded, a.BrainDegradedAt)
	return err
}

// ---------------------------------------------------------------------------------------------
// purchases (past buyers)
// ---------------------------------------------------------------------------------------------

// Purchase is one product a contact ordered.
type Purchase struct {
	ID              uuid.UUID
	ContactID       uuid.UUID
	OrderID         uuid.UUID
	ProductID       uuid.UUID
	ParentProductID *uuid.UUID
	CategoryID      *uuid.UUID
	Category        string
	OrderedAt       time.Time
}

func (store) upsertPurchase(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p Purchase) error {
	_, err := tx.Exec(ctx, `INSERT INTO closer.purchases (id, tenant_id, contact_id, order_id, product_id, parent_product_id, category_id,
		category, status, ordered_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,'active',$9)
		ON CONFLICT (tenant_id, order_id, product_id) DO UPDATE SET contact_id = EXCLUDED.contact_id,
		category_id = coalesce(EXCLUDED.category_id, closer.purchases.category_id),
		parent_product_id = coalesce(EXCLUDED.parent_product_id, closer.purchases.parent_product_id),
		category = CASE WHEN EXCLUDED.category <> '' THEN EXCLUDED.category ELSE closer.purchases.category END`,
		p.ID, tenantID, p.ContactID, p.OrderID, p.ProductID, p.ParentProductID, p.CategoryID, p.Category, p.OrderedAt)
	return err
}

func (store) voidPurchases(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE closer.purchases SET status = 'void' WHERE order_id = $1`, orderID)
	return err
}

// pastBuyers returns distinct contacts with active purchases of a category / product (or any, when both are nil).
func (store) pastBuyers(ctx context.Context, tx pgx.Tx, categoryID, productID *uuid.UUID, category string, limit int) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT contact_id FROM closer.purchases WHERE status = 'active'
		AND (($1::uuid IS NULL AND $3 = '') OR category_id = $1 OR ($3 <> '' AND category = $3))
		AND ($2::uuid IS NULL OR product_id = $2 OR parent_product_id = $2)
		GROUP BY contact_id ORDER BY max(ordered_at) DESC LIMIT $4`, categoryID, productID, category, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// repointContact moves closer rows from merged contacts to the winner (crm.contact.merged).
func (store) repointContact(ctx context.Context, tx pgx.Tx, winner uuid.UUID, merged []uuid.UUID) (int64, error) {
	var n int64
	for _, q := range []string{
		`UPDATE closer.conversations SET contact_id = $1 WHERE contact_id = ANY($2)`,
		`UPDATE closer.purchases SET contact_id = $1 WHERE contact_id = ANY($2)`,
	} {
		tag, err := tx.Exec(ctx, q, winner, merged)
		if err != nil {
			return n, err
		}
		n += tag.RowsAffected()
	}
	return n, nil
}

// eraseContact removes the chat content of a contact (crm.contact.archived reason=erasure; security.md §6.5).
func (store) eraseContact(ctx context.Context, tx pgx.Tx, contactID uuid.UUID) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE closer.messages m SET body = '', attachments = '[]'::jsonb, entities = NULL, payload = NULL,
		flags = array_append(m.flags, 'erased')
		FROM closer.conversations c WHERE m.conversation_id = c.id AND c.contact_id = $1 AND NOT ('erased' = ANY(m.flags))`, contactID)
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx, `UPDATE closer.conversations SET customer_name = 'Erased contact', context = '{}'::jsonb, ad_referral = NULL
		WHERE contact_id = $1`, contactID)
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx, `DELETE FROM closer.purchases WHERE contact_id = $1`, contactID)
	return tag.RowsAffected(), err
}

// purgeOldMessages deletes messages of conversations inactive since before (retention).
func (store) purgeOldMessages(ctx context.Context, tx pgx.Tx, before time.Time, limit int) (int64, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM closer.messages WHERE id IN (
		SELECT m.id FROM closer.messages m JOIN closer.conversations c ON c.id = m.conversation_id
		WHERE coalesce(c.last_message_at, c.created_at) < $1 LIMIT $2)`, before, limit)
	return tag.RowsAffected(), err
}

// claimTurn takes the per-conversation agent lease (until until); false when another turn holds it.
func (store) claimTurn(ctx context.Context, tx pgx.Tx, convID uuid.UUID, now, until time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE closer.conversations SET turn_lease_until = $3
		WHERE id = $1 AND (turn_lease_until IS NULL OR turn_lease_until < $2)`, convID, now, until)
	return tag.RowsAffected() == 1, err
}

func (store) releaseTurn(ctx context.Context, tx pgx.Tx, convID uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE closer.conversations SET turn_lease_until = NULL WHERE id = $1`, convID)
	return err
}

// saveContext writes only the agent memory (skipped turns: rate-limit window, streaks).
func (store) saveContext(ctx context.Context, tx pgx.Tx, convID uuid.UUID, c ConvContext) error {
	_, err := tx.Exec(ctx, `UPDATE closer.conversations SET context = $2 WHERE id = $1`, convID, mustJSON(c))
	return err
}

// addFlags appends flags to a message (deduplicated).
func (store) addFlags(ctx context.Context, tx pgx.Tx, msgID uuid.UUID, flags ...string) error {
	if len(flags) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE closer.messages SET flags = (SELECT array_agg(DISTINCT f) FROM unnest(flags || $2::text[]) f)
		WHERE id = $1`, msgID, flags)
	return err
}
