package payments_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/tamper"
)

func TestSettingsSecretsAndOperatorOnlyKeys(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")
	tok := h.owner(t, bd)
	const appSecret, password, appKey = "bkash-app-secret-0123456789", "bkash-pass-0123456789", "bkash-app-key-0123456789"
	rec := h.do(t, "PUT", "/v1/payments/settings", tok, map[string]any{"credentials": map[string]any{"bkash": map[string]any{
		"app_key": appKey, "app_secret": appSecret, "username": "merchant01", "password": password}},
		"attempt_ttl_minutes": 45, "statement_descriptor": "Dhaka Threads"})
	testkit.Status(t, rec, 200)
	for _, secret := range []string{appSecret, password, appKey} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("secret in PUT response: %s", rec.Body.String())
		}
	}
	v := testkit.JSON[payments.SettingsView](t, rec)
	bk := v.Credentials["bkash"].(map[string]any)
	if bk["app_secret"] != "••••••••6789" || bk["username"] != "merchant01" || bk["complete"] != true || v.AttemptTTLMinutes != 45 {
		t.Fatalf("masked view %+v", bk)
	}
	// GET masks too; a viewer can read the masked view
	rec = h.do(t, "GET", "/v1/payments/settings", h.owner(t, bd, "viewer"), nil)
	testkit.Status(t, rec, 200)
	for _, secret := range []string{appSecret, password, appKey} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("secret in GET response")
		}
	}
	// a form round-trip with the masked placeholders keeps the stored secrets
	testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", tok, map[string]any{"credentials": map[string]any{"bkash": map[string]any{
		"app_secret": bk["app_secret"], "password": bk["password"], "username": "merchant02"}}}), 200)
	layer, err := h.env.Deps.Settings.Get(h.ctx, &bd, payments.ModuleID)
	if err != nil {
		t.Fatal(err)
	}
	stored := layer["credentials"].(map[string]any)["bkash"].(map[string]any)
	if stored["username"] != "merchant02" {
		t.Fatalf("round trip %+v", stored)
	}
	// secrets are stored sealed by the vault (bound to the workspace and the setting), never in plaintext
	for k, want := range map[string]string{"app_secret": appSecret, "password": password, "app_key": appKey} {
		sv, _ := stored[k].(string)
		if !strings.HasPrefix(sv, "owv1.") || strings.Contains(sv, want) {
			t.Fatalf("%s stored as %q", k, sv)
		}
		if got, err := h.env.Deps.Vault.OpenString(bd, "payments:credentials.bkash."+k, sv); err != nil || got != want {
			t.Fatalf("round trip lost %s: %v", k, err)
		}
	}
	// the audit trail names keys only
	var after string
	if err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT coalesce(string_agg(after::text, ' '), '') FROM platform.audit_log WHERE action = 'payments.settings.updated'`).Scan(&after)
	}); err != nil {
		t.Fatal(err)
	}
	if after == "" || strings.Contains(after, appSecret) || strings.Contains(after, password) {
		t.Fatalf("audit %q", after)
	}

	// operator-only and global-only keys: a merchant cannot point Owletly at another host, set Owletly's fee or touch the
	// platform Stripe account
	cases := []struct {
		body map[string]any
		code string
	}{
		{map[string]any{"credentials": map[string]any{"bkash": map[string]any{"base_url": "https://169.254.169.254/"}}}, "setting_operator_only"},
		{map[string]any{"return_base_url": "https://evil.test"}, "setting_operator_only"},
		{map[string]any{"connect_return_url": "https://evil.test"}, "setting_operator_only"},
		{map[string]any{"platform_fee_bps": 0.5e3}, "setting_operator_only"},
		{map[string]any{"stripe": map[string]any{"connect_client_id": "ca_x"}}, "setting_global_only"},
	}
	for _, c := range cases {
		problem(t, h.do(t, "PUT", "/v1/payments/settings", tok, c.body), 403, c.code)
	}
	// echoing the current value (a settings form) is fine
	testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", tok, map[string]any{"return_base_url": v.ReturnBaseURL, "platform_fee_bps": 0}), 200)
	// BUG-0464: the URL shown is the one resolved from the deployment; echoed back it is not pinned in the workspace's layer
	if v.ReturnBaseURL != "http://localhost:8080" || v.ConnectReturnURL != "http://localhost:5173/payments/providers" {
		t.Fatalf("resolved URLs %q %q", v.ReturnBaseURL, v.ConnectReturnURL)
	}
	if layer, err = h.env.Deps.Settings.Get(h.ctx, &bd, payments.ModuleID); err != nil || layer["return_base_url"] != nil {
		t.Fatalf("an echoed return_base_url was written to the workspace layer: %v %v", layer["return_base_url"], err)
	}
	// card-like values are rejected anywhere in settings
	for _, d := range []string{"4111111111111111", "Card 4111 1111 1111 1111", "ab"} {
		rec := h.do(t, "PUT", "/v1/payments/settings", tok, map[string]any{"statement_descriptor": d})
		if rec.Code != 400 {
			t.Fatalf("descriptor %q accepted: %d %s", d, rec.Code, rec.Body.String())
		}
	}
	problem(t, h.do(t, "PUT", "/v1/payments/settings", tok, map[string]any{"credentials": map[string]any{"bkash": map[string]any{"username": "5555 5555 5555 4444"}}}), 400, "validation_failed")
	// a viewer cannot write
	testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", h.owner(t, bd, "viewer"), map[string]any{"attempt_ttl_minutes": 10}), 403)
}

// syncBuffer is a goroutine-safe log sink.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

var testPANs = []string{"4111111111111111", "4111 1111 1111 1111", "4111-1111-1111-1111", "5555555555554444", "378282246310005"}

func TestCardNumbersAreNeverLogged(t *testing.T) {
	mod := payments.New().(*payments.Module)
	database := testkit.NewDB(t, mod)
	d := testkit.NewDeps(t, database)
	logs := &syncBuffer{}
	d.Log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	testkit.InitModules(t, d)
	env := &testkit.Env{DB: database, Deps: d, Clock: testkit.Clock(d), Tenant: testkit.NewTenant(t, database), Handler: app.NewHandler(d, nil)}
	h := wire(t, env, mod)
	bd := h.tenant(t, "BD")
	tok := h.owner(t, bd)
	h.enable(t, bd, "bkash")

	// card-like numbers in paths and queries are refused before the access log records them
	for _, p := range []string{"/v1/payments/attempts/4111111111111111", "/v1/payments/attempts?ref_type=4111-1111-1111-1111",
		"/public/v1/payments/return/5555555555554444", "/hooks/payments/bkash?paymentID=378282246310005"} {
		problem(t, h.do(t, "GET", p, tok, nil), 400, "card_data_rejected")
	}
	// free text with a card number: redacted before it is stored, sent or logged
	req := h.request(20000, "BDT", "")
	req.Description = "order paid with 4111 1111 1111 1111"
	req.Customer.Name = "Rahim 5555555555554444"
	a, err := h.port.CreatePayment(h.ctx, bd, req)
	if err != nil {
		t.Fatal(err)
	}
	h.complete(t, simToken(t, a.NextAction), payment.OutcomeApprove)
	rec := h.do(t, "POST", "/v1/payments/attempts/"+a.ID.String()+"/refund", tok, map[string]any{"amount": money.BDT(500), "reason": "customer sent card 4111-1111-1111-1111 by chat"})
	testkit.Status(t, rec, 201)
	if r := testkit.JSON[payments.Refund](t, rec); strings.Contains(r.Reason, "4111") || !strings.Contains(r.Reason, "[card redacted]") {
		t.Fatalf("refund reason %q", r.Reason)
	}
	dt := h.attempt(t, bd, a.ID)
	if strings.Contains(dt.Description, "4111") {
		t.Fatalf("description stored with a card number: %q", dt.Description)
	}
	// webhooks with card data in the body: rejected as unsigned, nothing logged verbatim
	h.do(t, "POST", "/hooks/payments/simulator", "", `{"id":"x","card":"4111111111111111"}`, payment.SimProviderHeader, "bkash")
	h.do(t, "POST", "/hooks/payments/bkash", "", `{"paymentID":"378282246310005","card":"4111111111111111"}`)
	// the module logger redacts whatever reaches it
	modLog := h.mod.LoggerForTest()
	modLog.Warn("payer typed 4111 1111 1111 1111", "detail", "5555555555554444", "nested", slog.GroupValue(slog.String("pan", "378282246310005")))

	out := logs.String()
	if !strings.Contains(out, "http request") {
		t.Fatal("no access log captured; the test is not looking at the right logger")
	}
	for _, pan := range testPANs {
		if strings.Contains(out, pan) {
			i := strings.Index(out, pan)
			t.Fatalf("card number %q logged: …%s…", pan, out[max(0, i-200):min(len(out), i+100)])
		}
	}
	if !strings.Contains(out, "[card redacted]") {
		t.Fatal("redaction marker missing from the module logs")
	}
}

func TestSimulatorWebhookSecurity(t *testing.T) {
	h := newHarness(t)
	au := h.tenant(t, "AU")
	h.enable(t, au, "stripe")
	p, err := h.env.Deps.Integr.Payment("stripe", nil)
	if err != nil {
		t.Fatal(err)
	}
	sim, _ := payment.AsSimulator(p)
	h.env.Deps.Integr.SetPaymentDeliverer(nil) // record only: the test posts deliveries itself
	t.Cleanup(func() {})
	a, err := h.port.CreatePayment(h.ctx, au, h.request(7000, "AUD", ""))
	if err != nil {
		t.Fatal(err)
	}
	tok := simToken(t, a.NextAction)
	if _, err := sim.Complete(h.ctx, tok, payment.OutcomeApprove); err != nil {
		t.Fatal(err)
	}
	dels := sim.Deliveries()
	del := dels[len(dels)-1]
	post := func(body []byte, hdr http.Header) int {
		args := []string{}
		for k := range hdr {
			args = append(args, k, hdr.Get(k))
		}
		return h.do(t, "POST", "/hooks/payments/simulator", "", body, args...).Code
	}
	// forged: another key, a tampered body, no signature
	forged := del.Header.Clone()
	forged.Set(payment.SimSignatureHeader, payment.SignTimestamped("not-the-key", h.env.Clock.Now(), del.Body))
	tampered := bytes.Replace(del.Body, []byte(`"amount"`), []byte(`"amoun_"`), 1)
	unsigned := del.Header.Clone()
	unsigned.Del(payment.SimSignatureHeader)
	for _, c := range []struct {
		body []byte
		hdr  http.Header
	}{{del.Body, forged}, {tampered, del.Header}, {del.Body, unsigned}} {
		if code := post(c.body, c.hdr); code != 401 {
			t.Fatalf("forged simulator webhook: %d", code)
		}
	}
	if got, _ := h.port.GetAttempt(h.ctx, au, a.ID); got.Status != contracts.PaymentRequiresAction {
		t.Fatalf("forged webhook changed state: %+v", got)
	}
	// expired: a valid signature from 10 minutes ago
	h.env.Clock.Advance(10 * time.Minute)
	if code := post(del.Body, del.Header); code != 401 {
		t.Fatalf("expired signature: %d", code)
	}
	h.env.Clock.Advance(-10 * time.Minute)
	// genuine, then replayed (re-signed inside the window): processed once
	if code := post(del.Body, del.Header); code != 200 {
		t.Fatalf("genuine webhook %d", code)
	}
	if got, _ := h.port.GetAttempt(h.ctx, au, a.ID); got.Status != contracts.PaymentCaptured {
		t.Fatalf("not captured %+v", got)
	}
	resigned := del.Header.Clone()
	resigned.Set(payment.SimSignatureHeader, payment.SignTimestamped(payment.SimulatorWebhookKey(h.env.Deps.Integr.WebhookSecret()), h.env.Clock.Now(), del.Body))
	rec := h.do(t, "POST", "/hooks/payments/simulator", "", del.Body, payment.SimSignatureHeader, resigned.Get(payment.SimSignatureHeader),
		payment.SimProviderHeader, "stripe")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "duplicate") {
		t.Fatalf("replay %d %s", rec.Code, rec.Body.String())
	}
	if n := len(h.events(t, au, contracts.EventPaymentCaptured)); n != 1 {
		t.Fatalf("captured events %d", n)
	}
	// the simulator TEST page API: forged tokens are 404
	testkit.Status(t, h.do(t, "GET", "/public/v1/payments/sim/sim_forged.token", "", nil), 404)
	testkit.Status(t, h.do(t, "GET", "/public/v1/payments/sim/"+tamper.Symbol(tok), "", nil), 404)
	// return tokens: forged ones are 404, and another tenant's attempt id inside a forged token resolves nowhere
	testkit.Status(t, h.do(t, "GET", "/public/v1/payments/return/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "", nil), 404)
	_ = context.Background()
}

// BUG-0472: provider webhooks of a workspace billing suspended, or whose payments module was switched off (an
// entitlement downgrade), are still persisted and processed: the money already moved (a capture, a dispute). Only the
// kill switch refuses them, with 503 so the provider retries once it is released.
func TestVerifiedWebhooksPersistForSuspendedOrDisabledWorkspaces(t *testing.T) {
	h := newHarness(t)
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	h.enable(t, au, "stripe")
	sim := h.stripeSim(t)
	h.env.Deps.Integr.SetPaymentDeliverer(nil) // record only: the test posts deliveries itself
	post := func() *httptest.ResponseRecorder {
		t.Helper()
		dels := sim.Deliveries()
		del := dels[len(dels)-1]
		return h.do(t, "POST", "/hooks/payments/simulator", "", del.Body, payment.SimSignatureHeader, del.Header.Get(payment.SimSignatureHeader),
			payment.SimProviderHeader, del.Header.Get(payment.SimProviderHeader))
	}
	a, err := h.port.CreatePayment(h.ctx, au, h.request(7000, "AUD", ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sim.Complete(h.ctx, simToken(t, a.NextAction), payment.OutcomeApprove); err != nil {
		t.Fatal(err)
	}
	ref := h.attempt(t, au, a.ID).ProviderRef
	st := tenancy.StatusSuspended
	if _, _, err := h.env.Deps.Platform.Tenancy.UpdateTenant(h.ctx, au, tenancy.TenantPatch{Status: &st}); err != nil {
		t.Fatal(err)
	}
	if err := h.env.Deps.Platform.Tenancy.SetModuleEnabled(h.ctx, au, payments.ModuleID, false, "test"); err != nil {
		t.Fatal(err)
	}
	problem(t, h.do(t, "GET", "/v1/payments/attempts", tok, nil), 403, "tenant_suspended") // the workspace's own API stays refused

	// the capture's webhook: 200, recorded and processed
	if rec := post(); rec.Code != 200 {
		t.Fatalf("capture webhook of a suspended workspace: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := h.port.GetAttempt(h.ctx, au, a.ID); got.Status != contracts.PaymentCaptured {
		t.Fatalf("not captured %+v", got)
	}
	if n := len(h.events(t, au, contracts.EventPaymentCaptured)); n != 1 {
		t.Fatalf("captured events %d", n)
	}
	// a chargeback opened at the provider: recorded too
	if _, err := sim.Dispute(h.ctx, ref); err != nil {
		t.Fatal(err)
	}
	if rec := post(); rec.Code != 200 {
		t.Fatalf("dispute webhook of a suspended workspace: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := h.port.GetAttempt(h.ctx, au, a.ID); got.Status != contracts.PaymentDisputed {
		t.Fatalf("not disputed %+v", got)
	}

	// the kill switch still pauses them: 503 module_killed, nothing recorded, and the retry after the release lands
	if _, err := h.env.Deps.Platform.Tenancy.Kill(h.ctx, payments.ModuleID, &au, "incident", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := sim.ResolveDispute(h.ctx, ref, true); err != nil {
		t.Fatal(err)
	}
	problem(t, post(), 503, "module_killed")
	if got, _ := h.port.GetAttempt(h.ctx, au, a.ID); got.Status != contracts.PaymentDisputed {
		t.Fatalf("a killed module changed the attempt %+v", got)
	}
	if _, err := h.env.Deps.Platform.Tenancy.Revive(h.ctx, payments.ModuleID, &au); err != nil {
		t.Fatal(err)
	}
	if rec := post(); rec.Code != 200 {
		t.Fatalf("retry after the release: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := h.port.GetAttempt(h.ctx, au, a.ID); got.Status != contracts.PaymentCaptured {
		t.Fatalf("dispute won not recorded %+v", got)
	}
}
