package billing

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Settings are billing's settings. They are PLATFORM settings: billing always reads the GLOBAL layer
// (defaults ⊕ global, settings.Effective with uuid.Nil), never a tenant override — plans, prices, the team's
// payment credentials and the legal issuers are the same for every workspace. Everything an operator may tune
// lives here (ops console, settings tab of module billing); secrets are writeOnly and shown masked by ops.
type Settings struct {
	// Plans is the catalog. Prices are per billing currency (countrypack BillingCurrency: BDT, USD, AUD).
	Plans []Plan `json:"plans"`
	// FreePlan is where a workspace lands when a trial ends without a paid plan (trial_end_action
	// downgrade_to_free) or a cancellation takes effect. It must be free in every currency it lists.
	FreePlan string `json:"free_plan"`
	// TrialPlan is the plan a new workspace trials.
	TrialPlan string `json:"trial_plan"`
	// TrialDaysDefault is the trial length when the trial plan sets none.
	TrialDaysDefault int `json:"trial_days_default"`
	// TrialEndAction: downgrade_to_free (default) | require_payment (an invoice for the trial plan is issued and
	// dunning applies).
	TrialEndAction string `json:"trial_end_action"`
	// TrialReminderDays: owners are told this many days before the trial ends (0 = no reminder).
	TrialReminderDays int `json:"trial_reminder_days"`
	// DunningScheduleDays are the reminder days after an unpaid renewal invoice fell due (day 0 = due date).
	DunningScheduleDays []int `json:"dunning_schedule_days"`
	// GraceDays run after the last dunning reminder; when they end the workspace is suspended (flag
	// billing.suspend_on_nonpayment).
	GraceDays int `json:"grace_days"`
	// PaymentTermsDays: a renewal invoice falls due this many days after it is issued (0 = on issue).
	PaymentTermsDays int `json:"payment_terms_days"`
	// CheckoutInvoiceTTLDays: an unpaid plan-purchase (subscribe) invoice is voided after this many days. It
	// never triggers dunning: the workspace had not committed to the plan yet.
	CheckoutInvoiceTTLDays int `json:"checkout_invoice_ttl_days"`
	// InvoicePrefixes are the invoice number prefixes per rail ("OWL-BD-2026-000001"). Changing a prefix starts a
	// new gapless series for NEW invoices; issued numbers never change (D-736).
	InvoicePrefixes map[string]string `json:"invoice_prefixes"`
	// Issuer is the ONE legal seller and invoice issuer on every rail: Lumetrix (D-1675, ADR-0028). Its legal name is the
	// holder entity of the revenue and tax reports and, with its registered address, billing email and ABN, the seller
	// line of every new invoice's tax snapshot (issuerParty). Added 2026-12-22.
	Issuer IssuerSettings `json:"issuer"`
	// BDCollectionAgent is the optional Bangladesh-registered collection agent that holds a wallet merchant account on
	// Lumetrix's behalf (ADR-0028): a RECORD printed as one extra legal line on Bangladesh invoices when set, never a
	// holder, never in merchant-facing lists. Empty until counsel (CF-01) and a wallet contract need it. Added 2026-12-22.
	BDCollectionAgent CollectionAgent `json:"bd_collection_agent"`
	// IssuerBD / IssuerIntl are the per-RAIL invoice profiles (the names predate ADR-0028: the public issuer line, the
	// rail's country-locked tax regime, the registration printed, the filing time zone and fiscal year). Both rails are
	// issued by Issuer; a profile's deprecated entity field is derived from Issuer.LegalName (ADR-0021, ADR-0022).
	IssuerBD   Issuer `json:"issuer_bd"`
	IssuerIntl Issuer `json:"issuer_intl"`
	// PublicAPIBaseURL is owletly-core's public origin (pay links, provider return URLs, bKash callbacks).
	PublicAPIBaseURL string `json:"public_api_base_url"`
	// ConsoleBillingURL is the console's billing page (where payers land after paying).
	ConsoleBillingURL string `json:"console_billing_url"`
	// Credentials are the team's PLATFORM payment credentials (never a merchant's).
	Credentials Credentials `json:"credentials"`
	// Stripe is the team's Stripe account (Flow A international).
	Stripe StripeSettings `json:"stripe"`
	// Mode is test (provider sandboxes) or live. Live also needs the flag billing.live_mode (ADR-0021 gate).
	Mode string `json:"mode"`
	// Tax is VAT / GST on Owletly's own subscription invoices (country-locked; tax.go).
	Tax TaxSettings `json:"tax"`
	// Reporting configures the revenue report (revenue.go).
	Reporting ReportingSettings `json:"reporting"`
	// Bkash holds the bKash-specific collection rules from the Bangladesh research (bkash.go).
	Bkash BkashRules `json:"bkash"`
	// Nagad holds the Nagad-specific collection rules (nagad.go; the team's Nagad merchant account, a settlement account of
	// Lumetrix since D-1675; 2026-12-02).
	Nagad NagadRules `json:"nagad"`
	// BDCardContingencyCounselCleared records that counsel cleared the Bangladesh card contingency of Owletly's own
	// subscription (D-586: Bangladesh Bank card limits for a business paying a foreign SaaS, Lumetrix's possible
	// Bangladeshi tax exposure — legal §8 Q14, decision report P1-16). Without it the contingency is refused in live
	// mode (contingency.go). Set by an operator with a reason (the settings write is audited). Added 2026-12-03.
	BDCardContingencyCounselCleared bool `json:"bd_card_contingency_counsel_cleared"`
	// BDCardContingencyCurrency is the currency Bangladeshi workspaces are charged in on the card rail (USD, the
	// research's recommendation, kb/architecture/integrations/stripe-bd-cardholders.md §3; or BDT). Added 2026-12-03.
	BDCardContingencyCurrency string `json:"bd_card_contingency_currency"`
	// Catalog is per-module billing: the module catalogue, bundles and pilot terms (catalog.go; P2a, 2026-12-07).
	Catalog CatalogSettings `json:"catalog"`
	// Refunds: money Owletly gives back (duplicate payments, captures on closed invoices; refunds.go, P2-09).
	Refunds RefundSettings `json:"refunds"`
	// FX: month-end rates fetched from the Reserve Bank of Australia and Bangladesh Bank for a person to approve
	// (fxfetch.go, P2-08).
	FX FXSettings `json:"fx"`
	// Withholding: customers who withhold VAT at source (withholding.go, P2-07): review, certificate deadline, chaser.
	Withholding WithholdingSettings `json:"withholding"`
	// Usage: the warn-first limits (usage.go, P2-14): when the owner is told a limit is near; never enforced yet.
	Usage UsageSettings `json:"usage"`
	// Pricing: the v2 catalogue of action tokens (pricing.go, ADR-0027): products and tiers, metered actions, packs and
	// bundles; default kb/product/pricing-v2.json.
	Pricing PricingSettings `json:"pricing"`
	// Tokens: how the meter runs (tokens.go): mode, low-balance notices, the kill list, the fail-open cap.
	Tokens TokenSettings `json:"tokens"`
}

// ReportingSettings configure the revenue report.
type ReportingSettings struct {
	// Currency of the converted revenue total (default USD); rates come from the FX table (billing.set_fx_rate).
	Currency string `json:"currency"`
}

// Plan is one catalog entry.
type Plan struct {
	Code         string               `json:"code"`
	Name         string               `json:"name"`
	NameBN       string               `json:"name_bn,omitempty"`
	Description  string               `json:"description,omitempty"`
	Prices       map[string]PlanPrice `json:"prices"`
	TrialDays    int                  `json:"trial_days"`
	Entitlements PlanEntitlements     `json:"entitlements"`
	// Placeholder marks prices that are not final (international placeholders until pricing is validated).
	Placeholder bool `json:"placeholder,omitempty"`
	// AdminOnly plans are assigned by an operator (billing.set_plan, a tester workspace) and never offered to a
	// workspace: hidden from GET /v1/billing/plans unless current, refused by checkout and change-plan. The free
	// "alpha" plan of the internal alpha is one (founders' A-27, 2026-12-07). Added 2026-12-07.
	AdminOnly bool `json:"admin_only,omitempty"`
	// Modular marks the per-module plan ("modules"): its price and modules come from the subscription's items and the
	// catalogue (catalog.go), not from Prices and Entitlements (its prices are 0 and only say which currencies sell
	// it). Added 2026-12-07 (P2a).
	Modular bool `json:"modular,omitempty"`
	// Legacy marks the plan ladder replaced by per-module billing (ADR-0026 §5): kept for the workspaces on it, sold only
	// while catalog.offer_legacy_plans is on, never shown on the configurator. Added 2026-12-07.
	Legacy bool `json:"legacy,omitempty"`
}

// PlanPrice is a plan's price in one currency.
type PlanPrice struct {
	AmountMinor int64  `json:"amount_minor"`
	Interval    string `json:"interval"` // month | year
	Placeholder bool   `json:"placeholder,omitempty"`
}

// PlanEntitlements are what a plan allows.
type PlanEntitlements struct {
	Modules []string `json:"modules"`
	// Limits: seats, orders_per_month, ai_conversations, shield_checks (absent = unlimited).
	Limits map[string]int64 `json:"limits"`
}

// IssuerSettings is the one legal seller and invoice issuer, Lumetrix (setting issuer; D-1675, ADR-0028): internal legal
// data for the reports' holder entity and the invoice snapshot's seller line. Nothing here is a secret; nothing here is a
// real value in code (operators enter it in ops).
type IssuerSettings struct {
	// LegalName is the registered company name: the reports' holder entity and the invoice snapshot's seller legal_name
	// ("" = the reports fall back to the international profile's entity or public name; the snapshot omits it).
	LegalName string `json:"legal_name"`
	// ABN is the Australian Business Number printed on invoices (11 digits, spaces allowed; "" = the rail profile's
	// registration_id, the pre-ADR-0028 field).
	ABN string `json:"abn"`
	// AddressLines is the registered address, one line each: the seller's address on the invoice snapshot when set
	// (else the rail profile's address).
	AddressLines []string `json:"address_lines"`
	// Email is the billing contact printed on invoices ("" = none).
	Email string `json:"email"`
}

// CollectionAgent is the optional Bangladesh collection agent (setting bd_collection_agent; ADR-0028): set when a
// Bangladesh-registered entity holds a bKash or Nagad merchant account on Lumetrix's behalf. Empty LegalName = none.
type CollectionAgent struct {
	LegalName string `json:"legal_name"`
	// BIN is the agent's Business Identification Number (NBR; 9 or 13 digits).
	BIN     string `json:"bin"`
	Address string `json:"address"`
}

// set reports whether an agent is recorded.
func (a CollectionAgent) set() bool { return strings.TrimSpace(a.LegalName) != "" }

// Issuer is a rail's invoice profile (settings issuer_bd / issuer_intl): the public issuer line, the rail's tax regime
// country, the registration printed, the filing time zone and fiscal year. Every rail is issued by Lumetrix (Settings.
// Issuer, ADR-0028); the type keeps its pre-ADR-0028 name because invoices store it as their legal_issuer snapshot.
type Issuer struct {
	// Name is the PUBLIC issuer printed on invoices and shown to workspaces: "Lumetrix · Owletly team" on every rail
	// (founders' B-01 and NEW-4, 2026-12-07: Owletly is Lumetrix's trading name; no other entity name in public).
	Name string `json:"name"`
	// Entity is INTERNAL and DEPRECATED (ADR-0028): the legal entity behind the trading name. Since D-1675 it is always
	// Lumetrix's legal name (Settings.Issuer.LegalName), filled in by Settings.issuer; stored invoice snapshots keep the
	// value they were issued with (0076 rewrote patiHash to Lumetrix). Never printed on an invoice or shown to a workspace.
	Entity  string `json:"entity,omitempty"`
	Address string `json:"address"`
	// TaxID is the pre-0.2 name of RegistrationID (read when RegistrationID is empty).
	TaxID string `json:"tax_id"`
	// Country is the entity's ISO country: it selects the tax regime of the rail's invoices (country lock: the
	// bKash issuer is always BD).
	Country string `json:"country"`
	// RegistrationID is the entity's tax registration number printed on its invoices: BIN (BD), ABN (AU).
	RegistrationID string `json:"registration_id"`
	// TaxRegistered: the entity is registered for VAT / GST, so it charges tax and issues tax invoices. When
	// false no tax is charged and invoices are plain "Invoice" documents (an unregistered business must not
	// charge GST / issue Mushak-6.3).
	TaxRegistered bool `json:"tax_registered"`
	// AccountLabel names the settlement account ("bKash merchant account", "Stripe account").
	AccountLabel string `json:"account_label"`
	Timezone     string `json:"timezone"` // invoice dates and number years
	// FiscalYearStartMonth: invoice numbers restart every fiscal year starting this month (BD Mushak-6.3:
	// July); 1 = calendar year.
	FiscalYearStartMonth int `json:"fiscal_year_start_month"`
}

// MarshalJSON writes the issuer as workspaces may read it: without Entity (review 2026-12-11, B-01). An Issuer is
// served to merchants as the subscription's issuer and every invoice's legal_issuer (console, pay pages, the API),
// and the subscription once carried the internal entity. The settings are only read into this type (never written from
// it); the invoice snapshot keeps the entity through issuerRecord; the operators' reports take it from the settings.
func (is Issuer) MarshalJSON() ([]byte, error) {
	pub := issuerRecord(is)
	pub.Entity = ""
	return json.Marshal(pub)
}

// issuerRecord is an Issuer with every field, Entity included: the invoice's stored snapshot (billing.invoices.
// legal_issuer), never served.
type issuerRecord Issuer

// registrationID returns the registration number (falling back to the pre-0.2 tax_id).
func (is Issuer) registrationID() string {
	return orStr(strings.TrimSpace(is.RegistrationID), strings.TrimSpace(is.TaxID))
}

// numberYear is the year an invoice number issued at t carries: the calendar year, or the year the fiscal year
// containing t started (FiscalYearStartMonth > 1), in the issuer's time zone.
func (is Issuer) numberYear(t time.Time) int {
	lt := t.In(is.location())
	m := is.FiscalYearStartMonth
	if m <= 1 || m > 12 {
		return lt.Year()
	}
	if int(lt.Month()) < m {
		return lt.Year() - 1
	}
	return lt.Year()
}

// Credentials are the platform payment credentials per provider.
type Credentials struct {
	Bkash BkashCredentials `json:"bkash"`
	// Nagad is the team's Nagad merchant account (a settlement account of Lumetrix, D-1675; founders, 2026-12-02). Added 2026-12-02.
	Nagad NagadCredentials `json:"nagad"`
}

// NagadCredentials are the team's Nagad merchant account (check-out API v-0.2.0). Every value is write-only and
// masked; base_url is an endpoint override (operator-only, like every billing setting).
type NagadCredentials struct {
	MerchantID         string `json:"merchant_id"`
	MerchantNumber     string `json:"merchant_number"`
	MerchantPrivateKey string `json:"merchant_private_key"`
	PGPublicKey        string `json:"pg_public_key"`
	BaseURL            string `json:"base_url"`
}

// BkashCredentials are the team's bKash merchant account (tokenized checkout).
type BkashCredentials struct {
	AppKey    string `json:"app_key"`
	AppSecret string `json:"app_secret"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	BaseURL   string `json:"base_url"`
	// No api_version (BUG-0501 review): billing speaks bKash v1.2.0-beta only. Billing does not record which API each of
	// its bKash payments was made on, so a switch would query, execute and refund earlier payments through the other
	// API; and billing only sells, so v2's holds and void are of no use to it. Moving billing to v2 needs that record
	// first (payments records it per attempt: provider_api).
}

// StripeSettings is the team's Stripe account (Flow A).
type StripeSettings struct {
	SecretKey     string `json:"secret_key"`
	WebhookSecret string `json:"webhook_secret"` // the /hooks/billing/stripe endpoint's own secret(s), comma-separated
	APIVersion    string `json:"api_version"`
	BaseURL       string `json:"base_url"`
}

// Trial end actions.
const (
	TrialEndDowngrade      = "downgrade_to_free"
	TrialEndRequirePayment = "require_payment"
)

// Settings modes.
const (
	ModeTest = "test"
	ModeLive = "live"
)

// Limit keys.
const (
	LimitSeats           = "seats"
	LimitOrdersPerMonth  = "orders_per_month"
	LimitAIConversations = "ai_conversations"
	LimitShieldChecks    = "shield_checks"
	LimitLocations       = "locations"
	LimitPOSOutlets      = "pos_outlets" // counted by pos (contracts.POSDays); the tiers' pos_outlets_included plus outlets bought
)

var (
	planCodeRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,30}$`)
	currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)
	prefixRe   = regexp.MustCompile(`^[A-Z][A-Z0-9-]{1,19}$`)
	abnRe      = regexp.MustCompile(`^[0-9]{11}$`)            // Australian Business Number (spaces removed)
	binRe      = regexp.MustCompile(`^([0-9]{9}|[0-9]{13})$`) // NBR Business Identification Number
)

// plan returns the plan with code.
func (s Settings) plan(code string) (Plan, bool) {
	for _, p := range s.Plans {
		if p.Code == code {
			return p, true
		}
	}
	return Plan{}, false
}

// price returns a plan's price in currency (false when the plan is not sold in it).
func (p Plan) price(currency string) (PlanPrice, bool) {
	pr, ok := p.Prices[strings.ToUpper(currency)]
	if ok && pr.Interval == "" {
		pr.Interval = IntervalMonth
	}
	return pr, ok
}

// trialDays is the plan's trial length (falling back to the default).
func (s Settings) trialDays(p Plan) int {
	if p.TrialDays > 0 {
		return p.TrialDays
	}
	return s.TrialDaysDefault
}

// issuer returns the invoice profile of a rail with the one issuer's legal name as its entity (ADR-0028).
func (s Settings) issuer(rail string) Issuer {
	is := s.IssuerIntl
	if rail == countrypack.RailBkash {
		is = s.IssuerBD
	}
	is.Entity = s.holderEntity()
	return is
}

// holderEntity is the legal name of the one holder, Lumetrix: the issuer setting's legal_name, else the international
// profile's entity or public name (a layer saved before ADR-0028).
func (s Settings) holderEntity() string {
	return orStr(strings.TrimSpace(s.Issuer.LegalName), orStr(strings.TrimSpace(s.IssuerIntl.Entity), strings.TrimSpace(s.IssuerIntl.Name)))
}

// abn is the issuer's ABN with its spaces removed ("" when unset).
func (s Settings) abn() string { return strings.ReplaceAll(strings.TrimSpace(s.Issuer.ABN), " ", "") }

// issuerAddress is the issuer's registered address as one line (address_lines joined, blank lines dropped; "" when unset).
func (s Settings) issuerAddress() string {
	var lines []string
	for _, l := range s.Issuer.AddressLines {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, ", ")
}

// holderCountry is the one holder's country: Lumetrix is an Australian company (its registration is an ABN).
const holderCountry = "AU"

// prefix returns the invoice number prefix of a rail.
func (s Settings) prefix(rail string) string {
	if p := s.InvoicePrefixes[rail]; p != "" {
		return p
	}
	if rail == countrypack.RailBkash {
		return "OWL-BD"
	}
	return "OWL-INT"
}

// lastDunningDay is the last reminder day (0 when there is no schedule).
func (s Settings) lastDunningDay() int {
	last := 0
	for _, d := range s.DunningScheduleDays {
		last = max(last, d)
	}
	return last
}

// suspendAfter is how long after the due date an unpaid workspace is suspended: the last reminder plus the
// grace period.
func (s Settings) suspendAfter() time.Duration {
	return time.Duration(s.lastDunningDay()+s.GraceDays) * 24 * time.Hour
}

// graceAfter is when (after the due date) past_due becomes grace: the last reminder.
func (s Settings) graceAfter() time.Duration {
	return time.Duration(s.lastDunningDay()) * 24 * time.Hour
}

// credentials builds the payment credential map for a provider name from the PLATFORM settings. live says
// whether flag billing.live_mode is on; live credentials are only unlocked when it is and mode is live.
func (s Settings) credentials(name string, live bool) map[string]string {
	c := map[string]string{}
	set := func(k, v string) {
		if v = strings.TrimSpace(v); v != "" {
			c[k] = v
		}
	}
	unlocked := live && s.Mode == ModeLive
	switch name {
	case payment.NameBkash:
		b := s.Credentials.Bkash
		set(payment.CredAppKey, b.AppKey)
		set(payment.CredAppSecret, b.AppSecret)
		set(payment.CredUsername, b.Username)
		set(payment.CredPassword, b.Password)
		set(payment.CredBaseURL, b.BaseURL)
		mode := ModeTest
		if unlocked {
			mode = ModeLive
		}
		set(payment.CredMode, mode)
	case payment.NameNagad:
		n := s.Credentials.Nagad
		set(payment.CredMerchantID, n.MerchantID)
		set(payment.CredMerchantNumber, n.MerchantNumber)
		set(payment.CredMerchantPrivateKey, n.MerchantPrivateKey)
		set(payment.CredPGPublicKey, n.PGPublicKey)
		set(payment.CredBaseURL, n.BaseURL)
		mode := ModeTest
		if unlocked {
			mode = ModeLive
		}
		set(payment.CredMode, mode)
	case payment.NameStripe:
		set(payment.CredSecretKey, s.Stripe.SecretKey)
		set(payment.CredWebhookSecret, s.Stripe.WebhookSecret)
		set(payment.CredAPIVersion, s.Stripe.APIVersion)
		set(payment.CredBaseURL, s.Stripe.BaseURL)
	}
	if unlocked {
		c[payment.CredLiveEnabled] = "true"
	}
	return c
}

// validate checks what JSON Schema cannot express. The settings store validates the schema on every write;
// these rules are checked on every read (an invalid catalog stops billing with 503 billing_settings_invalid
// rather than charging a wrong price).
func (s Settings) validate() error {
	var fes []apperr.FieldError
	bad := func(field, msg string, args ...any) {
		fes = append(fes, apperr.Field(field, "invalid", fmt.Sprintf(msg, args...)))
	}
	seen := map[string]bool{}
	for i, p := range s.Plans {
		f := fmt.Sprintf("plans[%d]", i)
		if !planCodeRe.MatchString(p.Code) {
			bad(f+".code", "plan code %q must match %s", p.Code, planCodeRe)
		}
		if seen[p.Code] {
			bad(f+".code", "duplicate plan code %q", p.Code)
		}
		seen[p.Code] = true
		if len(p.Prices) == 0 {
			bad(f+".prices", "plan %q has no price", p.Code)
		}
		for cur, pr := range p.Prices {
			if !currencyRe.MatchString(cur) {
				bad(f+".prices", "currency %q must be ISO 4217", cur)
			}
			if pr.AmountMinor < 0 {
				bad(f+".prices."+cur, "amount must be ≥ 0")
			}
			if pr.Interval != "" && pr.Interval != IntervalMonth && pr.Interval != IntervalYear {
				bad(f+".prices."+cur, "interval must be month or year")
			}
		}
		if p.TrialDays < 0 || p.TrialDays > 365 {
			bad(f+".trial_days", "0..365")
		}
	}
	if fp, ok := s.plan(s.FreePlan); !ok {
		bad("free_plan", "free_plan %q is not in plans", s.FreePlan)
	} else {
		for cur, pr := range fp.Prices {
			if pr.AmountMinor != 0 {
				bad("free_plan", "free_plan %q costs %d in %s; it must be free", s.FreePlan, pr.AmountMinor, cur)
			}
		}
	}
	if _, ok := s.plan(s.TrialPlan); !ok {
		bad("trial_plan", "trial_plan %q is not in plans", s.TrialPlan)
	}
	if s.TrialEndAction != TrialEndDowngrade && s.TrialEndAction != TrialEndRequirePayment {
		bad("trial_end_action", "downgrade_to_free | require_payment")
	}
	if len(s.DunningScheduleDays) == 0 {
		bad("dunning_schedule_days", "at least one reminder day is required")
	}
	if !sort.IntsAreSorted(s.DunningScheduleDays) {
		bad("dunning_schedule_days", "days must be ascending")
	}
	for i := 1; i < len(s.DunningScheduleDays); i++ {
		if s.DunningScheduleDays[i] == s.DunningScheduleDays[i-1] {
			bad("dunning_schedule_days", "days must be unique")
		}
	}
	for rail, p := range s.InvoicePrefixes {
		if !prefixRe.MatchString(p) {
			bad("invoice_prefixes."+rail, "prefix %q must match %s", p, prefixRe)
		}
	}
	if a, b := s.prefix(countrypack.RailBkash), s.prefix(countrypack.RailStripe); a == b {
		bad("invoice_prefixes", "each rail needs its own prefix (its own gapless sequence)")
	}
	if a := s.abn(); a != "" && !abnRe.MatchString(a) {
		bad("issuer.abn", "an ABN is 11 digits")
	}
	if len(s.Issuer.AddressLines) > 6 {
		bad("issuer.address_lines", "at most 6 lines")
	}
	if e := strings.TrimSpace(s.Issuer.Email); e != "" && !strings.Contains(e, "@") {
		bad("issuer.email", "an email address")
	}
	if b := strings.TrimSpace(s.BDCollectionAgent.BIN); b != "" && !binRe.MatchString(b) {
		bad("bd_collection_agent.bin", "a BIN is 9 or 13 digits")
	}
	if b := strings.TrimSpace(s.BDCollectionAgent.BIN); b != "" && !s.BDCollectionAgent.set() {
		bad("bd_collection_agent.legal_name", "the agent's legal name is required with its BIN")
	}
	for name, is := range map[string]Issuer{"issuer_bd": s.IssuerBD, "issuer_intl": s.IssuerIntl} {
		if strings.TrimSpace(is.Name) == "" {
			bad(name+".name", "the legal issuer name is required")
		}
		if !countrypack.Valid(is.Country) {
			bad(name+".country", "the issuer's ISO country is required (it selects the tax regime)")
		}
		if is.Timezone != "" {
			if _, err := time.LoadLocation(is.Timezone); err != nil {
				bad(name+".timezone", "unknown time zone %q", is.Timezone)
			}
		}
	}
	// country lock: the bKash rail is Bangladesh's (BD workspaces only), so its issuer is Bangladeshi; the
	// international rail never bills Bangladesh (kb/legal/tax-per-market.md §2, R22).
	if c := strings.ToUpper(s.IssuerBD.Country); c != "" && c != countrypack.CodeBD {
		bad("issuer_bd.country", "the bKash rail's issuer must be in BD (country lock)")
	}
	if strings.EqualFold(s.IssuerIntl.Country, countrypack.CodeBD) {
		bad("issuer_intl.country", "the international rail's issuer cannot be in BD (country lock)")
	}
	fes = append(fes, s.Tax.validate()...)
	fes = append(fes, s.Catalog.validate(s.Plans)...)
	fes = append(fes, s.FX.validate()...)
	if c := s.Reporting.Currency; c != "" && !currencyRe.MatchString(c) {
		bad("reporting.currency", "ISO 4217 code")
	}
	if len(fes) > 0 {
		return apperr.Unavailable("billing_settings_invalid", "billing settings are invalid; fix them in ops").
			WithMeta("fields", fes)
	}
	return nil
}

// pricingErr validates the v2 catalogue (setting pricing) against the v1 modules it names. It is checked where tokens,
// packs and tiers are used, never by the v1 paths: a v2 mistake (or a v1 module an operator removed) stops the token
// features with 503 billing_settings_invalid but never a renewal.
func (s Settings) pricingErr() error {
	var modules []string
	for _, m := range s.Catalog.Modules {
		modules = append(modules, m.Code)
	}
	if fes, _ := s.Pricing.validate(modules); len(fes) > 0 {
		return apperr.Unavailable("billing_settings_invalid", "the action-token catalogue (setting pricing) is invalid; fix it in ops").
			WithMeta("fields", fes)
	}
	return nil
}

// location is the issuer's time zone (invoice number years, dates).
func (is Issuer) location() *time.Location {
	if is.Timezone != "" {
		if loc, err := time.LoadLocation(is.Timezone); err == nil {
			return loc
		}
	}
	return time.UTC
}

// settings reads and validates the GLOBAL billing settings.
func (s *service) settings(ctx context.Context) (Settings, error) {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, uuid.Nil, ModuleID, &cfg); err != nil {
		return Settings{}, err
	}
	if err := cfg.validate(); err != nil {
		return Settings{}, err
	}
	cfg.PublicAPIBaseURL, cfg.ConsoleBillingURL = s.publicURLs(cfg.PublicAPIBaseURL, cfg.ConsoleBillingURL)
	return cfg, nil
}

// publicURLs resolves public_api_base_url and console_billing_url: an operator's value wins; unset, they come from the
// deployment (BUG-0464: the localhost defaults put the pay links, provider return URLs and bKash callbacks of a
// production deployment on a dev port). Pay and return links use owletly-core's public API origin (config APIBaseURL:
// OWLETLY_PUBLIC_API_URL, else OWLETLY_PUBLIC_BASE_URL in prod, localhost:<port> in dev and test); payers land on the
// console's billing page (config ConsoleBaseURL).
func (s *service) publicURLs(apiBase, consoleBilling string) (string, string) {
	apiBase = strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if apiBase == "" {
		apiBase = strings.TrimRight(s.d.Config.APIBaseURL(), "/")
	}
	if consoleBilling = strings.TrimSpace(consoleBilling); consoleBilling == "" {
		consoleBilling = s.d.Config.ConsoleBaseURL() + "/billing"
	}
	return apiBase, consoleBilling
}

// unreachableURLs names the resolved URLs that point at this machine on a production deployment (config
// UnreachableURL): an operator's value left from development, which would put pay links, provider returns and bKash
// callbacks on a dev port (BUG-0464). Health reports them.
func (s *service) unreachableURLs(cfg Settings) []string {
	out := []string{}
	for _, u := range [][2]string{{"public_api_base_url", cfg.PublicAPIBaseURL}, {"console_billing_url", cfg.ConsoleBillingURL}} {
		if s.d.Config.UnreachableURL(u[1]) {
			out = append(out, u[0])
		}
	}
	return out
}

// --- schema and defaults ------------------------------------------------------------------------------------

func secretString(desc string) map[string]any {
	return map[string]any{"type": "string", "maxLength": 4096, "writeOnly": true, "format": "password", "description": desc}
}

func intRange(minimum, maximum int, desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": minimum, "maximum": maximum, "description": desc}
}

func issuerSchema(desc string, countries []any) map[string]any {
	country := map[string]any{"type": "string", "pattern": "^[A-Z]{2}$",
		"description": "ISO country of the legal entity: selects the tax regime of this rail's invoices (country lock)."}
	if len(countries) > 0 {
		country["enum"] = countries
	}
	return map[string]any{"type": "object", "additionalProperties": false, "required": []any{"name"}, "description": desc,
		"properties": map[string]any{
			"name":                    map[string]any{"type": "string", "minLength": 1, "maxLength": 200, "description": "Public issuer shown on the tax invoice and to workspaces (Lumetrix · Owletly team)."},
			"entity":                  map[string]any{"type": "string", "maxLength": 200, "description": "Deprecated (ADR-0028): the legal entity is the one issuer's legal_name (setting issuer). Kept for layers saved before 2026-12-22; ignored."},
			"address":                 map[string]any{"type": "string", "maxLength": 500},
			"tax_id":                  map[string]any{"type": "string", "maxLength": 60, "description": "Deprecated: use registration_id."},
			"country":                 country,
			"registration_id":         map[string]any{"type": "string", "maxLength": 60, "description": "Tax registration number printed on the invoices: BIN (Bangladesh), ABN (Australia). Verify with the adviser."},
			"tax_registered":          map[string]any{"type": "boolean", "description": "Registered for VAT / GST: tax is charged and tax invoices issued. Off: no tax, plain invoices. Confirm the registration with the adviser."},
			"account_label":           map[string]any{"type": "string", "maxLength": 80, "description": "Name of the rail's default settlement account (revenue report)."},
			"timezone":                map[string]any{"type": "string", "maxLength": 64, "description": "IANA time zone for invoice dates and number years."},
			"fiscal_year_start_month": intRange(1, 12, "Invoice numbers restart each fiscal year starting this month (Mushak-6.3: July = 7); 1 = calendar year."),
		}}
}

var priceSchema = map[string]any{"type": "object", "additionalProperties": false, "required": []any{"amount_minor"},
	"properties": map[string]any{
		"amount_minor": map[string]any{"type": "integer", "minimum": 0, "maximum": 100_000_000_000, "description": "Price per interval in minor units (paisa, cents)."},
		"interval":     map[string]any{"type": "string", "enum": []any{IntervalMonth, IntervalYear}},
		"placeholder":  map[string]any{"type": "boolean", "description": "Not a final price (shown as such)."},
	}}

var planSchema = map[string]any{"type": "object", "additionalProperties": false,
	"required": []any{"code", "name", "prices", "entitlements"},
	"properties": map[string]any{
		"code":        map[string]any{"type": "string", "pattern": planCodeRe.String()},
		"name":        map[string]any{"type": "string", "minLength": 1, "maxLength": 80},
		"name_bn":     map[string]any{"type": "string", "maxLength": 80},
		"description": map[string]any{"type": "string", "maxLength": 500},
		"prices": map[string]any{"type": "object", "minProperties": 1, "propertyNames": map[string]any{"pattern": "^[A-Z]{3}$"},
			"additionalProperties": priceSchema, "description": "Price per billing currency (BDT, USD, AUD, ...)."},
		"trial_days":  intRange(0, 365, "Trial length for this plan (0 = trial_days_default)."),
		"placeholder": map[string]any{"type": "boolean"},
		"admin_only": map[string]any{"type": "boolean",
			"description": "Assigned by an operator only (billing.set_plan); never offered to workspaces. The internal alpha's free plan."},
		"modular": map[string]any{"type": "boolean",
			"description": "The per-module plan: price and modules come from the workspace's modules and the catalogue (exactly one plan)."},
		"legacy": map[string]any{"type": "boolean",
			"description": "Part of the plan ladder replaced by per-module billing: kept for workspaces on it, sold only while catalog.offer_legacy_plans is on."},
		"entitlements": map[string]any{"type": "object", "additionalProperties": false, "required": []any{"modules"},
			"properties": map[string]any{
				"modules": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 64,
					"items": map[string]any{"type": "string", "pattern": "^[a-z][a-z0-9]{1,30}$"}},
				"limits": map[string]any{"type": "object", "propertyNames": map[string]any{"pattern": "^[a-z][a-z0-9_]{1,40}$"},
					"additionalProperties": map[string]any{"type": "integer", "minimum": 0}},
			}},
	}}

var settingsSchema = map[string]any{
	"type": "object", "additionalProperties": false,
	"properties": map[string]any{
		"plans": map[string]any{"type": "array", "minItems": 1, "maxItems": 50, "items": planSchema,
			"description": "The plan catalog (prices per billing currency, trial, modules and limits)."},
		"free_plan":          map[string]any{"type": "string", "pattern": planCodeRe.String(), "description": "Plan after a trial without purchase or a cancellation (must be free)."},
		"trial_plan":         map[string]any{"type": "string", "pattern": planCodeRe.String(), "description": "Plan a new workspace trials."},
		"trial_days_default": intRange(0, 365, "Trial length when the plan sets none."),
		"trial_end_action": map[string]any{"type": "string", "enum": []any{TrialEndDowngrade, TrialEndRequirePayment},
			"description": "When a trial ends without a purchase: move to the free plan, or invoice the trial plan (dunning applies)."},
		"trial_reminder_days": intRange(0, 30, "Tell owners this many days before the trial ends (0 = never)."),
		"dunning_schedule_days": map[string]any{"type": "array", "minItems": 1, "maxItems": 10, "uniqueItems": true,
			"items": map[string]any{"type": "integer", "minimum": 0, "maximum": 60}, "description": "Reminder days after an unpaid renewal invoice fell due (ascending)."},
		"grace_days":                intRange(0, 60, "Days after the last reminder before the workspace is suspended (flag billing.suspend_on_nonpayment)."),
		"payment_terms_days":        intRange(0, 30, "A renewal invoice falls due this many days after it is issued."),
		"checkout_invoice_ttl_days": intRange(1, 60, "An unpaid plan-purchase invoice is voided after this many days (no dunning)."),
		"invoice_prefixes": map[string]any{"type": "object", "additionalProperties": false,
			"properties": map[string]any{
				countrypack.RailBkash:  map[string]any{"type": "string", "pattern": prefixRe.String()},
				countrypack.RailStripe: map[string]any{"type": "string", "pattern": prefixRe.String()},
			}, "description": "Invoice number prefix per rail; each rail has its own gapless yearly sequence."},
		"issuer": map[string]any{"type": "object", "additionalProperties": false,
			"description": "The one legal seller and invoice issuer on every rail: Lumetrix (D-1675, ADR-0028). Internal legal data: the reports' holder entity and the invoice snapshot's seller line; never a merchant-facing field.",
			"properties": map[string]any{
				"legal_name":    map[string]any{"type": "string", "maxLength": 200, "description": "Registered company name (Lumetrix's): the reports' holder entity and the seller's legal_name on new invoices. Empty = the international profile's name."},
				"abn":           map[string]any{"type": "string", "maxLength": 20, "pattern": "^[0-9 ]*$", "description": "Australian Business Number printed on invoices (11 digits). Empty = the rail profile's registration_id."},
				"address_lines": map[string]any{"type": "array", "maxItems": 6, "items": map[string]any{"type": "string", "maxLength": 200}, "description": "Registered address, one line each: the seller's address on new invoices (empty = the rail profile's address)."},
				"email":         map[string]any{"type": "string", "maxLength": 200, "description": "Billing contact printed as the seller's email on new invoices."},
			}},
		"bd_collection_agent": map[string]any{"type": "object", "additionalProperties": false,
			"description": "Optional: the Bangladesh-registered collection agent holding a bKash or Nagad merchant account on Lumetrix's behalf (ADR-0028). Printed as one legal line on Bangladesh invoices when set; never a holder, never shown to merchants elsewhere. Leave empty until counsel (CF-01) and a wallet contract require it.",
			"properties": map[string]any{
				"legal_name": map[string]any{"type": "string", "maxLength": 200, "description": "The agent's registered name. Empty = no agent."},
				"bin":        map[string]any{"type": "string", "maxLength": 13, "pattern": "^[0-9]*$", "description": "The agent's Business Identification Number (NBR; 9 or 13 digits)."},
				"address":    map[string]any{"type": "string", "maxLength": 500},
			}},
		"issuer_bd":           issuerSchema("Invoice profile of the Bangladesh rail (bKash and Nagad): public issuer line, BD tax regime, filing time zone and fiscal year. Issued by Lumetrix (setting issuer).", []any{"BD"}),
		"issuer_intl":         issuerSchema("Invoice profile of the international rail (Stripe): public issuer line, the regime of Lumetrix's country, filing time zone. Issued by Lumetrix (setting issuer).", nil),
		"public_api_base_url": map[string]any{"type": "string", "pattern": "^(|https?://[^\\s?#]+)$", "maxLength": 300, "description": "Public origin of owletly-core (pay links, provider return URLs, bKash callbacks). Empty = the deployment's public API origin (OWLETLY_PUBLIC_API_URL, else OWLETLY_PUBLIC_BASE_URL; localhost in development). Operator only."},
		"console_billing_url": map[string]any{"type": "string", "pattern": "^(|https?://[^\\s?#]+)$", "maxLength": 300, "description": "Console billing page payers return to. Empty = <console>/billing, the console being app.<domain> of OWLETLY_PUBLIC_BASE_URL (localhost:5173 in development)."},
		"credentials": map[string]any{"type": "object", "additionalProperties": false,
			"description": "The team's PLATFORM payment credentials (write-only; masked in responses).",
			"properties": map[string]any{
				"bkash": map[string]any{"type": "object", "additionalProperties": false, "description": "The team's bKash merchant account (tokenized checkout).",
					"properties": map[string]any{
						"app_key": secretString("bKash app key"), "app_secret": secretString("bKash app secret"),
						"username": secretString("bKash username"), "password": secretString("bKash password"),
						"base_url": map[string]any{"type": "string", "pattern": "^https://[^\\s?#]+$", "maxLength": 300, "description": "Endpoint override (sandbox). Operator only."},
					}},
				"nagad": map[string]any{"type": "object", "additionalProperties": false,
					"description": "The team's Nagad merchant account (check-out API), a settlement account of Lumetrix (D-1675). Nagad is ready to collect Bangladeshi invoices once these are complete (or in simulator mode). Refunds are made in the Nagad merchant panel and recorded with billing.record_refund.",
					"properties": map[string]any{
						"merchant_id":          secretString("Nagad merchant id"),
						"merchant_number":      secretString("Nagad merchant wallet number"),
						"merchant_private_key": secretString("Merchant RSA private key (PKCS#8, PEM or base64)"),
						"pg_public_key":        secretString("Nagad PG public key (X.509, PEM or base64)"),
						"base_url": map[string]any{"type": "string", "pattern": "^https?://[^\\s?#]+$", "maxLength": 300,
							"description": "Endpoint override (default: Nagad sandbox in test mode, production in live mode). Operator only."},
					}},
			}},
		"stripe": map[string]any{"type": "object", "additionalProperties": false, "description": "The team's Stripe account (subscriptions outside Bangladesh).",
			"properties": map[string]any{
				"secret_key":     secretString("Stripe secret or restricted key (sk_test_… / rk_test_…; live keys need mode live and flag billing.live_mode)"),
				"webhook_secret": secretString("Signing secret(s) of the /hooks/billing/stripe endpoint (whsec_…, comma-separated during rotation)"),
				"api_version":    map[string]any{"type": "string", "maxLength": 40, "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}(\\.[a-z]+)?$|^$", "description": "Pinned Stripe-Version (empty = the adapter default)."},
				"base_url":       map[string]any{"type": "string", "pattern": "^https?://[^\\s?#]+$", "maxLength": 300, "description": "Endpoint override (tests). Operator only."},
			}},
		"mode": map[string]any{"type": "string", "enum": []any{ModeTest, ModeLive}, "description": "test (sandboxes) or live (also needs flag billing.live_mode)."},
		"tax":  taxSchema(),
		"reporting": map[string]any{"type": "object", "additionalProperties": false, "description": "Revenue report (ops: GET /ops/v1/billing/revenue).",
			"properties": map[string]any{
				"currency": map[string]any{"type": "string", "pattern": "^[A-Z]{3}$", "description": "Reporting currency of the converted total (management view); rates: action billing.set_fx_rate."},
			}},
		"bkash": bkashRulesSchema(),
		"nagad": nagadRulesSchema(),
		"bd_card_contingency_counsel_cleared": map[string]any{"type": "boolean",
			"description": "Counsel cleared the Bangladesh card contingency of Owletly's subscription (Bangladeshi merchants paying Owletly by Visa / Mastercard through Stripe on Lumetrix's account; D-586, legal Q14, decision report P1-16). Required before flag billing.bd_card_contingency can be engaged in live mode. Set it with a reason naming counsel's written advice."},
		"bd_card_contingency_currency": map[string]any{"type": "string", "enum": []any{"USD", "BDT"},
			"description": "Currency Bangladeshi workspaces are charged in on the card contingency rail (Stripe, Lumetrix). USD recommended (research §3: Bangladesh Bank card limits are in USD; BDT adds Stripe's conversion)."},
		"catalog": catalogSchema(),
		"refunds": refundsSchema(),
		"fx":      fxSchema(),
		// customers who withhold VAT at source (withholding.go, P2-07, 2026-12-07)
		"withholding": withholdingSchema(),
		// usage of the limits, warned about and never enforced yet (usage.go, P2-14, 2026-12-11)
		"usage": usageSchema(),
		// action tokens (ADR-0027, 2026-12-11): the v2 catalogue (global) and the meter (overridable per workspace by ops)
		"pricing": withGlobalOnly(pricingSchema()),
		"tokens":  tokensSchema(),
	},
}

// withGlobalOnly marks a settings object as platform-wide only (no workspace override).
func withGlobalOnly(m map[string]any) map[string]any {
	m["x-global-only"] = true
	return m
}

// Default limits per plan (hypotheses from PRD v2 §10; editable in ops).
func limits(seats, orders, ai, shield int64) map[string]any {
	out := map[string]any{}
	for k, v := range map[string]int64{LimitSeats: seats, LimitOrdersPerMonth: orders, LimitAIConversations: ai, LimitShieldChecks: shield} {
		if v >= 0 {
			out[k] = v
		}
	}
	return out
}

func prices(bdt, usd, aud int64) map[string]any {
	p := map[string]any{"BDT": map[string]any{"amount_minor": bdt, "interval": IntervalMonth}}
	// International prices are clearly-marked placeholders until pricing is validated (PRD v2 §10 is BDT only).
	p["USD"] = map[string]any{"amount_minor": usd, "interval": IntervalMonth, "placeholder": usd > 0}
	p["AUD"] = map[string]any{"amount_minor": aud, "interval": IntervalMonth, "placeholder": aud > 0}
	return p
}

func anyStrings(ss ...string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// Module sets of the default plans. Platform-tier modules (identity, ops, billing) are always on and never
// listed. Core business modules (books, stock, crm, sales, payments) are in every plan so orders, invoices
// and payments always work, and so is the owlEDU academy (edu), so every merchant can learn the product; the
// product plans add one product at full depth.
var (
	coreModules   = []string{"books", "stock", "crm", "sales", "payments", "edu"} // edu: the owlEDU academy is in every plan
	closerModules = []string{"closer", "checkout"}
	growthModules = []string{"closer", "checkout", "shield", "live", "pulse", "try", "play"}
)

func plus(base []string, more ...string) []any {
	return anyStrings(append(slices.Clone(base), more...)...)
}

func settingsDefaults() map[string]any {
	return map[string]any{
		"plans": []any{
			map[string]any{"code": "free", "name": "Owletly free", "name_bn": "Owletly ফ্রি",
				"description": "1 channel, 50 orders a month, books and stock basics, 100 AI conversations, 50 shield checks.",
				"prices":      prices(0, 0, 0), "trial_days": 0,
				"entitlements": map[string]any{"modules": plus(coreModules, closerModules...), "limits": limits(1, 50, 100, 50)}},
			map[string]any{"code": "closer", "legacy": true, "name": "owlKEEPER", "name_bn": "owlKEEPER",
				"description":  "The AI sales inbox and checkout pages at full depth; 3 seats; fair-use AI quota.",
				"prices":       prices(149_000, 1_200, 1_900),
				"entitlements": map[string]any{"modules": plus(coreModules, closerModules...), "limits": limits(3, -1, 500, 100)}},
			map[string]any{"code": "shield", "legacy": true, "name": "owlERP Shield", "name_bn": "owlERP শিল্ড",
				"description":  "COD risk scoring, verification and courier dispatch at full depth; 3 seats.",
				"prices":       prices(149_000, 1_200, 1_900),
				"entitlements": map[string]any{"modules": plus(coreModules, "shield"), "limits": limits(3, -1, 100, 1_000)}},
			map[string]any{"code": "books_stock", "legacy": true, "name": "owlERP Books + Stock", "name_bn": "owlERP বুকস + স্টক",
				"description":  "Accounting and inventory at full depth; 3 seats.",
				"prices":       prices(149_000, 1_200, 1_900),
				"entitlements": map[string]any{"modules": plus(coreModules), "limits": limits(3, -1, 100, 50)}},
			map[string]any{"code": "growth", "legacy": true, "name": "Owletly suite: Growth", "name_bn": "Owletly স্যুট: গ্রোথ",
				"description": "Every Genesis product; 5 seats; 1,000 AI conversations; 1,000 shield checks.",
				"prices":      prices(499_000, 3_900, 5_900), "trial_days": 14,
				"entitlements": map[string]any{"modules": plus(coreModules, growthModules...), "limits": limits(5, -1, 1_000, 1_000)}},
			map[string]any{"code": "scale", "legacy": true, "name": "Owletly suite: Scale", "name_bn": "Owletly স্যুট: স্কেল",
				"description":  "20 seats, multi-company, API and webhooks, priority support.",
				"prices":       prices(1_499_000, 11_900, 17_900),
				"entitlements": map[string]any{"modules": plus(coreModules, growthModules...), "limits": limits(20, -1, 10_000, 10_000)}},
			// per-module billing (P2a, 2026-12-07): price and modules come from the workspace's modules (catalog.go, items.go)
			map[string]any{"code": PlanModules, "name": "Owletly — your modules", "name_bn": "Owletly — আপনার মডিউল",
				"description": "Pick the modules you use and pay only for them; the total includes tax.",
				"prices":      prices(0, 0, 0), "trial_days": 0, "modular": true,
				"entitlements": map[string]any{"modules": []any{}, "limits": map[string]any{}}},
			// the internal alpha (A-27, 2026-12-07): free, assigned by an operator to tester workspaces, every module, no
			// limits, never invoiced, so no tester workspace is suspended for non-payment
			map[string]any{"code": PlanAlpha, "name": "Owletly alpha", "name_bn": "Owletly আলফা",
				"description": "The internal alpha: every module, free, managed by the Owletly team.",
				"prices":      prices(0, 0, 0), "trial_days": 0, "admin_only": true,
				"entitlements": map[string]any{"modules": plus(coreModules, append(slices.Clone(growthModules), "connect")...), "limits": map[string]any{}}},
		},
		"free_plan":                 "free",
		"trial_plan":                "growth",
		"trial_days_default":        14,
		"trial_end_action":          TrialEndDowngrade,
		"trial_reminder_days":       3,
		"dunning_schedule_days":     []any{0, 3, 7},
		"grace_days":                7,
		"payment_terms_days":        0,
		"checkout_invoice_ttl_days": 7,
		"invoice_prefixes":          map[string]any{countrypack.RailBkash: "OWL-BD", countrypack.RailStripe: "OWL-INT"},
		// the one issuer (ADR-0028): legal data is entered by an operator in ops, never written here. The Bangladesh
		// profile has no default address: Lumetrix is Australian, and the seller's address on every rail is
		// issuer.address_lines once recorded (runbooks/tax.md §10 gate 2), so a Dhaka placeholder would print a wrong seller.
		"issuer":              map[string]any{"legal_name": "Lumetrix", "abn": "", "address_lines": []any{}, "email": ""},
		"bd_collection_agent": map[string]any{"legal_name": "", "bin": "", "address": ""},
		"issuer_bd": map[string]any{"name": "Lumetrix · Owletly team", "entity": "Lumetrix", "address": "", "tax_id": "",
			"country": "BD", "registration_id": "", "tax_registered": true, "account_label": "bKash merchant account",
			"timezone": "Asia/Dhaka", "fiscal_year_start_month": 7},
		"issuer_intl": map[string]any{"name": "Lumetrix · Owletly team", "entity": "Lumetrix", "address": "Australia", "tax_id": "",
			"country": "AU", "registration_id": "", "tax_registered": true, "account_label": "Stripe account",
			"timezone": "Australia/Sydney", "fiscal_year_start_month": 1},
		"public_api_base_url": "", // derived from the deployment (settings, BUG-0464)
		"console_billing_url": "",
		"credentials":         map[string]any{"bkash": map[string]any{}, "nagad": map[string]any{}},
		"stripe":              map[string]any{"api_version": ""},
		"mode":                ModeTest,
		"tax":                 taxDefaults(),
		"reporting":           map[string]any{"currency": "AUD"}, // P2-08 (D-1095): an AUD total, rates approved by a person
		"bkash":               bkashRulesDefaults(),
		"nagad":               nagadRulesDefaults(),
		// the Bangladesh card contingency (contingency.go): dormant, counsel not cleared, USD
		"bd_card_contingency_counsel_cleared": false,
		"bd_card_contingency_currency":        "USD",
		"catalog":                             catalogDefaults(),
		"refunds":                             refundsDefaults(),
		"fx":                                  fxDefaults(),
		"withholding":                         withholdingDefaults(),
		"usage":                               usageDefaults(),
		"pricing":                             pricingDefaults(),
		"tokens":                              tokensDefaults(),
	}
}

// PlanAlpha is the internal alpha's admin-only free plan (A-27).
const PlanAlpha = "alpha"

// amountOf returns a price as money.
func (pr PlanPrice) amount(currency string) money.Amount { return money.New(pr.AmountMinor, currency) }
