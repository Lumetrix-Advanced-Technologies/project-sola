package config

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Platform-level credentials: Owletly's OWN accounts at external providers, held by Lumetrix, Owletly's sole owner
// (D-1675). They are read once at start from OWLETLY_<PROVIDER>_<FIELD> environment variables (D-1676: template
// deploy/prod/.env.example, validated by deploy/prod/gen-secrets.sh --check) and handed to the integrations hub
// (integrations.Hub.Platform / PlatformCredentials / Configured), which is where modules and adapters read them.
// They are never entered through the ops console and never stored in the database. Per-WORKSPACE credentials a
// merchant connects (their store tokens, page tokens, their own bKash / Nagad / SSLCommerz accounts, Stripe Connect
// accounts) are not platform credentials: the vault keeps those (ADR-0025, D-745). Values are never echoed in an
// error: only variable names.

// Providers whose platform credentials this section knows (Configured and the hub report these names).
const (
	ProviderMeta           = "meta"            // Owletly's Meta app (closer, live, pulse, connect's meta_catalog)
	ProviderStripe         = "stripe"          // the Lumetrix Stripe account (payments' Connect platform, billing's Flow A)
	ProviderBkash          = "bkash"           // Owletly's own bKash merchant account (billing's Flow A only)
	ProviderNagad          = "nagad"           // Owletly's own Nagad merchant account (billing's Flow A only, D-1120)
	ProviderSSLCommerz     = "sslcommerz"      // platform card contingency only (payments.bd_card_contingency)
	ProviderShopify        = "shopify"         // partner app
	ProviderWooCommerce    = "woocommerce"     // the master secret per-shop webhook secrets derive from
	ProviderDaraz          = "daraz"           // Daraz Open Platform app
	ProviderAmazon         = "amazon"          // SP-API application
	ProviderWhop           = "whop"            // Whop app
	ProviderGoogle         = "google"          // Google Cloud OAuth client (Merchant Center)
	ProviderAliExpress     = "aliexpress"      // AliExpress Open Platform app
	ProviderSMSSSLWireless = "sms_sslwireless" // SSL Wireless ISMS Plus (A2P aggregator, Bangladesh)
	ProviderSMSAlphaSMS    = "sms_alphasms"    // Alpha SMS (sms.net.bd)
	ProviderSMSTwilio      = "sms_twilio"      // Twilio Programmable Messaging (international route)
	ProviderSIP            = "sip"             // the SIP trunk of Owletly's voice calls (telephony, Q-8)
	ProviderVoiceGateway   = "voice_gateway"   // Owletly's voice gateway (services/telephony-gateway; telephony.gateway, beta A13)
)

// MetaApp is Owletly's one Meta app (OWLETLY_META_*): Facebook Login for Business, WhatsApp Embedded Signup, the
// webhooks of closer and live, the Conversions API, pulse's appsecret_proof and the catalog login. The environment
// holds the WHOLE app: the id and the secret are both required (an app half in the environment and half in the
// database could not be rotated from one place); the verify token is optional (only the webhook handshake needs it).
type MetaApp struct {
	AppID       string // OWLETLY_META_APP_ID (public; the login dialogs name it)
	AppSecret   string // OWLETLY_META_APP_SECRET (verifies X-Hub-Signature-256, signs appsecret_proof)
	VerifyToken string // OWLETLY_META_VERIFY_TOKEN (the GET hub.verify_token handshake; chosen by Owletly)
}

// StripeAccount is the Lumetrix Stripe account (OWLETLY_STRIPE_*): payments' Stripe Connect platform (Flow B) and
// billing's own charges (Flow A). Test keys (sk_test_, pk_test_) are refused in live mode.
type StripeAccount struct {
	SecretKey            string // OWLETLY_STRIPE_SECRET_KEY: sk_… or a restricted rk_… key
	PublishableKey       string // OWLETLY_STRIPE_PUBLISHABLE_KEY: pk_…
	WebhookSecret        string // OWLETLY_STRIPE_WEBHOOK_SECRET: whsec_… of POST /hooks/billing/stripe (comma separated during a rotation)
	ConnectWebhookSecret string // OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET: whsec_… of the Connect endpoint POST /hooks/payments/stripe
}

// Mode is the Stripe mode the secret key belongs to: live for sk_live_ / rk_live_ keys, test otherwise.
func (s StripeAccount) Mode() string {
	if strings.Contains(s.SecretKey, "_live_") {
		return "live"
	}
	return "test"
}

// BkashAccount is Owletly's own bKash merchant account (OWLETLY_BKASH_*; tokenized checkout).
type BkashAccount struct {
	AppKey     string // OWLETLY_BKASH_APP_KEY
	AppSecret  string // OWLETLY_BKASH_APP_SECRET
	Username   string // OWLETLY_BKASH_USERNAME
	Password   string // OWLETLY_BKASH_PASSWORD
	APIVersion string // OWLETLY_BKASH_API_VERSION: "" (v1.2.0-beta) | v1.2.0-beta | v2 (BUG-0501)
}

// NagadAccount is Owletly's own Nagad merchant account (OWLETLY_NAGAD_*). Each key is what the Nagad adapter parses
// (wallet keyDER): a PEM block, or the padded standard base64 of the key's DER on one line, so it fits an env file
// (`openssl pkey -in key.pem -outform DER | base64 -w0`) — never base64 of the PEM text. Validate parses both keys
// exactly as the adapter will, so a file that passes is never refused when the adapter is built.
type NagadAccount struct {
	MerchantID  string // OWLETLY_NAGAD_MERCHANT_ID
	PrivateKey  string // OWLETLY_NAGAD_PRIVATE_KEY (PKCS#8; secret)
	PGPublicKey string // OWLETLY_NAGAD_PG_PUBLIC_KEY (Nagad's X.509 public key)
}

// SSLCommerzStore is the platform's SSLCommerz store (OWLETLY_SSLCOMMERZ_*), the card contingency only.
type SSLCommerzStore struct {
	StoreID     string // OWLETLY_SSLCOMMERZ_STORE_ID
	StorePasswd string // OWLETLY_SSLCOMMERZ_STORE_PASSWD
}

// OAuthApp is Owletly's app at a platform that issues a client id and secret (Shopify, Daraz, Whop, Google,
// AliExpress). Daraz and AliExpress call them app key and app secret: the variables follow the platform's words.
type OAuthApp struct {
	ClientID     string
	ClientSecret string
}

// WhopApp is Owletly's Whop app (OWLETLY_WHOP_*): the OAuth client and the webhook signing secret Whop shows once
// when the webhook is created (ws_…; a Standard Webhooks whsec_… secret is accepted too, whop.md §7). Whop signs
// deliveries with that secret, not with the client secret, so without it connect refuses every Whop webhook; it is
// optional in the environment because the app works without webhooks (polling) until they are configured.
type WhopApp struct {
	OAuthApp
	WebhookSecret string // OWLETLY_WHOP_WEBHOOK_SECRET
}

// AmazonApp is Owletly's SP-API application (OWLETLY_AMAZON_*): the Solution Provider Portal application id and
// the Login with Amazon client.
type AmazonApp struct {
	AppID        string // OWLETLY_AMAZON_APP_ID (amzn1.sp.solution.…; the authorize URL names it)
	ClientID     string // OWLETLY_AMAZON_CLIENT_ID
	ClientSecret string // OWLETLY_AMAZON_CLIENT_SECRET
}

// WooCommerceApp is the master secret per-shop webhook secrets derive from (OWLETLY_WOOCOMMERCE_WEBHOOK_SECRET;
// woocommerce.md §10). WooCommerce has no app registration: a shop's own API keys are per workspace.
type WooCommerceApp struct {
	WebhookSecret string
}

// SMSAggregators are Owletly's accounts at the SMS routes (OWLETLY_SMS_<ROUTE>_*). The names are the ones
// integrations/messaging has always read (messaging.Env*: the transports are built from them directly); this
// section knows them for validation and presence.
type SMSAggregators struct {
	SSLWireless SMSSSLWireless
	AlphaSMS    SMSAlphaSMS
	Twilio      SMSTwilio
}

// SMSSSLWireless is SSL Wireless ISMS Plus.
type SMSSSLWireless struct {
	APIToken string // OWLETLY_SMS_SSLWIRELESS_API_TOKEN
	SID      string // OWLETLY_SMS_SSLWIRELESS_SID
}

// SMSAlphaSMS is Alpha SMS.
type SMSAlphaSMS struct {
	APIKey   string // OWLETLY_SMS_ALPHASMS_API_KEY
	SenderID string // OWLETLY_SMS_ALPHASMS_SENDER_ID (the approved masking sender id)
}

// SMSTwilio is Twilio.
type SMSTwilio struct {
	AccountSID string // OWLETLY_SMS_TWILIO_ACCOUNT_SID
	AuthToken  string // OWLETLY_SMS_TWILIO_AUTH_TOKEN
	From       string // OWLETLY_SMS_TWILIO_FROM (a number or sender id; or messaging's service SID, which messaging reads itself)
}

// SIPTrunk is the SIP trunk Owletly's AI voice calls leave through (OWLETLY_SIP_*; telephony, Q-8). The voice
// gateway's Asterisk logs in with it (deploy/voice/compose.voice.yml, beta A13); owletly-core reads and validates it so
// the one template holds every platform credential (D-1676) and ops shows whether a trunk is there.
type SIPTrunk struct {
	Host     string // OWLETLY_SIP_HOST (host[:port])
	Username string // OWLETLY_SIP_USERNAME
	Password string // OWLETLY_SIP_PASSWORD
}

// VoiceGateway is Owletly's own voice gateway (services/telephony-gateway, OWLETLY_VOICE_GATEWAY_*; beta A13): the
// telephony "gateway" adapter places calls through it for every workspace that has no gateway of its own (the hub
// hands these to the adapter, integrations.platformCredentialsFor). The gateway reads the same variables, so the key it
// accepts and the secret it signs results with are the ones core holds.
type VoiceGateway struct {
	URL           string // OWLETLY_VOICE_GATEWAY_URL (http://voice-gateway:8070 on the backend network)
	APIKey        string // OWLETLY_VOICE_GATEWAY_API_KEY (core's bearer key at the gateway)
	WebhookSecret string // OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET (signs the call results)
	CallerID      string // OWLETLY_VOICE_GATEWAY_CALLER_ID (the trunk number the customer sees; optional)
}

// PlatformCredentials are every platform-level credential (see the package comment above). The zero value is
// "nothing configured": every provider then runs the simulator (simulator mode) or reports integration_not_configured
// (live mode).
type PlatformCredentials struct {
	Meta        MetaApp
	Stripe      StripeAccount
	Bkash       BkashAccount
	Nagad       NagadAccount
	SSLCommerz  SSLCommerzStore
	Shopify     OAuthApp // OWLETLY_SHOPIFY_CLIENT_ID / CLIENT_SECRET
	WooCommerce WooCommerceApp
	Daraz       OAuthApp // OWLETLY_DARAZ_APP_KEY / APP_SECRET
	Amazon      AmazonApp
	Whop        WhopApp  // OWLETLY_WHOP_CLIENT_ID / CLIENT_SECRET / WEBHOOK_SECRET
	Google      OAuthApp // OWLETLY_GOOGLE_CLIENT_ID / CLIENT_SECRET
	AliExpress  OAuthApp // OWLETLY_ALIEXPRESS_APP_KEY / APP_SECRET
	SMS         SMSAggregators
	SIP         SIPTrunk
	Voice       VoiceGateway
}

// Credential field names of PlatformCredentials.Map (the adapters' own key words where the kinds agree:
// payment.CredSecretKey is "secret_key", channel.CredAppSecret "app_secret", ...).
const (
	FieldAppID                = "app_id"
	FieldAppKey               = "app_key"
	FieldAppSecret            = "app_secret"
	FieldVerifyToken          = "verify_token"
	FieldSecretKey            = "secret_key"
	FieldPublishableKey       = "publishable_key"
	FieldWebhookSecret        = "webhook_secret"
	FieldConnectWebhookSecret = "connect_webhook_secret"
	FieldUsername             = "username"
	FieldPassword             = "password"
	FieldAPIVersion           = "api_version"
	FieldMerchantID           = "merchant_id"
	FieldPrivateKey           = "private_key"
	FieldPGPublicKey          = "pg_public_key"
	FieldStoreID              = "store_id"
	FieldStorePasswd          = "store_passwd"
	FieldClientID             = "client_id"
	FieldClientSecret         = "client_secret"
	FieldAPIToken             = "api_token"
	FieldAPIKey               = "api_key"
	FieldSID                  = "sid"
	FieldSenderID             = "sender_id"
	FieldAccountSID           = "account_sid"
	FieldAuthToken            = "auth_token"
	FieldFrom                 = "from"
	FieldHost                 = "host"
	FieldBaseURL              = "base_url"
	FieldCallerID             = "caller_id"
)

// credField is one OWLETLY_<PROVIDER>_<FIELD> variable.
type credField struct {
	env      string
	key      string                             // the Map / Field name
	ptr      func(*PlatformCredentials) *string // where it lives
	optional bool                               // may be unset while the provider is configured
	public   bool                               // an identifier, not a secret: no dev-value check in live mode
	check    func(v string) error               // format check (every environment); never echoes v
}

// credProvider is one provider's variables. A provider is configured when every non-optional field is set; some
// but not all set is a configuration error (the variable names are reported).
type credProvider struct {
	name   string
	fields []credField
}

var (
	stripeSecretKeyRe  = regexp.MustCompile(`^(sk|rk)_(test|live)_[A-Za-z0-9]{8,}$`)
	stripePublishKeyRe = regexp.MustCompile(`^pk_(test|live)_[A-Za-z0-9]{8,}$`)
	stripeWebhookRe    = regexp.MustCompile(`^whsec_[A-Za-z0-9]{8,}$`)
	whopWebhookRe      = regexp.MustCompile(`^(ws_|whsec_)[A-Za-z0-9+/=_-]{8,}$`) // Whop's ws_… as shown, or a Standard Webhooks whsec_… (base64)
	metaAppIDRe        = regexp.MustCompile(`^[0-9]{5,32}$`)
	sipHostRe          = regexp.MustCompile(`^([A-Za-z0-9.-]+|\[[0-9A-Fa-f:.]+\])(:[0-9]{1,5})?$`) // host, IPv4 or [IPv6], optional :port
	voiceURLRe         = regexp.MustCompile(`^https?://[A-Za-z0-9.-]+(:[0-9]{1,5})?/?$`)           // the gateway's base URL, no path
	voiceSecretRe      = regexp.MustCompile(`^[\x21-\x7E]{32,256}$`)                               // openssl rand -hex 32
	callerIDRe         = regexp.MustCompile(`^\+?[0-9]{3,20}$`)
)

func matches(re *regexp.Regexp, want string) func(string) error {
	return func(v string) error {
		if !re.MatchString(v) {
			return errors.New(want)
		}
		return nil
	}
}

// stripeWebhookSecrets accepts one whsec_… or a comma-separated list of them (an overlap during a rotation).
func stripeWebhookSecrets(v string) error {
	for _, s := range strings.Split(v, ",") {
		if !stripeWebhookRe.MatchString(strings.TrimSpace(s)) {
			return errors.New("must be a whsec_… signing secret (comma separated during a rotation)")
		}
	}
	return nil
}

// nagadKeyDER is the Nagad adapter's key contract (wallet keyDER, which the adapter owner keeps; integrations
// TestPlatformNagadKeysParseAsTheAdapterDoes holds the two together): a PEM block, or the padded base64 of the DER
// in the standard alphabet (`openssl pkey -in key.pem -outform DER | base64 -w0`). Base64 of the PEM text, the URL
// alphabet, unpadded base64 or a PEM squeezed onto one line would be refused the first time the adapter is built, so
// they are refused here, before the deploy (deploy/prod/gen-secrets.sh nagad_key mirrors this with openssl). v is
// already trimmed; Go's decoder ignores line ends and nothing else.
const nagadKeyWant = "must be the key as a PEM block or the base64 of its DER on one line (openssl pkey -outform DER | base64 -w0; never base64 of the PEM text)"

func nagadKeyDER(v string) ([]byte, error) {
	if strings.HasPrefix(v, "-----") {
		b, _ := pem.Decode([]byte(v))
		if b == nil {
			return nil, errors.New(nagadKeyWant)
		}
		return b.Bytes, nil
	}
	der, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return nil, errors.New(nagadKeyWant)
	}
	return der, nil
}

// nagadPrivateKey parses OWLETLY_NAGAD_PRIVATE_KEY as the adapter does (wallet parsePrivateKey): an RSA key, PKCS#8
// first, then PKCS#1. Never echoes v.
func nagadPrivateKey(v string) error {
	der, err := nagadKeyDER(v)
	if err != nil {
		return err
	}
	if k, err := x509.ParsePKCS8PrivateKey(der); err == nil {
		if _, ok := k.(*rsa.PrivateKey); !ok {
			return errors.New(nagadKeyWant + ": not an RSA key")
		}
		return nil
	}
	if _, err := x509.ParsePKCS1PrivateKey(der); err != nil {
		return errors.New(nagadKeyWant + ": not an RSA private key (PKCS#8 or PKCS#1)")
	}
	return nil
}

// nagadPGPublicKey parses OWLETLY_NAGAD_PG_PUBLIC_KEY as the adapter does (wallet parsePublicKey): Nagad's RSA public
// key as X.509 SubjectPublicKeyInfo. Never echoes v.
func nagadPGPublicKey(v string) error {
	der, err := nagadKeyDER(v)
	if err != nil {
		return err
	}
	k, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return errors.New(nagadKeyWant + ": not an X.509 (SubjectPublicKeyInfo) public key")
	}
	if _, ok := k.(*rsa.PublicKey); !ok {
		return errors.New(nagadKeyWant + ": not an RSA key")
	}
	return nil
}

func bkashAPIVersion(v string) error {
	switch v {
	case "", "v1.2.0-beta", "v2":
		return nil
	}
	return errors.New("must be v1.2.0-beta or v2")
}

// providers is the table every operation of this section walks (parsing, validation, Map, Configured).
func providers() []credProvider {
	return []credProvider{
		{ProviderMeta, []credField{
			{env: "OWLETLY_META_APP_ID", key: FieldAppID, ptr: func(c *PlatformCredentials) *string { return &c.Meta.AppID }, public: true, check: matches(metaAppIDRe, "must be the numeric Meta app id")},
			{env: "OWLETLY_META_APP_SECRET", key: FieldAppSecret, ptr: func(c *PlatformCredentials) *string { return &c.Meta.AppSecret }},
			{env: "OWLETLY_META_VERIFY_TOKEN", key: FieldVerifyToken, ptr: func(c *PlatformCredentials) *string { return &c.Meta.VerifyToken }, optional: true},
		}},
		{ProviderStripe, []credField{
			{env: "OWLETLY_STRIPE_SECRET_KEY", key: FieldSecretKey, ptr: func(c *PlatformCredentials) *string { return &c.Stripe.SecretKey }, check: matches(stripeSecretKeyRe, "must be a Stripe secret (sk_…) or restricted (rk_…) key")},
			{env: "OWLETLY_STRIPE_PUBLISHABLE_KEY", key: FieldPublishableKey, ptr: func(c *PlatformCredentials) *string { return &c.Stripe.PublishableKey }, optional: true, public: true, check: matches(stripePublishKeyRe, "must be a Stripe publishable key (pk_…)")},
			{env: "OWLETLY_STRIPE_WEBHOOK_SECRET", key: FieldWebhookSecret, ptr: func(c *PlatformCredentials) *string { return &c.Stripe.WebhookSecret }, optional: true, check: stripeWebhookSecrets},
			{env: "OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET", key: FieldConnectWebhookSecret, ptr: func(c *PlatformCredentials) *string { return &c.Stripe.ConnectWebhookSecret }, optional: true, check: stripeWebhookSecrets},
		}},
		{ProviderBkash, []credField{
			{env: "OWLETLY_BKASH_APP_KEY", key: FieldAppKey, ptr: func(c *PlatformCredentials) *string { return &c.Bkash.AppKey }},
			{env: "OWLETLY_BKASH_APP_SECRET", key: FieldAppSecret, ptr: func(c *PlatformCredentials) *string { return &c.Bkash.AppSecret }},
			{env: "OWLETLY_BKASH_USERNAME", key: FieldUsername, ptr: func(c *PlatformCredentials) *string { return &c.Bkash.Username }},
			{env: "OWLETLY_BKASH_PASSWORD", key: FieldPassword, ptr: func(c *PlatformCredentials) *string { return &c.Bkash.Password }},
			{env: "OWLETLY_BKASH_API_VERSION", key: FieldAPIVersion, ptr: func(c *PlatformCredentials) *string { return &c.Bkash.APIVersion }, optional: true, public: true, check: bkashAPIVersion},
		}},
		{ProviderNagad, []credField{
			{env: "OWLETLY_NAGAD_MERCHANT_ID", key: FieldMerchantID, ptr: func(c *PlatformCredentials) *string { return &c.Nagad.MerchantID }, public: true},
			{env: "OWLETLY_NAGAD_PRIVATE_KEY", key: FieldPrivateKey, ptr: func(c *PlatformCredentials) *string { return &c.Nagad.PrivateKey }, check: nagadPrivateKey},
			{env: "OWLETLY_NAGAD_PG_PUBLIC_KEY", key: FieldPGPublicKey, ptr: func(c *PlatformCredentials) *string { return &c.Nagad.PGPublicKey }, public: true, check: nagadPGPublicKey},
		}},
		{ProviderSSLCommerz, []credField{
			{env: "OWLETLY_SSLCOMMERZ_STORE_ID", key: FieldStoreID, ptr: func(c *PlatformCredentials) *string { return &c.SSLCommerz.StoreID }, public: true},
			{env: "OWLETLY_SSLCOMMERZ_STORE_PASSWD", key: FieldStorePasswd, ptr: func(c *PlatformCredentials) *string { return &c.SSLCommerz.StorePasswd }},
		}},
		{ProviderShopify, []credField{
			{env: "OWLETLY_SHOPIFY_CLIENT_ID", key: FieldClientID, ptr: func(c *PlatformCredentials) *string { return &c.Shopify.ClientID }, public: true},
			{env: "OWLETLY_SHOPIFY_CLIENT_SECRET", key: FieldClientSecret, ptr: func(c *PlatformCredentials) *string { return &c.Shopify.ClientSecret }},
		}},
		{ProviderWooCommerce, []credField{
			{env: "OWLETLY_WOOCOMMERCE_WEBHOOK_SECRET", key: FieldWebhookSecret, ptr: func(c *PlatformCredentials) *string { return &c.WooCommerce.WebhookSecret }},
		}},
		{ProviderDaraz, []credField{
			{env: "OWLETLY_DARAZ_APP_KEY", key: FieldClientID, ptr: func(c *PlatformCredentials) *string { return &c.Daraz.ClientID }, public: true},
			{env: "OWLETLY_DARAZ_APP_SECRET", key: FieldClientSecret, ptr: func(c *PlatformCredentials) *string { return &c.Daraz.ClientSecret }},
		}},
		{ProviderAmazon, []credField{
			{env: "OWLETLY_AMAZON_APP_ID", key: FieldAppID, ptr: func(c *PlatformCredentials) *string { return &c.Amazon.AppID }, public: true},
			{env: "OWLETLY_AMAZON_CLIENT_ID", key: FieldClientID, ptr: func(c *PlatformCredentials) *string { return &c.Amazon.ClientID }, public: true},
			{env: "OWLETLY_AMAZON_CLIENT_SECRET", key: FieldClientSecret, ptr: func(c *PlatformCredentials) *string { return &c.Amazon.ClientSecret }},
		}},
		{ProviderWhop, []credField{
			{env: "OWLETLY_WHOP_CLIENT_ID", key: FieldClientID, ptr: func(c *PlatformCredentials) *string { return &c.Whop.ClientID }, public: true},
			{env: "OWLETLY_WHOP_CLIENT_SECRET", key: FieldClientSecret, ptr: func(c *PlatformCredentials) *string { return &c.Whop.ClientSecret }},
			{env: "OWLETLY_WHOP_WEBHOOK_SECRET", key: FieldWebhookSecret, ptr: func(c *PlatformCredentials) *string { return &c.Whop.WebhookSecret }, optional: true, check: matches(whopWebhookRe, "must be the ws_… webhook secret Whop shows (or a whsec_… Standard Webhooks secret)")},
		}},
		{ProviderGoogle, []credField{
			{env: "OWLETLY_GOOGLE_CLIENT_ID", key: FieldClientID, ptr: func(c *PlatformCredentials) *string { return &c.Google.ClientID }, public: true},
			{env: "OWLETLY_GOOGLE_CLIENT_SECRET", key: FieldClientSecret, ptr: func(c *PlatformCredentials) *string { return &c.Google.ClientSecret }},
		}},
		{ProviderAliExpress, []credField{
			{env: "OWLETLY_ALIEXPRESS_APP_KEY", key: FieldClientID, ptr: func(c *PlatformCredentials) *string { return &c.AliExpress.ClientID }, public: true},
			{env: "OWLETLY_ALIEXPRESS_APP_SECRET", key: FieldClientSecret, ptr: func(c *PlatformCredentials) *string { return &c.AliExpress.ClientSecret }},
		}},
		{ProviderSMSSSLWireless, []credField{
			{env: "OWLETLY_SMS_SSLWIRELESS_API_TOKEN", key: FieldAPIToken, ptr: func(c *PlatformCredentials) *string { return &c.SMS.SSLWireless.APIToken }},
			{env: "OWLETLY_SMS_SSLWIRELESS_SID", key: FieldSID, ptr: func(c *PlatformCredentials) *string { return &c.SMS.SSLWireless.SID }, public: true},
		}},
		{ProviderSMSAlphaSMS, []credField{
			{env: "OWLETLY_SMS_ALPHASMS_API_KEY", key: FieldAPIKey, ptr: func(c *PlatformCredentials) *string { return &c.SMS.AlphaSMS.APIKey }},
			{env: "OWLETLY_SMS_ALPHASMS_SENDER_ID", key: FieldSenderID, ptr: func(c *PlatformCredentials) *string { return &c.SMS.AlphaSMS.SenderID }, optional: true, public: true},
		}},
		{ProviderSMSTwilio, []credField{
			{env: "OWLETLY_SMS_TWILIO_ACCOUNT_SID", key: FieldAccountSID, ptr: func(c *PlatformCredentials) *string { return &c.SMS.Twilio.AccountSID }, public: true},
			{env: "OWLETLY_SMS_TWILIO_AUTH_TOKEN", key: FieldAuthToken, ptr: func(c *PlatformCredentials) *string { return &c.SMS.Twilio.AuthToken }},
			{env: "OWLETLY_SMS_TWILIO_FROM", key: FieldFrom, ptr: func(c *PlatformCredentials) *string { return &c.SMS.Twilio.From }, optional: true, public: true},
		}},
		{ProviderSIP, []credField{
			{env: "OWLETLY_SIP_HOST", key: FieldHost, ptr: func(c *PlatformCredentials) *string { return &c.SIP.Host }, public: true, check: matches(sipHostRe, "must be host, host:port or [ipv6]:port")},
			{env: "OWLETLY_SIP_USERNAME", key: FieldUsername, ptr: func(c *PlatformCredentials) *string { return &c.SIP.Username }, public: true},
			{env: "OWLETLY_SIP_PASSWORD", key: FieldPassword, ptr: func(c *PlatformCredentials) *string { return &c.SIP.Password }},
		}},
		{ProviderVoiceGateway, []credField{
			{env: "OWLETLY_VOICE_GATEWAY_URL", key: FieldBaseURL, ptr: func(c *PlatformCredentials) *string { return &c.Voice.URL }, public: true, check: matches(voiceURLRe, "must be the gateway's http(s)://host:port")},
			{env: "OWLETLY_VOICE_GATEWAY_API_KEY", key: FieldAPIKey, ptr: func(c *PlatformCredentials) *string { return &c.Voice.APIKey }, check: matches(voiceSecretRe, "must be at least 32 characters (openssl rand -hex 32)")},
			{env: "OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET", key: FieldWebhookSecret, ptr: func(c *PlatformCredentials) *string { return &c.Voice.WebhookSecret }, check: matches(voiceSecretRe, "must be at least 32 characters (openssl rand -hex 32)")},
			{env: "OWLETLY_VOICE_GATEWAY_CALLER_ID", key: FieldCallerID, ptr: func(c *PlatformCredentials) *string { return &c.Voice.CallerID }, optional: true, public: true, check: matches(callerIDRe, "must be a number (digits, an optional leading +)")},
		}},
	}
}

// legacyCredentialEnv maps the OWLETLY_CONNECT_* variables of the pre-D-1676 sealing flow (connect.set_app_credentials
// read the value the variable named in its input held, then sealed it) to the variable that holds the same credential
// now. They are NOT aliased: the sealing flow is gone (CRED-2) and nothing reads them, so a value left there configures
// nothing. For one release a set one is reported at start (DeprecatedCredentialVariables; the hub logs it) so an operator
// who kept the value in a container's environment moves it instead of wondering why the provider stays off.
// deploy/prod/gen-secrets.sh --check refuses the names outright in the server's .env.
var legacyCredentialEnv = map[string]string{
	"OWLETLY_CONNECT_META_APP_SECRET":            "OWLETLY_META_APP_SECRET",
	"OWLETLY_CONNECT_META_VERIFY_TOKEN":          "OWLETLY_META_VERIFY_TOKEN",
	"OWLETLY_CONNECT_SHOPIFY_SECRET":             "OWLETLY_SHOPIFY_CLIENT_SECRET",
	"OWLETLY_CONNECT_DARAZ_SECRET":               "OWLETLY_DARAZ_APP_SECRET",
	"OWLETLY_CONNECT_AMZ_SECRET":                 "OWLETLY_AMAZON_CLIENT_SECRET",
	"OWLETLY_CONNECT_AMZ_EXTRA":                  "OWLETLY_AMAZON_APP_ID", // the application id, Amazon's one secret extra; a public identifier now
	"OWLETLY_CONNECT_WOOCOMMERCE_WEBHOOK_SECRET": "OWLETLY_WOOCOMMERCE_WEBHOOK_SECRET",
}

// DeprecatedCredentialVariables lists, sorted, every retired OWLETLY_CONNECT_* variable lookup finds set (not blank),
// each with the variable that replaced it: "OWLETLY_CONNECT_META_APP_SECRET (use OWLETLY_META_APP_SECRET)". Names
// only, never values; nil when none is set.
func DeprecatedCredentialVariables(lookup func(string) (string, bool)) []string {
	var out []string
	for old, now := range legacyCredentialEnv {
		if v, ok := lookup(old); ok && strings.TrimSpace(v) != "" {
			out = append(out, old+" (use "+now+")")
		}
	}
	sort.Strings(out)
	return out
}

// CredentialProviders lists every provider name this section knows (sorted).
func CredentialProviders() []string {
	out := make([]string, 0, len(providers()))
	for _, p := range providers() {
		out = append(out, p.name)
	}
	sort.Strings(out)
	return out
}

// CredentialEnvNames lists every OWLETLY_<PROVIDER>_<FIELD> variable this section reads (sorted; the env template
// and gen-secrets.sh --check are kept in step with it).
func CredentialEnvNames() []string {
	var out []string
	for _, p := range providers() {
		for _, f := range p.fields {
			out = append(out, f.env)
		}
	}
	sort.Strings(out)
	return out
}

// credentialsFromLookup reads every variable (trimmed; an unset or blank variable is "").
func credentialsFromLookup(lookup func(string) (string, bool)) PlatformCredentials {
	var c PlatformCredentials
	for _, p := range providers() {
		for _, f := range p.fields {
			if v, ok := lookup(f.env); ok {
				*f.ptr(&c) = strings.TrimSpace(v)
			}
		}
	}
	return c
}

func (c PlatformCredentials) provider(name string) (credProvider, bool) {
	for _, p := range providers() {
		if p.name == name {
			return p, true
		}
	}
	return credProvider{}, false
}

// Configured reports whether provider has every required variable set. An unknown provider is never configured.
func (c PlatformCredentials) Configured(provider string) bool {
	p, ok := c.provider(provider)
	if !ok {
		return false
	}
	for _, f := range p.fields {
		if !f.optional && *f.ptr(&c) == "" {
			return false
		}
	}
	return true
}

// ConfiguredProviders lists the providers that are configured (sorted; what the start-up log and ops report).
func (c PlatformCredentials) ConfiguredProviders() []string {
	var out []string
	for _, p := range providers() {
		if c.Configured(p.name) {
			out = append(out, p.name)
		}
	}
	sort.Strings(out)
	return out
}

// CredentialVariable is one OWLETLY_<PROVIDER>_<FIELD> variable as ops may describe it: its name, field, whether it is
// set, whether the provider is configured without it and whether it is a public identifier. Never its value.
type CredentialVariable struct {
	Env      string `json:"env"`
	Key      string `json:"key"`
	Set      bool   `json:"set"`
	Optional bool   `json:"optional"`
	Public   bool   `json:"public"`
}

// Variables lists provider's variables in template order (set or not), or nil for an unknown provider. Ops shows
// presence from it; Map gives the values to the modules.
func (c PlatformCredentials) Variables(provider string) []CredentialVariable {
	p, ok := c.provider(provider)
	if !ok {
		return nil
	}
	out := make([]CredentialVariable, 0, len(p.fields))
	for _, f := range p.fields {
		out = append(out, CredentialVariable{Env: f.env, Key: f.key, Set: *f.ptr(&c) != "", Optional: f.optional, Public: f.public})
	}
	return out
}

// Map returns provider's set fields by field name (Field* constants), or nil when the provider is not configured.
// The map is a copy: callers may merge it into an adapter's credentials.
func (c PlatformCredentials) Map(provider string) map[string]string {
	if !c.Configured(provider) {
		return nil
	}
	return c.SetValues(provider)
}

// SetValues returns provider's set fields by field name whether or not the provider is configured (nil for an
// unknown provider). Ops derives its hints from it, so a half-set provider shows which value is there besides which
// variable is missing; adapters read Map, which is nil until the provider is whole.
func (c PlatformCredentials) SetValues(provider string) map[string]string {
	p, ok := c.provider(provider)
	if !ok {
		return nil
	}
	out := map[string]string{}
	for _, f := range p.fields {
		if v := *f.ptr(&c); v != "" {
			out[f.key] = v
		}
	}
	return out
}

// devLookingPrefixes and devLookingParts mark values that belong to a sandbox, a test or a template, never to a
// live platform account.
var (
	devLookingPrefixes = []string{"dev-", "dev_", "test", "sandbox", "dummy", "fake", "sample", "changeme", "change-me", "change_me", "placeholder", "your-", "your_", "<", "xxx"}
	devLookingParts    = []string{"insecure", "example", "changeme", "change-me", "placeholder", "_test_"}
)

// looksDev reports a value that belongs to a sandbox, a test or a template (sk_test_…, "test-app-secret",
// "changeme", "dev-only-…", an unfilled "<your key>").
func looksDev(v string) bool {
	l := strings.ToLower(strings.TrimSpace(v))
	for _, p := range devLookingPrefixes {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	for _, p := range devLookingParts {
		if strings.Contains(l, p) {
			return true
		}
	}
	return false
}

// Validate checks every set variable's format and each provider's completeness (a provider is all or nothing, so a
// half-set account never half-works), and with live true (OWLETLY_ENV=prod in live mode) refuses sandbox, test and
// template values: Stripe test keys, values that start with test / sandbox / dummy / dev-, templates left unfilled.
// Errors name variables, never values.
func (c PlatformCredentials) Validate(live bool) error {
	var errs []error
	for _, p := range providers() {
		var set, missing []string
		for _, f := range p.fields {
			v := *f.ptr(&c)
			if v == "" {
				if !f.optional {
					missing = append(missing, f.env)
				}
				continue
			}
			set = append(set, f.env)
			if f.check != nil {
				if err := f.check(v); err != nil {
					errs = append(errs, fmt.Errorf("%s %v", f.env, err))
				}
			}
			if live && !f.public && looksDev(v) {
				errs = append(errs, fmt.Errorf("%s holds a test, sandbox or template value; refused with OWLETLY_ENV=prod in live mode", f.env))
			}
		}
		if len(set) > 0 && len(missing) > 0 {
			errs = append(errs, fmt.Errorf("%s: set %s too (a provider's credentials are all or nothing), or unset %s",
				p.name, strings.Join(missing, ", "), strings.Join(set, ", ")))
		}
	}
	if live && c.Stripe.SecretKey != "" && c.Stripe.Mode() != "live" {
		errs = append(errs, errors.New("OWLETLY_STRIPE_SECRET_KEY is a test key; live mode needs the live key (sk_live_… / rk_live_…)"))
	}
	if live && c.Stripe.PublishableKey != "" && !strings.HasPrefix(c.Stripe.PublishableKey, "pk_live_") {
		errs = append(errs, errors.New("OWLETLY_STRIPE_PUBLISHABLE_KEY is a test key; live mode needs pk_live_…"))
	}
	return errors.Join(errs...)
}
