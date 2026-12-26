package keyring

import (
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"strings"
	"testing"
)

func TestParsePlainAndRing(t *testing.T) {
	plain, err := Parse("  base64secretbase64secretbase64secret==  ")
	if err != nil || len(plain) != 1 || plain[0].ID != "" || plain[0].Secret != "base64secretbase64secretbase64secret==" {
		t.Fatalf("plain = %+v, %v", plain, err)
	}
	ring, err := Parse("k2:new-secret-value, k1:old-secret-value")
	must.NoErr(t, err)
	if ring.Current().ID != "k2" || ring.Current().Secret != "new-secret-value" {
		t.Fatalf("current = %+v", ring.Current())
	}
	if k, ok := ring.Lookup("k1"); !ok || k.Secret != "old-secret-value" {
		t.Fatalf("lookup k1 = %+v %v", k, ok)
	}
	if _, ok := ring.Lookup("k3"); ok {
		t.Fatal("unknown id found")
	}
	if got := strings.Join(ring.IDs(), ","); got != "k2,k1" {
		t.Fatalf("ids = %s", got)
	}
	if got := ring.Secrets(); len(got) != 2 || got[0] != "new-secret-value" {
		t.Fatalf("secrets = %v", got)
	}
	// numeric ids (the pepper's versions) and a single keyed entry are rings too
	if r, err := Parse("2:pepper-two"); err != nil || r[0].ID != "2" {
		t.Fatalf("single keyed = %+v %v", r, err)
	}
}

func TestParseRefusals(t *testing.T) {
	cases := map[string]string{
		"":                                    "empty",
		"k1:a,k1:b":                           "repeats the id k1",
		"k1:a,:b":                             "entry 2 is not <id>:<secret>",
		"k1:a,bare":                           "entry 2 is not <id>:<secret>",
		"k1:":                                 "has no secret",
		"k 1:a,k2:b":                          "entry 1 is not <id>:<secret>",
		"a:1,b:2,c:3,d:4,e:5,f:6,g:7,h:8,i:9": "at most 8",
	}
	for in, want := range cases {
		_, err := Parse(in)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) = %v, want %q", in, err, want)
		}
		// never the secret itself
		if err != nil && strings.Contains(err.Error(), "secret-value") {
			t.Errorf("Parse(%q) echoed a secret: %v", in, err)
		}
	}
	if _, err := Parse("k1:secret-value-one,k1:secret-value-two"); err == nil || strings.Contains(err.Error(), "secret-value") {
		t.Fatalf("error echoes a secret: %v", err)
	}
}
