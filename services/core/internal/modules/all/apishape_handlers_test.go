package all

import (
	"fmt"
	"go/ast"
	"hash/fnv"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// shapeHandlers lists every route of app.NewHandler with the contract its handler's source gives. A shape longer than
// internAt characters is written once at the end of the file under a name taken from its content (Sxxxxxxxx), so a
// type shared by many routes is read once and a rename of a Go type changes nothing.
func shapeHandlers(t *testing.T, d *module.Deps) string {
	_, ctxs := loadProgram(t)
	idx := newHandlerIndex(ctxs)
	full, ok := app.NewHandler(d, nil).(chi.Routes)
	if !ok {
		t.Fatal("snapshot tool: app.NewHandler is no chi router")
	}
	type route struct {
		key     routeKey
		in, out []string
		errs    *errNode
	}
	ea := errorAnalysis(t)
	var routes []route
	unresolved := map[string]int{} // source position → routes
	empty := 0
	err := chi.Walk(full, func(method, path string, h http.Handler, _ ...func(http.Handler) http.Handler) error {
		pc, err := handlerPC(h, idx.wrapLine)
		if err != nil {
			t.Errorf("snapshot tool: %s %s: %v", method, path, err)
			return nil
		}
		fr, body, err := idx.entry(pc)
		if err != nil {
			t.Errorf("snapshot tool: %s %s: %v", method, path, err)
			return nil
		}
		f := &httpFacts{in: map[string]bool{}, out: map[string]bool{}, visiting: map[*ast.FuncDecl]bool{fr.fc.decl: true}, ea: ea}
		fr.walk(body, f, 0)
		for _, u := range uniqSorted(f.unresolved) {
			unresolved[u]++
		}
		if len(f.out) == 0 {
			empty++
		}
		routes = append(routes, route{routeKey{method, path}, sortedKeys(f.in), sortedKeys(f.out), ea.root(fr.fc, body)})
		return nil
	})
	must.NoErr(t, err)
	roots := make([]*errNode, len(routes))
	for i, r := range routes {
		roots[i] = r.errs
	}
	ea.solve(roots)
	t.Logf("error analysis: %d functions reached, %d codes or field names computed at run time (?): %s", len(ea.nodes),
		len(ea.unbound), strings.Join(slices.Sorted(maps.Keys(ea.unbound)), " "))
	t.Logf("http analysis: %d routes, %d routes with no success answer found, %d values computed at run time (?):",
		len(routes), empty, len(unresolved))
	for _, u := range slices.Sorted(maps.Keys(unresolved)) {
		t.Logf("  %s (%d routes)", u, unresolved[u])
	}
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].key.path != routes[j].key.path {
			return routes[i].key.path < routes[j].key.path
		}
		return routes[i].key.method < routes[j].key.method
	})
	interned := map[string]string{}
	var b strings.Builder
	fmt.Fprintf(&b, "# %d routes: METHOD PATH, then what the handler reads (<) and answers on success (>)\n", len(routes))
	b.WriteString("#   < query|form|param NAME (form: r.Form, r.PostForm or a form body parsed with url.ParseQuery), header NAME (also\n")
	b.WriteString("#     what r.UserAgent, r.Referer and r.BasicAuth read: User-Agent, Referer, Authorization), cookie NAME (r.Cookie),\n")
	b.WriteString("#     body SHAPE (httpx.Decode), decode SHAPE (json.Unmarshal in the handler or a function it hands request data to)\n")
	b.WriteString("#   > STATUS [SHAPE|raw|redirect|text], body raw|file, json SHAPE (an encoder on the writer), header NAME[=VALUE]\n")
	b.WriteString("#   ! a problem it can build (apishape_errors_test.go): STATUS:CODE, field:NAME:CODE (a field error of 400 validation_failed)\n")
	b.WriteString("#   ? = a value computed at run time (not resolved from the source); S<hash> = a shape written out at the end of the file\n")
	for _, r := range routes {
		fmt.Fprintf(&b, "%s %s\n", r.key.method, r.key.path)
		for _, l := range r.in {
			fmt.Fprintf(&b, "  < %s\n", internShapes(l, interned))
		}
		for _, l := range r.out {
			fmt.Fprintf(&b, "  > %s\n", internShapes(l, interned))
		}
		for _, e := range r.errs.texts() {
			fmt.Fprintf(&b, "  ! %s\n", e)
		}
	}
	names := make([]string, 0, len(interned))
	for n := range interned {
		names = append(names, n)
	}
	sort.Strings(names)
	fmt.Fprintf(&b, "# %d shapes\n", len(names))
	for _, n := range names {
		fmt.Fprintf(&b, "%s = %s\n", n, interned[n])
	}
	return b.String()
}

// internAt is the length from which a shape is written once at the end of handlers.txt.
const internAt = 100

// internShapes replaces every object shape in line that is internAt characters or longer (innermost first) with its
// name, recording the definition.
func internShapes(line string, interned map[string]string) string {
	var stack []int
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '{':
			stack = append(stack, i)
		case '}':
			if len(stack) == 0 {
				continue
			}
			start := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if obj := line[start : i+1]; len(obj) >= internAt {
				h := fnv.New32a()
				h.Write([]byte(obj))
				name := fmt.Sprintf("S%08x", h.Sum32())
				interned[name] = obj
				line = line[:start] + name + line[i+1:]
				i = start + len(name) - 1
			}
		}
	}
	return line
}

// TestAPIShapeHandlerInputs pins the tool itself: the reads a provider adapter makes of what the handler hands it (in a
// payment.WebhookInput or commerce.WebhookRequest literal, as the body's bytes, through an interface method) count as
// the route's, a field the literal leaves out is not read, and the headers and cookies *http.Request's accessors read
// (BasicAuth, UserAgent, Cookie) are recorded. A regenerated handlers.txt that loses them would still pass TestAPIShape.
func TestAPIShapeHandlerInputs(t *testing.T) {
	blocks := map[string]map[string]bool{}
	cur := ""
	for _, l := range strings.Split(shapeHandlers(t, apiShapeDeps(t)), "\n") {
		if strings.HasPrefix(l, "  ") {
			blocks[cur][strings.TrimSpace(l)] = true
		} else if !strings.HasPrefix(l, "#") {
			cur = l
			blocks[cur] = map[string]bool{}
		}
	}
	for _, c := range []struct {
		route, line string
		want        bool
	}{
		{"POST /hooks/payments/stripe", "< header Stripe-Signature", true},         // stripeProvider.ParseWebhook via payment.Provider
		{"POST /hooks/billing/stripe", "< header Stripe-Signature", true},          // through billing's service, then the interface
		{"POST /hooks/payments/sslcommerz", "< form tran_id", true},                // url.ParseQuery of the body read with readBody(r)
		{"POST /hooks/payments/sslcommerz", "< form verify_sign", true},            // sslcommerzProvider.ParseWebhook on in.Body
		{"GET /hooks/billing/bkash", "< query paymentID", true},                    // callbackHint on in.Query, five calls from r.URL.Query()
		{"POST /hooks/connect/{platform}", "< header X-Shopify-Hmac-Sha256", true}, // commerce.WebhookVerifier.VerifyWebhook
		{"POST /hooks/connect/{platform}", "< header X-Wc-Webhook-Source", true},
		{"POST /hooks/connect/{platform}", "< query account", true},
		{"POST /hooks/notify/sms/{provider}", "< form MessageSid", true}, // Twilio.ParseReceipts on io.ReadAll(r.Body)
		{"GET /hooks/billing/bkash", "< param tran_id", false},           // WebhookInput{Query: q}: no body to parse
		{"GET /hooks/billing/bkash", "< header Stripe-Signature", false}, // nor a header
		{"POST /oauth/token", "< header Authorization", true},            // r.BasicAuth in authenticateClient (client_secret_basic)
		{"POST /oauth/revoke", "< header Authorization", true},
		{"POST /public/v1/checkout/links/{token}/submit", "< header User-Agent", true},  // r.UserAgent in checkout's metaOf
		{"POST /public/v1/play/games/{token}/play", "< header User-Agent", true},        // play's metaOf
		{"POST /public/v1/try/experiences/{token}/events", "< header User-Agent", true}, // try's metaOf
		{"POST /v1/notify/feedback", "< header User-Agent", true},                       // submitFeedback's argument
		{"GET /public/v1/connect/oauth/callback", "< cookie ?", true},                   // takeBindCookie: the name hashes the state
		{"POST /public/v1/connect/oauth/callback", "< cookie ?", false},                 // the key grant carries no binding cookie
	} {
		b, ok := blocks[c.route]
		if !ok {
			t.Errorf("%s: no such route in handlers.txt", c.route)
			continue
		}
		if b[c.line] != c.want {
			t.Errorf("%s: %q listed = %v, want %v", c.route, c.line, b[c.line], c.want)
		}
	}
}
