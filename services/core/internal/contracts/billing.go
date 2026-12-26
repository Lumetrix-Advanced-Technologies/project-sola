// Owned by module billing. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Billing is Flow A of ADR-0021: a merchant (tenant) pays Owletly for its subscription. The rail follows the
// tenant's country pack: BD tenants pay a BDT invoice by bKash or Nagad (the payer's choice; both wallet merchant
// accounts are Lumetrix's settlement accounts, D-1675 / ADR-0028) with Owletly-run dunning (collection "owletly_managed");
// other tenants pay through Stripe Billing on the team's Stripe account (collection "provider_managed"). One summary
// hides both. Non-payment ends in the existing tenant_suspended path (ops), never in an ad-hoc check in another module.
// Lumetrix is the sole owner, seller of record and invoice issuer on every rail (D-1675).

// SubscriptionStatus is one of the subscription statuses below.
type SubscriptionStatus = string

// Subscription statuses.
const (
	SubscriptionNone      SubscriptionStatus = "none"      // no subscription (internal or comped workspace)
	SubscriptionTrialing  SubscriptionStatus = "trialing"  // in the free trial
	SubscriptionActive    SubscriptionStatus = "active"    // paid up
	SubscriptionPastDue   SubscriptionStatus = "past_due"  // a renewal failed; dunning in progress
	SubscriptionGrace     SubscriptionStatus = "grace"     // the last reminder went out; suspension follows when grace ends
	SubscriptionSuspended SubscriptionStatus = "suspended" // dunning exhausted; the workspace is suspended
	SubscriptionCancelled SubscriptionStatus = "cancelled" // ended (by the merchant or by Owletly)
)

// Collection methods.
const (
	CollectionOwletlyManaged  = "owletly_managed"  // billing issues invoices + pay links and runs dunning (bKash rail)
	CollectionProviderManaged = "provider_managed" // the provider renews and retries (Stripe Billing); billing mirrors verified webhooks
)

// Billing intervals.
const (
	BillingMonthly = "month"
	BillingYearly  = "year"
)

// SubscriptionSummary is a tenant's subscription as other modules and the console see it.
type SubscriptionSummary struct {
	Plan              string                  `json:"plan"`                           // plan code (mirrors platform.tenants.plan)
	Status            SubscriptionStatus      `json:"status" ts:"SubscriptionStatus"` // Subscription*
	Rail              countrypack.BillingRail `json:"rail"`                           // countrypack.RailBkash | countrypack.RailStripe ("" when none)
	Collection        string                  `json:"collection" ts:"Collection"`     // CollectionOwletlyManaged | CollectionProviderManaged
	Currency          string                  `json:"currency"`                       // billing currency (countrypack BillingCurrency)
	Amount            money.Amount            `json:"amount"`                         // price per interval
	Interval          string                  `json:"interval" ts:"BillingInterval"`  // BillingMonthly | BillingYearly
	CurrentPeriodEnd  *time.Time              `json:"current_period_end,omitempty"`
	TrialEnd          *time.Time              `json:"trial_end,omitempty"`
	CancelAtPeriodEnd bool                    `json:"cancel_at_period_end"`
	PastDueSince      *time.Time              `json:"past_due_since,omitempty"`
	// LegalIssuer is the legal entity that issues the tax invoice for this rail (from billing's settings; entity
	// names appear only here and on invoices / settlement accounts, ADR-0021 context).
	LegalIssuer string `json:"legal_issuer"`
	// CheckoutPending: a card subscription checkout billing opened is remembered and no card subscription was adopted
	// from it yet (a Bangladeshi workspace still on its wallet rail with a card contingency checkout, or a card-rail
	// workspace without a card subscription). If it was paid and every webhook was lost, billing.sync_from_stripe
	// adopts it (BUG-0572); the ops tenant panel offers that action on this signal as well as on the card rail (BUG-0991).
	CheckoutPending bool `json:"checkout_pending,omitempty" ts:"-"`
}

// Entitlements are what the tenant's plan allows.
type Entitlements struct {
	Plan    string             `json:"plan"`
	Status  SubscriptionStatus `json:"status"`  // the subscription status the entitlements derive from
	Modules []string           `json:"modules"` // module ids the plan includes
	// Limits are plan quotas keyed by billing-defined names ("users", "orders_per_month", ...); a key that is
	// absent means unlimited.
	Limits map[string]int64 `json:"limits" ts:"Partial<Record<LimitKey | string, number>>"`
}

// InGoodStanding reports whether the subscription is paid up or trialing (no dunning, not suspended or ended).
func (s SubscriptionSummary) InGoodStanding() bool {
	return s.Status == SubscriptionTrialing || s.Status == SubscriptionActive || s.Status == SubscriptionNone
}

// HasModule reports whether the plan includes module id.
func (e Entitlements) HasModule(id string) bool { return slices.Contains(e.Modules, id) }

// Limit returns the quota for key and whether one exists (false = unlimited).
func (e Entitlements) Limit(key string) (int64, bool) {
	v, ok := e.Limits[key]
	return v, ok
}

// Limit keys of Entitlements.Limits (billing's plans and module catalogue).
const (
	LimitSeats           = "seats"            // members of the workspace now (point in time)
	LimitOrdersPerMonth  = "orders_per_month" // orders that left draft in the month
	LimitAIConversations = "ai_conversations" // conversations the AI agent answered in the month
	LimitShieldChecks    = "shield_checks"    // COD risk assessments in the month
	LimitLocations       = "locations"        // branches and warehouses in use now (point in time; public beta, track B1)
	LimitPOSOutlets      = "pos_outlets"      // POS outlets: branches with a register not archived, now (point in time; track B9)
)

// UsageCounter counts how much of a limit a workspace used (founders' P2-14, D-1059: limits are published per module,
// COUNTED by the module that owns the data and, for now, only WARNED about — billing compares the counts with
// Entitlements.Limits and tells the owner; nothing is refused). It is an optional extension of the port the counting
// module already provides, asserted at call time (test fakes of those ports need not implement it):
//
//	seats             identity  (contracts.Workspace)
//	orders_per_month  sales     (contracts.Orders)
//	shield_checks     shield    (contracts.Risk)
//	ai_conversations  closer    (contracts.Messenger)
//	locations         stock     (contracts.Branches)
//	pos_outlets       pos       (contracts.POSDays)
//
// A monthly key counts [from, to); a point-in-time key (seats, locations, pos_outlets) ignores them. ok=false: this provider does not count key.
// Counts only: never a name, phone or message.
type UsageCounter interface {
	CountUsage(ctx context.Context, tenantID uuid.UUID, key string, from, to time.Time) (n int64, ok bool, err error)
}

// ProductTiers is an optional extension of the Billing port, asserted at call time (test fakes of Billing need not
// implement it): the v2 product tiers a workspace holds (ADR-0027 §3), product code → tier code ("erp" → "erp_pro"),
// derived from its subscription the way token metering derives them (a bought tier selection: its tiers; a v1
// subscription: the plan tier its modules map to when it pays, the alpha the top plans, any other workspace the Free
// starts), with a tier an operator set kept. Every workspace holds an owlERP and an owlEDU tier. It only reads.
// pilot gates the autopilot's "act" mode on it (D-1681: the ERP tier and above, public beta track C3).
type ProductTiers interface {
	ProductTiers(ctx context.Context, tenantID uuid.UUID) (map[string]string, error)
}

// SuspendedPayLink is an optional extension of the Billing port, asserted at call time (test fakes of Billing need not
// implement it). The owner of a workspace that billing suspended for non-payment cannot get a session for it, and the
// guard answers 403 tenant_suspended on every /v1 route, billing's included; identity uses this at sign-in to tell the
// owner where to pay instead (BUG-0438): a 403 tenant_suspended carrying the link, never a token. ok=false when billing
// did not suspend the workspace (an operator suspension, or none) or has nothing the owner can pay through.
type SuspendedPayLink interface {
	SuspendedPayment(ctx context.Context, tenantID uuid.UUID) (pay SuspendedPayment, ok bool, err error)
}

// SuspendedPayment is how the owner pays what a billing suspension is for: the link of the suspension notice.
type SuspendedPayment struct {
	URL string `json:"pay_url"`
	Via string `json:"pay_via"` // PayVia*
	// InvoiceNumber and Amount (what the payer pays) of the unpaid invoice, when the link pays one.
	InvoiceNumber string        `json:"invoice_number,omitempty"`
	Amount        *money.Amount `json:"amount,omitempty"`
}

// What SuspendedPayment.URL opens.
const (
	PayViaPayLink     = "pay_link"     // Owletly's public pay link of the unpaid renewal invoice (Bangladesh rail)
	PayViaConfirmCard = "confirm_card" // the card provider's page where the owner confirms a payment waiting for 3-D Secure
	PayViaCardPortal  = "card_portal"  // a short-lived card provider customer portal session: a card renewal failed
)

// InvoiceSummary is one of a tenant's Owletly invoices as the control plane lists it (BillingInvoices). Amounts are
// minor units of Currency; Status is open | paid | void (a mirrored card invoice may also be uncollectible).
type InvoiceSummary struct {
	ID             uuid.UUID  `json:"id"`
	Number         string     `json:"number"`
	Kind           string     `json:"kind"` // subscribe | renewal | upgrade | provider | tokens …
	Plan           string     `json:"plan"`
	Rail           string     `json:"rail"`
	Status         string     `json:"status"`
	Currency       string     `json:"currency"`
	AmountMinor    int64      `json:"amount_minor"`
	AmountDueMinor int64      `json:"amount_due_minor"` // AmountMinor less VAT withheld at source
	Account        string     `json:"account"`          // settlement account (AccountBkash | AccountNagad | AccountStripe)
	PeriodStart    time.Time  `json:"period_start"`
	PeriodEnd      time.Time  `json:"period_end"`
	DueAt          time.Time  `json:"due_at"`
	PaidAt         *time.Time `json:"paid_at,omitempty"`
	PaymentRef     string     `json:"payment_ref,omitempty"`
	VoidedAt       *time.Time `json:"voided_at,omitempty"`
	Reason         string     `json:"reason,omitempty"` // why it was voided
	IssuedAt       time.Time  `json:"issued_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// BillingInvoices is an optional extension of the Billing port (asserted at call time) for the control plane's tenant
// billing view (BUG-0453): the tenant's latest invoices, newest first, at most limit (1 to 50); more reports that
// older ones exist. Never a pay link: an operator settles an invoice through billing's own actions.
type BillingInvoices interface {
	RecentInvoices(ctx context.Context, tenantID uuid.UUID, limit int) (invoices []InvoiceSummary, more bool, err error)
}

// Billing is provided by billing.
type Billing interface {
	// Subscription returns the tenant's subscription summary (Status SubscriptionNone when it has none).
	Subscription(ctx context.Context, tenantID uuid.UUID) (SubscriptionSummary, error)
	// Entitlements returns the modules and limits the tenant's plan allows.
	Entitlements(ctx context.Context, tenantID uuid.UUID) (Entitlements, error)
	// Revenue reports Owletly's own subscription revenue (platform-wide, for platform administrators only: callers
	// must authorise) per settlement account (bKash, Nagad, Stripe: all Lumetrix's) and per holder entity (the one
	// holder, Lumetrix; ADR-0028), per currency, plan and month, with a total in a reporting currency
	// converted at billing's dated FX table; the levels reconcile. 400 validation_failed for an invalid query.
	Revenue(ctx context.Context, q RevenueQuery) (RevenueReport, error)
	// TaxSummary reports the VAT / GST on Owletly's own subscription invoices per holder account, regime country,
	// regime, rate code, currency and month (filing support; never netted across regimes). Platform
	// administrators only: callers must authorise.
	TaxSummary(ctx context.Context, q TaxSummaryQuery) (TaxSummary, error)
}

// --- revenue and tax reporting (Owletly's own subscription revenue) -----------------------------------------------

// PaymentProviderName is one of the constants below.
type PaymentProviderName = string

// Settlement accounts and their holder entity (ADR-0021; ADR-0028, D-1675). Owletly's own subscription money lands in a
// SETTLEMENT ACCOUNT (the provider that collected it); every account belongs to the ONE holder, Lumetrix — Owletly's sole
// owner, seller of record and invoice issuer in every market. Revenue is reported per account, per holder and per
// currency; the holder level is kept for the report's shape and its reconciliation.
//
//	account bkash   bKash merchant account   holder lumetrix (a wallet account Lumetrix collects Bangladesh invoices into)
//	account nagad   Nagad merchant account   holder lumetrix (idem; Nagad collects Owletly's own invoices only, D-1120)
//	account stripe  Stripe account           holder lumetrix (Lumetrix, Australia; the international rail)
//
// A Bangladesh-registered collection agent, if one is ever needed to hold a wallet merchant account, is a record on the
// Bangladesh invoice's legal line (billing setting bd_collection_agent), never a holder (ADR-0028).
//
// Changed 2026-12-02: report rows' Holder was the account id (bkash | stripe); it is now the holder entity id, and
// the account is in Account. Changed 2026-12-22: the second holder was removed (D-1675, ADR-0028); billing migration
// 0076 relabelled the stored rows.
const (
	AccountBkash  PaymentProviderName = "bkash"
	AccountNagad                      = "nagad"
	AccountStripe PaymentProviderName = "stripe"

	HolderLumetrix = "lumetrix"
)

// Holders lists the holder entities in display order (one since D-1675).
var Holders = []string{HolderLumetrix}

// accountHolders maps each settlement account to its holder entity.
var accountHolders = map[string]string{AccountBkash: HolderLumetrix, AccountNagad: HolderLumetrix, AccountStripe: HolderLumetrix}

// HolderOfAccount returns the holder entity id of a settlement account ("" for an unknown account).
func HolderOfAccount(account string) string { return accountHolders[account] }

// RevenueQuery selects a reporting period. Invoiced figures follow the invoice issue date, collected figures the
// payment date, refunds the refund date (all in [From, To)); outstanding is measured at To.
type RevenueQuery struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// FromDate / ToDate ("YYYY-MM-DD", ToDate exclusive), when given, replace From / To with calendar days: those days
	// in EACH rail's time zone (its filing calendar: Asia/Dhaka for the Bangladesh rail, Australia for the international
	// one; billing's issuer_bd / issuer_intl settings), the zone its month rows are counted in, so every invoiced,
	// collected, refunded or voided figure falls in a month inside the period and a month report covers each rail's own
	// month (BUG-0548, added 2026-12-12; per rail since ADR-0028). An outstanding balance stays under its
	// invoice's month of issue, which can be earlier than the period (BUG-0992). From / To are then normalised to those
	// dates at 00:00 UTC (labels only).
	// Without them, the period is the instants [From, To) for every rail.
	FromDate string `json:"from_date,omitempty"`
	ToDate   string `json:"to_date,omitempty"`
	// ReportingCurrency of the converted total ("" = billing's reporting_currency setting, default USD).
	ReportingCurrency string `json:"reporting_currency,omitempty"`
	// Holder restricts the report to one holder entity (HolderLumetrix; "" = all).
	Holder string `json:"holder,omitempty"`
	// Account restricts the report to one settlement account (AccountBkash | AccountNagad | AccountStripe; "" = all).
	// Holder-level figures (MRR) then cover the account's rail (a Bangladeshi payer chooses the wallet at pay time).
	Account string `json:"account,omitempty"`
	// Currency restricts the report to one invoice currency ("" = all).
	Currency string `json:"currency,omitempty"`
}

// RevenueFigures are the money figures of one group, in the group's currency (minor units) — or, in
// RevenueReport.Total, in the reporting currency.
type RevenueFigures struct {
	// Invoiced: invoices issued in the period: total, net of tax, tax. An invoice voided in the month it was issued
	// is left out; one voided in a later month counts here and is reversed in the month it was voided (Voided), so a
	// closed month never changes (founders' P2-08: voids reverse in the month voided). A period ending inside a month
	// is reported as at its end: an invoice voided after it counts here, and its void is reversed in the period it
	// falls in (BUG-0548).
	InvoicedMinor    int64 `json:"invoiced_minor"`
	InvoicedNetMinor int64 `json:"invoiced_net_minor"`
	InvoicedTaxMinor int64 `json:"invoiced_tax_minor"`
	// Voided: invoices issued in an earlier month (or before a period starting inside their month) and voided in the
	// period (the reversal of what they added to an earlier Invoiced): total, net of tax, tax. Invoiced − Voided is the
	// period's net invoicing.
	VoidedMinor    int64 `json:"voided_minor" ts:"?"`
	VoidedNetMinor int64 `json:"voided_net_minor" ts:"?"`
	VoidedTaxMinor int64 `json:"voided_tax_minor" ts:"?"`
	// Collected: money received into the holder account for invoices paid in the period.
	CollectedMinor int64 `json:"collected_minor"`
	// VATWithheldMinor: VAT the customer withheld at source on invoices paid in the period (Bangladesh VDS). It is
	// paid VAT (settled by a Mushak-6.6 certificate), never a receivable; collected + withheld = paid invoice totals.
	VATWithheldMinor int64 `json:"vat_withheld_minor"`
	// TaxCollectedMinor: VAT / GST on invoices paid in the period (withheld VAT included): the issuer's liability.
	TaxCollectedMinor int64 `json:"tax_collected_minor"`
	// Refunded: credit notes (refunds) recorded in the period: total and the tax part.
	RefundedMinor    int64 `json:"refunded_minor"`
	RefundedTaxMinor int64 `json:"refunded_tax_minor"`
	// OutstandingMinor: still due from customers at the period end (open invoices; withheld VAT excluded).
	OutstandingMinor int64 `json:"outstanding_minor"`
	// NetRevenueMinor: revenue excluding tax = net of paid invoices − net of refunds.
	NetRevenueMinor int64 `json:"net_revenue_minor"`
	Invoices        int   `json:"invoices"`      // invoices issued
	PaidInvoices    int   `json:"paid_invoices"` // invoices paid
	Refunds         int   `json:"refunds"`       // credit notes
	Voids           int   `json:"voids" ts:"?"`  // reversals (invoices of earlier months voided in the period)
}

// RevenueRow is one group of a revenue report: a detail row (account × currency × plan × month), an account row
// (account × currency), a holder row (holder × currency) or a currency row (Holder and Account "").
type RevenueRow struct {
	Holder        string `json:"holder"`         // HolderLumetrix ("" on currency rows)
	HolderEntity  string `json:"holder_entity"`  // the holder's legal name (billing's issuer setting legal_name; internal, never on invoices)
	HolderCountry string `json:"holder_country"` // the holder's country (AU)
	// Account is the settlement account (AccountBkash | AccountNagad | AccountStripe) on detail and account rows,
	// "" on holder and currency rows. Added 2026-12-02.
	Account      string `json:"account,omitempty"`
	AccountLabel string `json:"account_label,omitempty"` // "Nagad merchant account"
	Currency     string `json:"currency"`
	Plan         string `json:"plan,omitempty"`  // rows only
	Month        string `json:"month,omitempty"` // rows only: YYYY-MM in the holder's time zone
	RevenueFigures
}

// RevenueTaxRow is the tax collected of one holder entity per regime and currency (never netted across regimes).
// Tax is the holder's liability whichever of its accounts collected the money, so it is never split by account.
type RevenueTaxRow struct {
	Holder            string `json:"holder" ts:"ReportHolder"` // HolderLumetrix
	Country           string `json:"country"`                  // the regime's country (the rail's)
	Regime            string `json:"regime"`                   // BD_VAT | AU_GST | UNCONFIGURED | LEGACY (invoices issued before tax)
	Currency          string `json:"currency"`
	TaxCollectedMinor int64  `json:"tax_collected_minor"`
	VATWithheldMinor  int64  `json:"vat_withheld_minor"`
	RefundedTaxMinor  int64  `json:"refunded_tax_minor"`
}

// MRRRow is the current monthly / annual recurring revenue of one holder entity and currency: paid-up and
// dunning subscriptions, yearly prices / 12; Net excludes VAT / GST (from each subscription's latest invoice).
// MRR is a holder-level figure only: a Bangladeshi payer chooses bKash or Nagad at every payment, so future
// revenue has no account yet.
type MRRRow struct {
	Holder        string `json:"holder" ts:"ReportHolder"` // HolderLumetrix
	HolderEntity  string `json:"holder_entity"`
	Currency      string `json:"currency"`
	Subscriptions int    `json:"subscriptions"`
	MRRMinor      int64  `json:"mrr_minor"`
	MRRNetMinor   int64  `json:"mrr_net_minor"`
	ARRMinor      int64  `json:"arr_minor"`
	ARRNetMinor   int64  `json:"arr_net_minor"`
}

// FXRateUsed is one rate a converted total used: 1 From = Rate To, as of a date, with its source.
type FXRateUsed struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Rate     string `json:"rate"` // decimal string
	AsOf     string `json:"as_of"`
	Source   string `json:"source"`
	Inverted bool   `json:"inverted"` // derived from the reverse pair (1 / rate)
}

// ReportingTotal is the report converted into one reporting currency: a MANAGEMENT VIEW (not statutory — currencies
// are mixed at operator-approved rates). Currencies without a rate are left out and listed in Missing (Complete false):
// currencies are never mixed silently.
type ReportingTotal struct {
	Currency string   `json:"currency"`
	Label    string   `json:"label"`
	Complete bool     `json:"complete"`
	Missing  []string `json:"missing_currencies"`
	RevenueFigures
	MRRMinor    int64        `json:"mrr_minor"`
	MRRNetMinor int64        `json:"mrr_net_minor"`
	ARRMinor    int64        `json:"arr_minor"`
	ARRNetMinor int64        `json:"arr_net_minor"`
	Rates       []FXRateUsed `json:"rates"`
	// ByHolder and ByAccount are the same converted figures per holder entity and per settlement account. Every
	// level is the sum of the account × currency conversions, so accounts add up to their holder and holders to
	// the total exactly (no rounding drift between levels). Added 2026-12-02.
	ByHolder  []ConvertedRow `json:"by_holder"`
	ByAccount []ConvertedRow `json:"by_account"`
}

// ConvertedRow is one holder or account in the reporting currency (management view). Complete is false when one
// of its currencies had no FX rate (that currency is left out and listed in Missing).
type ConvertedRow struct {
	Holder       string   `json:"holder"`
	HolderEntity string   `json:"holder_entity"`
	Account      string   `json:"account,omitempty"` // "" on holder rows
	AccountLabel string   `json:"account_label,omitempty"`
	Complete     bool     `json:"complete"`
	Missing      []string `json:"missing_currencies"`
	RevenueFigures
	// MRR / ARR on holder rows only (see MRRRow).
	MRRMinor    int64 `json:"mrr_minor"`
	MRRNetMinor int64 `json:"mrr_net_minor"`
	ARRMinor    int64 `json:"arr_minor"`
	ARRNetMinor int64 `json:"arr_net_minor"`
}

// RevenueReconciliation checks that the report's levels agree, figure by figure: detail rows → their account,
// accounts → their holder, holders → their currency, and the converted accounts → holders → total. Balanced is
// false (and Mismatches names each failed comparison) only on a defect: ops should report it, never "fix" a
// figure by hand.
type RevenueReconciliation struct {
	Balanced   bool     `json:"balanced"`
	Checked    int      `json:"checked"`
	Mismatches []string `json:"mismatches"`
}

// RevenueReport answers Billing.Revenue.
type RevenueReport struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// FromDate / ToDate echo a calendar-date period (RevenueQuery.FromDate / ToDate): each rail's figures cover those
	// days in its own time zone. Empty for an instant period. Added 2026-12-12 (BUG-0548).
	FromDate          string          `json:"from_date,omitempty"`
	ToDate            string          `json:"to_date,omitempty"`
	ReportingCurrency string          `json:"reporting_currency"`
	GeneratedAt       time.Time       `json:"generated_at"`
	ByAccount         []RevenueRow    `json:"by_account"`  // settlement account × currency (added 2026-12-02)
	ByHolder          []RevenueRow    `json:"by_holder"`   // holder entity × currency (the sum of its accounts)
	ByCurrency        []RevenueRow    `json:"by_currency"` // currency (Holder and Account "")
	Rows              []RevenueRow    `json:"rows"`        // account × currency × plan × month
	TaxByRegime       []RevenueTaxRow `json:"tax_by_regime"`
	MRR               []MRRRow        `json:"mrr"`
	Total             ReportingTotal  `json:"total"`
	// Reconciliation proves the levels add up (added 2026-12-02).
	Reconciliation RevenueReconciliation `json:"reconciliation"`
	Notes          []string              `json:"notes"`
	// Tokens: prepaid action tokens (ADR-0027 §9, added 2026-12-11): packs sold are deferred revenue until their tokens
	// are spent (usage revenue) or expire (breakage); unused paid tokens at the period end are a liability.
	Tokens TokenRevenue `json:"tokens"`
}

// TokenRevenue is the action-token part of a revenue report.
type TokenRevenue struct {
	Rows []TokenRevenueRow `json:"rows"` // holder × account × currency
	// Promotional: free start, ops grants and plan tokens granted in the period (no value, no revenue).
	Promotional []TokenPromotionRow `json:"promotional"`
	Notes       []string            `json:"notes"`
}

// TokenRevenueRow is one holder × settlement account × currency of the token figures (minor units, net of tax).
type TokenRevenueRow struct {
	Holder   string `json:"holder"`
	Account  string `json:"account"`
	Currency string `json:"currency"`
	// DeferredInMinor: packs paid in the period (net of tax) booked to deferred revenue (prepaid tokens).
	DeferredInMinor int64 `json:"deferred_in_minor"`
	// UsageRevenueMinor: deferred revenue recognised as tokens were spent in the period.
	UsageRevenueMinor int64 `json:"usage_revenue_minor"`
	// BreakageMinor: the remaining value of paid buckets that expired in the period.
	BreakageMinor int64 `json:"breakage_minor"`
	// RefundedMinor: deferred revenue reversed by pack refunds in the period (the tokens they bought back).
	RefundedMinor int64 `json:"refunded_minor"`
	// RevenueReversedMinor: revenue already recognised (usage or breakage) that pack refunds in the period returned: the
	// part of a refund beyond its tokens' unspent value. Net token revenue = usage + breakage − revenue reversed.
	RevenueReversedMinor int64 `json:"revenue_reversed_minor"`
	// LiabilityMinor: deferred revenue still held for unused paid tokens at the period end.
	LiabilityMinor int64 `json:"liability_minor"`
	TokensSold     int64 `json:"tokens_sold"`
	TokensUsed     int64 `json:"tokens_used"`
	TokensExpired  int64 `json:"tokens_expired"`
}

// TokenPromotionRow counts zero-value tokens granted in the period by source (free_start | grant | plan) and grant kind.
type TokenPromotionRow struct {
	Source    string `json:"source"`
	GrantKind string `json:"grant_kind,omitempty"`
	Buckets   int    `json:"buckets"`
	Tokens    int64  `json:"tokens"`
}

// TaxSummaryQuery selects a filing period (invoice issue date in [From, To); payments and credit notes by their
// own dates).
type TaxSummaryQuery struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// FromDate / ToDate: a calendar-date period in each rail's time zone, as RevenueQuery's (BUG-0548).
	FromDate string `json:"from_date,omitempty"`
	ToDate   string `json:"to_date,omitempty"`
	Holder   string `json:"holder,omitempty"`  // holder entity (HolderLumetrix; "" = all)
	Country  string `json:"country,omitempty"` // regime country ("" = all)
}

// TaxSummaryRow is the tax of one holder × regime × code × currency × month (the rail's time zone). The tax is the
// holder's (the issuer's) liability whichever of its accounts collected the money.
type TaxSummaryRow struct {
	Holder       string `json:"holder" ts:"ReportHolder"` // HolderLumetrix
	HolderEntity string `json:"holder_entity"`
	Country      string `json:"country"`
	Regime       string `json:"regime"`
	TaxName      string `json:"tax_name"`
	Code         string `json:"code"`
	RateBps      int    `json:"rate_bps"`
	Currency     string `json:"currency"`
	Period       string `json:"period"` // YYYY-MM
	// Invoice basis (tax invoices issued in the period; one voided later still counts here: BUG-0990).
	Invoices     int   `json:"invoices"`
	TaxableMinor int64 `json:"taxable_minor"` // value excluding tax
	TaxMinor     int64 `json:"tax_minor"`     // output tax
	// Payment basis (invoices paid in the period).
	TaxPaidMinor     int64 `json:"tax_paid_minor"`
	VATWithheldMinor int64 `json:"vat_withheld_minor"`
	// CertificatesPending: paid invoices whose withheld VAT still has no Mushak-6.6 recorded.
	CertificatesPending int `json:"certificates_pending"`
	// Credit notes recorded in the period (decreasing adjustments).
	CreditNotes        int   `json:"credit_notes"`
	CreditNoteTaxMinor int64 `json:"credit_note_tax_minor"`
	// Voids in the period of invoices counted in an earlier one (issued in an earlier month, or before the period
	// starts): decreasing adjustments, like the revenue report's voided figures (P2-08, D-1442; BUG-0990, 2026-12-18).
	// An invoice voided in its own month inside the period counts in neither.
	Voids              int   `json:"voids" ts:"?"`
	VoidedTaxableMinor int64 `json:"voided_taxable_minor" ts:"?"`
	VoidedTaxMinor     int64 `json:"voided_tax_minor" ts:"?"`
	// NetTaxMinor = TaxMinor − CreditNoteTaxMinor − VoidedTaxMinor (invoice basis).
	NetTaxMinor       int64 `json:"net_tax_minor"`
	VerifiedByAdviser bool  `json:"verified_by_adviser"`
}

// TaxSummary answers Billing.TaxSummary.
type TaxSummary struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// FromDate / ToDate echo a calendar-date period (each rail's own days; BUG-0548). Empty for an instant period.
	FromDate    string          `json:"from_date,omitempty"`
	ToDate      string          `json:"to_date,omitempty"`
	GeneratedAt time.Time       `json:"generated_at"`
	Rows        []TaxSummaryRow `json:"rows"`
	// LegacyInvoices: invoices issued before tax was computed (tax_status legacy) in the period: not in Rows.
	LegacyInvoices int      `json:"legacy_invoices"`
	Notes          []string `json:"notes"`
}
