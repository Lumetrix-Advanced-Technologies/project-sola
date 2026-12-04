package payments

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Settlements (ADR-0021 §9): payouts to the merchant's bank with their fees, pulled from providers that report
// them (Stripe; bKash tokenized checkout has none). Each payout is recorded with its status, and published as
// payments.settlement.recorded for books (Dr bank, Dr gateway fees, Cr gateway clearing) once it is PAID: a
// pending or in-transit payout is published when a later sync sees it paid; a failed or cancelled one never is
// (its money went back to the provider balance). Idempotent by (provider, payout id).

const settlementLookback = 30 * 24 * time.Hour

// syncSettlements pulls payouts of one provider (or every active provider when provider is "") created since
// `since` (nil = the last recorded payout, else 30 days back).
func (s *service) syncSettlements(ctx context.Context, tenantID uuid.UUID, provider string, since *time.Time) (int, error) {
	var accounts map[string]ProviderAccount
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		accounts, err = listAccounts(ctx, tx)
		return err
	}); err != nil {
		return 0, err
	}
	total := 0
	var firstErr error
	for name, acct := range accounts {
		if (provider != "" && name != provider) || acct.Status == acctDisabled {
			continue
		}
		n, err := s.syncProviderSettlements(ctx, tenantID, name, since)
		total += n
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return total, firstErr
}

func (s *service) syncProviderSettlements(ctx context.Context, tenantID uuid.UUID, provider string, since *time.Time) (int, error) {
	client, err := s.clientFor(ctx, tenantID, provider)
	if err != nil {
		return 0, err
	}
	if !client.Capabilities().Settlements {
		return 0, nil
	}
	now := s.now()
	from := now.Add(-settlementLookback)
	if since != nil {
		from = *since
	} else {
		var last *time.Time
		if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			var err error
			last, err = lastSettlementAt(ctx, tx, provider)
			return err
		}); err != nil {
			return 0, err
		}
		if last != nil && last.After(from) {
			from = last.Add(-time.Hour) // overlap: payouts are idempotent
		}
	}
	list, err := client.ListSettlements(ctx, payment.SettlementQuery{From: from, To: now.Add(time.Minute), TenantID: tenantID, Limit: 100})
	if err != nil {
		inc(s.met.errors, provider, "settlements")
		return 0, err
	}
	recorded := 0
	for _, st := range list {
		if st.ID == "" {
			continue
		}
		inserted, err := s.recordSettlement(ctx, tenantID, provider, st, now)
		if err != nil {
			return recorded, err
		}
		if inserted {
			recorded++
		}
	}
	return recorded, nil
}

// settlementPaid is the payout status that makes a settlement (Stripe: paid; providers without statuses: "").
func settlementPaid(status string) bool { return status == "" || strings.EqualFold(status, "paid") }

// recordSettlement records a payout (lines on first sight) and publishes it when it becomes paid. It reports
// whether it published.
func (s *service) recordSettlement(ctx context.Context, tenantID uuid.UUID, provider string, st payment.Settlement, now time.Time) (bool, error) {
	var published bool
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		id, ins, prev, err := upsertSettlement(ctx, tx, tenantID, provider, st, now)
		if err != nil {
			return err
		}
		cur := strings.ToUpper(st.Net.Currency)
		if ins {
			if err := s.insertSettlementLines(ctx, tx, tenantID, provider, id, st, cur); err != nil {
				return err
			}
		}
		if !settlementPaid(st.Status) || (!ins && settlementPaid(prev)) {
			return nil // not arrived (or never will), or already published
		}
		published = true
		var arrival *time.Time
		if !st.ArrivalDate.IsZero() {
			a := st.ArrivalDate
			arrival = &a
		}
		return s.publish(ctx, tx, tenantID, contracts.EventSettlementRecorded, id.String(), contracts.SettlementEvent{SettlementID: id,
			Provider: provider, ProviderSettlementID: st.ID, Status: orDefault(st.Status, "paid"),
			Gross: money.New(st.Gross.Minor, cur), Fees: money.New(st.Fees.Minor, cur), Net: money.New(st.Net.Minor, cur),
			ArrivalDate: arrival, Lines: len(st.Lines)})
	})
	return published, err
}

func (s *service) insertSettlementLines(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, provider string, id uuid.UUID, st payment.Settlement, cur string) error {
	for i, l := range st.Lines {
		line := SettlementLine{LineNo: i + 1, Type: l.Type, PaymentRef: truncate(l.PaymentID, 200), SourceRef: truncate(l.SourceID, 200),
			Gross: l.Gross, Fee: l.Fee, Net: l.Net}
		switch line.Type {
		case payment.LineCharge, payment.LineRefund, payment.LineDispute, payment.LineFee, payment.LineAdjustment:
		default:
			line.Type = payment.LineAdjustment
		}
		if l.PaymentID != "" {
			if a, ok, err := getAttemptByProviderRef(ctx, tx, provider, l.PaymentID); err == nil && ok {
				aid := a.ID
				line.AttemptID = &aid
			}
		}
		if err := insertSettlementLine(ctx, tx, tenantID, id, line, cur); err != nil {
			return err
		}
	}
	return nil
}
