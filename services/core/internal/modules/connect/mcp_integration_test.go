package connect_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// --- MCP --------------------------------------------------------------------------------------------------------------------------

type mcpClient struct {
	t       *testing.T
	url     string
	key     string
	version string // "" before initialize (legacy)
	modern  bool
	n       int
	origin  string
}

type rpcErr struct {
	Code    int            `json:"code"`
	Message string         `json:"message"`
	Data    map[string]any `json:"data"`
}

type rpcAnswer struct {
	status int
	header http.Header
	Result map[string]any `json:"result"`
	Error  *rpcErr        `json:"error"`
}

// rpc sends one JSON-RPC message the way an MCP client does over Streamable HTTP.
func (c *mcpClient) rpc(method string, params map[string]any, notification bool) rpcAnswer {
	c.t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	msg := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	if !notification {
		c.n++
		msg["id"] = c.n
	}
	hdr := http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json, text/event-stream"}}
	if c.key != "" {
		hdr.Set("Authorization", "Bearer "+c.key)
	}
	if c.origin != "" {
		hdr.Set("Origin", c.origin)
	}
	if c.modern {
		params["_meta"] = map[string]any{"io.modelcontextprotocol/protocolVersion": connect.MCPProtocolVersion,
			"io.modelcontextprotocol/clientCapabilities": map[string]any{}, "io.modelcontextprotocol/clientInfo": map[string]any{"name": "owletly-test", "version": "1"}}
		hdr.Set("MCP-Protocol-Version", connect.MCPProtocolVersion)
		hdr.Set("Mcp-Method", method)
		if name, ok := params["name"].(string); ok {
			hdr.Set("Mcp-Name", name)
		}
	} else if c.version != "" {
		hdr.Set("MCP-Protocol-Version", c.version)
	}
	b, _ := json.Marshal(msg)
	return c.raw(http.MethodPost, b, hdr)
}

func (c *mcpClient) raw(method string, body []byte, hdr http.Header) rpcAnswer {
	c.t.Helper()
	req, _ := http.NewRequest(method, c.url, bytes.NewReader(body))
	req.Header = hdr
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	out := rpcAnswer{status: resp.StatusCode, header: resp.Header}
	rb, _ := io.ReadAll(resp.Body)
	if len(rb) > 0 {
		if err := json.Unmarshal(rb, &out); err != nil {
			c.t.Fatalf("not JSON (%d): %s", resp.StatusCode, rb)
		}
	}
	return out
}

func (c *mcpClient) tool(name string, args map[string]any) (map[string]any, bool, rpcAnswer) {
	c.t.Helper()
	a := c.rpc("tools/call", map[string]any{"name": name, "arguments": args}, false)
	if a.Error != nil {
		return nil, false, a
	}
	isErr, _ := a.Result["isError"].(bool)
	sc, _ := a.Result["structuredContent"].(map[string]any)
	if isErr {
		content := a.Result["content"].([]any)[0].(map[string]any)["text"].(string)
		return map[string]any{"text": content}, true, a
	}
	return sc, false, a
}

func toolNames(res map[string]any) []string {
	var out []string
	for _, t := range res["tools"].([]any) {
		out = append(out, t.(map[string]any)["name"].(string))
	}
	return out
}

func TestMCPServer(t *testing.T) {
	w := newWorld(t)
	srv := httptest.NewServer(w.env.Handler)
	defer srv.Close()
	readKey := w.apiKey("assistant-read", []string{"admin"}, []string{"mcp:read"})
	writeKey := w.apiKey("assistant", []string{"admin"}, []string{"mcp:write"})
	restKey := w.apiKey("rest", []string{"owner"}, []string{"read", "write"})
	pid := w.product("MCP-1", 120000, 10)
	conn := w.connectPlatform("shopify")
	w.settle()
	modern := func(key string) *mcpClient { return &mcpClient{t: t, url: srv.URL + "/mcp", key: key, modern: true} }

	// transport and auth errors
	anon := modern("")
	if a := anon.rpc("tools/list", nil, false); a.status != 401 || !strings.Contains(a.header.Get("WWW-Authenticate"), "Bearer") || a.Error == nil {
		t.Fatalf("anonymous: %d %+v", a.status, a.Error)
	}
	if a := modern(restKey).rpc("tools/list", nil, false); a.status != 403 || !strings.Contains(a.header.Get("WWW-Authenticate"), "insufficient_scope") {
		t.Fatalf("REST-only key: %d", a.status)
	}
	if a := (&mcpClient{t: t, url: srv.URL + "/mcp", key: readKey}).raw(http.MethodGet, nil, http.Header{"Authorization": {"Bearer " + readKey}}); a.status != 405 {
		t.Fatalf("GET: %d", a.status)
	}
	bad := modern(readKey)
	bad.origin = "https://evil.example"
	if a := bad.rpc("tools/list", nil, false); a.status != 403 {
		t.Fatalf("foreign origin: %d", a.status)
	}
	if a := modern(readKey).raw(http.MethodPost, []byte(`[{"jsonrpc":"2.0","id":1,"method":"tools/list"}]`), http.Header{"Authorization": {"Bearer " + readKey}}); a.status != 400 || a.Error.Code != -32600 {
		t.Fatalf("batch: %d %+v", a.status, a.Error)
	}

	// modern era: discover, list (scoped), header validation, versions
	rc := modern(readKey)
	d := rc.rpc("server/discover", nil, false)
	if d.status != 200 || d.Result["resultType"] != "complete" || !strings.Contains(fmt.Sprint(d.Result["supportedVersions"]), connect.MCPProtocolVersion) {
		t.Fatalf("discover %+v", d)
	}
	if got := toolNames(rc.rpc("tools/list", nil, false).Result); len(got) != 9 || strings.Contains(strings.Join(got, ","), "adjust_stock") {
		t.Fatalf("read tools %v", got)
	}
	if got := toolNames(modern(writeKey).rpc("tools/list", nil, false).Result); len(got) != 14 {
		t.Fatalf("write tools %v", got)
	}
	mm := modern(readKey)
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 9, "method": "tools/list", "params": map[string]any{"_meta": map[string]any{
		"io.modelcontextprotocol/protocolVersion": connect.MCPProtocolVersion, "io.modelcontextprotocol/clientCapabilities": map[string]any{}}}})
	if a := mm.raw(http.MethodPost, body, http.Header{"Authorization": {"Bearer " + readKey}, "Mcp-Method": {"tools/list"}, "MCP-Protocol-Version": {"2025-06-18"}}); a.status != 400 || a.Error.Code != -32020 {
		t.Fatalf("header mismatch: %d %+v", a.status, a.Error)
	}
	body, _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 9, "method": "tools/list", "params": map[string]any{"_meta": map[string]any{
		"io.modelcontextprotocol/protocolVersion": "2099-01-01", "io.modelcontextprotocol/clientCapabilities": map[string]any{}}}})
	if a := mm.raw(http.MethodPost, body, http.Header{"Authorization": {"Bearer " + readKey}, "Mcp-Method": {"tools/list"}, "MCP-Protocol-Version": {"2099-01-01"}}); a.status != 400 || a.Error.Code != -32022 || a.Error.Data["supported"] == nil {
		t.Fatalf("unsupported version: %d %+v", a.status, a.Error)
	}
	if a := rc.rpc("ping", nil, false); a.status != 404 || a.Error.Code != -32601 {
		t.Fatalf("modern ping: %d %+v", a.status, a.Error)
	}
	if a := rc.rpc("tools/call", map[string]any{"name": "drop_database", "arguments": map[string]any{}}, false); a.status != 400 || a.Error.Code != -32602 {
		t.Fatalf("unknown tool %d %+v", a.status, a.Error)
	}

	// legacy era: initialize handshake, initialized notification, ping, tools/list
	lg := &mcpClient{t: t, url: srv.URL + "/mcp", key: readKey}
	init := lg.rpc("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "claude-desktop", "version": "1"}}, false)
	if init.Result["protocolVersion"] != "2025-06-18" || init.Result["serverInfo"] == nil || init.header.Get("Mcp-Session-Id") != "" {
		t.Fatalf("initialize %+v", init)
	}
	lg.version = "2025-06-18"
	if a := lg.rpc("notifications/initialized", nil, true); a.status != 202 {
		t.Fatalf("initialized: %d", a.status)
	}
	if a := lg.rpc("ping", nil, false); a.status != 200 || a.Error != nil {
		t.Fatalf("legacy ping %+v", a)
	}
	if got := toolNames(lg.rpc("tools/list", nil, false).Result); len(got) != 9 {
		t.Fatalf("legacy tools %v", got)
	}
	if a := (&mcpClient{t: t, url: srv.URL + "/mcp", key: readKey}).rpc("initialize", map[string]any{"protocolVersion": "1999-01-01"}, false); a.Result["protocolVersion"] != connect.MCPLegacyProtocolVersion {
		t.Fatalf("version negotiation %+v", a.Result)
	}

	// read tools
	out, isErr, a := rc.tool("search_products", map[string]any{"query": "MCP-1"})
	if isErr || a.status != 200 {
		t.Fatalf("search %v", out)
	}
	prods := out["products"].([]any)
	if len(prods) == 0 || prods[0].(map[string]any)["available"] != "10" || prods[0].(map[string]any)["price_minor"].(float64) != 120000 {
		t.Fatalf("search products %v", prods)
	}
	// the workspace's business days, named (BUG-1025: the description said Asia/Dhaka days whatever the workspace)
	if out, isErr, _ = rc.tool("sales_summary", map[string]any{"period": "last_7_days"}); isErr || out["orders"] == nil || out["timezone"] == nil || out["timezone"] == "" {
		t.Fatalf("summary %v", out)
	}
	if out, isErr, _ = rc.tool("sales_summary", map[string]any{"period": "custom", "from": "2026-01-01", "to": "2026-12-31"}); isErr || out["truncated"] != false {
		t.Fatalf("custom summary %v", out)
	}
	if out, isErr, _ = rc.tool("list_connections", nil); isErr || len(out["connections"].([]any)) != 1 {
		t.Fatalf("connections %v", out)
	}
	if out, isErr, _ = rc.tool("payout_summary", nil); isErr {
		t.Fatalf("payouts %v", out)
	}
	if out, isErr, _ = rc.tool("list_low_stock", nil); isErr {
		t.Fatalf("low stock %v", out)
	}
	if out, isErr, _ = rc.tool("sales_summary", map[string]any{"period": "yesterday"}); !isErr {
		t.Fatalf("invalid argument accepted %v", out)
	}
	if out, isErr, _ = rc.tool("list_conversations_awaiting_reply", nil); !isErr || !strings.Contains(out["text"].(string), "404") {
		t.Fatalf("closer is not installed here: %v", out)
	}

	// a product with variants: search lists them with their own stock; orders and adjustments use the variant
	tpl := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](t, w.call("POST", "/v1/stock/products", map[string]any{"sku": "MCP-TPL", "name": "Variant Tee", "list_price_minor": 50000, "cost_minor": 20000}, 201))
	vr := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](t, w.call("POST", "/v1/stock/products/"+tpl.ID.String()+"/variants", map[string]any{"sku": "MCP-TPL-M", "attributes": map[string]string{"size": "M"}}, 201))
	whs := testkit.JSON[struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}](t, w.call("GET", "/v1/stock/warehouses", nil, 200))
	w.call("POST", "/v1/stock/moves", map[string]any{"kind": "receipt", "ref": "RCPT-TPL", "lines": []map[string]any{{"product_id": vr.ID,
		"qty": 3, "warehouse_id": whs.Data[0].ID, "unit_cost_minor": 20000}}}, 201)
	out, isErr, _ = rc.tool("search_products", map[string]any{"query": "Variant Tee"})
	if isErr || len(out["products"].([]any)) == 0 {
		t.Fatalf("variant search %v", out)
	}
	vars, _ := out["products"].([]any)[0].(map[string]any)["variants"].([]any)
	if len(vars) != 1 || vars[0].(map[string]any)["variant_id"] != vr.ID.String() || vars[0].(map[string]any)["available"] != "3" {
		t.Fatalf("variants %v", out["products"])
	}

	// a write tool with a read key: refused before anything happens
	if _, _, a := rc.tool("adjust_stock", map[string]any{"product_id": pid.String(), "delta": "-1", "reason": "broken"}); a.status != 403 || a.Error == nil || a.Error.Data["required_scope"] != "mcp:write" {
		t.Fatalf("read key wrote: %d %+v", a.status, a.Error)
	}
	if w.available(pid).String() != "10" {
		t.Fatal("stock changed")
	}

	// write tools
	wc := modern(writeKey)
	out, isErr, _ = wc.tool("adjust_stock", map[string]any{"product_id": pid.String(), "delta": "-2", "reason": "two damaged in storage", "idempotency_key": "adj-0001"})
	if isErr || out["available_now"] != "8" {
		t.Fatalf("adjust %v", out)
	}
	if w.available(pid).String() != "8" {
		t.Fatalf("available %s", w.available(pid))
	}
	order := map[string]any{"customer": map[string]any{"name": "Rina Akter", "phone": "01712345678"},
		"shipping_address": map[string]any{"line1": "House 1, Road 2", "district": "Dhaka"},
		"lines":            []any{map[string]any{"sku": "MCP-1", "qty": 1}}, "idempotency_key": "order-0001"}
	out, isErr, a = wc.tool("create_manual_order", order)
	if isErr {
		t.Fatalf("create order %v", out)
	}
	number := out["number"].(string)
	text := a.Result["content"].([]any)[0].(map[string]any)["text"].(string)
	if strings.Contains(text, "1712345678") || strings.Contains(text, "Road 2") || out["customer"].(map[string]any)["phone_masked"] == "" {
		t.Fatalf("PII in the tool result: %s", text)
	}
	again, isErr, _ := wc.tool("create_manual_order", order)
	if isErr || again["number"] != number {
		t.Fatalf("idempotent retry made another order: %v vs %s", again, number)
	}
	vorder := map[string]any{"customer": map[string]any{"name": "Rina Akter", "phone": "01712345678"},
		"shipping_address": map[string]any{"line1": "House 1, Road 2", "district": "Dhaka"},
		"lines":            []any{map[string]any{"sku": "MCP-TPL-M", "qty": "1"}}, "idempotency_key": "order-0002"}
	if out, isErr, _ = wc.tool("create_manual_order", vorder); isErr || out["lines"].([]any)[0].(map[string]any)["sku"] != "MCP-TPL-M" {
		t.Fatalf("variant order %v", out)
	}
	if out, isErr, _ = rc.tool("list_orders", map[string]any{"channel": "manual"}); isErr || len(out["orders"].([]any)) != 2 {
		t.Fatalf("list orders %v", out)
	}
	if out, isErr, _ = rc.tool("get_order", map[string]any{"number": number}); isErr || out["number"] != number {
		t.Fatalf("get order %v", out)
	}
	out, isErr, _ = wc.tool("publish_product", map[string]any{"connection_id": conn.String(), "product_id": pid.String(), "idempotency_key": "pub-00001"})
	if isErr || out["published"].(float64) != 1 {
		t.Fatalf("publish %v", out)
	}
	out, isErr, _ = rc.tool("list_product_listings", map[string]any{"product_id": pid.String()})
	if isErr || len(out["listings"].([]any)) == 0 {
		t.Fatalf("listings %v", out)
	}
	link := out["listings"].([]any)[0].(map[string]any)["link_id"].(string)
	if out, isErr, _ = wc.tool("set_listing_paused", map[string]any{"link_id": link, "paused": true}); isErr || out["paused"] != true {
		t.Fatalf("pause %v", out)
	}

	// every write is audited with the key as the actor
	var audited int
	if err := w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM platform.audit_log WHERE action='connect.mcp.tool_called' AND tenant_id=$1 AND actor_type='api_key'`, w.tid).Scan(&audited)
	}); err != nil || audited != 7 {
		t.Fatalf("audited %d %v", audited, err)
	}

	// switches: the module's kill switch refuses the tool's call (business error); the MCP flag closes the server
	if _, err := w.env.Deps.Platform.Tenancy.Kill(w.ctx, "stock", &w.tid, "test", "test"); err != nil {
		t.Fatal(err)
	}
	if out, isErr, _ = wc.tool("adjust_stock", map[string]any{"product_id": pid.String(), "delta": "1", "reason": "found one"}); !isErr || !strings.Contains(out["text"].(string), "module_killed") {
		t.Fatalf("killed module %v", out)
	}
	w.flag(connect.FlagOpenMCP, false)
	if a := rc.rpc("tools/list", nil, false); a.status != 403 {
		t.Fatalf("flag off: %d", a.status)
	}
	w.flag(connect.FlagOpenMCP, true)

	// per-key rate limit
	w.openSettings(map[string]any{"open_platform": map[string]any{"mcp_rate_per_minute": 2}})
	rl := modern(w.apiKey("burst", []string{"viewer"}, []string{"mcp:read"}))
	codes := []int{}
	for i := 0; i < 4; i++ {
		codes = append(codes, rl.rpc("tools/list", nil, false).status)
	}
	if codes[3] != 429 {
		t.Fatalf("rate limit codes %v", codes)
	}
}

// --- AI listing writer ----------------------------------------------------------------------------------------------------------

func TestListingAIDrafts(t *testing.T) {
	w := newWorld(t)
	p := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](t, w.call("POST", "/v1/stock/products", map[string]any{"sku": "PJ-AI", "name": "Cotton Panjabi", "list_price_minor": 250000,
		"cost_minor": 100000, "description": "Hand-stitched cotton panjabi.", "attributes": map[string]string{"material": "Cotton", "color": "White"}}, 201))
	shop := w.connectPlatform("shopify")
	daraz := w.connectPlatform("daraz")
	w.settle()

	res := testkit.JSON[struct {
		Data []connect.ListingDraft `json:"data"`
	}](t, w.call("POST", "/v1/connect/listing-drafts/generate", map[string]any{"product_ids": []uuid.UUID{p.ID},
		"connection_ids": []uuid.UUID{shop, daraz}}, 201))
	if len(res.Data) != 4 {
		t.Fatalf("drafts %d", len(res.Data))
	}
	var en, bn connect.ListingDraft
	for _, d := range res.Data {
		if d.Status != "draft" || d.Title == "" || d.Provider == "" || d.Limits.Title == 0 {
			t.Fatalf("draft %+v", d)
		}
		if d.ConnectionID == shop && d.Language == "en" {
			en = d
		}
		if d.ConnectionID == shop && d.Language == "bn" {
			bn = d
		}
	}
	if !strings.Contains(en.Title, "Cotton Panjabi") || len(en.Bullets) == 0 {
		t.Fatalf("en %+v", en)
	}

	// owner edits within the limits; a 300-character Shopify title is refused
	if rec := w.env.Do(t, "PATCH", "/v1/connect/listing-drafts/"+en.ID.String(), w.owner, map[string]any{"title": strings.Repeat("x", 300)}); rec.Code != 400 {
		t.Fatalf("over limit: %d", rec.Code)
	}
	edited := testkit.JSON[connect.ListingDraft](t, w.call("PATCH", "/v1/connect/listing-drafts/"+en.ID.String(),
		map[string]any{"title": "White Cotton Panjabi for Eid", "bullets": []string{"Material: Cotton", "Hand-stitched"}}, 200))
	if !edited.Edited || edited.Status != "draft" {
		t.Fatalf("edited %+v", edited)
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/listing-drafts/"+en.ID.String()+"/publish", w.owner, nil); rec.Code != 409 {
		t.Fatalf("publish before approval: %d", rec.Code)
	}
	w.call("POST", "/v1/connect/listing-drafts/"+en.ID.String()+"/approve", nil, 200)
	// the approval is announced (ids and the language only: the autopilot's rule publish_approved_draft, track C4)
	var approved contracts.ListingDraftEvent
	var approvedRaw []byte
	if err := w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT data FROM platform.outbox WHERE type=$1 AND tenant_id=$2`, contracts.EventConnectListingDraftApproved, w.tid).Scan(&approvedRaw)
	}); err != nil || json.Unmarshal(approvedRaw, &approved) != nil || approved.DraftID != en.ID || approved.ConnectionID != shop ||
		approved.Language != "en" || strings.Contains(string(approvedRaw), "Panjabi") {
		t.Fatalf("connect.listing_draft.approved %s %v", approvedRaw, err)
	}
	pub := testkit.JSON[connect.ListingDraft](t, w.call("POST", "/v1/connect/listing-drafts/"+en.ID.String()+"/publish", nil, 200))
	if pub.Status != "published" || pub.PublishedAt == nil {
		t.Fatalf("published %+v", pub)
	}
	links := testkit.JSON[struct {
		Data []connect.Link `json:"data"`
	}](t, w.call("GET", "/v1/connect/connections/"+shop.String()+"/links", nil, 200))
	if len(links.Data) == 0 || !strings.HasPrefix(links.Data[0].ExternalTitle, "White Cotton Panjabi for Eid") {
		t.Fatalf("the channel listing does not carry the approved title: %+v", links.Data)
	}
	// a later re-publish of the product (price change, owner publish) keeps the approved copy
	w.call("POST", "/v1/connect/connections/"+shop.String()+"/publish", map[string]any{"product_ids": []uuid.UUID{p.ID}}, 200)
	links = testkit.JSON[struct {
		Data []connect.Link `json:"data"`
	}](t, w.call("GET", "/v1/connect/connections/"+shop.String()+"/links", nil, 200))
	if !strings.HasPrefix(links.Data[0].ExternalTitle, "White Cotton Panjabi for Eid") {
		t.Fatalf("re-publish lost the approved copy: %s", links.Data[0].ExternalTitle)
	}
	// published drafts are read-only; approving another draft of the listing supersedes it
	if rec := w.env.Do(t, "PATCH", "/v1/connect/listing-drafts/"+en.ID.String(), w.owner, map[string]any{"title": "x"}); rec.Code != 409 {
		t.Fatalf("edit a published draft: %d", rec.Code)
	}
	w.call("POST", "/v1/connect/listing-drafts/"+bn.ID.String()+"/approve", nil, 200)
	if d := testkit.JSON[connect.ListingDraft](t, w.call("GET", "/v1/connect/listing-drafts/"+en.ID.String(), nil, 200)); d.Status != "superseded" {
		t.Fatalf("previous draft %s", d.Status)
	}
	list := testkit.JSON[struct {
		Data []connect.ListingDraft `json:"data"`
	}](t, w.call("GET", "/v1/connect/listing-drafts?product_id="+p.ID.String()+"&status=approved", nil, 200))
	if len(list.Data) != 1 || list.Data[0].ID != bn.ID || list.Data[0].Stale {
		t.Fatalf("approved list %+v", list.Data)
	}
	// the product changes: drafts written before are flagged stale
	w.call("PATCH", "/v1/stock/products/"+p.ID.String(), map[string]any{"description": "Now in linen too."}, 200)
	if d := testkit.JSON[connect.ListingDraft](t, w.call("GET", "/v1/connect/listing-drafts/"+bn.ID.String(), nil, 200)); !d.Stale {
		t.Fatal("stale draft not flagged")
	}
	// the flag switches the writer off
	w.flag(connect.FlagListingAI, false)
	if rec := w.env.Do(t, "POST", "/v1/connect/listing-drafts/generate", w.owner, map[string]any{"product_ids": []uuid.UUID{p.ID},
		"connection_ids": []uuid.UUID{shop}}); rec.Code != 403 || testkit.ProblemCode(rec) != "listing_ai_disabled" {
		t.Fatalf("flag off: %d %s", rec.Code, rec.Body)
	}
}

// The inbox tools go through closer's rules (owlKEEPER): the reply is a human takeover and Meta's window applies.
func TestMCPInboxTools(t *testing.T) {
	env := testkit.New(t, identity.New(), books.New(), stock.New(), crm.New(), sales.New(), checkout.New(), closer.New(), connect.New())
	signup := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Inbox Shop", "slug": "inbox-shop",
		"email": "owner@inbox.test", "password": "long-enough-pass", "name": "Owner", "country": "BD"})
	testkit.Status(t, signup, 201)
	sess := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
		Tenant      struct {
			ID uuid.UUID `json:"id"`
		} `json:"tenant"`
	}](t, signup)
	tid, ctx := sess.Tenant.ID, context.Background()
	env.Deps.Integr.SetPlatformCredentials(config.PlatformCredentials{Meta: config.MetaApp{AppID: "1234567890", AppSecret: "app-secret-1"}}) // Owletly's Meta app (D-1676)
	if _, err := env.Deps.Settings.Set(ctx, &tid, "closer", map[string]any{"business_hours": map[string]any{"enabled": false}}, "test"); err != nil {
		t.Fatal(err)
	}
	testkit.Status(t, env.Do(t, "POST", "/v1/closer/channel-accounts", sess.AccessToken, map[string]any{"channel": "messenger",
		"account_id": "PAGE-1", "name": "Shop page"}), 201)
	testkit.Status(t, env.Do(t, "POST", "/v1/closer/channel-accounts", sess.AccessToken, map[string]any{"channel": "whatsapp",
		"account_id": "PHONE-1", "name": "Shop WhatsApp"}), 201)
	inbound := func(ch, account, sender, text string) {
		t.Helper()
		in := channel.Inbound{Kind: channel.KindMessage, Channel: ch, AccountID: account, SenderID: sender, SenderName: "Nadia",
			MessageID: "mid." + uuid.NewString(), Text: text, Timestamp: env.Clock.Now()}
		body, hdr := channel.NewSimulator(ikit.Config{Name: ch, Clock: env.Clock}).InboundWebhook(in, "app-secret-1")
		path := "/hooks/closer/meta"
		if ch == "whatsapp" {
			path = "/hooks/closer/whatsapp"
		}
		req := httptest.NewRequest("POST", path, bytes.NewReader(body))
		req.Header = hdr
		rec := httptest.NewRecorder()
		env.Handler.ServeHTTP(rec, req)
		testkit.Status(t, rec, 200)
	}
	rec := env.Do(t, "POST", "/v1/identity/api-keys", sess.AccessToken, map[string]any{"name": "assistant", "roles": []string{"admin"}, "scopes": []string{"mcp:write"}})
	testkit.Status(t, rec, 201)
	srv := httptest.NewServer(env.Handler)
	defer srv.Close()
	c := &mcpClient{t: t, url: srv.URL + "/mcp", key: testkit.JSON[identity.CreatedKey](t, rec).Secret, modern: true}

	inbound("messenger", "PAGE-1", "PSID-1", "A2 er dam koto?")
	out, isErr, _ := c.tool("list_conversations_awaiting_reply", nil)
	if isErr || len(out["conversations"].([]any)) != 1 {
		t.Fatalf("awaiting %v", out)
	}
	cv := out["conversations"].([]any)[0].(map[string]any)
	if cv["last_message"] != "A2 er dam koto?" || cv["window_open"] != true {
		t.Fatalf("conversation %v", cv)
	}
	out, isErr, _ = c.tool("reply_to_conversation", map[string]any{"conversation_id": cv["conversation_id"], "text": "A2 is available.",
		"idempotency_key": "reply-0001"})
	if isErr || out["message_id"] == nil {
		t.Fatalf("reply %v", out)
	}
	if out, _, _ = c.tool("list_conversations_awaiting_reply", nil); len(out["conversations"].([]any)) != 0 {
		t.Fatalf("still awaiting %v", out)
	}
	// WhatsApp, a day later: outside the 24-hour window only templates may be sent; closer refuses, the model is told why
	inbound("whatsapp", "PHONE-1", "8801711500002", "hello?")
	out, _, _ = c.tool("list_conversations_awaiting_reply", map[string]any{"channel": "whatsapp"})
	conv := out["conversations"].([]any)[0].(map[string]any)["conversation_id"]
	env.Clock.Advance(25 * time.Hour)
	if out, isErr, _ = c.tool("reply_to_conversation", map[string]any{"conversation_id": conv, "text": "Sorry for the wait"}); !isErr ||
		!strings.Contains(out["text"].(string), "outside_messaging_window") {
		t.Fatalf("outside the window: %v", out)
	}
	// Messenger a day later: the Human Agent tag is for a person typing in the inbox, never an AI assistant's key
	if out, isErr, _ = c.tool("reply_to_conversation", map[string]any{"conversation_id": cv["conversation_id"], "text": "Any update?"}); !isErr ||
		!strings.Contains(out["text"].(string), "outside_messaging_window") {
		t.Fatalf("an assistant's Messenger reply outside 24 h was not refused: %v", out)
	}
}

// In the full app ops decorates the authenticator port (maintenance guard): the MCP server still resolves key scopes
// through identity's own port, and ops' maintenance mode still closes the tools' REST calls.
func TestMCPWithOpsDecoratedAuthenticator(t *testing.T) {
	env := testkit.New(t, identity.New(), ops.New(), books.New(), stock.New(), crm.New(), sales.New(), connect.New())
	signup := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Ops Shop", "slug": "ops-shop",
		"email": "owner@ops-shop.test", "password": "long-enough-pass", "name": "Owner", "country": "BD"})
	testkit.Status(t, signup, 201)
	tok := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
	}](t, signup).AccessToken
	rec := env.Do(t, "POST", "/v1/identity/api-keys", tok, map[string]any{"name": "assistant", "roles": []string{"admin"}, "scopes": []string{"mcp:read"}})
	testkit.Status(t, rec, 201)
	srv := httptest.NewServer(env.Handler)
	defer srv.Close()
	c := &mcpClient{t: t, url: srv.URL + "/mcp", key: testkit.JSON[identity.CreatedKey](t, rec).Secret, modern: true}
	if a := c.rpc("tools/list", nil, false); a.status != 200 || len(a.Result["tools"].([]any)) != 9 {
		t.Fatalf("tools/list behind ops: %d %+v", a.status, a.Error)
	}
	if out, isErr, _ := c.tool("sales_summary", map[string]any{"period": "today"}); isErr {
		t.Fatalf("sales_summary %v", out)
	}
}
