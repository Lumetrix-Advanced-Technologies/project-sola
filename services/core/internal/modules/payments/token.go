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
//
// Rotation (BUG-0479): tokens are issued with OWLETLY_LINK_SECRET and verified with it, then with each
// OWLETLY_LINK_SECRET_PREVIOUS, so a shopper still on the provider's page when the secret changes comes back to a
// working link. The simulator's own session tokens (integrations/payment, minutes long, simulator mode only) are not
// covered.
const (
	returnTokenVersion = 1
	returnTokenRawLen  = 1 + 16 + 16 + 16
)

type tokenSigner struct {
	macKey, maskKey []byte
	previous        []tokenSigner // verify only: earlier link secrets (rotation)
}

// newTokenSigner issues with secret and also accepts tokens of the previous secrets.
func newTokenSigner(secret string, previous ...string) tokenSigner {
	derive := func(secret, label string) []byte {
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte(label))
		return m.Sum(nil)
	}
	keys := func(secret string) tokenSigner {
		return tokenSigner{macKey: derive(secret, "owletly/payments/return/mac/v1"), maskKey: derive(secret, "owletly/payments/return/tenant-mask/v1")}
	}
	s := keys(secret)
	for _, p := range previous {
		if p != "" && p != secret {
			s.previous = append(s.previous, keys(p))
		}
	}
	return s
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
	raw, err := base64.RawURLEncoding.Strict().DecodeString(tok)
	if err != nil || len(raw) != returnTokenRawLen || raw[0] != returnTokenVersion {
		return uuid.Nil, uuid.Nil, bad
	}
	for _, k := range append([]tokenSigner{s}, s.previous...) { // current secret first, then the previous ones
		if !hmac.Equal(raw[33:], k.mac(raw[:33])) {
			continue
		}
		var attempt, tenant uuid.UUID
		copy(attempt[:], raw[1:17])
		mk := k.mask(attempt) // the tenant is masked with the secret that signed the token
		for i := 0; i < 16; i++ {
			tenant[i] = raw[17+i] ^ mk[i]
		}
		return tenant, attempt, nil
	}
	return uuid.Nil, uuid.Nil, bad
}
