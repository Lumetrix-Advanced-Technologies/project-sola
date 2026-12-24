// Package pdf is a small PDF 1.4 writer for the documents owletly-core renders itself (the Mushak-6.3 tax invoice,
// kb/runbooks/tax.md): A4 pages, text in Bengali and English, lines and boxes. It is pure Go, with no browser and no
// Go PDF library: Bengali needs OpenType shaping (pre-base vowel reordering, conjuncts, mark positioning) that no Go
// PDF library performs, so text is shaped by github.com/go-text/typesetting (a HarfBuzz port) and written as glyph ids
// of the embedded, subset Noto fonts (fonts/README.md: SIL OFL 1.1). Every text item carries the logical text as
// marked-content ActualText, so text extraction (pdftotext, ExtractText) reads the document in reading order.
//
// Coordinates given to the methods are points from the TOP-left corner of the page (y grows downwards, as in a
// layout); they are converted to PDF space on output.
package pdf

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/go-text/typesetting/font"
)

// A4 in points.
const (
	A4Width  = 595.28
	A4Height = 841.89
)

// Style is the size (points) and weight of a text item. Bold is emulated by stroking the outline (the fonts ship in
// one weight: fonts/README.md).
type Style struct {
	Size float64
	Bold bool
}

// Doc is one document being written.
type Doc struct {
	title   string
	created time.Time
	w, h    float64
	pages   []*bytes.Buffer
	cur     int // the page drawing methods write to
	used    [faceCount]map[font.GID][]rune
}

// New starts an A4 portrait document. created is the document's CreationDate (the issue time of what it prints: the
// output is a pure function of its inputs).
func New(title string, created time.Time) *Doc {
	return &Doc{title: title, created: created, w: A4Width, h: A4Height}
}

// PageSize is the page width and height in points.
func (d *Doc) PageSize() (w, h float64) { return d.w, d.h }

// AddPage starts a new page; drawing methods write to it until the next AddPage or SelectPage.
func (d *Doc) AddPage() {
	d.pages = append(d.pages, &bytes.Buffer{})
	d.cur = len(d.pages) - 1
}

// PageCount is the number of pages so far.
func (d *Doc) PageCount() int { return len(d.pages) }

// SelectPage makes page i (0-based) the one drawing methods write to (page footers "1 of N" after the layout).
func (d *Doc) SelectPage(i int) {
	if i >= 0 && i < len(d.pages) {
		d.cur = i
	}
}

func (d *Doc) page() *bytes.Buffer {
	if len(d.pages) == 0 {
		d.AddPage()
	}
	return d.pages[d.cur]
}

// num formats a coordinate for the content stream.
func num(v float64) string {
	s := strconv.FormatFloat(v, 'f', 3, 64)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

// Width measures s in st.
func (d *Doc) Width(st Style, s string) (float64, error) { return d.measure(s, st.Size) }

// Text draws s with its baseline at y, starting at x, and returns the width drawn.
func (d *Doc) Text(x, y float64, st Style, s string) (float64, error) {
	s = strings.TrimRight(s, " ")
	if s == "" {
		return 0, nil
	}
	runs, err := d.shape(s, st.Size)
	if err != nil {
		return 0, err
	}
	b := d.page()
	b.WriteString("q\n")
	if st.Bold {
		fmt.Fprintf(b, "%s w 1 j 1 J\n", num(st.Size*0.028))
	}
	// The marked-content span opens inside the text object and closes before ET and Q: a reader that replaces the
	// glyphs by the ActualText (poppler) takes the font, size and position from the state current at EMC, and after
	// Q that state has no font (zero-height words, a scrambled reading order).
	fmt.Fprintf(b, "BT\n/Span << /ActualText <%s> >> BDC\n", utf16Hex(s))
	if st.Bold {
		b.WriteString("2 Tr\n")
	}
	pen, width := x, 0.0
	for _, r := range runs {
		fmt.Fprintf(b, "/%s %s Tf 1 0 0 1 %s %s Tm\n", r.face.resource(), num(st.Size), num(pen), num(d.h-y))
		d.writeRun(b, r, st.Size)
		pen += r.width
		width += r.width
	}
	b.WriteString("EMC\nET\nQ\n")
	return width, nil
}

// writeRun shows one run as TJ arrays: the PDF pen moves by each glyph's own advance (the W array), so the difference
// to the shaper's advance and the glyph offsets become kerning adjustments (thousandths of text space, positive
// moves left); a vertical offset (a mark placed by GPOS) becomes a text rise around that glyph.
func (d *Doc) writeRun(b *bytes.Buffer, r run, size float64) {
	rise := 0.0
	var items []string
	flush := func() {
		if len(items) > 0 {
			fmt.Fprintf(b, "[%s] TJ\n", strings.Join(items, " "))
			items = nil
		}
	}
	cum, applied := 0.0, 0.0 // Σ(shaper advance − font advance) so far; the shift already written into the pen
	for _, g := range r.glyphs {
		if g.yoff != rise {
			flush()
			rise = g.yoff
			fmt.Fprintf(b, "%s Ts\n", num(rise))
		}
		// the pen is at Σ font advances + applied; the glyph belongs at Σ shaper advances + its own offset
		if want := cum + g.xoff; want-applied > 0.001 || want-applied < -0.001 {
			items = append(items, num(-(want-applied)*1000/size))
			applied = want
		}
		items = append(items, fmt.Sprintf("<%04X>", uint32(g.gid)))
		cum += g.adv - g.hmtx
	}
	flush()
	if rise != 0 {
		b.WriteString("0 Ts\n")
	}
}

// TextRight draws s ending at xRight.
func (d *Doc) TextRight(xRight, y float64, st Style, s string) error {
	w, err := d.Width(st, s)
	if err != nil {
		return err
	}
	_, err = d.Text(xRight-w, y, st, s)
	return err
}

// TextCenter draws s centred on xMid.
func (d *Doc) TextCenter(xMid, y float64, st Style, s string) error {
	w, err := d.Width(st, s)
	if err != nil {
		return err
	}
	_, err = d.Text(xMid-w/2, y, st, s)
	return err
}

// Wrap breaks s into lines no wider than maxWidth, at spaces when it can and inside a word when it must.
func (d *Doc) Wrap(st Style, s string, maxWidth float64) ([]string, error) {
	var lines []string
	for _, para := range strings.Split(s, "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			lines = append(lines, "")
			continue
		}
		cur := ""
		for _, w := range words {
			cand := w
			if cur != "" {
				cand = cur + " " + w
			}
			wd, err := d.Width(st, cand)
			if err != nil {
				return nil, err
			}
			if wd <= maxWidth {
				cur = cand
				continue
			}
			if cur != "" {
				lines = append(lines, cur)
			}
			// a word wider than the column is cut by runes
			for {
				ww, err := d.Width(st, w)
				if err != nil {
					return nil, err
				}
				if ww <= maxWidth {
					break
				}
				rs := []rune(w)
				cut := len(rs) - 1
				for cut > 1 {
					if pw, _ := d.Width(st, string(rs[:cut])); pw <= maxWidth {
						break
					}
					cut--
				}
				lines = append(lines, string(rs[:cut]))
				w = string(rs[cut:])
			}
			cur = w
		}
		lines = append(lines, cur)
	}
	return lines, nil
}

// Line draws a straight line of the given width.
func (d *Doc) Line(x1, y1, x2, y2, width float64) {
	fmt.Fprintf(d.page(), "q %s w %s %s m %s %s l S Q\n", num(width), num(x1), num(d.h-y1), num(x2), num(d.h-y2))
}

// Rect strokes a rectangle; (x, y) is its top-left corner.
func (d *Doc) Rect(x, y, w, h, width float64) {
	fmt.Fprintf(d.page(), "q %s w %s %s %s %s re S Q\n", num(width), num(x), num(d.h-y-h), num(w), num(h))
}

// FillRect fills a rectangle with a grey level (0 black, 1 white).
func (d *Doc) FillRect(x, y, w, h, grey float64) {
	fmt.Fprintf(d.page(), "q %s g %s %s %s %s re f Q\n", num(grey), num(x), num(d.h-y-h), num(w), num(h))
}

// --- output --------------------------------------------------------------------------------------------------------

// writer collects numbered objects and writes the file with its cross-reference table.
type writer struct {
	objs [][]byte // index i holds object i+1
}

func (w *writer) alloc() int {
	w.objs = append(w.objs, nil)
	return len(w.objs)
}

func (w *writer) set(id int, body string) { w.objs[id-1] = []byte(body) }

func (w *writer) setStream(id int, dict string, data []byte) {
	var zb bytes.Buffer
	zw := zlib.NewWriter(&zb)
	zw.Write(data)
	zw.Close()
	w.objs[id-1] = append([]byte(fmt.Sprintf("<< %s /Length %d /Filter /FlateDecode >>\nstream\n", dict, zb.Len())),
		append(zb.Bytes(), []byte("\nendstream")...)...)
}

func (w *writer) bytes(root, info int) []byte {
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	offsets := make([]int, len(w.objs))
	for i, body := range w.objs {
		offsets[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n", i+1)
		out.Write(body)
		out.WriteString("\nendobj\n")
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(w.objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root %d 0 R /Info %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(w.objs)+1, root, info, xref)
	return out.Bytes()
}

// pdfString escapes s as a PDF literal string (UTF-16BE with a byte-order mark when it is not ASCII).
func pdfString(s string) string {
	ascii := true
	for _, r := range s {
		if r > 126 || r < 32 {
			ascii = false
			break
		}
	}
	if !ascii {
		return "<" + utf16Hex(s) + ">"
	}
	r := strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`)
	return "(" + r.Replace(s) + ")"
}

// utf16Hex is s as big-endian UTF-16 with a byte-order mark, hex encoded (ActualText, ToUnicode, strings).
func utf16Hex(s string) string {
	var b strings.Builder
	b.WriteString("FEFF")
	for _, u := range utf16.Encode([]rune(s)) {
		fmt.Fprintf(&b, "%04X", u)
	}
	return b.String()
}

// Bytes writes the document.
func (d *Doc) Bytes() ([]byte, error) {
	fs, err := loadFonts()
	if err != nil {
		return nil, err
	}
	if len(d.pages) == 0 {
		d.AddPage()
	}
	w := &writer{}
	catalog, pagesObj, info := w.alloc(), w.alloc(), w.alloc()
	fontIDs := map[Face]int{}
	var fontRes []string
	for f := Face(0); f < faceCount; f++ {
		if len(d.used[f]) == 0 {
			continue
		}
		fontIDs[f] = w.alloc()
		fontRes = append(fontRes, fmt.Sprintf("/%s %d 0 R", f.resource(), fontIDs[f]))
	}
	resources := fmt.Sprintf("<< /Font << %s >> /ProcSet [/PDF /Text] >>", strings.Join(fontRes, " "))
	var kids []string
	for _, content := range d.pages {
		pg, cs := w.alloc(), w.alloc()
		w.set(pg, fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 %s %s] /Resources %s /Contents %d 0 R >>",
			pagesObj, num(d.w), num(d.h), resources, cs))
		w.setStream(cs, "", content.Bytes())
		kids = append(kids, fmt.Sprintf("%d 0 R", pg))
	}
	w.set(catalog, fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", pagesObj))
	w.set(pagesObj, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(kids)))
	w.set(info, fmt.Sprintf("<< /Title %s /Producer (Owletly core) /CreationDate (D:%s) >>", pdfString(d.title), d.created.UTC().Format("20060102150405Z")))
	for f := Face(0); f < faceCount; f++ { // in face order, never map order: the bytes are a pure function of the document
		if id, ok := fontIDs[f]; ok {
			if err := d.writeFont(w, fs, f, id); err != nil {
				return nil, err
			}
		}
	}
	return w.bytes(catalog, info), nil
}

// writeFont writes the Type0 font, its CIDFontType2 descendant, descriptor, subset program and ToUnicode CMap.
func (d *Doc) writeFont(w *writer, fs *fontSet, f Face, type0 int) error {
	m, err := fs.metrics(f)
	if err != nil {
		return err
	}
	prog, err := subset(fs.raw[f], d.used[f])
	if err != nil {
		return err
	}
	cid, desc, file, tounicode := w.alloc(), w.alloc(), w.alloc(), w.alloc()
	name := f.pdfName()
	w.set(type0, fmt.Sprintf("<< /Type /Font /Subtype /Type0 /BaseFont /%s /Encoding /Identity-H /DescendantFonts [%d 0 R] /ToUnicode %d 0 R >>", name, cid, tounicode))
	gids := make([]int, 0, len(d.used[f]))
	for gid := range d.used[f] {
		gids = append(gids, int(gid))
	}
	sort.Ints(gids)
	fs.mu.Lock()
	var widths []string
	for _, gid := range gids {
		adv := float64(fs.faces[f].HorizontalAdvance(font.GID(gid))) * 1000 / m.upem
		widths = append(widths, fmt.Sprintf("%d [%d]", gid, int(adv+0.5)))
	}
	fs.mu.Unlock()
	w.set(cid, fmt.Sprintf("<< /Type /Font /Subtype /CIDFontType2 /BaseFont /%s /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> "+
		"/FontDescriptor %d 0 R /DW 1000 /W [%s] /CIDToGIDMap /Identity >>", name, desc, strings.Join(widths, " ")))
	w.set(desc, fmt.Sprintf("<< /Type /FontDescriptor /FontName /%s /Flags 4 /FontBBox [%d %d %d %d] /ItalicAngle 0 /Ascent %d /Descent %d /CapHeight 700 /StemV 80 /FontFile2 %d 0 R >>",
		name, m.xMin, m.yMin, m.xMax, m.yMax, m.ascent, m.descent, file))
	w.setStream(file, fmt.Sprintf("/Length1 %d", len(prog)), prog)
	var cmap strings.Builder
	cmap.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n" +
		"/CMapName /Adobe-Identity-UCS def\n/CMapType 2 def\n1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n")
	for i := 0; i < len(gids); i += 100 {
		end := min(i+100, len(gids))
		fmt.Fprintf(&cmap, "%d beginbfchar\n", end-i)
		for _, gid := range gids[i:end] {
			var hex strings.Builder
			for _, u := range utf16.Encode(d.used[f][font.GID(gid)]) {
				fmt.Fprintf(&hex, "%04X", u)
			}
			fmt.Fprintf(&cmap, "<%04X> <%s>\n", gid, hex.String())
		}
		cmap.WriteString("endbfchar\n")
	}
	cmap.WriteString("endcmap\nCMapName currentdict /CMap defineresource pop\nend\nend\n")
	w.setStream(tounicode, "", []byte(cmap.String()))
	return nil
}
