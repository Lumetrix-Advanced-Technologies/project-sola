package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/clock"
)

const secret = "test-secret-test-secret-test-secret-00"

func TestJWTRoundTripAndExpiry(t *testing.T) {
	clk := clock.NewFixed(time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC))
	tk := NewTokens(secret, 0, clk)
	uid, tid := uuid.New(), uuid.New()
	tok, exp, err := tk.Issue(TokenInput{UserID: uid, TenantID: tid, Roles: []string{"sales"}, PlatformAdmin: true, Name: "Tania"})
	if err != nil {
		t.Fatal(err)
	}
	if !exp.Equal(clk.Now().Add(12 * time.Hour)) {
		t.Fatalf("exp = %v, want 12h", exp)
	}
	c, err := tk.Verify(tok)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := c.UserID(); got != uid || c.Tenant() != tid || c.Roles[0] != "sales" || !c.PlatformAdmin || c.Name != "Tania" {
		t.Fatalf("claims %+v", c)
	}
	clk.Advance(12*time.Hour + time.Minute)
	if _, err := tk.Verify(tok); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expired token err = %v", err)
	}
	if _, _, err := tk.Issue(TokenInput{}); err == nil {
		t.Fatal("token without user issued")
	}
}

// The br claim (public beta B2, testkit only) tells three states apart: absent (every branch), ids, and an empty
// list (scoped to no branch, as a key whose creator lost every branch) — the last one must survive omitempty.
func TestJWTBranchClaim(t *testing.T) {
	tk := NewTokens(secret, 0, clock.NewFixed(time.Date(2026, 12, 24, 4, 0, 0, 0, time.UTC)))
	a := uuid.New()
	for name, tc := range map[string]struct {
		in   []uuid.UUID
		want []uuid.UUID
	}{"absent": {nil, nil}, "ids": {[]uuid.UUID{a}, []uuid.UUID{a}}, "none": {[]uuid.UUID{}, []uuid.UUID{}}} {
		tok, _, err := tk.Issue(TokenInput{UserID: uuid.New(), TenantID: uuid.New(), Roles: []string{"cashier"}, BranchIDs: tc.in})
		if err != nil {
			t.Fatal(err)
		}
		c, err := tk.Verify(tok)
		if err != nil {
			t.Fatal(err)
		}
		got := c.BranchIDs()
		if (got == nil) != (tc.want == nil) || len(got) != len(tc.want) || (len(got) == 1 && got[0] != tc.want[0]) {
			t.Fatalf("%s: BranchIDs() = %v (nil %v), want %v (nil %v)", name, got, got == nil, tc.want, tc.want == nil)
		}
	}
}

func TestJWTRejectsTampering(t *testing.T) {
	tk := NewTokens(secret, time.Hour, nil)
	tok, _, _ := tk.Issue(TokenInput{UserID: uuid.New()})
	if _, err := NewTokens("another-secret-another-secret-another", time.Hour, nil).Verify(tok); err == nil {
		t.Fatal("wrong secret accepted")
	}
	parts := strings.Split(tok, ".")
	if _, err := tk.Verify(parts[0] + "." + parts[1] + "."); err == nil {
		t.Fatal("unsigned token accepted")
	}
	// alg=none must be rejected
	none, _ := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{"iss": Issuer, "sub": uuid.NewString(),
		"exp": time.Now().Add(time.Hour).Unix()}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if _, err := tk.Verify(none); err == nil {
		t.Fatal("alg=none accepted")
	}
	// tenant claim absent → uuid.Nil
	c, _ := tk.Verify(tok)
	if c.Tenant() != uuid.Nil {
		t.Fatal("tenant should be nil")
	}
}

func TestArgon2(t *testing.T) {
	h, err := HashPassword("owletly-dev-password")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$") {
		t.Fatalf("hash format %q", h)
	}
	if err := VerifyPassword("owletly-dev-password", h); err != nil {
		t.Fatal(err)
	}
	if err := VerifyPassword("wrong", h); !errors.Is(err, ErrMismatch) {
		t.Fatalf("mismatch err = %v", err)
	}
	h2, _ := HashPassword("owletly-dev-password")
	if h == h2 {
		t.Fatal("salt not random")
	}
	if NeedsRehash(h) {
		t.Fatal("fresh hash needs rehash")
	}
	weak, _ := HashPasswordWith("x", Argon2Params{Memory: 8 * 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32})
	if !NeedsRehash(weak) || VerifyPassword("x", weak) != nil {
		t.Fatal("weaker params should verify and need rehash")
	}
	if err := VerifyPassword("x", "garbage"); err == nil {
		t.Fatal("garbage hash verified")
	}
}

func TestAPIKeys(t *testing.T) {
	k, err := GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if !IsAPIKey(k.Secret) || ValidateAPIKeyFormat(k.Secret) != nil || !strings.HasPrefix(k.Secret, k.Prefix) {
		t.Fatalf("key %+v", k)
	}
	if HashAPIKey(k.Secret) != k.Hash || len(k.Hash) != 64 {
		t.Fatal("hash")
	}
	k2, _ := GenerateAPIKey()
	if k.Secret == k2.Secret {
		t.Fatal("keys not random")
	}
	for _, bad := range []string{"owletly_sk_short", "sk_" + k.Secret, k.Secret + "x", "owletly_sk_" + strings.Repeat("!", 43)} {
		if ValidateAPIKeyFormat(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestOAuthTokens(t *testing.T) {
	a, err := GenerateOAuthToken(OAuthAccessTokenPrefix)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := GenerateOAuthToken(OAuthAccessTokenPrefix)
	if a.Secret == b.Secret || a.Hash != HashAPIKey(a.Secret) || !IsOAuthAccessToken(a.Secret) || IsAPIKey(a.Secret) {
		t.Fatalf("tokens %+v %+v", a, b)
	}
	if err := ValidateOAuthTokenFormat(OAuthAccessTokenPrefix, a.Secret); err != nil {
		t.Fatal(err)
	}
	r, _ := GenerateOAuthToken(OAuthRefreshTokenPrefix)
	for _, bad := range []string{r.Secret, a.Secret + "x", a.Secret[:len(a.Secret)-1] + "!", "owletly_sk_" + a.Secret[11:]} {
		if ValidateOAuthTokenFormat(OAuthAccessTokenPrefix, bad) == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

// A JWT secret ring (beta E10, D-1687): tokens are signed with the first key and carry its kid; a token is verified
// with the key its kid names, a token without a kid (from before the ring) with every key; a kid the ring no longer
// holds, or a key the ring never held, is refused. Rotation: old and new secrets validate during the overlap.
func TestJWTKeyRing(t *testing.T) {
	const old = "old-secret-old-secret-old-secret-00000"
	const next = "new-secret-new-secret-new-secret-00000"
	clk := clock.NewFixed(time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC))
	before := NewTokens(old, time.Hour, clk) // the plain secret of the alpha
	uid := uuid.New()
	plainTok, _, err := before.Issue(TokenInput{UserID: uid})
	if err != nil {
		t.Fatal(err)
	}
	if h := header(t, plainTok); h["kid"] != nil {
		t.Fatalf("a plain secret must not set kid: %v", h)
	}

	// the rotation: the new secret first, the old one kept behind it
	rotated := NewTokens("k2:"+next+",k1:"+old, time.Hour, clk)
	if got := strings.Join(rotated.KeyIDs(), ","); got != "k2,k1" {
		t.Fatalf("key ids = %s", got)
	}
	if _, err := rotated.Verify(plainTok); err != nil {
		t.Fatalf("a session from before the ring must survive the rotation: %v", err)
	}
	newTok, _, err := rotated.Issue(TokenInput{UserID: uid})
	if err != nil {
		t.Fatal(err)
	}
	if h := header(t, newTok); h["kid"] != "k2" {
		t.Fatalf("kid = %v, want k2", h["kid"])
	}
	if c, err := rotated.Verify(newTok); err != nil || c.Subject != uid.String() {
		t.Fatalf("verify new token: %+v %v", c, err)
	}
	// a token signed with the retired key and labelled as such still verifies during the overlap
	oldRing := NewTokens("k1:"+old, time.Hour, clk)
	oldTok, _, _ := oldRing.Issue(TokenInput{UserID: uid})
	if _, err := rotated.Verify(oldTok); err != nil {
		t.Fatalf("token with the old kid refused during the overlap: %v", err)
	}
	// the overlap ends: the old key is dropped and everything it signed dies with it
	after := NewTokens("k2:"+next, time.Hour, clk)
	if _, err := after.Verify(oldTok); !errors.Is(err, ErrInvalidToken) || !strings.Contains(err.Error(), "unknown kid") {
		t.Fatalf("old kid after the overlap: %v", err)
	}
	if _, err := after.Verify(plainTok); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("plain token after the overlap: %v", err)
	}
	if _, err := after.Verify(newTok); err != nil {
		t.Fatalf("current token: %v", err)
	}
	// a kid cannot pick a key the token was not signed with (kid k2, signature with the old secret)
	forged := NewTokens("k2:"+old, time.Hour, clk)
	forgedTok, _, _ := forged.Issue(TokenInput{UserID: uid})
	if _, err := rotated.Verify(forgedTok); err == nil {
		t.Fatal("a kid pointing at another key's signature was accepted")
	}
	// the plain secret before the ring verifies nothing signed with a kid it never had
	if _, err := before.Verify(newTok); err == nil {
		t.Fatal("the old plain secret accepted a token of the new key")
	}
}

func header(t *testing.T, token string) map[string]any {
	t.Helper()
	tok, _, err := jwt.NewParser().ParseUnverified(token, jwt.MapClaims{})
	if err != nil {
		t.Fatal(err)
	}
	return tok.Header
}
