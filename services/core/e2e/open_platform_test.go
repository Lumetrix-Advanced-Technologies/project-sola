package e2e

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Open platform (ADR-0025 §6, kb/architecture/open-platform.md): scoped API keys, the MCP server at /mcp (modern and
// legacy MCP clients, read and write tools, a write refused for an mcp:read key), outbound webhooks to a local
// receiver (simulator mode: the SSRF guard's development exception) with signature verification, and the AI
// listing writer on a demo connection.

const mcpModern = "2026-07-28"

// mcpCall sends one JSON-RPC request to /mcp; modern = per-request _meta + mirrored headers.
func mcpCall(t *testing.T, e *Env, key, method string, params map[string]any, modern bool, legacyVersion string) (int, J) {
	t.Helper()
	if params == nil {
		params = map[string]any{}
	}
	hdr := http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json, text/event-stream"}, "Authorization": {"Bearer " + key}}
	if modern {
		params["_meta"] = map[string]any{"io.modelcontextprotocol/protocolVersion": mcpModern, "io.modelcontextprotocol/clientCapabilities": map[string]any{},
			"io.modelcontextprotocol/clientInfo": map[string]any{"name": "owletly-e2e", "version": "1"}}
		hdr.Set("MCP-Protocol-Version", mcpModern)
		hdr.Set("Mcp-Method", method)
		if n, ok := params["name"].(string); ok {
			hdr.Set("Mcp-Name", n)
		}
	} else if legacyVersion != "" {
		hdr.Set("MCP-Protocol-Version", legacyVersion)
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest(http.MethodPost, e.Cfg.BaseURL+"/mcp", bytes.NewReader(body))
	req.Header = hdr
	resp, err := http.DefaultClient.Do(req)
	must.NoErr(t, err, "POST /mcp")
	defer resp.Body.Close()
	rb, _ := io.ReadAll(resp.Body)
	var v any
	dec := json.NewDecoder(bytes.NewReader(rb))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("POST /mcp %s: %d not JSON: %s", method, resp.StatusCode, rb)
	}
	return resp.StatusCode, J{v}
}

func toolText(j J) string { return j.Get("result.content").Arr()[0].Get("text").Str() }

func TestOpenPlatform(t *testing.T) {
	e := E2E(t)
	key := func(label string, scopes ...string) string {
		role := "owner"
		if strings.HasPrefix(scopes[0], "mcp:") {
			role = "admin" // NEW-18: an AI-assistant key never has the owner role
		}
		r := e.Owner.Post(t, "/v1/identity/api-keys", map[string]any{"name": e.Uniq(label), "roles": []string{role}, "scopes": scopes}).Expect(t, 201)
		got := r.J.Get("api_key.scopes").Arr()
		Check(t, r, len(got) > 0, "the key carries its scopes")
		t.Cleanup(func() { e.Owner.Delete(t, "/v1/identity/api-keys/"+r.J.Get("api_key.id").Str()) })
		return r.J.Get("secret").Str()
	}
	readKey, writeKey := key("mcp-read", "mcp:read"), key("mcp-write", "mcp:write")
	hookKey := key("zapier", "read", "write", "webhooks:manage")
	p := e.NewProduct(t, ProductSpec{Label: "MCP", Qty: 5})

	// MCP: the legacy handshake and the modern discovery
	status, init := mcpCall(t, e, readKey, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}}, false, "")
	if status != 200 || init.Get("result.protocolVersion").Str() != "2025-06-18" {
		t.Fatalf("initialize %d %s", status, init)
	}
	status, disc := mcpCall(t, e, readKey, "server/discover", nil, true, "")
	if status != 200 || disc.Get("result.resultType").Str() != "complete" {
		t.Fatalf("discover %d %s", status, disc)
	}
	_, list := mcpCall(t, e, readKey, "tools/list", nil, false, "2025-06-18")
	_, listW := mcpCall(t, e, writeKey, "tools/list", nil, true, "")
	if n, nw := len(list.Get("result.tools").Arr()), len(listW.Get("result.tools").Arr()); n == 0 || nw <= n {
		t.Fatalf("tools: read %d, write %d", n, nw)
	}

	// a read tool: live stock and price
	_, res := mcpCall(t, e, readKey, "tools/call", map[string]any{"name": "search_products", "arguments": map[string]any{"query": p.SKU}}, true, "")
	found := false
	for _, pr := range res.Get("result.structuredContent.products").Arr() {
		if pr.Get("sku").Str() == p.SKU {
			found = pr.Get("available").Str() == "5" && pr.Get("price_minor").Int() == p.ListPrice
		}
	}
	if !found {
		t.Fatalf("search_products: %s", res.Get("result.structuredContent"))
	}

	// a write tool: refused for the read key, done (and audited) for the write key
	args := map[string]any{"product_id": p.ID, "delta": "-1", "reason": "e2e: one damaged", "idempotency_key": e.Uniq("adj")}
	if status, r := mcpCall(t, e, readKey, "tools/call", map[string]any{"name": "adjust_stock", "arguments": args}, true, ""); status != 403 ||
		r.Get("error.data.required_scope").Str() != "mcp:write" {
		t.Fatalf("read key wrote: %d %s", status, r)
	}
	_, res = mcpCall(t, e, writeKey, "tools/call", map[string]any{"name": "adjust_stock", "arguments": args}, true, "")
	if res.Get("result.isError").Bool() || res.Get("result.structuredContent.available_now").Str() != "4" {
		t.Fatalf("adjust_stock: %s", toolText(res))
	}

	// outbound webhooks to a local receiver
	var mu sync.Mutex
	var got []*http.Request
	var bodies [][]byte
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got, bodies = append(got, r), append(bodies, b)
		mu.Unlock()
		w.WriteHeader(204)
	}))
	defer recv.Close()
	hook := e.As("zapier", hookKey)
	r := hook.Post(t, "/v1/connect/webhook-endpoints", map[string]any{"url": recv.URL + "/owletly", "event_types": []string{"stock.product.created"}})
	if r.Status == 422 {
		t.Logf("the stack is in live mode (no private receivers): delivery is covered by TestOpenPlatformWebhooks; %s", r.Short())
	} else {
		r.Expect(t, 201)
		secret, epID := r.J.Get("secret").Str(), r.J.Get("endpoint.id").Str()
		t.Cleanup(func() { hook.Delete(t, "/v1/connect/webhook-endpoints/"+epID) })
		p2 := e.NewProduct(t, ProductSpec{Label: "Hook"})
		e.Eventually(t, "the webhook delivery", func() (*Res, bool) {
			mu.Lock()
			defer mu.Unlock()
			for i, req := range got {
				if !bytes.Contains(bodies[i], []byte(p2.ID)) {
					continue
				}
				sig := req.Header.Get("X-Owletly-Signature")
				parts := strings.Split(sig, ",")
				ts := strings.TrimPrefix(parts[0], "t=")
				mac := hmac.New(sha256.New, []byte(secret))
				mac.Write([]byte(ts + "."))
				mac.Write(bodies[i])
				sec, _ := strconv.ParseInt(ts, 10, 64)
				ok := len(parts) > 1 && hmac.Equal([]byte(strings.TrimPrefix(parts[1], "v1=")), []byte(hex.EncodeToString(mac.Sum(nil)))) &&
					time.Since(time.Unix(sec, 0)).Abs() < time.Hour && req.Header.Get("X-Owletly-Event-Id") != ""
				return hook.Get(t, "/v1/connect/webhook-endpoints/"+epID+"/deliveries"), ok
			}
			return hook.Get(t, "/v1/connect/webhook-endpoints/"+epID+"/deliveries"), false
		})
	}

	// the AI listing writer on a demo connection that can take listings (skipped when the demo has none)
	conns := e.Owner.Get(t, "/v1/connect/connections").OK(t)
	conn := ""
	for _, c := range conns.J.Get("data").Arr() {
		pl := c.Get("platform").Str()
		if c.Get("status").Str() == "active" && (pl == "shopify" || pl == "woocommerce" || pl == "google_merchant" || pl == "amazon") {
			conn = c.Get("id").Str()
			break
		}
	}
	if conn == "" {
		t.Log("no demo connection takes listings: drafts are covered by TestListingAIDrafts")
		return
	}
	d := e.Owner.Post(t, "/v1/connect/listing-drafts/generate", map[string]any{"product_ids": []string{p.ID}, "connection_ids": []string{conn},
		"languages": []string{"en", "bn"}}).Expect(t, 201, 202)
	drafts := d.J.Get("data").Arr()
	if d.Status == 202 { // owletly-brain has an LLM: the writer runs as a job (follow-up 2026-12-04)
		jobID := d.J.Get("job").Get("id").Str()
		e.Eventually(t, "the listing job to finish", func() (*Res, bool) {
			r := e.Owner.Get(t, "/v1/connect/listing-jobs/"+jobID)
			st := r.J.Get("status").Str()
			return r, r.Status == 200 && st != "queued" && st != "running"
		})
		drafts = e.Owner.Get(t, "/v1/connect/listing-drafts?status=draft&product_id="+p.ID+"&connection_id="+conn).OK(t).J.Get("data").Arr()
	}
	if len(drafts) != 2 || drafts[0].Get("title").Str() == "" {
		t.Fatalf("drafts %s", d.Short())
	}
	// several products always run as a job with progress
	ps := e.Owner.Get(t, "/v1/stock/products?limit=3").OK(t).J.Get("data").Arr()
	if len(ps) >= 2 {
		j := e.Owner.Post(t, "/v1/connect/listing-drafts/generate", map[string]any{"product_ids": []string{ps[0].Get("id").Str(), ps[1].Get("id").Str()},
			"connection_ids": []string{conn}, "languages": []string{"en"}}).Expect(t, 202)
		jobID := j.J.Get("job").Get("id").Str()
		done := e.Eventually(t, "the listing job to finish", func() (*Res, bool) {
			r := e.Owner.Get(t, "/v1/connect/listing-jobs/"+jobID)
			st := r.J.Get("status").Str()
			return r, r.Status == 200 && st != "queued" && st != "running"
		})
		if done.J.Get("status").Str() != "succeeded" || done.J.Get("done").Int() != 2 {
			t.Fatalf("listing job %s", done.Short())
		}
	}
}
