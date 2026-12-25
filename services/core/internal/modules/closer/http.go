package closer

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

func (m *Module) routes(r chi.Router) {
	read := httpx.Require(PermRead)
	manage := httpx.Require(PermConversationManage)
	bcast := httpx.Require(PermBroadcastManage)
	settings := httpx.Require(PermSettingsManage)

	r.With(read).Get("/meta", httpx.H(m.meta))
	r.With(read).Get("/overview", httpx.H(m.overview))

	r.With(read).Get("/conversations", httpx.H(m.listConversations))
	r.With(read).Get("/conversations/{id}", httpx.H(m.getConversation))
	r.With(read).Get("/conversations/{id}/messages", httpx.H(m.listMessages))
	r.With(manage).Post("/conversations/{id}/messages", httpx.H(m.sendMessage))
	r.With(manage).Post("/conversations/{id}/read", httpx.H(m.markRead))
	r.With(manage).Post("/conversations/{id}/assign", httpx.H(m.assign))
	r.With(manage).Post("/conversations/{id}/autopilot", httpx.H(m.autopilot))
	r.With(manage).Post("/conversations/{id}/takeover", httpx.H(m.takeover))
	r.With(manage).Post("/conversations/{id}/status", httpx.H(m.setStatus))
	r.With(manage).Post("/conversations/{id}/close", httpx.H(m.closeConversation))
	r.With(manage).Post("/conversations/{id}/reopen", httpx.H(m.reopen))
	r.With(read).Get("/messages/{id}/attachments/{n}", httpx.H(m.messageAttachment)) // a photo the console cannot load itself (BUG-1044)

	r.With(read).Get("/quick-replies", httpx.H(m.listQuickReplies))
	r.With(manage).Post("/quick-replies", httpx.H(m.createQuickReply))
	r.With(manage).Patch("/quick-replies/{id}", httpx.H(m.updateQuickReply))
	r.With(manage).Delete("/quick-replies/{id}", httpx.H(m.deleteQuickReply))

	r.With(read).Get("/broadcasts", httpx.H(m.listBroadcasts))
	r.With(bcast).Post("/broadcasts", httpx.H(m.createBroadcast))
	r.With(read).Post("/broadcasts/audience-preview", httpx.H(m.previewAudience)) // a read: counts the audience, writes nothing
	r.With(read).Get("/broadcasts/{id}", httpx.H(m.getBroadcast))
	r.With(bcast).Patch("/broadcasts/{id}", httpx.H(m.updateBroadcast))
	r.With(bcast).Delete("/broadcasts/{id}", httpx.H(m.deleteBroadcast))
	r.With(bcast).Post("/broadcasts/{id}/send", httpx.H(m.sendBroadcast))
	r.With(bcast).Post("/broadcasts/{id}/cancel", httpx.H(m.cancelBroadcast))
	r.With(read).Get("/broadcasts/{id}/recipients", httpx.H(m.listRecipients))

	r.With(read).Get("/channel-accounts", httpx.H(m.listAccounts))
	r.With(settings).Post("/channel-accounts", httpx.H(m.connectAccount))
	r.With(settings).Delete("/channel-accounts/{id}", httpx.H(m.disconnectAccount))

	// the owner's training-data opt-in (beta D5; owner-only inside, audited)
	r.With(read).Get("/training-consent", httpx.H(m.getTrainingConsent))
	r.Put("/training-consent", httpx.H(m.putTrainingConsent))

	r.With(manage).Post("/sandbox/messages", httpx.H(m.sandboxMessage))
	r.With(manage).Post("/sandbox/reset", httpx.H(m.sandboxReset))
}

type cursorPos struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

func pageCursor(r *http.Request) (int, *time.Time, uuid.UUID, error) {
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return 0, nil, uuid.Nil, err
	}
	var c cursorPos
	has, err := httpx.DecodeCursor(cursor, &c)
	if err != nil || !has {
		return limit, nil, uuid.Nil, err
	}
	return limit, &c.At, c.ID, nil
}

func userIDPtr(r *http.Request) *uuid.UUID {
	p, ok := httpx.PrincipalFrom(r.Context())
	if !ok || p.UserID == uuid.Nil {
		return nil
	}
	id := p.UserID
	return &id
}

func (m *Module) meta(w http.ResponseWriter, r *http.Request) error {
	return httpx.OK(w, map[string]any{
		"channels": messagingChannels, "stages": Stages, "statuses": []string{StatusOpen, StatusPending, StatusClosed},
		"intents": []string{brain.IntentGreeting, brain.IntentProductInquiry, brain.IntentPriceInquiry, brain.IntentAvailability,
			brain.IntentOrderIntent, brain.IntentProvidePhone, brain.IntentProvideAddress, brain.IntentConfirmOrder, brain.IntentCancelOrder,
			brain.IntentOrderStatus, brain.IntentComplaint, brain.IntentHumanHandoff, brain.IntentSmalltalk, brain.IntentUnknown},
		"handoff_reasons": []string{HandoffLowConfidence, HandoffCustomerRequest, HandoffComplaint, HandoffPolicy, HandoffManual},
		"outcomes":        []string{"ordered", "abandoned", "resolved", "handed_off"},
		"audience_kinds":  []string{AudiencePastBuyers, AudienceContacts, AudienceConversations, AudienceSegment},
		"webhooks":        map[string]string{"meta": "/hooks/closer/meta", "whatsapp": "/hooks/closer/whatsapp"},
	})
}

func (m *Module) overview(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	o, err := m.svc.Overview(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, o)
}

// ---------------------------------------------------------------------------------------------
// conversations
// ---------------------------------------------------------------------------------------------

func (m *Module) listConversations(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, at, after, err := pageCursor(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := ConversationFilter{Status: q.Get("status"), Stage: q.Get("stage"), Channel: q.Get("channel"), Search: q.Get("q"), AfterAt: at, AfterID: after}
	if f.Search == "" {
		f.Search = q.Get("search")
	}
	if f.Status != "" && f.Status != StatusOpen && f.Status != StatusPending && f.Status != StatusClosed {
		return apperr.Invalid("invalid filter", apperr.Field("status", "invalid", "open, pending or closed"))
	}
	if f.Stage != "" && !ValidStage(f.Stage) {
		return apperr.Invalid("invalid filter", apperr.Field("stage", "invalid", "unknown stage"))
	}
	if f.Channel != "" && !ValidChannel(f.Channel) {
		return apperr.Invalid("invalid filter", apperr.Field("channel", "invalid", "messenger, instagram or whatsapp"))
	}
	switch a := q.Get("assignee"); a {
	case "":
	case "me":
		f.AssigneeID = userIDPtr(r)
		if f.AssigneeID == nil {
			return apperr.Invalid("invalid filter", apperr.Field("assignee", "invalid", "assignee=me needs a user credential"))
		}
	case "none", "unassigned":
		f.Unassigned = true
	default:
		id, err := uuid.Parse(a)
		if err != nil {
			return apperr.Invalid("invalid filter", apperr.Field("assignee", "invalid", "a user id, me or none"))
		}
		f.AssigneeID = &id
	}
	if f.UnreadOnly, err = httpx.QueryBool(r, "unread", false); err != nil {
		return err
	}
	if f.ContactID, err = httpx.QueryUUID(r, "contact_id"); err != nil {
		return err
	}
	if q.Has("sandbox") {
		sb, err := httpx.QueryBool(r, "sandbox", false)
		if err != nil {
			return err
		}
		f.Sandbox = &sb
	}
	rows, err := m.svc.ListConversations(r.Context(), tid, f, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(c Conversation) any {
		at := c.CreatedAt
		if c.LastMessageAt != nil {
			at = *c.LastMessageAt
		}
		return cursorPos{At: at, ID: c.ID}
	}))
}

func (m *Module) convParams(r *http.Request) (uuid.UUID, uuid.UUID, error) {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	id, err := httpx.URLParamUUID(r, "id")
	return tid, id, err
}

func (m *Module) getConversation(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	c, err := m.svc.GetConversation(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) listMessages(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	limit, at, after, err := pageCursor(r)
	if err != nil {
		return err
	}
	rows, err := m.svc.ListMessages(r.Context(), tid, id, at, after, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(x Message) any { return cursorPos{At: x.CreatedAt, ID: x.ID} }))
}

// messageAttachment serves a message's photo from the channel provider (media.go, BUG-1044): the bytes with their
// sniffed image type, cacheable by this browser only, never sniffed or run as a document.
func (m *Module) messageAttachment(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	n, err := strconv.Atoi(chi.URLParam(r, "n"))
	if err != nil || n < 0 {
		return apperr.NotFound("attachment", chi.URLParam(r, "n"))
	}
	media, err := m.svc.AttachmentImage(r.Context(), tid, id, n)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", media.ContentType)
	h.Set("Content-Length", strconv.Itoa(len(media.Data)))
	h.Set("Cache-Control", "private, max-age=300")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Content-Disposition", "inline")
	w.WriteHeader(http.StatusOK)
	_, err = w.Write(media.Data)
	return err
}

func (m *Module) sendMessage(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	var in SendInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.IdempotencyKey == "" {
		in.IdempotencyKey = r.Header.Get("Idempotency-Key")
	}
	msg, err := m.svc.SendHuman(r.Context(), tid, id, userIDPtr(r), in)
	if err != nil {
		if contracts.IsTokensExhausted(err) { // action tokens (usage.go): 422, the paused template stays failed in the thread
			return err
		}
		if msg.ID != uuid.Nil && msg.Status == MsgFailed { // stored but the provider refused: report the failed message
			return httpx.JSON(w, http.StatusBadGateway, map[string]any{"message": msg, "error": apperr.From(err).Message,
				"code": apperr.From(err).Code})
		}
		return err
	}
	return httpx.Created(w, msg)
}

func (m *Module) markRead(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	c, err := m.svc.MarkRead(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) assign(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	var in struct {
		UserID *uuid.UUID `json:"user_id"`
		Me     bool       `json:"me"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.Me {
		in.UserID = userIDPtr(r)
	}
	c, err := m.svc.Assign(r.Context(), tid, id, in.UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) autopilot(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.Enabled == nil {
		return apperr.Invalid("invalid request", apperr.Field("enabled", "required", "enabled is required"))
	}
	c, err := m.svc.SetAutopilot(r.Context(), tid, id, *in.Enabled)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) takeover(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	c, err := m.svc.TakeOver(r.Context(), tid, id, userIDPtr(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) setStatus(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	var in struct {
		Status string `json:"status"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	c, err := m.svc.SetStatus(r.Context(), tid, id, in.Status)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) closeConversation(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	var in struct {
		Outcome string `json:"outcome"`
	}
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	c, err := m.svc.Close(r.Context(), tid, id, in.Outcome)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) reopen(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	c, err := m.svc.Reopen(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

// ---------------------------------------------------------------------------------------------
// quick replies
// ---------------------------------------------------------------------------------------------

func (m *Module) listQuickReplies(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	out, err := m.svc.ListQuickReplies(r.Context(), tid, r.URL.Query().Get("q"))
	if err != nil {
		return err
	}
	if out == nil {
		out = []QuickReply{}
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) createQuickReply(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in QuickReplyInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	q, err := m.svc.CreateQuickReply(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, q)
}

func (m *Module) updateQuickReply(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	var in QuickReplyInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	q, err := m.svc.UpdateQuickReply(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, q)
}

func (m *Module) deleteQuickReply(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	if err := m.svc.DeleteQuickReply(r.Context(), tid, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// ---------------------------------------------------------------------------------------------
// broadcasts
// ---------------------------------------------------------------------------------------------

func (m *Module) listBroadcasts(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, at, after, err := pageCursor(r)
	if err != nil {
		return err
	}
	rows, err := m.svc.ListBroadcasts(r.Context(), tid, r.URL.Query().Get("status"), at, after, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(b Broadcast) any { return cursorPos{At: b.CreatedAt, ID: b.ID} }))
}

func (m *Module) createBroadcast(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in BroadcastInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	b, err := m.svc.CreateBroadcast(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, b)
}

func (m *Module) previewAudience(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var a Audience
	if err := httpx.Decode(r, &a); err != nil {
		return err
	}
	ids, err := m.svc.ResolveAudience(r.Context(), tid, a)
	if err != nil {
		return err
	}
	sample := ids
	if len(sample) > 20 {
		sample = sample[:20]
	}
	if sample == nil {
		sample = []uuid.UUID{}
	}
	return httpx.OK(w, map[string]any{"count": len(ids), "sample_contact_ids": sample, "capped": len(ids) >= maxAudience})
}

func (m *Module) getBroadcast(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	b, err := m.svc.GetBroadcast(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, b)
}

func (m *Module) updateBroadcast(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	var in BroadcastInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	b, err := m.svc.UpdateBroadcast(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, b)
}

func (m *Module) deleteBroadcast(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	if err := m.svc.DeleteBroadcast(r.Context(), tid, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) sendBroadcast(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	var in struct {
		ScheduledAt *time.Time `json:"scheduled_at"`
	}
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	b, err := m.svc.SendBroadcast(r.Context(), tid, id, in.ScheduledAt)
	if err != nil {
		return err
	}
	return httpx.JSON(w, http.StatusAccepted, b)
}

func (m *Module) cancelBroadcast(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	b, err := m.svc.CancelBroadcast(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, b)
}

func (m *Module) listRecipients(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	limit, at, after, err := pageCursor(r)
	if err != nil {
		return err
	}
	rows, err := m.svc.ListRecipients(r.Context(), tid, id, r.URL.Query().Get("status"), at, after, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(x Recipient) any { return cursorPos{At: x.CreatedAt, ID: x.ID} }))
}

// ---------------------------------------------------------------------------------------------
// channel accounts
// ---------------------------------------------------------------------------------------------

func (m *Module) listAccounts(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	out, err := m.svc.ListAccounts(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) connectAccount(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in ConnectInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	a, err := m.svc.ConnectAccount(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, a)
}

func (m *Module) disconnectAccount(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := m.convParams(r)
	if err != nil {
		return err
	}
	a, err := m.svc.DisconnectAccount(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, a)
}

// ---------------------------------------------------------------------------------------------
// sandbox ("Try the agent")
// ---------------------------------------------------------------------------------------------

// SandboxInput is a synthetic inbound message.
type SandboxInput struct {
	Channel        string `json:"channel"`
	ExternalUserID string `json:"external_user_id"`
	Name           string `json:"name"`
	Text           string `json:"text"`
	Payload        string `json:"payload"`
	Referral       *struct {
		AdID       string `json:"ad_id"`
		CampaignID string `json:"campaign_id"`
		Source     string `json:"source"`
		Ref        string `json:"ref"`
		Headline   string `json:"headline"`
	} `json:"referral"`
	Attachments []struct {
		Type string `json:"type"`
		URL  string `json:"url"`
	} `json:"attachments"`
}

func (in SandboxInput) validate() error {
	var fes []apperr.FieldError
	if !ValidChannel(in.Channel) {
		fes = append(fes, apperr.Field("channel", "invalid", "messenger, instagram or whatsapp"))
	}
	if id := strings.TrimSpace(in.ExternalUserID); id == "" || len(id) > 64 {
		fes = append(fes, apperr.Field("external_user_id", "invalid", "1–64 characters"))
	}
	if strings.TrimSpace(in.Text) == "" && in.Payload == "" && len(in.Attachments) == 0 {
		fes = append(fes, apperr.Field("text", "required", "text, payload or an attachment is required"))
	}
	if len([]rune(in.Text)) > 4000 {
		fes = append(fes, apperr.Field("text", "too_long", "at most 4000 characters"))
	}
	if len([]rune(in.Name)) > 120 {
		fes = append(fes, apperr.Field("name", "too_long", "at most 120 characters"))
	}
	for _, a := range in.Attachments {
		switch a.Type {
		case "image", "audio", "video", "file", "sticker":
		default:
			fes = append(fes, apperr.Field("attachments", "invalid", "type must be image, audio, video, file or sticker"))
		}
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid sandbox message", fes...)
	}
	return nil
}

func (m *Module) sandboxMessage(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in SandboxInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if err := in.validate(); err != nil {
		return err
	}
	res, err := m.svc.Sandbox(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

// Sandbox injects a synthetic inbound exactly like a webhook (simulator channel) and runs the turn synchronously.
func (s *service) Sandbox(ctx context.Context, tid uuid.UUID, in SandboxInput) (TurnResult, error) {
	inb := channel.Inbound{Kind: channel.KindMessage, Channel: in.Channel, AccountID: sandboxAccount,
		SenderID: strings.TrimSpace(in.ExternalUserID), SenderName: strings.TrimSpace(in.Name), MessageID: "sandbox:" + ids.New().String(),
		Text: strings.TrimSpace(in.Text), Payload: in.Payload, Timestamp: s.now()}
	if in.Payload != "" {
		inb.Kind = channel.KindPostback
	}
	if in.Referral != nil {
		inb.Referral = &channel.Referral{AdID: in.Referral.AdID, CampaignID: in.Referral.CampaignID, Source: firstNonEmpty(in.Referral.Source, "ADS"),
			Ref: in.Referral.Ref, Headline: in.Referral.Headline}
	}
	for _, a := range in.Attachments {
		inb.Attachments = append(inb.Attachments, channel.Attachment{Type: a.Type, URL: a.URL, ID: "sandbox-media"})
	}
	ing, err := s.Ingest(ctx, tid, inb, true, false)
	if err != nil {
		return TurnResult{}, err
	}
	if ing.Message == nil {
		return TurnResult{Conversation: ing.Conversation, Replies: []Message{}, Skipped: "duplicate"}, nil
	}
	var res TurnResult
	for attempt := 0; attempt < 40; attempt++ {
		res, err = s.RunTurn(ctx, tid, ing.Conversation.ID, ing.Message.ID, false)
		if !errors.Is(err, errBusy) {
			break
		}
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return res, err
}

func (m *Module) sandboxReset(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in struct {
		Channel        string `json:"channel"`
		ExternalUserID string `json:"external_user_id"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	cfg, err := m.svc.settings(r.Context(), tid)
	if err != nil {
		return err
	}
	var out Conversation
	err = m.deps.DB.InTenantTx(r.Context(), tid, func(tx pgx.Tx) error {
		c, ok, err := m.svc.st.findConversation(r.Context(), tx, in.Channel, sandboxAccountFor(r.Context()), strings.TrimSpace(in.ExternalUserID), true)
		if err != nil {
			return err
		}
		if !ok {
			return apperr.NotFound("conversation", in.ExternalUserID)
		}
		c.Context, c.Stage, c.Autopilot, c.Status = ConvContext{}, StageBrowsing, cfg.AutopilotDefault, StatusOpen
		c.HandoffReason, c.HandedOffAt, c.Outcome, c.OrderID, c.ClosedAt, c.UnreadCount = nil, nil, nil, nil, nil, 0
		if err := m.svc.st.updateConversation(r.Context(), tx, &c); err != nil {
			return err
		}
		out = c
		return nil
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}
