package billing

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// Refund of an untouched token pack on request (founders' D-1133 of 2026-12-11, Q-T4; the proposal said 7 days): a pack
// from which no token was used is refunded in full when the owner asks within refunds.unused_pack_refund_business_days
// (3) business days of its purchase (businessdays.go: the workspace's country and time zone; Bangladesh Sunday to
// Thursday). Every other refund of unused tokens happens only where the law requires it (an operator's
// billing.record_refund) or for a duplicate payment (refunds.go).
//
//   - The request (owner, POST /v1/billing/tokens/buckets/{id}/refund; or an operator acting on the owner's written
//     request, ops action billing.refund_pack) checks the pack is untouched (its tokens left equal the tokens bought and
//     its ledger has no row but its grant), still open, its invoice paid and not refunded, and the window open.
//   - In the same transaction the pack's tokens leave the balance (a refund row reverses all of its deferred revenue;
//     the bucket closes as refunded), so nothing can be spent while the money goes back, and Owletly records the refund it
//     owes (billing.payment_refunds, reason pack_unused) to the wallet or card that paid. Job billing.refund executes it:
//     bKash and Stripe through their APIs; Nagad has no refund API, so an operator refunds in the Nagad panel and records
//     it (billing.resolve_refund).
//   - When the money is back the refund is recorded as a credit note against the pack invoice (tax credit, Mushak-6.7 in
//     Bangladesh); its pack reversal finds the bucket already closed and moves nothing twice.

// RefundPackUnused is the reason of a refund of an untouched pack.
const RefundPackUnused = "pack_unused"

// ActionRefundPack is the ops action refunding an untouched pack on the owner's request.
const ActionRefundPack = "billing.refund_pack"

// PackRefundResult answers a pack refund request.
type PackRefundResult struct {
	Refund PaymentRefund `json:"refund" ts:"BillingRefund & { reason: 'pack_unused' }"`
	Bucket Bucket        `json:"bucket"`
	// Deadline is the end of the window the request was made in.
	Deadline time.Time `json:"deadline"`
}

// refundCalendar is the workspace's country and time zone for the pack refund window (read outside any transaction).
type refundCalendar struct {
	country string
	loc     *time.Location
}

func (s *service) refundCalendar(ctx context.Context, tenantID uuid.UUID) (refundCalendar, error) {
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return refundCalendar{}, err
	}
	return refundCalendar{country: strings.ToUpper(orStr(prof.Country, prof.Pack.Country)), loc: loadLocation(prof.Timezone, prof.Pack.Timezone)}, nil
}

// deadline is the end of an untouched pack's refund window (paidAt itself when packs are not refundable on request).
func (c refundCalendar) deadline(pr PricingSettings, paidAt time.Time) time.Time {
	return pr.Refunds.packRefundDeadline(paidAt, c.country, c.loc, pr.Refunds.UnusedPackRefundBusinessDays)
}

// untouchedPack reports whether a pack bucket still holds every token it was bought with and its ledger has nothing but
// its grant (no spend, adjustment, expiry or refund).
func (s *service) untouchedPack(ctx context.Context, tx pgx.Tx, b Bucket, now time.Time) (bool, error) {
	if b.Source != SourcePack || b.State != BucketOpen || b.TokensLeft != b.TokensGranted || !b.ExpiresAt.After(now) {
		return false, nil
	}
	var other int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM billing.token_ledger WHERE tenant_id=$1 AND bucket_id=$2 AND kind <> 'grant'`,
		b.TenantID, b.ID).Scan(&other)
	return other == 0, err
}

// requestPackRefund refunds an untouched pack on request within its window (see the file comment).
func (s *service) requestPackRefund(ctx context.Context, tenantID, bucketID uuid.UUID, reason string) (PackRefundResult, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return PackRefundResult{}, err
	}
	if err := cfg.pricingErr(); err != nil {
		return PackRefundResult{}, err
	}
	if cfg.Pricing.Refunds.UnusedPackRefundBusinessDays <= 0 {
		return PackRefundResult{}, apperr.Unprocessable("pack_refund_not_offered", "token packs are not refundable on request")
	}
	var b Bucket
	var inv Invoice
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if b, err = s.st.bucket(ctx, tx, tenantID, bucketID, false); err != nil {
			return err
		}
		if b.Source != SourcePack || b.InvoiceID == nil {
			return apperr.Unprocessable("not_a_pack", "only a bought token pack can be refunded on request")
		}
		inv, err = s.st.invoice(ctx, tx, tenantID, *b.InvoiceID, false)
		return err
	}); err != nil {
		return PackRefundResult{}, err
	}
	paidAt := b.CreatedAt
	if inv.PaidAt != nil {
		paidAt = *inv.PaidAt
	}
	cal, err := s.refundCalendar(ctx, tenantID)
	if err != nil {
		return PackRefundResult{}, err
	}
	deadline := cal.deadline(cfg.Pricing, paidAt)
	reason = strings.TrimSpace(reason)
	if len(reason) > 300 {
		return PackRefundResult{}, apperr.Invalid("invalid reason", apperr.Field("reason", "invalid", "at most 300 characters"))
	}
	var out PackRefundResult
	err = s.transition(ctx, tenantID, cfg, func(t *txn) error {
		if err := s.st.lockTokens(t.ctx, t.tx, tenantID); err != nil {
			return err
		}
		cur, err := s.st.bucket(t.ctx, t.tx, tenantID, bucketID, true)
		if err != nil {
			return err
		}
		if cur.State == BucketRefunded {
			return apperr.Conflict("pack_refund_requested", "this pack was refunded already")
		}
		ok, err := s.untouchedPack(t.ctx, t.tx, cur, t.now)
		if err != nil {
			return err
		}
		if !ok {
			return apperr.Unprocessable("pack_used", "tokens of this pack were used (or it expired): only an untouched pack is refundable on request").
				WithMeta("tokens_left", cur.TokensLeft).WithMeta("tokens_bought", cur.TokensGranted)
		}
		if !t.now.Before(deadline) {
			return apperr.Unprocessable("refund_window_passed",
				fmt.Sprintf("an untouched pack is refundable within %s of its purchase (until %s)",
					businessDaysText(cfg.Pricing.Refunds.UnusedPackRefundBusinessDays), deadline.Format(time.RFC3339))).
				WithMeta("deadline", deadline).WithMeta("business_days", cfg.Pricing.Refunds.UnusedPackRefundBusinessDays)
		}
		pinv, err := s.st.invoice(t.ctx, t.tx, tenantID, inv.ID, true)
		if err != nil {
			return err
		}
		if pinv.Status != InvoicePaid {
			return apperr.Conflict("invoice_not_paid", "invoice "+pinv.Number+" is "+pinv.Status)
		}
		if pinv.VDSWithheldMinor > 0 {
			return apperr.Unprocessable("vds_refund_manual", "invoice "+pinv.Number+" was paid net of VAT withheld at source: Owletly support refunds it with the adviser")
		}
		notes, err := s.st.creditNotes(t.ctx, t.tx, tenantID, pinv.ID)
		if err != nil {
			return err
		}
		if len(notes) > 0 {
			return apperr.Conflict("pack_refund_requested", "invoice "+pinv.Number+" was refunded already")
		}
		var existing int
		if err := t.tx.QueryRow(t.ctx, `SELECT count(*) FROM billing.payment_refunds WHERE tenant_id=$1 AND invoice_id=$2`, tenantID, pinv.ID).
			Scan(&existing); err != nil {
			return err
		}
		if existing > 0 {
			return apperr.Conflict("pack_refund_requested", "a refund of invoice "+pinv.Number+" is already on its way")
		}
		// the pack's tokens leave the balance now (nothing can be spent while the money goes back)
		removed, deferred := cur.TokensLeft, cur.ValueLeftMinor
		now := t.now
		cur.TokensLeft, cur.ValueLeftMinor, cur.State, cur.ClosedAt = 0, 0, BucketRefunded, &now
		if err := s.st.updateBucket(t.ctx, t.tx, cur, t.now); err != nil {
			return err
		}
		id, actor := cur.ID, actorString(t.ctx)
		if _, err := s.st.insertLedger(t.ctx, t.tx, LedgerEntry{ID: ids.New(), TenantID: tenantID, At: t.now, Kind: LedgerRefund,
			ActionID: "request:" + pinv.ID.String(), BucketID: &id, Tokens: -removed, ValueMinor: -deferred, Currency: cur.Currency, Source: cur.Source,
			Actor: actor, Reason: fmt.Sprintf("untouched pack refunded on request (%s)", pinv.Number)}); err != nil {
			return err
		}
		account := accountOf(pinv)
		ref := orStr(pinv.PaymentRef, "invoice:"+pinv.Number)
		pid := ""
		if pinv.PaymentAttemptID != "" && pinv.PaymentAttemptID != ref {
			pid = pinv.PaymentAttemptID
		}
		invID := pinv.ID
		if err := t.owe(PaymentRefund{Reason: RefundPackUnused, Provider: account, PaymentRef: ref, ProviderPaymentID: pid, InvoiceID: &invID,
			AmountMinor: pinv.AmountMinor, Currency: pinv.Currency}); err != nil {
			return err
		}
		r, err := s.refundOfInvoice(t.ctx, t.tx, tenantID, pinv.ID)
		if err != nil {
			return err
		}
		out = PackRefundResult{Refund: r, Bucket: cur, Deadline: deadline}
		return t.audit("billing.tokens.pack_refund_requested", "billing.token_bucket", cur.ID.String(),
			map[string]any{"tokens_left": removed, "value_left_minor": deferred},
			map[string]any{"invoice": pinv.Number, "amount_minor": pinv.AmountMinor, "currency": pinv.Currency, "account": account,
				"deadline": deadline, "reason": reason, "refund_id": r.ID})
	})
	if err != nil {
		return PackRefundResult{}, err
	}
	return out, nil
}

// refundOfInvoice loads the refund owed for an invoice.
func (s *service) refundOfInvoice(ctx context.Context, tx pgx.Tx, tenantID, invoiceID uuid.UUID) (PaymentRefund, error) {
	return scanRefund(tx.QueryRow(ctx, `SELECT `+refundCols+` FROM billing.payment_refunds WHERE tenant_id=$1 AND invoice_id=$2
		ORDER BY created_at DESC LIMIT 1`, tenantID, invoiceID))
}

// refundablePacks sets RefundableUntil on the workspace's untouched packs still inside their window (the console offers
// the refund there).
func (s *service) refundablePacks(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, pr PricingSettings, cal refundCalendar, bs []Bucket, now time.Time) error {
	if pr.Refunds.UnusedPackRefundBusinessDays <= 0 {
		return nil
	}
	for i := range bs {
		b := &bs[i]
		if b.Source != SourcePack || b.InvoiceID == nil {
			continue
		}
		ok, err := s.untouchedPack(ctx, tx, *b, now)
		if err != nil || !ok {
			if err != nil {
				return err
			}
			continue
		}
		paidAt := b.CreatedAt
		var at *time.Time
		if err := tx.QueryRow(ctx, `SELECT paid_at FROM billing.invoices WHERE tenant_id=$1 AND id=$2`, tenantID, *b.InvoiceID).Scan(&at); err != nil {
			return err
		}
		if at != nil {
			paidAt = *at
		}
		if d := cal.deadline(pr, paidAt); now.Before(d) {
			b.RefundableUntil = &d
		}
	}
	return nil
}
