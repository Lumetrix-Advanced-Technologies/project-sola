package ops_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/config"
)

// GET /ops/v1/credentials (D-1676, CRED-2; alias /ops/v1/platform-credentials): the presence of Owletly's own credentials at providers as the server
// environment holds them — every provider and variable, set or not, a hint of a set value and the whole value of a
// public identifier only. A secret value never appears, whatever the operator's permission.
func TestOpsPlatformCredentialsPresence(t *testing.T) {
	h := newHarness(t)
	v := decode[ops.PlatformCredentialsView](t, h.do(t, "GET", "/ops/v1/credentials", h.admin, nil, http.StatusOK))
	if len(v.Providers) != len(config.CredentialProviders()) || len(v.Configured) != 0 || v.Template == "" {
		t.Fatalf("empty environment: %+v", v)
	}
	for _, p := range v.Providers {
		if p.Configured || len(p.Variables) == 0 {
			t.Fatalf("%s configured or without variables in an empty environment: %+v", p.Provider, p)
		}
		for _, f := range p.Variables {
			if f.Set || f.Hint != "" || f.Value != "" || !strings.HasPrefix(f.Env, "OWLETLY_") {
				t.Fatalf("%s %+v", p.Provider, f)
			}
		}
	}

	h.Deps.Integr.SetPlatformCredentials(config.PlatformCredentials{
		Stripe: config.StripeAccount{SecretKey: "sk_test_Qm9ndXNLZXlGb3JUZXN0cw", PublishableKey: "pk_test_Qm9ndXNQdWJsaXNoYWJsZQ"},
		Meta:   config.MetaApp{AppID: "123456789012", AppSecret: "meta-app-secret-fixture-7f3a9c"},
	})
	rec := h.do(t, "GET", "/ops/v1/credentials", h.admin, nil, http.StatusOK)
	if alias := h.do(t, "GET", "/ops/v1/platform-credentials", h.admin, nil, http.StatusOK); alias.Body.String() != rec.Body.String() {
		t.Fatalf("the alias answers differently:\n%s\n%s", alias.Body.String(), rec.Body.String())
	}
	for _, secret := range []string{"sk_test_Qm9ndXNLZXlGb3JUZXN0cw", "meta-app-secret-fixture", "Qm9ndXNLZXlGb3JUZXN0"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("a secret value reached the view: %s", secret)
		}
	}
	v = decode[ops.PlatformCredentialsView](t, rec)
	if len(v.Configured) != 2 || v.Configured[0] != config.ProviderMeta || v.Configured[1] != config.ProviderStripe {
		t.Fatalf("configured %v", v.Configured)
	}
	byName := map[string]ops.PlatformCredentialProvider{}
	for _, p := range v.Providers {
		byName[p.Provider] = p
	}
	vars := map[string]ops.PlatformCredentialVariable{}
	for _, f := range byName[config.ProviderStripe].Variables {
		vars[f.Env] = f
	}
	if !byName[config.ProviderStripe].Configured || !vars["OWLETLY_STRIPE_SECRET_KEY"].Set || vars["OWLETLY_STRIPE_SECRET_KEY"].Hint != "••••N0cw" || vars["OWLETLY_STRIPE_SECRET_KEY"].Value != "" ||
		vars["OWLETLY_STRIPE_PUBLISHABLE_KEY"].Value != "pk_test_Qm9ndXNQdWJsaXNoYWJsZQ" || !vars["OWLETLY_STRIPE_PUBLISHABLE_KEY"].Public ||
		vars["OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET"].Set || !vars["OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET"].Optional {
		t.Fatalf("stripe %+v", byName[config.ProviderStripe])
	}
	for _, f := range byName[config.ProviderMeta].Variables {
		switch f.Env {
		case "OWLETLY_META_APP_ID":
			if f.Value != "123456789012" || f.Optional {
				t.Fatalf("meta app id %+v", f)
			}
		case "OWLETLY_META_APP_SECRET":
			if f.Hint != "••••3a9c" || f.Value != "" || f.Public {
				t.Fatalf("meta app secret %+v", f)
			}
		case "OWLETLY_META_VERIFY_TOKEN":
			if f.Set || !f.Optional {
				t.Fatalf("meta verify token %+v", f)
			}
		}
	}
	if byName[config.ProviderBkash].Configured {
		t.Fatal("bkash configured without variables")
	}

	// a half-set provider: not configured, yet the set variable shows its hint so the operator sees which value is
	// there and which is still missing (review of 2026-12-22)
	h.Deps.Integr.SetPlatformCredentials(config.PlatformCredentials{Bkash: config.BkashAccount{AppKey: "bkash-app-key-fixture-9z4k2m"}})
	rec = h.do(t, "GET", "/ops/v1/credentials", h.admin, nil, http.StatusOK)
	if strings.Contains(rec.Body.String(), "bkash-app-key-fixture") {
		t.Fatalf("a secret value reached the view: %s", rec.Body.String())
	}
	v = decode[ops.PlatformCredentialsView](t, rec)
	if len(v.Configured) != 0 {
		t.Fatalf("configured %v", v.Configured)
	}
	for _, p := range v.Providers {
		if p.Provider != config.ProviderBkash {
			continue
		}
		if p.Configured {
			t.Fatalf("half-set bkash configured: %+v", p)
		}
		for _, f := range p.Variables {
			switch f.Env {
			case "OWLETLY_BKASH_APP_KEY":
				if !f.Set || f.Hint != "••••4k2m" || f.Value != "" {
					t.Fatalf("half-set bkash app key %+v", f)
				}
			default:
				if f.Set || f.Hint != "" {
					t.Fatalf("half-set bkash %+v", f)
				}
			}
		}
	}
}
