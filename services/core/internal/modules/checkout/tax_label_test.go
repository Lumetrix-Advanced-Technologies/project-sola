package checkout_test

import (
	"testing"

	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// The page names the tax of the workspace's country-locked regime: VAT in Bangladesh, GST in Australia, nothing where
// no regime is configured (no tax is computed there) — never another country's tax.
func TestQuoteNamesTheCountrysTax(t *testing.T) {
	h := setupOnline(t)
	for _, c := range []struct{ country, label string }{{"BD", "VAT"}, {"AU", "GST"}, {"KE", ""}, {"US", ""}} {
		h.inCountry(c.country)
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		q := testkit.StatusJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+tok+"/quote", map[string]any{}), 200)
		if q.Totals.TaxLabel != c.label {
			t.Errorf("%s: tax label %q, want %q", c.country, q.Totals.TaxLabel, c.label)
		}
	}
}
