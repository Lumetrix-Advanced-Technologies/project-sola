package payments_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-1005: a merchant onboarded while the platform Stripe keys were in test mode keeps a connected account that
// Connect Stripe created through the API with the test key, and such an account exists only in test mode. After ops
// switched stripe.mode and the keys to live, the hourly payments.refresh_connect failed for it every hour (Stripe
// answers 404 resource_missing or 403 account_invalid for it under the live key), and Connect Stripe reused its id for
// a live account link, which failed every time, so the merchant could never onboard in live mode. Test and live were
// treated as one environment. Now Stripe's answer decides: an account the live key cannot see is refused like one of
// the other environment (409 account_other_environment, recorded once, the rail says reconnect_required, the hourly
// job skips it) and Connect Stripe replaces it with a live account; one Stripe knows in both modes (OAuth-linked) is
// kept.
func TestStripeTestModeAccountAfterTheSwitchToLive(t *testing.T) {
	setup := func(t *testing.T) (*harness, *fakeStripe, uuid.UUID, string) {
		t.Helper()
		h, fake := newLiveHarness(t)
		au := h.tenant(t, "AU")
		tok := h.owner(t, au)
		h.enable(t, au, "stripe")
		res := testkit.JSON[payments.ConnectResult](t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil))
		if res.Account.ExternalAccountID != "acct_test1" || res.Account.Mode != "test" {
			t.Fatalf("connected in test mode %+v", res)
		}
		// the merchant finishes onboarding in test mode
		fake.mu.Lock()
		a := fake.accounts["acct_test1"]
		a["controller"], a["type"] = standardController(), "standard"
		a["charges_enabled"], a["payouts_enabled"], a["details_submitted"] = true, true, true
		a["requirements"] = map[string]any{"currently_due": []string{}}
		fake.mu.Unlock()
		rec := h.do(t, "GET", "/v1/payments/providers/stripe/status", tok, nil)
		testkit.Status(t, rec, 200)
		if acct := testkit.JSON[payments.ProviderAccount](t, rec); acct.Status != "active" || acct.Mode != "test" {
			t.Fatalf("onboarded in test mode %+v", acct)
		}
		// ops switch the platform keys to live
		h.setGlobal(t, map[string]any{"stripe": map[string]any{"secret_key": "sk_live_platform_0123456789abcdef", "connect_webhook_secret": whsec,
			"base_url": fake.baseURLForTest(t, h), "mode": "live"}})
		h.setFlag(t, nil, "payments.live_mode", true)
		return h, fake, au, tok
	}
	row := func(t *testing.T, h *harness, au uuid.UUID) (mode, lastError string, updated time.Time) {
		t.Helper()
		if err := h.env.DB.InTenantReadTx(h.ctx, au, func(tx pgx.Tx) error {
			return tx.QueryRow(h.ctx, `SELECT mode, coalesce(last_error, ''), updated_at FROM payments.provider_accounts WHERE provider = 'stripe'`).
				Scan(&mode, &lastError, &updated)
		}); err != nil {
			t.Fatal(err)
		}
		return mode, lastError, updated
	}
	rail := func(t *testing.T, h *harness, tok string) payments.ProviderView {
		t.Helper()
		return providerOf(t, testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil)).Data, "stripe")
	}

	for name, status := range map[string]int{"not found": 0, "forbidden": http.StatusForbidden} {
		t.Run("Stripe answers "+name, func(t *testing.T) {
			h, fake, au, tok := setup(t)
			fake.mu.Lock()
			fake.otherMode = status
			fake.mu.Unlock()
			disconnected := len(h.events(t, au, contracts.EventProviderDisconnect))

			// the status pull: a 409 that says to connect again, recorded on the row once (it was not_found or
			// not_configured on every pull); the rail stops offering cards on it
			rec := h.do(t, "GET", "/v1/payments/providers/stripe/status", tok, nil)
			problem(t, rec, 409, "account_other_environment")
			if body := rec.Body.String(); !strings.Contains(body, "while Stripe was in test mode") || !strings.Contains(body, "in live mode") {
				t.Fatalf("the 409 says %s", body)
			}
			if mode, lastErr, _ := row(t, h, au); mode != "test" || lastErr != "account_other_environment" {
				t.Fatalf("row after the pull: mode %s, last_error %q", mode, lastErr)
			}
			if st := rail(t, h, tok); st.Ready || st.Reason != "reconnect_required" {
				t.Fatalf("a test-mode account with live keys: ready %v, reason %q", st.Ready, st.Reason)
			}
			// the hourly job neither fails nor rewrites the row
			_, _, marked := row(t, h, au)
			h.env.Clock.Advance(2 * time.Hour)
			h.env.RunJobs(t, payments.JobConnectRefresh)
			if _, lastErr, at := row(t, h, au); lastErr != "account_other_environment" || !at.Equal(marked) {
				t.Fatalf("the refresh job: last_error %q, updated %v (was %v)", lastErr, at, marked)
			}

			// Connect Stripe creates the merchant's own live account in its place, audited with both ids; the test-mode
			// account was never connected in live mode, so replacing it is no disconnect
			rec = h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil)
			testkit.Status(t, rec, 200)
			res := testkit.JSON[payments.ConnectResult](t, rec)
			if res.Replaced != "acct_test1" || res.Account.ExternalAccountID != "acct_test2" || res.Account.Mode != "live" || res.Test ||
				res.Account.Status != "pending" || res.Account.LastError != "" || !strings.HasSuffix(res.OnboardingURL, "/acct_test2") {
				t.Fatalf("connect after the switch %+v", res)
			}
			creates := fake.find("POST", "/v1/accounts")
			if len(creates) != 2 || !strings.HasPrefix(creates[1].Auth, "Bearer sk_live_") ||
				creates[1].IdemKey != "owletly:"+au.String()+":account:acct_test1:1:replace" {
				t.Fatalf("replacement account call %+v", creates)
			}
			if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.provider.account_replaced'
				AND before->>'external_account_id' = 'acct_test1' AND before->>'reason' = 'account_other_environment' AND before->>'mode' = 'test'
				AND after->>'external_account_id' = 'acct_test2' AND after->>'mode' = 'live'`, au); n != 1 {
				t.Fatalf("replacement audited %d times", n)
			}
			if n := len(h.events(t, au, contracts.EventProviderDisconnect)); n != disconnected {
				t.Fatalf("replacing a test-mode account published %d disconnected events", n-disconnected)
			}
			// the live account's status pull works
			rec = h.do(t, "GET", "/v1/payments/providers/stripe/status", tok, nil)
			testkit.Status(t, rec, 200)
			if acct := testkit.JSON[payments.ProviderAccount](t, rec); acct.ExternalAccountID != "acct_test2" || acct.Mode != "live" || acct.LastError != "" {
				t.Fatalf("the live account %+v", acct)
			}
		})
	}

	t.Run("Stripe knows it in both modes", func(t *testing.T) {
		h, fake, _, tok := setup(t)
		fake.mu.Lock()
		delete(fake.modes, "acct_test1") // an OAuth-linked Standard account has one id in test and live mode
		fake.mu.Unlock()
		rec := h.do(t, "GET", "/v1/payments/providers/stripe/status", tok, nil)
		testkit.Status(t, rec, 200)
		if acct := testkit.JSON[payments.ProviderAccount](t, rec); acct.ExternalAccountID != "acct_test1" || acct.Status != "active" ||
			acct.Mode != "live" || acct.LastError != "" {
			t.Fatalf("an account Stripe knows in live mode too %+v", acct)
		}
		if st := rail(t, h, tok); !st.Ready || st.Reason != "" {
			t.Fatalf("an account Stripe knows in live mode too: ready %v, reason %q", st.Ready, st.Reason)
		}
		rec = h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil)
		testkit.Status(t, rec, 200)
		if res := testkit.JSON[payments.ConnectResult](t, rec); res.Replaced != "" || res.Account.ExternalAccountID != "acct_test1" || res.Account.Mode != "live" {
			t.Fatalf("connect kept the account %+v", res)
		}
		if n := len(fake.find("POST", "/v1/accounts")); n != 1 {
			t.Fatalf("accounts created %d", n)
		}
	})

	t.Run("Connect Stripe asks Stripe before the status pull did", func(t *testing.T) {
		h, fake, _, tok := setup(t)
		rec := h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil)
		testkit.Status(t, rec, 200)
		if res := testkit.JSON[payments.ConnectResult](t, rec); res.Replaced != "acct_test1" || res.Account.ExternalAccountID != "acct_test2" {
			t.Fatalf("connect right after the switch %+v", res)
		}
		for _, l := range fake.find("POST", "/v1/account_links") {
			if l.Form.Get("account") == "acct_test1" && strings.HasPrefix(l.Auth, "Bearer sk_live_") {
				t.Fatal("Stripe was asked for a live onboarding link of a test-mode account")
			}
		}
	})
}
