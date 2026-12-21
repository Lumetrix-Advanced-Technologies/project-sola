package all

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// mdCells splits a Markdown table row into its trimmed cells; a pipe escaped as \| stays inside its cell.
func mdCells(line string) []string {
	line = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "|"), "|")
	var cells []string
	start := 0
	for i := 0; i < len(line); i++ {
		if line[i] == '|' && (i == 0 || line[i-1] != '\\') {
			cells = append(cells, strings.TrimSpace(line[start:i]))
			start = i + 1
		}
	}
	return append(cells, strings.TrimSpace(line[start:]))
}

// mdTable returns the rows of the first table whose header line starts with header, and each row's line number.
func mdTable(lines []string, header string) (rows [][]string, at []int) {
	for i, l := range lines {
		if !strings.HasPrefix(l, header) {
			continue
		}
		for j := i + 2; j < len(lines) && strings.HasPrefix(lines[j], "|"); j++ {
			rows, at = append(rows, mdCells(lines[j])), append(at, j+1)
		}
		break
	}
	return rows, at
}

var (
	// a module id in the contract's tables; in the §1 product map with its manifest Name quoted when the name does not
	// read "<product> · <module>": `ops` ("Owletly ops")
	contractModule = regexp.MustCompile("`([a-z]+)`(?:\\s*\\(\"([^\"]+)\")?")
	// "15 since ADR-0021, 16 since ADR-0023, …" above the tier table
	sinceADR    = regexp.MustCompile(`(\d+) since ADR-(\d{4})`)
	exampleName = regexp.MustCompile("`([^`]+)`")
)

type contractFacts struct{ product, tier, name string }

// The binding contract lists every module all.go registers: once in the §1 product map, in the row of its manifest
// Product, with the manifest Name wherever the map quotes one (and in the examples of manifest names under the map), and
// once in the tier table, in the row of its manifest Tier, under a count ("N since ADR-…") that is the registered count.
// BUG-1057 / BUG-1060: notify (2026-12-07, ADR-0026) was in neither table and the count stopped at "17 since ADR-0025";
// the map quoted "owletly ops" and "owletly connect", while the manifests say "Owletly ops" and "Owletly connect" (D-1081).
// The contract changes only with an ADR and a decision-log row: cite the ADR that added the module.
func TestContractListsEveryRegisteredModule(t *testing.T) {
	needKB(t)
	const rel = "kb/architecture/00-architecture-contract.md"
	lines := strings.Split(readRepoFile(t, rel), "\n")
	mans, names := map[string]contractFacts{}, map[string]bool{}
	for _, m := range Modules() {
		man := m.Manifest()
		mans[man.ID] = contractFacts{man.Product, man.Tier, man.Name}
		names[man.Name] = true
	}

	// §1: the product map
	rows, at := mdTable(lines, "| Brand product |")
	if len(rows) == 0 {
		t.Fatalf("%s: no §1 product map (a table under \"| Brand product |\")", rel)
	}
	inMap := map[string]int{}
	for k, r := range rows {
		if len(r) != 5 {
			t.Errorf("%s:%d: a §1 row with %d cells, want 5", rel, at[k], len(r))
			continue
		}
		product := strings.Trim(r[3], "` ")
		for _, m := range contractModule.FindAllStringSubmatch(r[2], -1) {
			id, quoted := m[1], m[2]
			inMap[id]++
			f, ok := mans[id]
			switch {
			case !ok:
				t.Errorf("%s:%d: §1 lists `%s`, which all.go does not register", rel, at[k], id)
			case f.product != product:
				t.Errorf("%s:%d: §1 lists `%s` under Product `%s`; its manifest says `%s`", rel, at[k], id, product, f.product)
			case quoted != "" && quoted != f.name:
				t.Errorf("%s:%d: §1 quotes `%s` as %q; its manifest Name is %q", rel, at[k], id, quoted, f.name)
			}
		}
	}
	for id, f := range mans {
		if inMap[id] != 1 {
			t.Errorf("%s: the §1 product map lists `%s` %d times, want once, in the row of Product `%s`", rel, id, inMap[id], f.product)
		}
	}
	examples := 0
	for i, l := range lines {
		if !strings.HasPrefix(l, "Manifest `Name`s read") {
			continue
		}
		para := l
		for j := i + 1; j < len(lines) && strings.TrimSpace(lines[j]) != ""; j++ {
			para += " " + lines[j]
		}
		_, eg, _ := strings.Cut(para, "e.g.")
		eg, _, _ = strings.Cut(eg, ";")
		for _, m := range exampleName.FindAllStringSubmatch(eg, -1) {
			examples++
			if !names[m[1]] {
				t.Errorf("%s:%d: the example manifest name %q is no module's Name", rel, i+1, m[1])
			}
		}
	}
	if examples == 0 {
		t.Errorf("%s: no examples of manifest names (\"Manifest `Name`s read …, e.g. `owlERP · Books`, …;\")", rel)
	}

	// §4: the tier table and its count
	counted := false
	for i, l := range lines {
		if !strings.HasPrefix(l, "Registered modules by tier") {
			continue
		}
		counted = true
		ms := sinceADR.FindAllStringSubmatch(l, -1)
		if len(ms) == 0 {
			t.Errorf("%s:%d: no \"N since ADR-…\" count above the tier table", rel, i+1)
			break
		}
		last := ms[len(ms)-1]
		if n, _ := strconv.Atoi(last[1]); n != len(mans) {
			t.Errorf("%s:%d: the last count is %q, but all.go registers %d modules: add \", %d since ADR-…\" (the ADR that added the module)",
				rel, i+1, last[0], len(mans), len(mans))
		}
		if adr, err := filepath.Glob(filepath.Join(repoRoot, "kb", "adr", last[2]+"-*.md")); err != nil || len(adr) == 0 {
			t.Errorf("%s:%d: %q cites ADR-%s, which kb/adr does not have", rel, i+1, last[0], last[2])
		}
		break
	}
	if !counted {
		t.Errorf("%s: no \"Registered modules by tier\" line", rel)
	}
	tiers, tat := mdTable(lines, "| Tier | Modules |")
	if len(tiers) == 0 {
		t.Fatalf("%s: no tier table (a table under \"| Tier | Modules |\")", rel)
	}
	inTier := map[string]int{}
	for k, r := range tiers {
		tier := contractModule.FindStringSubmatch(r[0])
		if len(r) != 2 || tier == nil {
			t.Errorf("%s:%d: a tier row needs a backticked tier and its modules: %v", rel, tat[k], r)
			continue
		}
		for _, m := range contractModule.FindAllStringSubmatch(r[1], -1) {
			id := m[1]
			inTier[id]++
			if f, ok := mans[id]; !ok {
				t.Errorf("%s:%d: the tier table lists `%s`, which all.go does not register", rel, tat[k], id)
			} else if f.tier != tier[1] {
				t.Errorf("%s:%d: `%s` is in tier `%s`; its manifest says `%s`", rel, tat[k], id, tier[1], f.tier)
			}
		}
	}
	for id, f := range mans {
		if inTier[id] != 1 {
			t.Errorf("%s: the tier table lists `%s` %d times, want once, in the `%s` row", rel, id, inTier[id], f.tier)
		}
	}
}
