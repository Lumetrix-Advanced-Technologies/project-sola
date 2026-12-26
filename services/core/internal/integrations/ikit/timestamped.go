package ikit

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

// Timestamped HMAC signatures, the scheme of Stripe's Stripe-Signature header, also used by the simulators'
// X-Owletly-Signature (payment and commerce each answer with their own errors around these):
//
//	t=<unix seconds>,v1=<hex HMAC-SHA256(secret, "<t>.<raw body>")>[,v1=<another>]

// SignTimestamped returns a header value "t=<unix>,v1=<hex>" for body signed with secret at t.
func SignTimestamped(secret string, t time.Time, body []byte) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	return "t=" + ts + ",v1=" + hex.EncodeToString(timestampedMAC(secret, ts, body))
}

func timestampedMAC(secret, ts string, body []byte) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts))
	m.Write([]byte{'.'})
	m.Write(body)
	return m.Sum(nil)
}

// CheckTimestamped checks header against body with any of secrets (constant-time compare) and the signed time against
// now ± tolerance: valid is false for a missing, malformed (two timestamps among them) or non-matching signature,
// fresh false for a valid one outside the window.
func CheckTimestamped(header string, body []byte, secrets []string, tolerance time.Duration, now time.Time) (at time.Time, valid, fresh bool) {
	var ts string
	var sigs [][]byte
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			if ts != "" { // two timestamps: ambiguous, refuse
				return time.Time{}, false, false
			}
			ts = v
		case "v1":
			if b, err := hex.DecodeString(v); err == nil && len(b) == sha256.Size {
				sigs = append(sigs, b)
			}
		}
	}
	unix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || unix <= 0 || len(sigs) == 0 {
		return time.Time{}, false, false
	}
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		want := timestampedMAC(secret, ts, body)
		for _, got := range sigs {
			if hmac.Equal(got, want) {
				valid = true
			}
		}
	}
	if !valid {
		return time.Time{}, false, false
	}
	at = time.Unix(unix, 0).UTC()
	d := now.Sub(at)
	return at, true, d <= tolerance && d >= -tolerance
}
