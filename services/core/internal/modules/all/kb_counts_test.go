package all

import (
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"testing"

	platformmigrations "github.com/patihash/owletly/core/internal/platform/migrations"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The architecture overview's §10.2 module table counts what each manifest declares: permissions, settings (the
// settings schema's properties), flags, actions, published event types and consumed type patterns, with the product,
// tier, version and dependencies, and a Total row that adds them up. BUG-1319: the table was re-derived on 2026-12-13
// and then patched by hand, so stock still counted 13 events after B1's stock.branch.* (17 now) and pos 6 settings.
func TestOverviewModuleTableMatchesManifests(t *testing.T) {
	needKB(t)
	const rel = "kb/architecture/overview.md"
	rows, at := mdTable(strings.Split(readRepoFile(t, rel), "\n"), "| Module | Product | Tier |")
	if len(rows) == 0 {
		t.Fatalf("%s: no §10.2 module table (a table under \"| Module | Product | Tier |\")", rel)
	}
	byID := map[string][]string{}
	line := map[string]int{}
	var total []string
	for k, r := range rows {
		if len(r) != 11 {
			t.Errorf("%s:%d: a §10.2 row with %d cells, want 11", rel, at[k], len(r))
			continue
		}
		if r[0] == "**Total**" {
			total = r
			continue
		}
		id := strings.Trim(r[0], "`")
		byID[id], line[id] = r, at[k]
	}
	sums := make([]int, 6)
	for _, m := range Modules() {
		man := m.Manifest()
		props, _ := man.Settings.Schema["properties"].(map[string]any)
		want := []int{len(man.Permissions), len(props), len(man.Flags), len(man.Actions), len(man.Publishes), len(man.Consumes)}
		for i, v := range want {
			sums[i] += v
		}
		r, ok := byID[man.ID]
		if !ok {
			t.Errorf("%s §10.2 has no row for %s", rel, man.ID)
			continue
		}
		delete(byID, man.ID)
		deps := "—"
		if len(man.DependsOn) > 0 {
			deps = strings.Join(man.DependsOn, ", ")
		}
		if r[1] != man.Product || r[2] != man.Tier || r[3] != man.Version || r[4] != deps {
			t.Errorf("%s:%d: %s reads %q %q %q %q, the manifest %q %q %q %q", rel, line[man.ID], man.ID, r[1], r[2], r[3], r[4],
				man.Product, man.Tier, man.Version, deps)
		}
		for i, name := range []string{"Perms", "Settings", "Flags", "Actions", "Publishes", "Consumes"} {
			if got, err := strconv.Atoi(r[5+i]); err != nil || got != want[i] {
				t.Errorf("%s:%d: %s %s is %q, the manifest declares %d", rel, line[man.ID], man.ID, name, r[5+i], want[i])
			}
		}
	}
	for id := range byID {
		t.Errorf("%s:%d: §10.2 lists %s, which all.go does not register", rel, line[id], id)
	}
	if total == nil {
		t.Fatalf("%s §10.2 has no **Total** row", rel)
	}
	for i, v := range sums {
		if got := strings.Trim(total[5+i], "* "); got != strconv.Itoa(v) {
			t.Errorf("%s §10.2 Total column %d is %s, the manifests add up to %d", rel, 6+i, got, v)
		}
	}
}

var (
	createTable = regexp.MustCompile(`(?i)\bcreate\s+table\s+(?:if\s+not\s+exists\s+)?([a-z_]+)\.([a-z0-9_]+)`)
	dropTable   = regexp.MustCompile(`(?i)\bdrop\s+table\s+(?:if\s+exists\s+)?([a-z_]+)\.([a-z0-9_]+)`)
	rlsSplit    = regexp.MustCompile(`(\d+) forced · (\d+) fenced · (\d+) none`)
)

// sqlFiles returns the contents of every .sql file of a migrations fs (the root or a "migrations/" directory in it).
func sqlFiles(t *testing.T, fsys fs.FS) []string {
	t.Helper()
	var out []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".sql") {
			return err
		}
		b, err := fs.ReadFile(fsys, p)
		out = append(out, string(b))
		return err
	})
	must.NoErr(t, err)
	return out
}

// The data model's §1 schema map counts, per schema, the tables its migrations create (less those they drop) and the
// module's migration files, with a Total row that adds them up and an RLS split that adds up to the tables.
// BUG-1347 / BUG-1378 / BUG-1370: the rows were recounted by hand as modules were touched, so identity showed 4 tables
// for 15, and the Total's RLS split summed to 195 for 238 tables.
func TestDataModelSchemaMapMatchesMigrations(t *testing.T) {
	needKB(t)
	const rel = "kb/architecture/data-model.md"
	files := map[string][]string{"platform": sqlFiles(t, platformmigrations.FS)}
	for _, m := range Modules() {
		if fsys := m.Migrations(); fsys != nil {
			files[m.Manifest().ID] = sqlFiles(t, fsys)
		}
	}
	tables := map[string]map[string]bool{}
	for _, list := range files {
		for _, sql := range list {
			for _, c := range createTable.FindAllStringSubmatch(sql, -1) {
				schema := strings.ToLower(c[1])
				if tables[schema] == nil {
					tables[schema] = map[string]bool{}
				}
				tables[schema][strings.ToLower(c[2])] = true
			}
			for _, d := range dropTable.FindAllStringSubmatch(sql, -1) {
				delete(tables[strings.ToLower(d[1])], strings.ToLower(d[2]))
			}
		}
	}
	rows, at := mdTable(strings.Split(readRepoFile(t, rel), "\n"), "| Schema | Tables | Migrations |")
	if len(rows) == 0 {
		t.Fatalf("%s: no §1 schema map", rel)
	}
	seen := map[string]bool{}
	sumTables, sumFiles := 0, 0
	for k, r := range rows {
		if len(r) != 5 {
			t.Errorf("%s:%d: a §1 row with %d cells, want 5", rel, at[k], len(r))
			continue
		}
		nt, err1 := strconv.Atoi(strings.Trim(r[1], "* "))
		nf, err2 := strconv.Atoi(strings.Trim(r[2], "* "))
		if err1 != nil || err2 != nil {
			t.Errorf("%s:%d: tables %q, migrations %q are not numbers", rel, at[k], r[1], r[2])
			continue
		}
		if r[0] == "**Total**" {
			if nt != sumTables || nf != sumFiles {
				t.Errorf("%s:%d: Total %d tables and %d migrations, the rows add up to %d and %d", rel, at[k], nt, nf, sumTables, sumFiles)
			}
			m := rlsSplit.FindStringSubmatch(r[3])
			if m == nil {
				t.Errorf("%s:%d: the Total's RLS cell %q has no \"N forced · N fenced · N none\" split", rel, at[k], r[3])
				continue
			}
			f, _ := strconv.Atoi(m[1])
			fe, _ := strconv.Atoi(m[2])
			n, _ := strconv.Atoi(m[3])
			if f+fe+n != nt {
				t.Errorf("%s:%d: the RLS split %d + %d + %d = %d, the Total counts %d tables", rel, at[k], f, fe, n, f+fe+n, nt)
			}
			continue
		}
		schema := strings.Trim(r[0], "`")
		seen[schema] = true
		sumTables, sumFiles = sumTables+nt, sumFiles+nf
		if got := len(tables[schema]); got != nt {
			t.Errorf("%s:%d: %s counts %d tables, its migrations create %d", rel, at[k], schema, nt, got)
		}
		if got := len(files[schema]); got != nf {
			t.Errorf("%s:%d: %s counts %d migrations, the module has %d files", rel, at[k], schema, nf, got)
		}
	}
	for schema := range files {
		if !seen[schema] {
			t.Errorf("%s §1 has no row for the schema %s", rel, schema)
		}
	}
}
