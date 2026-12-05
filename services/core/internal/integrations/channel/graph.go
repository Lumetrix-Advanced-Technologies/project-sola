// Owned by module closer. Consumers must not edit; request changes from the owner.

package channel

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// Live adapters for the official Meta APIs (ADR-0013): the Messenger Send API
// and Instagram Messaging (POST /{version}/me/messages with the page access
// token, incl. Private Replies to comments) and the WhatsApp Cloud API
// (POST /{version}/{phone_number_id}/messages: text, interactive reply
// buttons / lists, approved templates). Graph base URL and version are
// configuration (closer settings graph_api_base_url / graph_api_version).
//
// Tokens travel only in the Authorization header — never in URLs, logs or
// errors. When an app secret is supplied, every call carries
// appsecret_proof = HMAC-SHA256(app_secret, access_token).

// Defaults.
const (
	DefaultGraphBase    = "https://graph.facebook.com"
	DefaultGraphVersion = MetaGraphVersion // v26.0 (meta_connect.go); Graph API lifetimes (meta.md §2)
)

// Credential keys understood by the live adapters (ikit.Config.Credentials).
const (
	CredAccessToken   = "access_token"
	CredPhoneNumberID = "phone_number_id" // WhatsApp sender id
	CredGraphVersion  = "graph_api_version"
	CredGraphBase     = "graph_api_base"
	CredAppSecret     = "app_secret" // optional: appsecret_proof
)

// Error codes returned (problem+json "code").
const (
	CodeOutsideWindow = "outside_messaging_window"
	CodeAuthFailed    = "channel_auth_failed"
	CodeRejected      = "channel_rejected"
	CodeSendFailed    = "channel_send_failed"
)

var graphVersionRe = regexp.MustCompile(`^v[0-9]{1,2}\.[0-9]{1,2}$`)

// ValidGraphVersion reports whether v looks like a Graph API version ("v21.0").
func ValidGraphVersion(v string) bool { return graphVersionRe.MatchString(v) }

// ValidGraphBase reports whether base is an acceptable Graph API base URL:
// https, or http only for loopback hosts (tests, local mocks).
func ValidGraphBase(base string) bool {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.User != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	host := u.Hostname()
	if u.Scheme == "http" {
		if host == "localhost" {
			return true
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return true
		}
	}
	return false
}

type graphAdapter struct {
	name          string
	base          string
	version       string
	token         string
	appSecret     string
	phoneNumberID string
	http          *http.Client
	log           *slog.Logger
	clk           clock.Clock
}

func newGraphFactory(name string) Factory {
	return func(cfg ikit.Config) (Provider, error) {
		token, err := cfg.Cred(CredAccessToken)
		if err != nil {
			return nil, err
		}
		a := &graphAdapter{name: name, token: token, http: cfg.HTTP, log: cfg.Log, clk: cfg.Clock,
			base:      strings.TrimRight(strings.TrimSpace(cfg.Credentials[CredGraphBase]), "/"),
			version:   strings.TrimSpace(cfg.Credentials[CredGraphVersion]),
			appSecret: strings.TrimSpace(cfg.Credentials[CredAppSecret])}
		if cfg.BaseURL != "" {
			a.base = strings.TrimRight(cfg.BaseURL, "/")
		}
		if a.base == "" {
			a.base = DefaultGraphBase
		}
		if a.version == "" {
			a.version = DefaultGraphVersion
		}
		if !ValidGraphBase(a.base) {
			return nil, ikit.NotConfigured(name, "graph_api_base must be an https URL")
		}
		if !ValidGraphVersion(a.version) {
			return nil, ikit.NotConfigured(name, "graph_api_version must look like v21.0")
		}
		if name == WhatsApp {
			if a.phoneNumberID, err = cfg.Cred(CredPhoneNumberID); err != nil {
				return nil, err
			}
		}
		if a.http == nil {
			a.http = ikit.DefaultHTTPClient()
		}
		if a.log == nil {
			a.log = slog.Default()
		}
		if a.clk == nil {
			a.clk = clock.Real{}
		}
		return a, nil
	}
}

func init() {
	Register(Messenger, newGraphFactory(Messenger))
	Register(Instagram, newGraphFactory(Instagram))
	Register(WhatsApp, newGraphFactory(WhatsApp))
}

// Name implements Provider.
func (a *graphAdapter) Name() string { return a.name }

// VerifySignature implements Provider.
func (a *graphAdapter) VerifySignature(body []byte, h http.Header, appSecret string) error {
	return VerifyMetaSignature(body, h, appSecret)
}

// ParseWebhook implements Provider.
func (a *graphAdapter) ParseWebhook(body []byte) ([]Inbound, error) { return ParseMetaWebhook(body) }

func (a *graphAdapter) endpoint(path string) string {
	u := a.base + "/" + a.version + "/" + strings.TrimLeft(path, "/")
	if a.appSecret != "" {
		m := hmac.New(sha256.New, []byte(a.appSecret))
		m.Write([]byte(a.token))
		sep := "?"
		if strings.Contains(u, "?") {
			sep = "&"
		}
		u += sep + "appsecret_proof=" + hex.EncodeToString(m.Sum(nil))
	}
	return u
}

// graphError is the Graph API error envelope.
type graphError struct {
	Error struct {
		Message      string `json:"message"`
		Type         string `json:"type"`
		Code         int    `json:"code"`
		ErrorSubcode int    `json:"error_subcode"`
		FBTraceID    string `json:"fbtrace_id"`
	} `json:"error"`
}

// mapGraphError turns a Graph error into an apperr (or a retryable ikit.Unavailable).
func mapGraphError(provider string, status int, body []byte) error {
	var ge graphError
	_ = json.Unmarshal(body, &ge)
	e := ge.Error
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = http.StatusText(status)
	}
	detail := fmt.Sprintf("%s: %s (code %d", provider, msg, e.Code)
	if e.ErrorSubcode != 0 {
		detail += fmt.Sprintf("/%d", e.ErrorSubcode)
	}
	if e.FBTraceID != "" {
		detail += ", trace " + e.FBTraceID
	}
	detail += ")"
	switch {
	case status >= 500, status == http.StatusTooManyRequests,
		e.Code == 1, e.Code == 2, e.Code == 4, e.Code == 17, e.Code == 32, e.Code == 613, e.Code == 80007,
		e.Code == 130429, e.Code == 131048, e.Code == 131056, e.Code == 131000:
		return ikit.Unavailable(provider, errors.New(detail))
	case e.Code == 190, e.Code == 102, e.Code == 463, e.Code == 467, status == http.StatusUnauthorized:
		return apperr.Unprocessable(CodeAuthFailed, detail).WithMeta("graph_code", e.Code)
	case e.Code == 131047, e.Code == 551, e.Code == 10 && e.ErrorSubcode == 2018278, e.ErrorSubcode == 2018108:
		return apperr.Unprocessable(CodeOutsideWindow, detail).WithMeta("graph_code", e.Code)
	case e.Code == 10, e.Code == 200, e.Code == 3:
		return apperr.Unprocessable(CodeAuthFailed, detail).WithMeta("graph_code", e.Code)
	case e.Code == 100, status == http.StatusBadRequest:
		return apperr.Unprocessable(CodeRejected, detail).WithMeta("graph_code", e.Code)
	}
	return apperr.Unprocessable(CodeSendFailed, detail).WithMeta("graph_code", e.Code)
}

func (a *graphAdapter) do(ctx context.Context, method, rawURL string, in any, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return ikit.Unavailable(a.name, redactURLError(err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return ikit.Unavailable(a.name, err)
	}
	if resp.StatusCode >= 300 {
		return mapGraphError(a.name, resp.StatusCode, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return fmt.Errorf("%s: decode response: %w", a.name, err)
		}
	}
	return nil
}

// redactURLError drops the URL (it may carry appsecret_proof) from transport errors.
func redactURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s request failed: %w", ue.Op, ue.Err)
	}
	return err
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// MessengerPayload renders msg for the Messenger / Instagram Send API.
func MessengerPayload(msg OutboundMessage) map[string]any {
	m := map[string]any{}
	switch {
	case msg.Text != "":
		m["text"] = truncateRunes(msg.Text, 2000)
	case len(msg.Attachments) > 0:
		at := msg.Attachments[0]
		typ := at.Type
		if typ != "image" && typ != "audio" && typ != "video" {
			typ = "file"
		}
		m["attachment"] = map[string]any{"type": typ, "payload": map[string]any{"url": at.URL, "is_reusable": true}}
	}
	if len(msg.QuickReplies) > 0 {
		var qrs []any
		for i, q := range msg.QuickReplies {
			if i == 13 { // Messenger limit
				break
			}
			qrs = append(qrs, map[string]any{"content_type": "text", "title": truncateRunes(q.Title, 20), "payload": truncateRunes(q.Payload, 1000)})
		}
		m["quick_replies"] = qrs
	}
	out := map[string]any{"recipient": map[string]any{"id": msg.RecipientID}, "message": m, "messaging_type": "RESPONSE"}
	if msg.Tag != "" {
		out["messaging_type"], out["tag"] = "MESSAGE_TAG", msg.Tag
	}
	return out
}

// WhatsAppPayload renders msg for the WhatsApp Cloud API /messages endpoint.
func WhatsAppPayload(msg OutboundMessage) map[string]any {
	out := map[string]any{"messaging_product": "whatsapp", "recipient_type": "individual", "to": strings.TrimPrefix(msg.RecipientID, "+")}
	switch {
	case msg.TemplateName != "":
		lang := msg.TemplateLanguage
		if lang == "" {
			lang = "en"
		}
		tpl := map[string]any{"name": msg.TemplateName, "language": map[string]any{"code": lang}}
		if len(msg.TemplateParams) > 0 {
			var params []any
			for _, p := range msg.TemplateParams {
				params = append(params, map[string]any{"type": "text", "text": p})
			}
			tpl["components"] = []any{map[string]any{"type": "body", "parameters": params}}
		}
		out["type"], out["template"] = "template", tpl
	case len(msg.QuickReplies) > 0 && len(msg.QuickReplies) <= 3:
		var buttons []any
		for _, q := range msg.QuickReplies {
			buttons = append(buttons, map[string]any{"type": "reply", "reply": map[string]any{
				"id": truncateRunes(firstNonEmpty(q.Payload, q.Title), 256), "title": truncateRunes(q.Title, 20)}})
		}
		out["type"] = "interactive"
		out["interactive"] = map[string]any{"type": "button", "body": map[string]any{"text": truncateRunes(msg.Text, 1024)},
			"action": map[string]any{"buttons": buttons}}
	case len(msg.QuickReplies) > 3:
		var rows []any
		for i, q := range msg.QuickReplies {
			if i == 10 {
				break
			}
			rows = append(rows, map[string]any{"id": truncateRunes(firstNonEmpty(q.Payload, q.Title), 200), "title": truncateRunes(q.Title, 24)})
		}
		out["type"] = "interactive"
		out["interactive"] = map[string]any{"type": "list", "body": map[string]any{"text": truncateRunes(msg.Text, 1024)},
			"action": map[string]any{"button": "Options", "sections": []any{map[string]any{"title": "Options", "rows": rows}}}}
	case msg.Text == "" && len(msg.Attachments) > 0:
		at := msg.Attachments[0]
		typ := at.Type
		if typ == "file" {
			typ = "document"
		}
		if typ != "image" && typ != "audio" && typ != "video" && typ != "document" {
			typ = "document"
		}
		media := map[string]any{"link": at.URL}
		if at.Caption != "" && typ != "audio" {
			media["caption"] = at.Caption
		}
		out["type"], out[typ] = typ, media
	default:
		out["type"] = "text"
		out["text"] = map[string]any{"preview_url": strings.Contains(msg.Text, "http"), "body": truncateRunes(msg.Text, 4096)}
	}
	return out
}

// Send implements Provider.
func (a *graphAdapter) Send(ctx context.Context, msg OutboundMessage) (SendResult, error) {
	if msg.RecipientID == "" {
		return SendResult{}, apperr.Invalid("invalid message", apperr.Field("recipient_id", "required", "recipient_id is required"))
	}
	if msg.Text == "" && len(msg.Attachments) == 0 && msg.TemplateName == "" {
		return SendResult{}, apperr.Invalid("invalid message", apperr.Field("text", "required", "text, attachments or template required"))
	}
	if a.name == WhatsApp {
		var resp struct {
			Messages []struct {
				ID string `json:"id"`
			} `json:"messages"`
		}
		if err := a.do(ctx, http.MethodPost, a.endpoint(url.PathEscape(a.phoneNumberID)+"/messages"), WhatsAppPayload(msg), &resp); err != nil {
			return SendResult{}, err
		}
		if len(resp.Messages) == 0 || resp.Messages[0].ID == "" {
			return SendResult{}, apperr.Unprocessable(CodeSendFailed, "whatsapp: response carried no message id")
		}
		return SendResult{MessageID: resp.Messages[0].ID, RecipientID: msg.RecipientID, SentAt: a.clk.Now()}, nil
	}
	if msg.TemplateName != "" && msg.Text == "" {
		return SendResult{}, apperr.Unprocessable("unsupported", a.name+": templates are a WhatsApp feature; send text with a message tag")
	}
	var resp struct {
		RecipientID string `json:"recipient_id"`
		MessageID   string `json:"message_id"`
	}
	if err := a.do(ctx, http.MethodPost, a.endpoint("me/messages"), MessengerPayload(msg), &resp); err != nil {
		return SendResult{}, err
	}
	return SendResult{MessageID: resp.MessageID, RecipientID: firstNonEmpty(resp.RecipientID, msg.RecipientID), SentAt: a.clk.Now()}, nil
}

// PrivateReply implements Provider (Messenger / Instagram Private Replies).
func (a *graphAdapter) PrivateReply(ctx context.Context, commentID string, msg OutboundMessage) (SendResult, error) {
	if a.name == WhatsApp {
		return SendResult{}, apperr.Unprocessable("unsupported", "whatsapp has no comments")
	}
	if commentID == "" {
		return SendResult{}, apperr.Invalid("invalid reply", apperr.Field("comment_id", "required", "comment_id is required"))
	}
	if msg.Text == "" {
		return SendResult{}, apperr.Invalid("invalid reply", apperr.Field("text", "required", "text is required"))
	}
	body := map[string]any{"recipient": map[string]any{"comment_id": commentID}, "message": map[string]any{"text": truncateRunes(msg.Text, 2000)}}
	var resp struct {
		RecipientID string `json:"recipient_id"`
		MessageID   string `json:"message_id"`
	}
	if err := a.do(ctx, http.MethodPost, a.endpoint("me/messages"), body, &resp); err != nil {
		return SendResult{}, err
	}
	return SendResult{MessageID: resp.MessageID, RecipientID: resp.RecipientID, SentAt: a.clk.Now()}, nil
}

// FetchMedia implements MediaFetcher.
func (a *graphAdapter) FetchMedia(ctx context.Context, at Attachment) (Media, error) {
	src := at.URL
	auth := false
	ct := at.MimeType
	if a.name == WhatsApp {
		if at.ID == "" {
			return Media{}, apperr.Invalid("invalid media", apperr.Field("id", "required", "whatsapp media id is required"))
		}
		var meta struct {
			URL      string `json:"url"`
			MimeType string `json:"mime_type"`
		}
		if err := a.do(ctx, http.MethodGet, a.endpoint(url.PathEscape(at.ID)), nil, &meta); err != nil {
			return Media{}, err
		}
		src, auth = meta.URL, true
		if ct == "" {
			ct = meta.MimeType
		}
	}
	u, err := url.Parse(src)
	if err != nil || u.Scheme != "https" && !(u.Scheme == "http" && ValidGraphBase(u.Scheme+"://"+u.Host)) {
		return Media{}, apperr.Unprocessable(CodeRejected, a.name+": media url must be https")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return Media{}, err
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+a.token)
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return Media{}, ikit.Unavailable(a.name, redactURLError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return Media{}, mapGraphError(a.name, resp.StatusCode, b)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxMediaBytes+1))
	if err != nil {
		return Media{}, ikit.Unavailable(a.name, err)
	}
	if len(data) > MaxMediaBytes {
		return Media{}, apperr.Unprocessable("media_too_large", a.name+": media exceeds 16 MB")
	}
	if ct == "" {
		ct = resp.Header.Get("Content-Type")
	}
	return Media{Data: data, ContentType: ct}, nil
}

// Check implements Checker: reads the page (Messenger/IG) or the phone number (WhatsApp).
func (a *graphAdapter) Check(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	path := "me?fields=id,name"
	if a.name == WhatsApp {
		path = url.PathEscape(a.phoneNumberID) + "?fields=id,display_phone_number,verified_name,quality_rating"
	}
	start := time.Now()
	if err := a.do(ctx, http.MethodGet, a.endpoint(path), nil, &out); err != nil {
		return nil, err
	}
	out["adapter"], out["graph_version"], out["latency_ms"] = a.name, a.version, time.Since(start).Milliseconds()
	return out, nil
}
