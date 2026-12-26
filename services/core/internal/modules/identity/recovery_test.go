package identity

import (
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The links of email verification and password reset open the merchant console: its origin follows notify's rule
// (pay.<domain> → app.<domain>; a local or odd base gives the dev console).
func TestConsoleOrigin(t *testing.T) {
	for base, want := range map[string]string{
		"https://pay.owletly.com":        "https://app.owletly.com",
		"https://api.owletly.com/":       "https://app.owletly.com",
		"https://app.owletly.com":        "https://app.owletly.com",
		"https://owletly.com":            "https://app.owletly.com",
		"https://pay.staging.owletly.au": "https://app.staging.owletly.au",
		"https://pay.owletly.test:8443":  "https://app.owletly.test:8443",
		"http://localhost:5175":          "http://localhost:5173",
		"http://127.0.0.1:5175":          "http://localhost:5173",
		"":                               "http://localhost:5173",
		"not a url":                      "http://localhost:5173",
	} {
		if got := config.DeriveHost(base, "app", "http://localhost:5173"); got != want {
			t.Errorf("console origin of %q = %q, want %q", base, got, want)
		}
	}
}

// Link tokens: 256 random bits, base64url in the link, only the SHA-256 digest stored; anything not shaped like one
// is refused before the database is asked.
func TestLinkTokens(t *testing.T) {
	tok, digest, err := newLinkToken()
	must.NoErr(t, err)
	if len(tok) != 43 || len(digest) != 64 || digest != hashLinkToken(tok) || strings.ContainsAny(tok, "+/=") {
		t.Fatalf("token %q digest %q", tok, digest)
	}
	tok2, _, _ := newLinkToken()
	if tok2 == tok {
		t.Fatal("two tokens alike")
	}
	if !validLinkToken(tok) {
		t.Fatal("a fresh token is refused")
	}
	for _, bad := range []string{"", "short", strings.Repeat("A", 39), strings.Repeat("A", 129), strings.Repeat("A", 42) + "+", "owletly_mfa_" + strings.Repeat("A", 31) + "!"} {
		if validLinkToken(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
