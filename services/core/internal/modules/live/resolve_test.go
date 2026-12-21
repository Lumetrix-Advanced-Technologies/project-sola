package live

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
)

func variant(code, size, color string) contracts.Product {
	attrs := map[string]string{}
	if size != "" {
		attrs["size"] = size
	}
	if color != "" {
		attrs["color"] = color
	}
	return contracts.Product{ID: uuid.New(), Code: code, Attributes: attrs, Active: true}
}

func TestPickVariant(t *testing.T) {
	hoodie := []contracts.Product{
		variant("A2-M-BLK", "M", "Black"), variant("A2-L-BLK", "L", "Black"), variant("A2-XL-BLK", "XL", "Black"),
		variant("A2-M-MRN", "M", "Maroon"), variant("A2-L-MRN", "L", "Maroon"),
	}
	panjabi := []contracts.Product{variant("A6-38", "38", ""), variant("A6-40", "40", ""), variant("A6-42", "42", "")}
	hijab := []contracts.Product{variant("A15-BLK", "", "Black"), variant("A15-NVY", "", "Navy")}
	tees := []contracts.Product{variant("A23-XXL", "XXL", ""), variant("A23-M", "M", "")}
	cases := []struct {
		name       string
		text       string
		variants   []contracts.Product
		wantCode   string // "" = no single choice
		candidates int
		sizeNum    int
	}{
		{"size+colour", "A2 M black", hoodie, "A2-M-BLK", 1, 0},
		{"banglish colour", "A2 L kalo", hoodie, "A2-L-BLK", 1, 0},
		{"seed abbreviation", "A2-M-MRN", hoodie, "A2-M-MRN", 1, 0},
		{"size only ambiguous", "A2 M", hoodie, "", 2, 0},
		{"size only unique", "A2 XL", hoodie, "A2-XL-BLK", 1, 0},
		{"nothing given", "A2", hoodie, "", 5, 0},
		{"no such size", "A2 S", hoodie, "", 0, 0},
		{"numeric size from bare number", "A6 40", panjabi, "A6-40", 1, 40},
		{"numeric size explicit", "A6 size 42 2ta", panjabi, "A6-42", 1, 0},
		{"missing numeric size", "A6 46", panjabi, "", 0, 46},
		{"small number on numeric sizes is a quantity", "A6 2", panjabi, "", 3, 0},
		{"colour only", "A15 navy", hijab, "A15-NVY", 1, 0},
		{"2xl equals XXL", "A23 2xl", tees, "A23-XXL", 1, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vc := PickVariant(Parse(tc.text, ParseOptions{}), tc.variants)
			if tc.wantCode == "" && vc.Chosen != nil {
				t.Fatalf("chose %s, want none", vc.Chosen.Code)
			}
			if tc.wantCode != "" && (vc.Chosen == nil || vc.Chosen.Code != tc.wantCode) {
				t.Fatalf("chosen = %+v, want %s (candidates %d)", vc.Chosen, tc.wantCode, len(vc.Candidates))
			}
			if len(vc.Candidates) != tc.candidates {
				t.Fatalf("candidates = %d, want %d", len(vc.Candidates), tc.candidates)
			}
			if vc.SizeFromNumber != tc.sizeNum {
				t.Fatalf("size from number = %d, want %d", vc.SizeFromNumber, tc.sizeNum)
			}
		})
	}
	if got := PickVariant(Parsed{}, hoodie).Options; got != "M, L, XL · Black, Maroon" {
		t.Fatalf("options = %q", got)
	}
	if got := VariantLabel(hoodie[0]); got != "M / Black" {
		t.Fatalf("label = %q", got)
	}
}

func TestResolveQty(t *testing.T) {
	cases := []struct {
		text               string
		sizeNum, max       int
		requested, granted int
		capped             bool
	}{
		{"A12", 0, 5, 1, 1, false},
		{"A12 x2", 0, 5, 2, 2, false},
		{"A12 3", 0, 5, 3, 3, false},
		{"A12 9ta", 0, 5, 9, 5, true},
		{"A6 40", 40, 5, 1, 1, false},     // 40 was the size
		{"A6 40 2", 40, 5, 2, 2, false},   // size then quantity
		{"A6 40 2ta", 40, 5, 2, 2, false}, // explicit marker
		{"A12 2", 0, 0, 2, 2, false},      // no cap
	}
	for _, tc := range cases {
		r, g, c := ResolveQty(Parse(tc.text, ParseOptions{}), tc.sizeNum, tc.max)
		if r != tc.requested || g != tc.granted || c != tc.capped {
			t.Errorf("%q: got %d/%d/%v, want %d/%d/%v", tc.text, r, g, c, tc.requested, tc.granted, tc.capped)
		}
	}
}

func TestRenderTemplate(t *testing.T) {
	v := replyVars{Name: "Farhana", Product: "Fleece Hoodie", Variant: "M / Black", Qty: "2", Total: "৳3,700",
		Link: "https://x/c/tok", Minutes: "15"}
	got := renderTemplate("Hi {name}! {product}{variant} × {qty} is locked for {minutes} min. Total {total}: {link}", v)
	want := "Hi Farhana! Fleece Hoodie (M / Black) × 2 is locked for 15 min. Total ৳3,700: https://x/c/tok"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	// empty name and variant leave no stray punctuation or double spaces
	got = renderTemplate("{name}, {product}{variant} is sold out", replyVars{Product: "Katan Silk Saree"})
	if got != "Katan Silk Saree is sold out" {
		t.Fatalf("got %q", got)
	}
	if formatPrice(185000, "BDT") != "৳1,850" || formatPrice(185050, "") != "৳1,850.50" {
		t.Fatalf("formatPrice: %q %q", formatPrice(185000, "BDT"), formatPrice(185050, ""))
	}
	if pickLanguage("auto", Parsed{Language: "bn"}) != "bn" || pickLanguage("auto", Parsed{}) != "en" ||
		pickLanguage("en", Parsed{Language: "bn"}) != "en" {
		t.Fatal("pickLanguage")
	}
}

func TestClaimTransitions(t *testing.T) {
	allowed := map[[2]string]bool{
		{ClaimLocked, ClaimOrdered}: true, {ClaimLocked, ClaimExpired}: true, {ClaimLocked, ClaimReleased}: true,
		{ClaimLocked, ClaimCancelled}: true, {ClaimOrdered, ClaimCancelled}: true, {ClaimExpired, ClaimOrdered}: true,
		{ClaimExpired, ClaimCancelled}: true, {ClaimReleased, ClaimOrdered}: true, {ClaimReleased, ClaimCancelled}: true,
	}
	for _, from := range ClaimStatuses {
		for _, to := range ClaimStatuses {
			if got := CanTransitionClaim(from, to); got != allowed[[2]string{from, to}] {
				t.Errorf("%s -> %s = %v", from, to, got)
			}
		}
	}
	if ReservationRef(uuid.Nil) != "live:00000000-0000-0000-0000-000000000000" || !IsLiveRef("live:x") || IsLiveRef("order:x") {
		t.Fatal("refs")
	}
}
