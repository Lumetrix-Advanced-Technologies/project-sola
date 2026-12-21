package sales_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeWorkspace stands in for identity's contracts.Workspace (embedded: a new method panics instead of compiling
// silently). err makes Profile fail (identity unreachable). timezone is the IANA zone ("" none, as before).
type fakeWorkspace struct {
	contracts.Workspace
	country, currency string
	timezone          string
	err               error
}

func (f fakeWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	if f.err != nil {
		return contracts.WorkspaceProfile{}, f.err
	}
	return contracts.WorkspaceProfile{TenantID: tenantID, Country: f.country, Currency: f.currency, Timezone: f.timezone,
		Pack: countrypack.ForTenant(f.country, f.currency)}, nil
}

// BUG-0490 (review): an order that names no currency and has no line to take one from was BDT whatever the
// workspace. An Australian draft created without lines was stored in BDT and then refused its AUD products as
// currency_mismatch; a marketplace order sent without a currency stored its AUD lines as taka. Such orders now take
// their lines' currency, else the workspace's; an explicit currency still wins, and an unreadable workspace is refused
// rather than guessed.
func TestOrdersWithoutACurrencyTakeTheWorkspaceCurrency(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "AU", currency: "AUD"})
	tee := h.cat.add("AU-TEE", "Merino Tee", 4500, true)
	h.cat.mu.Lock()
	p := h.cat.products[tee.ID]
	p.BasePrice = money.New(4500, "AUD")
	h.cat.products[tee.ID] = p
	h.cat.mu.Unlock()
	h.inv.stock(tee.ID, 20)

	// a draft without lines or a currency is in AUD, and its AUD products can be added (PUT lines has no currency)
	d := h.create(t, auOrder("")) // an Australian customer: international address, no phone (BUG-0490)
	if d.Currency != "AUD" || len(d.Lines) != 0 {
		t.Fatalf("AU draft without lines: %s %+v", d.Currency, d.Lines)
	}
	rec := h.do(t, "PUT", "/orders/"+d.ID.String()+"/lines", "sales", map[string]any{"lines": []any{ln(tee.ID, "2")}, "version": d.Version})
	testkit.Status(t, rec, 200)
	if o := testkit.JSON[sales.Order](t, rec); o.Currency != "AUD" || o.ItemsTotalMinor != 9000 {
		t.Fatalf("AUD lines on the AU draft: %s items %d", o.Currency, o.ItemsTotalMinor)
	}
	// an explicit currency still wins
	body := auOrder("")
	body["currency"] = "usd"
	if o := h.create(t, body); o.Currency != "USD" {
		t.Fatalf("explicit currency: %s", o.Currency)
	}

	// marketplace orders without a currency: their lines' currency, else the workspace's; mixed lines are refused
	orders, err := ports.Get[contracts.Orders](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	imp := func(ext string, lines ...contracts.ImportLine) (contracts.ImportOrderResult, error) {
		in := importInput(uuid.New(), ext, lines...)
		in.Currency, in.DeliveryFee = "", money.Amount{Minor: 1000}
		return orders.ImportOrder(ctx, h.env.Tenant, in)
	}
	res, err := imp("AU-1", contracts.ImportLine{ProductID: tee.ID, Qty: qty.Int(1), UnitPrice: money.Amount{Minor: 4000}})
	if err != nil || res.Order.Currency != "AUD" || res.Order.Totals.Total != money.New(5000, "AUD") {
		t.Fatalf("marketplace order without any currency: %+v %v", res.Order.Totals, err)
	}
	res, err = imp("AU-2", contracts.ImportLine{ProductID: tee.ID, Qty: qty.Int(1), UnitPrice: money.New(3000, "USD")})
	if err != nil || res.Order.Currency != "USD" || res.Order.Totals.Total != money.New(4000, "USD") {
		t.Fatalf("marketplace order priced in USD: %+v %v", res.Order.Totals, err)
	}
	if _, err := imp("AU-3", contracts.ImportLine{ProductID: tee.ID, Qty: qty.Int(1), UnitPrice: money.New(4000, "AUD")},
		contracts.ImportLine{ProductID: h.wrap.ID, Qty: qty.Int(1), UnitPrice: money.New(500, "USD")}); apperr.From(err).Code != "currency_mismatch" {
		t.Fatalf("lines in two currencies: %v", err)
	}

	// the workspace cannot be read: an order is refused (503) rather than guessed — its currency, and since the
	// international delivery model (BUG-0490, 2026-12-18) also how its address, phone and delivery are read and priced
	// (Bangladesh's Dhaka zones on an AUD order were this bug's symptom), even when its lines name the currency
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{err: apperr.Unavailable("down", "identity down")})
	if rec := h.do(t, "POST", "/orders", "sales", orderBody()); rec.Code != 503 || testkit.ProblemCode(rec) != "workspace_unavailable" {
		t.Fatalf("draft without the workspace currency: %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"/orders", "/quote"} {
		if rec := h.do(t, "POST", path, "sales", auOrder("", ln(tee.ID, "1"))); rec.Code != 503 || testkit.ProblemCode(rec) != "workspace_unavailable" {
			t.Fatalf("%s of an AUD product without the delivery model: %d %s", path, rec.Code, rec.Body)
		}
	}
	if rec := h.do(t, "GET", "/meta", "viewer", nil); rec.Code != 200 { // reads go on
		t.Fatalf("meta without the workspace: %d %s", rec.Code, rec.Body)
	}

	// Bangladesh is unchanged
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "BD", currency: "BDT"})
	if o := h.create(t, orderBody()); o.Currency != "BDT" {
		t.Fatalf("BD draft without lines: %s", o.Currency)
	}
}

// BUG-1025: GET /stats answered BDT on Dhaka days whatever the workspace and added up every order's total whatever
// its currency: an Australian shop's AUD takings were shown as taka with a USD marketplace order added to them, and
// Sydney's early morning still counted as the day before. The stats now take the workspace's currency and business
// day; orders in other currencies are counted and summed apart, per currency.
func TestStatsUseTheWorkspaceCurrencyAndDay(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "AU", currency: "AUD", timezone: "Australia/Sydney"})
	tee := h.cat.add("AU-TEE", "Merino Tee", 4500, true)
	h.cat.mu.Lock()
	p := h.cat.products[tee.ID]
	p.BasePrice = money.New(4500, "AUD")
	h.cat.products[tee.ID] = p
	h.cat.mu.Unlock()
	h.inv.stock(tee.ID, 20)
	sydney, err := time.LoadLocation("Australia/Sydney")
	if err != nil {
		t.Skipf("no tz database: %v", err)
	}

	// 23:00 on 18 November in Sydney (UTC+11), 18:00 in Dhaka: the day before for the Sydney dashboard below
	h.env.Clock.Set(time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC))
	before := h.create(t, with(auOrder("", ln(tee.ID, "1")), map[string]any{"submit": true}))
	// 01:00 on 19 November in Sydney, still 18 November (20:00) in Dhaka
	h.env.Clock.Set(time.Date(2026, 11, 18, 14, 0, 0, 0, time.UTC))
	today := h.create(t, with(auOrder("", ln(tee.ID, "2")), map[string]any{"submit": true}))
	// a USD marketplace order in the same shop
	res, err := ports.MustGet[contracts.Orders](h.env.Deps.Ports).ImportOrder(ctx, h.env.Tenant, contracts.ImportOrderInput{
		Source: contracts.MarketplaceRef{ConnectionID: uuid.New(), Platform: "shopify", ExternalOrderID: "SH-USD-1", ExternalNumber: "#2001",
			PlatformCollected: true, FulfilledByChannel: true},
		Customer:        contracts.Customer{Name: "Mia Chen"},
		ShippingAddress: contracts.Address{Line1: "5 Pitt Street", City: "Sydney", Region: "NSW", PostCode: "2000"},
		Lines:           []contracts.ImportLine{{ProductID: tee.ID, Qty: qty.Int(1), UnitPrice: money.New(3000, "USD")}},
		Currency:        "USD", DeliveryFee: money.New(500, "USD"),
	})
	if err != nil || res.Order.Currency != "USD" || res.Order.Status == contracts.StatusDraft {
		t.Fatalf("USD import: %+v %v", res.Order, err)
	}
	usdTotal := res.Order.Totals.Total.Minor

	st := testkit.JSON[sales.Stats](t, h.do(t, "GET", "/stats", "viewer", nil))
	if st.Currency != "AUD" || st.Timezone != "Australia/Sydney" || st.BusinessDate != "2026-11-19" ||
		!st.Today.From.Equal(time.Date(2026, 11, 19, 0, 0, 0, 0, sydney)) || !st.Today.To.Equal(time.Date(2026, 11, 20, 0, 0, 0, 0, sydney)) {
		t.Fatalf("AU stats frame: %s %s %s [%s, %s)", st.Currency, st.Timezone, st.BusinessDate, st.Today.From, st.Today.To)
	}
	if st.Today.Orders != 1 || st.Today.GMVMinor != today.TotalMinor || st.Today.AOVMinor != today.TotalMinor ||
		len(st.Today.ByChannel) != 1 || st.Today.ByChannel[0].GMVMinor != today.TotalMinor {
		t.Fatalf("AU today (AUD orders of the Sydney day only): %+v", st.Today)
	}
	// the USD order is listed apart with its channel (review of BUG-1025: the home page's channel mix and "orders
	// today" lost the marketplace orders in another currency), its money never added to the AUD figures
	marketplace := []sales.ChannelGMV{{Channel: contracts.ChannelMarketplace, Orders: 1, GMVMinor: usdTotal}}
	if want := (sales.CurrencyGMV{Currency: "USD", Orders: 1, GMVMinor: usdTotal, ByChannel: marketplace}); !reflect.DeepEqual(st.Today.OtherCurrencies, []sales.CurrencyGMV{want}) {
		t.Fatalf("AU today other currencies: %+v, want %+v", st.Today.OtherCurrencies, want)
	}
	if w := st.Last7Days; w.Orders != 2 || w.GMVMinor != before.TotalMinor+today.TotalMinor || len(w.OtherCurrencies) != 1 || w.OtherCurrencies[0].Orders != 1 ||
		!reflect.DeepEqual(w.OtherCurrencies[0].ByChannel, marketplace) || len(w.ByChannel) != 1 || w.ByChannel[0].Channel != contracts.ChannelWeb {
		t.Fatalf("AU last 7 days: %+v", w)
	}
	// a draft is counted in its window's orders but has no channel volume, as in Window.ByChannel: a USD draft is
	// counted apart the same way
	h.env.Clock.Set(time.Date(2026, 11, 18, 14, 30, 0, 0, time.UTC))
	draft := h.create(t, with(auOrder(""), map[string]any{"currency": "USD"}))
	if draft.Currency != "USD" || draft.Status != contracts.StatusDraft {
		t.Fatalf("USD draft: %s %s", draft.Currency, draft.Status)
	}
	st = testkit.JSON[sales.Stats](t, h.do(t, "GET", "/stats", "viewer", nil))
	if o := st.Today.OtherCurrencies; len(o) != 1 || o[0].Orders != 2 || o[0].GMVMinor != usdTotal || !reflect.DeepEqual(o[0].ByChannel, marketplace) {
		t.Fatalf("AU today with a USD draft: %+v", o)
	}

	// Bangladesh is unchanged: BDT on Dhaka days (where all three orders fall on 18 November), other currencies apart
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "BD", currency: "BDT", timezone: "Asia/Dhaka"})
	st = testkit.JSON[sales.Stats](t, h.do(t, "GET", "/stats", "viewer", nil))
	if st.Currency != "BDT" || st.Timezone != "Asia/Dhaka" || st.BusinessDate != "2026-11-18" || st.Today.Orders != 0 || st.Today.GMVMinor != 0 {
		t.Fatalf("BD stats: %s %s %s %+v", st.Currency, st.Timezone, st.BusinessDate, st.Today)
	}
	if o := st.Today.OtherCurrencies; len(o) != 2 || o[0].Currency != "AUD" || o[0].Orders != 2 || o[0].GMVMinor != before.TotalMinor+today.TotalMinor ||
		!reflect.DeepEqual(o[0].ByChannel, []sales.ChannelGMV{{Channel: contracts.ChannelWeb, Orders: 2, GMVMinor: before.TotalMinor + today.TotalMinor}}) ||
		o[1].Currency != "USD" || o[1].Orders != 2 {
		t.Fatalf("BD other currencies: %+v", o)
	}

	// the profile cannot be read: the dashboard still answers, in BDT on Dhaka days as it says, nothing added across
	// currencies
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{err: apperr.Unavailable("down", "identity down")})
	st = testkit.JSON[sales.Stats](t, h.do(t, "GET", "/stats", "viewer", nil))
	if st.Currency != "BDT" || st.Timezone != "Asia/Dhaka" || st.Today.GMVMinor != 0 || len(st.Today.OtherCurrencies) != 2 {
		t.Fatalf("stats without the workspace: %s %s %+v", st.Currency, st.Timezone, st.Today)
	}
}
