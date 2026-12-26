package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const corePkg = "github.com/patihash/owletly/core/internal/"

// source is the type-checked Go code the SDK types come from: every non-test package under internal/ (the modules,
// contracts, platform and integrations), checked from source over the compiler's export data for everything else, so
// the doc comments are at hand.
type source struct {
	pkgs map[string]*types.Package // by the path below internal/: "modules/identity", "contracts", "platform/money"
	docs map[types.Object]string   // the doc (or line) comment of a type, a struct field or a constant
	// consts lists the constants of each package in source order (the members of an enum, §enum in render.go).
	consts map[*types.Package][]*types.Const
}

// load type-checks the packages under internal/ of the Go module in dir (services/core).
func load(dir string) (*source, error) {
	cmd := exec.Command("go", "list", "-export", "-deps", "-json=ImportPath,Export,Dir,GoFiles", "./internal/...")
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %v: %s", err, stderr.String())
	}
	type listed struct {
		ImportPath, Export, Dir string
		GoFiles                 []string
	}
	exports := map[string]string{}
	var targets []listed
	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		var p listed
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		exports[p.ImportPath] = p.Export
		if strings.HasPrefix(p.ImportPath, corePkg) && !strings.Contains(p.ImportPath, "/testkit") {
			targets = append(targets, p)
		}
	}
	fset := token.NewFileSet()
	imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		f := exports[path]
		if f == "" {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		return os.Open(f)
	})
	src := &source{pkgs: map[string]*types.Package{}, docs: map[types.Object]string{}, consts: map[*types.Package][]*types.Const{}}
	// go list -deps lists a package after its dependencies, so every core package a target imports is checked already:
	// the importer hands that one out (one object per type, its doc comments known) and export data for the rest
	checked := map[string]*types.Package{}
	from := importerFunc(func(path, dir string, mode types.ImportMode) (*types.Package, error) {
		if p := checked[path]; p != nil {
			return p, nil
		}
		return imp.(types.ImporterFrom).ImportFrom(path, dir, mode)
	})
	for _, p := range targets {
		var files []*ast.File
		for _, name := range p.GoFiles {
			f, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			files = append(files, f)
		}
		info := &types.Info{Defs: map[*ast.Ident]types.Object{}}
		conf := types.Config{Importer: from, Error: func(error) {}}
		pkg, err := conf.Check(p.ImportPath, fset, files, info)
		if err != nil {
			return nil, fmt.Errorf("type-check %s: %w", p.ImportPath, err)
		}
		checked[p.ImportPath] = pkg
		src.pkgs[strings.TrimPrefix(p.ImportPath, corePkg)] = pkg
		for _, f := range files {
			src.collect(f, info, pkg)
		}
	}
	return src, nil
}

// collect records the doc comments and the constants of one file.
func (src *source) collect(f *ast.File, info *types.Info, pkg *types.Package) {
	doc := func(obj types.Object, groups ...*ast.CommentGroup) {
		if obj == nil {
			return
		}
		for _, g := range groups {
			if t := strings.TrimSpace(g.Text()); t != "" {
				src.docs[obj] = t
				return
			}
		}
	}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gd.Specs {
			switch s := spec.(type) {
			case *ast.TypeSpec:
				groups := []*ast.CommentGroup{s.Doc, s.Comment}
				if len(gd.Specs) == 1 {
					groups = append(groups, gd.Doc)
				}
				doc(info.Defs[s.Name], nonNil(groups)...)
				if st, ok := s.Type.(*ast.StructType); ok {
					for _, field := range st.Fields.List {
						for _, n := range field.Names {
							doc(info.Defs[n], nonNil([]*ast.CommentGroup{field.Doc, field.Comment})...)
						}
					}
				}
			case *ast.ValueSpec:
				if gd.Tok != token.CONST {
					continue
				}
				for _, n := range s.Names {
					if c, ok := info.Defs[n].(*types.Const); ok {
						doc(c, nonNil([]*ast.CommentGroup{s.Doc, s.Comment})...)
						src.consts[pkg] = append(src.consts[pkg], c)
					}
				}
			}
		}
	}
}

func nonNil(gs []*ast.CommentGroup) []*ast.CommentGroup {
	out := gs[:0:0]
	for _, g := range gs {
		if g != nil {
			out = append(out, g)
		}
	}
	return out
}

type importerFunc func(path, dir string, mode types.ImportMode) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) { return f(path, "", 0) }

func (f importerFunc) ImportFrom(path, dir string, mode types.ImportMode) (*types.Package, error) {
	return f(path, dir, mode)
}
