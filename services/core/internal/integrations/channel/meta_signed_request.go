package channel

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

// Meta signed requests (Facebook Login "Data Deletion Request Callback" and "Deauthorize Callback URL"; App
// Dashboard → App settings → Advanced / Facebook Login → Settings, read 2026-12-04): Meta POSTs a form field
// signed_request = "<signature>.<payload>", both base64url without padding. The payload is JSON with "algorithm":
// "HMAC-SHA256", the app-scoped "user_id", "issued_at" (and "expires"); the signature is HMAC-SHA256 of the encoded
// payload keyed with the app secret.

// SignedRequest is a verified signed_request payload. UserID is the app-scoped Facebook user id: personal data —
// never log or store it in clear.
type SignedRequest struct {
	Algorithm string `json:"algorithm"`
	UserID    string `json:"user_id"`
	IssuedAt  int64  `json:"issued_at"`
	Expires   int64  `json:"expires,omitempty"`
}

// ErrSignedRequest is the one error of ParseSignedRequest (no detail: which part failed is not revealed).
var ErrSignedRequest = errors.New("meta: invalid signed_request")

var userIDRe = regexp.MustCompile(`^[0-9A-Za-z_-]{1,64}$`)

const maxSignedRequest = 4096

// ParseSignedRequest verifies signed with appSecret in constant time and returns its payload. It refuses an empty
// secret, a malformed value, an algorithm other than HMAC-SHA256 and a payload without a plausible user id.
func ParseSignedRequest(signed, appSecret string) (SignedRequest, error) {
	signed = strings.TrimSpace(signed)
	if appSecret == "" || signed == "" || len(signed) > maxSignedRequest {
		return SignedRequest{}, ErrSignedRequest
	}
	encSig, encPayload, ok := strings.Cut(signed, ".")
	if !ok || encSig == "" || encPayload == "" {
		return SignedRequest{}, ErrSignedRequest
	}
	sig, err := b64url(encSig)
	if err != nil || len(sig) != sha256.Size {
		return SignedRequest{}, ErrSignedRequest
	}
	mac := hmac.New(sha256.New, []byte(appSecret))
	mac.Write([]byte(encPayload))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return SignedRequest{}, ErrSignedRequest
	}
	raw, err := b64url(encPayload)
	if err != nil {
		return SignedRequest{}, ErrSignedRequest
	}
	var p SignedRequest
	if err := json.Unmarshal(raw, &p); err != nil {
		return SignedRequest{}, ErrSignedRequest
	}
	if !strings.EqualFold(p.Algorithm, "HMAC-SHA256") || !userIDRe.MatchString(p.UserID) || p.IssuedAt < 0 {
		return SignedRequest{}, ErrSignedRequest
	}
	return p, nil
}

// SignRequest builds a signed_request the way Meta does (tests and the simulator).
func SignRequest(payload SignedRequest, appSecret string) string {
	b, _ := json.Marshal(payload)
	enc := base64.RawURLEncoding.EncodeToString(b)
	mac := hmac.New(sha256.New, []byte(appSecret))
	mac.Write([]byte(enc))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) + "." + enc
}

// b64url decodes base64url with or without padding.
func b64url(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}
