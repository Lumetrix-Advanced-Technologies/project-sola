package commerce

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- orders -----------------------------------------------------------------------------------------------------

const shopifyLineFields = `id sku title quantity variant { id } product { id }
		originalUnitPriceSet { shopMoney { amount currencyCode } }
		totalDiscountSet { shopMoney { amount currencyCode } }`

const shopifyOrderFields = `id name createdAt updatedAt processedAt cancelledAt cancelReason test
	displayFinancialStatus displayFulfillmentStatus currencyCode taxesIncluded paymentGatewayNames note email phone
	totalPriceSet { shopMoney { amount currencyCode } }
	totalShippingPriceSet { shopMoney { amount currencyCode } }
	totalTaxSet { shopMoney { amount currencyCode } }
	totalDiscountsSet { shopMoney { amount currencyCode } }
	totalRefundedSet { shopMoney { amount currencyCode } }
	customer { id displayName }
	shippingAddress { name address1 address2 city province zip countryCodeV2 phone }
	lineItems(first: 100) { pageInfo { hasNextPage endCursor } nodes { ` + shopifyLineFields + ` } }
	fulfillments(first: 10) { id status displayStatus createdAt trackingInfo(first: 1) { company number url } }`

type shopifyOrderNode struct {
	ID                       string       `json:"id"`
	Name                     string       `json:"name"`
	CreatedAt                time.Time    `json:"createdAt"`
	UpdatedAt                time.Time    `json:"updatedAt"`
	ProcessedAt              *time.Time   `json:"processedAt"`
	CancelledAt              *time.Time   `json:"cancelledAt"`
	CancelReason             string       `json:"cancelReason"`
	Test                     bool         `json:"test"`
	DisplayFinancialStatus   string       `json:"displayFinancialStatus"`
	DisplayFulfillmentStatus string       `json:"displayFulfillmentStatus"`
	CurrencyCode             string       `json:"currencyCode"`
	TaxesIncluded            bool         `json:"taxesIncluded"`
	PaymentGatewayNames      []string     `json:"paymentGatewayNames"`
	Note                     string       `json:"note"`
	Email                    string       `json:"email"`
	Phone                    string       `json:"phone"`
	TotalPriceSet            shopifyMoney `json:"totalPriceSet"`
	TotalShippingPriceSet    shopifyMoney `json:"totalShippingPriceSet"`
	TotalTaxSet              shopifyMoney `json:"totalTaxSet"`
	TotalDiscountsSet        shopifyMoney `json:"totalDiscountsSet"`
	TotalRefundedSet         shopifyMoney `json:"totalRefundedSet"` // refunded to the buyer so far (ExternalOrder.Refunded)
	Customer                 *struct {
		ID          string `json:"id"`
		DisplayName string `json:"displayName"`
	} `json:"customer"`
	ShippingAddress *struct {
		Name          string `json:"name"`
		Address1      string `json:"address1"`
		Address2      string `json:"address2"`
		City          string `json:"city"`
		Province      string `json:"province"`
		Zip           string `json:"zip"`
		CountryCodeV2 string `json:"countryCodeV2"`
		Phone         string `json:"phone"`
	} `json:"shippingAddress"`
	LineItems    shopifyLineItems         `json:"lineItems"`
	Fulfillments []shopifyFulfillmentNode `json:"fulfillments"`
}

type shopifyLineItemNode struct {
	ID       string `json:"id"`
	SKU      string `json:"sku"`
	Title    string `json:"title"`
	Quantity int64  `json:"quantity"`
	Variant  *struct {
		ID string `json:"id"`
	} `json:"variant"`
	Product *struct {
		ID string `json:"id"`
	} `json:"product"`
	OriginalUnitPriceSet shopifyMoney `json:"originalUnitPriceSet"`
	TotalDiscountSet     shopifyMoney `json:"totalDiscountSet"`
}

type shopifyLineItems struct {
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []shopifyLineItemNode `json:"nodes"`
}

// shopifyMaxLinePages bounds the follow-up reads of an order's line items (250 per page beyond the first 100).
const shopifyMaxLinePages = 20

// completeLines reads the rest of an order's line items when the order query returned only the first 100
// (2026-12-05 review: a 130-line wholesale order imported 100 lines and booked the rest as shipping). An order
// whose lines still cannot all be read is returned with LinesIncomplete (Validate refuses it; connect retries).
func (p *shopifyProvider) completeLines(ctx context.Context, n *shopifyOrderNode) {
	for i := 0; i < shopifyMaxLinePages && n.LineItems.PageInfo.HasNextPage && n.LineItems.PageInfo.EndCursor != ""; i++ {
		var d struct {
			Order *struct {
				LineItems shopifyLineItems `json:"lineItems"`
			} `json:"order"`
		}
		if err := p.gql(ctx, `query owletlyOrderLines($id: ID!, $after: String) { order(id: $id) {
	lineItems(first: 250, after: $after) { pageInfo { hasNextPage endCursor } nodes { `+shopifyLineFields+` } } } }`,
			map[string]any{"id": shopifyGID("Order", n.ID), "after": n.LineItems.PageInfo.EndCursor}, &d); err != nil || d.Order == nil {
			return // still incomplete: order() marks it
		}
		n.LineItems.Nodes = append(n.LineItems.Nodes, d.Order.LineItems.Nodes...)
		n.LineItems.PageInfo = d.Order.LineItems.PageInfo
	}
}

type shopifyFulfillmentNode struct {
	ID            string    `json:"id"`
	Status        string    `json:"status"`
	DisplayStatus string    `json:"displayStatus"`
	CreatedAt     time.Time `json:"createdAt"`
	TrackingInfo  []struct {
		Company string `json:"company"`
		Number  string `json:"number"`
		URL     string `json:"url"`
	} `json:"trackingInfo"`
}

// shopifyCOD reports a cash-on-delivery gateway: the merchant's courier collects the money. Every other gateway
// (Shopify Payments, bKash / SSLCOMMERZ apps, manual bank deposit) is money that moves outside owletly's courier.
func shopifyCOD(gateways []string) bool {
	for _, g := range gateways {
		l := strings.ToLower(strings.TrimSpace(g))
		if strings.Contains(l, "cash on delivery") || strings.Contains(l, "(cod)") || l == "cod" || l == "cash_on_delivery" {
			return true
		}
	}
	return false
}

func (f shopifyFulfillmentNode) fulfillment(orderID string) Fulfillment {
	out := Fulfillment{ExternalID: f.ID, ExternalOrderID: orderID, CreatedAt: f.CreatedAt, Status: "shipped"}
	switch strings.ToUpper(f.DisplayStatus) {
	case "DELIVERED":
		out.Status = "delivered"
	case "CANCELED", "FAILURE", "LABEL_VOIDED":
		out.Status = "cancelled"
	case "LABEL_PRINTED", "LABEL_PURCHASED", "SUBMITTED", "CONFIRMED", "READY_FOR_PICKUP":
		out.Status = "pending"
	}
	if strings.EqualFold(f.Status, "CANCELLED") {
		out.Status = "cancelled"
	}
	if len(f.TrackingInfo) > 0 {
		out.Carrier, out.TrackingNumber, out.TrackingURL = f.TrackingInfo[0].Company, f.TrackingInfo[0].Number, f.TrackingInfo[0].URL
	}
	return out
}

// order maps a Shopify order (status table: kb/architecture/integrations/shopify.md §6).
func (n shopifyOrderNode) order() ExternalOrder {
	cur := strings.ToUpper(cmp.Or(n.CurrencyCode, n.TotalPriceSet.ShopMoney.CurrencyCode))
	o := ExternalOrder{ExternalID: n.ID, Number: n.Name, Currency: cur, Note: n.Note, PlacedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt,
		Shipping: n.TotalShippingPriceSet.amount(cur), Tax: n.TotalTaxSet.amount(cur), Total: n.TotalPriceSet.amount(cur),
		Discount: money.New(0, cur), Refunded: n.TotalRefundedSet.amount(cur)}
	if n.ProcessedAt != nil && !n.ProcessedAt.IsZero() {
		o.PlacedAt = *n.ProcessedAt
	}
	if len(n.PaymentGatewayNames) > 0 {
		o.PaymentMethod = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(n.PaymentGatewayNames[0]), " ", "_"))
	}
	cod := shopifyCOD(n.PaymentGatewayNames)
	o.PlatformCollected = !cod
	fin := strings.ToUpper(n.DisplayFinancialStatus)
	switch fin {
	case "PAID":
		o.PaymentStatus = PaymentPaid
	case "PARTIALLY_REFUNDED":
		o.PaymentStatus = PaymentPartRef
	case "REFUNDED":
		o.PaymentStatus = PaymentRefunded
	default: // PENDING, AUTHORIZED, PARTIALLY_PAID, VOIDED, EXPIRED
		o.PaymentStatus = PaymentPending
		if cod {
			o.PaymentStatus = PaymentCOD
		}
	}
	ful := strings.ToUpper(n.DisplayFulfillmentStatus)
	switch {
	case n.CancelledAt != nil:
		o.Status = OrderCancelled
		o.CancelReason = strings.ToLower(n.CancelReason)
		if fin == "REFUNDED" {
			o.Status = OrderRefunded
		}
	case fin == "REFUNDED":
		o.Status = OrderRefunded
	case fin == "VOIDED" || fin == "EXPIRED":
		o.Status = OrderCancelled
	case ful == "FULFILLED":
		o.Status = OrderShipped
	case ful == "PARTIALLY_FULFILLED" || ful == "IN_PROGRESS" || ful == "PENDING_FULFILLMENT" || ful == "OPEN":
		o.Status = OrderProcessing
	case ful == "RESTOCKED":
		o.Status = OrderReturned
	case fin == "PAID" || fin == "PARTIALLY_REFUNDED" || cod:
		o.Status = OrderPaid
	default:
		o.Status = OrderPending
	}
	delivered := len(n.Fulfillments) > 0
	for _, f := range n.Fulfillments {
		ff := f.fulfillment(n.ID)
		o.Fulfillments = append(o.Fulfillments, ff)
		if ff.Status != "delivered" && ff.Status != "cancelled" {
			delivered = false
		}
	}
	if delivered && o.Status == OrderShipped {
		o.Status = OrderDelivered
	}
	if n.Customer != nil {
		o.Customer = Customer{ExternalID: n.Customer.ID, Name: n.Customer.DisplayName}
	}
	o.Customer.Email, o.Customer.Phone = n.Email, n.Phone
	if a := n.ShippingAddress; a != nil {
		o.ShippingAddress = Address{Name: a.Name, Line1: a.Address1, Line2: a.Address2, City: a.City, Region: a.Province,
			PostCode: a.Zip, Country: a.CountryCodeV2, Phone: a.Phone}
		if o.Customer.Name == "" {
			o.Customer.Name = a.Name
		}
		if o.Customer.Phone == "" {
			o.Customer.Phone = a.Phone
		}
	}
	// protected customer data not granted: Shopify returns the fields empty
	o.Customer.Masked = o.Customer.Name == "" && o.Customer.Phone == "" && o.Customer.Email == ""
	for _, li := range n.LineItems.Nodes {
		if li.Quantity <= 0 {
			continue
		}
		l := ExternalLine{ExternalLineID: li.ID, SKU: li.SKU, Title: li.Title, Quantity: li.Quantity,
			UnitPrice: li.OriginalUnitPriceSet.amount(cur), Discount: li.TotalDiscountSet.amount(cur)}
		if li.Variant != nil {
			l.ExternalVariantID = li.Variant.ID
		}
		if li.Product != nil {
			l.ExternalListingID = li.Product.ID
		}
		o.Lines = append(o.Lines, l)
	}
	o.Test = n.Test
	if n.LineItems.PageInfo.HasNextPage { // lines missing: never balance a partial order into shipping
		o.LinesIncomplete = true
		return o
	}
	// line discounts already include order-level allocations; anything unallocated (shipping discounts) or extra
	// (tips, duties) is reconciled against the authoritative total
	balanceOrder(&o)
	return o
}

// ListOrders scans orders updated at or after the cursor (sorted by id: stable while orders change). The first
// scan reads 30 days; orders closed before the connection's first scan are history and never imported (skipHistory).
func (p *shopifyProvider) ListOrders(ctx context.Context, q OrderQuery) (Page[ExternalOrder], error) {
	sc := openScan(q.Cursor, p.now(), initialOrderLookback)
	limit := q.Limit
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	vars := map[string]any{"first": limit, "query": "updated_at:>='" + shopifyDate(sc.Since) + "'"}
	if sc.Page != "" {
		vars["after"] = sc.Page
	}
	var d struct {
		Orders struct {
			PageInfo struct {
				HasNextPage bool   `json:"hasNextPage"`
				EndCursor   string `json:"endCursor"`
			} `json:"pageInfo"`
			Nodes []shopifyOrderNode `json:"nodes"`
		} `json:"orders"`
	}
	if err := p.gql(ctx, `query owletlyOrders($first: Int!, $after: String, $query: String!) {
	orders(first: $first, after: $after, query: $query, sortKey: ID) {
		pageInfo { hasNextPage endCursor }
		nodes { `+shopifyOrderFields+` }
	}
}`, vars, &d); err != nil {
		return Page[ExternalOrder]{}, err
	}
	out := Page[ExternalOrder]{}
	for _, n := range d.Orders.Nodes {
		sc.see(n.UpdatedAt)
		p.completeLines(ctx, &n)
		o := n.order()
		if sc.skipHistory(o) {
			continue
		}
		out.Items = append(out.Items, o)
	}
	if d.Orders.PageInfo.HasNextPage && d.Orders.PageInfo.EndCursor != "" {
		out.HasMore, out.Next = true, sc.more(d.Orders.PageInfo.EndCursor)
	} else {
		out.Next = sc.done(p.now())
	}
	return out, nil
}

// GetOrder pulls one order (webhooks are hints).
func (p *shopifyProvider) GetOrder(ctx context.Context, externalOrderID string) (ExternalOrder, error) {
	var d struct {
		Order *shopifyOrderNode `json:"order"`
	}
	if err := p.gql(ctx, `query owletlyOrder($id: ID!) { order(id: $id) { `+shopifyOrderFields+` } }`,
		map[string]any{"id": shopifyGID("Order", externalOrderID)}, &d); err != nil {
		return ExternalOrder{}, err
	}
	if d.Order == nil {
		return ExternalOrder{}, ErrNotFound.WithMessage("the Shopify order does not exist")
	}
	p.completeLines(ctx, d.Order)
	return d.Order.order(), nil
}

// --- fulfillment ------------------------------------------------------------------------------------------------

// CreateFulfillment fulfils the open fulfillment orders of an order with tracking. A retry with the same tracking
// number returns the existing fulfillment.
func (p *shopifyProvider) CreateFulfillment(ctx context.Context, in FulfillmentInput) (Fulfillment, error) {
	oid := shopifyGID("Order", in.ExternalOrderID)
	var d struct {
		Order *struct {
			Fulfillments      []shopifyFulfillmentNode `json:"fulfillments"`
			FulfillmentOrders struct {
				Nodes []struct {
					ID        string `json:"id"`
					Status    string `json:"status"`
					LineItems struct {
						Nodes []struct {
							ID                string `json:"id"`
							RemainingQuantity int64  `json:"remainingQuantity"`
							LineItem          struct {
								ID string `json:"id"`
							} `json:"lineItem"`
						} `json:"nodes"`
					} `json:"lineItems"`
				} `json:"nodes"`
			} `json:"fulfillmentOrders"`
		} `json:"order"`
	}
	if err := p.gql(ctx, `query owletlyFulfillmentOrders($id: ID!) { order(id: $id) {
	fulfillments(first: 20) { id status displayStatus createdAt trackingInfo(first: 1) { company number url } }
	fulfillmentOrders(first: 10) { nodes { id status lineItems(first: 100) { nodes { id remainingQuantity lineItem { id } } } } }
} }`, map[string]any{"id": oid}, &d); err != nil {
		return Fulfillment{}, err
	}
	if d.Order == nil {
		return Fulfillment{}, ErrNotFound.WithMessage("the Shopify order does not exist")
	}
	track := strings.TrimSpace(in.TrackingNumber)
	for _, f := range d.Order.Fulfillments {
		ff := f.fulfillment(oid)
		if track != "" && ff.TrackingNumber == track && ff.Status != "cancelled" {
			return ff, nil
		}
	}
	want := map[string]bool{}
	for _, id := range in.LineIDs {
		want[shopifyGID("LineItem", id)] = true
	}
	var groups []map[string]any
	for _, fo := range d.Order.FulfillmentOrders.Nodes {
		if st := strings.ToUpper(fo.Status); st != "OPEN" && st != "IN_PROGRESS" {
			continue
		}
		var lines []map[string]any
		all := true
		for _, li := range fo.LineItems.Nodes {
			if li.RemainingQuantity <= 0 {
				continue
			}
			if len(want) > 0 && !want[li.LineItem.ID] {
				all = false
				continue
			}
			lines = append(lines, map[string]any{"id": li.ID, "quantity": li.RemainingQuantity})
		}
		if len(lines) == 0 {
			continue
		}
		g := map[string]any{"fulfillmentOrderId": fo.ID}
		if !all {
			g["fulfillmentOrderLineItems"] = lines
		}
		groups = append(groups, g)
	}
	if len(groups) == 0 {
		if n := len(d.Order.Fulfillments); n > 0 { // already fulfilled on Shopify
			return d.Order.Fulfillments[n-1].fulfillment(oid), nil
		}
		return Fulfillment{}, unprocessable("nothing_to_fulfil", "the Shopify order has nothing left to fulfil")
	}
	ful := map[string]any{"lineItemsByFulfillmentOrder": groups, "notifyCustomer": in.NotifyCustomer}
	if track != "" || in.Carrier != "" {
		ti := map[string]any{"company": strings.TrimSpace(in.Carrier), "number": track}
		if strings.HasPrefix(in.TrackingURL, "https://") {
			ti["url"] = in.TrackingURL
		}
		ful["trackingInfo"] = ti
	}
	var r struct {
		FulfillmentCreate struct {
			Fulfillment *shopifyFulfillmentNode `json:"fulfillment"`
			UserErrors  []shopifyUserError      `json:"userErrors"`
		} `json:"fulfillmentCreate"`
	}
	if err := p.gql(ctx, `mutation owletlyFulfil($fulfillment: FulfillmentInput!) {
	fulfillmentCreate(fulfillment: $fulfillment) {
		fulfillment { id status displayStatus createdAt trackingInfo(first: 1) { company number url } }
		userErrors { field message }
	}
}`, map[string]any{"fulfillment": ful}, &r); err != nil {
		return Fulfillment{}, err
	}
	if err := shopifyUserErrors(r.FulfillmentCreate.UserErrors); err != nil {
		return Fulfillment{}, err
	}
	if r.FulfillmentCreate.Fulfillment == nil {
		return Fulfillment{}, unprocessable("shopify_bad_response", "Shopify did not return the fulfillment")
	}
	return r.FulfillmentCreate.Fulfillment.fulfillment(oid), nil
}

// --- payouts ----------------------------------------------------------------------------------------------------

type shopifyPayoutNode struct {
	ID              string         `json:"id"`
	IssuedAt        time.Time      `json:"issuedAt"`
	Status          string         `json:"status"`
	TransactionType string         `json:"transactionType"`
	Net             shopifyMoneyV2 `json:"net"`
	Summary         struct {
		AdjustmentsFee      shopifyMoneyV2 `json:"adjustmentsFee"`
		AdjustmentsGross    shopifyMoneyV2 `json:"adjustmentsGross"`
		ChargesFee          shopifyMoneyV2 `json:"chargesFee"`
		ChargesGross        shopifyMoneyV2 `json:"chargesGross"`
		RefundsFee          shopifyMoneyV2 `json:"refundsFee"`
		RefundsFeeGross     shopifyMoneyV2 `json:"refundsFeeGross"`
		ReservedFundsFee    shopifyMoneyV2 `json:"reservedFundsFee"`
		ReservedFundsGross  shopifyMoneyV2 `json:"reservedFundsGross"`
		RetriedPayoutsFee   shopifyMoneyV2 `json:"retriedPayoutsFee"`
		RetriedPayoutsGross shopifyMoneyV2 `json:"retriedPayoutsGross"`
	} `json:"summary"`
}

// payout maps a Shopify Payments payout: gross = charges, fees = every fee line, refunds = refunded gross, and the
// remainder (adjustments, reserves, retried payouts) is the signed adjustment so that net is exactly what reached
// the bank.
func (n shopifyPayoutNode) payout() Payout {
	cur := strings.ToUpper(n.Net.CurrencyCode)
	amt := func(m shopifyMoneyV2) int64 { return abs64(mustMinor(m.Amount, cur).Minor) }
	net := mustMinor(n.Net.Amount, cur).Minor
	if strings.EqualFold(n.TransactionType, "WITHDRAWAL") && net > 0 {
		net = -net
	}
	s := n.Summary
	gross := amt(s.ChargesGross)
	fees := amt(s.ChargesFee) + amt(s.RefundsFee) + amt(s.AdjustmentsFee) + amt(s.ReservedFundsFee) + amt(s.RetriedPayoutsFee)
	refunds := amt(s.RefundsFeeGross)
	adj := net - (gross - fees - refunds)
	issued := n.IssuedAt
	po := Payout{ExternalID: n.ID, Status: PayoutPaidOut, Currency: cur, Gross: money.New(gross, cur), Fees: money.New(fees, cur),
		Shipping: money.New(0, cur), Refunds: money.New(refunds, cur), Adjustments: money.New(adj, cur), Net: money.New(net, cur),
		PeriodEnd: &issued, PaidAt: &issued}
	po.Lines = []PayoutLine{{Type: PayoutSale, Amount: po.Gross, Description: "Shopify Payments charges"},
		{Type: PayoutFee, Amount: po.Fees.Neg(), Description: "Shopify Payments fees"}}
	if refunds != 0 {
		po.Lines = append(po.Lines, PayoutLine{Type: PayoutRefund, Amount: po.Refunds.Neg(), Description: "refunds"})
	}
	if adj != 0 {
		po.Lines = append(po.Lines, PayoutLine{Type: PayoutAdjustment, Amount: po.Adjustments, Description: "adjustments, reserves and retried payouts"})
	}
	return po
}

// ListPayouts lists Shopify Payments payouts that reached the bank (PAID). Scheduled / in-transit payouts are held
// back (the next scan starts at the oldest of them) so books only ever sees settled money; payouts issued before the
// connection are skipped (they settled sales owletly never imported). A shop without Shopify Payments (every
// Bangladeshi shop) returns an empty page.
func (p *shopifyProvider) ListPayouts(ctx context.Context, q PayoutQuery) (Page[Payout], error) {
	sc := openScan(q.Cursor, p.now(), 0) // payouts before the connection settled sales owletly never imported
	limit := q.Limit
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	since := sc.Since
	switch {
	case sc.Page != "" && !sc.QuerySince.IsZero():
		since = sc.QuerySince // the same query on every page of one scan
	case sc.Page == "" && !sc.Initial && !sc.ClosedBefore.IsZero():
		// every scan re-reads the recheck window (never before the connection): a payout that was PAID and later
		// FAILED at the bank comes back with its new status, and connect reverses its posting (2026-12-05 review)
		re := p.now().Add(-shopifyPayoutRecheck)
		if re.Before(sc.ClosedBefore) {
			re = sc.ClosedBefore
		}
		if re.Before(since) {
			since = re.UTC()
			sc.QuerySince = since
		}
	}
	vars := map[string]any{"first": limit, "query": "issued_at:>='" + since.Format("2006-01-02") + "'"}
	if sc.Page != "" {
		vars["after"] = sc.Page
	}
	var d struct {
		ShopifyPaymentsAccount *struct {
			Payouts struct {
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
				Nodes []shopifyPayoutNode `json:"nodes"`
			} `json:"payouts"`
		} `json:"shopifyPaymentsAccount"`
	}
	if err := p.gql(ctx, `query owletlyPayouts($first: Int!, $after: String, $query: String) {
	shopifyPaymentsAccount {
		payouts(first: $first, after: $after, query: $query) {
			pageInfo { hasNextPage endCursor }
			nodes { id issuedAt status transactionType net { amount currencyCode }
				summary { adjustmentsFee { amount currencyCode } adjustmentsGross { amount currencyCode }
					chargesFee { amount currencyCode } chargesGross { amount currencyCode }
					refundsFee { amount currencyCode } refundsFeeGross { amount currencyCode }
					reservedFundsFee { amount currencyCode } reservedFundsGross { amount currencyCode }
					retriedPayoutsFee { amount currencyCode } retriedPayoutsGross { amount currencyCode } } }
		}
	}
}`, vars, &d); err != nil {
		return Page[Payout]{}, err
	}
	out := Page[Payout]{}
	if d.ShopifyPaymentsAccount == nil {
		out.Next = q.Cursor
		return out, nil
	}
	pg := d.ShopifyPaymentsAccount.Payouts
	for _, n := range pg.Nodes {
		if (sc.Initial && n.IssuedAt.Before(sc.Since)) || (!sc.ClosedBefore.IsZero() && n.IssuedAt.Before(sc.ClosedBefore)) {
			continue
		}
		switch strings.ToUpper(n.Status) {
		case "PAID":
			sc.see(n.IssuedAt)
			out.Items = append(out.Items, n.payout())
		case "SCHEDULED", "IN_TRANSIT":
			sc.hold(n.IssuedAt)
		default: // FAILED, CANCELED: never reached the bank (or bounced after PAID): connect posts nothing / reverses
			sc.see(n.IssuedAt)
			po := n.payout()
			po.Status = PayoutFailed
			out.Items = append(out.Items, po)
		}
	}
	if pg.PageInfo.HasNextPage && pg.PageInfo.EndCursor != "" {
		out.HasMore, out.Next = true, sc.more(pg.PageInfo.EndCursor)
	} else {
		sc.QuerySince = time.Time{}
		out.Next = sc.done(p.now())
	}
	return out, nil
}

// shopifyPayoutRecheck is how far back every payout scan re-reads (a PAID payout can still fail at the bank).
const shopifyPayoutRecheck = 14 * 24 * time.Hour

// Revoke uninstalls owletly from the shop (appUninstall): the token dies and Shopify removes our webhooks.
func (p *shopifyProvider) Revoke(ctx context.Context) error {
	var d struct {
		AppUninstall struct {
			UserErrors []shopifyUserError `json:"userErrors"`
		} `json:"appUninstall"`
	}
	if err := p.gql(ctx, `mutation owletlyUninstall { appUninstall { app { id } userErrors { field message } } }`, nil, &d); err != nil {
		if apperr.HasCode(err, ErrUnauthorized.Code) {
			return nil // already uninstalled
		}
		return err
	}
	return shopifyUserErrors(d.AppUninstall.UserErrors)
}
