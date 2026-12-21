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

type signer struct {
	macKey  []byte
	maskKey []byte
}

func newSigner(secret string) *signer {
	derive := func(label string) []byte {
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte(label))
		return m.Sum(nil)
	}
	return &signer{macKey: derive("owletly/try/link/mac/v1"), maskKey: derive("owletly/try/link/tenant-mask/v1")}
}

func (s *signer) mask(linkID uuid.UUID) [16]byte {
	m := hmac.New(sha256.New, s.maskKey)
	m.Write([]byte{tokenVersion})
	m.Write(linkID[:])
	var out [16]byte
	copy(out[:], m.Sum(nil))
	return out
}

func (s *signer) mac(body []byte) []byte {
	m := hmac.New(sha256.New, s.macKey)
	m.Write(body)
	return m.Sum(nil)[:tokenMACLen]
}

// Token builds the token of a link. expiresAt must already be truncated to whole seconds.
func (s *signer) Token(linkID, tenantID uuid.UUID, expiresAt time.Time) string {
	raw := make([]byte, tokenRawLen)
	raw[0] = tokenVersion
	copy(raw[1:17], linkID[:])
	mk := s.mask(linkID)
	for i := 0; i < 16; i++ {
		raw[17+i] = tenantID[i] ^ mk[i]
	}
	binary.BigEndian.PutUint32(raw[33:37], uint32(expiresAt.Unix()))
	copy(raw[37:], s.mac(raw[:37]))
	return base64.RawURLEncoding.EncodeToString(raw)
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
	if !hmac.Equal(raw[37:], s.mac(raw[:37])) {
		return parsedToken{}, errBadToken
	}
	var p parsedToken
	copy(p.LinkID[:], raw[1:17])
	mk := s.mask(p.LinkID)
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
