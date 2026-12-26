package commerce

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// --- webhook subscriptions (WebhookRegistrar) ------------------------------------------------------------------

// shopifyHookTopics are the shop-level subscriptions owletly registers through the API (the mandatory compliance
// topics can only be declared in the app configuration, shopify.app.toml, and stay there).
var shopifyHookTopics = []string{"ORDERS_CREATE", "ORDERS_UPDATED", "ORDERS_CANCELLED", "PRODUCTS_UPDATE", "PRODUCTS_DELETE",
	"INVENTORY_LEVELS_UPDATE", "APP_UNINSTALLED"}

// shopifyHooksPath identifies owletly's own subscriptions (their uri ends with it).
const shopifyHooksPath = "/hooks/connect/shopify"

// EnsureWebhooks implements WebhookRegistrar with webhookSubscriptions / webhookSubscriptionCreate /
// webhookSubscriptionDelete (GraphQL Admin API 2026-10, WebhookSubscriptionInput.uri): each topic of
// shopifyHookTopics delivers to the target; owletly's subscriptions with another uri (an old public origin) are
// deleted; subscriptions of other apps or URLs are never touched.
func (p *shopifyProvider) EnsureWebhooks(ctx context.Context, t WebhookTarget) (int, error) {
	target := strings.TrimSpace(t.HooksURL)
	if !strings.HasPrefix(target, "https://") {
		return 0, apperr.Unprocessable("callback_not_https", "Shopify delivers webhooks to an https URL only (connect setting callback_base_url)")
	}
	var list struct {
		WebhookSubscriptions struct {
			Nodes []struct {
				ID    string `json:"id"`
				Topic string `json:"topic"`
				URI   string `json:"uri"`
			} `json:"nodes"`
		} `json:"webhookSubscriptions"`
	}
	if err := p.gql(ctx, `query owletlyHooks { webhookSubscriptions(first: 100) { nodes { id topic uri } } }`, nil, &list); err != nil {
		return 0, err
	}
	changed := 0
	have := map[string]bool{}
	for _, n := range list.WebhookSubscriptions.Nodes {
		if !strings.HasSuffix(strings.TrimRight(n.URI, "/"), shopifyHooksPath) {
			continue // not owletly's
		}
		if n.URI == target {
			have[n.Topic] = true
			continue
		}
		var d struct {
			Del struct {
				UserErrors []shopifyUserError `json:"userErrors"`
			} `json:"webhookSubscriptionDelete"`
		}
		if err := p.gql(ctx, `mutation owletlyHookDelete($id: ID!) { webhookSubscriptionDelete(id: $id) { deletedWebhookSubscriptionId userErrors { field message } } }`,
			map[string]any{"id": n.ID}, &d); err != nil {
			return changed, err
		}
		if err := shopifyUserErrors(d.Del.UserErrors); err != nil {
			return changed, err
		}
		changed++
	}
	for _, topic := range shopifyHookTopics {
		if have[topic] {
			continue
		}
		var c struct {
			Create struct {
				UserErrors []shopifyUserError `json:"userErrors"`
			} `json:"webhookSubscriptionCreate"`
		}
		if err := p.gql(ctx, `mutation owletlyHookCreate($topic: WebhookSubscriptionTopic!, $sub: WebhookSubscriptionInput!) {
  webhookSubscriptionCreate(topic: $topic, webhookSubscription: $sub) { webhookSubscription { id topic uri } userErrors { field message } } }`,
			map[string]any{"topic": topic, "sub": map[string]any{"uri": target}}, &c); err != nil {
			return changed, err
		}
		if err := shopifyUserErrors(c.Create.UserErrors); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

// --- webhooks ---------------------------------------------------------------------------------------------------

type shopifyWebhooks struct{}

// DecodePrivacy implements PrivacyDecoder for the mandatory compliance webhooks (privacy-law-compliance docs):
// customers/redact {shop_id, shop_domain, customer {id, email, phone}, orders_to_redact}, customers/data_request
// {…, orders_requested, data_request {id}}, shop/redact {shop_id, shop_domain}. Only ids are kept (orders as GIDs,
// the customer as a GID); the email and phone in the payload are never returned.
func (shopifyWebhooks) DecodePrivacy(topic string, body []byte) (PrivacyRequest, error) {
	var b struct {
		Customer *struct {
			ID json.Number `json:"id"`
		} `json:"customer"`
		OrdersToRedact  []json.Number `json:"orders_to_redact"`
		OrdersRequested []json.Number `json:"orders_requested"`
		DataRequest     *struct {
			ID json.Number `json:"id"`
		} `json:"data_request"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&b); err != nil {
		return PrivacyRequest{}, apperr.BadRequest("invalid_body", "the Shopify compliance webhook body is not JSON")
	}
	out := PrivacyRequest{Topic: topic}
	if b.Customer != nil && b.Customer.ID != "" {
		out.CustomerExternalID = shopifyGID("Customer", b.Customer.ID.String())
	}
	if b.DataRequest != nil {
		out.RequestID = b.DataRequest.ID.String()
	}
	for _, id := range append(b.OrdersToRedact, b.OrdersRequested...) {
		if g := shopifyGID("Order", id.String()); g != "" {
			out.ExternalOrderIDs = append(out.ExternalOrderIDs, g)
		}
	}
	return out, nil
}

var shopifyTopics = map[string]string{
	"orders/create":           TopicOrderCreated,
	"orders/updated":          TopicOrderUpdated,
	"orders/paid":             TopicOrderUpdated,
	"orders/fulfilled":        TopicOrderUpdated,
	"orders/edited":           TopicOrderUpdated,
	"orders/cancelled":        TopicOrderCancelled,
	"products/create":         TopicListingUpdated,
	"products/update":         TopicListingUpdated,
	"products/delete":         TopicListingDeleted,
	"inventory_levels/update": TopicInventoryUpdated,
	"app/uninstalled":         TopicAppUninstalled,
	"customers/data_request":  TopicCustomerDataRequest,
	"customers/redact":        TopicCustomerRedact,
	"shop/redact":             TopicShopRedact,
}

// VerifyWebhook checks X-Shopify-Hmac-Sha256 (base64 HMAC-SHA256 of the raw body with the app client secret; the
// connect module passes every app secret that may have signed it) BEFORE parsing, then the trigger time against the
// retry horizon, and normalises the event. The account is the shop domain.
func (shopifyWebhooks) VerifyWebhook(req WebhookRequest) (WebhookEvent, error) {
	if !VerifyHMACBase64(req.Body, req.Header.Get("X-Shopify-Hmac-Sha256"), req.Secrets...) {
		return WebhookEvent{}, ErrInvalidSignature
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	occurred := now
	if ts := strings.TrimSpace(req.Header.Get("X-Shopify-Triggered-At")); ts != "" {
		at, err := time.Parse(time.RFC3339Nano, ts)
		if err != nil {
			return WebhookEvent{}, ErrInvalidSignature
		}
		if !WithinWindow(at, now, max(req.Tolerance, shopifyWebhookHorizon)) {
			return WebhookEvent{}, ErrSignatureExpired
		}
		occurred = at.UTC()
	}
	shop, err := shopifyShop(req.Header.Get("X-Shopify-Shop-Domain"))
	if err != nil {
		return WebhookEvent{}, ErrInvalidSignature
	}
	raw := strings.TrimSpace(req.Header.Get("X-Shopify-Topic"))
	topic, ok := shopifyTopics[raw]
	if !ok {
		topic = "unhandled." + truncate(raw, 60)
	}
	var b struct {
		ID              json.Number `json:"id"`
		AdminGraphqlAPI string      `json:"admin_graphql_api_id"`
		InventoryItemID json.Number `json:"inventory_item_id"`
		ShopDomain      string      `json:"shop_domain"`
		Customer        *struct {
			ID json.Number `json:"id"`
		} `json:"customer"`
	}
	dec := json.NewDecoder(bytes.NewReader(req.Body))
	dec.UseNumber()
	if err := dec.Decode(&b); err != nil {
		return WebhookEvent{}, apperr.BadRequest("invalid_body", "the Shopify webhook body is not JSON")
	}
	if b.ShopDomain != "" && !strings.EqualFold(b.ShopDomain, shop) { // compliance payloads name the shop too
		return WebhookEvent{}, ErrInvalidSignature
	}
	obj := ""
	switch topic {
	case TopicOrderCreated, TopicOrderUpdated, TopicOrderCancelled:
		obj = cmp.Or(b.AdminGraphqlAPI, shopifyGID("Order", b.ID.String()))
	case TopicListingUpdated, TopicListingDeleted:
		obj = cmp.Or(b.AdminGraphqlAPI, shopifyGID("Product", b.ID.String()))
	case TopicInventoryUpdated:
		obj = shopifyGID("InventoryItem", b.InventoryItemID.String())
	case TopicCustomerRedact, TopicCustomerDataRequest:
		if b.Customer != nil {
			obj = shopifyGID("Customer", b.Customer.ID.String())
		}
	}
	id := strings.TrimSpace(req.Header.Get("X-Shopify-Webhook-Id"))
	if id == "" {
		id = strings.TrimSpace(req.Header.Get("X-Shopify-Event-Id"))
	}
	if id == "" {
		sum := sha256.Sum256(req.Body)
		id = "sha256:" + hex.EncodeToString(sum[:16])
	}
	return WebhookEvent{ID: truncate(id, 200), Platform: PlatformShopify, Topic: topic, AccountID: shop, ObjectID: obj,
		OccurredAt: occurred, Verified: true}, nil
}
