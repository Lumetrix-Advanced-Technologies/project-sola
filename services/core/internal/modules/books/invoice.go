package books

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// InvoiceInput creates a draft invoice, credit note or vendor bill (POST /invoices), or replaces a draft
// (PATCH /invoices/{id}).
type InvoiceInput struct {
	Kind            InvoiceKind        `json:"kind"`
	CompanyID       *uuid.UUID         `json:"company_id" ts:"null"`
	ContactID       *uuid.UUID         `json:"contact_id" ts:"null"`
	SupplierID      *uuid.UUID         `json:"supplier_id" ts:"null"`
	PartnerName     string             `json:"partner_name"`
	OrderID         *uuid.UUID         `json:"order_id" ts:"null"`
	OrderNumber     string             `json:"order_number"`
	OriginInvoiceID *uuid.UUID         `json:"origin_invoice_id" ts:"null"`
	IssueDate       Date               `json:"issue_date"`
	DueDate         Date               `json:"due_date"`
	Currency        string             `json:"currency"`
	FXRate          Rate               `json:"fx_rate"`
	TaxInclusive    *bool              `json:"tax_inclusive"`
	Ref             string             `json:"ref"`
	Notes           string             `json:"notes"`
	Lines           []InvoiceLineInput `json:"lines" ts:"!"`
	Post            bool               `json:"post"`
	// BuyerTaxID is the customer's BIN / ABN (B2B tax invoices; Mushak-6.3 above Tk 25,000, AU A$1,000 or more).
	BuyerTaxID string `json:"buyer_tax_id"`
	// BranchID is the branch the invoice and its entry belong to; nil = the origin invoice's, else the default branch (beta B1).
	BranchID *uuid.UUID `json:"branch_id" ts:"-"`

	sourceModule string
	sourceRef    string
	automated    bool
}

// InvoiceLineInput is one invoice line. Omitting tax_code applies the default tax of the scope (setting
// default_sales_tax_bps / default_purchase_tax_bps); tax_code "" means untaxed.
type InvoiceLineInput struct {
	Kind           string     `json:"kind" ts:"'delivery' | 'other' | 'product' | 'service'"`
	ProductID      *uuid.UUID `json:"product_id" ts:"null"`
	SKU            string     `json:"sku"`
	Description    string     `json:"description"`
	Qty            qty.Qty    `json:"qty" ts:"QtyInput"`
	UnitPriceMinor int64      `json:"unit_price_minor" ts:"!"`
	DiscountMinor  int64      `json:"discount_minor"`
	TaxCode        *string    `json:"tax_code" ts:"null"`
	TaxID          *uuid.UUID `json:"tax_id" ts:"null"`
	AccountCode    string     `json:"account_code"`
	AccountID      *uuid.UUID `json:"account_id" ts:"null"`
	UnitCostMinor  *int64     `json:"unit_cost_minor" ts:"null"`

	// fixed carries net/tax computed elsewhere (sales order lines, credit-note mirrors) — not re-priced.
	fixed   *LineCalc
	fixedBp int
	// fixedTax pins the tax of a fixed line (credit-note mirrors); fixedTaxSet with a nil fixedTax = untaxed.
	fixedTax    *uuid.UUID
	fixedTaxSet bool
}

func taxScope(kind string) string {
	if IsSales(kind) {
		return "sales"
	}
	return "purchase"
}

func journalForKind(kind string) string {
	if IsSales(kind) {
		return "SAL"
	}
	return "PUR"
}

func sourceTypeForKind(kind string) string {
	switch kind {
	case KindOutRefund:
		return "credit_note"
	case KindInInvoice:
		return "bill"
	case KindInRefund:
		return "bill_refund"
	}
	return "invoice"
}

// resolveLines prices lines and resolves their accounts and taxes.
func (s *service) resolveLines(ctx context.Context, tx pgx.Tx, c Company, st Settings, kind string, inclusive bool,
	in []InvoiceLineInput) ([]InvoiceLine, CalcTotals, error) {
	var tot CalcTotals
	if len(in) == 0 {
		return nil, tot, apperr.Invalid("invalid invoice", apperr.Field("lines", "required", "at least one line is required"))
	}
	if len(in) > maxInvoiceLines {
		return nil, tot, apperr.Invalid("invalid invoice", apperr.Field("lines", "too_many", fmt.Sprintf("at most %d lines", maxInvoiceLines)))
	}
	scope := taxScope(kind)
	ct := s.companyTaxOf(ctx, c)
	var fes []apperr.FieldError
	out := make([]InvoiceLine, len(in))
	taxCache := map[string]*Tax{}
	getTax := func(code string) (*Tax, error) {
		if t, ok := taxCache[code]; ok {
			return t, nil
		}
		t, err := taxByCode(ctx, tx, c.ID, code)
		if err != nil {
			return nil, err
		}
		taxCache[code] = &t
		return &t, nil
	}
	var calcIn []LineCalcInput
	var calcIdx []int
	for i, l := range in {
		f := fmt.Sprintf("lines[%d]", i)
		kindL := orDefault(strings.TrimSpace(l.Kind), "product")
		if kindL != "product" && kindL != "service" && kindL != "delivery" && kindL != "other" {
			fes = append(fes, apperr.Field(f+".kind", "invalid", "product, service, delivery or other"))
			continue
		}
		q := l.Qty
		if q == 0 {
			q = qty.Int(1)
		}
		if q < 0 {
			fes = append(fes, apperr.Field(f+".qty", "invalid", "quantity must be positive"))
			continue
		}
		// account
		var acc Account
		var err error
		switch {
		case l.AccountID != nil:
			acc, err = accountByID(ctx, tx, *l.AccountID)
		case strings.TrimSpace(l.AccountCode) != "":
			acc, err = accountByCode(ctx, tx, c.ID, strings.TrimSpace(l.AccountCode))
		default:
			acc, err = accountByCode(ctx, tx, c.ID, defaultLineAccount(st, kind, kindL, l.ProductID != nil))
		}
		if err != nil || acc.CompanyID != c.ID {
			fes = append(fes, apperr.Field(f+".account_code", "account_missing", "account does not exist"))
			continue
		}
		if acc.ArchivedAt != nil {
			fes = append(fes, apperr.Field(f+".account_code", "account_archived", fmt.Sprintf("account %s is archived", acc.Code)))
			continue
		}
		// tax (country-locked: only the company country's codes, tax.go)
		var tax *Tax
		switch {
		case l.fixed != nil && l.fixedTaxSet:
			if l.fixedTax != nil {
				t, err := taxByID(ctx, tx, *l.fixedTax)
				if err != nil {
					return nil, tot, err
				}
				tax = &t
				if taxUsable(c, t) != nil {
					// a credit note of a document issued before the country lock with another country's code (BD VAT
					// seeded into an AU workspace): credit it under the company regime's code for the same rate
					var sub *Tax
					if t.RateBps > 0 {
						sub, err = s.ensureTaxForRate(ctx, tx, c, ct.Regime, scope, t.RateBps)
					} else if z, ok, zerr := s.zeroRateTax(ctx, tx, c, ct.Regime, scope); zerr != nil {
						err = zerr
					} else if ok {
						sub = &z
					}
					if err != nil {
						return nil, tot, err
					}
					s.d.Log.Warn("books: credit note re-codes a locked tax", "code", t.Code, "country", c.Country)
					tax = sub
					if sub != nil {
						id := sub.ID
						in[i].fixedTax = &id
					} else {
						in[i].fixedTax = nil
					}
				}
			}
		case l.fixed != nil:
			if l.fixedBp > 0 || l.fixed.TaxMinor > 0 {
				t, err := s.ensureTaxForRate(ctx, tx, c, ct.Regime, scope, l.fixedBp)
				if err != nil {
					return nil, tot, err
				}
				tax = t
			} else if t, ok, err := s.untaxedLineTax(ctx, tx, c, ct, scope); err != nil {
				return nil, tot, err
			} else if ok {
				tax = &t
			}
		case l.TaxID != nil:
			t, err := taxByID(ctx, tx, *l.TaxID)
			if err != nil {
				fes = append(fes, apperr.Field(f+".tax_id", "tax_missing", "tax does not exist"))
				continue
			}
			tax = &t
		case l.TaxCode != nil:
			code := strings.ToUpper(strings.TrimSpace(*l.TaxCode))
			if code != "" {
				t, err := getTax(code)
				if err != nil {
					if owner, ok := taxpack.CountryOfCode(code); ok && owner != c.Country {
						return nil, tot, taxLocked(c, Tax{Code: code, Country: owner}).WithMeta("field", f+".tax_code")
					}
					fes = append(fes, apperr.Field(f+".tax_code", "tax_missing", fmt.Sprintf("tax %s does not exist", code)))
					continue
				}
				tax = t
			}
		default:
			t, err := s.defaultTax(ctx, tx, c, ct, st, scope)
			if err != nil {
				return nil, tot, err
			}
			tax = t
		}
		if tax != nil {
			if err := taxUsable(c, *tax); err != nil {
				return nil, tot, apperr.From(err).WithMeta("field", f+".tax_code")
			}
			if l.fixed == nil {
				if err := checkSalesTaxAllowed(ct, *tax); err != nil {
					return nil, tot, apperr.From(err).WithMeta("field", f+".tax_code")
				}
			}
		}
		if tax != nil && !l.fixedTaxSet {
			if tax.Scope != scope {
				fes = append(fes, apperr.Field(f+".tax_code", "tax_scope", fmt.Sprintf("tax %s is a %s tax", tax.Code, tax.Scope)))
				continue
			}
			if tax.ArchivedAt != nil {
				fes = append(fes, apperr.Field(f+".tax_code", "tax_archived", fmt.Sprintf("tax %s is archived", tax.Code)))
				continue
			}
		}
		if l.UnitPriceMinor < 0 || l.DiscountMinor < 0 {
			fes = append(fes, apperr.Field(f, "negative", "amounts must not be negative"))
			continue
		}
		il := InvoiceLine{ID: ids.New(), LineNo: i + 1, Kind: kindL, ProductID: l.ProductID, SKU: truncate(l.SKU, 64),
			Description: truncate(l.Description, 500), Qty: q, UnitPriceMinor: l.UnitPriceMinor, DiscountMinor: l.DiscountMinor,
			AccountID: acc.ID, AccountCode: acc.Code, UnitCostMinor: l.UnitCostMinor}
		if tax != nil {
			il.TaxID, il.TaxCode, il.TaxRateBps = &tax.ID, tax.Code, tax.RateBps
		}
		if l.fixed != nil {
			if l.fixed.NetMinor < 0 || l.fixed.TaxMinor < 0 {
				fes = append(fes, apperr.Field(f, "negative", "amounts must not be negative"))
				continue
			}
			if l.fixedBp > 0 {
				il.TaxRateBps = l.fixedBp
			}
			il.NetMinor, il.TaxMinor = l.fixed.NetMinor, l.fixed.TaxMinor
			il.TotalMinor = il.NetMinor + il.TaxMinor
		} else {
			calcIn = append(calcIn, LineCalcInput{Qty: q, UnitPriceMinor: l.UnitPriceMinor, DiscountMinor: l.DiscountMinor,
				RateBps: il.TaxRateBps, TaxKey: il.TaxCode})
			calcIdx = append(calcIdx, i)
		}
		out[i] = il
	}
	if len(fes) > 0 {
		return nil, tot, apperr.Invalid("invalid invoice", fes...)
	}
	if len(calcIn) > 0 {
		// rounding follows the regime (AU: total invoice rule) unless an operator chose tax_rounding
		mode := st.TaxRounding
		if ct.Regime.Rounding.Level == taxpack.LevelPerDocument && !s.settingChosen(ctx, db.CurrentTenant(tx), "tax_rounding") {
			mode = RoundGlobal
		}
		calc, err := ComputeLines(calcIn, inclusive, mode)
		if err != nil {
			return nil, tot, apperr.Invalid("invalid invoice", apperr.Field("lines", "invalid", err.Error()))
		}
		for j, i := range calcIdx {
			out[i].NetMinor, out[i].TaxMinor, out[i].TotalMinor = calc.Lines[j].NetMinor, calc.Lines[j].TaxMinor, calc.Lines[j].TotalMinor
		}
	}
	for _, l := range out {
		tot.SubtotalMinor += l.NetMinor
		tot.TaxMinor += l.TaxMinor
		tot.DiscountMinor += l.DiscountMinor
	}
	tot.TotalMinor = tot.SubtotalMinor + tot.TaxMinor
	return out, tot, nil
}

// defaultLineAccount picks the income/expense account of a line without an explicit account.
func defaultLineAccount(st Settings, kind, lineKind string, hasProduct bool) string {
	if IsSales(kind) {
		if lineKind == "delivery" {
			return st.Accounts.DeliveryIncome
		}
		return st.Accounts.Revenue
	}
	if lineKind == "delivery" {
		return st.Accounts.DeliveryExpense
	}
	if hasProduct {
		return st.Accounts.Inventory
	}
	return "6900"
}

// untaxedLineTax is the code of an untaxed order line (0 %, no tax) for the company's declared status: a status that
// charges no tax (AU not registered, BD below enlistment / turnover tax) makes no supply under the regime — no code
// at all, never GST_FREE / VATEX (C-AU-4) — except a status whose own default code is a 0 % code (BD registered
// startup: VATEX, exempt supplies it reports). Otherwise the regime's 0 % code (zeroRateTax). Adversarial review
// 2026-12-02.
func (s *service) untaxedLineTax(ctx context.Context, tx pgx.Tx, c Company, ct companyTax, scope string) (Tax, bool, error) {
	if scope == taxpack.ScopeSales && ct.Status.Code != "" && !ct.Status.ChargesTax {
		rate, ok := ct.Regime.Rate(ct.Status.DefaultSalesCode)
		if !ok || rate.RateBps != 0 {
			return Tax{}, false, nil
		}
		t, err := taxByCode(ctx, tx, c.ID, rate.Code)
		if apperr.HasCode(err, "tax_missing") {
			if _, err := s.insertRegimeTax(ctx, tx, db.CurrentTenant(tx), c, rate); err != nil {
				return Tax{}, false, err
			}
			t, err = taxByCode(ctx, tx, c.ID, rate.Code)
		}
		if err != nil {
			return Tax{}, false, err
		}
		return t, t.ArchivedAt == nil && taxUsable(c, t) == nil, nil
	}
	return s.zeroRateTax(ctx, tx, c, ct.Regime, scope)
}

// zeroRateTax returns the regime's 0 % code of a scope for untaxed order lines (BD VATEX / VATEXP, AU GST_FREE /
// GST_FREE_P), provisioning it from the regime when the company lacks it; none for UNCONFIGURED regimes.
func (s *service) zeroRateTax(ctx context.Context, tx pgx.Tx, c Company, r taxpack.Regime, scope string) (Tax, bool, error) {
	rate, ok := r.CodeForRate(scope, 0)
	if !ok {
		return Tax{}, false, nil
	}
	t, err := taxByCode(ctx, tx, c.ID, rate.Code)
	if apperr.HasCode(err, "tax_missing") {
		if _, err := s.insertRegimeTax(ctx, tx, db.CurrentTenant(tx), c, rate); err != nil {
			return Tax{}, false, err
		}
		t, err = taxByCode(ctx, tx, c.ID, rate.Code)
	}
	if err != nil {
		return Tax{}, false, err
	}
	return t, t.ArchivedAt == nil && taxUsable(c, t) == nil, nil
}

// defaultTax is the tax of a line that names none. A declared registration status picks the regime's default code
// (none for statuses that charge no tax); an undeclared one keeps the settings default rate (default_sales_tax_bps /
// default_purchase_tax_bps) among the company country's codes. UNCONFIGURED regimes apply no tax.
func (s *service) defaultTax(ctx context.Context, tx pgx.Tx, c Company, ct companyTax, st Settings, scope string) (*Tax, error) {
	if !ct.Regime.Configured() {
		return nil, nil
	}
	if ct.Status.Code != "" {
		code := ct.Status.DefaultSalesCode
		if scope == taxpack.ScopePurchase {
			code = ct.Status.DefaultPurchaseCode
		}
		rate, ok := ct.Regime.Rate(code)
		if !ok {
			return nil, nil
		}
		t, err := taxByCode(ctx, tx, c.ID, code)
		if apperr.HasCode(err, "tax_missing") {
			if _, err := s.insertRegimeTax(ctx, tx, db.CurrentTenant(tx), c, rate); err != nil {
				return nil, err
			}
			t, err = taxByCode(ctx, tx, c.ID, code)
		}
		if err != nil {
			return nil, err
		}
		if t.ArchivedAt != nil {
			return nil, nil
		}
		return &t, nil
	}
	bp := st.DefaultSalesTaxBps
	if scope == taxpack.ScopePurchase {
		bp = st.DefaultPurchaseTaxBps
	}
	if bp <= 0 {
		return nil, nil
	}
	t, ok, err := taxByRate(ctx, tx, c.ID, scope, bp)
	if err != nil || !ok {
		return nil, err
	}
	return &t, nil
}

// ensureTaxForRate returns the active tax of scope with rateBps for an order line (order invoices must never fail on
// a missing tax): an existing code of the company's country, else the regime's code for that rate (provisioned),
// else a custom code named after the regime's tax ("VAT10", "GST15", "TAX5") in the company's country.
func (s *service) ensureTaxForRate(ctx context.Context, tx pgx.Tx, c Company, r taxpack.Regime, scope string, rateBps int) (*Tax, error) {
	if rateBps <= 0 {
		return nil, nil
	}
	if t, ok, err := taxByRate(ctx, tx, c.ID, scope, rateBps); err != nil {
		return nil, err
	} else if ok {
		return &t, nil
	}
	if rate, ok := r.CodeForRate(scope, rateBps); ok {
		t, err := taxByCode(ctx, tx, c.ID, rate.Code)
		if apperr.HasCode(err, "tax_missing") {
			if _, err := s.insertRegimeTax(ctx, tx, db.CurrentTenant(tx), c, rate); err != nil {
				return nil, err
			}
			t, err = taxByCode(ctx, tx, c.ID, rate.Code)
		}
		if err != nil {
			return nil, err
		}
		if t.ArchivedAt == nil && t.RateBps == rateBps {
			return &t, nil
		}
	}
	prefix := strings.ToUpper(orDefault(r.TaxName, "TAX"))
	code := fmt.Sprintf("%s%d", prefix, rateBps/100)
	if rateBps%100 != 0 {
		code = fmt.Sprintf("%s%d_%02d", prefix, rateBps/100, rateBps%100)
	}
	if scope == "purchase" {
		code += "P"
	}
	acct := "2210"
	if scope == "purchase" {
		acct = "1170"
	}
	if st, err := s.settings(ctx, db.CurrentTenant(tx)); err == nil {
		acct = st.Accounts.VATOutput
		if scope == "purchase" {
			acct = st.Accounts.VATInput
		}
	}
	s.d.Log.Warn("books: order rate is not a code of the regime; creating a custom tax code", "regime", r.Code, "code", code, "rate_bps", rateBps)
	if _, err := tx.Exec(ctx, `INSERT INTO books.taxes (id, tenant_id, company_id, code, name, rate_bps, scope, account_id, country, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,(SELECT id FROM books.accounts WHERE company_id=$3 AND code=$8),$9,$10,$10)
		ON CONFLICT (tenant_id, company_id, code) DO NOTHING`,
		ids.New(), db.CurrentTenant(tx), c.ID, code, fmt.Sprintf("%s %s", orDefault(r.TaxName, "Tax"), taxpack.PercentLabel(rateBps)),
		rateBps, scope, acct, c.Country, s.now()); err != nil {
		return nil, mapPgErr(err)
	}
	t, err := taxByCode(ctx, tx, c.ID, code)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// CreateInvoice creates a draft (and posts it when in.Post).
func (s *service) CreateInvoice(ctx context.Context, tid uuid.UUID, in InvoiceInput) (Invoice, error) {
	var out Invoice
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, _, err = s.createInvoiceTx(ctx, tx, tid, in)
		return err
	})
	return out, err
}

// createInvoiceTx creates a draft invoice (idempotent on in.sourceRef) and posts it when in.Post.
func (s *service) createInvoiceTx(ctx context.Context, tx pgx.Tx, tid uuid.UUID, in InvoiceInput) (Invoice, bool, error) {
	in.Kind = strings.TrimSpace(in.Kind)
	if in.Kind == "" {
		in.Kind = KindOutInvoice
	}
	if in.sourceModule == "" {
		in.sourceModule = sourceBooks
	}
	if in.sourceRef != "" {
		if v, ok, err := invoiceBySource(ctx, tx, in.sourceModule, in.sourceRef); err != nil || ok {
			if ok {
				v.Lines, err = invoiceLines(ctx, tx, v.ID)
			}
			return v, ok, err
		}
	}
	if !ValidKind(in.Kind) {
		return Invoice{}, false, apperr.Invalid("invalid invoice", apperr.Field("kind", "invalid", "out_invoice, out_refund, in_invoice or in_refund"))
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return Invoice{}, false, err
	}
	var companyID uuid.UUID
	if in.CompanyID != nil {
		companyID = *in.CompanyID
	}
	c, err := s.company(ctx, tx, tid, companyID)
	if err != nil {
		return Invoice{}, false, err
	}
	v, err := s.buildInvoice(ctx, tx, tid, c, st, in)
	if err != nil {
		return Invoice{}, false, err
	}
	if err := insertInvoice(ctx, tx, tid, v, s.now()); err != nil {
		return Invoice{}, false, err
	}
	if err := insertInvoiceLines(ctx, tx, tid, v.ID, v.Lines, s.now()); err != nil {
		return Invoice{}, false, err
	}
	if !in.automated {
		if err := s.audit(ctx, tx, "books.invoice.created", "books.invoice", v.ID.String(), nil,
			map[string]any{"kind": v.Kind, "total_minor": v.TotalMinor, "partner": v.PartnerName}); err != nil {
			return Invoice{}, false, err
		}
	}
	if in.Post {
		v, err = s.postInvoiceTx(ctx, tx, tid, v.ID, in.automated)
		return v, false, err
	}
	return s.loadInvoice(ctx, tx, v.ID)
}

func (s *service) loadInvoice(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Invoice, bool, error) {
	v, err := invoiceByID(ctx, tx, id, false)
	if err != nil {
		return v, false, err
	}
	if v.Lines, err = invoiceLines(ctx, tx, id); err != nil {
		return v, false, err
	}
	if v.Allocations, err = allocationsOf(ctx, tx, id, false); err != nil {
		return v, false, err
	}
	if IsSales(v.Kind) {
		c, err := companyByID(ctx, tx, v.CompanyID)
		if err != nil {
			return v, false, err
		}
		v.TaxDocument = s.taxDocument(ctx, c, v)
	}
	return v, false, nil
}

// buildInvoice validates the header and prices the lines.
func (s *service) buildInvoice(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c Company, st Settings, in InvoiceInput) (Invoice, error) {
	var fes []apperr.FieldError
	if IsSales(in.Kind) && in.SupplierID != nil {
		fes = append(fes, apperr.Field("supplier_id", "not_allowed", "customer documents take contact_id"))
	}
	if in.OriginInvoiceID != nil && !IsRefund(in.Kind) {
		fes = append(fes, apperr.Field("origin_invoice_id", "not_allowed", "only credit notes reference an origin invoice"))
	}
	if len(in.Ref) > 200 || len(in.Notes) > 2000 || len(in.PartnerName) > 200 {
		fes = append(fes, apperr.Field("ref", "too_long", "ref ≤ 200, notes ≤ 2000, partner_name ≤ 200 characters"))
	}
	if in.BuyerTaxID = strings.TrimSpace(in.BuyerTaxID); len(in.BuyerTaxID) > 40 {
		fes = append(fes, apperr.Field("buyer_tax_id", "too_long", "max 40 characters"))
	}
	if len(fes) > 0 {
		return Invoice{}, apperr.Invalid("invalid invoice", fes...)
	}
	if in.OriginInvoiceID != nil {
		o, err := invoiceByID(ctx, tx, *in.OriginInvoiceID, false)
		if err != nil {
			return Invoice{}, err
		}
		if (in.Kind == KindOutRefund) != (o.Kind == KindOutInvoice) || o.State == InvDraft || o.State == InvCancelled {
			return Invoice{}, apperr.Invalid("invalid credit note", apperr.Field("origin_invoice_id", "invalid", "origin must be a posted invoice of the matching kind"))
		}
		if in.ContactID == nil {
			in.ContactID = o.ContactID
		}
		if in.SupplierID == nil {
			in.SupplierID = o.SupplierID
		}
		if in.PartnerName == "" {
			in.PartnerName = o.PartnerName
		}
		if in.BuyerTaxID == "" {
			in.BuyerTaxID = o.BuyerTaxID
		}
		if in.OrderID == nil {
			in.OrderID, in.OrderNumber = o.OrderID, o.OrderNumber
		}
		if in.BranchID == nil { // a credit note is reported where its invoice was
			in.BranchID = &o.BranchID
		}
		if in.Currency == "" {
			in.Currency = o.Currency
		}
		if !strings.EqualFold(strings.TrimSpace(in.Currency), o.Currency) {
			return Invoice{}, apperr.Invalid("invalid credit note", apperr.Field("currency", "mismatch",
				fmt.Sprintf("a credit note is in its invoice's currency (%s)", o.Currency)))
		}
		if in.FXRate == 0 { // credited at the invoice's rate, so it clears the invoice's AR/AP exactly
			in.FXRate = o.FXRate
		}
	}
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	if cur == "" {
		cur = c.BaseCurrency
	}
	if !currencyRe.MatchString(cur) {
		return Invoice{}, apperr.Invalid("invalid invoice", apperr.Field("currency", "invalid", "ISO 4217 code"))
	}
	rate := RateOne
	if cur != c.BaseCurrency {
		if !s.d.Flags.Enabled(ctx, tid, FlagMultiCurrency) {
			return Invoice{}, ErrMultiCurrency
		}
		rate = in.FXRate // 0 → books.fx_rates on the issue date (below)
	}
	inclusive := false
	if in.TaxInclusive != nil {
		inclusive = *in.TaxInclusive
	} else if IsSales(in.Kind) {
		inclusive = st.VATInclusivePrices
	}
	lines, tot, err := s.resolveLines(ctx, tx, c, st, in.Kind, inclusive, in.Lines)
	if err != nil {
		return Invoice{}, err
	}
	issue := in.IssueDate
	if issue.IsZero() {
		issue = s.today()
	}
	due := in.DueDate
	if due.IsZero() {
		days := st.InvoiceDueDays
		if !IsSales(in.Kind) {
			days = st.BillDueDays
		}
		due = issue.AddDays(days)
	}
	if due.Before(issue) {
		return Invoice{}, apperr.Invalid("invalid invoice", apperr.Field("due_date", "before_issue", "due date is before the issue date"))
	}
	if cur != c.BaseCurrency && rate == 0 {
		// fix the rate on the document now (books.fx_rates on the issue date): fx_rate is NOT NULL, so a draft cannot
		// carry "unknown" — storing 1 would post a foreign invoice 1:1 into the base currency.
		r, ok, err := rateOn(ctx, tx, cur, c.BaseCurrency, issue)
		if err != nil {
			return Invoice{}, err
		}
		if !ok {
			return Invoice{}, ErrNoFXRate.WithMessage("no %s→%s rate on or before %s (add one under /fx-rates or pass fx_rate)", cur, c.BaseCurrency, issue)
		}
		rate = r
	}
	v := Invoice{ID: ids.New(), CompanyID: c.ID, Kind: in.Kind, State: InvDraft, ContactID: in.ContactID, SupplierID: in.SupplierID,
		PartnerName: strings.TrimSpace(in.PartnerName), OrderID: in.OrderID, OrderNumber: truncate(in.OrderNumber, 60),
		OriginInvoiceID: in.OriginInvoiceID, IssueDate: issue, DueDate: due, Currency: cur, FXRate: rate, TaxInclusive: inclusive,
		SubtotalMinor: tot.SubtotalMinor, DiscountMinor: tot.DiscountMinor, TaxMinor: tot.TaxMinor, TotalMinor: tot.TotalMinor,
		Ref: strings.TrimSpace(in.Ref), Notes: strings.TrimSpace(in.Notes), SourceModule: in.sourceModule,
		CreatedBy: truncate(actorName(ctx), 200), Lines: lines, BranchID: branchOr(in.BranchID, tid),
		TaxRegime: taxpack.CodeFor(c.Country), TaxCountry: c.Country, BuyerTaxID: in.BuyerTaxID}
	if v.FXRate == 0 {
		v.FXRate = RateOne
	}
	if in.sourceRef != "" {
		v.SourceRef = ptr(in.sourceRef)
	}
	return v, nil
}

// UpdateDraft replaces a draft's header and lines.
func (s *service) UpdateDraft(ctx context.Context, tid, id uuid.UUID, in InvoiceInput) (Invoice, error) {
	var out Invoice
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := invoiceByID(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if cur.State != InvDraft {
			return ErrInvoiceFrozen.WithMessage("invoice %s is %s; only drafts can be edited", orDefault(deref(cur.Number), cur.ID.String()), cur.State)
		}
		st, err := s.settings(ctx, tid)
		if err != nil {
			return err
		}
		c, err := companyByID(ctx, tx, cur.CompanyID)
		if err != nil {
			return err
		}
		in.Kind = cur.Kind
		v, err := s.buildInvoice(ctx, tx, tid, c, st, in)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE books.invoices SET contact_id=$2, supplier_id=$3, partner_name=$4, order_id=$5, order_number=$6,
			origin_invoice_id=$7, issue_date=$8, due_date=$9, currency=$10, fx_rate=$11::text::numeric, tax_inclusive=$12, subtotal_minor=$13,
			discount_minor=$14, tax_minor=$15, total_minor=$16, ref=$17, notes=$18, updated_at=$19, version=version+1,
			tax_regime=$20, tax_country=nullif($21,''), buyer_tax_id=$22 WHERE id=$1`,
			id, v.ContactID, v.SupplierID, v.PartnerName, v.OrderID, v.OrderNumber, v.OriginInvoiceID, v.IssueDate, v.DueDate, v.Currency,
			v.FXRate.String(), v.TaxInclusive, v.SubtotalMinor, v.DiscountMinor, v.TaxMinor, v.TotalMinor, v.Ref, v.Notes, s.now(),
			v.TaxRegime, v.TaxCountry, v.BuyerTaxID); err != nil {
			return mapPgErr(err)
		}
		if err := insertInvoiceLines(ctx, tx, tid, id, v.Lines, s.now()); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "books.invoice.updated", "books.invoice", id.String(), map[string]any{"total_minor": cur.TotalMinor},
			map[string]any{"total_minor": v.TotalMinor}); err != nil {
			return err
		}
		if in.Post {
			out, err = s.postInvoiceTx(ctx, tx, tid, id, false)
			return err
		}
		out, _, err = s.loadInvoice(ctx, tx, id)
		return err
	})
	return out, err
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
