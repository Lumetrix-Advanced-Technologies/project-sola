package books

import (
	"context"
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

// afterOf is the date and id a page cursor holds (zero on the first page).
func afterOf(c *pageCursor) (Date, uuid.UUID, error) {
	if c == nil {
		return Date{}, uuid.Nil, nil
	}
	d, err := ParseDate(c.D)
	if err != nil {
		return Date{}, uuid.Nil, apperr.BadRequest("invalid_cursor", "cursor is malformed")
	}
	return d, c.I, nil
}

// --- company, accounts, journals ---------------------------------------------------------------------------------

func (m *Module) getCompany(w http.ResponseWriter, r *http.Request) error {
	return httpx.Call(w, r, m.svc.GetCompany)
}

// updateCompanyTax: PATCH /company {legal_name, tax_id, tax_status, address} — the tax registration of the books
// company (status validated against the country's regime).
func (m *Module) updateCompanyTax(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusOK, m.svc.UpdateCompanyTax)
}

// getTaxRegime: GET /tax-regime — the workspace's country-locked tax regime, registration and code states.
func (m *Module) getTaxRegime(w http.ResponseWriter, r *http.Request) error {
	return httpx.Call(w, r, m.svc.TaxRegime)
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
	return httpx.Reply(w, httpx.Page[AccountView]{Data: list}, err)
}

func (m *Module) createAccount(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreateAccount)
}

func (m *Module) getAccount(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetAccount)
}

func (m *Module) updateAccount(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdateAccount)
}

func (m *Module) archiveAccount(archive bool) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		return httpx.CallID(w, r, func(ctx context.Context, tid, id uuid.UUID) (Account, error) {
			return m.svc.ArchiveAccount(ctx, tid, id, archive)
		})
	}
}

func (m *Module) listJournals(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	list, err := m.svc.ListJournals(r.Context(), tid)
	return httpx.Reply(w, httpx.Page[Journal]{Data: list}, err)
}

// --- entries ---------------------------------------------------------------------------------------------------------

func (m *Module) listEntries(w http.ResponseWriter, r *http.Request) error {
	return httpx.ListPage(w, r, func(ctx context.Context, tid uuid.UUID, after *pageCursor, n int) ([]Entry, error) {
		at, atID, err := afterOf(after)
		if err != nil {
			return nil, err
		}
		f := EntryFilter{JournalCode: strings.ToUpper(q(r, "journal")), SourceModule: q(r, "source_module"), SourceType: q(r, "source_type"),
			State: q(r, "state"), Q: q(r, "q"), AfterDate: at, AfterID: atID, Limit: n}
		if f.AccountID, err = httpx.QueryUUID(r, "account_id"); err != nil {
			return nil, err
		}
		if f.SourceID, err = httpx.QueryUUID(r, "source_id"); err != nil {
			return nil, err
		}
		if f.From, err = queryDate(r, "from"); err != nil {
			return nil, err
		}
		if f.To, err = queryDate(r, "to"); err != nil {
			return nil, err
		}
		return m.svc.ListEntries(ctx, tid, f)
	}, func(e Entry) pageCursor { return pageCursor{e.Date.String(), e.ID} })
}

func (m *Module) getEntry(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetEntry)
}

func (m *Module) postEntry(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, func(ctx context.Context, tid uuid.UUID, in ManualEntryInput) (Entry, error) {
		return m.svc.PostManual(ctx, tid, in, strings.TrimSpace(r.Header.Get("Idempotency-Key")))
	})
}

func (m *Module) reverseEntry(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in ReverseInput
	if err := httpx.DecodeOptional(r, &in); err != nil {
		return err
	}
	e, err := m.svc.Reverse(r.Context(), tid, id, in)
	return httpx.ReplyStatus(w, http.StatusCreated, e, err)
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
	return httpx.Reply(w, httpx.Page[Rejection]{Data: list}, err)
}

// --- invoices --------------------------------------------------------------------------------------------------------

func (m *Module) listInvoices(w http.ResponseWriter, r *http.Request) error {
	return httpx.ListPage(w, r, func(ctx context.Context, tid uuid.UUID, after *pageCursor, n int) ([]Invoice, error) {
		at, atID, err := afterOf(after)
		if err != nil {
			return nil, err
		}
		f := InvoiceFilter{Kind: q(r, "kind"), State: q(r, "state"), Q: q(r, "q"), AfterDate: at, AfterID: atID, Limit: n}
		if f.Kind != "" && !ValidKind(f.Kind) {
			return nil, apperr.Invalid("invalid filter", apperr.Field("kind", "invalid", "out_invoice, out_refund, in_invoice or in_refund"))
		}
		if f.Open, err = httpx.QueryBool(r, "open", false); err != nil {
			return nil, err
		}
		if f.ContactID, err = httpx.QueryUUID(r, "contact_id"); err != nil {
			return nil, err
		}
		if f.OrderID, err = httpx.QueryUUID(r, "order_id"); err != nil {
			return nil, err
		}
		if f.From, err = queryDate(r, "from"); err != nil {
			return nil, err
		}
		if f.To, err = queryDate(r, "to"); err != nil {
			return nil, err
		}
		return m.svc.ListInvoices(ctx, tid, f)
	}, func(v Invoice) pageCursor { return pageCursor{v.IssueDate.String(), v.ID} })
}

func (m *Module) createInvoice(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreateInvoice)
}

func (m *Module) getInvoice(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetInvoice)
}

func (m *Module) updateInvoice(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdateDraft)
}

func (m *Module) postInvoice(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.PostInvoice)
}

type reasonBody struct {
	Reason string `json:"reason"`
}

// withReason answers status with fn(ctx, tenant, id, reason): the actions that take an optional {"reason"} body.
func withReason[T any](w http.ResponseWriter, r *http.Request, status int, fn func(ctx context.Context, tid, id uuid.UUID, reason string) (T, error)) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in reasonBody
	if err := httpx.DecodeOptional(r, &in); err != nil {
		return err
	}
	v, err := fn(r.Context(), tid, id, in.Reason)
	return httpx.ReplyStatus(w, status, v, err)
}

func (m *Module) cancelInvoice(w http.ResponseWriter, r *http.Request) error {
	return withReason(w, r, http.StatusOK, m.svc.CancelInvoice)
}

func (m *Module) creditNote(w http.ResponseWriter, r *http.Request) error {
	return withReason(w, r, http.StatusCreated, m.svc.CreditNote)
}

func (m *Module) registerPayment(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusCreated, func(ctx context.Context, tid, id uuid.UUID, in PaymentInput) (Payment, error) {
		in.InvoiceID = &id
		if in.Direction == "" {
			v, err := m.svc.GetInvoice(ctx, tid, id)
			if err != nil {
				return Payment{}, err
			}
			if v.Kind == KindInInvoice || v.Kind == KindOutRefund {
				in.Direction = DirOutbound
			}
		}
		return m.svc.RecordPayment(ctx, tid, in)
	})
}

// --- payments --------------------------------------------------------------------------------------------------------

func (m *Module) listPayments(w http.ResponseWriter, r *http.Request) error {
	return httpx.ListPage(w, r, func(ctx context.Context, tid uuid.UUID, after *pageCursor, n int) ([]Payment, error) {
		at, atID, err := afterOf(after)
		if err != nil {
			return nil, err
		}
		f := PaymentFilter{Method: NormalizeMethod(q(r, "method")), Direction: q(r, "direction"), Q: q(r, "q"), AfterDate: at,
			AfterID: atID, Limit: n}
		if q(r, "method") != "" && f.Method == "" {
			return nil, apperr.Invalid("invalid filter", apperr.Field("method", "invalid", "cash, bank, bkash, nagad, cod_courier or card"))
		}
		if f.ContactID, err = httpx.QueryUUID(r, "contact_id"); err != nil {
			return nil, err
		}
		if f.OrderID, err = httpx.QueryUUID(r, "order_id"); err != nil {
			return nil, err
		}
		if f.From, err = queryDate(r, "from"); err != nil {
			return nil, err
		}
		if f.To, err = queryDate(r, "to"); err != nil {
			return nil, err
		}
		return m.svc.ListPayments(ctx, tid, f)
	}, func(p Payment) pageCursor { return pageCursor{p.Date.String(), p.ID} })
}

func (m *Module) recordPayment(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.RecordPayment)
}

func (m *Module) getPayment(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetPayment)
}

func (m *Module) allocatePayment(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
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
	p, err := m.svc.Allocate(r.Context(), tid, id, in.InvoiceID, in.AmountMinor)
	return httpx.Reply(w, p, err)
}

func (m *Module) refundPayment(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in struct {
		AmountMinor int64  `json:"amount_minor"`
		Ref         string `json:"ref"`
		Reason      string `json:"reason"`
		Date        Date   `json:"date"`
	}
	if err := httpx.DecodeOptional(r, &in); err != nil {
		return err
	}
	if in.AmountMinor < 0 {
		return apperr.Invalid("invalid refund", apperr.Field("amount_minor", "negative", "omit or 0 = everything refundable"))
	}
	p, err := m.svc.RefundPayment(r.Context(), tid, id, in.AmountMinor, in.Ref, in.Reason, in.Date)
	return httpx.ReplyStatus(w, http.StatusCreated, p, err)
}

func (m *Module) cancelPayment(w http.ResponseWriter, r *http.Request) error {
	return withReason(w, r, http.StatusOK, m.svc.CancelPayment)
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
	return httpx.Reply(w, httpx.Page[Tax]{Data: list}, err)
}

func (m *Module) createTax(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreateTax)
}

func (m *Module) updateTax(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdateTax)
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
	return httpx.Reply(w, httpx.Page[FiscalPeriod]{Data: list}, err)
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
	return httpx.Reply(w, res, err)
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
	return httpx.Reply(w, res, err)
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
	return httpx.Reply(w, httpx.Page[FXRate]{Data: list}, err)
}

func (m *Module) setFXRate(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.SetFXRate)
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
	return httpx.Reply(w, httpx.Page[Statement]{Data: list}, err)
}

func (m *Module) importStatement(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.ImportStatement)
}

func (m *Module) getStatement(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetStatement)
}

func (m *Module) autoMatch(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.AutoMatch)
}

func (m *Module) suggestions(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	list, err := m.svc.Suggestions(r.Context(), tid, id)
	return httpx.Reply(w, httpx.Page[MatchCandidate]{Data: list}, err)
}

func (m *Module) reconcile(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.Reconcile)
}

func (m *Module) unreconcile(w http.ResponseWriter, r *http.Request) error {
	return withReason(w, r, http.StatusOK, m.svc.Unreconcile)
}

func (m *Module) ignoreLine(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.IgnoreLine)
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

// reportTenant reads the caller's tenant and refuses a branch-scoped caller: what is named has no branch form (B2).
func reportTenant(r *http.Request, what string) (uuid.UUID, error) {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return uuid.Nil, err
	}
	return tid, httpx.BranchScopeFrom(r.Context()).RequireUnscoped(what)
}

func (m *Module) reportSummary(w http.ResponseWriter, r *http.Request) error {
	tid, err := reportTenant(r, "the summary")
	if err != nil {
		return err
	}
	s, err := m.svc.Summary(r.Context(), tid)
	return httpx.Reply(w, s, err)
}

func (m *Module) reportTrialBalance(w http.ResponseWriter, r *http.Request) error {
	tid, err := reportTenant(r, "the trial balance")
	if err != nil {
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
	return httpx.Reply(w, tb, err)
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
	return httpx.Reply(w, pl, err)
}

func (m *Module) reportBS(w http.ResponseWriter, r *http.Request) error {
	tid, err := reportTenant(r, "the balance sheet")
	if err != nil {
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
	return httpx.Reply(w, bs, err)
}

func (m *Module) reportGL(w http.ResponseWriter, r *http.Request) error {
	tid, err := reportTenant(r, "the general ledger")
	if err != nil {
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
	return httpx.Reply(w, gl, err)
}

func (m *Module) reportAged(kind string) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		tid, err := reportTenant(r, "the aged "+kind+"s report")
		if err != nil {
			return err
		}
		asOf, err := queryDate(r, "as_of")
		if err != nil {
			return err
		}
		rep, err := m.svc.Aged(r.Context(), tid, kind, asOf)
		return httpx.Reply(w, rep, err)
	}
}

func (m *Module) reportVAT(w http.ResponseWriter, r *http.Request) error {
	tid, err := reportTenant(r, "the VAT summary")
	if err != nil {
		return err
	}
	_, from, to, err := rangeParams(r)
	if err != nil {
		return err
	}
	v, err := m.svc.VAT(r.Context(), tid, from, to)
	return httpx.Reply(w, v, err)
}

func (m *Module) reportIntegrity(w http.ResponseWriter, r *http.Request) error {
	tid, err := reportTenant(r, "the integrity report")
	if err != nil {
		return err
	}
	_, from, to, err := rangeParams(r)
	if err != nil {
		return err
	}
	rep, err := m.svc.VerifyIntegrity(r.Context(), tid, from, to)
	return httpx.Reply(w, rep, err)
}
