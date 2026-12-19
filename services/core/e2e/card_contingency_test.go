package e2e

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// TestBangladeshCardContingency (founders 2026-12-03, D-585 / D-586 / D-587; runbook payments.md §3.2, §3.3, §10.5): bKash
// and Nagad stay the Bangladesh rails; if either rejects Owletly, operators switch it off from the ops console and Owletly runs
// on Visa / Mastercard — shoppers pay the business owner through the owner's OWN SSLCommerz store (Flow B), business
// owners pay their Owletly subscription through Stripe Billing on the team's account held by Lumetrix (Flow A). Both are
// built DORMANT: nothing changes for anyone until an operator switches them on, and only for Bangladeshi workspaces.
//
//	dormant_by_default        every switch is a manifest flag visible in ops with its default (contingencies off, kill
//	                          flags on); Dhaka Threads sees bKash, SSLCommerz listed unavailable (contingency_off)
//	                          and refused (enable, store credentials, checkout); its checkout page offers no card and its
//	                          billing has no card option
//	operator_switches         a fresh BD workspace: the operator switches bKash and Nagad OFF on both sides and both
//	                          contingency switches ON for that workspace only (audited per flag); the panel shows the
//	                          workspace's effective switches; Dhaka Threads stays dormant
//	shopper_pays_by_card      the merchant connects its own SSLCommerz store (password masked, base_url operator-only) →
//	                          no card until the shop's pages carry its details, identity number and four reviewed policies
//	                          (BUG-0600) → checkout offers cash on delivery and card only ("you pay the shop directly"),
//	                          the shopper ticks the unchecked consent box (refused without it) → a forged IPN
//	                          changes nothing → the TEST page approves → the browser's form POST return and the IPN are
//	                          hints, the pull captures → order paid, PREPAID auto-approved → books Dr 1155 / Cr 2310 and
//	                          SSLCommerz's fee Dr 6310 / Cr 1155 at capture; ledger balanced
//	advance_fee_by_card       a risky COD order's advance on shield's page: card is the only online option (wallets off),
//	                          paid by card → ready_for_dispatch → books holds the advance once on 1155
//	refund_by_card            a partial refund is pending until SSLCommerz reports it (ops payments.reconcile_provider) →
//	                          partially refunded, books Dr 2310 / Cr 1155, the order paid down; ledger balanced
//	subscription_by_card      the workspace's Owletly subscription: card option (Lumetrix, USD) next to the killed wallets;
//	                          held for review without the export evidence → tax details (business + BIN) → Stripe TEST
//	                          page → the subscription MOVES to the card rail (stripe, provider_managed, USD, Lumetrix) →
//	                          its invoice: OWL-INT, USD, settlement account stripe, AU GST export (GST_EXPORT) to a
//	                          Bangladeshi business, never adviser-verified → the revenue report shows it under
//	                          Stripe · Lumetrix and nothing under patiHash
//	au_workspace_unaffected   an Australian workspace with both contingency switches ON for it: no SSLCommerz anywhere
//	                          (not_in_country_pack), no card contingency in billing — exactly as before
//	restored                  the switches go back (also when a step failed): the BD workspace is dormant again (wallets
//	                          back, SSLCommerz contingency_off, no card at checkout) while the card payment taken under the
//	                          contingency stays refundable and the running card subscription continues (new card plan
//	                          changes 503 card_contingency_off) and can be cancelled; no workspace override is left
//
// Owletly's role (D-587) is asserted where it shows: the shopper's pages name the business owner as the seller, the card
// money is booked in the business owner's own books on the gateway clearing account, and Owletly's own revenue is only the
// subscription invoice.
func TestBangladeshCardContingency(t *testing.T) {
	e := E2E(t)

	pre := e.Ops.Get(t, "/ops/v1/payments/contingency").Expect(t, 200)
	if pre.J.Get("engaged.shopper").Bool() || pre.J.Get("engaged.subscription").Bool() || len(pre.J.Get("engaged.killed_global").Arr()) > 0 {
		t.Fatalf("the Bangladesh contingency is engaged globally on this stack (%s): the scenario asserts the dormant defaults — run it on a stack where operators have not switched it on",
			pre.J.Get("engaged"))
	}
	// the stack's tax configuration (never hard-coded as a legal fact): the AU rule's export code for a Bangladeshi business
	billingCfg := e.EffectiveSettings(t, "billing", "")
	exportCode := billingCfg.Get("tax.rules.AU.foreign_code").Str()
	cardCurrency := billingCfg.Get("bd_card_contingency_currency").Str()
	intlIssuer, bdIssuer := billingCfg.Get("issuer_intl.name").Str(), billingCfg.Get("issuer_bd.name").Str()
	if exportCode == "" || cardCurrency == "" || intlIssuer == "" || bdIssuer == "" {
		t.Fatalf("billing settings: AU foreign code %q, card currency %q, issuers %q / %q", exportCode, cardCurrency, intlIssuer, bdIssuer)
	}

	t.Run("dormant_by_default", func(t *testing.T) {
		e.verifyContingencySwitchesDeclared(t)
		pm := e.Ops.Get(t, "/ops/v1/modules/payments").Expect(t, 200)
		Eq(t, pm, "payments health: the shopper switch (global)", pm.J.Get("health.details.bd_card_contingency").Str(), "false")
		bm := e.Ops.Get(t, "/ops/v1/modules/billing").Expect(t, 200)
		Eq(t, bm, "billing health: the subscription switch (global)", bm.J.Get("health.details.bd_card_contingency.switch_global").Str(), "false")
		Eq(t, pre, "panel: billing card currency", pre.J.Get("billing.currency").Str(), cardCurrency)
		Eq(t, pre, "panel: billing card holder", pre.J.Get("billing.holder").Str(), "lumetrix")
		Check(t, pre, pre.J.Get("counsel.warning").Str() != "" && !pre.J.Get("counsel.blocked").Bool(),
			"panel: the counsel gate shows its warning and does not block a simulator stack: %s", pre.J.Get("counsel"))

		e.verifyDormantShopperSide(t, e.Owner, "the demo workspace")
		e.verifyDormantCheckout(t)
		e.verifyNoCardSubscription(t, e.Owner, "the demo workspace")
	})

	// --- the operator switches the contingency on for ONE fresh Bangladeshi workspace (a pilot) -------------------
	w := e.NewWorkspace(t, "BD", "BD Card")
	shop := "E2E BD Card " + e.RunID // the tenant name NewWorkspace gave it: the seller on the shopper's pages
	e.verifyDormantShopperSide(t, w.Owner, "a fresh Bangladeshi workspace")
	e.verifyNoCardSubscription(t, w.Owner, "a fresh Bangladeshi workspace")
	// while the switch is off a card purchase takes the usual path and is refused (D-508 holds)
	w.Owner.Post(t, "/v1/billing/subscription/checkout", map[string]any{"plan_code": "closer", "provider": "stripe"}).Expect(t, 400)

	switches := []struct {
		key   string
		value bool
	}{
		{"payments.provider.bkash.enabled", false},                                           // shoppers: the wallet rejects Owletly (Nagad: Owletly's subscriptions only since 2026-12-07)
		{"billing.provider.bkash.enabled", false}, {"billing.provider.nagad.enabled", false}, // Owletly's own invoices
		{"billing.suspend_on_nonpayment", false}, // merchants cannot pay by wallet any more (runbook §3.3 step 2)
		{"payments.bd_card_contingency", true}, {"billing.bd_card_contingency", true},
	}
	var restores []func()
	for _, s := range switches {
		restores = append(restores, e.OpsTenantFlag(t, s.key, w.ID, s.value))
	}
	// the Australian workspace gets BOTH contingency switches on too: they must change nothing outside Bangladesh
	au := e.NewWorkspace(t, "AU", "AU Unaffected")
	for _, k := range []string{"payments.bd_card_contingency", "billing.bd_card_contingency"} {
		restores = append(restores, e.OpsTenantFlag(t, k, au.ID, true))
	}

	t.Run("operator_switches", func(t *testing.T) {
		provs := e.waitProviders(t, w.Owner, "the wallets killed and SSLCommerz offered for the pilot workspace", func(p map[string]J) bool {
			return p["bkash"].Get("killed").Bool() && p["sslcommerz"].Get("available").Bool()
		})
		for _, name := range []string{"bkash"} {
			p := provs.byName[name]
			Check(t, provs.res, !p.Get("enabled").Bool() && p.Get("reason").Str() == "provider_killed", "%s after the kill flag: %s", name, p)
		}
		sc := provs.byName["sslcommerz"]
		Check(t, provs.res, !sc.Get("enabled").Bool() && !sc.Get("default").Bool() && sc.Get("reason").Str() == "disabled_for_tenant",
			"SSLCommerz is offered but never enabled for the merchant (the merchant connects its own store): %s", sc)
		Eq(t, provs.res, "Stripe stays outside Bangladesh's shopper rails", provs.byName["stripe"].Get("reason").Str(), "not_in_country_pack")

		// the panel for this workspace: every switch's effective value, its providers, its subscription (audited read)
		p := e.Ops.Get(t, "/ops/v1/payments/contingency?tenant_id="+w.ID+"&reason="+url.QueryEscape("e2e "+e.RunID)).Expect(t, 200)
		for _, s := range switches {
			sw, ok := p.J.Get("switches").Find(func(x J) bool { return x.Get("key").Str() == s.key })
			Check(t, p, ok, "panel: switch %s missing", s.key)
			Eq(t, p, "panel: "+s.key+" for the workspace", sw.Get("tenant_effective").Bool(), s.value)
			Eq(t, p, "panel: "+s.key+" globally (untouched)", sw.Get("global_effective").Bool(), !s.value)
			_, listed := sw.Get("overrides").Find(func(o J) bool { return o.Get("tenant_id").Str() == w.ID })
			Check(t, p, listed, "panel: the workspace's override of %s is not listed", s.key)
		}
		Check(t, p, !p.J.Get("engaged.shopper").Bool() && !p.J.Get("engaged.subscription").Bool(), "a pilot must not engage the contingency globally: %s", p.J.Get("engaged"))
		Check(t, p, p.J.Get("engaged.shopper_tenants").Int() >= 1 && p.J.Get("engaged.subscription_tenants").Int() >= 1, "panel: pilots not counted: %s", p.J.Get("engaged"))
		Check(t, p, p.J.Get("tenant.bangladesh").Bool() && !p.J.Get("tenant.on_card_rail").Bool(), "panel: workspace %s", p.J.Get("tenant"))
		psc, ok := p.J.Get("tenant.payment_providers").Find(func(x J) bool { return x.Get("name").Str() == "sslcommerz" })
		Check(t, p, ok && psc.Get("available").Bool(), "panel: the workspace's SSLCommerz is not offered: %s", p.J.Get("tenant.payment_providers"))
		Eq(t, p, "panel: the workspace's subscription rail (before any card purchase)", p.J.Get("tenant.subscription.rail").Str(), "bkash")
		seen := e.Ops.Get(t, "/ops/v1/audit?tenant_id="+w.ID+"&action=ops.tenant_data.viewed&resource=payments.contingency&reason="+url.QueryEscape("e2e "+e.RunID)).Expect(t, 200)
		Check(t, seen, len(seen.J.Get("data").Arr()) >= 1, "reading one workspace through the contingency panel is not audited")

		// every switch is audited with the operator's reason
		aud := e.Ops.Get(t, "/ops/v1/audit?tenant_id="+w.ID+"&action=ops.flag&limit=100&reason="+url.QueryEscape("e2e "+e.RunID)).Expect(t, 200)
		for _, s := range switches {
			_, ok := aud.J.Get("data").Find(func(r J) bool { return r.Get("resource_id").Str() == s.key })
			Check(t, aud, ok, "the flag write %s is not in the audit log", s.key)
		}

		// a per-workspace switch: Dhaka Threads is still dormant
		e.verifyDormantShopperSide(t, e.Owner, "the demo workspace while a pilot runs")
		e.verifyNoCardSubscription(t, e.Owner, "the demo workspace while a pilot runs")
	})

	var cardAttempt string // the captured card payment of the checkout order (refunded later)
	var cardOrder string
	var cardTotal int64
	var inflight *Res // a card checkout still open when the switch goes off

	t.Run("shopper_pays_by_card", func(t *testing.T) {
		// the merchant connects ITS OWN store: base_url is operator-only, the store password is masked on every read
		storeID, storePass := "e2e"+strings.ReplaceAll(e.RunID, "-", ""), "pw-"+e.RunID+"-secret"
		w.Owner.Put(t, "/v1/payments/settings", map[string]any{"credentials": map[string]any{"sslcommerz": map[string]any{
			"store_id": storeID, "store_passwd": storePass, "base_url": "https://evil.e2e.owletly.test"}}}).Problem(t, 403, "setting_operator_only")
		set := w.Owner.Put(t, "/v1/payments/settings", map[string]any{"credentials": map[string]any{"sslcommerz": map[string]any{
			"store_id": storeID, "store_passwd": storePass, "mode": "test", "channels": "auto"}}}).Expect(t, 200)
		Check(t, set, !strings.Contains(string(set.Body), storePass), "the store password is echoed back")
		Eq(t, set, "store id", set.J.Get("credentials.sslcommerz.store_id").Str(), storeID)
		Check(t, set, strings.Contains(set.J.Get("credentials.sslcommerz.store_passwd").Str(), "•"), "store password not masked: %q", set.J.Get("credentials.sslcommerz.store_passwd").Str())
		Check(t, set, set.J.Get("credentials.sslcommerz.complete").Bool() && set.J.Get("credentials.sslcommerz.available").Bool(), "store block %s", set.J.Get("credentials.sslcommerz"))
		Check(t, set, !strings.Contains(string(w.Owner.Get(t, "/v1/payments/settings").Expect(t, 200).Body), storePass), "the store password is readable")
		w.Owner.Post(t, "/v1/payments/providers/sslcommerz/enable", nil).Expect(t, 200)
		provs, pr := e.Providers(t, w.Owner)
		sc := provs["sslcommerz"]
		Check(t, pr, sc.Get("available").Bool() && sc.Get("enabled").Bool() && sc.Get("ready").Bool() && !sc.Get("default").Bool(), "SSLCommerz after the merchant enabled it: %s", sc)
		Eq(t, pr, "SSLCommerz methods", sc.Get("methods").String(), `["card"]`)
		Eq(t, pr, "SSLCommerz refunds by API", sc.Get("refund_mode").Str(), "api")
		Eq(t, pr, "SSLCommerz mode", sc.Get("mode").Str(), "simulator")

		// SSLCommerz's website review binds the page its card is offered on (BUG-0600): no card until the shop's pages
		// carry its details and policies (the setup checklist says what is missing)
		pid := w.Product(t, e, 180000, 70000, 10, "")
		token := w.Link(t, pid, 1)
		page := e.Public.Get(t, "/public/v1/checkout/links/"+token).Expect(t, 200)
		Eq(t, page, "no card while the shop's site is incomplete", strings.Join(optionMethods(page), ","), "cod")
		e.completeShopSite(t, w.Owner)

		// checkout: cash on delivery and card only (both wallets are off); the card note says who is paid
		page = e.Public.Get(t, "/public/v1/checkout/links/"+token).Expect(t, 200)
		Eq(t, page, "pay-first options with the wallets off", strings.Join(optionMethods(page), ","), "cod,online:sslcommerz")
		Eq(t, page, "the shop's legal name in the page's footer", page.J.Get("site.legal_name").Str(), shopLegalName)
		Eq(t, page, "the policies the shopper agrees to before paying online", page.J.Get("site.consent_policies").String(), `["terms","refund","privacy"]`)
		Eq(t, page, "cash on delivery stays the default", page.J.Get("payment.default").Str(), "cod")
		Eq(t, page, "checkout currency", page.J.Get("totals.currency").Str(), "BDT")
		Eq(t, page, "the seller on the checkout page is the business owner (no store name set: the workspace's)", page.J.Get("merchant.name").Str(), shop)
		card, _ := page.J.Get("payment.options").Find(func(o J) bool { return o.Get("method").Str() == "online:sslcommerz" })
		Eq(t, page, "card option kind", card.Get("kind").Str(), "online")
		Eq(t, page, "card option provider", card.Get("provider").Str(), "sslcommerz")
		Eq(t, page, "card option channel", card.Get("channel").Str(), "card")
		Eq(t, page, "card option label", card.Get("label").Str(), "Pay now by card (Visa / Mastercard)")
		Check(t, page, card.Get("label_bn").Str() != "" && card.Get("note_bn").Str() != "", "card option without its Bangla copy: %s", card)
		note := strings.ToLower(card.Get("note").Str())
		Check(t, page, strings.Contains(note, "pay the shop directly") && strings.Contains(note, "never on this page") &&
			!strings.Contains(note, "owletly"),
			"the card option must say the shopper pays the shop directly, enters card details only on the gateway's page, and never name the vendor (D-587): %q", card.Get("note").Str())
		e.Public.Post(t, "/public/v1/checkout/links/"+token+"/submit", SubmitBody(NewCustomer("Wallet "+e.RunID, 3), []Line{{pid, 1}}, "online:bkash", "")).Expect(t, 400)

		// paying online, the shopper first ticks the unchecked box (the shop's terms, refund and privacy policies)
		e.Public.Post(t, "/public/v1/checkout/links/"+token+"/submit", SubmitBody(NewCustomer("Card "+strings.ToUpper(e.RunID), 3), []Line{{pid, 1}},
			"online:sslcommerz", "")).Problem(t, 400, "validation_failed")
		stale := consented(page, SubmitBody(NewCustomer("Card "+strings.ToUpper(e.RunID), 3), []Line{{pid, 1}}, "online:sslcommerz", ""))
		stale["accepted_policies"] = []map[string]any{{"kind": "terms", "version": 0}}
		e.Public.Post(t, "/public/v1/checkout/links/"+token+"/submit", stale).Problem(t, 409, "policies_changed")
		sub := e.OnlineSubmit(t, token, consented(page, SubmitBody(NewCustomer("Card "+strings.ToUpper(e.RunID), 3), []Line{{pid, 1}}, "online:sslcommerz", "")))
		total := sub.J.Get("totals.total_minor").Int()
		Eq(t, sub, "the hosted page is SSLCommerz's", sub.J.Get("next_action.provider").Str(), "sslcommerz")
		Eq(t, sub, "status page payment method", sub.J.Get("payment.method").Str(), "card")
		o := w.Owner.Get(t, "/v1/sales/orders/by-number/"+url.PathEscape(sub.J.Get("order_number").Str())).Expect(t, 200)
		oid := o.J.Get("id").Str()
		Eq(t, o, "draft until paid", o.J.Get("status").Str(), "draft")
		Eq(t, o, "order payment method", o.J.Get("payment_method").Str(), "prepaid")
		Eq(t, o, "order payment provider", o.J.Get("payment_provider").Str(), "sslcommerz")
		atts := e.OrderAttempts(t, w.Owner, oid)
		Check(t, o, len(atts) == 1, "want one payment attempt, got %d", len(atts))
		aid := atts[0].Get("id").Str()
		ar := e.Attempt(t, w.Owner, aid)
		Eq(t, ar, "attempt provider", ar.J.Get("provider").Str(), "sslcommerz")
		Eq(t, ar, "attempt purpose", ar.J.Get("purpose").Str(), "order_prepayment")
		Eq(t, ar, "attempt amount == order total", ar.J.Get("amount.minor").Int(), total)
		Eq(t, ar, "attempt currency", ar.J.Get("amount.currency").Str(), "BDT")
		Eq(t, ar, "attempt status", ar.J.Get("status").Str(), "requires_action")
		trail := len(ar.J.Get("webhooks").Arr())

		// a forged IPN claiming the payment is VALID changes nothing (an IPN is a hint; a forged one is refused or ignored)
		ipn := url.Values{"tran_id": {ar.J.Get("provider_ref").Str()}, "status": {"VALID"}, "val_id": {"forged" + e.RunID},
			"amount": {Decimal(total)}, "currency": {"BDT"}, "store_id": {storeID}, "verify_key": {"amount,currency,status,store_id,tran_id,val_id"},
			"verify_sign": {strings.Repeat("0", 32)}}
		f := e.Public.Do(t, http.MethodPost, "/hooks/payments/sslcommerz", []byte(ipn.Encode()), Header("Content-Type", "application/x-www-form-urlencoded"))
		Check(t, f, f.Status < 500 && (f.Status >= 400 || f.J.Get("status").Str() == "ignored"), "a forged IPN must be refused or ignored, got %d", f.Status)
		after := e.Attempt(t, w.Owner, aid)
		Eq(t, after, "a forged IPN moves nothing", after.J.Get("status").Str(), "requires_action")
		Eq(t, after, "nothing captured by a forged IPN", after.J.Get("amount_captured.minor").Int(), 0)
		Eq(t, after, "a forged IPN is not recorded", len(after.J.Get("webhooks").Arr()), trail)

		// the TEST page (SSLCommerz's hosted page in production): the seller is the shop, the method a card
		sim := SimToken(t, sub, sub.J.Get("next_action.payment_url").Str())
		sp := e.SimPage(t, sim)
		Eq(t, sp, "TEST page provider", sp.J.Get("provider").Str(), "sslcommerz")
		Eq(t, sp, "TEST page amount", sp.J.Get("amount.minor").Int(), total)
		Eq(t, sp, "the seller on the payment page is the business owner", sp.J.Get("merchant").Str(), shop)
		Check(t, sp, strings.Contains(sp.J.Get("methods").String(), "card"), "the hosted page is a card page: %s", sp.J.Get("methods"))

		// the card is declined: the shopper may retry by card or fall back to cash on delivery
		statusToken := sub.J.Get("public_status_token").Str()
		dec := e.SimComplete(t, sim, "decline")
		e.WaitAttempt(t, w.Owner, aid, "failed")
		// verify before trust: SSLCommerz's browser return (a form POST) claiming VALID for the declined card is only a
		// hint — pulled, nothing is captured and the shopper is told the payment failed
		decRet := dec.J.Get("redirect_url").Str()
		Check(t, dec, strings.Contains(decRet, "/public/v1/payments/return/"), "declined session without a return redirect: %q", decRet)
		forged := e.Public.Do(t, http.MethodPost, e.Path(t, decRet), []byte("status=VALID&tran_id=forged&val_id=forged&amount="+Decimal(total)),
			Header("Content-Type", "application/x-www-form-urlencoded"), Header("Accept", "text/html")).Expect(t, 303)
		Check(t, forged, !strings.Contains(forged.Header.Get("Location"), "status=captured") && strings.Contains(forged.Header.Get("Location"), "status=failed"),
			"a forged VALID return for a declined card: %s", forged.Header.Get("Location"))
		Eq(t, e.Attempt(t, w.Owner, aid), "a forged return captures nothing", e.Attempt(t, w.Owner, aid).J.Get("amount_captured.minor").Int(), 0)
		fst := e.WaitOnlineState(t, statusToken, "failed")
		Check(t, fst, fst.J.Get("next_action.can_retry").Bool() && fst.J.Get("next_action.cod_available").Bool(),
			"a declined card payment must be retryable with cash on delivery as the fallback: %s", fst.J.Get("next_action"))
		rt := e.Public.Post(t, "/public/v1/checkout/orders/"+statusToken+"/pay", nil).Expect(t, 200)
		Eq(t, rt, "retry next action", rt.J.Get("next_action.type").Str(), "pay_online")
		atts = e.OrderAttempts(t, w.Owner, oid)
		Check(t, rt, len(atts) == 2 && atts[1].Get("provider").Str() == "sslcommerz", "the retry must open a second card attempt: %v", atts)
		declined := aid
		aid = atts[1].Get("id").Str()
		sim = SimToken(t, rt, rt.J.Get("next_action.payment_url").Str())
		done := e.SimComplete(t, sim, "approve")
		redirect := done.J.Get("redirect_url").Str()
		Check(t, done, strings.Contains(redirect, "/public/v1/payments/return/"), "approved session without a return redirect: %q", redirect)

		ar = e.WaitAttempt(t, w.Owner, aid, "captured")
		Eq(t, ar, "captured amount", ar.J.Get("amount_captured.minor").Int(), total)
		Eq(t, ar, "payment method (no card data)", ar.J.Get("payment_method.type").Str(), "card")
		for _, k := range ar.J.Get("payment_method").Keys() {
			Check(t, ar, k == "type" || k == "brand" || k == "last4" || k == "exp_month" || k == "exp_year", "card field %q stored (SAQ A)", k)
		}
		fee := ar.J.Get("fee.minor").Int()
		Check(t, ar, fee > 0 && fee < total && ar.J.Get("fee.currency").Str() == "BDT", "SSLCommerz's fee is recorded on the payment: %s", ar.J.Get("fee"))
		for _, wh := range ar.J.Get("webhooks").Arr() {
			Check(t, ar, !wh.Get("verified").Bool(), "an SSLCommerz notification is a hint, never verified: %s", wh)
		}
		// SSLCommerz sends the shopper back by form POST: a hint, pulled; it lands on the order page with the result
		back := e.Public.Do(t, http.MethodPost, e.Path(t, redirect), []byte("status=VALID&tran_id=forged&val_id=x&amount=1.00"),
			Header("Content-Type", "application/x-www-form-urlencoded"), Header("Accept", "text/html")).Expect(t, 303)
		loc := back.Header.Get("Location")
		Check(t, back, strings.Contains(loc, "status=captured") && strings.Contains(loc, "payment_attempt="+aid), "return redirect %q", loc)

		// the order: paid → pending_verification → shield PREPAID auto-approve
		o = e.Eventually(t, "the card-paid order to be approved", func() (*Res, bool) {
			r := w.Owner.Get(t, "/v1/sales/orders/"+oid)
			st := r.J.Get("status").Str()
			return r, st == "ready_for_dispatch" || st == "dispatched"
		})
		Eq(t, o, "order paid by card", o.J.Get("paid_minor").Int(), total)
		Eq(t, o, "nothing due on delivery", o.J.Get("due_minor").Int(), 0)
		var paidStep, approved bool
		for _, h := range o.J.Get("history").Arr() {
			paidStep = paidStep || (h.Get("from_status").Str() == "draft" && h.Get("to_status").Str() == "pending_verification")
			approved = approved || (h.Get("from_status").Str() == "pending_verification" && h.Get("to_status").Str() == "ready_for_dispatch")
		}
		Check(t, o, paidStep && approved, "order history should go draft → pending_verification (paid) → ready_for_dispatch")
		sv := e.Eventually(t, "shield's PREPAID auto-approval", func() (*Res, bool) {
			r := w.Owner.Get(t, "/v1/shield/orders/"+oid)
			_, ok := r.J.Get("assessment.reasons").Find(func(x J) bool { return x.Get("code").Str() == "PREPAID" })
			return r, r.Status == 200 && ok
		})
		Eq(t, sv, "shield decision", sv.J.Get("assessment.decision").Str(), "auto_approve")
		st := e.WaitOnlineState(t, sub.J.Get("public_status_token").Str(), "paid")
		Eq(t, st, "order page: method", st.J.Get("payment.method").Str(), "card")
		Eq(t, st, "order page: provider", st.J.Get("payment.provider").Str(), "sslcommerz")

		// books (the business owner's own ledger): the card money on card & gateway clearing, SSLCommerz's fee at capture
		bp := e.Eventually(t, "books to record the card capture", func() (*Res, bool) {
			r := w.Owner.Get(t, "/v1/books/payments?order_id="+oid)
			_, ok := r.J.Get("data").Find(func(x J) bool {
				return x.Get("source_ref").Str() == "attempt:"+aid+":captured" && x.Get("state").Str() == "posted"
			})
			return r, r.Status == 200 && ok
		})
		Eq(t, bp, "books payments of the card order (exactly once; the declined card took nothing)", len(bp.J.Get("data").Arr()), 1)
		_, booked := bp.J.Get("data").Find(func(x J) bool { return strings.Contains(x.Get("source_ref").Str(), declined) })
		Check(t, bp, !booked, "the declined card attempt was booked")
		cp := bp.J.Get("data.0")
		Eq(t, bp, "books payment method", cp.Get("method").Str(), "card")
		Eq(t, bp, "books payment amount", cp.Get("amount_minor").Int(), total)
		Eq(t, bp, "books payment source", cp.Get("source_module").Str(), "payments")
		ent, byCode := entryByCode(t, w.Owner, cp.Get("entry_id").Str())
		Eq(t, ent, "capture entry: Dr card & gateway clearing (1155)", byCode["1155"], total)
		Eq(t, ent, "capture entry: Cr customer advances (2310)", -byCode["2310"], total)
		tb := e.Eventually(t, "books to post SSLCommerz's fee at capture", func() (*Res, bool) {
			r := w.Owner.Get(t, "/v1/books/reports/trial-balance")
			return r, r.Status == 200 && trialNet(r, "6310") == fee
		})
		Eq(t, tb, "gateway fees (6310) = SSLCommerz's fee", trialNet(tb, "6310"), fee)
		Eq(t, tb, "card & gateway clearing (1155) = what SSLCommerz owes the shop", trialNet(tb, "1155"), total-fee)
		e.LedgerBalancedFor(t, w.Owner)
		cardAttempt, cardOrder, cardTotal = aid, oid, total

		// a shopper is still on the card page when the operator switches the contingency off (restored below)
		inflight = e.OnlineSubmit(t, w.Link(t, pid, 1), consented(page, SubmitBody(NewCustomer("Inflight "+strings.ToUpper(e.RunID), 3), []Line{{pid, 1}}, "online:sslcommerz", "")))
	})

	t.Run("advance_fee_by_card", func(t *testing.T) {
		w.Owner.Put(t, "/v1/shield/settings", map[string]any{"new_customer_policy": "advance",
			"voice_quiet_hours": map[string]any{"start": "00:00", "end": "00:00"}}).Expect(t, 200)
		pid := w.Product(t, e, 240000, 100000, 5, "")
		sub := e.Submit(t, w.Link(t, pid, 1), SubmitBody(NewCustomer("Advance "+strings.ToUpper(e.RunID), 1), []Line{{pid, 1}}, "cod", ""))
		oid := w.Owner.Get(t, "/v1/sales/orders/by-number/"+url.PathEscape(sub.J.Get("order_number").Str())).Expect(t, 200).J.Get("id").Str()
		e.Eventually(t, "the new customer's order to ask for an advance", func() (*Res, bool) {
			r := w.Owner.Get(t, "/v1/sales/orders/"+oid)
			return r, r.J.Get("status").Str() == "advance_required"
		})
		st := e.Eventually(t, "the order status page to ask for the advance with its link", func() (*Res, bool) {
			r := e.Public.Get(t, "/public/v1/checkout/orders/"+sub.J.Get("public_status_token").Str()+"/status")
			return r, r.J.Get("next_action.type").Str() == "pay_advance" && r.J.Get("next_action.payment_url").Str() != ""
		})
		fee := st.J.Get("next_action.amount_minor").Int()
		payToken := LinkToken(st.J.Get("next_action.payment_url").Str())

		pg := e.Public.Get(t, "/public/v1/shield/advance/"+payToken).Expect(t, 200)
		Eq(t, pg, "advance amount", pg.J.Get("amount_minor").Int(), fee)
		Eq(t, pg, "advance rail", pg.J.Get("rail").Str(), "payments")
		Eq(t, pg, "advance country", pg.J.Get("country").Str(), "BD")
		Eq(t, pg, "the seller on the advance page is the business owner", pg.J.Get("merchant").Str(), shop)
		Eq(t, pg, "with both wallets off the card is the only online option", pg.J.Get("providers").String(), `["sslcommerz"]`)
		opt := pg.J.Get("provider_options.0")
		Eq(t, pg, "card option label", opt.Get("label").Str(), "Card (Visa / Mastercard)")
		Eq(t, pg, "card option refunds", opt.Get("refund_mode").Str(), "api")
		Check(t, pg, strings.Contains(opt.Get("note").Str(), "pay the shop directly"), "the advance page must say the shopper pays the shop directly: %s", opt)
		// the seller disclosure names the business owner with the registration number the shop's pages carry (DCOG 2021
		// ৩.১.১২; completeShopSite set it in shopper_pays_by_card, BUG-0600)
		sd, _ := pg.J.Get("disclosures").Find(func(d J) bool { return d.Get("key").Str() == "seller" })
		Check(t, pg, strings.Contains(sd.Get("en").Str(), "Seller: "+shop+" (Trade licence "+shopIdentityNumber+")."),
			"the seller disclosure must name the business owner and its trade licence: %q", sd.Get("en").Str())
		Check(t, pg, strings.Contains(sd.Get("bn").Str(), "(ট্রেড লাইসেন্স "+shopIdentityNumber+")"),
			"the Bangla seller disclosure must carry the trade licence: %q", sd.Get("bn").Str())
		Check(t, pg, len(pg.J.Get("disclosures").Arr()) > 0, "the advance page shows no disclosures before payment")
		e.Public.Post(t, "/public/v1/shield/advance/"+payToken+"/pay", map[string]any{"provider": "bkash"}).Expect(t, 400, 422, 503)

		// the shop published its policies (shopper_pays_by_card): shield's pay waits for the payer's consent, which the
		// advance page records with checkout first, naming the versions it shows (BUG-0600)
		e.Public.Post(t, "/public/v1/shield/advance/"+payToken+"/pay", map[string]any{"provider": "sslcommerz"}).Problem(t, 422, "consent_required")
		advPage := e.Public.Get(t, "/public/v1/checkout/links/"+payToken).Expect(t, 200)
		Eq(t, advPage, "the advance page's consent policies", advPage.J.Get("site.consent_policies").String(), `["terms","refund","privacy"]`)
		rc := e.Public.Post(t, "/public/v1/checkout/links/"+payToken+"/consent", consented(advPage, map[string]any{})).Expect(t, 200)
		Check(t, rc, rc.J.Get("recorded").Bool(), "the advance page's consent was not recorded: %s", rc.Body)
		pay := e.Public.Post(t, "/public/v1/shield/advance/"+payToken+"/pay", map[string]any{"provider": "sslcommerz"}).Expect(t, 200)
		Eq(t, pay, "pay rail", pay.J.Get("rail").Str(), "payments")
		Eq(t, pay, "pay provider", pay.J.Get("provider").Str(), "sslcommerz")
		aid := pay.J.Get("attempt_id").Str()
		at := e.Attempt(t, w.Owner, aid)
		Eq(t, at, "attempt purpose", at.J.Get("purpose").Str(), "advance_fee")
		Eq(t, at, "attempt amount == the advance", at.J.Get("amount.minor").Int(), fee)
		Eq(t, at, "attempt order", at.J.Get("ref_id").Str(), oid)
		sim := SimToken(t, pay, pay.J.Get("next_action.url").Str())
		sp := e.SimPage(t, sim)
		Eq(t, sp, "TEST page provider", sp.J.Get("provider").Str(), "sslcommerz")
		Eq(t, sp, "TEST page amount", sp.J.Get("amount.minor").Int(), fee)
		done := e.SimComplete(t, sim, "approve")
		Check(t, done, strings.Contains(e.followReturn(t, done.J.Get("redirect_url").Str()), "payment=paid"), "the payer's return did not report the advance paid")
		e.WaitAttempt(t, w.Owner, aid, "captured")
		e.Eventually(t, "the advance to be paid", func() (*Res, bool) {
			r := e.Public.Get(t, "/public/v1/shield/advance/"+payToken)
			return r, r.J.Get("status").Str() == "paid"
		})
		o := e.Eventually(t, "the order to go on once the advance is paid", func() (*Res, bool) {
			r := w.Owner.Get(t, "/v1/sales/orders/"+oid)
			st := r.J.Get("status").Str()
			return r, st == "ready_for_dispatch" || st == "dispatched"
		})
		Eq(t, o, "advance paid on the order", o.J.Get("advance_paid_minor").Int(), fee)
		sv := w.Owner.Get(t, "/v1/shield/orders/"+oid).Expect(t, 200)
		Eq(t, sv, "advance provider", latestAdvance(sv.J).Get("provider").Str(), "sslcommerz")
		Eq(t, sv, "advance status", latestAdvance(sv.J).Get("status").Str(), "paid")

		key := "attempt:" + aid + ":captured:advance"
		bp := e.Eventually(t, "books to post the advance "+key, func() (*Res, bool) {
			r := w.Owner.Get(t, "/v1/books/payments?order_id="+oid)
			_, ok := r.J.Get("data").Find(func(x J) bool { return x.Get("source_ref").Str() == key && x.Get("state").Str() == "posted" })
			return r, r.Status == 200 && ok
		})
		var inbound []string
		var cp J
		for _, x := range bp.J.Get("data").Arr() {
			if x.Get("direction").Str() == "inbound" {
				inbound = append(inbound, x.Get("source_module").Str()+"/"+x.Get("source_ref").Str()+"/"+x.Get("method").Str())
				if x.Get("source_ref").Str() == key {
					cp = x
				}
			}
		}
		Eq(t, bp, "advance payments in books (exactly once)", strings.Join(inbound, ","), "payments/"+key+"/card")
		ent, byCode := entryByCode(t, w.Owner, cp.Get("entry_id").Str())
		Eq(t, ent, "advance entry: Dr card & gateway clearing (1155)", byCode["1155"], fee)
		Eq(t, ent, "advance entry: Cr customer advances (2310)", -byCode["2310"], fee)
		e.LedgerBalancedFor(t, w.Owner)

		// the shop cancels the order: shield refunds the advance in full to the same card through SSLCommerz — pending
		// until SSLCommerz reports it (the reconcile job; here the ops action), then recorded once
		w.Owner.Post(t, "/v1/sales/orders/"+oid+"/cancel", map[string]any{"reason": "customer cancelled (e2e)"}).Expect(t, 200)
		e.Eventually(t, "shield to ask SSLCommerz for the advance's refund", func() (*Res, bool) {
			r := w.Owner.Get(t, "/v1/payments/attempts/"+aid)
			_, ok := r.J.Get("refunds").Find(func(x J) bool { return x.Get("amount.minor").Int() == fee })
			return r, ok
		})
		e.OpsAction(t, "payments", "payments.reconcile_provider", w.ID, map[string]any{"provider": "sslcommerz"})
		ra := e.WaitAttempt(t, w.Owner, aid, "refunded")
		Eq(t, ra, "advance refunded in full", ra.J.Get("amount_refunded.minor").Int(), fee)
		e.Eventually(t, "shield to record the card refund", func() (*Res, bool) {
			r := w.Owner.Get(t, "/v1/shield/orders/"+oid)
			return r, latestAdvance(r.J).Get("status").Str() == "refunded" && latestAdvance(r.J).Get("refunded_amount_minor").Int() == fee
		})
		out := e.Eventually(t, "books to post the advance refund", func() (*Res, bool) {
			r := w.Owner.Get(t, "/v1/books/payments?order_id="+oid)
			_, ok := r.J.Get("data").Find(func(x J) bool { return x.Get("direction").Str() == "outbound" && x.Get("state").Str() == "posted" })
			return r, r.Status == 200 && ok
		})
		var outbound []J
		for _, x := range out.J.Get("data").Arr() {
			if x.Get("direction").Str() == "outbound" {
				outbound = append(outbound, x)
			}
		}
		Eq(t, out, "advance refunds in books (exactly once)", len(outbound), 1)
		Eq(t, out, "advance refund amount", outbound[0].Get("amount_minor").Int(), fee)
		ent, byCode = entryByCode(t, w.Owner, outbound[0].Get("entry_id").Str())
		Eq(t, ent, "advance refund: Cr card & gateway clearing (1155)", -byCode["1155"], fee)
		Eq(t, ent, "advance refund: Dr customer advances (2310)", byCode["2310"], fee)
		e.LedgerBalancedFor(t, w.Owner)
	})

	t.Run("refund_by_card", func(t *testing.T) {
		if cardAttempt == "" {
			t.Skip("no card payment to refund (shopper_pays_by_card failed)")
		}
		refund := cardTotal / 4
		w.Owner.Post(t, "/v1/payments/attempts/"+cardAttempt+"/refund", map[string]any{"amount": map[string]any{"minor": cardTotal + 1, "currency": "BDT"},
			"reason": "too much"}).Problem(t, 422, "refund_exceeds_captured")
		rf := w.Owner.Post(t, "/v1/payments/attempts/"+cardAttempt+"/refund", map[string]any{"amount": map[string]any{"minor": refund, "currency": "BDT"},
			"reason": "e2e size exchange " + e.RunID}).Expect(t, 202) // accepted, not done
		Eq(t, rf, "an SSLCommerz refund is pending until SSLCommerz reports it", rf.J.Get("status").Str(), "pending")
		refundID := rf.J.Get("id").Str()
		a := e.Attempt(t, w.Owner, cardAttempt)
		Eq(t, a, "nothing refunded before SSLCommerz reports it", a.J.Get("amount_refunded.minor").Int(), 0)
		w.Owner.Post(t, "/v1/payments/attempts/"+cardAttempt+"/refund", map[string]any{"amount": map[string]any{"minor": 100, "currency": "BDT"},
			"reason": "again"}).Problem(t, 409, "refund_in_progress")

		// payments' reconcile job asks SSLCommerz for the refund's status (here run at once through the ops action)
		x := e.OpsAction(t, "payments", "payments.reconcile_provider", w.ID, map[string]any{"provider": "sslcommerz"})
		Check(t, x, x.Status == 200, "reconcile")
		a = e.WaitAttempt(t, w.Owner, cardAttempt, "partially_refunded")
		Eq(t, a, "refunded", a.J.Get("amount_refunded.minor").Int(), refund)
		Eq(t, a, "still refundable", a.J.Get("amount_refundable.minor").Int(), cardTotal-refund)

		out := e.Eventually(t, "books to post the card refund", func() (*Res, bool) {
			r := w.Owner.Get(t, "/v1/books/payments?order_id="+cardOrder)
			_, ok := r.J.Get("data").Find(func(x J) bool {
				return x.Get("source_ref").Str() == "refund:"+refundID && x.Get("state").Str() == "posted"
			})
			return r, r.Status == 200 && ok
		})
		rp, _ := out.J.Get("data").Find(func(x J) bool { return x.Get("source_ref").Str() == "refund:"+refundID })
		Eq(t, out, "refund direction", rp.Get("direction").Str(), "outbound")
		Eq(t, out, "refund amount", rp.Get("amount_minor").Int(), refund)
		ent, byCode := entryByCode(t, w.Owner, rp.Get("entry_id").Str())
		Eq(t, ent, "refund entry: Cr card & gateway clearing (1155)", -byCode["1155"], refund)
		Eq(t, ent, "refund entry: Dr customer advances (2310)", byCode["2310"], refund)
		o := e.Eventually(t, "the order to show the refund (paid down, due up)", func() (*Res, bool) {
			r := w.Owner.Get(t, "/v1/sales/orders/"+cardOrder)
			return r, r.J.Get("paid_minor").Int() == cardTotal-refund && r.J.Get("due_minor").Int() == refund
		})
		Check(t, o, o.Status == 200, "order")
		e.LedgerBalancedFor(t, w.Owner)
	})

	var cardInvoice J
	t.Run("subscription_by_card", func(t *testing.T) {
		// the revenue window starts here: the earlier steps issue no Owletly invoice, and the scenarios that ran before this
		// one (billing, a second or more earlier) stay outside it
		start := time.Now().UTC().Truncate(time.Second)
		s := e.WaitSubscription(t, w.Owner, "the card option offered to the pilot workspace", func(j J) bool { return j.Get("card_contingency.offered").Bool() })
		cc := s.J.Get("card_contingency")
		Eq(t, s, "still on its own rail", s.J.Get("rail").Str(), "bkash")
		Check(t, s, !cc.Get("active").Bool() && cc.Get("ready").Bool() && cc.Get("reason").Str() == "", "card option %s", cc)
		Eq(t, s, "card provider", cc.Get("provider").Str(), "stripe")
		Eq(t, s, "card currency", cc.Get("currency").Str(), cardCurrency)
		Eq(t, s, "card invoices' issuer", cc.Get("issuer").Str(), intlIssuer)
		Eq(t, s, "card money's holder", cc.Get("holder").Str(), "lumetrix")
		Eq(t, s, "card mode", cc.Get("mode").Str(), "simulator")
		Check(t, s, strings.Contains(cc.Get("notice").Str(), intlIssuer) && strings.Contains(cc.Get("notice").Str(), bdIssuer) && cc.Get("notice_bn").Str() != "",
			"the notice must say the invoices then come from %s instead of %s: %q", intlIssuer, bdIssuer, cc.Get("notice").Str())
		// the card never pays a BDT invoice: the pay buttons stay the (killed) wallets
		var pays []string
		for _, p := range s.J.Get("pay_providers").Arr() {
			pays = append(pays, p.Get("name").Str())
			Check(t, s, !p.Get("usable").Bool(), "the killed wallet %s is still usable for Owletly's invoices: %s", p.Get("name").Str(), p)
			// the internal holder entity is for operators' revenue reports only (B-01, review 2026-12-08): the merchant
			// sees the public issuer
			Check(t, s, !p.Get("holder").Exists(), "the merchant is shown the internal holder of %s: %s", p.Get("name").Str(), p)
			Eq(t, s, "BDT invoices' issuer", p.Get("holder_entity").Str(), bdIssuer)
		}
		Check(t, s, !strings.Contains(strings.ToLower(string(s.Body)), "patihash"), "the subscription names patiHash to the merchant")
		Eq(t, s, "pay buttons of BDT invoices", strings.Join(pays, ","), "bkash,nagad")

		// paying Owletly by wallet is impossible while both wallets are off: refused, no invoice left behind
		w.Owner.Post(t, "/v1/billing/subscription/checkout", map[string]any{"plan_code": "closer"}).Problem(t, 503, "payment_provider_unavailable")
		Eq(t, w.Owner.Get(t, "/v1/billing/invoices").Expect(t, 200), "invoices after the refused wallet purchase",
			len(w.Owner.Get(t, "/v1/billing/invoices").Expect(t, 200).J.Get("data").Arr()), 0)

		// the trial is over (an operator ends it), so the card is charged at once
		e.OpsAction(t, "billing", "billing.set_plan", w.ID, map[string]any{"plan_code": "free", "reason": "e2e: trial over"})
		e.WaitSubscription(t, w.Owner, "the free plan", func(j J) bool { return j.Get("plan").Str() == "free" && j.Get("status").Str() == "active" })
		plans := w.Owner.Get(t, "/v1/billing/plans").Expect(t, 200)
		closer, _ := plans.J.Get("data").Find(func(p J) bool { return p.Get("code").Str() == "closer" })
		free, _ := plans.J.Get("data").Find(func(p J) bool { return p.Get("code").Str() == "free" })
		Eq(t, plans, "closer's own price stays BDT", closer.Get("amount.currency").Str(), "BDT")
		Eq(t, plans, "closer's card price currency", closer.Get("card.amount.currency").Str(), cardCurrency)
		Eq(t, plans, "closer's card price issuer", closer.Get("card.issuer").Str(), intlIssuer)
		Check(t, plans, closer.Get("card.tax_review_required").Bool(), "without tax details the card price must say the purchase would be held: %s", closer.Get("card"))
		Check(t, plans, !free.Get("card").Exists(), "the free plan has no card price")
		price := closer.Get("card.amount.minor").Int()
		Check(t, plans, price > 0, "closer has no card price")

		// no export evidence → held for review, nothing changed
		w.Owner.Post(t, "/v1/billing/subscription/checkout", map[string]any{"plan_code": "closer", "provider": "card"}).Problem(t, 422, "tax_review_required")
		Eq(t, e.Subscription(t, w.Owner), "a held purchase leaves the rail", e.Subscription(t, w.Owner).J.Get("rail").Str(), "bkash")
		bin := "E2E-BIN-" + strings.ToUpper(e.RunID)
		w.Owner.Put(t, "/v1/billing/tax-profile", map[string]any{"legal_name": shop + " Ltd", "address": "Banani, Dhaka", "tax_id": bin,
			"business_status": "business", "australian_establishment": false}).Expect(t, 200)
		plans = w.Owner.Get(t, "/v1/billing/plans").Expect(t, 200)
		closer, _ = plans.J.Get("data").Find(func(p J) bool { return p.Get("code").Str() == "closer" })
		Check(t, plans, !closer.Get("card.tax_review_required").Bool() && closer.Get("card.tax_label").Str() != "", "card price with the evidence: %s", closer.Get("card"))

		co := w.Owner.Post(t, "/v1/billing/subscription/checkout", map[string]any{"plan_code": "closer", "provider": "stripe"}).Expect(t, 200)
		Eq(t, co, "Stripe Checkout redirect", co.J.Get("next_action.type").Str(), "redirect")
		Check(t, co, !co.J.Get("invoice").Exists(), "a card purchase issues no BDT invoice: %s", co.J.Get("invoice"))
		Eq(t, e.Subscription(t, w.Owner), "the workspace stays on its rail until Stripe confirms", e.Subscription(t, w.Owner).J.Get("rail").Str(), "bkash")
		sim := SimToken(t, co, co.J.Get("next_action.url").Str())
		sp := e.SimPage(t, sim)
		Eq(t, sp, "subscription page", sp.J.Get("kind").Str(), "subscription")
		Eq(t, sp, "TEST page owner", sp.J.Get("owner").Str(), "billing")
		Eq(t, sp, "card price", sp.J.Get("price.amount.minor").Int(), price)
		Eq(t, sp, "card price currency", sp.J.Get("price.amount.currency").Str(), cardCurrency)
		Eq(t, sp, "no trial left", sp.J.Get("trial_days").Int(), 0)
		paid := e.SimComplete(t, sim, "approve")

		// the subscription MOVES to the card rail (verified webhooks and a pull, never the redirect)
		s = e.WaitSubscription(t, w.Owner, "active on closer on the card rail", func(j J) bool {
			return j.Get("rail").Str() == "stripe" && j.Get("status").Str() == "active" && j.Get("plan").Str() == "closer"
		})
		Eq(t, s, "card rail collection", s.J.Get("collection").Str(), "provider_managed")
		Eq(t, s, "card rail currency", s.J.Get("currency").Str(), cardCurrency)
		Eq(t, s, "card rail issuer", s.J.Get("legal_issuer").Str(), intlIssuer)
		Check(t, s, s.J.Get("card_contingency.active").Bool(), "the view does not say the subscription is on the card rail: %s", s.J.Get("card_contingency"))
		var pays2 []string
		for _, p := range s.J.Get("pay_providers").Arr() {
			pays2 = append(pays2, p.Get("name").Str())
		}
		Eq(t, s, "pay providers on the card rail", strings.Join(pays2, ","), "stripe")
		_, told := s.J.Get("notifications").Find(func(n J) bool { return n.Get("kind").Str() == "card_contingency_started" })
		Check(t, s, told, "the owner is not told the subscription moved to the card: %s", s.J.Get("notifications"))
		// the owner's browser comes back through the return link: the session is pulled on the card rail (nothing in
		// the query is trusted) and the console is told the subscription is active
		ret := paid.J.Get("redirect_url").Str()
		Check(t, paid, strings.Contains(ret, "/public/v1/billing/return/"), "the card checkout has no return link: %q", ret)
		back := e.Public.Get(t, e.Path(t, ret)).Expect(t, 303)
		Check(t, back, strings.Contains(back.Header.Get("Location"), "result=active"), "billing return redirect %q", back.Header.Get("Location"))

		list := e.Eventually(t, "the Stripe invoice to be mirrored as paid", func() (*Res, bool) {
			r := w.Owner.Get(t, "/v1/billing/invoices")
			_, ok := r.J.Get("data").Find(func(x J) bool { return x.Get("kind").Str() == "provider" && x.Get("status").Str() == "paid" })
			return r, r.Status == 200 && ok
		})
		Eq(t, list, "Owletly invoices of the workspace (only the card one)", len(list.J.Get("data").Arr()), 1)
		pi, _ := list.J.Get("data").Find(func(x J) bool { return x.Get("kind").Str() == "provider" })
		inv := w.Owner.Get(t, "/v1/billing/invoices/"+pi.Get("id").Str()).Expect(t, 200)
		j := inv.J
		Check(t, inv, strings.HasPrefix(j.Get("number").Str(), fmt.Sprintf("OWL-INT-%d-", time.Now().UTC().Year())) ||
			strings.HasPrefix(j.Get("number").Str(), fmt.Sprintf("OWL-INT-%d-", fiscalYear(time.Now(), "Australia/Sydney", 1))),
			"card invoice number %q: the international sequence", j.Get("number").Str())
		Eq(t, inv, "card invoice rail", j.Get("rail").Str(), "stripe")
		Eq(t, inv, "card invoice currency", j.Get("currency").Str(), cardCurrency)
		Eq(t, inv, "card invoice settlement account", j.Get("account").Str(), "stripe")
		Eq(t, inv, "card invoice issuer", j.Get("legal_issuer.name").Str(), intlIssuer)
		Eq(t, inv, "card invoice status", j.Get("status").Str(), "paid")
		Eq(t, inv, "tax collected by the provider", j.Get("tax_status").Str(), "provider")
		tax := j.Get("tax")
		Eq(t, inv, "tax regime: the issuer's (AU GST)", tax.Get("regime").Str(), "AU_GST")
		Eq(t, inv, "tax country: the issuer's", tax.Get("country").Str(), "AU")
		Eq(t, inv, "tax code: the configured export code", tax.Get("code").Str(), exportCode)
		Eq(t, inv, "buyer country", tax.Get("buyer.country").Str(), "BD")
		Eq(t, inv, "buyer tax id (BIN) on the invoice", tax.Get("buyer.id").Str(), bin)
		Check(t, inv, !tax.Get("verified_by_adviser").Bool(), "the card invoice claims adviser verification")
		Check(t, inv, strings.Contains(tax.Get("warnings").String(), "Card contingency"), "the card invoice does not carry the contingency's tax warning: %s", tax.Get("warnings"))
		rate := tax.Get("rate_bps").Int()
		auRate := regimeRate(t, au, exportCode) // the regime's rate of that code, read from an Australian workspace's books
		Eq(t, inv, "tax rate (the regime's rate of the export code)", rate, auRate)
		_, wantTax := ExpectedTax(price, rate, billingCfg.Get("tax.price_basis."+cardCurrency).Str() == "inclusive")
		Eq(t, inv, "tax amount", j.Get("tax_minor").Int(), wantTax)
		Eq(t, inv, "net + tax == total", j.Get("net_minor").Int()+j.Get("tax_minor").Int(), j.Get("amount_minor").Int())
		cardInvoice = j

		ob := e.Ops.Get(t, "/ops/v1/tenants/"+w.ID+"/billing?reason=e2e").Expect(t, 200)
		Eq(t, ob, "ops: rail", ob.J.Get("subscription.rail").Str(), "stripe")
		Check(t, ob, ob.J.Get("in_good_standing").Bool(), "ops: a paid card subscription is in good standing")
		p := e.Ops.Get(t, "/ops/v1/payments/contingency?tenant_id="+w.ID+"&reason="+url.QueryEscape("e2e "+e.RunID)).Expect(t, 200)
		Check(t, p, p.J.Get("tenant.on_card_rail").Bool(), "panel: the workspace is not shown on the card rail: %s", p.J.Get("tenant"))
		Check(t, p, p.J.Get("billing.card_rail_workspaces").Int() >= 1, "panel: card rail workspaces %s", p.J.Get("billing.card_rail_workspaces"))

		// Owletly's revenue over exactly this test's window: the card invoice under Stripe · Lumetrix, nothing for patiHash
		end := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
		window := "from=" + url.QueryEscape(start.Format(time.RFC3339)) + "&to=" + url.QueryEscape(end.Format(time.RFC3339)) + "&reporting_currency=" + cardCurrency
		rep := e.Ops.Get(t, "/ops/v1/billing/revenue?"+window).Expect(t, 200)
		Check(t, rep, rep.J.Get("reconciliation.balanced").Bool(), "the report's levels do not reconcile: %s", rep.J.Get("reconciliation"))
		accts := rep.J.Get("by_account").Arr()
		Eq(t, rep, "settlement accounts with revenue in the window", len(accts), 1)
		want := revFigures{invoices: 1, invoiced: j.Get("amount_minor").Int(), net: j.Get("net_minor").Int(), tax: j.Get("tax_minor").Int()}
		a := accts[0]
		Eq(t, rep, "account", a.Get("account").Str(), "stripe")
		Eq(t, rep, "holder of the card money", a.Get("holder").Str(), "lumetrix")
		Eq(t, rep, "currency", a.Get("currency").Str(), cardCurrency)
		want.check(t, rep, "account stripe (Lumetrix)", a)
		for _, h := range rep.J.Get("by_holder").Arr() {
			Check(t, rep, h.Get("holder").Str() == "lumetrix", "the card payment is credited to %s: %s", h.Get("holder").Str(), h)
			want.check(t, rep, "holder lumetrix", h)
		}
		lu := e.Ops.Get(t, "/ops/v1/billing/revenue?"+window+"&holder=lumetrix&account=stripe&currency="+cardCurrency).Expect(t, 200)
		want.check(t, lu, "filtered: Stripe · Lumetrix", lu.J.Get("by_holder.0"))
		ph := e.Ops.Get(t, "/ops/v1/billing/revenue?"+window+"&holder=patihash").Expect(t, 200)
		Eq(t, ph, "patiHash revenue in the window", len(ph.J.Get("by_account").Arr()), 0)
	})

	t.Run("au_workspace_unaffected", func(t *testing.T) {
		provs, pr := e.Providers(t, au.Owner)
		_, listed := provs["sslcommerz"]
		Check(t, pr, !listed, "an Australian workspace sees SSLCommerz with the contingency switched on for it: %s", provs["sslcommerz"])
		var available []string
		for name, p := range provs {
			if p.Get("available").Bool() {
				available = append(available, name)
			}
		}
		Eq(t, pr, "providers available to an AU workspace", strings.Join(available, ","), "stripe")
		en := au.Owner.Post(t, "/v1/payments/providers/sslcommerz/enable", nil).Problem(t, 422, "provider_unavailable")
		Eq(t, en, "refusal reason", en.J.Get("reason").Str(), "not_in_country_pack")
		au.Owner.Put(t, "/v1/payments/settings", map[string]any{"credentials": map[string]any{"sslcommerz": map[string]any{
			"store_id": "au01", "store_passwd": "au01-secret"}}}).Problem(t, 422, "provider_unavailable")
		sv := au.Owner.Get(t, "/v1/payments/settings").Expect(t, 200)
		Check(t, sv, !sv.J.Get("credentials.sslcommerz").Exists(), "an AU workspace's settings show an SSLCommerz store: %s", sv.J.Get("credentials"))
		Check(t, sv, len(sv.J.Get("pack.gated").Arr()) == 0 && !sv.J.Get("pack.contingency").Bool(), "AU pack gated: %s", sv.J.Get("pack"))

		s := e.Subscription(t, au.Owner)
		Eq(t, s, "AU rail", s.J.Get("rail").Str(), "stripe")
		Eq(t, s, "AU currency", s.J.Get("currency").Str(), "AUD")
		Check(t, s, !s.J.Get("card_contingency").Exists(), "an AU workspace sees the Bangladesh card contingency: %s", s.J.Get("card_contingency"))
		plans := au.Owner.Get(t, "/v1/billing/plans").Expect(t, 200)
		for _, p := range plans.J.Get("data").Arr() {
			Check(t, plans, !p.Get("card").Exists(), "AU plan %s carries a contingency card price", p.Get("code").Str())
		}
		p := e.Ops.Get(t, "/ops/v1/payments/contingency?tenant_id="+au.ID+"&reason="+url.QueryEscape("e2e "+e.RunID)).Expect(t, 200)
		Check(t, p, !p.J.Get("tenant.bangladesh").Bool() && !p.J.Get("tenant.on_card_rail").Bool(), "panel: AU workspace %s", p.J.Get("tenant"))
		// its shoppers: no SSLCommerz option, and none can be forced
		pid := au.Product(t, e, 4500, 2000, 3, "AUD")
		token := au.Link(t, pid, 1)
		page := e.Public.Get(t, "/public/v1/checkout/links/"+token).Expect(t, 200)
		_, ssl := page.J.Get("payment.options").Find(func(o J) bool { return o.Get("provider").Str() == "sslcommerz" })
		Check(t, page, !ssl, "an AU checkout offers SSLCommerz: %s", page.J.Get("payment.options"))
		e.Public.Post(t, "/public/v1/checkout/links/"+token+"/submit", SubmitBody(SydneyCustomer("Olivia "+e.RunID), []Line{{pid, 1}},
			"online:sslcommerz", "")).Expect(t, 400)
	})

	// --- the operator switches everything back (the cleanups would also do it if a step above failed) -------------
	for i := len(restores) - 1; i >= 0; i-- {
		restores[i]()
	}

	t.Run("restored", func(t *testing.T) {
		provs := e.waitProviders(t, w.Owner, "the pilot workspace back to the dormant defaults", func(p map[string]J) bool {
			return !p["bkash"].Get("killed").Bool() && !p["sslcommerz"].Get("available").Bool()
		})
		for _, name := range []string{"bkash"} {
			p := provs.byName[name]
			Check(t, provs.res, p.Get("available").Bool() && p.Get("enabled").Bool() && p.Get("ready").Bool(), "%s after the restore: %s", name, p)
		}
		Eq(t, provs.res, "SSLCommerz dormant again", provs.byName["sslcommerz"].Get("reason").Str(), "contingency_off")
		pid := w.Product(t, e, 90000, 40000, 2, "")
		token := w.Link(t, pid, 1)
		page := e.Public.Get(t, "/public/v1/checkout/links/"+token).Expect(t, 200)
		Eq(t, page, "checkout after the restore", strings.Join(optionMethods(page), ","), "cod,online:bkash")
		e.Public.Post(t, "/public/v1/checkout/links/"+token+"/submit", SubmitBody(NewCustomer("Late card "+e.RunID, 3), []Line{{pid, 1}}, "online:sslcommerz", "")).Expect(t, 400)
		w.Owner.Put(t, "/v1/payments/settings", map[string]any{"credentials": map[string]any{"sslcommerz": map[string]any{"store_id": "another01"}}}).
			Problem(t, 422, "provider_unavailable")

		// a card payment started before the switch-off still completes (verified pull), and the order is paid
		if inflight != nil {
			ioid := w.Owner.Get(t, "/v1/sales/orders/by-number/"+url.PathEscape(inflight.J.Get("order_number").Str())).Expect(t, 200).J.Get("id").Str()
			iaid := e.OrderAttempts(t, w.Owner, ioid)[0].Get("id").Str()
			e.SimComplete(t, SimToken(t, inflight, inflight.J.Get("next_action.payment_url").Str()), "approve")
			e.WaitAttempt(t, w.Owner, iaid, "captured")
			o := e.Eventually(t, "the in-flight card order to be paid after the switch-off", func() (*Res, bool) {
				r := w.Owner.Get(t, "/v1/sales/orders/"+ioid)
				st := r.J.Get("status").Str()
				return r, st == "ready_for_dispatch" || st == "dispatched"
			})
			Eq(t, o, "in-flight order paid", o.J.Get("paid_minor").Int(), inflight.J.Get("totals.total_minor").Int())
			// paying again opens nothing: the order is paid (a new card checkout is refused above)
			again := e.Public.Post(t, "/public/v1/checkout/orders/"+inflight.J.Get("public_status_token").Str()+"/pay", nil)
			Check(t, again, again.Status == 200 && again.J.Get("payment.state").Str() == "paid" || again.Status == 409,
				"pay on a paid order: %d %s", again.Status, again.J.Get("payment"))
			Eq(t, again, "card attempts of the in-flight order", len(e.OrderAttempts(t, w.Owner, ioid)), 1)
		}

		// money taken under the contingency stays refundable after the switch-off
		if cardAttempt != "" {
			rf := w.Owner.Post(t, "/v1/payments/attempts/"+cardAttempt+"/refund", map[string]any{"amount": map[string]any{"minor": 1000, "currency": "BDT"},
				"reason": "e2e after the switch-off " + e.RunID}).Expect(t, 202)
			Eq(t, rf, "refund after the switch-off", rf.J.Get("status").Str(), "pending")
			e.OpsAction(t, "payments", "payments.reconcile_provider", w.ID, map[string]any{"provider": "sslcommerz"})
			a := e.Eventually(t, "the late refund to complete", func() (*Res, bool) {
				r := w.Owner.Get(t, "/v1/payments/attempts/"+cardAttempt)
				return r, r.J.Get("amount_refunded.minor").Int() == cardTotal/4+1000
			})
			Eq(t, a, "attempt status", a.J.Get("status").Str(), "partially_refunded")
			e.LedgerBalancedFor(t, w.Owner)
		}

		// the running card subscription continues; new card plan changes stop; it can be cancelled
		if cardInvoice.Exists() {
			s := e.WaitSubscription(t, w.Owner, "the card option closed for new purchases", func(j J) bool {
				return j.Get("card_contingency.active").Bool() && !j.Get("card_contingency.offered").Bool()
			})
			Eq(t, s, "the card subscription continues", s.J.Get("rail").Str(), "stripe")
			Eq(t, s, "still active", s.J.Get("status").Str(), "active")
			Eq(t, s, "why the card is closed", s.J.Get("card_contingency.reason").Str(), "contingency_off")
			w.Owner.Post(t, "/v1/billing/subscription/change-plan", map[string]any{"plan_code": "growth"}).Problem(t, 503, "card_contingency_off")
			c := w.Owner.Post(t, "/v1/billing/subscription/cancel", nil).Expect(t, 200)
			Check(t, c, c.J.Get("scheduled").Bool(), "cancelling a card subscription after the switch-off should be scheduled for the period end")
			e.WaitSubscription(t, w.Owner, "cancel_at_period_end", func(j J) bool { return j.Get("cancel_at_period_end").Bool() })
		}

		// no workspace override is left behind; Dhaka Threads and the AU workspace are as they were
		p := e.Ops.Get(t, "/ops/v1/payments/contingency").Expect(t, 200)
		for _, sw := range p.J.Get("switches").Arr() {
			_, left := sw.Get("overrides").Find(func(o J) bool { return o.Get("tenant_id").Str() == w.ID || o.Get("tenant_id").Str() == au.ID })
			Check(t, p, !left, "the override of %s was not removed: %s", sw.Get("key").Str(), sw.Get("overrides"))
		}
		Check(t, p, !p.J.Get("engaged.shopper").Bool() && !p.J.Get("engaged.subscription").Bool(), "the contingency is engaged after the restore: %s", p.J.Get("engaged"))
		e.verifyDormantShopperSide(t, e.Owner, "the demo workspace after the restore")
		e.verifyNoCardSubscription(t, e.Owner, "the demo workspace after the restore")
	})
}

// --- helpers of the card contingency scenario ------------------------------------------------------------------

// verifyContingencySwitchesDeclared: every switch of the contingency is a manifest flag of its module, visible in ops
// with its documented default (the contingencies OFF, the kill flags ON).
func (e *Env) verifyContingencySwitchesDeclared(t *testing.T) {
	t.Helper()
	want := map[string]bool{"payments.bd_card_contingency": false, "billing.bd_card_contingency": false, "payments.provider.sslcommerz.enabled": true,
		"payments.provider.bkash.enabled": true, "billing.provider.bkash.enabled": true,
		"billing.provider.nagad.enabled": true, "payments.live_mode": false, "billing.live_mode": false, "billing.suspend_on_nonpayment": true}
	for key, def := range want {
		module := key[:strings.Index(key, ".")]
		r := e.Ops.Get(t, "/ops/v1/modules/"+module+"/flags").Expect(t, 200)
		f, ok := r.J.Get("data").Find(func(x J) bool { return x.Get("key").Str() == key })
		Check(t, r, ok, "flag %s is not declared by module %s", key, module)
		Eq(t, r, key+" default", f.Get("default").Bool(), def)
		Check(t, r, f.Get("description").Str() != "", "flag %s has no description for operators", key)
	}
}

// verifyDormantShopperSide: a Bangladeshi workspace with the contingency off sees bKash as before (never Nagad: Owletly's
// subscription rail only since 2026-12-07), SSLCommerz listed as unavailable (contingency_off) — and cannot set it up.
func (e *Env) verifyDormantShopperSide(t *testing.T, c *Client, who string) {
	t.Helper()
	provs, pr := e.Providers(t, c)
	for _, name := range []string{"bkash"} {
		p := provs[name]
		Check(t, pr, p.Get("available").Bool() && p.Get("enabled").Bool() && p.Get("ready").Bool() && !p.Get("killed").Bool(),
			"%s: %s is not available, enabled and ready: %s", who, name, p)
	}
	_, nagad := provs["nagad"]
	Check(t, pr, !nagad, "%s: Nagad is listed as a shopper rail", who)
	sc, ok := provs["sslcommerz"]
	Check(t, pr, ok, "%s: SSLCommerz is not listed (a Bangladeshi workspace sees it, dormant)", who)
	Check(t, pr, !sc.Get("available").Bool() && !sc.Get("enabled").Bool() && sc.Get("reason").Str() == "contingency_off",
		"%s: SSLCommerz must be dormant (unavailable, contingency_off): %s", who, sc)
	Eq(t, pr, who+": SSLCommerz methods", sc.Get("methods").String(), `["card"]`)
	en := c.Post(t, "/v1/payments/providers/sslcommerz/enable", nil).Problem(t, 422, "provider_unavailable")
	Eq(t, en, who+": refusal reason", en.J.Get("reason").Str(), "contingency_off")
	c.Put(t, "/v1/payments/settings", map[string]any{"credentials": map[string]any{"sslcommerz": map[string]any{
		"store_id": "dormant01", "store_passwd": "dormant-secret"}}}).Problem(t, 422, "provider_unavailable")
}

// verifyDormantCheckout: the demo store's checkout page offers no card and refuses one.
func (e *Env) verifyDormantCheckout(t *testing.T) {
	t.Helper()
	p := e.NewProduct(t, ProductSpec{Label: "Dormant", ListPrice: 120000, Cost: 50000, Qty: 2})
	token := e.StaffLink(t, []Line{{p.ID, 1}}, "")
	page := e.Public.Get(t, "/public/v1/checkout/links/"+token).Expect(t, 200)
	Eq(t, page, "the demo checkout's methods", strings.Join(optionMethods(page), ","), "cod,online:bkash")
	_, card := page.J.Get("payment.options").Find(func(o J) bool {
		return o.Get("channel").Str() == "card" || o.Get("provider").Str() == "sslcommerz"
	})
	Check(t, page, !card, "a dormant contingency offers a card at checkout")
	r := e.Public.Post(t, "/public/v1/checkout/links/"+token+"/submit", SubmitBody(NewCustomer("Dormant "+e.RunID, 3), []Line{{p.ID, 1}}, "online:sslcommerz", "")).Expect(t, 400)
	_, field := r.J.Get("errors").Find(func(f J) bool { return f.Get("field").Str() == "payment_method" })
	Check(t, r, field, "a card payment while dormant must be refused on payment_method")
}

// verifyNoCardSubscription: a Bangladeshi workspace with the subscription switch off sees no card anywhere in billing.
func (e *Env) verifyNoCardSubscription(t *testing.T, c *Client, who string) {
	t.Helper()
	s := e.Subscription(t, c)
	Check(t, s, !s.J.Get("card_contingency").Exists(), "%s sees the card contingency while it is off: %s", who, s.J.Get("card_contingency"))
	Eq(t, s, who+": rail", s.J.Get("rail").Str(), "bkash")
	var pays []string
	for _, p := range s.J.Get("pay_providers").Arr() {
		pays = append(pays, p.Get("name").Str())
	}
	Eq(t, s, who+": Owletly invoices are paid by bKash or Nagad", strings.Join(pays, ","), "bkash,nagad")
	plans := c.Get(t, "/v1/billing/plans").Expect(t, 200)
	for _, p := range plans.J.Get("data").Arr() {
		Check(t, plans, !p.Get("card").Exists(), "%s: plan %s carries a card price while the contingency is off", who, p.Get("code").Str())
	}
}

// providerSnapshot is one read of GET /v1/payments/providers.
type providerSnapshot struct {
	res    *Res
	byName map[string]J
}

// waitProviders polls the workspace's providers until pred holds (flags are cached per process; other processes
// converge within the cache TTL).
func (e *Env) waitProviders(t *testing.T, c *Client, what string, pred func(map[string]J) bool) providerSnapshot {
	t.Helper()
	var snap providerSnapshot
	e.Eventually(t, what, func() (*Res, bool) {
		r := c.Get(t, "/v1/payments/providers")
		m := map[string]J{}
		for _, p := range r.J.Get("data").Arr() {
			m[p.Get("name").Str()] = p
		}
		snap = providerSnapshot{res: r, byName: m}
		return r, r.Status == 200 && pred(m)
	})
	return snap
}

// shopLegalName is the pilot workspace's legal name on its shopper pages (BUG-0600); shopIdentityNumber the trade
// licence shield's seller disclosure shows next to the owner's name (one number for every shopper page).
const (
	shopLegalName      = "E2E BD Card Ltd"
	shopIdentityNumber = "TRAD/DNCC/0001/2026"
)

// completeShopSite gives a workspace every item of checkout's shop setup checklist (BUG-0600): its details, shield's
// business identity number (one number for every shopper page) and the four policies, each reviewed by the merchant.
func (e *Env) completeShopSite(t *testing.T, c *Client) {
	t.Helper()
	v := c.Get(t, "/v1/checkout/shop").Expect(t, 200)
	Check(t, v, !v.J.Get("complete").Bool() && v.J.Get("card_needs_complete").Bool(), "a fresh workspace's shop checklist: %s", v.J.Get("checklist"))
	c.Put(t, "/v1/checkout/shop/details", map[string]any{"legal_name": shopLegalName, "address": "House 12, Road 5, Dhanmondi, Dhaka 1205",
		"phone": "+880 1712-345678", "email": "shop@bdcard.e2e.owletly.test"}).Expect(t, 200)
	c.Put(t, "/v1/shield/settings", map[string]any{"merchant_identity_type": "trade_licence", "merchant_identity_number": shopIdentityNumber}).Expect(t, 200)
	c.Put(t, "/v1/checkout/shop/policies/terms", map[string]any{"body": "Terms with [[a blank]] left in them.", "reviewed": true}).Problem(t, 422, "template_blanks_left")
	c.Put(t, "/v1/checkout/shop/policies/terms", map[string]any{"body": "Terms with [[a blank whose brackets were cut.", "reviewed": true}).Problem(t, 422, "template_blanks_left")
	for _, k := range []string{"terms", "refund", "privacy", "delivery"} {
		c.Put(t, "/v1/checkout/shop/policies/"+k, map[string]any{"body": shopLegalName + " " + k + " policy: questions are answered within 72 hours.",
			"reviewed": true}).Expect(t, 200)
	}
	v = c.Get(t, "/v1/checkout/shop").Expect(t, 200)
	Check(t, v, v.J.Get("complete").Bool(), "the shop checklist after filling it: %s", v.J.Get("checklist"))
}

// consented ticks the consent box (accept_terms) in a submit or consent body, agreeing to the policy versions the page
// shows (accepted_policies: a page opened before the shop changed one is refused with 409 policies_changed).
func consented(page *Res, b map[string]any) map[string]any {
	var shown []map[string]any
	for _, p := range page.J.Get("site.policies").Arr() {
		for _, k := range page.J.Get("site.consent_policies").Arr() {
			if k.Str() == p.Get("kind").Str() {
				shown = append(shown, map[string]any{"kind": p.Get("kind").Str(), "version": p.Get("version").Int()})
			}
		}
	}
	b["accept_terms"], b["accepted_policies"] = true, shown
	return b
}

// optionMethods lists a checkout page's payment methods in order.
func optionMethods(page *Res) []string {
	var out []string
	for _, o := range page.J.Get("payment.options").Arr() {
		out = append(out, o.Get("method").Str())
	}
	return out
}

// entryByCode reads a journal entry of the workspace c belongs to and nets its lines per account code (debit − credit).
func entryByCode(t *testing.T, c *Client, id string) (*Res, map[string]int64) {
	t.Helper()
	r := c.Get(t, "/v1/books/entries/"+id).Expect(t, 200)
	var dr, cr int64
	out := map[string]int64{}
	for _, l := range r.J.Get("lines").Arr() {
		d, k := l.Get("debit_minor").Int(), l.Get("credit_minor").Int()
		dr, cr = dr+d, cr+k
		out[l.Get("account_code").Str()] += d - k
	}
	Check(t, r, dr == cr && dr > 0, "journal entry %s does not balance: %d / %d", id, dr, cr)
	return r, out
}

// trialNet is an account's closing balance (debit − credit) in a trial balance.
func trialNet(tb *Res, code string) int64 {
	for _, row := range tb.J.Get("rows").Arr() {
		if row.Get("code").Str() == code {
			return row.Get("closing_debit_minor").Int() - row.Get("closing_credit_minor").Int()
		}
	}
	return 0
}
