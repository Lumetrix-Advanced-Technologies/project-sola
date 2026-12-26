package books

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// --- company & provisioning -----------------------------------------------------------------------------------

// CompanyView is GET /company: the books company with its fiscal year and the effective lock.
type CompanyView struct {
	Company
	FiscalYear      int    `json:"fiscal_year"`
	FiscalYearLabel string `json:"fiscal_year_label"`
	FiscalYearStart Date   `json:"fiscal_year_start"`
	FiscalYearEnd   Date   `json:"fiscal_year_end"`
	SoftLockDate    Date   `json:"soft_lock_date"`
	Accounts        int    `json:"accounts"`
	Entries         int    `json:"entries"`
}

// GetCompany returns the default company (provisioning it on first use).
func (s *service) GetCompany(ctx context.Context, tid uuid.UUID) (CompanyView, error) {
	var out CompanyView
	st, err := s.settings(ctx, tid)
	if err != nil {
		return out, err
	}
	err = s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		out.Company = c
		out.FiscalYear = FiscalYear(s.today(), c.FiscalYearStartMonth)
		out.FiscalYearLabel = FiscalYearLabel(out.FiscalYear, c.FiscalYearStartMonth)
		out.FiscalYearStart, out.FiscalYearEnd = FiscalYearRange(out.FiscalYear, c.FiscalYearStartMonth)
		if st.LockDate != "" {
			out.SoftLockDate, _ = ParseDate(st.LockDate)
		}
		return tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM books.accounts WHERE company_id = $1),
			(SELECT count(*) FROM books.journal_entries WHERE company_id = $1)`, c.ID).Scan(&out.Accounts, &out.Entries)
	})
	return out, err
}

// Provision creates the default books company (when missing) and adds every missing country-pack account, tax
// and journal plus the current fiscal year's periods. Never changes existing rows (action
// books.provision_chart_of_accounts; idempotent).
func (s *service) Provision(ctx context.Context, tid uuid.UUID, name string) (ProvisionResult, error) {
	return s.provisionBooks(ctx, tid, name, false)
}

// provisionBooks is Provision. quiet leaves out the audit row of a run that changed nothing: the seeder's second pass
// added one every time (BUG-1537), while the action audits every run it is asked for.
func (s *service) provisionBooks(ctx context.Context, tid uuid.UUID, name string, quiet bool) (ProvisionResult, error) {
	var res ProvisionResult
	st, err := s.settings(ctx, tid)
	if err != nil {
		return res, err
	}
	name = strings.TrimSpace(name)
	created, renamed := false, false
	err = s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := defaultCompany(ctx, tx)
		switch {
		case err == nil:
			if name != "" && name != c.Name {
				if _, err := tx.Exec(ctx, `UPDATE books.companies SET name = $2, updated_at = $3 WHERE id = $1`, c.ID, truncate(name, 200), s.now()); err != nil {
					return err
				}
				renamed = true
			}
		case isNoRows(err):
			if c, err = s.provision(ctx, tx, tid, uuid.Nil, orDefault(name, "Main company"), st); err != nil {
				return err
			}
			created = true
		default:
			return err
		}
		if res, err = s.provisionChart(ctx, tx, tid, c); err != nil {
			return err
		}
		if created { // provision() already loaded the pack: report what the new company received
			if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM books.accounts WHERE company_id = $1),
				(SELECT count(*) FROM books.taxes WHERE company_id = $1), (SELECT count(*) FROM books.journals WHERE company_id = $1)`,
				c.ID).Scan(&res.Accounts, &res.Taxes, &res.Journals); err != nil {
				return err
			}
		}
		if err := ensurePeriods(ctx, tx, tid, c, FiscalYear(s.today(), c.FiscalYearStartMonth), s.now()); err != nil {
			return err
		}
		if quiet && !created && !renamed && res.Accounts+res.Taxes+res.Journals == 0 {
			return nil
		}
		return s.audit(ctx, tx, "books.chart.provisioned", "books.company", c.ID.String(), nil, res)
	})
	return res, err
}

// --- accounts & journals ------------------------------------------------------------------------------------------

// AccountView is an account with its balance (base currency, natural sign) for the chart-of-accounts screen.
type AccountView struct {
	Account
	BalanceMinor int64 `json:"balance_minor"`
}

// ListAccounts lists the chart of accounts (with balances to today).
func (s *service) ListAccounts(ctx context.Context, tid uuid.UUID, typ, q string, archived bool) ([]AccountView, error) {
	if typ != "" && !ValidAccountType(typ) {
		return nil, apperr.Invalid("invalid filter", apperr.Field("type", "invalid", "asset, liability, equity, income or expense"))
	}
	var out []AccountView
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		list, err := listAccounts(ctx, tx, c.ID, typ, strings.TrimSpace(q), archived)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT account_id, sum(debit_minor), sum(credit_minor) FROM books.account_balances
			WHERE company_id = $1 GROUP BY account_id`, c.ID)
		if err != nil {
			return err
		}
		type dc struct{ d, c int64 }
		bal := map[uuid.UUID]dc{}
		for rows.Next() {
			var id uuid.UUID
			var x dc
			if err := rows.Scan(&id, &x.d, &x.c); err != nil {
				rows.Close()
				return err
			}
			bal[id] = x
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		out = make([]AccountView, 0, len(list))
		for _, a := range list {
			b := bal[a.ID]
			out = append(out, AccountView{Account: a, BalanceMinor: natural(a.Type, b.d, b.c)})
		}
		return nil
	})
	return out, err
}

// GetAccount returns one account with its balance.
func (s *service) GetAccount(ctx context.Context, tid, id uuid.UUID) (AccountView, error) {
	var out AccountView
	err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		a, err := accountByID(ctx, tx, id)
		if err != nil {
			return err
		}
		var d, c int64
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(debit_minor),0), coalesce(sum(credit_minor),0) FROM books.account_balances
			WHERE account_id = $1`, id).Scan(&d, &c); err != nil {
			return err
		}
		out = AccountView{Account: a, BalanceMinor: natural(a.Type, d, c)}
		return nil
	})
	return out, err
}

// ListJournals lists the posting journals.
func (s *service) ListJournals(ctx context.Context, tid uuid.UUID) ([]Journal, error) {
	var out []Journal
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		out, err = listJournals(ctx, tx, c.ID)
		return err
	})
	return out, err
}

// --- taxes --------------------------------------------------------------------------------------------------------

// TaxInput adds one of the regime's rate codes to the company (country-locked). Rate, scope, names, account and
// return label default to the regime's; a given rate or scope must equal the regime's (merchants never change a
// statutory rate: operators do, through the books global setting tax_rate_overrides).
type TaxInput struct {
	Code        string        `json:"code" ts:"!"`
	Name        string        `json:"name"`
	NameBn      string        `json:"name_bn"`
	RateBps     *int          `json:"rate_bps"`
	Scope       taxpack.Scope `json:"scope"`
	Inclusive   bool          `json:"inclusive"`
	AccountCode string        `json:"account_code"`
	MushakCode  string        `json:"mushak_code"`
}

// TaxPatch edits a tax. The rate and scope are fixed once created (posted lines reference the tax; create a new
// tax and archive the old one instead).
type TaxPatch struct {
	Name        *string `json:"name"`
	NameBn      *string `json:"name_bn"`
	Inclusive   *bool   `json:"inclusive"`
	AccountCode *string `json:"account_code"`
	MushakCode  *string `json:"mushak_code"`
	Archived    *bool   `json:"archived"`
}

// ListTaxes lists taxes.
func (s *service) ListTaxes(ctx context.Context, tid uuid.UUID, archived bool) ([]Tax, error) {
	var out []Tax
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		if err := s.ensureSeedCodes(ctx, tx, tid, c); err != nil {
			return err
		}
		out, err = listTaxes(ctx, tx, c.ID, archived)
		return err
	})
	return out, err
}

// ErrTaxRateLocked: a merchant tried to create a regime code with a rate other than the regime's.
var ErrTaxRateLocked = apperr.Unprocessable("tax_rate_locked",
	"statutory rates are set by Owletly operators per country; merchants cannot change them")

// CreateTax adds a rate code of the company country's regime (country lock: 422 tax_country_locked for a code of
// another country or of none, 422 tax_regime_unconfigured where no regime exists, 422 tax_rate_locked for a
// different rate).
func (s *service) CreateTax(ctx context.Context, tid uuid.UUID, in TaxInput) (Tax, error) {
	in.Code = strings.ToUpper(strings.TrimSpace(in.Code))
	in.Name = strings.TrimSpace(in.Name)
	in.Scope = strings.TrimSpace(in.Scope)
	var fes []apperr.FieldError
	if !taxCodeRe.MatchString(in.Code) {
		fes = append(fes, apperr.Field("code", "invalid", "2–20 upper-case letters, digits or '_' starting with a letter"))
	}
	if len(in.Name) > 100 {
		fes = append(fes, apperr.Field("name", "invalid", "max 100 chars"))
	}
	if in.RateBps != nil && (*in.RateBps < 0 || *in.RateBps > 10000) {
		fes = append(fes, apperr.Field("rate_bps", "out_of_range", "0–10000 basis points"))
	}
	if in.Scope != "" && in.Scope != "sales" && in.Scope != "purchase" {
		fes = append(fes, apperr.Field("scope", "invalid", "sales or purchase"))
	}
	if len(in.MushakCode) > 40 {
		fes = append(fes, apperr.Field("mushak_code", "too_long", "max 40 characters"))
	}
	if len(fes) > 0 {
		return Tax{}, apperr.Invalid("invalid tax", fes...)
	}
	var out Tax
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		reg := s.regimeOf(ctx, c)
		rate, err := reg.CheckCode(in.Code, in.Scope)
		if err != nil {
			return err
		}
		if in.RateBps != nil && *in.RateBps != rate.RateBps {
			return ErrTaxRateLocked.WithMessage("%s is %s in %s (operator-managed); merchants cannot change statutory rates",
				rate.Code, taxpack.PercentLabel(rate.RateBps), reg.Code).WithMeta("code", rate.Code).WithMeta("rate_bps", rate.RateBps)
		}
		accountCode := strings.TrimSpace(in.AccountCode)
		if accountCode == "" {
			accountCode = rate.AccountCode
		}
		if rate.RateBps > 0 && accountCode == "" {
			return apperr.Invalid("invalid tax", apperr.Field("account_code", "required", "a tax with a rate needs a tax account"))
		}
		var accID *uuid.UUID
		if accountCode != "" {
			a, err := accountsFor(ctx, tx, c.ID, accountCode)
			if err != nil {
				return err
			}
			id := a[accountCode].ID
			accID = &id
		}
		name, nameBn, mushak := orDefault(in.Name, truncate(rate.Name, 100)), strings.TrimSpace(in.NameBn), strings.TrimSpace(in.MushakCode)
		if nameBn == "" {
			nameBn = rate.NameLocal
		}
		if mushak == "" {
			mushak = truncate(strings.Join(rate.ReturnLabels, "/"), 40)
		}
		id := ids.New()
		if _, err := tx.Exec(ctx, `INSERT INTO books.taxes (id, tenant_id, company_id, code, name, name_bn, rate_bps, scope, inclusive,
			account_id, mushak_code, country, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$13)`,
			id, tid, c.ID, rate.Code, name, nameBn, rate.RateBps, rate.Scope, in.Inclusive, accID, mushak, c.Country, s.now()); err != nil {
			if apperr.HasCode(err, "already_exists") {
				return apperr.Conflict("tax_code_taken", fmt.Sprintf("tax %s already exists", in.Code)).Wrap(err)
			}
			return mapPgErr(err)
		}
		if out, err = taxByID(ctx, tx, id); err != nil {
			return err
		}
		return s.audit(ctx, tx, "books.tax.created", "books.tax", id.String(), nil, out)
	})
	return out, err
}

// UpdateTax edits (or archives / restores) a tax.
func (s *service) UpdateTax(ctx context.Context, tid, id uuid.UUID, p TaxPatch) (Tax, error) {
	var out Tax
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		t, err := taxByID(ctx, tx, id)
		if err != nil {
			return err
		}
		var c Company
		if err := tx.QueryRow(ctx, `SELECT country FROM books.companies WHERE id = (SELECT company_id FROM books.taxes WHERE id = $1)`,
			id).Scan(&c.Country); err != nil {
			return err
		}
		if err := taxUsable(c, t); err != nil {
			return err // another country's code (archived by the country lock): it can never be edited or restored
		}
		before := t
		if p.Name != nil {
			n := strings.TrimSpace(*p.Name)
			if n == "" || len(n) > 100 {
				return apperr.Invalid("invalid tax", apperr.Field("name", "invalid", "name is required (max 100 chars)"))
			}
			t.Name = n
		}
		if p.NameBn != nil {
			t.NameBn = strings.TrimSpace(*p.NameBn)
		}
		if p.Inclusive != nil {
			t.Inclusive = *p.Inclusive
		}
		if p.MushakCode != nil {
			if len(*p.MushakCode) > 40 {
				return apperr.Invalid("invalid tax", apperr.Field("mushak_code", "too_long", "max 40 characters"))
			}
			t.MushakCode = strings.TrimSpace(*p.MushakCode)
		}
		if p.AccountCode != nil {
			code := strings.TrimSpace(*p.AccountCode)
			if code == "" {
				if t.RateBps > 0 {
					return apperr.Invalid("invalid tax", apperr.Field("account_code", "required", "a tax with a rate needs a tax account"))
				}
				t.AccountID = nil
			} else {
				var companyID uuid.UUID
				if err := tx.QueryRow(ctx, `SELECT company_id FROM books.taxes WHERE id = $1`, id).Scan(&companyID); err != nil {
					return err
				}
				a, err := accountsFor(ctx, tx, companyID, code)
				if err != nil {
					return err
				}
				aid := a[code].ID
				t.AccountID = &aid
			}
		}
		var archived *time.Time
		if p.Archived != nil && *p.Archived {
			now := s.now()
			archived = &now
			if t.ArchivedAt != nil {
				archived = t.ArchivedAt
			}
		} else if p.Archived == nil {
			archived = t.ArchivedAt
		}
		if _, err := tx.Exec(ctx, `UPDATE books.taxes SET name=$2, name_bn=$3, inclusive=$4, account_id=$5, mushak_code=$6, archived_at=$7,
			updated_at=$8 WHERE id=$1`, id, t.Name, t.NameBn, t.Inclusive, t.AccountID, t.MushakCode, archived, s.now()); err != nil {
			return mapPgErr(err)
		}
		if out, err = taxByID(ctx, tx, id); err != nil {
			return err
		}
		return s.audit(ctx, tx, "books.tax.updated", "books.tax", id.String(), before, out)
	})
	return out, err
}

// --- fx & rejections ---------------------------------------------------------------------------------------------

// ListFXRates lists stored exchange rates (newest first).
func (s *service) ListFXRates(ctx context.Context, tid uuid.UUID, currency string, limit int) ([]FXRate, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var out []FXRate
	err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = listFXRates(ctx, tx, strings.ToUpper(strings.TrimSpace(currency)), limit)
		return err
	})
	return out, err
}

// ListRejections lists failed automated posting requests (newest first).
func (s *service) ListRejections(ctx context.Context, tid uuid.UUID, limit int) ([]Rejection, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []Rejection
	err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = listRejections(ctx, tx, limit)
		return err
	})
	return out, err
}

// --- nightly integrity check ---------------------------------------------------------------------------------------

// integrityJob runs books.verify_ledger_integrity for one tenant (job books.integrity_daily) and schedules the
// next night's run. Anomalies are logged at error level and exported as books_ledger_anomalies.
func (s *service) integrityJob(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(fmt.Errorf("books: %s without tenant", j.Kind))
	}
	tid := *j.TenantID
	if _, err := s.VerifyIntegrity(ctx, tid, Date{}, Date{}); err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return s.scheduleIntegrity(ctx, tx, tid) })
}
