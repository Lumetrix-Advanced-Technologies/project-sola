package commerce

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Marketplace-facilitator tax (2026-12-05 review, money lens): the tax Amazon collects and remits itself (US sales
// tax, UK / EU deemed-supplier VAT) is not the seller's. The order is owed and imported without it, and the payout's
// withheld tax nets it out of the sale instead of landing in the adjustments (expensed as misc).

func amzMapJSON(t *testing.T, p *amzProvider, raw string) ExternalOrder {
	t.Helper()
	var o amzOrder
	must.NoErr(t, json.Unmarshal([]byte(raw), &o))
	out := p.mapOrder(o)
	if err := out.Validate(); err != nil {
		t.Fatalf("mapped order does not validate: %v (%+v)", err, out)
	}
	return out
}

func TestAmazonMarketplaceFacilitatorTaxIsNotTheSellers(t *testing.T) {
	f := newLVFake(t)
	p := amzTestProvider(t, f)
	us := func(extra string) string {
		return `{"orderId":"113-0000001-0000001","createdTime":"2026-12-01T10:00:00Z","lastUpdatedTime":"2026-12-01T10:05:00Z",
		"salesChannel":{"channelName":"AMAZON","marketplaceId":"ATVPDKIKX0DER"},
		"proceeds":{"grandTotal":{"amount":"54.13","currencyCode":"USD"},"breakdowns":[
			{"type":"ITEM","subtotal":{"amount":"50.00","currencyCode":"USD"}},{"type":"TAX","subtotal":{"amount":"4.13","currencyCode":"USD"}}]},
		"fulfillment":{"fulfillmentStatus":"UNSHIPPED","fulfilledBy":"MERCHANT"},
		"orderItems":[{"orderItemId":"1","quantityOrdered":2,"product":{"asin":"B0US","sellerSku":"DT-SCARF","price":{"unitPrice":{"amount":"25.00","currencyCode":"USD"}}}}]` + extra + `}`
	}
	// the TAX dataset says Amazon is the marketplace facilitator
	o := amzMapJSON(t, p, us(`,"tax":{"taxCollections":[{"model":"MARKETPLACE_FACILITATOR","responsibleParty":"Amazon Services, Inc."}]}`))
	if !o.TaxRemittedByChannel || o.Tax.Minor != 0 || o.ChannelRemittedTax.Minor != 413 || o.Total.Minor != 5000 ||
		o.Lines[0].UnitPrice.Minor != 2500 || o.Lines[0].Discount.Minor != 0 || o.Shipping.Minor != 0 {
		t.Fatalf("facilitator order %+v", o)
	}
	// Amazon.com without the TAX dataset: US sales tax on Amazon.com is always Amazon's to remit
	if o := amzMapJSON(t, p, us("")); !o.TaxRemittedByChannel || o.Tax.Minor != 0 || o.Total.Minor != 5000 {
		t.Fatalf("Amazon.com order without the TAX dataset %+v", o)
	}
	// a dataset that names no facilitator keeps the tax the seller's (a seller registered for it)
	if o := amzMapJSON(t, p, us(`,"tax":{"taxCollections":[]}`)); o.TaxRemittedByChannel || o.Tax.Minor != 413 || o.Total.Minor != 5413 {
		t.Fatalf("seller-collected tax %+v", o)
	}
	// UK deemed-supplier VAT named on an item
	gb := amzMapJSON(t, p, `{"orderId":"202-0000002-0000002","createdTime":"2026-12-01T10:00:00Z","lastUpdatedTime":"2026-12-01T10:05:00Z",
		"salesChannel":{"channelName":"AMAZON","marketplaceId":"A1F83G8C2ARO7P"},
		"proceeds":{"grandTotal":{"amount":"24.00","currencyCode":"GBP"},"breakdowns":[
			{"type":"ITEM","subtotal":{"amount":"20.00","currencyCode":"GBP"}},{"type":"TAX","subtotal":{"amount":"4.00","currencyCode":"GBP"}}]},
		"fulfillment":{"fulfillmentStatus":"SHIPPED","fulfilledBy":"AMAZON"},
		"orderItems":[{"orderItemId":"2","quantityOrdered":1,"product":{"asin":"B0GB","sellerSku":"DT-CUSHION","price":{"unitPrice":{"amount":"20.00","currencyCode":"GBP"}}},
			"tax":{"taxCollections":[{"model":"MARKETPLACE_FACILITATOR","responsibleParty":"Amazon Services Europe S.a.r.L."}]}}]}`)
	if !gb.TaxRemittedByChannel || gb.Tax.Minor != 0 || gb.ChannelRemittedTax.Minor != 400 || gb.Total.Minor != 2000 {
		t.Fatalf("deemed-supplier order %+v", gb)
	}
	// order reads ask for the TAX dataset
	if inc := p.amzIncluded(); inc != "PROCEEDS,FULFILLMENT,PACKAGES,CANCELLATION,RECIPIENT,TAX" {
		t.Fatalf("includedData %s", inc)
	}
}

// RemitTax takes an inclusive tax out of the lines and the shipping (the total drops by the tax, the order still adds
// up) and leaves an exclusive one's lines alone.
func TestRemitTaxInclusiveAndExclusive(t *testing.T) {
	m := func(v int64) money.Amount { return money.New(v, "GBP") }
	inc := ExternalOrder{ExternalID: "x", Currency: "GBP", Lines: []ExternalLine{
		{ExternalVariantID: "a", Quantity: 3, UnitPrice: m(1000), Discount: m(100)},
		{ExternalVariantID: "b", Quantity: 1, UnitPrice: m(599), Discount: m(0)}},
		Shipping: m(400), Discount: m(0), Tax: m(650), Total: m(3000 - 100 + 599 + 400)}
	if !inc.TaxInclusive() {
		t.Fatal("fixture is not inclusive")
	}
	inc.RemitTax()
	if err := inc.Validate(); err != nil {
		t.Fatalf("inclusive order after RemitTax: %v %+v", err, inc)
	}
	sum := int64(0)
	for _, l := range inc.Lines {
		sum += l.UnitPrice.Minor*l.Quantity - l.Discount.Minor
		if l.Discount.Minor < 0 || l.UnitPrice.Minor <= 0 {
			t.Fatalf("line %+v", l)
		}
	}
	if inc.Tax.Minor != 0 || inc.ChannelRemittedTax.Minor != 650 || inc.Total.Minor != 3899-650 || sum+inc.Shipping.Minor != inc.Total.Minor {
		t.Fatalf("inclusive %+v (lines %d)", inc, sum)
	}
	again := inc
	again.RemitTax() // idempotent
	if again.Total.Minor != inc.Total.Minor || again.ChannelRemittedTax.Minor != 650 {
		t.Fatalf("second RemitTax changed the order %+v", again)
	}
	exc := ExternalOrder{ExternalID: "y", Currency: "GBP", Lines: []ExternalLine{{ExternalVariantID: "a", Quantity: 2, UnitPrice: m(2500), Discount: m(0)}},
		Shipping: m(0), Discount: m(0), Tax: m(413), Total: m(5413)}
	exc.RemitTax()
	if err := exc.Validate(); err != nil || exc.Total.Minor != 5000 || exc.Lines[0].UnitPrice.Minor != 2500 || exc.Tax.Minor != 0 {
		t.Fatalf("exclusive %+v %v", exc, err)
	}
}

// The tax Amazon withheld nets out of the sale (and out of a refund), not into the adjustments.
func TestAmazonPayoutNetsWithheldTax(t *testing.T) {
	f := newLVFake(t)
	f.on("GET", "/eu/finances/v0/financialEventGroups", f.raw(200, `{"payload":{"FinancialEventGroupList":[
		{"FinancialEventGroupId":"GRP-MF-1","ProcessingStatus":"Closed","FundTransferStatus":"Succeeded",
		 "OriginalTotal":{"CurrencyCode":"USD","CurrencyAmount":35.0},"FundTransferDate":"2026-11-29T10:00:00Z",
		 "FinancialEventGroupStart":"2026-11-15T00:00:00Z","FinancialEventGroupEnd":"2026-11-29T00:00:00Z"}]}}`))
	f.on("GET", "/eu/finances/v0/financialEventGroups/GRP-MF-1/financialEvents", f.raw(200, `{"payload":{"FinancialEvents":{
		"ShipmentEventList":[{"AmazonOrderId":"113-1","PostedDate":"2026-11-20T00:00:00Z","ShipmentItemList":[{"SellerSKU":"DT-SCARF",
			"ItemChargeList":[{"ChargeType":"Principal","ChargeAmount":{"CurrencyCode":"USD","CurrencyAmount":50.0}},
				{"ChargeType":"Tax","ChargeAmount":{"CurrencyCode":"USD","CurrencyAmount":4.13}}],
			"ItemTaxWithheldList":[{"TaxCollectionModel":"MarketplaceFacilitator","TaxesWithheld":[
				{"ChargeType":"MarketplaceFacilitatorTax-Principal","ChargeAmount":{"CurrencyCode":"USD","CurrencyAmount":-4.13}}]}],
			"ItemFeeList":[{"FeeType":"Commission","FeeAmount":{"CurrencyCode":"USD","CurrencyAmount":-7.5}}]}]}],
		"RefundEventList":[{"AmazonOrderId":"113-2","PostedDate":"2026-11-21T00:00:00Z","ShipmentItemAdjustmentList":[{"SellerSKU":"DT-SCARF",
			"ItemChargeAdjustmentList":[{"ChargeType":"Principal","ChargeAmount":{"CurrencyCode":"USD","CurrencyAmount":-7.5}},
				{"ChargeType":"Tax","ChargeAmount":{"CurrencyCode":"USD","CurrencyAmount":-0.62}}],
			"ItemTaxWithheldList":[{"TaxCollectionModel":"MarketplaceFacilitator","TaxesWithheld":[
				{"ChargeType":"MarketplaceFacilitatorTax-Principal","ChargeAmount":{"CurrencyCode":"USD","CurrencyAmount":0.62}}]}]}]}]}}}`))
	p := amzTestProvider(t, f)
	pg, err := p.ListPayouts(context.Background(), PayoutQuery{})
	lvMustNoErr(t, err)
	if len(pg.Items) != 1 {
		t.Fatalf("payouts %+v", pg)
	}
	po := pg.Items[0]
	must.NoErr(t, po.Validate())
	// 50.00 sale (54.13 charged − 4.13 withheld), 7.50 fees, 7.50 refunded (8.12 − 0.62 given back), net 35.00
	if po.Gross.Minor != 5000 || po.Fees.Minor != 750 || po.Refunds.Minor != 750 || po.Adjustments.Minor != 0 || po.Net.Minor != 3500 {
		t.Fatalf("payout %+v", po)
	}
	for _, l := range po.Lines {
		if l.Type == PayoutAdjustment {
			t.Fatalf("withheld tax left as an adjustment: %+v", l)
		}
		if l.Type == PayoutSale && (l.ExternalOrderID != "113-1" || l.Amount.Minor != 5000) {
			t.Fatalf("sale line %+v", l)
		}
	}
}

// An Amazon.com order without any tax (a state without sales tax) is still outside the merchant's tax: connect
// imports it untaxed instead of carving the workspace's own VAT out of the price.
func TestAmazonFacilitatorOrderWithoutTaxIsStillTheChannels(t *testing.T) {
	p := amzTestProvider(t, newLVFake(t))
	o := amzMapJSON(t, p, `{"orderId":"113-0000003-0000003","createdTime":"2026-12-01T10:00:00Z","lastUpdatedTime":"2026-12-01T10:05:00Z",
		"salesChannel":{"channelName":"AMAZON","marketplaceId":"ATVPDKIKX0DER"},
		"proceeds":{"grandTotal":{"amount":"50.00","currencyCode":"USD"},"breakdowns":[{"type":"ITEM","subtotal":{"amount":"50.00","currencyCode":"USD"}}]},
		"fulfillment":{"fulfillmentStatus":"UNSHIPPED","fulfilledBy":"MERCHANT"},
		"orderItems":[{"orderItemId":"1","quantityOrdered":1,"product":{"asin":"B0US","sellerSku":"DT-SCARF","price":{"unitPrice":{"amount":"50.00","currencyCode":"USD"}}}}]}`)
	if !o.TaxRemittedByChannel || o.ChannelRemittedTax.Minor != 0 || o.Total.Minor != 5000 {
		t.Fatalf("tax-free Amazon.com order %+v", o)
	}
}
