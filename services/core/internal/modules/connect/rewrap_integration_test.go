package connect_test

import (
	"context"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

// connectMetaSim connects the workspace's simulated Facebook Page (+ Instagram) and a WhatsApp number through the
// TEST consent pages and returns the status.
func connectMetaSim(t *testing.T, env *testkit.Env, owner string) contracts.MetaConnectStatus {
	t.Helper()
	ten, err := env.Deps.Platform.Tenancy.GetTenant(t.Context(), env.Tenant)
	if err != nil {
		t.Fatal(err)
	}
	w := channel.SimulatedMetaWorld(env.Tenant.String(), ten.Name)
	st := testkit.JSON[contracts.MetaStart](t, env.Do(t, "POST", "/v1/connect/meta/facebook/start", owner, map[string]any{"return_path": "/apps"}))
	rec := metaConsent(t, env, st.ConsentURL, url.Values{"state": {st.State}, "decision": {"allow"}, "page_ids": {w.Pages[0].ID}, "ig_ids": {w.Pages[0].Instagram.ID}})
	testkit.Status(t, rec, 303)
	back, _ := url.Parse(rec.Header().Get("Location"))
	testkit.Status(t, env.Do(t, "POST", "/v1/connect/meta/facebook/complete", owner,
		map[string]any{"state": back.Query().Get("state"), "code": back.Query().Get("code")}), 200)
	st = testkit.JSON[contracts.MetaStart](t, env.Do(t, "POST", "/v1/connect/meta/whatsapp/start", owner, nil))
	rec = metaConsent(t, env, st.ConsentURL, url.Values{"state": {st.State}, "decision": {"allow"}, "phone_number_id": {w.Numbers[0].PhoneNumberID}})
	testkit.Status(t, rec, 303)
	back, _ = url.Parse(rec.Header().Get("Location"))
	q := back.Query()
	return testkit.JSON[contracts.MetaConnectStatus](t, env.Do(t, "POST", "/v1/connect/meta/whatsapp/complete", owner, map[string]any{"state": q.Get("state"),
		"code": q.Get("code"), "waba_id": q.Get("waba_id"), "phone_number_id": q.Get("phone_number_id")}))
}

// sealedKeyIDs lists the key id of every vault-sealed value the platform stores (connect's connection tokens, closer's
// Meta tokens and PINs, payments' merchant credentials). Owletly's own app secrets are sealed nowhere (D-1676).
func sealedKeyIDs(t *testing.T, env *testkit.Env) map[string][]string {
	t.Helper()
	ctx := context.Background()
	out := map[string][]string{}
	err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		for name, q := range map[string]string{
			"connect.credentials": `SELECT unnest(ARRAY[sealed_access, sealed_refresh, sealed_extra]) FROM connect.credentials`,
			"closer.meta_logins":  `SELECT sealed_token FROM closer.meta_logins`,
			"closer.meta_assets":  `SELECT unnest(ARRAY[sealed_token, sealed_pin]) FROM closer.meta_assets`,
		} {
			rs, err := tx.Query(ctx, q)
			if err != nil {
				return err
			}
			for rs.Next() {
				var s string
				if err := rs.Scan(&s); err != nil {
					rs.Close()
					return err
				}
				if s != "" {
					out[name] = append(out[name], vault.KeyIDOf(s))
				}
			}
			rs.Close()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	tid := env.Tenant
	layer, err := env.Deps.Settings.Get(ctx, &tid, payments.ModuleID)
	if err != nil {
		t.Fatal(err)
	}
	if creds, ok := layer["credentials"].(map[string]any); ok {
		if bk, ok := creds["bkash"].(map[string]any); ok {
			for _, k := range []string{"app_secret", "password"} {
				if s, _ := bk[k].(string); s != "" {
					out["payments.settings"] = append(out["payments.settings"], vault.KeyIDOf(s))
				}
			}
		}
	}
	return out
}

// One platform-wide rewrap (follow-up, 2026-12-04): after OWLETLY_VAULT_KEY rotation connect.rewrap_secrets moves
// every sealed value of every module to the new key — connect's connection tokens, closer's Meta tokens and WhatsApp PIN,
// payments' provider credentials — so the old key can be dropped; the values still open and a second run is a no-op.
func TestRewrapSecretsCoversEveryModule(t *testing.T) {
	w := newWorldWith(t, connect.New(), closer.New(), payments.New())
	env, ctx := w.env, w.ctx
	env.Tenant, _ = w.tid, env.Tenant // the world's signed-up workspace (identity is installed: a fake token would be refused)
	owner := w.owner
	connectMetaSim(t, env, owner)
	w.connectPlatform(commerce.PlatformDaraz) // connect's own sealed values: the connection's tokens
	// a merchant's own bKash credentials, written in plaintext (the ops settings editor), sealed by payments' sweep
	tid := env.Tenant
	if _, err := env.Deps.Settings.Set(ctx, &tid, payments.ModuleID, map[string]any{"credentials": map[string]any{
		"bkash": map[string]any{"app_secret": "merchant-bkash-secret-rotation-0001", "password": "merchant-bkash-pass-rotation-0001"}}}, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := ports.MustGet[contracts.PaymentsSealedSecrets](env.Deps.Ports).RewrapSealed(ctx); err != nil {
		t.Fatal(err)
	}
	oldID := env.Deps.Vault.KeyID()
	before := sealedKeyIDs(t, env)
	for _, table := range []string{"connect.credentials", "closer.meta_logins", "closer.meta_assets", "payments.settings"} {
		if len(before[table]) == 0 {
			t.Fatalf("nothing sealed in %s: %+v", table, before)
		}
	}

	// rotate: a new current key, the old one kept for decryption only (every module shares the process vault)
	const newKey = "k2026:" + "bmV3LXJvdGF0aW9uLWtleS1mb3ItdGVzdHMtMDAwMDE="
	*env.Deps.Vault = *vault.MustNew(newKey, vault.DevKey)
	res, err := env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: connect.ActionRewrapSecrets, Actor: audit.System("test")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := res.(map[string]any)
	mods := map[string]map[string]any{}
	for _, m := range out["modules"].([]map[string]any) {
		mods[m["module"].(string)] = m
	}
	if out["key_id"] != "k2026" || mods["closer"]["rewrapped"].(int) < 4 || mods["payments"]["rewrapped"].(int) != 2 || out["rewrapped"].(int) < 1 ||
		mods["identity"]["installed"] != true || mods["identity"]["error"] != nil {
		t.Fatalf("rewrap result %+v", out)
	}
	for table, kids := range sealedKeyIDs(t, env) {
		for _, kid := range kids {
			if kid != "k2026" {
				t.Fatalf("%s still has a value sealed with %s (old %s)", table, kid, oldID)
			}
		}
	}
	// drop the old key: the Meta tokens and PIN still open (token check), payments still reads its credentials
	*env.Deps.Vault = *vault.MustNew(newKey)
	st := testkit.JSON[contracts.MetaConnectStatus](t, env.Do(t, "POST", "/v1/connect/meta/check", owner, nil))
	for _, a := range st.Assets {
		if !a.TokenValid || a.Status != "active" {
			t.Fatalf("asset after rotation %+v", a)
		}
	}
	// idempotent
	res, err = env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: connect.ActionRewrapSecrets, Actor: audit.System("test")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range res.(map[string]any)["modules"].([]map[string]any) {
		if m["installed"] == false { // identity (two-step secrets, 2026-12-07) is not in this environment
			continue
		}
		if m["rewrapped"].(int) != 0 {
			t.Fatalf("second rewrap moved values: %+v", res)
		}
	}
	// an unreadable value (a key that is gone) fails the action so the operator keeps the old key
	*env.Deps.Vault = *vault.MustNew("k2027:" + "YW5vdGhlci1yb3RhdGlvbi1rZXktZm9yLXRlc3QtMDI=")
	if _, err := env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: connect.ActionRewrapSecrets, Actor: audit.System("test")}, nil); err == nil {
		t.Fatal("a rewrap that cannot open a value succeeded")
	}
	*env.Deps.Vault = *vault.MustNew(newKey)
}
