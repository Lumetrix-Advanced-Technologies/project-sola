// Owned by module closer. Consumers must not edit; request changes from the owner.

package channel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// Sent is a message recorded by the simulator.
type Sent struct {
	OutboundMessage
	MessageID string `json:"message_id"`
	CommentID string `json:"comment_id,omitempty"` // set for PrivateReply
}

// Simulator is a deterministic, thread-safe, inspectable Meta channel. It
// parses real Meta-format webhooks (ParseMetaWebhook), records every Send /
// PrivateReply, and builds signed Meta-format webhooks for tests
// (InboundWebhook). Sending to a recipient id ending in "0000" fails with
// "recipient_unreachable" (24h-window / blocked user simulation).
//
// Message ids are "sim.<channel>.mid.<instance>.<seq>": the per-process
// instance nonce keeps ids unique across restarts (a dev server that
// restarts must not reuse provider ids stored in closer.messages).
type Simulator struct {
	name     string
	clk      clock.Clock
	instance string

	mu       sync.Mutex
	seq      int
	sent     []Sent
	failures map[string]error
	media    map[string]Media
}

// SimulatedAudio is what FetchMedia returns for media nobody registered.
var SimulatedAudio = []byte("OWLETLY-SIMULATED-AUDIO")

// NewSimulator builds a simulator; cfg.Name selects messenger|instagram|whatsapp (default messenger).
func NewSimulator(cfg ikit.Config) *Simulator {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	name := cfg.Name
	if name == "" || name == ikit.SimulatorName {
		name = Messenger
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return &Simulator{name: name, clk: clk, instance: hex.EncodeToString(b), failures: map[string]error{}, media: map[string]Media{}}
}

// SetMedia registers the content FetchMedia returns for an attachment id or URL.
func (s *Simulator) SetMedia(key string, m Media) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.media[key] = m
}

// FetchMedia implements MediaFetcher: registered content, else SimulatedAudio.
// FailWith("fetch_media", err) makes it fail.
func (s *Simulator) FetchMedia(_ context.Context, a Attachment) (Media, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failures["fetch_media"]; err != nil {
		return Media{}, err
	}
	for _, k := range []string{a.ID, a.URL} {
		if m, ok := s.media[k]; ok && k != "" {
			return m, nil
		}
	}
	ct := a.MimeType
	if ct == "" {
		ct = "audio/ogg"
	}
	return Media{Data: append([]byte(nil), SimulatedAudio...), ContentType: ct}, nil
}

// Check implements Checker (always healthy unless FailWith("check", err)).
func (s *Simulator) Check(context.Context) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failures["check"]; err != nil {
		return nil, err
	}
	return map[string]any{"adapter": "simulator", "channel": s.name}, nil
}

// Name implements Provider.
func (s *Simulator) Name() string { return s.name }

// FailWith makes op ("send", "private_reply") fail until cleared with nil.
func (s *Simulator) FailWith(op string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.failures, op)
		return
	}
	s.failures[op] = err
}

// Sent returns every recorded outbound message in order.
func (s *Simulator) Sent() []Sent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Sent(nil), s.sent...)
}

// Reset clears recorded messages.
func (s *Simulator) Reset() {
	s.mu.Lock()
	s.sent = nil
	s.mu.Unlock()
}

// VerifySignature implements Provider.
func (s *Simulator) VerifySignature(body []byte, h http.Header, appSecret string) error {
	return VerifyMetaSignature(body, h, appSecret)
}

// ParseWebhook implements Provider.
func (s *Simulator) ParseWebhook(body []byte) ([]Inbound, error) { return ParseMetaWebhook(body) }

func (s *Simulator) record(op, commentID string, msg OutboundMessage) (SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failures[op]; err != nil {
		return SendResult{}, err
	}
	if msg.RecipientID == "" && commentID == "" {
		return SendResult{}, apperr.Invalid("invalid message", apperr.Field("recipient_id", "required", "recipient_id is required"))
	}
	if msg.Text == "" && len(msg.Attachments) == 0 && msg.TemplateName == "" {
		return SendResult{}, apperr.Invalid("invalid message", apperr.Field("text", "required", "text, attachments or template required"))
	}
	if strings.HasSuffix(msg.RecipientID, "0000") {
		return SendResult{}, apperr.Unprocessable("recipient_unreachable", "simulated: recipient cannot be messaged")
	}
	s.seq++
	id := fmt.Sprintf("sim.%s.mid.%s.%06d", s.name, s.instance, s.seq)
	s.sent = append(s.sent, Sent{OutboundMessage: msg, MessageID: id, CommentID: commentID})
	return SendResult{MessageID: id, RecipientID: msg.RecipientID, SentAt: s.clk.Now()}, nil
}

// Send implements Provider.
func (s *Simulator) Send(ctx context.Context, msg OutboundMessage) (SendResult, error) {
	return s.record("send", "", msg)
}

// PrivateReply implements Provider.
func (s *Simulator) PrivateReply(ctx context.Context, commentID string, msg OutboundMessage) (SendResult, error) {
	if commentID == "" {
		return SendResult{}, apperr.Invalid("invalid reply", apperr.Field("comment_id", "required", "comment_id is required"))
	}
	if s.name == WhatsApp {
		return SendResult{}, apperr.Unprocessable("unsupported", "whatsapp has no comments")
	}
	return s.record("private_reply", commentID, msg)
}

// InboundWebhook renders in as a Meta-format webhook body for this channel,
// signed with appSecret (X-Hub-Signature-256), ready to POST to /hooks/closer/...
func (s *Simulator) InboundWebhook(in Inbound, appSecret string) ([]byte, http.Header) {
	ts := in.Timestamp
	if ts.IsZero() {
		ts = s.clk.Now()
	}
	var doc map[string]any
	switch {
	case s.name == WhatsApp:
		msg := map[string]any{"from": in.SenderID, "id": in.MessageID, "timestamp": fmt.Sprint(ts.Unix()),
			"type": "text", "text": map[string]any{"body": in.Text}}
		if len(in.Attachments) > 0 {
			a := in.Attachments[0]
			typ := a.Type
			if typ == "file" {
				typ = "document"
			}
			delete(msg, "text")
			msg["type"] = typ
			msg[typ] = map[string]any{"id": a.ID, "mime_type": a.MimeType, "caption": a.Caption, "voice": a.Voice}
		}
		if in.Payload != "" {
			delete(msg, "text")
			msg["type"] = "interactive"
			msg["interactive"] = map[string]any{"type": "button_reply", "button_reply": map[string]any{"id": in.Payload, "title": in.Text}}
		}
		if r := in.Referral; r != nil {
			st, sid := "ad", r.AdID
			if sid == "" {
				st, sid = "post", r.PostID
			}
			msg["referral"] = map[string]any{"source_url": r.SourceURL, "source_id": sid, "source_type": st,
				"headline": r.Headline, "ctwa_clid": r.CtwaClid}
		}
		doc = map[string]any{"object": "whatsapp_business_account", "entry": []any{map[string]any{
			"id": in.AccountID, "changes": []any{map[string]any{"field": "messages", "value": map[string]any{
				"messaging_product": "whatsapp",
				"metadata":          map[string]any{"phone_number_id": in.AccountID},
				"contacts":          []any{map[string]any{"wa_id": in.SenderID, "profile": map[string]any{"name": in.SenderName}}},
				"messages":          []any{msg},
			}}}}}}
	case in.Kind == KindComment && s.name == Instagram:
		doc = map[string]any{"object": "instagram", "entry": []any{map[string]any{"id": in.AccountID, "time": ts.UnixMilli(),
			"changes": []any{map[string]any{"field": "comments", "value": map[string]any{
				"id": in.CommentID, "text": in.Text, "from": map[string]any{"id": in.SenderID, "username": in.SenderName},
				"media": map[string]any{"id": in.PostID}}}}}}}
	case in.Kind == KindComment:
		doc = map[string]any{"object": "page", "entry": []any{map[string]any{"id": in.AccountID, "time": ts.UnixMilli(),
			"changes": []any{map[string]any{"field": "feed", "value": map[string]any{
				"item": "comment", "verb": "add", "comment_id": in.CommentID, "post_id": in.PostID, "message": in.Text,
				"from": map[string]any{"id": in.SenderID, "name": in.SenderName}, "created_time": ts.Unix()}}}}}}
	default:
		obj := "page"
		if s.name == Instagram {
			obj = "instagram"
		}
		msg := map[string]any{"mid": in.MessageID, "text": in.Text}
		if in.Payload != "" {
			msg["quick_reply"] = map[string]any{"payload": in.Payload}
		}
		if len(in.Attachments) > 0 {
			var atts []any
			for _, a := range in.Attachments {
				atts = append(atts, map[string]any{"type": a.Type, "payload": map[string]any{"url": a.URL}})
			}
			msg["attachments"] = atts
		}
		if r := in.Referral; r != nil {
			msg["referral"] = map[string]any{"ref": r.Ref, "source": firstNonEmpty(r.Source, "ADS"), "type": firstNonEmpty(r.Type, "OPEN_THREAD"),
				"ad_id": r.AdID}
		}
		doc = map[string]any{"object": obj, "entry": []any{map[string]any{"id": in.AccountID, "time": ts.UnixMilli(),
			"messaging": []any{map[string]any{"sender": map[string]any{"id": in.SenderID}, "recipient": map[string]any{"id": in.AccountID},
				"timestamp": ts.UnixMilli(), "message": msg}}}}}
	}
	body, _ := json.Marshal(doc)
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	if appSecret != "" {
		h.Set(MetaSignatureHeader, SignMeta(body, appSecret))
	}
	return body, h
}

// AsSimulator returns p as *Simulator (tests).
func AsSimulator(p Provider) (*Simulator, error) {
	s, ok := p.(*Simulator)
	if !ok {
		return nil, errors.New("channel: provider is not a simulator")
	}
	return s, nil
}
