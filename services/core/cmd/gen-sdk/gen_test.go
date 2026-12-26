package main

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"strings"
	"testing"
)

// TestGeneratedSDKIsCurrent is the CI check of the generated SDK types: packages/sdk/src/generated must be what the Go
// types give (regenerate: cd services/core && go run ./cmd/gen-sdk).
func TestGeneratedSDKIsCurrent(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks the whole module")
	}
	if err := run("../..", true); err != nil {
		t.Fatal(err)
	}
}

// fixture type-checks one source file as package "fixture" (standard library imports only) and renders the spec
// lines given for an SDK module "m" whose hand-written types are hand.
func fixture(t *testing.T, code, lines string, hand ...string) (string, []string) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "fixture.go", "package fixture\n"+code, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	info := &types.Info{Defs: map[*ast.Ident]types.Object{}}
	pkg, err := (&types.Config{Importer: importer.Default()}).Check("fixture", fset, []*ast.File{f}, info)
	if err != nil {
		t.Fatal(err)
	}
	src := &source{pkgs: map[string]*types.Package{"fixture": pkg}, docs: map[types.Object]string{}, consts: map[*types.Package][]*types.Const{}}
	src.collect(f, info, pkg)
	g, err := newGen(src, []module{{"m", lines}})
	if err != nil {
		t.Fatal(err)
	}
	g.hand = map[string][]string{}
	for _, h := range hand {
		g.hand[h] = []string{"m"}
	}
	out := g.render()["m.generated.ts"]
	return out, g.errs
}

func TestRender(t *testing.T) {
	cases := []struct {
		name, code, lines string
		hand              []string
		want              []string // lines the output must contain
		errs              string   // a problem it must report
	}{{
		name: "members",
		code: `
// Status is an order's status.
type Status = string

const (
	Open   Status = "open"
	Closed Status = "closed"
	other         = "other" // untyped: not a member
)

type Order struct {
	ID      string            ` + "`json:\"id\"`" + `
	Note    string            ` + "`json:\"note,omitempty\"`" + ` // a line comment
	Paid    *int64            ` + "`json:\"paid\"`" + `
	Due     *int64            ` + "`json:\"due,omitempty\"`" + `
	Status  Status            ` + "`json:\"status\"`" + `
	Tags    []string          ` + "`json:\"tags\"`" + `
	Raw     []byte            ` + "`json:\"raw\"`" + `
	Meta    map[string]int    ` + "`json:\"meta\"`" + `
	Any     any               ` + "`json:\"any\"`" + `
	Count   int64             ` + "`json:\"count,string\"`" + `
	Skipped string            ` + "`json:\"-\"`" + `
	hidden  string
}`,
		lines: "fixture: Order Status",
		want: []string{"export type Status = 'open' | 'closed'", "/** Status is an order's status. */", "export interface Order {",
			"  id: string", "  /** a line comment */\n  note?: string", "  paid: number | null", "  due?: number", "  status: Status",
			"  tags: string[]", "  raw: string", "  meta: Record<string, number>", "  any: unknown", "  count: string"},
	}, {
		name: "an enum the spec does not list is written out; a struct too",
		code: `
type Kind = string

const (
	A Kind = "a"
	B Kind = "b"
)

type Inner struct {
	K Kind ` + "`json:\"k\"`" + `
}

type Outer struct {
	In  Inner   ` + "`json:\"in\"`" + `
	Ins []Inner ` + "`json:\"ins\"`" + `
}`,
		lines: "fixture: Outer",
		want:  []string{"  in: { k: 'a' | 'b' }", "  ins: { k: 'a' | 'b' }[]"},
	}, {
		name: "a request: every member optional unless the tag requires it; pointers not null",
		code: `
type Input struct {
	Name  string  ` + "`json:\"name\" ts:\"!\"`" + `
	Note  *string ` + "`json:\"note\"`" + `
	Clear *string ` + "`json:\"clear\" ts:\"null\"`" + `
}`,
		lines: "in fixture: Input",
		want:  []string{"  name: string", "  note?: string", "  clear?: string | null"},
	}, {
		name: "ts tags",
		code: `
type T struct {
	A bool              ` + "`json:\"a\" ts:\"true\"`" + `
	B string            ` + "`json:\"b\" ts:\"? 'x' | 'y'\"`" + `
	C []string          ` + "`json:\"c\" ts:\"null\"`" + `
	D string            ` + "`json:\"d,omitempty\" ts:\"!\"`" + `
	E string            ` + "`json:\"e\" ts:\"-\"`" + `
	F map[string]string ` + "`json:\"f\" ts:\"Looser\"`" + `
}`,
		lines: "fixture: T",
		hand:  []string{"Looser"},
		want:  []string{"  a: true", "  b?: 'x' | 'y'", "  c: string[] | null", "  d: string", "  f: Looser", "import type { Looser } from '../modules/m'"},
	}, {
		name: "embedded structs: promoted, or by name when declared",
		code: `
type Base struct {
	ID string ` + "`json:\"id\"`" + `
}

type Flat struct {
	Base
	Name string ` + "`json:\"name\"`" + `
}

type Row struct {
	Base
	Extra string ` + "`json:\"extra\"`" + `
}

type Report struct {
	Rows []Row ` + "`json:\"rows\"`" + `
}`,
		lines: "fixture: Flat Report Base",
		want:  []string{"export interface Flat {\n  id: string\n  name: string\n}", "  rows: (Base & { extra: string })[]"},
	}, {
		name: "a type met inside itself must be declared",
		code: `
type Node struct {
	Next *Node ` + "`json:\"next\"`" + `
}

type Tree struct {
	Root Node ` + "`json:\"root\"`" + `
}`,
		lines: "fixture: Tree",
		errs:  "fixture.Node contains itself",
	}, {
		name: "a type with its own MarshalJSON needs a mapping",
		code: `
type Money struct{ v int }

func (Money) MarshalJSON() ([]byte, error) { return nil, nil }

type Price struct {
	Amount Money ` + "`json:\"amount\"`" + `
}`,
		lines: "fixture: Price",
		errs:  "fixture.Money marshals itself",
	}, {
		name: "a ts tag naming a type nobody declares",
		code: `
type T struct {
	A string ` + "`json:\"a\" ts:\"Nowhere\"`" + `
}`,
		lines: "fixture: T",
		errs:  "a ts tag names Nowhere",
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, errs := fixture(t, tc.code, tc.lines, tc.hand...)
			if tc.errs != "" {
				if !strings.Contains(strings.Join(errs, "\n"), tc.errs) {
					t.Fatalf("want a problem %q, got %q", tc.errs, errs)
				}
				return
			}
			if len(errs) > 0 {
				t.Fatalf("problems: %q", errs)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("missing %q in\n%s", w, out)
				}
			}
		})
	}
}

func TestSpecErrors(t *testing.T) {
	src := &source{pkgs: map[string]*types.Package{"fixture": types.NewPackage("fixture", "fixture")}}
	for _, lines := range []string{"nowhere: T", "fixture: Missing"} {
		if _, err := newGen(src, []module{{"m", lines}}); err == nil {
			t.Errorf("%q: want an error", lines)
		}
	}
}
