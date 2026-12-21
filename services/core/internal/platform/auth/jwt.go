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
type Tokens struct {
	secret []byte
	ttl    time.Duration
	clk    clock.Clock
}

// NewTokens builds a token service. ttl <= 0 uses DefaultTTL.
func NewTokens(secret string, ttl time.Duration, clk clock.Clock) *Tokens {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if clk == nil {
		clk = clock.Real{}
	}
	return &Tokens{secret: []byte(secret), ttl: ttl, clk: clk}
}

// TokenInput describes a token to mint.
type TokenInput struct {
	UserID        uuid.UUID
	TenantID      uuid.UUID // uuid.Nil = no tenant (platform admins only)
	Roles         []string
	PlatformAdmin bool
	Name          string
	TTL           time.Duration // 0 = service default
	MFA           bool          // the session passed two-step login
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
	}
	if in.TenantID != uuid.Nil {
		c.TenantID = in.TenantID.String()
	}
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(t.secret)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("auth: sign: %w", err)
	}
	return s, exp.Truncate(time.Second), nil
}

// Verify checks signature (HS256 only), issuer and time claims.
func (t *Tokens) Verify(token string) (*Claims, error) {
	c := &Claims{}
	_, err := jwt.ParseWithClaims(token, c, func(*jwt.Token) (any, error) { return t.secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(Issuer),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(30*time.Second),
		jwt.WithTimeFunc(t.clk.Now),
	)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	if _, err := c.UserID(); err != nil {
		return nil, fmt.Errorf("%w: bad sub", ErrInvalidToken)
	}
	return c, nil
}
