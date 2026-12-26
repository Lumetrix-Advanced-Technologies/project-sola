package payment

import (
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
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
	return ikit.SignTimestamped(secret, t, body)
}

// VerifyTimestamped checks header against body with any of secrets (constant-time compare) and the timestamp
// against now ± tolerance (tolerance ≤ 0 = DefaultTolerance). It returns ErrInvalidSignature for a missing,
// malformed or non-matching signature and ErrSignatureExpired for a valid signature outside the window.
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
