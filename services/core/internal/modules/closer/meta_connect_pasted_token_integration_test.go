package closer_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// pastedGraph is a Graph fake for the Send API alone: it records the bearer token of every send.
type pastedGraph struct {
	srv     *httptest.Server
	mu      sync.Mutex
	bearers []string
}

func newPastedGraph(t *testing.T) *pastedGraph {
	t.Helper()
	f := &pastedGraph{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "POST" || r.URL.Path != "/"+channel.MetaGraphVersion+"/me/messages" {
			t.Errorf("unexpected Graph call %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		f.mu.Lock()
		f.bearers = append(f.bearers, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"recipient_id":"PSID-pasted-1","message_id":"m_pasted_1"}`))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *pastedGraph) sends() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.bearers...)
}

// pastedTokenHealth reads details.meta_pasted_tokens of closer's health.
func pastedTokenHealth(t *testing.T, h *harness) (module.Health, map[string]any) {
	t.Helper()
	hc, ok := h.mod.(module.HealthChecker)
	if !ok {
		t.Fatal("closer is not a module.HealthChecker")
	}
	health := hc.Health(h.ctx)
	raw, _ := json.Marshal(health.Details["meta_pasted_tokens"])
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		t.Fatalf("meta_pasted_tokens %s %v", raw, err)
	}
	return health, out
}

// Beta plan A6: in live mode a send for an account without a one-click asset never uses a pasted token unless the
// operator-only flag closer.pasted_token_fallback allows it; without a pasted token the account is not connected;
// health lists the workspaces that hold a pasted token.
func TestMetaPastedTokenFallbackRefusedInLive(t *testing.T) {
	h := newLiveHarness(t)
	f := newPastedGraph(t)
	const appSecret, pasted, page = "pasted-app-secret-0001", "EAAB-pasted-page-token-0001", "555000111222"
	h.setMetaApp(t, "1234567890", appSecret, "verify-0001")
	h.setGlobalSettings(t, map[string]any{"graph_api_base_url": f.srv.URL})

	// no pasted token, no one-click asset: nothing to report, health is not degraded by tokens
	health, pt := pastedTokenHealth(t, h)
	if pt["mode"] != "live" || pt["global_layer"] != false || len(pt["workspaces"].([]any)) != 0 || pt["fallback_allowed_globally"] != false {
		t.Fatalf("clean health %+v", pt)
	}
	if _, has := health.Details["meta_pasted_tokens"].(map[string]any)["error"]; has {
		t.Fatalf("health error %+v", health.Details)
	}

	// the owner connects the page the old way (a channel account, the token pasted into settings) and a customer writes
	rec := h.env.Do(t, "POST", "/v1/closer/channel-accounts", h.env.Token(t, "admin"), map[string]any{"channel": "messenger", "account_id": page, "name": "Dhaka Threads"})
	testkit.Status(t, rec, 201)
	h.setSettings(t, map[string]any{"meta_page_access_token": pasted})
	in := channel.Inbound{Kind: channel.KindMessage, Channel: channel.Messenger, AccountID: page, SenderID: "PSID-pasted-1", MessageID: "mid.pasted.1",
		Text: "Hoodie ache?", Timestamp: h.env.Clock.Now()}
	body, hdr := channel.NewSimulator(ikit.Config{Name: channel.Messenger, Clock: h.env.Clock}).InboundWebhook(in, appSecret)
	rec = postHook(t, h, "/hooks/closer/meta", body, hdr)
	testkit.Status(t, rec, 200)
	if r := testkit.JSON[closer.HookResult](t, rec); r.Stored != 1 {
		t.Fatalf("hook %+v", r)
	}
	convs := testkit.JSON[struct {
		Data []closer.Conversation `json:"data"`
	}](t, h.env.Do(t, "GET", "/v1/closer/conversations", h.env.Token(t, "viewer"), nil)).Data
	if len(convs) != 1 {
		t.Fatalf("conversations %+v", convs)
	}
	msgs := "/v1/closer/conversations/" + convs[0].ID.String() + "/messages"

	// the flag is off (default): the reply is refused, stored as failed, and the pasted token never reaches Graph
	rec = h.env.Do(t, "POST", msgs, h.env.Token(t, "sales"), map[string]any{"text": "Ji, ache!"})
	testkit.Status(t, rec, http.StatusBadGateway)
	var refused struct {
		Code    string         `json:"code"`
		Message closer.Message `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refused); err != nil || refused.Code != closer.CodePastedTokenRefused || refused.Message.Status != closer.MsgFailed {
		t.Fatalf("refusal %s %v", rec.Body.String(), err)
	}
	if strings.Contains(rec.Body.String(), pasted) {
		t.Fatalf("the token leaked into the response: %s", rec.Body.String())
	}
	if got := f.sends(); len(got) != 0 {
		t.Fatalf("Graph was called with %v", got)
	}
	// health: the workspace is listed on a pasted token (messenger and instagram share the page token), no one-click asset,
	// the fallback not allowed; a pasted token in live degrades closer
	health, pt = pastedTokenHealth(t, h)
	ws := pt["workspaces"].([]any)
	if len(ws) != 1 || health.Status != module.HealthDegraded {
		t.Fatalf("health %s %+v", health.Status, pt)
	}
	row := ws[0].(map[string]any)
	if row["tenant_id"] != h.env.Tenant.String() || row["one_click_assets"] != float64(0) || row["fallback_allowed"] != false {
		t.Fatalf("workspace row %+v", row)
	}
	if chs, _ := json.Marshal(row["channels"]); string(chs) != `["messenger","instagram"]` {
		t.Fatalf("channels %s", chs)
	}
	if strings.Contains(string(mustJSON(t, health.Details)), pasted) {
		t.Fatal("the token leaked into health")
	}

	// the operator allows the developer fallback for this workspace: the send goes out with the pasted token
	if err := h.env.Deps.Flags.Set(h.ctx, &h.env.Tenant, closer.FlagPastedTokenFallback, true, "test"); err != nil {
		t.Fatal(err)
	}
	rec = h.env.Do(t, "POST", msgs, h.env.Token(t, "sales"), map[string]any{"text": "Ji, ache!", "idempotency_key": "second"})
	testkit.Status(t, rec, 201)
	if got := f.sends(); len(got) != 1 || got[0] != pasted {
		t.Fatalf("Graph sends %v", got)
	}
	_, pt = pastedTokenHealth(t, h)
	if row := pt["workspaces"].([]any)[0].(map[string]any); row["fallback_allowed"] != true {
		t.Fatalf("fallback allowed %+v", row)
	}

	// another workspace without any pasted token is not listed; the global layer is reported when it holds one
	other := testkit.NewTenant(t, h.env.DB)
	if _, err := h.env.Deps.Settings.Set(h.ctx, &other, "closer", map[string]any{"autopilot_default": false}, "test"); err != nil {
		t.Fatal(err)
	}
	_, pt = pastedTokenHealth(t, h)
	if len(pt["workspaces"].([]any)) != 1 {
		t.Fatalf("workspaces %+v", pt["workspaces"])
	}
	h.setGlobalSettings(t, map[string]any{"graph_api_base_url": f.srv.URL, "whatsapp_access_token": "EAAB-global-wa-0001"})
	if _, pt = pastedTokenHealth(t, h); pt["global_layer"] != true {
		t.Fatalf("global layer %+v", pt)
	}

	// no pasted token and no asset, fallback allowed or not: the account is not connected
	h.setSettings(t, map[string]any{"meta_page_access_token": ""})
	rec = h.env.Do(t, "POST", msgs, h.env.Token(t, "sales"), map[string]any{"text": "Ji!", "idempotency_key": "third"})
	testkit.Status(t, rec, http.StatusBadGateway)
	if err := json.Unmarshal(rec.Body.Bytes(), &refused); err != nil || refused.Code != closer.CodeChannelNotConnected {
		t.Fatalf("not connected %s %v", rec.Body.String(), err)
	}
	if got := f.sends(); len(got) != 1 {
		t.Fatalf("Graph sends %v", got)
	}
}

// The flag is registered by the manifest, off by default, and the simulator never needs it (dev and the alpha).
func TestMetaPastedTokenFlagDefaultsOff(t *testing.T) {
	h := newHarness(t)
	var spec *module.FlagSpec
	for _, f := range h.mod.Manifest().Flags {
		if f.Key == closer.FlagPastedTokenFallback {
			ff := f
			spec = &ff
		}
	}
	if spec == nil || spec.Default {
		t.Fatalf("flag spec %+v", spec)
	}
	if h.env.Deps.Flags.Enabled(h.ctx, h.env.Tenant, closer.FlagPastedTokenFallback) {
		t.Fatal("the fallback is on by default")
	}
	// simulator mode: a pasted token is only reported, never degrading (dev and the alpha run on the simulators)
	h.setSettings(t, map[string]any{"meta_page_access_token": "EAAB-dev-token"})
	health, pt := pastedTokenHealth(t, h)
	if pt["mode"] != "simulator" || len(pt["workspaces"].([]any)) != 1 || health.Status == module.HealthDown {
		t.Fatalf("simulator health %s %+v", health.Status, pt)
	}
	for _, d := range health.Details {
		if strings.Contains(string(mustJSON(t, d)), "EAAB-dev-token") {
			t.Fatal("the token leaked into health")
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
