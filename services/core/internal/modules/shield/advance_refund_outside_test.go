package shield

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// TestRefundOutsideReason (BUG-1021): which advances only the merchant can refund, on both rails. On the deprecated
// wallet rail a paid advance was always taken as one Owletly refunds, although bKash refuses a refund past its 60-day
// window (2071) and Nagad's wallet connection has no refund call: record-refund answered refund_through_owletly and
// the refund clock ran on. refundAdvance refuses each the same way, before it claims anything or asks the wallet.
func TestRefundOutsideReason(t *testing.T) {
	rules := rulesForCountry("BD", defaultSettings(t))
	paidAt := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	within, after := paidAt.Add(59*24*time.Hour), paidAt.Add(61*24*time.Hour)
	i64 := func(v int64) *int64 { return &v }
	pid, attempt := "SIMPAY-BKASH-1", uuid.New()
	adv := func(rail, provider, status string, refunded *int64) AdvancePayment {
		a := AdvancePayment{ID: uuid.New(), Rail: rail, Provider: provider, Status: status, PaidAt: &paidAt, PaidAmountMinor: i64(12500),
			RefundedAmountMinor: refunded, Currency: "BDT", ProviderPaymentID: &pid}
		if rail == RailPayments {
			a.ProviderPaymentID, a.PaymentAttemptID = nil, &attempt
		}
		return a
	}
	for _, c := range []struct {
		name string
		adv  AdvancePayment
		now  time.Time
		want string
	}{
		{"wallet bKash within its window", adv(RailWallet, "bkash", PayPaid, nil), within, ""},
		{"wallet bKash past its window", adv(RailWallet, "bkash", PayPaid, nil), after, RefundOutsideWindowClosed},
		{"wallet Nagad", adv(RailWallet, "nagad", PayPaid, nil), within, RefundOutsideNoRefundAPI},
		{"wallet rest after a partial refund", adv(RailWallet, "bkash", PayRefunded, i64(2500)), within, RefundOutsideWalletRest},
		{"wallet refunded in full", adv(RailWallet, "bkash", PayRefunded, i64(12500)), after, ""},
		{"wallet not paid", adv(RailWallet, "nagad", PayInitiated, nil), within, ""},
		{"payments bKash within its window", adv(RailPayments, "bkash", PayPaid, nil), within, ""},
		{"payments bKash past its window", adv(RailPayments, "bkash", PayPaid, nil), after, RefundOutsideWindowClosed},
		{"payments rest after a partial refund", adv(RailPayments, "bkash", PayRefunded, i64(2500)), within, ""},
	} {
		if got := refundOutsideReason(c.adv, rules, c.now); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	noWallet := adv(RailWallet, "bkash", PayPaid, nil)
	noWallet.ProviderPaymentID = nil
	if got := refundOutsideReason(noWallet, rules, within); got != RefundOutsideNoOnlinePayment {
		t.Errorf("wallet advance without a wallet payment: %q", got)
	}
	seeded := adv(RailPayments, "bkash", PayPaid, nil)
	seeded.PaymentAttemptID = nil
	if got := refundOutsideReason(seeded, rules, within); got != RefundOutsideNoOnlinePayment {
		t.Errorf("payments advance without an attempt: %q", got)
	}

	// the refusals say where to refund and how to record it
	for _, c := range []struct {
		adv       AdvancePayment
		why, code string
		says      string
	}{
		{adv(RailWallet, "bkash", PayPaid, nil), RefundOutsideWindowClosed, "refund_window_closed", "60 days"},
		{adv(RailWallet, "nagad", PayPaid, nil), RefundOutsideNoRefundAPI, "refund_outside_owletly", "Nagad merchant panel"},
		{adv(RailWallet, "bkash", PayRefunded, i64(2500)), RefundOutsideWalletRest, "refund_outside_owletly", "৳100.00"},
		{noWallet, RefundOutsideNoOnlinePayment, "refund_outside_owletly", "bKash merchant panel"},
	} {
		err := refundOutsideErr(c.adv, c.why, rules, after)
		if !apperr.HasCode(err, c.code) || !strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), c.adv.ID.String()+"/record-refund") {
			t.Errorf("%s: %v", c.why, err)
		}
	}
}
