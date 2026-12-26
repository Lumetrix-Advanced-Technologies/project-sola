package books

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// owletly connect: per-connection clearing accounts, channel-collected payments and payout postings (D-742).
func TestConnectClearingAccountsAndPlatformPayments(t *testing.T) {
	e := newTestEnv(t)
	e.company(t)
	p := &portImpl{s: e.s}
	parent, err := p.EnsureAccount(e.ctx, e.Tenant, contracts.AccountSpec{Code: PlatformClearingCode, Name: "Marketplace & platform clearing",
		Type: contracts.AccountAsset, Subtype: "platform_clearing", Reconcilable: true})
	if err != nil || parent.Code != PlatformClearingCode {
		t.Fatalf("parent %+v %v", parent, err)
	}
	spec := contracts.AccountSpec{Code: "1158.0001", Name: "Daraz clearing", Type: contracts.AccountAsset, Subtype: "platform_clearing",
		ParentCode: PlatformClearingCode, Reconcilable: true}
	a1, err := p.EnsureAccount(e.ctx, e.Tenant, spec)
	must.NoErr(t, err)
	spec.Name = "renamed"
	a2, err := p.EnsureAccount(e.ctx, e.Tenant, spec)
	if err != nil || a2.ID != a1.ID || a2.Name != "Daraz clearing" {
		t.Fatalf("idempotent %+v %v", a2, err)
	}
	if _, err := p.EnsureAccount(e.ctx, e.Tenant, contracts.AccountSpec{Code: "bad code!", Name: "x", Type: contracts.AccountAsset}); err == nil {
		t.Fatal("invalid code")
	}
	if _, err := p.EnsureAccount(e.ctx, e.Tenant, contracts.AccountSpec{Code: "1158.0002", Name: "x", Type: contracts.AccountAsset, ParentCode: "9999"}); !apperr.IsNotFound(err) {
		t.Fatalf("missing parent: %v", err)
	}
	// money the channel collected for an order not invoiced yet: Dr clearing / Cr customer advances
	order := uuid.New()
	ref, err := p.RecordPayment(e.ctx, e.Tenant, contracts.PaymentInput{OrderID: &order, Amount: money.BDT(50000), Method: contracts.PayPlatform,
		Reference: "daraz:DZ-1", AccountCode: "1158.0001"})
	must.NoErr(t, err)
	if ref.Unapplied.Minor != 50000 || e.balance(t, "1158.0001", Date{}) != 50000 || e.balance(t, "2310", Date{}) != 50000 {
		t.Fatalf("payment %+v clearing=%d advances=%d", ref, e.balance(t, "1158.0001", Date{}), e.balance(t, "2310", Date{}))
	}
	// replay: same reference → same payment
	if again, err := p.RecordPayment(e.ctx, e.Tenant, contracts.PaymentInput{OrderID: &order, Amount: money.BDT(50000), Method: contracts.PayPlatform,
		Reference: "daraz:DZ-1", AccountCode: "1158.0001"}); err != nil || again.ID != ref.ID {
		t.Fatalf("replay %v", err)
	}
	// the override must be an asset account
	if _, err := p.RecordPayment(e.ctx, e.Tenant, contracts.PaymentInput{Amount: money.BDT(1), Method: contracts.PayPlatform, Reference: "x", AccountCode: "4100"}); err == nil {
		t.Fatal("income account accepted as money account")
	}
	// the payout clears it: Dr bank (net) + Dr fees / Cr clearing (gross)
	fees, err := p.EnsureAccount(e.ctx, e.Tenant, contracts.AccountSpec{Code: "6330", Name: "Marketplace & platform fees", Type: contracts.AccountExpense, Subtype: "platform_fees"})
	must.NoErr(t, err)
	_, err = p.Post(e.ctx, e.Tenant, contracts.JournalEntryInput{Memo: "Daraz payout P1", SourceModule: "connect", SourceRef: "payout:c1:P1", Currency: "BDT",
		Lines: []contracts.JournalLine{{AccountCode: "1110", Debit: money.BDT(45000)}, {AccountCode: fees.Code, Debit: money.BDT(5000)},
			{AccountCode: "1158.0001", Credit: money.BDT(50000)}}})
	must.NoErr(t, err)
	if e.balance(t, "1158.0001", Date{}) != 0 || e.balance(t, "6330", Date{}) != 5000 {
		t.Fatal("payout did not clear the clearing account")
	}
	if NormalizeMethod("platform") != MethodPlatform || MethodLabel(MethodPlatform) == "platform" {
		t.Fatal("method")
	}
}
