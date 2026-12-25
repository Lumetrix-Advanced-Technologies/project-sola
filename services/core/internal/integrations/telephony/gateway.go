// Owned by module shield. Consumers must not edit; request changes from the owner.

package telephony

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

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
