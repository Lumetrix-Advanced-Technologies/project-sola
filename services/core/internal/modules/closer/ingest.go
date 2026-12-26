package closer

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// IngestResult is what ingesting one inbound item did.
type IngestResult struct {
	Conversation Conversation `json:"conversation"`
	Message      *Message     `json:"message,omitempty"`
	Duplicate    bool         `json:"duplicate"`
	Created      bool         `json:"created"`
	TurnQueued   bool         `json:"turn_queued"`
}

func messageType(in channel.Inbound) string {
	if in.Kind == channel.KindComment {
		return TypeComment
	}
	if len(in.Attachments) > 0 {
		switch in.Attachments[0].Type {
		case "image":
			return TypeImage
		case "audio":
			return TypeAudio
		case "video":
			return TypeVideo
		case "sticker":
			return TypeSticker
		case "location":
			return TypeLocation
		default:
			return TypeFile
		}
	}
	return TypeText
}

func referralMap(r *channel.Referral, at time.Time) map[string]any {
	if r == nil {
		return nil
	}
	m := map[string]any{"source": r.Source, "type": r.Type, "at": at}
	for k, v := range map[string]string{"ad_id": r.AdID, "campaign_id": r.CampaignID, "ref": r.Ref, "headline": r.Headline,
		"source_url": r.SourceURL, "ctwa_clid": r.CtwaClid, "post_id": r.PostID} {
		if v != "" {
			m[k] = v
		}
	}
	return m
}

func refString(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	s, _ := m[k].(string)
	return s
}

// resolveContact maps a channel identity to a crm contact (optional port).
func (s *service) resolveContact(ctx context.Context, tenantID uuid.UUID, in channel.Inbound, sandbox bool) *uuid.UUID {
	cp, ok := s.contacts()
	if !ok || in.SenderID == "" {
		return nil
	}
	prof := contracts.Profile{Name: in.SenderName, AccountID: in.AccountID}
	if in.Channel == channel.WhatsApp && !sandbox {
		if p, err := contracts.NormalizePhone("+" + strings.TrimPrefix(in.SenderID, "+")); err == nil {
			prof.Phone = p
		}
	}
	c, err := cp.UpsertByChannelIdentity(ctx, tenantID, contracts.Channel(in.Channel), in.SenderID, prof)
	if err != nil {
		s.d.Log.Warn("closer: contact upsert failed", "channel", in.Channel, "err", err)
		return nil
	}
	if sandbox {
		_, _ = cp.TagContact(ctx, tenantID, c.ID, []string{"sandbox"}, nil)
	}
	id := c.ID
	return &id
}

// Ingest stores one inbound webhook item (or a sandbox message) and queues the
// agent turn. Duplicates (same provider message id) are a no-op. Status items
// (delivery / read / failed) update outbound messages; referral-only items
// attribute the conversation.
func (s *service) Ingest(ctx context.Context, tenantID uuid.UUID, in channel.Inbound, sandbox, enqueue bool) (IngestResult, error) {
	switch in.Kind {
	case channel.KindDelivery, channel.KindRead, channel.KindFailed:
		return IngestResult{}, s.applyStatus(ctx, tenantID, in)
	case channel.KindMessage, channel.KindPostback, channel.KindComment, channel.KindReferral:
	default:
		return IngestResult{}, nil
	}
	if in.SenderID == "" {
		return IngestResult{}, nil
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return IngestResult{}, err
	}
	thread := in.SenderID
	account := in.AccountID
	if sandbox {
		account = sandboxAccountFor(ctx)
	}
	// contact lookup happens outside the transaction (crm opens its own); skip it for known threads
	var known *Conversation
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, ok, err := s.st.findConversation(ctx, tx, in.Channel, account, thread, false)
		if ok {
			known = &c
		}
		return err
	}); err != nil {
		return IngestResult{}, err
	}
	var contactID *uuid.UUID
	if known == nil || known.ContactID == nil {
		contactID = s.resolveContact(ctx, tenantID, in, sandbox)
	}
	now := s.now()
	at := in.Timestamp
	if at.IsZero() || at.After(now.Add(time.Minute)) {
		at = now
	}
	// the sandbox a person drives is the one first-party conversation (beta D5): consented when the workspace is opted
	// in now (read before the transaction; an API-driven sandbox is never consented, whatever this says)
	optIn := sandbox && s.trainingOptIn(ctx, tenantID)
	var res IngestResult
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, ok, err := s.st.findConversation(ctx, tx, in.Channel, account, thread, true)
		if err != nil {
			return err
		}
		if !ok {
			source := SourceOrganic
			switch {
			case in.Referral.IsAd():
				source = SourceAd
			case in.Kind == channel.KindComment:
				source = SourceComment
			}
			c = Conversation{ID: ids.New(), ContactID: contactID, Channel: in.Channel, AccountID: account, ExternalThreadID: thread,
				Sandbox: sandbox, CustomerName: truncate(strings.TrimSpace(in.SenderName), 120), Status: StatusOpen,
				Autopilot: cfg.AutopilotDefault, Stage: StageBrowsing, Source: source, CreatedAt: now, trainingOptIn: optIn}
			if err := s.st.insertConversation(ctx, tx, tenantID, c); err != nil {
				return err
			}
			res.Created = true
			if err := s.publish(ctx, tx, tenantID, EvConversationStarted, c.ID.String(), map[string]any{
				"conversation_id": c.ID, "contact_id": c.ContactID, "channel": c.Channel, "source": source,
				"ad_id": refOrNil(in.Referral, "ad"), "campaign_id": refOrNil(in.Referral, "campaign"), "sandbox": sandbox}); err != nil {
				return err
			}
			if !sandbox {
				if err := s.ensureRetention(ctx, tx, tenantID); err != nil {
					return err
				}
			}
		}
		if c.ContactID == nil && contactID != nil {
			c.ContactID = contactID
		}
		if c.CustomerName == "" && in.SenderName != "" {
			c.CustomerName = truncate(strings.TrimSpace(in.SenderName), 120)
		}
		// ad attribution: the first referral (or a new ad later) is stored and published once per ad
		if in.Referral != nil && (c.AdReferral == nil || (in.Referral.AdID != "" && refString(c.AdReferral, "ad_id") != in.Referral.AdID)) {
			c.AdReferral = referralMap(in.Referral, at)
			if in.Referral.IsAd() {
				if c.Source == SourceOrganic {
					c.Source = SourceAd
				}
				if err := s.publish(ctx, tx, tenantID, EvConversationAttributed, c.ID.String(), map[string]any{
					"conversation_id": c.ID, "contact_id": c.ContactID, "channel": c.Channel, "ad_id": in.Referral.AdID,
					"campaign_id": in.Referral.CampaignID, "source": in.Referral.Source, "sandbox": sandbox}); err != nil {
					return err
				}
				if err := s.leadCAPI(ctx, tx, tenantID, cfg, c, in.Referral.AdID); err != nil {
					return err
				}
			}
		}
		if in.Kind == channel.KindReferral { // ad click / m.me link before the customer typed
			res.Conversation = c
			return s.st.updateConversation(ctx, tx, &c)
		}
		body := in.Text
		if body == "" && in.Payload != "" {
			body = in.Payload
		}
		atts := make([]Attachment, 0, len(in.Attachments))
		for _, a := range in.Attachments {
			atts = append(atts, Attachment{Type: a.Type, URL: a.URL, ID: a.ID, MimeType: a.MimeType, Caption: a.Caption})
		}
		var payload map[string]any
		if in.Payload != "" || in.CommentID != "" {
			payload = map[string]any{}
			if in.Payload != "" {
				payload["payload"] = in.Payload
			}
			if in.CommentID != "" {
				payload["comment_id"], payload["post_id"], payload["field"] = in.CommentID, in.PostID, in.Field
			}
		}
		mid := in.MessageID
		if mid == "" {
			mid = "gen:" + ids.New().String()
		}
		m := Message{ID: ids.New(), ConversationID: c.ID, Channel: c.Channel, Direction: DirIn, Sender: SenderCustomer,
			Type: messageType(in), Body: truncate(body, 8000), Attachments: atts, Payload: payload, ProviderMessageID: &mid,
			Provider: strPtr(ifs(sandbox, "sandbox", in.Channel)), Status: MsgReceived, CreatedAt: at, UpdatedAt: at, trainingOptIn: optIn}
		inserted, err := s.st.insertMessage(ctx, tx, tenantID, m, conflictProvider)
		if err != nil {
			return err
		}
		if !inserted {
			res.Duplicate, res.Conversation = true, c
			return nil
		}
		c.LastMessageAt = &at
		if in.Kind != channel.KindComment { // comments do not open the messaging window
			c.LastInboundAt = &at
		}
		c.UnreadCount++
		if c.Status != StatusOpen {
			c.Status, c.ClosedAt, c.Outcome = StatusOpen, nil, nil
		}
		if err := s.st.updateConversation(ctx, tx, &c); err != nil {
			return err
		}
		if !sandbox {
			if err := s.st.touchAccountWebhook(ctx, tx, c.Channel, in.AccountID, now); err != nil {
				return err
			}
		}
		if enqueue {
			if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobAgentTurn, UniqueKey: "closer:turn:" + m.ID.String(),
				Payload: jobs.MustJSON(map[string]any{"conversation_id": c.ID, "message_id": m.ID})}); err != nil {
				return err
			}
			res.TurnQueued = true
		}
		res.Conversation, res.Message = c, &m
		return nil
	})
	if err == nil && res.Message != nil {
		inc(s.m.messages, DirIn, in.Channel, SenderCustomer)
	}
	return res, err
}

func refOrNil(r *channel.Referral, what string) any {
	if r == nil {
		return nil
	}
	v := r.AdID
	if what == "campaign" {
		v = r.CampaignID
	}
	if v == "" {
		return nil
	}
	return v
}

// applyStatus records delivery / read / failed receipts for outbound messages.
func (s *service) applyStatus(ctx context.Context, tenantID uuid.UUID, in channel.Inbound) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		status := map[string]string{channel.KindDelivery: MsgDelivered, channel.KindRead: MsgRead, channel.KindFailed: MsgFailed}[in.Kind]
		if len(in.StatusIDs) > 0 {
			_, err := s.st.advanceStatusByProviderIDs(ctx, tx, in.Channel, in.StatusIDs, status, in.Error)
			return err
		}
		if in.Watermark.IsZero() || in.Kind == channel.KindFailed {
			return nil
		}
		c, ok, err := s.st.findConversation(ctx, tx, in.Channel, in.AccountID, in.SenderID, false)
		if err != nil || !ok {
			return err
		}
		if in.Kind == channel.KindRead {
			_, err = s.st.markReadUntil(ctx, tx, c.ID, in.Watermark)
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE closer.messages SET status = 'delivered' WHERE conversation_id = $1 AND direction = 'out'
			AND status = 'sent' AND created_at <= $2`, c.ID, in.Watermark)
		return err
	})
}

// ensureRetention keeps one retention job per tenant (self-rescheduling daily chain).
func (s *service) ensureRetention(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) error {
	day := s.now().Add(24 * time.Hour).Format("2006-01-02")
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobRetention, UniqueKey: "closer:retention:" + tenantID.String() + ":" + day,
		RunAt: s.now().Add(24 * time.Hour)})
	return err
}
