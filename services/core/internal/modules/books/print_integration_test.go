package books

import (
	"net/http"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/pdf"
	"github.com/patihash/owletly/core/internal/platform/pdf/mushak"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// E13: a Bangladesh-pack merchant prints a posted customer invoice to the Mushak-6.3 form in Bangla or English, from
// the document's own tax block; a draft has nothing to print, the language is validated and another workspace never
// sees it (RLS).
func TestPrintInvoiceRendersTheMushakForm(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	legal, bin, status, addr := "Nakshi Kantha House Ltd", "001234567-0101", taxpack.BDRegisteredVAT, "House 7, Road 3, Dhanmondi, Dhaka 1205"
	if _, err := e.s.UpdateCompanyTax(e.ctx, e.Tenant, CompanyTaxPatch{LegalName: &legal, TaxID: &bin, TaxStatus: &status, Address: &addr}); err != nil {
		t.Fatal(err)
	}
	vat15 := "VAT15"
	inv, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{Kind: KindOutInvoice, PartnerName: "ঢাকা থ্রেডস লিমিটেড", BuyerTaxID: "000123456-0101",
		IssueDate: NewDate(2026, 11, 10), Post: true,
		Lines: []InvoiceLineInput{{Description: "জামদানি শাড়ি", Qty: qty.Int(10), UnitPriceMinor: 180000, TaxCode: &vat15},
			{Description: "Delivery", Qty: qty.Int(1), UnitPriceMinor: 12000, TaxCode: &vat15}}})
	must.NoErr(t, err)
	if inv.State != InvPosted || inv.Number == nil {
		t.Fatalf("posted invoice %+v", inv)
	}

	for lang, must := range map[string][]string{
		"bn": {"কর চালানপত্র", "মূসক-৬.৩", *inv.Number, legal, bin, "ঢাকা থ্রেডস লিমিটেড", "000123456-0101", "জামদানি শাড়ি", "10", "15%", "কর উপদেষ্টা কর্তৃক নিশ্চিত নয়"},
		"en": {"Tax Invoice", "Mushak-6.3", *inv.Number, legal, "House 7, Road 3, Dhanmondi, Dhaka 1205", bin, "Buyer's BIN:  000123456-0101", "Delivery", "15%",
			"not yet confirmed by a tax adviser"},
	} {
		rec := e.Do(t, "GET", "/v1/books/invoices/"+inv.ID.String()+"/print?lang="+lang, tok, nil)
		testkit.Status(t, rec, http.StatusOK)
		if ct, cd := rec.Header().Get("Content-Type"), rec.Header().Get("Content-Disposition"); ct != "application/pdf" || !strings.Contains(cd, "inline") ||
			!strings.Contains(cd, *inv.Number+"-"+lang+".pdf") || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s headers %q %q", lang, ct, cd)
		}
		text, err := pdf.ExtractText(rec.Body.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range must {
			if !strings.Contains(text, m) {
				t.Errorf("%s: %q missing from\n%s", lang, m, text)
			}
		}
	}
	// the default language is English; an unknown one is refused
	rec := e.Do(t, "GET", "/v1/books/invoices/"+inv.ID.String()+"/print", tok, nil)
	testkit.Status(t, rec, http.StatusOK)
	if !strings.Contains(rec.Header().Get("Content-Disposition"), "-en.pdf") {
		t.Fatalf("default language %q", rec.Header().Get("Content-Disposition"))
	}
	if rec := e.Do(t, "GET", "/v1/books/invoices/"+inv.ID.String()+"/print?lang=fr", tok, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("lang=fr: %d", rec.Code)
	}
	// a draft has no number to print
	draft, err := e.s.CreateInvoice(e.ctx, e.Tenant, InvoiceInput{Kind: KindOutInvoice, PartnerName: "Walk-in", IssueDate: NewDate(2026, 11, 11),
		Lines: []InvoiceLineInput{{Description: "Scarf", Qty: qty.Int(1), UnitPriceMinor: 50000, TaxCode: &vat15}}})
	must.NoErr(t, err)
	if rec := e.Do(t, "GET", "/v1/books/invoices/"+draft.ID.String()+"/print", tok, nil); rec.Code != http.StatusConflict || testkit.ProblemCode(rec) != "invoice_draft" {
		t.Fatalf("draft: %d %s", rec.Code, rec.Body)
	}
	// another workspace: 404 (forced RLS), the same as an unknown id
	other := testkit.NewTenant(t, e.DB)
	if rec := e.Do(t, "GET", "/v1/books/invoices/"+inv.ID.String()+"/print?lang=bn", e.TokenFor(t, other, ids.New(), "accountant"), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("another workspace: %d %s", rec.Code, rec.Body)
	}
}

// The print is behind the Bangladesh pack: a document of another regime, or a vendor bill, is not printed to the form;
// an inclusive price is carved to the form's VAT-exclusive unit price; the regime's provenance decides the adviser line.
func TestPrintDocumentIsBangladeshPackOnly(t *testing.T) {
	number := "INV-2026-000012"
	au := Invoice{Kind: KindOutInvoice, State: InvPosted, Number: &number, TaxDocument: &TaxDocument{Regime: "AU_GST", Country: "AU", Title: "Tax invoice"}}
	if err := printable(au); err == nil || !apperr.HasCode(err, "print_not_available") {
		t.Fatalf("AU document printed to the NBR form: %v", err)
	}
	if err := printable(Invoice{Kind: KindInInvoice, State: InvPosted, Number: &number}); err == nil || !apperr.HasCode(err, "print_not_available") {
		t.Fatalf("vendor bill: %v", err)
	}
	bd := Invoice{Kind: KindOutInvoice, State: InvPaid, Number: &number, Currency: "BDT", TaxInclusive: true, IssueDate: NewDate(2026, 11, 10),
		TaxMinor: 234_783, TotalMinor: 1_800_000,
		Lines: []InvoiceLine{{Description: "Jamdani", Qty: qty.Int(10), UnitPriceMinor: 180_000, NetMinor: 1_565_217, TaxMinor: 234_783, TotalMinor: 1_800_000, TaxRateBps: 1500}},
		TaxDocument: &TaxDocument{Regime: "BD_VAT", Country: "BD", Title: "Tax Invoice", TitleLocal: "কর চালানপত্র", Form: "Mushak-6.3", TaxInvoice: true,
			Footer: "VAT registered supplier.", Provenance: taxpack.Provenance{VerifiedByAdviser: true}}}
	bd.TaxDocument.Issuer.Name, bd.TaxDocument.Issuer.LegalName, bd.TaxDocument.Issuer.RegistrationLabel, bd.TaxDocument.Issuer.RegistrationID = "Nakshi Kantha", "Nakshi Kantha House Ltd", "BIN", "001234567-0101"
	bd.TaxDocument.Buyer.Name, bd.TaxDocument.Buyer.TaxID = "Dhaka Threads Ltd", "000123456-0101"
	must.NoErr(t, printable(bd))
	d := printDocument(bd, mushak.LangEnglish)
	if d.Form != "Mushak-6.3" || d.Serial != number || d.Seller.Name != "Nakshi Kantha House Ltd" || d.Seller.BIN != "001234567-0101" ||
		strings.Join(d.Seller.Extra, "|") != "Nakshi Kantha" || d.Buyer.BIN != "000123456-0101" || d.Location.String() != "Asia/Dhaka" ||
		d.IssuedAt.Format("2006-01-02 15:04") != "2026-11-10 00:00" {
		t.Fatalf("document %+v", d)
	}
	if len(d.Lines) != 1 || d.Lines[0].UnitPriceMinor != 156_522 || d.Lines[0].ValueMinor != 1_565_217 || d.Lines[0].Quantity != "10" || d.NetMinor != 1_565_217 ||
		d.VATMinor != 234_783 || d.TotalMinor != 1_800_000 {
		t.Fatalf("lines %+v totals %d/%d/%d", d.Lines, d.NetMinor, d.VATMinor, d.TotalMinor)
	}
	if strings.Join(d.Notes, "|") != "VAT registered supplier.|Paid.|Rate and treatment confirmed by a tax adviser." {
		t.Fatalf("notes %q", d.Notes)
	}
	bd.State, bd.CancelReason, bd.TaxDocument.Provenance.VerifiedByAdviser = InvCancelled, "duplicate", false
	if n := strings.Join(printDocument(bd, mushak.LangBengali).Notes, "|"); n != "VAT registered supplier.|বাতিল: duplicate।|হার ও প্রযোজ্যতা এখনও কর উপদেষ্টা কর্তৃক নিশ্চিত নয়।" {
		t.Fatalf("bn notes %q", n)
	}
	// a plain invoice of an unregistered business has no form and no adviser line
	bd.TaxDocument.TaxInvoice, bd.TaxDocument.Title, bd.TaxDocument.Form = false, "Invoice", ""
	if p := printDocument(bd, mushak.LangEnglish); p.Form != "" || p.TitleLocal != "" || len(p.Notes) != 2 {
		t.Fatalf("plain %+v", p)
	}
}
