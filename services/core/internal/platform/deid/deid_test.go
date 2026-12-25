package deid

import (
	"strings"
	"testing"
)

func TestTextRemovesIdentifiers(t *testing.T) {
	for _, c := range []struct {
		in    string
		known []string
		want  string
	}{
		{"call me on 01712-345678 please", nil, "call me on <phone> please"},
		{"আমার নম্বর ০১৭১২৩৪৫৬৭৮", nil, "আমার নম্বর <phone>"},
		{"+880 1712 345 678 is mine", nil, "<phone> is mine"},
		{"mail rahim@example.com or see https://shop.example/p?id=1", nil, "mail <email> or see <url>"},
		{"TrxID 9C7A1B2D3E paid", nil, "TrxID <code> paid"},
		{"2 pieces at 1250 taka, size 42", nil, "2 pieces at 1250 taka, size 42"}, // prices and sizes stay
		{"Rahim Uddin here, rahim wants it", []string{"Rahim Uddin"}, "<name> here, <name> wants it"},
		{"send to House 12, Road 5, Dhanmondi", []string{"House 12, Road 5, Dhanmondi"}, "send to <address>"},
		{"নাম করিম, করিম ভাই", []string{"করিম"}, "নাম <name>, <name> ভাই"},
		{"Karimganj is a place", []string{"Karim"}, "Karimganj is a place"}, // a name inside another word stays
		{"", []string{"x"}, ""},
	} {
		if got := Text(c.in, c.known...); got != c.want {
			t.Errorf("Text(%q, %q) = %q, want %q", c.in, c.known, got, c.want)
		}
	}
}

func TestPseudonymIsKeyedAndNamespaced(t *testing.T) {
	a := Pseudonym("pepper-one-0123456789abcdef0123456789", "conv", "id-1")
	if len(a) != 32 || strings.Contains(a, "id-1") {
		t.Fatalf("pseudonym %q", a)
	}
	if a != Pseudonym("pepper-one-0123456789abcdef0123456789", "conv", "id-1") {
		t.Fatal("not deterministic")
	}
	if a == Pseudonym("pepper-two-0123456789abcdef0123456789", "conv", "id-1") || a == Pseudonym("pepper-one-0123456789abcdef0123456789", "msg", "id-1") {
		t.Fatal("the pepper and the kind must change the pseudonym")
	}
	if f := Fingerprint("pepper-one-0123456789abcdef0123456789"); len(f) != 12 || f == Fingerprint("pepper-two-0123456789abcdef0123456789") {
		t.Fatalf("fingerprint %q", f)
	}
}
