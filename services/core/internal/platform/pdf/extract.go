package pdf

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// ExtractText reads back the text of a document written by this package, in reading order (top to bottom, left to
// right), one line per baseline, the items of a line separated by two spaces and pages by a form feed line. It reads
// the ActualText of every text item (the logical string, so shaped Bengali comes back in logical order), which is
// what tests compare against golden files; it is not a general PDF text extractor.
func ExtractText(b []byte) (string, error) {
	objs, err := objects(b)
	if err != nil {
		return "", err
	}
	// pages in Kids order
	var kids []int
	for _, body := range objs {
		if m := kidsRe.FindSubmatch(body); m != nil {
			for _, k := range refRe.FindAllSubmatch(m[1], -1) {
				n, _ := strconv.Atoi(string(k[1]))
				kids = append(kids, n)
			}
		}
	}
	if len(kids) == 0 {
		return "", fmt.Errorf("pdf: no pages")
	}
	var out strings.Builder
	for pi, pg := range kids {
		m := contentsRe.FindSubmatch(objs[pg])
		if m == nil {
			return "", fmt.Errorf("pdf: page %d without contents", pg)
		}
		n, _ := strconv.Atoi(string(m[1]))
		content, err := streamData(objs[n])
		if err != nil {
			return "", err
		}
		items := textItems(content)
		if pi > 0 {
			out.WriteString("\f\n")
		}
		out.WriteString(layoutLines(items))
	}
	return out.String(), nil
}

var (
	objRe      = regexp.MustCompile(`(?m)^(\d+) 0 obj\n`)
	kidsRe     = regexp.MustCompile(`/Type /Pages /Kids \[([^\]]*)\]`)
	refRe      = regexp.MustCompile(`(\d+) 0 R`)
	contentsRe = regexp.MustCompile(`/Type /Page .*?/Contents (\d+) 0 R`)
	lengthRe   = regexp.MustCompile(`/Length (\d+)`)
	itemRe     = regexp.MustCompile(`(?s)/Span << /ActualText <([0-9A-F]+)> >> BDC\n(.*?)\nEMC`)
	tmRe       = regexp.MustCompile(`1 0 0 1 (-?[0-9.]+) (-?[0-9.]+) Tm`)
)

// objects maps object numbers to their bodies (a stream's body ends after its data, located by /Length).
func objects(b []byte) (map[int][]byte, error) {
	out := map[int][]byte{}
	locs := objRe.FindAllSubmatchIndex(b, -1)
	for i, loc := range locs {
		n, _ := strconv.Atoi(string(b[loc[2]:loc[3]]))
		start := loc[1]
		end := len(b)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		body := b[start:end]
		if j := bytes.Index(body, []byte("\nendobj\n")); j >= 0 && !bytes.Contains(body[:j], []byte("stream\n")) {
			body = body[:j]
		} else if k := bytes.Index(body, []byte("stream\n")); k >= 0 {
			m := lengthRe.FindSubmatch(body[:k])
			if m == nil {
				return nil, fmt.Errorf("pdf: stream object %d without /Length", n)
			}
			l, _ := strconv.Atoi(string(m[1]))
			body = body[:k+len("stream\n")+l]
		}
		out[n] = body
	}
	return out, nil
}

// streamData inflates a stream object's data.
func streamData(obj []byte) ([]byte, error) {
	k := bytes.Index(obj, []byte("stream\n"))
	if k < 0 {
		return nil, fmt.Errorf("pdf: not a stream")
	}
	data := obj[k+len("stream\n"):]
	if !bytes.Contains(obj[:k], []byte("/FlateDecode")) {
		return data, nil
	}
	zr, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(zr)
}

type textItem struct {
	x, y float64
	text string
}

// textItems lists the ActualText spans of a content stream with the position of their first text matrix.
func textItems(content []byte) []textItem {
	var items []textItem
	for _, m := range itemRe.FindAllSubmatch(content, -1) {
		raw, err := hex.DecodeString(string(m[1]))
		if err != nil || len(raw) < 2 {
			continue
		}
		u := make([]uint16, 0, len(raw)/2)
		for i := 2; i+1 < len(raw); i += 2 { // skip the byte-order mark
			u = append(u, uint16(raw[i])<<8|uint16(raw[i+1]))
		}
		it := textItem{text: string(utf16.Decode(u))}
		if p := tmRe.FindSubmatch(m[2]); p != nil {
			it.x, _ = strconv.ParseFloat(string(p[1]), 64)
			it.y, _ = strconv.ParseFloat(string(p[2]), 64)
		}
		items = append(items, it)
	}
	return items
}

// layoutLines groups items by baseline (top first) and orders each line left to right.
func layoutLines(items []textItem) string {
	sort.SliceStable(items, func(i, j int) bool {
		if d := items[i].y - items[j].y; d > 1.5 || d < -1.5 {
			return items[i].y > items[j].y
		}
		return items[i].x < items[j].x
	})
	var out strings.Builder
	lineY := 0.0
	for i, it := range items {
		if i == 0 {
			lineY = it.y
		} else if d := it.y - lineY; d > 1.5 || d < -1.5 {
			out.WriteString("\n")
			lineY = it.y
		} else {
			out.WriteString("  ")
		}
		out.WriteString(it.text)
	}
	out.WriteString("\n")
	return out.String()
}
