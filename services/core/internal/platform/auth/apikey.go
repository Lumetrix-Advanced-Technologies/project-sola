package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
)

// APIKeyPrefix starts every Owletly secret key.
const APIKeyPrefix = "owletly_sk_"

const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// apiKeyBodyLen is the base62 length of 32 random bytes (ceil(256/log2(62)) = 43).
const apiKeyBodyLen = 43

// APIKey is a freshly generated key. Secret is shown to the user ONCE;
// only Hash and Prefix are stored.
type APIKey struct {
	Secret string // owletly_sk_<43 base62 chars>
	Prefix string // display prefix, e.g. "owletly_sk_3fZk9Q" (first 6 body chars)
	Hash   string // hex sha256(secret)
}

// GenerateAPIKey creates a key from 32 random bytes encoded base62.
func GenerateAPIKey() (APIKey, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return APIKey{}, err
	}
	body := encodeBase62(b)
	secret := APIKeyPrefix + body
	return APIKey{Secret: secret, Prefix: APIKeyPrefix + body[:6], Hash: HashAPIKey(secret)}, nil
}

// HashAPIKey returns hex(sha256(secret)). API keys are high-entropy random
// strings, so a fast hash is appropriate (unlike passwords).
func HashAPIKey(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// IsAPIKey reports whether s looks like a Owletly API key.
func IsAPIKey(s string) bool { return strings.HasPrefix(s, APIKeyPrefix) }

// ValidateAPIKeyFormat checks prefix, length and alphabet.
func ValidateAPIKeyFormat(s string) error {
	if !IsAPIKey(s) {
		return errors.New("auth: not a owletly api key")
	}
	body := strings.TrimPrefix(s, APIKeyPrefix)
	if len(body) != apiKeyBodyLen {
		return errors.New("auth: bad api key length")
	}
	for _, r := range body {
		if !strings.ContainsRune(base62, r) {
			return errors.New("auth: bad api key alphabet")
		}
	}
	return nil
}

func encodeBase62(b []byte) string {
	n := new(big.Int).SetBytes(b)
	base := big.NewInt(62)
	mod := new(big.Int)
	out := make([]byte, 0, apiKeyBodyLen)
	for n.Sign() > 0 {
		n.DivMod(n, base, mod)
		out = append(out, base62[mod.Int64()])
	}
	for len(out) < apiKeyBodyLen {
		out = append(out, '0')
	}
	// reverse
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out)
}
