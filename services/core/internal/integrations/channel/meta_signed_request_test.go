package channel

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

func TestParseSignedRequest(t *testing.T) {
	const secret = "app-secret-0123"
	good := SignRequest(SignedRequest{Algorithm: "HMAC-SHA256", UserID: "10220000000001", IssuedAt: 1764846000}, secret)
	p, err := ParseSignedRequest(good, secret)
	if err != nil || p.UserID != "10220000000001" || p.IssuedAt != 1764846000 {
		t.Fatalf("good request: %+v %v", p, err)
	}
	// Meta's own encoding (PHP sample: base64url of the raw HMAC over the encoded payload), padding tolerated
	payload := base64.URLEncoding.EncodeToString([]byte(`{"algorithm":"HMAC-SHA256","expires":1764850000,"issued_at":1764846000,"user_id":"987654321"}`))
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	padded := base64.URLEncoding.EncodeToString(mac.Sum(nil)) + "." + payload
	if p, err := ParseSignedRequest(padded, secret); err != nil || p.UserID != "987654321" || p.Expires != 1764850000 {
		t.Fatalf("padded request: %+v %v", p, err)
	}
	sig, enc, _ := strings.Cut(good, ".")
	tampered := SignRequest(SignedRequest{Algorithm: "HMAC-SHA256", UserID: "10220000000002", IssuedAt: 1764846000}, secret)
	_, otherEnc, _ := strings.Cut(tampered, ".")
	for name, v := range map[string]string{
		"wrong secret":      SignRequest(SignedRequest{Algorithm: "HMAC-SHA256", UserID: "1", IssuedAt: 1}, "other-secret"),
		"swapped payload":   sig + "." + otherEnc,
		"no dot":            sig + enc,
		"empty":             "",
		"short signature":   "abc." + enc,
		"not base64":        "!!!." + enc,
		"algorithm none":    SignRequest(SignedRequest{Algorithm: "none", UserID: "1", IssuedAt: 1}, secret),
		"algorithm sha1":    SignRequest(SignedRequest{Algorithm: "HMAC-SHA1", UserID: "1", IssuedAt: 1}, secret),
		"no user":           SignRequest(SignedRequest{Algorithm: "HMAC-SHA256", IssuedAt: 1}, secret),
		"odd user":          SignRequest(SignedRequest{Algorithm: "HMAC-SHA256", UserID: "1 OR 1=1", IssuedAt: 1}, secret),
		"oversized":         strings.Repeat("a", 5000) + "." + enc,
		"payload not json":  signRaw("not json", secret),
		"payload json list": signRaw(`["HMAC-SHA256"]`, secret),
	} {
		if _, err := ParseSignedRequest(v, secret); err != ErrSignedRequest {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
	if _, err := ParseSignedRequest(good, ""); err != ErrSignedRequest {
		t.Error("an empty app secret verified a request")
	}
}

func signRaw(payload, secret string) string {
	enc := base64.RawURLEncoding.EncodeToString([]byte(payload))
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(enc))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) + "." + enc
}
