package ops

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Knowledge base (ADR-0020): kb/ served read-only from OWLETLY_KB_DIR. Only
// Markdown and images are served; every path is checked lexically
// (kbCleanPath) and then opened through an os.Root, which refuses anything
// that escapes the directory — including via symlinks — at the OS level.

// kbImageTypes maps allowed image extensions to their media types.
var kbImageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".svg": "image/svg+xml", ".webp": "image/webp",
}

const kbMarkdownExt = ".md"

// KBEntry is one node of the knowledge-base tree.
type KBEntry struct {
	Path      string     `json:"path"` // slash-separated, relative to the KB root ("adr/0014-...md")
	Title     string     `json:"title"`
	Kind      string     `json:"kind" ts:"'dir' | 'file'"` // file | dir
	Size      int64      `json:"size,omitempty"`
	MediaType string     `json:"media_type,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// KBDocument is a Markdown file.
type KBDocument struct {
	Path      string     `json:"path"`
	Title     string     `json:"title"`
	Markdown  string     `json:"markdown"`
	Size      int64      `json:"size" ts:"?"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// KBHit is one search result.
type KBHit struct {
	Path    string `json:"path"`
	Title   string `json:"title"`
	Snippet string `json:"snippet"`
	Score   int    `json:"score"`
}

// kbCleanPath validates a requested path lexically and returns its cleaned,
// slash-separated form. Rejected (400 kb_path_invalid): empty, absolute,
// backslashes, NUL/control characters, "." or ".." segments, hidden
// segments (".git", ".env"), and extensions other than .md and images.
func kbCleanPath(raw string) (string, error) {
	bad := func(msg string) error { return apperr.BadRequest("kb_path_invalid", msg) }
	p := raw
	if strings.Contains(p, "%") { // chi hands over the raw (escaped) path when the URL had escapes
		u, err := url.PathUnescape(p)
		if err != nil {
			return "", bad("malformed escape in path")
		}
		p = u
	}
	if p == "" {
		return "", bad("path is required")
	}
	if !utf8.ValidString(p) {
		return "", bad("path must be UTF-8")
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return "", bad("control characters are not allowed")
		}
	}
	if strings.Contains(p, `\`) {
		return "", bad("backslashes are not allowed")
	}
	if strings.HasPrefix(p, "/") || filepath.IsAbs(p) || (len(p) > 1 && p[1] == ':' && isASCIILetter(p[0])) {
		return "", bad("absolute paths are not allowed")
	}
	for _, seg := range strings.Split(p, "/") {
		switch {
		case seg == "":
			return "", bad("empty path segment")
		case seg == "." || seg == "..":
			return "", bad("relative segments are not allowed")
		case strings.HasPrefix(seg, "."):
			return "", bad("hidden files are not served")
		}
	}
	clean := path.Clean(p)
	if clean != p || clean == "." || strings.HasPrefix(clean, "../") || clean == ".." {
		return "", bad("path is not canonical")
	}
	if _, ok := kbMediaType(clean); !ok {
		return "", bad("only Markdown (.md) and images (png, jpg, gif, svg, webp) are served")
	}
	return clean, nil
}

func isASCIILetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

// kbMediaType returns the media type for a servable file.
func kbMediaType(p string) (string, bool) {
	ext := strings.ToLower(path.Ext(p))
	if ext == kbMarkdownExt {
		return "text/markdown; charset=utf-8", true
	}
	t, ok := kbImageTypes[ext]
	return t, ok
}

// kb is the knowledge-base reader with a cached index.
type kb struct {
	dir func() string // OWLETLY_KB_DIR (resolved per call: config may be relative)

	mu      sync.Mutex
	builtAt time.Time
	root    string
	entries []KBEntry
	docs    map[string]string // path -> markdown (for search), bounded by maxFiles*maxBytes
	err     error
}

// errKBUnavailable is 503 kb_unavailable.
var errKBUnavailable = apperr.Unavailable("kb_unavailable", "the knowledge base directory (OWLETLY_KB_DIR) is not available")

// rootDir resolves OWLETLY_KB_DIR to an absolute, symlink-free directory.
func (k *kb) rootDir() (string, error) {
	d := strings.TrimSpace(k.dir())
	if d == "" {
		return "", errKBUnavailable
	}
	abs, err := filepath.Abs(d)
	if err != nil {
		return "", errKBUnavailable.Wrap(err)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", errKBUnavailable.Wrap(err)
	}
	fi, err := os.Stat(real)
	if err != nil || !fi.IsDir() {
		return "", errKBUnavailable.Wrap(errors.New("not a directory"))
	}
	return real, nil
}

// invalidate drops the index (ops.reindex_kb).
func (k *kb) invalidate() {
	k.mu.Lock()
	k.builtAt = time.Time{}
	k.entries, k.docs, k.err = nil, nil, nil
	k.mu.Unlock()
}

// index returns the (cached) tree, building it when older than ttl.
func (k *kb) index(now time.Time, ttl time.Duration, maxFiles int, maxBytes int64) ([]KBEntry, map[string]string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.builtAt.IsZero() && ttl > 0 && now.Sub(k.builtAt) < ttl && k.err == nil {
		return k.entries, k.docs, nil
	}
	root, err := k.rootDir()
	if err != nil {
		k.err = err
		return nil, nil, err
	}
	entries, docs, err := buildKBIndex(root, maxFiles, maxBytes)
	if err != nil {
		k.err = err
		return nil, nil, err
	}
	k.root, k.entries, k.docs, k.err, k.builtAt = root, entries, docs, nil, now
	return entries, docs, nil
}

// buildKBIndex walks root (symlinks are not followed; hidden entries skipped).
func buildKBIndex(root string, maxFiles int, maxBytes int64) ([]KBEntry, map[string]string, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, nil, errKBUnavailable.Wrap(err)
	}
	defer r.Close()
	var entries []KBEntry
	docs := map[string]string{}
	err = fs.WalkDir(r.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == "." {
				return err
			}
			return nil // unreadable entry: skip it
		}
		if p == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil // listed trees never follow links; reads still resolve them inside the root
		}
		if len(entries) >= maxFiles {
			return fs.SkipAll
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		mod := info.ModTime().UTC()
		if d.IsDir() {
			entries = append(entries, KBEntry{Path: p, Title: d.Name(), Kind: "dir", UpdatedAt: &mod})
			return nil
		}
		mt, ok := kbMediaType(p)
		if !ok || !info.Mode().IsRegular() {
			return nil
		}
		e := KBEntry{Path: p, Title: d.Name(), Kind: "file", Size: info.Size(), MediaType: mt, UpdatedAt: &mod}
		if strings.HasSuffix(strings.ToLower(p), kbMarkdownExt) && info.Size() <= maxBytes {
			if b, rerr := fs.ReadFile(r.FS(), p); rerr == nil {
				docs[p] = string(b)
				e.Title = markdownTitle(b, d.Name())
			}
		}
		entries = append(entries, e)
		return nil
	})
	if err != nil {
		return nil, nil, errKBUnavailable.Wrap(err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, docs, nil
}

// markdownTitle is the first "# " heading, else the file name without extension.
func markdownTitle(b []byte, name string) string {
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64*1024), 64*1024)
	inFence := false
	for i := 0; sc.Scan() && i < 200; i++ {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
			continue
		}
		if !inFence && strings.HasPrefix(line, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "# "))
		}
	}
	return strings.TrimSuffix(name, path.Ext(name))
}

// read opens one file through os.Root (traversal- and symlink-safe).
// Missing files and escapes are 404; oversized files 413-ish 422.
func (k *kb) read(clean string, maxBytes int64) ([]byte, os.FileInfo, error) {
	root, err := k.rootDir()
	if err != nil {
		return nil, nil, err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, nil, errKBUnavailable.Wrap(err)
	}
	defer r.Close()
	f, err := r.Open(filepath.FromSlash(clean))
	if err != nil {
		return nil, nil, apperr.NotFound("kb file", clean)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil, apperr.NotFound("kb file", clean)
	}
	if info.Size() > maxBytes {
		return nil, nil, apperr.Unprocessable("kb_file_too_large", "file exceeds kb_max_file_bytes")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, nil, apperr.Internal(err)
	}
	if int64(len(b)) > maxBytes {
		return nil, nil, apperr.Unprocessable("kb_file_too_large", "file exceeds kb_max_file_bytes")
	}
	return b, info, nil
}

// searchKB ranks Markdown documents for q: title matches weigh more than body
// matches; each hit carries a short snippet around the first body match.
func searchKB(entries []KBEntry, docs map[string]string, q string, limit int) []KBHit {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return []KBHit{}
	}
	terms := strings.Fields(q)
	titles := map[string]string{}
	for _, e := range entries {
		titles[e.Path] = e.Title
	}
	var hits []KBHit
	for p, body := range docs {
		lb := strings.ToLower(body)
		lt := strings.ToLower(titles[p] + " " + p)
		score := 0
		for _, t := range terms {
			if strings.Contains(lt, t) {
				score += 10
			}
			n := strings.Count(lb, t)
			if n > 20 {
				n = 20
			}
			score += n
		}
		// every term must appear somewhere
		all := true
		for _, t := range terms {
			if !strings.Contains(lb, t) && !strings.Contains(lt, t) {
				all = false
				break
			}
		}
		if !all || score == 0 {
			continue
		}
		hits = append(hits, KBHit{Path: p, Title: titles[p], Snippet: snippet(body, lb, terms[0]), Score: score})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Path < hits[j].Path
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	if hits == nil {
		hits = []KBHit{}
	}
	return hits
}

func snippet(body, lower, term string) string {
	i := strings.Index(lower, term)
	if i < 0 {
		i = 0
	}
	start, end := i-80, i+len(term)+120
	if start < 0 {
		start = 0
	}
	if end > len(body) {
		end = len(body)
	}
	// keep UTF-8 boundaries
	for start > 0 && !utf8.RuneStart(body[start]) {
		start--
	}
	for end < len(body) && !utf8.RuneStart(body[end]) {
		end++
	}
	s := strings.Join(strings.Fields(body[start:end]), " ")
	if start > 0 {
		s = "…" + s
	}
	if end < len(body) {
		s += "…"
	}
	return s
}
