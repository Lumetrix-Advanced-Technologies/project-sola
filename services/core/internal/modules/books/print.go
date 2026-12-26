package books

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/pdf/mushak"
)

// The printable Mushak-6.3 of the Bangladesh pack (E13): GET /v1/books/invoices/{id}/print?lang=bn|en renders a
// merchant's customer invoice or credit note to the NBR form with the same renderer as Owletly's own invoices
// (platform/pdf/mushak), from the document's tax block (tax.go taxDocument: the regime it was issued under, the
// company's legal name, address and BIN, the buyer's BIN, the per-line rates). It is part of the Bangladesh pack: a
// document of another regime answers 422 print_not_available (an Australian "Tax invoice" layout is not the NBR form),
// and a draft has no number to print. The rate on each line is whatever the line carries; whether an adviser verified
// the regime's configuration is printed as the regime's provenance says (never recomputed; D-1678).

// printMaxBytes bounds a print (the renderer keeps a 120-line document under 1 MiB).
const printMaxBytes = 2 << 20

// printNotes are the fixed footer lines in one language.
type printNotes struct{ paid, cancelled, verified, unverified string }

var printCaptions = map[string]printNotes{
	mushak.LangEnglish: {paid: "Paid.", cancelled: "Cancelled%s.", verified: "Rate and treatment confirmed by a tax adviser.",
		unverified: "Rate and treatment not yet confirmed by a tax adviser."},
	mushak.LangBengali: {paid: "পরিশোধিত।", cancelled: "বাতিল%s।", verified: "হার ও প্রযোজ্যতা কর উপদেষ্টা কর্তৃক নিশ্চিত।",
		unverified: "হার ও প্রযোজ্যতা এখনও কর উপদেষ্টা কর্তৃক নিশ্চিত নয়।"},
}

// printable reports why a document cannot be printed to the form (nil when it can).
func printable(v Invoice) error {
	td := v.TaxDocument
	if td == nil {
		return apperr.Unprocessable("print_not_available", "only customer invoices and credit notes have a printable tax document")
	}
	if td.Country != countrypack.CodeBD {
		return apperr.Unprocessable("print_not_available",
			fmt.Sprintf("the printable Mushak-6.3 is part of the Bangladesh pack; this document was issued under %s", orDefault(td.Regime, td.Country))).
			WithMeta("regime", td.Regime)
	}
	if v.State == InvDraft || v.Number == nil || *v.Number == "" {
		return apperr.Conflict("invoice_draft", "post the document first: a draft has no number to print")
	}
	return nil
}

// printDocument lays a books document out as the form's document in lang.
func printDocument(v Invoice, lang string) mushak.Document {
	td, n := v.TaxDocument, printCaptions[lang]
	issued := v.IssueDate.Time()
	issued = time.Date(issued.Year(), issued.Month(), issued.Day(), 0, 0, 0, 0, clock.Dhaka)
	if v.PostedAt != nil { // the time of issue is when it was posted
		issued = *v.PostedAt
	}
	d := mushak.Document{Lang: lang, Title: td.Title, Serial: *v.Number, IssuedAt: issued, Location: clock.Dhaka, Currency: v.Currency,
		VATMinor: v.TaxMinor, TotalMinor: v.TotalMinor}
	if td.TaxInvoice {
		d.TitleLocal, d.Form = td.TitleLocal, td.Form
	}
	d.Seller = mushak.Party{Name: orDefault(td.Issuer.LegalName, td.Issuer.Name), Address: td.Issuer.Address}
	if td.Issuer.RegistrationLabel == "BIN" || td.Issuer.RegistrationLabel == "" {
		d.Seller.BIN = td.Issuer.RegistrationID
	}
	if td.Issuer.Name != "" && td.Issuer.Name != d.Seller.Name {
		d.Seller.Extra = []string{td.Issuer.Name}
	}
	d.Buyer = mushak.Party{Name: td.Buyer.Name, BIN: td.Buyer.TaxID}
	for _, l := range v.Lines {
		ln := mushak.Line{Description: l.Description, Quantity: l.Qty.String(), UnitPriceMinor: l.UnitPriceMinor, ValueMinor: l.NetMinor,
			VATRateBps: l.TaxRateBps, VATMinor: l.TaxMinor, TotalMinor: l.TotalMinor}
		// the form's unit price excludes VAT: an inclusive price (or a discounted line) is carved from the net value
		if (v.TaxInclusive || l.DiscountMinor != 0) && l.Qty.IsWhole() && l.Qty.Whole() > 0 && l.NetMinor >= 0 {
			q := l.Qty.Whole()
			ln.UnitPriceMinor = (l.NetMinor + q/2) / q
		}
		d.NetMinor += l.NetMinor
		d.Lines = append(d.Lines, ln)
	}
	if td.Footer != "" {
		d.Notes = append(d.Notes, td.Footer)
	}
	switch v.State {
	case InvPaid:
		d.Notes = append(d.Notes, n.paid)
	case InvCancelled:
		why := ""
		if v.CancelReason != "" {
			why = ": " + v.CancelReason
		}
		d.Notes = append(d.Notes, fmt.Sprintf(n.cancelled, why))
	}
	if td.TaxInvoice {
		if td.Provenance.VerifiedByAdviser {
			d.Notes = append(d.Notes, n.verified)
		} else {
			d.Notes = append(d.Notes, n.unverified)
		}
	}
	return d
}

// printedInvoice is one rendered print.
type printedInvoice struct {
	Number string
	Lang   string
	Data   []byte
}

// PrintInvoice renders the document's Mushak-6.3 in lang (bn | en). The read is scoped by RLS to the tenant.
func (s *service) PrintInvoice(ctx context.Context, tid, id uuid.UUID, lang string) (printedInvoice, error) {
	if !mushak.ValidLang(lang) {
		return printedInvoice{}, apperr.Invalid("invalid lang", apperr.Field("lang", "invalid", "bn or en"))
	}
	var v Invoice
	err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		v, _, err = s.loadInvoice(ctx, tx, id)
		return err
	})
	if err != nil {
		return printedInvoice{}, err
	}
	if err := printable(v); err != nil {
		return printedInvoice{}, err
	}
	b, err := mushak.Render(printDocument(v, lang))
	if err != nil {
		return printedInvoice{}, fmt.Errorf("books: print %s: %w", *v.Number, err)
	}
	if len(b) > printMaxBytes {
		return printedInvoice{}, fmt.Errorf("books: print %s is %d bytes, over the %d cap", *v.Number, len(b), printMaxBytes)
	}
	return printedInvoice{Number: *v.Number, Lang: lang, Data: b}, nil
}

// printInvoice is GET /v1/books/invoices/{id}/print?lang=bn|en (books.read): the PDF inline, for the browser's print
// dialogue; a workspace's tax record, never cached by a shared cache.
func (m *Module) printInvoice(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	lang := r.URL.Query().Get("lang")
	if lang == "" {
		lang = mushak.LangEnglish
	}
	p, err := m.svc.PrintInvoice(r.Context(), tid, id, lang)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s-%s.pdf"`, p.Number, p.Lang))
	w.Header().Set("Content-Length", strconv.Itoa(len(p.Data)))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, err = w.Write(p.Data)
	return err
}
