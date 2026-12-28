package all

import (
	"fmt"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// portUses is who provides (ports.Provide / ProvideAs) and who resolves (ports.Get / MustGet / Has) each port in
// the modules' code, tests left out. The key is the port as §10.3 names it: contracts.X is X, httpx.X stays httpx.X, and
// an unqualified port (identity's APIKeyScopesFunc, which connect declares again as apiKeyScopesFunc) is matched without
// case. Only real calls count, never a comment that names one.
type portUses struct {
	name                map[string]string // key → the provider's spelling
	contracts           map[string]bool   // the keys of business ports, declared in internal/contracts
	providers, consumer map[string]map[string]bool
}

func portKey(expr string) string {
	expr = strings.TrimPrefix(expr, "contracts.")
	if !strings.Contains(expr, ".") {
		return strings.ToLower(expr)
	}
	return expr
}

func scanPortUses(t *testing.T) portUses {
	t.Helper()
	u := portUses{name: map[string]string{}, contracts: map[string]bool{}, providers: map[string]map[string]bool{},
		consumer: map[string]map[string]bool{}}
	add := func(m map[string]map[string]bool, key, module string) {
		if m[key] == nil {
			m[key] = map[string]bool{}
		}
		m[key][module] = true
	}
	fset := token.NewFileSet()
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return err
		}
		rel, err := filepath.Rel("..", p)
		if err != nil {
			return err
		}
		module := strings.Split(filepath.ToSlash(rel), "/")[0]
		if module == "all" {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			ix, ok := n.(*ast.IndexExpr)
			if !ok {
				return true
			}
			sel, ok := ix.X.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "ports" {
				return true
			}
			port := types.ExprString(ix.Index)
			key := portKey(port)
			switch sel.Sel.Name {
			case "Provide", "ProvideAs":
				add(u.providers, key, module)
				u.name[key] = strings.TrimPrefix(port, "contracts.")
				u.contracts[key] = strings.HasPrefix(port, "contracts.")
			case "Get", "MustGet", "Has":
				add(u.consumer, key, module)
			}
			return true
		})
		return nil
	})
	must.NoErr(t, err)
	return u
}

var (
	portName     = regexp.MustCompile("`([A-Za-z][A-Za-z.]*)`")
	lowerWord    = regexp.MustCompile(`[a-z]+`)
	businessPort = regexp.MustCompile(`(?i)^([a-z]+(?:-[a-z]+)?|\d+) business ports live in ` + "`internal/contracts`")
	tensWords    = map[string]int{"twenty": 20, "thirty": 30, "forty": 40, "fifty": 50, "sixty": 60}
)

// withoutParens drops every parenthesised aside (and so the targets of Markdown links): "connect (last-unit, ops
// decisions)" names connect only.
func withoutParens(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '(':
			depth++
		case r == ')' && depth > 0:
			depth--
		case depth == 0:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// countWord reads "38", "fifteen" or "thirty-eight".
func countWord(s string) int {
	if n := parseCount(s); n >= 0 {
		return n
	}
	tens, unit, _ := strings.Cut(strings.ToLower(s), "-")
	n, ok := tensWords[tens]
	if !ok {
		return -1
	}
	if unit == "" {
		return n
	}
	if u := parseCount(unit); u > 0 && u < 10 {
		return n + u
	}
	return -1
}

// overviewPortRow is one row of a §10.3 table: the ports in its first cell and the words of the other two.
type overviewPortRow struct {
	line                int
	ports               []string
	provided, consumers map[string]bool
}

func words(cell string) map[string]bool {
	out := map[string]bool{}
	for _, w := range lowerWord.FindAllString(cell, -1) {
		out[w] = true
	}
	return out
}

// overviewPortRows reads §10.3 ("### 10.3" up to the next "### ") of the architecture overview: the business-port count
// of its first paragraph and every table row.
func overviewPortRows(t *testing.T, doc string) (count int, rows []overviewPortRow) {
	t.Helper()
	count = -1
	in := false
	for i, l := range strings.Split(doc, "\n") {
		// a #### heading inside §10.3 (10.3.1, the transaction-coupled ports) is a table of another kind
		if strings.HasPrefix(l, "### ") || strings.HasPrefix(l, "#### ") {
			in = strings.HasPrefix(l, "### 10.3 ")
			continue
		}
		if !in {
			continue
		}
		if m := businessPort.FindStringSubmatch(l); m != nil && count < 0 {
			count = countWord(m[1])
		}
		if !strings.HasPrefix(l, "| `") {
			continue
		}
		ports, provided, consumers, ok := portTableRow(t, i+1, l, "10.3", "port, provided by, consumed by")
		if !ok {
			continue
		}
		rows = append(rows, overviewPortRow{line: i + 1, ports: ports, provided: provided, consumers: consumers})
	}
	return count, rows
}

// portTableRow reads a row of the overview's port tables (§10.3, §10.3.1): its ports, the words of its provider cell
// and those of its third cell (parentheses dropped). ok=false, the row reported, when it has not 3 cells (cells names
// the three the table wants).
func portTableRow(t *testing.T, line int, l, section, cells string) (ports []string, provided, third map[string]bool, ok bool) {
	t.Helper()
	cs := strings.Split(strings.Trim(l, "|"), "|")
	if len(cs) != 3 {
		t.Errorf("kb/architecture/overview.md:%d: §%s row with %d cells, want 3 (%s)", line, section, len(cs), cells)
		return nil, nil, nil, false
	}
	for _, m := range portName.FindAllStringSubmatch(withoutParens(cs[0]), -1) {
		ports = append(ports, m[1])
	}
	return ports, words(cs[1]), words(withoutParens(cs[2])), true
}

// The architecture overview's §10.3 lists every port a module provides, with its provider and every module that resolves
// it, and counts the business ports in internal/contracts as they are. BUG-1063: the tables stayed at v0.6 while notify,
// the alpha and the fix round added ports. Invitations, Notifier, FeedbackDesk, Tokens, ProductTaxRates,
// MarketplaceReservations, ConnectPolicies and IdentitySealedSecrets had no row, the removed contracts.Connect kept one,
// consumers such as billing (Orders, Messenger, Risk) were missing and the intro still counted "Fifteen … fourteen more".
func TestOverviewListsEveryProvidedPort(t *testing.T) {
	needKB(t)
	uses := scanPortUses(t)
	count, rows := overviewPortRows(t, readRepoFile(t, "kb/architecture/overview.md"))
	if len(rows) == 0 {
		t.Fatal("kb/architecture/overview.md: no §10.3 port table")
	}
	business := 0
	for _, isContract := range uses.contracts {
		if isContract {
			business++ // not the httpx platform ports, nor identity's APIKeyScopesFunc
		}
	}
	if count != business {
		t.Errorf("kb/architecture/overview.md §10.3 counts %d business ports in internal/contracts, the modules provide %d",
			count, business)
	}
	listed := map[string]bool{}
	for _, r := range rows {
		for _, p := range r.ports {
			key := portKey(p)
			listed[key] = true
			prov, ok := uses.providers[key]
			if !ok {
				t.Errorf("kb/architecture/overview.md:%d: §10.3 lists %s, which no module provides", r.line, p)
				continue
			}
			for _, m := range sortedKeys(prov) {
				if !r.provided[m] {
					t.Errorf("kb/architecture/overview.md:%d: %s is provided by %s, not named in its row", r.line, p, m)
				}
			}
			for _, m := range sortedKeys(uses.consumer[key]) {
				if !prov[m] && !r.consumers[m] {
					t.Errorf("kb/architecture/overview.md:%d: %s is resolved by %s, missing from \"Consumed by\"", r.line, p, m)
				}
			}
		}
	}
	var missing []string
	for key := range uses.providers {
		if !listed[key] {
			missing = append(missing, fmt.Sprintf("%s (provided by %s)", uses.name[key], strings.Join(sortedKeys(uses.providers[key]), ", ")))
		}
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("kb/architecture/overview.md §10.3 has no row for the port %s", m)
	}
}

func TestOverviewPortRowsAndCounts(t *testing.T) {
	doc := strings.Join([]string{
		"### 10.3 Ports",
		"",
		"Thirty-eight business ports live in `internal/contracts`, each provided by one module.",
		"",
		"| Port | Provided by | Consumed by |",
		"|---|---|---|",
		"| `MetaSealedSecrets`, `PaymentsSealedSecrets` (both `SealedSecrets`) | closer, payments | connect (`connect.rewrap_secrets`, the shield of ops) |",
		"| `httpx.Authenticator` | identity (ops decorates it) | the HTTP router |",
		"",
		"### 10.4 Next",
		"| `Ignored` | x | y |",
	}, "\n")
	count, rows := overviewPortRows(t, doc)
	if count != 38 || len(rows) != 2 {
		t.Fatalf("count %d, rows %d: want 38 and 2", count, len(rows))
	}
	if got := strings.Join(rows[0].ports, ","); got != "MetaSealedSecrets,PaymentsSealedSecrets" {
		t.Errorf("ports %q: the parenthesised interface type is not a port", got)
	}
	if !rows[0].consumers["connect"] || rows[0].consumers["shield"] || rows[0].consumers["ops"] {
		t.Errorf("consumers %v: an aside in parentheses names no consumer", sortedKeys(rows[0].consumers))
	}
	if !rows[1].provided["ops"] || rows[1].ports[0] != "httpx.Authenticator" {
		t.Errorf("row %+v: the provider cell keeps its asides (ops provides the fallback authenticator)", rows[1])
	}
	for s, want := range map[string]int{"38": 38, "fifteen": 15, "Thirty-eight": 38, "twenty": 20, "forty-two": 42, "lots": -1} {
		if got := countWord(s); got != want {
			t.Errorf("countWord(%q) = %d, want %d", s, got, want)
		}
	}
	if portKey("contracts.Notifier") != "notifier" || portKey("httpx.Authenticator") != "httpx.Authenticator" ||
		portKey("apiKeyScopesFunc") != portKey("APIKeyScopesFunc") {
		t.Error("portKey: contracts ports and unqualified ports are matched without case, httpx ports as written")
	}
}
