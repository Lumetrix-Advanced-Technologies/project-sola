package billing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/pdf/mushak"
)

// The Mushak-6.3 document of a Bangladesh invoice (E13; kb/runbooks/tax.md §13, billing.md §3.15). Every
// Owletly-collected invoice on the Bangladesh rail is rendered to the NBR form (platform/pdf/mushak) in both label
// languages by job billing.document, queued in the transaction that issues the invoice, and kept in
// billing.invoice_documents (migration 0077). The document is served under a signed public link (token kind doc, the
// pattern of the pay link: token.go) and, to a signed-in reader, under GET /v1/billing/invoices/{id}/document; a link
// used before the job ran renders the document on the spot, so the download in the issue e-mail never waits: the
// billing.invoice.issued event carries the links (InvoiceEvent.DocumentURL / DocumentURLs) and notify prints them in
// the billing_invoice_issued e-mail. A provider (Stripe) invoice has Stripe's own PDF and no document here; the
// card-contingency subscription of a Bangladeshi workspace is on the international rail and gets none either.
//
// What is printed is the invoice's tax snapshot as issued (tax.go): the rate, the code and whether an adviser verified
// them (verified_by_adviser) stay exactly as the invoice carries them — the document states it (D-1678).

// JobDocument renders the document of one invoice ({"invoice_id": …}).
const JobDocument = "billing.document"

// tokenDoc is the signed-link kind of GET /public/v1/billing/document/{token}.
const tokenDoc = "doc"

// docLinkTTL is how long the document link of an invoice works, from its issue: longer than the five years a VAT
// record is kept (tax.md §12), so an e-mailed link still opens for the whole retention period.
const docLinkTTL = 7 * 365 * 24 * time.Hour

// documentMaxBytes is the storage cap of one rendered document (the table's CHECK). A two-line document is under
// 100 KB with the subset fonts; the renderer's tests keep a 120-line one under 1 MiB.
const documentMaxBytes = 2 << 20

// documentLang is the language parameter of a document request ("" = English).
func documentLang(r *http.Request) (string, error) {
	lang := r.URL.Query().Get("lang")
	if lang == "" {
		return mushak.LangEnglish, nil
	}
	if !mushak.ValidLang(lang) {
		return "", apperr.Invalid("invalid lang", apperr.Field("lang", "invalid", "bn or en"))
	}
	return lang, nil
}

// hasDocument reports whether an invoice gets a Mushak-6.3 / tax-invoice document: an Owletly-collected invoice issued
// under the Bangladesh regime (the country lock makes that the bKash / Nagad rail).
func hasDocument(inv Invoice) bool {
	if inv.Kind == KindProvider || inv.Number == "" {
		return false
	}
	country := inv.Tax.Country
	if country == "" {
		country = inv.LegalIssuer.Country
	}
	return country == countrypack.CodeBD
}

// serviceCode is the NBR service code printed next to a line: the ITES code S099.10 is what the VAT5 decision rests on
// (tax.md §5, D-1049); any other code has no service code on record yet, and the column is left blank rather than
// guessed (an adviser's item; tax.md §13).
func serviceCode(t InvoiceTax) string {
	if t.Code == "VAT5" {
		return "S099.10"
	}
	return ""
}

// documentNotes are the fixed footer lines and the unit column's words in one language.
type documentNotes struct {
	paid, voided, withheld, verified, unverified, collectedBy string
	pack, unit, service                                       string
}

var documentCaptions = map[string]documentNotes{
	mushak.LangEnglish: {
		paid: "Paid on %s%s.", voided: "Voided on %s%s.",
		withheld:    "VAT deducted at source by the buyer under the VAT and SD Act 2012; the buyer's Mushak-6.6 certificate settles it.",
		verified:    "Rate and treatment confirmed by a tax adviser.",
		unverified:  "Rate and treatment not yet confirmed by a tax adviser.",
		collectedBy: "Collected on behalf of the seller by %s, BIN %s",
		pack:        "pack", unit: "unit", service: "service",
	},
	mushak.LangBengali: {
		paid: "%s তারিখে পরিশোধিত%s।", voided: "%s তারিখে বাতিল%s।",
		withheld:    "মূসক ও সম্পূরক শুল্ক আইন ২০১২ অনুযায়ী ক্রেতা উৎসে মূসক কর্তন করেছেন; ক্রেতার মূসক-৬.৬ প্রত্যয়নপত্র তা নিষ্পত্তি করে।",
		verified:    "হার ও প্রযোজ্যতা কর উপদেষ্টা কর্তৃক নিশ্চিত।",
		unverified:  "হার ও প্রযোজ্যতা এখনও কর উপদেষ্টা কর্তৃক নিশ্চিত নয়।",
		collectedBy: "বিক্রেতার পক্ষে আদায়কারী %s, বিআইএন %s",
		pack:        "প্যাক", unit: "একক", service: "সেবা",
	},
}

// invoiceDocument lays an invoice out as the form's document in lang: the seller from the tax snapshot (Lumetrix's legal
// name, registered address, the BIN under the regime's label, the ABN and e-mail as extra lines, the collection agent's
// line when recorded; ADR-0028), the buyer as declared, one row per line with its net value, VAT rate and amount, the
// totals, VAT withheld at source and the footer notes.
func invoiceDocument(inv Invoice, lang string) mushak.Document {
	n := documentCaptions[lang]
	legacy := inv.Tax.Status == TaxLegacy || inv.Tax.Status == ""
	d := mushak.Document{Lang: lang, Title: "Invoice", Serial: inv.Number, IssuedAt: inv.IssuedAt, Location: inv.LegalIssuer.location(),
		Currency: inv.Currency, NetMinor: inv.NetMinor, VATMinor: inv.TaxMinor, TotalMinor: inv.AmountMinor, WithheldMinor: inv.VDSWithheldMinor}
	if legacy {
		d.NetMinor = inv.AmountMinor
	}
	if !legacy && inv.Tax.Title != "" {
		d.Title = inv.Tax.Title
		if inv.Tax.TaxInvoice {
			d.TitleLocal, d.Form = inv.Tax.TitleLocal, inv.Tax.Form
		}
	}
	// seller
	is := inv.Tax.Issuer
	d.Seller = mushak.Party{Name: orStr(is.LegalName, inv.LegalIssuer.Name), Address: orStr(is.Address, inv.LegalIssuer.Address)}
	if is.IDLabel == "BIN" {
		d.Seller.BIN = is.ID
	} else if is.IDLabel == "" {
		d.Seller.BIN = inv.LegalIssuer.registrationID()
	}
	if inv.LegalIssuer.Name != "" && inv.LegalIssuer.Name != d.Seller.Name {
		d.Seller.Extra = append(d.Seller.Extra, inv.LegalIssuer.Name)
	}
	if is.ABN != "" {
		d.Seller.Extra = append(d.Seller.Extra, "ABN "+is.ABN)
	}
	if is.Email != "" {
		d.Seller.Extra = append(d.Seller.Extra, is.Email)
	}
	if a := inv.Tax.CollectionAgent; a != nil && a.Name != "" {
		line := fmt.Sprintf(n.collectedBy, a.Name, orStr(a.ID, "—"))
		if a.Address != "" {
			line += " — " + a.Address
		}
		d.Seller.Extra = append(d.Seller.Extra, line)
	}
	// buyer, as declared on the tax profile at issue
	b := inv.Tax.Buyer
	d.Buyer = mushak.Party{Name: b.Name, Address: b.Address}
	if b.IDLabel == "BIN" || b.IDLabel == "" {
		d.Buyer.BIN = b.ID
	}
	// lines
	code := serviceCode(inv.Tax)
	for _, l := range inv.Lines {
		ln := mushak.Line{Description: l.Description, ServiceCode: code, Unit: lineUnit(l, n), Quantity: strconv.FormatInt(l.Quantity, 10),
			ValueMinor: l.NetMinor, VATRateBps: l.TaxRateBps, VATMinor: l.TaxMinor, TotalMinor: l.GrossMinor}
		if legacy || l.GrossMinor == 0 && l.TaxMinor == 0 {
			ln.ValueMinor, ln.TotalMinor = l.AmountMinor, l.AmountMinor
		}
		// the form's unit price is the value excluding VAT per unit; an inclusive catalogue price is carved
		ln.UnitPriceMinor = l.UnitAmountMinor
		if l.Quantity > 0 && ln.ValueMinor >= 0 {
			ln.UnitPriceMinor = (ln.ValueMinor + l.Quantity/2) / l.Quantity
		}
		d.Lines = append(d.Lines, ln)
	}
	// notes
	loc := d.Location
	if inv.Tax.Footer != "" {
		d.Notes = append(d.Notes, inv.Tax.Footer)
	}
	switch {
	case inv.Status == InvoicePaid && inv.PaidAt != nil:
		ref := ""
		if r := strings.TrimPrefix(inv.PaymentRef, "manual:"); r != "" {
			ref = " (" + r + ")"
		}
		d.Notes = append(d.Notes, fmt.Sprintf(n.paid, inv.PaidAt.In(loc).Format("02/01/2006"), ref))
	case inv.Status == InvoiceVoid && inv.VoidedAt != nil:
		why := ""
		if inv.VoidReason != "" {
			why = ": " + inv.VoidReason
		}
		d.Notes = append(d.Notes, fmt.Sprintf(n.voided, inv.VoidedAt.In(loc).Format("02/01/2006"), why))
	}
	if inv.VDSWithheldMinor > 0 {
		d.Notes = append(d.Notes, n.withheld)
	}
	if !legacy {
		if inv.Tax.VerifiedByAdviser {
			d.Notes = append(d.Notes, n.verified)
		} else {
			d.Notes = append(d.Notes, n.unverified)
		}
	}
	return d
}

// lineUnit is the unit column of a line in the document's language: a token pack, a counted tier (seats, outlets) or
// the service itself.
func lineUnit(l InvoiceLine, n documentNotes) string {
	switch {
	case l.Tokens > 0:
		return n.pack
	case l.Units > 0:
		return n.unit
	default:
		return n.service
	}
}

// documentFile is one rendered document as served.
type documentFile struct {
	Number     string
	Lang       string
	Data       []byte
	RenderedAt time.Time
}

// filename is the download name: "<number>-<lang>.pdf".
func (f documentFile) filename() string { return f.Number + "-" + f.Lang + ".pdf" }

// renderDocument renders inv in lang and refuses a result over the storage cap.
func renderDocument(inv Invoice, lang string) ([]byte, error) {
	b, err := mushak.Render(invoiceDocument(inv, lang))
	if err != nil {
		return nil, fmt.Errorf("billing: render %s %s: %w", inv.Number, lang, err)
	}
	if len(b) > documentMaxBytes {
		return nil, fmt.Errorf("billing: document %s %s is %d bytes, over the %d cap", inv.Number, lang, len(b), documentMaxBytes)
	}
	return b, nil
}

// --- store -----------------------------------------------------------------------------------------------------------

var errNoDocument = apperr.NotFound("invoice document", nil)

func (store) document(ctx context.Context, tx pgx.Tx, tenantID, invoiceID uuid.UUID, lang string) ([]byte, time.Time, error) {
	var data []byte
	var at time.Time
	err := tx.QueryRow(ctx, `SELECT data, rendered_at FROM billing.invoice_documents WHERE tenant_id = $1 AND invoice_id = $2 AND lang = $3`,
		tenantID, invoiceID, lang).Scan(&data, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, time.Time{}, errNoDocument
	}
	return data, at, err
}

// putDocument stores (or replaces) the rendered document; the output is a pure function of the invoice, so two
// renders racing for the same row write the same bytes.
func (store) putDocument(ctx context.Context, tx pgx.Tx, tenantID, invoiceID uuid.UUID, lang string, data []byte, now time.Time) error {
	sum := sha256.Sum256(data)
	_, err := tx.Exec(ctx, `INSERT INTO billing.invoice_documents (tenant_id, invoice_id, lang, size_bytes, sha256, data, rendered_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (tenant_id, invoice_id, lang) DO UPDATE SET size_bytes = excluded.size_bytes, sha256 = excluded.sha256,
		data = excluded.data, rendered_at = excluded.rendered_at`, tenantID, invoiceID, lang, len(data), hex.EncodeToString(sum[:]), data, now)
	return err
}

// --- service -----------------------------------------------------------------------------------------------------------

// invoiceDocument returns the stored document of an invoice in lang, rendering and storing it first when the job has
// not run yet (a link clicked straight from the e-mail). An invoice without a document (another regime, a provider
// invoice) is the same 404 as an unknown one.
func (s *service) invoiceDocument(ctx context.Context, tenantID, invoiceID uuid.UUID, lang string) (documentFile, error) {
	var f documentFile
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		inv, err := s.st.invoice(ctx, tx, tenantID, invoiceID, false)
		if err != nil {
			return err
		}
		if !hasDocument(inv) {
			return errNoDocument
		}
		f = documentFile{Number: inv.Number, Lang: lang}
		f.Data, f.RenderedAt, err = s.st.document(ctx, tx, tenantID, invoiceID, lang)
		if err == nil {
			return nil
		}
		if !errors.Is(err, errNoDocument) {
			return err
		}
		if f.Data, err = renderDocument(inv, lang); err != nil {
			return err
		}
		f.RenderedAt = s.now()
		return s.st.putDocument(ctx, tx, tenantID, invoiceID, lang, f.Data, f.RenderedAt)
	})
	return f, err
}

// documentURL is the invoice's signed public document link in lang ("" when the invoice has no document). Like the pay
// link it is a pure function of its claims, so it is derived on every read and never stored.
func (s *service) documentURL(cfg Settings, inv Invoice, lang string) string {
	if !hasDocument(inv) {
		return ""
	}
	tok := signLink(s.d.Config.LinkSecret, linkClaims{K: tokenDoc, T: inv.TenantID, I: inv.ID, E: inv.IssuedAt.Add(docLinkTTL).Unix()})
	return strings.TrimRight(cfg.PublicAPIBaseURL, "/") + "/public/v1/billing/document/" + tok + "?lang=" + url.QueryEscape(lang)
}

// documentURLs fills the document links of an invoice for API responses (decorate): the English one as document_url and
// one per language as document_urls.
func (s *service) documentURLs(cfg Settings, inv *Invoice) {
	inv.DocumentURL, inv.DocumentURLs = s.documentURL(cfg, *inv, mushak.LangEnglish), nil
	if inv.DocumentURL == "" {
		return
	}
	inv.DocumentURLs = map[string]string{}
	for _, lang := range mushak.Langs {
		inv.DocumentURLs[lang] = s.documentURL(cfg, *inv, lang)
	}
}

// queueDocument queues the document job of a freshly issued invoice inside its transaction (the job exists iff the
// invoice does). Nothing is queued for invoices without a document.
func (t *txn) queueDocument(inv Invoice) error {
	if !hasDocument(inv) {
		return nil
	}
	_, err := t.s.d.Jobs.EnqueueTx(t.ctx, t.tx, jobs.Job{Kind: JobDocument, TenantID: &t.tid, UniqueKey: "billing.document:" + inv.ID.String(),
		Payload: jobs.MustJSON(map[string]any{"invoice_id": inv.ID})})
	return err
}

// runDocumentJob renders an invoice's document in every language so that the stored copy exists before the first
// download (the links were e-mailed with the invoice). A render failure retries (the fonts and the layout are
// deterministic, so a persistent failure is a bug, dead-lettered after the attempts); an invoice that no longer
// qualifies is done.
func (s *service) runDocumentJob(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(fmt.Errorf("billing: document job without a tenant"))
	}
	var p struct {
		InvoiceID uuid.UUID `json:"invoice_id"`
	}
	if err := j.Decode(&p); err != nil || p.InvoiceID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("billing: document job without an invoice: %v", err))
	}
	for _, lang := range mushak.Langs {
		if _, err := s.invoiceDocument(ctx, *j.TenantID, p.InvoiceID, lang); err != nil {
			if errors.Is(err, errNoDocument) {
				return nil
			}
			return err
		}
	}
	return nil
}

// --- HTTP ------------------------------------------------------------------------------------------------------------

// writeDocument sends a PDF as a download. It is a tax record of one workspace: never cached by a shared cache and
// never referred.
func writeDocument(w http.ResponseWriter, f documentFile, inline bool) error {
	disposition := "attachment"
	if inline {
		disposition = "inline"
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"`, disposition, f.filename()))
	w.Header().Set("Content-Length", strconv.Itoa(len(f.Data)))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(f.Data)
	return err
}

// getInvoiceDocument is GET /v1/billing/invoices/{id}/document?lang=bn|en (billing.read: owner, admin, accountant) —
// the signed-in download; the tenant comes from the credential and RLS scopes the read.
func (m *Module) getInvoiceDocument(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	lang, err := documentLang(r)
	if err != nil {
		return err
	}
	f, err := m.svc.invoiceDocument(r.Context(), tid, id, lang)
	if err != nil {
		return err
	}
	return writeDocument(w, f, false)
}

// publicDocument is GET /public/v1/billing/document/{token}?lang=bn|en: the e-mailed download link. The token names the
// tenant and the invoice and is verified before anything is read (token.go); a forged, expired or unknown link is the
// same 404 whatever the reason, and the platform rate-limits the public routes per IP.
func (m *Module) publicDocument(w http.ResponseWriter, r *http.Request) error {
	c, err := parseLink(m.svc.d.Config.LinkSecrets(), chi.URLParam(r, "token"), tokenDoc, m.svc.now())
	if err != nil {
		return err
	}
	lang, err := documentLang(r)
	if err != nil {
		return err
	}
	f, err := m.svc.invoiceDocument(r.Context(), c.T, c.I, lang)
	if err != nil {
		if apperr.IsNotFound(err) {
			return errBadLink
		}
		return err
	}
	return writeDocument(w, f, false)
}
