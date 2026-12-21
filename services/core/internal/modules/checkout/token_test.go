package checkout

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var (
	t0      = time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	secretA = "dev-only-insecure-link-secret-change-me-000"
	secretB = "another-secret-another-secret-0000000000"
)

func TestTokenRoundTrip(t *testing.T) {
	s := newSigner(secretA)
	link, tenant := uuid.New(), uuid.New()
	exp := t0.Add(72 * time.Hour)
	tok := s.Token(link, tenant, exp)

	if len(tok) != tokenEncedLen {
		t.Fatalf("token length = %d, want %d", len(tok), tokenEncedLen)
	}
	if strings.ContainsAny(tok, "+/=.") {
		t.Fatalf("token is not URL-safe: %q", tok)
	}
	got, err := s.Verify(tok, t0)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if got.LinkID != link || got.TenantID != tenant || !got.ExpiresAt.Equal(exp) {
		t.Fatalf("parsed = %+v, want link %s tenant %s exp %s", got, link, tenant, exp)
	}
	if again := s.Token(link, tenant, exp); again != tok {
		t.Fatal("the token must be a pure function of (link, tenant, expiry): it is re-derived, never stored")
	}
}

// The task: "never expose order ids or tenant ids in clear". Neither the tenant uuid bytes nor the link's
// own bytes XOR-ed trivially may be recoverable without the key; the order id is not in the token at all.
func TestTokenHidesTenantAndOrder(t *testing.T) {
	s := newSigner(secretA)
	tenant, link := uuid.New(), uuid.New()
	tok := s.Token(link, tenant, t0.Add(time.Hour))
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, tenant[:]) {
		t.Fatal("tenant id appears in clear in the token")
	}
	if strings.Contains(tok, tenant.String()) || strings.Contains(tok, strings.ReplaceAll(tenant.String(), "-", "")) {
		t.Fatal("tenant id appears as text in the token")
	}
	// two links of the same tenant must not share the tenant mask (per-link keystream)
	other := s.Token(uuid.New(), tenant, t0.Add(time.Hour))
	raw2, _ := base64.RawURLEncoding.DecodeString(other)
	if bytes.Equal(raw[17:33], raw2[17:33]) {
		t.Fatal("the tenant mask repeats across links: it must depend on the link id")
	}
}

func TestTokenRejectsTampering(t *testing.T) {
	s := newSigner(secretA)
	tok := s.Token(uuid.New(), uuid.New(), t0.Add(time.Hour))
	raw, _ := base64.RawURLEncoding.DecodeString(tok)

	// flipping any single bit anywhere in the token invalidates it
	for i := 0; i < len(raw)*8; i++ {
		mut := bytes.Clone(raw)
		mut[i/8] ^= 1 << (i % 8)
		enc := base64.RawURLEncoding.EncodeToString(mut)
		if _, err := s.Verify(enc, t0); !errors.Is(err, errBadToken) {
			t.Fatalf("bit %d flipped: err = %v, want errBadToken", i, err)
		}
	}
	for name, bad := range map[string]string{
		"empty":      "",
		"short":      tok[:len(tok)-1],
		"long":       tok + "A",
		"padding":    tok[:len(tok)-1] + "=",
		"not base64": strings.Repeat("!", tokenEncedLen),
		"dotted":     tok[:30] + "." + tok[31:],
	} {
		if _, err := s.Verify(bad, t0); !errors.Is(err, errBadToken) {
			t.Errorf("%s: err = %v, want errBadToken", name, err)
		}
	}
	// a token signed with another secret
	if _, err := newSigner(secretB).Verify(tok, t0); !errors.Is(err, errBadToken) {
		t.Errorf("foreign secret accepted: %v", err)
	}
	// an unsupported version
	v := bytes.Clone(raw)
	v[0] = 2
	if _, err := s.Verify(base64.RawURLEncoding.EncodeToString(v), t0); !errors.Is(err, errBadToken) {
		t.Errorf("unknown version accepted: %v", err)
	}
}

func TestTokenExpiryBoundary(t *testing.T) {
	s := newSigner(secretA)
	exp := t0.Add(time.Hour)
	tok := s.Token(uuid.New(), uuid.New(), exp)
	cases := []struct {
		name string
		now  time.Time
		want error
	}{
		{"well before", t0, nil},
		{"one second before", exp.Add(-time.Second), nil},
		{"exactly at expiry", exp, nil}, // the DB row (expires_at <= now) is the authority at the boundary
		{"one second after", exp.Add(time.Second), errTokenExpired},
		{"long after", exp.Add(24 * time.Hour), errTokenExpired},
	}
	for _, c := range cases {
		_, err := s.Verify(tok, c.now)
		if !errors.Is(err, c.want) && !(c.want == nil && err == nil) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	// an expired token is still authentic: the tenant and link are returned so the page can say "expired"
	p, err := s.Verify(tok, exp.Add(time.Hour))
	if !errors.Is(err, errTokenExpired) || p.LinkID == uuid.Nil || p.TenantID == uuid.Nil {
		t.Fatalf("expired token = %+v, %v", p, err)
	}
}

func TestTokenExpiryIsSignedAndTruncatedToSeconds(t *testing.T) {
	s := newSigner(secretA)
	link, tenant := uuid.New(), uuid.New()
	a := s.Token(link, tenant, t0.Add(1500*time.Millisecond))
	b := s.Token(link, tenant, t0.Add(1900*time.Millisecond))
	if a != b {
		t.Fatal("sub-second differences must not change the token (expiry is whole seconds)")
	}
	if a == s.Token(link, tenant, t0.Add(2*time.Second)) {
		t.Fatal("a different expiry must produce a different token")
	}
	// moving the expiry inside an existing token (extending a link) must break the MAC
	raw, _ := base64.RawURLEncoding.DecodeString(a)
	raw[36]++
	if _, err := s.Verify(base64.RawURLEncoding.EncodeToString(raw), t0); !errors.Is(err, errBadToken) {
		t.Fatalf("extended expiry accepted: %v", err)
	}
}

func TestTokenMatchesFingerprint(t *testing.T) {
	s := newSigner(secretA)
	tok := s.Token(uuid.New(), uuid.New(), t0.Add(time.Hour))
	other := s.Token(uuid.New(), uuid.New(), t0.Add(time.Hour))
	h := hashToken(tok)
	if len(h) != 64 {
		t.Fatalf("hash length %d", len(h))
	}
	if !tokenMatches(tok, h) || tokenMatches(other, h) || tokenMatches(tok, "") {
		t.Fatal("tokenMatches must accept only the issued token")
	}
}

// BUG-1001: after OWLETLY_LINK_SECRET is rotated with the old secret in OWLETLY_LINK_SECRET_PREVIOUS, a token signed
// before the rotation still verifies (tenant unmasked with the old secret), new tokens are signed with the new
// secret, and a secret that is not listed verifies nothing. Derives recognises the same link re-derived under any
// listed secret, never another expiry or tenant.
func TestTokenVerifiesWithPreviousSecret(t *testing.T) {
	link, tenant := uuid.New(), uuid.New()
	exp := t0.Add(time.Hour)
	old := newSigner(secretA).Token(link, tenant, exp)

	rotated := newSigner(secretB, secretA, "", secretB) // empty and repeated entries are ignored
	if len(rotated.keys) != 2 {
		t.Fatalf("keys = %d, want 2", len(rotated.keys))
	}
	p, err := rotated.Verify(old, t0)
	if err != nil || p.LinkID != link || p.TenantID != tenant || !p.ExpiresAt.Equal(exp) {
		t.Fatalf("old token after the rotation: %+v %v", p, err)
	}
	if _, err := rotated.Verify(old, exp.Add(time.Second)); !errors.Is(err, errTokenExpired) {
		t.Fatalf("expired old token: %v", err)
	}
	cur := rotated.Token(link, tenant, exp)
	if cur == old || cur != newSigner(secretB).Token(link, tenant, exp) {
		t.Fatal("new tokens must be signed with the current secret")
	}
	if _, err := newSigner(secretA).Verify(cur, t0); !errors.Is(err, errBadToken) {
		t.Fatalf("a new token verified with the old secret alone: %v", err)
	}
	if _, err := newSigner(secretB).Verify(old, t0); !errors.Is(err, errBadToken) {
		t.Fatalf("the old secret dropped: %v", err)
	}
	if !rotated.Derives(old, link, tenant, exp) || !rotated.Derives(cur, link, tenant, exp) {
		t.Fatal("Derives must accept the link under each listed secret")
	}
	if rotated.Derives(old, link, tenant, exp.Add(time.Hour)) || rotated.Derives(cur, link, uuid.New(), exp) ||
		rotated.Derives(cur, uuid.New(), tenant, exp) || newSigner(secretB).Derives(old, link, tenant, exp) {
		t.Fatal("Derives must bind the link id, tenant, expiry and a listed secret")
	}
}

func FuzzTokenVerify(f *testing.F) {
	s := newSigner(secretA)
	f.Add(s.Token(uuid.New(), uuid.New(), t0.Add(time.Hour)))
	f.Add("")
	f.Add(strings.Repeat("A", tokenEncedLen))
	f.Fuzz(func(t *testing.T, tok string) {
		p, err := s.Verify(tok, t0)
		if err == nil && (p.LinkID == uuid.Nil || p.TenantID == uuid.Nil) {
			t.Fatalf("accepted %q with empty ids", tok)
		}
	})
}
