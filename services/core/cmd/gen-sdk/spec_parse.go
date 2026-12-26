package main

import (
	"fmt"
	"go/types"
	"strings"
)

// newGen builds the declarations the spec (spec.go) lists.
func newGen(src *source, modules []module) (*gen, error) {
	g := &gen{src: src, decls: map[*types.TypeName][]*decl{}, expanding: map[*types.TypeName]bool{}}
	var errs []string
	for _, m := range modules {
		f := &file{module: m.name}
		g.files = append(g.files, f)
		seen := map[string]bool{}
		for _, line := range strings.Split(m.types, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "//") {
				continue
			}
			input := strings.HasPrefix(line, "in ")
			pkgPath, names, ok := strings.Cut(strings.TrimPrefix(line, "in "), ":")
			pkg := src.pkgs[strings.TrimSpace(pkgPath)]
			if !ok || pkg == nil {
				errs = append(errs, fmt.Sprintf("%s: no package in %q", m.name, line))
				continue
			}
			for _, n := range strings.Fields(names) {
				tsName, goName, renamed := strings.Cut(n, "=")
				if !renamed {
					goName = tsName
				}
				obj, _ := pkg.Scope().Lookup(goName).(*types.TypeName)
				if obj == nil {
					errs = append(errs, fmt.Sprintf("%s: no type %s.%s", m.name, pkgPath, goName))
					continue
				}
				if seen[tsName] {
					errs = append(errs, fmt.Sprintf("%s: %s listed twice", m.name, tsName))
					continue
				}
				seen[tsName] = true
				d := &decl{name: tsName, obj: obj, file: f, input: input}
				for _, other := range g.decls[obj] {
					if other.name == tsName && other.same == nil {
						d.same = other
						break
					}
				}
				g.decls[obj] = append(g.decls[obj], d)
				f.decls = append(f.decls, d)
			}
		}
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("spec:\n  %s", strings.Join(errs, "\n  "))
	}
	return g, nil
}

// module is one SDK module's generated file and the Go types it holds.
type module struct {
	name  string
	types string
}
