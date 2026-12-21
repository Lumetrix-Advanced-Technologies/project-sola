package try

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

const testSecret = "unit-test-link-secret-0123456789abcdef"

func TestTokenRoundTrip(t *testing.T) {
	s := newSigner(testSecret)
	link, tenant := uuid.New(), uuid.New()
	exp := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	tok := s.Token(link, tenant, exp)

	if len(tok) != tokenEncedLen {
		t.Fatalf("token length = %d, want %d", len(tok), tokenEncedLen)
	}
	if strings.ContainsAny(tok, "+/=") {
		t.Fatalf("token is not URL safe: %q", tok)
	}
	if again := s.Token(link, tenant, exp); again != tok {
		t.Fatal("a token must be a pure function of (link, tenant, expiry): re-deriving it changed it")
	}
	p, err := s.Verify(tok, exp.Add(-time.Hour))
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if p.LinkID != link || p.TenantID != tenant || !p.ExpiresAt.Equal(exp) {
		t.Fatalf("parsed = %+v", p)
	}
	if !tokenMatches(tok, hashToken(tok)) || tokenMatches(tok, hashToken(tok+"x")) || tokenMatches(tok, "") {
		t.Fatal("tokenMatches is wrong")
	}
	if len(hashToken(tok)) != 64 {
		t.Fatalf("token hash = %q", hashToken(tok))
	}
}

func TestTokenHidesIDs(t *testing.T) {
	s := newSigner(testSecret)
	link, tenant := uuid.New(), uuid.New()
	tok := s.Token(link, tenant, time.Now().Add(time.Hour).Truncate(time.Second))
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, tenant[:]) {
		t.Fatal("the tenant id is readable inside the token")
	}
	if strings.Contains(tok, strings.ReplaceAll(tenant.String(), "-", "")) {
		t.Fatal("the tenant id appears in the token text")
	}
	// the same tenant under two links gives different mask bytes (a per-link keystream, not a constant tag)
	other := s.Token(uuid.New(), tenant, time.Now().Add(time.Hour).Truncate(time.Second))
	rawOther, _ := base64.RawURLEncoding.DecodeString(other)
	if bytes.Equal(raw[17:33], rawOther[17:33]) {
		t.Fatal("the tenant mask repeats across links")
	}
}

func TestTokenRejectsTampering(t *testing.T) {
	s := newSigner(testSecret)
	link, tenant := uuid.New(), uuid.New()
	exp := time.Now().Add(time.Hour).Truncate(time.Second)
	tok := s.Token(link, tenant, exp)
	raw, _ := base64.RawURLEncoding.DecodeString(tok)

	// flipping any single bit anywhere (version, link, mask, expiry, MAC) must invalidate the token
	for i := 0; i < len(raw); i++ {
		for bit := 0; bit < 8; bit++ {
			mut := append([]byte(nil), raw...)
			mut[i] ^= 1 << bit
			if _, err := s.Verify(base64.RawURLEncoding.EncodeToString(mut), time.Now()); err == nil {
				t.Fatalf("bit %d of byte %d flipped and the token still verified", bit, i)
			}
		}
	}
}

func TestTokenRejectsMalformed(t *testing.T) {
	s := newSigner(testSecret)
	tok := s.Token(uuid.New(), uuid.New(), time.Now().Add(time.Hour).Truncate(time.Second))
	cases := map[string]string{
		"empty":        "",
		"short":        tok[:70],
		"long":         tok + "A",
		"padded":       tok[:70] + "=",
		"standard b64": tok[:5] + "+" + tok[6:], // '+' belongs to the standard alphabet, not the URL-safe one
		"spaces":       strings.Repeat(" ", tokenEncedLen),
		"garbage":      strings.Repeat("!", tokenEncedLen),
		"uuid":         uuid.NewString(),
	}
	for name, c := range cases {
		if _, err := s.Verify(c, time.Now()); err != errBadToken {
			t.Errorf("%s: err = %v, want errBadToken", name, err)
		}
	}
	// non-canonical base64 (the two padding bits of the last character set) decodes to the same bytes and must
	// not be accepted as an alias of a valid token
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	idx := strings.IndexByte(alphabet, tok[len(tok)-1])
	alias := tok[:len(tok)-1] + string(alphabet[idx^1])
	if _, err := s.Verify(alias, time.Now()); err != errBadToken {
		t.Errorf("a non-canonical alias of the token verified: %v", err)
	}
}

func TestTokenWrongSecretAndDomain(t *testing.T) {
	a, b := newSigner(testSecret), newSigner(testSecret+"-other")
	link, tenant := uuid.New(), uuid.New()
	exp := time.Now().Add(time.Hour).Truncate(time.Second)
	tok := a.Token(link, tenant, exp)
	if _, err := b.Verify(tok, time.Now()); err != errBadToken {
		t.Fatalf("a token signed with another secret verified: %v", err)
	}
	// a token minted under another module's key domain (checkout, play) over the same secret cannot open a
	// try page: the derivation labels differ
	derive := func(label string) []byte {
		m := hmac.New(sha256.New, []byte(testSecret))
		m.Write([]byte(label))
		return m.Sum(nil)
	}
	foreign := &signer{keys: []linkKeys{{macKey: derive("owletly/checkout/link/mac/v1"), maskKey: derive("owletly/checkout/link/tenant-mask/v1")}}}
	if _, err := a.Verify(foreign.Token(link, tenant, exp), time.Now()); err != errBadToken {
		t.Fatalf("a token from another module's key domain opened a try page: %v", err)
	}
}

// BUG-1001: a share link issued before OWLETLY_LINK_SECRET was rotated verifies while the old secret is listed in
// OWLETLY_LINK_SECRET_PREVIOUS (and only then); new links are signed with the new secret; Derives recognises the
// link re-derived under any listed secret for the same id, tenant and expiry.
func TestTokenVerifiesWithPreviousSecret(t *testing.T) {
	link, tenant := uuid.New(), uuid.New()
	exp := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	newSecret := testSecret + "-after-the-rotation"
	old := newSigner(testSecret).Token(link, tenant, exp)
	rotated := newSigner(newSecret, testSecret)
	if p, err := rotated.Verify(old, exp.Add(-time.Hour)); err != nil || p.LinkID != link || p.TenantID != tenant {
		t.Fatalf("an old link after the rotation: %+v %v", p, err)
	}
	cur := rotated.Token(link, tenant, exp)
	if cur != newSigner(newSecret).Token(link, tenant, exp) {
		t.Fatal("new links must be signed with the current secret")
	}
	if _, err := newSigner(newSecret).Verify(old, exp.Add(-time.Hour)); err != errBadToken {
		t.Fatalf("the old secret dropped: %v", err)
	}
	if !rotated.Derives(old, link, tenant, exp) || !rotated.Derives(cur, link, tenant, exp) || rotated.Derives(cur, link, tenant, exp.Add(time.Hour)) {
		t.Fatal("Derives must accept the link under each listed secret, for its own expiry only")
	}
}

func TestTokenExpiry(t *testing.T) {
	s := newSigner(testSecret)
	link, tenant := uuid.New(), uuid.New()
	exp := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	tok := s.Token(link, tenant, exp)

	if _, err := s.Verify(tok, exp); err != nil {
		t.Fatalf("valid exactly at expiry (the link row decides the boundary): %v", err)
	}
	p, err := s.Verify(tok, exp.Add(time.Second))
	if err != errTokenExpired {
		t.Fatalf("err = %v, want errTokenExpired", err)
	}
	// an expired token still reports the (authentic) ids so the caller can say "expired" rather than "unknown"
	if p.LinkID != link || p.TenantID != tenant {
		t.Fatalf("expired parse lost the ids: %+v", p)
	}
	// the expiry is covered by the MAC: extending it by hand breaks the token
	raw, _ := base64.RawURLEncoding.DecodeString(tok)
	raw[36]++ // +1 second
	if _, err := s.Verify(base64.RawURLEncoding.EncodeToString(raw), exp.Add(time.Hour)); err != errBadToken {
		t.Fatalf("an edited expiry verified: %v", err)
	}
}

func TestTokenNilIDs(t *testing.T) {
	s := newSigner(testSecret)
	exp := time.Now().Add(time.Hour).Truncate(time.Second)
	if _, err := s.Verify(s.Token(uuid.Nil, uuid.New(), exp), time.Now()); err != errBadToken {
		t.Errorf("nil link id accepted: %v", err)
	}
	if _, err := s.Verify(s.Token(uuid.New(), uuid.Nil, exp), time.Now()); err != errBadToken {
		t.Errorf("nil tenant id accepted: %v", err)
	}
}
