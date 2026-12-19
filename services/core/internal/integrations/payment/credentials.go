package payment

import (
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
)

// Credential keys (the map handed to Hub.Payment comes from the owning module's settings: per-tenant
// merchant credentials for payments, the team's platform credentials for billing). Secret values are marked
// secret in those settings schemas and only shown masked.
const (
	CredSecretKey     = "secret_key"     // Stripe secret or restricted key (sk_test_…, rk_live_…)
	CredWebhookSecret = "webhook_secret" // Stripe endpoint secret(s) whsec_…; comma-separated during rotation
	CredAccountID     = "account_id"     // Stripe connected account acct_… (Flow B direct charges)
	CredAPIVersion    = "api_version"    // Stripe-Version override (setting; default StripeAPIVersion); bKash: v1.2.0-beta (default) | v2
	CredIPNTopicARN   = "ipn_topic_arn"  // bKash: the AWS SNS topic its IPN comes from (arn:aws:sns:…); "" = IPN refused
	CredBaseURL       = "base_url"       // endpoint override (sandbox, tests)
	CredMode          = "mode"           // bKash: test (default) | live
	CredAppKey        = "app_key"        // bKash
	CredAppSecret     = "app_secret"     // bKash
	CredUsername      = "username"       // bKash
	CredPassword      = "password"       // bKash
	CredLiveEnabled   = "live_enabled"   // "true" allows live credentials (ADR-0021 gate)
)

// secretKeys are masked by Masked / MaskCredentials.
var secretKeys = []string{CredSecretKey, CredWebhookSecret, CredAppKey, CredAppSecret, CredPassword, CredMerchantPrivateKey, CredStorePasswd}

// SecretKeys lists the credential keys whose values are secret (settings schemas mark them writeOnly/secret).
func SecretKeys() []string { return slices.Clone(secretKeys) }

// IsSecretKey reports whether credential key k holds a secret.
func IsSecretKey(k string) bool { return slices.Contains(secretKeys, k) }

// Credentials is the typed view of a payment adapter's credential map. It never prints its secrets: fmt verbs
// and slog render the masked form.
type Credentials struct {
	SecretKey      string
	WebhookSecrets []string
	AccountID      string
	APIVersion     string
	BaseURL        string
	Mode           string
	AppKey         string
	AppSecret      string
	Username       string
	Password       string
	IPNTopicARN    string
	LiveEnabled    bool
}

// ParseCredentials reads a credential map (values trimmed; unknown keys ignored).
func ParseCredentials(m map[string]string) Credentials {
	get := func(k string) string { return strings.TrimSpace(m[k]) }
	c := Credentials{
		SecretKey: get(CredSecretKey), AccountID: get(CredAccountID), APIVersion: get(CredAPIVersion),
		BaseURL: strings.TrimRight(get(CredBaseURL), "/"), Mode: strings.ToLower(get(CredMode)),
		AppKey: get(CredAppKey), AppSecret: get(CredAppSecret), Username: get(CredUsername), Password: get(CredPassword),
		IPNTopicARN: get(CredIPNTopicARN),
	}
	for _, s := range strings.Split(get(CredWebhookSecret), ",") {
		if s = strings.TrimSpace(s); s != "" {
			c.WebhookSecrets = append(c.WebhookSecrets, s)
		}
	}
	c.LiveEnabled, _ = strconv.ParseBool(get(CredLiveEnabled))
	return c
}

// Map renders the credentials back to a map (empty values omitted).
func (c Credentials) Map() map[string]string {
	out := map[string]string{}
	set := func(k, v string) {
		if v != "" {
			out[k] = v
		}
	}
	set(CredSecretKey, c.SecretKey)
	set(CredWebhookSecret, strings.Join(c.WebhookSecrets, ","))
	set(CredAccountID, c.AccountID)
	set(CredAPIVersion, c.APIVersion)
	set(CredBaseURL, c.BaseURL)
	set(CredMode, c.Mode)
	set(CredAppKey, c.AppKey)
	set(CredAppSecret, c.AppSecret)
	set(CredUsername, c.Username)
	set(CredPassword, c.Password)
	set(CredIPNTopicARN, c.IPNTopicARN)
	if c.LiveEnabled {
		out[CredLiveEnabled] = "true"
	}
	return out
}

// Masked returns the credentials for display: secrets masked (last 4 kept), ids and flags clear.
func (c Credentials) Masked() map[string]string { return MaskCredentials(c.Map()) }

// String implements fmt.Stringer with masked secrets.
func (c Credentials) String() string {
	m := c.Masked()
	keys := slices.Sorted(maps.Keys(m))
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+m[k])
	}
	return "payment.Credentials{" + strings.Join(parts, " ") + "}"
}

// GoString keeps %#v masked too.
func (c Credentials) GoString() string { return c.String() }

// Format makes every fmt verb (%v, %+v, %s, %q, %#v) render the masked form.
func (c Credentials) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(c.String())) }

// LogValue implements slog.LogValuer (masked).
func (c Credentials) LogValue() slog.Value {
	m := c.Masked()
	attrs := make([]slog.Attr, 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		attrs = append(attrs, slog.String(k, m[k]))
	}
	return slog.GroupValue(attrs...)
}

// MaskCredentials masks the secret values of a raw credential map (ops display, logs). Non-secret values
// (account ids, mode, base URL, flags) are kept.
func MaskCredentials(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		if IsSecretKey(k) {
			if k == CredWebhookSecret {
				var ms []string
				for _, s := range strings.Split(v, ",") {
					ms = append(ms, ikit.Mask(strings.TrimSpace(s)))
				}
				out[k] = strings.Join(ms, ",")
				continue
			}
			out[k] = ikit.Mask(v)
			continue
		}
		out[k] = v
	}
	return out
}
