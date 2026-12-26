package pdf

import (
	"encoding/binary"
	"fmt"
	"sort"

	"github.com/go-text/typesetting/font"
)

// A minimal TrueType (sfnt) reader and subsetter. A PDF embeds a font program as FontFile2; the spec needs only the
// glyf, head, hhea, hmtx, loca and maxp tables (plus cvt, fpgm and prep when the glyphs are hinted). The subset keeps
// every glyph id (CIDToGIDMap /Identity: the shaped glyph ids are the CIDs) and empties the outlines of the glyphs a
// document does not use, so a 500 KB family shrinks to the few kilobytes of the glyphs on the page.

type sfnt struct {
	tables map[string][]byte
	order  []string // tags in file order
}

func be16(b []byte, off int) uint16 { return binary.BigEndian.Uint16(b[off:]) }
func be32(b []byte, off int) uint32 { return binary.BigEndian.Uint32(b[off:]) }

func parseSFNT(b []byte) (*sfnt, error) {
	if len(b) < 12 || (be32(b, 0) != 0x00010000 && string(b[:4]) != "true") {
		return nil, fmt.Errorf("pdf: not a TrueType font")
	}
	n := int(be16(b, 4))
	if len(b) < 12+16*n {
		return nil, fmt.Errorf("pdf: truncated table directory")
	}
	t := &sfnt{tables: map[string][]byte{}}
	for i := 0; i < n; i++ {
		rec := b[12+16*i:]
		tag := string(rec[:4])
		off, length := int(be32(rec, 8)), int(be32(rec, 12))
		if off < 0 || length < 0 || off+length > len(b) {
			return nil, fmt.Errorf("pdf: table %q out of bounds", tag)
		}
		t.tables[tag] = b[off : off+length]
		t.order = append(t.order, tag)
	}
	return t, nil
}

// loca returns the glyph offsets into glyf (numGlyphs + 1 entries).
func (t *sfnt) loca() ([]uint32, error) {
	head, maxp, loca := t.tables["head"], t.tables["maxp"], t.tables["loca"]
	if len(head) < 54 || len(maxp) < 6 {
		return nil, fmt.Errorf("pdf: head or maxp missing")
	}
	n := int(be16(maxp, 4)) + 1
	long := int16(be16(head, 50)) == 1
	out := make([]uint32, n)
	for i := range out {
		if long {
			if 4*i+4 > len(loca) {
				return nil, fmt.Errorf("pdf: loca too short")
			}
			out[i] = be32(loca, 4*i)
		} else {
			if 2*i+2 > len(loca) {
				return nil, fmt.Errorf("pdf: loca too short")
			}
			out[i] = uint32(be16(loca, 2*i)) * 2
		}
	}
	return out, nil
}

// Composite glyph flags.
const (
	argsAreWords   = 0x0001
	weHaveAScale   = 0x0008
	moreComponents = 0x0020
	weHaveXYScale  = 0x0040
	weHaveTwoByTwo = 0x0080
)

// components lists the glyphs a composite glyph is built from (empty for simple glyphs).
func components(g []byte) []font.GID {
	if len(g) < 10 || int16(be16(g, 0)) >= 0 {
		return nil
	}
	var out []font.GID
	p := 10
	for {
		if p+4 > len(g) {
			return out
		}
		flags, gid := be16(g, p), be16(g, p+2)
		out = append(out, font.GID(gid))
		p += 4
		if flags&argsAreWords != 0 {
			p += 4
		} else {
			p += 2
		}
		switch {
		case flags&weHaveAScale != 0:
			p += 2
		case flags&weHaveXYScale != 0:
			p += 4
		case flags&weHaveTwoByTwo != 0:
			p += 8
		}
		if flags&moreComponents == 0 {
			return out
		}
	}
}

// subset writes a TrueType program with the same glyph ids whose glyf holds only the used glyphs (and the components
// of composite ones); glyph 0 (.notdef) is always kept.
func subset(raw []byte, used map[font.GID][]rune) ([]byte, error) {
	t, err := parseSFNT(raw)
	if err != nil {
		return nil, err
	}
	offsets, err := t.loca()
	if err != nil {
		return nil, err
	}
	glyf := t.tables["glyf"]
	numGlyphs := len(offsets) - 1
	glyphOf := func(gid font.GID) ([]byte, error) {
		if int(gid) >= numGlyphs {
			return nil, fmt.Errorf("pdf: glyph %d beyond numGlyphs %d", gid, numGlyphs)
		}
		s, e := offsets[gid], offsets[gid+1]
		if s > e || int(e) > len(glyf) {
			return nil, fmt.Errorf("pdf: glyph %d has a bad loca range", gid)
		}
		return glyf[s:e], nil
	}
	keep := map[font.GID]bool{0: true}
	queue := []font.GID{0}
	for gid := range used {
		if !keep[gid] {
			keep[gid] = true
			queue = append(queue, gid)
		}
	}
	for len(queue) > 0 {
		gid := queue[0]
		queue = queue[1:]
		g, err := glyphOf(gid)
		if err != nil {
			return nil, err
		}
		for _, c := range components(g) {
			if !keep[c] {
				keep[c] = true
				queue = append(queue, c)
			}
		}
	}
	// new glyf and a long loca
	var newGlyf []byte
	newLoca := make([]byte, 4*(numGlyphs+1))
	for gid := 0; gid <= numGlyphs; gid++ {
		binary.BigEndian.PutUint32(newLoca[4*gid:], uint32(len(newGlyf)))
		if gid == numGlyphs {
			break
		}
		if !keep[font.GID(gid)] {
			continue
		}
		g, _ := glyphOf(font.GID(gid))
		newGlyf = append(newGlyf, g...)
		for len(newGlyf)%4 != 0 {
			newGlyf = append(newGlyf, 0)
		}
	}
	head := append([]byte(nil), t.tables["head"]...)
	binary.BigEndian.PutUint16(head[50:], 1) // indexToLocFormat: long
	binary.BigEndian.PutUint32(head[8:], 0)  // checkSumAdjustment, recomputed below
	out := map[string][]byte{"head": head, "glyf": newGlyf, "loca": newLoca}
	// cmap and OS/2 are not needed with CIDToGIDMap /Identity but are small (a few KB) and make the program a
	// complete TrueType font for the stricter parsers some viewers and print pipelines use.
	for _, tag := range []string{"hhea", "hmtx", "maxp", "cvt ", "fpgm", "prep", "cmap", "OS/2"} {
		if tb, ok := t.tables[tag]; ok {
			out[tag] = tb
		}
	}
	return writeSFNT(out), nil
}

// writeSFNT serialises tables (sorted by tag, as the spec requires) with checksums.
func writeSFNT(tables map[string][]byte) []byte {
	tags := make([]string, 0, len(tables))
	for tag := range tables {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	n := len(tags)
	entrySelector, searchRange := 0, 16
	for searchRange*2 <= 16*n {
		searchRange *= 2
		entrySelector++
	}
	hdr := make([]byte, 12)
	binary.BigEndian.PutUint32(hdr, 0x00010000)
	binary.BigEndian.PutUint16(hdr[4:], uint16(n))
	binary.BigEndian.PutUint16(hdr[6:], uint16(searchRange))
	binary.BigEndian.PutUint16(hdr[8:], uint16(entrySelector))
	binary.BigEndian.PutUint16(hdr[10:], uint16(16*n-searchRange))
	dir := make([]byte, 16*n)
	body := []byte{}
	base := 12 + 16*n
	headOff := -1
	for i, tag := range tags {
		tb := tables[tag]
		for len(body)%4 != 0 {
			body = append(body, 0)
		}
		off := base + len(body)
		if tag == "head" {
			headOff = off
		}
		copy(dir[16*i:], tag)
		binary.BigEndian.PutUint32(dir[16*i+4:], checksum(tb))
		binary.BigEndian.PutUint32(dir[16*i+8:], uint32(off))
		binary.BigEndian.PutUint32(dir[16*i+12:], uint32(len(tb)))
		body = append(body, tb...)
	}
	for len(body)%4 != 0 {
		body = append(body, 0)
	}
	out := append(append(hdr, dir...), body...)
	if headOff >= 0 {
		binary.BigEndian.PutUint32(out[headOff+8:], 0xB1B0AFBA-checksum(out))
	}
	return out
}

// checksum is the sfnt table checksum (sum of big-endian uint32 words, zero padded).
func checksum(b []byte) uint32 {
	var sum uint32
	for i := 0; i < len(b); i += 4 {
		var w uint32
		for j := 0; j < 4; j++ {
			w <<= 8
			if i+j < len(b) {
				w |= uint32(b[i+j])
			}
		}
		sum += w
	}
	return sum
}
