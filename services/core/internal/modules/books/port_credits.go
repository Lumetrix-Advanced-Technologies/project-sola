package books

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

var _ contracts.OrderCredits = (*portImpl)(nil)

// CreditOrder implements contracts.OrderCredits (added 2026-12-05 for connect): a channel lowered what an invoiced
// order is worth (a partial refund, items cancelled after dispatch). The order's invoice is credited by the amount,
// spread over what is not credited yet (creditLines, as a refunded return without lines), and the credit note
// settles the invoice. Idempotent per reference (source connect). Before, a partial refund on the channel left the
// sale's revenue and output tax whole and the refunded part as a receivable nobody would pay.
func (p *portImpl) CreditOrder(ctx context.Context, tid uuid.UUID, in contracts.OrderCreditInput) (contracts.OrderCreditResult, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tid); err != nil {
		return contracts.OrderCreditResult{}, err
	}
	ref := strings.TrimSpace(in.Reference)
	var fes []apperr.FieldError
	if in.OrderID == uuid.Nil {
		fes = append(fes, apperr.Field("order_id", "required", "the order to credit"))
	}
	if ref == "" || len(ref) > 200 {
		fes = append(fes, apperr.Field("reference", "invalid", "1 to 200 characters"))
	}
	if in.Amount.Minor <= 0 {
		fes = append(fes, apperr.Field("amount", "invalid", "a positive amount"))
	}
	if len(fes) > 0 {
		return contracts.OrderCreditResult{}, apperr.Invalid("invalid credit", fes...)
	}
	date := p.s.today()
	if !in.CreditedAt.IsZero() {
		date = DateOf(in.CreditedAt)
	}
	var out contracts.OrderCreditResult
	result := func(cn Invoice) {
		id := cn.ID
		out = contracts.OrderCreditResult{CreditNoteID: &id, Number: deref(cn.Number), Amount: money.New(cn.TotalMinor, cn.Currency)}
	}
	err := p.s.tx(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
		if err := lockOrder(ctx, tx, in.OrderID); err != nil {
			return err
		}
		if done, ok, err := invoiceBySource(ctx, tx, sourceConnect, ref); err != nil || ok {
			if ok {
				result(done)
			}
			return err
		}
		inv, ok, err := orderInvoice(ctx, tx, in.OrderID, true)
		if err != nil {
			return err
		}
		if !ok || inv.State == InvDraft {
			if _, closed, err := orderClosedWithoutSale(ctx, tx, in.OrderID); err != nil || closed {
				return err // cancelled / refused / returned before any sale: credited in full already
			}
			return apperr.Conflict("order_not_invoiced", "the order is not invoiced yet; it is credited once it is")
		}
		if cur := strings.ToUpper(strings.TrimSpace(in.Amount.Currency)); cur != "" && cur != inv.Currency {
			return ErrCurrency.WithMessage("the credit is in %s but invoice %s is in %s", cur, deref(inv.Number), inv.Currency)
		}
		lines, err := creditLines(ctx, tx, inv, in.Amount.Minor, nil)
		if err != nil || len(lines) == 0 {
			return err // everything was credited already
		}
		inc := inv.TaxInclusive
		reason := orDefault(strings.TrimSpace(in.Reason), "lowered on the sales channel")
		cn, _, err := p.s.createInvoiceTx(ctx, tx, tid, InvoiceInput{Kind: KindOutRefund, OriginInvoiceID: &inv.ID, IssueDate: date,
			Currency: inv.Currency, FXRate: inv.FXRate, TaxInclusive: &inc, Ref: deref(inv.Number),
			Notes: truncate("Credit for order "+orDefault(inv.OrderNumber, in.OrderID.String())+": "+reason, 2000),
			Lines: lines, Post: true, sourceModule: sourceConnect, sourceRef: ref, automated: true})
		if err != nil {
			return err
		}
		result(cn)
		return nil
	})
	if err != nil {
		return contracts.OrderCreditResult{}, err
	}
	return out, nil
}
