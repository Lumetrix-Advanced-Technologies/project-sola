package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/integrations/telephony"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The hub carries the platform credentials config loaded from OWLETLY_<PROVIDER>_<FIELD> (D-1676): typed, by field
// name, and as presence; nothing is configured until the environment says so.
func TestHubPlatformCredentials(t *testing.T) {
	h := NewHub(Options{})
	if h.Configured(config.ProviderStripe) || h.PlatformCredentials(config.ProviderMeta) != nil || len(h.ConfiguredProviders()) != 0 {
		t.Fatal("an empty hub must have no platform credentials")
	}
	pc := config.PlatformCredentials{Meta: config.MetaApp{AppID: "123456789012", AppSecret: "a1b2c3d4e5f60718293a4b5c6d7e8f90", VerifyToken: "owl-verify"},
		Stripe: config.StripeAccount{SecretKey: "sk_test_Qm9ndXNLZXlGb3JUZXN0cw", ConnectWebhookSecret: "whsec_Qm9ndXNDb25uZWN0"}}
	cfg := config.Default()
	cfg.Credentials = pc
	h = FromConfig(cfg, nil, nil)
	if !h.Configured(config.ProviderMeta) || !h.Configured(config.ProviderStripe) || h.Configured(config.ProviderBkash) {
		t.Fatalf("configured %v", h.ConfiguredProviders())
	}
	if got := h.ConfiguredProviders(); !reflect.DeepEqual(got, []string{config.ProviderMeta, config.ProviderStripe}) {
		t.Fatalf("providers %v", got)
	}
	if m := h.PlatformCredentials(config.ProviderStripe); m[config.FieldSecretKey] != pc.Stripe.SecretKey || m[config.FieldConnectWebhookSecret] != pc.Stripe.ConnectWebhookSecret || len(m) != 2 {
		t.Fatalf("stripe %v", m)
	}
	if h.Platform().Meta != pc.Meta || h.PlatformCredentials(config.ProviderBkash) != nil {
		t.Fatalf("typed %+v", h.Platform())
	}
	h.SetPlatformCredentials(config.PlatformCredentials{})
	if len(h.ConfiguredProviders()) != 0 {
		t.Fatal("SetPlatformCredentials did not replace them")
	}
}

// A live adapter the hub builds receives the platform fields its kind owns when the caller left them out: Stripe's
// secret key for payment.stripe, the Meta app secret for the Meta channels and ads. Nothing is injected for a
// merchant's own providers, and a caller's own value is never overwritten.
func TestHubPlatformDefaultsInjection(t *testing.T) {
	pc := config.PlatformCredentials{Meta: config.MetaApp{AppID: "123456789012", AppSecret: "meta-app-secret-0001"},
		Stripe: config.StripeAccount{SecretKey: "sk_test_Qm9ndXNLZXlGb3JUZXN0cw"},
		Bkash:  config.BkashAccount{AppKey: "k", AppSecret: "s", Username: "u", Password: "p"}}
	h := NewHub(Options{Mode: config.ModeLive, Platform: pc})
	cases := []struct {
		kind, name string
		want       Credentials
	}{
		{KindPayment, payment.NameStripe, Credentials{payment.CredSecretKey: pc.Stripe.SecretKey}},
		{KindPayment, payment.NameBkash, nil}, // a merchant's own wallet account, never Owletly's (D-587)
		{KindPayment, "nagad", nil},
		{KindChannel, channel.Messenger, Credentials{channel.CredAppSecret: pc.Meta.AppSecret}},
		{KindChannel, channel.WhatsApp, Credentials{channel.CredAppSecret: pc.Meta.AppSecret}},
		{KindAds, ads.MetaName, Credentials{ads.CredAppSecret: pc.Meta.AppSecret}},
		{KindCourier, "steadfast", nil},
	}
	for _, c := range cases {
		if got := h.platformDefaults(c.kind, c.name); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s/%s: defaults %v, want %v", c.kind, c.name, got, c.want)
		}
	}
	// the caller's value wins; blanks are filled; the caller's map is untouched
	mine := Credentials{payment.CredSecretKey: "sk_test_mine", payment.CredWebhookSecret: "whsec_mine"}
	got := ikit.WithDefaults(mine, h.platformDefaults(KindPayment, payment.NameStripe))
	if got[payment.CredSecretKey] != "sk_test_mine" || got[payment.CredWebhookSecret] != "whsec_mine" {
		t.Fatalf("own value overwritten: %v", got)
	}
	blank := Credentials{payment.CredSecretKey: " ", payment.CredWebhookSecret: "whsec_mine"}
	if got := ikit.WithDefaults(blank, h.platformDefaults(KindPayment, payment.NameStripe)); got[payment.CredSecretKey] != pc.Stripe.SecretKey || blank[payment.CredSecretKey] != " " {
		t.Fatalf("blank not filled, or the caller's map changed: %v %v", got, blank)
	}
	if got := ikit.WithDefaults(nil, nil); got != nil {
		t.Fatalf("nil defaults: %v", got)
	}
	// unconfigured: nothing injected
	h.SetPlatformCredentials(config.PlatformCredentials{})
	if h.platformDefaults(KindPayment, payment.NameStripe) != nil || h.platformDefaults(KindChannel, channel.Messenger) != nil {
		t.Fatal("injection without platform credentials")
	}
}

// The SMS aggregators' variables are the ones integrations/messaging has always read: one name per secret.
func TestSMSCredentialNamesAgreeWithMessaging(t *testing.T) {
	names := map[string]bool{}
	for _, n := range config.CredentialEnvNames() {
		names[n] = true
	}
	for _, n := range []string{messaging.EnvSSLWirelessToken, messaging.EnvSSLWirelessSID, messaging.EnvAlphaSMSKey, messaging.EnvAlphaSMSSender,
		messaging.EnvTwilioSID, messaging.EnvTwilioToken, messaging.EnvTwilioFrom} {
		if !names[n] {
			t.Errorf("config.PlatformCredentials does not read %s, which messaging does", n)
		}
	}
	lookup := func(k string) (string, bool) {
		m := map[string]string{messaging.EnvSSLWirelessToken: "sslw-9f8e7d", messaging.EnvSSLWirelessSID: "OWLETLY"}
		v, ok := m[k]
		return v, ok
	}
	cfg, err := config.FromLookup(lookup)
	must.NoErr(t, err)
	mc := messaging.FromLookup(func(k string) string { v, _ := lookup(k); return v })
	h := FromConfig(cfg, nil, nil)
	if !h.Configured(config.ProviderSMSSSLWireless) || h.Configured(config.ProviderSMSAlphaSMS) || mc.SSLWireless.APIToken != cfg.Credentials.SMS.SSLWireless.APIToken {
		t.Fatalf("hub %v, messaging %+v", h.ConfiguredProviders(), mc.SSLWireless)
	}
}

// A retired OWLETLY_CONNECT_* variable found set at start is logged once by name with its successor (one release of
// notice, D-1676); the value never reaches the log and the hub is built all the same.
func TestHubWarnsAboutRetiredConnectVariables(t *testing.T) {
	var buf bytes.Buffer
	cfg := config.Default()
	cfg.DeprecatedVariables = []string{"OWLETLY_CONNECT_META_APP_SECRET (use OWLETLY_META_APP_SECRET)"}
	h := FromConfig(cfg, nil, slog.New(slog.NewTextHandler(&buf, nil)))
	if h == nil || len(h.ConfiguredProviders()) != 0 {
		t.Fatal("the hub must still be built, with nothing configured")
	}
	out := buf.String()
	for _, want := range []string{"level=WARN", "retired OWLETLY_CONNECT_*", "OWLETLY_CONNECT_META_APP_SECRET (use OWLETLY_META_APP_SECRET)", "D-1676"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "retired OWLETLY_CONNECT_*") != 1 {
		t.Errorf("want one notice per variable:\n%s", out)
	}
	buf.Reset()
	FromConfig(config.Default(), nil, slog.New(slog.NewTextHandler(&buf, nil)))
	if strings.Contains(buf.String(), "retired") {
		t.Errorf("a clean environment was warned about:\n%s", buf.String())
	}
}

// Beta A13: a workspace without a telephony gateway of its own calls through Owletly's voice gateway with the platform
// credentials (OWLETLY_VOICE_GATEWAY_*), all of them or none: a workspace's own gateway never receives Owletly's key,
// and a workspace's caller_id never rides on Owletly's trunk.
func TestHubTelephonyGatewayFallsBackToOwletlysVoiceGateway(t *testing.T) {
	type seen struct{ auth, from, path string }
	got := make(chan seen, 4)
	serve := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in telephony.CallRequest
			_ = json.NewDecoder(r.Body).Decode(&in)
			got <- seen{r.Header.Get("Authorization"), in.From, r.URL.Path}
			_, _ = w.Write([]byte(`{"id":"ovc-1","status":"queued"}`))
		}))
	}
	owletly, merchant := serve(), serve()
	defer owletly.Close()
	defer merchant.Close()
	pc := config.PlatformCredentials{Voice: config.VoiceGateway{URL: owletly.URL, APIKey: strings.Repeat("k", 40),
		WebhookSecret: strings.Repeat("s", 40), CallerID: "+8809610000000"}}
	h := NewHub(Options{Mode: config.ModeLive, Platform: pc})
	ctx := context.Background()
	place := func(creds Credentials) (seen, error) {
		t.Helper()
		p, err := h.Telephony(telephony.NameGateway, creds)
		if err != nil {
			return seen{}, err
		}
		if _, err := p.PlaceCall(ctx, telephony.CallRequest{Ref: "o:voice:1", To: "+8801711000001", Turns: []string{"হ্যালো"}}); err != nil {
			return seen{}, err
		}
		return <-got, nil
	}
	for name, creds := range map[string]Credentials{"none": nil, "a caller id only": {telephony.CredCallerID: "+8801999999999"},
		"a blank base url and a key": {telephony.CredBaseURL: " ", telephony.CredAPIKey: "merchant-key"}} {
		s, err := place(creds)
		if err != nil || s.auth != "Bearer "+pc.Voice.APIKey || s.from != pc.Voice.CallerID || s.path != "/calls" {
			t.Errorf("%s: %+v %v (want Owletly's gateway with its key and number)", name, s, err)
		}
	}
	s, err := place(Credentials{telephony.CredBaseURL: merchant.URL, telephony.CredCallerID: "+8801999999999"})
	if err != nil || s.auth != "" || s.from != "+8801999999999" {
		t.Fatalf("the workspace's own gateway: %+v %v (Owletly's key must never reach it)", s, err)
	}
	// the webhook of Owletly's gateway verifies with the platform secret
	p, _ := h.Telephony(telephony.NameGateway, nil)
	body := []byte(`{"id":"ovc-1","status":"completed","outcome":"confirmed","dtmf":"111"}`)
	if c, err := p.ParseResultWebhook(body, http.Header{ikit.SignatureHeader: {"sha256=" + ikit.SignHex(pc.Voice.WebhookSecret, body)}}); err != nil || c.DTMF != "111" {
		t.Fatalf("platform-signed result: %+v %v", c, err)
	}
	h.SetPlatformCredentials(config.PlatformCredentials{})
	if _, err := h.Telephony(telephony.NameGateway, nil); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("no gateway anywhere: %v", err)
	}
}
