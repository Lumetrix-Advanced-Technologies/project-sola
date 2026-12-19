package billing

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Unit tests of the action tokens (ADR-0027): the v2 catalogue, its validation, tier quotes, the tier mapping, value
// recognition and the spending order. Integration tests: tokens_integration_test.go.

func defaultPricing(t *testing.T) PricingSettings {
	t.Helper()
	b, err := json.Marshal(pricingDefaults())
	if err != nil {
		t.Fatal(err)
	}
	var p PricingSettings
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func defaultCatalog(t *testing.T) CatalogSettings {
	t.Helper()
	b, _ := json.Marshal(catalogDefaults())
	var c CatalogSettings
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func catalogCodes(c CatalogSettings) []string {
	var out []string
	for _, m := range c.Modules {
		out = append(out, m.Code)
	}
	return out
}

// The embedded default is kb/product/pricing-v2.json, byte for byte (the analyst's file is the source of truth).
func TestPricingV2MatchesKB(t *testing.T) {
	kb, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", "kb", "product", "pricing-v2.json"))
	if os.IsNotExist(err) {
		t.Skip("kb/product/pricing-v2.json not in this checkout")
	}
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.TrimSpace(kb), bytes.TrimSpace(pricingV2JSON)) {
		t.Fatal("internal/modules/billing/pricing_v2.json differs from kb/product/pricing-v2.json: copy the KB file over it")
	}
}

func TestPricingDefaultsValidApproved(t *testing.T) {
	p := defaultPricing(t)
	fes, warnings := p.validate(catalogCodes(defaultCatalog(t)))
	if len(fes) > 0 {
		t.Fatalf("defaults invalid: %+v", fes)
	}
	// the founders approved the v2 catalogue on 2026-12-11 (Q-T1, D-1130 to D-1136) and fixed it on 2026-12-12
	if p.Status != CatalogApproved || p.ApprovedOn != "2026-12-12" || !strings.Contains(p.ApprovedBy, "Founders") ||
		!strings.Contains(p.ApprovedBy, "2026-12-12") {
		t.Fatalf("the v2 catalogue is approved by the founders: %q %q %q", p.Status, p.ApprovedBy, p.ApprovedOn)
	}
	// ERP's fee pays for modules and features, so its tokens are dearer than the biggest pack's: a warning, not an error
	if !slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, "plan erp's tokens") }) {
		t.Fatalf("warnings = %v", warnings)
	}
	// Keeper and Keeper Pro: a plan's token is cheaper than the biggest pack's (pricing.md §3.5)
	big, _ := p.biggestPack()
	for _, code := range []string{"keeper", "keeper_pro"} {
		tier, _, _ := p.tier(code)
		for _, cur := range p.currencyList() {
			if tier.Prices[cur]*big.Tokens > big.Prices[cur]*tier.TokensPerPeriod {
				t.Fatalf("%s's tokens cost more than the biggest pack's in %s", code, cur)
			}
		}
	}
	// the founder's owlKEEPER example (D-1124): Tk 0, Tk 1,290 and Tk 2,990; 100 AI chats once; Tk 1.50 a chat
	for code, bdt := range map[string]int64{"keeper_free": 0, "keeper_payg": 0, "keeper": 129_000, "keeper_pro": 299_000} {
		tier, _, _ := p.tier(code)
		if tier.Prices["BDT"] != bdt {
			t.Fatalf("%s BDT = %d, want %d", code, tier.Prices["BDT"], bdt)
		}
	}
	free, _, _ := p.tier("keeper_free")
	chat, _ := p.action(contracts.ActionAIChat)
	if free.FreeStartTokens/chat.Tokens != 100 || chat.Tokens*p.Token.ListPricePer1000["BDT"]/1000 != 150 {
		t.Fatalf("free start %d tokens, AI chat %d tokens at %d paisa per 1,000", free.FreeStartTokens, chat.Tokens, p.Token.ListPricePer1000["BDT"])
	}
}

// The founders' fixes of 2026-12-12: a customer conversation is an auto-reply (rules and templates, no AI model: 3 tokens)
// or an AI chat (an AI model replied: 15 tokens, Tk 1.50), charged at the highest type used and never both (ai_chat
// supersedes auto_reply); an SMS costs 8 tokens in Bangladesh (Tk 0.80: Owletly pays Tk 0.31-0.64 an SMS, so 5 tokens
// could lose money) and a branded SMS never less.
func TestPricingConversationTypesAndSMS(t *testing.T) {
	p := defaultPricing(t)
	auto, ok := p.action(contracts.ActionAutoReply)
	if !ok || auto.Tokens != 3 || len(auto.CountryTokens) != 0 || auto.comingSoon() || auto.Supersedes != "" {
		t.Fatalf("auto_reply = %+v", auto)
	}
	chat, _ := p.action(contracts.ActionAIChat)
	if chat.Tokens != 15 || chat.Supersedes != contracts.ActionAutoReply || chat.Tokens*p.Token.ListPricePer1000["BDT"]/1000 != 150 {
		t.Fatalf("ai_chat = %+v", chat)
	}
	for _, code := range contracts.ConversationActions {
		lower, higher, ok := p.pair(code)
		if !ok || lower.Code != contracts.ActionAutoReply || higher.Code != contracts.ActionAIChat {
			t.Fatalf("pair of %s = %s < %s (%v)", code, lower.Code, higher.Code, ok)
		}
	}
	if _, _, ok := p.pair(contracts.ActionSMS); ok {
		t.Fatal("sms is no conversation action")
	}
	// in every market the auto-reply costs a fifth of an AI chat, priced the same everywhere
	for _, cc := range []string{"BD", "AU", "US", "DE", ""} {
		if auto.cost(cc) != 3 || chat.cost(cc) != 15 {
			t.Fatalf("%s: auto %d chat %d", cc, auto.cost(cc), chat.cost(cc))
		}
	}
	sms, _ := p.action(contracts.ActionSMS)
	branded, _ := p.action(contracts.ActionSMSBranded)
	if sms.Tokens != 8 || sms.cost("BD") != 8 || sms.cost("BD")*p.Token.ListPricePer1000["BDT"]/1000 != 80 {
		t.Fatalf("an SMS in Bangladesh is 8 tokens (Tk 0.80): %+v", sms)
	}
	for _, cc := range []string{"BD", "AU", "US", "DE"} {
		if branded.cost(cc) < sms.cost(cc) {
			t.Fatalf("a branded SMS is never cheaper than an SMS in %s: %d < %d", cc, branded.cost(cc), sms.cost(cc))
		}
	}
	// what an SMS costs Owletly in Bangladesh (Tk 0.31-0.64 through a licensed aggregator) is covered net of VAT 5 %
	if net := float64(sms.cost("BD")) * float64(p.Token.ListPricePer1000["BDT"]) / 1000 / 1.05; net < 64 {
		t.Fatalf("an SMS nets %.1f paisa, below the dearest aggregator price (64 paisa)", net)
	}
	free, _, _ := p.tier("erp_free")
	if !strings.Contains(free.FreeStartEquivalent, "62 SMS") {
		t.Fatalf("owlERP's free start in SMS: %q", free.FreeStartEquivalent)
	}
	payg, _, _ := p.tier("keeper_payg")
	if payg.PriceExamplesBDT[contracts.ActionAutoReply] != "Tk 0.30" || payg.PriceExamplesBDT[contracts.ActionAIChat] != "Tk 1.50" {
		t.Fatalf("price examples %v", payg.PriceExamplesBDT)
	}
}

// No per-reply price, anywhere the catalogue speaks (founders, 2026-12-12: "Tk 1.5 per customer conversation (one
// customer, up to 24 hours or 20 replies). Never quote a per-reply price."), and none of the old Zatiq anchor claims.
func TestCatalogueAndPricingDocsQuoteNoPerReplyPrice(t *testing.T) {
	perReply := regexp.MustCompile(`(?i)(tk|৳|us\$|a\$|bdt)\s?[0-9][0-9.,]*\s*(a|per|/|an?\s+ai)\s*(ai\s+)?repl(y|ies)\b`)
	zatiq := regexp.MustCompile(`(?i)(1[5-9]|20)\s?(-|–|to)?\s?(20|30)?\s?%\s+(over|above)\s+zatiq|zatiq\s+(pro|growth|starter)|Tk\s?599`)
	texts := map[string]string{"pricing_v2.json": string(pricingV2JSON)}
	for _, rel := range []string{"kb/product/pricing.md", "kb/adr/0027-action-tokens.md", "kb/architecture/modules/billing.md", "kb/architecture/modules/closer.md"} {
		b, err := os.ReadFile(filepath.Join(append([]string{"..", "..", "..", "..", ".."}, strings.Split(rel, "/")...)...))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		texts[rel] = string(b)
	}
	for name, text := range texts {
		if m := perReply.FindString(text); m != "" {
			t.Errorf("%s quotes a per-reply price: %q", name, m)
		}
		if m := zatiq.FindString(text); m != "" {
			t.Errorf("%s keeps the old Zatiq anchor: %q", name, m)
		}
	}
	if !strings.Contains(texts["kb/product/pricing.md"], "৳1.5 per customer conversation (one customer, up to 24 hours or 20 replies)") &&
		texts["kb/product/pricing.md"] != "" {
		t.Error("pricing.md states the AI chat's price per customer conversation, in the founders' words")
	}
}

func TestPricingValidationRules(t *testing.T) {
	mods := catalogCodes(defaultCatalog(t))
	cases := map[string]struct {
		mutate func(p *PricingSettings)
		field  string
	}{
		"tier without a currency":      {func(p *PricingSettings) { delete(p.Products[0].Tiers[2].Prices, "AUD") }, "pricing.products[0].tiers[2].prices"},
		"bundle dearer than its tiers": {func(p *PricingSettings) { p.Bundles[0].Prices["BDT"] = 999_999_999 }, "pricing.bundles[0].prices.BDT"},
		"unknown entitlement":          {func(p *PricingSettings) { p.Products[0].Tiers[0].Entitlements = []string{"nope"} }, "pricing.products[0].tiers[0].entitlements"},
		"unknown action example": {func(p *PricingSettings) {
			p.Products[0].Tiers[1].PriceExamplesBDT = map[string]string{"teleport": "Tk 1"}
		}, "pricing.products[0].tiers[1].price_examples_bdt"},
		"duplicate tier":       {func(p *PricingSettings) { p.Products[1].Tiers[0].Code = "keeper" }, "pricing.products[1].tiers[0].code"},
		"a free tier with fee": {func(p *PricingSettings) { p.Products[0].Tiers[0].Prices["BDT"] = 100 }, "pricing.products[0].tiers[0].prices.BDT"},
		"transferable tokens":  {func(p *PricingSettings) { p.Buckets.Transferable = true }, "pricing.buckets"},
		"approved without approver": {func(p *PricingSettings) {
			p.Status, p.ApprovedBy = CatalogApproved, ""
		}, "pricing.status"},
		"rollover cap out of range":  {func(p *PricingSettings) { p.Buckets.PlanRollover.CapMonths = 0 }, "pricing.buckets.plan_rollover.cap_months"},
		"refund window out of range": {func(p *PricingSettings) { p.Refunds.UnusedPackRefundBusinessDays = 31 }, "pricing.refunds.unused_pack_refund_business_days"},
		"a week without business days": {func(p *PricingSettings) {
			p.Refunds.WeekendDays = map[string][]string{"BD": {"sun", "mon", "tue", "wed", "thu", "fri", "sat"}}
		}, "pricing.refunds.weekend_days.BD"},
		"an unknown weekday": {func(p *PricingSettings) { p.Refunds.WeekendDays = map[string][]string{"BD": {"friday"}} }, "pricing.refunds.weekend_days.BD"},
		"a holiday that is no date": {func(p *PricingSettings) {
			p.Refunds.PublicHolidays = map[string][]string{"BD": {"16 December"}}
		}, "pricing.refunds.public_holidays.BD"},
		"supersedes an unknown action": {func(p *PricingSettings) { p.Actions[0].Supersedes = "teleport" }, "pricing.actions[0].supersedes"},
		"a pair whose cheaper action is dearer": {func(p *PricingSettings) {
			for i := range p.Actions {
				if p.Actions[i].Code == contracts.ActionAutoReply {
					p.Actions[i].Tokens = 20
				}
			}
		}, "pricing.actions[0].supersedes"},
		"a chain of pairs": {func(p *PricingSettings) {
			for i := range p.Actions {
				if p.Actions[i].Code == contracts.ActionAutoReply {
					p.Actions[i].Supersedes = "ai_draft"
				}
			}
		}, "pricing.actions[0].supersedes"},
		"a plan selling only dear tokens": {func(p *PricingSettings) {
			// Connect's plan with exactly its Pay-as-you-go's modules, features, limits and seats: only tokens, too dear
			pay := p.Products[2].Tiers[1]
			pl := &p.Products[2].Tiers[2]
			pl.Features, pl.Limits, pl.Seats = pay.Features, pay.Limits, pay.Seats
		}, "pricing.products.connect.tiers.connect"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p := defaultPricing(t)
			c.mutate(&p)
			fes, _ := p.validate(mods)
			if !slices.ContainsFunc(fes, func(f apperr.FieldError) bool { return f.Field == c.field }) {
				t.Fatalf("want an error on %s, got %+v", c.field, fes)
			}
		})
	}
}

func TestActionCostsPerCountry(t *testing.T) {
	p := defaultPricing(t)
	sms, _ := p.action(contracts.ActionSMS)
	// 8 tokens (Tk 0.80) in Bangladesh since the founders' fix of 2026-12-12; money per SMS outside Bangladesh unchanged by
	// the new token prices (D-1135): A$0.09 and US$0.12
	for cc, want := range map[string]int64{"BD": 8, "AU": 10, "US": 20, "bd": 8} {
		if got := sms.cost(cc); got != want {
			t.Fatalf("sms in %s = %d, want %d", cc, got, want)
		}
	}
	chat, _ := p.action(contracts.ActionAIChat)
	if chat.cost("AU") != 15 || chat.cost("") != 15 {
		t.Fatal("an AI chat costs the same everywhere")
	}
	wa, _ := p.action(contracts.ActionWhatsAppMarketing)
	if !wa.Reserve || wa.holdPerUnit("BD") != 112 {
		t.Fatalf("whatsapp marketing reserves 112 a message: %+v", wa)
	}
	// WhatsApp passes Meta's rate + 25 %, rounded up, in each market's token (rate card of 2026-10-01): an American
	// promotion holds 6 tokens (US$0.025 → US$0.036), never Bangladesh's 112
	for cc, want := range map[string]int64{"US": 6, "AU": 16, "DE": 29} {
		if got := wa.holdPerUnit(cc); got != want {
			t.Fatalf("whatsapp marketing in %s holds %d, want %d", cc, got, want)
		}
	}
	util, _ := p.action(contracts.ActionWhatsAppUtility)
	for cc, want := range map[string]int64{"BD": 6, "US": 1, "AU": 3, "DE": 12} {
		if got := util.cost(cc); got != want {
			t.Fatalf("whatsapp utility in %s = %d, want %d", cc, got, want)
		}
	}
	if !sms.comingSoon() || chat.comingSoon() {
		t.Fatal("sms waits for a licensed aggregator; the AI chat is metered now")
	}
}

// N-10: abroad a few tokens cost a fraction of a cent. price_minor rounds half to even (it truncated: a WhatsApp update in
// the US showed US$0, an auto-reply US$0.01) and price_per_1000_minor carries the exact price.
func TestActionPricesAbroadAreExact(t *testing.T) {
	p := defaultPricing(t)
	type want struct{ minor, per1000 int64 }
	for _, c := range []struct {
		currency, country string
		actions           map[string]want
	}{
		{"USD", "US", map[string]want{
			contracts.ActionAutoReply:         {2, 1_800}, // 3 tokens × US$6 per 1,000 = 1.8 cents
			contracts.ActionWhatsAppUtility:   {1, 600},   // 1 token = 0.6 cents (was 0)
			contracts.ActionWhatsAppMarketing: {4, 3_600}, // 6 tokens = 3.6 cents
			contracts.ActionAIChat:            {9, 9_000},
		}},
		{"AUD", "AU", map[string]want{
			contracts.ActionAIChat:            {14, 13_500}, // 15 tokens × A$9 per 1,000 = 13.5 cents (half to even: 14)
			contracts.ActionAutoReply:         {3, 2_700},
			contracts.ActionWhatsAppUtility:   {3, 2_700},
			contracts.ActionWhatsAppMarketing: {14, 14_400},
		}},
		{"BDT", "BD", map[string]want{
			contracts.ActionAIChat:    {150, 150_000}, // Tk 1.50, exact in paisa (unchanged)
			contracts.ActionAutoReply: {30, 30_000},
		}},
	} {
		v := p.tokenCatalog(c.currency, c.country, nil)
		if v == nil {
			t.Fatalf("%s: no catalogue", c.currency)
		}
		seen := 0
		for _, a := range v.Actions {
			if a.PricePer1000Minor != a.Tokens*v.ListPricePer1000 {
				t.Fatalf("%s %s: per 1,000 %d, want tokens × list %d", c.currency, a.Code, a.PricePer1000Minor, a.Tokens*v.ListPricePer1000)
			}
			if d := a.PriceMinor*1000 - a.PricePer1000Minor; d > 500 || d < -500 {
				t.Fatalf("%s %s: price %d is more than half a minor unit from %d/1000", c.currency, a.Code, a.PriceMinor, a.PricePer1000Minor)
			}
			if w, ok := c.actions[a.Code]; ok {
				seen++
				if a.PriceMinor != w.minor || a.PricePer1000Minor != w.per1000 {
					t.Fatalf("%s %s: price %d per 1,000 %d, want %d and %d", c.currency, a.Code, a.PriceMinor, a.PricePer1000Minor, w.minor, w.per1000)
				}
			}
		}
		if seen != len(c.actions) {
			t.Fatalf("%s: %d of %d actions found", c.currency, seen, len(c.actions))
		}
		if b, _ := json.Marshal(v.Actions[0]); !bytes.Contains(b, []byte(`"price_per_1000_minor":`)) { // the API field the SDK reads
			t.Fatalf("%s: action JSON %s", c.currency, b)
		}
		for _, k := range v.Packs { // a pack's price per 1,000 tokens is exact at the approved prices
			if k.Per1000*k.Tokens != k.PriceMinor*1000 {
				t.Fatalf("%s %s: per 1,000 %d for %d tokens at %d", c.currency, k.Code, k.Per1000, k.Tokens, k.PriceMinor)
			}
		}
	}
	// the rounding is money's (half to even, never truncation)
	for _, c := range []struct{ minor, num, den, want int64 }{{600, 3, 1000, 2}, {600, 1, 1000, 1}, {900, 15, 1000, 14}, {500, 5, 1000, 2},
		{700, 5, 1000, 4}, {2850, 1000, 3000, 950}, {1000, 1, 3, 333}} {
		if got := fracMinor(c.minor, c.num, c.den, "USD"); got != c.want {
			t.Fatalf("fracMinor(%d, %d, %d) = %d, want %d", c.minor, c.num, c.den, got, c.want)
		}
	}
	if fracMinor(600, 1000, 0, "USD") != 0 {
		t.Fatal("fracMinor of a zero divisor is 0")
	}
}

func TestTierQuote(t *testing.T) {
	p, cat := defaultPricing(t), defaultCatalog(t)
	q, det, err := p.quoteTiers(cat, TierQuoteInput{Tiers: []string{"keeper"}, Currency: "BDT"})
	if err != nil {
		t.Fatal(err)
	}
	if q.PriceMinor != 129_000 || det.TokensPerPeriod != 16_500 || det.FreeStartTokens != 2_000 || det.Seats != 3 {
		t.Fatalf("keeper: price %d tokens %d free %d seats %d", q.PriceMinor, det.TokensPerPeriod, det.FreeStartTokens, det.Seats)
	}
	if det.Products["erp"] != "erp_free" || det.Products["edu"] != "edu_free" || !det.Purchasable {
		t.Fatalf("every selection holds owlERP's and owlEDU's Free start; purchasable once approved: %+v", det)
	}
	if !slices.Contains(det.Features, "full_shield") || !slices.Contains(q.Entitled, "closer") || !slices.Contains(q.Entitled, "books") {
		t.Fatalf("features %v entitled %v", det.Features, q.Entitled)
	}
	// the Business bundle: Keeper + ERP + Connect for Tk 2,990 instead of Tk 3,270; the lines add up to the total
	q, _, err = p.quoteTiers(cat, TierQuoteInput{Tiers: []string{"keeper", "erp", "connect"}, Currency: "BDT"})
	if err != nil {
		t.Fatal(err)
	}
	var sum int64
	for _, l := range q.Lines {
		sum += l.AmountMinor
	}
	if q.Bundle == nil || q.Bundle.Code != "business" || q.PriceMinor != 299_000 || q.BundleSavingMinor != 28_000 || sum != q.PriceMinor {
		t.Fatalf("business bundle: %+v price %d saving %d sum %d", q.Bundle, q.PriceMinor, q.BundleSavingMinor, sum)
	}
	// yearly = annual_months months; seats are the highest tier's plus extra seats, never summed
	q, det, _ = p.quoteTiers(cat, TierQuoteInput{Tiers: []string{"keeper_pro", "erp_pro"}, Currency: "USD", Interval: IntervalYear, ExtraSeats: 2})
	if q.PriceMinor != (16_900+9_900)*10+400*10*2 || det.Seats != 12 {
		t.Fatalf("yearly USD %d seats %d", q.PriceMinor, det.Seats)
	}
	// owlLIVE needs owlKEEPER: its Free start joins
	_, det, _ = p.quoteTiers(cat, TierQuoteInput{Tiers: []string{"live"}, Currency: "AUD"})
	if det.Products["keeper"] != "keeper_free" {
		t.Fatalf("live without keeper: %+v", det.Products)
	}
	// the pilot is free while charging is off (CF-24)
	q, _, _ = p.quoteTiers(cat, TierQuoteInput{Tiers: []string{"keeper"}, Currency: "BDT", Pilot: true})
	if q.PriceMinor != 0 || q.PilotDiscountMinor != 129_000 {
		t.Fatalf("pilot %d discount %d", q.PriceMinor, q.PilotDiscountMinor)
	}
	for name, c := range map[string]struct {
		in   TierQuoteInput
		code string
	}{
		"two tiers of one product": {TierQuoteInput{Tiers: []string{"keeper", "keeper_pro"}, Currency: "BDT"}, "one_tier_per_product"},
		"coming soon":              {TierQuoteInput{Tiers: []string{"erp", "pos_outlet"}, Currency: "BDT"}, "module_not_available"},
		"unknown currency":         {TierQuoteInput{Tiers: []string{"keeper"}, Currency: "EUR"}, "currency_not_offered"},
	} {
		if _, _, err := p.quoteTiers(cat, c.in); !apperr.HasCode(err, c.code) {
			t.Fatalf("%s: err = %v, want %s", name, err, c.code)
		}
	}
	if _, _, err := p.quoteTiers(cat, TierQuoteInput{Tiers: []string{"gold"}, Currency: "BDT"}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("unknown tier: %v", err)
	}
}

func TestDeriveTiersFromV1(t *testing.T) {
	p := defaultPricing(t)
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	tiersOf := func(ws []WorkspaceTier) map[string]string {
		out := map[string]string{}
		for _, w := range ws {
			out[w.Product] = w.Tier + "/" + w.Source
		}
		return out
	}
	growth := []string{"base", "checkout", "closer", "edu", "live", "play", "pulse", "shield", "try"}
	trial := Subscription{TenantID: uuid.New(), PlanCode: "growth", Status: StatusTrialing, AmountMinor: 499_000}
	got := tiersOf(deriveTiers(p, trial, growth, now))
	want := map[string]string{"erp": "erp_free/default", "edu": "edu_free/default", "keeper": "keeper_free/default", "live": "live_free/default", "xr": "xr_free/default"}
	if !mapsEqual(got, want) {
		t.Fatalf("trial: %v", got)
	}
	alpha := Subscription{TenantID: uuid.New(), PlanCode: PlanAlpha, Status: StatusActive}
	got = tiersOf(deriveTiers(p, alpha, append(slices.Clone(growth), "connect"), now))
	if got["keeper"] != "keeper_pro/alpha" || got["erp"] != "erp_pro/alpha" || got["connect"] != "connect_pro/alpha" || got["xr"] != "xr/alpha" {
		t.Fatalf("alpha: %v", got)
	}
	paid := Subscription{TenantID: uuid.New(), PlanCode: PlanModules, Status: StatusActive, AmountMinor: 100}
	got = tiersOf(deriveTiers(p, paid, []string{"base", "checkout", "closer", "edu"}, now))
	if got["keeper"] != "keeper/migration" || got["erp"] != "erp/migration" {
		t.Fatalf("paying closer workspace: %v", got)
	}
	got = tiersOf(deriveTiers(p, paid, []string{"base", "closer", "play"}, now))
	if got["keeper"] != "keeper_pro/migration" {
		t.Fatalf("vouchers and games are on Keeper Pro: %v", got)
	}
	cancelled := Subscription{TenantID: uuid.New(), PlanCode: "free", Status: StatusCancelled}
	got = tiersOf(deriveTiers(p, cancelled, []string{"base", "closer"}, now))
	if got["keeper"] != "keeper_free/default" {
		t.Fatalf("cancelled: %v", got)
	}
	pilotUntil := now.AddDate(0, 3, 0)
	pilot := Subscription{TenantID: uuid.New(), PlanCode: PlanModules, Status: StatusActive, PilotUntil: &pilotUntil}
	got = tiersOf(deriveTiers(p, pilot, []string{"base", "closer"}, now))
	if got["keeper"] != "keeper/pilot" {
		t.Fatalf("a pilot holds its plans (CF-24: free while charging is off): %v", got)
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestValueRecognitionAddsUp(t *testing.T) {
	b := Bucket{TokensGranted: 1_000, TokensLeft: 1_000, ValueMinor: 9_047, ValueLeftMinor: 9_047}
	var recognised int64
	for _, take := range []int64{333, 333, 333, 1} {
		recognised += takeFrom(&b, take)
	}
	if b.TokensLeft != 0 || b.ValueLeftMinor != 0 || recognised != 9_047 {
		t.Fatalf("left %d value left %d recognised %d", b.TokensLeft, b.ValueLeftMinor, recognised)
	}
	if heldValue(5, 1<<40, 7) != (5*(1<<40))/7 {
		t.Fatal("heldValue")
	}
	if heldValue(1<<40, 100_000_000_000, 100_000_000) <= 0 {
		t.Fatal("heldValue must not overflow")
	}
}

// After a partial pack refund the bucket's value left is off its original price line; later spends recognise what is
// left pro rata, never a negative amount, and still add up exactly (review 2026-12-11: refunds follow the amount).
func TestValueRecognitionAfterAPartialRefund(t *testing.T) {
	b := Bucket{TokensGranted: 10_000, TokensLeft: 6_889, ValueMinor: 85_714, ValueLeftMinor: 59_030}
	var recognised int64
	for _, take := range []int64{1, 2_000, 3_333, 1_555} {
		r := takeFrom(&b, take)
		if r < 0 {
			t.Fatalf("taking %d recognised %d", take, r)
		}
		recognised += r
	}
	if b.TokensLeft != 0 || b.ValueLeftMinor != 0 || recognised != 59_030 {
		t.Fatalf("left %d value left %d recognised %d", b.TokensLeft, b.ValueLeftMinor, recognised)
	}
}

func TestSpendingOrder(t *testing.T) {
	p := defaultPricing(t)
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	mk := func(src string, expDays int, created int) Bucket {
		return Bucket{ID: uuid.New(), Source: src, ExpiresAt: now.AddDate(0, 0, expDays), CreatedAt: now.Add(time.Duration(created) * time.Minute)}
	}
	bs := []Bucket{mk(SourcePack, 30, 0), mk(SourcePlan, 20, 0), mk(SourceGrant, 90, 1), mk(SourceGrant, 10, 2), mk(SourceFreeStart, 90, 0), mk(SourcePack, 300, 0)}
	sortSpending(bs, p)
	var got []string
	for _, b := range bs {
		got = append(got, b.Source+":"+b.ExpiresAt.Sub(now).String())
	}
	want := []string{"free_start:2160h0m0s", "grant:240h0m0s", "grant:2160h0m0s", "plan:480h0m0s", "pack:720h0m0s", "pack:7200h0m0s"}
	if !slices.Equal(got, want) {
		t.Fatalf("order %v", got)
	}
}

func TestProrateUpAndLowThreshold(t *testing.T) {
	if got := prorateUp(34_500, 15*24*time.Hour, 30*24*time.Hour); got != 17_250 {
		t.Fatalf("half a period: %d", got)
	}
	if got := prorateUp(10, time.Hour, 3*time.Hour); got != 4 {
		t.Fatalf("rounded up: %d", got)
	}
	ts := TokenSettings{LowPercent: 20, LowFloorTokens: 1500}
	if ts.lowAt(0) != 1500 || ts.lowAt(51_000) != 10_200 {
		t.Fatalf("low at %d / %d", ts.lowAt(0), ts.lowAt(51_000))
	}
}

func TestTokenInputIsOpaque(t *testing.T) {
	for _, bad := range []string{"", "has space", "a\nb", strings.Repeat("x", 201), "+8801700000000 hello"} {
		if err := checkTokenInput(contracts.ActionAIChat, bad, 1); err == nil {
			t.Fatalf("action id %q accepted", bad)
		}
	}
	if err := checkTokenInput(contracts.ActionAIChat, "msg:"+uuid.NewString(), 1); err != nil {
		t.Fatal(err)
	}
	if err := checkTokenInput("AI chat", "x", 1); err == nil {
		t.Fatal("an action code is a code")
	}
}

// BUG-0983: a one-day pack refund window reads "1 business day", not "1 business days" (the note of GET
// /v1/billing/tokens and the refund_window_passed refusal both word the window with businessDaysText).
func TestBusinessDaysText(t *testing.T) {
	for n, want := range map[int]string{1: "1 business day", 3: "3 business days", 10: "10 business days"} {
		if got := businessDaysText(n); got != want {
			t.Errorf("businessDaysText(%d) = %q, want %q", n, got, want)
		}
	}
}
