// Command gen-sdk writes the TypeScript types of the SDK (packages/sdk/src/generated/<module>.generated.ts) from the
// Go types the API reads and answers, so the SDK never mirrors them by hand (kb/architecture/compaction.md §9, D-1695).
// spec.go lists, per SDK module, the Go types it holds; each SDK module (packages/sdk/src/modules/<module>.ts)
// re-exports its file and keeps only what Go does not say (the client functions, query keys and helpers).
//
//	cd services/core && go run ./cmd/gen-sdk           # rewrite the generated files
//	cd services/core && go run ./cmd/gen-sdk -check    # exit 1 when one is not current (CI: TestGeneratedSDKIsCurrent)
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// outDir is the generated folder, relative to services/core.
var outDir = filepath.Join("..", "..", "packages", "sdk", "src", "generated")

func main() {
	check := flag.Bool("check", false, "report the files that are not current instead of writing them")
	flag.Parse()
	if err := run(".", *check); err != nil {
		fmt.Fprintln(os.Stderr, "gen-sdk:", err)
		os.Exit(1)
	}
}

// run generates the files from the Go module in core (services/core) and writes them, or (check) reports the ones
// that are not current.
func run(core string, check bool) error {
	files, err := generate(core)
	if err != nil {
		return err
	}
	dir := filepath.Join(core, outDir)
	if !check {
		return write(files, dir)
	}
	stale, err := compare(files, dir)
	if err != nil {
		return err
	}
	if len(stale) > 0 {
		return fmt.Errorf("not current: %s (run: cd services/core && go run ./cmd/gen-sdk)", strings.Join(stale, ", "))
	}
	return nil
}

// generate renders every generated file from the Go module in dir (services/core).
func generate(dir string) (map[string]string, error) {
	src, err := load(dir)
	if err != nil {
		return nil, err
	}
	g, err := newGen(src, spec)
	if err != nil {
		return nil, err
	}
	if g.hand, err = handTypes(filepath.Join(dir, outDir, "..", "modules")); err != nil {
		return nil, err
	}
	files := g.render()
	if len(g.errs) > 0 {
		sort.Strings(g.errs)
		return nil, fmt.Errorf("%d problems:\n  %s", len(g.errs), strings.Join(g.errs, "\n  "))
	}
	return files, nil
}

// compare lists the generated files that differ from dir (missing, changed, or there and no longer generated).
func compare(files map[string]string, dir string) ([]string, error) {
	var stale []string
	for name, text := range files {
		have, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if !bytes.Equal(have, []byte(text)) {
			stale = append(stale, name)
		}
	}
	old, err := filepath.Glob(filepath.Join(dir, "*.generated.ts"))
	if err != nil {
		return nil, err
	}
	for _, p := range old {
		if _, ok := files[filepath.Base(p)]; !ok {
			stale = append(stale, filepath.Base(p))
		}
	}
	sort.Strings(stale)
	return stale, nil
}

// write replaces the generated files in dir with files.
func write(files map[string]string, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	old, err := filepath.Glob(filepath.Join(dir, "*.generated.ts"))
	if err != nil {
		return err
	}
	for _, p := range old {
		if _, ok := files[filepath.Base(p)]; !ok {
			if err := os.Remove(p); err != nil {
				return err
			}
		}
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// handTypes lists the types the SDK modules in dir declare themselves (a ts tag may name one).
func handTypes(dir string) (map[string][]string, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.ts"))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	out := map[string][]string{}
	for _, p := range paths {
		if strings.HasSuffix(p, ".test.ts") {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		mod := strings.TrimSuffix(filepath.Base(p), ".ts")
		for _, m := range exportedType.FindAllStringSubmatch(string(b), -1) {
			out[m[1]] = append(out[m[1]], mod)
		}
	}
	return out, nil
}

var exportedType = regexp.MustCompile(`(?m)^export (?:interface|type) (\w+)`)
