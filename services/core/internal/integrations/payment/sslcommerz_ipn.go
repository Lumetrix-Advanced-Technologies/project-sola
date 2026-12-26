package payment

import (
	"context"
	"crypto/md5" //nolint:gosec // SSLCommerz's IPN verify_sign scheme is MD5; it is a cheap filter, never proof (D-057)
	"crypto/subtle"
	"encoding/hex"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// --- notifications -------------------------------------------------------------------------------------------------

// sslVerifySign computes SSLCommerz's verify_sign over the fields listed in verify_key (§5.4.1, from the official
// library): every listed key PRESENT in the post with its posted value (the library skips a listed key the post does
// not carry; review 2026-12-03 — signing it as "key=" refused genuine IPNs), plus store_passwd = md5(store password),
// sorted by key, joined as key=value with "&" (values not URL-encoded), MD5 hex.
func sslVerifySign(form url.Values, storePasswd string) string {
	keys := map[string]string{}
	for _, k := range strings.Split(form.Get("verify_key"), ",") {
		if k = strings.TrimSpace(k); k != "" && k != "store_passwd" && form.Has(k) {
			keys[k] = form.Get(k)
		}
	}
	pw := md5.Sum([]byte(storePasswd)) //nolint:gosec // SSLCommerz's scheme
	keys["store_passwd"] = hex.EncodeToString(pw[:])
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	parts := make([]string, len(names))
	for i, k := range names {
		parts[i] = k + "=" + keys[k]
	}
	sum := md5.Sum([]byte(strings.Join(parts, "&"))) //nolint:gosec // SSLCommerz's scheme
	return hex.EncodeToString(sum[:])
}

// SSLCommerzIPNTranID reads the tran_id of an IPN body (routing only; nothing else in it is trusted).
func SSLCommerzIPNTranID(body []byte) string {
	q, err := url.ParseQuery(string(body))
	if err != nil {
		return ""
	}
	t := strings.TrimSpace(q.Get("tran_id"))
	if _, ok := ParseSSLCommerzTranID(t); !ok {
		return ""
	}
	return t
}

// ParseWebhook implements Provider for the IPN (a form POST, §5.4). The verify_sign is checked BEFORE anything is
// used (a missing or wrong signature, or another store's store_id → 401) — and even then the event is only a hint:
// Verified false, NextStep retrieve (the owner pulls Retrieve, D-057).
func (p *sslcommerzProvider) ParseWebhook(in WebhookInput) (Event, error) {
	form, err := url.ParseQuery(string(in.Body))
	if err != nil || len(in.Body) == 0 {
		return Event{}, apperr.BadRequest("invalid_payload", "sslcommerz: the IPN must be a form-encoded body")
	}
	sig := strings.ToLower(strings.TrimSpace(form.Get("verify_sign")))
	if sig == "" || strings.TrimSpace(form.Get("verify_key")) == "" {
		return Event{}, ErrInvalidSignature.WithMessage("sslcommerz: unsigned IPN")
	}
	if subtle.ConstantTimeCompare([]byte(sig), []byte(sslVerifySign(form, p.storePasswd))) != 1 {
		return Event{}, ErrInvalidSignature.WithMessage("sslcommerz: IPN signature mismatch")
	}
	if sid := strings.TrimSpace(form.Get("store_id")); sid != "" && sid != p.storeID {
		return Event{}, ErrInvalidSignature.WithMessage("sslcommerz: IPN for another store")
	}
	return sslcommerzHint(p.mode, form, p.clk.Now())
}

// sslcommerzHint turns IPN fields into an unverified hint for tran_id (the simulator reuses it).
func sslcommerzHint(mode string, form url.Values, now time.Time) (Event, error) {
	tranID := strings.TrimSpace(form.Get("tran_id"))
	if _, ok := ParseSSLCommerzTranID(tranID); !ok {
		return Event{}, apperr.BadRequest("invalid_payload", "sslcommerz: tran_id is missing or not an Owletly transaction")
	}
	st := strings.ToUpper(strings.TrimSpace(form.Get("status")))
	ev := Event{Type: EventPaymentFailed, ProviderType: "ipn." + truncateStr(strings.ToLower(st), 20), Provider: NameSSLCommerz, Mode: mode,
		Verified: false, NextStep: NextStepRetrieve, CreatedAt: now, AttemptID: tranID, PaymentID: tranID,
		Reference: truncateStr(form.Get("value_a"), 100), Status: StatusFailed}
	switch st {
	case "VALID", "VALIDATED":
		ev.Type, ev.Status = EventPaymentSucceeded, StatusCaptured
	case "CANCELLED":
		ev.FailureCode = "customer_cancelled"
	case "EXPIRED", "UNATTEMPTED":
		ev.Type, ev.Status = EventPaymentExpired, StatusExpired
	case "FAILED":
		ev.FailureCode = "declined"
	default:
		ev.Type, ev.Status = EventPaymentAuthorised, StatusRequiresAction
	}
	return ev, nil
}

// ListSettlements implements Provider: no settlement API (merchant panel "Accounting"; books reconciles the bank).
func (p *sslcommerzProvider) ListSettlements(context.Context, SettlementQuery) ([]Settlement, error) {
	return nil, notSupported(NameSSLCommerz, "settlement reports")
}

// CreateCustomer implements Provider (not supported: Flow B only).
func (p *sslcommerzProvider) CreateCustomer(context.Context, CustomerRequest) (Customer, error) {
	return Customer{}, notSupported(NameSSLCommerz, "customers")
}

// UpdateCustomer implements Provider (not supported).
func (p *sslcommerzProvider) UpdateCustomer(context.Context, UpdateCustomerRequest) (Customer, error) {
	return Customer{}, notSupported(NameSSLCommerz, "customers")
}

// CreateSubscriptionCheckout implements Provider (not supported: Owletly's subscriptions never use a merchant's store).
func (p *sslcommerzProvider) CreateSubscriptionCheckout(context.Context, SubscriptionCheckoutRequest) (Attempt, error) {
	return Attempt{}, notSupported(NameSSLCommerz, "subscriptions")
}

// RetrieveSubscription implements Provider (not supported).
func (p *sslcommerzProvider) RetrieveSubscription(context.Context, string) (Subscription, error) {
	return Subscription{}, notSupported(NameSSLCommerz, "subscriptions")
}

// CancelSubscription implements Provider (not supported).
func (p *sslcommerzProvider) CancelSubscription(context.Context, CancelSubscriptionRequest) (Subscription, error) {
	return Subscription{}, notSupported(NameSSLCommerz, "subscriptions")
}

// CustomerPortal implements Provider (not supported).
func (p *sslcommerzProvider) CustomerPortal(context.Context, PortalRequest) (PortalSession, error) {
	return PortalSession{}, notSupported(NameSSLCommerz, "customer portal")
}
