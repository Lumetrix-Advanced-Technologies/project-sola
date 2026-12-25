package all

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// The answers the running server gives (testdata/apishape/answers.txt): the handlers' source (handlers.txt) gives a
// slice as [T] whether it is nil (JSON null) or empty ([]), and only running the code tells the two apart. Every GET
// route is called on the real router over a migrated database with every module, by the caller its mount takes (a
// workspace owner on /v1, the platform operator on /ops/v1 with an X-Ops-Reason, nobody on /public, /hooks and the
// root), in three phases: a workspace just signed up (every list empty), the demo shop after `owletly seed`, and the
// demo shop's stock and POS routes again with its branch features on. A route that needs query parameters is called
// with those its list's items fill (queryFills); a route with one path parameter is called again for every value the
// list above it (or the one idSources names) returned (every page). Each answer is written as its status, content
// type and JSON skeleton: the kind of every value (null, bool, number, string, [] for an empty array, [elements]
// merged over all elements, {key:…} with key? for a key some objects lack), merged over every call, so `[]` and
// `null` never read the same. Needs OWLETLY_TEST_DATABASE_URL (CI has it; skipped without):
//
//	golock.sh test ./internal/modules/all -run TestAPIShapeAnswers -update
//
// Not called: routes with two or more path parameters, routes whose parameter no list names, and every write
// (kb/architecture/compaction.md §3.1 lists the GET routes that stay without a success answer).
func TestAPIShapeAnswers(t *testing.T) {
	env := testkit.New(t, Modules()...)
	ctx := context.Background()

	login := func(email, password string) string {
		rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": password})
		testkit.Status(t, rec, 200)
		return testkit.JSON[struct {
			AccessToken string `json:"access_token"`
		}](t, rec).AccessToken
	}

	// the empty workspace: a sign-up, its address marked verified (what the emailed link does), its owner on /v1
	testkit.Status(t, env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Answers Probe",
		"slug": "answers-probe", "email": "owner@answers-probe.test", "password": "long-enough-pass", "name": "Probe Owner"}), 201)
	if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE identity.users SET email_verified_at = $1 WHERE email = 'owner@answers-probe.test'`, env.Clock.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	empty := login("owner@answers-probe.test", "long-enough-pass")

	var routes []routeKey
	if err := chi.Walk(env.Handler.(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == http.MethodGet && !strings.Contains(route, "*") && strings.Count(route, "{") <= 1 {
			routes = append(routes, routeKey{method, route})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sort.Slice(routes, func(i, j int) bool { return routes[i].path < routes[j].path })

	ans := map[string]map[string]*answer{} // route → "<phase> <status> <type>" → merged skeleton
	call := func(phase, tok string, k routeKey, path string) (any, int) {
		body, status, ctype := callRoute(t, env.Handler, path, tok)
		key := fmt.Sprintf("%s %d %s", phase, status, ctype)
		route := k.method + " " + k.path
		if ans[route] == nil {
			ans[route] = map[string]*answer{}
		}
		a := ans[route][key]
		if a == nil {
			a = &answer{sk: &skel{}}
			ans[route][key] = a
		}
		a.calls++
		v, isJSON := decodeJSON(body)
		switch {
		case !isJSON:
			a.raw = true
		case status >= 400:
			code, _ := v.(map[string]any)["code"].(string)
			a.codes = append(a.codes, code)
		default:
			a.sk.add(v)
		}
		return v, status
	}
	tokenFor := func(path, owner, operator string) string {
		switch {
		case strings.HasPrefix(path, "/v1/"):
			return owner
		case strings.HasPrefix(path, "/ops/v1/"):
			return operator
		}
		return ""
	}
	// runPhase calls every route under one of the prefixes (all when none): first the routes without a path
	// parameter (their items kept, every page), then those of queryFills with the parameters their list's items fill,
	// then each route with one path parameter once for every value its list (idSources, else the route above it) gave.
	runPhase := func(phase, owner, operator string, prefixes ...string) {
		skip := func(path string) bool {
			if strings.HasPrefix(path, "/ops/v1/") && operator == "" {
				return true
			}
			return len(prefixes) > 0 && !slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(path, p) })
		}
		items := map[string][]any{} // list route path → the items it answered (every page)
		for _, k := range routes {
			if strings.Contains(k.path, "{") || queryFills[k.path].list != "" || skip(k.path) {
				continue
			}
			tok := tokenFor(k.path, owner, operator)
			v, status := call(phase, tok, k, k.path)
			if status != 200 {
				continue
			}
			its := listItems(v)
			for page := 0; page < 50; page++ {
				next, _ := asObject(v)["next_cursor"].(string)
				if next == "" {
					break
				}
				body, _, _ := callRoute(t, env.Handler, k.path+"?cursor="+next, tok)
				v, _ = decodeJSON(body)
				its = append(its, listItems(v)...)
			}
			items[k.path] = its
		}
		for _, k := range routes {
			fill := queryFills[k.path]
			if fill.list == "" || skip(k.path) {
				continue
			}
			queries := fill.queries(items[fill.list])
			if len(queries) == 0 {
				call(phase, tokenFor(k.path, owner, operator), k, k.path) // nothing to fill them from: the problem
			}
			for _, q := range queries {
				call(phase+" query", tokenFor(k.path, owner, operator), k, k.path+"?"+q)
			}
		}
		for _, k := range routes {
			open := strings.Index(k.path, "{")
			if open < 0 || skip(k.path) {
				continue
			}
			end := strings.Index(k.path[open:], "}") + open
			src, ok := idSources[strings.TrimSuffix(k.path[:open], "/")]
			if !ok {
				src = idSource{strings.TrimSuffix(k.path[:open], "/"), "id"}
			}
			for _, id := range itemValues(items[src.list], src.field) {
				call(phase+" ids", tokenFor(k.path, owner, operator), k, k.path[:open]+url.PathEscape(id)+k.path[end+1:])
			}
		}
	}
	runPhase("empty", empty, "")

	// the demo shop: `owletly seed`, its owner and the platform operator
	res, err := seed.Run(ctx, env.Deps)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	pw := env.Deps.Config.SeedPassword
	owner := login("owner@dhakathreads.test", pw)
	runPhase("seeded", owner, login(identity.PlatformAdminEmail, pw))

	// the demo shop with its branch features on (transfers and branch prices are off by default): the stock and POS
	// routes again, the branch-scoped ones answering
	for _, key := range []string{stock.FlagTransfers, stock.FlagBranchPricing} {
		if err := env.Deps.Flags.Set(ctx, &res.TenantID, key, true, "apishape"); err != nil {
			t.Fatal(err)
		}
	}
	runPhase("branches", owner, "", "/v1/stock/", "/v1/pos/")

	interned := map[string]string{}
	var b strings.Builder
	fmt.Fprintf(&b, "# %d GET routes called: ROUTE, then per phase and answer. Phases: empty | seeded | branches (the seeded shop with "+
		"%s and %s on: /v1/stock, /v1/pos); \"query\" = with the parameters a list's items fill, \"ids\" = once per value a list gave:\n",
		len(ans), stock.FlagTransfers, stock.FlagBranchPricing)
	for _, r := range slices.Sorted(maps.Keys(queryFills)) {
		f := queryFills[r]
		var ps []string
		for _, p := range f.params {
			ps = append(ps, p[0]+"=<"+p[1]+">")
		}
		if f.fixed != "" {
			ps = append(ps, f.fixed)
		}
		fmt.Fprintf(&b, "#   query GET %s?%s from each item of GET %s\n", r, strings.Join(ps, "&"), f.list)
	}
	for _, r := range slices.Sorted(maps.Keys(idSources)) {
		fmt.Fprintf(&b, "#   ids GET %s/{…} from <%s> of each item of GET %s\n", r, idSources[r].field, idSources[r].list)
	}
	b.WriteString("#   PHASE STATUS TYPE ×CALLS SKELETON (success) | code=… (problem) | raw (not JSON)\n")
	b.WriteString("#   skeleton: null bool number string [] [elem] {key:…,key?:…,<id>:…} a|b (kinds seen); S<hash> = written out at the end\n")
	for _, route := range slices.Sorted(maps.Keys(ans)) {
		fmt.Fprintf(&b, "%s\n", route)
		for _, key := range slices.Sorted(maps.Keys(ans[route])) {
			a := ans[route][key]
			switch {
			case a.raw:
				fmt.Fprintf(&b, "  %s ×%d raw\n", key, a.calls)
			case len(a.codes) > 0:
				fmt.Fprintf(&b, "  %s ×%d code=%s\n", key, a.calls, strings.Join(uniqSorted(a.codes), ","))
			default:
				fmt.Fprintf(&b, "  %s ×%d %s\n", key, a.calls, internShapes(a.sk.String(), interned))
			}
		}
	}
	fmt.Fprintf(&b, "# %d shapes\n", len(interned))
	for _, n := range slices.Sorted(maps.Keys(interned)) {
		fmt.Fprintf(&b, "%s = %s\n", n, interned[n])
	}
	got := "# GENERATED by TestAPIShapeAnswers (do not edit; needs the test database): cd services/core && " +
		"go test ./internal/modules/all -run TestAPIShapeAnswers -update\n" + b.String()
	checkSnapshot(t, "answers.txt", got)
}

// answer is what one route answered in one phase with one status and content type, over every call.
type answer struct {
	calls int
	sk    *skel
	codes []string
	raw   bool
}

// callRoute performs a GET (bearer tok, "" for none) with a deadline, so a stream ends.
func callRoute(t *testing.T, h http.Handler, path, tok string) ([]byte, int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if strings.HasPrefix(path, "/ops/v1/") { // the break-glass reads of a workspace's data refuse without a reason
		req.Header.Set("X-Ops-Reason", "APISHAPE-1 answers snapshot")
	}
	answerCalls++ // each call from its own address: no per-address rate limit is reached
	req.RemoteAddr = fmt.Sprintf("198.51.%d.%d:4000", answerCalls/250%250, answerCalls%250+1)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	ctype, _, _ := mime.ParseMediaType(rec.Header().Get("Content-Type"))
	if ctype == "" {
		ctype = "-"
	}
	return rec.Body.Bytes(), rec.Code, ctype
}

var answerCalls int

func decodeJSON(b []byte) (any, bool) {
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, false
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	return v, true
}

func asObject(v any) map[string]any { m, _ := v.(map[string]any); return m }

// listItems are the items of a list answer: a bare array, or {data: […]}.
func listItems(v any) []any {
	items, ok := v.([]any)
	if !ok {
		items, _ = asObject(v)["data"].([]any)
	}
	return items
}

// itemValues are the distinct non-empty strings at field (dotted: "manifest.id") of the items, sorted.
func itemValues(items []any, field string) []string {
	var out []string
	for _, it := range items {
		for _, k := range strings.Split(field, ".") {
			it = asObject(it)[k]
		}
		if s, ok := it.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return uniqSorted(out)
}

// idSource names where the values of a route's one path parameter come from when it is not the "id" of the items of
// the list route above it: the list route and the item's field.
type idSource struct{ list, field string }

// idSources maps the path before the parameter to its source.
var idSources = map[string]idSource{
	"/ops/v1/modules":            {"/ops/v1/modules", "manifest.id"}, // /ops/v1/modules/{id}/settings, /flags, /jobs …
	"/ops/v1/flags":              {"/ops/v1/flags", "key"},
	"/v1/shield/orders":          {"/v1/shield/assessments", "order_id"},
	"/v1/sales/orders/by-number": {"/v1/sales/orders", "number"},
	"/v1/stock/barcodes":         {"/v1/stock/products", "barcode"},
}

// queryFill gives a GET route its required query parameters: each item of a list route fills them from its fields
// (one call per distinct set), with fixed parameters on top.
type queryFill struct {
	list   string
	params [][2]string // query parameter, the item's field
	fixed  string
}

// queryFills are the GET routes that answer only a problem without query parameters.
var queryFills = map[string]queryFill{
	"/v1/stock/stock-levels":           {list: "/v1/stock/products", params: [][2]string{{"product_id", "id"}}},
	"/v1/stock/available":              {list: "/v1/stock/products", params: [][2]string{{"product_id", "id"}}},
	"/v1/stock/quote":                  {list: "/v1/stock/products", params: [][2]string{{"product_id", "id"}}},
	"/v1/stock/lookup":                 {list: "/v1/stock/products", params: [][2]string{{"code", "sku"}}},
	"/v1/stock/search":                 {list: "/v1/stock/products", params: [][2]string{{"q", "name"}}},
	"/v1/crm/identities":               {list: "/v1/closer/conversations", params: [][2]string{{"channel", "channel"}, {"external_id", "external_thread_id"}}},
	"/v1/books/reports/general-ledger": {list: "/v1/books/accounts", params: [][2]string{{"account_code", "code"}}},
	"/v1/connect/sourcing/offers":      {list: "/v1/connect/connections", params: [][2]string{{"connection_id", "id"}}, fixed: "q=shirt"},
}

// queries are the query strings the items fill, distinct and sorted (an item missing a field fills none).
func (f queryFill) queries(items []any) []string {
	var out []string
	for _, it := range items {
		q := url.Values{}
		for _, p := range f.params {
			vs := itemValues([]any{it}, p[1])
			if len(vs) == 0 {
				q = nil
				break
			}
			q.Set(p[0], vs[0])
		}
		if q == nil {
			continue
		}
		s := q.Encode()
		if f.fixed != "" {
			s += "&" + f.fixed
		}
		out = append(out, s)
	}
	return uniqSorted(out)
}

var uuidKey = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// skel is the merged JSON skeleton of the values seen at one place.
type skel struct {
	kinds   map[string]bool // null bool number string
	empty   bool            // an empty array was seen
	elem    *skel           // the elements of the non-empty arrays seen
	objects int             // how many objects were seen
	keys    map[string]*skel
	present map[string]int // in how many of the objects each key was
}

func (s *skel) add(v any) {
	kind := func(k string) {
		if s.kinds == nil {
			s.kinds = map[string]bool{}
		}
		s.kinds[k] = true
	}
	switch x := v.(type) {
	case nil:
		kind("null")
	case bool:
		kind("bool")
	case json.Number:
		kind("number")
	case string:
		kind("string")
	case []any:
		if len(x) == 0 {
			s.empty = true
			return
		}
		if s.elem == nil {
			s.elem = &skel{}
		}
		for _, e := range x {
			s.elem.add(e)
		}
	case map[string]any:
		s.objects++
		if s.keys == nil {
			s.keys, s.present = map[string]*skel{}, map[string]int{}
		}
		seen := map[string]bool{}
		for k, e := range x {
			if uuidKey.MatchString(k) { // a map by id (stock per variant): one member for every id
				k = "<id>"
			}
			if s.keys[k] == nil {
				s.keys[k] = &skel{}
			}
			s.keys[k].add(e)
			if !seen[k] {
				seen[k] = true
				s.present[k]++
			}
		}
	}
}

func (s *skel) String() string {
	var alts []string
	for k := range s.kinds {
		alts = append(alts, k)
	}
	if s.empty {
		alts = append(alts, "[]")
	}
	if s.elem != nil {
		alts = append(alts, "["+s.elem.String()+"]")
	}
	if s.objects > 0 {
		var parts []string
		for _, k := range slices.Sorted(maps.Keys(s.keys)) {
			name := k
			if s.present[k] < s.objects {
				name += "?"
			}
			parts = append(parts, name+":"+s.keys[k].String())
		}
		alts = append(alts, "{"+strings.Join(parts, ",")+"}")
	}
	if len(alts) == 0 {
		return "none"
	}
	sort.Strings(alts)
	return strings.Join(alts, "|")
}
