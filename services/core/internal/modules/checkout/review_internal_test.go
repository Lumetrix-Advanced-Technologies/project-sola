package checkout

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// cleanText promised "truncates to max runes" but only counted non-space runes, so a name of short words came
// out almost twice as long as maxNameLen.
func TestReviewCleanTextBoundsTheWholeString(t *testing.T) {
	for _, tc := range []struct {
		in   string
		max  int
		want string
	}{
		{"ab cd", 3, "ab"},
		{"ab cd", 4, "ab c"},
		{"a b c d e f", 5, "a b c"},
		{"  spaced   out  ", 100, "spaced out"},
		{"x", 1, "x"},
	} {
		if got := cleanText(tc.in, tc.max); got != tc.want {
			t.Errorf("cleanText(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
		}
	}
	long := strings.Repeat("a ", 300)
	if n := utf8.RuneCountInString(cleanText(long, maxNameLen)); n > maxNameLen {
		t.Errorf("cleanText kept %d runes, max %d", n, maxNameLen)
	}
	if got := cleanText(long, maxNameLen); strings.HasSuffix(got, " ") {
		t.Errorf("trailing space after truncation: %q", got)
	}
}

// Event payloads use the catalog's purpose enum (event-catalog.md §3.7); the module's own purpose is link_purpose.
func TestReviewCatalogPurpose(t *testing.T) {
	for in, want := range map[string]string{PurposeCheckout: "order", PurposeLiveCheckout: "live_lock", PurposeAdvanceFee: "advance_fee",
		PurposeOrderStatus: "order_status"} {
		if got := catalogPurpose(in); got != want {
			t.Errorf("catalogPurpose(%s) = %s, want %s", in, got, want)
		}
	}
}

// normRef is the single normalisation of references that are matched later (reservation_ref, conversation_id).
func TestReviewNormRef(t *testing.T) {
	if got, err := normRef("reservation_ref", "  live:1  "); err != nil || got != "live:1" {
		t.Errorf("normRef = %q, %v", got, err)
	}
	for _, bad := range []string{"live:a\tb", "live:a\nb", strings.Repeat("r", maxRefLen+1)} {
		if _, err := normRef("reservation_ref", bad); err == nil {
			t.Errorf("normRef(%q) accepted", bad)
		}
	}
	if got, err := normRef("reservation_ref", ""); err != nil || got != "" {
		t.Errorf("empty ref = %q, %v", got, err)
	}
}
