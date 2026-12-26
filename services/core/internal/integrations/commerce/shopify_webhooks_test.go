package commerce

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func TestShopifyRevokeUninstalls(t *testing.T) {
	g := newShopifyGQL(t)
	g.on("owletlyUninstall", func(shopifyCall) string {
		return `{"data":{"appUninstall":{"app":{"id":"gid://shopify/App/1"},"userErrors":[]}}}`
	})
	p := shopifyTestProvider(t, g, clock.NewFixed(epoch))
	if err := p.Revoke(context.Background()); err != nil || g.count("owletlyUninstall") != 1 {
		t.Fatalf("revoke %v", err)
	}
}

func shopifyHookReq(t *testing.T, body []byte, topic, secret string, at time.Time) WebhookRequest {
	t.Helper()
	h := http.Header{}
	h.Set("X-Shopify-Topic", topic)
	h.Set("X-Shopify-Hmac-Sha256", SignHMACBase64(secret, body))
	h.Set("X-Shopify-Shop-Domain", shopifyTestShop)
	h.Set("X-Shopify-Webhook-Id", "b54557e4-bdd9-4b37-8a5f-bf7d70bcd043")
	h.Set("X-Shopify-Event-Id", "98880550-7158-44d4-b7cd-2c97c8a091b5")
	h.Set("X-Shopify-API-Version", "2026-10")
	h.Set("X-Shopify-Triggered-At", at.Format(time.RFC3339Nano))
	return WebhookRequest{Body: body, Header: h, Secrets: []string{"", secret}, Now: epoch, Tolerance: 5 * time.Minute}
}

func TestShopifyWebhooksSignatureWindowAndTopics(t *testing.T) {
	v := shopifyWebhooks{}
	body := shopifyFixture(t, "webhook_orders_create.json")
	ev, err := v.VerifyWebhook(shopifyHookReq(t, body, "orders/create", "shpss_app_secret", epoch.Add(-time.Minute)))
	if err != nil || ev.Topic != TopicOrderCreated || ev.AccountID != shopifyTestShop || ev.ObjectID != "gid://shopify/Order/820982911946154508" ||
		ev.ID != "b54557e4-bdd9-4b37-8a5f-bf7d70bcd043" || ev.Platform != PlatformShopify || !ev.Verified {
		t.Fatalf("event %+v %v", ev, err)
	}
	// rotation: any of the secrets connect passes may have signed it
	req := shopifyHookReq(t, body, "orders/create", "shpss_new_secret", epoch)
	req.Secrets = []string{"shpss_old_secret", "shpss_new_secret"}
	_, err = v.VerifyWebhook(req)
	must.NoErr(t, err, "rotated secret")
	// wrong secret, tampered body, missing signature
	req = shopifyHookReq(t, body, "orders/create", "shpss_attacker", epoch)
	req.Secrets = []string{"shpss_app_secret"}
	if _, err := v.VerifyWebhook(req); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("wrong secret: %v", err)
	}
	req = shopifyHookReq(t, body, "orders/create", "shpss_app_secret", epoch)
	req.Body = append([]byte(nil), body...)
	req.Body[10] ^= 1
	if _, err := v.VerifyWebhook(req); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered: %v", err)
	}
	req = shopifyHookReq(t, body, "orders/create", "shpss_app_secret", epoch)
	req.Header.Del("X-Shopify-Hmac-Sha256")
	if _, err := v.VerifyWebhook(req); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("unsigned: %v", err)
	}
	// Shopify retries for 4 hours with the original trigger time: accepted; beyond the horizon: replay
	_, err = v.VerifyWebhook(shopifyHookReq(t, body, "orders/create", "s", epoch.Add(-4*time.Hour)))
	must.NoErr(t, err, "retry within horizon")
	if _, err := v.VerifyWebhook(shopifyHookReq(t, body, "orders/create", "s", epoch.Add(-5*time.Hour))); !errors.Is(err, ErrSignatureExpired) {
		t.Fatalf("stale: %v", err)
	}
	// a valid signature for another shop's payload does not route to this shop
	req = shopifyHookReq(t, shopifyFixture(t, "webhook_shop_redact.json"), "shop/redact", "s", epoch)
	req.Header.Set("X-Shopify-Shop-Domain", "other.myshopify.com")
	if _, err := v.VerifyWebhook(req); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("shop mismatch: %v", err)
	}

	for _, tc := range []struct{ file, topic, want, obj string }{
		{"webhook_customers_redact.json", "customers/redact", TopicCustomerRedact, "gid://shopify/Customer/191167"},
		{"webhook_customers_data_request.json", "customers/data_request", TopicCustomerDataRequest, "gid://shopify/Customer/191167"},
		{"webhook_shop_redact.json", "shop/redact", TopicShopRedact, ""},
		{"webhook_inventory_levels_update.json", "inventory_levels/update", TopicInventoryUpdated, "gid://shopify/InventoryItem/271878346596884015"},
		{"webhook_orders_create.json", "orders/cancelled", TopicOrderCancelled, "gid://shopify/Order/820982911946154508"},
		{"webhook_shop_redact.json", "app/uninstalled", TopicAppUninstalled, ""},
		{"webhook_orders_create.json", "carts/create", "unhandled.carts/create", ""},
	} {
		ev, err := v.VerifyWebhook(shopifyHookReq(t, shopifyFixture(t, tc.file), tc.topic, "s", epoch))
		if err != nil || ev.Topic != tc.want || ev.ObjectID != tc.obj {
			t.Errorf("%s: %+v %v", tc.topic, ev, err)
		}
	}
	// the documented base64 signature shape: 44 characters
	if s := SignHMACBase64("s", body); len(s) != 44 || base64.StdEncoding.EncodeToString(make([]byte, 32)) == s {
		t.Fatalf("signature %q", s)
	}
}

// The mandatory compliance payloads decode to ids only (orders as GIDs, matching ExternalOrder.ExternalID); the
// customer's email and phone in the payload never leave the adapter.
func TestShopifyPrivacyDecoder(t *testing.T) {
	var d PrivacyDecoder = shopifyWebhooks{}
	r, err := d.DecodePrivacy(TopicCustomerRedact, shopifyFixture(t, "webhook_customers_redact.json"))
	if err != nil || r.Topic != TopicCustomerRedact || r.CustomerExternalID != "gid://shopify/Customer/191167" || len(r.ExternalOrderIDs) != 3 ||
		r.ExternalOrderIDs[0] != "gid://shopify/Order/299938" {
		t.Fatalf("customers/redact %+v %v", r, err)
	}
	if b, _ := json.Marshal(r); strings.Contains(string(b), "@") || strings.Contains(string(b), "555-625-1199") {
		t.Fatalf("contact details leaked: %s", b)
	}
	r, err = d.DecodePrivacy(TopicCustomerDataRequest, shopifyFixture(t, "webhook_customers_data_request.json"))
	if err != nil || r.RequestID != "9999" || len(r.ExternalOrderIDs) != 3 || r.ExternalOrderIDs[2] != "gid://shopify/Order/220458" {
		t.Fatalf("customers/data_request %+v %v", r, err)
	}
	r, err = d.DecodePrivacy(TopicShopRedact, shopifyFixture(t, "webhook_shop_redact.json"))
	if err != nil || r.CustomerExternalID != "" || len(r.ExternalOrderIDs) != 0 {
		t.Fatalf("shop/redact %+v %v", r, err)
	}
	if _, err := d.DecodePrivacy(TopicShopRedact, []byte("not json")); !apperr.HasCode(err, "invalid_body") {
		t.Fatalf("garbage: %v", err)
	}
}

// EnsureWebhooks registers the shop-level subscriptions on the target (webhookSubscriptionCreate with uri,
// GraphQL Admin API 2026-10), deletes owletly's subscriptions on another origin and leaves other apps' alone.
func TestShopifyEnsureWebhooks(t *testing.T) {
	g := newShopifyGQL(t)
	g.on("owletlyHooks", func(shopifyCall) string {
		return `{"data":{"webhookSubscriptions":{"nodes":[
			{"id":"gid://shopify/WebhookSubscription/1","topic":"ORDERS_CREATE","uri":"https://app.owletly.com/hooks/connect/shopify"},
			{"id":"gid://shopify/WebhookSubscription/2","topic":"ORDERS_UPDATED","uri":"https://old.owletly.com/hooks/connect/shopify"},
			{"id":"gid://shopify/WebhookSubscription/3","topic":"ORDERS_UPDATED","uri":"https://hooks.example.org/shopify"}]}},
			"extensions":{"cost":{"requestedQueryCost":12,"actualQueryCost":5,"throttleStatus":{"maximumAvailable":2000,"currentlyAvailable":1995,"restoreRate":100}}}}`
	})
	var deleted []string
	g.on("owletlyHookDelete", func(c shopifyCall) string {
		deleted = append(deleted, c.Vars["id"].(string))
		return `{"data":{"webhookSubscriptionDelete":{"deletedWebhookSubscriptionId":"` + c.Vars["id"].(string) + `","userErrors":[]}}}`
	})
	created := map[string]string{}
	g.on("owletlyHookCreate", func(c shopifyCall) string {
		sub := c.Vars["sub"].(map[string]any)
		created[c.Vars["topic"].(string)] = sub["uri"].(string)
		return `{"data":{"webhookSubscriptionCreate":{"webhookSubscription":{"id":"gid://shopify/WebhookSubscription/9","topic":"` +
			c.Vars["topic"].(string) + `","uri":"` + sub["uri"].(string) + `"},"userErrors":[]}}}`
	})
	p := shopifyTestProvider(t, g, clock.NewFixed(epoch))
	var reg WebhookRegistrar = p
	n, err := reg.EnsureWebhooks(context.Background(), WebhookTarget{HooksURL: "https://app.owletly.com/hooks/connect/shopify"})
	if err != nil || n != 1+len(shopifyHookTopics)-1 {
		t.Fatalf("ensure %d %v", n, err)
	}
	if len(deleted) != 1 || deleted[0] != "gid://shopify/WebhookSubscription/2" {
		t.Fatalf("deleted %v (only owletly's stale subscription)", deleted)
	}
	if _, again := created["ORDERS_CREATE"]; again || len(created) != len(shopifyHookTopics)-1 || created["APP_UNINSTALLED"] != "https://app.owletly.com/hooks/connect/shopify" {
		t.Fatalf("created %v", created)
	}
	if _, err := reg.EnsureWebhooks(context.Background(), WebhookTarget{HooksURL: "http://localhost:5173/hooks/connect/shopify"}); !apperr.HasCode(err, "callback_not_https") {
		t.Fatalf("http target: %v", err)
	}
	g.on("owletlyHookCreate", func(shopifyCall) string {
		return `{"data":{"webhookSubscriptionCreate":{"webhookSubscription":null,"userErrors":[{"field":["webhookSubscription","callbackUrl"],"message":"Address for this topic has already been taken"}]}}}`
	})
	if _, err := reg.EnsureWebhooks(context.Background(), WebhookTarget{HooksURL: "https://new.owletly.com/hooks/connect/shopify"}); err == nil {
		t.Fatal("user errors must surface")
	}
	// the profile declares read_locations (setting stock needs a location id)
	if prof, _ := ProfileOf(PlatformShopify); !prof.Capabilities.Has(CapInventoryWrite) || !containsString(prof.Scopes, "read_locations") {
		t.Fatalf("shopify scopes %v", prof.Scopes)
	}
}
