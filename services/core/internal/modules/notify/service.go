package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Flags (kill switches per channel; the module kill switch stops everything).
const (
	FlagEmail    = "notify.email_sending"
	FlagSMS      = "notify.sms_sending"
	FlagFeedback = "notify.feedback"
)

// Events.
const (
	EventMessageFailed     = "notify.message.failed"
	EventFeedbackSubmitted = "notify.feedback.submitted"
)

// Jobs.
const (
	JobDeliver         = "notify.deliver"
	JobForwardFeedback = "notify.forward_feedback"
	JobBouncePoll      = "notify.bounce_poll"
	JobSMSPoll         = "notify.sms_poll"
	JobDigest          = "notify.feedback_digest"
	JobMaintenance     = "notify.maintenance"
)

// pausedDelay is how long a message waits while its channel is switched off.
const pausedDelay = 5 * time.Minute

type service struct {
	d      *module.Deps
	st     store
	tr     *transports
	pepper []byte
	// linkKeys sign unsubscribe links: the current OWLETLY_LINK_SECRET's first (signs), then each
	// OWLETLY_LINK_SECRET_PREVIOUS's (verify only), so a link mailed before a rotation keeps working (BUG-1001)
	linkKeys [][]byte

	sent     *prometheus.CounterVec
	feedback *prometheus.CounterVec
	bounces  *prometheus.CounterVec
	tri      *triageState // automatic feedback triage (triage_service.go), set by Init
}

func newService(d *module.Deps, tr *transports) *service {
	var keys [][]byte
	for i, secret := range d.Config.LinkSecrets() {
		if i > 0 && (secret == "" || secret == d.Config.LinkSecret) {
			continue
		}
		k := hmac.New(sha256.New, []byte(secret))
		k.Write([]byte("owletly:notify:unsubscribe"))
		keys = append(keys, k.Sum(nil))
	}
	return &service{d: d, tr: tr, pepper: []byte(d.Config.PIIPepper), linkKeys: keys,
		sent:     d.Metrics.Counter(ModuleID, "messages_total", "Messages by channel and outcome", "channel", "status"),
		feedback: d.Metrics.Counter(ModuleID, "feedback_total", "Feedback reports by severity", "severity"),
		bounces:  d.Metrics.Counter(ModuleID, "bounces_total", "Bounce and complaint reports by kind", "kind"),
	}
}

func (s *service) now() time.Time { return s.d.Clock.Now() }

func decodeDefaults(dst *Settings) error {
	b, _ := json.Marshal(settingsSpec().Defaults)
	return json.Unmarshal(b, dst)
}

// inScope runs fn in the workspace's transaction, or a platform transaction for platform rows (tenantID nil).
func (s *service) inScope(ctx context.Context, tenantID *uuid.UUID, fn func(tx pgx.Tx) error) error {
	if tenantID != nil && *tenantID != uuid.Nil {
		return s.d.DB.InTenantTx(ctx, *tenantID, fn)
	}
	return s.d.DB.InPlatformTx(ctx, fn)
}

func tenantPtr(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

func deref(id *uuid.UUID) uuid.UUID {
	if id == nil {
		return uuid.Nil
	}
	return *id
}

// channelOn reports the channel's kill-switch flag (global, or per workspace).
func (s *service) channelOn(ctx context.Context, tenantID *uuid.UUID, channel string) bool {
	key := FlagEmail
	if channel == ChannelSMS {
		key = FlagSMS
	}
	return s.d.Flags.Enabled(ctx, deref(tenantID), key)
}

// outgoing is one message to create.
type outgoing struct {
	TenantID    *uuid.UUID
	Channel     string
	Template    string
	Data        map[string]string
	Locale      string
	Recipient   string
	UserID      *uuid.UUID
	Workspace   string
	DedupeKey   string
	SourceEvent string
	Member      bool           // a member who is not an owner (the footer says so)
	Prefs       *Preferences   // the member's quiet hours (nil: none)
	TZ          *time.Location // the workspace's time zone (quiet hours)
	Defaults    Settings
}

// prepare validates o, renders it and builds the row (status queued, suppressed or skipped).
func (s *service) prepare(ctx context.Context, tx pgx.Tx, o outgoing, redact bool) (Message, rendered, error) {
	t, ok := templates[o.Template]
	if !ok {
		return Message{}, rendered{}, apperr.Invalid("unknown template", apperr.Field("template", "unknown", o.Template))
	}
	allowed := false
	for _, c := range t.Channels {
		allowed = allowed || c == o.Channel
	}
	if !allowed {
		return Message{}, rendered{}, apperr.Invalid("channel not allowed", apperr.Field("channel", "not_allowed", o.Template+" has no "+o.Channel+" form"))
	}
	rcpt := o.Recipient
	if o.Channel == ChannelEmail {
		rcpt = normEmail(rcpt)
	} else if p, err := normPhone(rcpt); err == nil {
		rcpt = p
	} else {
		rcpt = ""
	}
	if rcpt == "" {
		return Message{}, rendered{}, apperr.Invalid("invalid recipient", apperr.Field("recipient", "invalid", "not a valid "+o.Channel+" recipient"))
	}
	now := s.now()
	m := Message{ID: ids.New(), TenantID: o.TenantID, Channel: o.Channel, Template: t.ID, Category: t.Category,
		Locale: localeFor(o.Locale, ""), Recipient: rcpt, RecipientUserID: o.UserID, Status: StatusQueued,
		DedupeKey: o.DedupeKey, SourceEvent: o.SourceEvent, CreatedAt: now, UpdatedAt: now}
	m.recipientHash = addressHash(s.pepper, o.Channel, rcpt)
	data := make(map[string]string, len(o.Data)+2)
	for k, v := range o.Data {
		data[k] = v
	}
	unsub := ""
	if optOutable(t.Category) && o.UserID != nil && o.TenantID != nil && o.Channel == ChannelEmail {
		unsub = s.unsubscribeURL(*o.TenantID, *o.UserID, t.Category, o.Channel)
	}
	in := renderInput{Locale: m.Locale, Workspace: o.Workspace, UnsubscribeURL: unsub, Member: o.Member}
	full, err := t.render(data, in, false)
	if err != nil {
		return Message{}, rendered{}, apperr.Internal(err)
	}
	stored := full
	if redact || len(t.Secrets) > 0 || len(t.Links) > 0 {
		if stored, err = t.render(data, in, true); err != nil {
			return Message{}, rendered{}, apperr.Internal(err)
		}
	}
	for _, k := range t.Links { // kept apart until the message is sent (a redacted copy is never sent: sendNow)
		if v := data[k]; v != "" && !redact {
			if m.links == nil {
				m.links = map[string]string{}
			}
			m.links[k] = v
		}
	}
	if o.Channel == ChannelEmail {
		m.Subject, m.BodyText, m.BodyHTML = stored.Subject, stored.Text, stored.HTML
	} else {
		m.BodyText = stored.SMS
		_, m.Segments = messaging.Segments(full.SMS)
	}
	switch {
	case !s.channelOn(ctx, o.TenantID, o.Channel):
		m.Status, m.StatusReason = StatusSkipped, "channel_off"
	default:
		if reason, sup, err := s.st.suppressed(ctx, tx, o.Channel, m.recipientHash, now); err != nil {
			return Message{}, rendered{}, err
		} else if sup && blocks(reason, t.Category) {
			m.Status, m.StatusReason = StatusSuppressed, reason
		}
	}
	if m.Status == StatusQueued && o.Prefs != nil && holdForQuiet(t, o.Channel, *o.Prefs) {
		start, end := o.Prefs.QuietHours.Start, o.Prefs.QuietHours.End
		if start == "" || end == "" {
			start, end = o.Defaults.QuietHours.Start, o.Defaults.QuietHours.End
		}
		if until, quiet := clock.QuietUntil(now, o.TZ, start, end); quiet {
			m.NotBefore = &until
		}
	}
	if o.Channel == ChannelEmail && full.Text == "" && full.HTML == "" {
		return Message{}, rendered{}, apperr.Internal(fmt.Errorf("notify: template %s has no email body", t.ID))
	}
	if o.Channel == ChannelSMS && full.SMS == "" {
		return Message{}, rendered{}, apperr.Internal(fmt.Errorf("notify: template %s has no SMS text", t.ID))
	}
	return m, full, nil
}

// blocks reports whether a suppression stops a message: an opt-out (an SMS STOP reply) does not stop the account
// messages a person asks for themselves (a phone code, an invitation); bounces, complaints and operator blocks stop
// everything.
func blocks(reason, category string) bool {
	return !(reason == "unsubscribe" && category == CatAccount)
}

// holdForQuiet reports whether quiet hours apply: never to account messages; SMS always; email only when the
// member asked; urgent alerts break through when the member allows it.
func holdForQuiet(t tmpl, channel string, p Preferences) bool {
	if !p.QuietHours.Enabled || t.Category == CatAccount || t.Category == CatTeam {
		return false
	}
	if t.Urgent && p.UrgentBypass {
		return false
	}
	if channel == ChannelSMS {
		return true
	}
	return p.QuietHours.Email && (t.Category == CatAlerts || t.Category == CatBilling)
}

// enqueue records o and queues its delivery job (one transaction). A duplicate (same dedupe key) returns the
// existing message and created=false.
func (s *service) enqueue(ctx context.Context, o outgoing) (Message, bool, error) {
	if err := s.d.RefuseIfKilled(ctx, deref(o.TenantID)); err != nil {
		return Message{}, false, err
	}
	cfg := s.settings(ctx, deref(o.TenantID))
	o.Defaults = cfg
	var out Message
	var created bool
	err := s.inScope(ctx, o.TenantID, func(tx pgx.Tx) error {
		m, _, err := s.prepare(ctx, tx, o, false)
		if err != nil {
			return err
		}
		if out, created, err = s.st.insertMessage(ctx, tx, m); err != nil || !created {
			return err
		}
		if m.Status != StatusQueued {
			s.sent.WithLabelValues(m.Channel, m.Status).Inc()
			return nil
		}
		return s.schedule(ctx, tx, m, cfg)
	})
	return out, created, err
}

type deliverPayload struct {
	MessageID uuid.UUID `json:"message_id"`
}

// schedule queues (or, from inside the running delivery job, re-queues) the delivery of m at its not_before.
func (s *service) schedule(ctx context.Context, tx pgx.Tx, m Message, cfg Settings) error {
	at := s.now()
	if m.NotBefore != nil && m.NotBefore.After(at) {
		at = *m.NotBefore
	}
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobDeliver, TenantID: m.TenantID, RunAt: at,
		Payload: jobs.MustJSON(deliverPayload{MessageID: m.ID}), UniqueKey: "notify:deliver:" + m.ID.String(),
		MaxAttempts: cfg.MaxAttempts, Coalesce: true})
	return err
}

// --- delivery ----------------------------------------------------------------------------------------------------

func (s *service) runDeliver(ctx context.Context, j jobs.Job) error {
	var p deliverPayload
	if err := j.Decode(&p); err != nil || p.MessageID == uuid.Nil {
		return jobs.Permanent(errors.New("notify: deliver: bad payload"))
	}
	return s.deliver(ctx, j.TenantID, p.MessageID, j.IsLastAttempt())
}

// deliver runs one delivery attempt of a queued message.
func (s *service) deliver(ctx context.Context, tenantID *uuid.UUID, id uuid.UUID, last bool) error {
	cfg := s.settings(ctx, deref(tenantID))
	var m Message
	var send bool
	now := s.now()
	err := s.inScope(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if m, err = s.st.message(ctx, tx, id, true); err != nil {
			if apperr.IsNotFound(err) {
				return nil // purged
			}
			return err
		}
		if final(m.Status) {
			return nil
		}
		if m.NotBefore != nil && m.NotBefore.After(now) {
			return s.schedule(ctx, tx, m, cfg)
		}
		if err := s.d.RefuseIfKilled(ctx, deref(m.TenantID)); err != nil {
			return err // the job queue pauses it without spending an attempt
		}
		if !s.channelOn(ctx, m.TenantID, m.Channel) {
			later := now.Add(pausedDelay)
			m.NotBefore, m.StatusReason = &later, "channel_paused"
			if err := s.st.updateMessage(ctx, tx, m, now); err != nil {
				return err
			}
			return s.schedule(ctx, tx, m, cfg)
		}
		if reason, sup, err := s.st.suppressed(ctx, tx, m.Channel, m.recipientHash, now); err != nil {
			return err
		} else if sup && blocks(reason, m.Category) {
			m.Status, m.StatusReason = StatusSuppressed, reason
			s.sent.WithLabelValues(m.Channel, m.Status).Inc()
			return s.st.updateMessage(ctx, tx, m, now)
		}
		if wait := s.rateWait(ctx, m, cfg); wait > 0 {
			later := now.Add(wait)
			m.NotBefore, m.StatusReason = &later, "rate_limited"
			if err := s.st.updateMessage(ctx, tx, m, now); err != nil {
				return err
			}
			return s.schedule(ctx, tx, m, cfg)
		}
		m.Status, m.StatusReason, m.NotBefore = StatusSending, "", nil
		m.Attempts++
		send = true
		return s.st.updateMessage(ctx, tx, m, now)
	})
	if err != nil || !send {
		return err
	}
	res, sendErr := s.transmit(ctx, m, cfg)
	_, err = s.recordAttempt(ctx, m, res, sendErr, last)
	return err
}

// attemptResult is what a transport reported.
type attemptResult struct {
	provider, ref, status string
	note                  string // the status reason of a message sent whose outcome is not known (messaging.NoteAnswerLost)
	segments              int
	real                  bool
}

// transmit sends a stored message (its body was rendered at enqueue time; it never holds a secret, and its Links
// values are put back only here, in the copy that leaves).
func (s *service) transmit(ctx context.Context, m Message, cfg Settings) (attemptResult, error) {
	m = m.sendable()
	if m.Channel == ChannelEmail {
		e := s.buildEmail(m, cfg)
		res, err := s.tr.mailer.Send(ctx, e)
		if err != nil {
			return attemptResult{provider: s.tr.mailer.Name()}, err
		}
		return attemptResult{provider: res.Transport, ref: res.MessageID, status: StatusSent, real: s.tr.mailer.Real()}, nil
	}
	return s.sendSMS(ctx, m.ID, m.Recipient, m.BodyText, cfg)
}

// sendSMS tries the destination's route in order: a temporary failure or a provider-side refusal (credentials, an
// http 4xx) moves to the next provider; a refusal of the number itself stops.
func (s *service) sendSMS(ctx context.Context, id uuid.UUID, to, text string, cfg Settings) (attemptResult, error) {
	var lastErr error
	for _, p := range s.tr.smsRoute(cfg.SMSRoutes, to) {
		res, err := p.Send(ctx, messaging.SMS{ID: id.String(), To: to, Text: text})
		if err == nil {
			st := StatusSent
			if res.Status == messaging.SMSDelivered {
				st = StatusDelivered
			}
			return attemptResult{provider: p.Name(), ref: res.ProviderRef, status: st, note: res.Note, segments: res.Segments, real: p.Real()}, nil
		}
		lastErr = err
		var pe *messaging.PermanentError
		if errors.As(err, &pe) && !strings.HasPrefix(pe.Code, "http_") {
			return attemptResult{provider: p.Name()}, err
		}
	}
	return attemptResult{}, lastErr
}

// recordAttempt writes an attempt's outcome and returns the message as recorded. A temporary failure returns an error
// so the job retries (backoff); on the last attempt, or after a permanent refusal, the message fails and
// notify.message.failed is published.
func (s *service) recordAttempt(ctx context.Context, m Message, res attemptResult, sendErr error, last bool) (Message, error) {
	now := s.now()
	var retry error
	err := s.inScope(ctx, m.TenantID, func(tx pgx.Tx) error {
		m.Provider = res.provider
		switch {
		case sendErr == nil:
			m.Status, m.ProviderRef, m.Segments, m.StatusReason = res.status, res.ref, max(m.Segments, res.segments), res.note
			if !res.real {
				m.Status = StatusSimulated
			}
			m.SentAt = &now
			if m.Status == StatusDelivered {
				m.DeliveredAt = &now
			}
		case messaging.IsPermanent(sendErr) || last:
			m.Status, m.StatusReason = StatusFailed, clip(sendErr.Error(), 300)
		default:
			m.Status, m.StatusReason = StatusQueued, clip(sendErr.Error(), 300)
			retry = fmt.Errorf("notify: %s delivery attempt %d failed: %w", m.Channel, m.Attempts, sendErr)
		}
		if err := s.st.updateMessage(ctx, tx, m, now); err != nil {
			return err
		}
		if m.Status == StatusFailed {
			ev, err := events.New(deref(m.TenantID), EventMessageFailed, m.ID.String(), map[string]any{
				"message_id": m.ID, "channel": m.Channel, "template": m.Template, "category": m.Category,
				"attempts": m.Attempts, "reason": clip(m.StatusReason, 200)})
			if err != nil {
				return err
			}
			return s.d.Bus.PublishTx(ctx, tx, ev)
		}
		return nil
	})
	if err != nil {
		return m, err
	}
	if retry == nil {
		s.sent.WithLabelValues(m.Channel, m.Status).Inc()
	}
	return m, retry
}

// rateWait returns how long m must wait for the rate limits (0 = go). Account messages skip the per-recipient
// and per-workspace limits (a person must always get their invitation and codes), never the global ones.
func (s *service) rateWait(ctx context.Context, m Message, cfg Settings) time.Duration {
	type lim struct {
		key  string
		rate cache.Rate
	}
	var ls []lim
	if m.Channel == ChannelEmail {
		ls = append(ls, lim{"notify:email:global", cache.Rate{Limit: cfg.Limits.EmailGlobalPerMinute, Per: time.Minute}})
		if m.Category != CatAccount {
			ls = append(ls, lim{"notify:email:rcpt:" + m.recipientHash, cache.Rate{Limit: cfg.Limits.EmailPerRecipientPerHour, Per: time.Hour}})
		}
	} else {
		ls = append(ls, lim{"notify:sms:global", cache.Rate{Limit: cfg.Limits.SMSGlobalPerMinute, Per: time.Minute}})
		if m.Category != CatAccount {
			ls = append(ls, lim{"notify:sms:rcpt:" + m.recipientHash, cache.Rate{Limit: cfg.Limits.SMSPerRecipientPerHour, Per: time.Hour}})
			if m.TenantID != nil && cfg.Limits.SMSPerTenantPerDay > 0 {
				ls = append(ls, lim{"notify:sms:tenant:" + m.TenantID.String(), cache.Rate{Limit: cfg.Limits.SMSPerTenantPerDay, Per: 24 * time.Hour}})
			}
		}
	}
	for _, l := range ls {
		d, err := cache.RateLimit(ctx, s.d.Cache, l.key, l.rate)
		if err != nil {
			s.d.Log.Warn("notify: rate limiter unavailable; sending anyway", "err", err)
			return 0
		}
		if !d.Allowed {
			if d.RetryAfter < time.Second {
				return time.Second
			}
			return d.RetryAfter
		}
	}
	return 0
}

// buildEmail turns a stored message into an Email: envelope sender = the From mailbox (no-reply@; the mail server's
// sender-spoof protection allows core nothing else), or VERP <bounce local>+<id>@domain when a relay's bounce_address
// is set; Message-ID <id>@domain (how a bounce finds its message); one-click unsubscribe for the optional categories.
func (s *service) buildEmail(m Message, cfg Settings) messaging.Email {
	from := mail.Address{Name: cfg.Email.FromName, Address: cfg.Email.FromAddress}
	domain := messaging.DomainOf(cfg.Email.FromAddress)
	envelope := ""
	if b := cfg.Email.BounceAddress; b != "" {
		if i := strings.LastIndexByte(b, '@'); i > 0 {
			envelope = b[:i] + "+" + m.ID.String() + b[i:]
		}
	}
	h := map[string]string{"Auto-Submitted": "auto-generated", "Feedback-ID": m.Template + ":" + m.Category + ":owletly"}
	if optOutable(m.Category) && m.RecipientUserID != nil && m.TenantID != nil {
		u := s.unsubscribeURL(*m.TenantID, *m.RecipientUserID, m.Category, m.Channel)
		h["List-Unsubscribe"] = "<" + u + ">"
		h["List-Unsubscribe-Post"] = "List-Unsubscribe=One-Click"
	}
	return messaging.Email{From: from, To: mail.Address{Address: m.Recipient}, ReplyTo: cfg.Email.ReplyTo, EnvelopeFrom: envelope,
		Subject: m.Subject, Text: m.BodyText, HTML: m.BodyHTML, MessageID: m.ID.String() + "@" + domain, Headers: h, Date: m.CreatedAt}
}

// --- sending now (messages carrying a secret) ------------------------------------------------------------------

// sendNow records and sends o synchronously (invitations, phone codes): the secret exists only in memory and in
// the one message that leaves, the stored copy is redacted, and nothing is retried later from storage. It returns
// whether a real transport accepted it.
func (s *service) sendNow(ctx context.Context, o outgoing, timeout time.Duration) (bool, Message, error) {
	if err := s.d.RefuseIfKilled(ctx, deref(o.TenantID)); err != nil {
		return false, Message{}, err
	}
	cfg := s.settings(ctx, deref(o.TenantID))
	o.Defaults = cfg
	var m Message
	var full rendered
	err := s.inScope(ctx, o.TenantID, func(tx pgx.Tx) error {
		var err error
		if m, full, err = s.prepare(ctx, tx, o, true); err != nil {
			return err
		}
		m.NotBefore = nil
		if m.Status == StatusQueued {
			m.Status, m.Attempts = StatusSending, 1
		}
		var created bool
		if m, created, err = s.st.insertMessage(ctx, tx, m); err == nil && !created {
			return apperr.Conflict("duplicate", "this message was already sent")
		}
		return err
	})
	if err != nil {
		return false, Message{}, err
	}
	if m.Status != StatusSending {
		s.sent.WithLabelValues(m.Channel, m.Status).Inc()
		return false, m, nil
	}
	sctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var res attemptResult
	var sendErr error
	if m.Channel == ChannelEmail {
		e := s.buildEmail(m, cfg)
		e.Subject, e.Text, e.HTML = full.Subject, full.Text, full.HTML
		var r messaging.SendResult
		if r, sendErr = s.tr.mailer.Send(sctx, e); sendErr == nil {
			res = attemptResult{provider: r.Transport, ref: r.MessageID, status: StatusSent, real: s.tr.mailer.Real()}
		} else {
			res.provider = s.tr.mailer.Name()
		}
	} else {
		res, sendErr = s.sendSMS(sctx, m.ID, m.Recipient, full.SMS, cfg)
	}
	// the answer carries the outcome as recorded (status, provider), not the message as it was before the attempt
	if m, err = s.recordAttempt(context.WithoutCancel(ctx), m, res, sendErr, true); err != nil {
		return false, m, err
	}
	if sendErr != nil {
		return false, m, sendErr
	}
	return res.real, m, nil
}

// --- unsubscribe tokens ----------------------------------------------------------------------------------------

// unsubscribeURL is the signed one-click link for (workspace, member, category, channel), valid 180 days.
func (s *service) unsubscribeURL(tenantID, userID uuid.UUID, category, channel string) string {
	exp := s.now().Add(180 * 24 * time.Hour).Unix()
	payload := strings.Join([]string{"v1", tenantID.String(), userID.String(), category, channel, strconv.FormatInt(exp, 10)}, ".")
	m := hmac.New(sha256.New, s.linkKeys[0])
	m.Write([]byte(payload))
	tok := base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:20])
	return strings.TrimRight(s.d.Config.APIBaseURL(), "/") + "/public/v1/notify/unsubscribe?t=" + tok
}

type unsubscribe struct {
	TenantID, UserID  uuid.UUID
	Category, Channel string
}

func (s *service) parseUnsubscribe(tok string) (unsubscribe, error) {
	bad := apperr.BadRequest("invalid_link", "this link is invalid or has expired")
	p, sig, ok := strings.Cut(tok, ".")
	if !ok {
		return unsubscribe{}, bad
	}
	payload, err1 := base64.RawURLEncoding.Strict().DecodeString(p)
	got, err2 := base64.RawURLEncoding.Strict().DecodeString(sig)
	if err1 != nil || err2 != nil {
		return unsubscribe{}, bad
	}
	signed := false
	for _, k := range s.linkKeys { // the current secret first, then the previous ones
		m := hmac.New(sha256.New, k)
		m.Write(payload)
		if hmac.Equal(m.Sum(nil)[:20], got) {
			signed = true
			break
		}
	}
	if !signed {
		return unsubscribe{}, bad
	}
	f := strings.Split(string(payload), ".")
	if len(f) != 6 || f[0] != "v1" {
		return unsubscribe{}, bad
	}
	exp, err := strconv.ParseInt(f[5], 10, 64)
	if err != nil || s.now().Unix() > exp {
		return unsubscribe{}, bad
	}
	tid, err1 := uuid.Parse(f[1])
	uid, err2 := uuid.Parse(f[2])
	if err1 != nil || err2 != nil || !optOutable(f[3]) {
		return unsubscribe{}, bad
	}
	return unsubscribe{TenantID: tid, UserID: uid, Category: f[3], Channel: f[4]}, nil
}
