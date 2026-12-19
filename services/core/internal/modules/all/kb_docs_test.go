package all

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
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
// "patiHash · OWLETLY team" (the code says "Lumetrix · Owletly team") and "pays **OWLETLY**". BUG-1058: a module
// without a document failed with a bare "no such file"; it is reported by name, and the other modules are still checked.
func TestModuleDocsQuoteTheirManifest(t *testing.T) {
	readKBModuleDoc(t, "README.md") // skips without the KB
	var ids []string
	for _, m := range Modules() {
		ids = append(ids, m.Manifest().ID)
	}
	missing := map[string]bool{}
	for _, id := range missingModuleDocs(kbModulesDir, ids) {
		missing[id] = true
		t.Errorf("module %s has no kb/architecture/modules/%s.md: every registered module has its document (modules/README.md)", id, id)
	}
	for _, m := range Modules() {
		man := m.Manifest()
		if missing[man.ID] {
			continue
		}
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

// missingModuleDocs lists the module ids that have no <id>.md in dir.
func missingModuleDocs(dir string, ids []string) []string {
	var out []string
	for _, id := range ids {
		if _, err := os.Stat(filepath.Join(dir, id+".md")); os.IsNotExist(err) {
			out = append(out, id)
		}
	}
	return out
}

func TestMissingModuleDocsNamesTheModule(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "books.md"), []byte("# books — owlERP · Books\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := missingModuleDocs(dir, []string{"books", "notify"}); len(got) != 1 || got[0] != "notify" {
		t.Errorf("missing docs %v, want [notify]", got)
	}
}

// The documents that follow the decisions as they stand: README.md, brand/README.md and kb/**/*.md, without the append-only
// records (they keep the spelling of their day) and the casing inventory, which spells the name in every form on purpose.
var keptAsWritten = []string{"kb/logbook/", "kb/decisions/", "kb/changelog.md", "kb/product/prd-v1-original.md", "kb/adr/0017-",
	"kb/adr/0023-", "kb/product/name-casing-inventory.md"}

func livingDocs(t *testing.T) []string {
	t.Helper()
	files := repoMarkdown(t, func(rel string) bool {
		for _, p := range keptAsWritten {
			if strings.HasPrefix(rel, p) {
				return true
			}
		}
		return false
	})
	if _, err := os.Stat(filepath.Join(repoRoot, "brand", "README.md")); err == nil {
		files = append(files, "brand/README.md")
	}
	return files
}

var (
	backtickRun = regexp.MustCompile("`+")
	struckLine  = regexp.MustCompile(`~~[^~\n]*~~`)
	// lines about the spelling itself, which name every form on purpose (kb/product/tools/name_casing_scan.py ABOUT_THE_NAME)
	aboutTheName = map[string]*regexp.Regexp{
		"kb/brand/brand-guidelines.md":         regexp.MustCompile(`Never "Owletly"|Never "OWLETLY"`),
		"kb/product/founder-questions-v0.3.md": regexp.MustCompile(`\*\*Q7[67]\.\*\*`),
		"kb/architecture/security.md":          regexp.MustCompile(`never names the vendor|never say Owletly`),
		"kb/runbooks/e2e.md":                   regexp.MustCompile(`never say owletly or Owletly`),
		"brand/README.md":                      regexp.MustCompile("^\\| owletly(, parent mark| ops)? .*\\.svg`"),
	}
	// the drawn wordmark and a lockup's letters stay lower-case until CF-16: "the lower-case wordmark **owletly**", "by owletly"
	namesTheArtwork = regexp.MustCompile("(?i)(wordmark|lower-?case|owlkeeper by|[\"“]by)[\\s*_`\"]*$")
	productCell     = regexp.MustCompile("^\\|\\s*`[a-z]+`\\s*\\|\\s*$") // | `ops` | owletly | platform | … (overview §10.2)
	// the JetStream stream (an identifier), or the capitals quoted as a spelling: never "OWLETLY"
	streamName = regexp.MustCompile("stream OWLETLY|OWLETLY (JetStream )?stream|[\"“`]OWLETLY[\"”`]")
	// Mermaid lines whose text is a label (name_casing_scan.py mermaid_label): a title or note, a sequence message
	// ("A->>B: text"), a participant's alias, an edge label (-->|text|), and text inside quotes or brackets
	mermaidTitle   = regexp.MustCompile(`^\s*(title|Note\b)`)
	mermaidMessage = regexp.MustCompile(`^\s*\w+\s*-[-.>x)]+\w*\s*\w+\s*:`)
	mermaidAlias   = regexp.MustCompile(`^\s*(participant|actor)\s+\S+\s+as\s`)
	mermaidEdge    = regexp.MustCompile(`[-=.]+[>ox]?\|[^|]*$`)
	mermaidQuoted  = regexp.MustCompile(`"[^"]*"`)
)

// mermaidLabel reports whether byte col of a Mermaid line is label text, which renders as prose, or a node id, which
// every edge repeats and which keeps its spelling like any identifier.
func mermaidLabel(line string, col int) bool {
	before := line[:col]
	if mermaidTitle.MatchString(line) || mermaidMessage.MatchString(before) || mermaidAlias.MatchString(before) ||
		strings.Count(before, `"`)%2 == 1 || mermaidEdge.MatchString(before) {
		return true
	}
	depth := 0
	for _, r := range mermaidQuoted.ReplaceAllString(before, "") {
		switch {
		case strings.ContainsRune("[({", r):
			depth++
		case strings.ContainsRune("])}", r) && depth > 0:
			depth--
		}
	}
	return depth > 0
}

// markdownProse blanks what is not prose, keeping every offset: fences and code spans the way CommonMark reads them (a run
// of n backticks up to the next run of exactly n in the same paragraph, also over a line break). In a Mermaid fence only
// the node ids and the syntax are blanked: the labels are what the diagram shows, so they are prose (BUG-0651).
func markdownProse(doc string) string {
	b := []byte(doc)
	blank := func(i, j int) {
		for k := i; k < j; k++ {
			if b[k] != '\n' {
				b[k] = ' '
			}
		}
	}
	spans := func(start, end int) {
		runs := backtickRun.FindAllStringIndex(doc[start:end], -1)
		for i := 0; i < len(runs); {
			n, j := runs[i][1]-runs[i][0], i+1
			for j < len(runs) && runs[j][1]-runs[j][0] != n {
				j++
			}
			if j == len(runs) {
				i++ // an unclosed run is literal text
				continue
			}
			blank(start+runs[i][0], start+runs[j][1])
			i = j + 1
		}
	}
	fence, para, pos := "", -1, 0 // fence: the open fence's info string ("text" when it has none)
	for _, line := range strings.Split(doc, "\n") {
		end := pos + len(line)
		switch trimmed := strings.TrimLeft(line, " \t"); {
		case strings.HasPrefix(trimmed, "```"):
			if para >= 0 {
				spans(para, pos)
				para = -1
			}
			blank(pos, end)
			if fence != "" {
				fence = ""
			} else if fence = strings.TrimSpace(trimmed[3:]); fence == "" {
				fence = "text"
			}
		case fence == "mermaid":
			for col := 0; col < len(line); {
				_, w := utf8.DecodeRuneInString(line[col:])
				if !mermaidLabel(line, col) {
					blank(pos+col, pos+col+w)
				}
				col += w
			}
		case fence != "":
			blank(pos, end)
		case strings.TrimSpace(line) == "":
			if para >= 0 {
				spans(para, pos)
				para = -1
			}
		case para < 0:
			para = pos
		}
		pos = end + 1
	}
	if para >= 0 {
		spans(para, len(doc))
	}
	return string(b)
}

func wordRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// nameCasingDefects lists the places where a living document writes the name against D-1081 (B-01): "owletly" or
// "OWLETLY" as a word in prose, or the internal entity as the issuer. Identifiers keep their spelling (owletly.com,
// `owletly-core`, @owletly/ui, owletly:… hash domains, owletly.> subjects, the product id in a module table), and so do a
// quoted spelling, a line about the spelling and the drawn wordmark (CF-16).
func nameCasingDefects(rel, doc string) []string {
	var out []string
	prose := markdownProse(doc)
	about := aboutTheName[rel]
	lineStart := 0
	for i, line := range strings.Split(prose, "\n") {
		raw := doc[lineStart : lineStart+len(line)]
		at := lineStart
		lineStart += len(line) + 1
		if about != nil && about.MatchString(raw) {
			continue
		}
		if s := internalIssuer.FindString(struckLine.ReplaceAllString(raw, "")); s != "" {
			out = append(out, fmt.Sprintf("%d: %q names the internal entity as the issuer (Lumetrix · Owletly team)", i+1, s))
		}
		line = struckLine.ReplaceAllStringFunc(line, func(m string) string { return strings.Repeat(" ", len(m)) })
		if capitalName.MatchString(streamName.ReplaceAllString(line, "")) {
			out = append(out, fmt.Sprintf("%d: OWLETLY in capitals outside code", i+1))
		}
		for _, m := range wordOwletly.FindAllStringIndex(line, -1) {
			s, e := at+m[0], at+m[1]
			before, _ := utf8.DecodeLastRuneInString(doc[:s])
			after, _ := utf8.DecodeRuneInString(doc[e:])
			next := ""
			if e+1 < len(doc) {
				next = doc[e+1 : e+2]
			}
			switch {
			case wordRune(before) || strings.ContainsRune("@/-.#", before) || wordRune(after) || after == '/' || (after == '-' && !compoundWord.MatchString(doc[e:])),
				(after == '.' || after == ':') && next != "" && (wordRune(rune(next[0])) || strings.Contains("<>*{", next)):
				continue // part of a longer name: an identifier
			case strings.ContainsRune("\"'“‘", before) && strings.ContainsRune("\"'”’", after):
				continue // the spelling quoted on its own
			case namesTheArtwork.MatchString(raw[:m[0]]),
				productCell.MatchString(raw[:m[0]]) && strings.HasPrefix(strings.TrimLeft(raw[m[1]:], " "), "|"):
				continue
			}
			out = append(out, fmt.Sprintf("%d: %q writes the name in lower case; it is Owletly in text (D-1081)", i+1,
				strings.TrimSpace(raw[max(0, m[0]-30):min(len(raw), m[1]+30)])))
		}
	}
	return out
}

var wordOwletly = regexp.MustCompile(`owletly`)

// compoundWord: the name joined to an English word by a hyphen ("owletly-hosted", "owletly-run", "owletly-wide") is
// prose, unlike owletly-core or owletly-brain (BUG-0651 review: ten such lines stayed lower-case after the pass; the
// same list as name_casing_scan.py's COMPOUND_WORD).
var compoundWord = regexp.MustCompile(`^-(?:hosted|run|wide|side|only|managed|owned|operated|controlled|provided|issued|branded|native|specific|level|first` +
	`|made|ready|style|like|based|built|backed|driven|led|facing|paid|powered|signed|sent)(?:[^\w-]|$)`)

// The living documents write the name as the founders decided on 2026-12-07 (D-1081, B-01): "Owletly" in text, never
// "OWLETLY", and the public issuer "Lumetrix · Owletly team" (the entity patiHash stays internal). BUG-0651: about 900
// words of the KB and both READMEs still said "owletly", the rename artefact "OWLETLY team" stood in ADR-0021, ADR-0022,
// two legal studies and the founders' questions, and the overview and the payments runbook quoted the BD issuer as
// "patiHash · Owletly team". kb/product/tools/name_casing_scan.py --apply C --under kb/ --under README.md fixes a failure.
func TestLivingDocsWriteTheNameAsDecided(t *testing.T) {
	for _, rel := range livingDocs(t) {
		for _, d := range nameCasingDefects(rel, readRepoFile(t, rel)) {
			t.Errorf("%s:%s", rel, d)
		}
	}
}

func TestNameCasingDefects(t *testing.T) {
	for doc, want := range map[string]int{
		"owletly runs the shop.":                                 1,
		"Owletly runs the shop; the owletly connect module.":     1,
		"Founders (the OWLETLY team)":                            1,
		"the issuer patiHash · Owletly team":                     1,
		"the issuer `patiHash · Owletly team`":                   1, // code spans quote the code, which says Lumetrix
		"~~the issuer patiHash · Owletly team~~ fixed":           0,
		"`owletly seed`, `owletly`, ``owletly ` x``":             0,
		"run `owletly\nseed` first":                              0, // a code span over a line break
		"```bash\nowletly migrate up\n```":                       0,
		"see owletly.com, @owletly/ui, owletly-core, owletly_x":  0,
		"owletly-core, owletly-brain and owletly-scroll":         0, // identifiers, hyphenated
		"do owletly-hosted pages pass; owletly-run dunning":      2, // the name joined to a word (BUG-0651 review)
		"an owletly-wide secret and Owletly-wide rules":          1,
		"subjects owletly.> and owletly:meta:user:v1":            0,
		"the stream OWLETLY and OWLETLY_ALPHA":                   0,
		`never "OWLETLY" or "Owlet.ly"`:                          0,
		`the name "owletly" or "Owletly"`:                        0,
		"the lower-case wordmark **owletly** and \"by owletly\"": 0,
		"| `ops` | owletly | platform |":                         0,
		"| `ops` | owletly ops |":                                1,
		"it ends with owletly.":                                  1,
		// Mermaid: the labels are prose, the node ids identifiers (BUG-0651: the fences were blanked whole)
		"```mermaid\nflowchart LR\n  owletly([\"owletly<br/>ERP\"]) -->|\"pays owletly\"| b[owletly ops]\n```": 3,
		"```mermaid\nflowchart LR\n  owletly([\"Owletly\"]) -->|\"via owletly-core\"| owletly\n```":            0,
		"```mermaid\nsequenceDiagram\n  participant B as owletly-brain\n  A->>B: owletly replies\n```":         1,
		"```mermaid\ngantt\n  title owletly sequencing\n```":                                                   1,
		"```mermaid\nflowchart LR\n  a[\"Founders (the OWLETLY team)\"] --> js[[\"stream OWLETLY\"]]\n```":     1,
		"```mermaid\nflowchart LR\n  n[\"the network 'owletly', owletly.> and owletly_managed\"]\n```":         0,
		"```text\nowletly[\"owletly\"]\n```":                                                                   0,
	} {
		if got := nameCasingDefects("kb/x.md", doc); len(got) != want {
			t.Errorf("%q: %d defects %v, want %d", doc, len(got), got, want)
		}
	}
	if got := nameCasingDefects("kb/runbooks/e2e.md", "replies never say owletly or Owletly"); len(got) != 0 {
		t.Errorf("a line about the spelling: %v", got)
	}
}
