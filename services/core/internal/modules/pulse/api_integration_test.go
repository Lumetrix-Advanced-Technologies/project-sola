package pulse_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/modules/pulse"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func (h *harness) pulseModule() module.Module {
	h.t.Helper()
	for _, m := range h.env.Deps.Platform.Registry.Modules() {
		if m.Manifest().ID == pulse.ModuleID {
			return m
		}
	}
	h.t.Fatal("pulse not registered")
	return nil
}

// The manifest is what ops renders and enforces: its settings must validate their own defaults, every action input
// must compile, every published event must be in the catalog and every subscription must be declared as consumed.
func TestManifestIsConsistent(t *testing.T) {
	h := newHarness(t)
	mf := h.pulseModule().Manifest()
	sch, err := jsonschemax.Compile("pulse settings", mf.Settings.Schema)
	if err != nil {
		t.Fatalf("settings schema does not compile: %v", err)
	}
	if err := sch.Validate(mf.Settings.Defaults); err != nil {
		t.Fatalf("defaults violate the schema: %v", err)
	}
	// the spec's defaults
	d := mf.Settings.Defaults
	if d["cod_fee_bps"] != 100 || d["packaging_cost_minor"] != 2000 || d["attribution_window_days"] != 7 || d["attribution_model"] != "last_touch" || d["ads_sync_interval_minutes"] != 60 {
		t.Fatalf("spec defaults changed: %v", d)
	}
	for _, k := range []string{"meta_ads_access_token", "ad_account_ids"} {
		if _, ok := d[k]; !ok {
			t.Errorf("missing setting %s", k)
		}
	}
	// a setting outside the schema is rejected
	if err := sch.Validate(map[string]any{"nope": 1}); err == nil {
		t.Error("unknown settings keys must be rejected")
	}
	if err := sch.Validate(map[string]any{"cod_fee_bps": -1}); err == nil {
		t.Error("negative cod_fee_bps must be rejected")
	}
	// what the ops console writes is validated by the schema alone, so the schema must refuse every value the
	// module would later reject
	for name, bad := range map[string]map[string]any{
		"account id with a space": {"ad_account_ids": []any{"act 123"}},
		"short account id":        {"ad_account_ids": []any{"ab"}},
		"plain http graph base":   {"meta_graph_api_base": "http://graph.example.com"},
		"graph base with a query": {"meta_graph_api_base": "https://graph.example.com?x=1 y"},
		"lowercase currency":      {"reporting_currency": "bdt"},
		"unknown model":           {"attribution_model": "linear"},
	} {
		if err := sch.Validate(bad); err == nil {
			t.Errorf("schema accepts %s", name)
		}
	}
	for name, ok := range map[string]map[string]any{
		"live base":       {"meta_graph_api_base": "https://graph.facebook.com"},
		"loopback mock":   {"meta_graph_api_base": "http://127.0.0.1:9999/graph"},
		"numeric account": {"ad_account_ids": []any{"act_1234567890"}},
	} {
		if err := sch.Validate(ok); err != nil {
			t.Errorf("schema rejects %s: %v", name, err)
		}
	}
	keys := map[string]bool{}
	for _, p := range mf.Permissions {
		keys[p.Key] = true
		if !strings.HasPrefix(p.Key, "pulse.") {
			t.Errorf("permission %q outside the pulse namespace", p.Key)
		}
	}
	if !keys["pulse.read"] || !keys["pulse.settings.manage"] {
		t.Errorf("permissions %v", keys)
	}
	flags := map[string]bool{}
	for _, f := range mf.Flags {
		flags[f.Key] = true
	}
	if !flags["pulse.ads_sync"] || !flags["pulse.profit_dashboard"] {
		t.Errorf("flags %v", flags)
	}
	actions := map[string]bool{}
	for _, a := range mf.Actions {
		actions[a.Key] = true
		if a.Scope != module.ScopeTenant {
			t.Errorf("action %s scope %s", a.Key, a.Scope)
		}
		if _, err := jsonschemax.Compile(a.Key, a.InputSchema); err != nil {
			t.Errorf("action %s input schema: %v", a.Key, err)
		}
	}
	for _, k := range []string{"pulse.sync_ads_now", "pulse.rebuild_economics", "pulse.recompute_kpis"} {
		if !actions[k] {
			t.Errorf("missing action %s", k)
		}
	}
	// action inputs validate what ops will send
	for _, a := range mf.Actions {
		s := jsonschemax.MustCompile(a.Key, a.InputSchema)
		if err := s.ValidateJSON([]byte(`{}`)); err != nil {
			t.Errorf("%s rejects an empty input: %v", a.Key, err)
		}
		if err := s.ValidateJSON([]byte(`{"surprise": true}`)); err == nil {
			t.Errorf("%s accepts unknown fields", a.Key)
		}
	}
	if err := jsonschemax.MustCompile("rebuild", mfAction(mf, "pulse.rebuild_economics").InputSchema).ValidateJSON([]byte(`{"from":"2026-01-01","to":"2026-02-01"}`)); err != nil {
		t.Errorf("rebuild input: %v", err)
	}
	if err := jsonschemax.MustCompile("rebuild", mfAction(mf, "pulse.rebuild_economics").InputSchema).ValidateJSON([]byte(`{"from":"yesterday"}`)); err == nil {
		t.Error("rebuild accepts a bad date")
	}
	// published events: valid names, documented in the catalog
	catalog, _ := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", "kb", "architecture", "event-catalog.md"))
	for _, e := range mf.Publishes {
		if !events.ValidType(e) || !strings.HasPrefix(e, "pulse.") {
			t.Errorf("published event %q", e)
		}
		if len(catalog) > 0 && !strings.Contains(string(catalog), "`"+e+"`") {
			t.Errorf("published event %s is not in the event catalog", e)
		}
	}
	if len(mf.Publishes) != 4 {
		t.Errorf("publishes %v", mf.Publishes)
	}
	// every subscription type is declared as consumed, every consumed type has a subscription, handler names are unique
	subs := h.pulseModule().(module.Subscriber).Subscriptions()
	consumed := map[string]bool{}
	for _, c := range mf.Consumes {
		consumed[c] = true
		if !events.ValidType(c) {
			t.Errorf("consumed event %q", c)
		}
	}
	covered, names := map[string]bool{}, map[string]bool{}
	for _, s := range subs {
		if names[s.Name] {
			t.Errorf("duplicate subscription %s", s.Name)
		}
		names[s.Name] = true
		for _, typ := range s.Types {
			covered[typ] = true
			if !consumed[typ] {
				t.Errorf("subscription %s consumes %s which is not in Manifest.Consumes", s.Name, typ)
			}
		}
	}
	for c := range consumed {
		if !covered[c] {
			t.Errorf("Manifest.Consumes lists %s but nothing subscribes to it", c)
		}
	}
	for _, want := range []string{"sales.order.pending_verification", "sales.order.delivered", "closer.conversation.attributed", "shield.parcel.delivered",
		"shield.parcel.returned", "shield.advance_fee.paid", "stock.move.completed"} {
		if !consumed[want] {
			t.Errorf("pulse must consume %s", want)
		}
	}
	// consumed events belong to other teams' catalog rows: a gap is reported (closer.conversation.attributed and
	// shield.parcel.delivered were still missing from the catalog when pulse was written), not a pulse failure
	for c := range consumed {
		if len(catalog) > 0 && !strings.Contains(string(catalog), "`"+c+"`") {
			t.Logf("catalog gap: consumed event %s has no row in kb/architecture/event-catalog.md", c)
		}
	}
	if mf.DependsOn == nil || !slices.Contains(mf.DependsOn, "sales") {
		t.Errorf("DependsOn %v", mf.DependsOn)
	}
}

func mfAction(mf module.Manifest, key string) module.ActionSpec {
	for _, a := range mf.Actions {
		if a.Key == key {
			return a
		}
	}
	return module.ActionSpec{}
}

// Every route pulse mounts is behind authentication and a declared permission: the walk of the real router must
// match the expected table, so a new unprotected route cannot slip in unnoticed.
func TestEveryRouteIsProtected(t *testing.T) {
	h := newHarness(t)
	want := map[string]string{
		"GET /v1/pulse/overview": "read", "GET /v1/pulse/campaigns": "read", "GET /v1/pulse/campaigns/{id}": "read", "GET /v1/pulse/funnel": "read",
		"GET /v1/pulse/channels": "read", "GET /v1/pulse/orders": "read", "GET /v1/pulse/orders/{id}/economics": "read", "GET /v1/pulse/alerts": "read",
		"GET /v1/pulse/ad-accounts": "read", "GET /v1/pulse/sync-runs": "read", "GET /v1/pulse/settings": "read",
		"POST /v1/pulse/ad-accounts": "manage", "POST /v1/pulse/ad-accounts/{id}/sync": "manage", "DELETE /v1/pulse/ad-accounts/{id}": "manage",
		"PUT /v1/pulse/settings": "manage",
	}
	routes, ok := h.env.Handler.(chi.Routes)
	if !ok {
		t.Fatalf("router is %T", h.env.Handler)
	}
	got := map[string]bool{}
	_ = chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if strings.HasPrefix(route, "/v1/pulse") {
			got[method+" "+strings.TrimSuffix(route, "/")] = true
		}
		return nil
	})
	for r := range got {
		if _, ok := want[r]; !ok {
			t.Errorf("unexpected route %s (add it to the protection table)", r)
		}
	}
	for r, kind := range want {
		if !got[r] {
			t.Errorf("route %s is not mounted", r)
			continue
		}
		method, path, _ := strings.Cut(r, " ")
		path = strings.NewReplacer("{id}", uuid.NewString()).Replace(path)
		// no credential → 401
		if rec := h.env.Do(t, method, path, "", nil); rec.Code != 401 {
			t.Errorf("%s without a token: %d", r, rec.Code)
		}
		// a user of another tenant without the role → still scoped; a role lacking the permission → 403 on manage routes
		viewer := h.env.Token(t, "viewer")
		rec := h.env.Do(t, method, path, viewer, map[string]any{})
		switch kind {
		case "manage":
			if rec.Code != 403 {
				t.Errorf("%s as viewer: %d (want 403)", r, rec.Code)
			}
		case "read":
			if rec.Code == 401 || rec.Code == 403 {
				t.Errorf("%s as viewer: %d (read access expected)", r, rec.Code)
			}
		}
	}
}

// Roles: marketer manages pulse, sales/viewer only read, accountant reads; owner everything.
func TestRoles(t *testing.T) {
	h := newHarness(t)
	for role, canManage := range map[string]bool{"owner": true, "admin": true, "marketer": true, "sales": false, "accountant": false, "warehouse": false, "viewer": false} {
		tok := h.env.Token(t, role)
		if rec := h.env.Do(t, "GET", "/v1/pulse/overview", tok, nil); rec.Code != 200 {
			t.Errorf("%s cannot read: %d", role, rec.Code)
		}
		rec := h.env.Do(t, "PUT", "/v1/pulse/settings", tok, map[string]any{"cod_fee_bps": 120})
		if canManage && rec.Code != 200 || !canManage && rec.Code != 403 {
			t.Errorf("%s PUT settings: %d (manage=%v) %s", role, rec.Code, canManage, rec.Body.String())
		}
	}
	if !rbac.IsReadOnly("pulse.read") || rbac.IsReadOnly("pulse.settings.manage") {
		t.Error("rbac read classification")
	}
}

// A second tenant sees none of the first tenant's data (forced RLS), through the API and the raw tables.
func TestTenantIsolation(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(3, 0), 100000, 0, 30000)
	o.AdRef = "ad-1"
	h.place(o)
	h.deliver(o, 6000)
	other := testkit.NewTenant(t, h.env.DB)
	tok := h.env.TokenFor(t, other, uuid.New(), "owner")
	if rec := h.env.Do(t, "GET", "/v1/pulse/orders/"+o.ID.String()+"/economics", tok, nil); rec.Code != 404 {
		t.Fatalf("other tenant reads the order: %d", rec.Code)
	}
	ov := decode[overview](t, h.env.Do(t, "GET", "/v1/pulse/overview?from="+h.day(10)+"&to="+h.day(0), tok, nil), 200)
	if ov.Totals.Orders != 0 || ov.Totals.Profit.NetProfitMinor != 0 {
		t.Fatalf("other tenant sees %+v", ov.Totals)
	}
	// without a tenant context the tables are empty to the runtime role
	var n int
	if err := h.env.DB.Pool().QueryRow(context.Background(), `SELECT count(*) FROM pulse.order_economics`).Scan(&n); err == nil && n != 0 {
		t.Fatalf("runtime pool read %d rows outside a tenant transaction", n)
	}
	// events of the other tenant never touch ours
	h.emitFor(other, "sales.order.created", uuid.NewString(), map[string]any{"order_id": uuid.New(), "to_status": "draft", "total_minor": 5, "created_at": h.at(1, 0)}, h.at(1, 0))
	if got := h.overview(h.day(10), h.day(0)); got.Totals.Orders != 1 {
		t.Fatalf("tenant data mixed: %+v", got.Totals)
	}
}

// Overview: zero-filled series, previous period, profit flag, delivery rate and RTO rate.
func TestOverviewTilesSeriesAndFlag(t *testing.T) {
	h := newHarness(t)
	for i := 0; i < 3; i++ {
		o := newOrder(h.at(5, i*5), 100000, 0, 30000)
		h.place(o)
		h.deliver(o, 6000)
	}
	r := newOrder(h.at(5, 30), 100000, 0, 30000)
	h.place(r)
	h.refuse(r, 6000, 3000)
	cancelled := newOrder(h.at(4, 0), 50000, 0, 10000)
	h.place(cancelled)
	h.status(cancelled, "cancelled", h.at(4, 10), nil)

	ov := h.overview(h.day(9), h.day(0))
	if len(ov.Series) != 10 || ov.Series[0].Date != h.day(9) || ov.Series[9].Date != h.day(0) {
		t.Fatalf("series: %d points, %v..%v", len(ov.Series), ov.Series[0].Date, ov.Series[len(ov.Series)-1].Date)
	}
	tt := ov.Totals
	if tt.Orders != 5 || tt.Delivered != 3 || tt.Refused != 1 || tt.Cancelled != 1 || tt.DeliveryRateBP != 7500 {
		t.Fatalf("tiles: %+v", tt)
	}
	// net revenue 3 × 100000; cogs 3 × 30000; courier 4 × 6000; rto 3000; cod fee 3 × 1000; packaging 4 × 2000
	p := tt.Profit
	if p == nil || p.NetRevenueMinor != 300000 || p.COGSMinor != 90000 || p.ShippingMinor != 24000 || p.RTOCostMinor != 3000 || p.FeesMinor != 3000 ||
		p.PackagingMinor != 8000 || p.NetProfitMinor != 300000-90000-24000-3000-3000-8000 {
		t.Fatalf("profit tiles: %+v", p)
	}
	h.assertProfitInvariant()

	// flag off: marketing numbers stay, every profit field disappears and the profit endpoints refuse
	if err := h.env.Deps.Flags.Set(context.Background(), &h.tid, "pulse.profit_dashboard", false, "test"); err != nil {
		t.Fatal(err)
	}
	off := h.overview(h.day(9), h.day(0))
	if off.Totals.Profit != nil || off.Series[5].Profit != nil || off.Totals.Orders != 5 {
		t.Fatalf("profit leaked with the flag off: %+v", off.Totals)
	}
	if rec := h.get("/orders/" + r.ID.String() + "/economics"); rec.Code != 403 || !strings.Contains(rec.Body.String(), "feature_disabled") {
		t.Fatalf("economics with the flag off: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.get("/orders"); rec.Code != 403 {
		t.Fatalf("orders list with the flag off: %d", rec.Code)
	}
	camp := decode[campaignsResp](t, h.get("/campaigns?from="+h.day(9)+"&to="+h.day(0)), 200)
	if len(camp.Data) != 0 {
		t.Fatalf("campaigns: %+v", camp.Data)
	}
}

// The previous period is the equally long range right before the requested one.
func TestOverviewPreviousPeriod(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(12, 0), 100000, 0, 30000)
	h.place(o)
	h.deliver(o, 6000)
	ov := decode[struct {
		Totals struct {
			Orders int `json:"orders"`
		} `json:"totals"`
		Previous struct {
			Orders int `json:"orders"`
		} `json:"previous_totals"`
		PRange struct {
			From string `json:"from"`
			To   string `json:"to"`
		} `json:"previous_range"`
	}](t, h.get("/overview?from="+h.day(9)+"&to="+h.day(0)), 200)
	if ov.Totals.Orders != 0 || ov.Previous.Orders != 1 || ov.PRange.From != h.day(19) || ov.PRange.To != h.day(10) {
		t.Fatalf("%+v", ov)
	}
	if rec := h.get("/overview?from=2026-02-01&to=2026-01-01"); rec.Code != 400 {
		t.Fatalf("reversed range: %d", rec.Code)
	}
	if rec := h.get("/overview?from=garbage"); rec.Code != 400 {
		t.Fatalf("garbage date: %d", rec.Code)
	}
}

func TestFunnelAndChannels(t *testing.T) {
	h := newHarness(t)
	contact := uuid.New()
	for i := 0; i < 10; i++ {
		h.conversationStarted(uuid.New(), contact, h.at(4, i), "", "", false)
	}
	for i := 0; i < 5; i++ { // five checkout links, three opened, one not for an order
		jti := uuid.New()
		h.emit("checkout.link.issued", jti.String(), map[string]any{"jti": jti, "purpose": "order", "channel": "messenger", "contact_id": contact}, h.at(4, 20+i))
		if i < 3 {
			h.emit("checkout.link.opened", jti.String(), map[string]any{"jti": jti, "purpose": "order", "opened_at": h.at(4, 30+i)}, h.at(4, 30+i))
		}
	}
	adv := uuid.New() // an advance-fee link is not a cart
	h.emit("checkout.link.issued", adv.String(), map[string]any{"jti": adv, "purpose": "advance_fee"}, h.at(4, 40))
	mk := func(minute int, channel string) *order {
		o := newOrder(h.at(4, 60+minute), 100000, 0, 30000)
		o.Channel = channel
		return o
	}
	d1, d2, ref, vf, canc, draft := mk(0, "messenger"), mk(1, "whatsapp"), mk(2, "messenger"), mk(3, "instagram"), mk(4, "messenger"), mk(5, "web")
	for _, o := range []*order{d1, d2} {
		h.place(o)
		h.deliver(o, 6000)
	}
	h.place(ref)
	h.refuse(ref, 6000, 3000)
	h.place(vf) // verified but not dispatched
	h.status(vf, "ready_for_dispatch", h.at(4, 120), nil)
	h.place(canc)
	h.status(canc, "cancelled", h.at(4, 130), nil)
	h.status(draft, "created", draft.CreatedAt, nil)

	f := decode[struct {
		Steps []struct {
			Key          string `json:"key"`
			Count        int    `json:"count"`
			RateBP       int64  `json:"rate_bp"`
			CumulativeBP int64  `json:"cumulative_bp"`
		} `json:"steps"`
		CartsOpened int   `json:"carts_opened"`
		Cancelled   int   `json:"cancelled"`
		Refused     int   `json:"refused"`
		InFlight    int   `json:"in_flight"`
		DeliveryBP  int64 `json:"delivery_rate_bp"`
	}](t, h.get("/funnel?from="+h.day(9)+"&to="+h.day(0)), 200)
	counts := map[string]int{}
	for _, s := range f.Steps {
		counts[s.Key] = s.Count
	}
	want := map[string]int{"conversations": 10, "carts": 5, "orders": 6, "confirmed": 5, "verified": 4, "dispatched": 3, "delivered": 2}
	for k, v := range want {
		if counts[k] != v {
			t.Errorf("funnel %s = %d, want %d (%v)", k, counts[k], v, counts)
		}
	}
	if f.CartsOpened != 3 || f.Cancelled != 1 || f.Refused != 1 || f.InFlight != 1 || f.DeliveryBP != 6667 {
		t.Errorf("funnel extras: %+v", f)
	}
	if f.Steps[1].RateBP != 5000 || f.Steps[0].RateBP != 10000 || f.Steps[6].CumulativeBP != 2000 {
		t.Errorf("funnel rates: %+v", f.Steps)
	}

	ch := decode[struct {
		Data []struct {
			Channel        string `json:"channel"`
			Orders         int    `json:"orders"`
			Delivered      int    `json:"delivered"`
			Refused        int    `json:"refused"`
			Cancelled      int    `json:"cancelled"`
			ShareBP        int64  `json:"share_bp"`
			DeliveryRateBP int64  `json:"delivery_rate_bp"`
		} `json:"data"`
	}](t, h.get("/channels?from="+h.day(9)+"&to="+h.day(0)), 200)
	got := map[string][2]int{}
	for _, c := range ch.Data {
		got[c.Channel] = [2]int{c.Orders, c.Delivered}
	}
	if got["messenger"] != [2]int{2, 1} || got["whatsapp"] != [2]int{1, 1} || got["instagram"] != [2]int{1, 0} || len(got) != 3 {
		t.Fatalf("channels: %+v", ch.Data)
	}
	if ch.Data[0].Channel != "messenger" || ch.Data[0].ShareBP != 5000 || ch.Data[0].Refused != 1 || ch.Data[0].Cancelled != 1 {
		t.Fatalf("channels: %+v", ch.Data[0])
	}
}

func TestOrdersListPagination(t *testing.T) {
	h := newHarness(t)
	var all []*order
	for i := 0; i < 5; i++ {
		o := newOrder(h.at(3, i*10), 100000+int64(i), 0, 30000)
		if i%2 == 0 {
			o.Channel = "web"
		}
		h.place(o)
		all = append(all, o)
	}
	type page struct {
		Data []struct {
			OrderID uuid.UUID `json:"order_id"`
			Status  string    `json:"status"`
		} `json:"data"`
		Next *string `json:"next_cursor"`
	}
	p1 := decode[page](t, h.get("/orders?from="+h.day(9)+"&to="+h.day(0)+"&limit=2"), 200)
	if len(p1.Data) != 2 || p1.Next == nil || p1.Data[0].OrderID != all[4].ID {
		t.Fatalf("page 1: %+v", p1)
	}
	p2 := decode[page](t, h.get("/orders?from="+h.day(9)+"&to="+h.day(0)+"&limit=2&cursor="+*p1.Next), 200)
	p3 := decode[page](t, h.get("/orders?from="+h.day(9)+"&to="+h.day(0)+"&limit=2&cursor="+*p2.Next), 200)
	if len(p2.Data) != 2 || len(p3.Data) != 1 || p3.Next != nil || p2.Data[0].OrderID != all[2].ID || p3.Data[0].OrderID != all[0].ID {
		t.Fatalf("pages: %+v / %+v", p2, p3)
	}
	web := decode[page](t, h.get("/orders?from="+h.day(9)+"&to="+h.day(0)+"&channel=web"), 200)
	if len(web.Data) != 3 {
		t.Fatalf("channel filter: %+v", web)
	}
	if rec := h.get("/orders?cursor=garbage"); rec.Code != 400 {
		t.Fatalf("bad cursor: %d", rec.Code)
	}
}

// The settings API: effective values with secrets masked, partial updates validated, secrets write-only, the
// graph base operator-only.
func TestSettingsAPI(t *testing.T) {
	h := newHarness(t)
	type view struct {
		Settings       map[string]any  `json:"settings"`
		SecretsSet     map[string]bool `json:"secrets_set"`
		OverriddenKeys []string        `json:"overridden_keys"`
	}
	v := decode[view](t, h.call("PUT", "/settings", map[string]any{"cod_fee_bps": 250, "meta_ads_access_token": "EAAB-super-secret-9876", "ad_account_ids": []string{"act_123456"}}), 200)
	if v.Settings["cod_fee_bps"] != float64(250) || v.Settings["meta_ads_access_token"] == "EAAB-super-secret-9876" || !v.SecretsSet["meta_ads_access_token"] ||
		!slices.Contains(v.OverriddenKeys, "cod_fee_bps") {
		t.Fatalf("after update: %+v", v)
	}
	masked := v.Settings["meta_ads_access_token"].(string)
	// echoing the masked token back keeps the stored secret
	decode[view](t, h.call("PUT", "/settings", map[string]any{"meta_ads_access_token": masked, "packaging_cost_minor": 2500}), 200)
	eff, _ := h.env.Deps.Settings.Effective(context.Background(), h.tid, "pulse")
	if eff["meta_ads_access_token"] != "EAAB-super-secret-9876" || eff["packaging_cost_minor"] != float64(2500) {
		t.Fatalf("stored settings: %v / %v", eff["meta_ads_access_token"], eff["packaging_cost_minor"])
	}
	// an empty string clears; null removes the override
	v = decode[view](t, h.call("PUT", "/settings", map[string]any{"meta_ads_access_token": "", "cod_fee_bps": nil}), 200)
	if v.SecretsSet["meta_ads_access_token"] || v.Settings["cod_fee_bps"] != float64(100) {
		t.Fatalf("clear / reset: %+v", v)
	}
	for name, body := range map[string]map[string]any{
		"out of range":        {"cod_fee_bps": 99999},
		"unknown key":         {"made_up": 1},
		"bad model":           {"attribution_model": "linear"},
		"lookback>backfill":   {"ads_lookback_days": 30, "ads_backfill_days": 10},
		"bad account id":      {"ad_account_ids": []string{"not valid"}},
		"bad currency":        {"reporting_currency": "taka"},
		"bad fx":              {"fx_rates": map[string]any{"USD": "abc"}},
		"empty":               {},
		"operator only field": {"meta_graph_api_base": "https://graph.example.com"},
	} {
		rec := h.call("PUT", "/settings", body)
		want := 400
		if name == "operator only field" {
			want = 403
		}
		if rec.Code != want && !(rec.Code == 422 && want == 400) {
			t.Errorf("%s: status %d (want %d) %s", name, rec.Code, want, rec.Body.String())
		}
	}
	// the secret never appears in any response body
	if body := h.get("/settings").Body.String(); strings.Contains(body, "super-secret") {
		t.Fatal("secret leaked from GET /settings")
	}
	// the change is audited without values
	if n := h.sqlIntPlatform(`SELECT count(*) FROM platform.audit_log WHERE action = 'pulse.settings.updated' AND after::text NOT LIKE '%super-secret%'`); n == 0 {
		t.Fatal("settings change not audited (or the audit entry contains the secret)")
	}
}

func (h *harness) sqlIntPlatform(q string, args ...any) int64 {
	h.t.Helper()
	var n int64
	if err := h.env.Deps.DB.InPlatformReadTx(context.Background(), func(tx pgxTx) error { return tx.QueryRow(context.Background(), q, args...).Scan(&n) }); err != nil {
		h.t.Fatalf("sql %q: %v", q, err)
	}
	return n
}

// Changing the cost model changes nothing until the economics are rebuilt; the action applies it everywhere.
func TestRebuildEconomicsAppliesNewSettings(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 100000, 0, 30000)
	h.place(o)
	h.deliver(o, 6000)
	if e := h.econ(o); e.CODFeeMinor != 1000 || e.PackagingMinor != 2000 {
		t.Fatalf("before: %+v", e)
	}
	h.setSettings(map[string]any{"cod_fee_bps": 300, "packaging_cost_minor": 3500})
	if e := h.econ(o); e.CODFeeMinor != 1000 {
		t.Fatalf("settings must not rewrite history by themselves: %+v", e)
	}
	out, err := h.runAction("pulse.rebuild_economics", map[string]any{"from": h.day(10), "to": h.day(0)})
	if err != nil {
		t.Fatal(err)
	}
	if res := out.(pulse.RebuildResult); res.Orders != 1 {
		t.Fatalf("rebuild result: %+v", res)
	}
	e := h.econ(o)
	if e.CODFeeMinor != 3000 || e.PackagingMinor != 3500 || e.NetProfitMinor != 100000-30000-6000-3000-3500 {
		t.Fatalf("after rebuild: %+v", e)
	}
	if ov := h.overview(h.day(10), h.day(0)); ov.Totals.Profit.PackagingMinor != 3500 || ov.Totals.Profit.FeesMinor != 3000 {
		t.Fatalf("KPIs not rebuilt: %+v", ov.Totals.Profit)
	}
	h.assertProfitInvariant()
	// a range excluding the order leaves it alone
	h.setSettings(map[string]any{"packaging_cost_minor": 9000})
	if _, err := h.runAction("pulse.rebuild_economics", map[string]any{"from": h.day(40), "to": h.day(30)}); err != nil {
		t.Fatal(err)
	}
	if e := h.econ(o); e.PackagingMinor != 3500 {
		t.Fatalf("rebuild outside the range changed the order: %+v", e)
	}
	if _, err := h.runAction("pulse.rebuild_economics", map[string]any{"from": "2026-02-01", "to": "2026-01-01"}); err == nil {
		t.Fatal("reversed range accepted")
	}
}

func TestRecomputeKPIsAndUnknownAction(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(5, 0), 100000, 0, 30000)
	h.place(o)
	h.deliver(o, 6000)
	// corrupt a KPI row, then recompute from the order facts
	if err := h.env.Deps.DB.InTenantTx(context.Background(), h.tid, func(tx pgxTx) error {
		_, err := tx.Exec(context.Background(), `UPDATE pulse.daily_kpis SET net_profit_minor = 1, gmv_minor = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	h.overview(h.day(9), h.day(0))
	out, err := h.runAction("pulse.recompute_kpis", map[string]any{"from": h.day(9), "to": h.day(0)})
	if err != nil {
		t.Fatal(err)
	}
	if res := out.(pulse.RecomputeResult); res.Days != 10 {
		t.Fatalf("recompute: %+v", res)
	}
	h.assertProfitInvariant()
	if ov := h.overview(h.day(9), h.day(0)); ov.Totals.GMVMinor != 100000 {
		t.Fatalf("gmv %d", ov.Totals.GMVMinor)
	}
	if _, err := h.runAction("pulse.no_such_action", nil); err == nil {
		t.Fatal("unknown action accepted")
	}
}

// pulse.sync_ads_now: all accounts, optional days override, refused with the flag off.
func TestSyncAdsAction(t *testing.T) {
	h := newHarness(t)
	h.connect("act_a")
	h.connect("act_b")
	h.simulator().SetSpend("act_a", []ads.SpendRow{row(h.day(1), "ca", "aa", 1000)})
	h.simulator().SetSpend("act_b", []ads.SpendRow{row(h.day(1), "cb", "ab", 2000)})
	out, err := h.runAction("pulse.sync_ads_now", map[string]any{"days": 5})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(map[string]any)
	if m["accounts"] != 2 || m["ok"] != 2 || m["failed"] != 0 {
		t.Fatalf("result: %+v", m)
	}
	if n := h.sqlInt(`SELECT sum(spend_base_minor) FROM pulse.ad_spend_daily`); n != 3000 {
		t.Fatalf("spend %d", n)
	}
	q := h.simulator().Queries()
	if len(q) == 0 || !strings.Contains(q[len(q)-1], ":"+h.day(4)+":") {
		t.Fatalf("days override ignored: %v", q)
	}
	if err := h.env.Deps.Flags.Set(context.Background(), &h.tid, "pulse.ads_sync", false, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.runAction("pulse.sync_ads_now", nil); err == nil {
		t.Fatal("sync allowed with the flag off")
	}
}

// Alerts: negative profit, low ROAS and spend spikes are raised once per day and published.
func TestAlerts(t *testing.T) {
	h := newHarness(t)
	acct := h.connect("act_test")
	var rows []ads.SpendRow
	for i := 8; i >= 2; i-- { // a quiet week: 10,000 a day …
		rows = append(rows, row(h.day(i), "camp-1", "ad-1", 10000))
	}
	rows = append(rows, row(h.day(1), "camp-1", "ad-1", 60000)) // … then yesterday: 6×
	h.simulator().SetSpend("act_test", rows)
	o := newOrder(h.at(1, 0), 30000, 0, 10000) // the only order, small revenue
	o.AdRef = "ad-1"
	h.place(o)
	h.syncNow(acct)
	h.setSettings(map[string]any{"alert_min_spend_minor": 10000})
	if _, err := h.runAction("pulse.recompute_kpis", map[string]any{"from": h.day(10), "to": h.day(0)}); err != nil {
		t.Fatal(err)
	}
	al := decode[struct {
		Data []struct {
			Kind       string         `json:"kind"`
			CampaignID *uuid.UUID     `json:"campaign_id"`
			Date       string         `json:"date"`
			Detail     map[string]any `json:"detail"`
		} `json:"data"`
	}](t, h.get("/alerts"), 200).Data
	kinds := map[string]int{}
	for _, a := range al {
		kinds[a.Kind]++
	}
	// 7-day spend 120000 vs booked revenue 30000 → ROAS 0.25 < 1.0; yesterday 60000 ≥ 2.5 × 10000; yesterday's profit is negative
	if kinds["roas_below_threshold"] != 1 || kinds["spend_spike"] != 1 || kinds["negative_profit"] != 1 || len(al) != 3 {
		t.Fatalf("alerts: %+v", al)
	}
	for _, a := range al {
		if a.Kind != "negative_profit" && a.CampaignID == nil {
			t.Errorf("campaign alert without campaign: %+v", a)
		}
		if a.Kind == "spend_spike" && (a.Date != h.day(1) || a.Detail["spend_minor"] != float64(60000)) {
			t.Errorf("spike alert: %+v", a)
		}
	}
	// a second evaluation raises nothing new and publishes nothing new
	before := h.sqlInt(`SELECT count(*) FROM platform.outbox WHERE type = 'pulse.alert.raised'`)
	if _, err := h.runAction("pulse.recompute_kpis", map[string]any{"from": h.day(10), "to": h.day(0)}); err != nil {
		t.Fatal(err)
	}
	if after := h.sqlInt(`SELECT count(*) FROM platform.outbox WHERE type = 'pulse.alert.raised'`); after != before || before != 3 {
		t.Fatalf("alert events: %d then %d", before, after)
	}
	// thresholds are settings: switched off, nothing is raised on a fresh day
	h.setSettings(map[string]any{"alert_min_roas": 0, "alert_spend_spike_ratio": 0, "alert_negative_profit": false})
	h.env.Clock.Advance(24 * time.Hour)
	if _, err := h.runAction("pulse.recompute_kpis", map[string]any{"from": h.day(10), "to": h.day(0)}); err != nil {
		t.Fatal(err)
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.alerts`); n != 3 {
		t.Fatalf("alerts raised with every threshold off: %d", n)
	}
}

// Every pulse event is published with the documented payload (this is what flips the catalog rows to implemented).
func TestPublishedEventPayloads(t *testing.T) {
	h := newHarness(t)
	acct := h.connect("act_test")
	h.simulator().SetSpend("act_test", []ads.SpendRow{row(h.day(2), "camp-1", "ad-1", 40000)})
	o := newOrder(h.at(2, 0), 100000, 0, 30000)
	o.AdRef = "ad-1"
	h.place(o)
	h.syncNow(acct)
	h.deliver(o, 6000)
	h.overview(h.day(5), h.day(0))
	payload := func(typ string) map[string]any {
		t.Helper()
		var raw []byte
		err := h.env.Deps.DB.InPlatformReadTx(context.Background(), func(tx pgxTx) error {
			return tx.QueryRow(context.Background(), `SELECT data FROM platform.outbox WHERE type = $1 AND tenant_id = $2 ORDER BY created_at DESC, id DESC LIMIT 1`, typ, h.tid).Scan(&raw)
		})
		if err != nil {
			t.Fatalf("no %s event: %v", typ, err)
		}
		return decodeMap(t, raw)
	}
	a := payload("pulse.attribution.recorded")
	if a["order_id"] != o.ID.String() || a["model"] != "ref_code" || a["campaign_id"] == nil || a["ad_id"] == nil || a["weight"] != float64(1) {
		t.Fatalf("attribution.recorded: %v", a)
	}
	s := payload("pulse.ad_spend.synced")
	if s["ad_account_id"] != acct.ID.String() || s["spend_minor"] != float64(40000) || s["currency"] != "BDT" || s["from"] == nil || s["to"] != h.day(0) {
		t.Fatalf("ad_spend.synced: %v", s)
	}
	p := payload("pulse.profit.recomputed")
	for _, k := range []string{"date", "revenue_minor", "cogs_minor", "delivery_minor", "refusal_loss_minor", "ad_spend_minor", "net_profit_minor", "currency"} {
		if _, ok := p[k]; !ok {
			t.Errorf("profit.recomputed misses %s: %v", k, p)
		}
	}
	// a re-flush with nothing changed publishes nothing
	n := h.sqlInt(`SELECT count(*) FROM platform.outbox WHERE type = 'pulse.profit.recomputed'`)
	if _, err := h.runAction("pulse.recompute_kpis", map[string]any{"from": h.day(5), "to": h.day(0)}); err != nil {
		t.Fatal(err)
	}
	if m := h.sqlInt(`SELECT count(*) FROM platform.outbox WHERE type = 'pulse.profit.recomputed'`); m != n {
		t.Fatalf("unchanged KPI days were republished: %d → %d", n, m)
	}
}

// Order events in a foreign currency are converted with fx_rates; without a rate the event is retried, not guessed.
func TestForeignCurrencyOrders(t *testing.T) {
	h := newHarness(t)
	h.setSettings(map[string]any{"fx_rates": map[string]any{"USD": "100"}})
	o := newOrder(h.at(3, 0), 1000, 0, 300) // $10.00 total, $3.00 cost
	h.status(o, "created", o.CreatedAt, map[string]any{"currency": "USD"})
	conf := o.CreatedAt.Add(time.Minute)
	o.ConfirmedAt = &conf
	h.status(o, "pending_verification", conf, map[string]any{"currency": "USD"})
	h.status(o, "dispatched", conf.Add(time.Hour), map[string]any{"currency": "USD", "dispatched_at": conf.Add(time.Hour)})
	h.status(o, "delivered", conf.Add(24*time.Hour), map[string]any{"currency": "USD", "delivered_at": conf.Add(24 * time.Hour), "cod_collected_minor": 1000})
	e := h.econ(o)
	if e.RevenueExVATMinor != 100000 || e.COGSMinor != 30000 {
		t.Fatalf("converted economics: %+v", e)
	}
}

func TestHealth(t *testing.T) {
	h := newHarness(t)
	hc := h.pulseModule().(module.HealthChecker).Health(context.Background())
	if hc.Status != module.HealthOK || hc.Details["db"] != "ok" || hc.Details["integrations_mode"] != "simulator" {
		t.Fatalf("health: %+v", hc)
	}
}

// An operator can only be stopped by the JSON Schema in the ops console. The one cross-field rule it cannot express
// (lookback <= backfill) must not make every pulse handler of the workspace fail: it is clamped on read.
func TestOperatorEditedSettingsNeverBreakHandlers(t *testing.T) {
	h := newHarness(t)
	h.setSettings(map[string]any{"ads_lookback_days": 30, "ads_backfill_days": 10}) // bypasses the tenant API on purpose
	o := newOrder(h.at(3, 0), 100000, 0, 30000)
	h.place(o)
	h.deliver(o, 6000)
	if e := h.econ(o); e.Status != "delivered" {
		t.Fatalf("handlers failed under operator-edited settings: %+v", e)
	}
	if rec := h.get("/overview"); rec.Code != 200 {
		t.Fatalf("overview: %d %s", rec.Code, rec.Body.String())
	}
	// the tenant API still refuses the combination before storing it
	if rec := h.call("PUT", "/settings", map[string]any{"ads_lookback_days": 25, "ads_backfill_days": 5}); rec.Code != 400 && rec.Code != 422 {
		t.Fatalf("PUT accepted lookback > backfill: %d", rec.Code)
	}
}
