// Owned by module shield. Consumers must not edit; request changes from the owner.

package telephony

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// Generic HTTP telephony gateway ("gateway"): any SIP/PSTN provider fronted by a small adapter
// service that speaks this contract — Owletly's own is services/telephony-gateway (Asterisk + owletly-voice-gateway,
// beta A13). Credentials: base_url (required), api_key, webhook_secret, caller_id. A workspace without a base_url of
// its own gets Owletly's gateway: the hub hands the adapter the platform credentials OWLETLY_VOICE_GATEWAY_* (D-1676).
//
//	POST {base}/calls        Authorization: Bearer <api_key>   body = CallRequest   → Call (status queued)
//	GET  {base}/calls/{id}   Authorization: Bearer <api_key>                       → Call
//	result webhook → POST /hooks/shield/telephony, body = Call JSON,
//	                 X-Owletly-Signature: sha256=hex(HMAC-SHA256(webhook_secret, body))
//
// PlaceCall is idempotent per CallRequest.Ref on the gateway side (Idempotency-Key header).
// Name and credential keys of the gateway adapter.
const (
	NameGateway       = "gateway"
	CredBaseURL       = "base_url"
	CredAPIKey        = "api_key"
	CredWebhookSecret = "webhook_secret"
	CredCallerID      = "caller_id"
)

type gateway struct {
	cfg    ikit.Config
	base   string
	key    string
	secret string
	clk    clock.Clock
}

func init() {
	Register(NameGateway, func(cfg ikit.Config) (Provider, error) {
		base, err := cfg.Cred(CredBaseURL)
		if err != nil {
			return nil, err
		}
		u, perr := url.Parse(base)
		if perr != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return nil, ikit.NotConfigured("telephony.gateway", "base_url must be an http(s) URL")
		}
		clk := cfg.Clock
		if clk == nil {
			clk = clock.Real{}
		}
		return &gateway{cfg: cfg, base: strings.TrimRight(base, "/"), key: cfg.Credentials[CredAPIKey], secret: cfg.Credentials[CredWebhookSecret], clk: clk}, nil
	})
}

func (g *gateway) Name() string { return "gateway" }

func (g *gateway) do(ctx context.Context, method, path, idem string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if g.key != "" {
		req.Header.Set("Authorization", "Bearer "+g.key)
	}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	client := g.cfg.HTTP
	if client == nil {
		client = ikit.DefaultHTTPClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return ikit.Unavailable("telephony.gateway", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return ikit.Unavailable("telephony.gateway", fmt.Errorf("HTTP %d", resp.StatusCode))
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ikit.NotConfigured("telephony.gateway", fmt.Sprintf("credentials rejected (HTTP %d)", resp.StatusCode))
	case resp.StatusCode == http.StatusNotFound:
		return apperr.NotFound("call", nil)
	case resp.StatusCode == http.StatusUnprocessableEntity && quietRefusal(raw) != nil:
		return quietRefusal(raw)
	case resp.StatusCode >= 400:
		return apperr.Unprocessable("call_rejected", fmt.Sprintf("telephony gateway rejected the call (HTTP %d)", resp.StatusCode))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return ikit.Unavailable("telephony.gateway", fmt.Errorf("unexpected response: %w", err))
		}
	}
	return nil
}

// QuietHoursError is a gateway's refusal to start a call inside its own quiet hours (422 quiet_hours with retry_at;
// Owletly's gateway keeps OWLETLY_VOICE_QUIET_HOURS, which a workspace's voice_quiet_hours may not match). It is no
// attempt at the customer: shield places the same attempt again at RetryAt (BUG-1509).
type QuietHoursError struct {
	RetryAt time.Time
}

func (e *QuietHoursError) Error() string {
	return "telephony gateway: inside its quiet hours, no call before " + e.RetryAt.UTC().Format(time.RFC3339)
}

// QuietUntil reports when a call refused for the gateway's quiet hours may be placed (false: not that refusal).
func QuietUntil(err error) (time.Time, bool) {
	var q *QuietHoursError
	if errors.As(err, &q) {
		return q.RetryAt, true
	}
	return time.Time{}, false
}

// quietRefusal reads a 422 body {"code":"quiet_hours","retry_at":"<RFC 3339>"} (nil for any other refusal, or one
// without a usable retry_at: that stays a rejected call).
func quietRefusal(raw []byte) error {
	var p struct {
		Code    string `json:"code"`
		RetryAt string `json:"retry_at"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Code != "quiet_hours" {
		return nil
	}
	at, err := time.Parse(time.RFC3339, p.RetryAt)
	if err != nil {
		return nil
	}
	return &QuietHoursError{RetryAt: at}
}

func (g *gateway) PlaceCall(ctx context.Context, req CallRequest) (Call, error) {
	if strings.TrimSpace(req.To) == "" {
		return Call{}, apperr.Invalid("invalid call", apperr.Field("to", "required", "callee number is required"))
	}
	if req.From == "" {
		req.From = g.cfg.Credentials[CredCallerID]
	}
	var c Call
	if err := g.do(ctx, http.MethodPost, "/calls", req.Ref, req, &c); err != nil {
		return Call{}, err
	}
	if c.ID == "" {
		return Call{}, ikit.Unavailable("telephony.gateway", fmt.Errorf("no call id returned"))
	}
	c.Provider = "gateway"
	if c.Status == "" {
		c.Status = StatusQueued
	}
	if c.QueuedAt.IsZero() {
		c.QueuedAt = g.clk.Now()
	}
	return c, nil
}

func (g *gateway) GetCall(ctx context.Context, callID string) (Call, error) {
	var c Call
	if err := g.do(ctx, http.MethodGet, "/calls/"+url.PathEscape(callID), "", nil, &c); err != nil {
		return Call{}, err
	}
	c.Provider = "gateway"
	return c, nil
}

// ParseResultWebhook verifies the HMAC signature (required) and parses the call result.
func (g *gateway) ParseResultWebhook(body []byte, h http.Header) (Call, error) {
	if g.secret == "" {
		return Call{}, ikit.NotConfigured("telephony.gateway", "webhook_secret is required to accept results")
	}
	sig := h.Get(ikit.SignatureHeader)
	if sig == "" {
		sig = h.Get("X-Signature")
	}
	if !ikit.VerifyHex(g.secret, body, sig) {
		return Call{}, apperr.Unauthorized("invalid webhook signature")
	}
	var c Call
	if err := json.Unmarshal(body, &c); err != nil {
		return Call{}, apperr.BadRequest("invalid_payload", err.Error())
	}
	if c.ID == "" || c.Status == "" {
		return Call{}, apperr.BadRequest("invalid_payload", "id and status are required")
	}
	c.Provider = "gateway"
	return c, nil
}
