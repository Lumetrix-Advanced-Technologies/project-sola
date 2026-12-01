package checkout

import (
	"os"
	"regexp"
	"sort"
	"testing"
)

// The checkout app ships its own copy of the district list (it must render before any API call). The two
// lists must never drift: an order stores the canonical English name, which is what the app sends.
func TestDistrictsMatchTheCheckoutApp(t *testing.T) {
	const path = "../../../../../apps/checkout/src/districts.ts"
	src, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("checkout app source not available (%v)", err)
	}
	re := regexp.MustCompile(`d\('(\w+)', (?:'([^']*)'|"([^"]*)"), '([^']*)'\)`)
	var app []string
	for _, m := range re.FindAllStringSubmatch(string(src), -1) {
		en := m[2]
		if en == "" {
			en = m[3]
		}
		app = append(app, m[1]+"|"+en+"|"+m[4])
	}
	var api []string
	for _, d := range Districts {
		api = append(api, d.Division+"|"+d.Name+"|"+d.NameBN)
	}
	sort.Strings(app)
	sort.Strings(api)
	if len(app) != 64 {
		t.Fatalf("parsed %d districts from the app, want 64 (did the file format change?)", len(app))
	}
	for i := range api {
		if i >= len(app) || api[i] != app[i] {
			t.Fatalf("district lists differ at %d: api %q vs app %q", i, api[i], func() string {
				if i < len(app) {
					return app[i]
				}
				return "<missing>"
			}())
		}
	}
}
