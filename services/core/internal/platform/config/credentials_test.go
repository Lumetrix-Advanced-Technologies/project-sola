package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// nagadTestKeys is a throwaway RSA pair in the forms the Nagad adapter reads (wallet keyDER): the private key as
// PKCS#8 DER, the public key as SubjectPublicKeyInfo DER. Generated once per test binary; never a real key.
var nagadTestKeys = sync.OnceValues(func() (privDER, pubDER []byte) {
	k, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		panic(err)
	}
	privDER, err = x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		panic(err)
	}
	pubDER, err = x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		panic(err)
	}
	return privDER, pubDER
})

// fullCredentials is every platform credential set with live-looking values (test fixtures, not real keys).
func fullCredentials() map[string]string {
	privDER, pubDER := nagadTestKeys()
	return map[string]string{
		"OWLETLY_META_APP_ID": "123456789012", "OWLETLY_META_APP_SECRET": "a1b2c3d4e5f60718293a4b5c6d7e8f90", "OWLETLY_META_VERIFY_TOKEN": "owl-verify-7f3a9c",
		"OWLETLY_STRIPE_SECRET_KEY": "sk_live_Qm9ndXNLZXlGb3JUZXN0cw", "OWLETLY_STRIPE_PUBLISHABLE_KEY": "pk_live_Qm9ndXNLZXlGb3JUZXN0cw",
		"OWLETLY_STRIPE_WEBHOOK_SECRET": "whsec_Qm9ndXNXZWJob29r", "OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET": "whsec_Qm9ndXNDb25uZWN0,whsec_Qm9ndXNPbGQ",
		"OWLETLY_BKASH_APP_KEY": "9z4k2m", "OWLETLY_BKASH_APP_SECRET": "s3cr3t-9z4k2m", "OWLETLY_BKASH_USERNAME": "01700000000", "OWLETLY_BKASH_PASSWORD": "p4ss-9z4k2m", "OWLETLY_BKASH_API_VERSION": "v2",
		"OWLETLY_NAGAD_MERCHANT_ID": "683002007104225", "OWLETLY_NAGAD_PRIVATE_KEY": base64.StdEncoding.EncodeToString(privDER),
		"OWLETLY_NAGAD_PG_PUBLIC_KEY": string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})),
		"OWLETLY_SSLCOMMERZ_STORE_ID": "owletlylive", "OWLETLY_SSLCOMMERZ_STORE_PASSWD": "owletlylive@ssl",
		"OWLETLY_SHOPIFY_CLIENT_ID": "shp-client", "OWLETLY_SHOPIFY_CLIENT_SECRET": "shpss_9f8e7d",
		"OWLETLY_WOOCOMMERCE_WEBHOOK_SECRET": "woo-master-9f8e7d",
		"OWLETLY_DARAZ_APP_KEY":              "500123", "OWLETLY_DARAZ_APP_SECRET": "drz-9f8e7d",
		"OWLETLY_AMAZON_APP_ID": "amzn1.sp.solution.9f8e7d", "OWLETLY_AMAZON_CLIENT_ID": "amzn1.application-oa2-client.9f8e7d", "OWLETLY_AMAZON_CLIENT_SECRET": "amzn-9f8e7d",
		"OWLETLY_WHOP_CLIENT_ID": "app_9f8e7d", "OWLETLY_WHOP_CLIENT_SECRET": "whop-9f8e7d", "OWLETLY_WHOP_WEBHOOK_SECRET": "ws_Qm9ndXNXaG9wOWY4ZTdk",
		"OWLETLY_GOOGLE_CLIENT_ID": "9f8e7d.apps.googleusercontent.com", "OWLETLY_GOOGLE_CLIENT_SECRET": "GOCSPX-9f8e7d",
		"OWLETLY_ALIEXPRESS_APP_KEY": "34567", "OWLETLY_ALIEXPRESS_APP_SECRET": "ali-9f8e7d",
		"OWLETLY_SMS_SSLWIRELESS_API_TOKEN": "sslw-9f8e7d", "OWLETLY_SMS_SSLWIRELESS_SID": "OWLETLY",
		"OWLETLY_SMS_ALPHASMS_API_KEY": "alpha-9f8e7d", "OWLETLY_SMS_ALPHASMS_SENDER_ID": "Owletly",
		"OWLETLY_SMS_TWILIO_ACCOUNT_SID": "AC9f8e7d", "OWLETLY_SMS_TWILIO_AUTH_TOKEN": "tw-9f8e7d", "OWLETLY_SMS_TWILIO_FROM": "+61400000000",
		"OWLETLY_SIP_HOST": "sip.example.net:5061", "OWLETLY_SIP_USERNAME": "owletly", "OWLETLY_SIP_PASSWORD": "sip-9f8e7d",
		"OWLETLY_VOICE_GATEWAY_URL": "http://voice-gateway:8070", "OWLETLY_VOICE_GATEWAY_API_KEY": "7f3a9c" + strings.Repeat("e1", 16),
		"OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET": "9c7f3a" + strings.Repeat("d2", 16), "OWLETLY_VOICE_GATEWAY_CALLER_ID": "+8809610000000",
	}
}

func TestCredentialsZeroValueConfiguresNothing(t *testing.T) {
	c, err := FromLookup(lookup(nil))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Credentials.ConfiguredProviders(); len(got) != 0 {
		t.Fatalf("configured without env: %v", got)
	}
	for _, p := range CredentialProviders() {
		if c.Credentials.Configured(p) || c.Credentials.Map(p) != nil {
			t.Fatalf("%s configured without env", p)
		}
	}
	if c.Credentials.Configured("nonesuch") {
		t.Fatal("unknown provider configured")
	}
}

func TestCredentialsParsing(t *testing.T) {
	env := fullCredentials()
	env["OWLETLY_META_APP_SECRET"] = "  " + env["OWLETLY_META_APP_SECRET"] + " \n" // trimmed
	c, err := FromLookup(lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	pc := c.Credentials
	if pc.Meta != (MetaApp{AppID: "123456789012", AppSecret: "a1b2c3d4e5f60718293a4b5c6d7e8f90", VerifyToken: "owl-verify-7f3a9c"}) {
		t.Fatalf("meta %+v", pc.Meta)
	}
	if pc.Stripe.SecretKey != env["OWLETLY_STRIPE_SECRET_KEY"] || pc.Stripe.ConnectWebhookSecret != env["OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET"] || pc.Stripe.Mode() != "live" {
		t.Fatalf("stripe %+v", pc.Stripe)
	}
	if pc.Bkash.APIVersion != "v2" || pc.Nagad.MerchantID != "683002007104225" || pc.Amazon.AppID != "amzn1.sp.solution.9f8e7d" ||
		pc.Daraz.ClientID != "500123" || pc.AliExpress.ClientSecret != "ali-9f8e7d" || pc.WooCommerce.WebhookSecret != "woo-master-9f8e7d" ||
		pc.SMS.Twilio.From != "+61400000000" || pc.SIP.Host != "sip.example.net:5061" || pc.Voice.URL != "http://voice-gateway:8070" ||
		pc.Map(ProviderVoiceGateway)[FieldCallerID] != "+8809610000000" || pc.Map(ProviderVoiceGateway)[FieldBaseURL] != pc.Voice.URL {
		t.Fatalf("%+v", pc)
	}
	if got := pc.ConfiguredProviders(); !reflect.DeepEqual(got, CredentialProviders()) {
		t.Fatalf("configured %v, want every provider %v", got, CredentialProviders())
	}
	if len(CredentialEnvNames()) != len(env) {
		t.Fatalf("CredentialEnvNames lists %d variables, the fixture sets %d", len(CredentialEnvNames()), len(env))
	}
	// Map: the adapters' field names, only what is set
	m := pc.Map(ProviderStripe)
	if m[FieldSecretKey] != env["OWLETLY_STRIPE_SECRET_KEY"] || m[FieldConnectWebhookSecret] != env["OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET"] || len(m) != 4 {
		t.Fatalf("stripe map %v", m)
	}
	if m := pc.Map(ProviderMeta); m[FieldAppSecret] == "" || m[FieldVerifyToken] == "" || m[FieldAppID] == "" {
		t.Fatalf("meta map %v", m)
	}
	// Whop: the OAuth client and the webhook signing secret (optional: the app polls until webhooks are configured)
	if pc.Whop.ClientID != "app_9f8e7d" || pc.Whop.WebhookSecret != env["OWLETLY_WHOP_WEBHOOK_SECRET"] || pc.Map(ProviderWhop)[FieldWebhookSecret] != pc.Whop.WebhookSecret {
		t.Fatalf("whop %+v", pc.Whop)
	}
	delete(env, "OWLETLY_WHOP_WEBHOOK_SECRET")
	if c, err = FromLookup(lookup(env)); err != nil || !c.Credentials.Configured(ProviderWhop) || len(c.Credentials.Map(ProviderWhop)) != 2 {
		t.Fatalf("whop without a webhook secret must be configured: %v %v", err, c.Credentials.Map(ProviderWhop))
	}
	env["OWLETLY_WHOP_WEBHOOK_SECRET"] = fullCredentials()["OWLETLY_WHOP_WEBHOOK_SECRET"]
	// SetValues: what is set, configured or not (ops hints); Map stays nil for a half-set provider
	half := PlatformCredentials{Bkash: BkashAccount{AppKey: "9z4k2m"}}
	if m := half.SetValues(ProviderBkash); half.Configured(ProviderBkash) || half.Map(ProviderBkash) != nil || len(m) != 1 || m[FieldAppKey] != "9z4k2m" {
		t.Fatalf("half-set bkash: configured=%v map=%v set=%v", half.Configured(ProviderBkash), half.Map(ProviderBkash), m)
	}
	if half.SetValues("nonesuch") != nil || len(half.SetValues(ProviderMeta)) != 0 {
		t.Fatal("SetValues of an unknown or empty provider")
	}
	// the verify token is optional (the handshake alone needs it); the app id is not: the environment holds the whole app
	delete(env, "OWLETLY_META_VERIFY_TOKEN")
	c, err = FromLookup(lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	if m := c.Credentials.Map(ProviderMeta); !c.Credentials.Configured(ProviderMeta) || len(m) != 2 || m[FieldAppID] == "" || m[FieldAppSecret] == "" {
		t.Fatalf("meta without a verify token must be configured: %v", m)
	}
	delete(env, "OWLETLY_META_APP_ID")
	if _, err = FromLookup(lookup(env)); err == nil || !strings.Contains(err.Error(), "set OWLETLY_META_APP_ID too") {
		t.Fatalf("meta with the secret alone: %v", err)
	}
	// Map returns a copy
	c.Credentials.Map(ProviderStripe)[FieldSecretKey] = "changed"
	if c.Credentials.Stripe.SecretKey == "changed" {
		t.Fatal("Map aliases the credentials")
	}
}

func TestCredentialsCompletenessAndFormats(t *testing.T) {
	cases := map[string]map[string]string{
		// half an account is refused everywhere, naming the missing variables and never a value
		"set OWLETLY_BKASH_APP_SECRET, OWLETLY_BKASH_USERNAME, OWLETLY_BKASH_PASSWORD too": {"OWLETLY_BKASH_APP_KEY": "9z4k2m"},
		"set OWLETLY_NAGAD_MERCHANT_ID, OWLETLY_NAGAD_PG_PUBLIC_KEY too":                   {"OWLETLY_NAGAD_PRIVATE_KEY": fullCredentials()["OWLETLY_NAGAD_PRIVATE_KEY"]},
		"set OWLETLY_AMAZON_APP_ID too":                                                    {"OWLETLY_AMAZON_CLIENT_ID": "amzn-client-9f8e7d", "OWLETLY_AMAZON_CLIENT_SECRET": "amzn-secret-9f8e7d"},
		"sms_twilio: set OWLETLY_SMS_TWILIO_AUTH_TOKEN too":                                {"OWLETLY_SMS_TWILIO_ACCOUNT_SID": "AC9f8e7d"},
		"OWLETLY_STRIPE_SECRET_KEY must be a Stripe secret":                                {"OWLETLY_STRIPE_SECRET_KEY": "not-a-key"},
		"OWLETLY_STRIPE_PUBLISHABLE_KEY must be a Stripe publishable key":                  {"OWLETLY_STRIPE_SECRET_KEY": "sk_test_Qm9ndXNLZXlGb3JUZXN0cw", "OWLETLY_STRIPE_PUBLISHABLE_KEY": "sk_test_Qm9ndXNLZXlGb3JUZXN0cw"},
		"OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET must be a whsec_":                           {"OWLETLY_STRIPE_SECRET_KEY": "sk_test_Qm9ndXNLZXlGb3JUZXN0cw", "OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET": "whsec_Qm9ndXM,nope"},
		"OWLETLY_BKASH_API_VERSION must be v1.2.0-beta or v2":                              {"OWLETLY_BKASH_APP_KEY": "key-9f8e7d", "OWLETLY_BKASH_APP_SECRET": "secret-9f8e7d", "OWLETLY_BKASH_USERNAME": "user-9f8e7d", "OWLETLY_BKASH_PASSWORD": "pass-9f8e7d", "OWLETLY_BKASH_API_VERSION": "v3"},
		"OWLETLY_NAGAD_PRIVATE_KEY must be the key as a PEM block":                         {"OWLETLY_NAGAD_MERCHANT_ID": "merchant-9f8e7d", "OWLETLY_NAGAD_PRIVATE_KEY": "not base64 at all!", "OWLETLY_NAGAD_PG_PUBLIC_KEY": fullCredentials()["OWLETLY_NAGAD_PG_PUBLIC_KEY"]},
		"OWLETLY_NAGAD_PG_PUBLIC_KEY must be the key as a PEM block":                       {"OWLETLY_NAGAD_MERCHANT_ID": "merchant-9f8e7d", "OWLETLY_NAGAD_PRIVATE_KEY": fullCredentials()["OWLETLY_NAGAD_PRIVATE_KEY"], "OWLETLY_NAGAD_PG_PUBLIC_KEY": "-----BEGIN PUBLIC KEY-----"},
		"OWLETLY_META_APP_ID must be the numeric Meta app id":                              {"OWLETLY_META_APP_ID": "my-app", "OWLETLY_META_APP_SECRET": "a1b2c3d4e5f60718293a4b5c6d7e8f90"},
		"meta: set OWLETLY_META_APP_ID too":                                                {"OWLETLY_META_APP_SECRET": "a1b2c3d4e5f60718293a4b5c6d7e8f90", "OWLETLY_META_VERIFY_TOKEN": "owl-verify-7f3a9c"},
		"OWLETLY_SIP_HOST must be host, host:port or [ipv6]:port":                          {"OWLETLY_SIP_HOST": "sip://x", "OWLETLY_SIP_USERNAME": "user-9f8e7d", "OWLETLY_SIP_PASSWORD": "pass-9f8e7d"},
		"OWLETLY_WHOP_WEBHOOK_SECRET must be the ws_":                                      {"OWLETLY_WHOP_CLIENT_ID": "app_9f8e7d", "OWLETLY_WHOP_CLIENT_SECRET": "whop-9f8e7d", "OWLETLY_WHOP_WEBHOOK_SECRET": "not-a-whop-secret"},
		// the voice gateway (beta A13): its base URL, keys long enough to be generated ones, a numeric caller id
		"voice_gateway: set OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET too": {"OWLETLY_VOICE_GATEWAY_URL": "http://voice-gateway:8070", "OWLETLY_VOICE_GATEWAY_API_KEY": strings.Repeat("a1", 16)},
		"OWLETLY_VOICE_GATEWAY_URL must be the gateway's http(s)://host:port": {"OWLETLY_VOICE_GATEWAY_URL": "voice-gateway:8070/calls",
			"OWLETLY_VOICE_GATEWAY_API_KEY": strings.Repeat("a1", 16), "OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET": strings.Repeat("b2", 16)},
		"OWLETLY_VOICE_GATEWAY_API_KEY must be at least 32 characters": {"OWLETLY_VOICE_GATEWAY_URL": "http://voice-gateway:8070",
			"OWLETLY_VOICE_GATEWAY_API_KEY": "short-9f8e7d", "OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET": strings.Repeat("b2", 16)},
		"OWLETLY_VOICE_GATEWAY_CALLER_ID must be a number": {"OWLETLY_VOICE_GATEWAY_URL": "http://voice-gateway:8070", "OWLETLY_VOICE_GATEWAY_API_KEY": strings.Repeat("a1", 16),
			"OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET": strings.Repeat("b2", 16), "OWLETLY_VOICE_GATEWAY_CALLER_ID": "Owletly"},
	}
	for want, env := range cases {
		_, err := FromLookup(lookup(env))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: err = %v, want mention of %q", env, err, want)
			continue
		}
		for k, v := range env { // never a value, only names
			if k != "OWLETLY_BKASH_API_VERSION" && strings.Contains(err.Error(), v) {
				t.Errorf("%v: the error echoes the value of %s", env, k)
			}
		}
	}
	// the Nagad keys: exactly what the adapter parses (wallet keyDER, then x509) — a PEM block with its line breaks, or
	// the padded standard base64 of the DER (line ends ignored, as Go's decoder does); the private key PKCS#8 or PKCS#1
	// RSA, the public key SubjectPublicKeyInfo RSA. Base64 of the PEM text (the old `base64 -w0 key.pem` advice), a
	// one-line PEM, the URL alphabet, unpadded base64, an EC key, a PKCS#1 public key and the two keys swapped are
	// refused — every one of them passed the old check and failed when the adapter was built.
	// integrations TestPlatformNagadKeysParseAsTheAdapterDoes checks the adapter agrees with every row.
	for name, c := range nagadKeyForms() {
		env := map[string]string{"OWLETLY_NAGAD_MERCHANT_ID": "merchant-9f8e7d", "OWLETLY_NAGAD_PRIVATE_KEY": c.priv, "OWLETLY_NAGAD_PG_PUBLIC_KEY": c.pub}
		_, err := FromLookup(lookup(env))
		if (err == nil) != c.ok {
			t.Errorf("Nagad keys %s: err = %v, want ok=%v", name, err, c.ok)
		}
		if err != nil && (strings.Contains(err.Error(), strings.TrimSpace(c.priv)) || strings.Contains(err.Error(), strings.TrimSpace(c.pub))) {
			t.Errorf("Nagad keys %s: the error echoes a key", name)
		}
	}
	// SIP host forms: a name or IPv4 with an optional port, an IPv6 address in brackets (the only unambiguous way to
	// carry a port next to it); an unbracketed IPv6 address and a URL are refused
	for host, ok := range map[string]bool{"sip.example.net": true, "sip.example.net:5061": true, "203.0.113.10:5060": true,
		"[2001:db8::1]": true, "[2001:db8::1]:5060": true, "2001:db8::1": false, "2001:db8::1:5060": false, "sip://x": false, "[]": false} {
		_, err := FromLookup(lookup(map[string]string{"OWLETLY_SIP_HOST": host, "OWLETLY_SIP_USERNAME": "user-9f8e7d", "OWLETLY_SIP_PASSWORD": "pass-9f8e7d"}))
		if (err == nil) != ok {
			t.Errorf("OWLETLY_SIP_HOST=%q: err = %v, want ok=%v", host, err, ok)
		}
	}
	// a sandbox set is fine in dev, test and the alpha (prod + simulator)
	sandbox := map[string]string{"OWLETLY_STRIPE_SECRET_KEY": "sk_test_Qm9ndXNLZXlGb3JUZXN0cw", "OWLETLY_STRIPE_PUBLISHABLE_KEY": "pk_test_Qm9ndXNLZXlGb3JUZXN0cw",
		"OWLETLY_META_APP_ID": "123456789012", "OWLETLY_META_APP_SECRET": "test-app-secret", "OWLETLY_SSLCOMMERZ_STORE_ID": "testbox", "OWLETLY_SSLCOMMERZ_STORE_PASSWD": "testbox@ssl"}
	if _, err := FromLookup(lookup(sandbox)); err != nil {
		t.Fatalf("dev with sandbox values: %v", err)
	}
	alpha := prodEnv()
	alpha["OWLETLY_INTEGRATIONS_MODE"], alpha["OWLETLY_ALPHA"] = ModeSimulator, "1"
	for k, v := range sandbox {
		alpha[k] = v
	}
	if _, err := FromLookup(lookup(alpha)); err != nil {
		t.Fatalf("alpha (prod + simulator) with sandbox values: %v", err)
	}
}

func TestCredentialsLiveRefusesTestValues(t *testing.T) {
	live := prodEnv() // prod, live mode
	for k, v := range fullCredentials() {
		live[k] = v
	}
	c, err := FromLookup(lookup(live))
	if err != nil {
		t.Fatalf("live with live-looking values: %v", err)
	}
	if got := c.Credentials.ConfiguredProviders(); len(got) != len(CredentialProviders()) {
		t.Fatalf("configured %v", got)
	}
	cases := map[string]map[string]string{
		"OWLETLY_STRIPE_SECRET_KEY is a test key":      {"OWLETLY_STRIPE_SECRET_KEY": "sk_test_Qm9ndXNLZXlGb3JUZXN0cw"},
		"OWLETLY_STRIPE_PUBLISHABLE_KEY is a test key": {"OWLETLY_STRIPE_PUBLISHABLE_KEY": "pk_test_Qm9ndXNLZXlGb3JUZXN0cw"},
		"OWLETLY_META_APP_SECRET holds a test":         {"OWLETLY_META_APP_SECRET": "test-app-secret-0001"},
		"OWLETLY_META_VERIFY_TOKEN holds a test":       {"OWLETLY_META_VERIFY_TOKEN": "dev-verify"},
		"OWLETLY_BKASH_PASSWORD holds a test":          {"OWLETLY_BKASH_PASSWORD": "sandbox-pass"},
		"OWLETLY_SSLCOMMERZ_STORE_PASSWD holds a test": {"OWLETLY_SSLCOMMERZ_STORE_PASSWD": "testbox@ssl"},
		"OWLETLY_SHOPIFY_CLIENT_SECRET holds a test":   {"OWLETLY_SHOPIFY_CLIENT_SECRET": "<your shopify secret>"},
		"OWLETLY_SMS_TWILIO_AUTH_TOKEN holds a test":   {"OWLETLY_SMS_TWILIO_AUTH_TOKEN": "changeme"},
		"OWLETLY_SIP_PASSWORD holds a test":            {"OWLETLY_SIP_PASSWORD": "dev-only-insecure-sip"},
	}
	for want, over := range cases {
		env := map[string]string{}
		for k, v := range live {
			env[k] = v
		}
		for k, v := range over {
			env[k] = v
		}
		_, err := FromLookup(lookup(env))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: err = %v, want mention of %q", over, err, want)
			continue
		}
		for _, v := range over {
			if strings.Contains(err.Error(), v) {
				t.Errorf("%v: the error echoes the value", over)
			}
		}
	}
	// identifiers are not judged: a Twilio From or account SID, a merchant or store id or an app id may contain anything
	// (the same list gen-secrets.sh PLATFORM_PUBLIC carries: the SSLCommerz sandbox store is literally "testbox")
	env := map[string]string{}
	for k, v := range live {
		env[k] = v
	}
	env["OWLETLY_SMS_TWILIO_FROM"], env["OWLETLY_NAGAD_MERCHANT_ID"] = "TESTSENDER", "test-merchant"
	env["OWLETLY_SSLCOMMERZ_STORE_ID"], env["OWLETLY_SMS_TWILIO_ACCOUNT_SID"] = "testbox", "test-sid"
	if _, err := FromLookup(lookup(env)); err != nil {
		t.Fatalf("public identifiers refused: %v", err)
	}
}

func TestStripeMode(t *testing.T) {
	if (StripeAccount{SecretKey: "sk_live_x"}).Mode() != "live" || (StripeAccount{SecretKey: "rk_live_x"}).Mode() != "live" ||
		(StripeAccount{SecretKey: "sk_test_x"}).Mode() != "test" || (StripeAccount{}).Mode() != "test" {
		t.Fatal("mode follows the key")
	}
}

// The pre-D-1676 sealing flow's OWLETLY_CONNECT_* variables are retired, not aliased: a set one configures nothing and
// is reported by name with its successor (the hub logs it at start for one release); unset or blank ones are silent.
func TestRetiredConnectVariablesAreReportedNotRead(t *testing.T) {
	c, err := FromLookup(lookup(map[string]string{
		"OWLETLY_CONNECT_META_APP_SECRET": "sealed-flow-leftover", "OWLETLY_CONNECT_AMZ_EXTRA": "  ", "OWLETLY_CONNECT_SHOPIFY_SECRET": "shpss-old",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"OWLETLY_CONNECT_META_APP_SECRET (use OWLETLY_META_APP_SECRET)", "OWLETLY_CONNECT_SHOPIFY_SECRET (use OWLETLY_SHOPIFY_CLIENT_SECRET)"}
	if !reflect.DeepEqual(c.DeprecatedVariables, want) {
		t.Fatalf("deprecated = %v, want %v", c.DeprecatedVariables, want)
	}
	for _, d := range c.DeprecatedVariables {
		if strings.Contains(d, "leftover") || strings.Contains(d, "shpss") {
			t.Fatalf("the notice carries a value: %s", d)
		}
	}
	if c.Credentials.Meta.AppSecret != "" || c.Credentials.Shopify.ClientSecret != "" || len(c.Credentials.ConfiguredProviders()) != 0 {
		t.Fatalf("a retired variable was read as the new one: %+v", c.Credentials)
	}
	if c, _ = FromLookup(lookup(fullCredentials())); c.DeprecatedVariables != nil {
		t.Fatalf("the new names are not deprecated: %v", c.DeprecatedVariables)
	}
	for old, now := range legacyCredentialEnv {
		if !strings.HasPrefix(old, "OWLETLY_CONNECT_") {
			t.Errorf("%s is not a retired name", old)
		}
		if !strings.Contains(strings.Join(CredentialEnvNames(), " "), now) {
			t.Errorf("%s names a successor the code does not read: %s", old, now)
		}
	}
}

// nagadKeyForm is one way of writing the Nagad key pair and whether the adapter parses it.
type nagadKeyForm struct {
	priv, pub string
	ok        bool
}

// nagadKeyForms is every form an operator might paste, from the test pair of nagadTestKeys. The accepted rows are the
// contract of nagadKeyDER / nagadPrivateKey / nagadPGPublicKey; the refused rows are what the adapter refuses too.
func nagadKeyForms() map[string]nagadKeyForm {
	privDER, pubDER := nagadTestKeys()
	std := base64.StdEncoding.EncodeToString
	privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER}))
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
	priv, pub := std(privDER), std(pubDER)
	k, _ := x509.ParsePKCS8PrivateKey(privDER)
	pkcs1 := x509.MarshalPKCS1PrivateKey(k.(*rsa.PrivateKey))
	pkcs1Pub := x509.MarshalPKCS1PublicKey(&k.(*rsa.PrivateKey).PublicKey)
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecDER, _ := x509.MarshalPKCS8PrivateKey(ec)
	ecPubDER, _ := x509.MarshalPKIXPublicKey(&ec.PublicKey)
	unpadded := base64.RawStdEncoding.EncodeToString(privDER) // when the DER's length is a multiple of three there is no padding to drop…
	if unpadded == priv {
		unpadded = base64.RawStdEncoding.EncodeToString(append(append([]byte{}, privDER...), 0)) // …so drop it from a form the adapter would otherwise take
	}
	urlForm := strings.NewReplacer("+", "-", "/", "_").Replace(priv) // the two alphabets differ only in these two characters
	wrap := func(s string) string {                                  // `base64 key.der` without -w0: 76-column lines
		var b strings.Builder
		for len(s) > 76 {
			b.WriteString(s[:76] + "\n")
			s = s[76:]
		}
		b.WriteString(s)
		return b.String()
	}
	return map[string]nagadKeyForm{
		"base64 of the DER":                 {priv, pub, true},
		"PEM blocks":                        {privPEM, pubPEM, true},
		"PEM private, base64 public":        {privPEM, pub, true},
		"padded, trailing blanks and CRLF":  {" " + priv + "\r\n", pub, true},
		"base64 of the DER wrapped at 76":   {wrap(priv), wrap(pub), true},
		"PKCS#1 private key":                {std(pkcs1), pub, true},
		"base64 of the PEM text":            {std([]byte(privPEM)), pub, false},
		"base64 of the public PEM text":     {priv, std([]byte(pubPEM)), false},
		"PEM on one line":                   {strings.ReplaceAll(privPEM, "\n", ""), pub, false},
		"URL alphabet":                      {urlForm, pub, urlForm == priv},
		"unpadded":                          {unpadded, pub, false},
		"inner space":                       {priv[:40] + " " + priv[40:], pub, false},
		"PKCS#8 with trailing bytes":        {std(append(append([]byte{}, privDER...), 0)), pub, true}, // x509.ParsePKCS8PrivateKey ignores them, so the adapter takes it (gen-secrets.sh is stricter)
		"PKCS#1 with trailing bytes":        {std(append(append([]byte{}, pkcs1...), 0)), pub, false},
		"public key with trailing bytes":    {priv, std(append(append([]byte{}, pubDER...), 0)), false},
		"EC private key":                    {std(ecDER), pub, false},
		"EC public key":                     {priv, std(ecPubDER), false},
		"PKCS#1 public key":                 {priv, std(pkcs1Pub), false},
		"keys swapped":                      {pub, priv, false},
		"public key where the private goes": {pub, pub, false},
		"private key where the public goes": {priv, priv, false},
		"not base64":                        {"not a key!", pub, false},
		"too short":                         {"QUJDREVG", pub, false},
	}
}
