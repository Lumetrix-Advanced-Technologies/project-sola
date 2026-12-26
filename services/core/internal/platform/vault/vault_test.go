package vault

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func newKey(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	_, err := rand.Read(b)
	must.NoErr(t, err)
	return base64.StdEncoding.EncodeToString(b)
}

func TestSealOpenRoundTrip(t *testing.T) {
	v := MustNew(newKey(t))
	tid := uuid.New()
	s, err := v.SealString(tid, "connect:token:abc", "shpat_secret_value_1234")
	must.NoErr(t, err)
	if !strings.HasPrefix(s, Prefix+"."+v.KeyID()+".") || strings.Contains(s, "shpat") {
		t.Fatalf("sealed %q", s)
	}
	got, err := v.OpenString(tid, "connect:token:abc", s)
	if err != nil || got != "shpat_secret_value_1234" {
		t.Fatalf("open = %q, %v", got, err)
	}
	// two seals of the same value differ (fresh DEK and nonces)
	s2, _ := v.SealString(tid, "connect:token:abc", "shpat_secret_value_1234")
	if s2 == s {
		t.Fatal("sealing is deterministic")
	}
}

func TestBoundToTenantAndPurpose(t *testing.T) {
	v := MustNew(newKey(t))
	tid := uuid.New()
	s, _ := v.SealString(tid, "p1", "secret")
	if _, err := v.Open(uuid.New(), "p1", s); !errors.Is(err, ErrOpen) {
		t.Fatalf("other tenant: %v", err)
	}
	if _, err := v.Open(tid, "p2", s); !errors.Is(err, ErrOpen) {
		t.Fatalf("other purpose: %v", err)
	}
	if _, err := v.Open(uuid.Nil, "p1", s); !errors.Is(err, ErrOpen) {
		t.Fatalf("platform scope: %v", err)
	}
}

func TestTamperAndMalformed(t *testing.T) {
	v := MustNew(newKey(t))
	tid := uuid.New()
	s, _ := v.SealString(tid, "p", "secret")
	f := strings.Split(s, ".")
	body, _ := base64.RawURLEncoding.DecodeString(f[3])
	body[len(body)-1] ^= 1
	f[3] = base64.RawURLEncoding.EncodeToString(body)
	if _, err := v.Open(tid, "p", strings.Join(f, ".")); !errors.Is(err, ErrOpen) {
		t.Fatalf("tampered body: %v", err)
	}
	for _, bad := range []string{"", "plain", "owv1.k.x", "owv2.k.a.b", "owv1.k!.a.b", "owv1.k.***.b"} {
		if _, err := v.Open(tid, "p", bad); !errors.Is(err, ErrMalformed) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	if IsSealed("plain") || !IsSealed(s) {
		t.Fatal("IsSealed")
	}
}

func TestRotation(t *testing.T) {
	oldSpec, newSpec := "old:"+newKey(t), "new:"+newKey(t)
	vOld := MustNew(oldSpec)
	tid := uuid.New()
	s, _ := vOld.SealString(tid, "p", "secret")
	if KeyIDOf(s) != "old" {
		t.Fatalf("kid %q", KeyIDOf(s))
	}
	// new current key + old for decrypt
	v := MustNew(newSpec, oldSpec)
	if got, err := v.OpenString(tid, "p", s); err != nil || got != "secret" {
		t.Fatalf("open old: %q %v", got, err)
	}
	if !v.NeedsRewrap(s) {
		t.Fatal("needs rewrap")
	}
	r, err := v.Rewrap(s)
	if err != nil || KeyIDOf(r) != "new" || v.NeedsRewrap(r) {
		t.Fatalf("rewrap %q %v", r, err)
	}
	if got, err := MustNew(newSpec).OpenString(tid, "p", r); err != nil || got != "secret" {
		t.Fatalf("open rewrapped with new key only: %q %v", got, err)
	}
	// new values use the current key
	if s2, _ := v.SealString(tid, "p", "x"); KeyIDOf(s2) != "new" {
		t.Fatal("seal with current key")
	}
	// without the old key: unknown key id
	if _, err := MustNew(newSpec).Open(tid, "p", s); !errors.Is(err, ErrUnknownID) {
		t.Fatalf("unknown kid: %v", err)
	}
	// a wrong key under the same id fails closed
	if _, err := MustNew("old:"+newKey(t)).Open(tid, "p", s); !errors.Is(err, ErrOpen) {
		t.Fatalf("wrong key same id: %v", err)
	}
}

func TestParseKey(t *testing.T) {
	if _, err := ParseKey(""); !errors.Is(err, ErrNoKey) {
		t.Fatal(err)
	}
	if _, err := ParseKey("not base64!!"); err == nil {
		t.Fatal("bad b64")
	}
	if _, err := ParseKey(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Fatal("short key")
	}
	if _, err := ParseKey("bad id!:" + newKey(t)); err == nil {
		t.Fatal("bad id")
	}
	k, err := ParseKey(DevKey)
	if err != nil || !strings.HasPrefix(k.ID, "k") || len(k.ID) != 9 {
		t.Fatalf("%+v %v", k, err)
	}
	if !IsDevKey(DevKey) || !IsDevKey("dev:"+DevKey) || IsDevKey(newKey(t)) {
		t.Fatal("IsDevKey")
	}
	if _, err := New(newKey(t), "x:"+newKey(t), "x:"+newKey(t)); err == nil {
		t.Fatal("duplicate ids with different keys must fail")
	}
}

func TestJSONAndHint(t *testing.T) {
	v := MustNew(newKey(t))
	tid := uuid.New()
	s, err := v.SealJSON(tid, "p", map[string]string{"a": "b"})
	must.NoErr(t, err)
	var m map[string]string
	if err := v.OpenJSON(tid, "p", s, &m); err != nil || m["a"] != "b" {
		t.Fatalf("%v %v", m, err)
	}
	if Hint("shpat_1234567890abcd") != "••••abcd" || Hint("short") != "••••" {
		t.Fatalf("hint %q", Hint("shpat_1234567890abcd"))
	}
	var nilV *Vault
	if _, err := nilV.Seal(tid, "p", nil); !errors.Is(err, ErrNoKey) {
		t.Fatal("nil vault")
	}
	if _, err := v.Seal(tid, "", nil); err == nil {
		t.Fatal("purpose required")
	}
}

// SealedLen bounds every sealed form (the longest key id included), so a schema sized with it never refuses a
// plaintext that passed its own limit.
func TestSealedLen(t *testing.T) {
	long := "abcdefghijklmnopqrstuvwxyz012345" // 32-character key id, the longest allowed
	v := MustNew(long + ":" + newKey(t))
	for _, n := range []int{0, 1, 30, 3272, 4096} {
		s, err := v.SealString(uuid.New(), "payments:credentials.nagad.merchant_private_key", strings.Repeat("k", n))
		must.NoErr(t, err)
		if len(s) > SealedLen(n) {
			t.Fatalf("n=%d: sealed %d > SealedLen %d", n, len(s), SealedLen(n))
		}
	}
	if SealedLen(4096) <= 4096 {
		t.Fatal("SealedLen must cover the envelope")
	}
}
