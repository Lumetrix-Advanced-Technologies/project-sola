package books

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// contracts.PaymentRefunds (connect, 2026-12-04): a channel paid back money it had collected for an order. The refund
// leaves the same clearing account (Dr customer advances / Cr clearing), once per refund reference.
func TestRefundRecordedPayment(t *testing.T) {
	e := newTestEnv(t)
	e.company(t)
	p := &portImpl{s: e.s}
	if _, err := p.EnsureAccount(e.ctx, e.Tenant, contracts.AccountSpec{Code: PlatformClearingCode, Name: "Marketplace & platform clearing",
		Type: contracts.AccountAsset, Subtype: "platform_clearing", Reconcilable: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.EnsureAccount(e.ctx, e.Tenant, contracts.AccountSpec{Code: "1158.0009", Name: "Shopify clearing", Type: contracts.AccountAsset,
		Subtype: "platform_clearing", ParentCode: PlatformClearingCode, Reconcilable: true}); err != nil {
		t.Fatal(err)
	}
	order := uuid.New()
	paid, err := p.RecordPayment(e.ctx, e.Tenant, contracts.PaymentInput{OrderID: &order, Amount: money.BDT(256000), Method: contracts.PayPlatform,
		Reference: "shopify:SH-1", AccountCode: "1158.0009"})
	must.NoErr(t, err)
	if e.balance(t, "1158.0009", Date{}) != 256000 || e.balance(t, "2310", Date{}) != 256000 {
		t.Fatal("setup: the channel payment is not on the clearing account")
	}
	in := contracts.RecordedRefundInput{Method: contracts.PayPlatform, Reference: "shopify:SH-1", RefundReference: "shopify:SH-1:refund",
		Reason: "paid back to the buyer by shopify"}
	ref, err := p.RefundRecordedPayment(e.ctx, e.Tenant, in)
	must.NoErr(t, err)
	if ref.ID == paid.ID || ref.Amount.Minor != 256000 {
		t.Fatalf("refund %+v", ref)
	}
	if c, a := e.balance(t, "1158.0009", Date{}), e.balance(t, "2310", Date{}); c != 0 || a != 0 {
		t.Fatalf("after the refund clearing=%d advances=%d, want 0 / 0", c, a)
	}
	// the same refund again (a replayed webhook, a poll) is the same refund
	again, err := p.RefundRecordedPayment(e.ctx, e.Tenant, in)
	if err != nil || again.ID != ref.ID || e.balance(t, "1158.0009", Date{}) != 0 {
		t.Fatalf("replay %+v %v (clearing %d)", again, err, e.balance(t, "1158.0009", Date{}))
	}
	// another reference finds nothing left to refund: the original is returned, nothing posted
	if more, err := p.RefundRecordedPayment(e.ctx, e.Tenant, contracts.RecordedRefundInput{Method: contracts.PayPlatform,
		Reference: "shopify:SH-1", RefundReference: "shopify:SH-1:refund-2"}); err != nil || more.ID != paid.ID || e.balance(t, "1158.0009", Date{}) != 0 {
		t.Fatalf("second refund %+v %v", more, err)
	}
	// the outbound refund is linked to the payment it refunds, on the order
	if outbound := e.count(t, `SELECT count(*) FROM books.payments WHERE order_id = $1 AND direction = 'outbound' AND refund_of = $2
		AND source_module = 'connect'`, order, paid.ID); outbound != 1 {
		t.Fatalf("outbound refunds of the order: %d, want 1", outbound)
	}
	// unknown payments, bad input
	if _, err := p.RefundRecordedPayment(e.ctx, e.Tenant, contracts.RecordedRefundInput{Method: contracts.PayPlatform, Reference: "shopify:nope",
		RefundReference: "shopify:nope:refund"}); !apperr.IsNotFound(err) {
		t.Fatalf("unknown payment: %v", err)
	}
	if _, err := p.RefundRecordedPayment(e.ctx, e.Tenant, contracts.RecordedRefundInput{Method: contracts.PayPlatform, Reference: "shopify:SH-1"}); err == nil {
		t.Fatal("a refund without its reference")
	}
	// a partial refund in another currency is refused; a partial one in the payment's currency is taken
	paid2, err := p.RecordPayment(e.ctx, e.Tenant, contracts.PaymentInput{OrderID: &order, Amount: money.BDT(10000), Method: contracts.PayPlatform,
		Reference: "shopify:SH-2", AccountCode: "1158.0009"})
	must.NoErr(t, err)
	if _, err := p.RefundRecordedPayment(e.ctx, e.Tenant, contracts.RecordedRefundInput{Method: contracts.PayPlatform, Reference: "shopify:SH-2",
		RefundReference: "shopify:SH-2:r", Amount: money.New(100, "USD")}); err == nil {
		t.Fatal("a refund in another currency")
	}
	if r, err := p.RefundRecordedPayment(e.ctx, e.Tenant, contracts.RecordedRefundInput{Method: contracts.PayPlatform, Reference: "shopify:SH-2",
		RefundReference: "shopify:SH-2:r", Amount: money.BDT(4000)}); err != nil || r.Amount.Minor != 4000 || r.ID == paid2.ID {
		t.Fatalf("partial refund %+v %v", r, err)
	}
	if e.balance(t, "1158.0009", Date{}) != 6000 {
		t.Fatalf("clearing after a partial refund %d, want 6000", e.balance(t, "1158.0009", Date{}))
	}
}
