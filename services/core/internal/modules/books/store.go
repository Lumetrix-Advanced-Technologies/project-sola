package books

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// --- pgx adapters ------------------------------------------------------------------------------------------

// ScanDate implements pgtype.DateScanner.
func (d *Date) ScanDate(v pgtype.Date) error {
	if !v.Valid {
		*d = Date{}
		return nil
	}
	*d = NewDate(v.Time.Year(), v.Time.Month(), v.Time.Day())
	return nil
}

// DateValue implements pgtype.DateValuer.
func (d Date) DateValue() (pgtype.Date, error) {
	if d.IsZero() {
		return pgtype.Date{}, nil
	}
	return pgtype.Date{Time: d.t, Valid: true}, nil
}

// Scan implements sql.Scanner for numeric columns cast to text.
func (r *Rate) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*r = 0
		return nil
	case string:
		p, err := ParseRate(v)
		if err != nil {
			return err
		}
		*r = p
		return nil
	}
	return fmt.Errorf("books: cannot scan %T into Rate", src)
}

type qtyText struct{ q *qty.Qty }

func (s qtyText) Scan(src any) error {
	str, ok := src.(string)
	if !ok {
		return fmt.Errorf("books: cannot scan %T into qty", src)
	}
	v, err := qty.Parse(str)
	if err != nil {
		return err
	}
	*s.q = v
	return nil
}

// mapPgErr turns the ledger triggers' custom SQLSTATEs into problem codes.
func mapPgErr(err error) error {
	if err == nil {
		return nil
	}
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return err
	}
	switch pg.Code {
	case "BK001":
		return apperr.Unprocessable("unbalanced_entry", pg.Message).Wrap(err)
	case "BK002":
		return ErrImmutable.WithMessage("%s", pg.Message).Wrap(err)
	case "BK003":
		return ErrPeriodLocked.WithMessage("%s", pg.Message).Wrap(err)
	case "BK004":
		return ErrAccountMissing.WithMessage("%s", pg.Message).Wrap(err)
	case "BK005":
		return ErrInvoiceFrozen.WithMessage("%s", pg.Message).Wrap(err)
	case "BK006":
		return apperr.Unprocessable("tax_country_locked", pg.Message).Wrap(err)
	}
	return err
}

// --- companies -----------------------------------------------------------------------------------------------

const companyCols = `id, name, country, base_currency, fiscal_year_start_month, lock_date, is_default, created_at,
	legal_name, tax_id, tax_status, address`

func scanCompany(row pgx.Row) (Company, error) {
	var c Company
	err := row.Scan(&c.ID, &c.Name, &c.Country, &c.BaseCurrency, &c.FiscalYearStartMonth, &c.LockDate, &c.IsDefault, &c.CreatedAt,
		&c.LegalName, &c.TaxID, &c.TaxStatus, &c.Address)
	return c, err
}

func defaultCompany(ctx context.Context, tx pgx.Tx) (Company, error) {
	return scanCompany(tx.QueryRow(ctx, `SELECT `+companyCols+` FROM books.companies WHERE is_default`))
}

func companyByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Company, error) {
	c, err := scanCompany(tx.QueryRow(ctx, `SELECT `+companyCols+` FROM books.companies WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, apperr.NotFound("company", id)
	}
	return c, err
}

// insertCompany inserts a company; a concurrent default insert is tolerated (ON CONFLICT DO NOTHING).
func insertCompany(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c Company, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO books.companies (id, tenant_id, name, country, base_currency, fiscal_year_start_month,
		is_default, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8) ON CONFLICT DO NOTHING`,
		c.ID, tid, c.Name, c.Country, c.BaseCurrency, c.FiscalYearStartMonth, c.IsDefault, now)
	return tag.RowsAffected() == 1, err
}

// --- accounts ------------------------------------------------------------------------------------------------

const accountCols = `id, company_id, code, name, name_bn, type, subtype, parent_id, reconcilable, currency, description,
	is_system, archived_at, created_at, updated_at`

func scanAccount(row pgx.Row) (Account, error) {
	var a Account
	var cur *string
	err := row.Scan(&a.ID, &a.CompanyID, &a.Code, &a.Name, &a.NameBn, &a.Type, &a.Subtype, &a.ParentID, &a.Reconcilable,
		&cur, &a.Description, &a.IsSystem, &a.ArchivedAt, &a.CreatedAt, &a.UpdatedAt)
	if cur != nil {
		c := strings.TrimSpace(*cur)
		a.Currency = &c
	}
	return a, err
}

func collect[T any](rows pgx.Rows, scan func(pgx.Row) (T, error)) ([]T, error) {
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func listAccounts(ctx context.Context, tx pgx.Tx, companyID uuid.UUID, typ, q string, archived bool) ([]Account, error) {
	rows, err := tx.Query(ctx, `SELECT `+accountCols+` FROM books.accounts
		WHERE company_id=$1 AND ($2 = '' OR type = $2) AND ($3 OR archived_at IS NULL)
		  AND ($4 = '' OR code ILIKE $4 || '%' OR name ILIKE '%' || $4 || '%' OR name_bn ILIKE '%' || $4 || '%')
		ORDER BY code`, companyID, typ, archived, q)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanAccount)
}

func accountByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Account, error) {
	a, err := scanAccount(tx.QueryRow(ctx, `SELECT `+accountCols+` FROM books.accounts WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return a, apperr.NotFound("account", id)
	}
	return a, err
}

func accountByCode(ctx context.Context, tx pgx.Tx, companyID uuid.UUID, code string) (Account, error) {
	a, err := scanAccount(tx.QueryRow(ctx, `SELECT `+accountCols+` FROM books.accounts WHERE company_id=$1 AND code=$2`, companyID, code))
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrAccountMissing.WithMessage("account %s does not exist", code)
	}
	return a, err
}

func accountsByCodes(ctx context.Context, tx pgx.Tx, companyID uuid.UUID, codes []string) (map[string]Account, error) {
	rows, err := tx.Query(ctx, `SELECT `+accountCols+` FROM books.accounts WHERE company_id=$1 AND code = ANY($2)`, companyID, codes)
	if err != nil {
		return nil, err
	}
	list, err := collect(rows, scanAccount)
	if err != nil {
		return nil, err
	}
	m := make(map[string]Account, len(list))
	for _, a := range list {
		m[a.Code] = a
	}
	return m, nil
}

func accountsByIDs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID]Account, error) {
	rows, err := tx.Query(ctx, `SELECT `+accountCols+` FROM books.accounts WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	list, err := collect(rows, scanAccount)
	if err != nil {
		return nil, err
	}
	m := make(map[uuid.UUID]Account, len(list))
	for _, a := range list {
		m[a.ID] = a
	}
	return m, nil
}

func insertAccount(ctx context.Context, tx pgx.Tx, tid uuid.UUID, a Account, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO books.accounts (id, tenant_id, company_id, code, name, name_bn, type, subtype, parent_id,
		reconcilable, currency, description, is_system, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$14)`,
		a.ID, tid, a.CompanyID, a.Code, a.Name, a.NameBn, a.Type, a.Subtype, a.ParentID, a.Reconcilable, a.Currency,
		a.Description, a.IsSystem, now)
	if apperr.HasCode(err, "already_exists") {
		return apperr.Conflict("account_code_taken", fmt.Sprintf("account code %s already exists", a.Code)).Wrap(err)
	}
	return err
}

// --- journals ------------------------------------------------------------------------------------------------

func listJournals(ctx context.Context, tx pgx.Tx, companyID uuid.UUID) ([]Journal, error) {
	rows, err := tx.Query(ctx, `SELECT id, code, name, type, default_account_id, archived_at FROM books.journals
		WHERE company_id=$1 ORDER BY code`, companyID)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Row) (Journal, error) {
		var j Journal
		return j, r.Scan(&j.ID, &j.Code, &j.Name, &j.Type, &j.DefaultAccountID, &j.ArchivedAt)
	})
}

func journalByCode(ctx context.Context, tx pgx.Tx, companyID uuid.UUID, code string) (Journal, error) {
	var j Journal
	err := tx.QueryRow(ctx, `SELECT id, code, name, type, default_account_id, archived_at FROM books.journals
		WHERE company_id=$1 AND code=$2`, companyID, code).Scan(&j.ID, &j.Code, &j.Name, &j.Type, &j.DefaultAccountID, &j.ArchivedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return j, apperr.Unprocessable("journal_missing", fmt.Sprintf("journal %s does not exist", code))
	}
	return j, err
}

// nextNumber allocates the next gapless number of series in fiscal year fy (row lock until commit).
func nextNumber(ctx context.Context, tx pgx.Tx, tid, companyID uuid.UUID, series string, fy int, now time.Time) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `INSERT INTO books.sequences (tenant_id, company_id, series, fiscal_year, next_value, updated_at)
		VALUES ($1,$2,$3,$4,2,$5)
		ON CONFLICT (tenant_id, company_id, series, fiscal_year)
		DO UPDATE SET next_value = books.sequences.next_value + 1, updated_at = EXCLUDED.updated_at
		RETURNING next_value - 1`, tid, companyID, series, fy, now).Scan(&n)
	return n, err
}

// --- taxes ---------------------------------------------------------------------------------------------------

const taxCols = `id, code, name, name_bn, rate_bps, scope, inclusive, account_id, mushak_code, country, archived_at`

func scanTax(row pgx.Row) (Tax, error) {
	var t Tax
	return t, row.Scan(&t.ID, &t.Code, &t.Name, &t.NameBn, &t.RateBps, &t.Scope, &t.Inclusive, &t.AccountID, &t.MushakCode, &t.Country,
		&t.ArchivedAt)
}

func listTaxes(ctx context.Context, tx pgx.Tx, companyID uuid.UUID, archived bool) ([]Tax, error) {
	rows, err := tx.Query(ctx, `SELECT `+taxCols+` FROM books.taxes WHERE company_id=$1 AND ($2 OR archived_at IS NULL)
		ORDER BY scope, rate_bps DESC, code`, companyID, archived)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanTax)
}

func taxByID(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Tax, error) {
	t, err := scanTax(tx.QueryRow(ctx, `SELECT `+taxCols+` FROM books.taxes WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return t, apperr.NotFound("tax", id)
	}
	return t, err
}

func taxByCode(ctx context.Context, tx pgx.Tx, companyID uuid.UUID, code string) (Tax, error) {
	t, err := scanTax(tx.QueryRow(ctx, `SELECT `+taxCols+` FROM books.taxes WHERE company_id=$1 AND code=$2`, companyID, code))
	if errors.Is(err, pgx.ErrNoRows) {
		return t, apperr.Unprocessable("tax_missing", fmt.Sprintf("tax %s does not exist", code))
	}
	return t, err
}

// taxByRate finds an active tax of scope with the given rate among the company country's codes (country lock;
// lowest code first: VAT15 before VAT15X).
func taxByRate(ctx context.Context, tx pgx.Tx, companyID uuid.UUID, scope string, rate int) (Tax, bool, error) {
	t, err := scanTax(tx.QueryRow(ctx, `SELECT `+taxCols+` FROM books.taxes WHERE company_id=$1 AND scope=$2 AND rate_bps=$3
		AND archived_at IS NULL AND country = (SELECT country FROM books.companies WHERE id = $1)
		ORDER BY (account_id IS NULL), code LIMIT 1`, companyID, scope, rate))
	if errors.Is(err, pgx.ErrNoRows) {
		return t, false, nil
	}
	return t, err == nil, err
}

// --- fiscal periods ------------------------------------------------------------------------------------------

func ensurePeriods(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c Company, fy int, now time.Time) error {
	_, err := addPeriods(ctx, tx, tid, c, fy, now)
	return err
}

// addPeriods is ensurePeriods, telling how many of the year's periods it inserted (the rest existed).
func addPeriods(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c Company, fy int, now time.Time) (int64, error) {
	var added int64
	for _, p := range MonthlyPeriods(fy, c.FiscalYearStartMonth) {
		tag, err := tx.Exec(ctx, `INSERT INTO books.fiscal_periods (id, tenant_id, company_id, fiscal_year, name, starts_on, ends_on,
			created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8) ON CONFLICT DO NOTHING`,
			uuid.Must(uuid.NewV7()), tid, c.ID, p.FiscalYear, p.Name, p.Start, p.End, now)
		if err != nil {
			return added, err
		}
		added += tag.RowsAffected()
	}
	return added, nil
}

func listPeriods(ctx context.Context, tx pgx.Tx, companyID uuid.UUID, fy *int) ([]FiscalPeriod, error) {
	rows, err := tx.Query(ctx, `SELECT id, fiscal_year, name, starts_on, ends_on, locked_at, locked_by FROM books.fiscal_periods
		WHERE company_id=$1 AND ($2::int IS NULL OR fiscal_year = $2) ORDER BY starts_on`, companyID, fy)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Row) (FiscalPeriod, error) {
		var p FiscalPeriod
		err := r.Scan(&p.ID, &p.FiscalYear, &p.Name, &p.StartsOn, &p.EndsOn, &p.LockedAt, &p.LockedBy)
		p.Locked = p.LockedAt != nil
		return p, err
	})
}

// lockedThrough returns the last day of the locked range containing d (zero when d is open): the company hard
// lock date, the soft lock date (settings) and locked periods all count.
func lockedThrough(ctx context.Context, tx pgx.Tx, c Company, soft Date, d Date) (Date, string, error) {
	if !c.LockDate.IsZero() && !d.After(c.LockDate) {
		return c.LockDate, "books are locked through " + c.LockDate.String(), nil
	}
	if !soft.IsZero() && !d.After(soft) {
		return soft, "the lock date (setting lock_date) is " + soft.String(), nil
	}
	var end Date
	var name string
	err := tx.QueryRow(ctx, `SELECT ends_on, name FROM books.fiscal_periods WHERE company_id=$1 AND locked_at IS NOT NULL
		AND $2 BETWEEN starts_on AND ends_on LIMIT 1`, c.ID, d).Scan(&end, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return Date{}, "", nil
	}
	if err != nil {
		return Date{}, "", err
	}
	return end, "fiscal period " + name + " is locked", nil
}

// --- fx rates ------------------------------------------------------------------------------------------------

func rateOn(ctx context.Context, tx pgx.Tx, from, to string, d Date) (Rate, bool, error) {
	var r Rate
	err := tx.QueryRow(ctx, `SELECT rate::text FROM books.fx_rates WHERE from_currency=$1 AND to_currency=$2 AND rate_date <= $3
		ORDER BY rate_date DESC LIMIT 1`, from, to, d).Scan(&r)
	if errors.Is(err, pgx.ErrNoRows) {
		// inverse pair
		var inv Rate
		err = tx.QueryRow(ctx, `SELECT rate::text FROM books.fx_rates WHERE from_currency=$2 AND to_currency=$1 AND rate_date <= $3
			ORDER BY rate_date DESC LIMIT 1`, from, to, d).Scan(&inv)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, false, nil
		}
		if err != nil {
			return 0, false, err
		}
		v, err := MulDiv(RateScale, RateScale, int64(inv))
		return Rate(v), err == nil && v > 0, err
	}
	return r, err == nil, err
}

func listFXRates(ctx context.Context, tx pgx.Tx, currency string, limit int) ([]FXRate, error) {
	rows, err := tx.Query(ctx, `SELECT id, rate_date, from_currency, to_currency, rate::text, source, created_at FROM books.fx_rates
		WHERE ($1 = '' OR from_currency = $1 OR to_currency = $1) ORDER BY rate_date DESC, from_currency LIMIT $2`, currency, limit)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Row) (FXRate, error) {
		var f FXRate
		return f, r.Scan(&f.ID, &f.Date, &f.FromCurrency, &f.ToCurrency, &f.Rate, &f.Source, &f.CreatedAt)
	})
}

// --- entries -------------------------------------------------------------------------------------------------

const entryCols = `e.id, e.company_id, e.journal_id, j.code, e.number, e.entry_date, e.ref, e.memo, e.source_module, e.source_type,
	e.source_id, e.source_ref, e.state, e.reversal_of, e.reversed_by, e.reversed_at, e.currency, e.fx_rate::text, e.total_minor,
	e.created_by, e.posted_at, e.branch_id`

func scanEntry(row pgx.Row) (Entry, error) {
	var e Entry
	err := row.Scan(&e.ID, &e.CompanyID, &e.JournalID, &e.JournalCode, &e.Number, &e.Date, &e.Ref, &e.Memo, &e.SourceModule,
		&e.SourceType, &e.SourceID, &e.SourceRef, &e.State, &e.ReversalOf, &e.ReversedBy, &e.ReversedAt, &e.Currency, &e.FXRate,
		&e.TotalMinor, &e.CreatedBy, &e.PostedAt, &e.BranchID)
	return e, err
}

func entryByID(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (Entry, error) {
	q := `SELECT ` + entryCols + ` FROM books.journal_entries e JOIN books.journals j ON j.id = e.journal_id WHERE e.id=$1`
	if lock {
		q += ` FOR UPDATE OF e`
	}
	e, err := scanEntry(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return e, apperr.NotFound("journal entry", id)
	}
	return e, err
}

func entryIDBySource(ctx context.Context, tx pgx.Tx, module, ref string) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM books.journal_entries WHERE source_module=$1 AND source_ref=$2`, module, ref).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}

func entryLines(ctx context.Context, tx pgx.Tx, entryIDs ...uuid.UUID) (map[uuid.UUID][]Line, error) {
	rows, err := tx.Query(ctx, `SELECT l.id, l.entry_id, l.line_no, l.account_id, a.code, a.name, a.type, l.contact_id, l.partner_name,
		l.debit_minor, l.credit_minor, l.currency, l.amount_currency_minor, l.tax_id, l.tax_role, l.description
		FROM books.journal_lines l JOIN books.accounts a ON a.id = l.account_id
		WHERE l.entry_id = ANY($1) ORDER BY l.entry_id, l.line_no`, entryIDs)
	if err != nil {
		return nil, err
	}
	list, err := collect(rows, func(r pgx.Row) (Line, error) {
		var l Line
		return l, r.Scan(&l.ID, &l.EntryID, &l.LineNo, &l.AccountID, &l.AccountCode, &l.AccountName, &l.AccountType, &l.ContactID,
			&l.PartnerName, &l.DebitMinor, &l.CreditMinor, &l.Currency, &l.AmountCurrencyMinor, &l.TaxID, &l.TaxRole, &l.Description)
	})
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID][]Line{}
	for _, l := range list {
		out[l.EntryID] = append(out[l.EntryID], l)
	}
	return out, nil
}

// EntryFilter filters entry listings.
type EntryFilter struct {
	CompanyID    uuid.UUID
	JournalCode  string
	AccountID    *uuid.UUID
	SourceModule string
	SourceType   string
	SourceID     *uuid.UUID
	State        string
	From, To     Date
	Q            string
	AfterDate    Date
	AfterID      uuid.UUID
	Limit        int
	BranchIDs    []uuid.UUID // the caller's branches (httpx.BranchScope.Narrow; nil = every branch; B2)
}

func listEntries(ctx context.Context, tx pgx.Tx, f EntryFilter) ([]Entry, error) {
	from, to, after := f.From.orNil(), f.To.orNil(), f.AfterDate.orNil()
	rows, err := tx.Query(ctx, `SELECT `+entryCols+` FROM books.journal_entries e JOIN books.journals j ON j.id = e.journal_id
		WHERE e.company_id = $1
		  AND ($2 = '' OR j.code = $2)
		  AND ($3::uuid IS NULL OR EXISTS (SELECT 1 FROM books.journal_lines l WHERE l.entry_id = e.id AND l.account_id = $3))
		  AND ($4 = '' OR e.source_module = $4)
		  AND ($5 = '' OR e.state = $5)
		  AND ($6::date IS NULL OR e.entry_date >= $6)
		  AND ($7::date IS NULL OR e.entry_date <= $7)
		  AND ($8 = '' OR e.number ILIKE '%' || $8 || '%' OR e.memo ILIKE '%' || $8 || '%' OR e.ref ILIKE '%' || $8 || '%')
		  AND ($9::date IS NULL OR (e.entry_date, e.id) < ($9, $10))
		  AND ($11 = '' OR e.source_type = $11)
		  AND ($12::uuid IS NULL OR e.source_id = $12)
		  AND ($14::uuid[] IS NULL OR e.branch_id = ANY($14))
		ORDER BY e.entry_date DESC, e.id DESC LIMIT $13`,
		f.CompanyID, f.JournalCode, f.AccountID, f.SourceModule, f.State, from, to, f.Q, after, f.AfterID, f.SourceType, f.SourceID, f.Limit, f.BranchIDs)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanEntry)
}

type lineRow struct {
	ID                  uuid.UUID
	AccountID           uuid.UUID
	ContactID           *uuid.UUID
	PartnerName         string
	Debit, Credit       int64
	Currency            string
	AmountCurrencyMinor int64
	TaxID               *uuid.UUID
	TaxRole             *string
	Description         string
}

func insertEntry(ctx context.Context, tx pgx.Tx, tid uuid.UUID, e Entry, sourceRef *string, lines []lineRow, now time.Time) error {
	if _, err := tx.Exec(ctx, `INSERT INTO books.journal_entries (id, tenant_id, company_id, journal_id, number, entry_date, ref, memo,
		source_module, source_type, source_id, source_ref, state, reversal_of, currency, fx_rate, total_minor, created_by, posted_at, created_at,
		branch_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'posted',$13,$14,$15::text::numeric,$16,$17,$18,$18,$19)`,
		e.ID, tid, e.CompanyID, e.JournalID, e.Number, e.Date, e.Ref, e.Memo, e.SourceModule, e.SourceType, e.SourceID, sourceRef,
		e.ReversalOf, e.Currency, e.FXRate.String(), e.TotalMinor, e.CreatedBy, now, e.BranchID); err != nil {
		return mapPgErr(err)
	}
	batch := &pgx.Batch{}
	for i, l := range lines {
		batch.Queue(`INSERT INTO books.journal_lines (id, tenant_id, entry_id, line_no, company_id, entry_date, account_id, contact_id,
			partner_name, debit_minor, credit_minor, currency, amount_currency_minor, tax_id, tax_role, description, created_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`,
			l.ID, tid, e.ID, i+1, e.CompanyID, e.Date, l.AccountID, l.ContactID, l.PartnerName, l.Debit, l.Credit, l.Currency,
			l.AmountCurrencyMinor, l.TaxID, l.TaxRole, l.Description, now)
	}
	// Maintain the daily balance cache in account order (consistent lock order across concurrent postings).
	batch.Queue(`INSERT INTO books.account_balances (tenant_id, company_id, account_id, balance_date, debit_minor, credit_minor)
		SELECT tenant_id, company_id, account_id, entry_date, sum(debit_minor), sum(credit_minor)
		  FROM books.journal_lines WHERE entry_id = $1 GROUP BY tenant_id, company_id, account_id, entry_date ORDER BY account_id
		ON CONFLICT (tenant_id, company_id, account_id, balance_date) DO UPDATE
		  SET debit_minor = books.account_balances.debit_minor + EXCLUDED.debit_minor,
		      credit_minor = books.account_balances.credit_minor + EXCLUDED.credit_minor`, e.ID)
	// Check the deferred balance constraint now so callers get a clean error inside Post (the trigger
	// still runs again at COMMIT for anything inserted later in the transaction).
	batch.Queue(`SET CONSTRAINTS books.journal_lines_balanced, books.journal_entries_balanced IMMEDIATE`)
	batch.Queue(`SET CONSTRAINTS books.journal_lines_balanced, books.journal_entries_balanced DEFERRED`)
	br := tx.SendBatch(ctx, batch)
	for i := 0; i < batch.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return mapPgErr(err)
		}
	}
	return mapPgErr(br.Close())
}

func markReversed(ctx context.Context, tx pgx.Tx, entryID, reversalID uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `SELECT books.mark_entry_reversed($1, $2, $3)`, entryID, reversalID, at)
	return mapPgErr(err)
}

func insertRejection(ctx context.Context, tx pgx.Tx, tid uuid.UUID, r Rejection) error {
	_, err := tx.Exec(ctx, `INSERT INTO books.posting_rejections (id, tenant_id, source_module, source_ref, reason, detail, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, r.ID, tid, r.SourceModule, r.SourceRef, r.Reason, r.Detail, r.CreatedAt)
	return err
}

func listRejections(ctx context.Context, tx pgx.Tx, limit int) ([]Rejection, error) {
	rows, err := tx.Query(ctx, `SELECT id, source_module, source_ref, reason, detail, created_at FROM books.posting_rejections
		ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Row) (Rejection, error) {
		var x Rejection
		return x, r.Scan(&x.ID, &x.SourceModule, &x.SourceRef, &x.Reason, &x.Detail, &x.CreatedAt)
	})
}
