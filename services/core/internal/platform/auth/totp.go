package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6238 TOTP is defined over HMAC-SHA1; every authenticator app expects it
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Two-step login (security.md §3.1 "MFA: TOTP for owners and platform operators"; founders' A-13, 2026-12-07).
//
// TOTP is RFC 6238 with the parameters every authenticator app supports: HMAC-SHA1, 6 digits, a 30-second step,
// a 160-bit secret shown once as base32. Verification accepts the previous, current and next step (clock skew) and
// never the same step twice (the caller stores the last accepted step). Recovery codes are 10 single-use codes of 12
// base32 characters (60 bits each), stored as SHA-256 digests bound to the user.

// TOTP parameters.
const (
	TOTPDigits     = 6
	TOTPPeriod     = 30 * time.Second
	TOTPSkewSteps  = 1
	totpSecretSize = 20
	// RecoveryCodeCount is how many recovery codes one set holds.
	RecoveryCodeCount = 10
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// ErrBadTOTPSecret is returned for a secret that is not base32.
var ErrBadTOTPSecret = errors.New("auth: invalid TOTP secret")

// GenerateTOTPSecret returns a new random secret, base32 without padding (what authenticator apps accept).
func GenerateTOTPSecret() (string, error) {
	b := make([]byte, totpSecretSize)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("auth: totp secret: %w", err)
	}
	return b32.EncodeToString(b), nil
}

func decodeSecret(secret string) ([]byte, error) {
	s := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	s = strings.TrimRight(s, "=")
	b, err := b32.DecodeString(s)
	if err != nil || len(b) < 10 {
		return nil, ErrBadTOTPSecret
	}
	return b, nil
}

// TOTPStep is the RFC 6238 time step of t.
func TOTPStep(t time.Time) int64 { return t.Unix() / int64(TOTPPeriod/time.Second) }

// hotp is RFC 4226 for one counter.
func hotp(key []byte, counter int64, digits int) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(counter))
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := (uint32(sum[off])&0x7f)<<24 | uint32(sum[off+1])<<16 | uint32(sum[off+2])<<8 | uint32(sum[off+3])
	mod := uint32(1)
	for i := 0; i < digits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, bin%mod)
}

// TOTPCode returns the code of secret at t (tests and the CLI's first check).
func TOTPCode(secret string, t time.Time) (string, error) {
	key, err := decodeSecret(secret)
	if err != nil {
		return "", err
	}
	return hotp(key, TOTPStep(t), TOTPDigits), nil
}

// VerifyTOTP checks code against secret at now, within ±TOTPSkewSteps, and refuses any step at or before lastStep
// (a code is accepted once). It returns the matched step to store as the new lastStep.
func VerifyTOTP(secret, code string, now time.Time, lastStep int64) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != TOTPDigits {
		return 0, false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	key, err := decodeSecret(secret)
	if err != nil {
		return 0, false
	}
	cur := TOTPStep(now)
	var match int64 = -1
	for d := int64(-TOTPSkewSteps); d <= TOTPSkewSteps; d++ {
		step := cur + d
		// compare every candidate (constant work), keep the newest match
		if subtle.ConstantTimeCompare([]byte(hotp(key, step, TOTPDigits)), []byte(code)) == 1 && step > lastStep {
			match = step
		}
	}
	return match, match >= 0
}

// OTPAuthURL is the otpauth:// URI an authenticator app scans (Key Uri Format): issuer and account label.
func OTPAuthURL(issuer, account, secret string) string {
	label := url.PathEscape(issuer + ":" + account)
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprint(TOTPDigits))
	q.Set("period", fmt.Sprint(int(TOTPPeriod/time.Second)))
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// GenerateRecoveryCodes returns n codes formatted "xxxx-xxxx-xxxx" (lower-case base32, 60 bits each).
func GenerateRecoveryCodes(n int) ([]string, error) {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		b := make([]byte, 8)
		if _, err := rand.Read(b); err != nil {
			return nil, fmt.Errorf("auth: recovery code: %w", err)
		}
		s := strings.ToLower(b32.EncodeToString(b))[:12]
		out = append(out, s[0:4]+"-"+s[4:8]+"-"+s[8:12])
	}
	return out, nil
}

// NormalizeRecoveryCode lower-cases a typed recovery code and drops spaces and dashes.
func NormalizeRecoveryCode(code string) string {
	r := strings.NewReplacer(" ", "", "-", "", "\t", "")
	return strings.ToLower(r.Replace(strings.TrimSpace(code)))
}

// HashRecoveryCode is the stored digest of a recovery code, bound to its user: hex(SHA-256(user ‖ 0x00 ‖ code)).
// The codes carry 60 random bits, so a fast hash is appropriate (like API keys).
func HashRecoveryCode(userID, code string) string {
	sum := sha256.Sum256([]byte(userID + "\x00" + NormalizeRecoveryCode(code)))
	return hex.EncodeToString(sum[:])
}
