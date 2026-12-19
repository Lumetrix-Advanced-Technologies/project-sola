package try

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

// Share-link tokens follow the checkout / play scheme (D-056, D-112, security.md §4.3) with their own key
// domain, so a checkout or play token can never open a try page and vice versa.
//
// A token is ONE base64url string (no padding, 71 characters) over 53 bytes:
//
//	byte  0       version (1)
//	bytes 1..16   link id (UUIDv7)
//	bytes 17..32  tenant mask = tenant id XOR HMAC(maskKey, version|link id)[:16]
//	bytes 33..36  expiry, unix seconds, big endian (covered by the MAC)
//	bytes 37..52  MAC = HMAC-SHA256(macKey, bytes 0..36)[:16]
//
// The tenant must be known before the first query (public requests carry no credential and every table is
// under forced RLS), so it travels in the token, masked with a per-link keystream: no PII, no readable ids.
// The token is a pure function of (link id, tenant, expiry) and OWLETLY_LINK_SECRET, so it is never stored
// (only its sha256, as a defence-in-depth check) and can be re-derived to show the same link again.
const (
	tokenVersion  = 1
	tokenRawLen   = 1 + 16 + 16 + 4 + 16
	tokenMACLen   = 16
	tokenEncedLen = 71 // base64.RawURLEncoding.EncodedLen(tokenRawLen)
)

var (
	errBadToken     = errors.New("try: invalid link token")
	errTokenExpired = errors.New("try: link token expired")
)

// signer signs with OWLETLY_LINK_SECRET and verifies with it, then with each OWLETLY_LINK_SECRET_PREVIOUS
// (BUG-1001): a link issued before a rotation keeps working while the old secret is listed.
type signer struct {
	keys []linkKeys // the current secret first, then the previous ones (verify only)
}

type linkKeys struct {
	macKey  []byte
	maskKey []byte
}

func newSigner(secret string, previous ...string) *signer {
	keysOf := func(secret string) linkKeys {
		derive := func(label string) []byte {
			m := hmac.New(sha256.New, []byte(secret))
			m.Write([]byte(label))
			return m.Sum(nil)
		}
		return linkKeys{macKey: derive("owletly/try/link/mac/v1"), maskKey: derive("owletly/try/link/tenant-mask/v1")}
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

// Token builds the token of a link with the current secret. expiresAt must already be truncated to whole seconds.
func (s *signer) Token(linkID, tenantID uuid.UUID, expiresAt time.Time) string {
	return s.keys[0].token(linkID, tenantID, expiresAt)
}

// Derives reports whether token is the token of the link (linkID, tenantID, expiresAt) under one of the secrets:
// the link shown again after a rotation, re-derived with the new secret, is not the token fingerprinted at issue.
func (s *signer) Derives(token string, linkID, tenantID uuid.UUID, expiresAt time.Time) bool {
	ok := false
	for _, k := range s.keys {
		if subtle.ConstantTimeCompare([]byte(token), []byte(k.token(linkID, tenantID, expiresAt))) == 1 {
			ok = true
		}
	}
	return ok
}

type parsedToken struct {
	LinkID    uuid.UUID
	TenantID  uuid.UUID
	ExpiresAt time.Time
}

// Verify checks structure, version and MAC (constant time), then the expiry against now. The returned ids
// are trustworthy only when err is nil or errTokenExpired (the expiry is signed too).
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

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func tokenMatches(token, storedHash string) bool {
	return subtle.ConstantTimeCompare([]byte(hashToken(token)), []byte(storedHash)) == 1
}
