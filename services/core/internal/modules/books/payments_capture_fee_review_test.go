package books

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Adversarial review of the capture-fee posting (2026-12-03). capture_fee_providers posts a provider's own fee at
// capture because the provider pays out net with no payout report (SSLCommerz). A provider whose payouts ARE reported
// with their fees (Stripe: payments.settlement.recorded, Dr bank net + Dr fees / Cr clearing gross) must never be listed:
// its fee would be expensed twice (at capture and again at the payout) and its clearing account left short by the fee.
// Before the review any provider name was accepted.
func TestCaptureFeeNeverDoubleBooksPayoutFees(t *testing.T) {
	e := newTestEnv(t)
	_, err := e.Deps.Settings.Set(e.ctx, &e.Tenant, ModuleID, map[string]any{"capture_fee_providers": []any{"sslcommerz", "stripe"}}, "test")
	if err == nil {
		// show what it would do: a Stripe capture with its fee, then the payout carrying the same fee
		day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
		c := capturedEvent(uuid.New(), uuid.New(), "stripe", 10000)
		fee := money.BDT(320)
		c.Fee = &fee
		e.publish(t, contracts.EventPaymentCaptured, day, c)
		e.publish(t, contracts.EventSettlementRecorded, day.Add(48*time.Hour), contracts.SettlementEvent{SettlementID: uuid.New(), Provider: "stripe",
			ProviderSettlementID: "po_1", Status: "paid", Gross: money.BDT(10000), Fees: money.BDT(320), Net: money.BDT(9680), Lines: 1})
		e.drain(t)
		t.Fatalf("stripe accepted in capture_fee_providers: its fee is booked twice (6310 = %d, want 320; 1156 = %d, want 0)",
			e.balance(t, "6310", Date{}), e.balance(t, "1156", Date{}))
	}
	// the default and the providers without payout reports stay accepted
	if _, err := e.Deps.Settings.Set(e.ctx, &e.Tenant, ModuleID, map[string]any{"capture_fee_providers": []any{"sslcommerz", "bkash", "nagad"}}, "test"); err != nil {
		t.Fatalf("providers without payout reports: %v", err)
	}
	if _, err := e.Deps.Settings.Set(e.ctx, &e.Tenant, ModuleID, map[string]any{"capture_fee_providers": []any{}}, "test"); err != nil {
		t.Fatalf("an empty list (fees from the bank only): %v", err)
	}
}
