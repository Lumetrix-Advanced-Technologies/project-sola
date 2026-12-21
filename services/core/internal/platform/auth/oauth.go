package auth

import (
	"crypto/rand"
	"errors"
	"strings"
)

// OAuth 2.1 tokens of Owletly's authorization server for AI assistants (identity oauth*.go; open-platform.md §4.4):
// opaque random strings, recognisable by prefix so a leaked one is easy to spot and revoke, stored only as
// hex(sha256). An access token works only on the MCP server (/mcp) it was issued for; a refresh token only at the
// token endpoint, once (rotation).
const (
	OAuthAccessTokenPrefix  = "owletly_at_"
	OAuthRefreshTokenPrefix = "owletly_rt_"
	OAuthCodePrefix         = "owletly_ac_"
)

// OAuthToken is a freshly generated token: Secret goes to the client once, Hash is stored.
type OAuthToken struct {
	Secret string
	Hash   string
}

// GenerateOAuthToken creates prefix + 43 base62 characters from 32 random bytes.
func GenerateOAuthToken(prefix string) (OAuthToken, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return OAuthToken{}, err
	}
	s := prefix + encodeBase62(b)
	return OAuthToken{Secret: s, Hash: HashAPIKey(s)}, nil
}

// IsOAuthAccessToken reports whether s looks like an Owletly OAuth access token.
func IsOAuthAccessToken(s string) bool { return strings.HasPrefix(s, OAuthAccessTokenPrefix) }

// ValidateOAuthTokenFormat checks prefix, length and alphabet (before any database work).
func ValidateOAuthTokenFormat(prefix, s string) error {
	if !strings.HasPrefix(s, prefix) {
		return errors.New("auth: wrong token type")
	}
	body := strings.TrimPrefix(s, prefix)
	if len(body) != apiKeyBodyLen {
		return errors.New("auth: bad token length")
	}
	for _, r := range body {
		if !strings.ContainsRune(base62, r) {
			return errors.New("auth: bad token alphabet")
		}
	}
	return nil
}
