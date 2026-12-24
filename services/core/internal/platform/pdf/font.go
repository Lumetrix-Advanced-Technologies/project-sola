package pdf

import (
	"bytes"
	_ "embed"
	"fmt"
	"sync"

	"github.com/go-text/typesetting/di"
	"github.com/go-text/typesetting/font"
	"github.com/go-text/typesetting/language"
	"github.com/go-text/typesetting/shaping"
	"golang.org/x/image/math/fixed"
)

// The two embedded faces (fonts/README.md): Noto Sans for every non-Bengali run, Noto Sans Bengali for the Bengali
// script (it has no Latin letters). Both are SIL OFL 1.1, which allows embedding in documents.
//
//go:embed fonts/NotoSans-Regular.ttf
var notoSans []byte

//go:embed fonts/NotoSansBengali-Regular.ttf
var notoSansBengali []byte

// Face identifies one of the embedded font programs.
type Face int

const (
	faceLatin Face = iota
	faceBengali
	faceCount
)

// pdfName is the font's name in the PDF (/BaseFont and the page resource).
func (f Face) pdfName() string {
	switch f {
	case faceBengali:
		return "NotoSansBengali"
	default:
		return "NotoSans"
	}
}

// resource is the page resource name (/F1, /F2).
func (f Face) resource() string { return fmt.Sprintf("F%d", int(f)+1) }

// fontSet holds the parsed faces and the shaper. Faces and the HarfBuzz shaper cache state and are not safe for
// concurrent use, so every shaping call takes mu; rendering a document is rare enough for one lock.
type fontSet struct {
	mu     sync.Mutex
	faces  [faceCount]*font.Face
	raw    [faceCount][]byte
	shaper shaping.HarfbuzzShaper
}

var (
	fontsOnce sync.Once
	fonts     *fontSet
	fontsErr  error
)

func loadFonts() (*fontSet, error) {
	fontsOnce.Do(func() {
		fs := &fontSet{}
		for f, raw := range map[Face][]byte{faceLatin: notoSans, faceBengali: notoSansBengali} {
			face, err := font.ParseTTF(bytes.NewReader(raw))
			if err != nil {
				fontsErr = fmt.Errorf("pdf: parse %s: %w", f.pdfName(), err)
				return
			}
			fs.faces[f], fs.raw[f] = face, raw
		}
		fonts = fs
	})
	return fonts, fontsErr
}

// glyph is one positioned glyph of a shaped run, in points at the run's size.
type glyph struct {
	gid  font.GID
	adv  float64 // the shaper's advance (kerning and mark attachment applied)
	hmtx float64 // the font's own advance (what the PDF text-showing operator moves by)
	xoff float64 // offset from the pen before drawing
	yoff float64
}

// run is a maximal sequence of glyphs from one face.
type run struct {
	face   Face
	glyphs []glyph
	width  float64
}

// shape shapes s at size (points) into runs, one per face change, and records the glyphs used and the characters
// they stand for (the ToUnicode map) on d. Every run is left to right: the documents are Bengali and English.
func (d *Doc) shape(s string, size float64) ([]run, error) {
	fs, err := loadFonts()
	if err != nil {
		return nil, err
	}
	text := []rune(s)
	if len(text) == 0 {
		return nil, nil
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	in := shaping.Input{Text: text, RunStart: 0, RunEnd: len(text), Direction: di.DirectionLTR, Size: fixed.Int26_6(size * 64)}
	var runs []run
	for _, part := range shaping.SplitByFontGlyphs(in, []*font.Face{fs.faces[faceLatin], fs.faces[faceBengali]}) {
		f := faceLatin
		if part.Face == fs.faces[faceBengali] {
			f = faceBengali
		}
		part.Script = language.LookupScript(text[part.RunStart])
		part.Language = language.NewLanguage("en")
		if f == faceBengali {
			part.Language = language.NewLanguage("bn")
		}
		out := fs.shaper.Shape(part)
		upem := float64(part.Face.Upem())
		r := run{face: f, width: float64(out.Advance) / 64}
		for _, g := range out.Glyphs {
			r.glyphs = append(r.glyphs, glyph{gid: g.GlyphID, adv: float64(g.Advance) / 64,
				hmtx: float64(part.Face.HorizontalAdvance(g.GlyphID)) * size / upem,
				xoff: float64(g.XOffset) / 64, yoff: float64(g.YOffset) / 64})
			d.useGlyph(f, part.Face, g.GlyphID, text[g.TextIndex():g.TextIndex()+g.RunesCount()])
		}
		runs = append(runs, r)
	}
	return runs, nil
}

// useGlyph records gid of face f as used and, the first time it is seen, the text it stands for: the one rune the
// cmap maps to it when the cluster holds one, else the whole cluster (a conjunct ligature, a reordered vowel sign).
func (d *Doc) useGlyph(f Face, face *font.Face, gid font.GID, cluster []rune) {
	if d.used[f] == nil {
		d.used[f] = map[font.GID][]rune{}
	}
	if _, seen := d.used[f][gid]; seen {
		return
	}
	for _, r := range cluster {
		if g, ok := face.NominalGlyph(r); ok && g == gid {
			d.used[f][gid] = []rune{r}
			return
		}
	}
	d.used[f][gid] = append([]rune(nil), cluster...)
}

// measure is the width of s at size.
func (d *Doc) measure(s string, size float64) (float64, error) {
	runs, err := d.shape(s, size)
	if err != nil {
		return 0, err
	}
	w := 0.0
	for _, r := range runs {
		w += r.width
	}
	return w, nil
}

// fontMetrics are the font-wide numbers of a face the PDF font descriptor needs, in 1/1000 text space units.
type fontMetrics struct {
	upem                   float64
	ascent, descent        int
	xMin, yMin, xMax, yMax int
}

// metrics reads the face's metrics from its head and hhea tables (sfnt.go).
func (fs *fontSet) metrics(f Face) (fontMetrics, error) {
	t, err := parseSFNT(fs.raw[f])
	if err != nil {
		return fontMetrics{}, err
	}
	head, hhea := t.tables["head"], t.tables["hhea"]
	if len(head) < 54 || len(hhea) < 36 {
		return fontMetrics{}, fmt.Errorf("pdf: %s: head or hhea table too short", f.pdfName())
	}
	upem := float64(be16(head, 18))
	scale := func(v int16) int { return int(float64(v) * 1000 / upem) }
	return fontMetrics{upem: upem, ascent: scale(int16(be16(hhea, 4))), descent: scale(int16(be16(hhea, 6))),
		xMin: scale(int16(be16(head, 36))), yMin: scale(int16(be16(head, 38))), xMax: scale(int16(be16(head, 40))), yMax: scale(int16(be16(head, 42)))}, nil
}
