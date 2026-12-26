package billing

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/pdf"
	"github.com/patihash/owletly/core/internal/platform/pdf/mushak"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/tamper"
)

// documents counts the stored documents of an invoice per language.
func (h *harness) documents(tenantID, invoiceID uuid.UUID) map[string]int {
	h.t.Helper()
	out := map[string]int{}
	err := h.env.DB.InTenantReadTx(h.ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `SELECT lang, size_bytes FROM billing.invoice_documents WHERE tenant_id = $1 AND invoice_id = $2`, tenantID, invoiceID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var lang string
			var n int
			if err := rows.Scan(&lang, &n); err != nil {
				return err
			}
			out[lang] = n
		}
		return rows.Err()
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

// pdfText reads a served PDF back as text (platform/pdf ExtractText), checking the download headers first.
func pdfText(t *testing.T, rec interface {
	Header() http.Header
}, body []byte, filename string) string {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("content type %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, filename) {
		t.Fatalf("disposition %q", cd)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("cache-control %q", cc)
	}
	text, err := pdf.ExtractText(body)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// E13: a Bangladesh invoice is rendered to the Mushak-6.3 form in both languages by a job queued with the invoice,
// stored with it, served under its signed link (and to a signed-in reader), and the links ride on the issued event so
// that the invoice e-mail carries them. The document prints the invoice's own tax snapshot: the rate, the code and
// the adviser line as issued.
func TestBangladeshInvoiceGetsItsMushakDocument(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	owner := h.token(tid)
	rec := h.do("PUT", "/v1/billing/tax-profile", owner, map[string]any{"legal_name": "Dhaka Threads Ltd", "address": "Banani, Dhaka",
		"tax_id": "000123456-0101"})
	testkit.Status(t, rec, 200)

	_, inv := h.checkoutInvoice(tid, "growth", nil)
	if inv.DocumentURL == "" || !strings.Contains(inv.DocumentURL, "/public/v1/billing/document/") || !strings.HasSuffix(inv.DocumentURL, "?lang=en") ||
		inv.DocumentURLs["bn"] == "" || inv.DocumentURLs["en"] != inv.DocumentURL {
		t.Fatalf("document links %q %v", inv.DocumentURL, inv.DocumentURLs)
	}
	if n := h.documents(tid, inv.ID); len(n) != 0 {
		t.Fatalf("rendered before the job ran: %v", n)
	}
	// the issued event (notify's invoice e-mail is built from it) carries both links
	issued := h.eventPayloads(tid, EventInvoiceIssued)
	if last := issued[len(issued)-1]; last["document_url"] != inv.DocumentURL || last["document_urls"] == nil ||
		last["document_urls"].(map[string]any)["bn"] != inv.DocumentURLs["bn"] {
		t.Fatalf("issued event %v", last)
	}

	// the job queued in the issuing transaction renders both languages
	if n := h.env.RunJobs(t, JobDocument); n != 1 {
		t.Fatalf("document jobs run: %d", n)
	}
	sizes := h.documents(tid, inv.ID)
	if sizes["bn"] == 0 || sizes["en"] == 0 || sizes["bn"] > documentMaxBytes || sizes["en"] > documentMaxBytes {
		t.Fatalf("stored documents %v", sizes)
	}

	// the public link serves the PDF: the serial, the parties with their BINs, the rate and the adviser line
	for lang, must := range map[string][]string{
		"en": {"Tax Invoice", "Mushak-6.3", inv.Number, "Dhaka Threads Ltd", "Banani, Dhaka", "000123456-0101", "Lumetrix", "VAT rate",
			"not yet confirmed by a tax adviser"},
		"bn": {"কর চালানপত্র", "মূসক-৬.৩", inv.Number, "ক্রেতার বিআইএন:  000123456-0101", "মূসকের", "সর্বমোট", "কর উপদেষ্টা কর্তৃক নিশ্চিত নয়"},
	} {
		tok := pathAfter(t, inv.DocumentURLs[lang], "/public/v1/billing/document/") // the token; the language is the query
		rec := h.do("GET", "/public/v1/billing/document/"+tok+"?lang="+lang, "", nil)
		testkit.Status(t, rec, 200)
		text := pdfText(t, rec, rec.Body.Bytes(), inv.Number+"-"+lang+".pdf")
		for _, m := range must {
			if !strings.Contains(text, m) {
				t.Errorf("%s: %q missing from\n%s", lang, m, text)
			}
		}
		if strings.Contains(text, "verified_by_adviser") || strings.Contains(text, "confirmed by a tax adviser.") && lang == "bn" {
			t.Fatalf("%s: adviser flag printed wrongly:\n%s", lang, text)
		}
	}
	// the rate printed is the snapshot's (per line and in the totals), not a recomputation
	tok := pathAfter(t, inv.DocumentURL, "/public/v1/billing/document/")
	rec = h.do("GET", "/public/v1/billing/document/"+tok, "", nil)
	text := pdfText(t, rec, rec.Body.Bytes(), inv.Number+"-en.pdf")
	if !strings.Contains(text, fmtAmountNumber(inv.TaxMinor, inv.Currency)) || !strings.Contains(text, fmtAmountNumber(inv.AmountMinor, inv.Currency)) {
		t.Fatalf("totals %d / %d missing from\n%s", inv.TaxMinor, inv.AmountMinor, text)
	}

	// the lang parameter is validated; the default is English
	if rec := h.do("GET", "/public/v1/billing/document/"+tok+"?lang=fr", "", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("lang=fr: %d", rec.Code)
	}
	rec = h.do("GET", "/public/v1/billing/document/"+tok+"?lang=bn", "", nil)
	testkit.Status(t, rec, 200)
	if !strings.Contains(rec.Header().Get("Content-Disposition"), inv.Number+"-bn.pdf") {
		t.Fatalf("bn disposition %q", rec.Header().Get("Content-Disposition"))
	}

	// a forged, an expired and a wrong-kind token are the same 404 (nothing is read before the MAC check)
	forged := tamper.Symbol(tok)
	if rec := h.do("GET", "/public/v1/billing/document/"+forged, "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("forged token: %d", rec.Code)
	}
	pay := pathAfter(t, inv.PayURL, "/public/v1/billing/pay/")
	if rec := h.do("GET", "/public/v1/billing/document/"+pay, "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("pay token on the document route: %d", rec.Code)
	}
	expired := signLink(h.env.Deps.Config.LinkSecret, linkClaims{K: tokenDoc, T: tid, I: inv.ID, E: h.env.Clock.Now().Add(-time.Minute).Unix()})
	if rec := h.do("GET", "/public/v1/billing/document/"+expired, "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("expired token: %d", rec.Code)
	}
	// a valid token for an invoice that does not exist is a 404 too
	ghost := signLink(h.env.Deps.Config.LinkSecret, linkClaims{K: tokenDoc, T: tid, I: uuid.New(), E: h.env.Clock.Now().Add(time.Hour).Unix()})
	if rec := h.do("GET", "/public/v1/billing/document/"+ghost, "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown invoice: %d", rec.Code)
	}

	// the signed-in download: readers of billing, scoped by RLS to their own workspace
	rec = h.do("GET", "/v1/billing/invoices/"+inv.ID.String()+"/document?lang=bn", h.token(tid, rbac.Accountant), nil)
	testkit.Status(t, rec, 200)
	pdfText(t, rec, rec.Body.Bytes(), inv.Number+"-bn.pdf")
	if rec := h.do("GET", "/v1/billing/invoices/"+inv.ID.String()+"/document", h.token(tid, rbac.Sales), nil); rec.Code != http.StatusForbidden {
		t.Fatalf("sales role: %d", rec.Code)
	}
	other := h.tenant("BD", "BDT")
	if rec := h.do("GET", "/v1/billing/invoices/"+inv.ID.String()+"/document", h.token(other), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("another workspace reads the document: %d %s", rec.Code, rec.Body)
	}
	if rec := h.do("GET", "/v1/billing/invoices/"+inv.ID.String(), h.token(other), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("another workspace reads the invoice: %d", rec.Code)
	}

	// the job is idempotent: a second run keeps the stored documents (same bytes, same render time)
	if _, err := h.s.d.Jobs.Enqueue(h.ctx, jobsJob(JobDocument, tid, inv.ID)); err != nil {
		t.Fatal(err)
	}
	h.env.RunJobs(t, JobDocument)
	if again := h.documents(tid, inv.ID); again["bn"] != sizes["bn"] || again["en"] != sizes["en"] {
		t.Fatalf("second run re-rendered %v → %v", sizes, again)
	}

	// GET /v1/billing/invoices/{id} carries the links; the list does too
	rec = h.do("GET", "/v1/billing/invoices/"+inv.ID.String(), owner, nil)
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[Invoice](t, rec); got.DocumentURL != inv.DocumentURL || got.DocumentURLs["bn"] != inv.DocumentURLs["bn"] {
		t.Fatalf("links on a read %+v", got.DocumentURLs)
	}
}

// A link used before the job ran (the e-mail arrives first) renders the document on the spot and stores it; the job
// then finds it and only sends the notice.
func TestDocumentLinkRendersOnDemandBeforeTheJob(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	_, inv := h.checkoutInvoice(tid, "closer", nil)
	tok := pathAfter(t, inv.DocumentURLs["bn"], "/public/v1/billing/document/")
	rec := h.do("GET", "/public/v1/billing/document/"+tok+"?lang=bn", "", nil)
	testkit.Status(t, rec, 200)
	text := pdfText(t, rec, rec.Body.Bytes(), inv.Number+"-bn.pdf")
	if !strings.Contains(text, inv.Number) || !strings.Contains(text, "পৃষ্ঠা 1/1") {
		t.Fatalf("on-demand render:\n%s", text)
	}
	if n := h.documents(tid, inv.ID); n["bn"] == 0 || n["en"] != 0 {
		t.Fatalf("stored after the on-demand render: %v", n)
	}
	h.env.RunJobs(t, JobDocument)
	if n := h.documents(tid, inv.ID); n["bn"] == 0 || n["en"] == 0 {
		t.Fatalf("stored after the job: %v", n)
	}
}

// Only Bangladesh invoices have a document: an invoice of the international regime, a provider (Stripe) invoice and an
// invoice without a number get no link, and their document routes are 404.
func TestOnlyBangladeshInvoicesHaveADocument(t *testing.T) {
	h := newHarness(t)
	bd := Invoice{ID: uuid.New(), TenantID: h.env.Tenant, Number: "OWL-BD-2026-000001", Kind: KindSubscribe, IssuedAt: h.env.Clock.Now(),
		Tax: InvoiceTax{Country: "BD"}}
	cfg, err := h.s.settings(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !hasDocument(bd) || h.s.documentURL(cfg, bd, mushak.LangBengali) == "" {
		t.Fatal("a Bangladesh invoice has a document")
	}
	for name, inv := range map[string]Invoice{
		"international": {Number: "OWL-INT-2026-000001", Kind: KindSubscribe, Tax: InvoiceTax{Country: "AU"}, LegalIssuer: Issuer{Country: "AU"}},
		"provider":      {Number: "OWL-INT-2026-000002", Kind: KindProvider, Tax: InvoiceTax{Country: "BD"}},
		"unnumbered":    {Kind: KindSubscribe, Tax: InvoiceTax{Country: "BD"}},
	} {
		if hasDocument(inv) || h.s.documentURL(cfg, inv, mushak.LangEnglish) != "" {
			t.Fatalf("%s invoice has a document", name)
		}
	}
	// legacy snapshots (issued before tax 0.2) fall back to the legal issuer's country
	if !hasDocument(Invoice{Number: "OWL-BD-2025-000001", Kind: KindRenewal, LegalIssuer: Issuer{Country: "BD"}}) {
		t.Fatal("legacy Bangladesh invoice")
	}
}

// The storage cap is enforced by the table (2 MiB) and by the renderer before it writes.
func TestDocumentStorageCap(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	_, inv := h.checkoutInvoice(tid, "closer", nil)
	big := make([]byte, documentMaxBytes+1)
	err := h.env.DB.InTenantTx(h.ctx, tid, func(tx pgx.Tx) error {
		return h.s.st.putDocument(h.ctx, tx, tid, inv.ID, "en", big, h.env.Clock.Now())
	})
	if err == nil || !strings.Contains(err.Error(), "size_bytes") {
		t.Fatalf("an oversized document was stored: %v", err)
	}
	err = h.env.DB.InTenantTx(h.ctx, tid, func(tx pgx.Tx) error {
		return h.s.st.putDocument(h.ctx, tx, tid, inv.ID, "en", big[:documentMaxBytes], h.env.Clock.Now())
	})
	if err != nil {
		t.Fatalf("a document at the cap: %v", err)
	}
	// a stored document is replaced by a re-render of the same invoice, never duplicated
	err = h.env.DB.InTenantTx(h.ctx, tid, func(tx pgx.Tx) error {
		return h.s.st.putDocument(h.ctx, tx, tid, inv.ID, "en", []byte("%PDF-1.4 small"), h.env.Clock.Now())
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := h.documents(tid, inv.ID); n["en"] != len("%PDF-1.4 small") {
		t.Fatalf("stored sizes %v", n)
	}
}

// The layout maps the invoice's snapshot: the seller's legal name, address, BIN, ABN, e-mail and the collection agent's
// line, the buyer's BIN, per-line net values with a carved unit price, VAT withheld at source and the notes.
func TestInvoiceDocumentMapsTheTaxSnapshot(t *testing.T) {
	paid := time.Date(2026, 12, 23, 6, 0, 0, 0, time.UTC)
	inv := Invoice{Number: "OWL-BD-2026-000009", Currency: "BDT", Status: InvoicePaid, PaidAt: &paid, PaymentRef: "TRX123", IssuedAt: paid,
		Kind: KindSubscribe, AmountMinor: 499_000, NetMinor: 433_913, TaxMinor: 65_087, VDSWithheldMinor: 65_087,
		LegalIssuer: Issuer{Name: "Lumetrix · Owletly team", Country: "BD", Timezone: "Asia/Dhaka"},
		Lines: []InvoiceLine{{Description: "Owletly suite: Growth", Quantity: 1, UnitAmountMinor: 499_000, AmountMinor: 499_000, TaxRateBps: 1500,
			NetMinor: 433_913, TaxMinor: 65_087, GrossMinor: 499_000}, {Description: "Extra seats", Quantity: 3, Units: 3, UnitAmountMinor: 100_000,
			AmountMinor: 300_000, TaxRateBps: 1500, NetMinor: 260_870, TaxMinor: 39_130, GrossMinor: 300_000}},
		Tax: InvoiceTax{Status: TaxComputed, Country: "BD", Title: "Tax Invoice", TitleLocal: "কর চালানপত্র", Form: "Mushak-6.3", TaxInvoice: true,
			Code: "VAT5", RateBps: 500, Footer: "Prices include VAT.", VerifiedByAdviser: true,
			Issuer:          TaxParty{Name: "Lumetrix · Owletly team", LegalName: "Lumetrix Pty Ltd", Address: "Level 1, 1 Example St, Sydney", IDLabel: "BIN", ID: "", ABN: "12345678901", Email: "billing@example.test"},
			CollectionAgent: &TaxParty{Name: "Example Collections Ltd", ID: "000000000-0000", Address: "House 1, Dhaka"},
			Buyer:           TaxBuyer{TaxParty: TaxParty{Name: "Dhaka Threads Ltd", Address: "Banani, Dhaka", IDLabel: "BIN", ID: "000123456-0101"}}}}
	d := invoiceDocument(inv, mushak.LangEnglish)
	if d.Title != "Tax Invoice" || d.TitleLocal != "কর চালানপত্র" || d.Form != "Mushak-6.3" || d.Serial != inv.Number || d.Location.String() != "Asia/Dhaka" {
		t.Fatalf("head %+v", d)
	}
	if d.Seller.Name != "Lumetrix Pty Ltd" || d.Seller.Address != "Level 1, 1 Example St, Sydney" || d.Seller.BIN != "" ||
		strings.Join(d.Seller.Extra, "|") != "Lumetrix · Owletly team|ABN 12345678901|billing@example.test|Collected on behalf of the seller by Example Collections Ltd, BIN 000000000-0000 — House 1, Dhaka" {
		t.Fatalf("seller %+v", d.Seller)
	}
	if d.Buyer.Name != "Dhaka Threads Ltd" || d.Buyer.BIN != "000123456-0101" || d.Buyer.Address != "Banani, Dhaka" {
		t.Fatalf("buyer %+v", d.Buyer)
	}
	if len(d.Lines) != 2 || d.Lines[0].ServiceCode != "S099.10" || d.Lines[0].Unit != "service" || d.Lines[0].UnitPriceMinor != 433_913 ||
		d.Lines[0].ValueMinor != 433_913 || d.Lines[0].VATRateBps != 1500 || d.Lines[0].TotalMinor != 499_000 ||
		d.Lines[1].Unit != "unit" || d.Lines[1].Quantity != "3" || d.Lines[1].UnitPriceMinor != 86_957 || d.Lines[1].ValueMinor != 260_870 {
		t.Fatalf("lines %+v", d.Lines)
	}
	if d.NetMinor != 433_913 || d.VATMinor != 65_087 || d.TotalMinor != 499_000 || d.WithheldMinor != 65_087 {
		t.Fatalf("totals %+v", d)
	}
	if strings.Join(d.Notes, "|") != "Prices include VAT.|Paid on 23/12/2026 (TRX123).|VAT deducted at source by the buyer under the VAT and SD Act 2012; the buyer's Mushak-6.6 certificate settles it.|Rate and treatment confirmed by a tax adviser." {
		t.Fatalf("notes %q", d.Notes)
	}
	// the Bangla document carries the Bangla notes; a VAT15 snapshot prints no service code; an unverified rate says so
	inv.Tax.Code, inv.Tax.VerifiedByAdviser = "VAT15", false
	bn := invoiceDocument(inv, mushak.LangBengali)
	if bn.Lines[0].ServiceCode != "" || !strings.Contains(strings.Join(bn.Notes, "|"), "কর উপদেষ্টা কর্তৃক নিশ্চিত নয়") || strings.Contains(strings.Join(bn.Notes, "|"), "confirmed") {
		t.Fatalf("bn %+v", bn.Notes)
	}
	// the unit column speaks the document's language too (a token pack, a counted tier, the service)
	if bn.Lines[0].Unit != "সেবা" || bn.Lines[1].Unit != "একক" || lineUnit(InvoiceLine{Tokens: 1000}, documentCaptions[mushak.LangBengali]) != "প্যাক" ||
		lineUnit(InvoiceLine{Tokens: 1000}, documentCaptions[mushak.LangEnglish]) != "pack" {
		t.Fatalf("bn units %+v", bn.Lines)
	}
	// a legacy invoice (no tax computed) is a plain invoice: amount as value, no adviser line
	legacy := Invoice{Number: "OWL-BD-2025-000001", Currency: "BDT", Status: InvoiceOpen, AmountMinor: 100_000, LegalIssuer: Issuer{Name: "Lumetrix · Owletly team", Country: "BD"},
		Lines: []InvoiceLine{{Description: "Growth", Quantity: 1, UnitAmountMinor: 100_000, AmountMinor: 100_000}}, Tax: InvoiceTax{Status: TaxLegacy}}
	l := invoiceDocument(legacy, mushak.LangEnglish)
	if l.Title != "Invoice" || l.Form != "" || l.NetMinor != 100_000 || l.Lines[0].ValueMinor != 100_000 || l.Lines[0].TotalMinor != 100_000 || len(l.Notes) != 0 {
		t.Fatalf("legacy %+v", l)
	}
	if _, err := renderDocument(inv, mushak.LangBengali); err != nil {
		t.Fatal(err)
	}
}

// jobsJob builds a document job for tests.
func jobsJob(kind string, tid, invoiceID uuid.UUID) jobs.Job {
	return jobs.Job{Kind: kind, TenantID: &tid, Payload: jobs.MustJSON(map[string]any{"invoice_id": invoiceID})}
}

// fmtAmountNumber is the amount as the document prints it (no symbol).
func fmtAmountNumber(minor int64, currency string) string {
	return money.New(minor, currency).FormatNumber()
}
