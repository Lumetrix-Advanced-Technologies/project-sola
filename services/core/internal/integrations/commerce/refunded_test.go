package commerce

import (
	"encoding/json"
	"testing"
)

// Partial refunds (2026-12-05 review, money lens): the adapters report what the channel paid back to the buyer so far
// (ExternalOrder.Refunded), so connect can book the part it has not booked yet. Before, a partially refunded order
// carried only payment_status partially_refunded and the refunded money stayed in the clearing account.
func TestAdaptersReportTheRefundedAmount(t *testing.T) {
	var sn shopifyOrderNode
	if err := json.Unmarshal([]byte(`{"id":"gid://shopify/Order/1","name":"#1001","currencyCode":"BDT",
		"displayFinancialStatus":"PARTIALLY_REFUNDED","displayFulfillmentStatus":"UNFULFILLED","paymentGatewayNames":["shopify_payments"],
		"totalPriceSet":{"shopMoney":{"amount":"1300.00","currencyCode":"BDT"}},
		"totalRefundedSet":{"shopMoney":{"amount":"250.00","currencyCode":"BDT"}},
		"lineItems":{"nodes":[]}}`), &sn); err != nil {
		t.Fatal(err)
	}
	if o := sn.order(); o.PaymentStatus != PaymentPartRef || o.Refunded.Minor != 25000 || o.Total.Minor != 130000 {
		t.Fatalf("shopify %+v", o)
	}
	var wo wooOrder
	if err := json.Unmarshal([]byte(`{"id":1500,"number":"1500","status":"processing","currency":"BDT","total":"1060.00",
		"shipping_total":"60.00","total_tax":"0.00","payment_method":"sslcommerz","date_paid_gmt":"2026-12-01T10:00:00",
		"refunds":[{"id":7,"reason":"size","total":"-100.00"},{"id":8,"reason":"","total":"-50.50"}],"line_items":[]}`), &wo); err != nil {
		t.Fatal(err)
	}
	if o := wo.order(); o.PaymentStatus != PaymentPartRef || o.Refunded.Minor != 15050 || o.Total.Minor != 106000 {
		t.Fatalf("woocommerce %+v", o)
	}
	f := newLVFake(t)
	p := whopTestProvider(t, f)
	var wp whopPayment
	if err := json.Unmarshal([]byte(`{"id":"pay_Part01","status":"paid","substatus":"partially_refunded","currency":"usd",
		"total":{"amount":"27.00","currency":"usd"},"refunded_amount":{"amount":"7.00","currency":"usd"},
		"created_at":"2026-12-01T09:00:00Z","updated_at":"2026-12-03T12:00:00Z","paid_at":"2026-12-01T09:00:04Z",
		"product_id":"prod_Course01","variant_id":"plan_Course01a","line_items":[]}`), &wp); err != nil {
		t.Fatal(err)
	}
	if o := p.mapPayment(wp); o.PaymentStatus != PaymentPartRef || o.Refunded.Minor != 700 || o.Total.Minor != 2700 {
		t.Fatalf("whop %+v", o)
	}
}
