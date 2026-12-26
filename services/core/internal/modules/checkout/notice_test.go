package checkout_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// D-1686 (beta plan D1): the shopper fraud-check notice the checkout page showed is stored with the order's consent
// record, and shield reads it through contracts.ShopperNotices to decide whether the order may reach the network.
func TestNoticeVersionOnTheOrdersConsent(t *testing.T) {
	h := setup(t)
	notices := ports.MustGet[contracts.ShopperNotices](h.env.Deps.Ports)
	ctx := context.Background()
	shown := map[string]any{"network_notice_version": contracts.ShopperNoticeVersion}
	submitted := func(tok string) (checkout.Consent, uuid.UUID, int) {
		t.Helper()
		d := h.detail(t, h.linkID(t, tok))
		if len(d.Submissions) != 1 || d.Submissions[0].OrderID == nil {
			t.Fatalf("submissions = %+v", d.Submissions)
		}
		var c checkout.Consent
		if len(d.Consents) > 0 {
			c = d.Consents[0]
		}
		return c, *d.Submissions[0].OrderID, len(d.Consents)
	}

	// cash on delivery, nothing published: the page's notice alone makes a consent record, with no policies
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/submit", with(goodSubmit(), shown)), 201)
	c, order, n := submitted(tok)
	if n != 1 || c.NetworkNoticeVersion != contracts.ShopperNoticeVersion || c.Context != checkout.ConsentCheckout || len(c.Policies) != 0 || c.Policies == nil {
		t.Fatalf("consent = %d %+v", n, c)
	}
	if v, err := notices.NoticeVersion(ctx, h.tenant, order); err != nil || v != contracts.ShopperNoticeVersion {
		t.Fatalf("notice of the order = %q %v", v, err)
	}

	// a page that sent none, and one naming a version no page ever showed: nothing recorded, no notice
	for _, body := range []map[string]any{goodSubmit(), with(goodSubmit(), map[string]any{"network_notice_version": "1999-01-01"})} {
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/submit", body), 201)
		_, order, n := submitted(tok)
		if v, err := notices.NoticeVersion(ctx, h.tenant, order); n != 0 || err != nil || v != "" {
			t.Fatalf("%v: %d consents, notice %q %v", body["network_notice_version"], n, v, err)
		}
	}

	// with the shop's policies agreed to, one record carries both
	h.publishPolicy(t, "terms", policyText("terms"))
	_, tok = h.issue(t, h.cart(cl(h.hoodie, 1)))
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/submit", with(with(goodSubmit(), h.agreeing(t, tok)), shown)), 201)
	if c, _, n := submitted(tok); n != 1 || len(c.Policies) != 1 || c.NetworkNoticeVersion != contracts.ShopperNoticeVersion {
		t.Fatalf("consent with policies = %d %+v", n, c)
	}

	// the advance page keeps the notice with its consent; it is not the order's checkout notice (the order was taken
	// elsewhere, before the shopper saw the page)
	oid := uuid.New()
	fee := money.BDT(7000)
	_, adv := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee, TTL: time.Hour})
	testkit.StatusJSON[map[string]any](t, h.pub(t, "POST", "/links/"+adv+"/consent", with(h.agreeing(t, adv), shown)), 200)
	if d := h.detail(t, h.linkID(t, adv)); len(d.Consents) != 1 || d.Consents[0].NetworkNoticeVersion != contracts.ShopperNoticeVersion {
		t.Fatalf("advance consent = %+v", d.Consents)
	}
	if v, err := notices.NoticeVersion(ctx, h.tenant, oid); err != nil || v != "" {
		t.Fatalf("an advance-page consent counted as the order's checkout notice: %q %v", v, err)
	}
	// another workspace's order is never answered
	if v, _ := notices.NoticeVersion(ctx, testkit.NewTenant(t, h.env.DB), order); v != "" {
		t.Fatalf("another workspace read the notice: %q", v)
	}
}
