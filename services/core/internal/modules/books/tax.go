package books

// Country-locked tax (founders' request 2026-12-02; kb/legal/tax-per-market.md; engine: internal/platform/taxpack).
//
//   - The company's tax regime is chosen by the workspace country only (books.companies.country, aligned with
//     platform.tenants.country). Every tax code carries a country; a code of another country (or of another
//     regime) can never be created or used: 422 tax_country_locked in Go, SQLSTATE BK006 in the database.
//   - Rates are operator data: the built-in regime (taxpack) plus the books global setting tax_rate_overrides.
//     Merchants pick among their regime's codes; they cannot create a code outside it or change its rate.
//   - The merchant declares its registration (status, BIN/ABN) on the books company; it drives the default code,
//     whether taxable sales codes may be used, and the document title (Mushak-6.3 / "Tax invoice" / "Invoice").

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// ErrTaxNotRegistered: the merchant declared a status that charges no tax but a line carries a taxable sales code.
var ErrTaxNotRegistered = apperr.Unprocessable("tax_not_registered",
	"this business has declared it is not registered to charge tax; taxable sales codes cannot be used")

// taxRegistry returns the effective regimes: built-in data plus the operator overrides of the books GLOBAL settings
// layer (tenant-layer values are ignored: merchants never own statutory rates). Overrides the settings schema let
// through but the engine refuses fall back to the built-in data (logged).
func (s *service) taxRegistry(ctx context.Context) *taxpack.Registry {
	if s.d.Settings == nil {
		return taxpack.Builtin()
	}
	layer, err := s.d.Settings.Get(ctx, nil, ModuleID)
	if err != nil {
		s.d.Log.Warn("books: tax overrides unreadable; using built-in regimes", "err", err)
		return taxpack.Builtin()
	}
	ov, err := taxpack.ParseOverrides(layer[taxpack.SettingKey])
	if err == nil {
		var reg *taxpack.Registry
		if reg, err = taxpack.NewRegistry(ov); err == nil {
			return reg
		}
	}
	s.d.Log.Error("books: invalid tax_rate_overrides; using built-in regimes", "err", err)
	return taxpack.Builtin()
}

// regimeOf returns the regime of a company's country with the rates in force today.
func (s *service) regimeOf(ctx context.Context, c Company) taxpack.Regime {
	return s.taxRegistry(ctx).For(c.Country).At(s.today().String())
}

// companyTax is a company's tax position.
type companyTax struct {
	Regime taxpack.Regime
	Status taxpack.RegStatus
}

func (s *service) companyTaxOf(ctx context.Context, c Company) companyTax {
	r := s.regimeOf(ctx, c)
	st, ok := r.RegStatus(c.TaxStatus)
	if !ok { // a status of another regime (country changed): treat as undeclared
		st, _ = r.RegStatus("")
	}
	return companyTax{Regime: r, Status: st}
}

// taxLocked is the 422 tax_country_locked error for a tax code a company may not use.
func taxLocked(c Company, t Tax) *apperr.Error {
	owner := t.Country
	if cc, ok := taxpack.CountryOfCode(t.Code); ok {
		owner = cc
	}
	return apperr.Unprocessable("tax_country_locked",
		fmt.Sprintf("tax %s is a %s tax; this workspace is in %s and can only use its own country's tax codes", t.Code, owner, c.Country)).
		WithMeta("code", t.Code).WithMeta("code_country", owner).WithMeta("country", c.Country)
}

// taxUsable enforces the country lock on a tax a company's line references: the code's country is the company's,
// and the code is not a code of another country's regime.
func taxUsable(c Company, t Tax) error {
	if t.Country != c.Country {
		return taxLocked(c, t)
	}
	if cc, ok := taxpack.CountryOfCode(t.Code); ok && cc != c.Country {
		return taxLocked(c, t)
	}
	return nil
}

// checkSalesTaxAllowed refuses a taxable sales code when the regime is unconfigured or the declared status charges
// no tax (C-LOCK-4, C-AU-4).
func checkSalesTaxAllowed(ct companyTax, t Tax) error {
	if t.Scope != taxpack.ScopeSales || t.RateBps == 0 {
		return nil
	}
	if !ct.Regime.Configured() {
		return taxpack.ErrUnconfigured(ct.Regime.Country)
	}
	if !ct.Status.ChargesTax {
		return ErrTaxNotRegistered.WithMeta("tax_status", ct.Status.Code).WithMeta("code", t.Code)
	}
	return nil
}

// lockedDeliveryTaxBps applies the country lock to the delivery_tax_bps setting (a merchant setting): the rate is
// extracted from order delivery charges only where the company's regime computes tax, its declared status charges
// tax and the rate is one of the regime's own sales rates. Otherwise delivery income is untaxed (logged): an order
// invoice never carries another country's rate or a self-made code (adversarial review 2026-12-02).
func (s *service) lockedDeliveryTaxBps(ctx context.Context, c Company, bps int) int {
	if bps <= 0 {
		return 0
	}
	ct := s.companyTaxOf(ctx, c)
	if !ct.Regime.Configured() || !ct.Status.ChargesTax {
		return 0
	}
	if _, ok := ct.Regime.CodeForRate(taxpack.ScopeSales, bps); !ok {
		s.d.Log.Warn("books: delivery_tax_bps is not a rate of the company's regime; delivery left untaxed",
			"rate_bps", bps, "regime", ct.Regime.Code, "country", c.Country)
		return 0
	}
	return bps
}

// insertRegimeTax adds (idempotently) a regime rate code to a company, at the rate in force today.
func (s *service) insertRegimeTax(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c Company, r taxpack.Rate) (int64, error) {
	acct := r.AccountCode
	tag, err := tx.Exec(ctx, `INSERT INTO books.taxes (id, tenant_id, company_id, code, name, name_bn, rate_bps, scope, account_id,
		mushak_code, country, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,(SELECT id FROM books.accounts WHERE company_id=$3 AND code=$9),$10,$11,$12,$12)
		ON CONFLICT (tenant_id, company_id, code) DO NOTHING`,
		ids.New(), tid, c.ID, r.Code, truncate(r.Name, 100), r.NameLocal, r.RateBps, r.Scope, acct,
		truncate(strings.Join(r.ReturnLabels, "/"), 40), c.Country, s.now())
	if err != nil {
		return 0, mapPgErr(err)
	}
	return tag.RowsAffected(), nil
}

// ensureSeedCodes adds the regime's seed codes a company lacks (companies provisioned before the country lock: an
// Australian workspace had BD VAT codes, now archived, and no GST codes). Codes the merchant archived stay archived
// (ON CONFLICT DO NOTHING); nothing is added for UNCONFIGURED countries.
func (s *service) ensureSeedCodes(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c Company) error {
	reg := s.regimeOf(ctx, c)
	for _, r := range reg.SeedRates() {
		if _, err := s.insertRegimeTax(ctx, tx, tid, c, r); err != nil {
			return err
		}
	}
	return s.nameTaxAccounts(ctx, tx, c, reg)
}

// nameTaxAccounts gives the company's system tax accounts (2210, 1170) its regime's names where they still carry
// another regime's template name: charts provisioned while every country got the Bangladeshi "VAT output payable
// (Mushak)", or before the workspace country changed (BUG-0498). A name the merchant chose is kept; renames are
// audited.
func (s *service) nameTaxAccounts(ctx context.Context, tx pgx.Tx, c Company, reg taxpack.Regime) error {
	regimes := append(s.taxRegistry(ctx).All(), taxpack.For(""))
	for _, code := range slices.Sorted(maps.Keys(reg.TaxAccountNames)) {
		name, nameBn := reg.TaxAccountNames[code], reg.TaxAccountNames[code]
		var old, oldBn []string // template names (and Bengali names) of the other regimes
		for _, a := range bdChart {
			if a.Code != code {
				continue
			}
			if a.Name == name {
				nameBn = a.NameBn
			} else {
				old, oldBn = append(old, a.Name), append(oldBn, a.NameBn)
			}
		}
		for _, r := range regimes {
			if n, ok := r.TaxAccountNames[code]; ok && n != name {
				old, oldBn = append(old, n), append(oldBn, n)
			}
		}
		var id uuid.UUID
		var before string
		err := tx.QueryRow(ctx, `SELECT id, name FROM books.accounts
			WHERE company_id = $1 AND code = $2 AND is_system AND name <> $3 AND name = ANY($4) FOR UPDATE`, c.ID, code, name, old).Scan(&id, &before)
		if isNoRows(err) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE books.accounts SET name = $2, name_bn = CASE WHEN name_bn = ANY($4) THEN $3 ELSE name_bn END,
			updated_at = $5 WHERE id = $1`, id, name, nameBn, oldBn, s.now()); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "books.account.updated", "books.account", id.String(), map[string]any{"code": code, "name": before},
			map[string]any{"code": code, "name": name, "reason": "tax account named for the " + reg.Code + " regime"}); err != nil {
			return err
		}
	}
	return nil
}

// --- the contracts.TaxRegimes port ------------------------------------------------------------------------------

type taxPort struct{ s *service }

var _ contracts.TaxRegimes = taxPort{}

// Registry implements contracts.TaxRegimes.
func (p taxPort) Registry(ctx context.Context, _ uuid.UUID) (*taxpack.Registry, error) {
	return p.s.taxRegistry(ctx), nil
}

// Workspace implements contracts.TaxRegimes: the regime of the workspace country (identity) with the registration
// declared on the books company. Read-only: a workspace without a books company is "undeclared".
func (p taxPort) Workspace(ctx context.Context, tid uuid.UUID) (contracts.WorkspaceTax, error) {
	return p.s.WorkspaceTax(ctx, tid)
}

// WorkspaceTax returns the tenant's tax position (GET /v1/books/tax-regime and the TaxRegimes port).
func (s *service) WorkspaceTax(ctx context.Context, tid uuid.UUID) (contracts.WorkspaceTax, error) {
	out := contracts.WorkspaceTax{TenantID: tid, Warnings: []string{}}
	var c Company
	found := false
	err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		c, err = defaultCompany(ctx, tx)
		if isNoRows(err) {
			return nil
		}
		found = err == nil
		return err
	})
	if err != nil {
		return out, err
	}
	country := c.Country
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if prof, err := ws.Profile(ctx, tid); err == nil && prof.Country != "" {
			country = strings.ToUpper(prof.Country)
		} else if !found {
			return out, apperr.Unavailable("workspace_unavailable", "the workspace country is unknown").Wrap(err)
		}
	} else if !found {
		return out, apperr.Unavailable("workspace_unavailable", "the workspace country is unknown").Wrap(err)
	}
	if found && c.Country != country {
		out.Warnings = append(out.Warnings, fmt.Sprintf("The books company is in %s but the workspace is in %s; an operator must migrate the company's country.", c.Country, country))
	}
	c.Country = country
	ct := s.companyTaxOf(ctx, c)
	out.Country, out.Regime, out.Configured = country, ct.Regime, ct.Regime.Configured()
	out.RegistrationStatus, out.RegistrationID = ct.Status.Code, c.TaxID
	out.ChargesTax = ct.Regime.Configured() && ct.Status.ChargesTax
	out.PricesInclusive = ct.Regime.PricesInclusive
	out.DocumentTitle, out.TaxInvoice = ct.Regime.DocumentTitle(ct.Status.Code)
	if r, ok := ct.Regime.Rate(ct.Status.DefaultSalesCode); ok {
		out.DefaultSalesCode, out.DefaultSalesRateBps = r.Code, r.RateBps
	}
	if r, ok := ct.Regime.Rate(ct.Status.DefaultPurchaseCode); ok {
		out.DefaultPurchaseCode, out.DefaultPurchaseRateBps = r.Code, r.RateBps
	}
	out.Warnings = append(out.Warnings, ct.Regime.Warnings...)
	if ct.Regime.Configured() {
		if ct.Status.Code == "" {
			out.Warnings = append(out.Warnings, fmt.Sprintf("Declare your %s registration status (books company settings) so Owletly can title your invoices and apply the right default %s code.",
				ct.Regime.TaxName, ct.Regime.TaxName))
		} else if ct.Status.TaxInvoice && c.TaxID == "" {
			out.Warnings = append(out.Warnings, fmt.Sprintf("Add your %s: it must appear on every %s.", ct.Regime.Registration.IDLabel, ct.Regime.Invoice.TaxInvoiceTitle))
		}
		out.Warnings = append(out.Warnings, fmt.Sprintf("%s rates in Owletly are researched configuration, not tax advice; confirm them with a qualified adviser.", ct.Regime.TaxName))
	}
	return out, nil
}

// TaxRegimeView is GET /v1/books/tax-regime: the workspace's tax position plus the state of its books codes.
type TaxRegimeView struct {
	contracts.WorkspaceTax
	// Codes are the company's tax codes with their lock state; Drift lists codes whose stored rate differs from the
	// regime's rate in force today (an operator override changed it and books.tax_rate_switch has not moved the code
	// yet). A change dated later is not drift: the code shows it as scheduled_rate_bps / scheduled_from (BUG-1023).
	Codes []TaxCodeState `json:"codes"`
	Drift []TaxCodeState `json:"drift"`
}

// TaxCodeState is one books tax code against the regime.
type TaxCodeState struct {
	Tax
	InRegime      bool   `json:"in_regime"`
	Locked        bool   `json:"locked"`          // another country's code: can never be used
	RegimeRateBps *int   `json:"regime_rate_bps"` // the regime's rate in force today (nil when not a regime code)
	Confidence    string `json:"confidence,omitempty"`
	// ScheduledRateBps / ScheduledFrom: an operator's rate change dated after today (tax_rate_overrides with
	// effective_from); books.tax_rate_switch moves the stored code on that date (BUG-1023).
	ScheduledRateBps *int  `json:"scheduled_rate_bps,omitempty"`
	ScheduledFrom    *Date `json:"scheduled_from,omitempty"`
}

// TaxRegime returns the tax regime view.
func (s *service) TaxRegime(ctx context.Context, tid uuid.UUID) (TaxRegimeView, error) {
	out := TaxRegimeView{Codes: []TaxCodeState{}, Drift: []TaxCodeState{}}
	ws, err := s.WorkspaceTax(ctx, tid)
	if err != nil {
		return out, err
	}
	out.WorkspaceTax = ws
	// ws.Regime has today's rates (regimeOf materialises Regime.At(today), the day books.tax_rate_switch moves codes
	// by), so drift is against the rate in force; a change an operator dated later is read from the registry and
	// shown as scheduled, never as drift (BUG-1023)
	today := s.today()
	raw := s.taxRegistry(ctx).For(ws.Country)
	var scheduled []string
	err = s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		if err := s.ensureSeedCodes(ctx, tx, tid, c); err != nil {
			return err
		}
		list, err := listTaxes(ctx, tx, c.ID, true)
		if err != nil {
			return err
		}
		for _, t := range list {
			st := TaxCodeState{Tax: t, Locked: taxUsable(Company{Country: ws.Country}, t) != nil}
			if r, ok := ws.Regime.Rate(t.Code); ok && !st.Locked {
				bps := r.BpsOn(today.String())
				st.InRegime, st.RegimeRateBps, st.Confidence = true, &bps, r.Confidence
				if next, ok := raw.Rate(t.Code); ok && next.RateBps != bps {
					if from, err := ParseDate(next.EffectiveFrom); err == nil && today.Before(from) {
						st.ScheduledRateBps, st.ScheduledFrom = &next.RateBps, &from
						if t.ArchivedAt == nil {
							scheduled = append(scheduled, fmt.Sprintf("%s from %s to %s on %s", t.Code, pct(bps), pct(next.RateBps), from.Time().Format("2 January 2006")))
						}
					}
				}
				if bps != t.RateBps && t.ArchivedAt == nil {
					out.Drift = append(out.Drift, st)
				}
			}
			out.Codes = append(out.Codes, st)
		}
		return nil
	})
	if len(scheduled) > 0 {
		out.Warnings = append(out.Warnings, "A statutory rate change is scheduled: "+strings.Join(scheduled, "; ")+
			". Owletly moves these tax codes in your books to the new rate automatically on that date; you do not need to edit them.")
	}
	if len(out.Drift) > 0 {
		// no manual migration is promised any more (BUG-0555): every rate change is dated and books.tax_rate_switch
		// moves the stored codes within the hour of its date; a drift that stays is an operator's undated override
		out.Warnings = append(out.Warnings, "Some tax codes in your books do not match the rate in force yet. Owletly moves them to the "+
			"new rate automatically within the hour of a rate change; you do not need to edit them. If this message stays, contact Owletly support.")
	}
	return out, err
}

// --- company tax registration ----------------------------------------------------------------------------------

// CompanyTaxPatch edits the books company's tax registration (PATCH /v1/books/company). The status must be one of
// the company country's regime (country lock); the registration id is validated loosely (never on format alone).
type CompanyTaxPatch struct {
	LegalName *string `json:"legal_name"`
	TaxID     *string `json:"tax_id"`
	TaxStatus *string `json:"tax_status" ts:"'' | 'below_enlistment' | 'enlisted_turnover_tax' | 'not_registered' | 'registered_gst' | 'registered_startup_exempt' | 'registered_vat'"`
	Address   *string `json:"address"`
}

// UpdateCompanyTax updates the company's tax registration (audited).
func (s *service) UpdateCompanyTax(ctx context.Context, tid uuid.UUID, p CompanyTaxPatch) (CompanyView, error) {
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, uuid.Nil)
		if err != nil {
			return err
		}
		before := c
		var fes []apperr.FieldError
		if p.LegalName != nil {
			if c.LegalName = strings.TrimSpace(*p.LegalName); len(c.LegalName) > 200 {
				fes = append(fes, apperr.Field("legal_name", "too_long", "max 200 characters"))
			}
		}
		if p.Address != nil {
			if c.Address = strings.TrimSpace(*p.Address); len(c.Address) > 500 {
				fes = append(fes, apperr.Field("address", "too_long", "max 500 characters"))
			}
		}
		if p.TaxID != nil {
			if c.TaxID = strings.TrimSpace(*p.TaxID); len(c.TaxID) > 40 {
				fes = append(fes, apperr.Field("tax_id", "too_long", "max 40 characters"))
			}
		}
		r := s.regimeOf(ctx, c)
		if p.TaxStatus != nil {
			c.TaxStatus = strings.TrimSpace(*p.TaxStatus)
			if err := r.ValidateStatus(c.TaxStatus); err != nil {
				fes = append(fes, apperr.From(err).Fields...)
			}
		}
		if len(fes) > 0 {
			return apperr.Invalid("invalid company tax registration", fes...)
		}
		if _, err := tx.Exec(ctx, `UPDATE books.companies SET legal_name=$2, tax_id=$3, tax_status=$4, address=$5, updated_at=$6 WHERE id=$1`,
			c.ID, c.LegalName, c.TaxID, c.TaxStatus, c.Address, s.now()); err != nil {
			return mapPgErr(err)
		}
		return s.audit(ctx, tx, "books.company.tax_updated", "books.company", c.ID.String(),
			map[string]any{"tax_status": before.TaxStatus, "tax_id": before.TaxID, "legal_name": before.LegalName},
			map[string]any{"tax_status": c.TaxStatus, "tax_id": c.TaxID, "legal_name": c.LegalName, "regime": r.Code})
	})
	if err != nil {
		return CompanyView{}, err
	}
	return s.GetCompany(ctx, tid)
}

// --- the tax document block of an invoice -------------------------------------------------------------------------

// TaxDocument is the regime's document view of a customer invoice or credit note (invoice JSON "tax_document"):
// the title and form the regime requires, issuer and buyer tax identity, totals per rate and what is missing.
// Not tax advice: the rules come from researched configuration (taxpack) and must be confirmed by an adviser.
type TaxDocument struct {
	Regime        string `json:"regime"`
	Country       string `json:"country"`
	RegimeVersion string `json:"regime_version"`
	TaxName       string `json:"tax_name"`
	Title         string `json:"title"`
	TitleLocal    string `json:"title_local,omitempty"`
	Form          string `json:"form,omitempty"`
	TaxInvoice    bool   `json:"tax_invoice"`
	Issuer        struct {
		Name               string `json:"name"`
		LegalName          string `json:"legal_name"`
		Address            string `json:"address"`
		RegistrationLabel  string `json:"registration_label"`
		RegistrationID     string `json:"registration_id"`
		RegistrationStatus string `json:"registration_status"`
	} `json:"issuer"`
	Buyer struct {
		Name string `json:"name"`
		// TaxID is the buyer's BIN / ABN (B2B); DetailsRequired when the total crosses the regime threshold.
		TaxID           string `json:"tax_id"`
		DetailsRequired bool   `json:"details_required"`
	} `json:"buyer"`
	PricesInclusive bool               `json:"prices_inclusive"`
	Rates           []TaxDocRate       `json:"rates"`
	RequiredFields  []string           `json:"required_fields"`
	Missing         []string           `json:"missing"`
	Footer          string             `json:"footer,omitempty"`
	Warnings        []string           `json:"warnings"`
	Provenance      taxpack.Provenance `json:"provenance"`
}

// TaxDocRate is a document's base and tax per rate code.
type TaxDocRate struct {
	Code      string `json:"code"`
	RateBps   int    `json:"rate_bps"`
	NetMinor  int64  `json:"net_minor"`
	TaxMinor  int64  `json:"tax_minor"`
	Label     string `json:"label"`
	Treatment string `json:"treatment,omitempty"`
}

// taxDocument builds the tax_document block for a sales document (nil for vendor bills).
func (s *service) taxDocument(ctx context.Context, c Company, v Invoice) *TaxDocument {
	if !IsSales(v.Kind) {
		return nil
	}
	country := c.Country
	if v.TaxCountry != "" {
		country = v.TaxCountry // the snapshot it was issued under wins (C-LOCK-3)
	}
	r := s.taxRegistry(ctx).For(country).At(v.IssueDate.String())
	st, ok := r.RegStatus(c.TaxStatus)
	if !ok || country != c.Country {
		st, _ = r.RegStatus("")
	}
	d := &TaxDocument{Regime: r.Code, Country: country, RegimeVersion: r.Version, TaxName: orDefault(r.TaxName, "Tax"),
		PricesInclusive: v.TaxInclusive, Rates: []TaxDocRate{}, Missing: []string{}, Warnings: slices.Clone(r.Warnings),
		RequiredFields: slices.Clone(r.Invoice.RequiredFields), Footer: r.Footer(), Provenance: r.Invoice.Provenance}
	if d.Warnings == nil {
		d.Warnings = []string{}
	}
	if d.RequiredFields == nil {
		d.RequiredFields = []string{}
	}
	d.Title, d.TaxInvoice = r.DocumentTitle(st.Code)
	if d.TaxInvoice {
		d.TitleLocal, d.Form = r.Invoice.TaxInvoiceTitleLocal, r.Invoice.Form
	}
	if v.Kind == KindOutRefund {
		d.Title, d.TitleLocal = "Credit Note", ""
		if d.TaxInvoice && r.Invoice.CreditNoteForm != "" {
			d.Form = r.Invoice.CreditNoteForm
		} else {
			d.Form = ""
		}
	}
	d.Issuer.Name, d.Issuer.LegalName, d.Issuer.Address = c.Name, c.LegalName, c.Address
	d.Issuer.RegistrationLabel, d.Issuer.RegistrationID, d.Issuer.RegistrationStatus = r.Registration.IDLabel, c.TaxID, st.Code
	d.Buyer.Name, d.Buyer.TaxID = v.PartnerName, v.BuyerTaxID
	// thresholds are in the regime currency: only compare documents in that currency
	if r.Currency == "" || v.Currency == r.Currency {
		d.Buyer.DetailsRequired = d.TaxInvoice && r.Invoice.BuyerDetailsRequired(v.TotalMinor)
	}
	idx := map[string]int{}
	for _, l := range v.Lines {
		k := l.TaxCode
		i, ok := idx[k]
		if !ok {
			i = len(d.Rates)
			idx[k] = i
			label := "untaxed"
			treatment := ""
			if rate, ok := r.Rate(k); ok {
				label, treatment = rate.Name, rate.Treatment
			} else if k != "" {
				label = fmt.Sprintf("%s %s", d.TaxName, taxpack.PercentLabel(l.TaxRateBps))
			}
			d.Rates = append(d.Rates, TaxDocRate{Code: k, RateBps: l.TaxRateBps, Label: label, Treatment: treatment})
		}
		d.Rates[i].NetMinor += l.NetMinor
		d.Rates[i].TaxMinor += l.TaxMinor
	}
	if d.TaxInvoice {
		if c.TaxID == "" {
			d.Missing = append(d.Missing, "issuer "+r.Registration.IDLabel)
		}
		if c.Address == "" {
			d.Missing = append(d.Missing, "issuer address")
		}
		if d.Buyer.DetailsRequired {
			if v.PartnerName == "" {
				d.Missing = append(d.Missing, "buyer name")
			}
			if v.BuyerTaxID == "" {
				d.Missing = append(d.Missing, "buyer "+r.Registration.IDLabel)
			}
		}
	}
	if r.Configured() && st.Code == "" {
		d.Warnings = append(d.Warnings, fmt.Sprintf("Registration status not declared: this document is a plain %s, not a %s.",
			strings.ToLower(d.Title), r.Invoice.TaxInvoiceTitle))
	}
	if r.Configured() && !st.ChargesTax && v.TaxMinor > 0 {
		d.Warnings = append(d.Warnings, fmt.Sprintf("The business declared it does not charge %s but this document carries %s.", d.TaxName, d.TaxName))
	}
	return d
}
