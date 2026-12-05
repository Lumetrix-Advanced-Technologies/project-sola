package payments_test

import (
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Credentials stored in plaintext before 2026-12-04 (or written by the ops settings editor) are sealed by the sweep
// (worker start, periodic job, ops action); the module keeps working with them and the sweep is idempotent.
func TestStoredCredentialsAreSealedBySweep(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")
	const appSecret, password, nagadKey = "legacy-bkash-secret-0123456789", "legacy-bkash-pass-0123456789", "legacy-nagad-private-key-material"
	if _, err := h.env.Deps.Settings.Set(h.ctx, &bd, payments.ModuleID, map[string]any{"credentials": map[string]any{
		"bkash": map[string]any{"app_key": "legacy-app-key-0123456789", "app_secret": appSecret, "username": "merchant01", "password": password},
		"nagad": map[string]any{"merchant_id": "683002007104225", "merchant_number": "01711000000", "merchant_private_key": nagadKey, "pg_public_key": "pub"}}}, "legacy"); err != nil {
		t.Fatal(err)
	}
	h.setGlobal(t, map[string]any{"stripe": map[string]any{"secret_key": "sk_test_legacy0123456789", "connect_webhook_secret": "whsec_legacy0123456789", "mode": "test"}})
	// plaintext still works before the sweep
	v := testkit.JSON[payments.SettingsView](t, h.do(t, "GET", "/v1/payments/settings", h.owner(t, bd), nil))
	if v.Credentials["bkash"].(map[string]any)["complete"] != true || !v.Platform.StripeConfigured {
		t.Fatalf("before the sweep %+v %+v", v.Credentials["bkash"], v.Platform)
	}
	res, err := h.env.Deps.Platform.Registry.Invoke(h.ctx, module.ActionCall{Key: payments.ActionSealCredentials, Actor: audit.System("test")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := res.(payments.SealResult); r.Layers != 2 || r.Values != 6 {
		t.Fatalf("sweep %+v", r)
	}
	layer, _ := h.env.Deps.Settings.Get(h.ctx, &bd, payments.ModuleID)
	bk := layer["credentials"].(map[string]any)["bkash"].(map[string]any)
	if !strings.HasPrefix(bk["app_secret"].(string), "owv1.") || !strings.HasPrefix(bk["password"].(string), "owv1.") || bk["username"] != "merchant01" ||
		!strings.HasPrefix(layer["credentials"].(map[string]any)["nagad"].(map[string]any)["merchant_private_key"].(string), "owv1.") {
		t.Fatalf("tenant layer %+v", layer)
	}
	global, _ := h.env.Deps.Settings.Get(h.ctx, nil, payments.ModuleID)
	if sk := global["stripe"].(map[string]any)["secret_key"].(string); !strings.HasPrefix(sk, "owv1.") || strings.Contains(sk, "legacy") {
		t.Fatalf("global layer %+v", global["stripe"])
	}
	// sealed values are opened where they are used: the view is unchanged
	v = testkit.JSON[payments.SettingsView](t, h.do(t, "GET", "/v1/payments/settings", h.owner(t, bd), nil))
	if v.Credentials["bkash"].(map[string]any)["complete"] != true || v.Credentials["bkash"].(map[string]any)["app_secret"] != "••••••••6789" ||
		!v.Platform.StripeConfigured {
		t.Fatalf("after the sweep %+v %+v", v.Credentials["bkash"], v.Platform)
	}
	// idempotent
	res, err = h.env.Deps.Platform.Registry.Invoke(h.ctx, module.ActionCall{Key: payments.ActionSealCredentials, Actor: audit.System("test")}, nil)
	if err != nil || res.(payments.SealResult).Values != 0 {
		t.Fatalf("second sweep %+v %v", res, err)
	}
	// a ciphertext moved to another workspace does not open there (bound to the workspace)
	other := h.tenant(t, "BD")
	if _, err := h.env.Deps.Settings.Set(h.ctx, &other, payments.ModuleID, map[string]any{"credentials": map[string]any{"bkash": bk}}, "attacker"); err != nil {
		t.Fatal(err)
	}
	v = testkit.JSON[payments.SettingsView](t, h.do(t, "GET", "/v1/payments/settings", h.owner(t, other), nil))
	if v.Credentials["bkash"].(map[string]any)["complete"] == true {
		t.Fatal("a sealed credential copied to another workspace must not open")
	}
	// an over-long SSLCommerz store password is still refused (the schema allows the sealed form)
	rec := h.do(t, "PUT", "/v1/payments/settings", h.owner(t, bd), map[string]any{"credentials": map[string]any{"sslcommerz": map[string]any{
		"store_passwd": strings.Repeat("p", 31)}}})
	if rec.Code != 400 && rec.Code != 422 {
		t.Fatalf("long store password = %d", rec.Code)
	}
}

// A 4096-bit Nagad private key (about 3,300 characters) is accepted: the schema limit is the sealed form's and the
// plaintext limit is checked before sealing; a value over it is refused with the length the merchant typed. One
// workspace whose layer cannot be sealed no longer stops the sweep for the workspaces after it (2026-12-05 review).
func TestLongSecretsAndSweepPastFailures(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")
	key := "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("MIIJQgIBADANBgkqhkiG9w0BAQEFAASCCSwwggkoAgEAAoICAQ", 64) + "\n-----END PRIVATE KEY-----"
	if len(key) < 3200 || len(key) > 4096 {
		t.Fatalf("test key length %d", len(key))
	}
	rec := h.do(t, "PUT", "/v1/payments/settings", h.owner(t, bd), map[string]any{"credentials": map[string]any{"nagad": map[string]any{
		"merchant_private_key": key}}})
	if rec.Code != 200 {
		t.Fatalf("a 4096-bit key = %d %s", rec.Code, rec.Body.String())
	}
	layer, _ := h.env.Deps.Settings.Get(h.ctx, &bd, payments.ModuleID)
	if v := layer["credentials"].(map[string]any)["nagad"].(map[string]any)["merchant_private_key"].(string); !strings.HasPrefix(v, "owv1.") {
		t.Fatal("the key was not stored sealed")
	}
	rec = h.do(t, "PUT", "/v1/payments/settings", h.owner(t, bd), map[string]any{"credentials": map[string]any{"nagad": map[string]any{
		"merchant_private_key": strings.Repeat("k", 4097)}}})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "credentials.nagad.merchant_private_key") ||
		!strings.Contains(rec.Body.String(), "got 4097") {
		t.Fatalf("an over-long key = %d %s", rec.Code, rec.Body.String())
	}

	// the sweep: a good workspace written first, a bad one (over the plaintext limit, written by the ops editor) last,
	// so the bad one comes first (layers are swept newest first)
	good, bad := h.tenant(t, "BD"), h.tenant(t, "BD")
	if _, err := h.env.Deps.Settings.Set(h.ctx, &good, payments.ModuleID, map[string]any{"credentials": map[string]any{
		"bkash": map[string]any{"app_secret": "legacy-bkash-secret-0123456789"}}}, "legacy"); err != nil {
		t.Fatal(err)
	}
	h.env.Clock.Advance(time.Second)
	if _, err := h.env.Deps.Settings.Set(h.ctx, &bad, payments.ModuleID, map[string]any{"credentials": map[string]any{
		"nagad": map[string]any{"merchant_private_key": strings.Repeat("k", 5000)}}}, "ops editor"); err != nil {
		t.Fatal(err)
	}
	res, err := h.env.Deps.Platform.Registry.Invoke(h.ctx, module.ActionCall{Key: payments.ActionSealCredentials, Actor: audit.System("test")}, nil)
	if err == nil || !strings.Contains(err.Error(), bad.String()) {
		t.Fatalf("the failing workspace is not reported: %v", err)
	}
	_ = res
	gl, _ := h.env.Deps.Settings.Get(h.ctx, &good, payments.ModuleID)
	if v := gl["credentials"].(map[string]any)["bkash"].(map[string]any)["app_secret"].(string); !strings.HasPrefix(v, "owv1.") {
		t.Fatal("the sweep stopped at the failing workspace: the next one was not sealed")
	}
}
