package commerce

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// P2k / P2g (2026-12-07): WooCommerce places the shop verification code as a DISABLED webhook (it never delivers),
// removes it, and cancels an order as the seller (status cancelled + a private note). The code never appears in
// the "where" text shown to the person in owletly.
func TestWooShopCodeAndCancel(t *testing.T) {
	settings := wooSettingsRoute(t)
	s := newWooShop(t, nil)
	s.route = func(r wooReq) (int, string, http.Header) {
		switch {
		case r.Path == "/wp-json/wc/v3/webhooks" && r.Method == http.MethodPost:
			return 201, `{"id":91,"name":"Owletly verification code 12345678","status":"disabled","topic":"order.created"}`, nil
		case r.Path == "/wp-json/wc/v3/webhooks/91" && r.Method == http.MethodDelete:
			return 200, `{"id":91}`, nil
		case r.Path == "/wp-json/wc/v3/orders/727" && r.Method == http.MethodGet: // unpaid: nothing to refund
			return 200, `{"id":727,"status":"on-hold","currency":"BDT","total":"1500.00","payment_method":"bacs","date_paid_gmt":null}`, nil
		case r.Path == "/wp-json/wc/v3/orders/727" && r.Method == http.MethodPut:
			return 200, `{"id":727,"status":"cancelled"}`, nil
		case r.Path == "/wp-json/wc/v3/orders/727/notes":
			return 201, `{"id":5}`, nil
		}
		return settings(r)
	}
	wooTestNet(t, s.srv)
	p := wooTestProvider(t, s)
	ctx := context.Background()
	place, err := p.PlaceVerificationCode(ctx, "12345678", "https://api.example.com/hooks/connect/woocommerce")
	if err != nil || place.Ref != "91" || strings.Contains(place.Where, "12345678") || !strings.Contains(place.Where, "Webhooks") {
		t.Fatalf("place %+v %v", place, err)
	}
	var hook map[string]any
	_ = json.Unmarshal(s.find(http.MethodPost, "/wp-json/wc/v3/webhooks")[0].Body, &hook)
	if hook["status"] != "disabled" || hook["name"] != "Owletly verification code 12345678" || hook["delivery_url"] != "https://api.example.com/hooks/connect/woocommerce" {
		t.Fatalf("webhook %v", hook)
	}
	if err := p.RemoveVerificationCode(ctx, place); err != nil || len(s.find(http.MethodDelete, "/wp-json/wc/v3/webhooks/91")) != 1 {
		t.Fatalf("remove %v", err)
	}
	if s.find(http.MethodDelete, "/wp-json/wc/v3/webhooks/91")[0].Query.Get("force") != "true" {
		t.Fatal("the verification webhook was trashed, not deleted")
	}
	if err := p.CancelOrder(ctx, "727", "lost the last unit"); err != nil {
		t.Fatal(err)
	}
	var put, note map[string]any
	_ = json.Unmarshal(s.find(http.MethodPut, "/wp-json/wc/v3/orders/727")[0].Body, &put)
	_ = json.Unmarshal(s.find(http.MethodPost, "/wp-json/wc/v3/orders/727/notes")[0].Body, &note)
	if put["status"] != "cancelled" || note["customer_note"] != false || !strings.Contains(note["note"].(string), "lost the last unit") {
		t.Fatalf("cancel %v %v", put, note)
	}
	if n := len(s.find(http.MethodPost, "/wp-json/wc/v3/orders/727/refunds")); n != 0 {
		t.Fatalf("an unpaid order was refunded (%d)", n)
	}
	if err := p.CancelOrder(ctx, " ", "x"); err == nil {
		t.Fatal("cancelled an empty order id")
	}
}

// P2g (money review 2026-12-08): WooCommerce's "cancelled" status refunds nobody, so a PAID order is refunded through its
// gateway first (what is not refunded yet, api_refund), then cancelled; a gateway that cannot refund through the API
// leaves the order untouched and answers ErrUnsupported (the owner cancels and refunds it in the shop); a retry after
// the refund went through does not refund twice. Fails before the fix: CancelOrder only set the status.
func TestWooCancelRefundsAPaidOrder(t *testing.T) {
	settings := wooSettingsRoute(t)
	s := newWooShop(t, nil)
	refunded := false
	gatewayRefuses := false
	s.route = func(r wooReq) (int, string, http.Header) {
		switch {
		case r.Path == "/wp-json/wc/v3/orders/815" && r.Method == http.MethodGet:
			refunds := `[{"id":1,"total":"-100.00"}]` // a partial refund made earlier in the shop
			if refunded {
				refunds = `[{"id":1,"total":"-100.00"},{"id":2,"total":"-1400.00"}]`
			}
			return 200, `{"id":815,"status":"processing","currency":"BDT","total":"1500.00","payment_method":"sslcommerz",
				"date_paid_gmt":"2026-12-08T09:00:00","refunds":` + refunds + `}`, nil
		case r.Path == "/wp-json/wc/v3/orders/815/refunds" && r.Method == http.MethodPost:
			if gatewayRefuses {
				return 500, `{"code":"woocommerce_rest_cannot_create_order_refund","message":"The payment gateway for this order does not support automatic refunds.","data":{"status":500}}`, nil
			}
			refunded = true
			return 201, `{"id":2,"amount":"1400.00"}`, nil
		case r.Path == "/wp-json/wc/v3/orders/815" && r.Method == http.MethodPut:
			return 200, `{"id":815,"status":"cancelled"}`, nil
		case r.Path == "/wp-json/wc/v3/orders/815/notes":
			return 201, `{"id":5}`, nil
		}
		return settings(r)
	}
	wooTestNet(t, s.srv)
	p := wooTestProvider(t, s)
	ctx := context.Background()

	gatewayRefuses = true
	err := p.CancelOrder(ctx, "815", "lost the last unit")
	if !errors.Is(err, ErrUnsupported) || !strings.Contains(apperr.From(err).Message, "does not support automatic refunds") {
		t.Fatalf("a gateway without API refunds: %v", err)
	}
	if n := len(s.find(http.MethodPut, "/wp-json/wc/v3/orders/815")); n != 0 {
		t.Fatal("the order was cancelled although its buyer could not be refunded")
	}

	gatewayRefuses = false
	if err := p.CancelOrder(ctx, "815", "lost the last unit"); err != nil {
		t.Fatal(err)
	}
	reqs := s.find(http.MethodPost, "/wp-json/wc/v3/orders/815/refunds")
	var rf map[string]any
	_ = json.Unmarshal(reqs[len(reqs)-1].Body, &rf)
	if rf["amount"] != "1400.00" || rf["api_refund"] != true || !strings.Contains(rf["reason"].(string), "lost the last unit") {
		t.Fatalf("refund %v", rf)
	}
	var put map[string]any
	_ = json.Unmarshal(s.find(http.MethodPut, "/wp-json/wc/v3/orders/815")[0].Body, &put)
	if put["status"] != "cancelled" {
		t.Fatalf("cancel %v", put)
	}
	// a retry (the status call failed after the refund) refunds nothing more
	before := len(s.find(http.MethodPost, "/wp-json/wc/v3/orders/815/refunds"))
	if err := p.CancelOrder(ctx, "815", "lost the last unit"); err != nil {
		t.Fatal(err)
	}
	if after := len(s.find(http.MethodPost, "/wp-json/wc/v3/orders/815/refunds")); after != before {
		t.Fatalf("refunded twice (%d → %d)", before, after)
	}
}

// P2g: Shopify cancels with orderCancel (reason INVENTORY, refund, restock, notify); userErrors are refusals.
func TestShopifyCancelOrder(t *testing.T) {
	g := newShopifyGQL(t)
	refuse := false
	g.on("owletlyOrderCancel", func(c shopifyCall) string {
		if refuse {
			return `{"data":{"orderCancel":{"orderCancelUserErrors":[{"field":["orderId"],"message":"Order has already been cancelled","code":"INVALID"}]}}}`
		}
		return `{"data":{"orderCancel":{"orderCancelUserErrors":[]}}}`
	})
	p := shopifyTestProvider(t, g, clock.NewFixed(epoch))
	if err := p.CancelOrder(context.Background(), "gid://shopify/Order/1001", "lost the last unit"); err != nil {
		t.Fatal(err)
	}
	c := g.last("owletlyOrderCancel")
	if c.Vars["orderId"] != "gid://shopify/Order/1001" || !strings.Contains(c.Query, "reason: INVENTORY") || !strings.Contains(c.Query, "refund: true") ||
		!strings.Contains(c.Query, "restock: true") || !strings.Contains(c.Vars["staffNote"].(string), "lost the last unit") {
		t.Fatalf("mutation %s %v", c.Query, c.Vars)
	}
	refuse = true
	if err := p.CancelOrder(context.Background(), "1001", "x"); err == nil || apperr.From(err).Status() < 400 {
		t.Fatalf("a refused cancellation %v", err)
	}
}

// The simulator plays the Phase 2 interfaces: the code is readable only through the simulated shop's admin,
// Amazon has no seller-cancel call, gateway settlements are reported once and in order.
func TestSimulatorPhase2(t *testing.T) {
	sim, _ := newSim(t)
	ctx := context.Background()
	simConnect := func(t *testing.T, s *Simulator, platform string) Provider {
		_, p := connectSim(t, s, platform)
		return p
	}
	moneyBDT := func(v int64) money.Amount { return money.New(v, "BDT") }
	woo := simConnect(t, sim, PlatformWooCommerce)
	v, ok := woo.(ShopVerifier)
	if !ok {
		t.Fatal("the simulated WooCommerce shop cannot show a code")
	}
	place, err := v.PlaceVerificationCode(ctx, "87654321", "")
	if err != nil || strings.Contains(place.Where, "87654321") || sim.SimLatestVerificationCode(PlatformWooCommerce) != "87654321" {
		t.Fatalf("simulated code %+v %v", place, err)
	}
	_ = v.RemoveVerificationCode(ctx, place)
	if sim.SimLatestVerificationCode(PlatformWooCommerce) != "" {
		t.Fatal("the code stayed")
	}
	shop := simConnect(t, sim, PlatformShopify)
	if _, err := shop.(ShopVerifier).PlaceVerificationCode(ctx, "1", ""); err != ErrUnsupported {
		t.Fatalf("Shopify has no shop code: %v", err)
	}
	if err := simConnect(t, sim, PlatformAmazon).(OrderCanceller).CancelOrder(ctx, "x", "y"); err != ErrUnsupported {
		t.Fatalf("Amazon cancel %v", err)
	}
	st := shop.(SimGatewaySettler)
	if _, err := st.SimulateGatewaySettlement("G-1", []SettlementLine{{ExternalOrderID: "o1", Type: SettlementSale, Amount: moneyBDT(1000)},
		{ExternalOrderID: "o1", Type: SettlementFee, Amount: moneyBDT(-20)}}); err != nil {
		t.Fatal(err)
	}
	reps, err := shop.(SettlementReporter).ListSettlementReports(ctx, epoch.AddDate(-1, 0, 0))
	if err != nil || len(reps) != 1 || reps[0].Net() != 980 || reps[0].Currency == "" {
		t.Fatalf("reports %+v %v", reps, err)
	}
	if reps, _ := shop.(SettlementReporter).ListSettlementReports(ctx, reps[0].SettledAt); len(reps) != 0 {
		t.Fatal("a report was listed again after its time")
	}
	if _, err := simConnect(t, sim, PlatformDaraz).(SettlementReporter).ListSettlementReports(ctx, epoch); err != ErrUnsupported {
		t.Fatalf("a marketplace reported gateway settlements: %v", err)
	}
}
