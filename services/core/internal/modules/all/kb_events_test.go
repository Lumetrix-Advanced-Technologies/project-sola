package all

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var (
	// an event type in the first cell of a §3 row; ".paid" after "`billing.invoice.issued` /" is the sibling billing.invoice.paid
	catalogType = regexp.MustCompile("`(\\.?[a-z_]+(?:\\.[a-z_]+)*)`")
	asBuilt     = regexp.MustCompile(`As built \(\d{4}-\d{2}-\d{2}\): (\d+) event types are published by (\d+) modules, (\d+) consumed patterns`)
	// "Producer totals as built (…): identity 6 · books 10 · … = **177** published types (…), **182** consumed type
	// patterns across 14 modules (`identity`, … consume nothing)"
	producerTotals = regexp.MustCompile(`Producer totals as built \([^)]*\): (.+?) = \*\*(\d+)\*\* published types`)
	producerCount  = regexp.MustCompile(`^\**([a-z]+) (\d+)\**`)
	consumedTotals = regexp.MustCompile(`\*\*(\d+)\*\* consumed type patterns across (\d+) modules \(([^)]*) consume nothing\)`)
	mermaidEdgeRow = regexp.MustCompile(`^\s*([a-z]+) --> ([a-z]+)\s*$`)
	idInText       = regexp.MustCompile("`([a-z]+)`")
)

type catalogRow struct {
	line   int
	status string
}

// catalogRows reads the event tables of §3 ("## 3." up to "## 4."): every type a row names, with the row's status
// cell, and the edges of the producer → consumer diagram.
func catalogRows(lines []string) (rows map[string][]catalogRow, edges map[string]bool, totals string) {
	rows, edges = map[string][]catalogRow{}, map[string]bool{}
	in, fence := false, ""
	for i, l := range lines {
		if strings.HasPrefix(l, "## ") {
			in = strings.HasPrefix(l, "## 3. ")
			continue
		}
		if !in {
			continue
		}
		if strings.HasPrefix(l, "```") {
			if fence == "" {
				fence = strings.TrimSpace(l[3:])
			} else {
				fence = ""
			}
			continue
		}
		if fence == "mermaid" {
			if m := mermaidEdgeRow.FindStringSubmatch(l); m != nil {
				edges[m[1]+" --> "+m[2]] = true
			}
			continue
		}
		if strings.HasPrefix(l, "Producer totals as built") {
			totals = l
			for j := i + 1; j < len(lines) && strings.TrimSpace(lines[j]) != ""; j++ {
				totals += " " + lines[j]
			}
		}
		if !strings.HasPrefix(l, "| `") {
			continue
		}
		cells := mdCells(l)
		base := ""
		for _, m := range catalogType.FindAllStringSubmatch(cells[0], -1) {
			typ := m[1]
			if strings.HasPrefix(typ, ".") {
				if k := strings.LastIndex(base, "."); k > 0 {
					typ = base[:k] + typ
				}
			} else {
				base = typ
			}
			rows[typ] = append(rows[typ], catalogRow{line: i + 1, status: cells[len(cells)-1]})
		}
	}
	return rows, edges, totals
}

// The event catalog has exactly one §3 row for every type a manifest publishes, marks only the types no manifest
// publishes `planned`, states the published and consumed counts the manifests give, and draws every producer →
// consumer edge they declare. BUG-1061: the four notify.* types (ADR-0026) and the four billing.tokens.* types
// (ADR-0027) had no row, the header still said 168 types from 17 modules and §3 167, and notify's eleven consumed
// types were nowhere; the catalog was reconciled by hand only (kb/README.md §7, the planned kb-lint).
func TestEventCatalogListsEveryPublishedType(t *testing.T) {
	needKB(t)
	const rel = "kb/architecture/event-catalog.md"
	doc := readRepoFile(t, rel)
	lines := strings.Split(doc, "\n")
	rows, edges, totals := catalogRows(lines)

	published, perModule, publishers := map[string]string{}, map[string]int{}, 0
	consumed, consumers, idle, want := 0, 0, map[string]bool{}, map[string]bool{}
	for _, m := range Modules() {
		man := m.Manifest()
		for _, typ := range man.Publishes {
			published[typ] = man.ID
		}
		if perModule[man.ID] = len(man.Publishes); len(man.Publishes) > 0 {
			publishers++
		}
		if consumed += len(man.Consumes); len(man.Consumes) > 0 {
			consumers++
		} else {
			idle[man.ID] = true
		}
		for _, typ := range man.Consumes {
			if producer, _, _ := strings.Cut(typ, "."); producer != man.ID {
				want[producer+" --> "+man.ID] = true
			}
		}
	}

	for typ, module := range published {
		switch r := rows[typ]; len(r) {
		case 0:
			t.Errorf("%s: no §3 row for %s (published by %s): add one to %s's section (payload, consumers, status, D-054)",
				rel, typ, module, module)
		case 1:
			if strings.HasPrefix(r[0].status, "planned") {
				t.Errorf("%s:%d: %s is published by %s but its status is %q", rel, r[0].line, typ, module, r[0].status)
			}
		default:
			t.Errorf("%s: %s has %d rows (lines %v), want one", rel, typ, len(r), r)
		}
	}
	for typ, r := range rows {
		if _, ok := published[typ]; !ok && !strings.HasPrefix(r[0].status, "planned") {
			t.Errorf("%s:%d: %s is in no manifest's Publishes, so its status is `planned`, not %q", rel, r[0].line, typ, r[0].status)
		}
	}

	// the header and the §3 totals
	if m := asBuilt.FindStringSubmatch(doc); m == nil {
		t.Errorf("%s: no \"As built (YYYY-MM-DD): N event types are published by M modules, K consumed patterns\" header", rel)
	} else if got := m[1] + "/" + m[2] + "/" + m[3]; got != fmt.Sprintf("%d/%d/%d", len(published), publishers, consumed) {
		t.Errorf("%s: header %q; the manifests publish %d types from %d modules and consume %d patterns", rel, m[0],
			len(published), publishers, consumed)
	}
	m := producerTotals.FindStringSubmatch(totals)
	if m == nil {
		t.Fatalf("%s: no §3 \"Producer totals as built (…): <module> <n> · … = **N** published types\" line", rel)
	}
	if n, _ := strconv.Atoi(m[2]); n != len(published) {
		t.Errorf("%s: §3 totals say **%d** published types; the manifests publish %d", rel, n, len(published))
	}
	listed := map[string]int{}
	for _, item := range strings.Split(m[1], " · ") {
		c := producerCount.FindStringSubmatch(strings.TrimSpace(item))
		if c == nil {
			t.Errorf("%s: §3 totals item %q is not \"<module> <count>\"", rel, item)
			continue
		}
		listed[c[1]], _ = strconv.Atoi(c[2])
	}
	for id, n := range perModule {
		if got, ok := listed[id]; (n > 0 || ok) && got != n {
			t.Errorf("%s: §3 totals give %s %d types; its manifest publishes %d", rel, id, got, n)
		}
	}
	for id := range listed {
		if _, ok := perModule[id]; !ok {
			t.Errorf("%s: §3 totals list %s, which all.go does not register", rel, id)
		}
	}
	if c := consumedTotals.FindStringSubmatch(totals); c == nil {
		t.Errorf("%s: no §3 \"**N** consumed type patterns across M modules (… consume nothing)\"", rel)
	} else {
		none := map[string]bool{}
		for _, id := range idInText.FindAllStringSubmatch(c[3], -1) {
			none[id[1]] = true
		}
		if c[1] != strconv.Itoa(consumed) || c[2] != strconv.Itoa(consumers) || strings.Join(sortedKeys(none), ",") != strings.Join(sortedKeys(idle), ",") {
			t.Errorf("%s: §3 says %q; the manifests consume %d patterns across %d modules, and %v consume nothing", rel, c[0],
				consumed, consumers, sortedKeys(idle))
		}
	}

	// the diagram of §3 is "derived from the manifests"
	var missing, extra []string
	for e := range want {
		if !edges[e] {
			missing = append(missing, e)
		}
	}
	for e := range edges {
		if !want[e] {
			extra = append(extra, e)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing)+len(extra) > 0 {
		t.Errorf("%s: §3 diagram edges: missing %v, no consumer behind %v", rel, missing, extra)
	}
}

func TestCatalogRowsExpandSiblings(t *testing.T) {
	rows, edges, totals := catalogRows(strings.Split(strings.Join([]string{
		"## 2. Conventions",
		"| `x.y.ignored` | before §3 | — | — | implemented |",
		"## 3. Catalog by module",
		"Producer totals as built (on a day): a 1 ·",
		"b 2 = **3** published types",
		"```mermaid",
		"flowchart LR",
		"    a --> b",
		"```",
		"| Event | Emitted when | Payload | Consumers | Status |",
		"|---|---|---|---|---|",
		"| `billing.invoice.issued` / `.paid` | x | `invoice_id, status (\"open\"\\|\"paid\")` | — | implemented |",
		"| `sales.quote.created` / `sales.quote.sent` | x | — | crm | planned |",
		"## 4. Consumption matrix",
		"| `z.z.after` | after §3 | — | — | implemented |",
	}, "\n"), "\n"))
	var got []string
	for typ, r := range rows {
		got = append(got, fmt.Sprintf("%s:%d:%s", typ, r[0].line, r[0].status))
	}
	sort.Strings(got)
	want := []string{"billing.invoice.issued:12:implemented", "billing.invoice.paid:12:implemented",
		"sales.quote.created:13:planned", "sales.quote.sent:13:planned"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("rows %v, want %v", got, want)
	}
	if !edges["a --> b"] || len(edges) != 1 {
		t.Errorf("edges %v", edges)
	}
	if m := producerTotals.FindStringSubmatch(totals); m == nil || m[1] != "a 1 · b 2" || m[2] != "3" {
		t.Errorf("totals %q → %v", totals, m)
	}
}
