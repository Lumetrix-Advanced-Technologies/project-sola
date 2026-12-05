package channel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// Contract tests of the Meta connect onboarding calls. Request / response shapes from Meta's documentation (read
// 2026-12-04): Facebook Login for Business (code exchange), long-lived tokens (fb_exchange_token), debug_token,
// /me/accounts with instagram_business_account, Page subscribed_apps (POST / GET / DELETE), WhatsApp Embedded Signup
// onboarding as a Tech Provider (/{waba-id}/subscribed_apps, /{phone-number-id}/register, /{waba-id}/phone_numbers)
// and the Conversions API for business messaging dataset (POST /{page-id}/dataset).

type graphHit struct {
	Method, Path, Query, Auth string
	Body                      map[string]any
}

type graphFake struct {
	srv    *httptest.Server
	mu     sync.Mutex
	hits   []graphHit
	routes map[string]func(w http.ResponseWriter, r *http.Request)
}

func newGraphFake(t *testing.T) *graphFake {
	f := &graphFake{routes: map[string]func(http.ResponseWriter, *http.Request){}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			_ = json.Unmarshal(b, &body)
		}
		f.mu.Lock()
		f.hits = append(f.hits, graphHit{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"), Body: body})
		h := f.routes[r.Method+" "+r.URL.Path]
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if h == nil {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		h(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *graphFake) on(method, path string, status int, body string) {
	f.routes[method+" "+path] = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func (f *graphFake) last(method, path string) graphHit {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.hits) - 1; i >= 0; i-- {
		if f.hits[i].Method == method && f.hits[i].Path == path {
			return f.hits[i]
		}
	}
	return graphHit{}
}

var metaEpoch = time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)

func liveGraph(t *testing.T, f *graphFake) MetaGraph {
	t.Helper()
	g, err := NewMetaGraph(MetaApp{AppID: "1234567890", AppSecret: "app-s3cret"}, ikit.Config{BaseURL: f.srv.URL, Clock: clock.NewFixed(metaEpoch)})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestMetaGraphNeedsTheApp(t *testing.T) {
	if _, err := NewMetaGraph(MetaApp{AppID: "1"}, ikit.Config{}); !apperr.HasCode(err, CodeMetaNotConfigured) {
		t.Fatalf("no secret: %v", err)
	}
	if _, err := NewMetaGraph(MetaApp{AppID: "1", AppSecret: "s", GraphBase: "http://graph.example.com"}, ikit.Config{}); err == nil {
		t.Fatal("plain http base accepted")
	}
	if _, err := NewMetaGraph(MetaApp{AppID: "1", AppSecret: "s", GraphVersion: "26"}, ikit.Config{}); err == nil {
		t.Fatal("bad version accepted")
	}
	if DefaultGraphVersion != "v26.0" || MetaGraphVersion != "v26.0" {
		t.Fatalf("pinned version %s", DefaultGraphVersion)
	}
}

func TestMetaGraphLoginExchangeAndPages(t *testing.T) {
	f := newGraphFake(t)
	f.on("GET", "/v26.0/oauth/access_token", 200, `{"access_token":"EAAG-short","token_type":"bearer","expires_in":5400}`)
	g := liveGraph(t, f)
	tok, err := g.ExchangeCode(context.Background(), "AQD-code", "")
	if err != nil {
		t.Fatal(err)
	}
	h := f.last("GET", "/v26.0/oauth/access_token")
	if !strings.Contains(h.Query, "client_id=1234567890") || !strings.Contains(h.Query, "client_secret=app-s3cret") || !strings.Contains(h.Query, "code=AQD-code") ||
		strings.Contains(h.Query, "redirect_uri") || h.Auth != "" {
		t.Fatalf("exchange request %+v", h)
	}
	if tok.AccessToken != "EAAG-short" || tok.ExpiresAt == nil || !tok.ExpiresAt.Equal(metaEpoch.Add(5400*time.Second)) {
		t.Fatalf("token %+v", tok)
	}
	f.on("GET", "/v26.0/oauth/access_token", 200, `{"access_token":"EAAG-long","token_type":"bearer","expires_in":"5183944"}`)
	long, err := g.LongLived(context.Background(), "EAAG-short")
	if err != nil || long.AccessToken != "EAAG-long" || long.ExpiresAt.Sub(metaEpoch) < 59*24*time.Hour {
		t.Fatalf("long-lived %+v %v", long, err)
	}
	if h := f.last("GET", "/v26.0/oauth/access_token"); !strings.Contains(h.Query, "grant_type=fb_exchange_token") || !strings.Contains(h.Query, "fb_exchange_token=EAAG-short") {
		t.Fatalf("long-lived request %+v", h)
	}
	// a used / expired code is an auth failure the owner fixes by connecting again; the code never shows up in the error
	f.on("GET", "/v26.0/oauth/access_token", 400, `{"error":{"message":"This authorization code has been used.","type":"OAuthException","code":100,"error_subcode":36009,"fbtrace_id":"A1"}}`)
	if _, err := g.ExchangeCode(context.Background(), "AQD-used", ""); !apperr.HasCode(err, CodeAuthFailed) || strings.Contains(err.Error(), "AQD-used") ||
		strings.Contains(err.Error(), "app-s3cret") {
		t.Fatalf("used code: %v", err)
	}

	f.on("GET", "/v26.0/debug_token", 200, `{"data":{"app_id":"1234567890","type":"USER","application":"owletly","data_access_expires_at":1772000000,
		"expires_at":1770000000,"is_valid":true,"issued_at":1764800000,"scopes":["pages_show_list","pages_messaging"],
		"granular_scopes":[{"scope":"pages_show_list","target_ids":["111","222"]},{"scope":"pages_messaging"}],"user_id":"10220"}}`)
	info, err := g.DebugToken(context.Background(), "EAAG-long")
	if err != nil {
		t.Fatal(err)
	}
	if h := f.last("GET", "/v26.0/debug_token"); h.Auth != "Bearer 1234567890|app-s3cret" || !strings.Contains(h.Query, "input_token=EAAG-long") {
		t.Fatalf("debug_token request %+v", h)
	}
	if !info.Valid || info.Type != "USER" || !info.HasScope("pages_messaging") || info.HasScope("instagram_basic") || len(info.Targets("pages_show_list")) != 2 ||
		info.ExpiresAt == nil || info.ExpiresAt.Unix() != 1770000000 || info.DataAccessExpiresAt == nil {
		t.Fatalf("token info %+v", info)
	}
	// a token of another app is never valid for owletly
	f.on("GET", "/v26.0/debug_token", 200, `{"data":{"app_id":"999","type":"USER","is_valid":true,"expires_at":0}}`)
	if info, _ = g.DebugToken(context.Background(), "x"); info.Valid || info.ExpiresAt != nil {
		t.Fatalf("foreign app token %+v", info)
	}

	f.on("GET", "/v26.0/me/accounts", 200, `{"data":[{"access_token":"EAAG-page-1","category":"Clothing store","name":"Dhaka Threads","id":"111",
		"tasks":["ANALYZE","ADVERTISE","MESSAGING","MODERATE","CREATE_CONTENT","MANAGE"],
		"instagram_business_account":{"id":"17841400000000001","username":"dhakathreads"}},
		{"access_token":"EAAG-page-2","category":"Shopping","name":"Outlet","id":"222","tasks":["ANALYZE"]}],
		"paging":{"cursors":{"before":"QVFI","after":"QVFIa"}}}`)
	pages, err := g.Pages(context.Background(), "EAAG-long")
	if err != nil {
		t.Fatal(err)
	}
	h = f.last("GET", "/v26.0/me/accounts")
	if h.Auth != "Bearer EAAG-long" || !strings.Contains(h.Query, "appsecret_proof=") || strings.Contains(h.Query, "EAAG") ||
		!strings.Contains(h.Query, "instagram_business_account") {
		t.Fatalf("accounts request %+v", h)
	}
	if len(pages) != 2 || pages[0].AccessToken != "EAAG-page-1" || pages[0].Instagram == nil || pages[0].Instagram.Username != "dhakathreads" ||
		!pages[0].CanMessage() || pages[1].CanMessage() || pages[1].Instagram != nil {
		t.Fatalf("pages %+v", pages)
	}
	// tokens never appear when a page is marshalled
	b, _ := json.Marshal(pages)
	if strings.Contains(string(b), "EAAG") {
		t.Fatalf("token marshalled: %s", b)
	}
}

func TestMetaGraphPageSubscriptions(t *testing.T) {
	f := newGraphFake(t)
	g := liveGraph(t, f)
	f.on("POST", "/v26.0/111/subscribed_apps", 200, `{"success":true}`)
	if err := g.SubscribePage(context.Background(), "111", "EAAG-page-1", PageWebhookFields); err != nil {
		t.Fatal(err)
	}
	h := f.last("POST", "/v26.0/111/subscribed_apps")
	if h.Auth != "Bearer EAAG-page-1" || !strings.Contains(h.Query, "subscribed_fields=messages%2Cmessaging_postbacks%2Cmessaging_referrals%2Cmessage_deliveries%2Cmessage_reads%2Cfeed") {
		t.Fatalf("subscribe request %+v", h)
	}
	f.on("GET", "/v26.0/111/subscribed_apps", 200, `{"data":[{"category":"Business","link":"https://owletly.com","name":"Other","id":"555","subscribed_fields":["feed"]},
		{"category":"Business","name":"owletly","id":"1234567890","subscribed_fields":["messages","feed"]}]}`)
	fields, err := g.PageSubscription(context.Background(), "111", "EAAG-page-1")
	if err != nil || len(fields) != 2 || fields[0] != "messages" {
		t.Fatalf("subscription %v %v", fields, err)
	}
	f.on("GET", "/v26.0/111/subscribed_apps", 200, `{"data":[{"name":"Other","id":"555","subscribed_fields":["feed"]}]}`)
	if fields, _ = g.PageSubscription(context.Background(), "111", "EAAG-page-1"); fields != nil {
		t.Fatalf("owletly not subscribed: %v", fields)
	}
	f.on("DELETE", "/v26.0/111/subscribed_apps", 200, `{"success":true,"messaging_success":true}`)
	if err := g.UnsubscribePage(context.Background(), "111", "EAAG-page-1"); err != nil {
		t.Fatal(err)
	}
	// "success": false is a refusal; 190 is an auth failure; 5xx is retryable
	f.on("POST", "/v26.0/111/subscribed_apps", 200, `{"success":false}`)
	if err := g.SubscribePage(context.Background(), "111", "EAAG-page-1", PageWebhookFields); !apperr.HasCode(err, CodeRejected) {
		t.Fatalf("unconfirmed: %v", err)
	}
	f.on("POST", "/v26.0/111/subscribed_apps", 400, `{"error":{"message":"Error validating access token: The user has not authorized application 1234567890.","type":"OAuthException","code":190,"error_subcode":458,"fbtrace_id":"B"}}`)
	if err := g.SubscribePage(context.Background(), "111", "EAAG-page-1", PageWebhookFields); !apperr.HasCode(err, CodeAuthFailed) || strings.Contains(err.Error(), "EAAG") {
		t.Fatalf("revoked: %v", err)
	}
	f.on("POST", "/v26.0/111/subscribed_apps", 503, `{}`)
	if err := g.SubscribePage(context.Background(), "111", "EAAG-page-1", PageWebhookFields); !errors.Is(err, ikit.ErrUnavailable) {
		t.Fatalf("outage: %v", err)
	}
	f.on("POST", "/v26.0/111/dataset", 200, `{"id":"1460000000000001"}`)
	if ds, err := g.Dataset(context.Background(), "111", "EAAG-page-1"); err != nil || ds != "1460000000000001" {
		t.Fatalf("dataset %q %v", ds, err)
	}
}

func TestMetaGraphWhatsAppOnboarding(t *testing.T) {
	f := newGraphFake(t)
	g := liveGraph(t, f)
	f.on("GET", "/v26.0/3000111/phone_numbers", 200, `{"data":[{"verified_name":"Dhaka Threads","code_verification_status":"VERIFIED",
		"display_phone_number":"+880 1711-000001","quality_rating":"GREEN","id":"2000111","name_status":"APPROVED"}],"paging":{"cursors":{"before":"a","after":"b"}}}`)
	phones, err := g.PhoneNumbers(context.Background(), "3000111", "EAAG-biz")
	if err != nil || len(phones) != 1 || phones[0].ID != "2000111" || phones[0].DisplayPhoneNumber != "+880 1711-000001" {
		t.Fatalf("phones %+v %v", phones, err)
	}
	f.on("POST", "/v26.0/3000111/subscribed_apps", 200, `{"success":true}`)
	if err := g.SubscribeWABA(context.Background(), "3000111", "EAAG-biz"); err != nil {
		t.Fatal(err)
	}
	if h := f.last("POST", "/v26.0/3000111/subscribed_apps"); h.Auth != "Bearer EAAG-biz" {
		t.Fatalf("waba subscribe %+v", h)
	}
	f.on("GET", "/v26.0/3000111/subscribed_apps", 200, `{"data":[{"whatsapp_business_api_data":{"id":"1234567890","link":"https://owletly.com","name":"owletly"}}]}`)
	if ok, err := g.WABASubscribed(context.Background(), "3000111", "EAAG-biz"); err != nil || !ok {
		t.Fatalf("waba subscribed %v %v", ok, err)
	}
	f.on("POST", "/v26.0/2000111/register", 200, `{"success":true}`)
	if err := g.RegisterPhone(context.Background(), "2000111", "EAAG-biz", "123456"); err != nil {
		t.Fatal(err)
	}
	if h := f.last("POST", "/v26.0/2000111/register"); h.Body["messaging_product"] != "whatsapp" || h.Body["pin"] != "123456" {
		t.Fatalf("register body %+v", h.Body)
	}
	if err := g.RegisterPhone(context.Background(), "2000111", "EAAG-biz", "12a456"); err == nil {
		t.Fatal("invalid PIN accepted")
	}
	f.on("DELETE", "/v26.0/3000111/subscribed_apps", 200, `{"success":true}`)
	if err := g.UnsubscribeWABA(context.Background(), "3000111", "EAAG-biz"); err != nil {
		t.Fatal(err)
	}
}

func TestMetaSimulatorWorldAndGrants(t *testing.T) {
	w := SimulatedMetaWorld("tenant-a", "Dhaka Threads Ltd.")
	if w2 := SimulatedMetaWorld("tenant-a", "Renamed"); w2.Pages[0].ID != w.Pages[0].ID || w2.Numbers[1].PhoneNumberID != w.Numbers[1].PhoneNumberID {
		t.Fatal("ids must depend on the seed only")
	}
	if o := SimulatedMetaWorld("tenant-b", "Dhaka Threads Ltd."); o.Pages[0].ID == w.Pages[0].ID {
		t.Fatal("two workspaces share a simulated page")
	}
	for _, p := range w.Pages {
		if !ValidMetaID(p.ID) || !strings.Contains(p.Name, "TEST") {
			t.Fatalf("page %+v", p)
		}
	}
	if w.Pages[0].Instagram == nil || w.Pages[0].Instagram.Username != "dhaka.threads.ltd.test" || w.Pages[1].Instagram != nil {
		t.Fatalf("instagram %+v", w.Pages)
	}
	sim := NewMetaSimulator(clock.NewFixed(metaEpoch))
	ctx := context.Background()
	code := SimMetaCode(MetaSimGrant{Kind: "facebook", Seed: "tenant-a", Shop: "Dhaka Threads Ltd.", Pages: []string{w.Pages[0].ID},
		Instagram: []string{w.Pages[0].Instagram.ID}, Nonce: "n1"})
	tok, err := sim.ExchangeCode(ctx, code, "")
	if err != nil || tok.ExpiresAt == nil || tok.ExpiresAt.Sub(metaEpoch) != 2*time.Hour {
		t.Fatalf("exchange %+v %v", tok, err)
	}
	long, _ := sim.LongLived(ctx, tok.AccessToken)
	pages, err := sim.Pages(ctx, long.AccessToken)
	if err != nil || len(pages) != 1 || pages[0].Instagram == nil || !strings.HasPrefix(pages[0].AccessToken, "SIMPAGE.") {
		t.Fatalf("pages %+v %v", pages, err)
	}
	if err := sim.SubscribePage(ctx, w.Pages[1].ID, pages[0].AccessToken, PageWebhookFields); !apperr.HasCode(err, CodeAuthFailed) {
		t.Fatalf("another page's token: %v", err)
	}
	if err := sim.SubscribePage(ctx, pages[0].ID, pages[0].AccessToken, PageWebhookFields); err != nil {
		t.Fatal(err)
	}
	if f, _ := sim.PageSubscription(ctx, pages[0].ID, pages[0].AccessToken); len(f) != len(PageWebhookFields) {
		t.Fatalf("fields %v", f)
	}
	sim.RevokeEverything()
	if info, _ := sim.DebugToken(ctx, long.AccessToken); info.Valid {
		t.Fatal("revoked token valid")
	}
	if _, err := sim.Pages(ctx, long.AccessToken); !apperr.HasCode(err, CodeAuthFailed) {
		t.Fatalf("revoked pages: %v", err)
	}
	sim.Restore()
	if _, err := sim.ExchangeCode(ctx, "AQD-real-looking", ""); !apperr.HasCode(err, CodeAuthFailed) {
		t.Fatalf("foreign code: %v", err)
	}
	// WhatsApp: the business token only reaches its own WABA and number
	n := w.Numbers[0]
	biz, _ := sim.ExchangeCode(ctx, SimMetaCode(MetaSimGrant{Kind: "whatsapp", Seed: "tenant-a", WABA: n.WABAID, Phone: n.PhoneNumberID, Nonce: "n2"}), "")
	if biz.ExpiresAt != nil {
		t.Fatal("business tokens do not expire")
	}
	info, _ := sim.DebugToken(ctx, biz.AccessToken)
	if info.Type != "SYSTEM_USER" || info.Targets("whatsapp_business_management")[0] != n.WABAID {
		t.Fatalf("business token info %+v", info)
	}
	if err := sim.RegisterPhone(ctx, w.Numbers[1].PhoneNumberID, biz.AccessToken, "123456"); !apperr.HasCode(err, CodeAuthFailed) {
		t.Fatalf("other number: %v", err)
	}
	if err := sim.SubscribeWABA(ctx, "30999", biz.AccessToken); !apperr.HasCode(err, CodeAuthFailed) {
		t.Fatalf("other WABA: %v", err)
	}
	if err := sim.RegisterPhone(ctx, n.PhoneNumberID, biz.AccessToken, "654321"); err != nil || sim.Registered(n.PhoneNumberID) != "654321" {
		t.Fatalf("register %v", err)
	}
}
