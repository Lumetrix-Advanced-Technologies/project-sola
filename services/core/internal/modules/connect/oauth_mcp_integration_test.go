package connect_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// oauthConnect runs register → authorize → consent → token against the live router and answers the access token.
func oauthConnect(t *testing.T, w *world, base string, decision map[string]any) string {
	t.Helper()
	reg := w.env.Do(t, "POST", "/oauth/register", "", map[string]any{"redirect_uris": []string{"https://claude.ai/api/mcp/auth_callback"},
		"client_name": "Claude", "token_endpoint_auth_method": "none"})
	testkit.Status(t, reg, 201)
	var c struct {
		ClientID string `json:"client_id"`
	}
	_ = json.Unmarshal(reg.Body.Bytes(), &c)
	verifier := strings.ReplaceAll(uuid.NewString()+uuid.NewString(), "-", "")
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{"response_type": {"code"}, "client_id": {c.ClientID}, "redirect_uri": {"https://claude.ai/api/mcp/auth_callback"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}, "resource": {base + "/mcp"}, "state": {"s"}}
	rec := w.env.Do(t, "GET", "/oauth/authorize?"+q.Encode(), "", nil)
	loc, _ := url.Parse(rec.Header().Get("Location"))
	req := loc.Query().Get("request")
	if rec.Code != 302 || req == "" {
		t.Fatalf("authorize %d %s", rec.Code, loc)
	}
	rec = w.call("POST", "/v1/identity/oauth/requests/"+req, decision, 200)
	back, _ := url.Parse(testkit.JSON[identity.ConsentResult](t, rec).RedirectTo)
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {c.ClientID}, "code": {back.Query().Get("code")}, "code_verifier": {verifier}}
	rec = w.env.Do(t, "POST", "/oauth/token", "", form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
	testkit.Status(t, rec, 200)
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tok)
	return tok.AccessToken
}

// confirmed: the order left draft (verification, or ready at once without shield in this world)
func confirmed(status any) bool {
	return status == "pending_verification" || status == "ready_for_dispatch"
}

// NEW-27 (P2q): Claude.ai / ChatGPT connectors discover the authorization server from /mcp's 401 and the RFC 9728
// metadata, sign in, and call tools with the access token — no bridge, no pasted key.
func TestMCPWithOAuth(t *testing.T) {
	w := newWorld(t)
	srv := httptest.NewServer(w.env.Handler)
	defer srv.Close()
	base := w.env.Deps.Config.APIBaseURL()
	w.product("OA-1", 50000, 5)

	// RFC 9728 metadata, path-inserted and root
	for _, p := range []string{"/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource"} {
		rec := w.env.Do(t, "GET", p, "", nil)
		testkit.Status(t, rec, 200)
		var md map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &md)
		if md["resource"] != base+"/mcp" || md["authorization_servers"].([]any)[0] != base || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("%s: %v", p, md)
		}
	}
	// the 401 points at it (no error code without a credential; invalid_token with a bad one)
	modern := func(tok string) *mcpClient { return &mcpClient{t: t, url: srv.URL + "/mcp", key: tok, modern: true} }
	a := modern("").rpc("tools/list", nil, false)
	ch := a.header.Get("WWW-Authenticate")
	if a.status != 401 || !strings.Contains(ch, `resource_metadata="`+base+`/.well-known/oauth-protected-resource/mcp"`) ||
		!strings.Contains(ch, `scope="mcp:read mcp:write"`) || strings.Contains(ch, "error=") {
		t.Fatalf("anonymous challenge %d %q", a.status, ch)
	}
	if a := modern("owletly_at_"+strings.Repeat("x", 43)).rpc("tools/list", nil, false); a.status != 401 ||
		!strings.Contains(a.header.Get("WWW-Authenticate"), `error="invalid_token"`) {
		t.Fatalf("bad token %d %q", a.status, a.header.Get("WWW-Authenticate"))
	}

	// a look-only assistant: read tools work, a write tool asks to step up (403 insufficient_scope + metadata)
	look := oauthConnect(t, w, base, map[string]any{"approve": true, "scopes": []string{"mcp:read"}})
	if got := toolNames(modern(look).rpc("tools/list", nil, false).Result); len(got) != 9 {
		t.Fatalf("look-only tools %v", got)
	}
	_, _, ans := modern(look).tool("adjust_stock", map[string]any{"product_id": uuid.NewString(), "delta": "1", "reason": "test step-up"})
	if ans.status != 403 || !strings.Contains(ans.header.Get("WWW-Authenticate"), `error="insufficient_scope"`) ||
		!strings.Contains(ans.header.Get("WWW-Authenticate"), "resource_metadata=") {
		t.Fatalf("step-up %d %q", ans.status, ans.header.Get("WWW-Authenticate"))
	}
	// look and act (Sales by default): an order is created, acting as the grant (audited like a key)
	act := oauthConnect(t, w, base, map[string]any{"approve": true})
	out, isErr, _ := modern(act).tool("create_manual_order", map[string]any{"customer": map[string]any{"name": "Rina", "phone": "01712345678"},
		"shipping_address": map[string]any{"line1": "House 1", "district": "Dhaka"}, "lines": []any{map[string]any{"sku": "OA-1", "qty": 1}},
		"idempotency_key": "oauth-order-1"})
	if isErr || !confirmed(out["status"]) {
		t.Fatalf("order through OAuth %v", out)
	}
	// the token never works on the REST API (audience)
	if rec := w.env.Do(t, "GET", "/v1/sales/orders", act, nil); rec.Code != 401 {
		t.Fatalf("an MCP token on REST: %d", rec.Code)
	}
}

// NEW-18 (P2p): an assistant's order above the workspace's amount waits as a draft for a person in the console.
func TestMCPConfirmationAboveAmount(t *testing.T) {
	w := newWorld(t)
	srv := httptest.NewServer(w.env.Handler)
	defer srv.Close()
	w.product("CF-1", 500000, 10) // Tk 5,000
	key := w.apiKey("assistant", []string{"sales"}, []string{"mcp:write"})
	w.openSettings(map[string]any{"open_platform": map[string]any{"mcp_confirm_above": map[string]any{"BDT": 600000}}}) // Tk 6,000
	mc := &mcpClient{t: t, url: srv.URL + "/mcp", key: key, modern: true}
	order := func(qty int, idem string) map[string]any {
		out, isErr, _ := mc.tool("create_manual_order", map[string]any{"customer": map[string]any{"name": "Rina", "phone": "01712345678"},
			"shipping_address": map[string]any{"line1": "House 1", "district": "Dhaka"}, "lines": []any{map[string]any{"sku": "CF-1", "qty": qty}},
			"idempotency_key": idem})
		if isErr {
			t.Fatalf("order %v", out)
		}
		return out
	}
	// below the amount: confirmed at once, as before
	if out := order(1, "cf-small-1"); !confirmed(out["status"]) || out["awaiting_owner_confirmation"] != nil {
		t.Fatalf("small order %v", out)
	}
	// above: a draft, waiting for a person; a retry does not make a second request
	big := order(2, "cf-big-1")
	if big["status"] != "draft" || big["awaiting_owner_confirmation"] != true {
		t.Fatalf("big order %v", big)
	}
	if again := order(2, "cf-big-1"); again["confirmation_id"] != big["confirmation_id"] {
		t.Fatalf("retry %v vs %v", again, big)
	}
	list := testkit.JSON[struct {
		Data []connect.MCPConfirmation `json:"data"`
	}](t, w.call("GET", "/v1/connect/mcp/confirmations", nil, 200))
	if len(list.Data) != 1 || list.Data[0].TotalMinor != 1_007_000 || list.Data[0].ThresholdMinor != 600000 || list.Data[0].KeyName != "assistant" {
		t.Fatalf("pending %+v", list.Data)
	}
	id := list.Data[0].ID.String()
	// an API key (the assistant itself) can never confirm its own order
	if rec := w.env.Do(t, "POST", "/v1/connect/mcp/confirmations/"+id+"/approve", w.apiKey("rest", []string{"admin"}, []string{"read", "write"}), nil); rec.Code != 403 {
		t.Fatalf("an API key approved: %d %s", rec.Code, rec.Body)
	}
	got := testkit.JSON[connect.MCPConfirmation](t, w.call("POST", "/v1/connect/mcp/confirmations/"+id+"/approve", nil, 200))
	if got.Status != "approved" || got.DecidedBy == "" {
		t.Fatalf("approved %+v", got)
	}
	o := testkit.JSON[struct {
		Status string `json:"status"`
	}](t, w.call("GET", "/v1/sales/orders/"+got.OrderID.String(), nil, 200))
	if !confirmed(o.Status) {
		t.Fatalf("order after approval %s", o.Status)
	}
	w.call("POST", "/v1/connect/mcp/confirmations/"+id+"/approve", nil, 409)
	// rejected: the draft is cancelled
	order(3, "cf-big-2")
	list = testkit.JSON[struct {
		Data []connect.MCPConfirmation `json:"data"`
	}](t, w.call("GET", "/v1/connect/mcp/confirmations", nil, 200))
	rej := testkit.JSON[connect.MCPConfirmation](t, w.call("POST", "/v1/connect/mcp/confirmations/"+list.Data[0].ID.String()+"/reject", map[string]any{"reason": "wrong address"}, 200))
	o = testkit.JSON[struct {
		Status string `json:"status"`
	}](t, w.call("GET", "/v1/sales/orders/"+rej.OrderID.String(), nil, 200))
	if rej.Status != "rejected" || o.Status != "cancelled" {
		t.Fatalf("rejected %+v order %s", rej, o.Status)
	}
	// unanswered: cancelled by the sweep after mcp_confirm_hours (48)
	order(4, "cf-big-3")
	w.env.Clock.Advance(49 * time.Hour)
	if _, err := w.env.Deps.Jobs.Enqueue(w.ctx, jobs.Job{Kind: connect.JobOpenSweep}); err != nil {
		t.Fatal(err)
	}
	w.env.RunJobs(t, connect.JobOpenSweep)
	login := w.env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "owner@connect.test", "password": "long-enough-pass"})
	testkit.Status(t, login, 200)
	w.owner = testkit.JSON[struct {
		AccessToken string `json:"access_token"`
	}](t, login).AccessToken // the session ran out while the clock moved
	all := testkit.JSON[struct {
		Data []connect.MCPConfirmation `json:"data"`
	}](t, w.call("GET", "/v1/connect/mcp/confirmations?status=expired", nil, 200))
	if len(all.Data) != 1 || all.Data[0].Error != "" {
		t.Fatalf("expired %+v", all.Data)
	}
	o = testkit.JSON[struct {
		Status string `json:"status"`
	}](t, w.call("GET", "/v1/sales/orders/"+all.Data[0].OrderID.String(), nil, 200))
	if o.Status != "cancelled" {
		t.Fatalf("expired draft %s", o.Status)
	}
	w.call("GET", "/v1/connect/mcp/confirmations?status=bogus", nil, 400)
	// forced RLS; another workspace sees nothing
	var forced bool
	_ = w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT relforcerowsecurity FROM pg_class WHERE oid = 'connect.mcp_confirmations'::regclass`).Scan(&forced)
	})
	other := testkit.NewTenant(t, w.env.DB)
	var theirs int
	_ = w.env.DB.InTenantReadTx(w.ctx, other, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.mcp_confirmations`).Scan(&theirs)
	})
	if !forced || theirs != 0 {
		t.Fatalf("rls forced=%v other=%d", forced, theirs)
	}
	// a viewer sees the list but cannot decide (an invited person, with their own password: the one-time one must
	// be replaced first)
	w.call("POST", "/v1/identity/users", map[string]any{"email": "viewer@connect.test", "name": "Viewer", "roles": []string{"viewer"},
		"password": "viewer-password-1"}, 201)
	vl := w.env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "viewer@connect.test", "password": "viewer-password-1"})
	testkit.Status(t, vl, 200)
	viewer := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
	}](t, vl).AccessToken
	testkit.Status(t, w.env.Do(t, "GET", "/v1/connect/mcp/confirmations", viewer, nil), 200)
	if rec := w.env.Do(t, "POST", "/v1/connect/mcp/confirmations/"+id+"/reject", viewer, nil); rec.Code != 403 {
		t.Fatalf("viewer decided: %d %s", rec.Code, rec.Body)
	}
	_ = http.MethodGet
}
