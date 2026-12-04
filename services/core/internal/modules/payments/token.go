package payments

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Return tokens: the shopper comes back from the provider page to GET /public/v1/payments/return/{token}.
// A public request has no credential and every table is under forced RLS, so the token carries the tenant —
// masked with a per-attempt keystream (neither the tenant nor the attempt is guessable or forgeable) and MACed
// with a key derived from OWLETLY_LINK_SECRET (domain-separated from checkout's link tokens). The token is a pure
// function of (attempt, tenant), so it is never stored.
//
//	byte 0      version (1)
//	bytes 1..16  attempt id
//	bytes 17..32 tenant id XOR HMAC(maskKey, version|attempt)[:16]
//	bytes 33..48 HMAC-SHA256(macKey, bytes 0..32)[:16]
//
// The token only routes the shopper; it grants nothing: the handler pulls the provider (pull-to-verify) and
// redirects to the attempt's own return URL.
const (
	returnTokenVersion = 1
	returnTokenRawLen  = 1 + 16 + 16 + 16
)

type tokenSigner struct{ macKey, maskKey []byte }

func newTokenSigner(secret string) tokenSigner {
	derive := func(label string) []byte {
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte(label))
		return m.Sum(nil)
	}
	return tokenSigner{macKey: derive("owletly/payments/return/mac/v1"), maskKey: derive("owletly/payments/return/tenant-mask/v1")}
}

func (s tokenSigner) mask(attempt uuid.UUID) []byte {
	m := hmac.New(sha256.New, s.maskKey)
	m.Write([]byte{returnTokenVersion})
	m.Write(attempt[:])
	return m.Sum(nil)[:16]
}

func (s tokenSigner) mac(body []byte) []byte {
	m := hmac.New(sha256.New, s.macKey)
	m.Write(body)
	return m.Sum(nil)[:16]
}

// issue returns the token of an attempt.
func (s tokenSigner) issue(tenant, attempt uuid.UUID) string {
	raw := make([]byte, 0, returnTokenRawLen)
	raw = append(raw, returnTokenVersion)
	raw = append(raw, attempt[:]...)
	mk := s.mask(attempt)
	for i := 0; i < 16; i++ {
		raw = append(raw, tenant[i]^mk[i])
	}
	raw = append(raw, s.mac(raw)...)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// parse verifies a token (constant time) and returns (tenant, attempt). Every failure is the same 404.
func (s tokenSigner) parse(tok string) (uuid.UUID, uuid.UUID, error) {
	bad := apperr.NotFound("payment", nil)
	if len(tok) != base64.RawURLEncoding.EncodedLen(returnTokenRawLen) {
		return uuid.Nil, uuid.Nil, bad
	}
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil || len(raw) != returnTokenRawLen || raw[0] != returnTokenVersion {
		return uuid.Nil, uuid.Nil, bad
	}
	if !hmac.Equal(raw[33:], s.mac(raw[:33])) {
		return uuid.Nil, uuid.Nil, bad
	}
	var attempt, tenant uuid.UUID
	copy(attempt[:], raw[1:17])
	mk := s.mask(attempt)
	for i := 0; i < 16; i++ {
		tenant[i] = raw[17+i] ^ mk[i]
	}
	return tenant, attempt, nil
}
