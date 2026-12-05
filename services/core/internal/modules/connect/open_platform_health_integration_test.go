package connect_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// The open platform in the ops health and the pre-authentication limit of /mcp (follow-up, 2026-12-04): per
// workspace, failing and disabled webhook endpoints (host only) and MCP requests / tool calls / errors / refusals over
// 24 hours, counted per key and hour in connect.mcp_usage (forced RLS); /mcp refuses a flood from one address before
// it looks at the key.
func TestOpenPlatformHealthAndMCPLimiter(t *testing.T) {
	w := newWorld(t)
	srv := httptest.NewServer(w.env.Handler)
	defer srv.Close()
	readKey := w.apiKey("assistant-read", []string{"owner"}, []string{"mcp:read"})
	c := &mcpClient{t: t, url: srv.URL + "/mcp", key: readKey, modern: true}

	// 4 MCP requests: tools/list ok, a read tool ok, a write tool refused (scope), an unknown tool (error)
	if a := c.rpc("tools/list", nil, false); a.status != 200 {
		t.Fatalf("tools/list %d", a.status)
	}
	if _, isErr, a := c.tool("list_connections", nil); isErr || a.status != 200 {
		t.Fatalf("read tool %d", a.status)
	}
	if _, _, a := c.tool("adjust_stock", map[string]any{"product_id": uuid.New(), "delta": "1", "reason": "x"}); a.status != 403 {
		t.Fatalf("write tool with a read key %d", a.status)
	}
	if _, _, a := c.tool("no_such_tool", nil); a.status == 200 && a.Error == nil {
		t.Fatalf("unknown tool answered %+v", a)
	}

	// two webhook endpoints: one failing, one disabled by ops
	mk := func(u string) uuid.UUID {
		rec := w.call("POST", "/v1/connect/webhook-endpoints", map[string]any{"url": u, "event_types": []string{"sales.order.created"}}, 201)
		var out struct {
			Endpoint struct {
				ID uuid.UUID `json:"id"`
			} `json:"endpoint"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Endpoint.ID
	}
	failing := mk("https://hooks.zapier.com/hooks/catch/123/SECRETPATH/")
	disabled := mk("https://example.com/owletly")
	if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `UPDATE connect.webhook_endpoints SET consecutive_failures=4, failing_since=$2, last_error='HTTP 500' WHERE id=$1`,
			failing, w.env.Clock.Now().Add(-time.Hour))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	in, _ := json.Marshal(map[string]any{"endpoint_id": disabled, "reason": "test"})
	if _, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: connect.ActionDisableEndpoint, TenantID: &w.tid, Input: in,
		Actor: audit.System("test")}, nil); err != nil {
		t.Fatal(err)
	}

	cm, _ := w.env.Deps.Platform.Registry.Get(connect.ModuleID)
	h := cm.(module.HealthChecker).Health(w.ctx)
	raw, _ := json.Marshal(h.Details["open_platform"])
	var op struct {
		Tenants []struct {
			TenantID          uuid.UUID `json:"tenant_id"`
			WebhookEndpoints  int       `json:"webhook_endpoints"`
			EndpointsFailing  int       `json:"endpoints_failing"`
			EndpointsDisabled int       `json:"endpoints_disabled"`
			MCPRequests       int       `json:"mcp_requests_24h"`
			MCPToolCalls      int       `json:"mcp_tool_calls_24h"`
			MCPErrors         int       `json:"mcp_errors_24h"`
			MCPRefused        int       `json:"mcp_refused_24h"`
		} `json:"tenants"`
		Problems []struct {
			EndpointID uuid.UUID `json:"endpoint_id"`
			Host       string    `json:"host"`
			Status     string    `json:"status"`
		} `json:"problem_endpoints"`
	}
	if err := json.Unmarshal(raw, &op); err != nil || len(op.Tenants) != 1 {
		t.Fatalf("open platform health %s (%v)", raw, err)
	}
	r := op.Tenants[0]
	if r.TenantID != w.tid || r.WebhookEndpoints != 2 || r.EndpointsFailing != 1 || r.EndpointsDisabled != 1 ||
		r.MCPRequests != 4 || r.MCPToolCalls != 3 || r.MCPErrors != 1 || r.MCPRefused != 1 {
		t.Fatalf("tenant row %+v", r)
	}
	if len(op.Problems) != 2 || op.Problems[0].EndpointID != disabled || op.Problems[0].Status != "disabled" ||
		op.Problems[1].Host != "hooks.zapier.com" || strings.Contains(string(raw), "SECRETPATH") {
		t.Fatalf("problem endpoints %s", raw)
	}

	// mcp_usage: forced RLS, another workspace sees nothing
	var forced bool
	if err := w.env.DB.Pool().QueryRow(w.ctx, `SELECT relforcerowsecurity FROM pg_class WHERE oid='connect.mcp_usage'::regclass`).Scan(&forced); err != nil || !forced {
		t.Fatalf("mcp_usage RLS forced: %v %v", forced, err)
	}
	other := testkit.NewTenant(t, w.env.DB)
	var seen int
	if err := w.env.DB.InTenantReadTx(w.ctx, other, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.mcp_usage`).Scan(&seen)
	}); err != nil || seen != 0 {
		t.Fatalf("another workspace sees %d usage rows (%v)", seen, err)
	}
	if err := w.env.DB.InTenantTx(w.ctx, other, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `INSERT INTO connect.mcp_usage (tenant_id, api_key_id, hour, last_call_at) VALUES ($1,$2,$3,$3)`,
			w.tid, uuid.New(), w.env.Clock.Now().Truncate(time.Hour))
		return err
	}); err == nil {
		t.Fatal("a workspace wrote another workspace's usage")
	}

	// pre-authentication limit per address: the 4th request from one address is refused before the key is resolved
	if _, err := w.env.Deps.Settings.Set(w.ctx, nil, connect.ModuleID, map[string]any{"open_platform": map[string]any{"mcp_ip_rate_per_minute": 3}}, "test"); err != nil {
		t.Fatal(err)
	}
	post := func(ip, key string) *http.Response {
		req, _ := http.NewRequest("POST", srv.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("X-Forwarded-For", ip) // the test server is a loopback peer: owletly trusts the proxy header
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	for i := 0; i < 3; i++ {
		if resp := post("203.0.113.7", "owletly_sk_guess"+string(rune('a'+i))); resp.StatusCode != 401 {
			t.Fatalf("guess %d: %d", i, resp.StatusCode)
		}
	}
	if resp := post("203.0.113.7", "owletly_sk_guessd"); resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("flood from one address: %d", resp.StatusCode)
	}
	if resp := post("203.0.113.7", readKey); resp.StatusCode != 429 {
		t.Fatalf("even a valid key is held at the address limit: %d", resp.StatusCode)
	}
	if resp := post("198.51.100.20", readKey); resp.StatusCode != 200 {
		t.Fatalf("another address: %d", resp.StatusCode)
	}
	w.env.Clock.Advance(time.Minute)
	if resp := post("203.0.113.7", readKey); resp.StatusCode != 200 {
		t.Fatalf("after a minute: %d", resp.StatusCode)
	}
}
