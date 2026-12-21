package e2e

import (
	"strings"
	"testing"
)

// TestBillingActionTokens (ADR-0027, founders' D-1124 and their answers of 2026-12-11, D-1130 to D-1136): the public
// catalogue lists the v2 products, tiers, packs and actions as approved; a fresh Bangladeshi workspace metered in shadow
// mode sees its balance and tiers; an operator's grant (reason required, audited) adds tokens; the owner buys a token
// pack with bKash (an invoice of kind tokens from the Owletly team, tax-inclusive), its tokens arrive once the payment is
// verified, and the untouched pack is refundable on request within 3 business days (its tokens leave at once).
func TestBillingActionTokens(t *testing.T) {
	e := E2E(t)

	// --- the public catalogue (pricing page) -------------------------------------------------------------------------
	cat := e.Public.Get(t, "/public/v1/billing/catalog?country=BD").Expect(t, 200)
	Eq(t, cat, "the founders approved the v2 prices (D-1130)", cat.J.Get("pricing_status").Str(), "approved")
	keeper, ok := cat.J.Get("products").Find(func(p J) bool { return p.Get("code").Str() == "keeper" })
	Check(t, cat, ok && len(keeper.Get("tiers").Arr()) >= 3, "owlKEEPER with its tiers: %s", keeper)
	chat, ok := cat.J.Get("actions").Find(func(a J) bool { return a.Get("code").Str() == "ai_chat" })
	Check(t, cat, ok && chat.Get("tokens").Int() > 0, "the AI chat action and its tokens: %s", chat)
	// the founders' fixes of 2026-12-12: an auto-reply conversation is 3 tokens, an AI chat 15 (never both: the AI chat
	// supersedes the auto-reply), an SMS 8 tokens (Tk 0.80) in Bangladesh
	auto, ok := cat.J.Get("actions").Find(func(a J) bool { return a.Get("code").Str() == "auto_reply" })
	Check(t, cat, ok && auto.Get("tokens").Int() == 3 && chat.Get("tokens").Int() == 15 && chat.Get("supersedes").Str() == "auto_reply",
		"auto-reply 3, AI chat 15 superseding it: %s %s", auto, chat)
	sms, ok := cat.J.Get("actions").Find(func(a J) bool { return a.Get("code").Str() == "sms" })
	Check(t, cat, ok && sms.Get("tokens").Int() == 8 && sms.Get("price_minor").Int() == 80, "an SMS is 8 tokens (Tk 0.80) in Bangladesh: %s", sms)
	Check(t, cat, len(cat.J.Get("packs").Arr()) > 0, "token packs listed")
	// N-11: the token rules the pricing page states come from the catalogue (D-1131 rollover, D-1133 refund window)
	Check(t, cat, cat.J.Get("token.plan_rollover.enabled").Bool() && cat.J.Get("token.plan_rollover.cap_months").Int() == 1 &&
		cat.J.Get("token.pack_refund_business_days").Int() == 3, "plan tokens roll over once, an untouched pack refundable 3 business days: %s", cat.J.Get("token"))

	// --- a workspace on the meter -----------------------------------------------------------------------------------
	w := e.NewWorkspace(t, "BD", "BD Tokens")
	e.OpsTenantSettings(t, "billing", w.ID, map[string]any{"tokens": map[string]any{"mode": "shadow"}})
	view := w.Owner.Get(t, "/v1/billing/tokens").Expect(t, 200)
	Eq(t, view, "metered in shadow mode", view.J.Get("mode").Str(), "shadow")
	Check(t, view, len(view.J.Get("tiers").Arr()) > 0, "the workspace holds its tiers")
	start := view.J.Get("balance.available").Int()

	// --- an operator's grant ------------------------------------------------------------------------------------------
	g := e.OpsAction(t, "billing", "billing.grant_tokens", w.ID, map[string]any{"tokens": 5000, "kind": "pilot", "reason": "e2e pilot tokens"})
	Eq(t, g, "granted at once (below the second-approver threshold)", g.J.Get("result.status").Str(), "granted")
	view = w.Owner.Get(t, "/v1/billing/tokens").Expect(t, 200)
	Eq(t, view, "the grant is in the balance", view.J.Get("balance.available").Int(), start+5000)

	// --- a token pack bought with bKash -------------------------------------------------------------------------------
	packs := view.J.Get("packs").Arr()
	Check(t, view, len(packs) > 0, "packs priced in the workspace's currency")
	pack := packs[0]
	co := w.Owner.Post(t, "/v1/billing/tokens/packs/"+pack.Get("code").Str()+"/checkout", map[string]any{"provider": "bkash"}).Expect(t, 200)
	inv := co.J.Get("invoice")
	Eq(t, co, "invoice kind", inv.Get("kind").Str(), "tokens")
	Eq(t, co, "invoice amount (tax-inclusive pack price)", inv.Get("amount_minor").Int(), pack.Get("price_minor").Int())
	Check(t, co, strings.Contains(inv.Get("legal_issuer.name").Str(), "Owletly team"), "the pack invoice is issued by the Owletly team: %q",
		inv.Get("legal_issuer.name").Str())
	sim := SimToken(t, co, co.J.Get("next_action.url").Str())
	e.SimComplete(t, sim, "approve")
	want := start + 5000 + pack.Get("tokens").Int()
	e.Eventually(t, "the pack's tokens arrive", func() (*Res, bool) {
		r := w.Owner.Get(t, "/v1/billing/tokens")
		return r, r.Status == 200 && r.J.Get("balance.available").Int() == want
	})
	paid := w.Owner.Get(t, "/v1/billing/invoices/"+inv.Get("id").Str()).Expect(t, 200)
	Eq(t, paid, "pack invoice paid", paid.J.Get("status").Str(), "paid")

	// --- the untouched pack is refundable on request within 3 business days (D-1133) ---------------------------------
	view = w.Owner.Get(t, "/v1/billing/tokens").Expect(t, 200)
	bucket, ok := view.J.Get("buckets").Find(func(b J) bool { return b.Get("invoice_id").Str() == inv.Get("id").Str() })
	Check(t, view, ok && bucket.Get("refundable_until").Str() != "", "the pack offers its refund until a deadline: %s", bucket)
	Eq(t, view, "refund window in business days", view.J.Get("pack_refund_business_days").Int(), 3)
	ref := w.Owner.Post(t, "/v1/billing/tokens/buckets/"+bucket.Get("id").Str()+"/refund", map[string]any{"reason": "e2e: bought by mistake"}).Expect(t, 200)
	Eq(t, ref, "refund reason", ref.J.Get("refund.reason").Str(), "pack_unused")
	Eq(t, ref, "the pack closes as refunded", ref.J.Get("bucket.state").Str(), "refunded")
	view = w.Owner.Get(t, "/v1/billing/tokens").Expect(t, 200)
	Eq(t, view, "the pack's tokens left the balance", view.J.Get("balance.available").Int(), start+5000)
	w.Owner.Post(t, "/v1/billing/tokens/buckets/"+bucket.Get("id").Str()+"/refund", nil).Expect(t, 409)
}
