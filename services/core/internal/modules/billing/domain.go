package billing

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Permissions. billing.read is for owner, admin and accountant and billing.manage for the owner only; the platform
// RBAC map expresses both (rbac.ReadExempt, Grants[accountant], Denies[admin]; BUG-0439) and the HTTP layer still
// gates on roles (readRoles / manageRoles) as defence in depth (rbac_roles_test.go keeps the two in step).
const (
	PermRead   = "billing.read"
	PermManage = "billing.manage"
)

// Flags.
const (
	FlagSuspendOnNonpayment = "billing.suspend_on_nonpayment"
	FlagEnforceEntitlements = "billing.enforce_entitlements"
	FlagLiveMode            = "billing.live_mode"
)

// Actions.
const (
	ActionSetPlan         = "billing.set_plan"
	ActionExtendTrial     = "billing.extend_trial"
	ActionMarkInvoicePaid = "billing.mark_invoice_paid"
	ActionVoidInvoice     = "billing.void_invoice"
	ActionRunDunning      = "billing.run_dunning"
	ActionSyncFromStripe  = "billing.sync_from_stripe"
	ActionReactivate      = "billing.reactivate_tenant"
	ActionSetFXRate       = "billing.set_fx_rate"
	ActionListFXRates     = "billing.list_fx_rates"
	ActionRecordRefund    = "billing.record_refund"
	ActionRecordVDS       = "billing.record_vds_certificate"
	ActionReviewTaxProf   = "billing.review_tax_profile"
)

// Jobs.
const (
	JobSweep  = "billing.sweep"  // periodic: finds subscriptions that need attention, enqueues JobTenant
	JobTenant = "billing.tenant" // one tenant: trial end, renewal, dunning, grace, suspension
)

// Events (payloads in events.go; no PII).
const (
	EventSubscriptionStarted     = "billing.subscription.started"
	EventSubscriptionUpdated     = "billing.subscription.updated"
	EventSubscriptionPastDue     = "billing.subscription.past_due"
	EventSubscriptionSuspended   = "billing.subscription.suspended"
	EventSubscriptionReactivated = "billing.subscription.reactivated"
	EventSubscriptionCancelled   = "billing.subscription.cancelled"
	EventInvoiceIssued           = "billing.invoice.issued"
	EventInvoicePaid             = "billing.invoice.paid"
	EventInvoiceVoided           = "billing.invoice.voided"
	EventPaymentFailed           = "billing.payment.failed"
	EventCreditNoteIssued        = "billing.credit_note.issued"
)

// Consumed events.
const eventTenantCreated = "identity.tenant.created"

// Subscription statuses (contracts.Subscription* plus grace).
const (
	StatusTrialing  = contracts.SubscriptionTrialing
	StatusActive    = contracts.SubscriptionActive
	StatusPastDue   = contracts.SubscriptionPastDue
	StatusGrace     = contracts.SubscriptionGrace
	StatusSuspended = contracts.SubscriptionSuspended
	StatusCancelled = contracts.SubscriptionCancelled
)

// BillingInterval is one of the intervals below.
type BillingInterval = string

// Intervals.
const (
	IntervalMonth BillingInterval = contracts.BillingMonthly
	IntervalYear  BillingInterval = contracts.BillingYearly
)

// InvoiceStatus is one of the invoice statuses below.
type InvoiceStatus = string

// Invoice statuses.
const (
	InvoiceDraft         InvoiceStatus = "draft"
	InvoiceOpen          InvoiceStatus = "open"
	InvoicePaid          InvoiceStatus = "paid"
	InvoiceVoid          InvoiceStatus = "void"
	InvoiceUncollectible InvoiceStatus = "uncollectible"
)

// Invoice kinds.
const (
	KindSubscribe = "subscribe" // a plan purchase (checkout): paid → the plan starts; unpaid → voided, no dunning
	KindRenewal   = "renewal"   // the next period of a owletly_managed subscription: dunning applies
	KindProvider  = "provider"  // mirror of a provider-managed invoice (Stripe)
	// KindUpgrade: the prorated charge for modules added during a paid period (P2-09 "like Claude's"): the modules
	// start when it is paid; unpaid ones are voided after checkout_invoice_ttl_days, without dunning. Added 2026-12-07.
	KindUpgrade = "upgrade"
	// KindTokens is a token pack (ADR-0027): paid → a pack bucket of action tokens; unpaid → voided after
	// checkout_invoice_ttl_days, without dunning.
	KindTokens = "tokens"
)

// DunKind is one of the dunning event kinds below.
type DunKind = string

// Dunning event kinds.
const (
	DunReminder          DunKind = "reminder"
	DunPastDue           DunKind = "past_due"
	DunGrace             DunKind = "grace"
	DunSuspended         DunKind = "suspended"
	DunSuspensionSkipped DunKind = "suspension_skipped"
	DunReactivated       DunKind = "reactivated"
	DunPaymentFailed     DunKind = "payment_failed"
	DunTrialEnding       DunKind = "trial_ending"
	DunTrialEnded        DunKind = "trial_ended"
	// DunActionRequired: a provider-collected renewal waits for the customer to confirm the card payment (3-D Secure;
	// Stripe invoice.payment_action_required). Added 2026-12-03 (BUG-0567).
	DunActionRequired DunKind = "action_required"
)

// Severity is one of the notification severities below.
type Severity = string

// Notification severities.
const (
	SeverityInfo     Severity = "info"
	SeverityWarning  Severity = "warning"
	SeverityCritical Severity = "critical"
)

// BannerState is one of the banner states (GET /v1/billing/subscription) below.
type BannerState = string

// Banner states (GET /v1/billing/subscription).
const (
	BannerNone            BannerState = "none"
	BannerTrial           BannerState = "trial"
	BannerTrialEnding     BannerState = "trial_ending"
	BannerInvoiceDue      BannerState = "invoice_due"
	BannerPastDue         BannerState = "past_due"
	BannerGrace           BannerState = "grace"
	BannerSuspended       BannerState = "suspended"
	BannerCancelScheduled BannerState = "cancel_scheduled"
	BannerCancelled       BannerState = "cancelled"
)

// protectedModules are never disabled by entitlement enforcement (platform tier is skipped anyway; listed for
// defence in depth).
var protectedModules = []string{"identity", "ops", ModuleID}

// Subscription is a tenant's current subscription row.
type Subscription struct {
	ID                     uuid.UUID  `json:"id"`
	TenantID               uuid.UUID  `json:"tenant_id"`
	PlanCode               string     `json:"plan_code"`
	PendingPlanCode        string     `json:"pending_plan_code,omitempty"`
	Rail                   string     `json:"rail"`
	Collection             string     `json:"collection"`
	Status                 string     `json:"status"`
	Currency               string     `json:"currency"`
	AmountMinor            int64      `json:"amount_minor"`
	Interval               string     `json:"interval"`
	CurrentPeriodStart     time.Time  `json:"current_period_start"`
	CurrentPeriodEnd       time.Time  `json:"current_period_end"`
	TrialEnd               *time.Time `json:"trial_end,omitempty"`
	CancelAtPeriodEnd      bool       `json:"cancel_at_period_end"`
	CancelledAt            *time.Time `json:"cancelled_at,omitempty"`
	ProviderCustomerID     string     `json:"provider_customer_id,omitempty"`
	ProviderSubscriptionID string     `json:"provider_subscription_id,omitempty"`
	// ProviderInvoiceFooter is the seller's legal line as last sent for the provider customer's invoices (Stripe
	// invoice_settings.footer); refreshed by the sweep when the issuer setting changes (legal_footer.go, beta E15).
	// Added 2026-12-23.
	ProviderInvoiceFooter string     `json:"-"`
	CheckoutRef           string     `json:"-"`
	CheckoutPlanCode      string     `json:"-"`
	PastDueSince          *time.Time `json:"past_due_since,omitempty"`
	GraceUntil            *time.Time `json:"grace_until,omitempty"`
	SuspendedAt           *time.Time `json:"suspended_at,omitempty"`
	SuspendedByBilling    bool       `json:"suspended_by_billing"`
	// Contingency is "bd_card" for a Bangladeshi workspace whose subscription moved to the card rail (Stripe Billing on
	// the team's Stripe account, issuer and holder Lumetrix) through the Bangladesh card contingency (D-586,
	// contingency.go); "" otherwise. Added 2026-12-03.
	Contingency string `json:"contingency,omitempty"`
	// OptedOut lists the free catalogue modules the owner switched off (comma-separated, sorted; owlEDU is free and
	// optional, B-10). Added 2026-12-07.
	OptedOut string `json:"opted_out,omitempty"`
	// PilotUntil: the workspace is in the real-merchant pilot (Q-7) and periods starting before this time get the
	// pilot terms (catalog.pilot). Added 2026-12-07.
	PilotUntil *time.Time `json:"pilot_until,omitempty"`
	// The open provider checkout (Stripe Checkout Session) reused while valid for the same plan and amount, so a second
	// click never opens a second paid subscription (BUG-0571). Added 2026-12-07.
	CheckoutSessionID   string     `json:"-"`
	CheckoutURL         string     `json:"-"`
	CheckoutExpiresAt   *time.Time `json:"-"`
	CheckoutAmountMinor int64      `json:"-"`
	Version             int        `json:"version"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// Amount is the price per interval.
func (s Subscription) Amount() money.Amount { return money.New(s.AmountMinor, s.Currency) }

// providerManaged reports whether the provider renews and retries (Stripe Billing).
func (s Subscription) providerManaged() bool {
	return s.Collection == contracts.CollectionProviderManaged
}

// owletlyCollected reports whether billing collects this subscription itself (invoices, pay links, dunning): the
// owletly_managed rail, or a provider-rail workspace without a provider subscription (free plan after a trial, an
// ops comp) — nobody else would renew it.
func (s Subscription) owletlyCollected() bool {
	return !s.providerManaged() || s.ProviderSubscriptionID == ""
}

// hasProviderSubscription reports a live provider subscription (a card plan bought, Stripe Billing renews it): during
// the trial it means the card plan starts when the trial ends, so nobody should be asked to choose a plan (BUG-0462).
func (s Subscription) hasProviderSubscription() bool {
	return s.providerManaged() && s.ProviderSubscriptionID != "" && s.Status != StatusCancelled
}

// checkoutPending reports whether a card subscription checkout is remembered (its session id, so sync can pull it) and
// no card subscription was adopted from it yet: adoption moves a Bangladeshi workspace to the card rail and stores the
// provider subscription (BUG-0991). With a card subscription stored, a remembered checkout may be the adopted one, so
// it does not count (that workspace is on the card rail, where the sync is offered anyway).
func (s Subscription) checkoutPending() bool {
	return s.CheckoutRef != "" && s.CheckoutSessionID != "" && (!s.providerManaged() || s.ProviderSubscriptionID == "")
}

// modular reports whether the subscription is on the per-module plan.
func (s Subscription) modular() bool { return s.PlanCode == PlanModules }

// pilotAt reports whether a period starting at t gets the pilot terms.
func (s Subscription) pilotAt(t time.Time) bool {
	return s.PilotUntil != nil && t.Before(*s.PilotUntil)
}

// optedOut lists the free modules switched off.
func (s Subscription) optedOut() []string {
	if s.OptedOut == "" {
		return nil
	}
	return strings.Split(s.OptedOut, ",")
}

// unpaid reports a dunning state.
func (s Subscription) unpaid() bool {
	return s.Status == StatusPastDue || s.Status == StatusGrace || s.Status == StatusSuspended
}

// InvoiceLine is one invoice line. UnitAmountMinor and AmountMinor are the catalog price as declared (tax-inclusive
// when the invoice's tax snapshot says inclusive, net otherwise); NetMinor + TaxMinor = GrossMinor is the line
// after tax (legacy invoices: zero tax fields, the amount is the total).
type InvoiceLine struct {
	// Code is the catalogue module the line bills (per-module invoices; "" on plan invoices). ListAmountMinor is its
	// list price before the bundle and pilot discounts (AmountMinor is what it costs). Added 2026-12-07.
	Code            string `json:"code,omitempty"`
	ListAmountMinor int64  `json:"list_amount_minor,omitempty"`
	Description     string `json:"description"`
	Quantity        int64  `json:"quantity"`
	UnitAmountMinor int64  `json:"unit_amount_minor"`
	AmountMinor     int64  `json:"amount_minor"`
	TaxCode         string `json:"tax_code,omitempty"`
	TaxRateBps      int    `json:"tax_rate_bps,omitempty"`
	NetMinor        int64  `json:"net_minor,omitempty"`
	TaxMinor        int64  `json:"tax_minor,omitempty"`
	GrossMinor      int64  `json:"gross_minor,omitempty"`
	// Tokens are the action tokens a token-pack line buys (invoice kind tokens, ADR-0027). Added 2026-12-11.
	Tokens int64 `json:"tokens,omitempty"`
	// Units of an add-on tier bought in a number (extra seats, POS outlets; tiers_sale.go). Added 2026-12-11.
	Units int `json:"units,omitempty"`
}

// Invoice is a platform invoice (Owletly → merchant).
type Invoice struct {
	ID                 uuid.UUID               `json:"id"`
	TenantID           uuid.UUID               `json:"tenant_id" ts:"-"`
	SubscriptionID     uuid.UUID               `json:"subscription_id"`
	Number             string                  `json:"number"`
	Rail               countrypack.BillingRail `json:"rail"`
	Kind               string                  `json:"kind" ts:"InvoiceKind"`
	PlanCode           string                  `json:"plan_code"`
	PeriodStart        time.Time               `json:"period_start"`
	PeriodEnd          time.Time               `json:"period_end"`
	Lines              []InvoiceLine           `json:"lines"`
	AmountMinor        int64                   `json:"amount_minor"`
	Currency           string                  `json:"currency"`
	Status             InvoiceStatus           `json:"status"`
	IssuedAt           time.Time               `json:"issued_at"`
	DueAt              time.Time               `json:"due_at"`
	PaidAt             *time.Time              `json:"paid_at,omitempty"`
	VoidedAt           *time.Time              `json:"voided_at,omitempty"`
	VoidReason         string                  `json:"void_reason,omitempty"`
	LegalIssuer        Issuer                  `json:"legal_issuer"`
	Provider           string                  `json:"provider"`
	ProviderInvoiceID  string                  `json:"provider_invoice_id,omitempty"`
	PaymentAttemptID   string                  `json:"payment_attempt_id,omitempty"`
	PaymentAttempts    int                     `json:"payment_attempts"`
	ProviderPayURL     string                  `json:"-"`
	ProviderPayExpires *time.Time              `json:"-"`
	PaymentRef         string                  `json:"payment_ref,omitempty"`
	// Tax (0.2): NetMinor + TaxMinor = AmountMinor; TaxStatus legacy = issued before tax was computed (tax 0).
	NetMinor  int64      `json:"net_minor" ts:"?"`
	TaxMinor  int64      `json:"tax_minor" ts:"?"`
	TaxStatus string     `json:"tax_status" ts:"? 'computed' | 'legacy' | 'not_registered' | 'provider' | 'unconfigured'"`
	Tax       InvoiceTax `json:"tax" ts:"?"`
	// VAT withheld at source (BD VDS): the customer pays AmountDueMinor and settles VDSWithheldMinor with a
	// Mushak-6.6 certificate (VDSStatus pending → received). Never dunned.
	VDSWithheldMinor   int64      `json:"vds_withheld_minor" ts:"?"`
	VDSStatus          VDSStatus  `json:"vds_status" ts:"?"`
	VDSCertificate     string     `json:"vds_certificate,omitempty"`
	VDSCertificateDate *time.Time `json:"vds_certificate_date,omitempty"`
	// AmountDueMinor is what the customer pays through the rail (total − VAT withheld at source).
	AmountDueMinor int64 `json:"amount_due_minor" ts:"?"`
	// RefundedMinor is the total of the credit notes against the invoice; CreditNotes lists them (detail reads only).
	RefundedMinor int64        `json:"refunded_minor" ts:"?"`
	CreditNotes   []CreditNote `json:"credit_notes,omitempty"`
	// PayURL is Owletly's stable public pay link (open invoices only; set by the service, never stored).
	PayURL string `json:"pay_url,omitempty"`
	// PayURLs are the pay link per provider of a Bangladeshi invoice ({"bkash": …, "nagad": …}: the payer's choice;
	// open invoices only, never stored). Added 2026-12-02.
	PayURLs map[string]string `json:"pay_urls,omitempty" ts:"Partial<Record<'bkash' | 'nagad', string>>"`
	// Account is the invoice's settlement account (the provider that collected it, else the one of its latest
	// attempt, else the rail's default): bkash | nagad | stripe. Response only (= Provider, normalised). Added
	// 2026-12-02.
	Account string `json:"account" ts:"? 'bkash' | 'nagad' | 'stripe'"`
	// ActionRequired: the provider is waiting for the owner to confirm this invoice's card payment (3-D Secure) on
	// ActionURL, the provider's hosted invoice page (open invoices only; BUG-0567, added 2026-12-03). Paying the
	// invoice from the console (POST …/pay) goes there too.
	ActionRequired   bool       `json:"action_required" ts:"?"`
	ActionRequiredAt *time.Time `json:"action_required_at,omitempty"`
	ActionURL        string     `json:"action_url,omitempty"`
	// DocumentURL is the signed public download link of the invoice's Mushak-6.3 / tax-invoice PDF (English labels) and
	// DocumentURLs the link per label language ({"bn": …, "en": …}); Bangladesh invoices only, response only, never
	// stored (mushak.go; E13, 2026-12-23).
	DocumentURL  string            `json:"document_url,omitempty"`
	DocumentURLs map[string]string `json:"document_urls,omitempty" ts:"Partial<Record<'bn' | 'en', string>>"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`
}

// Amount is the invoice total.
func (i Invoice) Amount() money.Amount { return money.New(i.AmountMinor, i.Currency) }

// needsAction reports whether the provider waits for the owner to confirm the open invoice's payment.
func (i Invoice) needsAction() bool {
	return i.Status == InvoiceOpen && i.ActionRequiredAt != nil && i.ActionURL != ""
}

// Due is what the customer pays through the rail: the total less VAT withheld at source.
func (i Invoice) Due() money.Amount { return money.New(i.AmountMinor-i.VDSWithheldMinor, i.Currency) }

// priceMinor is the catalog price the invoice was issued for (Σ line amounts as declared: tax-inclusive or net per
// the snapshot), before any tax added on top; legacy invoices without lines: the total.
func (i Invoice) priceMinor() int64 {
	if len(i.Lines) == 0 {
		return i.AmountMinor
	}
	var p int64
	for _, l := range i.Lines {
		p += l.AmountMinor
	}
	return p
}

// DunningEvent is one dunning step taken.
type DunningEvent struct {
	ID             uuid.UUID      `json:"id"`
	SubscriptionID uuid.UUID      `json:"subscription_id"`
	InvoiceID      *uuid.UUID     `json:"invoice_id,omitempty"`
	Kind           DunKind        `json:"kind"`
	Step           int            `json:"step"`
	Details        map[string]any `json:"details,omitempty"`
	OccurredAt     time.Time      `json:"occurred_at"`
}

// Notification is an owner-facing notice the console shows.
type Notification struct {
	ID          uuid.UUID   `json:"id"`
	Kind        string      `json:"kind"`
	Severity    Severity    `json:"severity"`
	Title       string      `json:"title"`
	Body        string      `json:"body"`
	InvoiceID   *uuid.UUID  `json:"invoice_id,omitempty"`
	Recipients  []uuid.UUID `json:"recipients"`
	CreatedAt   time.Time   `json:"created_at"`
	DismissedAt *time.Time  `json:"dismissed_at,omitempty"`
	dedupe      string
}

// --- rail selection ------------------------------------------------------------------------------------------

// railFor returns the billing rail and currency of a workspace from its country pack (never from the country
// code): BD → bkash in BDT, everything else → stripe in USD (AUD for Australia).
func railFor(p countrypack.Pack) (rail, currency string) {
	rail = p.BillingRail
	if rail == "" {
		rail = countrypack.RailStripe
	}
	currency = strings.ToUpper(p.BillingCurrency)
	if currency == "" {
		currency = "USD"
	}
	return rail, currency
}

// collectionFor degrades on the provider's capabilities, never on its name: a provider that renews on its own
// (Recurring: customers, subscription checkout, portal) is provider_managed; any other provider is paid by an
// invoice and a pay link each cycle, with Owletly-run dunning (owletly_managed).
func collectionFor(caps payment.Capabilities) string {
	if caps.Recurring {
		return contracts.CollectionProviderManaged
	}
	return contracts.CollectionOwletlyManaged
}

// --- periods ------------------------------------------------------------------------------------------------

// addInterval adds one billing interval (calendar month or year).
func addInterval(t time.Time, interval string) time.Time {
	if interval == IntervalYear {
		return t.AddDate(1, 0, 0)
	}
	return t.AddDate(0, 1, 0)
}

// monthlyMinor normalises a price to a month (MRR): yearly / 12, rounded half-even.
func monthlyMinor(amount int64, interval string) int64 {
	if interval != IntervalYear {
		return amount
	}
	q, r := amount/12, amount%12
	switch {
	case r*2 > 12, r*2 == 12 && q%2 == 1:
		q++
	}
	return q
}

// --- invoice numbers -----------------------------------------------------------------------------------------

// invoiceNumber formats "<prefix>-<year>-<seq, 6+ digits>".
func invoiceNumber(prefix string, year int, seq int64) string {
	return fmt.Sprintf("%s-%04d-%06d", prefix, year, seq)
}

// --- dunning state machine -----------------------------------------------------------------------------------

// dunningStep is what the sweep must do for one unpaid renewal invoice at time now.
type dunningStep struct {
	PastDue   bool  // active → past_due (the invoice fell due unpaid)
	Reminders []int // reminder days due and not yet recorded (ascending)
	Grace     bool  // past_due → grace (the last reminder went out)
	Suspend   bool  // grace → suspended (grace ended)
}

func (d dunningStep) empty() bool {
	return !d.PastDue && len(d.Reminders) == 0 && !d.Grace && !d.Suspend
}

// evaluateDunning is the dunning state machine for a subscription with an unpaid invoice due at dueAt (for a
// provider_managed subscription, dueAt is when the provider reported the failure). sent holds the reminder days
// already recorded. It never moves backwards: a sweep that runs late takes every overdue step at once
// (reminders are deduplicated per day). Suspension also waits for grace_until (an ops extension).
//
//	day 0 (due date): reminder 0, still active ─ day 1: past_due ─ reminders on dunning_schedule_days ─
//	last reminder day: grace ─ last reminder day + grace_days: suspended
//
// The clock counts from the due date (past_due_since = due date), whatever day past_due was recorded.
func evaluateDunning(sub Subscription, dueAt time.Time, cfg Settings, now time.Time, sent map[int]bool, providerManaged bool) dunningStep {
	var out dunningStep
	if now.Before(dueAt) {
		return out
	}
	status := sub.Status
	if status == StatusSuspended || status == StatusCancelled {
		return out
	}
	overdue := !now.Before(dueAt.Add(24 * time.Hour))
	if (status == StatusActive || status == StatusTrialing) && (overdue || providerManaged) {
		out.PastDue = true
		status = StatusPastDue
	}
	if !providerManaged { // provider-managed: the provider sends its own reminders
		for _, d := range cfg.DunningScheduleDays {
			if !sent[d] && !now.Before(dueAt.Add(time.Duration(d)*24*time.Hour)) {
				out.Reminders = append(out.Reminders, d)
			}
		}
	}
	since := dueAt
	if sub.PastDueSince != nil {
		since = *sub.PastDueSince
	}
	if status == StatusPastDue && !now.Before(since.Add(cfg.graceAfter())) {
		out.Grace = true
		status = StatusGrace
	}
	if status == StatusGrace {
		at := since.Add(cfg.suspendAfter())
		if sub.GraceUntil != nil && sub.GraceUntil.After(at) {
			at = *sub.GraceUntil
		}
		if !now.Before(at) {
			out.Suspend = true
		}
	}
	return out
}

// suspendAt is when an unpaid subscription will be suspended (nil when it is not in dunning).
func suspendAt(sub Subscription, cfg Settings) *time.Time {
	if sub.PastDueSince == nil || !(sub.Status == StatusPastDue || sub.Status == StatusGrace) {
		return nil
	}
	at := sub.PastDueSince.Add(cfg.suspendAfter())
	if sub.GraceUntil != nil && sub.GraceUntil.After(at) {
		at = *sub.GraceUntil
	}
	return &at
}

// --- banner --------------------------------------------------------------------------------------------------

// Banner is what the console shows above every page.
type Banner struct {
	State     BannerState `json:"state"`                                                   // Banner*
	Severity  string      `json:"severity,omitempty" ts:"'critical' | 'info' | 'warning'"` // info | warning | critical
	Message   string      `json:"message,omitempty"`
	InvoiceID *uuid.UUID  `json:"invoice_id,omitempty"`
	PayURL    string      `json:"pay_url,omitempty"`
	// ActionURL: the open invoice's card payment waits for the owner's confirmation (3-D Secure) on the provider's
	// hosted page (then PayURL is the same link). Added 2026-12-03 (BUG-0567).
	ActionURL string     `json:"action_url,omitempty"`
	DueAt     *time.Time `json:"due_at,omitempty"`
	SuspendAt *time.Time `json:"suspend_at,omitempty"`
	TrialEnd  *time.Time `json:"trial_end,omitempty"`
}

// bannerFor derives the banner from the subscription and its oldest open invoice (nil when none).
func bannerFor(sub Subscription, open *Invoice, cfg Settings, now time.Time) Banner {
	b := Banner{State: BannerNone}
	if open != nil {
		id := open.ID
		b.InvoiceID, b.PayURL, b.DueAt = &id, open.PayURL, &open.DueAt
	}
	amount := func() string {
		if open == nil {
			return ""
		}
		return open.Amount().Format()
	}
	switch sub.Status {
	case StatusSuspended:
		b.State, b.Severity = BannerSuspended, SeverityCritical
		b.Message = "Your workspace is suspended for non-payment. Pay the open invoice to reactivate it."
		if open != nil {
			b.Message = fmt.Sprintf("Your workspace is suspended for non-payment. Pay invoice %s (%s) to reactivate it.", open.Number, amount())
		}
	case StatusGrace:
		b.State, b.Severity, b.SuspendAt = BannerGrace, SeverityCritical, suspendAt(sub, cfg)
		b.Message = "Final notice: your Owletly invoice is unpaid."
		if b.SuspendAt != nil {
			b.Message = fmt.Sprintf("Final notice: your Owletly invoice is unpaid. The workspace will be suspended on %s.", b.SuspendAt.Format("2 Jan 2006"))
		}
	case StatusPastDue:
		b.State, b.Severity, b.SuspendAt = BannerPastDue, SeverityWarning, suspendAt(sub, cfg)
		b.Message = "Your Owletly payment is overdue."
		if open != nil {
			b.Message = fmt.Sprintf("Invoice %s (%s) is overdue. Please pay it to keep your workspace running.", open.Number, amount())
		}
	case StatusTrialing:
		b.State, b.Severity, b.TrialEnd = BannerTrial, SeverityInfo, sub.TrialEnd
		if sub.CancelAtPeriodEnd {
			// BUG-0495: the owner ended the trial at its end date (or cancelled the card plan bought during it): the
			// trial does not continue, so the banner says so like any scheduled cancellation, never "choose a plan"
			b.State = BannerCancelScheduled
			switch {
			case sub.TrialEnd == nil:
				b.Message = "Your trial will not continue; the workspace then moves to the free plan."
			case sub.hasProviderSubscription():
				b.Message = fmt.Sprintf("Your trial runs until %s; your card plan is cancelled, so the workspace then moves to the free plan.",
					sub.TrialEnd.Format("2 Jan 2006"))
			default:
				b.Message = fmt.Sprintf("Your %s trial ends on %s and will not continue; the workspace then moves to the free plan.",
					sub.PlanCode, sub.TrialEnd.Format("2 Jan 2006"))
			}
		} else if sub.TrialEnd != nil {
			b.Message = fmt.Sprintf("You are trying %s until %s.", sub.PlanCode, sub.TrialEnd.Format("2 Jan 2006"))
			switch {
			case sub.hasProviderSubscription():
				// the plan is bought (BUG-0462): the card is charged when the trial ends, never "choose a plan"
				b.Message = fmt.Sprintf("Your trial runs until %s; your card plan starts then.", sub.TrialEnd.Format("2 Jan 2006"))
			case cfg.TrialReminderDays > 0 && !now.Before(sub.TrialEnd.Add(-time.Duration(cfg.TrialReminderDays)*24*time.Hour)):
				b.State, b.Severity = BannerTrialEnding, SeverityWarning
				b.Message = fmt.Sprintf("Your trial ends on %s. Choose a plan to keep every feature.", sub.TrialEnd.Format("2 Jan 2006"))
			}
		}
	case StatusCancelled:
		b.State, b.Severity = BannerCancelled, SeverityInfo
		b.Message = "Your paid plan has ended; you are on the free plan."
	default:
		switch {
		case open != nil && open.Kind == KindRenewal:
			b.State, b.Severity = BannerInvoiceDue, SeverityInfo
			b.Message = fmt.Sprintf("Invoice %s (%s) is due on %s.", open.Number, amount(), open.DueAt.Format("2 Jan 2006"))
		case sub.CancelAtPeriodEnd:
			b.State, b.Severity = BannerCancelScheduled, SeverityInfo
			b.Message = fmt.Sprintf("Your plan ends on %s.", sub.CurrentPeriodEnd.Format("2 Jan 2006"))
		}
	}
	if open != nil && open.needsAction() && sub.Status != StatusCancelled {
		// the card works but the issuer wants the owner to confirm the renewal (3-D Secure): say so, and send the
		// owner to the provider's page instead of "update your card"
		b.ActionURL, b.PayURL = open.ActionURL, open.ActionURL
		msg := fmt.Sprintf("Your bank needs you to confirm the card payment for invoice %s (%s). Open the secure Stripe page to confirm it; your card does not need to change.",
			open.Number, amount())
		switch b.State {
		case BannerSuspended:
			b.Message = msg + " Confirming it reactivates the workspace."
		case BannerGrace:
			b.Message = msg
			if b.SuspendAt != nil {
				b.Message += fmt.Sprintf(" Otherwise the workspace will be suspended on %s.", b.SuspendAt.Format("2 Jan 2006"))
			}
		case BannerPastDue:
			b.Message = msg
		default:
			b.State, b.Severity, b.Message = BannerInvoiceDue, SeverityWarning, msg
		}
	}
	if b.State == BannerNone {
		b.InvoiceID, b.PayURL, b.ActionURL, b.DueAt = nil, "", "", nil
	}
	return b
}

// --- entitlements --------------------------------------------------------------------------------------------

// entitlementsFor returns a plan's entitlements (status from the subscription).
func entitlementsFor(p Plan, status string) contracts.Entitlements {
	lim := map[string]int64{}
	for k, v := range p.Entitlements.Limits {
		lim[k] = v
	}
	mods := slices.Clone(p.Entitlements.Modules)
	slices.Sort(mods)
	return contracts.Entitlements{Plan: p.Code, Status: status, Modules: mods, Limits: lim}
}

// planChangeKind classifies a plan change for a owletly_managed subscription.
type planChangeKind int

const (
	changeNone      planChangeKind = iota // same plan
	changeImmediate                       // trial / free / cancelled: buy the new plan now (checkout)
	changeScheduled                       // paying customer: the new plan starts with the next cycle
)

// classifyChange decides how a owletly_managed plan change applies (proration policy: next cycle).
func classifyChange(sub Subscription, target string, freePlan string) planChangeKind {
	switch {
	case target == sub.PlanCode && sub.Status != StatusTrialing && sub.Status != StatusCancelled:
		return changeNone
	case sub.Status == StatusTrialing, sub.Status == StatusCancelled, sub.PlanCode == freePlan, sub.AmountMinor == 0:
		return changeImmediate
	}
	return changeScheduled
}
