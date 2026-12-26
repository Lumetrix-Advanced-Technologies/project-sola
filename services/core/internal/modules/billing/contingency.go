package billing

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// The Bangladesh card contingency on the SUBSCRIPTION side (Flow A) — founders 2026-12-03, D-585 / D-586; research
// kb/architecture/integrations/stripe-bd-cardholders.md; module doc billing.md §3.10. DORMANT: nothing changes for
// anyone until an operator switches flag billing.bd_card_contingency on (globally, or for one workspace).
//
// The model: while the switch is on, a Bangladeshi workspace may MOVE its subscription to the card rail — Stripe
// Billing on the team's Stripe account (Lumetrix's, like every account: ADR-0028) — instead of paying its BDT invoices by bKash or
// Nagad. The subscription then is a Lumetrix subscription, exactly like an international workspace's:
//
//   - issuer = holder = Lumetrix · Owletly team (issuer_intl), settlement account `stripe`: the entity that issues an
//     invoice is always the entity whose account receives its money (since D-1675 Lumetrix on both rails; a Bangladesh-rail invoice is still never collected into
//     Lumetrix's account);
//   - currency bd_card_contingency_currency (USD by default, research §3); Stripe renews and retries
//     (provider_managed) and billing applies the same grace / suspension clock as to every card subscription;
//   - invoices mirrored from Stripe's verified invoices on the international sequence (OWL-INT, calendar year);
//   - tax under the issuer's regime (AU GST) as an export to an overseas business: GST_EXPORT only with the documented
//     evidence (business, tax id / BIN, no Australian establishment, or an operator review), otherwise the purchase is
//     HELD for review — the ADR-0022 country lock is relaxed for exactly that row (international issuer → Bangladeshi
//     customer) and only for a checkout under the switch or a subscription already on the contingency (tax.go).
//
// The workspace returns to its own rail (bKash / Nagad, BDT) when its card subscription ends. Turning the
// switch off stops new card purchases and card plan changes at once; running card subscriptions continue until
// cancelled (founders' question Q-F2). Card data never touches Owletly: Stripe-hosted Checkout only (SAQ A).
//
// The counsel gate: in live mode (live integrations, settings mode live AND flag billing.live_mode) the contingency
// is refused unless the global setting bd_card_contingency_counsel_cleared is true — when an operator switches it on
// (ops refuses the flag write, CardContingencyGate) and here at run time (the card is not offered).

// FlagBDCardContingency is the operator switch (global or per workspace, default OFF).
const FlagBDCardContingency = "billing.bd_card_contingency"

// ContingencyBDCard marks a subscription moved to the card rail by the Bangladesh card contingency
// (billing.subscriptions.contingency).
const ContingencyBDCard = "bd_card"

// Metadata billing writes on the team's Stripe account for a contingency checkout (customer and subscription).
const (
	metaContingency = "owletly_contingency"
	metaCountry     = "owletly_country"
)

// Why the card option is not offered or not usable (CardContingencyView.Reason).
const (
	cardReasonOff     = "contingency_off"     // the operator switch is off (shown only to a workspace already on the card rail)
	cardReasonCounsel = "counsel_not_cleared" // live mode without counsel's clearance
)

// CounselWarning is shown in ops (and logged) whenever the contingency is engaged or used in live mode.
const CounselWarning = "Counsel gate (D-586): Bangladeshi workspaces paying their Owletly subscription by Visa / Mastercard through Stripe on " +
	"Lumetrix's account is not cleared by counsel. Open questions: the Bangladesh Bank limits on card payments by a business to a foreign " +
	"SaaS provider and the 15 % VAT on imported services deducted by the buyer's bank (legal §4.8, §8 Q13), and Lumetrix's possible " +
	"Bangladeshi tax exposure (legal §8 Q14, decision report P1-16). In live mode the switch is refused until billing setting " +
	"bd_card_contingency_counsel_cleared is true, set with a reason that names counsel's written advice."

// contingencyTaxWarning is added to the tax snapshot of every contingency invoice.
const contingencyTaxWarning = "Card contingency (D-586): the international issuer (Lumetrix) invoices a Bangladeshi business. Not tax advice: " +
	"the GST export treatment and Lumetrix's Bangladeshi obligations await counsel and the tax adviser (ADR-0022 G3, legal §8 Q14)."

// Labels of the card option.
const (
	cardLabel   = "Card (Visa / Mastercard)"
	cardLabelBN = "কার্ড (ভিসা / মাস্টারকার্ড)"
)

// cardCurrency is the currency of the card rail for Bangladeshi workspaces (setting, default USD).
func (s Settings) cardCurrency() string {
	if c := strings.ToUpper(strings.TrimSpace(s.BDCardContingencyCurrency)); c != "" {
		return c
	}
	return "USD"
}

// CardGate is the counsel gate of the contingency.
type CardGate struct {
	// Live: billing would take real money (live integrations, settings mode live and flag billing.live_mode).
	Live bool `json:"live"`
	// CounselCleared: setting bd_card_contingency_counsel_cleared.
	CounselCleared bool `json:"counsel_cleared"`
	// Blocked: live without counsel's clearance — the contingency is refused.
	Blocked bool `json:"blocked"`
}

// liveMoney reports whether billing charges real money now.
func (s *service) liveMoney(ctx context.Context, cfg Settings) bool {
	return s.integrationsLive() && cfg.Mode == ModeLive && s.live(ctx)
}

// cardGate evaluates the counsel gate.
func (s *service) cardGate(ctx context.Context, cfg Settings) CardGate {
	g := CardGate{Live: s.liveMoney(ctx, cfg), CounselCleared: cfg.BDCardContingencyCounselCleared}
	g.Blocked = g.Live && !g.CounselCleared
	return g
}

// cardState is the contingency as one workspace sees it.
type cardState struct {
	Gated   bool // the workspace's country pack lists stripe among its gated billing providers (Bangladesh only)
	Switch  bool // flag billing.bd_card_contingency on for the workspace (or globally)
	Gate    CardGate
	Offered bool // Gated && Switch && !Gate.Blocked: a plan can be bought by card now
}

func (s *service) cardState(ctx context.Context, cfg Settings, tenantID uuid.UUID, pack countrypack.Pack) cardState {
	st := cardState{Gated: slices.Contains(pack.BillingProvidersGated, payment.NameStripe) && pack.BillingRail != countrypack.RailStripe}
	if !st.Gated {
		return st
	}
	st.Switch = s.d.Flags.Enabled(ctx, tenantID, FlagBDCardContingency)
	if !st.Switch {
		return st
	}
	st.Gate = s.cardGate(ctx, cfg)
	st.Offered = !st.Gate.Blocked
	return st
}

// isCardChoice reports whether a payer's provider choice asks for the card rail.
func isCardChoice(provider string) bool {
	p := strings.ToLower(strings.TrimSpace(provider))
	return p == payment.NameStripe || p == countrypack.MethodCard
}

// stripeReady reports whether the team's Stripe account can take a checkout (simulator, or credentials present).
func (s *service) stripeReady(cfg Settings) bool {
	return s.d.Integr.Simulated() || cfg.credentialsComplete(payment.NameStripe)
}

// --- what the merchant sees ---------------------------------------------------------------------------------------

// CardContingencyView describes paying Owletly by card under the Bangladesh card contingency (GET
// /v1/billing/subscription, card_contingency). Present only for a Bangladeshi workspace while the card is offered,
// or while its subscription is on the card rail; absent otherwise (D-508 stays true while the switch is off).
type CardContingencyView struct {
	// Offered: a plan or a module selection can be bought by card now (POST /v1/billing/subscription/checkout
	// {plan_code, provider: "stripe"}, or POST /v1/billing/subscription/modules {modules, provider: "stripe"} since 2026-12-11).
	Offered bool `json:"offered"`
	// Active: the workspace's subscription is on the card rail (renewed by Stripe, invoiced by the international issuer).
	Active   bool                 `json:"active"`
	Provider string               `json:"provider" ts:"'stripe'"` // stripe
	Label    string               `json:"label"`
	LabelBN  string               `json:"label_bn"`
	Currency string               `json:"currency"`               // USD (setting bd_card_contingency_currency)
	Issuer   string               `json:"issuer"`                 // the legal issuer of card invoices (issuer_intl: "Lumetrix · Owletly team")
	Holder   string               `json:"holder" ts:"'lumetrix'"` // contracts.HolderLumetrix
	Ready    bool                 `json:"ready"`                  // the team's Stripe account is configured (or simulator mode)
	Mode     payment.ProviderMode `json:"mode"`                   // simulator | test | live
	// Reason the card cannot be used for a new purchase: credentials_missing | contingency_off | counsel_not_cleared.
	Reason   string `json:"reason,omitempty" ts:"'contingency_off' | 'counsel_not_cleared' | 'credentials_missing'"`
	Notice   string `json:"notice"`
	NoticeBN string `json:"notice_bn"`
}

// cardView builds the view for a workspace (nil when it must not see the card at all).
func (s *service) cardView(ctx context.Context, cfg Settings, sub Subscription) *CardContingencyView {
	active := sub.Contingency != ""
	if !active && !isWalletRail(sub.Rail) {
		return nil
	}
	prof, err := s.profile(ctx, sub.TenantID)
	if err != nil {
		return nil
	}
	st := s.cardState(ctx, cfg, sub.TenantID, prof.Pack)
	if !active && !st.Offered {
		return nil
	}
	is := cfg.issuer(countrypack.RailStripe)
	cur := cfg.cardCurrency()
	if active {
		cur = sub.Currency
	}
	v := &CardContingencyView{Offered: st.Offered, Active: active, Provider: payment.NameStripe, Label: cardLabel, LabelBN: cardLabelBN,
		Currency: cur, Issuer: is.Name, Holder: holderOf(countrypack.RailStripe), Ready: s.stripeReady(cfg), Mode: s.cardMode(ctx, cfg)}
	switch {
	case !v.Ready:
		v.Reason = payReasonCredsMissing
	case !st.Offered && st.Switch && st.Gate.Blocked:
		v.Reason = cardReasonCounsel
	case !st.Offered:
		v.Reason = cardReasonOff
	}
	if active {
		v.Notice = fmt.Sprintf("Your Owletly subscription is paid by card (Visa / Mastercard) through Stripe: it renews automatically on your card in %s and its invoices are issued by %s. To pay with bKash or Nagad again, cancel the plan: it ends with the paid period, then choose a plan with bKash or Nagad.",
			cur, is.Name)
		v.NoticeBN = fmt.Sprintf("আপনার Owletly সাবস্ক্রিপশন Stripe-এর মাধ্যমে কার্ডে (ভিসা / মাস্টারকার্ড) পরিশোধ হয়: এটি প্রতি বিলিং সময়ে আপনার কার্ড থেকে %s-এ স্বয়ংক্রিয়ভাবে নবায়ন হয় এবং ইনভয়েস দেয় %s। আবার বিকাশ বা নগদে পরিশোধ করতে প্ল্যানটি বাতিল করুন: পরিশোধিত সময় শেষে প্ল্যান শেষ হবে, তারপর বিকাশ বা নগদ দিয়ে প্ল্যান বেছে নিন।",
			cur, is.Name)
		if !st.Offered {
			v.Notice += " Paying by card is closed for new purchases and plan changes right now; your current card subscription continues."
			v.NoticeBN += " এই মুহূর্তে নতুন কেনা বা প্ল্যান পরিবর্তন কার্ডে বন্ধ আছে; আপনার বর্তমান কার্ড সাবস্ক্রিপশন চলবে।"
		}
		return v
	}
	issuer := is.Name
	if bd := cfg.issuer(countrypack.RailBkash).Name; bd != is.Name { // the same public issuer on both rails since B-01
		issuer += " instead of " + bd
	}
	v.Notice = fmt.Sprintf("You can also pay Owletly by card (Visa / Mastercard) on Stripe's secure page. Your subscription then renews automatically on your card in %s and its invoices are issued by %s. Your card must be enabled for international online payments; your bank may add its own charges and Bangladesh Bank limits apply.",
		cur, issuer)
	v.NoticeBN = fmt.Sprintf("আপনি চাইলে Stripe-এর নিরাপদ পেজে কার্ডেও (ভিসা / মাস্টারকার্ড) Owletly-র মূল্য পরিশোধ করতে পারেন। তখন আপনার সাবস্ক্রিপশন প্রতি বিলিং সময়ে আপনার কার্ড থেকে %s-এ স্বয়ংক্রিয়ভাবে নবায়ন হবে এবং ইনভয়েস দেবে %s। আপনার কার্ডে আন্তর্জাতিক অনলাইন পেমেন্ট চালু থাকতে হবে; আপনার ব্যাংক নিজস্ব চার্জ যোগ করতে পারে এবং বাংলাদেশ ব্যাংকের সীমা প্রযোজ্য।",
		cur, is.Name)
	return v
}

// cardMode is the mode the card rail runs in (simulator | test | live).
func (s *service) cardMode(ctx context.Context, cfg Settings) string {
	switch {
	case s.d.Integr.Simulated():
		return payment.ModeSimulator
	case cfg.Mode == ModeLive && s.live(ctx):
		return ModeLive
	}
	return ModeTest
}

// PlanCardPrice is a plan's price on the card rail (GET /v1/billing/plans, card): present only while the card is
// offered to a Bangladeshi workspace on its own rail.
type PlanCardPrice struct {
	Provider     string          `json:"provider" ts:"'stripe'"` // stripe
	Amount       money.Amount    `json:"amount"`
	Interval     BillingInterval `json:"interval"`
	Placeholder  bool            `json:"placeholder"`
	TaxInclusive bool            `json:"tax_inclusive"`
	TaxLabel     string          `json:"tax_label,omitempty"`
	Issuer       string          `json:"issuer"`
	// TaxReviewRequired: the tax details do not support the export treatment yet (the purchase would be held, 422
	// tax_review_required): the console asks for Billing → Tax details first.
	TaxReviewRequired bool `json:"tax_review_required,omitempty"`
}

// cardPrices adds the card price to each plan sold in the card currency (only while offered; no-op otherwise).
func (s *service) cardPrices(ctx context.Context, cfg Settings, sub Subscription, out []PlanView) {
	if !isWalletRail(sub.Rail) || sub.Contingency != "" {
		return
	}
	prof, err := s.profile(ctx, sub.TenantID)
	if err != nil || !s.cardState(ctx, cfg, sub.TenantID, prof.Pack).Offered {
		return
	}
	cur := cfg.cardCurrency()
	label, review := "", false
	if dec, err := s.checkoutDecision(ctx, cfg, sub.TenantID, countrypack.RailStripe, cur, true); err == nil {
		if dec.Hold {
			review = true
		} else {
			label = taxLabel(dec)
		}
	}
	is := cfg.issuer(countrypack.RailStripe)
	for i := range out {
		p, ok := cfg.plan(out[i].Code)
		if !ok {
			continue
		}
		pr, ok := p.price(cur)
		if !ok || pr.AmountMinor == 0 {
			continue
		}
		out[i].Card = &PlanCardPrice{Provider: payment.NameStripe, Amount: pr.amount(cur), Interval: pr.Interval,
			Placeholder: pr.Placeholder || p.Placeholder, TaxInclusive: cfg.Tax.inclusive(cur), TaxLabel: label, Issuer: is.Name,
			TaxReviewRequired: review}
	}
}

// --- moving to the card rail (checkout) --------------------------------------------------------------------------

// cardChoose starts a Stripe subscription checkout on the team's Stripe account (no Stripe-Account header: Owletly sells
// its own subscription; Lumetrix is the seller of record) for a Bangladeshi workspace on its own rail, while the
// contingency is offered. The workspace stays on its rail until the verified Stripe subscription is adopted (mirror).
//
// Trial: a Owletly trial keeps its remaining days; a paid-up bKash / Nagad period runs out first (the card subscription
// starts billing at its end); otherwise (free plan, cancelled, an open or overdue BDT renewal invoice) the card is
// charged at once and, on adoption, the open BDT invoices are voided as superseded — the card period starts now.
func (s *service) cardChoose(ctx context.Context, cfg Settings, sub Subscription, plan Plan, price PlanPrice, st cardState) (CheckoutResult, error) {
	cur := cfg.cardCurrency()
	if !s.stripeReady(cfg) {
		return CheckoutResult{}, apperr.Unavailable("provider_not_ready", "paying Owletly by card is not set up yet: choose another way to pay").
			WithMeta("provider", payment.NameStripe)
	}
	p, err := s.provider(ctx, cfg, countrypack.RailStripe)
	if err != nil {
		return CheckoutResult{}, err
	}
	if !p.Capabilities().Recurring {
		return CheckoutResult{}, apperr.Unprocessable("recurring_not_supported", "the card provider cannot run subscriptions")
	}
	dec, err := s.checkoutDecision(ctx, cfg, sub.TenantID, countrypack.RailStripe, cur, true)
	if err != nil {
		return CheckoutResult{}, err
	}
	if err := strictCheckout(&dec, price.AmountMinor, cur); err != nil {
		return CheckoutResult{}, err
	}
	openRenewal, err := s.openRenewal(ctx, sub.TenantID)
	if err != nil {
		return CheckoutResult{}, err
	}
	meta := map[string]string{metaContingency: ContingencyBDCard, metaCountry: countrypack.CodeBD}
	if sub, err = s.ensureCustomer(ctx, cfg, sub, p, meta); err != nil {
		return CheckoutResult{}, err
	}
	taxRates, err := s.providerTaxRates(ctx, p, sub.TenantID, dec)
	if err != nil {
		return CheckoutResult{}, err
	}
	now := s.now()
	trial := cardTrialDays(cfg, sub, now, openRenewal)
	ref := "chk_" + strings.ReplaceAll(uuid.New().String(), "-", "")
	err = s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		next := prev
		next.CheckoutRef, next.CheckoutPlanCode = ref, plan.Code
		next.CheckoutSessionID, next.CheckoutURL, next.CheckoutExpiresAt, next.CheckoutAmountMinor = "", "", nil, 0
		saved, err := t.save(prev, next)
		if err != nil {
			return err
		}
		after := map[string]any{"plan": plan.Code, "currency": cur, "amount_minor": price.AmountMinor, "trial_days": trial,
			"issuer": cfg.issuer(countrypack.RailStripe).Name, "tax_code": dec.Code, "live": st.Gate.Live, "counsel_cleared": st.Gate.CounselCleared}
		if st.Gate.Live {
			after["counsel_warning"] = CounselWarning
		}
		return t.audit("billing.card_contingency.checkout", "billing.subscription", saved.ID.String(),
			map[string]any{"rail": prev.Rail, "currency": prev.Currency, "status": prev.Status}, after)
	})
	if err != nil {
		return CheckoutResult{}, err
	}
	if st.Gate.Live {
		s.d.Log.Warn("billing: Bangladesh card contingency used in live mode (counsel cleared)", "tenant_id", sub.TenantID,
			"plan", plan.Code, "warning", CounselWarning)
	}
	key, err := payment.IdempotencyKey(sub.TenantID, payment.PurposeSubscription, ref, 1, "")
	if err != nil {
		return CheckoutResult{}, err
	}
	ret := s.returnURL(cfg, sub.TenantID, targetSubscription, sub.ID, ref)
	md := map[string]string{"owletly_plan": plan.Code, metaContingency: ContingencyBDCard, metaCountry: countrypack.CodeBD}
	a, err := p.CreateSubscriptionCheckout(ctx, payment.SubscriptionCheckoutRequest{IdempotencyKey: key, TenantID: sub.TenantID,
		Owner: payment.OwnerBilling, Reference: ref, CustomerID: sub.ProviderCustomerID,
		Price:     payment.Price{Code: plan.Code, Name: plan.Name, Amount: price.amount(cur), Interval: price.Interval, IntervalCount: 1},
		TrialDays: trial, SuccessURL: ret + "?session_id={CHECKOUT_SESSION_ID}", CancelURL: ret + "?cancelled=1", Metadata: md,
		TaxRateIDs: taxRates, BillingAddressRequired: true})
	if err != nil {
		return CheckoutResult{}, err
	}
	if a.ID != "" {
		// remember the session so billing.sync_from_stripe can adopt it when every webhook is lost and the merchant never
		// opens the return link (BUG-0572). No URL or amount: a contingency session is never reused as a plan checkout.
		err = s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
			prev, err := t.sub()
			if err != nil || prev.CheckoutRef != ref {
				return err // a newer checkout was opened meanwhile
			}
			next := prev
			next.CheckoutSessionID, next.CheckoutExpiresAt = a.ID, a.ExpiresAt
			_, err = t.save(prev, next)
			return err
		})
		if err != nil {
			s.d.Log.Warn("billing: remember the card contingency checkout", "tenant_id", sub.TenantID, "err", err)
		}
	}
	return s.result(ctx, sub, nil, NextAction{Type: NextRedirect, URL: a.NextAction.URL}, false)
}

// cardRequest reports whether a request asks to pay by card under the contingency — a Bangladeshi workspace on its own
// rail choosing the card — and the contingency's state for that workspace: Offered goes to the card; Switch with
// Gate.Blocked is refused with the counsel reason (errCardCounsel); otherwise the request takes the usual path (D-508).
func (s *service) cardRequest(ctx context.Context, cfg Settings, sub Subscription, provider string) (cardState, bool, error) {
	if !isWalletRail(sub.Rail) || sub.Contingency != "" || !isCardChoice(provider) {
		return cardState{}, false, nil
	}
	prof, err := s.profile(ctx, sub.TenantID)
	if err != nil {
		return cardState{}, false, err
	}
	return s.cardState(ctx, cfg, sub.TenantID, prof.Pack), true, nil
}

// errCardCounsel refuses a card purchase in live mode without counsel's clearance (logged with the warning).
func (s *service) errCardCounsel(tenantID uuid.UUID, what string) error {
	s.d.Log.Warn("billing: Bangladesh card contingency refused in live mode: counsel not cleared", "tenant_id", tenantID, "purchase", what,
		"setting", "bd_card_contingency_counsel_cleared", "warning", CounselWarning)
	return apperr.Unavailable("provider_disabled", "paying Owletly by card is not available right now: choose another way to pay").
		WithMeta("provider", payment.NameStripe).WithMeta("reason", cardReasonCounsel)
}

// errFreeOnCard: a card selection with nothing to charge (the pilot before charging) — it takes the workspace's own rail.
var errFreeOnCard = errors.New("billing: nothing to charge on the card")

// cardModules is cardChoose for a module selection (POST /v1/billing/subscription/modules {modules, provider: "stripe"};
// review 2026-12-11: the contingency sold plans only while the catalogue sells modules). The selection is priced from the
// catalogue in the card currency (USD), taxed as the international issuer's export (held without the evidence, like a
// plan), and bought through a Stripe subscription checkout on the team's account that carries the contingency marker
// and the modules. Adoption (mirror: adoptCard, then syncProviderItems) moves the workspace to the card rail with
// exactly those modules, priced in the card currency; later changes update the card subscription in place
// (stripeModules). Trial as for a plan: the rest of an Owletly trial or of a paid-up bKash / Nagad period; otherwise the
// card is charged at once and the open BDT invoices are superseded on adoption.
func (s *service) cardModules(ctx context.Context, cfg Settings, sub Subscription, in ModulesInput, st cardState) (ModulesResult, error) {
	cur := cfg.cardCurrency()
	now := s.now()
	interval := orStr(in.Interval, IntervalMonth)
	q, err := cfg.Catalog.quote(QuoteInput{Modules: in.Modules, SwitchOff: in.SwitchOff, Currency: cur, Interval: interval, Pilot: sub.pilotAt(now)})
	if err != nil {
		return ModulesResult{}, err
	}
	if q.PriceMinor == 0 {
		return ModulesResult{}, errFreeOnCard
	}
	if !s.stripeReady(cfg) {
		return ModulesResult{}, apperr.Unavailable("provider_not_ready", "paying Owletly by card is not set up yet: choose another way to pay").
			WithMeta("provider", payment.NameStripe)
	}
	p, err := s.provider(ctx, cfg, countrypack.RailStripe)
	if err != nil {
		return ModulesResult{}, err
	}
	if !p.Capabilities().Recurring {
		return ModulesResult{}, apperr.Unprocessable("recurring_not_supported", "the card provider cannot run subscriptions")
	}
	dec, err := s.checkoutDecision(ctx, cfg, sub.TenantID, countrypack.RailStripe, cur, true)
	if err != nil {
		return ModulesResult{}, err
	}
	if err := strictCheckout(&dec, q.PriceMinor, cur); err != nil {
		return ModulesResult{}, err
	}
	openRenewal, err := s.openRenewal(ctx, sub.TenantID)
	if err != nil {
		return ModulesResult{}, err
	}
	marker := map[string]string{metaContingency: ContingencyBDCard, metaCountry: countrypack.CodeBD}
	if sub, err = s.ensureCustomer(ctx, cfg, sub, p, marker); err != nil {
		return ModulesResult{}, err
	}
	taxRates, err := s.providerTaxRates(ctx, p, sub.TenantID, dec)
	if err != nil {
		return ModulesResult{}, err
	}
	trial := cardTrialDays(cfg, sub, now, openRenewal)
	codes, optedOut := q.Codes(), strings.Join(q.SwitchedOff, ",")
	is := cfg.issuer(countrypack.RailStripe)
	if err := s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		after := map[string]any{"plan": PlanModules, "modules": codes, "currency": cur, "amount_minor": q.PriceMinor, "interval": interval,
			"trial_days": trial, "issuer": is.Name, "tax_code": dec.Code, "live": st.Gate.Live, "counsel_cleared": st.Gate.CounselCleared}
		if st.Gate.Live {
			after["counsel_warning"] = CounselWarning
		}
		return t.audit("billing.card_contingency.checkout", "billing.subscription", sub.ID.String(),
			map[string]any{"rail": sub.Rail, "currency": sub.Currency, "status": sub.Status}, after)
	}); err != nil {
		return ModulesResult{}, err
	}
	if st.Gate.Live {
		s.d.Log.Warn("billing: Bangladesh card contingency used in live mode (counsel cleared)", "tenant_id", sub.TenantID,
			"modules", codes, "warning", CounselWarning)
	}
	price := payment.Price{Code: PlanModules, Name: "Owletly modules: " + strings.Join(codes, ", "),
		Amount: (PlanPrice{AmountMinor: q.PriceMinor}).amount(cur), Interval: interval, IntervalCount: 1}
	meta := map[string]string{"owletly_plan": PlanModules, metaModules: strings.Join(codes, ","), metaSwitchOff: optedOut,
		metaContingency: ContingencyBDCard, metaCountry: countrypack.CodeBD}
	url, err := s.openSubscriptionCheckout(ctx, cfg, sub, p, price, "card-modules:"+truncate(strings.Join(codes, "+"), 200), trial, meta, taxRates)
	if err != nil {
		return ModulesResult{}, err
	}
	prof, err := s.profile(ctx, sub.TenantID)
	if err != nil {
		return ModulesResult{}, err
	}
	tq, err := taxQuote(q, dec, prof.Pack.Country, is.Name)
	if err != nil {
		return ModulesResult{}, err
	}
	fresh, err := s.read(ctx, sub.TenantID)
	if err != nil {
		return ModulesResult{}, err
	}
	v, err := s.viewOf(ctx, fresh)
	if err != nil {
		return ModulesResult{}, err
	}
	chg := ModuleChange{Kind: ChangePurchase, Added: codes, Removed: []string{}, Restored: []string{},
		SwitchedOff: minus(q.SwitchedOff, sub.optedOut()), SwitchedOn: minus(sub.optedOut(), q.SwitchedOff), RenewalMinor: q.PriceMinor}
	return ModulesResult{Subscription: v, Quote: tq, Change: chg, NextAction: NextAction{Type: NextRedirect, URL: url}}, nil
}

// cardQuote prices a module selection for paying by card under the contingency (POST /v1/billing/quote {…, provider:
// "stripe"} while offered): the card currency, the international issuer and the export treatment (Held without the
// evidence: the console asks for Billing → Tax details first).
func (s *service) cardQuote(ctx context.Context, cfg Settings, sub Subscription, in ModulesInput) (TenantQuoteResult, error) {
	cur := cfg.cardCurrency()
	q, err := cfg.Catalog.quote(QuoteInput{Modules: in.Modules, SwitchOff: in.SwitchOff, Currency: cur, Interval: orStr(in.Interval, IntervalMonth),
		Pilot: sub.pilotAt(s.now())})
	if err != nil {
		return TenantQuoteResult{}, err
	}
	dec, err := s.checkoutDecision(ctx, cfg, sub.TenantID, countrypack.RailStripe, cur, true)
	if err != nil {
		return TenantQuoteResult{}, err
	}
	prof, err := s.profile(ctx, sub.TenantID)
	if err != nil {
		return TenantQuoteResult{}, err
	}
	tq, err := taxQuote(q, dec, prof.Pack.Country, cfg.issuer(countrypack.RailStripe).Name)
	if err != nil {
		return TenantQuoteResult{}, err
	}
	pv := ModuleChange{Kind: ChangePurchase, Added: q.Codes(), Removed: []string{}, Restored: []string{},
		SwitchedOff: minus(q.SwitchedOff, sub.optedOut()), SwitchedOn: minus(sub.optedOut(), q.SwitchedOff), RenewalMinor: q.PriceMinor}
	if q.PriceMinor == 0 {
		pv.Kind = ChangeImmediate
	}
	return TenantQuoteResult{Quote: tq, Preview: pv}, nil
}

// errCardOff refuses a new card purchase or plan change of a subscription on the card rail while the contingency
// is not offered (switched off, or blocked by the counsel gate).
func errCardOff(reason string) error {
	return apperr.Unavailable("card_contingency_off",
		"paying Owletly by card is closed for new purchases and plan changes right now: your current plan continues; to pay with bKash or Nagad, cancel the plan (it ends with the paid period) and choose a plan again").
		WithMeta("reason", reason)
}

// --- adopting the card subscription and returning from it (mirror) ----------------------------------------------

// cardSwitchPending reports whether ps is a contingency subscription the workspace bought from its own rail: the
// workspace's own customer on the team's Stripe account and the contingency marker Owletly wrote there (always pulled
// from Stripe, never taken from a redirect). Any of its card checkouts counts, not only the latest: a merchant who
// opened two and paid the older one is charged by Stripe, so that subscription must be adopted (money is never
// dropped; mirror only adopts a live one).
func cardSwitchPending(prev Subscription, ps payment.Subscription) bool {
	return !prev.providerManaged() && prev.Contingency == "" && prev.ProviderCustomerID != "" && ps.CustomerID == prev.ProviderCustomerID &&
		ps.Metadata[metaContingency] == ContingencyBDCard
}

// adoptCard moves next onto the card rail and voids the workspace's open invoices of its own rail (superseded by the
// card subscription: paid-up periods ran out first; otherwise the card period starts now). It records the change
// (audit, owner notice). Called inside mirror's transition.
func (t *txn) adoptCard(prev Subscription, next *Subscription) error {
	next.Rail, next.Collection, next.Contingency = countrypack.RailStripe, contracts.CollectionProviderManaged, ContingencyBDCard
	next.PendingPlanCode = ""
	open, err := t.s.st.openInvoices(t.ctx, t.tx, t.tid, "")
	if err != nil {
		return err
	}
	voided := []string{}
	for _, inv := range open {
		if inv.Rail == countrypack.RailStripe {
			continue
		}
		if err := t.voidInvoice(inv, "superseded_by_card"); err != nil {
			return err
		}
		voided = append(voided, inv.Number)
	}
	is := t.cfg.issuer(countrypack.RailStripe)
	body := fmt.Sprintf("Your Owletly subscription is now paid by card (Visa / Mastercard) through Stripe. It renews automatically on your card and its invoices are issued by %s.", is.Name)
	if len(voided) > 0 {
		body += " Open invoices " + strings.Join(voided, ", ") + " were replaced by the card subscription."
	}
	if err := t.notify("card_contingency_started", SeverityInfo, "Now paying by card", body, nil, "card_contingency_started:"+prev.CheckoutRef); err != nil {
		return err
	}
	return t.audit("billing.card_contingency.adopted", "billing.subscription", prev.ID.String(),
		map[string]any{"rail": prev.Rail, "collection": prev.Collection, "currency": prev.Currency, "issuer": t.cfg.issuer(prev.Rail).Name},
		map[string]any{"rail": next.Rail, "collection": next.Collection, "issuer": is.Name, "holder": holderOf(countrypack.RailStripe),
			"voided_invoices": voided, "contingency": ContingencyBDCard})
}

// returnFromCard ends a contingency card subscription: the workspace returns to its own rail (the pack's: bKash /
// Nagad, BDT, owletly_managed) on the free plan, cancelled, so its next purchase is a Bangladesh-rail BDT invoice again.
func (t *txn) returnFromCard(prev Subscription, free Plan) error {
	back := prev
	rail, currency := countrypack.RailBkash, "BDT"
	if t.customerErr == nil {
		rail, currency = railFor(t.customer.Pack)
	}
	back.Rail, back.Collection, back.Currency, back.Contingency = rail, contracts.CollectionOwletlyManaged, currency, ""
	back.ProviderSubscriptionID, back.CheckoutRef, back.CheckoutPlanCode = "", "", ""
	back.CheckoutSessionID, back.CheckoutURL, back.CheckoutExpiresAt, back.CheckoutAmountMinor = "", "", nil, 0
	saved, err := t.downgradeFrom(prev, back, free, StatusCancelled, "cancelled")
	if err != nil {
		return err
	}
	if err := t.notify("card_contingency_ended", SeverityInfo, "Your card subscription has ended",
		"Your paid plan ended with the card subscription; the workspace is on the free plan. Choose a plan with bKash or Nagad any time.",
		nil, "card_contingency_ended:"+prev.ProviderSubscriptionID); err != nil {
		return err
	}
	return t.audit("billing.card_contingency.ended", "billing.subscription", saved.ID.String(),
		map[string]any{"rail": prev.Rail, "currency": prev.Currency, "provider_subscription_id": prev.ProviderSubscriptionID},
		map[string]any{"rail": saved.Rail, "currency": saved.Currency, "plan": saved.PlanCode})
}

// adoptPendingCard adopts a contingency subscription before one of its invoice events is mirrored (Stripe does not
// order its events: invoice.paid can arrive before the subscription events). Only a contingency subscription of the
// workspace's own customer is pulled and mirrored; everything else is left to mirrorInvoice.
func (s *service) adoptPendingCard(ctx context.Context, cfg Settings, p payment.Provider, tenantID uuid.UUID, ev payment.Event) error {
	if ev.SubscriptionID == "" {
		return nil
	}
	sub, err := s.read(ctx, tenantID)
	if err != nil {
		return err
	}
	if sub.providerManaged() || sub.ProviderCustomerID == "" || (ev.CustomerID != "" && ev.CustomerID != sub.ProviderCustomerID) {
		return nil
	}
	ps, err := p.RetrieveSubscription(ctx, ev.SubscriptionID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if !cardSwitchPending(sub, ps) {
		return nil
	}
	_, err = s.mirror(ctx, cfg, tenantID, ps, "checkout")
	return err
}

// --- ops ------------------------------------------------------------------------------------------------------------

// cardRailCounts counts subscriptions on the card rail by status (platform-wide; ops' contingency panel).
func (s *service) cardRailCounts(ctx context.Context) (map[string]int, int, error) {
	out := map[string]int{}
	total := 0
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT status, count(*) FROM billing.subscriptions WHERE contingency = $1 GROUP BY status`, ContingencyBDCard)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var st string
			var n int
			if err := rows.Scan(&st, &n); err != nil {
				return err
			}
			out[st] = n
			total += n
		}
		return rows.Err()
	})
	return out, total, err
}

// contingencyDetail is billing's side of ops' Bangladesh contingency panel (GET /ops/v1/payments/contingency).
func (s *service) contingencyDetail(ctx context.Context) (map[string]any, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	g := s.cardGate(ctx, cfg)
	byStatus, total, err := s.cardRailCounts(ctx)
	if err != nil {
		return nil, err
	}
	simulated := s.d.Integr.Simulated()
	ready := map[string]bool{}
	for _, n := range []string{payment.NameBkash, payment.NameNagad, payment.NameStripe} {
		ready[n] = simulated || cfg.credentialsComplete(n)
	}
	is := cfg.issuer(countrypack.RailStripe)
	return map[string]any{
		"switch":                    FlagBDCardContingency,
		"switch_global":             s.d.Flags.Enabled(ctx, uuid.Nil, FlagBDCardContingency),
		"currency":                  cfg.cardCurrency(),
		"issuer":                    is.Name,
		"holder":                    holderOf(countrypack.RailStripe),
		"account":                   payment.NameStripe,
		"invoice_prefix":            cfg.prefix(countrypack.RailStripe),
		"mode":                      s.cardMode(ctx, cfg),
		"settings_mode":             cfg.Mode,
		"live_mode_flag":            s.live(ctx),
		"integrations":              map[bool]string{true: "simulator", false: "live"}[simulated],
		"live":                      g.Live,
		"counsel_cleared":           g.CounselCleared,
		"counsel_setting":           "bd_card_contingency_counsel_cleared",
		"blocked_by_counsel":        g.Blocked,
		"counsel_warning":           CounselWarning,
		"platform_credentials":      ready, // the team's platform accounts (Flow A): complete, or simulator mode
		"stripe_webhook_configured": cfg.Stripe.WebhookSecret != "" || simulated,
		"card_rail_workspaces":      total,
		"card_rail_by_status":       byStatus,
	}, nil
}

// openRenewal reports whether the workspace has an open renewal invoice (its paid period is not yet paid again).
func (s *service) openRenewal(ctx context.Context, tenantID uuid.UUID) (bool, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (bool, error) {
		open, err := s.st.openInvoices(ctx, tx, tenantID, KindRenewal)
		return len(open) > 0, err
	})
}

// cardTrialDays are the days a card subscription replacing sub starts free: what is left of its trial, or of a paid
// period (unless its renewal invoice is open).
func cardTrialDays(cfg Settings, sub Subscription, now time.Time, openRenewal bool) int {
	switch {
	case sub.Status == StatusTrialing && sub.TrialEnd != nil:
		return remainingDays(now, *sub.TrialEnd)
	case sub.Status == StatusActive && sub.AmountMinor > 0 && sub.PlanCode != cfg.FreePlan && !openRenewal:
		return remainingDays(now, sub.CurrentPeriodEnd)
	}
	return 0
}
