package shield

import (
	"testing"
	"time"
)

// BUG-1016: the refund check announces a failed or merchant-pending refund of money owed back to the shopper, with or
// without a refund clock (outside Bangladesh there is none); a refund the merchant chose to make stays silent.
func TestOwedBackDoesNotNeedARefundClock(t *testing.T) {
	paid, half := int64(12000), int64(6000)
	due, why := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC), reasonOrderCancelled+": customer changed their mind"
	held := func(f func(*AdvancePayment)) AdvancePayment {
		a := AdvancePayment{Status: PayPaid, PaidAmountMinor: &paid}
		if f != nil {
			f(&a)
		}
		return a
	}
	for _, c := range []struct {
		name string
		adv  AdvancePayment
		want bool
	}{
		{"cancelled order, Bangladesh's clock", held(func(a *AdvancePayment) { a.RefundDueAt, a.RefundDueReason = &due, &why }), true},
		{"cancelled order, no clock (outside Bangladesh)", held(func(a *AdvancePayment) { a.RefundDueReason = &why }), true},
		{"late or duplicate payment, no clock", held(func(a *AdvancePayment) { a.Unallocated = true }), true},
		{"partly refunded, the rest owed", held(func(a *AdvancePayment) {
			a.Status, a.RefundedAmountMinor, a.RefundDueReason = PayRefunded, &half, &why
		}), true},
		{"applied to its order (the merchant refunds by choice)", held(nil), false},
		{"refunded in full", held(func(a *AdvancePayment) { a.Status, a.RefundedAmountMinor, a.RefundDueReason = PayRefunded, &paid, &why }), false},
	} {
		if got := owedBack(c.adv); got != c.want {
			t.Errorf("%s: owedBack = %v, want %v", c.name, got, c.want)
		}
	}
}
