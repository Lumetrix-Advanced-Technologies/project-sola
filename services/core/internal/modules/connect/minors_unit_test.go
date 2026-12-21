package connect

import (
	"strings"
	"testing"
)

// BUG-0698 (2026-12-05): the Shopify shop field accepts the forms an owner actually has at hand — the store name, its
// myshopify.com address (with a scheme or an admin path) and the admin link — and only ever yields
// <name>.myshopify.com.
func TestShopifyShopForms(t *testing.T) {
	for in, want := range map[string]string{
		"my-store":                                         "my-store.myshopify.com",
		"  My-Store ":                                      "my-store.myshopify.com",
		"my-store.myshopify.com":                           "my-store.myshopify.com",
		"https://my-store.myshopify.com":                   "my-store.myshopify.com",
		"https://my-store.myshopify.com/":                  "my-store.myshopify.com",
		"http://My-Store.myshopify.com/admin/products?x=1": "my-store.myshopify.com",
		"my-store.myshopify.com.":                          "my-store.myshopify.com",
		"admin.shopify.com/store/my-store":                 "my-store.myshopify.com",
		"https://admin.shopify.com/store/my-store":         "my-store.myshopify.com",
		"https://admin.shopify.com/store/my-store/orders":  "my-store.myshopify.com",
		"https://admin.shopify.com/store/My-Store?tab=1":   "my-store.myshopify.com",
		"dhaka-threads":                                    "dhaka-threads.myshopify.com",
	} {
		got, ok := shopifyShop(in)
		if !ok || got != want {
			t.Errorf("shopifyShop(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{
		"", "shop.example.com", "https://shop.example.com/admin", "admin.shopify.com", "admin.shopify.com/store",
		"https://admin.shopify.com/settings/my-store", "my store", "my_store", "evil.com/x.myshopify.com",
		"my-store.myshopify.com.evil.com", "my-store.myshopify.com:8443", "a", "-store", "user@my-store.myshopify.com",
		"https://admin.shopify.com/store/evil.com", "javascript:alert(1)",
	} {
		if got, ok := shopifyShop(in); ok {
			t.Errorf("shopifyShop(%q) accepted %q", in, got)
		}
	}
	// the field message is a sentence naming every accepted form, not an example
	for _, part := range []string{"store name", "my-store.myshopify.com", "admin.shopify.com/store/my-store", "custom domain"} {
		if !strings.Contains(shopifyShopHelp, part) {
			t.Errorf("shopifyShopHelp lacks %q", part)
		}
	}
}
