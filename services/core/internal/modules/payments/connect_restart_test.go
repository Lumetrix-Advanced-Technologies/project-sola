package payments_test

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-0493: simulated connected accounts live in the simulator, so an owletly-core restarted without a simulator state
// directory (or with an emptied one) no longer knows them. Before the fix the status page and the hourly
// payments.refresh_connect job failed with not_found (a warning every hour, last_error not_found) and a pending
// onboarding could not be finished after a deploy. The workspace's provider_accounts row is the lasting record: the
// account is restored from it.
func TestSimConnectAccountLostAtRestart(t *testing.T) {
	h := newHarness(t)
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	h.enable(t, au, "stripe")
	sim := h.stripeSim(t)
	res := testkit.JSON[payments.ConnectResult](t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil))
	h.complete(t, res.OnboardingURL[strings.Index(res.OnboardingURL, payment.SimPagePath)+len(payment.SimPagePath):], payment.OutcomeApprove)

	// lose sets the workspace's row to an account the simulator never saw (what a restart leaves behind)
	lose := func(ext, status string, charges bool, lastError string) {
		t.Helper()
		if err := h.env.DB.InTenantTx(h.ctx, au, func(tx pgx.Tx) error {
			_, err := tx.Exec(h.ctx, `UPDATE payments.provider_accounts SET external_account_id = $1, status = $2, charges_enabled = $3,
				payouts_enabled = $3, details_submitted = $3, requirements = CASE WHEN $3 THEN '[]'::jsonb ELSE '["external_account"]'::jsonb END,
				last_error = NULLIF($4, '') WHERE provider = 'stripe'`, ext, status, charges, lastError)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := sim.RetrieveAccount(h.ctx, ext); !apperr.IsNotFound(err) {
			t.Fatalf("the simulator knows %s: %v", ext, err)
		}
	}
	status := func() payments.ProviderAccount {
		t.Helper()
		rec := h.do(t, "GET", "/v1/payments/providers/stripe/status", tok, nil)
		testkit.Status(t, rec, 200)
		return testkit.JSON[payments.ProviderAccount](t, rec)
	}

	// an active account: the hourly job refreshes it instead of failing with not_found
	lose("simacct_lost_after_restart", "active", true, "")
	h.env.Clock.Advance(2 * time.Hour)
	if n := h.env.RunJobs(t, payments.JobConnectRefresh); n == 0 {
		t.Fatal("the connect refresh job did not run")
	}
	if got, err := sim.RetrieveAccount(h.ctx, "simacct_lost_after_restart"); err != nil || !got.Ready() { // the job restored it
		t.Fatalf("restored account %+v %v", got, err)
	}
	var lastError *string
	var synced time.Time
	if err := h.env.DB.InTenantReadTx(h.ctx, au, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT last_error, last_synced_at FROM payments.provider_accounts WHERE provider = 'stripe'`).Scan(&lastError, &synced)
	}); err != nil || lastError != nil || !synced.Equal(h.env.Clock.Now()) {
		t.Fatalf("the refresh job left last_error %v, last_synced_at %v (%v)", lastError, synced, err)
	}
	acct := status()
	if acct.ExternalAccountID != "simacct_lost_after_restart" || acct.Status != "active" || !acct.ChargesEnabled || acct.LastError != "" {
		t.Fatalf("after the refresh job %+v", acct)
	}

	// a pending onboarding is finished after the restart: Connect Stripe's fresh link (no status pull before it) …
	lose("simacct_lost_pending", "pending", false, "")
	rec := h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil)
	testkit.Status(t, rec, 200)
	again := testkit.JSON[payments.ConnectResult](t, rec)
	if again.Account.ExternalAccountID != "simacct_lost_pending" || !strings.Contains(again.OnboardingURL, payment.SimPagePath) {
		t.Fatalf("connect again %+v", again)
	}
	h.complete(t, again.OnboardingURL[strings.Index(again.OnboardingURL, payment.SimPagePath)+len(payment.SimPagePath):], payment.OutcomeApprove)
	if acct = status(); acct.Status != "active" || !acct.ChargesEnabled || acct.LastError != "" {
		t.Fatalf("onboarding finished after the restart %+v", acct)
	}
	// … and the status page of a pending account that was lost
	lose("simacct_lost_pending_2", "pending", false, "")
	if acct = status(); acct.Status != "pending" || acct.ChargesEnabled || acct.LastError != "" || len(acct.Requirements) != 1 {
		t.Fatalf("pending account after the restart %+v", acct)
	}

	// a refused account (not the merchant's own, D-587) stays refused
	lose("simacct_lost_refused", "restricted", false, "account_not_merchant_owned")
	if acct = status(); acct.Status != "restricted" || acct.ChargesEnabled || acct.LastError != "account_not_merchant_owned" {
		t.Fatalf("refused account after the restart %+v", acct)
	}

	// a row recorded in test or live mode is a real Stripe account: never mirrored into the simulator, by the status
	// page or by Connect Stripe (which relabelled the row simulator and copied the account into the simulator)
	setMode := func(mode string) {
		t.Helper()
		if err := h.env.DB.InTenantTx(h.ctx, au, func(tx pgx.Tx) error {
			_, err := tx.Exec(h.ctx, `UPDATE payments.provider_accounts SET mode = $1 WHERE provider = 'stripe'`, mode)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	row := func() (lastError string, updated time.Time) {
		t.Helper()
		if err := h.env.DB.InTenantReadTx(h.ctx, au, func(tx pgx.Tx) error {
			return tx.QueryRow(h.ctx, `SELECT coalesce(last_error, ''), updated_at FROM payments.provider_accounts WHERE provider = 'stripe'`).Scan(&lastError, &updated)
		}); err != nil {
			t.Fatal(err)
		}
		return lastError, updated
	}
	rail := func() payments.ProviderView {
		t.Helper()
		return providerOf(t, testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil)).Data, "stripe")
	}
	disconnected := len(h.events(t, au, contracts.EventProviderDisconnect))
	for _, mode := range []string{"test", "live"} {
		ext := "acct_real_" + mode + "_mode"
		lose(ext, "active", true, "")
		setMode(mode)
		// the rail says what its status pull says: connect again, even though its row says active and payments are
		// simulated (it stayed ready with no reason, while the pull said to reconnect)
		if st := rail(); st.Ready || st.Reason != "reconnect_required" {
			t.Fatalf("a %s-mode account in simulator mode: ready %v, reason %q", mode, st.Ready, st.Reason)
		}
		// the status pull asks neither the simulator nor Stripe: a 409 that says to connect again (it was a not_found on
		// every pull), recorded on the row once; the hourly job skips the workspace instead of warning every hour
		problem(t, h.do(t, "GET", "/v1/payments/providers/stripe/status", tok, nil), 409, "account_other_environment")
		lastErr, marked := row()
		if lastErr != "account_other_environment" {
			t.Fatalf("a %s-mode account's last_error %q", mode, lastErr)
		}
		h.env.Clock.Advance(2 * time.Hour)
		h.env.RunJobs(t, payments.JobConnectRefresh)
		if lastErr, at := row(); lastErr != "account_other_environment" || !at.Equal(marked) {
			t.Fatalf("the refresh job over a %s-mode account: last_error %q, updated %v (was %v)", mode, lastErr, at, marked)
		}
		if _, err := sim.RetrieveAccount(h.ctx, ext); !apperr.IsNotFound(err) {
			t.Fatalf("a %s-mode account was mirrored into the simulator by the status page: %v", mode, err)
		}
		// Connect Stripe starts a simulated account in its place, audited with both ids; replacing an account that was
		// never connected in this environment is no disconnect
		rec := h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil)
		testkit.Status(t, rec, 200)
		res := testkit.JSON[payments.ConnectResult](t, rec)
		if res.Replaced != ext || res.Account.ExternalAccountID == ext || !strings.HasPrefix(res.Account.ExternalAccountID, "simacct") ||
			res.Account.Mode != "simulator" || res.Account.Status != "pending" || res.Account.ChargesEnabled || res.Account.LastError != "" ||
			!strings.Contains(res.OnboardingURL, payment.SimPagePath) {
			t.Fatalf("connect over a %s-mode account %+v", mode, res)
		}
		if _, err := sim.RetrieveAccount(h.ctx, ext); !apperr.IsNotFound(err) {
			t.Fatalf("a %s-mode account was mirrored into the simulator by Connect Stripe: %v", mode, err)
		}
		if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.provider.account_replaced'
			AND before->>'external_account_id' = $2 AND before->>'reason' = 'account_other_environment' AND before->>'mode' = $3
			AND after->>'external_account_id' = $4`, au, ext, mode, res.Account.ExternalAccountID); n != 1 {
			t.Fatalf("replacement of the %s-mode account audited %d times", mode, n)
		}
		h.complete(t, res.OnboardingURL[strings.Index(res.OnboardingURL, payment.SimPagePath)+len(payment.SimPagePath):], payment.OutcomeApprove)
		if acct = status(); acct.ExternalAccountID != res.Account.ExternalAccountID || acct.Mode != "simulator" || acct.Status != "active" || acct.LastError != "" {
			t.Fatalf("the simulated account that replaced the %s-mode one %+v", mode, acct)
		}
		if st := rail(); !st.Ready || st.Reason != "" {
			t.Fatalf("the simulated account that replaced the %s-mode one: ready %v, reason %q", mode, st.Ready, st.Reason)
		}
	}
	if n := len(h.events(t, au, contracts.EventProviderDisconnect)); n != disconnected {
		t.Fatalf("replacing an account of the other environment published %d disconnected events", n-disconnected)
	}
}

// BUG-0493, the other way round: a simulated connected account (recorded while the deployment simulated payments) does
// not exist at Stripe. Connect Stripe creates the merchant's own Stripe account in its place instead of asking Stripe
// for an onboarding link of simacct_… (which failed on every try, so the merchant could never onboard).
func TestStripeConnectReplacesASimulatedAccount(t *testing.T) {
	h, fake := newLiveHarness(t)
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	h.enable(t, au, "stripe")
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil), 200)
	if err := h.env.DB.InTenantTx(h.ctx, au, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `UPDATE payments.provider_accounts SET external_account_id = 'simacct_from_the_simulator', mode = 'simulator',
			status = 'active', charges_enabled = true, payouts_enabled = true, details_submitted = true, requirements = '[]'::jsonb
			WHERE provider = 'stripe'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	disconnected := len(h.events(t, au, contracts.EventProviderDisconnect))
	// it cannot take a charge here (its row says active) and its status pull asks Stripe nothing
	if st := providerOf(t, testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", tok, nil)).Data, "stripe"); st.Ready || st.Reason != "reconnect_required" {
		t.Fatalf("a simulated account with Stripe: ready %v, reason %q", st.Ready, st.Reason)
	}
	retrieved := len(fake.find("GET", "/v1/accounts/simacct_from_the_simulator"))
	problem(t, h.do(t, "GET", "/v1/payments/providers/stripe/status", tok, nil), 409, "account_other_environment")
	if n := len(fake.find("GET", "/v1/accounts/simacct_from_the_simulator")); n != retrieved {
		t.Fatalf("Stripe was asked for a simulated account %d times", n-retrieved)
	}

	rec := h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil)
	testkit.Status(t, rec, 200)
	res := testkit.JSON[payments.ConnectResult](t, rec)
	if res.Replaced != "simacct_from_the_simulator" || res.Account.ExternalAccountID != "acct_test2" || res.Account.Mode != "test" ||
		res.Account.Status != "pending" || res.Account.ChargesEnabled || !strings.HasPrefix(res.OnboardingURL, "https://connect.stripe.test/") {
		t.Fatalf("connect over a simulated account %+v", res)
	}
	creates := fake.find("POST", "/v1/accounts")
	if len(creates) != 2 || creates[1].IdemKey != "owletly:"+au.String()+":account:simacct_from_the_simulator:1:replace" {
		t.Fatalf("replacement account call %+v", creates)
	}
	for _, l := range fake.find("POST", "/v1/account_links") {
		if l.Form.Get("account") == "simacct_from_the_simulator" {
			t.Fatal("Stripe was asked for an onboarding link of a simulated account")
		}
	}
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.provider.account_replaced'
		AND before->>'external_account_id' = 'simacct_from_the_simulator' AND before->>'reason' = 'account_other_environment'
		AND before->>'mode' = 'simulator' AND after->>'external_account_id' = 'acct_test2'`, au); n != 1 {
		t.Fatalf("replacement audited %d times", n)
	}
	if n := len(h.events(t, au, contracts.EventProviderDisconnect)); n != disconnected {
		t.Fatalf("replacing a simulated account published %d disconnected events", n-disconnected)
	}
	// the Stripe account recorded in this environment is reused, as before
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil), 200)
	if n := len(fake.find("POST", "/v1/accounts")); n != 2 {
		t.Fatalf("accounts created %d", n)
	}
}
