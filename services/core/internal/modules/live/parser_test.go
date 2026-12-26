package live

import (
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestParseTable(t *testing.T) {
	type want struct {
		intent   string
		code     string
		qty      int // 0 = no explicit qty
		size     string
		color    string
		numbers  []int
		negated  bool
		question bool
		keyword  string
		lang     string
	}
	cases := []struct {
		in   string
		want want
	}{
		// codes
		{"A12", want{intent: IntentClaim, code: "A12", lang: "en"}},
		{"#A12", want{intent: IntentClaim, code: "A12"}},
		{"a12", want{intent: IntentClaim, code: "A12"}},
		{"A 12", want{intent: IntentClaim, code: "A12"}},
		{"A-12", want{intent: IntentClaim, code: "A12"}},
		{"a–12", want{intent: IntentClaim, code: "A12"}},
		{"  #a-12  ", want{intent: IntentClaim, code: "A12"}},
		{"AB123", want{intent: IntentClaim, code: "AB123"}},
		{"(A12)", want{intent: IntentClaim, code: "A12"}},
		{"A12!!!", want{intent: IntentClaim, code: "A12"}},
		{"A12❤️", want{intent: IntentClaim, code: "A12"}},
		// quantities
		{"A12 x2", want{intent: IntentClaim, code: "A12", qty: 2}},
		{"A12x2", want{intent: IntentClaim, code: "A12", qty: 2}},
		{"A12 X 3", want{intent: IntentClaim, code: "A12", qty: 3}},
		{"A12 ×2", want{intent: IntentClaim, code: "A12", qty: 2}},
		{"A12 *2", want{intent: IntentClaim, code: "A12", qty: 2}},
		{"A12 2x", want{intent: IntentClaim, code: "A12", qty: 2}},
		{"A12 2", want{intent: IntentClaim, code: "A12", numbers: []int{2}}},
		{"A12 2ta", want{intent: IntentClaim, code: "A12", qty: 2}},
		{"A12 2 ta", want{intent: IntentClaim, code: "A12", qty: 2}},
		{"A12 2টা", want{intent: IntentClaim, code: "A12", qty: 2, lang: "bn"}},
		{"A12 ২টা", want{intent: IntentClaim, code: "A12", qty: 2, lang: "bn"}},
		{"A12 ২ টা", want{intent: IntentClaim, code: "A12", qty: 2}},
		{"A১২ ৩টি", want{intent: IntentClaim, code: "A12", qty: 3}},
		{"A12 duita", want{intent: IntentClaim, code: "A12", qty: 2, lang: "bn"}},
		{"A12 dui ta", want{intent: IntentClaim, code: "A12", qty: 2}},
		{"A12 দুইটা", want{intent: IntentClaim, code: "A12", qty: 2}},
		{"A12 tinta", want{intent: IntentClaim, code: "A12", qty: 3}},
		{"A12 3 pcs", want{intent: IntentClaim, code: "A12", qty: 3}},
		{"A12 qty 4", want{intent: IntentClaim, code: "A12", qty: 4}},
		{"A12 two", want{intent: IntentClaim, code: "A12", qty: 2}},
		{"2ta A12", want{intent: IntentClaim, code: "A12", qty: 2}},
		{"A12 2টাকা", want{intent: IntentClaim, code: "A12", numbers: []int{2}}}, // 2 taka is not a quantity
		// sizes and colours
		{"A2 M", want{intent: IntentClaim, code: "A2", size: "M"}},
		{"A2 m black", want{intent: IntentClaim, code: "A2", size: "M", color: "black"}},
		{"A2-M-BLK", want{intent: IntentClaim, code: "A2", size: "M", color: "black"}},
		{"A2 XL kalo 2ta", want{intent: IntentClaim, code: "A2", size: "XL", color: "black", qty: 2}},
		{"A2 2xl", want{intent: IntentClaim, code: "A2", size: "XXL"}},
		{"A2 size L", want{intent: IntentClaim, code: "A2", size: "L"}},
		{"A6 size 40", want{intent: IntentClaim, code: "A6", size: "40"}},
		{"A6 40", want{intent: IntentClaim, code: "A6", numbers: []int{40}}},
		{"A6 সাইজ ৪২ ২টা", want{intent: IntentClaim, code: "A6", size: "42", qty: 2}},
		{"A18 6y", want{intent: IntentClaim, code: "A18", size: "6Y"}},
		{"A20 12m", want{intent: IntentClaim, code: "A20", size: "12M"}},
		{"A13 navy blue", want{intent: IntentClaim, code: "A13", color: "navy"}},
		{"A15 লাল", want{intent: IntentClaim, code: "A15", color: "red"}},
		{"A15 free size", want{intent: IntentClaim, code: "A15", size: "FREE"}},
		// spaced size+number is not a code
		{"M 2", want{intent: IntentNone, size: "M", numbers: []int{2}}},
		{"XL 3ta", want{intent: IntentClaim, size: "XL", qty: 3, lang: "bn"}},
		// questions never claim
		{"price?", want{intent: IntentPrice, question: true}},
		{"dam koto", want{intent: IntentPrice, question: true, lang: "bn"}},
		{"A12 dam koto?", want{intent: IntentPrice, code: "A12", question: true}},
		{"A12 price", want{intent: IntentPrice, code: "A12", question: true}},
		{"A12?", want{intent: IntentPrice, code: "A12", question: true}},
		{"A12 ache?", want{intent: IntentPrice, code: "A12", question: true}},
		{"এটার দাম কত?", want{intent: IntentPrice, question: true, lang: "bn"}},
		{"how much?", want{intent: IntentPrice, question: true}},
		{"ki obostha?", want{intent: IntentNone, question: true}},
		{"order korbo kivabe?", want{intent: IntentPrice, question: true, keyword: "order"}},
		// claim keyword with a code beats the question mark
		{"A12 nibo?", want{intent: IntentClaim, code: "A12", keyword: "nibo", question: true}},
		// keywords (code-less claims of the product on screen)
		{"nibo", want{intent: IntentClaim, keyword: "nibo"}},
		{"done", want{intent: IntentClaim, keyword: "done"}},
		{"আমি নিবো", want{intent: IntentClaim, keyword: "নিবো"}},
		{"nite chai apu", want{intent: IntentClaim, keyword: "nite chai"}},
		{"2ta", want{intent: IntentClaim, qty: 2}},
		// negation
		{"A12 nibo na", want{intent: IntentNone, code: "A12", keyword: "nibo", negated: true}},
		{"A12 lagbe na", want{intent: IntentNone, code: "A12", keyword: "lagbe", negated: true}},
		{"don't want A12", want{intent: IntentNone, code: "A12", keyword: "want", negated: true}},
		{"A12 ache na?", want{intent: IntentPrice, code: "A12", question: true, negated: true}},
		// chatter
		{"", want{intent: IntentNone}},
		{"wow so nice 😍", want{intent: IntentNone}},
		{"apu onek sundor", want{intent: IntentNone}},
		{"nibo12", want{intent: IntentClaim, keyword: ""}}, // glued word+digits is not a code; "nibo12" is not the keyword either
		{"abcd12", want{intent: IntentNone}},
		{"call 01711500001", want{intent: IntentNone, numbers: nil}},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got := Parse(tc.in, ParseOptions{})
			w := tc.want
			if tc.in == "nibo12" {
				// documented edge: no code, no keyword, no qty -> nothing
				if got.Intent != IntentNone || got.Code != "" {
					t.Fatalf("nibo12 parsed as %+v", got)
				}
				return
			}
			if got.Intent != w.intent {
				t.Errorf("intent = %q, want %q (%+v)", got.Intent, w.intent, got)
			}
			if got.Code != w.code {
				t.Errorf("code = %q, want %q (%+v)", got.Code, w.code, got)
			}
			if w.qty != 0 && (got.Qty != w.qty || !got.QtyExplicit) {
				t.Errorf("qty = %d explicit=%v, want %d (%+v)", got.Qty, got.QtyExplicit, w.qty, got)
			}
			if w.qty == 0 && got.QtyExplicit {
				t.Errorf("unexpected explicit qty %d (%+v)", got.Qty, got)
			}
			if got.Size != w.size {
				t.Errorf("size = %q, want %q (%+v)", got.Size, w.size, got)
			}
			if got.Color != w.color {
				t.Errorf("color = %q, want %q (%+v)", got.Color, w.color, got)
			}
			if w.numbers != nil && !slices.Equal(got.Numbers, w.numbers) {
				t.Errorf("numbers = %v, want %v (%+v)", got.Numbers, w.numbers, got)
			}
			if got.Negated != w.negated {
				t.Errorf("negated = %v, want %v (%+v)", got.Negated, w.negated, got)
			}
			if w.question && !got.Question {
				t.Errorf("question not detected (%+v)", got)
			}
			if w.keyword != "" && got.Keyword != w.keyword {
				t.Errorf("keyword = %q, want %q (%+v)", got.Keyword, w.keyword, got)
			}
			if w.lang != "" && got.Language != w.lang {
				t.Errorf("language = %q, want %q", got.Language, w.lang)
			}
		})
	}
}

func TestParseMultipleCodesRanking(t *testing.T) {
	p := Parse("A12 and B 7", ParseOptions{})
	if !slices.Equal(p.Codes, []string{"A12", "B7"}) || p.Code != "A12" {
		t.Fatalf("codes = %v code = %q", p.Codes, p.Code)
	}
	// tight codes rank before spaced ones
	p = Parse("B 7 A12", ParseOptions{})
	if !slices.Equal(p.Codes, []string{"A12", "B7"}) {
		t.Fatalf("ranking: %v", p.Codes)
	}
	// duplicates collapse
	p = Parse("A12 A12 a-12", ParseOptions{})
	if !slices.Equal(p.Codes, []string{"A12"}) {
		t.Fatalf("dedupe: %v", p.Codes)
	}
}

func TestParseCustomPattern(t *testing.T) {
	// numeric-only codes ("102") with the merchant's own pattern
	re, err := CompileCodePattern(`\b([0-9]{3})\b`)
	must.NoErr(t, err)
	p := Parse("102 2ta", ParseOptions{CodePattern: re})
	if p.Code != "102" || p.Qty != 2 || p.Intent != IntentClaim {
		t.Fatalf("custom numeric: %+v", p)
	}
	// case-sensitive pattern sees the original case
	re, _ = CompileCodePattern(`(P)-?([0-9]{2,3})`)
	if p := Parse("p-102", ParseOptions{CodePattern: re}); p.Code != "" {
		t.Fatalf("case-sensitive pattern matched lower case: %+v", p)
	}
	if p := Parse("P-102 x2", ParseOptions{CodePattern: re}); p.Code != "P102" || p.Qty != 2 {
		t.Fatalf("P-102: %+v", p)
	}
	// a pattern without groups uses the whole match
	re, _ = CompileCodePattern(`(?i)sku[0-9]+`)
	if p := Parse("SKU77 please", ParseOptions{CodePattern: re}); p.Code != "SKU77" {
		t.Fatalf("whole match: %+v", p)
	}
	for _, bad := range []string{"(", ".*", strings.Repeat("a", 201), "x?"} {
		if _, err := CompileCodePattern(bad); err == nil {
			t.Errorf("pattern %q accepted", bad)
		}
	}
	if re, err := CompileCodePattern(""); err != nil || re != defaultCodeRe {
		t.Fatal("empty pattern must be the default")
	}
}

func TestParseKeywordOptions(t *testing.T) {
	opts := ParseOptions{ClaimKeywords: []string{"mine"}, PriceKeywords: []string{"howmuch"}}
	if p := Parse("mine!", opts); p.Intent != IntentClaim || p.Keyword != "mine" {
		t.Fatalf("custom keyword: %+v", p)
	}
	if p := Parse("nibo", opts); p.Intent != IntentNone {
		t.Fatalf("default keyword used despite override: %+v", p)
	}
	if p := Parse("howmuch", opts); p.Intent != IntentPrice {
		t.Fatalf("custom price word: %+v", p)
	}
	// keywords match whole words only
	if p := Parse("chaina town", ParseOptions{}); p.Keyword == "chai" {
		t.Fatalf("keyword matched inside a word: %+v", p)
	}
}

func TestNormalizeHelpers(t *testing.T) {
	for in, want := range map[string]string{"a-12": "A12", "#A 12": "A12", "A১২": "A12", "p_102": "P102", "": ""} {
		if got := NormalizeCode(in); got != want {
			t.Errorf("NormalizeCode(%q) = %q, want %q", in, got, want)
		}
	}
	if got := codeLookupKeys("A12"); !slices.Equal(got, []string{"A12", "A-12"}) {
		t.Errorf("lookup keys = %v", got)
	}
	if got := codeLookupKeys("102"); !slices.Equal(got, []string{"102"}) {
		t.Errorf("numeric lookup keys = %v", got)
	}
	s, l := normalizeText("A১২ টা ABC")
	if s != "A12 টা ABC" || l != "a12 টা abc" || len(s) != len(l) {
		t.Errorf("normalizeText = %q / %q", s, l)
	}
	if CanonicalColor("Kalo") != "black" || CanonicalColor("BLK") != "black" || CanonicalColor("teal") != "" {
		t.Error("CanonicalColor")
	}
}

func TestTokenize(t *testing.T) {
	toks := tokenize("a12 2টা x2 ?")
	var got []string
	for _, tk := range toks {
		got = append(got, tk.text)
	}
	if !slices.Equal(got, []string{"a", "12", "2", "টা", "x", "2", "?"}) {
		t.Fatalf("tokens = %q", got)
	}
	if toks[0].end != toks[1].start {
		t.Fatal("a and 12 must be adjacent")
	}
}

// FuzzParse: the parser must never panic and must keep its invariants on arbitrary input.
func FuzzParse(f *testing.F) {
	for _, s := range []string{"A12 x2", "দাম কত?", "A2-M-BLK", "২টা", "#", "x", "A12 nibo na", "\xff\xfe", "A 1 2 3 4 5 6 7 8 9"} {
		f.Add(s)
	}
	re := regexp.MustCompile(`(?i)([a-z]{1,3})([0-9]{1,4})`)
	f.Fuzz(func(t *testing.T, s string) {
		for _, opts := range []ParseOptions{{}, {CodePattern: re}} {
			p := Parse(s, opts)
			switch p.Intent {
			case IntentClaim, IntentPrice, IntentNone:
			default:
				t.Fatalf("bad intent %q", p.Intent)
			}
			if p.Code != "" && (len(p.Codes) == 0 || p.Codes[0] != p.Code) {
				t.Fatalf("code/codes mismatch %+v", p)
			}
			if p.QtyExplicit && p.Qty <= 0 {
				t.Fatalf("explicit qty must be positive %+v", p)
			}
			if p.Negated && p.Intent == IntentClaim {
				t.Fatalf("negated claim %+v", p)
			}
		}
	})
}

// Regression (UI review 2026-12-01): with the default pattern a word followed by a number is not a code.
func TestParseSpacedWordsAreNotCodes(t *testing.T) {
	for _, tc := range []struct{ text, code string }{
		{"hey 65", ""},
		{"ok 2", ""},
		{"dam 650 taka?", ""},
		{"A 12", "A12"},
		{"ab 12 nibo", "AB12"},
		{"HEY65", "HEY65"},
		{"hey-65", "HEY65"},
	} {
		if p := Parse(tc.text, ParseOptions{}); p.Code != tc.code {
			t.Errorf("%q: code %q, want %q (%+v)", tc.text, p.Code, tc.code, p)
		}
	}
	// a merchant's own pattern keeps spaced three-letter prefixes
	re, err := CompileCodePattern(`(?i)(pan)[ ]?([0-9]{1,3})`)
	must.NoErr(t, err)
	if p := Parse("pan 12", ParseOptions{CodePattern: re}); p.Code != "PAN12" {
		t.Fatalf("custom pattern: %+v", p)
	}
}
