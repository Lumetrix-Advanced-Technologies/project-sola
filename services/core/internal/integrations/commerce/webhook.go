package commerce

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

// Webhook signature helpers for adapters. Every helper compares in constant time (hmac.Equal) over the RAW body;
// verify BEFORE parsing. Several secrets may be passed (rotation): any one matching verifies.

// DefaultTolerance is the replay window for timestamped signatures (connect setting webhook_replay_window_seconds
// overrides it).
const DefaultTolerance = 300 * time.Second

func mac(secret string, parts ...[]byte) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	for _, p := range parts {
		m.Write(p)
	}
	return m.Sum(nil)
}

// VerifyHMACBase64 checks a base64 HMAC-SHA256 of body (Shopify X-Shopify-Hmac-Sha256, WooCommerce
// X-WC-Webhook-Signature).
func VerifyHMACBase64(body []byte, sig string, secrets ...string) bool {
	got, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig))
	if err != nil || len(got) != sha256.Size {
		return false
	}
	ok := false
	for _, s := range secrets {
		if s != "" && hmac.Equal(got, mac(s, body)) {
			ok = true
		}
	}
	return ok
}

// SignHMACBase64 is the signer for VerifyHMACBase64 (tests, simulator).
func SignHMACBase64(secret string, body []byte) string {
	return base64.StdEncoding.EncodeToString(mac(secret, body))
}

// VerifyHMACHex checks a hex HMAC-SHA256 (optional "sha256=" prefix) of body.
func VerifyHMACHex(body []byte, sig string, secrets ...string) bool {
	got, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(sig), "sha256="))
	if err != nil || len(got) != sha256.Size {
		return false
	}
	ok := false
	for _, s := range secrets {
		if s != "" && hmac.Equal(got, mac(s, body)) {
			ok = true
		}
	}
	return ok
}

// SignTimestamped returns "t=<unix>,v1=<hex HMAC-SHA256(secret, "<t>.<body>")>" (the X-Owletly-Signature scheme
// the simulator uses, same as Stripe-Signature).
func SignTimestamped(secret string, t time.Time, body []byte) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	return "t=" + ts + ",v1=" + hex.EncodeToString(mac(secret, []byte(ts), []byte{'.'}, body))
}

// VerifyTimestamped checks a SignTimestamped header against body and the replay window (tolerance ≤ 0 =
// DefaultTolerance). ErrInvalidSignature for a missing / wrong signature, ErrSignatureExpired outside the window.
func VerifyTimestamped(header string, body []byte, secrets []string, tolerance time.Duration, now time.Time) (time.Time, error) {
	if tolerance <= 0 {
		tolerance = DefaultTolerance
	}
	var ts string
	var sigs [][]byte
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			if ts != "" {
				return time.Time{}, ErrInvalidSignature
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
		return time.Time{}, ErrInvalidSignature
	}
	matched := false
	for _, s := range secrets {
		if s == "" {
			continue
		}
		want := mac(s, []byte(ts), []byte{'.'}, body)
		for _, got := range sigs {
			if hmac.Equal(got, want) {
				matched = true
			}
		}
	}
	if !matched {
		return time.Time{}, ErrInvalidSignature
	}
	at := time.Unix(unix, 0).UTC()
	if d := now.Sub(at); d > tolerance || d < -tolerance {
		return at, ErrSignatureExpired
	}
	return at, nil
}

// WithinWindow reports whether a platform-reported event time is inside the replay window around now (for
// platforms that sign without a timestamp but put one in the body or a header).
func WithinWindow(at, now time.Time, tolerance time.Duration) bool {
	if tolerance <= 0 {
		tolerance = DefaultTolerance
	}
	d := now.Sub(at)
	return d <= tolerance && d >= -tolerance
}
