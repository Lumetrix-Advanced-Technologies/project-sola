package auth

import (
	"encoding/base32"
	"strings"
	"testing"
	"time"
)

// RFC 6238 appendix B, SHA-1, secret "12345678901234567890": 8-digit codes 94287082 (T=59), 07081804 (T=1111111109),
// 14050471 (T=1111111111). The 6-digit codes are their last six digits.
func TestTOTPMatchesRFC6238(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	for _, c := range []struct {
		unix int64
		want string
	}{{59, "287082"}, {1111111109, "081804"}, {1111111111, "050471"}, {1234567890, "005924"}, {2000000000, "279037"}} {
		got, err := TOTPCode(secret, time.Unix(c.unix, 0))
		if err != nil || got != c.want {
			t.Errorf("T=%d: %q %v, want %q", c.unix, got, err, c.want)
		}
	}
}

func TestVerifyTOTPWindowAndReplay(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil || len(secret) != 32 {
		t.Fatalf("secret %q %v", secret, err)
	}
	now := time.Date(2026, 12, 7, 10, 0, 15, 0, time.UTC)
	code, _ := TOTPCode(secret, now)
	step, ok := VerifyTOTP(secret, code, now, 0)
	if !ok || step != TOTPStep(now) {
		t.Fatalf("current code refused: %d %v", step, ok)
	}
	// the same code again is a replay
	if _, ok := VerifyTOTP(secret, code, now, step); ok {
		t.Fatal("a code was accepted twice")
	}
	// one step of skew either way is accepted, two are not
	prev, _ := TOTPCode(secret, now.Add(-TOTPPeriod))
	if _, ok := VerifyTOTP(secret, prev, now, 0); !ok {
		t.Fatal("the previous step was refused")
	}
	old, _ := TOTPCode(secret, now.Add(-2*TOTPPeriod))
	if _, ok := VerifyTOTP(secret, old, now, 0); ok {
		t.Fatal("a code two steps old was accepted")
	}
	// spaces are tolerated; letters, short and long codes are not
	if _, ok := VerifyTOTP(secret, code[:3]+" "+code[3:], now, 0); !ok {
		t.Fatal("a spaced code was refused")
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", code + "0"} {
		if _, ok := VerifyTOTP(secret, bad, now, 0); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, ok := VerifyTOTP("not base32!", code, now, 0); ok {
		t.Fatal("a broken secret verified")
	}
}

func TestOTPAuthURLAndRecoveryCodes(t *testing.T) {
	u := OTPAuthURL("Owletly ops", "ops@owletly.com", "JBSWY3DPEHPK3PXP")
	if !strings.HasPrefix(u, "otpauth://totp/Owletly%20ops:ops@owletly.com?") || !strings.Contains(u, "secret=JBSWY3DPEHPK3PXP") ||
		!strings.Contains(u, "issuer=Owletly+ops") || !strings.Contains(u, "digits=6") {
		t.Fatalf("otpauth url %s", u)
	}
	codes, err := GenerateRecoveryCodes(RecoveryCodeCount)
	if err != nil || len(codes) != RecoveryCodeCount {
		t.Fatalf("codes %v %v", codes, err)
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if len(c) != 14 || c[4] != '-' || c[9] != '-' || seen[c] {
			t.Fatalf("code %q", c)
		}
		seen[c] = true
	}
	h := HashRecoveryCode("u1", codes[0])
	if HashRecoveryCode("u1", strings.ToUpper(strings.ReplaceAll(codes[0], "-", " "))) != h {
		t.Fatal("typed variants of a code hash differently")
	}
	if HashRecoveryCode("u2", codes[0]) == h {
		t.Fatal("the digest is not bound to the user")
	}
}
