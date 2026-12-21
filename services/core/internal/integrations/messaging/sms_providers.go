package messaging

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // Twilio signs callbacks with HMAC-SHA1; verification must use it
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// --- SSL Wireless ISMS Plus (Bangladesh) ------------------------------------------------------------------------

// SSLWireless sends through SSL Wireless' ISMS Plus API v3 (POST JSON {api_token, sid, msisdn, sms, csms_id}; the
// answer's smsinfo[].sms_status is SUCCESS, INVALID, DUPLICATE or BLOCKED). csms_id is derived from Owletly's message
// id, so a retry after a lost answer is answered DUPLICATE (accepted) instead of sending twice. The API documents no
// delivery callback or status query: messages stay "accepted". https://ismsplus.sslwireless.com/api-documentation
type SSLWireless struct {
	cfg  SSLWirelessConfig
	http httpDoer
}

// DefaultSSLWirelessURL is the single-SMS endpoint.
const DefaultSSLWirelessURL = "https://smsplus.sslwireless.com/api/v3/send-sms"

// NewSSLWireless builds the adapter (client nil = 20 s timeout).
func NewSSLWireless(cfg SSLWirelessConfig, client httpDoer) *SSLWireless {
	if cfg.URL == "" {
		cfg.URL = DefaultSSLWirelessURL
	}
	if client == nil {
		client = defaultHTTP()
	}
	return &SSLWireless{cfg: cfg, http: client}
}

// Name implements SMSProvider.
func (p *SSLWireless) Name() string { return ProviderSSLWireless }

// Real implements SMSProvider.
func (p *SSLWireless) Real() bool { return true }

// Send implements SMSProvider.
func (p *SSLWireless) Send(ctx context.Context, m SMS) (SMSResult, error) {
	ref := ShortRef(m.ID)
	body, _ := json.Marshal(map[string]string{"api_token": p.cfg.APIToken, "sid": p.cfg.SID, "msisdn": nationalBD(m.To),
		"sms": m.Text, "csms_id": ref})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return SMSResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		return SMSResult{}, fmt.Errorf("sslwireless: %w", err)
	}
	raw := readBody(resp)
	if resp.StatusCode >= 300 {
		return SMSResult{}, httpStatusError("sslwireless", resp.StatusCode, raw)
	}
	var out struct {
		Status       string `json:"status"`
		StatusCode   any    `json:"status_code"`
		ErrorMessage string `json:"error_message"`
		SMSInfo      []struct {
			SMSStatus     string `json:"sms_status"`
			StatusMessage string `json:"status_message"`
			ReferenceID   any    `json:"reference_id"`
		} `json:"smsinfo"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return SMSResult{}, fmt.Errorf("sslwireless: unreadable answer: %w", err)
	}
	_, parts := Segments(m.Text)
	if len(out.SMSInfo) > 0 {
		info := out.SMSInfo[0]
		switch strings.ToUpper(info.SMSStatus) {
		case "SUCCESS", "DUPLICATE": // DUPLICATE: this csms_id was already accepted (a retry)
			return SMSResult{Provider: p.Name(), ProviderRef: fmt.Sprint(info.ReferenceID), Status: SMSAccepted, Segments: parts}, nil
		case "INVALID", "BLOCKED":
			return SMSResult{}, &PermanentError{Code: strings.ToUpper(info.SMSStatus), Message: "sslwireless: " + clip(info.StatusMessage, 200)}
		}
	}
	if strings.EqualFold(out.Status, "SUCCESS") {
		return SMSResult{Provider: p.Name(), ProviderRef: ref, Status: SMSAccepted, Segments: parts}, nil
	}
	// a FAILED answer without a per-number verdict (credentials, balance, maintenance): retried; csms_id dedupes
	return SMSResult{}, fmt.Errorf("sslwireless: %v %s", out.StatusCode, clip(out.ErrorMessage, 200))
}

// --- Alpha SMS (sms.net.bd, Bangladesh) ----------------------------------------------------------------------

// AlphaSMS sends through Alpha SMS (POST {base}/sendsms with api_key, msg, to, sender_id → {error, msg,
// data.request_id}) and polls {base}/report/request/{id}/ for the recipient's status. https://sms.bd/api
type AlphaSMS struct {
	cfg  AlphaSMSConfig
	http httpDoer
}

// DefaultAlphaSMSURL is the API base.
const DefaultAlphaSMSURL = "https://api.sms.net.bd"

// NewAlphaSMS builds the adapter.
func NewAlphaSMS(cfg AlphaSMSConfig, client httpDoer) *AlphaSMS {
	if cfg.URL == "" {
		cfg.URL = DefaultAlphaSMSURL
	}
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	if client == nil {
		client = defaultHTTP()
	}
	return &AlphaSMS{cfg: cfg, http: client}
}

// Name implements SMSProvider.
func (p *AlphaSMS) Name() string { return ProviderAlphaSMS }

// Real implements SMSProvider.
func (p *AlphaSMS) Real() bool { return true }

// alphaPermanent are the error codes that retrying cannot fix (bad key, bad parameters, unknown sender id).
var alphaPermanent = map[int]bool{400: true, 401: true, 403: true, 404: true, 405: true, 409: true, 410: true, 411: true, 412: true}

// Send implements SMSProvider.
func (p *AlphaSMS) Send(ctx context.Context, m SMS) (SMSResult, error) {
	form := url.Values{"api_key": {p.cfg.APIKey}, "msg": {m.Text}, "to": {nationalBD(m.To)}}
	if p.cfg.SenderID != "" {
		form.Set("sender_id", p.cfg.SenderID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.URL+"/sendsms", strings.NewReader(form.Encode()))
	if err != nil {
		return SMSResult{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.http.Do(req)
	if err != nil {
		return SMSResult{}, fmt.Errorf("alphasms: %w", err)
	}
	raw := readBody(resp)
	if resp.StatusCode >= 300 {
		return SMSResult{}, httpStatusError("alphasms", resp.StatusCode, raw)
	}
	var out struct {
		Error int    `json:"error"`
		Msg   string `json:"msg"`
		Data  struct {
			RequestID json.Number `json:"request_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return SMSResult{}, fmt.Errorf("alphasms: unreadable answer: %w", err)
	}
	if out.Error != 0 {
		if alphaPermanent[out.Error] {
			return SMSResult{}, &PermanentError{Code: strconv.Itoa(out.Error), Message: "alphasms: " + clip(out.Msg, 200)}
		}
		return SMSResult{}, fmt.Errorf("alphasms: error %d: %s", out.Error, clip(out.Msg, 200))
	}
	_, parts := Segments(m.Text)
	return SMSResult{Provider: p.Name(), ProviderRef: out.Data.RequestID.String(), Status: SMSAccepted, Segments: parts}, nil
}

// Poll implements StatusPoller.
func (p *AlphaSMS) Poll(ctx context.Context, ref string) (Receipt, error) {
	u := p.cfg.URL + "/report/request/" + url.PathEscape(ref) + "/?api_key=" + url.QueryEscape(p.cfg.APIKey)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Receipt{}, err
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return Receipt{}, fmt.Errorf("alphasms: %w", err)
	}
	raw := readBody(resp)
	if resp.StatusCode >= 300 {
		return Receipt{}, httpStatusError("alphasms", resp.StatusCode, raw)
	}
	type rcpt struct {
		Status string `json:"status"`
	}
	type report struct {
		RequestStatus string `json:"request_status"`
		Recipients    []rcpt `json:"recipients"`
	}
	var out struct {
		report
		Error int    `json:"error"`
		Data  report `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return Receipt{}, fmt.Errorf("alphasms: unreadable report: %w", err)
	}
	rep := out.Data
	if len(rep.Recipients) == 0 {
		rep = out.report
	}
	r := Receipt{ProviderRef: ref}
	if len(rep.Recipients) > 0 {
		switch strings.ToLower(rep.Recipients[0].Status) {
		case "delivered":
			r.Status = SMSDelivered
		case "sent", "submitted":
			r.Status = SMSSent
		case "failed", "undelivered", "rejected", "expired":
			r.Status, r.Error = SMSFailed, rep.Recipients[0].Status
		}
	}
	return r, nil
}

// --- Twilio (international route) ----------------------------------------------------------------------------

// Twilio sends through Twilio's Messages API (POST /2010-04-01/Accounts/{sid}/Messages.json, form To, Body, From or
// MessagingServiceSid, StatusCallback) and verifies its status callbacks (X-Twilio-Signature: base64 HMAC-SHA1 of the
// callback URL followed by the sorted POST parameters). Used outside Bangladesh (an ACMA-registered sender ID for
// Australia, accounts-and-secrets.md §4.12).
type Twilio struct {
	cfg         TwilioConfig
	http        httpDoer
	callbackURL string
}

// DefaultTwilioURL is the API origin.
const DefaultTwilioURL = "https://api.twilio.com"

// NewTwilio builds the adapter. callbackURL is the public URL of /hooks/notify/sms/twilio ("" = no callbacks).
func NewTwilio(cfg TwilioConfig, client httpDoer, callbackURL string) *Twilio {
	if cfg.URL == "" {
		cfg.URL = DefaultTwilioURL
	}
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	if client == nil {
		client = defaultHTTP()
	}
	return &Twilio{cfg: cfg, http: client, callbackURL: callbackURL}
}

// Name implements SMSProvider.
func (p *Twilio) Name() string { return ProviderTwilio }

// Real implements SMSProvider.
func (p *Twilio) Real() bool { return true }

// twilioPermanent: invalid number, unsubscribed (STOP), not a mobile, blocked region.
var twilioPermanent = map[int]bool{21211: true, 21214: true, 21408: true, 21610: true, 21612: true, 21614: true, 30003: true, 30005: true, 30006: true}

// Send implements SMSProvider.
func (p *Twilio) Send(ctx context.Context, m SMS) (SMSResult, error) {
	form := url.Values{"To": {m.To}, "Body": {m.Text}}
	if p.cfg.MessagingServiceSID != "" {
		form.Set("MessagingServiceSid", p.cfg.MessagingServiceSID)
	} else {
		form.Set("From", p.cfg.From)
	}
	if p.callbackURL != "" {
		form.Set("StatusCallback", p.callbackURL)
	}
	u := p.cfg.URL + "/2010-04-01/Accounts/" + url.PathEscape(p.cfg.AccountSID) + "/Messages.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		return SMSResult{}, err
	}
	req.SetBasicAuth(p.cfg.AccountSID, p.cfg.AuthToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.http.Do(req)
	if err != nil {
		return SMSResult{}, fmt.Errorf("twilio: %w", err)
	}
	raw := readBody(resp)
	var out struct {
		SID         string `json:"sid"`
		Status      string `json:"status"`
		NumSegments string `json:"num_segments"`
		Code        int    `json:"code"`
		Message     string `json:"message"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode >= 300 {
		if out.Code != 0 && (twilioPermanent[out.Code] || (resp.StatusCode == 400 && out.Code >= 21000 && out.Code < 22000)) {
			return SMSResult{}, &PermanentError{Code: strconv.Itoa(out.Code), Message: "twilio: " + clip(out.Message, 200)}
		}
		return SMSResult{}, httpStatusError("twilio", resp.StatusCode, raw)
	}
	parts, _ := strconv.Atoi(out.NumSegments)
	if parts == 0 {
		_, parts = Segments(m.Text)
	}
	return SMSResult{Provider: p.Name(), ProviderRef: out.SID, Status: SMSAccepted, Segments: parts}, nil
}

// ParseReceipts implements ReceiptParser (status callbacks and inbound messages).
func (p *Twilio) ParseReceipts(r *http.Request, body []byte, now time.Time) ([]Receipt, error) {
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, fmt.Errorf("twilio: bad form: %w", err)
	}
	if p.callbackURL == "" || !twilioSignatureOK(p.cfg.AuthToken, p.callbackURL, form, r.Header.Get("X-Twilio-Signature")) {
		return nil, ErrBadSignature
	}
	rc := Receipt{ProviderRef: form.Get("MessageSid"), At: now}
	status := strings.ToLower(form.Get("MessageStatus"))
	if status == "" {
		status = strings.ToLower(form.Get("SmsStatus"))
	}
	switch status {
	case "received":
		rc.Inbound = &InboundSMS{From: form.Get("From"), Text: form.Get("Body")}
	case "delivered":
		rc.Status = SMSDelivered
	case "sent":
		rc.Status = SMSSent
	case "failed", "undelivered":
		rc.Status, rc.Error = SMSFailed, strings.TrimSpace(form.Get("ErrorCode")+" "+status)
	default:
		return nil, nil // queued, accepted, sending: nothing to record
	}
	return []Receipt{rc}, nil
}

func twilioSignatureOK(token, fullURL string, form url.Values, sig string) bool {
	if token == "" || sig == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(TwilioSignature(token, fullURL, form)), []byte(sig)) == 1
}

// TwilioSignature computes X-Twilio-Signature (tests and the simulator of the route).
func TwilioSignature(token, fullURL string, form url.Values) string {
	keys := make([]string, 0, len(form))
	for k := range form {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(fullURL)
	for _, k := range keys {
		for _, v := range form[k] {
			b.WriteString(k + v)
		}
	}
	m := hmac.New(sha1.New, []byte(token))
	m.Write([]byte(b.String()))
	return base64.StdEncoding.EncodeToString(m.Sum(nil))
}

// --- Android phone gateway (alpha only) ---------------------------------------------------------------------

// Android sends through "SMS Gateway for Android" in local-server mode (POST {base}/messages with Basic auth,
// {id, textMessage{text}, phoneNumbers, withDeliveryReport, simNumber, ttl}; 202 with the message state), on a phone
// the team owns, reached over the deploy/sms WireGuard tunnel. Receipts and replies arrive as signed webhooks
// (X-Signature = hex HMAC-SHA256(signing key, body + X-Timestamp)). For the internal alpha only, to the team's and
// testers' own verified numbers: sending application-to-person SMS from a SIM breaches operator terms in Bangladesh
// (CF-10), so Validate refuses it in live mode and the notify module never routes a shopper message to it.
// https://docs.sms-gate.app
type Android struct {
	cfg  AndroidConfig
	http httpDoer
}

// NewAndroid builds the adapter.
func NewAndroid(cfg AndroidConfig, client httpDoer) *Android {
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	if client == nil {
		client = defaultHTTP()
	}
	return &Android{cfg: cfg, http: client}
}

// Name implements SMSProvider.
func (p *Android) Name() string { return ProviderAndroid }

// Real implements SMSProvider.
func (p *Android) Real() bool { return true }

// Send implements SMSProvider.
func (p *Android) Send(ctx context.Context, m SMS) (SMSResult, error) {
	payload := map[string]any{"id": m.ID, "textMessage": map[string]string{"text": m.Text}, "phoneNumbers": []string{m.To},
		"withDeliveryReport": true, "ttl": 3600}
	if p.cfg.SIM > 0 {
		payload["simNumber"] = p.cfg.SIM
	}
	body, _ := json.Marshal(payload)
	send := func(path string) (*http.Response, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.URL+path, bytes.NewReader(body))
		if err != nil {
			return nil, nil, err
		}
		req.SetBasicAuth(p.cfg.Username, p.cfg.Password)
		req.Header.Set("Content-Type", "application/json")
		resp, err := p.http.Do(req)
		if err != nil {
			return nil, nil, fmt.Errorf("android: %w (is the phone online and the tunnel up?)", err)
		}
		return resp, readBody(resp), nil
	}
	resp, raw, err := send("/messages")
	if err == nil && resp.StatusCode == http.StatusNotFound {
		resp, raw, err = send("/message") // older app versions
	}
	if err != nil {
		return SMSResult{}, err
	}
	_, parts := Segments(m.Text)
	switch {
	case resp.StatusCode == http.StatusConflict: // this id was already queued (a retry)
		return SMSResult{Provider: p.Name(), ProviderRef: m.ID, Status: SMSAccepted, Segments: parts}, nil
	case resp.StatusCode >= 300:
		return SMSResult{}, httpStatusError("android", resp.StatusCode, raw)
	}
	var out struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	_ = json.Unmarshal(raw, &out)
	if out.ID == "" {
		out.ID = m.ID
	}
	st := SMSAccepted
	switch out.State {
	case "Sent":
		st = SMSSent
	case "Delivered":
		st = SMSDelivered
	case "Failed":
		return SMSResult{}, &PermanentError{Code: "failed", Message: "android: the phone could not send"}
	}
	return SMSResult{Provider: p.Name(), ProviderRef: out.ID, Status: st, Segments: parts}, nil
}

// ParseReceipts implements ReceiptParser.
func (p *Android) ParseReceipts(r *http.Request, body []byte, now time.Time) ([]Receipt, error) {
	if !AndroidSignatureOK(p.cfg.WebhookKey, body, r.Header.Get("X-Timestamp"), r.Header.Get("X-Signature"), now) {
		return nil, ErrBadSignature
	}
	var ev struct {
		Event   string `json:"event"`
		Payload struct {
			MessageID   string `json:"messageId"`
			PhoneNumber string `json:"phoneNumber"`
			Message     string `json:"message"`
			Reason      string `json:"reason"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return nil, fmt.Errorf("android: bad webhook body: %w", err)
	}
	rc := Receipt{ProviderRef: ev.Payload.MessageID, MessageID: ev.Payload.MessageID, At: now}
	switch ev.Event {
	case "sms:sent":
		rc.Status = SMSSent
	case "sms:delivered":
		rc.Status = SMSDelivered
	case "sms:failed":
		rc.Status, rc.Error = SMSFailed, clip(ev.Payload.Reason, 200)
	case "sms:received":
		rc.MessageID = ""
		rc.Inbound = &InboundSMS{From: ev.Payload.PhoneNumber, Text: ev.Payload.Message}
	default:
		return nil, nil // system:ping, app:started, mms: nothing to record
	}
	return []Receipt{rc}, nil
}

// AndroidSignatureOK verifies the gateway's webhook signature and a ±5 minute timestamp window.
func AndroidSignatureOK(key string, body []byte, ts, sig string, now time.Time) bool {
	if key == "" || ts == "" || sig == "" {
		return false
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	if d := now.Sub(time.Unix(sec, 0)); d > 5*time.Minute || d < -5*time.Minute {
		return false
	}
	want := hmacHex([]byte(key), append(append([]byte{}, body...), ts...))
	return subtle.ConstantTimeCompare([]byte(want), []byte(strings.ToLower(sig))) == 1
}

// CallbackIdentity is what identifies a callback that provider's ReceiptParser verified, for replay protection
// (review 2026-12-08): that provider's signature in its canonical form, plus the signed timestamp. Every supported
// provider signs the whole content it sends (the Android gateway body+timestamp, Twilio the URL and every form
// parameter, the simulator the body), so a capture re-sent in a form that still verifies — the gateway's hex
// signature in another letter case (AndroidSignatureOK compares it case-insensitively), Twilio's parameters in another
// order or encoding — keeps the same identity, while two different callbacks never share one.
//
// Only the headers the receiving provider verified count (review 2026-12-11): the identity used to join every
// provider's signature header, so the same capture with a header that provider never checks (another provider's
// signature, a timestamp the simulator does not sign) was a "new" callback and was applied again. "" for a provider
// without a signature scheme here or a request without its signature (the caller falls back to the body).
func CallbackIdentity(provider string, r *http.Request) string {
	h := func(k string) string { return strings.TrimSpace(r.Header.Get(k)) }
	var parts []string
	switch provider {
	case ProviderAndroid: // hex HMAC of body+timestamp, verified case-insensitively
		parts = []string{strings.ToLower(h("X-Signature")), h("X-Timestamp")}
	case ProviderTwilio: // base64 HMAC of the URL and the sorted parameters, compared exactly
		parts = []string{h("X-Twilio-Signature")}
	case ProviderSimulator: // "sha256=<hex>" of the body, compared exactly
		parts = []string{h("X-Owletly-Signature")}
	default:
		return ""
	}
	if parts[0] == "" {
		return ""
	}
	return provider + "\x00" + strings.Join(parts, "\x00")
}

// AndroidSign computes the gateway's X-Signature (tests).
func AndroidSign(key string, body []byte, ts string) string {
	return hmacHex([]byte(key), append(append([]byte{}, body...), ts...))
}

// --- simulator ----------------------------------------------------------------------------------------------

// SMSSimulator records messages in memory (dev and test). Numbers ending in 0000 are refused permanently, numbers
// ending in 9999 fail temporarily; everything else is delivered at once. Its receipts (POST
// /hooks/notify/sms/simulator) are signed with X-Owletly-Signature: sha256=hex(HMAC-SHA256(key, body)).
type SMSSimulator struct {
	key  []byte
	mu   sync.Mutex
	sent []SimulatedSMS
}

// SimulatedSMS is a captured message.
type SimulatedSMS struct {
	SMS
	Ref string
	At  time.Time
}

// NewSMSSimulator builds the simulator; key signs its receipts.
func NewSMSSimulator(key []byte) *SMSSimulator { return &SMSSimulator{key: key} }

// Name implements SMSProvider.
func (s *SMSSimulator) Name() string { return ProviderSimulator }

// Real implements SMSProvider.
func (s *SMSSimulator) Real() bool { return false }

// Send implements SMSProvider.
func (s *SMSSimulator) Send(_ context.Context, m SMS) (SMSResult, error) {
	switch {
	case strings.HasSuffix(m.To, "0000"):
		return SMSResult{}, &PermanentError{Code: "INVALID", Message: "simulator: invalid number"}
	case strings.HasSuffix(m.To, "9999"):
		return SMSResult{}, fmt.Errorf("simulator: route busy, try again")
	}
	ref := "sim-" + ShortRef(m.ID)
	s.mu.Lock()
	s.sent = append(s.sent, SimulatedSMS{SMS: m, Ref: ref, At: time.Now()})
	if len(s.sent) > 200 {
		s.sent = append([]SimulatedSMS(nil), s.sent[len(s.sent)-200:]...)
	}
	s.mu.Unlock()
	_, parts := Segments(m.Text)
	return SMSResult{Provider: s.Name(), ProviderRef: ref, Status: SMSDelivered, Segments: parts}, nil
}

// Sent returns a copy of the captured messages.
func (s *SMSSimulator) Sent() []SimulatedSMS {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SimulatedSMS(nil), s.sent...)
}

// SimulatorReceipt is the body of a simulator callback.
type SimulatorReceipt struct {
	ProviderRef string `json:"provider_ref,omitempty"`
	Status      string `json:"status,omitempty"`
	Error       string `json:"error,omitempty"`
	From        string `json:"from,omitempty"` // inbound
	Text        string `json:"text,omitempty"` // inbound
}

// Sign returns the X-Owletly-Signature value for body.
func (s *SMSSimulator) Sign(body []byte) string { return "sha256=" + hmacHex(s.key, body) }

// ParseReceipts implements ReceiptParser.
func (s *SMSSimulator) ParseReceipts(r *http.Request, body []byte, now time.Time) ([]Receipt, error) {
	if len(s.key) == 0 || subtle.ConstantTimeCompare([]byte(s.Sign(body)), []byte(r.Header.Get("X-Owletly-Signature"))) != 1 {
		return nil, ErrBadSignature
	}
	var in SimulatorReceipt
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, fmt.Errorf("simulator: bad receipt: %w", err)
	}
	if in.From != "" {
		return []Receipt{{At: now, Inbound: &InboundSMS{From: in.From, Text: in.Text}}}, nil
	}
	switch in.Status {
	case SMSSent, SMSDelivered, SMSFailed:
	default:
		return nil, fmt.Errorf("simulator: unknown status %q", in.Status)
	}
	return []Receipt{{ProviderRef: in.ProviderRef, Status: in.Status, Error: in.Error, At: now}}, nil
}
