package live

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Replies run after the business transaction committed (job live.reply), so a slow Graph API call never holds
// stock rows. The private reply goes through closer's Messenger port (Meta Private Replies: one per comment,
// within 7 days; the message lands in the commenter's conversation). The optional public reply under the
// comment needs a capability the Messenger contract does not have yet (publicCommentReplier); without it the
// public reply is recorded as "unsupported".

// publicCommentReplier is an optional capability of the Messenger port provider (requested from closer):
// answer a comment publicly under the post / live video.
type publicCommentReplier interface {
	PublicReplyToComment(ctx context.Context, tenantID uuid.UUID, ch contracts.Channel, commentID string, msg contracts.Message) (contracts.SentMessage, error)
}

// renderedReply is a reply ready to send.
type renderedReply struct {
	Text string
	Link string
}

// renderReply renders the private reply of a processed comment. skip reports a reply that must not be sent
// (nothing to say, or a duplicate whose claim no longer has a link).
func renderReply(cfg Settings, c Comment, claim *Claim, now time.Time) (renderedReply, string) {
	kind := c.ReplyKind
	if kind == "" {
		return renderedReply{}, "no_reply_kind"
	}
	lang := pickLanguage(cfg.ReplyLanguage, c.Parsed)
	tpl := cfg.template(kind, lang)
	if tpl == "" {
		return renderedReply{}, "no_template"
	}
	rc := c.replyCtx
	v := replyVars{Name: firstName(c.AuthorName), Product: rc.Product, Variant: rc.Variant, Code: rc.Code, Options: rc.Options}
	if lang == "bn" && rc.ProductBN != "" {
		v.Product = rc.ProductBN
	}
	if v.Name == "" {
		v.Name = map[string]string{"bn": "প্রিয় গ্রাহক", "en": "there"}[lang]
	}
	if v.Product == "" {
		v.Product = rc.Code
	}
	if rc.PriceMinor > 0 {
		v.Price = formatPrice(rc.PriceMinor, rc.Currency)
	}
	n := rc.Qty
	if n <= 0 {
		n = 1
	}
	v.Qty = strconv.Itoa(n)
	if rc.PriceMinor > 0 {
		v.Total = formatPrice(rc.PriceMinor*int64(n), rc.Currency)
	}
	if rc.Minutes > 0 {
		v.Minutes = strconv.Itoa(rc.Minutes)
	}
	switch kind {
	case ReplyClaimed, ReplyDuplicate:
		if claim == nil || claim.Status != ClaimLocked || claim.CheckoutURL == "" || !claim.ExpiresAt.After(now) {
			if kind == ReplyDuplicate {
				return renderedReply{}, "claim_not_open"
			}
			// claimed but the link is gone (expired or released before the reply ran): say nothing
			return renderedReply{}, "claim_not_open"
		}
		v.Link = claim.CheckoutURL
		v.Expires = formatClock(claim.ExpiresAt)
		if v.Minutes == "" {
			v.Minutes = strconv.Itoa(int(claim.ExpiresAt.Sub(claim.CreatedAt).Round(time.Minute) / time.Minute))
		}
		if kind == ReplyDuplicate {
			v.Qty = claim.Qty.String()
			if claim.UnitPriceMinor > 0 {
				if t, err := money.New(claim.UnitPriceMinor, claim.Currency).MulQty(claim.Qty); err == nil {
					v.Total = formatPrice(t.Minor, claim.Currency)
				}
			}
		}
	case ReplyClaimedNoURL:
		if claim == nil || claim.Status != ClaimLocked {
			return renderedReply{}, "claim_not_open"
		}
	case ReplyPrice:
		if v.Price == "" {
			return renderedReply{}, "no_price"
		}
	}
	text := renderTemplate(tpl, v)
	if strings.TrimSpace(text) == "" {
		return renderedReply{}, "empty"
	}
	return renderedReply{Text: cleanText(text, 1900), Link: v.Link}, ""
}

// renderPublic renders the public reply of a claim comment.
func renderPublic(cfg Settings, c Comment) string {
	lang := pickLanguage(cfg.ReplyLanguage, c.Parsed)
	tpl := cfg.template("public", lang)
	if tpl == "" {
		return ""
	}
	v := replyVars{Name: firstName(c.AuthorName), Product: c.replyCtx.Product, Variant: c.replyCtx.Variant, Code: c.replyCtx.Code}
	if lang == "bn" && c.replyCtx.ProductBN != "" {
		v.Product = c.replyCtx.ProductBN
	}
	if v.Name == "" {
		v.Name = "✓"
	}
	return cleanText(renderTemplate(tpl, v), 600)
}

// permanentSendError reports provider/port errors that retrying will not fix.
func permanentSendError(err error) bool {
	e := apperr.From(err)
	switch e.Kind {
	case apperr.KindInvalid, apperr.KindUnprocessable, apperr.KindNotFound, apperr.KindForbidden, apperr.KindUnauthorized,
		apperr.KindConflict:
		return true
	}
	switch e.Code {
	case "not_configured", "no_channel_identity", "outside_messaging_window", "unsupported":
		return true
	}
	return false
}

// runReply is the live.reply job.
func (s *service) runReply(ctx context.Context, j jobs.Job) error {
	var p struct {
		CommentID uuid.UUID `json:"comment_id"`
	}
	if err := j.Decode(&p); err != nil || p.CommentID == uuid.Nil || j.TenantID == nil {
		return jobs.Permanent(apperr.BadRequest("invalid_payload", "live.reply needs comment_id and a tenant"))
	}
	tenantID := *j.TenantID
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	var c Comment
	var claim *Claim
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if c, err = s.st.getComment(ctx, tx, p.CommentID, false); err != nil {
			return err
		}
		if c.ClaimID != nil {
			cl, err := s.st.getClaim(ctx, tx, *c.ClaimID, false)
			if err != nil {
				return err
			}
			claim = &cl
		}
		return nil
	}); err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if c.ReplyStatus != ReplyPending {
		return nil // answered already (redelivery) or superseded
	}
	msg, skip := renderReply(cfg, c, claim, s.now())
	if skip != "" {
		return s.markReply(ctx, tenantID, c.ID, ReplySkipped, skip, nil, "")
	}
	m, ok := s.messenger()
	if !ok {
		if j.IsLastAttempt() {
			return s.markReply(ctx, tenantID, c.ID, ReplyFailed, "messenger_unavailable", nil, "")
		}
		return jobs.RetryAfter(apperr.Unavailable("messenger_unavailable", "owlKEEPER (messenger) is not available"), time.Minute)
	}
	out := contracts.Message{Text: msg.Text, Link: msg.Link, Purpose: contracts.PurposeTransactional,
		IdempotencyKey: fmt.Sprintf("live.reply:%s:%d", c.ID, c.Rev)}
	var sent contracts.SentMessage
	switch {
	case c.RepliedAt == nil:
		sent, err = m.ReplyToComment(ctx, tenantID, PlatformChannel(c.Platform), c.ExternalCommentID, c.ContactID, out)
	case c.ContactID != nil:
		// Meta allows one private reply per comment: a comment answered before (replayed after a fix) is followed
		// up in the conversation that first reply opened
		sent, err = m.SendToContact(ctx, tenantID, *c.ContactID, PlatformChannel(c.Platform), out)
	default:
		return s.markReply(ctx, tenantID, c.ID, ReplySkipped, "already_replied", nil, "")
	}
	if err != nil {
		code := apperr.From(err).Code
		inc(s.m.replies, c.ReplyKind, ReplyFailed)
		if permanentSendError(err) || j.IsLastAttempt() {
			s.d.Log.Info("live: private reply failed", "tenant_id", tenantID, "comment_id", c.ID, "code", code)
			return s.markReply(ctx, tenantID, c.ID, ReplyFailed, code, nil, "")
		}
		return err
	}
	inc(s.m.replies, c.ReplyKind, ReplySent)
	at := sent.SentAt
	if at.IsZero() {
		at = s.now()
	}
	public := ""
	if c.ReplyKind == ReplyClaimed || c.ReplyKind == ReplyClaimedNoURL {
		public = s.publicReply(ctx, tenantID, cfg, m, c)
	}
	return s.markReply(ctx, tenantID, c.ID, ReplySent, "", &at, public)
}

// publicReply answers the claim publicly when the setting and the flag allow it (best effort, never retried:
// a public "check your inbox" is social proof, not a contract with the customer).
func (s *service) publicReply(ctx context.Context, tenantID uuid.UUID, cfg Settings, m contracts.Messenger, c Comment) string {
	if !cfg.ReplyPublicly || !s.d.Flags.Enabled(ctx, tenantID, FlagPublicReplies) {
		return ""
	}
	pr, ok := m.(publicCommentReplier)
	if !ok {
		return ReplyUnsupported
	}
	text := renderPublic(cfg, c)
	if text == "" {
		return ReplySkipped
	}
	if _, err := pr.PublicReplyToComment(ctx, tenantID, PlatformChannel(c.Platform), c.ExternalCommentID, contracts.Message{
		Text: text, Purpose: contracts.PurposeTransactional, IdempotencyKey: "live.public:" + c.ID.String()}); err != nil {
		inc(s.m.replies, "public", ReplyFailed)
		s.d.Log.Info("live: public reply failed", "tenant_id", tenantID, "comment_id", c.ID, "code", apperr.From(err).Code)
		return ReplyFailed
	}
	inc(s.m.replies, "public", ReplySent)
	return ReplySent
}

// markReply records the reply outcome on the comment.
func (s *service) markReply(ctx context.Context, tenantID, commentID uuid.UUID, status, errCode string, at *time.Time, public string) error {
	var sessionID uuid.UUID
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.getComment(ctx, tx, commentID, true)
		if err != nil {
			return err
		}
		sessionID = c.SessionID
		if c.ReplyStatus != ReplyPending {
			return nil
		}
		c.ReplyStatus, c.ReplyError = status, errCode
		if at != nil {
			c.RepliedAt = at
		}
		if public != "" {
			c.PublicReplyStatus = public
		}
		c.UpdatedAt = s.now()
		return s.st.updateComment(ctx, tx, c)
	})
	if err == nil {
		s.bus.notify(tenantID, sessionID)
	}
	if apperr.IsNotFound(err) {
		return nil
	}
	return err
}
