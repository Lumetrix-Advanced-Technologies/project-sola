package commerce

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- orders -----------------------------------------------------------------------------------------------------

type darazAddress struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Phone     string `json:"phone"`
	Address1  string `json:"address1"`
	Address2  string `json:"address2"`
	Address3  string `json:"address3"`
	Address4  string `json:"address4"`
	Address5  string `json:"address5"`
	City      string `json:"city"`
	PostCode  string `json:"post_code"`
	Country   string `json:"country"`
}

type darazOrder struct {
	OrderID           flexString   `json:"order_id"`
	OrderNumber       flexString   `json:"order_number"`
	CreatedAt         string       `json:"created_at"`
	UpdatedAt         string       `json:"updated_at"`
	Price             flexString   `json:"price"`
	ShippingFee       flexString   `json:"shipping_fee"`
	PaymentMethod     string       `json:"payment_method"`
	Statuses          []string     `json:"statuses"`
	CustomerFirstName string       `json:"customer_first_name"`
	CustomerLastName  string       `json:"customer_last_name"`
	BuyerNote         string       `json:"buyer_note"`
	AddressShipping   darazAddress `json:"address_shipping"`
}

type darazItem struct {
	OrderItemID       flexString `json:"order_item_id"`
	OrderID           flexString `json:"order_id"`
	ProductID         flexString `json:"product_id"`
	SkuID             flexString `json:"sku_id"`
	SKU               string     `json:"sku"`
	ShopSKU           string     `json:"shop_sku"`
	Name              string     `json:"name"`
	Status            string     `json:"status"`
	ItemPrice         flexString `json:"item_price"`
	PaidPrice         flexString `json:"paid_price"`
	VoucherSeller     flexString `json:"voucher_seller"`
	VoucherPlatform   flexString `json:"voucher_platform"`
	Currency          string     `json:"currency"`
	TrackingCode      string     `json:"tracking_code"`
	ShipmentProvider  string     `json:"shipment_provider"`
	PackageID         string     `json:"package_id"`
	DeliveryOptionSOF flexString `json:"delivery_option_sof"`
	UpdatedAt         string     `json:"updated_at"`
	Reason            string     `json:"reason"`
}

// darazItemStatus maps an order-item status (table in the integration doc §6).
func darazItemStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "unpaid":
		return OrderPending
	case "pending", "topack":
		return OrderPaid
	case "packed", "ready_to_ship", "ready_to_ship_pending", "repacked", "toship":
		return OrderProcessing
	case "shipped", "lost_by_3pl", "damaged_by_3pl": // left the seller; Daraz settles losses in the statement
		return OrderShipped
	case "delivered":
		return OrderDelivered
	case "canceled", "cancelled":
		return OrderCancelled
	case "returned", "failed", "shipped_back", "shipped_back_success", "shipped_back_failed", "package_scrapped", "back_to_shipper":
		return OrderReturned
	}
	return OrderPending
}

var darazStatusRank = map[string]int{OrderPending: 0, OrderPaid: 1, OrderProcessing: 2, OrderShipped: 3, OrderDelivered: 4, OrderReturned: 5}

// darazOrderStatus aggregates item statuses: cancelled only when every item is; otherwise the least advanced of the
// live items (returned only when every live item came back).
func darazOrderStatus(items []darazItem) string {
	live := []string{}
	for _, it := range items {
		if st := darazItemStatus(it.Status); st != OrderCancelled {
			live = append(live, st)
		}
	}
	if len(live) == 0 {
		return OrderCancelled
	}
	allReturned := true
	best := OrderReturned
	for _, st := range live {
		if st != OrderReturned {
			allReturned = false
			if darazStatusRank[st] < darazStatusRank[best] {
				best = st
			}
		}
	}
	if allReturned {
		return OrderReturned
	}
	return best
}

func (p *darazProvider) order(o darazOrder, items []darazItem) ExternalOrder {
	cur := p.venture.currency
	id := o.OrderID.String()
	out := ExternalOrder{ExternalID: id, Number: cmp.Or(o.OrderNumber.String(), id), Currency: cur, PlatformCollected: true,
		FulfilledByChannel: true, Note: o.BuyerNote, PlacedAt: p.darazTime(o.CreatedAt), UpdatedAt: p.darazTime(o.UpdatedAt),
		Discount: money.New(0, cur), Tax: money.New(0, cur), Shipping: mustMinor(o.ShippingFee.String(), cur)}
	out.Status = darazOrderStatus(items)
	method := strings.ToLower(strings.TrimSpace(o.PaymentMethod))
	out.PaymentMethod = "daraz_" + cmp.Or(strings.ReplaceAll(method, " ", "_"), "unknown")
	switch {
	case out.Status == OrderPending:
		out.PaymentStatus = PaymentPending
	case out.Status == OrderReturned || out.Status == OrderRefunded:
		out.PaymentStatus = PaymentRefunded
	case method == "cod" || strings.Contains(method, "cash"):
		out.PaymentStatus = PaymentCOD // Daraz collects it on delivery
		if out.Status == OrderDelivered {
			out.PaymentStatus = PaymentPaid
		}
	default:
		out.PaymentStatus = PaymentPaid
	}
	if out.Status == OrderCancelled && out.PaymentStatus == PaymentPaid {
		out.PaymentStatus = PaymentRefunded
	}
	type group struct {
		line ExternalLine
		ids  []string
	}
	groups := map[string]*group{}
	var order []string
	allCancelled := out.Status == OrderCancelled
	packages := map[string]bool{}
	for _, it := range items {
		if it.DeliveryOptionSOF.String() == "1" {
			out.FulfilledByChannel = false // seller own fleet
		}
		if !allCancelled && darazItemStatus(it.Status) == OrderCancelled {
			continue
		}
		vid := darazVariantID(it.ProductID.String(), it.SkuID.String())
		if vid == "" {
			vid = it.SKU
		}
		g := groups[vid]
		if g == nil {
			g = &group{line: ExternalLine{ExternalVariantID: vid, ExternalListingID: it.ProductID.String(), SKU: it.SKU, Title: it.Name,
				UnitPrice: mustMinor(it.ItemPrice.String(), cur), Discount: money.New(0, cur)}}
			groups[vid] = g
			order = append(order, vid)
		}
		g.line.Quantity++
		g.line.Discount = money.New(g.line.Discount.Minor+abs64(mustMinor(it.VoucherSeller.String(), cur).Minor), cur)
		g.ids = append(g.ids, it.OrderItemID.String())
		if it.TrackingCode != "" && !packages[it.TrackingCode] {
			packages[it.TrackingCode] = true
			st := "shipped"
			switch darazItemStatus(it.Status) {
			case OrderProcessing, OrderPaid:
				st = "pending"
			case OrderDelivered:
				st = "delivered"
			case OrderCancelled:
				st = "cancelled"
			}
			out.Fulfillments = append(out.Fulfillments, Fulfillment{ExternalID: cmp.Or(it.PackageID, it.TrackingCode), ExternalOrderID: id,
				Status: st, Carrier: it.ShipmentProvider, TrackingNumber: it.TrackingCode, ByChannel: it.DeliveryOptionSOF.String() != "1",
				CreatedAt: p.darazTime(it.UpdatedAt)})
		}
		if it.Reason != "" && out.CancelReason == "" && darazItemStatus(it.Status) == OrderCancelled {
			out.CancelReason = platformMessage(it.Reason)
		}
	}
	sum := int64(0)
	for _, k := range order {
		g := groups[k]
		g.line.ExternalLineID = strings.Join(g.ids, ",")
		out.Lines = append(out.Lines, g.line)
		sum += g.line.UnitPrice.Minor*g.line.Quantity - g.line.Discount.Minor
	}
	// the seller's side of the order: item prices less seller-funded vouchers, plus the shipping the buyer paid
	// (platform vouchers are funded by Daraz and settled in the statement)
	out.Total = money.New(sum+out.Shipping.Minor, cur)
	a := o.AddressShipping
	phone := a.Phone
	masked := strings.Contains(phone, "*")
	if masked {
		phone = ""
	}
	out.ShippingAddress = Address{Name: strings.TrimSpace(a.FirstName + " " + a.LastName), Line1: a.Address1, Line2: a.Address2,
		Area: a.Address5, City: cmp.Or(a.Address4, a.City), Region: a.Address3, PostCode: a.PostCode, Country: p.region, Phone: phone}
	out.Customer = Customer{Name: strings.TrimSpace(o.CustomerFirstName + " " + o.CustomerLastName), Phone: phone, Masked: masked || phone == ""}
	return out
}

// orderItems fetches the items of up to 50 orders (GetMultipleOrderItems).
func (p *darazProvider) orderItems(ctx context.Context, ids []string) (map[string][]darazItem, error) {
	out := map[string][]darazItem{}
	for start := 0; start < len(ids); start += darazOrderItemBatch {
		chunk := ids[start:min(start+darazOrderItemBatch, len(ids))]
		var d []struct {
			OrderID    flexString  `json:"order_id"`
			OrderItems []darazItem `json:"order_items"`
		}
		if err := p.get(ctx, "/orders/items/get", map[string]string{"order_ids": "[" + strings.Join(chunk, ",") + "]"}, &d); err != nil {
			return nil, err
		}
		for _, o := range d {
			out[o.OrderID.String()] = append(out[o.OrderID.String()], o.OrderItems...)
		}
	}
	return out, nil
}

// ListOrders scans orders updated at or after the cursor, sorted by creation (stable while orders change), and
// fetches their items in one call per page. The first scan reads 30 days; closed history is never imported.
func (p *darazProvider) ListOrders(ctx context.Context, q OrderQuery) (Page[ExternalOrder], error) {
	sc := openScan(q.Cursor, p.c.now(), initialOrderLookback)
	limit := q.Limit
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	offset, _ := strconv.Atoi(sc.Page)
	var d struct {
		CountTotal flexString   `json:"countTotal"`
		Orders     []darazOrder `json:"orders"`
	}
	if err := p.get(ctx, "/orders/get", map[string]string{"update_after": darazISO(sc.Since), "sort_by": "created_at",
		"sort_direction": "ASC", "offset": strconv.Itoa(max(offset, 0)), "limit": strconv.Itoa(limit)}, &d); err != nil {
		return Page[ExternalOrder]{}, err
	}
	ids := make([]string, 0, len(d.Orders))
	for _, o := range d.Orders {
		ids = append(ids, o.OrderID.String())
	}
	items := map[string][]darazItem{}
	if len(ids) > 0 {
		var err error
		if items, err = p.orderItems(ctx, ids); err != nil {
			return Page[ExternalOrder]{}, err
		}
	}
	out := Page[ExternalOrder]{}
	for _, o := range d.Orders {
		if o.masked(items[o.OrderID.String()]) {
			return Page[ExternalOrder]{}, errDarazMasked
		}
		sc.see(p.darazTime(o.UpdatedAt))
		eo := p.order(o, items[o.OrderID.String()])
		if sc.skipHistory(eo) {
			continue
		}
		out.Items = append(out.Items, eo)
	}
	next := offset + len(d.Orders)
	total, _ := strconv.Atoi(d.CountTotal.String())
	if len(d.Orders) == limit && (total == 0 || next < total) {
		out.HasMore, out.Next = true, sc.more(strconv.Itoa(next))
	} else {
		out.Next = sc.done(p.c.now())
	}
	return out, nil
}

// GetOrder pulls one order with its items (webhooks are hints).
func (p *darazProvider) GetOrder(ctx context.Context, externalOrderID string) (ExternalOrder, error) {
	id := strings.TrimSpace(externalOrderID)
	var o darazOrder
	if err := p.get(ctx, "/order/get", map[string]string{"order_id": id}, &o); err != nil {
		return ExternalOrder{}, err
	}
	if o.OrderID == "" {
		return ExternalOrder{}, ErrNotFound.WithMessage("the Daraz order does not exist")
	}
	var items []darazItem
	if err := p.get(ctx, "/order/items/get", map[string]string{"order_id": id}, &items); err != nil {
		return ExternalOrder{}, err
	}
	if o.masked(items) {
		return ExternalOrder{}, errDarazMasked
	}
	return p.order(o, items), nil
}

// --- fulfillment ------------------------------------------------------------------------------------------------

// CreateFulfillment marks items ready to ship. With a tracking number (the seller's own courier, "dropship"):
// SetStatusToReadyToShip with shipment_provider + tracking_number. Without one (Daraz logistics): Pack with
// shipping_allocate_type TFS (Daraz allocates the carrier and returns the tracking number) then ReadyToShip on the
// package. A retry finds the items already packed / ready to ship and returns their package.
func (p *darazProvider) CreateFulfillment(ctx context.Context, in FulfillmentInput) (Fulfillment, error) {
	oid := strings.TrimSpace(in.ExternalOrderID)
	var items []darazItem
	if err := p.get(ctx, "/order/items/get", map[string]string{"order_id": oid}, &items); err != nil {
		return Fulfillment{}, err
	}
	if len(items) == 0 {
		return Fulfillment{}, ErrNotFound.WithMessage("the Daraz order has no items")
	}
	want := map[string]bool{}
	for _, l := range in.LineIDs {
		for _, id := range strings.Split(l, ",") {
			if id = strings.TrimSpace(id); id != "" {
				want[id] = true
			}
		}
	}
	track := strings.TrimSpace(in.TrackingNumber)
	var todo []string
	var done *Fulfillment
	for _, it := range items {
		iid := it.OrderItemID.String()
		if len(want) > 0 && !want[iid] {
			continue
		}
		switch darazItemStatus(it.Status) {
		case OrderPaid:
			todo = append(todo, iid)
		case OrderProcessing, OrderShipped, OrderDelivered:
			if track == "" || it.TrackingCode == track {
				f := Fulfillment{ExternalID: cmp.Or(it.PackageID, it.TrackingCode), ExternalOrderID: oid, Status: "pending",
					Carrier: it.ShipmentProvider, TrackingNumber: it.TrackingCode, ByChannel: track == "", CreatedAt: p.c.now()}
				done = &f
			}
		}
	}
	if len(todo) == 0 {
		if done != nil {
			return *done, nil
		}
		return Fulfillment{}, unprocessable("nothing_to_fulfil", "the Daraz order has no item waiting to be packed")
	}
	ids := "[" + strings.Join(todo, ",") + "]"
	if track != "" {
		if strings.TrimSpace(in.Carrier) == "" {
			return Fulfillment{}, unprocessable("carrier_required", "a shipment provider is required with a tracking number")
		}
		if _, err := p.post(ctx, "/order/rts", map[string]string{"delivery_type": "dropship", "order_item_ids": ids,
			"shipment_provider": strings.TrimSpace(in.Carrier), "tracking_number": track}); err != nil {
			return Fulfillment{}, err
		}
		return Fulfillment{ExternalID: track, ExternalOrderID: oid, Status: "pending", Carrier: strings.TrimSpace(in.Carrier),
			TrackingNumber: track, TrackingURL: in.TrackingURL, CreatedAt: p.c.now()}, nil
	}
	packReq, _ := json.Marshal(map[string]any{"pack_order_list": []map[string]any{{"order_id": oid, "order_item_list": todo}},
		"delivery_type": "dropship", "shipping_allocate_type": "TFS"})
	env, err := p.post(ctx, "/order/fulfill/pack", map[string]string{"packReq": string(packReq)})
	if err != nil {
		return Fulfillment{}, err
	}
	var pr struct {
		Success   flexString `json:"success"`
		ErrorCode flexString `json:"error_code"`
		ErrorMsg  string     `json:"error_msg"`
		Data      struct {
			PackOrderList []struct {
				OrderItemList []struct {
					OrderItemID      flexString `json:"order_item_id"`
					ItemErrCode      flexString `json:"item_err_code"`
					Msg              string     `json:"msg"`
					TrackingNumber   string     `json:"tracking_number"`
					ShipmentProvider string     `json:"shipment_provider"`
					PackageID        string     `json:"package_id"`
				} `json:"order_item_list"`
			} `json:"pack_order_list"`
		} `json:"data"`
	}
	_ = json.Unmarshal(env.Result, &pr)
	var f Fulfillment
	pkgs := map[string]bool{}
	for _, po := range pr.Data.PackOrderList {
		for _, it := range po.OrderItemList {
			if c := it.ItemErrCode.String(); c != "" && c != "0" {
				return Fulfillment{}, unprocessable("daraz_pack_refused", "Daraz refused to pack the item: "+cmp.Or(it.Msg, c))
			}
			if it.PackageID != "" {
				pkgs[it.PackageID] = true
				f = Fulfillment{ExternalID: it.PackageID, ExternalOrderID: oid, Status: "pending", Carrier: it.ShipmentProvider,
					TrackingNumber: it.TrackingNumber, ByChannel: true, CreatedAt: p.c.now()}
			}
		}
	}
	if len(pkgs) == 0 {
		return Fulfillment{}, unprocessable("daraz_pack_refused", "Daraz did not create a package: "+cmp.Or(pr.ErrorMsg, pr.ErrorCode.String()))
	}
	var list []map[string]string
	for id := range pkgs {
		list = append(list, map[string]string{"package_id": id})
	}
	sort.Slice(list, func(i, j int) bool { return list[i]["package_id"] < list[j]["package_id"] })
	rtsReq, _ := json.Marshal(map[string]any{"packages": list})
	env, err = p.post(ctx, "/order/package/rts", map[string]string{"readyToShipReq": string(rtsReq)})
	if err != nil {
		return Fulfillment{}, err
	}
	var rr struct {
		Data struct {
			Packages []struct {
				PackageID   string     `json:"package_id"`
				ItemErrCode flexString `json:"item_err_code"`
				Msg         string     `json:"msg"`
			} `json:"packages"`
		} `json:"data"`
	}
	_ = json.Unmarshal(env.Result, &rr)
	for _, pk := range rr.Data.Packages {
		if c := pk.ItemErrCode.String(); c != "" && c != "0" {
			return Fulfillment{}, unprocessable("daraz_rts_refused", "Daraz refused ready-to-ship: "+cmp.Or(pk.Msg, c))
		}
	}
	return f, nil
}

// --- payouts ----------------------------------------------------------------------------------------------------

type darazStatement struct {
	StatementNumber    string     `json:"statement_number"`
	CreatedAt          string     `json:"created_at"`
	UpdatedAt          string     `json:"updated_at"`
	OpeningBalance     flexString `json:"opening_balance"`
	ClosingBalance     flexString `json:"closing_balance"`
	ItemRevenue        flexString `json:"item_revenue"`
	OtherRevenueTotal  flexString `json:"other_revenue_total"`
	FeesTotal          flexString `json:"fees_total"`
	FeesOnRefundsTotal flexString `json:"fees_on_refunds_total"`
	Refunds            flexString `json:"refunds"`
	ShipmentFee        flexString `json:"shipment_fee"`
	ShipmentFeeCredit  flexString `json:"shipment_fee_credit"`
	GuaranteeDeposit   flexString `json:"guarantee_deposit"`
	Payout             flexString `json:"payout"`
	Paid               flexString `json:"paid"`
}

// settled reports whether Daraz paid the statement out ("paid" is a flag or the paid amount).
func (s darazStatement) settled(cur string) bool {
	v := strings.ToLower(s.Paid.String())
	switch v {
	case "1", "true", "yes", "paid":
		return true
	case "", "0", "false", "no", "unpaid", "not paid":
		return false
	}
	a, err := decimalMinor(strings.Fields(v)[0], cur)
	return err == nil && a.Minor != 0
}

func (p *darazProvider) payout(s darazStatement) Payout {
	cur := p.venture.currency
	netStr := s.Payout.String()
	if f := strings.Fields(netStr); len(f) == 2 { // "1234.50 BDT"
		netStr, cur = f[0], strings.ToUpper(f[1])
	}
	amt := func(f flexString) int64 { return abs64(mustMinor(f.String(), cur).Minor) }
	net := mustMinor(netStr, cur).Minor
	gross := amt(s.ItemRevenue) + amt(s.ShipmentFeeCredit)
	if o := mustMinor(s.OtherRevenueTotal.String(), cur).Minor; o > 0 {
		gross += o
	}
	fees := amt(s.FeesTotal) + amt(s.FeesOnRefundsTotal)
	ship := amt(s.ShipmentFee)
	refunds := amt(s.Refunds)
	adj := net - (gross - fees - ship - refunds) // balances carried, deposits, negative other revenue
	end := p.darazTime(s.CreatedAt)
	po := Payout{ExternalID: s.StatementNumber, Status: PayoutPaidOut, Currency: cur, Gross: money.New(gross, cur), Fees: money.New(fees, cur),
		Shipping: money.New(ship, cur), Refunds: money.New(refunds, cur), Adjustments: money.New(adj, cur), Net: money.New(net, cur)}
	if !end.IsZero() {
		po.PeriodEnd = &end
	}
	if paid := p.darazTime(s.UpdatedAt); !paid.IsZero() {
		po.PaidAt = &paid
	}
	po.Lines = []PayoutLine{{Type: PayoutSale, Amount: po.Gross, Description: "item revenue and shipping fees paid by buyers"},
		{Type: PayoutFee, Amount: po.Fees.Neg(), Description: "Daraz fees"},
		{Type: PayoutShipping, Amount: po.Shipping.Neg(), Description: "shipping fees charged by Daraz"}}
	if refunds != 0 {
		po.Lines = append(po.Lines, PayoutLine{Type: PayoutRefund, Amount: po.Refunds.Neg(), Description: "refunds"})
	}
	if adj != 0 {
		po.Lines = append(po.Lines, PayoutLine{Type: PayoutAdjustment, Amount: po.Adjustments,
			Description: "balance carried between statements, deposits and other adjustments"})
	}
	return po
}

// ListPayouts lists statements Daraz paid out (GetPayoutStatus). Unpaid statements are held back (the next scan
// starts at the oldest of them) so books only sees settled money; statements before the connection are skipped.
func (p *darazProvider) ListPayouts(ctx context.Context, q PayoutQuery) (Page[Payout], error) {
	sc := openScan(q.Cursor, p.c.now(), 0)
	var d []darazStatement
	if err := p.get(ctx, "/finance/payout/status/get", map[string]string{"created_after": sc.Since.In(p.venture.tz).Format("2006-01-02")}, &d); err != nil {
		return Page[Payout]{}, err
	}
	out := Page[Payout]{}
	for _, s := range d {
		created := p.darazTime(s.CreatedAt)
		if s.StatementNumber == "" || (sc.Initial && created.Before(sc.Since)) {
			continue
		}
		if darazMaskedAmount(s.Payout, s.ItemRevenue, s.FeesTotal) {
			return Page[Payout]{}, errDarazMasked
		}
		if !s.settled(p.venture.currency) {
			sc.hold(created)
			continue
		}
		sc.see(created)
		out.Items = append(out.Items, p.payout(s))
	}
	out.Next = sc.done(p.c.now())
	return out, nil
}

// --- webhooks ---------------------------------------------------------------------------------------------------

type darazWebhooks struct{}

// darazWebhookSig is HMAC-SHA256(app_secret, app_key + body) (docId=653: "Base = {your_app_key} + message body").
func darazWebhookSig(appKey, secret string, body []byte) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(appKey))
	m.Write(body)
	return m.Sum(nil)
}

// VerifyWebhook checks the Authorization header = hex(HMAC-SHA256(app_secret, app_key + raw body)) in constant time
// BEFORE parsing, then the push time (signed, in the body) against Daraz's retry horizon. The app key is owletly's
// Daraz app key (WebhookRequest.ClientID, = AppCredentials.ClientID); the secrets are the app secret(s).
func (darazWebhooks) VerifyWebhook(req WebhookRequest) (WebhookEvent, error) {
	sig, err := hex.DecodeString(strings.TrimSpace(req.Header.Get("Authorization")))
	if err != nil || len(sig) != sha256.Size {
		return WebhookEvent{}, ErrInvalidSignature
	}
	appKey := strings.TrimSpace(req.ClientID)
	if appKey == "" {
		return WebhookEvent{}, ErrInvalidSignature
	}
	ok := false
	for _, s := range req.Secrets {
		if s == "" {
			continue
		}
		if hmac.Equal(sig, darazWebhookSig(appKey, s, req.Body)) {
			ok = true
		}
	}
	if !ok {
		return WebhookEvent{}, ErrInvalidSignature
	}
	var b struct {
		SellerID    flexString `json:"seller_id"`
		MessageType flexString `json:"message_type"`
		Timestamp   flexString `json:"timestamp"`
		Site        string     `json:"site"`
		Data        struct {
			TradeOrderID flexString `json:"trade_order_id"`
			OrderID      flexString `json:"order_id"`
			ItemID       flexString `json:"item_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(req.Body, &b); err != nil || b.SellerID == "" {
		return WebhookEvent{}, apperr.BadRequest("invalid_body", "the Daraz webhook body is not a Daraz message")
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ts, err := strconv.ParseInt(b.Timestamp.String(), 10, 64)
	if err != nil || ts <= 0 {
		return WebhookEvent{}, ErrInvalidSignature
	}
	at := time.Unix(ts, 0)
	if ts > 1e11 {
		at = time.UnixMilli(ts)
	}
	if !WithinWindow(at, now, max(req.Tolerance, darazWebhookHorizon)) {
		return WebhookEvent{}, ErrSignatureExpired
	}
	country := strings.ToLower(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(b.Site)), "daraz_"))
	if _, ok := darazVentures[strings.ToUpper(country)]; !ok {
		return WebhookEvent{}, apperr.BadRequest("invalid_body", "the Daraz webhook names an unknown venture")
	}
	topic, obj := "unhandled.daraz_"+truncate(b.MessageType.String(), 10), ""
	if oid := cmp.Or(b.Data.TradeOrderID.String(), b.Data.OrderID.String()); oid != "" {
		topic, obj = TopicOrderUpdated, oid
	} else if b.Data.ItemID != "" {
		topic, obj = TopicListingUpdated, b.Data.ItemID.String()
	}
	sum := sha256.Sum256(req.Body) // a retry carries the same body: the inbox drops it
	return WebhookEvent{ID: "daraz:" + hex.EncodeToString(sum[:16]), Platform: PlatformDaraz, Topic: topic,
		AccountID: country + ":" + b.SellerID.String(), ObjectID: obj, OccurredAt: at.UTC(), Verified: true}, nil
}
