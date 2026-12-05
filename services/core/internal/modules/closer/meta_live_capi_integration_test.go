package closer_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations"
	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// --- live mode against a fake Graph API ----------------------------------------------------------------------------
//
// The fake replays the response shapes of Meta's documentation (read 2026-12-04): GET /oauth/access_token (code and
// fb_exchange_token), GET /debug_token (app token bearer), GET /me, GET /me/accounts (page tokens,
// instagram_business_account), POST /{page-id}/subscribed_apps, POST /me/messages (Send API).

const (
	liveAppID     = "1234567890123"
	liveAppSecret = "live-app-secret"
	livePage      = "102030405060708"
	liveIG        = "17841400000000001"
	livePageToken = "EAAGpage-token-live-0001"
)

type fakeGraph struct {
	t    *testing.T
	srv  *httptest.Server
	mu   sync.Mutex
	hits []*http.Request
	subs map[string]string
	sent []map[string]any
}

func proof(token string) string {
	m := hmac.New(sha256.New, []byte(liveAppSecret))
	m.Write([]byte(token))
	return hex.EncodeToString(m.Sum(nil))
}

func newFakeGraph(t *testing.T) *fakeGraph {
	f := &fakeGraph{t: t, subs: map[string]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.hits = append(f.hits, r)
		f.mu.Unlock()
		q := r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		userCall := func(tok string) bool {
			if bearer != tok || q.Get("appsecret_proof") != proof(tok) {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"message":"Invalid OAuth access token.","type":"OAuthException","code":190,"fbtrace_id":"AbC"}}`))
				return false
			}
			return true
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/v26.0/oauth/access_token":
			if q.Get("client_id") != liveAppID || q.Get("client_secret") != liveAppSecret || bearer != "" {
				t.Errorf("token exchange credentials %v", q)
			}
			switch {
			case q.Get("grant_type") == "fb_exchange_token" && q.Get("fb_exchange_token") == "EAAGuser-short":
				_, _ = w.Write([]byte(`{"access_token":"EAAGuser-long","token_type":"bearer","expires_in":5183944}`))
			case q.Get("code") == "AQD-live-code":
				_, _ = w.Write([]byte(`{"access_token":"EAAGuser-short","token_type":"bearer","expires_in":5400}`))
			case q.Get("code") == "AQD-no-messaging":
				_, _ = w.Write([]byte(`{"access_token":"EAAGuser-noperm","token_type":"bearer","expires_in":5400}`))
			default:
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"message":"This authorization code has been used.","type":"OAuthException","code":100,"error_subcode":36009,"fbtrace_id":"X"}}`))
			}
		case r.Method == "GET" && r.URL.Path == "/v26.0/debug_token":
			if bearer != liveAppID+"|"+liveAppSecret {
				t.Errorf("debug_token must use the app token, got %q", bearer)
			}
			scopes := `["pages_show_list","pages_manage_metadata","pages_messaging","pages_read_engagement","instagram_basic","instagram_manage_messages","business_management"]`
			if q.Get("input_token") == "EAAGuser-noperm" {
				scopes = `["pages_show_list"]`
			}
			_, _ = w.Write([]byte(`{"data":{"app_id":"` + liveAppID + `","type":"USER","application":"owletly","data_access_expires_at":1790000000,
				"expires_at":1790000000,"is_valid":true,"issued_at":1764800000,"scopes":` + scopes + `,
				"granular_scopes":[{"scope":"pages_show_list","target_ids":["` + livePage + `"]}],"user_id":"10220000000001"}}`))
		case r.Method == "GET" && r.URL.Path == "/v26.0/me":
			if userCall("EAAGuser-long") || bearer == "EAAGuser-long" {
				_, _ = w.Write([]byte(`{"id":"10220000000001","name":"Rahim Uddin"}`))
			}
		case r.Method == "GET" && r.URL.Path == "/v26.0/me/accounts":
			if !userCall("EAAGuser-long") {
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"access_token":"` + livePageToken + `","category":"Clothing store","category_list":[{"id":"2236","name":"Clothing store"}],
				"name":"Dhaka Threads","id":"` + livePage + `","tasks":["ANALYZE","ADVERTISE","MESSAGING","MODERATE","CREATE_CONTENT","MANAGE"],
				"instagram_business_account":{"id":"` + liveIG + `","username":"dhakathreads","name":"Dhaka Threads"}}],
				"paging":{"cursors":{"before":"QVFIUk","after":"QVFIUk"}}}`))
		case r.Method == "POST" && r.URL.Path == "/v26.0/"+livePage+"/subscribed_apps":
			if !userCall(livePageToken) {
				return
			}
			f.mu.Lock()
			f.subs[livePage] = q.Get("subscribed_fields")
			f.mu.Unlock()
			_, _ = w.Write([]byte(`{"success":true}`))
		case r.Method == "POST" && r.URL.Path == "/v26.0/me/messages":
			if !userCall(livePageToken) {
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.sent = append(f.sent, body)
			f.mu.Unlock()
			_, _ = w.Write([]byte(`{"recipient_id":"PSID-live-1","message_id":"m_live_1"}`))
		default:
			t.Errorf("unexpected Graph call %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func newLiveHarness(t *testing.T) *harness {
	t.Helper()
	mod := closer.New()
	// testkit builds a simulator hub: swap in a live one before the modules initialise (Graph calls go to the fake)
	database := testkit.NewDB(t, mod)
	d := testkit.NewDeps(t, database, testkit.WithConfig(func(c *config.Config) { c.IntegrationsMode = config.ModeLive }))
	d.Integr = integrations.NewHub(integrations.Options{Mode: config.ModeLive, Clock: d.Clock, Log: testkit.Logger()})
	testkit.InitModules(t, d)
	env := &testkit.Env{DB: database, Deps: d, Clock: testkit.Clock(d), Tenant: testkit.NewTenant(t, database), Handler: app.NewHandler(d, nil)}
	cat := newFakeCatalog()
	h := &harness{env: env, mod: mod, cat: cat, inv: &fakeInventory{out: map[uuid.UUID]bool{}}, contacts: newFakeContacts(),
		orders: newFakeOrders(cat), links: &fakeLinks{}, ctx: context.Background()}
	ports.Replace[contracts.Catalog](env.Deps.Ports, h.cat)
	ports.Replace[contracts.Inventory](env.Deps.Ports, h.inv)
	ports.Replace[contracts.Contacts](env.Deps.Ports, h.contacts)
	ports.Replace[contracts.Orders](env.Deps.Ports, h.orders)
	ports.Replace[contracts.Links](env.Deps.Ports, h.links)
	h.setSettings(t, map[string]any{"business_hours": map[string]any{"enabled": false}, "autopilot_default": false})
	return h
}

func TestMetaConnectLiveGraph(t *testing.T) {
	h := newLiveHarness(t)
	f := newFakeGraph(t)
	// owletly's Meta app is not configured yet: the live flow refuses to start
	if _, err := h.meta().StartMetaConnect(h.ctx, h.env.Tenant, contracts.MetaStartInput{Kind: "facebook"}); !apperr.HasCode(err, channel.CodeMetaNotConfigured) {
		t.Fatalf("unconfigured app: %v", err)
	}
	h.setGlobalSettings(t, map[string]any{"meta_app_id": liveAppID, "meta_app_secret": liveAppSecret, "meta_login_config_id": "987654321012",
		"graph_api_base_url": f.srv.URL})
	st, err := h.meta().StartMetaConnect(h.ctx, h.env.Tenant, contracts.MetaStartInput{Kind: "facebook", ReturnURL: consoleReturn})
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode != "live" || st.ConsentURL != "" || st.AppID != liveAppID || st.ConfigID != "987654321012" || st.GraphVersion != "v26.0" ||
		st.LoginOptions["config_id"] != "987654321012" || st.LoginOptions["response_type"] != "code" || st.LoginOptions["override_default_response_type"] != true {
		t.Fatalf("live start %+v", st)
	}
	// a login without pages_messaging is refused with the missing permissions
	if _, err := h.meta().CompleteFacebook(h.ctx, h.env.Tenant, contracts.MetaFacebookComplete{State: st.State, Code: "AQD-no-messaging"}); !apperr.HasCode(err, channel.CodeMetaDenied) {
		t.Fatalf("missing permission: %v", err)
	}
	st, _ = h.meta().StartMetaConnect(h.ctx, h.env.Tenant, contracts.MetaStartInput{Kind: "facebook"})
	res, err := h.meta().CompleteFacebook(h.ctx, h.env.Tenant, contracts.MetaFacebookComplete{State: st.State, Code: "AQD-live-code"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Assets) != 2 || res.Logins[0].ExternalID != "10220000000001" || res.Logins[0].ExpiresAt == nil {
		t.Fatalf("live connect %+v", res)
	}
	if got := f.subs[livePage]; got != strings.Join(channel.PageWebhookFields, ",") {
		t.Fatalf("subscribed_fields %q", got)
	}
	// a customer writes to the page (signed with owletly's app secret); the agent answers by hand from the inbox
	in := channel.Inbound{Kind: channel.KindMessage, Channel: "messenger", AccountID: livePage, SenderID: "PSID-live-1", MessageID: "mid.live.1",
		Text: "Hoodie ache?", Timestamp: h.env.Clock.Now()}
	body, hdr := channel.NewSimulator(ikit.Config{Name: "messenger", Clock: h.env.Clock}).InboundWebhook(in, liveAppSecret)
	rec := postHook(t, h, "/hooks/closer/meta", body, hdr)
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
	rec = h.env.Do(t, "POST", "/v1/closer/conversations/"+convs[0].ID.String()+"/messages", h.env.Token(t, "sales"), map[string]any{"text": "Ji, ache!"})
	testkit.Status(t, rec, 201)
	// the Send API call carried the sealed page token of the connected page (no pasted token anywhere)
	if len(f.sent) != 1 || f.sent[0]["recipient"].(map[string]any)["id"] != "PSID-live-1" {
		t.Fatalf("sent %+v", f.sent)
	}
	cfg, _ := h.env.Deps.Settings.Get(h.ctx, &h.env.Tenant, "closer")
	if v, ok := cfg["meta_page_access_token"]; ok && v != "" {
		t.Fatalf("a token was pasted into settings: %v", v)
	}
}

// --- Conversions API ---------------------------------------------------------------------------------------------------

func (h *harness) adsSim(t *testing.T) *ads.Simulator {
	t.Helper()
	p, err := h.env.Deps.Integr.Ads(ads.MetaName, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ads.AsSimulator(p)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func eventsNamed(evs []ads.SentEvent, name string) []ads.SentEvent {
	var out []ads.SentEvent
	for _, e := range evs {
		if e.Event.EventName == name {
			out = append(out, e)
		}
	}
	return out
}

func (h *harness) orderEvent(t *testing.T, typ string, o contracts.OrderSnapshot) {
	t.Helper()
	h.publish(t, typ, map[string]any{"order_id": o.ID, "number": o.Number, "currency": o.Currency, "total_minor": o.Totals.Total.Minor,
		"contact_id": o.ContactID, "snapshot": map[string]any{"source": o.Source}})
}

func (h *harness) capiRows(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := h.env.DB.InTenantReadTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `SELECT event_id, status FROM closer.capi_events`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, st string
			if err := rows.Scan(&id, &st); err != nil {
				return err
			}
			out[id] = st
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertHashedOnly(t *testing.T, e ads.ServerEvent) {
	t.Helper()
	u := e.UserData
	for name, vs := range map[string][]string{"em": u.Em, "ph": u.Ph, "fn": u.Fn, "ln": u.Ln, "ct": u.Ct, "zp": u.Zp, "country": u.Country, "external_id": u.ExternalID} {
		for _, v := range vs {
			if !ads.IsHashed(v) {
				t.Fatalf("user_data.%s not hashed: %q", name, v)
			}
		}
	}
	raw, _ := json.Marshal(e)
	for _, pii := range []string{"8801711", "nadia", "Nadia", "example.com", "Dhaka"} {
		if strings.Contains(string(raw), pii) {
			t.Fatalf("raw customer data %q in %s", pii, raw)
		}
	}
}

func TestCAPIEventsFromMeta(t *testing.T) {
	h := newHarness(t)
	res := h.connectFacebook(t)
	p1 := h.world().Pages[0]
	pa := assetOf(t, res, "messenger", p1.ID)
	sim := h.adsSim(t)

	// a click-to-Messenger ad starts a conversation: LeadSubmitted (business messaging, page_id + PSID)
	in, err := h.meta().SimulateMetaInbound(h.ctx, h.env.Tenant, contracts.MetaSimulatedInbound{AssetID: pa.ID, Text: "Price?", AdID: "120210000000001",
		SenderID: "PSID-capi-1"})
	if err != nil || in.ConversationID == nil {
		t.Fatalf("inbound %+v %v", in, err)
	}
	h.env.RunJobs(t)
	leads := eventsNamed(sim.Events(), ads.EventLeadSubmitted)
	if len(leads) != 1 {
		t.Fatalf("lead events %+v", sim.Events())
	}
	l := leads[0]
	if l.Event.ActionSource != "business_messaging" || l.Event.MessagingChannel != "messenger" || l.Event.UserData.PageID != p1.ID ||
		l.Event.UserData.PageScopedUserID != "PSID-capi-1" || l.TestEventCode != "TEST_OWLETLY_SIM" || !ads.ValidDatasetID(l.DatasetID) {
		t.Fatalf("lead %+v", l)
	}

	// the conversation's order is confirmed: one Purchase with hashed customer data and the order value
	contact := uuid.New()
	o := h.orders.put(contracts.OrderSnapshot{Number: "SO-2026-000901", Status: contracts.StatusReadyForDispatch, Currency: "BDT", ContactID: &contact,
		Customer:        contracts.Customer{Name: "Nadia Rahman", Phone: "+8801711000001", Email: " Nadia@Example.COM "},
		ShippingAddress: contracts.Address{Line1: "House 1", District: "Dhaka", PostCode: "1207", Country: "BD"},
		Lines:           []contracts.OrderLine{{Line: contracts.Line{SKU: "DT-HOOD-001-M-BLACK", Qty: qty.Int(1), UnitPrice: money.BDT(185000)}}},
		Totals:          contracts.OrderTotals{Total: money.BDT(191000)}, Source: contracts.OrderSource{ConversationID: in.ConversationID.String()}})
	h.orderEvent(t, closer.EvOrderPending, o) // capi_purchase_on = confirmed: placing does not count
	h.env.RunJobs(t)
	if len(eventsNamed(sim.Events(), ads.EventPurchase)) != 0 {
		t.Fatal("purchase sent on placement")
	}
	h.orderEvent(t, closer.EvOrderReady, o)
	h.env.RunJobs(t)
	ps := eventsNamed(sim.Events(), ads.EventPurchase)
	if len(ps) != 1 {
		t.Fatalf("purchases %+v", sim.Events())
	}
	p := ps[0].Event
	assertHashedOnly(t, p)
	if p.EventID != "owletly.purchase."+o.ID.String() || p.ActionSource != "business_messaging" || p.UserData.PageScopedUserID != "PSID-capi-1" ||
		p.CustomData == nil || p.CustomData.Value != "1910.00" || p.CustomData.Currency != "BDT" || p.CustomData.OrderID != "SO-2026-000901" ||
		len(p.CustomData.ContentIDs) != 1 || p.CustomData.NumItems != 1 {
		t.Fatalf("purchase %+v / %+v", p, p.CustomData)
	}
	if p.UserData.Ph[0] != ads.Hash("8801711000001") || p.UserData.Em[0] != ads.Hash("nadia@example.com") || p.UserData.Fn[0] != ads.Hash("nadia") ||
		p.UserData.Ln[0] != ads.Hash("rahman") || p.UserData.Ct[0] != ads.Hash("dhaka") || p.UserData.Country[0] != ads.Hash("bd") ||
		p.UserData.ExternalID[0] != ads.Hash(contact.String()) {
		t.Fatalf("hashing %+v", p.UserData)
	}
	// the same event again is recorded once; a resend reaches Meta again and Meta deduplicates it
	h.orderEvent(t, closer.EvOrderReady, o)
	h.env.RunJobs(t)
	if n := len(eventsNamed(sim.Events(), ads.EventPurchase)); n != 1 {
		t.Fatalf("duplicate purchase %d", n)
	}
	out, err := h.action(t, closer.ActionCAPIResend, map[string]any{"order_id": o.ID.String()})
	if err != nil || out.(closer.CAPIResendResult).Queued != 1 {
		t.Fatalf("resend %+v %v", out, err)
	}
	h.env.RunJobs(t)
	ps = eventsNamed(sim.Events(), ads.EventPurchase)
	if len(ps) != 2 || !ps[1].Duplicate || h.capiRows(t)["owletly.purchase."+o.ID.String()] != "sent" {
		t.Fatalf("resend dedup %+v", ps)
	}

	// consent: an order that did not come from Meta is not sent (meta_sources), a marketplace order never is
	plain := h.orders.put(contracts.OrderSnapshot{Number: "SO-2", Currency: "BDT", Customer: contracts.Customer{Phone: "+8801711000002"},
		Totals: contracts.OrderTotals{Total: money.BDT(50000)}})
	market := h.orders.put(contracts.OrderSnapshot{Number: "SO-3", Currency: "BDT", Customer: contracts.Customer{Phone: "+8801711000003"},
		Totals: contracts.OrderTotals{Total: money.BDT(70000)}, Source: contracts.OrderSource{AdID: "1202", Marketplace: &contracts.MarketplaceRef{Platform: "daraz"}}})
	h.orderEvent(t, closer.EvOrderReady, plain)
	h.orderEvent(t, closer.EvOrderReady, market)
	h.env.RunJobs(t)
	rows := h.capiRows(t)
	if _, ok := rows["owletly.purchase."+plain.ID.String()]; ok {
		t.Fatal("a non-Meta order was queued under meta_sources")
	}
	// all_orders: the plain order goes out as system_generated to the page's dataset; the marketplace one still not
	h.setSettings(t, map[string]any{"capi_mode": "all_orders"})
	h.orderEvent(t, closer.EvOrderReady, plain)
	h.orderEvent(t, closer.EvOrderReady, market)
	h.env.RunJobs(t)
	rows = h.capiRows(t)
	if rows["owletly.purchase."+plain.ID.String()] != "sent" {
		t.Fatalf("all_orders %v", rows)
	}
	if _, ok := rows["owletly.purchase."+market.ID.String()]; ok {
		t.Fatal("a marketplace order was queued")
	}
	sys := eventsNamed(sim.Events(), ads.EventPurchase)
	if last := sys[len(sys)-1].Event; last.ActionSource != "system_generated" || last.MessagingChannel != "" || last.UserData.PageScopedUserID != "" {
		t.Fatalf("system event %+v", last)
	}

	// a Meta outage: the event stays pending and is retried
	ad := h.orders.put(contracts.OrderSnapshot{Number: "SO-4", Currency: "BDT", Customer: contracts.Customer{Phone: "01711000004"},
		Totals: contracts.OrderTotals{Total: money.BDT(30000)}, Source: contracts.OrderSource{AdID: "120210000000002"}})
	sim.FailWith("events", ikit.Unavailable("meta", errors.New("HTTP 503")))
	h.orderEvent(t, closer.EvOrderReady, ad)
	h.env.RunJobs(t)
	if st := h.capiRows(t)["owletly.purchase."+ad.ID.String()]; st != "pending" {
		t.Fatalf("outage status %q", st)
	}
	sim.FailWith("events", nil)
	h.env.Clock.Advance(2 * time.Hour)
	h.env.RunJobs(t)
	if st := h.capiRows(t)["owletly.purchase."+ad.ID.String()]; st != "sent" {
		t.Fatalf("after retry %q", st)
	}
	last := eventsNamed(sim.Events(), ads.EventPurchase)
	if ph := last[len(last)-1].Event.UserData.Ph; len(ph) != 1 || ph[0] != ads.Hash("8801711000004") {
		t.Fatalf("national number not normalised with 880: %v", ph)
	}

	// capi_mode off: nothing is queued; the ops flag off: nothing either
	h.setSettings(t, map[string]any{"capi_mode": "off"})
	off := h.orders.put(contracts.OrderSnapshot{Number: "SO-5", Currency: "BDT", Totals: contracts.OrderTotals{Total: money.BDT(1000)},
		Source: contracts.OrderSource{AdID: "1"}})
	h.orderEvent(t, closer.EvOrderReady, off)
	h.env.RunJobs(t)
	if _, ok := h.capiRows(t)["owletly.purchase."+off.ID.String()]; ok {
		t.Fatal("queued with capi_mode off")
	}
	st, _ := h.meta().MetaStatus(h.ctx, h.env.Tenant)
	if st.CAPI.Enabled || st.CAPI.Mode != "off" || st.CAPI.Sent24h < 3 {
		t.Fatalf("capi status %+v", st.CAPI)
	}
}
