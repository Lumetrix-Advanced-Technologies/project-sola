package messaging

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Email is one message to submit. From, To and Subject are required; at least one of Text and HTML.
type Email struct {
	From         mail.Address
	To           mail.Address
	ReplyTo      string // optional address
	EnvelopeFrom string // SMTP MAIL FROM (the bounce address, VERP: bounces+<id>@domain); default From.Address
	Subject      string
	Text         string
	HTML         string
	MessageID    string            // without angle brackets: "<id>@owletly.com"; generated when empty
	Headers      map[string]string // extra headers (List-Unsubscribe, Feedback-ID, …); never From/To/Subject
	Date         time.Time         // default now
}

// SendResult is what the transport reports after accepting a message.
type SendResult struct {
	Transport  string // smtp | simulator
	MessageID  string // the Message-ID used
	ServerInfo string // the server's acceptance line ("250 2.0.0 Ok: queued as …"), when available
}

// Mailer submits email.
type Mailer interface {
	// Name is "smtp" or "simulator".
	Name() string
	// Real reports whether messages leave the process (false for the simulator).
	Real() bool
	Send(ctx context.Context, e Email) (SendResult, error)
}

// PermanentError is a refusal that retrying cannot fix (SMTP 5xx, an invalid address, a provider rejecting the
// recipient). Code is the server or provider code ("550", "5.1.1", "INVALID").
type PermanentError struct {
	Code    string
	Message string
}

func (e *PermanentError) Error() string {
	return "permanent: " + strings.TrimSpace(e.Code+" "+e.Message)
}

// Permanent wraps a refusal as a PermanentError.
func Permanent(code, msg string) error { return &PermanentError{Code: code, Message: msg} }

// IsPermanent reports whether err (or a wrapped error) is a PermanentError.
func IsPermanent(err error) bool {
	var p *PermanentError
	return errors.As(err, &p)
}

// ErrNotConfigured is returned by a transport that has no configuration.
var ErrNotConfigured = errors.New("messaging: transport not configured")

// NewMessageID returns "<random>@domain" (without angle brackets).
func NewMessageID(domain string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	if domain == "" {
		domain = "localhost"
	}
	return hex.EncodeToString(b[:]) + "@" + domain
}

// DomainOf returns the part after the last "@" of an address ("" when there is none).
func DomainOf(addr string) string {
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		return strings.ToLower(addr[i+1:])
	}
	return ""
}

// forbidden headers are set by BuildMIME itself.
var reservedHeaders = map[string]bool{"from": true, "to": true, "subject": true, "date": true, "message-id": true,
	"mime-version": true, "content-type": true, "content-transfer-encoding": true, "reply-to": true, "bcc": true, "cc": true}

// Validate checks an Email before it is built.
func (e Email) Validate() error {
	if _, err := mail.ParseAddress(e.From.Address); err != nil || e.From.Address == "" {
		return Permanent("invalid_from", "invalid From address")
	}
	if _, err := mail.ParseAddress(e.To.Address); err != nil || e.To.Address == "" {
		return Permanent("invalid_recipient", "invalid recipient address")
	}
	if strings.TrimSpace(e.Subject) == "" {
		return Permanent("invalid_subject", "subject is required")
	}
	if e.Text == "" && e.HTML == "" {
		return Permanent("empty_body", "a text or HTML body is required")
	}
	for k, v := range e.Headers {
		if reservedHeaders[strings.ToLower(k)] || strings.ContainsAny(k, ":\r\n ") || strings.ContainsAny(v, "\r\n") {
			return Permanent("invalid_header", "header "+k+" is not allowed")
		}
	}
	if strings.ContainsAny(e.Subject, "\r\n") || strings.ContainsAny(e.ReplyTo, "\r\n") || strings.ContainsAny(e.EnvelopeFrom, "\r\n<>") {
		return Permanent("invalid_header", "header injection")
	}
	return nil
}

// encodeHeader returns s as-is when it is printable ASCII, else as RFC 2047 encoded words (base64, folded).
func encodeHeader(s string) string {
	ascii := true
	for _, r := range s {
		if r >= utf8.RuneSelf || r < 0x20 {
			ascii = false
			break
		}
	}
	if ascii {
		return s
	}
	return strings.ReplaceAll(mime.BEncoding.Encode("UTF-8", s), " =?", "\r\n =?")
}

func formatAddress(a mail.Address) string {
	// net/mail encodes non-ASCII names as RFC 2047 words
	return a.String()
}

// BuildMIME renders e as an RFC 5322 message (CRLF line endings): multipart/alternative when both bodies are set,
// quoted-printable UTF-8 parts. It returns the message and the Message-ID used.
func BuildMIME(e Email) ([]byte, string, error) {
	if err := e.Validate(); err != nil {
		return nil, "", err
	}
	msgID := strings.Trim(e.MessageID, "<>")
	if msgID == "" {
		msgID = NewMessageID(DomainOf(e.From.Address))
	}
	date := e.Date
	if date.IsZero() {
		date = time.Now()
	}
	var b bytes.Buffer
	h := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	h("From", formatAddress(e.From))
	h("To", formatAddress(e.To))
	if e.ReplyTo != "" {
		h("Reply-To", e.ReplyTo)
	}
	h("Subject", encodeHeader(e.Subject))
	h("Date", date.Format(time.RFC1123Z))
	h("Message-ID", "<"+msgID+">")
	h("MIME-Version", "1.0")
	keys := make([]string, 0, len(e.Headers))
	for k := range e.Headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h(k, e.Headers[k])
	}
	part := func(ctype, body string) error {
		b.WriteString("Content-Type: " + ctype + "; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
		w := quotedprintable.NewWriter(&b)
		if _, err := w.Write([]byte(normalizeNewlines(body))); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
		b.WriteString("\r\n")
		return nil
	}
	switch {
	case e.Text != "" && e.HTML != "":
		var rb [12]byte
		_, _ = rand.Read(rb[:])
		boundary := "owl-" + hex.EncodeToString(rb[:])
		b.WriteString(`Content-Type: multipart/alternative; boundary="` + boundary + "\"\r\n\r\n")
		for _, p := range []struct{ ct, body string }{{"text/plain", e.Text}, {"text/html", e.HTML}} {
			b.WriteString("--" + boundary + "\r\n")
			if err := part(p.ct, p.body); err != nil {
				return nil, "", err
			}
		}
		b.WriteString("--" + boundary + "--\r\n")
	case e.HTML != "":
		if err := part("text/html", e.HTML); err != nil {
			return nil, "", err
		}
	default:
		if err := part("text/plain", e.Text); err != nil {
			return nil, "", err
		}
	}
	return b.Bytes(), msgID, nil
}

// normalizeNewlines converts every line ending to CRLF (quoted-printable keeps CRLF as hard line breaks).
func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.ReplaceAll(s, "\n", "\r\n")
}

// envelopeFrom is the SMTP MAIL FROM address of e.
func (e Email) envelopeFrom() string {
	if e.EnvelopeFrom != "" {
		return e.EnvelopeFrom
	}
	return e.From.Address
}

// Describe is a short, secret-free description for logs ("to m***@example.com").
func (e Email) Describe() string { return fmt.Sprintf("to %s", MaskEmail(e.To.Address)) }

// MaskEmail hides most of the local part: "mina@example.com" → "m***@example.com".
func MaskEmail(addr string) string {
	i := strings.LastIndexByte(addr, '@')
	if i <= 0 {
		return "***"
	}
	return addr[:1] + "***" + addr[i:]
}

// MaskPhone keeps the country prefix and the last three digits: "+8801711000123" → "+880******123".
func MaskPhone(p string) string {
	if len(p) <= 7 {
		return "***"
	}
	return p[:4] + strings.Repeat("*", len(p)-7) + p[len(p)-3:]
}
