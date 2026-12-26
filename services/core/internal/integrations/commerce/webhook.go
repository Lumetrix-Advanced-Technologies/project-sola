package commerce

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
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

// SignTimestamped returns "t=<unix>,v1=<hex HMAC-SHA256(secret, "<t>.<body>")>" (the X-Owletly-Signature scheme
// the simulator uses, same as Stripe-Signature).
func SignTimestamped(secret string, t time.Time, body []byte) string {
	return ikit.SignTimestamped(secret, t, body)
}

// VerifyTimestamped checks a SignTimestamped header against body and the replay window (tolerance ≤ 0 =
// DefaultTolerance). ErrInvalidSignature for a missing / wrong signature, ErrSignatureExpired outside the window.
func VerifyTimestamped(header string, body []byte, secrets []string, tolerance time.Duration, now time.Time) (time.Time, error) {
	if tolerance <= 0 {
		tolerance = DefaultTolerance
	}
	at, valid, fresh := ikit.CheckTimestamped(header, body, secrets, tolerance, now)
	switch {
	case !valid:
		return time.Time{}, ErrInvalidSignature
	case !fresh:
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
