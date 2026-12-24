package pdf

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/go-text/typesetting/font"
)

var at = time.Date(2026, 12, 23, 4, 30, 0, 0, time.UTC)

// TestTextRoundTripsThroughExtractText: what is drawn comes back in reading order, mixed Bengali and English on one
// line, pages separated, the right-aligned and centred items where they were put.
func TestTextRoundTripsThroughExtractText(t *testing.T) {
	d := New("round trip", at)
	d.AddPage()
	st := Style{Size: 9}
	if _, err := d.Text(36, 50, st, "কর চালানপত্র Tax Invoice"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Text(300, 50, Style{Size: 9, Bold: true}, "OWL-BD-2026-000001"); err != nil {
		t.Fatal(err)
	}
	if err := d.TextRight(559, 70, st, "4,990.00"); err != nil {
		t.Fatal(err)
	}
	if err := d.TextCenter(297.6, 90, st, "ঢাকা"); err != nil {
		t.Fatal(err)
	}
	d.AddPage()
	if _, err := d.Text(36, 50, st, "second page"); err != nil {
		t.Fatal(err)
	}
	b, err := d.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("%PDF-1.4\n")) || !bytes.Contains(b, []byte("/Count 2")) {
		t.Fatalf("not a two-page PDF: %q…", b[:16])
	}
	text, err := ExtractText(b)
	if err != nil {
		t.Fatal(err)
	}
	want := "কর চালানপত্র Tax Invoice  OWL-BD-2026-000001\n4,990.00\nঢাকা\n\f\nsecond page\n"
	if text != want {
		t.Fatalf("extracted\n%q\nwant\n%q", text, want)
	}
	// the right-aligned item ends at its edge and the centred one straddles its middle
	w, err := d.Width(st, "4,990.00")
	if err != nil {
		t.Fatal(err)
	}
	items := textItems(mustContent(t, b, 0))
	if x := items[2].x; x < 559-w-0.01 || x > 559-w+0.01 {
		t.Fatalf("right-aligned item starts at %.2f, want %.2f", x, 559-w)
	}
	cw, _ := d.Width(st, "ঢাকা")
	if x := items[3].x; x < 297.6-cw/2-0.01 || x > 297.6-cw/2+0.01 {
		t.Fatalf("centred item starts at %.2f, want %.2f", x, 297.6-cw/2)
	}
	// the output is a pure function of its inputs (the same document twice is byte-identical)
	again := New("round trip", at)
	again.AddPage()
	again.Text(36, 50, st, "কর চালানপত্র Tax Invoice")
	again.Text(300, 50, Style{Size: 9, Bold: true}, "OWL-BD-2026-000001")
	again.TextRight(559, 70, st, "4,990.00")
	again.TextCenter(297.6, 90, st, "ঢাকা")
	again.AddPage()
	again.Text(36, 50, st, "second page")
	b2, err := again.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, b2) {
		t.Fatal("two renders of the same document differ")
	}
}

// mustContent inflates page i's content stream.
func mustContent(t *testing.T, b []byte, i int) []byte {
	t.Helper()
	objs, err := objects(b)
	if err != nil {
		t.Fatal(err)
	}
	var kids []int
	for _, body := range objs {
		if m := kidsRe.FindSubmatch(body); m != nil {
			for _, k := range refRe.FindAllSubmatch(m[1], -1) {
				var n int
				for _, c := range k[1] {
					n = n*10 + int(c-'0')
				}
				kids = append(kids, n)
			}
		}
	}
	m := contentsRe.FindSubmatch(objs[kids[i]])
	var n int
	for _, c := range m[1] {
		n = n*10 + int(c-'0')
	}
	content, err := streamData(objs[n])
	if err != nil {
		t.Fatal(err)
	}
	return content
}

// TestBengaliIsShapedNotMappedRuneByRune: a conjunct and a pre-base vowel sign produce fewer glyphs than runes (the
// shaper ran), the Bengali runs use the Bengali face and the Latin runs the Latin one, and the ToUnicode map carries
// the cluster text so the characters are searchable.
func TestBengaliIsShapedNotMappedRuneByRune(t *testing.T) {
	d := New("shaping", at)
	d.AddPage()
	runs, err := d.shape("ক্ষতি Tax", 9) // ক্ষ is a conjunct (ক + ্ + ষ), তি has the post-base vowel sign ি drawn before ত
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || runs[0].face != faceBengali || runs[1].face != faceLatin {
		t.Fatalf("runs %+v", runs)
	}
	if n := len(runs[0].glyphs); n >= len([]rune("ক্ষতি")) {
		t.Fatalf("%d glyphs for 5 runes: the conjunct was not formed", n)
	}
	if runs[1].width <= 0 || runs[0].width <= 0 {
		t.Fatalf("zero-width runs %+v", runs)
	}
	// every used glyph maps back to text, and the conjunct glyph to its whole cluster
	cluster := false
	for _, rs := range d.used[faceBengali] {
		if len(rs) == 0 {
			t.Fatal("a glyph without ToUnicode text")
		}
		if string(rs) == "ক্ষ" {
			cluster = true
		}
	}
	if !cluster {
		t.Fatalf("the conjunct glyph does not map to its cluster: %v", d.used[faceBengali])
	}
	// no run is ever shown with glyph 0 (.notdef)
	for _, r := range runs {
		for _, g := range r.glyphs {
			if g.gid == 0 {
				t.Fatal("a .notdef glyph in the output")
			}
		}
	}
}

// TestSubsetKeepsIdsAndMetrics: the embedded font program keeps every glyph id (CIDToGIDMap /Identity) and the metrics
// of the glyphs it keeps, parses as a TrueType font and is a small fraction of the full family.
func TestSubsetKeepsIdsAndMetrics(t *testing.T) {
	fs, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	d := New("subset", at)
	d.AddPage()
	if _, err := d.Text(36, 50, Style{Size: 9}, "ঢাকা থ্রেডস Dhaka 4,990.00 é"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []Face{faceLatin, faceBengali} {
		prog, err := subset(fs.raw[f], d.used[f])
		if err != nil {
			t.Fatal(err)
		}
		if len(prog)*5 > len(fs.raw[f]) {
			t.Fatalf("%s: subset is %d of %d bytes", f.pdfName(), len(prog), len(fs.raw[f]))
		}
		face, err := font.ParseTTF(bytes.NewReader(prog))
		if err != nil {
			t.Fatalf("%s: the subset does not parse: %v", f.pdfName(), err)
		}
		sf, err := parseSFNT(prog)
		if err != nil {
			t.Fatal(err)
		}
		offsets, err := sf.loca()
		if err != nil {
			t.Fatal(err)
		}
		outline := func(gid font.GID) int { return int(offsets[gid+1] - offsets[gid]) }
		orig, err := parseSFNT(fs.raw[f])
		if err != nil {
			t.Fatal(err)
		}
		origOffsets, err := orig.loca()
		if err != nil {
			t.Fatal(err)
		}
		for gid, rs := range d.used[f] {
			if len(rs) == 1 {
				if g, ok := face.NominalGlyph(rs[0]); !ok || g != gid {
					t.Fatalf("%s: %q maps to glyph %d in the subset, %d in the original", f.pdfName(), string(rs), g, gid)
				}
			}
			if a, b := fs.faces[f].HorizontalAdvance(gid), face.HorizontalAdvance(gid); a != b {
				t.Fatalf("%s: glyph %d advance %v in the original, %v in the subset", f.pdfName(), gid, a, b)
			}
			if want := int(origOffsets[gid+1] - origOffsets[gid]); outline(gid) != want { // the space glyph has none in either
				t.Fatalf("%s: glyph %d outline is %d bytes in the subset, %d in the original", f.pdfName(), gid, outline(gid), want)
			}
		}
		// a glyph the document never used has no outline any more
		unused, _ := fs.faces[f].NominalGlyph('Z')
		if f == faceBengali {
			unused, _ = fs.faces[f].NominalGlyph('ঔ')
		}
		if _, used := d.used[f][unused]; !used && outline(unused) != 0 {
			t.Fatalf("%s: an unused glyph kept its outline", f.pdfName())
		}
	}
	// the sfnt header round-trips
	sf, err := parseSFNT(mustSubset(t, fs.raw[faceLatin], d.used[faceLatin]))
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"glyf", "head", "hhea", "hmtx", "loca", "maxp"} {
		if _, ok := sf.tables[tag]; !ok {
			t.Fatalf("subset lacks %q", tag)
		}
	}
}

func mustSubset(t *testing.T, raw []byte, used map[font.GID][]rune) []byte {
	t.Helper()
	b, err := subset(raw, used)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestWrapBreaksAtSpacesThenInsideWords.
func TestWrapBreaksAtSpacesThenInsideWords(t *testing.T) {
	d := New("wrap", at)
	st := Style{Size: 8}
	lines, err := d.Wrap(st, "Owletly suite: Growth (21 Nov 2026 – 21 Dec 2026)\nsecond paragraph", 90)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) < 3 || lines[len(lines)-1] != "second paragraph" {
		t.Fatalf("lines %q", lines)
	}
	for _, ln := range lines {
		if w, _ := d.Width(st, ln); w > 90 {
			t.Fatalf("%q is %.1f wide", ln, w)
		}
	}
	if strings.Join(strings.Fields(strings.Join(lines[:len(lines)-1], " ")), " ") != "Owletly suite: Growth (21 Nov 2026 – 21 Dec 2026)" {
		t.Fatalf("words lost or reordered: %q", lines)
	}
	// a single word wider than the column is cut, never dropped
	long := strings.Repeat("ঢাকাথ্রেডস", 6)
	lines, err = d.Wrap(st, long, 60)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) < 2 || strings.Join(lines, "") != long {
		t.Fatalf("cut word %q", lines)
	}
	// empty and blank input
	if lines, _ := d.Wrap(st, "", 60); len(lines) != 1 || lines[0] != "" {
		t.Fatalf("empty %q", lines)
	}
}

// TestStringsAreEscaped: the document title with parentheses and non-ASCII is a valid PDF string either way.
func TestStringsAreEscaped(t *testing.T) {
	if got := pdfString(`Invoice (draft) \ test`); got != `(Invoice \(draft\) \\ test)` {
		t.Fatalf("ascii %q", got)
	}
	if got := pdfString("কর"); got != "<FEFF099509B0>" {
		t.Fatalf("utf16 %q", got)
	}
	if num(36.0) != "36" || num(0.4) != "0.4" || num(-0.0004) != "0" || num(595.28) != "595.28" {
		t.Fatalf("num %s %s %s %s", num(36.0), num(0.4), num(-0.0004), num(595.28))
	}
}
