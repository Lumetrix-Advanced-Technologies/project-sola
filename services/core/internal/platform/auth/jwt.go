// Package auth holds authentication primitives: HS256 JWT access tokens,
// argon2id password hashing and Owletly API keys. Identity decides WHO gets a
// token; this package only mints and verifies.
package auth

import (
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/keyring"
)

// DefaultTTL is the access-token lifetime (identity setting session_ttl_hours overrides).
const DefaultTTL = 12 * time.Hour

// Issuer is the "iss" claim.
const Issuer = "owletly"

// ErrInvalidToken is returned for any token that fails verification.
var ErrInvalidToken = errors.New("auth: invalid token")

// Claims are Owletly access-token claims (contract §10): sub, tid, roles, pa.
type Claims struct {
	jwt.RegisteredClaims
	TenantID      string   `json:"tid,omitempty"`
	Roles         []string `json:"roles,omitempty"`
	PlatformAdmin bool     `json:"pa,omitempty"`
	Name          string   `json:"name,omitempty"`
	// MFA is set on sessions that passed two-step login (a TOTP code or a recovery code after the password).
	MFA bool `json:"mfa,omitempty"`
	// Branches narrows the session to these branch ids (httpx.BranchScope; public beta, track B2). Only testkit mints
	// it, so module tests can act as a branch-scoped member without the identity module: identity's authenticator
	// ignores it and reads the membership's branches from the database on every request. A pointer, so an empty
	// list ("scoped to no branch", as a key whose creator lost every branch) survives omitempty.
	Branches *[]string `json:"br,omitempty"`
}

// UserID parses sub.
func (c *Claims) UserID() (uuid.UUID, error) { return uuid.Parse(c.Subject) }

// Tenant parses tid (uuid.Nil when absent).
func (c *Claims) Tenant() uuid.UUID {
	if c.TenantID == "" {
		return uuid.Nil
	}
	t, err := uuid.Parse(c.TenantID)
	if err != nil {
		return uuid.Nil
	}
	return t
}

// Tokens issues and verifies access tokens.
//
// The secret is OWLETLY_JWT_SECRET as configured: one plain secret, or a ring "<kid>:<secret>,<old kid>:<old secret>"
// (keyring; beta E10). Tokens are signed with the ring's first key and carry its id in the `kid` header; a token is
// verified with the key its `kid` names, and a token without a `kid` (issued before the ring, or by a plain secret)
// with every key in turn, so a rotation keeps the sessions of the previous twelve hours alive (security.md §3.1).
type Tokens struct {
	ring keyring.Ring
	ttl  time.Duration
	clk  clock.Clock
}

// NewTokens builds a token service. ttl <= 0 uses DefaultTTL. A secret the keyring parser refuses (config.Validate
// never lets one through) is used as the one plain key, as before the rings.
func NewTokens(secret string, ttl time.Duration, clk clock.Clock) *Tokens {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if clk == nil {
		clk = clock.Real{}
	}
	ring, err := keyring.Parse(secret)
	if err != nil {
		ring = keyring.Ring{{Secret: secret}}
	}
	return &Tokens{ring: ring, ttl: ttl, clk: clk}
}

// KeyIDs lists the ring's key ids, current first ("" for a plain secret): for logs and the ops System page, never a
// secret.
func (t *Tokens) KeyIDs() []string { return t.ring.IDs() }

// TokenInput describes a token to mint.
type TokenInput struct {
	UserID        uuid.UUID
	TenantID      uuid.UUID // uuid.Nil = no tenant (platform admins only)
	Roles         []string
	PlatformAdmin bool
	Name          string
	TTL           time.Duration // 0 = service default
	MFA           bool          // the session passed two-step login
	BranchIDs     []uuid.UUID   // Claims.Branches (testkit only)
}

// Issue mints a signed token, returning it and its expiry.
func (t *Tokens) Issue(in TokenInput) (string, time.Time, error) {
	if in.UserID == uuid.Nil {
		return "", time.Time{}, errors.New("auth: user id required")
	}
	ttl := in.TTL
	if ttl <= 0 {
		ttl = t.ttl
	}
	now := t.clk.Now()
	exp := now.Add(ttl)
	c := Claims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    Issuer,
			Subject:   in.UserID.String(),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now.Add(-time.Second)),
			ExpiresAt: jwt.NewNumericDate(exp),
			ID:        ids.New().String(),
		},
		Roles:         in.Roles,
		PlatformAdmin: in.PlatformAdmin,
		Name:          in.Name,
		MFA:           in.MFA,
		Branches:      uuidStrings(in.BranchIDs),
	}
	if in.TenantID != uuid.Nil {
		c.TenantID = in.TenantID.String()
	}
	cur := t.ring.Current()
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, c)
	if cur.ID != "" {
		tok.Header["kid"] = cur.ID
	}
	s, err := tok.SignedString([]byte(cur.Secret))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("auth: sign: %w", err)
	}
	return s, exp.Truncate(time.Second), nil
}

// Verify checks signature (HS256 only, the key named by `kid`), issuer and time claims.
func (t *Tokens) Verify(token string) (*Claims, error) {
	c := &Claims{}
	keyFor := func(tok *jwt.Token) (any, error) {
		kid, _ := tok.Header["kid"].(string)
		if kid == "" {
			if len(t.ring) == 1 {
				return []byte(t.ring[0].Secret), nil
			}
			return nil, errNoKID
		}
		k, ok := t.ring.Lookup(kid)
		if !ok {
			return nil, errors.New("unknown kid")
		}
		return []byte(k.Secret), nil
	}
	err := t.parse(token, c, keyFor)
	if errors.Is(err, errNoKID) {
		// a token from before the ring: the key that signed it is one of these, the header does not say which
		for _, k := range t.ring {
			secret := []byte(k.Secret)
			if err = t.parse(token, c, func(*jwt.Token) (any, error) { return secret, nil }); err == nil {
				break
			}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	if _, err := c.UserID(); err != nil {
		return nil, fmt.Errorf("%w: bad sub", ErrInvalidToken)
	}
	return c, nil
}

var errNoKID = errors.New("no kid")

func (t *Tokens) parse(token string, c *Claims, keyFor jwt.Keyfunc) error {
	*c = Claims{}
	_, err := jwt.ParseWithClaims(token, c, keyFor,
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(Issuer),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(30*time.Second),
		jwt.WithTimeFunc(t.clk.Now),
	)
	return err
}

// uuidStrings renders ids for a claim (nil for none; an empty list stays an empty list).
func uuidStrings(ids []uuid.UUID) *[]string {
	if ids == nil {
		return nil
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return &out
}

// BranchIDs parses the br claim: nil when absent (every branch), else the ids (an unparsable id is dropped).
func (c *Claims) BranchIDs() []uuid.UUID {
	if c.Branches == nil {
		return nil
	}
	out := make([]uuid.UUID, 0, len(*c.Branches))
	for _, s := range *c.Branches {
		if id, err := uuid.Parse(s); err == nil {
			out = append(out, id)
		}
	}
	return out
}
