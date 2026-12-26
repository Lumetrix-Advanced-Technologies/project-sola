package all

import (
	"fmt"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// repoRoot is the repository root, seen from this package (services/core/internal/modules/all).
var repoRoot = filepath.Join("..", "..", "..", "..", "..")

// needKB skips the test when the knowledge base is not in this checkout (a build context without kb/).
func needKB(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(repoRoot, "kb", "README.md")); os.IsNotExist(err) {
		t.Skip("kb/ not in this checkout")
	}
}

// repoMarkdown returns README.md and every Markdown file under kb/ as repository-relative slash paths, minus skip.
func repoMarkdown(t *testing.T, skip func(rel string) bool) []string {
	t.Helper()
	needKB(t)
	files := []string{"README.md"}
	err := filepath.WalkDir(filepath.Join(repoRoot, "kb"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return err
		}
		rel, err := filepath.Rel(repoRoot, p)
		if err != nil {
			return err
		}
		if rel = filepath.ToSlash(rel); !skip(rel) {
			files = append(files, rel)
		}
		return nil
	})
	must.NoErr(t, err)
	return files
}

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
	must.NoErr(t, err)
	return string(b)
}

var (
	// gfmDelimiterRow is a GFM table's second line: | --- | :-: | ---: |
	gfmDelimiterRow = regexp.MustCompile(`^\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$`)
	orderedItem     = regexp.MustCompile(`^\d+[.)] `)
)

// gfmCells counts the cells of a table line the way GitHub (cmark-gfm) does: a pipe splits cells even inside a code
// span unless a backslash precedes it (\|, also in \\|); the leading and trailing pipes are optional.
func gfmCells(line string) int {
	line = strings.TrimSpace(line)
	pipes, trailing := 0, false
	for i := 0; i < len(line); i++ {
		if line[i] == '|' && (i == 0 || line[i-1] != '\\') {
			pipes++
			trailing = i == len(line)-1
		}
	}
	cells := pipes + 1
	if strings.HasPrefix(line, "|") {
		cells--
	}
	if trailing {
		cells--
	}
	return cells
}

// startsBlock reports whether a line opens another Markdown block, which ends a table; any other non-blank line right
// under a table is swallowed as one more row (GFM).
func startsBlock(line string) bool {
	l := strings.TrimLeft(line, " ")
	for _, p := range []string{"#", ">", "```", "~~~", "- ", "* ", "+ ", "<"} {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return orderedItem.MatchString(l)
}

// gfmTableDefects lists, as "line: problem", every table row whose cell count differs from its header's (GitHub drops
// the extra cells or leaves the row short) and every line of text glued under a table (it renders as a row).
func gfmTableDefects(doc string) []string {
	var out []string
	lines := strings.Split(doc, "\n")
	fence := ""
	for i := 0; i < len(lines); i++ {
		l := strings.TrimLeft(lines[i], " ")
		if fence != "" {
			if strings.HasPrefix(l, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(l, "```") || strings.HasPrefix(l, "~~~") {
			fence = l[:3]
			continue
		}
		if !strings.HasPrefix(l, "|") || i+1 >= len(lines) || !gfmDelimiterRow.MatchString(strings.TrimSpace(lines[i+1])) {
			continue
		}
		want := gfmCells(l)
		if got := gfmCells(lines[i+1]); got != want {
			out = append(out, fmt.Sprintf("%d: delimiter row has %d cells, the header %d (not rendered as a table)", i+2, got, want))
		}
		j := i + 2
		for ; j < len(lines) && strings.TrimSpace(lines[j]) != ""; j++ {
			row := strings.TrimLeft(lines[j], " ")
			if !strings.HasPrefix(row, "|") {
				if !startsBlock(row) {
					out = append(out, fmt.Sprintf("%d: text directly under a table renders as a row (add a blank line)", j+1))
				}
				break
			}
			if got := gfmCells(row); got > want {
				out = append(out, fmt.Sprintf("%d: %d cells under a %d-column header (line %d); escape a pipe inside code as \\|", j+1, got, want, i+1))
			} else if got < want {
				out = append(out, fmt.Sprintf("%d: %d cells under a %d-column header (line %d); a cell is missing, or the row belongs to another table", j+1, got, want, i+1))
			}
		}
		i = j - 1
	}
	return out
}

// Every table in the README and the knowledge base renders as written on GitHub: each row has its header's cell count
// and nothing is glued under a table. BUG-0601: checkout.md's change history ran on under a five-column review-log
// table, ops.md had two-cell rows in a three-column table, and unescaped pipes inside code spans split cells
// (`payment | dispatch` in the legal research, `GET|PATCH|DELETE` in closer.md, identity.md's MFA routes).
// BUG-1059: kb/logbook/bugs.md is checked too. It was skipped as the orchestrator's, and its index row of BUG-0900
// carried a module cell with bare pipes (identity|sales|shield|closer): nine cells in a six-column table.
func TestKBTablesRenderAsWritten(t *testing.T) {
	files := repoMarkdown(t, func(string) bool { return false })
	for _, rel := range []string{"kb/logbook/bugs.md", "kb/decisions/decision-log.md", "kb/changelog.md"} {
		if !slices.Contains(files, rel) {
			t.Errorf("%s is not checked: the orchestrator's generated rows need the check most", rel)
		}
	}
	for _, rel := range files {
		for _, d := range gfmTableDefects(readRepoFile(t, rel)) {
			t.Errorf("%s:%s", rel, d)
		}
	}
}

func TestGFMTableDefects(t *testing.T) {
	doc := strings.Join([]string{
		"| a | b | c |", // 1
		"|---|---|---|",
		"| 1 | `x \\| y` | 3 |",   // escaped pipe inside code: three cells
		"| `a \\\\| b` | 2 | 3 |", // a backslash before a pipe escapes it, doubled or not (cmark-gfm)
		"| 1 | `x | y` | 3 |",     // 5: four cells
		"| 1 | 2 |",               // 6: two cells
		"",
		"```",
		"| not | a | table |",
		"|---|---|",
		"```",
		"| d | e |", // 12
		"|---|---|",
		"| 1 | 2 |",
		"text glued under the table", // 15
		"",
		"| f | g |",
		"|---|---|",
		"| 1 | 2 |",
		"## a heading ends the table",
		"",
		"| h | i |", // 22; 23: the delimiter row does not match the header
		"|---|---|---|",
		"",
		"| id | module | sev |", // 25
		"|---|---|---|",
		// 27, BUG-1059: bare pipes in a generated module cell (bugs.md's index row of BUG-0900) split it: six cells
		"| BUG-0900 | billing/usage.go, identity|sales|shield|closer usage.go | S3 |",
		"| BUG-0900 | billing/usage.go, identity\\|sales\\|shield\\|closer usage.go | S3 |", // escaped: three cells
	}, "\n")
	got := gfmTableDefects(doc)
	want := []string{"5:", "6:", "15:", "23:", "27:"}
	if len(got) != len(want) {
		t.Fatalf("defects = %q, want lines %v", got, want)
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("defect %d = %q, want line %s", i, got[i], want[i])
		}
	}
}

// adrToBeWritten finds an ADR cited as not written yet: "ADR-0023 (to be written; …)".
var adrToBeWritten = regexp.MustCompile(`ADR-(\d{4})[^()\n]{0,20}\([^)\n]{0,40}to be written`)

// No current document cites an ADR that exists as "to be written". BUG-0642: edu.md and the brand guidelines still
// did so for ADR-0023 after it was accepted. The decision log, the changelog and the logbook are append-only records
// and keep what was true when they were written.
func TestKBCitesWrittenADRsAsWritten(t *testing.T) {
	appendOnly := func(rel string) bool {
		return rel == "kb/decisions/decision-log.md" || rel == "kb/changelog.md" || strings.HasPrefix(rel, "kb/logbook/")
	}
	for _, rel := range repoMarkdown(t, appendOnly) {
		for i, l := range strings.Split(readRepoFile(t, rel), "\n") {
			for _, m := range adrToBeWritten.FindAllStringSubmatch(l, -1) {
				adr, err := filepath.Glob(filepath.Join(repoRoot, "kb", "adr", m[1]+"-*.md"))
				must.NoErr(t, err)
				if len(adr) > 0 {
					t.Errorf("%s:%d: ADR-%s is cited as to be written, but %s exists; link it instead", rel, i+1, m[1],
						filepath.Base(adr[0]))
				}
			}
		}
	}
}

var (
	countWords = []string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "eleven",
		"twelve", "thirteen", "fourteen", "fifteen", "sixteen", "seventeen", "eighteen", "nineteen", "twenty",
		"twenty-one", "twenty-two", "twenty-three", "twenty-four", "twenty-five"}
	// "18 modules", "eighteen modules", "Eighteen modules", "registers **18 modules**"
	moduleCount = regexp.MustCompile(`(?i)\b(\d+|` + strings.Join(countWords, "|") + `)\**\s+modules\b`)
	backticked  = regexp.MustCompile("`([a-z]+)`")
	// the README product table names each brand in bold in its first cell
	readmeBrand = map[string]string{"owletly": "owletly", "erp": "owlerp", "keeper": "owlkeeper", "live": "owllive",
		"xr": "owlxr", "edu": "owledu"}
)

func parseCount(s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	for i, w := range countWords {
		if strings.EqualFold(s, w) {
			return i
		}
	}
	return -1
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// The README and the architecture overview count and list the modules all.go registers. BUG-0795: after notify joined
// (2026-12-07) the README still said "Sixteen modules", "seventeen modules" and "the 17 modules", left notify (and
// connect) out of its product table, and overview §10.2 counted 17 modules in a table without notify.
func TestReadmeAndOverviewCountTheRegisteredModules(t *testing.T) {
	needKB(t)
	registered := map[string]bool{}
	manifests := map[string][3]string{} // id → product, tier, depends on
	for _, m := range Modules() {
		man := m.Manifest()
		registered[man.ID] = true
		deps := "—"
		if len(man.DependsOn) > 0 {
			deps = strings.Join(man.DependsOn, ", ")
		}
		manifests[man.ID] = [3]string{man.Product, man.Tier, deps}
	}
	n := len(registered)
	sameSet := func(where string, got map[string]bool) {
		t.Helper()
		if g, w := sortedKeys(got), sortedKeys(registered); strings.Join(g, ",") != strings.Join(w, ",") {
			t.Errorf("%s lists modules %v, registered are %v", where, g, w)
		}
	}

	// README: every "N modules" is the registered count (the README has no history of counts).
	readme := strings.Split(readRepoFile(t, "README.md"), "\n")
	for i, l := range readme {
		for _, m := range moduleCount.FindAllStringSubmatch(l, -1) {
			if parseCount(m[1]) != n {
				t.Errorf("README.md:%d: %q, but %d modules are registered", i+1, m[0], n)
			}
		}
	}
	// README: the module list after "One Go binary, N modules".
	listed := 0
	for i, l := range readme {
		if k := strings.Index(l, "**One Go binary,"); k >= 0 {
			open, end := strings.Index(l[k:], "("), strings.Index(l[k:], ")")
			if open < 0 || end < open {
				t.Fatalf("README.md:%d: no module list after %q", i+1, "One Go binary")
			}
			got := map[string]bool{}
			for _, m := range backticked.FindAllStringSubmatch(l[k+open:k+end], -1) {
				got[m[1]] = true
			}
			sameSet(fmt.Sprintf("README.md:%d", i+1), got)
			listed++
		}
	}
	if listed != 1 {
		t.Errorf("README.md: %d \"One Go binary\" module lists, want 1", listed)
	}
	// README: the product table puts each module once, in its brand's row (contract §1).
	inTable, rows := map[string]bool{}, 0
	for i := 0; i < len(readme); i++ {
		if !strings.HasPrefix(readme[i], "| Product | Modules |") {
			continue
		}
		for j := i + 2; j < len(readme) && strings.HasPrefix(readme[j], "|"); j++ {
			cells := strings.Split(strings.Trim(readme[j], "|"), "|")
			if len(cells) < 2 {
				continue
			}
			brand := strings.ToLower(strings.TrimSpace(cells[0]))
			rows++
			for _, m := range backticked.FindAllStringSubmatch(cells[1], -1) {
				id := m[1]
				if inTable[id] {
					t.Errorf("README.md:%d: module %s is in the product table twice", j+1, id)
				}
				inTable[id] = true
				if want := "**" + readmeBrand[manifests[id][0]] + "**"; registered[id] && !strings.HasPrefix(brand, want) {
					t.Errorf("README.md:%d: module %s is in the row %q, its product is %s", j+1, id, strings.TrimSpace(cells[0]),
						manifests[id][0])
				}
			}
		}
		break
	}
	if rows == 0 {
		t.Fatal("README.md: no product table (| Product | Modules | …)")
	}
	sameSet("README.md product table", inTable)

	// overview.md: the deployment diagram, the §10.2 heading and count, and one §10.2 table row per module with its
	// manifest's product, tier and dependencies. The dated "Numbers" lines of past releases keep their counts.
	overview := strings.Split(readRepoFile(t, "kb/architecture/overview.md"), "\n")
	claims := 0
	in102 := false
	tableRows := map[string]bool{}
	for i, l := range overview {
		if strings.HasPrefix(l, "### ") {
			in102 = strings.HasPrefix(l, "### 10.2 ")
		}
		claim := strings.Contains(l, `core["owletly-core :8080`) || strings.HasPrefix(l, "### 10.2 ") ||
			strings.Contains(l, "`internal/modules/all/all.go` registers")
		if claim {
			m := moduleCount.FindStringSubmatch(l)
			if m == nil {
				t.Errorf("kb/architecture/overview.md:%d: no module count in %q", i+1, l)
			} else if parseCount(m[1]) != n {
				t.Errorf("kb/architecture/overview.md:%d: %q, but %d modules are registered", i+1, m[0], n)
			}
			claims++
		}
		if !in102 || !strings.HasPrefix(l, "| `") {
			continue
		}
		cells := strings.Split(strings.Trim(l, "|"), "|")
		for k := range cells {
			cells[k] = strings.TrimSpace(cells[k])
		}
		id := strings.Trim(cells[0], "`")
		tableRows[id] = true
		if want, ok := manifests[id]; ok && (len(cells) < 5 || cells[1] != want[0] || cells[2] != want[1] || cells[4] != want[2]) {
			t.Errorf("kb/architecture/overview.md:%d: §10.2 row %q, want product %s, tier %s, depends on %s", i+1, l,
				want[0], want[1], want[2])
		}
	}
	if claims != 3 {
		t.Errorf("kb/architecture/overview.md: found %d of the 3 module counts (diagram, §10.2 heading, all.go sentence)", claims)
	}
	sameSet("kb/architecture/overview.md §10.2 table", tableRows)
}
