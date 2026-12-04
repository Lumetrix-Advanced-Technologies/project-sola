package closer

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// messengerPort implements contracts.Messenger for other modules (shield,
// live, play, …): messages are rendered for the channel, Meta window rules
// apply (templates / tags outside 24 h), consent is checked for marketing and
// the message lands in the contact's conversation like any other.
type messengerPort struct{ s *service }

var _ contracts.Messenger = messengerPort{}

// SendToContact implements contracts.Messenger.
func (p messengerPort) SendToContact(ctx context.Context, tenantID, contactID uuid.UUID, ch contracts.Channel, msg contracts.Message) (contracts.SentMessage, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil { // D-064: a killed module refuses mutating port calls
		return contracts.SentMessage{}, err
	}
	return p.s.sendToContact(ctx, tenantID, contactID, ch, msg)
}

// ReplyToComment implements contracts.Messenger (Meta Private Replies).
func (p messengerPort) ReplyToComment(ctx context.Context, tenantID uuid.UUID, ch contracts.Channel, commentID string, contactID *uuid.UUID, msg contracts.Message) (contracts.SentMessage, error) {
	s := p.s
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return contracts.SentMessage{}, err
	}
	commentID = strings.TrimSpace(commentID)
	if commentID == "" || strings.TrimSpace(msg.Text) == "" {
		return contracts.SentMessage{}, apperr.Invalid("invalid reply", apperr.Field("comment_id", "required", "comment_id and text are required"))
	}
	if ch != contracts.ChannelMessenger && ch != contracts.ChannelInstagram {
		return contracts.SentMessage{}, apperr.Unprocessable("unsupported", "private replies exist on messenger and instagram only")
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return contracts.SentMessage{}, err
	}
	// The reply opens a DM with the commenter; until they answer we file it under a comment thread.
	var conv Conversation
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		thread := "comment:" + commentID
		c, ok, err := s.st.findConversation(ctx, tx, string(ch), "comments", thread, true)
		if err != nil {
			return err
		}
		if !ok {
			c = Conversation{ID: ids.New(), ContactID: contactID, Channel: string(ch), AccountID: "comments", ExternalThreadID: thread,
				Status: StatusClosed, Autopilot: false, Stage: StageBrowsing, Source: SourceLiveReply, CreatedAt: s.now()}
			if err := s.st.insertConversation(ctx, tx, tenantID, c); err != nil {
				return err
			}
		}
		conv = c
		return nil
	})
	if err != nil {
		return contracts.SentMessage{}, err
	}
	key := ""
	if msg.IdempotencyKey != "" {
		key = "port:" + msg.IdempotencyKey
	}
	text := strings.TrimSpace(msg.Text)
	if msg.Link != "" && !strings.Contains(text, msg.Link) {
		text += "\n" + msg.Link
	}
	m, err := s.deliver(ctx, tenantID, cfg, outbound{ConvID: conv.ID, Sender: SenderSystem, Type: TypeText, Body: text,
		CommentID: commentID, IdempotencyKey: key, TextProvider: "port", Purpose: contracts.PurposeTransactional})
	return contracts.SentMessage{MessageID: m.ID.String(), ConversationID: conv.ID.String(), Channel: ch, SentAt: m.CreatedAt}, err
}
