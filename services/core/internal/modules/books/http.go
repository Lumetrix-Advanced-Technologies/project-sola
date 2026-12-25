package books

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// routes mounts /v1/books. Every route is permissioned (manifest permissions); the tenant comes from the
// credential.
func (m *Module) routes(r chi.Router) {
	read := httpx.Require(PermRead)
	reports := httpx.Require(PermReportsRead)
	settings := httpx.Require(PermSettings)
	journal := httpx.Require(PermJournalPost)
	invoice := httpx.Require(PermInvoiceManage)
	payment := httpx.Require(PermPaymentManage)
	lock := httpx.Require(PermPeriodLock)

	r.With(read).Get("/company", httpx.H(m.getCompany))
	r.With(settings).Patch("/company", httpx.H(m.updateCompanyTax))
	r.With(read).Get("/tax-regime", httpx.H(m.getTaxRegime))

	r.With(read).Get("/accounts", httpx.H(m.listAccounts))
	r.With(settings).Post("/accounts", httpx.H(m.createAccount))
	r.With(read).Get("/accounts/{id}", httpx.H(m.getAccount))
	r.With(settings).Patch("/accounts/{id}", httpx.H(m.updateAccount))
	r.With(settings).Post("/accounts/{id}/archive", httpx.H(m.archiveAccount(true)))
	r.With(settings).Post("/accounts/{id}/restore", httpx.H(m.archiveAccount(false)))

	r.With(read).Get("/journals", httpx.H(m.listJournals))

	r.With(read).Get("/entries", httpx.H(m.listEntries))
	r.With(journal).Post("/entries", httpx.H(m.postEntry))
	r.With(read).Get("/entries/{id}", httpx.H(m.getEntry))
	r.With(journal).Post("/entries/{id}/reverse", httpx.H(m.reverseEntry))
	r.With(read).Get("/posting-rejections", httpx.H(m.listRejections))

	r.With(read).Get("/invoices", httpx.H(m.listInvoices))
	r.With(invoice).Post("/invoices", httpx.H(m.createInvoice))
	r.With(read).Get("/invoices/{id}", httpx.H(m.getInvoice))
	r.With(read).Get("/invoices/{id}/print", httpx.H(m.printInvoice)) // the Mushak-6.3 print of the Bangladesh pack (print.go)
	r.With(invoice).Patch("/invoices/{id}", httpx.H(m.updateInvoice))
	r.With(invoice).Post("/invoices/{id}/post", httpx.H(m.postInvoice))
	r.With(invoice).Post("/invoices/{id}/cancel", httpx.H(m.cancelInvoice))
	r.With(invoice).Post("/invoices/{id}/credit-note", httpx.H(m.creditNote))
	r.With(payment).Post("/invoices/{id}/payments", httpx.H(m.registerPayment))

	r.With(read).Get("/payments", httpx.H(m.listPayments))
	r.With(payment).Post("/payments", httpx.H(m.recordPayment))
	r.With(read).Get("/payments/{id}", httpx.H(m.getPayment))
	r.With(payment).Post("/payments/{id}/allocate", httpx.H(m.allocatePayment))
	r.With(payment).Post("/payments/{id}/refund", httpx.H(m.refundPayment))
	r.With(payment).Post("/payments/{id}/cancel", httpx.H(m.cancelPayment))

	r.With(read).Get("/taxes", httpx.H(m.listTaxes))
	r.With(settings).Post("/taxes", httpx.H(m.createTax))
	r.With(settings).Patch("/taxes/{id}", httpx.H(m.updateTax))

	r.With(read).Get("/fiscal-periods", httpx.H(m.listPeriods))
	r.With(lock).Post("/fiscal-periods/lock", httpx.H(m.lockPeriods))
	r.With(lock).Post("/fiscal-periods/reopen", httpx.H(m.reopenPeriods))

	r.With(read).Get("/fx-rates", httpx.H(m.listFXRates))
	r.With(settings).Post("/fx-rates", httpx.H(m.setFXRate))

	r.With(read).Get("/bank-statements", httpx.H(m.listStatements))
	r.With(payment).Post("/bank-statements", httpx.H(m.importStatement))
	r.With(read).Get("/bank-statements/{id}", httpx.H(m.getStatement))
	r.With(payment).Post("/bank-statements/{id}/auto-match", httpx.H(m.autoMatch))
	r.With(read).Get("/bank-statement-lines/{id}/suggestions", httpx.H(m.suggestions))
	r.With(payment).Post("/bank-statement-lines/{id}/reconcile", httpx.H(m.reconcile))
	r.With(payment).Post("/bank-statement-lines/{id}/unreconcile", httpx.H(m.unreconcile))
	r.With(payment).Post("/bank-statement-lines/{id}/ignore", httpx.H(m.ignoreLine))

	r.With(reports).Get("/reports/summary", httpx.H(m.reportSummary))
	r.With(reports).Get("/reports/trial-balance", httpx.H(m.reportTrialBalance))
	r.With(reports).Get("/reports/profit-and-loss", httpx.H(m.reportPL))
	r.With(reports).Get("/reports/balance-sheet", httpx.H(m.reportBS))
	r.With(reports).Get("/reports/general-ledger", httpx.H(m.reportGL))
	r.With(reports).Get("/reports/aged-receivables", httpx.H(m.reportAged("receivable")))
	r.With(reports).Get("/reports/aged-payables", httpx.H(m.reportAged("payable")))
	r.With(reports).Get("/reports/vat-summary", httpx.H(m.reportVAT))
	r.With(reports).Get("/reports/integrity", httpx.H(m.reportIntegrity))
}

// --- helpers ------------------------------------------------------------------------------------------------------

func queryDate(r *http.Request, name string) (Date, error) {
	v := strings.TrimSpace(r.URL.Query().Get(name))
	if v == "" {
		return Date{}, nil
	}
	d, err := ParseDate(v)
	if err != nil {
		return Date{}, apperr.Invalid("invalid date", apperr.Field(name, "invalid_date", "use YYYY-MM-DD"))
	}
	return d, nil
}

func q(r *http.Request, name string) string { return strings.TrimSpace(r.URL.Query().Get(name)) }

// pageCursor is the keyset position of date-ordered listings.
type pageCursor struct {
	D string    `json:"d"`
	I uuid.UUID `json:"i"`
}

func readPage(r *http.Request) (limit int, after Date, afterID uuid.UUID, err error) {
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return 0, Date{}, uuid.Nil, err
	}
	var c pageCursor
	ok, err := httpx.DecodeCursor(cursor, &c)
	if err != nil {
		return 0, Date{}, uuid.Nil, err
	}
	if ok {
		if after, err = ParseDate(c.D); err != nil {
			return 0, Date{}, uuid.Nil, apperr.BadRequest("invalid_cursor", "cursor is malformed")
		}
		afterID = c.I
	}
	return limit, after, afterID, nil
}

type ctxIDs struct {
	tid uuid.UUID
	id  uuid.UUID
}

func ids2(r *http.Request) (ctxIDs, error) {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return ctxIDs{}, err
	}
	id, err := httpx.URLParamUUID(r, "id")
	return ctxIDs{tid, id}, err
}

func decodeOptional(r *http.Request, dst any) error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	return httpx.Decode(r, dst)
}

// --- company, accounts, journals ---------------------------------------------------------------------------------

func (m *Module) getCompany(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	c, err := m.svc.GetCompany(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

// updateCompanyTax: PATCH /company {legal_name, tax_id, tax_status, address} — the tax registration of the books
// company (status validated against the country's regime).
func (m *Module) updateCompanyTax(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var p CompanyTaxPatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	c, err := m.svc.UpdateCompanyTax(r.Context(), tid, p)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

// getTaxRegime: GET /tax-regime — the workspace's country-locked tax regime, registration and code states.
func (m *Module) getTaxRegime(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.TaxRegime(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) listAccounts(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	archived, err := httpx.QueryBool(r, "archived", false)
	if err != nil {
		return err
	}
	list, err := m.svc.ListAccounts(r.Context(), tid, q(r, "type"), q(r, "q"), archived)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[AccountView]{Data: list})
}

func (m *Module) createAccount(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in AccountInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	a, err := m.svc.CreateAccount(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, a)
}

func (m *Module) getAccount(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	a, err := m.svc.GetAccount(r.Context(), x.tid, x.id)
	if err != nil {
		return err
	}
	return httpx.OK(w, a)
}

func (m *Module) updateAccount(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	var p AccountPatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	a, err := m.svc.UpdateAccount(r.Context(), x.tid, x.id, p)
	if err != nil {
		return err
	}
	return httpx.OK(w, a)
}

func (m *Module) archiveAccount(archive bool) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		x, err := ids2(r)
		if err != nil {
			return err
		}
		a, err := m.svc.ArchiveAccount(r.Context(), x.tid, x.id, archive)
		if err != nil {
			return err
		}
		return httpx.OK(w, a)
	}
}

func (m *Module) listJournals(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	list, err := m.svc.ListJournals(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[Journal]{Data: list})
}

// --- entries ---------------------------------------------------------------------------------------------------------

func (m *Module) listEntries(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, after, afterID, err := readPage(r)
	if err != nil {
		return err
	}
	f := EntryFilter{JournalCode: strings.ToUpper(q(r, "journal")), SourceModule: q(r, "source_module"), SourceType: q(r, "source_type"),
		State: q(r, "state"), Q: q(r, "q"), AfterDate: after, AfterID: afterID, Limit: limit + 1}
	if f.AccountID, err = httpx.QueryUUID(r, "account_id"); err != nil {
		return err
	}
	if f.SourceID, err = httpx.QueryUUID(r, "source_id"); err != nil {
		return err
	}
	if f.From, err = queryDate(r, "from"); err != nil {
		return err
	}
	if f.To, err = queryDate(r, "to"); err != nil {
		return err
	}
	list, err := m.svc.ListEntries(r.Context(), tid, f)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(list, limit, func(e Entry) any { return pageCursor{e.Date.String(), e.ID} }))
}

func (m *Module) getEntry(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	e, err := m.svc.GetEntry(r.Context(), x.tid, x.id)
	if err != nil {
		return err
	}
	return httpx.OK(w, e)
}

func (m *Module) postEntry(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in ManualEntryInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	e, err := m.svc.PostManual(r.Context(), tid, in, strings.TrimSpace(r.Header.Get("Idempotency-Key")))
	if err != nil {
		return err
	}
	return httpx.Created(w, e)
}

func (m *Module) reverseEntry(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	var in ReverseInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	e, err := m.svc.Reverse(r.Context(), x.tid, x.id, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, e)
}

func (m *Module) listRejections(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	list, err := m.svc.ListRejections(r.Context(), tid, limit)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[Rejection]{Data: list})
}

// --- invoices --------------------------------------------------------------------------------------------------------

func (m *Module) listInvoices(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, after, afterID, err := readPage(r)
	if err != nil {
		return err
	}
	f := InvoiceFilter{Kind: q(r, "kind"), State: q(r, "state"), Q: q(r, "q"), AfterDate: after, AfterID: afterID, Limit: limit + 1}
	if f.Kind != "" && !ValidKind(f.Kind) {
		return apperr.Invalid("invalid filter", apperr.Field("kind", "invalid", "out_invoice, out_refund, in_invoice or in_refund"))
	}
	if f.Open, err = httpx.QueryBool(r, "open", false); err != nil {
		return err
	}
	if f.ContactID, err = httpx.QueryUUID(r, "contact_id"); err != nil {
		return err
	}
	if f.OrderID, err = httpx.QueryUUID(r, "order_id"); err != nil {
		return err
	}
	if f.From, err = queryDate(r, "from"); err != nil {
		return err
	}
	if f.To, err = queryDate(r, "to"); err != nil {
		return err
	}
	list, err := m.svc.ListInvoices(r.Context(), tid, f)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(list, limit, func(v Invoice) any { return pageCursor{v.IssueDate.String(), v.ID} }))
}

func (m *Module) createInvoice(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in InvoiceInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.CreateInvoice(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, v)
}

func (m *Module) getInvoice(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	v, err := m.svc.GetInvoice(r.Context(), x.tid, x.id)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) updateInvoice(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	var in InvoiceInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.UpdateDraft(r.Context(), x.tid, x.id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) postInvoice(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	v, err := m.svc.PostInvoice(r.Context(), x.tid, x.id)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

type reasonBody struct {
	Reason string `json:"reason"`
}

func (m *Module) cancelInvoice(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	var in reasonBody
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	v, err := m.svc.CancelInvoice(r.Context(), x.tid, x.id, in.Reason)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) creditNote(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	var in reasonBody
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	v, err := m.svc.CreditNote(r.Context(), x.tid, x.id, in.Reason)
	if err != nil {
		return err
	}
	return httpx.Created(w, v)
}

func (m *Module) registerPayment(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	var in PaymentInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	in.InvoiceID = &x.id
	if in.Direction == "" {
		v, err := m.svc.GetInvoice(r.Context(), x.tid, x.id)
		if err != nil {
			return err
		}
		if v.Kind == KindInInvoice || v.Kind == KindOutRefund {
			in.Direction = DirOutbound
		}
	}
	p, err := m.svc.RecordPayment(r.Context(), x.tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, p)
}

// --- payments --------------------------------------------------------------------------------------------------------

func (m *Module) listPayments(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, after, afterID, err := readPage(r)
	if err != nil {
		return err
	}
	f := PaymentFilter{Method: NormalizeMethod(q(r, "method")), Direction: q(r, "direction"), Q: q(r, "q"), AfterDate: after,
		AfterID: afterID, Limit: limit + 1}
	if q(r, "method") != "" && f.Method == "" {
		return apperr.Invalid("invalid filter", apperr.Field("method", "invalid", "cash, bank, bkash, nagad, cod_courier or card"))
	}
	if f.ContactID, err = httpx.QueryUUID(r, "contact_id"); err != nil {
		return err
	}
	if f.OrderID, err = httpx.QueryUUID(r, "order_id"); err != nil {
		return err
	}
	if f.From, err = queryDate(r, "from"); err != nil {
		return err
	}
	if f.To, err = queryDate(r, "to"); err != nil {
		return err
	}
	list, err := m.svc.ListPayments(r.Context(), tid, f)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(list, limit, func(p Payment) any { return pageCursor{p.Date.String(), p.ID} }))
}

func (m *Module) recordPayment(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in PaymentInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	p, err := m.svc.RecordPayment(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, p)
}

func (m *Module) getPayment(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	p, err := m.svc.GetPayment(r.Context(), x.tid, x.id)
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
}

func (m *Module) allocatePayment(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	var in struct {
		InvoiceID   uuid.UUID `json:"invoice_id"`
		AmountMinor int64     `json:"amount_minor"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.InvoiceID == uuid.Nil {
		return apperr.Invalid("invalid allocation", apperr.Field("invoice_id", "required", "invoice_id is required"))
	}
	if in.AmountMinor < 0 {
		return apperr.Invalid("invalid allocation", apperr.Field("amount_minor", "negative", "omit or 0 = as much as possible"))
	}
	p, err := m.svc.Allocate(r.Context(), x.tid, x.id, in.InvoiceID, in.AmountMinor)
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
}

func (m *Module) refundPayment(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	var in struct {
		AmountMinor int64  `json:"amount_minor"`
		Ref         string `json:"ref"`
		Reason      string `json:"reason"`
		Date        Date   `json:"date"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	if in.AmountMinor < 0 {
		return apperr.Invalid("invalid refund", apperr.Field("amount_minor", "negative", "omit or 0 = everything refundable"))
	}
	p, err := m.svc.RefundPayment(r.Context(), x.tid, x.id, in.AmountMinor, in.Ref, in.Reason, in.Date)
	if err != nil {
		return err
	}
	return httpx.Created(w, p)
}

func (m *Module) cancelPayment(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	var in reasonBody
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	p, err := m.svc.CancelPayment(r.Context(), x.tid, x.id, in.Reason)
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
}

// --- taxes, periods, fx ------------------------------------------------------------------------------------------------

func (m *Module) listTaxes(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	archived, err := httpx.QueryBool(r, "archived", false)
	if err != nil {
		return err
	}
	list, err := m.svc.ListTaxes(r.Context(), tid, archived)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[Tax]{Data: list})
}

func (m *Module) createTax(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in TaxInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	t, err := m.svc.CreateTax(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, t)
}

func (m *Module) updateTax(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	var p TaxPatch
	if err := httpx.Decode(r, &p); err != nil {
		return err
	}
	t, err := m.svc.UpdateTax(r.Context(), x.tid, x.id, p)
	if err != nil {
		return err
	}
	return httpx.OK(w, t)
}

func (m *Module) listPeriods(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var fy *int
	if v := q(r, "fiscal_year"); v != "" {
		n, err := httpx.QueryInt(r, "fiscal_year", 0)
		if err != nil {
			return err
		}
		if n < 1900 || n > 9999 {
			return apperr.Invalid("invalid filter", apperr.Field("fiscal_year", "out_of_range", "a start year such as 2026"))
		}
		fy = &n
	}
	list, err := m.svc.Periods(r.Context(), tid, fy)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[FiscalPeriod]{Data: list})
}

func (m *Module) lockPeriods(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in struct {
		ThroughDate Date `json:"through_date"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	res, err := m.svc.LockPeriod(r.Context(), tid, uuid.Nil, in.ThroughDate)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) reopenPeriods(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in struct {
		FromDate Date   `json:"from_date"`
		Reason   string `json:"reason"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	res, err := m.svc.ReopenPeriod(r.Context(), tid, uuid.Nil, in.FromDate, in.Reason)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func (m *Module) listFXRates(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, err := httpx.QueryInt(r, "limit", 100)
	if err != nil {
		return err
	}
	list, err := m.svc.ListFXRates(r.Context(), tid, q(r, "currency"), limit)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[FXRate]{Data: list})
}

func (m *Module) setFXRate(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in FXRateInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	f, err := m.svc.SetFXRate(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, f)
}

// --- bank statements ---------------------------------------------------------------------------------------------------

func (m *Module) listStatements(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	list, err := m.svc.ListStatements(r.Context(), tid, q(r, "account_code"), limit)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[Statement]{Data: list})
}

func (m *Module) importStatement(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in StatementImport
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	res, err := m.svc.ImportStatement(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, res)
}

func (m *Module) getStatement(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	st, err := m.svc.GetStatement(r.Context(), x.tid, x.id)
	if err != nil {
		return err
	}
	return httpx.OK(w, st)
}

func (m *Module) autoMatch(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	run, err := m.svc.AutoMatch(r.Context(), x.tid, x.id)
	if err != nil {
		return err
	}
	return httpx.OK(w, run)
}

func (m *Module) suggestions(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	list, err := m.svc.Suggestions(r.Context(), x.tid, x.id)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[MatchCandidate]{Data: list})
}

func (m *Module) reconcile(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	var in ReconcileInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	l, err := m.svc.Reconcile(r.Context(), x.tid, x.id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, l)
}

func (m *Module) unreconcile(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	var in reasonBody
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	l, err := m.svc.Unreconcile(r.Context(), x.tid, x.id, in.Reason)
	if err != nil {
		return err
	}
	return httpx.OK(w, l)
}

func (m *Module) ignoreLine(w http.ResponseWriter, r *http.Request) error {
	x, err := ids2(r)
	if err != nil {
		return err
	}
	l, err := m.svc.IgnoreLine(r.Context(), x.tid, x.id)
	if err != nil {
		return err
	}
	return httpx.OK(w, l)
}

// --- reports ---------------------------------------------------------------------------------------------------------

func rangeParams(r *http.Request) (uuid.UUID, Date, Date, error) {
	var company uuid.UUID
	if id, err := httpx.QueryUUID(r, "company_id"); err != nil {
		return company, Date{}, Date{}, err
	} else if id != nil {
		company = *id
	}
	from, err := queryDate(r, "from")
	if err != nil {
		return company, from, Date{}, err
	}
	to, err := queryDate(r, "to")
	return company, from, to, err
}

func (m *Module) reportSummary(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	if err := httpx.BranchScopeFrom(r.Context()).RequireUnscoped("the summary"); err != nil { // B2: no branch form
		return err
	}
	s, err := m.svc.Summary(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, s)
}

func (m *Module) reportTrialBalance(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	if err := httpx.BranchScopeFrom(r.Context()).RequireUnscoped("the trial balance"); err != nil { // B2: no branch form
		return err
	}
	company, from, to, err := rangeParams(r)
	if err != nil {
		return err
	}
	zero, err := httpx.QueryBool(r, "include_zero", false)
	if err != nil {
		return err
	}
	tb, err := m.svc.TrialBalance(r.Context(), tid, company, from, to, zero)
	if err != nil {
		return err
	}
	return httpx.OK(w, tb)
}

func (m *Module) reportPL(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	company, from, to, err := rangeParams(r)
	if err != nil {
		return err
	}
	branch, err := httpx.QueryUUID(r, "branch_id")
	if err != nil {
		return err
	}
	pl, err := m.svc.ProfitAndLoss(r.Context(), tid, company, from, to, branch)
	if err != nil {
		return err
	}
	return httpx.OK(w, pl)
}

func (m *Module) reportBS(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	if err := httpx.BranchScopeFrom(r.Context()).RequireUnscoped("the balance sheet"); err != nil { // B2: no branch form
		return err
	}
	company, _, _, err := rangeParams(r)
	if err != nil {
		return err
	}
	asOf, err := queryDate(r, "as_of")
	if err != nil {
		return err
	}
	if asOf.IsZero() {
		if asOf, err = queryDate(r, "to"); err != nil {
			return err
		}
	}
	bs, err := m.svc.BalanceSheet(r.Context(), tid, company, asOf)
	if err != nil {
		return err
	}
	return httpx.OK(w, bs)
}

func (m *Module) reportGL(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	if err := httpx.BranchScopeFrom(r.Context()).RequireUnscoped("the general ledger"); err != nil { // B2: no branch form
		return err
	}
	_, from, to, err := rangeParams(r)
	if err != nil {
		return err
	}
	acc, err := httpx.QueryUUID(r, "account_id")
	if err != nil {
		return err
	}
	code := q(r, "account_code")
	if acc == nil && code == "" {
		return apperr.Invalid("invalid report", apperr.Field("account_code", "required", "account_id or account_code is required"))
	}
	limit, err := httpx.QueryInt(r, "limit", 2000)
	if err != nil {
		return err
	}
	gl, err := m.svc.GeneralLedger(r.Context(), tid, acc, code, from, to, limit)
	if err != nil {
		return err
	}
	return httpx.OK(w, gl)
}

func (m *Module) reportAged(kind string) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		tid, err := httpx.TenantID(r.Context())
		if err != nil {
			return err
		}
		if err := httpx.BranchScopeFrom(r.Context()).RequireUnscoped("the aged " + kind + "s report"); err != nil { // B2
			return err
		}
		asOf, err := queryDate(r, "as_of")
		if err != nil {
			return err
		}
		rep, err := m.svc.Aged(r.Context(), tid, kind, asOf)
		if err != nil {
			return err
		}
		return httpx.OK(w, rep)
	}
}

func (m *Module) reportVAT(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	if err := httpx.BranchScopeFrom(r.Context()).RequireUnscoped("the VAT summary"); err != nil { // B2: no branch form
		return err
	}
	_, from, to, err := rangeParams(r)
	if err != nil {
		return err
	}
	v, err := m.svc.VAT(r.Context(), tid, from, to)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) reportIntegrity(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	if err := httpx.BranchScopeFrom(r.Context()).RequireUnscoped("the integrity report"); err != nil { // B2: no branch form
		return err
	}
	_, from, to, err := rangeParams(r)
	if err != nil {
		return err
	}
	rep, err := m.svc.VerifyIntegrity(r.Context(), tid, from, to)
	if err != nil {
		return err
	}
	return httpx.OK(w, rep)
}
