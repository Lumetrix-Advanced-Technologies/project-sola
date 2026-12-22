package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// Refunds of Owletly's own subscription invoices are recorded as CREDIT NOTES (BD: Mushak-6.7, VAT & SD Act s.52;
// AU: adjustment note): a gapless number on the rail's "-CN" sequence, the original invoice's number and date, the
// nature of the adjustment and its tax effect (pro rata to the invoice's tax), and — when the tax effect exceeds
// the rule's threshold — the recipient's name, address and registration id. The money moves on the provider
// (bKash or Nagad merchant panel / Stripe dashboard); billing records it with the provider's reference (manual
// reconciliation, like billing.mark_invoice_paid). The refund leaves the settlement account that collected the
// invoice, so that account's rules apply unless the refund is declared off-platform (a bank transfer): bKash's
// 60-day window and at most 10 partial refunds; Nagad's window only when an operator configured one (nagad.
// refund_window_days, 0 = unknown: not enforced — Nagad's refund rules are not researched yet).

// CreditNoteTax is the tax side of a credit note.
type CreditNoteTax struct {
	Form             string   `json:"form,omitempty"` // Mushak-6.7 (BD)
	Regime           string   `json:"regime,omitempty"`
	Code             string   `json:"code,omitempty"`
	RateBps          int      `json:"rate_bps"`
	OriginalNumber   string   `json:"original_number"`
	OriginalIssuedAt string   `json:"original_issued_at"`
	TaxEffectMinor   int64    `json:"tax_effect_minor"`
	Nature           string   `json:"nature"`
	RecipientNeeded  bool     `json:"recipient_needed"`
	Recipient        TaxParty `json:"recipient"`
	// Issuer is the credit note's seller line, the same as a new invoice's (ADR-0028: Lumetrix on every rail — the public
	// name, setting issuer's legal name, address, email and ABN at the time of the refund); CollectionAgent is the
	// Bangladesh collection agent's legal line, only on a Bangladesh-rail credit note and only when setting
	// bd_collection_agent is recorded. Added 2026-12-22; credit notes recorded before carry neither (both absent on the wire).
	Issuer          TaxParty  `json:"issuer,omitzero"`
	CollectionAgent *TaxParty `json:"collection_agent,omitempty"`
	OffPlatform     bool      `json:"off_platform"`
	Warnings        []string  `json:"warnings,omitempty"`
}

// creditNoteParties is the seller line of a credit note of an invoice and the optional collection agent's line
// (ADR-0028): the invoice's tax snapshot names the regime country (its rail profile's current country only for a legacy
// invoice, which has no snapshot) — so the seller country, registration label and agent decision match the credit
// note's regime even after an operator moved the international profile — setting issuer the seller, setting
// bd_collection_agent the agent — Bangladesh regime only, nil otherwise.
func creditNoteParties(cfg Settings, inv Invoice) (TaxParty, *TaxParty) {
	is := cfg.issuer(inv.Rail)
	country := strings.ToUpper(strings.TrimSpace(orStr(inv.Tax.Country, is.Country)))
	return issuerParty(cfg, is, country, taxpackFor(country).Registration.IDLabel), collectionAgentParty(cfg, country)
}

// CreditNote is a recorded refund.
type CreditNote struct {
	ID        uuid.UUID `json:"id"`
	InvoiceID uuid.UUID `json:"invoice_id"`
	Number    string    `json:"number"`
	Rail      string    `json:"rail"`
	// Account is the settlement account the refund leaves (the one that collected the invoice: bkash | nagad |
	// stripe). Set when recorded and on listings by invoice (not stored: it is the invoice's). Added 2026-12-02.
	Account     string        `json:"account,omitempty"`
	Currency    string        `json:"currency"`
	AmountMinor int64         `json:"amount_minor"`
	NetMinor    int64         `json:"net_minor"`
	TaxMinor    int64         `json:"tax_minor"`
	Reason      string        `json:"reason"`
	Reference   string        `json:"reference"`
	RefundedAt  time.Time     `json:"refunded_at"`
	Tax         CreditNoteTax `json:"tax"`
	CreatedBy   string        `json:"created_by,omitempty"`
	CreatedAt   time.Time     `json:"created_at"`
}

// RefundInput is ops action billing.record_refund.
type RefundInput struct {
	InvoiceID   uuid.UUID `json:"invoice_id"`
	AmountMinor int64     `json:"amount_minor"`
	Reference   string    `json:"reference"`
	Reason      string    `json:"reason"`
	OffPlatform bool      `json:"off_platform"`
}

const cnCols = `id, invoice_id, number, rail, currency, amount_minor, net_minor, tax_minor, reason, reference, refunded_at, tax,
	created_by, created_at`

func scanCreditNote(row pgx.Row) (CreditNote, error) {
	var c CreditNote
	var tax []byte
	if err := row.Scan(&c.ID, &c.InvoiceID, &c.Number, &c.Rail, &c.Currency, &c.AmountMinor, &c.NetMinor, &c.TaxMinor, &c.Reason,
		&c.Reference, &c.RefundedAt, &tax, &c.CreatedBy, &c.CreatedAt); err != nil {
		return CreditNote{}, err
	}
	return c, json.Unmarshal(tax, &c.Tax)
}

// creditNotes lists an invoice's credit notes (oldest first).
func (store) creditNotes(ctx context.Context, tx pgx.Tx, tenantID, invoiceID uuid.UUID) ([]CreditNote, error) {
	rows, err := tx.Query(ctx, `SELECT `+cnCols+` FROM billing.credit_notes WHERE tenant_id=$1 AND invoice_id=$2 ORDER BY refunded_at, id`,
		tenantID, invoiceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CreditNote{}
	for rows.Next() {
		c, err := scanCreditNote(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (store) insertCreditNote(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, c CreditNote) error {
	tax, err := json.Marshal(c.Tax)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO billing.credit_notes (id, tenant_id, invoice_id, number, rail, currency, amount_minor, net_minor,
		tax_minor, reason, reference, refunded_at, tax, created_by, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
		c.ID, tenantID, c.InvoiceID, c.Number, c.Rail, c.Currency, c.AmountMinor, c.NetMinor, c.TaxMinor, c.Reason, c.Reference,
		c.RefundedAt, tax, c.CreatedBy, c.CreatedAt)
	return err
}

// proRataTax is the tax part of a refund of amount out of an invoice total carrying tax (half up).
func proRataTax(amount, total, tax int64) int64 {
	if total <= 0 || tax <= 0 || amount <= 0 {
		return 0
	}
	n := new(big.Int).Mul(big.NewInt(amount), big.NewInt(tax))
	v, err := taxpack.RoundDiv(n, big.NewInt(total), taxpack.RoundHalfUp)
	if err != nil {
		return 0
	}
	return v
}

// recordRefund records a refund of a paid invoice as a credit note.
func (s *service) recordRefund(ctx context.Context, cfg Settings, tenantID uuid.UUID, in RefundInput) (CreditNote, error) {
	in.Reference, in.Reason = strings.TrimSpace(in.Reference), strings.TrimSpace(in.Reason)
	var fes []apperr.FieldError
	if in.AmountMinor <= 0 {
		fes = append(fes, apperr.Field("amount_minor", "invalid", "must be > 0"))
	}
	if len(in.Reference) < 3 || len(in.Reference) > 160 {
		fes = append(fes, apperr.Field("reference", "invalid", "the provider's refund id or the bank reference (3..160)"))
	}
	if len(in.Reason) < 3 || len(in.Reason) > 300 {
		fes = append(fes, apperr.Field("reason", "invalid", "the nature of the adjustment (3..300)"))
	}
	if len(fes) > 0 {
		return CreditNote{}, apperr.Invalid("invalid refund", fes...)
	}
	var out CreditNote
	err := s.transition(ctx, tenantID, cfg, func(t *txn) error {
		inv, err := s.st.invoice(t.ctx, t.tx, tenantID, in.InvoiceID, true)
		if err != nil {
			return err
		}
		if inv.Status != InvoicePaid || inv.PaidAt == nil {
			return apperr.Conflict("invoice_not_paid", "invoice "+inv.Number+" is "+inv.Status+": only paid invoices can be refunded")
		}
		if inv.VDSWithheldMinor > 0 {
			return apperr.Unprocessable("vds_refund_manual",
				"invoice "+inv.Number+" was paid net of VAT withheld at source: refund it off-platform with the adviser (Mushak-6.6 / 6.7 adjustment), see the payments runbook")
		}
		prior, err := s.st.creditNotes(t.ctx, t.tx, tenantID, inv.ID)
		if err != nil {
			return err
		}
		var refunded, refundedTax int64
		onRail := 0
		for _, c := range prior {
			refunded += c.AmountMinor
			refundedTax += c.TaxMinor
			if !c.Tax.OffPlatform {
				onRail++
			}
		}
		remaining := inv.AmountMinor - refunded
		if in.AmountMinor > remaining {
			return apperr.Unprocessable("refund_exceeds_paid",
				fmt.Sprintf("invoice %s has %s left to refund", inv.Number, fmtAmount(remaining, inv.Currency)))
		}
		var warnings []string
		account := accountOf(inv)
		if account == payment.NameNagad && !in.OffPlatform {
			if d := cfg.Nagad.RefundWindowDays; d > 0 && t.now.Sub(*inv.PaidAt) > time.Duration(d)*24*time.Hour {
				return apperr.Unprocessable("refund_window_passed",
					fmt.Sprintf("Nagad accepts refunds within %d days of the payment (paid %s, operator setting): refund by bank transfer and record it with off_platform=true",
						d, inv.PaidAt.Format(time.DateOnly))).WithMeta("window_days", d)
			}
			warnings = append(warnings, "Paid by Nagad: make the refund in the Nagad merchant panel (Owletly cannot send it); Nagad's refund rules are not verified yet.")
		}
		if inv.Rail == countrypack.RailBkash && account == payment.NameBkash && !in.OffPlatform {
			window := time.Duration(max(cfg.Bkash.RefundWindowDays, 1)) * 24 * time.Hour
			if t.now.Sub(*inv.PaidAt) > window {
				return apperr.Unprocessable("refund_window_passed",
					fmt.Sprintf("bKash accepts refunds within %d days of the payment (paid %s): refund by bank transfer and record it with off_platform=true",
						cfg.Bkash.RefundWindowDays, inv.PaidAt.Format(time.DateOnly))).WithMeta("window_days", cfg.Bkash.RefundWindowDays)
			}
			if onRail >= cfg.Bkash.MaxPartialRefunds {
				return apperr.Unprocessable("refund_limit_reached",
					fmt.Sprintf("bKash allows at most %d refunds per payment", cfg.Bkash.MaxPartialRefunds))
			}
		}
		tax := proRataTax(in.AmountMinor, inv.AmountMinor, inv.TaxMinor)
		if in.AmountMinor == remaining { // the last refund takes the rest of the tax: totals reconcile exactly
			tax = inv.TaxMinor - refundedTax
		}
		tax = min(max(tax, 0), in.AmountMinor)
		is := cfg.issuer(inv.Rail)
		number, err := s.st.nextNumber(t.ctx, t.tx, cfg.prefix(inv.Rail)+"-CN", is.numberYear(t.now))
		if err != nil {
			return err
		}
		cn := CreditNote{ID: ids.New(), InvoiceID: inv.ID, Number: number, Rail: inv.Rail, Account: account, Currency: inv.Currency,
			AmountMinor: in.AmountMinor, NetMinor: in.AmountMinor - tax, TaxMinor: tax, Reason: in.Reason, Reference: in.Reference,
			RefundedAt: t.now, CreatedBy: audit.ActorFrom(t.ctx).String(), CreatedAt: t.now}
		cn.Tax = CreditNoteTax{Regime: inv.Tax.Regime, Code: inv.Tax.Code, RateBps: inv.Tax.RateBps, OriginalNumber: inv.Number,
			OriginalIssuedAt: inv.IssuedAt.In(is.location()).Format(time.RFC3339), TaxEffectMinor: -tax, Nature: in.Reason,
			Recipient: inv.Tax.Buyer.TaxParty, OffPlatform: in.OffPlatform}
		cn.Tax.Issuer, cn.Tax.CollectionAgent = creditNoteParties(cfg, inv)
		if inv.TaxStatus != TaxLegacy {
			cn.Tax.Form = taxpackFor(inv.Tax.Country).Invoice.CreditNoteForm
			if rule, ok := cfg.Tax.Rules[inv.Tax.Country]; ok && rule.CreditNoteRecipientThresholdMinor > 0 && tax > rule.CreditNoteRecipientThresholdMinor {
				cn.Tax.RecipientNeeded = true
				r := cn.Tax.Recipient
				if r.Name == "" || r.Address == "" || r.ID == "" {
					warnings = append(warnings, "The tax effect exceeds the threshold: the recipient's name, address and registration id must be on the credit note (they are incomplete), otherwise it cannot support a decreasing adjustment.")
				}
			}
		}
		cn.Tax.Warnings = warnings
		if err := s.st.insertCreditNote(t.ctx, t.tx, tenantID, cn); err != nil {
			if isUniqueViolation(err) {
				return apperr.Conflict("refund_already_recorded", "a refund with reference "+in.Reference+" is already recorded for "+inv.Number)
			}
			return err
		}
		out = cn
		if inv.Kind == KindTokens { // a refunded token pack loses its remaining tokens; its deferred revenue is reversed
			if err := t.refundPack(inv, cn); err != nil {
				return err
			}
		}
		if err := t.event(EventCreditNoteIssued, cn.ID.String(), CreditNoteEvent{CreditNoteID: cn.ID, InvoiceID: inv.ID, Number: cn.Number,
			InvoiceNumber: inv.Number, Rail: cn.Rail, Currency: cn.Currency, AmountMinor: cn.AmountMinor, TaxMinor: cn.TaxMinor,
			OffPlatform: in.OffPlatform}); err != nil {
			return err
		}
		id := inv.ID
		if err := t.notify("refund_recorded", SeverityInfo, "Refund recorded",
			fmt.Sprintf("A refund of %s for invoice %s was recorded (credit note %s).", fmtAmount(cn.AmountMinor, cn.Currency), inv.Number, cn.Number),
			&id, "refund:"+cn.ID.String()); err != nil {
			return err
		}
		return t.audit("billing.credit_note.issued", "billing.credit_note", cn.ID.String(), nil, cn)
	})
	return out, err
}

// taxpackFor is the built-in regime of a country (forms and labels; rates are never read from it here).
func taxpackFor(country string) taxpack.Regime { return taxpack.For(country) }
