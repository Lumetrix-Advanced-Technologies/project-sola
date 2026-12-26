package books

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// service holds the books use-cases. Every method that touches tenant data runs in d.DB.InTenantTx, which
// joins a transaction already carried by ctx (db.WithTx) — so a caller's transaction, an event handler's
// transaction and nested service calls all commit atomically.
type service struct {
	d *module.Deps

	posted    *prometheus.CounterVec
	rejected  *prometheus.CounterVec
	invoices  *prometheus.CounterVec
	anomalies *prometheus.GaugeVec

	mu          sync.Mutex
	integrity   map[uuid.UUID]integritySummary // last nightly result per tenant (Health)
	provisioned sync.Map                       // tenant → struct{} (company exists; skips a lookup)
	// paymentsChart: companies whose chart has the online payments accounts (ensurePaymentsAccounts ran)
	paymentsChart sync.Map
}

type integritySummary struct {
	At        time.Time `json:"at"`
	Anomalies int       `json:"anomalies"`
}

func newService(d *module.Deps) *service {
	s := &service{d: d, integrity: map[uuid.UUID]integritySummary{}}
	if d.Metrics != nil {
		s.posted = d.Metrics.Counter(ModuleID, "entries_posted_total", "Journal entries posted", "source")
		s.rejected = d.Metrics.Counter(ModuleID, "postings_rejected_total", "Posting requests rejected", "reason")
		s.invoices = d.Metrics.Counter(ModuleID, "invoices_issued_total", "Invoices and credit notes posted", "kind")
		s.anomalies = d.Metrics.Gauge(ModuleID, "ledger_anomalies", "Anomalies found by the last integrity check", "tenant")
	}
	return s
}

func (s *service) now() time.Time { return s.d.Clock.Now() }

func (s *service) today() Date { return DateOf(s.now()) }

func actorName(ctx context.Context) string {
	a := audit.ActorFrom(ctx)
	return a.String()
}

// tx runs fn in the tenant transaction (joining one carried by ctx) and passes a ctx that carries the tx,
// so nested service calls join it too. The outermost books call bumps the report epoch again after COMMIT when
// the transaction posted: the bump inside postTx happens before commit, and a report computed in between (old
// data, new epoch) would otherwise stay cached for report_cache_ttl_seconds.
func (s *service) tx(ctx context.Context, tid uuid.UUID, fn func(ctx context.Context, tx pgx.Tx) error) error {
	if _, nested := ctx.Value(postMarkKey{}).(*postMark); nested {
		return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return fn(withTx(ctx, tx), tx) })
	}
	mark := &postMark{}
	ctx = context.WithValue(ctx, postMarkKey{}, mark)
	// a caller's transaction (connect posting a payout inside its own, db.WithTx): the bump waits for THAT commit
	// (2026-12-05 review: it ran when this function returned, before the caller committed)
	outer := db.InTx(ctx)
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		tctx := withTx(ctx, tx)
		if err := fn(tctx, tx); err != nil {
			return err
		}
		if outer && mark.posted.Load() {
			bg := context.WithoutCancel(ctx)
			if !db.AfterCommit(tctx, func() { s.bumpReportEpoch(bg, tid) }) {
				outer = false
			}
		}
		return nil
	})
	if err == nil && !outer && mark.posted.Load() {
		s.bumpReportEpoch(context.WithoutCancel(ctx), tid)
	}
	return err
}

// postMark records that a books transaction posted an entry (report cache invalidation after commit).
type postMark struct{ posted atomic.Bool }

type postMarkKey struct{}

// markPosted notes a posting on the books transaction carried by ctx.
func markPosted(ctx context.Context) {
	if m, ok := ctx.Value(postMarkKey{}).(*postMark); ok {
		m.posted.Store(true)
	}
}

func (s *service) readTx(ctx context.Context, tid uuid.UUID, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error { return fn(withTx(ctx, tx), tx) })
}

// companyTx is tx with the workspace's default company (created on first use) handed to fn.
func (s *service) companyTx(ctx context.Context, tid uuid.UUID, fn func(ctx context.Context, tx pgx.Tx, c Company) error) error {
	return s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		return fn(ctx, tx, c)
	})
}

// companyList is a list read in tid's books company companyID (its default company for uuid.Nil): list(tx, the
// company's id).
func companyList[T any](ctx context.Context, s *service, tid, companyID uuid.UUID, list func(ctx context.Context, tx pgx.Tx, companyID uuid.UUID) ([]T, error)) ([]T, error) {
	var out []T
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, companyID)
		if err != nil {
			return err
		}
		out, err = list(ctx, tx, c.ID)
		return err
	})
	return out, err
}

func (s *service) publish(ctx context.Context, tx pgx.Tx, tid uuid.UUID, typ, subject string, data any) error {
	return events.Publish(ctx, s.d.Bus, tx, tid, typ, subject, data)
}

func (s *service) audit(ctx context.Context, tx pgx.Tx, action, resource, id string, before, after any) error {
	if s.d.Audit == nil {
		return nil
	}
	return s.d.Audit.Record(ctx, tx, audit.Entry{Action: action, Resource: resource, ResourceID: id, Before: before, After: after})
}

// bumpReportEpoch invalidates cached reports of a tenant (best effort; the TTL bounds staleness).
func (s *service) bumpReportEpoch(ctx context.Context, tid uuid.UUID) {
	if s.d.Cache == nil {
		return
	}
	_, _ = s.d.Cache.Incr(ctx, reportCacheEpochKey+tid.String(), 30*24*time.Hour)
}

func (s *service) reportEpoch(ctx context.Context, tid uuid.UUID) string {
	if s.d.Cache == nil {
		return "0"
	}
	b, ok, err := s.d.Cache.Get(ctx, reportCacheEpochKey+tid.String())
	if err != nil || !ok {
		return "0"
	}
	return string(b)
}

// cached memoises a report computation per tenant/epoch for report_cache_ttl_seconds.
func cached[T any](ctx context.Context, s *service, tid uuid.UUID, ttl time.Duration, key string, fn func() (T, error)) (T, error) {
	if s.d.Cache == nil || ttl <= 0 {
		return fn()
	}
	k := "books:report:" + tid.String() + ":" + s.reportEpoch(ctx, tid) + ":" + key
	if b, ok, err := s.d.Cache.Get(ctx, k); err == nil && ok {
		var v T
		if json.Unmarshal(b, &v) == nil {
			return v, nil
		}
	}
	v, err := fn()
	if err != nil {
		return v, err
	}
	if b, err := json.Marshal(v); err == nil {
		_ = s.d.Cache.Set(ctx, k, b, ttl)
	}
	return v, nil
}

// --- provisioning --------------------------------------------------------------------------------------------

// company returns the company to work in (companyID zero = default), provisioning the default company,
// chart of accounts, taxes, journals and the current fiscal year when missing (setting auto_provision_chart).
func (s *service) company(ctx context.Context, tx pgx.Tx, tid, companyID uuid.UUID) (Company, error) {
	if companyID != uuid.Nil {
		return companyByID(ctx, tx, companyID)
	}
	c, err := defaultCompany(ctx, tx)
	if err == nil {
		return c, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return c, err
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return c, err
	}
	if !st.AutoProvisionChart {
		return c, apperr.Unprocessable("books_not_provisioned",
			"books are not set up for this workspace (run action books.provision_chart_of_accounts)")
	}
	return s.provision(ctx, tx, tid, uuid.Nil, "Main company", st)
}

// workspaceDefaults is the base currency and country a new books company takes: the workspace's own (its country
// pack, through contracts.Workspace) — an Australian workspace keeps its books in AUD instead of seeing every
// posting refused as a foreign-currency one (multi_currency_disabled) — unless an operator chose base_currency for
// the workspace or platform-wide, or the identity company event named the currency. Bangladesh (BDT) when identity
// cannot be reached.
func (s *service) workspaceDefaults(ctx context.Context, tid uuid.UUID, st Settings) (Settings, string) {
	country := "BD"
	ws, err := ports.Get[contracts.Workspace](s.d.Ports)
	if err != nil {
		return st, country
	}
	p, err := ws.Profile(ctx, tid)
	if err != nil {
		s.d.Log.Warn("books: workspace profile unavailable; provisioning with the default base currency", "tenant_id", tid, "err", err)
		return st, country
	}
	if c := strings.ToUpper(strings.TrimSpace(p.Country)); len(c) == 2 {
		country = c
	}
	if st.baseCurrencySet || s.baseCurrencyChosen(ctx, tid) {
		return st, country
	}
	if cur := strings.ToUpper(strings.TrimSpace(p.Currency)); currencyRe.MatchString(cur) {
		st.BaseCurrency = cur
	}
	return st, country
}

// baseCurrencyChosen reports whether an operator set books.base_currency for the tenant or platform-wide.
func (s *service) baseCurrencyChosen(ctx context.Context, tid uuid.UUID) bool {
	return s.settingChosen(ctx, tid, "base_currency")
}

// settingChosen reports whether an operator set a books setting (non-empty) for the tenant or platform-wide, as
// opposed to inheriting the manifest default.
func (s *service) settingChosen(ctx context.Context, tid uuid.UUID, key string) bool {
	for _, layer := range []*uuid.UUID{&tid, nil} {
		l, err := s.d.Settings.Get(ctx, layer, ModuleID)
		if err != nil {
			return true // cannot tell: keep the configured value
		}
		if v, ok := l[key]; ok && v != nil && v != "" {
			return true
		}
	}
	return false
}

// provision creates (idempotently) a company and its BD chart of accounts, taxes, journals and current fiscal
// year periods. A concurrent provisioning of the default company is absorbed by ON CONFLICT.
func (s *service) provision(ctx context.Context, tx pgx.Tx, tid, companyID uuid.UUID, name string, st Settings) (Company, error) {
	now := s.now()
	if companyID == uuid.Nil {
		companyID = ids.New()
	}
	var hasDefault bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM books.companies WHERE is_default)`).Scan(&hasDefault); err != nil {
		return Company{}, err
	}
	st, country := s.workspaceDefaults(ctx, tid, st)
	c := Company{ID: companyID, Name: name, Country: country, BaseCurrency: st.BaseCurrency, FiscalYearStartMonth: st.FiscalYearStartMonth,
		IsDefault: !hasDefault}
	if _, err := insertCompany(ctx, tx, tid, c, now); err != nil {
		return Company{}, err
	}
	var err error
	if c.IsDefault {
		c, err = defaultCompany(ctx, tx) // the winner of a concurrent race
	} else {
		c, err = companyByID(ctx, tx, companyID)
	}
	if err != nil {
		return Company{}, err
	}
	if _, err := s.provisionChart(ctx, tx, tid, c); err != nil {
		return Company{}, err
	}
	if err := ensurePeriods(ctx, tx, tid, c, FiscalYear(DateOf(now), c.FiscalYearStartMonth), now); err != nil {
		return Company{}, err
	}
	if err := s.scheduleIntegrity(ctx, tx, tid); err != nil {
		return Company{}, err
	}
	return c, nil
}

// ProvisionResult counts what provisioning added.
type ProvisionResult struct {
	CompanyID uuid.UUID `json:"company_id"`
	Accounts  int       `json:"accounts_added"`
	Taxes     int       `json:"taxes_added"`
	Journals  int       `json:"journals_added"`
}

// provisionChart adds every missing template account, tax and journal. Existing rows are kept, except that tax accounts
// still named for another regime take the company's regime's names (nameTaxAccounts).
func (s *service) provisionChart(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c Company) (ProvisionResult, error) {
	now := s.now()
	res := ProvisionResult{CompanyID: c.ID}
	// tax is country-locked: the company country's regime seeds the tax codes and names the tax accounts
	// (AU: "GST collected" / "GST paid"); an UNCONFIGURED country gets no tax codes at all (taxpack).
	reg := s.regimeOf(ctx, c)
	for _, a := range bdChart {
		name, nameBn := a.Name, a.NameBn
		if n, ok := reg.TaxAccountNames[a.Code]; ok && n != name {
			name, nameBn = n, n
		}
		tag, err := tx.Exec(ctx, `INSERT INTO books.accounts (id, tenant_id, company_id, code, name, name_bn, type, subtype, parent_id,
			reconcilable, is_system, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,
			        (SELECT id FROM books.accounts WHERE company_id=$3 AND code=$9), $10,$11,$12,$12)
			ON CONFLICT (tenant_id, company_id, code) DO NOTHING`,
			ids.New(), tid, c.ID, a.Code, name, nameBn, a.Type, a.Subtype, a.Parent, a.Reconcilable, a.System, now)
		if err != nil {
			return res, fmt.Errorf("provision account %s: %w", a.Code, err)
		}
		res.Accounts += int(tag.RowsAffected())
	}
	if err := s.nameTaxAccounts(ctx, tx, c, reg); err != nil { // an older chart's tax accounts (BUG-0498)
		return res, fmt.Errorf("name tax accounts: %w", err)
	}
	if !reg.Configured() {
		s.d.Log.Warn("books: tax is not configured for the workspace country; no tax codes provisioned", "tenant_id", tid, "country", c.Country)
	}
	for _, t := range reg.SeedRates() {
		n, err := s.insertRegimeTax(ctx, tx, tid, c, t)
		if err != nil {
			return res, fmt.Errorf("provision tax %s: %w", t.Code, err)
		}
		res.Taxes += int(n)
	}
	for _, j := range bdJournals {
		tag, err := tx.Exec(ctx, `INSERT INTO books.journals (id, tenant_id, company_id, code, name, type, default_account_id, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,(SELECT id FROM books.accounts WHERE company_id=$3 AND code=$7),$8,$8)
			ON CONFLICT (tenant_id, company_id, code) DO NOTHING`,
			ids.New(), tid, c.ID, j.Code, j.Name, j.Type, j.Account, now)
		if err != nil {
			return res, fmt.Errorf("provision journal %s: %w", j.Code, err)
		}
		res.Journals += int(tag.RowsAffected())
	}
	s.provisioned.Store(tid, struct{}{})
	return res, nil
}

// scheduleIntegrity enqueues tonight's integrity check for the tenant (one job per tenant and day).
func (s *service) scheduleIntegrity(ctx context.Context, tx pgx.Tx, tid uuid.UUID) error {
	if s.d.Jobs == nil {
		return nil
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	at := nextRunAt(s.now(), st.IntegrityCheckHour)
	_, err = s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobIntegrityDaily, TenantID: &tid,
		UniqueKey: "books.integrity:" + tid.String() + ":" + clock.DhakaDate(at), RunAt: at,
		Payload: jobs.MustJSON(map[string]any{"scheduled_for": at})})
	return err
}

// nextRunAt returns the next Asia/Dhaka hour:00 strictly after now.
func nextRunAt(now time.Time, hour int) time.Time {
	d := now.In(clock.Dhaka)
	at := time.Date(d.Year(), d.Month(), d.Day(), hour, 0, 0, 0, clock.Dhaka)
	if !at.After(now) {
		at = at.AddDate(0, 0, 1)
	}
	return at.UTC()
}

// accountsFor resolves account codes of the company, failing with account_missing for unknown/archived ones.
func accountsFor(ctx context.Context, tx pgx.Tx, companyID uuid.UUID, codes ...string) (map[string]Account, error) {
	m, err := accountsByCodes(ctx, tx, companyID, codes)
	if err != nil {
		return nil, err
	}
	for _, c := range codes {
		a, ok := m[c]
		if !ok {
			return nil, ErrAccountMissing.WithMessage("account %s does not exist", c)
		}
		if a.ArchivedAt != nil {
			return nil, ErrAccountMissing.WithMessage("account %s (%s) is archived", a.Code, a.Name)
		}
	}
	return m, nil
}

func ptr[T any](v T) *T { return &v }
