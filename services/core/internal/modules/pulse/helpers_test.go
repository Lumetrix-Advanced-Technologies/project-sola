package pulse_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/modules/pulse"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// harness wraps a testkit environment with event publishing helpers: tests speak the language of the other
// modules (sales / shield / closer / stock events) and read results through the public HTTP API.
type harness struct {
	t   *testing.T
	env *testkit.Env
	tid uuid.UUID
	tok string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	env := testkit.New(t, pulse.New())
	return &harness{t: t, env: env, tid: env.Tenant, tok: env.Token(t, "owner")}
}

// now is the fixed test clock.
func (h *harness) now() time.Time { return h.env.Clock.Now() }

// day returns the Dhaka day n days before the test clock's day, as YYYY-MM-DD.
func (h *harness) day(n int) string {
	return clock.StartOfDayDhaka(h.now()).AddDate(0, 0, -n).Format("2006-01-02")
}

// at returns noon (Dhaka) of the day n days before today (+ minutes).
func (h *harness) at(daysAgo int, minutes int) time.Time {
	d := clock.StartOfDayDhaka(h.now()).AddDate(0, 0, -daysAgo)
	return d.Add(12*time.Hour + time.Duration(minutes)*time.Minute).UTC()
}

// emit publishes an event in the tenant's transaction (outbox) and delivers everything pending.
func (h *harness) emit(typ, subject string, data any, at time.Time) {
	h.t.Helper()
	h.emitFor(h.tid, typ, subject, data, at)
}

func (h *harness) emitFor(tenant uuid.UUID, typ, subject string, data any, at time.Time) {
	h.t.Helper()
	e, err := events.New(tenant, typ, subject, data)
	if err != nil {
		h.t.Fatalf("event %s: %v", typ, err)
	}
	e.OccurredAt = at.UTC()
	ctx := context.Background()
	if err := h.env.Deps.DB.InTenantTx(ctx, tenant, func(tx pgx.Tx) error { return h.env.Deps.Bus.PublishTx(ctx, tx, e) }); err != nil {
		h.t.Fatalf("publish %s: %v", typ, err)
	}
	h.env.Drain(h.t)
}

// order describes a sales order for event building.
type order struct {
	ID          uuid.UUID
	Number      string
	Total, Tax  int64
	Delivery    int64
	Paid        int64
	Channel     string
	Zone        string
	Contact     *uuid.UUID
	Conv        string
	AdRef       string
	CampaignRef string
	Cost        int64 // unit cost of the single line
	Lines       []map[string]any
	Version     int
	CreatedAt   time.Time
	ConfirmedAt *time.Time
}

func newOrder(created time.Time, total, tax, cost int64) *order {
	return &order{ID: ids.New(), Number: "SO-" + ids.New().String()[:8], Total: total, Tax: tax, Channel: "messenger", Zone: "inside_dhaka",
		Cost: cost, CreatedAt: created}
}

// status publishes sales.order.<status> for o at time at; extra fields are merged into the payload.
func (h *harness) status(o *order, status string, at time.Time, extra map[string]any) {
	h.t.Helper()
	h.emit("sales.order."+status, o.ID.String(), o.nextPayload(status, extra), at)
}

// nextPayload builds the order event payload of the next order version.
func (o *order) nextPayload(status string, extra map[string]any) map[string]any {
	o.Version++
	lines := o.Lines
	if lines == nil {
		lines = []map[string]any{{"product_id": uuid.NewSHA1(uuid.NameSpaceOID, []byte("p1")), "sku": "SKU-1", "qty": "1",
			"unit_cost_minor": o.Cost, "line_total_minor": o.Total - o.Tax - o.Delivery}}
	}
	p := map[string]any{"order_id": o.ID, "number": o.Number, "to_status": status, "status": status, "channel": o.Channel, "currency": "BDT",
		"payment_method": "cod", "tax_minor": o.Tax, "discount_minor": 0, "delivery_charge_minor": o.Delivery, "total_minor": o.Total,
		"paid_minor": o.Paid, "delivery_zone": o.Zone, "lines": lines, "order_version": o.Version, "created_at": o.CreatedAt,
		"attribution": map[string]any{"source": "organic", "campaign_ref": nil, "ad_ref": nil}, "snapshot": map[string]any{"source": map[string]any{}}}
	if o.Contact != nil {
		p["contact_id"] = o.Contact
	}
	if o.AdRef != "" || o.CampaignRef != "" {
		attr := map[string]any{"source": "ad"}
		if o.AdRef != "" {
			attr["ad_ref"] = o.AdRef
		}
		if o.CampaignRef != "" {
			attr["campaign_ref"] = o.CampaignRef
		}
		p["attribution"] = attr
	}
	if o.Conv != "" {
		p["snapshot"] = map[string]any{"source": map[string]any{"conversation_id": o.Conv}}
	}
	if o.ConfirmedAt != nil {
		p["confirmed_at"] = o.ConfirmedAt
	}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

// place walks an order from creation to pending_verification.
func (h *harness) place(o *order) {
	h.t.Helper()
	h.status(o, "created", o.CreatedAt, nil)
	conf := o.CreatedAt.Add(2 * time.Minute)
	o.ConfirmedAt = &conf
	h.status(o, "pending_verification", conf, nil)
}

// deliver walks a placed order to delivered with the given courier fee reported by shield.
func (h *harness) deliver(o *order, fee int64) {
	h.t.Helper()
	conf := *o.ConfirmedAt
	h.status(o, "ready_for_dispatch", conf.Add(time.Hour), nil)
	disp := conf.Add(3 * time.Hour)
	h.status(o, "dispatched", disp, map[string]any{"dispatched_at": disp})
	del := disp.Add(24 * time.Hour)
	if fee > 0 {
		h.emit("shield.parcel.delivered", o.ID.String(), map[string]any{"order_id": o.ID, "courier": "steadfast", "cod_amount_minor": o.Total,
			"cod_collected_minor": o.Total, "delivery_fee_minor": fee, "currency": "BDT", "delivered_at": del}, del)
	}
	h.status(o, "delivered", del, map[string]any{"delivered_at": del, "cod_collected_minor": o.Total - o.Paid})
}

// refuse walks a placed order to refused.
func (h *harness) refuse(o *order, forwardFee, returnFee int64) {
	h.t.Helper()
	conf := *o.ConfirmedAt
	h.status(o, "ready_for_dispatch", conf.Add(time.Hour), nil)
	disp := conf.Add(3 * time.Hour)
	h.status(o, "dispatched", disp, map[string]any{"dispatched_at": disp})
	ret := disp.Add(30 * time.Hour)
	h.emit("shield.parcel.returned", o.ID.String(), map[string]any{"order_id": o.ID, "courier": "steadfast", "return_fee_minor": returnFee,
		"delivery_fee_minor": forwardFee, "currency": "BDT", "returned_at": ret, "reason": "refused"}, ret)
	h.status(o, "refused", ret, map[string]any{"refused_at": ret})
}

// --- HTTP ---------------------------------------------------------------------------------------

func (h *harness) get(path string) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.env.Do(h.t, "GET", "/v1/pulse"+path, h.tok, nil)
}

func (h *harness) call(method, path string, body any) *httptest.ResponseRecorder {
	h.t.Helper()
	return h.env.Do(h.t, method, "/v1/pulse"+path, h.tok, body)
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder, wantStatus int) T {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status %d (want %d): %s", rec.Code, wantStatus, rec.Body.String())
	}
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode: %v\n%s", err, rec.Body.String())
	}
	return v
}

// econ fetches the economics of an order.
type econ struct {
	Status               string `json:"status"`
	Stage                int    `json:"stage"`
	RevenueExVATMinor    int64  `json:"revenue_ex_vat_minor"`
	COGSMinor            int64  `json:"cogs_minor"`
	ForwardShippingMinor int64  `json:"forward_shipping_minor"`
	ReturnShippingMinor  int64  `json:"return_shipping_minor"`
	CODFeeMinor          int64  `json:"cod_fee_minor"`
	GatewayFeeMinor      int64  `json:"gateway_fee_minor"`
	PackagingMinor       int64  `json:"packaging_minor"`
	AdCostAllocatedMinor int64  `json:"ad_cost_allocated_minor"`
	NetProfitMinor       int64  `json:"net_profit_minor"`
	COGSSource           string `json:"cogs_source"`
	ShippingSource       string `json:"shipping_source"`
	Attribution          *struct {
		Model        string     `json:"model"`
		AdRef        string     `json:"ad_ref"`
		CampaignRef  string     `json:"campaign_ref"`
		CampaignID   *uuid.UUID `json:"campaign_id"`
		CampaignName string     `json:"campaign_name"`
	} `json:"attribution"`
}

func (h *harness) econ(o *order) econ {
	h.t.Helper()
	return decode[econ](h.t, h.get("/orders/"+o.ID.String()+"/economics"), 200)
}

// overview is GET /overview reduced to what tests assert.
type overview struct {
	Totals struct {
		Orders         int   `json:"orders"`
		Delivered      int   `json:"delivered"`
		Refused        int   `json:"refused"`
		Cancelled      int   `json:"cancelled"`
		GMVMinor       int64 `json:"gmv_minor"`
		AdSpendMinor   int64 `json:"ad_spend_minor"`
		Conversations  int   `json:"conversations"`
		DeliveryRateBP int64 `json:"delivery_rate_bp"`
		Profit         *struct {
			NetRevenueMinor int64   `json:"net_revenue_minor"`
			COGSMinor       int64   `json:"cogs_minor"`
			ShippingMinor   int64   `json:"shipping_minor"`
			RTOCostMinor    int64   `json:"rto_cost_minor"`
			FeesMinor       int64   `json:"fees_minor"`
			PackagingMinor  int64   `json:"packaging_minor"`
			NetProfitMinor  int64   `json:"net_profit_minor"`
			ROAS            float64 `json:"roas"`
		} `json:"profit"`
	} `json:"totals"`
	Series []struct {
		Date   string `json:"date"`
		Orders int    `json:"orders"`
		Profit *struct {
			NetProfitMinor int64 `json:"net_profit_minor"`
		} `json:"profit"`
	} `json:"series"`
	Freshness struct {
		AdAccounts int `json:"ad_accounts"`
	} `json:"freshness"`
}

func (h *harness) overview(from, to string) overview {
	h.t.Helper()
	return decode[overview](h.t, h.get(fmt.Sprintf("/overview?from=%s&to=%s", from, to)), 200)
}

// simulator returns the shared ads simulator of the environment.
func (h *harness) simulator() *ads.Simulator {
	h.t.Helper()
	p, err := h.env.Deps.Integr.Ads(ads.MetaName, nil)
	if err != nil {
		h.t.Fatalf("ads provider: %v", err)
	}
	s, err := ads.AsSimulator(p)
	if err != nil {
		h.t.Fatalf("ads simulator: %v", err)
	}
	return s
}

// setSettings merges settings into the tenant layer.
func (h *harness) setSettings(vals map[string]any) {
	h.t.Helper()
	layer, err := h.env.Deps.Settings.Get(context.Background(), &h.tid, "pulse")
	if err != nil {
		h.t.Fatal(err)
	}
	for k, v := range vals {
		layer[k] = v
	}
	if _, err := h.env.Deps.Settings.Set(context.Background(), &h.tid, "pulse", layer, "test"); err != nil {
		h.t.Fatalf("settings: %v", err)
	}
}

// sqlInt runs a count/sum query inside the tenant's transaction.
func (h *harness) sqlInt(q string, args ...any) int64 {
	h.t.Helper()
	var n int64
	err := h.env.Deps.DB.InTenantReadTx(context.Background(), h.tid, func(tx pgx.Tx) error { return tx.QueryRow(context.Background(), q, args...).Scan(&n) })
	if err != nil {
		h.t.Fatalf("sql %q: %v", q, err)
	}
	return n
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

type pgxTx = pgx.Tx

func decodeMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return m
}
