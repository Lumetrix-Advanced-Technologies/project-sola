package connect_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// --- helpers ------------------------------------------------------------------------------------------------------------

func (w *world) apiKey(name string, roles, scopes []string) string {
	w.t.Helper()
	rec := w.call("POST", "/v1/identity/api-keys", map[string]any{"name": name, "roles": roles, "scopes": scopes}, 201)
	return testkit.JSON[identity.CreatedKey](w.t, rec).Secret
}

func (w *world) openSettings(values map[string]any) {
	w.t.Helper()
	tid := w.tid
	if _, err := w.env.Deps.Settings.Set(w.ctx, &tid, connect.ModuleID, values, "test"); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) flag(key string, on bool) {
	w.t.Helper()
	tid := w.tid
	if err := w.env.Deps.Flags.Set(w.ctx, &tid, key, on, "test"); err != nil {
		w.t.Fatal(err)
	}
}

type received struct {
	path   string
	header http.Header
	body   []byte
}

type receiver struct {
	srv    *httptest.Server
	mu     sync.Mutex
	got    []received
	status atomic.Int32
}

func newReceiver(t *testing.T) *receiver {
	rc := &receiver{}
	rc.status.Store(200)
	rc.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rc.mu.Lock()
		rc.got = append(rc.got, received{path: r.URL.RequestURI(), header: r.Header.Clone(), body: b})
		rc.mu.Unlock()
		w.WriteHeader(int(rc.status.Load()))
	}))
	t.Cleanup(rc.srv.Close)
	return rc
}

func (rc *receiver) all() []received {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return append([]received(nil), rc.got...)
}

type envelope struct {
	ID          uuid.UUID      `json:"id"`
	Type        string         `json:"type"`
	APIVersion  string         `json:"api_version"`
	WorkspaceID uuid.UUID      `json:"workspace_id"`
	DeliveryID  uuid.UUID      `json:"delivery_id"`
	Data        map[string]any `json:"data"`
}

// --- outbound webhooks -------------------------------------------------------------------------------------------------------

func TestOpenPlatformWebhooks(t *testing.T) {
	w := newWorld(t)
	rc := newReceiver(t)
	key := w.apiKey("zapier", []string{"owner"}, []string{"read", "webhooks:manage"})
	do := func(method, path string, body any, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := w.env.Do(t, method, path, key, body)
		if rec.Code != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, want, rec.Body)
		}
		return rec
	}

	cat := testkit.JSON[struct {
		Data []struct {
			Type string `json:"type"`
		} `json:"data"`
	}](t, do("GET", "/v1/connect/webhook-events", nil, 200))
	if len(cat.Data) < 30 {
		t.Fatalf("catalog %d", len(cat.Data))
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/webhook-endpoints", key, map[string]any{"url": rc.srv.URL, "event_types": []string{"identity.api_key.created"}}); rec.Code != 400 {
		t.Fatalf("event outside the catalog: %d", rec.Code)
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/webhook-endpoints", key, map[string]any{"url": "ftp://example.com/x", "event_types": []string{"sales.order.created"}}); rec.Code != 422 {
		t.Fatalf("ftp url: %d %s", rec.Code, rec.Body)
	}

	rec := do("POST", "/v1/connect/webhook-endpoints", map[string]any{"url": rc.srv.URL + "/hooks/catch/1/abc/?token=t1#frag",
		"event_types": []string{"stock.product.created", "sales.order.created", "stock.product.created"}, "description": "Zap"}, 201)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("secret answer is cacheable")
	}
	created := testkit.JSON[connect.EndpointWithSecret](t, rec)
	secret, ep := created.Secret, created.Endpoint
	if !strings.HasPrefix(secret, "whsec_") || ep.URL != rc.srv.URL+"/hooks/catch/1/abc/?token=t1" || len(ep.EventTypes) != 2 || ep.SecretHint == "" {
		t.Fatalf("created %+v", created)
	}
	if body := do("GET", "/v1/connect/webhook-endpoints/"+ep.ID.String(), nil, 200).Body.String(); strings.Contains(body, secret) || strings.Contains(body, "sealed") {
		t.Fatalf("secret returned again: %s", body)
	}
	// the sealed secret is not the secret
	var sealed string
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT sealed_secret FROM connect.webhook_endpoints WHERE id=$1`, ep.ID).Scan(&sealed)
	}); err != nil || strings.Contains(sealed, secret) || !strings.HasPrefix(sealed, "owv1.") {
		t.Fatalf("sealed %q %v", sealed, err)
	}

	// an event the endpoint subscribed to → one signed delivery
	pid := w.product("WH-1", 50000, 5)
	w.settle()
	got := rc.all()
	if len(got) != 1 {
		t.Fatalf("deliveries received: %d", len(got))
	}
	r0 := got[0]
	if r0.path != "/hooks/catch/1/abc/?token=t1" || r0.header.Get("Content-Type") != "application/json" {
		t.Fatalf("request %s %v", r0.path, r0.header)
	}
	if err := connect.VerifyWebhookSignature(secret, r0.header.Get(connect.WebhookSignatureHeader), r0.body, 5*time.Minute, w.env.Clock.Now()); err != nil {
		t.Fatalf("signature: %v (%s)", err, r0.header.Get(connect.WebhookSignatureHeader))
	}
	var env0 envelope
	if err := json.Unmarshal(r0.body, &env0); err != nil {
		t.Fatal(err)
	}
	if env0.Type != "stock.product.created" || env0.ID.String() != r0.header.Get(connect.WebhookEventIDHeader) || env0.WorkspaceID != w.tid ||
		env0.APIVersion != connect.WebhookAPIVersion || env0.Data["product_id"] != pid.String() || env0.Data["sku"] != "WH-1" {
		t.Fatalf("envelope %+v", env0)
	}
	page := testkit.JSON[struct {
		Data []connect.WebhookDelivery `json:"data"`
	}](t, do("GET", "/v1/connect/webhook-endpoints/"+ep.ID.String()+"/deliveries", nil, 200))
	if len(page.Data) != 1 || page.Data[0].Status != "succeeded" || page.Data[0].Attempts != 1 || *page.Data[0].ResponseStatus != 200 {
		t.Fatalf("log %+v", page.Data)
	}
	first := page.Data[0]
	det := testkit.JSON[connect.WebhookDelivery](t, do("GET", "/v1/connect/webhook-deliveries/"+first.ID.String(), nil, 200))
	if len(det.Payload) == 0 || len(det.AttemptLog) == 0 {
		t.Fatalf("detail %+v", det)
	}

	// the receiver fails: retries with backoff, then the endpoint is disabled (owner notice + event)
	w.openSettings(map[string]any{"open_platform": map[string]any{"webhook_disable_after_failures": 3, "webhook_disable_after_hours": 0,
		"webhook_backoff_base_seconds": 10}})
	rc.status.Store(500)
	w.product("WH-2", 50000, 1)
	w.settle()
	if n := len(rc.all()); n != 2 {
		t.Fatalf("received %d", n)
	}
	page = testkit.JSON[struct {
		Data []connect.WebhookDelivery `json:"data"`
	}](t, do("GET", "/v1/connect/webhook-endpoints/"+ep.ID.String()+"/deliveries?status=pending", nil, 200))
	if len(page.Data) != 1 || page.Data[0].Attempts != 1 || page.Data[0].NextAttemptAt == nil || page.Data[0].LastError != "HTTP 500" {
		t.Fatalf("pending %+v", page.Data)
	}
	failing := page.Data[0]
	for i := 0; i < 4; i++ {
		w.advance(10 * time.Minute)
	}
	epNow := testkit.JSON[connect.WebhookEndpoint](t, do("GET", "/v1/connect/webhook-endpoints/"+ep.ID.String(), nil, 200))
	if epNow.Status != "disabled" || epNow.DisabledReason != "failures" || epNow.Notice == "" || epNow.ConsecutiveFailures < 3 {
		t.Fatalf("endpoint after failures %+v", epNow)
	}
	failed := testkit.JSON[connect.WebhookDelivery](t, do("GET", "/v1/connect/webhook-deliveries/"+failing.ID.String(), nil, 200))
	if failed.Status != "cancelled" || failed.Attempts != 3 {
		t.Fatalf("delivery after disable %+v", failed)
	}
	var disabledEvents int
	if err := w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM platform.outbox WHERE type=$1 AND tenant_id=$2`, connect.EventWebhookEndpointDisabled, w.tid).Scan(&disabledEvents)
	}); err != nil || disabledEvents != 1 {
		t.Fatalf("disabled events %d %v", disabledEvents, err)
	}
	if rec := w.env.Do(t, "POST", "/v1/connect/webhook-deliveries/"+failing.ID.String()+"/replay", key, nil); rec.Code != 409 {
		t.Fatalf("replay on a disabled endpoint: %d", rec.Code)
	}

	// the owner fixes the receiver, enables the endpoint and replays: same event id, a new delivery
	rc.status.Store(204)
	do("PATCH", "/v1/connect/webhook-endpoints/"+ep.ID.String(), map[string]any{"enabled": true}, 200)
	replay := testkit.JSON[connect.WebhookDelivery](t, do("POST", "/v1/connect/webhook-deliveries/"+failing.ID.String()+"/replay", nil, 201))
	if replay.EventID != failing.EventID || replay.Trigger != "replay" || replay.ReplayOf == nil || *replay.ReplayOf != failing.ID {
		t.Fatalf("replay %+v", replay)
	}
	w.settle()
	last := rc.all()[len(rc.all())-1]
	if last.header.Get(connect.WebhookEventIDHeader) != failing.EventID.String() {
		t.Fatal("the replay changed the event id")
	}
	if d := testkit.JSON[connect.WebhookDelivery](t, do("GET", "/v1/connect/webhook-deliveries/"+replay.ID.String(), nil, 200)); d.Status != "succeeded" {
		t.Fatalf("replay status %s", d.Status)
	}

	// rotation: the new secret is shown once; the previous one keeps signing for 24 h (two v1 values)
	rot := testkit.JSON[connect.EndpointWithSecret](t, do("POST", "/v1/connect/webhook-endpoints/"+ep.ID.String()+"/rotate-secret", nil, 200))
	if rot.Secret == secret || rot.Endpoint.SecretHint == ep.SecretHint {
		t.Fatal("rotation kept the secret")
	}
	test := testkit.JSON[connect.WebhookDelivery](t, do("POST", "/v1/connect/webhook-endpoints/"+ep.ID.String()+"/test", nil, 202))
	w.settle()
	last = rc.all()[len(rc.all())-1]
	sig := last.header.Get(connect.WebhookSignatureHeader)
	if strings.Count(sig, "v1=") != 2 || test.EventType != "connect.webhook_endpoint.tested" {
		t.Fatalf("rotated signature %q", sig)
	}
	for _, s := range []string{rot.Secret, secret} {
		if err := connect.VerifyWebhookSignature(s, sig, last.body, 5*time.Minute, w.env.Clock.Now()); err != nil {
			t.Fatalf("verify after rotation: %v", err)
		}
	}

	// ops actions: disable, replay
	reg := w.env.Deps.Platform.Registry
	if _, err := reg.Invoke(w.ctx, module.ActionCall{Key: connect.ActionDisableEndpoint, TenantID: &w.tid, Actor: audit.System("test"),
		Input: json.RawMessage(`{"endpoint_id":"` + ep.ID.String() + `","reason":"support"}`)}, w.env.Deps.Audit); err != nil {
		t.Fatal(err)
	}
	if e := testkit.JSON[connect.WebhookEndpoint](t, do("GET", "/v1/connect/webhook-endpoints/"+ep.ID.String(), nil, 200)); e.Status != "disabled" || e.DisabledReason != "ops" {
		t.Fatalf("ops disable %+v", e)
	}
	do("PATCH", "/v1/connect/webhook-endpoints/"+ep.ID.String(), map[string]any{"enabled": true}, 200)
	res, err := reg.Invoke(w.ctx, module.ActionCall{Key: connect.ActionReplayDelivery, TenantID: &w.tid, Actor: audit.System("test"),
		Input: json.RawMessage(`{"delivery_id":"` + first.ID.String() + `"}`)}, w.env.Deps.Audit)
	if err != nil || res.(connect.WebhookDelivery).EventID != first.EventID {
		t.Fatalf("ops replay %v %v", res, err)
	}

	// flag off: nothing new is created
	before := len(rc.all())
	w.settle()
	before = len(rc.all())
	w.flag(connect.FlagOpenWebhooks, false)
	w.product("WH-3", 50000, 1)
	w.settle()
	if len(rc.all()) != before {
		t.Fatal("a delivery went out with the flag off")
	}
	w.flag(connect.FlagOpenWebhooks, true)

	// delete: the endpoint and its log go
	do("DELETE", "/v1/connect/webhook-endpoints/"+ep.ID.String(), nil, 204)
	do("GET", "/v1/connect/webhook-endpoints/"+ep.ID.String(), nil, 404)
}

func TestOpenPlatformAuthzAndIsolation(t *testing.T) {
	w := newWorld(t)
	rc := newReceiver(t)
	body := map[string]any{"url": rc.srv.URL, "event_types": []string{"sales.order.created"}}
	read := w.apiKey("reader", []string{"owner"}, []string{"read"})
	write := w.apiKey("writer", []string{"owner"}, []string{"read", "write"})
	viewer := w.apiKey("viewer", []string{"viewer"}, []string{"read", "write", "webhooks:manage"})
	mcpOnly := w.apiKey("assistant", []string{"admin"}, []string{"mcp:write"})
	for name, c := range map[string]struct {
		cred       string
		list, post int
	}{
		"anonymous":                  {"", 401, 401},
		"read scope":                 {read, 200, 403},
		"write without webhooks":     {write, 200, 403},
		"viewer role with the scope": {viewer, 200, 403},
		"mcp only":                   {mcpOnly, 403, 403},
		"owner session":              {w.owner, 200, 201},
	} {
		if rec := w.env.Do(t, "GET", "/v1/connect/webhook-endpoints", c.cred, nil); rec.Code != c.list {
			t.Fatalf("%s list: %d", name, rec.Code)
		}
		if rec := w.env.Do(t, "POST", "/v1/connect/webhook-endpoints", c.cred, body); rec.Code != c.post {
			t.Fatalf("%s create: %d %s", name, rec.Code, rec.Body)
		}
	}
	// listing drafts and MCP tool listing: connect.read / connect.manage
	for _, c := range []struct {
		cred   string
		method string
		path   string
		want   int
	}{
		{read, "GET", "/v1/connect/listing-drafts", 200},
		{read, "POST", "/v1/connect/listing-drafts/generate", 403},
		{mcpOnly, "GET", "/v1/connect/listing-drafts", 403},
		{read, "GET", "/v1/connect/mcp/tools", 200},
		{read, "GET", "/v1/connect/listing-jobs", 200},
		{mcpOnly, "GET", "/v1/connect/listing-jobs", 403},
		{"", "GET", "/v1/connect/listing-jobs", 401},
	} {
		if rec := w.env.Do(t, c.method, c.path, c.cred, map[string]any{}); rec.Code != c.want {
			t.Fatalf("%s %s: %d", c.method, c.path, rec.Code)
		}
	}

	// tenant B sees nothing of tenant A
	pid := w.product("ISO-1", 1000, 3)
	conn := w.connectPlatform("shopify")
	w.settle()
	w.call("POST", "/v1/connect/listing-drafts/generate", map[string]any{"product_ids": []uuid.UUID{pid}, "connection_ids": []uuid.UUID{conn},
		"languages": []string{"en"}}, 201)
	eps := testkit.JSON[struct {
		Data []connect.WebhookEndpoint `json:"data"`
	}](t, w.call("GET", "/v1/connect/webhook-endpoints", nil, 200))
	if len(eps.Data) != 1 {
		t.Fatalf("endpoints %d", len(eps.Data))
	}
	w.call("POST", "/v1/connect/webhook-endpoints/"+eps.Data[0].ID.String()+"/test", nil, 202)
	signup := w.env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Other Shop", "slug": "other-shop",
		"email": "owner@other.test", "password": "long-enough-pass", "name": "Other", "country": "BD"})
	testkit.Status(t, signup, 201)
	b := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
		Tenant      struct {
			ID uuid.UUID `json:"id"`
		} `json:"tenant"`
	}](t, signup)
	for _, p := range []string{"/v1/connect/webhook-endpoints/" + eps.Data[0].ID.String(), "/v1/connect/webhook-endpoints/" + eps.Data[0].ID.String() + "/deliveries"} {
		if rec := w.env.Do(t, "GET", p, b.AccessToken, nil); rec.Code != 404 {
			t.Fatalf("tenant B reads %s: %d", p, rec.Code)
		}
	}
	if l := testkit.JSON[struct {
		Data []any `json:"data"`
	}](t, w.env.Do(t, "GET", "/v1/connect/listing-drafts", b.AccessToken, nil)); len(l.Data) != 0 {
		t.Fatal("tenant B lists tenant A's drafts")
	}
	for _, table := range []string{"webhook_endpoints", "webhook_deliveries", "listing_drafts"} {
		var a, bn int
		_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.`+table).Scan(&a)
		})
		_ = w.env.DB.InTenantReadTx(w.ctx, b.Tenant.ID, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.`+table).Scan(&bn)
		})
		var forced bool
		_ = w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, `SELECT relforcerowsecurity FROM pg_class WHERE oid = ('connect.'||$1)::regclass`, table).Scan(&forced)
		})
		if a == 0 || bn != 0 || !forced {
			t.Fatalf("%s: tenant A %d rows, tenant B sees %d, forced RLS %v", table, a, bn, forced)
		}
	}
}
