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

// PostInvoice posts a draft.
func (s *service) PostInvoice(ctx context.Context, tid, id uuid.UUID) (Invoice, error) {
	var out Invoice
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.postInvoiceTx(ctx, tx, tid, id, false)
		return err
	})
	return out, err
}

// invoiceEntryLines builds the journal lines of a document: receivable/payable against income/expense per
// account and tax, and the tax per tax account. Refund kinds mirror their invoice kind.
func invoiceEntryLines(v Invoice, receivable Account, taxAccounts map[uuid.UUID]uuid.UUID) ([]PostLine, error) {
	type key struct {
		acc uuid.UUID
		tax uuid.UUID
	}
	base := map[key]int64{}
	var order []key
	taxes := map[uuid.UUID]int64{}
	var taxOrder []uuid.UUID
	for _, l := range v.Lines {
		k := key{acc: l.AccountID}
		if l.TaxID != nil {
			k.tax = *l.TaxID
		}
		if _, ok := base[k]; !ok {
			order = append(order, k)
		}
		base[k] += l.NetMinor
		if l.TaxMinor > 0 {
			if l.TaxID == nil {
				return nil, apperr.Unprocessable("tax_missing", fmt.Sprintf("line %d has tax but no tax code", l.LineNo))
			}
			if _, ok := taxes[*l.TaxID]; !ok {
				taxOrder = append(taxOrder, *l.TaxID)
			}
			taxes[*l.TaxID] += l.TaxMinor
		}
	}
	// "natural" side of income/expense lines: invoices credit income (debit expense); refunds mirror.
	creditIncome := v.Kind == KindOutInvoice || v.Kind == KindInRefund
	side := func(amount int64, credit bool) (int64, int64) {
		if credit {
			return 0, amount
		}
		return amount, 0
	}
	var out []PostLine
	dr, cr := side(v.TotalMinor, !creditIncome)
	partner := v.ContactID
	if partner == nil {
		partner = v.SupplierID
	}
	label := orDefault(deref(v.Number), "draft")
	out = append(out, PostLine{AccountID: receivable.ID, Debit: dr, Credit: cr, ContactID: partner, PartnerName: v.PartnerName,
		Description: label})
	for _, k := range order {
		amt := base[k]
		if amt == 0 {
			continue
		}
		d, c := side(amt, creditIncome)
		pl := PostLine{AccountID: k.acc, Debit: d, Credit: c, ContactID: partner, PartnerName: v.PartnerName, Description: label}
		if k.tax != uuid.Nil {
			t := k.tax
			pl.TaxID, pl.TaxRole = &t, "base"
		}
		out = append(out, pl)
	}
	for _, t := range taxOrder {
		acc, ok := taxAccounts[t]
		if !ok || acc == uuid.Nil {
			return nil, apperr.Unprocessable("tax_missing", "a tax with an amount has no tax account")
		}
		d, c := side(taxes[t], creditIncome)
		tt := t
		out = append(out, PostLine{AccountID: acc, Debit: d, Credit: c, ContactID: partner, PartnerName: v.PartnerName,
			TaxID: &tt, TaxRole: "tax", Description: label})
	}
	return out, nil
}

// postInvoiceTx posts a draft: number (gapless per series and fiscal year), journal entry, event.
func (s *service) postInvoiceTx(ctx context.Context, tx pgx.Tx, tid, id uuid.UUID, automated bool) (Invoice, error) {
	v, err := invoiceByID(ctx, tx, id, true)
	if err != nil {
		return v, err
	}
	if v.State != InvDraft {
		return v, ErrInvoiceState.WithMessage("invoice %s is already %s", orDefault(deref(v.Number), v.ID.String()), v.State)
	}
	if v.Lines, err = invoiceLines(ctx, tx, id); err != nil {
		return v, err
	}
	if len(v.Lines) == 0 || v.TotalMinor <= 0 {
		return v, apperr.Unprocessable("empty_invoice", "an invoice needs at least one line and a positive total")
	}
	if v.OriginInvoiceID != nil { // credit notes never credit more than their invoice
		var originTotal, credited int64
		if err := tx.QueryRow(ctx, `SELECT o.total_minor, coalesce((SELECT sum(c.total_minor) FROM books.invoices c
				WHERE c.origin_invoice_id = o.id AND c.id <> $2 AND c.state NOT IN ('draft','cancelled')), 0)
			FROM books.invoices o WHERE o.id = $1 FOR UPDATE OF o`, *v.OriginInvoiceID, v.ID).Scan(&originTotal, &credited); err != nil {
			return v, err
		}
		if credited+v.TotalMinor > originTotal {
			return v, apperr.Unprocessable("over_credit", fmt.Sprintf("credit note total %d exceeds what is left to credit on the invoice (%d of %d)",
				v.TotalMinor, max(originTotal-credited, 0), originTotal))
		}
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return v, err
	}
	c, err := companyByID(ctx, tx, v.CompanyID)
	if err != nil {
		return v, err
	}
	recvCode := st.Accounts.Receivable
	if !IsSales(v.Kind) {
		recvCode = st.Accounts.Payable
	}
	accs, err := accountsFor(ctx, tx, c.ID, recvCode)
	if err != nil {
		return v, err
	}
	receivable := accs[recvCode]
	taxAccounts := map[uuid.UUID]uuid.UUID{}
	for _, l := range v.Lines {
		if l.TaxID != nil && l.TaxMinor > 0 {
			if _, ok := taxAccounts[*l.TaxID]; ok {
				continue
			}
			t, err := taxByID(ctx, tx, *l.TaxID)
			if err != nil {
				return v, err
			}
			if t.AccountID != nil {
				taxAccounts[t.ID] = *t.AccountID
			}
		}
	}
	date, err := s.resolveDate(ctx, tx, c, st, v.IssueDate, automated)
	if err != nil {
		return v, err
	}
	fy := FiscalYear(date, c.FiscalYearStartMonth)
	n, err := nextNumber(ctx, tx, tid, c.ID, st.prefix(v.Kind), fy, s.now())
	if err != nil {
		return v, err
	}
	number := FormatNumber(st.prefix(v.Kind), fy, n, clampPad(st.SequencePadding))
	v.Number = &number
	lines, err := invoiceEntryLines(v, receivable, taxAccounts)
	if err != nil {
		return v, err
	}
	memo := sourceTypeLabel(v.Kind) + " " + number
	if v.OrderNumber != "" {
		memo += " · order " + v.OrderNumber
	}
	if v.PartnerName != "" {
		memo += " · " + v.PartnerName
	}
	rate := v.FXRate
	if v.Currency == c.BaseCurrency {
		rate = 0
	}
	res, err := s.postTx(ctx, tx, tid, PostInput{CompanyID: c.ID, JournalCode: journalForKind(v.Kind), Date: date, Ref: number,
		Memo: memo, SourceModule: sourceBooks, SourceType: sourceTypeForKind(v.Kind), SourceID: &v.ID,
		SourceRef: "invoice:" + v.ID.String(), Currency: v.Currency, FXRate: rate, Lines: lines, Automated: automated, BranchID: &v.BranchID})
	if err != nil {
		return v, err
	}
	due := v.DueDate
	if due.Before(date) {
		due = date.AddDays(v.IssueDate.DaysUntil(v.DueDate))
	}
	now := s.now()
	if _, err := tx.Exec(ctx, `UPDATE books.invoices SET state='posted', number=$2, entry_id=$3, posted_at=$4, issue_date=$5, due_date=$6,
		receivable_account_id=$7, fx_rate=$8::text::numeric, updated_at=$4, version=version+1 WHERE id=$1`,
		id, number, res.Entry.ID, now, date, due, receivable.ID, res.Entry.FXRate.String()); err != nil {
		return v, mapPgErr(err)
	}
	out, _, err := s.loadInvoice(ctx, tx, id)
	if err != nil {
		return out, err
	}
	switch v.Kind {
	case KindOutInvoice:
		err = s.publish(ctx, tx, tid, EventInvoiceIssued, out.ID.String(), map[string]any{
			"invoice_id": out.ID, "number": number, "order_id": out.OrderID, "order_number": out.OrderNumber, "contact_id": out.ContactID,
			"currency": out.Currency, "subtotal_minor": out.SubtotalMinor, "tax_minor": out.TaxMinor, "total_minor": out.TotalMinor,
			"issued_at": now, "issue_date": out.IssueDate.String(), "due_date": out.DueDate.String(), "journal_entry_id": res.Entry.ID})
	case KindOutRefund:
		err = s.publish(ctx, tx, tid, EventCreditNoteIssued, out.ID.String(), map[string]any{
			"credit_note_id": out.ID, "number": number, "invoice_id": out.OriginInvoiceID, "order_id": out.OrderID,
			"contact_id": out.ContactID, "reason": out.Notes, "subtotal_minor": out.SubtotalMinor, "tax_minor": out.TaxMinor,
			"total_minor": out.TotalMinor, "currency": out.Currency, "journal_entry_id": res.Entry.ID})
	}
	if err != nil {
		return out, err
	}
	if s.invoices != nil {
		s.invoices.WithLabelValues(v.Kind).Inc()
	}
	if !automated {
		if err := s.audit(ctx, tx, "books.invoice.posted", "books.invoice", id.String(), nil,
			map[string]any{"number": number, "total_minor": out.TotalMinor, "entry": res.Entry.Number}); err != nil {
			return out, err
		}
	}
	// credit notes settle their origin invoice right away (as much as is still due)
	if out.Kind == KindOutRefund || out.Kind == KindInRefund {
		if out.OriginInvoiceID != nil {
			origin, err := invoiceByID(ctx, tx, *out.OriginInvoiceID, true)
			if err != nil {
				return out, err
			}
			if amt := min(origin.amountDue(), out.TotalMinor); amt > 0 {
				if err := s.allocateCreditTx(ctx, tx, tid, out, origin, amt); err != nil {
					return out, err
				}
			}
			out, _, err = s.loadInvoice(ctx, tx, id)
			return out, err
		}
	}
	return out, err
}

func sourceTypeLabel(kind string) string {
	switch kind {
	case KindOutRefund:
		return "Credit note"
	case KindInInvoice:
		return "Vendor bill"
	case KindInRefund:
		return "Vendor refund"
	}
	return "Invoice"
}

// allocateCreditTx settles amount of invoice with credit note cn (both on the same receivable account).
func (s *service) allocateCreditTx(ctx context.Context, tx pgx.Tx, tid uuid.UUID, cn, inv Invoice, amount int64) error {
	if amount <= 0 || amount > inv.amountDue() || amount > cn.TotalMinor-cn.AmountPaidMinor {
		return ErrOverAllocation.WithMessage("cannot allocate %d from credit note %s to invoice %s", amount, deref(cn.Number), deref(inv.Number))
	}
	now := s.now()
	if _, err := tx.Exec(ctx, `INSERT INTO books.payment_allocations (id, tenant_id, invoice_id, credit_note_id, amount_minor, allocated_at, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$6)`, ids.New(), tid, inv.ID, cn.ID, amount, now); err != nil {
		return mapPgErr(err)
	}
	if _, _, err := recomputeInvoice(ctx, tx, cn.ID, now); err != nil {
		return err
	}
	_, _, err := recomputeInvoice(ctx, tx, inv.ID, now)
	return err
}

// CancelInvoice cancels a draft, or a posted document without settlements (its entry is reversed; the number
// stays used — gapless series).
func (s *service) CancelInvoice(ctx context.Context, tid, id uuid.UUID, reason string) (Invoice, error) {
	var out Invoice
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.cancelInvoiceTx(ctx, tx, tid, id, reason, false)
		return err
	})
	return out, err
}

func (s *service) cancelInvoiceTx(ctx context.Context, tx pgx.Tx, tid, id uuid.UUID, reason string, automated bool) (Invoice, error) {
	v, err := invoiceByID(ctx, tx, id, true)
	if err != nil {
		return v, err
	}
	switch v.State {
	case InvCancelled:
		return v, nil
	case InvDraft:
	case InvPosted:
		allocs, err := allocationsOf(ctx, tx, id, true)
		if err != nil {
			return v, err
		}
		if len(allocs) > 0 {
			return v, apperr.Conflict("invoice_has_settlements", "unallocate its payments/credit notes first, or issue a credit note")
		}
		if v.EntryID != nil {
			if _, err := s.reverseTx(ctx, tx, tid, *v.EntryID, ReverseInput{Reason: "cancelled: " + reason, allowDocuments: true,
				sourceRef: "invoice:" + id.String() + ":cancel"}); err != nil {
				return v, err
			}
		}
	default:
		return v, ErrInvoiceState.WithMessage("invoice %s is %s; issue a credit note instead", deref(v.Number), v.State)
	}
	now := s.now()
	if _, err := tx.Exec(ctx, `UPDATE books.invoices SET state='cancelled', cancelled_at=$2, cancel_reason=$3, updated_at=$2,
		version=version+1 WHERE id=$1`, id, now, truncate(reason, 500)); err != nil {
		return v, mapPgErr(err)
	}
	if !automated {
		if err := s.audit(ctx, tx, "books.invoice.cancelled", "books.invoice", id.String(), map[string]any{"state": v.State},
			map[string]any{"reason": reason}); err != nil {
			return v, err
		}
	}
	out, _, err := s.loadInvoice(ctx, tx, id)
	return out, err
}

// CreditNote issues a full credit note for a posted invoice (or vendor refund for a bill).
func (s *service) CreditNote(ctx context.Context, tid, id uuid.UUID, reason string) (Invoice, error) {
	var out Invoice
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.creditNoteTx(ctx, tx, tid, id, reason, "", Date{}, false)
		return err
	})
	return out, err
}

// creditNoteTx mirrors the remaining (not yet credited) amount of an invoice as a posted credit note and
// allocates it against what is still due. Idempotent on sourceRef when given. date is the credit note's issue
// date (zero = today); event-driven credit notes pass the business date of the refusal/return.
func (s *service) creditNoteTx(ctx context.Context, tx pgx.Tx, tid, invoiceID uuid.UUID, reason, sourceRef string, date Date, automated bool) (Invoice, error) {
	inv, err := invoiceByID(ctx, tx, invoiceID, true)
	if err != nil {
		return inv, err
	}
	if IsRefund(inv.Kind) {
		return inv, apperr.Conflict("not_an_invoice", "credit notes are issued for invoices and bills")
	}
	if inv.State == InvDraft || inv.State == InvCancelled {
		return inv, ErrInvoiceState.WithMessage("invoice is %s", inv.State)
	}
	var credited int64
	if err := tx.QueryRow(ctx, `SELECT coalesce(sum(total_minor), 0) FROM books.invoices WHERE origin_invoice_id = $1 AND state <> 'cancelled'`,
		invoiceID).Scan(&credited); err != nil {
		return inv, err
	}
	if credited >= inv.TotalMinor {
		return inv, apperr.Conflict("already_credited", fmt.Sprintf("invoice %s is already fully credited", deref(inv.Number)))
	}
	lines, err := invoiceLines(ctx, tx, invoiceID)
	if err != nil {
		return inv, err
	}
	in := InvoiceInput{Kind: KindOutRefund, OriginInvoiceID: &inv.ID, Notes: reason, Post: true, Currency: inv.Currency,
		FXRate: inv.FXRate, Ref: deref(inv.Number), sourceModule: sourceBooks, sourceRef: sourceRef, automated: automated,
		IssueDate: date}
	if inv.Kind == KindInInvoice {
		in.Kind = KindInRefund
	}
	inc := inv.TaxInclusive
	in.TaxInclusive = &inc
	if credited > 0 { // partly credited already (a return, a manual credit note): credit exactly what is left per line
		if in.Lines, err = creditLines(ctx, tx, inv, inv.TotalMinor-credited, nil); err != nil {
			return inv, err
		}
		cn, _, err := s.createInvoiceTx(ctx, tx, tid, in)
		return cn, err
	}
	for _, l := range lines {
		net, tax := l.NetMinor, l.TaxMinor
		lid := l.AccountID
		in.Lines = append(in.Lines, InvoiceLineInput{Kind: l.Kind, ProductID: l.ProductID, SKU: l.SKU, Description: l.Description,
			Qty: l.Qty, UnitPriceMinor: l.UnitPriceMinor, DiscountMinor: l.DiscountMinor, AccountID: &lid, UnitCostMinor: l.UnitCostMinor,
			fixed: &LineCalc{NetMinor: net, TaxMinor: tax}, fixedBp: l.TaxRateBps, fixedTax: l.TaxID, fixedTaxSet: true})
	}
	cn, _, err := s.createInvoiceTx(ctx, tx, tid, in)
	return cn, err
}

// ListInvoices lists documents.
func (s *service) ListInvoices(ctx context.Context, tid uuid.UUID, f InvoiceFilter) ([]Invoice, error) {
	var out []Invoice
	err := s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		c, err := s.company(ctx, tx, tid, f.CompanyID)
		if err != nil {
			return err
		}
		f.CompanyID = c.ID
		out, err = listInvoices(ctx, tx, f)
		return err
	})
	return out, err
}

// GetInvoice returns a document with lines and allocations.
func (s *service) GetInvoice(ctx context.Context, tid, id uuid.UUID) (Invoice, error) {
	var out Invoice
	err := s.readTx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, _, err = s.loadInvoice(ctx, tx, id)
		return err
	})
	return out, err
}
