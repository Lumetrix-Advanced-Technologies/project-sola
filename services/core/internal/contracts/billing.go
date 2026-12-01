// Owned by module billing. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/sola/core/internal/platform/money"
)

// Billing is Flow A of ADR-0021: a merchant (tenant) pays SOLA for its subscription. The rail follows the
// tenant's country pack: BD tenants pay a BDT invoice by bKash into the team's bKash merchant account with
// Sola-run dunning (collection "sola_managed"); other tenants pay through Stripe Billing on the team's Stripe
// account (collection "provider_managed"). One summary hides both. Non-payment ends in the existing
// tenant_suspended path (ops), never in an ad-hoc check in another module.

// Subscription statuses.
const (
	SubscriptionNone      = "none"      // no subscription (internal or comped workspace)
	SubscriptionTrialing  = "trialing"  // in the free trial
	SubscriptionActive    = "active"    // paid up
	SubscriptionPastDue   = "past_due"  // a renewal failed; dunning in progress
	SubscriptionGrace     = "grace"     // the last reminder went out; suspension follows when grace ends
	SubscriptionSuspended = "suspended" // dunning exhausted; the workspace is suspended
	SubscriptionCancelled = "cancelled" // ended (by the merchant or by Sola)
)

// Collection methods.
const (
	CollectionSolaManaged     = "sola_managed"     // billing issues invoices + pay links and runs dunning (bKash rail)
	CollectionProviderManaged = "provider_managed" // the provider renews and retries (Stripe Billing); billing mirrors verified webhooks
)

// Billing intervals.
const (
	BillingMonthly = "month"
	BillingYearly  = "year"
)

// SubscriptionSummary is a tenant's subscription as other modules and the console see it.
type SubscriptionSummary struct {
	Plan              string       `json:"plan"`       // plan code (mirrors platform.tenants.plan)
	Status            string       `json:"status"`     // Subscription*
	Rail              string       `json:"rail"`       // countrypack.RailBkash | countrypack.RailStripe ("" when none)
	Collection        string       `json:"collection"` // CollectionSolaManaged | CollectionProviderManaged
	Currency          string       `json:"currency"`   // billing currency (countrypack BillingCurrency)
	Amount            money.Amount `json:"amount"`     // price per interval
	Interval          string       `json:"interval"`   // BillingMonthly | BillingYearly
	CurrentPeriodEnd  *time.Time   `json:"current_period_end,omitempty"`
	TrialEnd          *time.Time   `json:"trial_end,omitempty"`
	CancelAtPeriodEnd bool         `json:"cancel_at_period_end"`
	PastDueSince      *time.Time   `json:"past_due_since,omitempty"`
	// LegalIssuer is the legal entity that issues the tax invoice for this rail (from billing's settings; entity
	// names appear only here and on invoices / settlement accounts, ADR-0021 context).
	LegalIssuer string `json:"legal_issuer"`
}

// Entitlements are what the tenant's plan allows.
type Entitlements struct {
	Plan    string   `json:"plan"`
	Status  string   `json:"status"`  // the subscription status the entitlements derive from
	Modules []string `json:"modules"` // module ids the plan includes
	// Limits are plan quotas keyed by billing-defined names ("users", "orders_per_month", ...); a key that is
	// absent means unlimited.
	Limits map[string]int64 `json:"limits"`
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

// Billing is provided by billing.
type Billing interface {
	// Subscription returns the tenant's subscription summary (Status SubscriptionNone when it has none).
	Subscription(ctx context.Context, tenantID uuid.UUID) (SubscriptionSummary, error)
	// Entitlements returns the modules and limits the tenant's plan allows.
	Entitlements(ctx context.Context, tenantID uuid.UUID) (Entitlements, error)
}
