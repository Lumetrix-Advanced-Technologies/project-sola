package checkout

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"time"

	"github.com/google/uuid"
)

// Public link tokens (D-056, security.md §4.3).
//
// A token is ONE base64url string (URL-safe, no padding, 71 characters) over 53 bytes:
//
//	byte  0       version (1) — reserved for key rotation / format changes
//	bytes 1..16   link id (UUIDv7 = the "jti")
//	bytes 17..32  tenant mask  = tenant id XOR HMAC(maskKey, version|link id)[:16]
//	bytes 33..36  expiry, unix seconds, big endian (covered by the MAC)
//	bytes 37..52  MAC = HMAC-SHA256(macKey, bytes 0..36)[:16]
//
// Why the tenant travels inside the token: a public request has no credential, and every table is under
// forced row-level security, so the tenant must be known before the first query. It is masked with a
// per-link keystream, so neither the tenant id nor the order id is readable from the link (the order id is
// never in the token at all); only the server can recover it, and only after the MAC verified.
//
// The token is a pure function of (link id, tenant id, expiry) and OWLETLY_LINK_SECRET, so it is never stored
// (only its sha256 for a defence-in-depth check) and can be re-derived when the same link must be shown
// again (idempotent issue, status polling). The two sub-keys are derived with domain separation.
//
// Rotation (BUG-1001): tokens are signed with OWLETLY_LINK_SECRET and verified with it, then with each
// OWLETLY_LINK_SECRET_PREVIOUS, so a link issued before a rotation keeps working while the old secret is listed. A
// link shown again after the rotation is re-derived with the new secret, so its token no longer matches the
// fingerprint stored at issue: Derives recognises it (the same link id, tenant and expiry under a listed secret).
//
// Verification is constant time (hmac.Equal), checks the version, the MAC and the expiry, and returns the
// same opaque error for every structural failure so a caller cannot probe which part was wrong. The caller
// then loads the row (revocation, usage, token_hash) inside the tenant transaction.
const (
	tokenVersion  = 1
	tokenRawLen   = 1 + 16 + 16 + 4 + 16
	tokenMACLen   = 16
	tokenEncedLen = 71 // base64.RawURLEncoding.EncodedLen(tokenRawLen)
)

// errBadToken is the single error for malformed, forged or unsupported tokens.
var errBadToken = errors.New("checkout: invalid link token")

// errTokenExpired is returned only for a correctly signed token whose expiry has passed.
var errTokenExpired = errors.New("checkout: link token expired")

// signer derives tokens with OWLETLY_LINK_SECRET and verifies them with it and the previous secrets.
type signer struct {
	keys []linkKeys // the current secret first, then OWLETLY_LINK_SECRET_PREVIOUS (verify only)
}

// linkKeys are the two sub-keys of one secret.
type linkKeys struct {
	macKey  []byte
	maskKey []byte
}

// newSigner signs with secret and also accepts the tokens of the previous secrets (rotation, BUG-1001).
func newSigner(secret string, previous ...string) *signer {
	keysOf := func(secret string) linkKeys {
		derive := func(label string) []byte {
			m := hmac.New(sha256.New, []byte(secret))
			m.Write([]byte(label))
			return m.Sum(nil)
		}
		return linkKeys{macKey: derive("owletly/checkout/link/mac/v1"), maskKey: derive("owletly/checkout/link/tenant-mask/v1")}
	}
	s := &signer{keys: []linkKeys{keysOf(secret)}}
	for _, p := range previous {
		if p != "" && p != secret {
			s.keys = append(s.keys, keysOf(p))
		}
	}
	return s
}

func (k linkKeys) mask(linkID uuid.UUID) [16]byte {
	m := hmac.New(sha256.New, k.maskKey)
	m.Write([]byte{tokenVersion})
	m.Write(linkID[:])
	var out [16]byte
	copy(out[:], m.Sum(nil))
	return out
}

func (k linkKeys) mac(body []byte) []byte {
	m := hmac.New(sha256.New, k.macKey)
	m.Write(body)
	return m.Sum(nil)[:tokenMACLen]
}

func (k linkKeys) token(linkID, tenantID uuid.UUID, expiresAt time.Time) string {
	raw := make([]byte, tokenRawLen)
	raw[0] = tokenVersion
	copy(raw[1:17], linkID[:])
	mk := k.mask(linkID)
	for i := 0; i < 16; i++ {
		raw[17+i] = tenantID[i] ^ mk[i]
	}
	binary.BigEndian.PutUint32(raw[33:37], uint32(expiresAt.Unix()))
	copy(raw[37:], k.mac(raw[:37]))
	return base64.RawURLEncoding.EncodeToString(raw)
}

// Token builds the token for a link with the current secret. expiresAt is truncated to whole seconds (the stored
// expires_at must be truncated the same way; issue does that).
func (s *signer) Token(linkID, tenantID uuid.UUID, expiresAt time.Time) string {
	return s.keys[0].token(linkID, tenantID, expiresAt)
}

// Derives reports whether token is the token of the link (linkID, tenantID, expiresAt) under one of the secrets
// (constant time per secret): the link shown again after a rotation, whose token is not the one fingerprinted at
// issue. The expiry is part of it, so a link reissued with a new expiry never takes its old token back.
func (s *signer) Derives(token string, linkID, tenantID uuid.UUID, expiresAt time.Time) bool {
	ok := false
	for _, k := range s.keys {
		if subtle.ConstantTimeCompare([]byte(token), []byte(k.token(linkID, tenantID, expiresAt))) == 1 {
			ok = true
		}
	}
	return ok
}

// parsedToken is the content of a verified token.
type parsedToken struct {
	LinkID    uuid.UUID
	TenantID  uuid.UUID
	ExpiresAt time.Time
}

// Verify checks the structure, version and MAC (constant time, with each secret) and the expiry against now. The
// returned tenant and link id are trustworthy only when err is nil (or errTokenExpired, which is also signed).
func (s *signer) Verify(token string, now time.Time) (parsedToken, error) {
	if len(token) != tokenEncedLen {
		return parsedToken{}, errBadToken
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(raw) != tokenRawLen || raw[0] != tokenVersion {
		return parsedToken{}, errBadToken
	}
	var key *linkKeys
	for i := range s.keys { // the current secret first, then the previous ones
		if hmac.Equal(raw[37:], s.keys[i].mac(raw[:37])) {
			key = &s.keys[i]
			break
		}
	}
	if key == nil {
		return parsedToken{}, errBadToken
	}
	var p parsedToken
	copy(p.LinkID[:], raw[1:17])
	mk := key.mask(p.LinkID) // the tenant is masked with the secret that signed the token
	for i := 0; i < 16; i++ {
		p.TenantID[i] = raw[17+i] ^ mk[i]
	}
	p.ExpiresAt = time.Unix(int64(binary.BigEndian.Uint32(raw[33:37])), 0).UTC()
	if p.LinkID == uuid.Nil || p.TenantID == uuid.Nil {
		return parsedToken{}, errBadToken
	}
	if now.After(p.ExpiresAt) {
		return p, errTokenExpired
	}
	return p, nil
}

// hashToken is the stored fingerprint of a token (hex sha256).
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// tokenMatches compares a presented token with a stored fingerprint in constant time.
func tokenMatches(token, storedHash string) bool {
	return subtle.ConstantTimeCompare([]byte(hashToken(token)), []byte(storedHash)) == 1
}
