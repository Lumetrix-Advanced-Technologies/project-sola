package messaging

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
)

// SMS is one text message to one number.
type SMS struct {
	ID   string // Owletly's message id (UUID): providers that accept a client reference get it (idempotent retries)
	To   string // E.164, "+8801711000123"
	Text string
}

// SMS statuses reported by providers and receipts.
const (
	SMSAccepted  = "accepted"  // the provider took it (no delivery information yet)
	SMSSent      = "sent"      // handed to the operator / carrier
	SMSDelivered = "delivered" // the handset confirmed
	SMSFailed    = "failed"
)

// SMSResult is what a provider answers to Send.
type SMSResult struct {
	Provider    string
	ProviderRef string // the provider's id for the message (receipts and status polls use it)
	Status      string // accepted | sent | delivered
	Segments    int
}

// SMSProvider sends SMS through one route.
type SMSProvider interface {
	Name() string
	// Real reports whether messages leave the process (false for the simulator).
	Real() bool
	Send(ctx context.Context, m SMS) (SMSResult, error)
}

// Receipt is a delivery report (or an inbound message) taken from a provider's callback or a status poll.
type Receipt struct {
	ProviderRef string
	MessageID   string // Owletly's id when the provider echoes it
	Status      string // sent | delivered | failed ("" for an inbound message)
	Error       string
	At          time.Time
	// Inbound is set for a message a person sent to the route (a STOP reply).
	Inbound *InboundSMS
}

// InboundSMS is a message received on the route.
type InboundSMS struct {
	From string
	Text string
}

// ReceiptParser verifies and parses a provider's callback (signature first, then the body).
type ReceiptParser interface {
	ParseReceipts(r *http.Request, body []byte, now time.Time) ([]Receipt, error)
}

// StatusPoller asks a provider for a message's status (providers without callbacks).
type StatusPoller interface {
	Poll(ctx context.Context, providerRef string) (Receipt, error)
}

// ErrBadSignature is returned by a ReceiptParser for an unsigned or forged callback.
var ErrBadSignature = errors.New("messaging: invalid callback signature")

// --- segments ------------------------------------------------------------------------------------------------

// gsm7 is the GSM 03.38 default alphabet; gsm7ext the extension table (each costs two septets).
const gsm7 = "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà"
const gsm7ext = "^{}\\[~]|€\f"

// Segments returns the encoding ("gsm7" or "ucs2") and how many SMS parts text needs: GSM-7 160 / 153 per part,
// UCS-2 (any Bangla character) 70 / 67 per part (UTF-16 code units; an emoji takes two).
func Segments(text string) (encoding string, parts int) {
	septets, gsm := 0, true
	for _, r := range text {
		switch {
		case strings.ContainsRune(gsm7, r):
			septets++
		case strings.ContainsRune(gsm7ext, r):
			septets += 2
		default:
			gsm = false
		}
	}
	if gsm {
		if septets == 0 {
			return "gsm7", 0
		}
		if septets <= 160 {
			return "gsm7", 1
		}
		return "gsm7", (septets + 152) / 153
	}
	units := 0
	for _, r := range text {
		if r > 0xFFFF {
			units += 2
		} else {
			units++
		}
	}
	if units <= 70 {
		return "ucs2", 1
	}
	return "ucs2", (units + 66) / 67
}

// --- helpers ------------------------------------------------------------------------------------------------

// httpDoer is *http.Client (tests inject their own).
type httpDoer interface {
	Do(*http.Request) (*http.Response, error)
}

func defaultHTTP() *http.Client { return &http.Client{Timeout: 20 * time.Second} }

// do builds r, sends it through client and reads at most 64 KiB of the answer. A request that cannot be built or sent
// is failed(err), or with failed nil the error after provider's name, its URL's query masked (Alpha SMS's poll carries
// api_key there; a chat forwarder, whose URL is the secret, passes a failed that drops it).
func do(ctx context.Context, client httpDoer, provider string, r ikit.Request, failed func(error) error) (int, []byte, error) {
	req, err := ikit.NewRequest(ctx, r)
	var resp *http.Response
	if err == nil {
		resp, err = client.Do(req)
	}
	if err != nil {
		err = ikit.SafeURLError(err)
		if failed == nil {
			return 0, nil, fmt.Errorf("%s: %w", provider, err)
		}
		return 0, nil, failed(err)
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	return resp.StatusCode, b, nil
}

// doOK is do for a call whose every status of 300 or more is httpStatusError's.
func doOK(ctx context.Context, client httpDoer, provider string, r ikit.Request, failed func(error) error) ([]byte, error) {
	status, raw, err := do(ctx, client, provider, r, failed)
	if err == nil && status >= 300 {
		err = httpStatusError(provider, status, raw)
	}
	return raw, err
}

// httpStatusError classifies an unexpected HTTP status: 4xx (except 408, 429) is permanent, everything else temporary.
func httpStatusError(provider string, status int, body []byte) error {
	msg := clip(oneLine(string(body)), 200)
	if status >= 400 && status < 500 && status != 408 && status != 429 {
		return &PermanentError{Code: fmt.Sprintf("http_%d", status), Message: provider + ": " + msg}
	}
	return fmt.Errorf("%s: http %d: %s", provider, status, msg)
}

// nationalBD turns "+8801711000123" into "8801711000123" (aggregators want no plus).
func nationalBD(e164 string) string { return strings.TrimPrefix(e164, "+") }

// ShortRef derives a 20-character client reference from a UUID (SSL Wireless' csms_id is at most 20 characters):
// the last 20 hex digits, which are the random part of a UUIDv7.
func ShortRef(id string) string {
	h := strings.ReplaceAll(id, "-", "")
	if len(h) > 20 {
		return h[len(h)-20:]
	}
	return h
}

// hmacHex is hex(HMAC-SHA256(key, msg)).
func hmacHex(key, msg []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write(msg)
	return hex.EncodeToString(m.Sum(nil))
}
