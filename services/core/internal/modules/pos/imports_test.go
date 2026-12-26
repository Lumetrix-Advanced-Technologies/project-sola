package pos

import (
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Counter payments are record-only (D-587, D-1679, B5): the cashier takes the money on the merchant's own bKash QR,
// number or card terminal and records it; Owletly never initiates, holds or settles one, and no counter-side payment
// API is called until the Bangla QR research closes. So no file of the pos package imports a payment or wallet
// integration (integrations/payment, integrations/wallet, any other integrations package) — its tests included — nor the
// online payments module (only a test may register it, to show a counter sale creates no payment attempt), reaches the
// integrations hub through its Deps (Deps.Integr), or makes an outbound HTTP call of its own (net/http only serves
// /v1/pos).
func TestPosCallsNoPaymentAPI(t *testing.T) {
	const mod = "github.com/patihash/owletly/core/internal/"
	forbidden := []string{mod + "integrations"}
	forbiddenOutsideTests := []string{mod + "modules/payments"}
	outbound := map[string]bool{"Client": true, "Get": true, "Post": true, "PostForm": true, "Head": true, "NewRequest": true,
		"NewRequestWithContext": true, "DefaultClient": true, "DefaultTransport": true, "Transport": true}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no Go files: %v", err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		src, err := os.ReadFile(name)
		must.NoErr(t, err)
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		httpName := ""
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			bans := forbidden
			if !strings.HasSuffix(name, "_test.go") {
				bans = append(slices.Clone(forbidden), forbiddenOutsideTests...)
			}
			for _, bad := range bans {
				if p == bad || strings.HasPrefix(p, bad+"/") {
					t.Errorf("%s imports %s: a counter payment is recorded, never taken through a payment or wallet API (D-587, D-1679)", name, p)
				}
			}
			if p == "net/http" {
				httpName = "http"
				if imp.Name != nil {
					httpName = imp.Name.Name
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if sel.Sel.Name == "Integr" {
				t.Errorf("%s: %s reaches the integrations hub (Deps.Integr): pos calls no provider", name, fset.Position(sel.Pos()))
			}
			if x, ok := sel.X.(*ast.Ident); ok && httpName != "" && x.Name == httpName && outbound[sel.Sel.Name] {
				t.Errorf("%s: %s makes an outbound HTTP call (http.%s): pos calls no provider", name, fset.Position(sel.Pos()), sel.Sel.Name)
			}
			return true
		})
	}
}
