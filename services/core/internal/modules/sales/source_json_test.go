package sales

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/qty"
)

// A newer build's source keys survive a re-save by this build (rolling deploys), inside source.marketplace too;
// known keys always come from the struct.
func TestSourceKeepsUnknownKeys(t *testing.T) {
	raw := `{"ad_id":"ad-1","future_attribution":{"campaign":"eid"},"marketplace":{"connection_id":"0193a1b2-0000-7000-8000-000000000001",` +
		`"platform":"shopify","external_order_id":"gid://shopify/Order/1","platform_collected":true,"fulfilled_by_channel":false,"channel_fee_minor":111}}`
	var s Source
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	if s.AdID != "ad-1" || s.Marketplace == nil || s.Marketplace.Platform != "shopify" || !s.Marketplace.PlatformCollected {
		t.Fatalf("decoded %+v", s)
	}
	s.AdID = "" // a known field cleared by this build stays cleared
	s.Marketplace.ExternalNumber = "#1001"
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	_ = json.Unmarshal(b, &back)
	mp, _ := back["marketplace"].(map[string]any)
	if back["future_attribution"] == nil || mp["channel_fee_minor"] != float64(111) || mp["external_number"] != "#1001" ||
		mp["platform"] != "shopify" || back["ad_id"] != nil {
		t.Fatalf("re-encoded %s", b)
	}
	// a source without unknown keys encodes exactly as before
	plain := Source{ConversationID: "c-1"}
	if b, _ := json.Marshal(plain); string(b) != `{"conversation_id":"c-1"}` {
		t.Fatalf("plain %s", b)
	}
	// nested in an order document (the store marshals o.Source)
	var o struct {
		Source Source `json:"source"`
	}
	if err := json.Unmarshal([]byte(`{"source":`+raw+`}`), &o); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(o); !strings.Contains(string(b), "future_attribution") || !strings.Contains(string(b), "channel_fee_minor") {
		t.Fatalf("nested %s", b)
	}
}

// The channel's tax is spread over the lines by amount and labelled with the effective rate.
func TestAllocateChannelTax(t *testing.T) {
	lines := []priceLineInput{{UnitPrice: 1000, Qty: qty.Int(2)}, {UnitPrice: 500, Qty: qty.Int(1), Discount: 100}}
	if err := allocateChannelTax(lines, 240, false, "USD"); err != nil {
		t.Fatal(err)
	}
	if *lines[0].TaxOverride+*lines[1].TaxOverride != 240 || *lines[0].TaxOverride != 200 || lines[0].TaxRateBP != 1000 || lines[1].TaxCode != ChannelTaxCode {
		t.Fatalf("allocated %d %d bp %d", *lines[0].TaxOverride, *lines[1].TaxOverride, lines[0].TaxRateBP)
	}
	p, err := computePricing(pricingInput{Currency: "USD", Lines: lines, DeliveryOverride: new(int64), Settings: pricingSettings{VATInclusive: false}})
	if err != nil || p.Tax != 240 || p.Total != 2000+400+240 {
		t.Fatalf("exclusive pricing %+v %v", p, err)
	}
	if err := allocateChannelTax([]priceLineInput{{UnitPrice: 0, Qty: qty.Int(1)}}, 10, true, "USD"); err == nil {
		t.Fatal("inclusive tax on nothing")
	}
	if err := allocateChannelTax(nil, 10, false, "USD"); err == nil {
		t.Fatal("tax without lines")
	}
	// exclusive tax on free items (the channel taxed the shipping): the first line carries it at 0 bp
	free := []priceLineInput{{UnitPrice: 0, Qty: qty.Int(1)}, {UnitPrice: 300, Qty: qty.Int(1), Discount: 300}}
	if err := allocateChannelTax(free, 75, false, "USD"); err != nil {
		t.Fatal(err)
	}
	if *free[0].TaxOverride != 75 || *free[1].TaxOverride != 0 || free[0].TaxRateBP != 0 || free[1].TaxCode != ChannelTaxCode {
		t.Fatalf("free lines %d %d bp %d", *free[0].TaxOverride, *free[1].TaxOverride, free[0].TaxRateBP)
	}
	p, err = computePricing(pricingInput{Currency: "USD", Lines: free, DeliveryOverride: ptrInt64(500), Settings: pricingSettings{VATInclusive: false}})
	if err != nil || p.Tax != 75 || p.Total != 575 {
		t.Fatalf("free lines pricing %+v %v", p, err)
	}
}

func ptrInt64(v int64) *int64 { return &v }
