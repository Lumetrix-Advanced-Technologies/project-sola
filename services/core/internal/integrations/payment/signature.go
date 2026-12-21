package payment

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

// Timestamped HMAC signatures, the scheme of Stripe's Stripe-Signature header (and of security.md §4.2 for
// gateways we integrate), also used by the payment simulator's X-Owletly-Signature:
//
//	t=<unix seconds>,v1=<hex HMAC-SHA256(secret, "<t>.<raw body>")>[,v1=<another>]
//
// Several v1 values may be present (secret rotation); any one matching any configured secret verifies.
// Verification happens on the raw bytes BEFORE parsing; a valid signature older (or further in the future)
// than the tolerance is rejected, which bounds replays to the window. Inside the window a replay verifies
// again: the event id (Event.ID) must be persisted under a unique constraint so it is processed once.

// DefaultTolerance is the accepted |now − t| (Stripe's default: 5 minutes).
const DefaultTolerance = 300 * time.Second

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

// VerifyTimestamped checks header against body with any of secrets (constant-time compare) and the timestamp
// against now ± tolerance (tolerance ≤ 0 = DefaultTolerance). It returns ErrInvalidSignature for a missing,
// malformed or non-matching signature and ErrSignatureExpired for a valid signature outside the window.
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
			if ts != "" { // two timestamps: ambiguous, refuse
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
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		want := timestampedMAC(secret, ts, body)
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
