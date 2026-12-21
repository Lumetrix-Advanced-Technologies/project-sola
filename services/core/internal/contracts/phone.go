// Owned by Platform. Consumers must not edit; request changes from the owner.

package contracts

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// ErrInvalidPhone is the sentinel for unparseable phone numbers (400).
var ErrInvalidPhone = apperr.Invalid("invalid phone number",
	apperr.Field("phone", "invalid_phone", "enter a Bangladesh mobile number like 01712345678"))

// NormalizePhone parses a Bangladesh mobile number in any common format and
// returns it in E.164 form "+8801XXXXXXXXX".
//
// Accepted: "01712345678", "8801712345678", "+8801712345678",
// "008801712345678", "1712345678" (leading 0 dropped), with spaces, dashes,
// dots or parentheses, and Bangla digits (০-৯). The operator prefix must be
// 013–019. Anything else returns ErrInvalidPhone.
func NormalizePhone(raw string) (string, error) {
	var b strings.Builder
	plus := false
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= '০' && r <= '৯':
			b.WriteRune('0' + (r - '০'))
		case r == '+' && b.Len() == 0 && !plus:
			plus = true
		case r == ' ' || r == '-' || r == '.' || r == '(' || r == ')' || r == ' ' || r == '\t':
		default:
			return "", ErrInvalidPhone
		}
	}
	d := b.String()
	switch {
	case plus && strings.HasPrefix(d, "880"):
		d = d[3:]
	case plus:
		return "", ErrInvalidPhone // a non-BD country code
	case strings.HasPrefix(d, "00880"):
		d = d[5:]
	case strings.HasPrefix(d, "880") && (len(d) == 13 || len(d) == 14):
		d = d[3:]
	}
	if len(d) == 11 && d[0] == '0' {
		d = d[1:]
	}
	// d is now the 10-digit national significant number: 1[3-9]XXXXXXXX
	if len(d) != 10 || d[0] != '1' || d[1] < '3' || d[1] > '9' {
		return "", ErrInvalidPhone
	}
	return "+880" + d, nil
}

// MustNormalizePhone panics on invalid input (tests/fixtures only).
func MustNormalizePhone(raw string) string {
	p, err := NormalizePhone(raw)
	if err != nil {
		panic(err)
	}
	return p
}

// LocalPhone renders an E.164 BD number as "01XXXXXXXXX" (display/SMS).
func LocalPhone(e164 string) string {
	if strings.HasPrefix(e164, "+880") && len(e164) == 14 {
		return "0" + e164[4:]
	}
	return e164
}

// PhoneHMAC returns hex(HMAC-SHA256(pepper, e164)) — the only phone key
// allowed in cross-tenant / network data (contract §5, ADR-0010). Never
// use a plain hash: the BD mobile space is small enough to brute-force.
func PhoneHMAC(pepper, e164 string) string {
	m := hmac.New(sha256.New, []byte(pepper))
	m.Write([]byte(e164))
	return hex.EncodeToString(m.Sum(nil))
}
