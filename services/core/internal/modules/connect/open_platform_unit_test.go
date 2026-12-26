package connect

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func TestWebhookSignatureRoundTrip(t *testing.T) {
	body := []byte(`{"id":"e1","type":"sales.order.created"}`)
	now := time.Unix(1_800_000_000, 0)
	h := SignWebhook(now, body, "whsec_current", "whsec_previous")
	if !strings.HasPrefix(h, "t=1800000000,v1=") || strings.Count(h, "v1=") != 2 {
		t.Fatalf("header %q", h)
	}
	for _, sec := range []string{"whsec_current", "whsec_previous"} {
		if err := VerifyWebhookSignature(sec, h, body, 5*time.Minute, now.Add(time.Minute)); err != nil {
			t.Fatalf("verify with %s: %v", sec, err)
		}
	}
	bad := []struct {
		name, secret, header string
		body                 []byte
		at                   time.Time
	}{
		{"wrong secret", "whsec_other", h, body, now},
		{"tampered body", "whsec_current", h, []byte(`{"id":"e2"}`), now},
		{"stale", "whsec_current", h, body, now.Add(10 * time.Minute)},
		{"future", "whsec_current", h, body, now.Add(-10 * time.Minute)},
		{"no v1", "whsec_current", "t=1800000000", body, now},
		{"garbage", "whsec_current", "nonsense", body, now},
	}
	for _, c := range bad {
		if err := VerifyWebhookSignature(c.secret, c.header, c.body, 5*time.Minute, c.at); err == nil {
			t.Fatalf("%s: verified", c.name)
		}
	}
	// the documented recipe: hex HMAC-SHA256 over "<t>.<body>"
	if !regexp.MustCompile(`^t=\d+,v1=[0-9a-f]{64}$`).MatchString(SignWebhook(now, body, "k")) {
		t.Fatal("signature format")
	}
}

func TestWebhookBackoff(t *testing.T) {
	id := uuid.MustParse("00000000-0000-0000-0000-000000000000")
	base, maxD := 30*time.Second, 6*time.Hour
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute}
	for i, w := range want {
		if got := webhookBackoff(i+1, base, maxD, id); got != w {
			t.Fatalf("attempt %d: %v want %v", i+1, got, w)
		}
	}
	if got := webhookBackoff(30, base, maxD, id); got != maxD {
		t.Fatalf("cap: %v", got)
	}
	jit := uuid.MustParse("00000000-0000-0000-0000-00000000000a") // last byte 10 → +10 %
	if got := webhookBackoff(1, base, maxD, jit); got != 33*time.Second {
		t.Fatalf("jitter: %v", got)
	}
}

func TestWebhookProjectionMinimisesPII(t *testing.T) {
	data, _ := json.Marshal(map[string]any{
		"order_id": "o1", "number": "ORD-1", "status": "dispatched", "total_minor": 125000, "currency": "BDT",
		"phone_hmac": "abc", "customer": map[string]any{"name": "Rina", "phone": "+8801712345678"}, "shipping_district": "Dhaka",
		"reason": "customer said ...", "snapshot": map[string]any{"customer": "x"}, "courier": "pathao", "tracking_id": "T1",
		"lines": []any{map[string]any{"product_id": "p1", "sku": "S", "qty": "2", "name": "Rina's gift", "unit_cost_minor": 10}},
	})
	out, skip, ok := projectWebhookPayload("sales.order.dispatched", data)
	if !ok || skip {
		t.Fatal("not projected")
	}
	for _, k := range []string{"phone_hmac", "customer", "shipping_district", "reason", "snapshot"} {
		if _, has := out[k]; has {
			t.Fatalf("%s delivered", k)
		}
	}
	if out["order_id"] != "o1" || out["courier"] != "pathao" || out["total_minor"].(float64) != 125000 {
		t.Fatalf("projection %v", out)
	}
	line := out["lines"].([]any)[0].(map[string]any)
	if _, has := line["name"]; has || line["sku"] != "S" {
		t.Fatalf("line %v", line)
	}
	if _, has := line["unit_cost_minor"]; has {
		t.Fatal("cost delivered")
	}
	sb, _ := json.Marshal(map[string]any{"conversation_id": "c1", "sandbox": true})
	if _, skip, _ := projectWebhookPayload("closer.conversation.started", sb); !skip {
		t.Fatal("sandbox conversation delivered")
	}
	if _, _, ok := projectWebhookPayload("identity.api_key.created", []byte(`{}`)); ok {
		t.Fatal("an event outside the catalog was projected")
	}
}

// Every subscribable type is a real, documented event: listed in kb/architecture/event-catalog.md.
func TestWebhookCatalogMatchesTheEventCatalog(t *testing.T) {
	kb, err := os.ReadFile("../../../../../kb/architecture/event-catalog.md")
	if err != nil {
		t.Skip("kb not available: ", err)
	}
	doc := string(kb)
	seen := map[string]bool{}
	for _, s := range webhookCatalog {
		if seen[s.Type] {
			t.Fatalf("%s listed twice", s.Type)
		}
		seen[s.Type] = true
		if !events.ValidType(s.Type) || s.Description == "" || len(s.Fields) == 0 {
			t.Fatalf("bad spec %+v", s)
		}
		parts := strings.Split(s.Type, ".")
		short := "." + parts[len(parts)-1] + "`"
		if !strings.Contains(doc, "`"+s.Type+"`") && !strings.Contains(doc, short) {
			t.Fatalf("%s is not in the event catalog", s.Type)
		}
		for _, f := range s.Fields {
			if strings.Contains(f, "phone") || strings.Contains(f, "address") || f == "name" || f == "email" || f == "customer" {
				t.Fatalf("%s delivers PII field %s", s.Type, f)
			}
		}
	}
}

func TestMCPToolDefinitions(t *testing.T) {
	names := map[string]bool{}
	nameRe := regexp.MustCompile(`^[a-z][a-z0-9_]{2,63}$`)
	writes := 0
	for _, tool := range mcpTools {
		if !nameRe.MatchString(tool.Name) || names[tool.Name] || len(tool.Description) < 80 || tool.schema == nil || tool.run == nil {
			t.Fatalf("tool %s", tool.Name)
		}
		names[tool.Name] = true
		if tool.Write {
			writes++
			props := tool.Input["properties"].(map[string]any)
			if _, ok := props["idempotency_key"]; !ok && tool.Name != "set_listing_paused" {
				t.Fatalf("write tool %s takes no idempotency_key", tool.Name)
			}
		}
	}
	if writes != 5 || len(mcpTools) != 14 {
		t.Fatalf("%d tools, %d write", len(mcpTools), writes)
	}
	op := &openPlatform{}
	if len(op.toolList(false)) != 9 || len(op.toolList(true)) != 14 {
		t.Fatal("tools/list does not follow the scopes")
	}
	if err := toolByName["adjust_stock"].schema.Validate(map[string]any{"product_id": uuid.NewString(), "reason": "x"}); err == nil {
		t.Fatal("a 1-character reason passed")
	}
	if maskPhone("+8801712345678") != "+8801••••••678" || maskPhone("123") != "•••" {
		t.Fatalf("mask %q", maskPhone("+8801712345678"))
	}
}

func TestListingDraftLimitsAndRendering(t *testing.T) {
	d := ListingDraft{Platform: commerce.PlatformGoogleMerchant, Title: strings.Repeat("a", 151), Bullets: []string{"x"}}
	if err := validateDraft(d); err == nil {
		t.Fatal("151-character Google title accepted")
	}
	d.Title = "Cotton Panjabi"
	d.Bullets = []string{"1", "2", "3", "4", "5", "6", "7"}
	if err := validateDraft(d); err == nil {
		t.Fatal("7 bullets accepted on Google")
	}
	d.Bullets = []string{"Material: Cotton"}
	d.Description = "Soft & breathable"
	must.NoErr(t, validateDraft(d))
	if got := renderDescription(commerce.PlatformGoogleMerchant, d.Description, d.Bullets); got != "Soft & breathable\n\n• Material: Cotton" {
		t.Fatalf("plain render %q", got)
	}
	if got := renderDescription(commerce.PlatformShopify, "Line one\nLine <two>", d.Bullets); got != "<p>Line one</p><p>Line &lt;two&gt;</p><ul><li>Material: Cotton</li></ul>" {
		t.Fatalf("html render %q", got)
	}
	in := commerce.ListingInput{Title: "raw", Description: "raw", Attributes: map[string]string{"brand": "Aarong"}}
	out := applyDraft(commerce.PlatformDaraz, in, ListingDraft{Title: "AI title", Description: "AI copy", Bullets: []string{"b1"}})
	if out.Title != "AI title" || out.Description != "<p>AI copy</p>" || out.Attributes["short_description"] != "<ul><li>b1</li></ul>" ||
		out.Attributes["brand"] != "Aarong" || in.Attributes["short_description"] != "" {
		t.Fatalf("daraz apply %+v (input mutated: %v)", out, in.Attributes)
	}
	in.Attributes["short_description"] = "owner's own"
	if out := applyDraft(commerce.PlatformDaraz, in, ListingDraft{Title: "t", Bullets: []string{"b"}}); out.Attributes["short_description"] != "owner's own" {
		t.Fatal("the owner's short_description was overwritten")
	}
}

func TestOpenPlatformManifest(t *testing.T) {
	man := (&Module{}).Manifest()
	has := func(keys []string, k string) bool {
		for _, x := range keys {
			if x == k {
				return true
			}
		}
		return false
	}
	var flags, actions, perms []string
	for _, f := range man.Flags {
		flags = append(flags, f.Key)
	}
	for _, a := range man.Actions {
		actions = append(actions, a.Key)
	}
	for _, p := range man.Permissions {
		perms = append(perms, p.Key)
	}
	for _, k := range []string{FlagOpenWebhooks, FlagOpenMCP, FlagListingAI} {
		if !has(flags, k) {
			t.Fatalf("flag %s missing", k)
		}
	}
	for _, k := range []string{ActionReplayDelivery, ActionDisableEndpoint} {
		if !has(actions, k) {
			t.Fatalf("action %s missing", k)
		}
	}
	if !has(perms, PermWebhookRead) || !has(perms, PermWebhookManage) || !has(man.Publishes, EventWebhookEndpointDisabled) {
		t.Fatal("permissions / events missing")
	}
	props := man.Settings.Schema["properties"].(map[string]any)
	op := props["open_platform"].(map[string]any)["properties"].(map[string]any)
	for _, k := range []string{"webhook_max_attempts", "webhook_backoff_base_seconds", "webhook_disable_after_failures", "mcp_rate_per_minute"} {
		if _, ok := op[k]; !ok {
			t.Fatalf("setting %s missing", k)
		}
	}
	if man.Settings.Defaults["open_platform"] == nil || props["listing_ai"] == nil {
		t.Fatal("defaults missing")
	}
}
