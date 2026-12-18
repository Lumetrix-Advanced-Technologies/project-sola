package all

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// kbModulesDir is kb/architecture/modules, seen from this package (services/core/internal/modules/all).
var kbModulesDir = filepath.Join("..", "..", "..", "..", "..", "kb", "architecture", "modules")

// brandOf is the contract §1 product map: the brand product each manifest Product sells under.
var brandOf = map[string]string{"owletly": "Owletly, the parent", "erp": "owlERP", "keeper": "owlKEEPER", "live": "owlLIVE",
	"xr": "owlXR", "edu": "owlEDU"}

func readKBModuleDoc(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(kbModulesDir, name))
	if os.IsNotExist(err) && name == "README.md" {
		t.Skip("kb/architecture/modules not in this checkout")
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The module index in kb/architecture/modules/README.md has exactly one row per registered module, with the manifest's
// doc, brand product, tier and dependencies. BUG-0482: payments, billing, notify and edu had no row; BUG-0649: the brand
// products were the retired "owletly books / closer / shield …" names instead of owlERP, owlKEEPER, owlLIVE, owlXR.
func TestModuleIndexMatchesManifests(t *testing.T) {
	readme := readKBModuleDoc(t, "README.md")
	rows := map[string][]string{}
	for _, line := range strings.Split(readme, "\n") {
		if strings.HasPrefix(line, "## ") {
			break // the index sits above "## Rules"; the template below it has its own tables
		}
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if len(cells) != 5 {
			t.Errorf("modules/README.md index row has %d cells, want 5: %s", len(cells), line)
			continue
		}
		rows[strings.Trim(cells[0], "`")] = cells
	}
	registered := map[string]bool{}
	for _, m := range Modules() {
		man := m.Manifest()
		registered[man.ID] = true
		r, ok := rows[man.ID]
		if !ok {
			t.Errorf("modules/README.md has no index row for module %s", man.ID)
			continue
		}
		if r[1] != "`"+man.ID+".md`" {
			t.Errorf("module %s: doc %s, want `%s.md`", man.ID, r[1], man.ID)
		}
		if want := fmt.Sprintf("%s (`%s`)", brandOf[man.Product], man.Product); !strings.HasPrefix(r[2], want) {
			t.Errorf("module %s: brand product %q, want it to start with %q (contract §1)", man.ID, r[2], want)
		}
		if r[3] != man.Tier {
			t.Errorf("module %s: tier %q, want %q", man.ID, r[3], man.Tier)
		}
		deps := "—"
		if len(man.DependsOn) > 0 {
			deps = strings.Join(man.DependsOn, ", ")
		}
		if r[4] != deps && !strings.HasPrefix(r[4], deps+" (") {
			t.Errorf("module %s: depends on %q, want %q (the manifest's DependsOn)", man.ID, r[4], deps)
		}
	}
	for id := range rows {
		if !registered[id] {
			t.Errorf("modules/README.md has a row for %s, which is not a registered module", id)
		}
	}
	docs, err := filepath.Glob(filepath.Join(kbModulesDir, "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		if id := strings.TrimSuffix(filepath.Base(d), ".md"); id != "README" && !registered[id] {
			t.Errorf("kb/architecture/modules/%s.md documents no registered module", id)
		}
	}
}

var (
	// a retired product name: the modules belong to owlERP, owlKEEPER, owlLIVE and owlXR since the rebrand (D-662)
	retiredProduct = regexp.MustCompile(`(?i)\bowletly (books|stock|shield|pulse|crm|sales|checkout|closer|live|try|play)\b`)
	// the name in capitals outside code (OWLETLY_* settings and the OWLETLY stream are code): D-1081 writes "Owletly"
	capitalName = regexp.MustCompile(`\bOWLETLY(?:[^\w-]|$)`)
	// the internal entity shown as an issuer: the public issuer is "Lumetrix · Owletly team" on every rail (D-1081, B-01)
	internalIssuer = regexp.MustCompile(`(?i)patiHash · \S+ team`)
	codeSpan       = regexp.MustCompile("`[^`]*`")
	struckThrough  = regexp.MustCompile(`~~[^~]*~~`) // history kept as written (KB README)
)

// Every module document's title and "ID / Product / Name" row quote the manifest (contract §1: product `erp`, name
// "owlERP · Books"), and no module document uses a retired product name, the name in capitals or the internal entity as
// an issuer. BUG-0649: titles and rows said "owletly books" / `books` / `closer`, billing.md quoted the issuer
// "patiHash · OWLETLY team" (the code says "Lumetrix · Owletly team") and "pays **OWLETLY**".
func TestModuleDocsQuoteTheirManifest(t *testing.T) {
	readKBModuleDoc(t, "README.md") // skips without the KB
	for _, m := range Modules() {
		man := m.Manifest()
		lines := strings.Split(readKBModuleDoc(t, man.ID+".md"), "\n")
		if prefix := "# " + man.ID + " — "; !strings.HasPrefix(lines[0], prefix) || !strings.Contains(lines[0], man.Name) {
			t.Errorf("%s.md title %q: want %q and the manifest name %q", man.ID, lines[0], prefix, man.Name)
		}
		for _, l := range lines {
			if !strings.HasPrefix(l, "| ID / Product / Name |") {
				continue
			}
			if want := fmt.Sprintf("| ID / Product / Name | `%s` / `%s` / `%s`", man.ID, man.Product, man.Name); !strings.HasPrefix(l, want) {
				t.Errorf("%s.md: %q, want it to start with %q", man.ID, l, want)
			}
		}
	}
	docs, err := filepath.Glob(filepath.Join(kbModulesDir, "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		name := filepath.Base(d)
		for i, l := range strings.Split(readKBModuleDoc(t, name), "\n") {
			prose := struckThrough.ReplaceAllString(codeSpan.ReplaceAllString(l, ""), "")
			if s := retiredProduct.FindString(prose); s != "" {
				t.Errorf("%s:%d: retired product name %q (contract §1 product map)", name, i+1, s)
			}
			if capitalName.MatchString(prose) {
				t.Errorf("%s:%d: OWLETLY in capitals outside code; the name is written Owletly (D-1081)", name, i+1)
			}
			if s := internalIssuer.FindString(l); s != "" {
				t.Errorf("%s:%d: %q names the internal entity as an issuer; the public issuer is Lumetrix · Owletly team (D-1081)", name, i+1, s)
			}
		}
	}
}
