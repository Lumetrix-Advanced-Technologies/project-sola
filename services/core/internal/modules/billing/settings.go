package billing

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/sola/core/internal/integrations/payment"
	"github.com/patihash/sola/core/internal/platform/apperr"
	"github.com/patihash/sola/core/internal/platform/countrypack"
	"github.com/patihash/sola/core/internal/platform/money"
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
	// InvoicePrefixes are the invoice number prefixes per rail ("SOLA-BD-2026-000001").
	InvoicePrefixes map[string]string `json:"invoice_prefixes"`
	// IssuerBD / IssuerIntl are the legal issuers of the tax invoice per rail (ADR-0021: entity names appear
	// only here and on invoices / settlement accounts; counsel item 1 decides the final wording).
	IssuerBD   Issuer `json:"issuer_bd"`
	IssuerIntl Issuer `json:"issuer_intl"`
	// PublicAPIBaseURL is sola-core's public origin (pay links, provider return URLs, bKash callbacks).
	PublicAPIBaseURL string `json:"public_api_base_url"`
	// ConsoleBillingURL is the console's billing page (where payers land after paying).
	ConsoleBillingURL string `json:"console_billing_url"`
	// Credentials are the team's PLATFORM payment credentials (never a merchant's).
	Credentials Credentials `json:"credentials"`
	// Stripe is the team's Stripe account (Flow A international).
	Stripe StripeSettings `json:"stripe"`
	// Mode is test (provider sandboxes) or live. Live also needs the flag billing.live_mode (ADR-0021 gate).
	Mode string `json:"mode"`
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

// Issuer is a legal invoice issuer.
type Issuer struct {
	Name     string `json:"name"`
	Address  string `json:"address"`
	TaxID    string `json:"tax_id"`
	Timezone string `json:"timezone"` // invoice dates and number years
}

// Credentials are the platform payment credentials per provider.
type Credentials struct {
	Bkash BkashCredentials `json:"bkash"`
}

// BkashCredentials are the team's bKash merchant account (tokenized checkout).
type BkashCredentials struct {
	AppKey    string `json:"app_key"`
	AppSecret string `json:"app_secret"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	BaseURL   string `json:"base_url"`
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
)

var (
	planCodeRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,30}$`)
	currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)
	prefixRe   = regexp.MustCompile(`^[A-Z][A-Z0-9-]{1,19}$`)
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

// issuer returns the legal issuer of a rail.
func (s Settings) issuer(rail string) Issuer {
	if rail == countrypack.RailBkash {
		return s.IssuerBD
	}
	return s.IssuerIntl
}

// prefix returns the invoice number prefix of a rail.
func (s Settings) prefix(rail string) string {
	if p := s.InvoicePrefixes[rail]; p != "" {
		return p
	}
	if rail == countrypack.RailBkash {
		return "SOLA-BD"
	}
	return "SOLA-INT"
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
	for name, is := range map[string]Issuer{"issuer_bd": s.IssuerBD, "issuer_intl": s.IssuerIntl} {
		if strings.TrimSpace(is.Name) == "" {
			bad(name+".name", "the legal issuer name is required")
		}
		if is.Timezone != "" {
			if _, err := time.LoadLocation(is.Timezone); err != nil {
				bad(name+".timezone", "unknown time zone %q", is.Timezone)
			}
		}
	}
	if len(fes) > 0 {
		return apperr.Unavailable("billing_settings_invalid", "billing settings are invalid; fix them in ops").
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
	return cfg, nil
}

// --- schema and defaults ------------------------------------------------------------------------------------

func secretString(desc string) map[string]any {
	return map[string]any{"type": "string", "maxLength": 4096, "writeOnly": true, "format": "password", "description": desc}
}

func intRange(minimum, maximum int, desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": minimum, "maximum": maximum, "description": desc}
}

func issuerSchema(desc string) map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": []any{"name"}, "description": desc,
		"properties": map[string]any{
			"name":     map[string]any{"type": "string", "minLength": 1, "maxLength": 200, "description": "Legal issuer shown on the tax invoice."},
			"address":  map[string]any{"type": "string", "maxLength": 500},
			"tax_id":   map[string]any{"type": "string", "maxLength": 60, "description": "VAT / BIN / ABN as counsel confirms (ADR-0021 counsel item 1)."},
			"timezone": map[string]any{"type": "string", "maxLength": 64, "description": "IANA time zone for invoice dates and number years."},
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
		"issuer_bd":           issuerSchema("Legal issuer of Bangladesh (bKash rail) invoices."),
		"issuer_intl":         issuerSchema("Legal issuer of international (Stripe rail) invoices."),
		"public_api_base_url": map[string]any{"type": "string", "pattern": "^https?://[^\\s?#]+$", "maxLength": 300, "description": "Public origin of sola-core (pay links, provider return URLs, bKash callbacks). Operator only."},
		"console_billing_url": map[string]any{"type": "string", "pattern": "^https?://[^\\s?#]+$", "maxLength": 300, "description": "Console billing page payers return to."},
		"credentials": map[string]any{"type": "object", "additionalProperties": false,
			"description": "The team's PLATFORM payment credentials (write-only; masked in responses).",
			"properties": map[string]any{
				"bkash": map[string]any{"type": "object", "additionalProperties": false, "description": "The team's bKash merchant account (tokenized checkout).",
					"properties": map[string]any{
						"app_key": secretString("bKash app key"), "app_secret": secretString("bKash app secret"),
						"username": secretString("bKash username"), "password": secretString("bKash password"),
						"base_url": map[string]any{"type": "string", "pattern": "^https://[^\\s?#]+$", "maxLength": 300, "description": "Endpoint override (sandbox). Operator only."},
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
	},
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
// and payments always work; the product plans add one product at full depth.
var (
	coreModules   = []string{"books", "stock", "crm", "sales", "payments"}
	closerModules = []string{"closer", "checkout"}
	growthModules = []string{"closer", "checkout", "shield", "live", "pulse", "try", "play"}
)

func plus(base []string, more ...string) []any {
	return anyStrings(append(slices.Clone(base), more...)...)
}

func settingsDefaults() map[string]any {
	return map[string]any{
		"plans": []any{
			map[string]any{"code": "free", "name": "sola free", "name_bn": "সোলা ফ্রি",
				"description": "1 channel, 50 orders a month, books and stock basics, 100 AI conversations, 50 shield checks.",
				"prices":      prices(0, 0, 0), "trial_days": 0,
				"entitlements": map[string]any{"modules": plus(coreModules, closerModules...), "limits": limits(1, 50, 100, 50)}},
			map[string]any{"code": "closer", "name": "sola closer", "name_bn": "সোলা ক্লোজার",
				"description":  "The AI sales inbox and checkout pages at full depth; 3 seats; fair-use AI quota.",
				"prices":       prices(149_000, 1_200, 1_900),
				"entitlements": map[string]any{"modules": plus(coreModules, closerModules...), "limits": limits(3, -1, 500, 100)}},
			map[string]any{"code": "shield", "name": "sola shield", "name_bn": "সোলা শিল্ড",
				"description":  "COD risk scoring, verification and courier dispatch at full depth; 3 seats.",
				"prices":       prices(149_000, 1_200, 1_900),
				"entitlements": map[string]any{"modules": plus(coreModules, "shield"), "limits": limits(3, -1, 100, 1_000)}},
			map[string]any{"code": "books_stock", "name": "sola books + stock", "name_bn": "সোলা বুকস + স্টক",
				"description":  "Accounting and inventory at full depth; 3 seats.",
				"prices":       prices(149_000, 1_200, 1_900),
				"entitlements": map[string]any{"modules": plus(coreModules), "limits": limits(3, -1, 100, 50)}},
			map[string]any{"code": "growth", "name": "sola suite: Growth", "name_bn": "সোলা স্যুট: গ্রোথ",
				"description": "Every Genesis product; 5 seats; 1,000 AI conversations; 1,000 shield checks.",
				"prices":      prices(499_000, 3_900, 5_900), "trial_days": 14,
				"entitlements": map[string]any{"modules": plus(coreModules, growthModules...), "limits": limits(5, -1, 1_000, 1_000)}},
			map[string]any{"code": "scale", "name": "sola suite: Scale", "name_bn": "সোলা স্যুট: স্কেল",
				"description":  "20 seats, multi-company, API and webhooks, priority support.",
				"prices":       prices(1_499_000, 11_900, 17_900),
				"entitlements": map[string]any{"modules": plus(coreModules, growthModules...), "limits": limits(20, -1, 10_000, 10_000)}},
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
		"invoice_prefixes":          map[string]any{countrypack.RailBkash: "SOLA-BD", countrypack.RailStripe: "SOLA-INT"},
		"issuer_bd": map[string]any{"name": "patiHash · SOLA team", "address": "Dhaka, Bangladesh", "tax_id": "",
			"timezone": "Asia/Dhaka"},
		"issuer_intl": map[string]any{"name": "Lumetrix · SOLA team", "address": "Australia", "tax_id": "",
			"timezone": "Australia/Sydney"},
		"public_api_base_url": "http://localhost:8080",
		"console_billing_url": "http://localhost:5173/billing",
		"credentials":         map[string]any{"bkash": map[string]any{}},
		"stripe":              map[string]any{"api_version": ""},
		"mode":                ModeTest,
	}
}

// amountOf returns a price as money.
func (pr PlanPrice) amount(currency string) money.Amount { return money.New(pr.AmountMinor, currency) }
