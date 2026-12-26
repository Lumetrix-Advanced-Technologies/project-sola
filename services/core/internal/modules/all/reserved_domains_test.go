package all

import (
	"bytes"
	"fmt"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// coreDir is services/core, seen from this package (services/core/internal/modules/all).
var coreDir = filepath.Join("..", "..", "..")

// N-07, BUG-0981: a placeholder person's email address uses a reserved domain (RFC 2606 / RFC 6761: example.com,
// example.org, example.net, *.example, *.test, *.invalid, *.localhost; .local and .internal for private names) or
// Owletly's own, never a domain someone may own. Tests and their fixtures count too, since their addresses are copied
// into pages and runbooks. The same reserved rule as the console's and ops' guards (apps/console/src/reservedDomains.test.ts),
// and packages/ui/src/reservedDomains.test.ts for the shared packages. One exception everywhere: a Shopify store's own
// domain (*.myshopify.com), which connect's shop validation must refuse when it is written like an address.
var (
	reservedTLDs    = []string{"example", "test", "invalid", "localhost", "local", "internal"}
	reservedDomains = []string{"owletly.com", "example.com", "example.org", "example.net"}
	storeDomains    = []string{"myshopify.com"}

	// emailRe: an email address, and the malformed ones tests feed validators (a bare @x.com, a doubled a@@b.com).
	emailRe = regexp.MustCompile(`[A-Za-z0-9._%+-]*@+((?:[A-Za-z0-9-]+\.)+[A-Za-z]{2,})\b`)
	// urlUserinfoRe: a URL's scheme://userinfo@. The host after that '@' is a server, not an address's domain
	// (https://user:pw@invoice.stripe.com), but the userinfo may hold a percent-encoded address (smtps://u%40x.com:pw@host).
	urlUserinfoRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[A-Za-z0-9._~%!$&*+=:;-]*)@`)
	// placeholderHostRe: try's tests served merchants' assets from cdn.shop.com, *.shop.com and look-alikes (evilshop.com),
	// a real business's domain; they use shop.example now.
	placeholderHostRe = regexp.MustCompile(`(?i)\b[a-z0-9-]*shop\.com\b`)
	// emailAllowed: addresses a file must keep, by its path under services/core. Meta's documented hash test vector,
	// which the Conversions API normalisation must hash to Meta's published value; Amazon's anonymised buyer relay
	// address, as in its SP-API getOrder sample.
	emailAllowed = map[string][]string{
		"internal/integrations/ads/capi_test.go":                        {"john_smith@gmail.com"},
		"internal/integrations/commerce/testdata/amazon/get_order.json": {"abc123xyz@marketplace.amazon.co.uk"},
	}
)

func reservedDomain(domain string) bool {
	d := strings.ToLower(domain)
	under := func(r string) bool { return d == r || strings.HasSuffix(d, "."+r) }
	return slices.Contains(reservedTLDs, d[strings.LastIndex(d, ".")+1:]) || slices.ContainsFunc(reservedDomains, under) ||
		slices.ContainsFunc(storeDomains, func(r string) bool { return strings.HasSuffix(d, "."+r) })
}

func TestReservedDomainRule(t *testing.T) {
	for _, d := range []string{"example.com", "dhakathreads.test", "mail.owletly.com", "owletly.local", "db.internal", "shop.example",
		"my-store.myshopify.com", "X.Example.COM"} {
		if !reservedDomain(d) {
			t.Errorf("%s is reserved", d)
		}
	}
	for _, d := range []string{"business.com", "shop.com", "b.co", "myshopify.com", "example.co", "owletly.com.bd", "rupkotha.com"} {
		if reservedDomain(d) {
			t.Errorf("%s may be someone's", d)
		}
	}
}

// placeholders lists what file (its path under services/core, slash-separated) names on a domain someone may own, as
// "line address": email addresses in any file, and hosts under shop.com in tests and testdata fixtures.
func placeholders(file, src string) []string {
	var out []string
	// the API-shape snapshot (apishape_test.go) copies production text verbatim (manifests, routes, payload shapes): it is
	// checked as the production text it copies
	test := (strings.HasSuffix(file, "_test.go") || strings.Contains("/"+file, "/testdata/")) &&
		!strings.HasPrefix(file, "internal/modules/all/"+apiShapeDir+"/")
	for i, line := range strings.Split(src, "\n") {
		// A URL's userinfo '@' gives way to a server's host; then a percent-encoded '@' (u%40x.com) is an address's.
		scan := strings.ReplaceAll(urlUserinfoRe.ReplaceAllString(line, "$1 "), "%40", "@")
		for _, m := range emailRe.FindAllStringSubmatch(scan, -1) {
			if addr := m[0]; !reservedDomain(m[1]) && !slices.Contains(emailAllowed[file], addr) {
				out = append(out, fmt.Sprintf("%d %s", i+1, addr))
			}
		}
		if test {
			for _, h := range placeholderHostRe.FindAllString(line, -1) {
				out = append(out, fmt.Sprintf("%d host %s", i+1, h))
			}
		}
	}
	return out
}

// BUG-0981: the scan finds what the tests used to name, the malformed and percent-encoded forms included (@x.com,
// a@@b.com, smtps://u%40x.com:pw@host), and lets through URL credentials, reserved domains and the allowed hash vector.
func TestPlaceholderScan(t *testing.T) {
	src := strings.Join([]string{
		`in := json.RawMessage(` + "`" + `{"email":"a@b.co"}` + "`" + `)`,
		`Owner: &OwnerInput{Email: " Owner@Rupkotha.COM "}}`,
		`{name: "plain glb", raw: "https://cdn.shop.com/a.glb", allow: []string{"*.shop.com"}}`,
		`{"xshop.com", []string{"evilshop.com"}, false},`,
		`s.Username != "u@x.com"`,
		`"https://user:pw@invoice.stripe.com/i/1", "https://user@cdn.shop.example/a.glb", "postgres://app:s3cret@db.internal:5432/x"`,
		`"owner@dhakathreads.test", "ops@owletly.com", "nadia@example.com", "user@my-store.myshopify.com", "a@@b.example", "@x.example"`,
		`Hash("john_smith@gmail.com")`,
		`//x@gmail.com is no URL`,
		`"@x.com": false, "a@@b.com": false,`,
		`raw: "smtps://u%40x.com:pw@mail.owletly.com",`,
		`raw: "smtps://u%40mail.example:pw@smtp.gmail.com", path: "/v1/invite?email=a%40b.co", s: fmt.Sprintf("%40s", name)`,
	}, "\n")
	want := []string{"1 a@b.co", "2 Owner@Rupkotha.COM", "3 host shop.com", "3 host shop.com", "4 host xshop.com",
		"4 host evilshop.com", "5 u@x.com", "8 john_smith@gmail.com", "9 x@gmail.com", "10 @x.com", "10 a@@b.com",
		"11 u@x.com", "12 a@b.co"}
	if got := placeholders("internal/modules/x/x_test.go", src); !slices.Equal(got, want) {
		t.Errorf("placeholders = %q\nwant %q", got, want)
	}
	if got := placeholders("internal/integrations/ads/capi_test.go", src); len(got) != len(want)-1 || slices.Contains(got, "8 john_smith@gmail.com") {
		t.Errorf("capi_test.go keeps Meta's hash vector: %q", got)
	}
	if got := placeholders("internal/modules/try/settings.go", `{"cdn.shop.com"}`); len(got) != 0 {
		t.Errorf("hosts are checked in tests only: %q", got)
	}
	if got := placeholders("internal/integrations/x/testdata/order.json", `{"image": "https://cdn.shop.com/a.png", "email": "@x.com"}`); !slices.Equal(got, []string{"1 @x.com", "1 host shop.com"}) {
		t.Errorf("a testdata fixture is checked as a test: %q", got)
	}
}

// textFile reads path, or returns nil for a binary (a NUL byte in its first 8 KiB, as git decides), such as a built
// cmd/owletly/owletly.
func textFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	head := make([]byte, 8<<10)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, err
	}
	if bytes.IndexByte(head[:n], 0) >= 0 {
		return nil, nil
	}
	rest, err := io.ReadAll(f)
	return append(head[:n], rest...), err
}

// BUG-0981: owletly-core's files (Go sources, tests, migrations, testdata fixtures) name no email address on a domain
// someone may own (a@b.co, @x.com, a@@b.com, u%40x.com, owner@rupkotha.com were), and its tests and fixtures no host
// under shop.com (cdn.shop.com).
func TestTestEmailsUseReservedDomains(t *testing.T) {
	self, goFiles, otherFiles := "internal/modules/all/reserved_domains_test.go", 0, 0
	var found []string
	kept := map[string]bool{} // "file address" of each emailAllowed entry found in its file
	err := filepath.WalkDir(coreDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == "node_modules" || n == "tmp" || n == "vendor" || n == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(coreDir, path)
		rel = filepath.ToSlash(rel)
		if rel == self || !d.Type().IsRegular() {
			return nil
		}
		b, err := textFile(path)
		if err != nil || b == nil {
			return err
		}
		if strings.HasSuffix(rel, ".go") {
			goFiles++
		} else {
			otherFiles++
		}
		for _, addr := range emailAllowed[rel] {
			kept[rel+" "+addr] = kept[rel+" "+addr] || bytes.Contains(b, []byte(addr))
		}
		for _, p := range placeholders(rel, string(b)) {
			found = append(found, rel+":"+p)
		}
		return nil
	})
	if os.IsNotExist(err) {
		t.Skip("services/core not in this checkout")
	}
	must.NoErr(t, err)
	if goFiles < 500 || otherFiles < 100 {
		t.Fatalf("walked %d Go and %d other text files under services/core; the walk is broken", goFiles, otherFiles)
	}
	for file, addrs := range emailAllowed {
		for _, addr := range addrs {
			if !kept[file+" "+addr] {
				t.Errorf("emailAllowed: %s no longer names %s; drop the entry", file, addr)
			}
		}
	}
	for _, f := range found {
		t.Errorf("%s: use a reserved domain (*.example, *.test, example.com) or owletly.com", f)
	}
}
