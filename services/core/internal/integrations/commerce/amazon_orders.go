package commerce

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- orders (Orders API v2026-01-01) --------------------------------------------------------------------------------

// amzMoney is the SP-API Money shape (amount is a decimal string).
type amzMoney struct {
	Amount       json.Number `json:"amount"`
	CurrencyCode string      `json:"currencyCode"`
}

func (m *amzMoney) minor(cur string) int64 {
	if m == nil {
		return 0
	}
	c := m.CurrencyCode
	if c == "" {
		c = cur
	}
	v, _ := lvMinor(string(m.Amount), c)
	return v
}

type amzBreakdown struct {
	Type     string   `json:"type"`
	Subtotal amzMoney `json:"subtotal"`
}

// amzTax is the TAX dataset of an order or an order item (includedData TAX): who collects and remits the tax.
type amzTax struct {
	TaxCollections []struct {
		Model            string `json:"model"`            // MARKETPLACE_FACILITATOR
		ResponsibleParty string `json:"responsibleParty"` // e.g. "Amazon Services, Inc."
	} `json:"taxCollections"`
}

// facilitator reports whether the marketplace collects and remits the tax (marketplace facilitator / deemed supplier).
func (t *amzTax) facilitator() bool {
	if t == nil {
		return false
	}
	for _, c := range t.TaxCollections {
		if m := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(c.Model), "_", "")); m == "MARKETPLACEFACILITATOR" {
			return true
		}
	}
	return false
}

type amzOrder struct {
	OrderID         string   `json:"orderId"`
	CreatedTime     string   `json:"createdTime"`
	LastUpdatedTime string   `json:"lastUpdatedTime"`
	Programs        []string `json:"programs"`
	SalesChannel    struct {
		ChannelName   string `json:"channelName"`
		MarketplaceID string `json:"marketplaceId"`
	} `json:"salesChannel"`
	Buyer *struct {
		BuyerName  string `json:"buyerName"`
		BuyerEmail string `json:"buyerEmail"`
	} `json:"buyer"`
	Recipient *struct {
		DeliveryAddress *struct {
			Name            string `json:"name"`
			AddressLine1    string `json:"addressLine1"`
			AddressLine2    string `json:"addressLine2"`
			AddressLine3    string `json:"addressLine3"`
			City            string `json:"city"`
			DistrictOrCount string `json:"districtOrCounty"`
			StateOrRegion   string `json:"stateOrRegion"`
			PostalCode      string `json:"postalCode"`
			CountryCode     string `json:"countryCode"`
			Phone           string `json:"phone"`
		} `json:"deliveryAddress"`
	} `json:"recipient"`
	Proceeds *struct {
		GrandTotal *amzMoney      `json:"grandTotal"`
		Breakdowns []amzBreakdown `json:"breakdowns"`
	} `json:"proceeds"`
	Fulfillment *struct {
		FulfillmentStatus string `json:"fulfillmentStatus"`
		FulfilledBy       string `json:"fulfilledBy"`
	} `json:"fulfillment"`
	OrderItems []amzOrderItem `json:"orderItems"`
	Tax        *amzTax        `json:"tax"`
	Packages   []struct {
		PackageReferenceID string `json:"packageReferenceId"`
		CreatedTime        string `json:"createdTime"`
		PackageStatus      *struct {
			Status string `json:"status"`
		} `json:"packageStatus"`
		Carrier        string `json:"carrier"`
		ShipTime       string `json:"shipTime"`
		TrackingNumber string `json:"trackingNumber"`
	} `json:"packages"`
}

type amzOrderItem struct {
	OrderItemID     string  `json:"orderItemId"`
	QuantityOrdered int64   `json:"quantityOrdered"`
	Tax             *amzTax `json:"tax"`
	Product         struct {
		ASIN      string `json:"asin"`
		Title     string `json:"title"`
		SellerSKU string `json:"sellerSku"`
		Price     *struct {
			UnitPrice *amzMoney `json:"unitPrice"`
		} `json:"price"`
	} `json:"product"`
	Proceeds *struct {
		ProceedsTotal *amzMoney      `json:"proceedsTotal"`
		Breakdowns    []amzBreakdown `json:"breakdowns"`
	} `json:"proceeds"`
	Fulfillment *struct {
		QuantityFulfilled   int64 `json:"quantityFulfilled"`
		QuantityUnfulfilled int64 `json:"quantityUnfulfilled"`
	} `json:"fulfillment"`
	Cancellation *struct {
		CancellationRequest *struct {
			CancelReason string `json:"cancelReason"`
		} `json:"cancellationRequest"`
		CancellationExecution *struct {
			CancelReason string `json:"cancelReason"`
		} `json:"cancellationExecution"`
	} `json:"cancellation"`
}

// amzOrderStatus maps fulfillment.fulfillmentStatus (+ packages) to the normalised order and payment statuses.
// Amazon collects the buyer's money (it charges at shipment); an order Amazon accepted (UNSHIPPED onwards) is
// recorded as paid on the channel (platform_collected, D-587).
func amzOrderStatus(o amzOrder) (status, payment string) {
	fs := ""
	if o.Fulfillment != nil {
		fs = strings.ToUpper(o.Fulfillment.FulfillmentStatus)
	}
	switch fs {
	case "PENDING", "PENDING_AVAILABILITY", "UNFULFILLABLE", "":
		return OrderPending, PaymentPending
	case "UNSHIPPED":
		return OrderPaid, PaymentPaid
	case "PARTIALLY_SHIPPED":
		return OrderProcessing, PaymentPaid
	case "SHIPPED":
		delivered := len(o.Packages) > 0
		for _, pk := range o.Packages {
			if pk.PackageStatus == nil || !strings.EqualFold(pk.PackageStatus.Status, "DELIVERED") {
				delivered = false
			}
		}
		if delivered {
			return OrderDelivered, PaymentPaid
		}
		return OrderShipped, PaymentPaid
	case "CANCELLED":
		return OrderCancelled, PaymentPending
	}
	return OrderPending, PaymentPending
}

// amzUSMarketplace is Amazon.com: every US state with a sales tax makes Amazon the marketplace facilitator, so the
// sales tax of an Amazon.com order is Amazon's to collect and remit even when the TAX dataset is missing.
const amzUSMarketplace = "ATVPDKIKX0DER"

// amzTaxRemitted reports whether Amazon collects and remits the order's tax (TAX dataset taxCollections model
// MARKETPLACE_FACILITATOR on the order or an item; Amazon.com without the dataset). 2026-12-05 review: the tax of
// marketplace-facilitator orders (US sales tax, UK / EU deemed-supplier VAT) was booked as the merchant's output tax.
func amzTaxRemitted(o amzOrder) bool {
	if o.Tax.facilitator() {
		return true
	}
	seen := o.Tax != nil
	for _, it := range o.OrderItems {
		if it.Tax.facilitator() {
			return true
		}
		seen = seen || it.Tax != nil
	}
	return !seen && o.SalesChannel.MarketplaceID == amzUSMarketplace
}

// amzPIIAllowed: buyer PII (BUYER) is requested only when the app holds a PII role (pii_role in the grant or app
// extras) AND the caller enforces the policy's retention (Config.PIIRetentionDays within 1..30). Without retention the
// role is not used (2026-12-05 review: with pii_role on, buyers' names, e-mails and addresses were kept forever).
func amzPIIAllowed(cfg Config) bool {
	role := strings.EqualFold(cfg.Grant.Extra["pii_role"], "true") || strings.EqualFold(cfg.App.Extra["pii_role"], "true")
	return role && cfg.PIIRetentionDays > 0 && cfg.PIIRetentionDays <= AmazonPIIRetentionDays
}

// amzIncluded is the includedData of order reads (BUYER only with a PII role: v2026-01-01 returns PII by role).
func (p *amzProvider) amzIncluded() string {
	inc := []string{"PROCEEDS", "FULFILLMENT", "PACKAGES", "CANCELLATION", "RECIPIENT", "TAX"}
	if p.pii {
		inc = append(inc, "BUYER")
	}
	return strings.Join(inc, ",")
}

// mapOrder normalises an SP-API order.
func (p *amzProvider) mapOrder(o amzOrder) ExternalOrder {
	cur := p.primary.Currency
	if o.Proceeds != nil && o.Proceeds.GrandTotal != nil && o.Proceeds.GrandTotal.CurrencyCode != "" {
		cur = o.Proceeds.GrandTotal.CurrencyCode
	} else {
		for _, it := range o.OrderItems {
			if it.Product.Price != nil && it.Product.Price.UnitPrice != nil && it.Product.Price.UnitPrice.CurrencyCode != "" {
				cur = it.Product.Price.UnitPrice.CurrencyCode
				break
			}
		}
	}
	cur = strings.ToUpper(cur)
	if mp, ok := amzMarketplaceFor(o.SalesChannel.MarketplaceID); ok && cur == "" {
		cur = mp.Currency
	}
	status, pay := amzOrderStatus(o)
	out := ExternalOrder{ExternalID: o.OrderID, Number: o.OrderID, Status: status, PaymentStatus: pay, PaymentMethod: "amazon",
		PlatformCollected: true, Currency: cur, PlacedAt: lvTime(o.CreatedTime), UpdatedAt: lvTime(o.LastUpdatedTime)}
	if o.Fulfillment != nil && strings.EqualFold(o.Fulfillment.FulfilledBy, "AMAZON") {
		out.FulfilledByChannel = true
	}
	z := func(v int64) money.Amount { return money.New(v, cur) }
	itemDiscounts := false
	var shipping, tax int64
	for _, it := range o.OrderItems {
		if it.Cancellation != nil && it.Cancellation.CancellationExecution != nil && out.CancelReason == "" {
			out.CancelReason = lvClean(it.Cancellation.CancellationExecution.CancelReason, 200)
		}
		qty := it.QuantityOrdered
		if qty <= 0 {
			continue // a cancelled item
		}
		var lineTotal, disc int64
		haveItem := false
		if it.Proceeds != nil {
			for _, b := range it.Proceeds.Breakdowns {
				v := b.Subtotal.minor(cur)
				switch strings.ToUpper(b.Type) {
				case "ITEM":
					lineTotal, haveItem = lineTotal+v, true
				case "DISCOUNT":
					disc += lvAbs(v)
					itemDiscounts = true
				case "TAX":
					tax += v
				case "SHIPPING", "GIFT_WRAP", "COD_FEE", "OTHER":
					shipping += v
				}
			}
		}
		if !haveItem && it.Product.Price != nil && it.Product.Price.UnitPrice != nil {
			lineTotal = it.Product.Price.UnitPrice.minor(cur) * qty
		}
		unit, extra := lvSplitLine(lineTotal, qty)
		out.Lines = append(out.Lines, ExternalLine{ExternalLineID: it.OrderItemID, ExternalListingID: it.Product.ASIN,
			ExternalVariantID: it.Product.SellerSKU, SKU: it.Product.SellerSKU, Title: lvClean(it.Product.Title, 300), Quantity: qty,
			UnitPrice: z(unit), Discount: z(disc + extra)})
	}
	if o.Proceeds != nil {
		if len(o.Proceeds.Breakdowns) > 0 { // order-level breakdowns aggregate the items: they win over the item sums
			shipping, tax = 0, 0
			for _, b := range o.Proceeds.Breakdowns {
				v := b.Subtotal.minor(cur)
				switch strings.ToUpper(b.Type) {
				case "TAX":
					tax += v
				case "SHIPPING", "GIFT_WRAP", "COD_FEE", "OTHER", "DELIVERY_TIP":
					shipping += v
				case "DISCOUNT":
					if !itemDiscounts {
						out.Discount = z(lvAbs(v))
					}
				}
			}
		}
		if o.Proceeds.GrandTotal != nil {
			out.Total = z(o.Proceeds.GrandTotal.minor(cur))
		}
	}
	out.Shipping, out.Tax = z(max(shipping, 0)), z(max(tax, 0))
	if out.Discount.Currency == "" {
		out.Discount = z(0)
	}
	if len(out.Lines) == 0 { // a fully cancelled order: keep its identity so connect can record the skip
		for _, it := range o.OrderItems {
			out.Lines = append(out.Lines, ExternalLine{ExternalLineID: it.OrderItemID, ExternalListingID: it.Product.ASIN,
				ExternalVariantID: it.Product.SellerSKU, SKU: it.Product.SellerSKU, Title: lvClean(it.Product.Title, 300), Quantity: 1,
				UnitPrice: z(0), Discount: z(0)})
			break
		}
		out.Total = z(0)
	}
	if amzTaxRemitted(o) {
		out.RemitTax() // not the seller's tax: the order is owed (and imported) without it
	}
	if o.Buyer != nil && (o.Buyer.BuyerName != "" || o.Buyer.BuyerEmail != "") {
		out.Customer = Customer{Name: lvClean(o.Buyer.BuyerName, 200), Email: lvClean(o.Buyer.BuyerEmail, 200)}
	} else {
		out.Customer = Customer{Masked: true} // no PII role: Amazon withholds the buyer
	}
	if o.Recipient != nil && o.Recipient.DeliveryAddress != nil {
		a := o.Recipient.DeliveryAddress
		line2 := strings.TrimSpace(strings.Join([]string{a.AddressLine2, a.AddressLine3}, " "))
		out.ShippingAddress = Address{Name: lvClean(a.Name, 200), Line1: lvClean(a.AddressLine1, 300), Line2: lvClean(line2, 300),
			City: lvClean(a.City, 120), District: lvClean(a.DistrictOrCount, 120), Region: lvClean(a.StateOrRegion, 120),
			PostCode: lvClean(a.PostalCode, 20), Country: strings.ToUpper(a.CountryCode), Phone: lvClean(a.Phone, 40)}
		out.ShippingAddress.IsComplete = a.AddressLine1 != "" && a.City != ""
	}
	for _, pk := range o.Packages {
		st := "shipped"
		if pk.PackageStatus != nil {
			switch strings.ToUpper(pk.PackageStatus.Status) {
			case "DELIVERED":
				st = "delivered"
			case "PENDING":
				st = "pending"
			case "CANCELLED", "UNDELIVERABLE":
				st = "cancelled"
			}
		}
		at := lvTime(pk.ShipTime)
		if at.IsZero() {
			at = lvTime(pk.CreatedTime)
		}
		out.Fulfillments = append(out.Fulfillments, Fulfillment{ExternalID: pk.PackageReferenceID, ExternalOrderID: o.OrderID, Status: st,
			Carrier: lvClean(pk.Carrier, 60), TrackingNumber: lvClean(pk.TrackingNumber, 120), ByChannel: out.FulfilledByChannel, CreatedAt: at})
	}
	return out
}

// amzOrderCursor is the orders sync position: the lastUpdatedAfter window start, the pagination token of the
// window being read (valid 24 h, used with the same parameters) and the newest lastUpdatedTime seen in it.
type amzOrderCursor struct {
	After string `json:"a"`
	Token string `json:"t,omitempty"`
	Max   string `json:"m,omitempty"`
}

// ListOrders pages searchOrders by lastUpdatedAfter. The first sync looks back 30 days.
func (p *amzProvider) ListOrders(ctx context.Context, q OrderQuery) (Page[ExternalOrder], error) {
	var c amzOrderCursor
	if err := lvDecodeCursor(q.Cursor, &c); err != nil {
		return Page[ExternalOrder]{}, err
	}
	now := p.http.now()
	if lvTime(c.After).IsZero() {
		c = amzOrderCursor{After: now.Add(-amzInitialWindow).Format(time.RFC3339)}
	}
	params := url.Values{"marketplaceIds": {strings.Join(p.marketplaces, ",")}, "lastUpdatedAfter": {c.After},
		"maxResultsPerPage": {strconv.Itoa(lvLimit(q.Limit, 100, 100))}, "includedData": {p.amzIncluded()}}
	if c.Token != "" {
		params.Set("paginationToken", c.Token)
	}
	var resp struct {
		Orders     []amzOrder `json:"orders"`
		Pagination *struct {
			NextToken string `json:"nextToken"`
		} `json:"pagination"`
		LastUpdatedBefore string `json:"lastUpdatedBefore"`
	}
	err := p.call(ctx, http.MethodGet, "/orders/"+amzOrdersVersion+"/orders", params, nil, &resp)
	if err != nil && c.Token != "" && apperr.HasCode(err, "channel_rejected") {
		// the token expired (24 h): read the window again from its start (imports are idempotent)
		c.Token = ""
		params.Del("paginationToken")
		err = p.call(ctx, http.MethodGet, "/orders/"+amzOrdersVersion+"/orders", params, nil, &resp)
	}
	if err != nil {
		return Page[ExternalOrder]{}, err
	}
	maxSeen := lvTime(c.Max)
	out := Page[ExternalOrder]{Items: make([]ExternalOrder, 0, len(resp.Orders))}
	for _, o := range resp.Orders {
		out.Items = append(out.Items, p.mapOrder(o))
		if t := lvTime(o.LastUpdatedTime); t.After(maxSeen) {
			maxSeen = t
		}
	}
	next := amzOrderCursor{After: c.After}
	if !maxSeen.IsZero() {
		next.Max = maxSeen.Format(time.RFC3339)
	}
	if resp.Pagination != nil && resp.Pagination.NextToken != "" {
		next.Token = resp.Pagination.NextToken
		out.HasMore = true
	} else {
		// the window is read: the next one starts where Amazon's window ended (lastUpdatedBefore) or at the
		// newest update seen; orders updated at exactly that instant are read again (imports are idempotent)
		start := lvTime(c.After)
		if t := lvTime(resp.LastUpdatedBefore); t.After(start) {
			start = t
		}
		if maxSeen.After(start) {
			start = maxSeen
		}
		next = amzOrderCursor{After: start.Format(time.RFC3339)}
	}
	out.Next = lvEncodeCursor(next)
	return out, nil
}

// GetOrder reads one order (webhook hint pull, fulfillment checks).
func (p *amzProvider) GetOrder(ctx context.Context, id string) (ExternalOrder, error) {
	o, err := p.getOrder(ctx, id)
	if err != nil {
		return ExternalOrder{}, err
	}
	return p.mapOrder(o), nil
}

func (p *amzProvider) getOrder(ctx context.Context, id string) (amzOrder, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return amzOrder{}, ErrNotFound
	}
	var resp struct {
		Order amzOrder `json:"order"`
	}
	if err := p.call(ctx, http.MethodGet, "/orders/"+amzOrdersVersion+"/orders/"+url.PathEscape(id),
		url.Values{"includedData": {p.amzIncluded()}}, nil, &resp); err != nil {
		return amzOrder{}, err
	}
	if resp.Order.OrderID == "" {
		return amzOrder{}, ErrNotFound
	}
	return resp.Order, nil
}

// amzCarriers maps carriers to Amazon's CarrierCode values; anything else is sent as "Other" with the name.
var amzCarriers = map[string]string{
	"ups": "UPS", "usps": "USPS", "fedex": "FedEx", "dhl": "DHL", "dhl express": "DHL", "royal mail": "Royal Mail",
	"dpd": "DPD", "hermes": "Hermes", "evri": "Evri", "gls": "GLS", "canada post": "Canada Post", "japan post": "Japan Post",
	"yamato": "Yamato Transport", "aramex": "Aramex", "blue dart": "Blue Dart", "delhivery": "Delhivery", "india post": "India Post",
	"australia post": "Australia Post", "sf express": "SF Express", "4px": "4PX", "yunexpress": "YunExpress", "cainiao": "Cainiao",
}

// CreateFulfillment confirms shipment of a merchant-fulfilled order (Orders API v0 confirmShipment). Amazon ships
// FBA orders itself. A retry with the same tracking number returns the existing package (idempotent).
func (p *amzProvider) CreateFulfillment(ctx context.Context, in FulfillmentInput) (Fulfillment, error) {
	if strings.TrimSpace(in.TrackingNumber) == "" {
		return Fulfillment{}, apperr.Invalid("Amazon needs a tracking number", apperr.Field("tracking_number", "required", "Amazon needs a tracking number"))
	}
	o, err := p.getOrder(ctx, in.ExternalOrderID)
	if err != nil {
		return Fulfillment{}, err
	}
	if o.Fulfillment != nil && strings.EqualFold(o.Fulfillment.FulfilledBy, "AMAZON") {
		return Fulfillment{}, apperr.Unprocessable("channel_fulfils", "Amazon ships this order (FBA); no shipment confirmation is needed")
	}
	for _, pk := range o.Packages {
		if strings.EqualFold(strings.TrimSpace(pk.TrackingNumber), strings.TrimSpace(in.TrackingNumber)) {
			return Fulfillment{ExternalID: pk.PackageReferenceID, ExternalOrderID: o.OrderID, Status: "shipped", Carrier: pk.Carrier,
				TrackingNumber: pk.TrackingNumber, CreatedAt: lvTime(pk.ShipTime)}, nil
		}
	}
	want := map[string]bool{}
	for _, id := range in.LineIDs {
		want[id] = true
	}
	type item struct {
		OrderItemID string `json:"orderItemId"`
		Quantity    int64  `json:"quantity"`
	}
	var items []item
	for _, it := range o.OrderItems {
		if len(want) > 0 && !want[it.OrderItemID] {
			continue
		}
		q := it.QuantityOrdered
		if it.Fulfillment != nil {
			q = it.Fulfillment.QuantityUnfulfilled
			if q == 0 && it.Fulfillment.QuantityFulfilled == 0 {
				q = it.QuantityOrdered
			}
		}
		if q > 0 {
			items = append(items, item{OrderItemID: it.OrderItemID, Quantity: q})
		}
	}
	if len(items) == 0 {
		return Fulfillment{}, apperr.Unprocessable("nothing_to_ship", "every item of this Amazon order is already shipped or cancelled")
	}
	carrier, name := "Other", strings.TrimSpace(in.Carrier)
	if c, ok := amzCarriers[strings.ToLower(name)]; ok {
		carrier = c
	}
	pkg := map[string]any{"packageReferenceId": strconv.Itoa(len(o.Packages) + 1), "carrierCode": carrier,
		"trackingNumber": strings.TrimSpace(in.TrackingNumber), "shipDate": p.http.now().Format(time.RFC3339), "orderItems": items}
	if carrier == "Other" {
		pkg["carrierName"] = lvClean(cmp.Or(name, "Courier"), 60)
	}
	mp := o.SalesChannel.MarketplaceID
	if mp == "" {
		mp = p.primary.ID
	}
	if err := p.call(ctx, http.MethodPost, "/orders/v0/orders/"+url.PathEscape(o.OrderID)+"/shipmentConfirmation", nil,
		map[string]any{"marketplaceId": mp, "packageDetail": pkg}, nil); err != nil {
		return Fulfillment{}, err
	}
	return Fulfillment{ExternalID: pkg["packageReferenceId"].(string), ExternalOrderID: o.OrderID, Status: "shipped",
		Carrier: cmp.Or(name, carrier), TrackingNumber: strings.TrimSpace(in.TrackingNumber), TrackingURL: in.TrackingURL,
		CreatedAt: p.http.now()}, nil
}
