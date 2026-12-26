// Owned by module shield. Consumers must not edit; request changes from the owner.

package courier

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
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

// call performs a JSON request. 5xx / transport errors, and a 2xx whose answer cannot be read, are
// ikit.ErrUnavailable (retryable); 4xx are returned as apperr with the provider message (never the credentials). An
// outage after the request may have reached the courier (a transport error once it was sent, a 5xx, a 2xx that cannot
// be read) is marked reached: a booking it ends may have been made (BookingUnknown).
func call(ctx context.Context, client *http.Client, provider, method, url string, hdr map[string]string, in, out any) error {
	req, err := ikit.NewRequest(ctx, ikit.Request{Method: method, URL: url, JSON: in, Accept: ikit.JSONType, Header: hdr})
	if err != nil {
		return err
	}
	resp, err := ikit.Do(client, req, 1<<20)
	if err != nil {
		if ikit.NotSent(err) {
			return ikit.Unavailable(provider, err)
		}
		return reached{ikit.Unavailable(provider, err)}
	}
	if resp.Status >= 500 {
		return reached{ikit.Unavailable(provider, fmt.Errorf("HTTP %d", resp.Status))}
	}
	if err := ikit.Outage(provider, provider, resp.Status); err != nil { // 429: throttled before it was processed
		return err
	}
	switch {
	case resp.Status == http.StatusNotFound:
		return apperr.NotFound(provider+" resource", nil)
	case resp.Status >= 400:
		return apperr.Unprocessable("courier_rejected", fmt.Sprintf("%s rejected the request (HTTP %d): %s", provider, resp.Status, providerMessage(resp.Body)))
	}
	if out == nil {
		return nil
	}
	// a 2xx we cannot read (cut off, empty) is an outage, never an empty answer: the courier may have booked the
	// parcel, which an empty answer reads as refused ("no detail"), and a track as no status (compaction F5)
	if err := resp.Unreadable(); err != nil {
		return reached{ikit.Unavailable(provider, err)}
	}
	if err := json.Unmarshal(resp.Body, out); err != nil {
		return reached{ikit.Unavailable(provider, fmt.Errorf("unexpected response: %w", err))}
	}
	return nil
}

// reached marks an outage (ikit.ErrUnavailable, still matched by errors.Is) after the request may have reached the
// courier.
type reached struct{ error }

func (e reached) Unwrap() error { return e.error }

// BookingUnknown reports whether a failed CreateParcel may have booked the parcel: its booking request may have reached
// the courier, whose answer was lost (BUG-1565). Shield records such a booking as unknown and settles it with
// FindParcel or by an operator, never by booking the order again under another ref.
func BookingUnknown(err error) bool { return errors.As(err, new(reached)) }

// notReached is err without the reached mark: a call made before the booking (Pathao's token grant) never books.
func notReached(err error) error {
	if r, ok := err.(reached); ok {
		return r.error
	}
	return err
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

// parseTime accepts the timestamp formats Bangladeshi courier APIs use.
func parseTime(s string, def time.Time) time.Time {
	for _, f := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02T15:04:05.000000Z", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(f, strings.TrimSpace(s)); err == nil {
			return t.UTC()
		}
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
