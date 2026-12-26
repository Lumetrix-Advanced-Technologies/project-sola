package books

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// contracts.OrderCredits and partial PaymentRefunds (connect, 2026-12-05 review): a channel paid part of an invoiced
// order back. The refund leaves the clearing account and what is left of the payment settles the invoice again; the
// credit note takes the refunded part off revenue and output tax, once per reference. An order not invoiced yet is
// refused (409, retried); one closed without a sale is left alone.
func TestCreditOrderAfterAPartialChannelRefund(t *testing.T) {
	e := newTestEnv(t)
	e.company(t)
	p := &portImpl{s: e.s}
	for _, spec := range []contracts.AccountSpec{
		{Code: PlatformClearingCode, Name: "Marketplace & platform clearing", Type: contracts.AccountAsset, Subtype: "platform_clearing", Reconcilable: true},
		{Code: "1158.0010", Name: "Daraz clearing", Type: contracts.AccountAsset, Subtype: "platform_clearing", ParentCode: PlatformClearingCode, Reconcilable: true},
	} {
		_, err := p.EnsureAccount(e.ctx, e.Tenant, spec)
		must.NoErr(t, err)
	}
	order, contact := uuid.New(), uuid.New()
	if _, err := p.RecordPayment(e.ctx, e.Tenant, contracts.PaymentInput{OrderID: &order, Amount: money.BDT(257000), Method: contracts.PayPlatform,
		Reference: "daraz:tag:DZ-1", AccountCode: "1158.0010"}); err != nil {
		t.Fatal(err)
	}
	credit := contracts.OrderCreditInput{OrderID: order, Amount: money.BDT(57000), Reference: "daraz:tag:DZ-1:reduced:57000", Reason: "item cancelled"}
	// not invoiced yet: refused, nothing booked
	if _, err := p.CreditOrder(e.ctx, e.Tenant, credit); !apperr.HasCode(err, "order_not_invoiced") {
		t.Fatalf("credit before the invoice: %v", err)
	}
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	e.publish(t, EvOrderDispatched, day, orderEvent(order, contact, "SO-PART", map[string]any{"payment_method": "prepaid"}))
	e.drain(t)
	inv, ok := e.orderInvoice(t, order)
	if !ok || inv.amountDue() != 0 {
		t.Fatalf("invoice %+v (due %d): the channel's payment must settle it", inv, inv.amountDue())
	}
	// the channel pays 570.00 back: refunded out of clearing, the rest still settles the invoice
	if _, err := p.RefundRecordedPayment(e.ctx, e.Tenant, contracts.RecordedRefundInput{Method: contracts.PayPlatform, Reference: "daraz:tag:DZ-1",
		Amount: money.BDT(57000), RefundReference: "daraz:tag:DZ-1:reduced:57000"}); err != nil {
		t.Fatal(err)
	}
	if c, adv := e.balance(t, "1158.0010", Date{}), e.balance(t, "2310", Date{}); c != 200000 || adv != 0 {
		t.Fatalf("after the partial refund clearing=%d advances=%d, want 200000 / 0 (the rest re-applied to the invoice)", c, adv)
	}
	cn, err := p.CreditOrder(e.ctx, e.Tenant, credit)
	if err != nil || cn.CreditNoteID == nil || cn.Amount.Minor != 57000 {
		t.Fatalf("credit %+v %v", cn, err)
	}
	inv, _ = e.orderInvoice(t, order)
	if due, ar := inv.amountDue(), e.balance(t, "1120", Date{}); due != 0 || ar != 0 {
		t.Fatalf("after the credit: invoice due %d, receivable %d", due, ar)
	}
	// revenue and output tax went down in proportion (257000 → 200000 incl. 15 % VAT and the delivery charge)
	if rev, vat, del := e.balance(t, "4100", Date{}), e.balance(t, "2210", Date{}), e.balance(t, "4150", Date{}); rev+vat+del != 200000 {
		t.Fatalf("revenue %d + VAT %d + delivery %d, want 200000 in all", rev, vat, del)
	}
	// the same reference again is the same credit note
	if again, err := p.CreditOrder(e.ctx, e.Tenant, credit); err != nil || again.CreditNoteID == nil || *again.CreditNoteID != *cn.CreditNoteID {
		t.Fatalf("replay %+v %v", again, err)
	}
	if rev, vat, del := e.balance(t, "4100", Date{}), e.balance(t, "2210", Date{}), e.balance(t, "4150", Date{}); rev+vat+del != 200000 {
		t.Fatal("a replay credited twice")
	}
	// an order cancelled before any sale: nothing to credit
	gone := uuid.New()
	e.publish(t, EvOrderCancelled, day, orderEvent(gone, contact, "SO-GONE", nil))
	e.drain(t)
	if res, err := p.CreditOrder(e.ctx, e.Tenant, contracts.OrderCreditInput{OrderID: gone, Amount: money.BDT(1000), Reference: "x:gone"}); err != nil || res.CreditNoteID != nil {
		t.Fatalf("closed order %+v %v", res, err)
	}
	e.assertBooksSound(t)
}
