// Owned by module shield. Consumers must not edit; request changes from the owner.

package courier

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// HookTokenHeader carries a webhook token that a provider puts in the callback URL query
// (?token=...); shield's hook handler copies it here so adapters can verify it.
const HookTokenHeader = "X-Owletly-Hook-Token"

// call performs a JSON request. 5xx / transport errors are ikit.ErrUnavailable (retryable);
// 4xx are returned as apperr with the provider message (never the credentials).
func call(ctx context.Context, client *http.Client, provider, method, url string, hdr map[string]string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if client == nil {
		client = ikit.DefaultHTTPClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return ikit.Unavailable(provider, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return ikit.Unavailable(provider, fmt.Errorf("HTTP %d", resp.StatusCode))
	case resp.StatusCode == http.StatusNotFound:
		return apperr.NotFound(provider+" resource", nil)
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ikit.NotConfigured(provider, fmt.Sprintf("credentials rejected (HTTP %d)", resp.StatusCode))
	case resp.StatusCode >= 400:
		return apperr.Unprocessable("courier_rejected", fmt.Sprintf("%s rejected the request (HTTP %d): %s", provider, resp.StatusCode, providerMessage(raw)))
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return ikit.Unavailable(provider, fmt.Errorf("unexpected response: %w", err))
	}
	return nil
}

func providerMessage(raw []byte) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		for _, k := range []string{"message", "error", "errors", "msg"} {
			if v, ok := m[k]; ok {
				s := fmt.Sprint(v)
				if len(s) > 200 {
					s = s[:200]
				}
				return s
			}
		}
	}
	return "no detail"
}

// tokenEqual compares a presented webhook token with the configured one in constant time.
func tokenEqual(got, want string) bool {
	got, want = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(got), "Bearer ")), strings.TrimSpace(want)
	return want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// taka renders minor units as a decimal amount ("1380.00" → 1380.0) for APIs that take taka.
func taka(minor int64) float64 { return float64(minor) / 100 }

// minorOf parses a provider amount (number or string, in taka) into minor units.
func minorOf(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x*100 + 0.5)
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err == nil {
			return int64(f*100 + 0.5)
		}
	case json.Number:
		f, _ := x.Float64()
		return int64(f*100 + 0.5)
	}
	return 0
}

// parseTime accepts the timestamp formats Bangladeshi courier APIs use.
func parseTime(s string, def time.Time) time.Time {
	for _, f := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05.000000Z", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(f, strings.TrimSpace(s)); err == nil {
			return t.UTC()
		}
	}
	return def
}

func baseURL(cfg ikit.Config, def string) string {
	if b := strings.TrimSpace(cfg.Credentials["base_url"]); b != "" {
		return strings.TrimRight(b, "/")
	}
	if cfg.BaseURL != "" {
		return strings.TrimRight(cfg.BaseURL, "/")
	}
	return def
}

func localPhone(e164 string) string {
	if strings.HasPrefix(e164, "+880") {
		return "0" + e164[4:]
	}
	return strings.TrimPrefix(e164, "+")
}

// idString renders a provider id that may arrive as a JSON number (float64) without exponent notation.
func idString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case string:
		return x
	}
	return fmt.Sprint(v)
}
