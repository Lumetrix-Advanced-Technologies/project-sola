package payment

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/money"
)

// AccountRequest creates a connected account for a merchant: the merchant's OWN full Stripe account (Standard
// equivalent, D-587; see MerchantOwnedController).
type AccountRequest struct {
	IdempotencyKey string            `json:"idempotency_key"`
	TenantID       uuid.UUID         `json:"tenant_id"`
	Reference      string            `json:"reference"`
	Country        string            `json:"country"` // ISO 3166-1 alpha-2
	Email          string            `json:"email,omitempty"`
	BusinessName   string            `json:"business_name,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// AccountController is who carries what for a connected account (Stripe's Accounts v1 controller properties).
type AccountController struct {
	// LossesPayments: "stripe" = Stripe bears what the account cannot pay back (negative balances, fraud and dispute
	// losses); "application" = the platform (the team's Stripe account, held by Lumetrix) does.
	LossesPayments string `json:"losses_payments,omitempty"`
	// FeesPayer: "account" = the merchant pays Stripe's fees itself; "application…" = the platform does.
	FeesPayer string `json:"fees_payer,omitempty"`
	// RequirementCollection: "stripe" = Stripe collects and verifies the merchant's KYC (Owletly never sees it).
	RequirementCollection string `json:"requirement_collection,omitempty"`
	// DashboardType: "full" = the merchant logs into its own full Stripe Dashboard; "express" | "none" otherwise.
	DashboardType string `json:"dashboard_type,omitempty"`
}

// MerchantOwnedController is the only configuration Owletly creates or charges on (founders' rule D-587, BUG-0565):
// the Standard mapping — the merchant holds its own full Stripe account, pays Stripe's fees, is the seller and
// bears refunds and disputes from its own balance, and Stripe (never the platform) bears what that balance cannot
// cover.
var MerchantOwnedController = AccountController{LossesPayments: "stripe", FeesPayer: "account", RequirementCollection: "stripe", DashboardType: "full"}

// Account is a connected account's onboarding state.
type Account struct {
	ID               string   `json:"id"`
	Country          string   `json:"country,omitempty"`
	Email            string   `json:"email,omitempty"`
	DefaultCurrency  string   `json:"default_currency,omitempty"`
	ChargesEnabled   bool     `json:"charges_enabled"`
	PayoutsEnabled   bool     `json:"payouts_enabled"`
	DetailsSubmitted bool     `json:"details_submitted"`
	CurrentlyDue     []string `json:"currently_due,omitempty"`
	// Type is Stripe's derived account type: "standard" (created with the Standard controller values, or a merchant's
	// existing account connected by OAuth), "express", "custom" or "none" (a configuration matching no legacy type).
	Type string `json:"type,omitempty"`
	// Controller is nil when the provider did not report it (an account the platform does not control reports none).
	Controller *AccountController `json:"controller,omitempty"`
}

// MerchantOwned reports whether the account is the merchant's own full Stripe account with no platform liability
// (D-587): the Standard controller values, or Stripe's type "standard". Anything else — Express or Custom, a
// configuration where the platform carries losses or fees, or an account whose configuration is unknown — is
// refused for charges (fail closed).
func (a Account) MerchantOwned() bool {
	if a.Controller != nil && (a.Controller.LossesPayments != "" || a.Controller.DashboardType != "") {
		return *a.Controller == MerchantOwnedController
	}
	return a.Type == "standard"
}

// Ready reports whether the account can take charges: charges enabled at the provider and merchant-owned.
func (a Account) Ready() bool { return a.ChargesEnabled && a.MerchantOwned() }

// AccountLinkRequest asks for a hosted onboarding link.
type AccountLinkRequest struct {
	AccountID  string `json:"account_id"`
	RefreshURL string `json:"refresh_url"`
	ReturnURL  string `json:"return_url"`
}

// AccountLink is a short-lived onboarding URL.
type AccountLink struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Accounts is implemented by providers with connected accounts (Capabilities.Connect): merchant onboarding for
// Flow B. Calls are made with the PLATFORM credentials (no connected account set).
type Accounts interface {
	CreateAccount(ctx context.Context, req AccountRequest) (Account, error)
	AccountLink(ctx context.Context, req AccountLinkRequest) (AccountLink, error)
	RetrieveAccount(ctx context.Context, id string) (Account, error)
}

// ProviderInvoice is a provider-managed subscription invoice as the provider reports it (Flow A; pulled to verify a
// webhook, D-057).
type ProviderInvoice struct {
	ID             string        `json:"id"`
	CustomerID     string        `json:"customer_id,omitempty"`
	SubscriptionID string        `json:"subscription_id,omitempty"`
	Status         string        `json:"status"` // draft | open | paid | void | uncollectible
	AmountDue      *money.Amount `json:"amount_due,omitempty"`
	// HostedURL is the provider's hosted invoice page: the customer pays there and, when the issuer asks for it,
	// confirms the payment (3-D Secure). Never card data.
	HostedURL string `json:"hosted_url,omitempty"`
	// ActionRequired: the invoice's payment waits for the customer (Stripe: its PaymentIntent is requires_action).
	ActionRequired bool              `json:"action_required"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// InvoiceRetriever is implemented by providers that manage subscription invoices themselves (Stripe Billing and
// its simulator): billing pulls an invoice before acting on an invoice event that carries a link (D-057).
type InvoiceRetriever interface {
	RetrieveInvoice(ctx context.Context, id string) (ProviderInvoice, error)
}

// AsInvoiceRetriever returns p's invoice retrieval when it has it (Recurring providers only).
func AsInvoiceRetriever(p Provider) (InvoiceRetriever, bool) {
	r, ok := p.(InvoiceRetriever)
	return r, ok && p.Capabilities().Recurring
}

// WebhookSubscriber is implemented by providers whose notifications must be subscribed to once (bKash's IPN over AWS
// SNS): ConfirmWebhookSubscription confirms the subscription an EventWebhookSubscription event (from this provider's
// ParseWebhook, so verified) asks for. Added 2026-12-18 (BUG-0501).
type WebhookSubscriber interface {
	ConfirmWebhookSubscription(ctx context.Context, ev Event) error
}

// HeldSubscription is a signed subscription confirmation for a topic the owner does not trust yet (bKash's IPN: bKash's
// support sets IPN up, which sends the confirmation, often before the merchant has the topic ARN to enter). The owner
// keeps it and confirms it (ConfirmWebhookSubscription with ConfirmURL) once the merchant saves that topic, within
// SNSConfirmTTL of SentAt. Added 2026-12-19 (BUG-0501).
type HeldSubscription struct {
	Topic      string    // the topic it subscribes the listener to
	ConfirmURL string    // the provider's confirmation URL (checked: an SNS host, for Topic)
	MessageID  string    // the provider's message id
	SentAt     time.Time // the provider's timestamp
}

// SubscriptionHolder is implemented by WebhookSubscribers whose subscription confirmation can be verified before its
// topic is trusted (bKash). HoldSubscription checks its signature, age and confirmation URL WITHOUT the topic pin and
// returns it; it confirms nothing and trusts nothing else. Anything but a subscription confirmation is
// ErrInvalidSignature. Added 2026-12-19 (BUG-0501).
type SubscriptionHolder interface {
	HoldSubscription(ctx context.Context, in WebhookInput) (HeldSubscription, error)
}

// AsAccounts returns p's connected-account operations when it has them.
func AsAccounts(p Provider) (Accounts, bool) {
	a, ok := p.(Accounts)
	return a, ok && p.Capabilities().Connect
}
