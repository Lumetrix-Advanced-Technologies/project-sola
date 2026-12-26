package billing

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Public billing links (security.md §4.3). A token is "<base64url(claims JSON)>.<base64url(MAC[:16])>" with
// MAC = HMAC-SHA256(key, claims) and key derived from OWLETLY_LINK_SECRET with a billing label (domain
// separation from checkout links and simulator tokens). It carries the tenant because a public request has no
// credential and every billing table is under forced RLS; the MAC is checked in constant time before anything
// is read, and the referenced row is then loaded inside that tenant's transaction (the invoice must still be
// open, the subscription must still have that checkout). Tokens are pure functions of their claims, so the
// same link can be re-derived (invoice pay_url) without being stored.
//
// Rotation (BUG-0479): links are signed with OWLETLY_LINK_SECRET and verified with it, then with each
// OWLETLY_LINK_SECRET_PREVIOUS (config.LinkSecrets), so an e-mailed pay link or a provider return link issued before a
// rotation keeps working while the old secret is listed.
//
//	kind pay     GET /public/v1/billing/pay/{token}      invoice → a fresh (or still-open) provider attempt
//	kind return  GET /public/v1/billing/return/{token}   the provider sends the payer back → pull, then console
const (
	tokenPay    = "pay"
	tokenReturn = "ret"
)

// Return targets.
const (
	targetInvoice      = "inv"
	targetSubscription = "sub"
)

type linkClaims struct {
	V int       `json:"v"`
	K string    `json:"k"`           // tokenPay | tokenReturn
	G string    `json:"g,omitempty"` // return target: targetInvoice | targetSubscription
	T uuid.UUID `json:"t"`           // tenant
	I uuid.UUID `json:"i"`           // invoice or subscription id
	R string    `json:"r,omitempty"` // checkout reference (subscription returns)
	E int64     `json:"e"`           // expiry, unix seconds
}

var errBadLink = apperr.NotFound("billing link", nil)

func linkKey(secret string) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("owletly/billing/link/v1"))
	return m.Sum(nil)
}

func signLink(secret string, c linkClaims) string {
	c.V = 1
	body, _ := json.Marshal(c)
	m := hmac.New(sha256.New, linkKey(secret))
	m.Write(body)
	return base64.RawURLEncoding.EncodeToString(body) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:16])
}

// parseLink verifies a token signed with one of secrets (current first); every failure (malformed, forged, wrong kind,
// expired) is the same 404.
func parseLink(secrets []string, token, kind string, now time.Time) (linkClaims, error) {
	if len(token) > 1024 {
		return linkClaims{}, errBadLink
	}
	b64, sig, ok := strings.Cut(token, ".")
	if !ok {
		return linkClaims{}, errBadLink
	}
	body, err := base64.RawURLEncoding.Strict().DecodeString(b64)
	if err != nil {
		return linkClaims{}, errBadLink
	}
	got, err := base64.RawURLEncoding.Strict().DecodeString(sig)
	if err != nil {
		return linkClaims{}, errBadLink
	}
	signed := false
	for _, secret := range secrets {
		m := hmac.New(sha256.New, linkKey(secret))
		m.Write(body)
		if hmac.Equal(got, m.Sum(nil)[:16]) {
			signed = true
			break
		}
	}
	if !signed {
		return linkClaims{}, errBadLink
	}
	var c linkClaims
	if err := json.Unmarshal(body, &c); err != nil || c.V != 1 || c.K != kind || c.T == uuid.Nil || c.I == uuid.Nil {
		return linkClaims{}, errBadLink
	}
	if now.Unix() > c.E {
		return linkClaims{}, errBadLink
	}
	return c, nil
}
