package payments_test

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Founders' rule D-587 (2026-12-03) and BUG-0565: Owletly never carries a buyer-payment risk, so it never charges on a
// connected account whose losses the platform (the team's Stripe account, held by Lumetrix) would bear. A legacy
// Express account is refused for charges whatever Stripe says about charges_enabled, and connecting again creates the
// merchant's own full Stripe account in its place.
func TestStripeConnectRefusesPlatformLiableAccounts(t *testing.T) {
	h, fake := newLiveHarness(t)
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	now := h.env.Clock.Now()
	h.enable(t, au, "stripe")
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil), 200)

	// Stripe reports the account as Express (as a pre-D-587 test account would be): charges stay off in Owletly's view
	acct := map[string]any{"id": "acct_test1", "object": "account", "country": "AU", "default_currency": "aud", "charges_enabled": true,
		"payouts_enabled": true, "details_submitted": true, "requirements": map[string]any{"currently_due": []string{}},
		"type": "express", "controller": expressController()}
	body := stripeEvent(t, "evt_acct_express", "account.updated", "acct_test1", acct, now)
	testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now, body)), 200)
	st := providerOf(t, testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil)).Data, "stripe")
	if st.Ready || st.Reason != "reconnect_required" || st.Account == nil || st.Account.Status != "restricted" ||
		st.Account.ChargesEnabled || st.Account.LastError != "account_not_merchant_owned" {
		t.Fatalf("express account %+v %+v", st, st.Account)
	}
	if _, err := h.port.CreatePayment(h.ctx, au, h.request(5000, "AUD", "")); !strings.Contains(apperr.From(err).Message, "not set up") {
		t.Fatalf("a payment on a platform-liable account: %v", err)
	}
	if n := len(fake.find("POST", "/v1/checkout/sessions")); n != 0 {
		t.Fatalf("checkout sessions %d", n)
	}
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.provider.account_refused'`, au); n != 1 {
		t.Fatalf("refusal audited %d times", n)
	}
	// a status refresh (and the hourly sync) keeps refusing it; a failing refresh does not clear the refusal
	fake.mu.Lock()
	fake.accounts["acct_test1"]["charges_enabled"], fake.accounts["acct_test1"]["type"], fake.accounts["acct_test1"]["controller"] = true, "express", expressController()
	fake.mu.Unlock()
	rec := h.do(t, "GET", "/v1/payments/providers/stripe/status", tok, nil)
	testkit.Status(t, rec, 200)
	if a := testkit.JSON[payments.ProviderAccount](t, rec); a.Status != "restricted" || a.ChargesEnabled || a.LastError != "account_not_merchant_owned" {
		t.Fatalf("refresh %+v", a)
	}
	fake.mu.Lock()
	delete(fake.accounts, "acct_test1")
	fake.mu.Unlock()
	if rec := h.do(t, "GET", "/v1/payments/providers/stripe/status", tok, nil); rec.Code == 200 {
		t.Fatal("refresh of a missing account succeeded")
	}
	if st := providerOf(t, testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil)).Data, "stripe"); st.Reason != "reconnect_required" {
		t.Fatalf("after a failed refresh %+v", st)
	}

	// connecting again replaces it with the merchant's own full Stripe account (deterministic key: a retry gets the
	// same new account), audited with both ids
	rec = h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil)
	testkit.Status(t, rec, 200)
	res := testkit.JSON[payments.ConnectResult](t, rec)
	if res.Replaced != "acct_test1" || res.Account.ExternalAccountID == "acct_test1" || res.Account.LastError != "" || res.Account.Status != "pending" {
		t.Fatalf("replacement %+v", res)
	}
	creates := fake.find("POST", "/v1/accounts")
	if len(creates) != 2 || creates[1].IdemKey != "owletly:"+au.String()+":account:acct_test1:1:replace" || creates[1].Form.Has("type") ||
		creates[1].Form.Get("controller[losses][payments]") != "stripe" || creates[1].Form.Get("controller[stripe_dashboard][type]") != "full" {
		t.Fatalf("replacement account call %+v", creates)
	}
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.provider.account_replaced'
		AND before->>'external_account_id' = 'acct_test1' AND after->>'external_account_id' = $2`, au, res.Account.ExternalAccountID); n != 1 {
		t.Fatalf("replacement audit %d", n)
	}
	// the new account onboards and takes direct charges with no fee
	acct2 := map[string]any{"id": res.Account.ExternalAccountID, "object": "account", "country": "AU", "default_currency": "aud", "charges_enabled": true,
		"payouts_enabled": true, "details_submitted": true, "requirements": map[string]any{"currently_due": []string{}},
		"type": "standard", "controller": standardController()}
	body = stripeEvent(t, "evt_acct_std", "account.updated", res.Account.ExternalAccountID, acct2, now)
	testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now, body)), 200)
	if st := providerOf(t, testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil)).Data, "stripe"); !st.Ready {
		t.Fatalf("standard account %+v", st)
	}
	a, err := h.port.CreatePayment(h.ctx, au, h.request(5000, "AUD", ""))
	if err != nil {
		t.Fatal(err)
	}
	if d := h.attempt(t, au, a.ID); d.ApplicationFee.Minor != 0 {
		t.Fatalf("application fee %+v", d.ApplicationFee)
	}
	if cs := fake.find("POST", "/v1/checkout/sessions"); len(cs) != 1 || cs[0].Account != res.Account.ExternalAccountID {
		t.Fatalf("direct charge %+v", cs)
	}
	// an account.updated for the OLD account (it still exists at Stripe) changes nothing any more
	body = stripeEvent(t, "evt_acct_old", "account.updated", "acct_test1", acct, now)
	testkit.Status(t, h.postStripe(t, body, payment.SignTimestamped(whsec, now, body)), 200)
	if st := providerOf(t, testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil)).Data, "stripe"); !st.Ready ||
		st.Account.ExternalAccountID != res.Account.ExternalAccountID {
		t.Fatalf("old account event %+v", st)
	}
	fake.noApplicationFee(t)
}

func auditCount(t *testing.T, h *harness, q string, args ...any) int {
	t.Helper()
	var n int
	if err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error { return tx.QueryRow(h.ctx, q, args...).Scan(&n) }); err != nil {
		t.Fatal(err)
	}
	return n
}

// If Stripe ever answered account creation with a platform-liable account (a misconfigured platform), nothing is
// stored and no onboarding link is made.
func TestStripeConnectNeverOnboardsAPlatformLiableAccount(t *testing.T) {
	h, fake := newLiveHarness(t)
	au := h.tenant(t, "AU")
	h.enable(t, au, "stripe")
	fake.express = true
	problem(t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", h.owner(t, au), nil), 503, "account_not_merchant_owned")
	if n := len(fake.find("POST", "/v1/account_links")); n != 0 {
		t.Fatalf("onboarding links %d", n)
	}
	if n := h.count(t, au, `SELECT count(*) FROM payments.provider_accounts WHERE provider = 'stripe' AND external_account_id IS NOT NULL`); n != 0 {
		t.Fatalf("stored accounts %d", n)
	}
}

// platform_fee_bps is capped at 0 on every write path (the schema the settings store validates — the ops console's
// path too); no payment carries a fee.
func TestPlatformFeeIsCappedAtZero(t *testing.T) {
	h, _ := newLiveHarness(t)
	g, err := h.env.Deps.Settings.Get(h.ctx, nil, payments.ModuleID)
	if err != nil {
		t.Fatal(err)
	}
	g["platform_fee_bps"] = 150
	_, err = h.env.Deps.Settings.Set(h.ctx, nil, payments.ModuleID, g, "ops")
	if fe := apperr.From(err).Fields; err == nil || len(fe) == 0 || fe[0].Field != "platform_fee_bps" {
		t.Fatalf("a platform fee was accepted: %v", err)
	}
	au := h.tenant(t, "AU")
	if _, err := h.env.Deps.Settings.Set(h.ctx, &au, payments.ModuleID, map[string]any{"platform_fee_bps": 25}, "ops"); err == nil {
		t.Fatal("a per-workspace platform fee was accepted")
	}
	// a merchant cannot set it either, and reads 0
	tok := h.owner(t, au)
	problem(t, h.do(t, "PUT", "/v1/payments/settings", tok, map[string]any{"platform_fee_bps": 10}), 403, "setting_operator_only")
	rec := h.do(t, "GET", "/v1/payments/settings", tok, nil)
	if v := testkit.JSON[payments.SettingsView](t, rec); v.PlatformFeeBps != 0 {
		t.Fatalf("view %+v", v)
	}
	var stored int
	_ = h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.module_settings WHERE module_id = 'payments' AND data ? 'platform_fee_bps'
			AND (data->>'platform_fee_bps')::int <> 0`).Scan(&stored)
	})
	if stored != 0 {
		t.Fatalf("a non-zero platform fee was stored (%d rows)", stored)
	}
}

// Every rail tells the merchant the same thing (D-587): its own account, it is the seller, Owletly takes no cut.
func TestProvidersCarryTheMerchantRelationship(t *testing.T) {
	h := newHarness(t)
	for cc, rails := range map[string][]string{"BD": {"bkash"}, "AU": {"stripe"}} { // Nagad: Owletly's subscriptions only
		tid := h.tenant(t, cc)
		list := testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", h.owner(t, tid), nil))
		for _, name := range rails {
			r := providerOf(t, list.Data, name).Relationship
			if r.AccountHolder != "merchant" || r.Seller != "merchant" || r.OwletlyTakesCut || !strings.Contains(r.Notice, "takes no cut") ||
				!strings.Contains(r.Notice, "seller") {
				t.Errorf("%s %s: %+v", cc, name, r)
			}
			if name == "stripe" && (r.Dashboard != "stripe_full" || !strings.Contains(r.Notice, "own full Stripe account")) {
				t.Errorf("stripe: %+v", r)
			}
		}
	}
}
