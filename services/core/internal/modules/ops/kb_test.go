package ops

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// writeKB lays out a knowledge base with traps: a symlink escaping the root,
// a symlink inside it, a hidden directory, a non-servable file and an image.
func writeKB(t *testing.T) (root, outside string) {
	t.Helper()
	base := t.TempDir()
	root = filepath.Join(base, "kb")
	outside = filepath.Join(base, "outside")
	for _, d := range []string{root, outside, filepath.Join(root, "adr"), filepath.Join(root, ".git"), filepath.Join(root, "img")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(root, "README.md"):          "# Owletly knowledge base\nIndex.",
		filepath.Join(root, "adr", "0014-ops.md"): "# ADR-0014: Manifest-driven ops\nkill switch semantics",
		filepath.Join(root, ".git", "config"):     "[core]",
		filepath.Join(root, "notes.txt"):          "not served",
		filepath.Join(root, "img", "logo.png"):    "\x89PNG\r\n\x1a\n",
		filepath.Join(outside, "secret.md"):       "# TOP SECRET",
		filepath.Join(root, "adr", "big.md"):      string(make([]byte, 4096)),
	}
	for p, c := range files {
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(root, "escape.md")); err != nil {
		t.Skip("symlinks unsupported:", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escapedir")); err != nil {
		t.Fatal(err)
	}
	// relative link inside the root (how git stores them): served
	if err := os.Symlink("README.md", filepath.Join(root, "inside.md")); err != nil {
		t.Fatal(err)
	}
	// absolute link, even to a file inside the root: refused by os.Root
	if err := os.Symlink(filepath.Join(root, "README.md"), filepath.Join(root, "absolute.md")); err != nil {
		t.Fatal(err)
	}
	// relative link climbing out of the root: refused
	if err := os.Symlink("../outside/secret.md", filepath.Join(root, "adr", "climb.md")); err != nil {
		t.Fatal(err)
	}
	return root, outside
}

func TestKBIndexAndRead(t *testing.T) {
	root, _ := writeKB(t)
	k := &kb{dir: func() string { return root }}
	entries, docs, err := k.index(time.Now(), time.Minute, 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]KBEntry{}
	for _, e := range entries {
		paths[e.Path] = e
	}
	for _, want := range []string{"README.md", "adr", "adr/0014-ops.md", "img/logo.png"} {
		if _, ok := paths[want]; !ok {
			t.Errorf("index misses %s: %v", want, entries)
		}
	}
	for _, never := range []string{".git", ".git/config", "notes.txt", "escape.md", "escapedir", "inside.md"} {
		if _, ok := paths[never]; ok {
			t.Errorf("index lists %s", never)
		}
	}
	if paths["adr/0014-ops.md"].Title != "ADR-0014: Manifest-driven ops" || docs["README.md"] == "" {
		t.Errorf("titles/docs: %+v", paths["adr/0014-ops.md"])
	}

	if b, _, err := k.read("README.md", 1<<20); err != nil || string(b) != "# Owletly knowledge base\nIndex." {
		t.Fatalf("read README: %q %v", b, err)
	}
	if b, _, err := k.read("inside.md", 1<<20); err != nil || len(b) == 0 {
		t.Fatalf("symlink inside the root must resolve: %v", err)
	}
	for _, escape := range []string{"escape.md", "escapedir/secret.md", "missing.md", "absolute.md", "adr/climb.md"} {
		_, _, err := k.read(escape, 1<<20)
		if !apperr.IsNotFound(err) {
			t.Errorf("read(%s) = %v, want 404", escape, err)
		}
	}
	if _, _, err := k.read("adr/big.md", 1024); apperr.From(err).Code != "kb_file_too_large" {
		t.Errorf("size cap: %v", err)
	}
	// cache: a new file appears only after the TTL or a re-index
	if err := os.WriteFile(filepath.Join(root, "new.md"), []byte("# New"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, _, _ = k.index(time.Now(), time.Minute, 100, 1<<20)
	for _, e := range entries {
		if e.Path == "new.md" {
			t.Fatal("index should be cached")
		}
	}
	k.invalidate()
	entries, _, _ = k.index(time.Now(), time.Minute, 100, 1<<20)
	found := false
	for _, e := range entries {
		found = found || e.Path == "new.md"
	}
	if !found {
		t.Fatal("re-index must pick up new files")
	}
	// max files
	few, _, _ := (&kb{dir: func() string { return root }}).index(time.Now(), 0, 2, 1<<20)
	if len(few) != 2 {
		t.Fatalf("max files: %d", len(few))
	}
}

func TestKBUnavailable(t *testing.T) {
	for _, dir := range []string{"", filepath.Join(t.TempDir(), "missing")} {
		k := &kb{dir: func() string { return dir }}
		if _, _, err := k.index(time.Now(), time.Minute, 10, 1024); apperr.From(err).Code != "kb_unavailable" {
			t.Fatalf("dir %q: %v", dir, err)
		}
	}
}
