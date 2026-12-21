package books_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// An Australian workspace created through the public sign-up gets GST codes, never BD VAT, and cannot add or use
// BD VAT; a Bangladeshi one gets BD VAT (tax is country-locked, kb/legal/tax-per-market.md §2).
func TestSignupCountrySelectsTheTaxRegime(t *testing.T) {
	env := testkit.New(t, identity.New(), books.New())
	signup := func(slug, country string) string {
		t.Helper()
		rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Shop " + slug, "slug": slug,
			"email": slug + "@shop.test", "password": "long-enough-pass", "name": "Founder", "country": country})
		testkit.Status(t, rec, 201)
		return testkit.JSON[struct {
			AccessToken string `json:"access_token"`
		}](t, rec).AccessToken
	}
	codesOf := func(tok string) map[string]books.Tax {
		t.Helper()
		rec := env.Do(t, "GET", "/v1/books/taxes?archived=true", tok, nil)
		testkit.Status(t, rec, 200)
		out := map[string]books.Tax{}
		for _, x := range testkit.JSON[struct {
			Data []books.Tax `json:"data"`
		}](t, rec).Data {
			out[x.Code] = x
		}
		return out
	}

	au := signup("au-tax", "AU")
	codes := codesOf(au)
	for _, c := range []string{"GST10", "GST_FREE", "GST_EXPORT", "INPUT_TAXED", "GST10P", "GST10_CAP", "GST_FREE_P"} {
		if x, ok := codes[c]; !ok || x.Country != "AU" {
			t.Fatalf("AU sign-up: missing %s (%+v)", c, codes)
		}
	}
	for c := range codes {
		if strings.HasPrefix(c, "VAT") {
			t.Fatalf("AU sign-up got BD VAT code %s", c)
		}
	}
	rec := env.Do(t, "POST", "/v1/books/taxes", au, map[string]any{"code": "VAT15"})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "tax_country_locked") {
		t.Fatalf("AU workspace adding VAT15: %d %s", rec.Code, rec.Body)
	}
	rec = env.Do(t, "POST", "/v1/books/invoices", au, map[string]any{"partner_name": "Buyer",
		"lines": []map[string]any{{"description": "x", "qty": "1", "unit_price_minor": 1000, "tax_code": "VAT15"}}})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "tax_country_locked") {
		t.Fatalf("AU invoice with VAT15: %d %s", rec.Code, rec.Body)
	}
	rec = env.Do(t, "GET", "/v1/books/tax-regime", au, nil)
	testkit.Status(t, rec, 200)
	var view struct {
		Country string `json:"country"`
		Regime  struct {
			Code    string `json:"code"`
			TaxName string `json:"tax_name"`
		} `json:"regime"`
		Configured bool `json:"configured"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || view.Country != "AU" || view.Regime.Code != "AU_GST" || !view.Configured {
		t.Fatalf("AU tax regime: %s", rec.Body)
	}
	// declaring the GST registration makes GST10 the default and the document a tax invoice
	rec = env.Do(t, "PATCH", "/v1/books/company", au, map[string]any{"tax_status": "registered_gst", "tax_id": "51 824 753 556"})
	testkit.Status(t, rec, 200)
	rec = env.Do(t, "POST", "/v1/books/invoices", au, map[string]any{"partner_name": "Buyer",
		"lines": []map[string]any{{"description": "x", "qty": "1", "unit_price_minor": 1005}}})
	testkit.Status(t, rec, 201)
	inv := testkit.JSON[books.Invoice](t, rec)
	if inv.TaxMinor != 101 || inv.Lines[0].TaxCode != "GST10" || inv.TaxDocument == nil || inv.TaxDocument.Title != "Tax invoice" {
		t.Fatalf("AU GST invoice: tax %d %+v", inv.TaxMinor, inv.TaxDocument)
	}
	// a status of the other country is refused
	rec = env.Do(t, "PATCH", "/v1/books/company", au, map[string]any{"tax_status": "registered_vat"})
	testkit.Status(t, rec, 400)

	bd := signup("bd-tax", "BD")
	codes = codesOf(bd)
	if x, ok := codes["VAT15"]; !ok || x.Country != "BD" || x.RateBps != 1500 {
		t.Fatalf("BD sign-up: %+v", codes)
	}
	if _, ok := codes["GST10"]; ok {
		t.Fatal("BD sign-up got GST")
	}
	rec = env.Do(t, "POST", "/v1/books/taxes", bd, map[string]any{"code": "GST10"})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "tax_country_locked") {
		t.Fatalf("BD workspace adding GST10: %d %s", rec.Code, rec.Body)
	}
}
