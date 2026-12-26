package commerce

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- the provider ------------------------------------------------------------------------------------------------------

type aliProvider struct {
	Unsupported
	c       aliClient
	account string
	name    string
	caps    Capabilities
}

func newAliExpress(cfg Config) (Provider, error) {
	if strings.TrimSpace(cfg.Grant.AccessToken) == "" {
		return nil, lvNotConfigured(PlatformAliExpress, "the connection has no AliExpress token; reconnect it")
	}
	if strings.TrimSpace(cfg.App.ClientID) == "" || cfg.App.ClientSecret == "" {
		return nil, lvNotConfigured(PlatformAliExpress, "the AliExpress app key and secret are not set")
	}
	prof, _ := ProfileOf(PlatformAliExpress)
	return &aliProvider{c: newAliClient(cfg), account: cfg.Grant.AccountID, name: cfg.Grant.AccountName, caps: prof.Capabilities}, nil
}

func (p *aliProvider) Platform() string           { return PlatformAliExpress }
func (p *aliProvider) Capabilities() Capabilities { return p.caps }

// Account is the authorised AliExpress account (no API call: the token carries it).
func (p *aliProvider) Account(context.Context) (AccountInfo, error) {
	return AccountInfo{ExternalID: p.account, Name: cmp.Or(p.name, "AliExpress"), Currency: p.c.curr, Country: p.c.shipTo}, nil
}

// SearchOffers runs aliexpress.ds.text.search (cursor = page index).
func (p *aliProvider) SearchOffers(ctx context.Context, q OfferQuery) (Page[SourcingOffer], error) {
	text := strings.TrimSpace(q.Text)
	if text == "" {
		return Page[SourcingOffer]{}, apperr.Invalid("type what to search for")
	}
	page := 1
	if n, err := strconv.Atoi(string(q.Cursor)); err == nil && n > 0 {
		page = n
	}
	size := lvLimit(q.Limit, 20, 50)
	params := url.Values{"keyWord": {lvClean(text, 100)}, "local": {p.c.lang}, "countryCode": {p.c.shipTo}, "currency": {p.c.curr},
		"pageSize": {strconv.Itoa(size)}, "pageIndex": {strconv.Itoa(page)}}
	var resp struct {
		Code aliStr `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			TotalCount aliStr `json:"totalCount"`
			Products   aliList[struct {
				ItemID                      aliStr `json:"itemId"`
				Title                       string `json:"title"`
				ItemMainPic                 string `json:"itemMainPic"`
				ItemURL                     string `json:"itemUrl"`
				SalePrice                   string `json:"salePrice"`
				SalePriceCurrency           string `json:"salePriceCurrency"`
				TargetSalePrice             string `json:"targetSalePrice"`
				TargetSalePriceCurrency     string `json:"targetSalePriceCurrency"`
				TargetOriginalPrice         string `json:"targetOriginalPrice"`
				TargetOriginalPriceCurrency string `json:"targetOriginalPriceCurrency"`
			}] `json:"products"`
		} `json:"data"`
	}
	if err := p.c.call(ctx, "aliexpress.ds.text.search", "", params, true, &resp); err != nil {
		return Page[SourcingOffer]{}, err
	}
	if c := string(resp.Code); c != "" && c != "0" && c != "00" && c != "200" {
		return Page[SourcingOffer]{}, p.c.aliMapError(c, resp.Msg)
	}
	out := Page[SourcingOffer]{Items: []SourcingOffer{}}
	for _, it := range resp.Data.Products {
		price, cur := it.TargetSalePrice, it.TargetSalePriceCurrency
		if price == "" {
			price, cur = it.SalePrice, it.SalePriceCurrency
		}
		cur = strings.ToUpper(cmp.Or(cur, p.c.curr))
		amt, err := lvAmount(price, cur)
		if err != nil {
			continue
		}
		o := SourcingOffer{ExternalID: string(it.ItemID), Title: lvClean(it.Title, 300), Price: amt, ShippingCost: money.New(0, cur),
			URL: aliHTTPS(it.ItemURL)}
		if it.ItemMainPic != "" {
			o.Images = []Image{{URL: aliHTTPS(it.ItemMainPic)}}
		}
		out.Items = append(out.Items, o)
	}
	total, _ := strconv.Atoi(string(resp.Data.TotalCount))
	out.Next = Cursor(strconv.Itoa(page))
	if page*size < total && len(resp.Data.Products) > 0 {
		out.Next, out.HasMore = Cursor(strconv.Itoa(page+1)), true
	}
	return out, nil
}

type aliProduct struct {
	Result struct {
		BaseInfo struct {
			ProductID    aliStr `json:"product_id"`
			Subject      string `json:"subject"`
			Detail       string `json:"detail"`
			MobileDetail string `json:"mobile_detail"`
			CurrencyCode string `json:"currency_code"`
			Status       string `json:"product_status_type"`
		} `json:"ae_item_base_info_dto"`
		SKUs aliList[struct {
			ID             aliStr `json:"id"`
			SKUID          aliStr `json:"sku_id"`
			SKUAttr        string `json:"sku_attr"`
			SKUPrice       string `json:"sku_price"`
			OfferSalePrice string `json:"offer_sale_price"`
			AvailableStock aliStr `json:"sku_available_stock"`
			CurrencyCode   string `json:"currency_code"`
			Barcode        string `json:"barcode"`
			EANCode        string `json:"ean_code"`
			PropertyDTOs   aliList[struct {
				Name       string `json:"sku_property_name"`
				Value      string `json:"sku_property_value"`
				Definition string `json:"property_value_definition_name"`
				Image      string `json:"sku_image"`
			}] `json:"ae_sku_property_dtos"`
		}] `json:"ae_item_sku_info_dtos"`
		Multimedia struct {
			ImageURLs string `json:"image_urls"`
		} `json:"ae_multimedia_info_dto"`
		Store struct {
			StoreName        string `json:"store_name"`
			StoreID          aliStr `json:"store_id"`
			StoreCountryCode string `json:"store_country_code"`
		} `json:"ae_store_info"`
		Logistics struct {
			DeliveryTime aliStr `json:"delivery_time"`
			ShipTo       string `json:"ship_to_country"`
		} `json:"logistics_info_dto"`
	} `json:"result"`
	RspCode aliStr `json:"rsp_code"`
	RspMsg  string `json:"rsp_msg"`
}

// GetOffer reads one supplier product (aliexpress.ds.product.get) with its SKUs, and the cheapest delivery option
// to the ship-to country (aliexpress.ds.freight.query; best effort).
func (p *aliProvider) GetOffer(ctx context.Context, id string) (SourcingOffer, error) {
	id = strings.TrimSpace(id)
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return SourcingOffer{}, ErrNotFound
	}
	var r aliProduct
	if err := p.c.call(ctx, "aliexpress.ds.product.get", "", url.Values{"product_id": {id}, "ship_to_country": {p.c.shipTo},
		"target_currency": {p.c.curr}, "target_language": {"en"}}, true, &r); err != nil {
		return SourcingOffer{}, err
	}
	if c := string(r.RspCode); c != "" && c != "0" && c != "200" {
		if strings.Contains(strings.ToLower(r.RspMsg), "not exist") || strings.Contains(strings.ToLower(r.RspMsg), "not found") {
			return SourcingOffer{}, ErrNotFound
		}
		return SourcingOffer{}, p.c.aliMapError(c, r.RspMsg)
	}
	res := r.Result
	if string(res.BaseInfo.ProductID) == "" && len(res.SKUs) == 0 {
		return SourcingOffer{}, ErrNotFound
	}
	o := SourcingOffer{ExternalID: cmp.Or(string(res.BaseInfo.ProductID), id), Title: lvClean(res.BaseInfo.Subject, 300),
		Description: lvStripHTML(cmp.Or(res.BaseInfo.Detail, res.BaseInfo.MobileDetail), 5000), Supplier: lvClean(res.Store.StoreName, 200),
		ShipsFrom: strings.ToUpper(res.Store.StoreCountryCode), URL: "https://www.aliexpress.com/item/" + id + ".html"}
	if n, err := strconv.Atoi(string(res.Logistics.DeliveryTime)); err == nil {
		o.DeliveryDays = n
	}
	for _, u := range strings.Split(res.Multimedia.ImageURLs, ";") {
		if u = aliHTTPS(u); u != "" && len(o.Images) < 10 {
			o.Images = append(o.Images, Image{URL: u})
		}
	}
	best := int64(-1)
	cur := strings.ToUpper(cmp.Or(res.BaseInfo.CurrencyCode, p.c.curr))
	firstSKU := ""
	for _, s := range res.SKUs {
		scur := strings.ToUpper(cmp.Or(s.CurrencyCode, cur))
		price := cmp.Or(s.OfferSalePrice, s.SKUPrice)
		amt, err := lvAmount(price, scur)
		if err != nil {
			continue
		}
		v := Variant{ExternalID: cmp.Or(s.SKUAttr, string(s.ID)), InventoryItemID: string(s.SKUID), SKU: s.SKUAttr,
			Barcode: cmp.Or(s.EANCode, s.Barcode), Price: amt}
		if firstSKU == "" {
			firstSKU = string(s.SKUID)
		}
		var title []string
		for _, pd := range s.PropertyDTOs {
			if v.Options == nil {
				v.Options = map[string]string{}
			}
			val := cmp.Or(pd.Definition, pd.Value)
			v.Options[lvClean(pd.Name, 60)] = lvClean(val, 120)
			title = append(title, val)
		}
		v.Title = lvClean(strings.Join(title, " / "), 200)
		if n, err := strconv.ParseInt(string(s.AvailableStock), 10, 64); err == nil {
			q := max(n, 0)
			v.Available = &q
		}
		o.Variants = append(o.Variants, v)
		if best < 0 || amt.Minor < best {
			best, cur = amt.Minor, scur
		}
	}
	o.Price = money.New(max(best, 0), cur)
	o.ShippingCost = money.New(0, cur)
	if firstSKU != "" {
		fee, days, err := p.freight(ctx, id, firstSKU, cur)
		switch {
		case err == nil:
			o.ShippingCost = fee
			if days > 0 {
				o.DeliveryDays = days
			}
		case IsRetryable(err) || errors.Is(err, ErrUnauthorized):
			return SourcingOffer{}, err
		}
	}
	return o, nil
}

// freight returns the cheapest delivery option for one unit (aliexpress.ds.freight.query; shipping_fee_cent is in
// cents of shipping_fee_currency).
func (p *aliProvider) freight(ctx context.Context, productID, skuID, cur string) (money.Amount, int, error) {
	req, _ := json.Marshal(map[string]any{"quantity": 1, "shipToCountry": p.c.shipTo, "productId": productID, "language": "en_US",
		"locale": "en_US", "selectedSkuId": skuID, "currency": cur})
	var r struct {
		Result struct {
			Success         bool   `json:"success"`
			Msg             string `json:"msg"`
			DeliveryOptions aliList[struct {
				Code             string `json:"code"`
				ShippingFeeCent  aliStr `json:"shipping_fee_cent"`
				ShippingCurrency string `json:"shipping_fee_currency"`
				FreeShipping     bool   `json:"free_shipping"`
				MaxDeliveryDays  aliStr `json:"max_delivery_days"`
			}] `json:"delivery_options"`
		} `json:"result"`
	}
	if err := p.c.call(ctx, "aliexpress.ds.freight.query", "", url.Values{"queryDeliveryReq": {string(req)}}, true, &r); err != nil {
		return money.Amount{}, 0, err
	}
	best, days, bestCur := int64(-1), 0, cur
	for _, d := range r.Result.DeliveryOptions {
		c := strings.ToUpper(cmp.Or(d.ShippingCurrency, cur))
		fee := int64(0)
		if !d.FreeShipping {
			v, err := lvMinor(string(d.ShippingFeeCent)+"e-2", c)
			if err != nil {
				continue
			}
			fee = v
		}
		if best < 0 || fee < best {
			best, bestCur = fee, c
			days, _ = strconv.Atoi(string(d.MaxDeliveryDays))
		}
	}
	if best < 0 {
		return money.Amount{}, 0, ErrNotFound
	}
	return money.New(best, bestCur), days, nil
}

var aliPhonePrefixes = []struct{ country, prefix string }{{"BD", "+880"}, {"IN", "+91"}, {"PK", "+92"}, {"LK", "+94"}, {"NP", "+977"},
	{"US", "+1"}, {"GB", "+44"}, {"AE", "+971"}, {"SA", "+966"}, {"MY", "+60"}, {"SG", "+65"}}

// PlaceSourcingOrder places the dropship order with the buyer's address (aliexpress.ds.order.create). out_order_id
// is owletly's ref (AliExpress refuses a second order with it). The order is not paid automatically.
func (p *aliProvider) PlaceSourcingOrder(ctx context.Context, in SourcingOrderInput) (SourcingOrder, error) {
	a := in.ShippingAddress
	var fields []apperr.FieldError
	if _, err := strconv.ParseInt(strings.TrimSpace(in.OfferID), 10, 64); err != nil {
		fields = append(fields, apperr.Field("offer_id", "invalid", "an AliExpress product id is numeric"))
	}
	if in.Quantity <= 0 {
		fields = append(fields, apperr.Field("quantity", "invalid", "quantity must be positive"))
	}
	if strings.TrimSpace(in.Ref) == "" {
		fields = append(fields, apperr.Field("ref", "required", "a reference makes the order idempotent"))
	}
	if strings.TrimSpace(a.Line1) == "" || strings.TrimSpace(a.City) == "" || len(strings.TrimSpace(a.Country)) != 2 || strings.TrimSpace(a.Name) == "" {
		fields = append(fields, apperr.Field("shipping_address", "incomplete", "name, address line, city and country are required"))
	}
	if len(fields) > 0 {
		return SourcingOrder{}, apperr.Invalid("the dropship order is incomplete", fields...)
	}
	country := strings.ToUpper(strings.TrimSpace(a.Country))
	addr := map[string]any{"address": lvClean(a.Line1, 200), "city": lvClean(a.City, 100), "country": country,
		"province": lvClean(cmp.Or(a.Region, cmp.Or(a.District, a.City)), 100), "full_name": lvClean(a.Name, 100),
		"contact_person": lvClean(a.Name, 100), "locale": "en_US"}
	if a.Line2 != "" || a.Area != "" {
		addr["address2"] = lvClean(strings.TrimSpace(a.Line2+" "+a.Area), 200)
	}
	if a.PostCode != "" {
		addr["zip"] = lvClean(a.PostCode, 20)
	}
	if phone := strings.ReplaceAll(strings.TrimSpace(a.Phone), " ", ""); phone != "" {
		for _, pp := range aliPhonePrefixes {
			if strings.HasPrefix(phone, pp.prefix) {
				addr["phone_country"], phone = pp.prefix, strings.TrimPrefix(phone, pp.prefix)
				break
			}
		}
		addr["mobile_no"] = lvClean(phone, 30)
	}
	item := map[string]any{"product_id": json.Number(strings.TrimSpace(in.OfferID)), "product_count": in.Quantity}
	if in.VariantID != "" {
		item["sku_attr"] = in.VariantID
	}
	if in.Note != "" {
		item["order_memo"] = lvClean(in.Note, 200)
	}
	req, _ := json.Marshal(map[string]any{"out_order_id": lvClean(in.Ref, 64), "logistics_address": addr, "product_items": []any{item}})
	ext, _ := json.Marshal(map[string]any{"payment": map[string]any{"pay_currency": p.c.curr}})
	var r struct {
		Result struct {
			IsSuccess bool            `json:"is_success"`
			ErrorCode string          `json:"error_code"`
			ErrorMsg  string          `json:"error_msg"`
			OrderList json.RawMessage `json:"order_list"`
		} `json:"result"`
	}
	if err := p.c.call(ctx, "aliexpress.ds.order.create", "", url.Values{"param_place_order_request4_open_api_d_t_o": {string(req)},
		"ds_extend_request": {string(ext)}}, true, &r); err != nil {
		return SourcingOrder{}, err
	}
	ids := aliOrderIDs(r.Result.OrderList)
	if !r.Result.IsSuccess || len(ids) == 0 {
		switch code := r.Result.ErrorCode; code {
		case "REPEATED_ORDER_ERROR":
			return SourcingOrder{}, apperr.Conflict("aliexpress_duplicate_order", "AliExpress already has an order for this reference")
		case "":
			return SourcingOrder{}, apperr.Unprocessable("aliexpress_order_refused", "AliExpress did not place the order")
		default:
			return SourcingOrder{}, apperr.Unprocessable("aliexpress_order_refused", "AliExpress: "+lvClean(code+" "+r.Result.ErrorMsg, 200)).
				WithMeta("aliexpress_code", lvClean(code, 80))
		}
	}
	return SourcingOrder{ExternalID: ids[0], Status: "placed", Total: money.New(0, p.c.curr), UpdatedAt: p.c.http.now()}, nil
}

// aliOrderIDs reads order_list as [ids] or {"number": [ids]} (numbers or strings).
func aliOrderIDs(raw json.RawMessage) []string {
	var nums aliList[aliStr]
	if json.Unmarshal(raw, &nums) != nil {
		return nil
	}
	out := make([]string, 0, len(nums))
	for _, n := range nums {
		if s := strings.TrimSpace(string(n)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// aliOrderStatus maps the AliExpress order status (official FAQ "订单状态", docId 712).
func aliOrderStatus(status string, shipped bool, ended bool) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "PLACE_ORDER_SUCCESS":
		return "placed" // awaiting the owner's payment
	case "PAYMENT_PROCESSING", "WAIT_SELLER_EXAMINE_MONEY", "RISK_CONTROL", "RISK_CONTROL_HOLD", "WAIT_SELLER_SEND_GOODS":
		return "paid"
	case "SELLER_PART_SEND_GOODS", "WAIT_BUYER_ACCEPT_GOODS", "FUND_PROCESSING":
		return "shipped"
	case "IN_ISSUE", "IN_FROZEN":
		if shipped {
			return "shipped"
		}
		return "paid"
	case "IN_CANCEL":
		return "cancelled"
	case "FINISH", "ARCHIVE":
		if ended && !shipped {
			return "cancelled"
		}
		return "delivered"
	}
	return "placed"
}

// GetSourcingOrder reads the order (aliexpress.trade.ds.order.get) and its tracking (aliexpress.ds.order.tracking.get).
func (p *aliProvider) GetSourcingOrder(ctx context.Context, id string) (SourcingOrder, error) {
	id = strings.TrimSpace(id)
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return SourcingOrder{}, ErrNotFound
	}
	q, _ := json.Marshal(map[string]any{"order_id": json.Number(id)})
	var r struct {
		Result *struct {
			OrderStatus     string `json:"order_status"`
			LogisticsStatus string `json:"logistics_status"`
			GmtCreate       string `json:"gmt_create"`
			OrderAmount     *struct {
				Amount       string `json:"amount"`
				CurrencyCode string `json:"currency_code"`
			} `json:"order_amount"`
			ChildOrders aliList[struct {
				EndReason string `json:"end_reason"`
			}] `json:"child_order_list"`
			Logistics aliList[struct {
				LogisticsNo      string `json:"logistics_no"`
				LogisticsService string `json:"logistics_service"`
			}] `json:"logistics_info_list"`
		} `json:"result"`
	}
	if err := p.c.call(ctx, "aliexpress.trade.ds.order.get", "", url.Values{"single_order_query": {string(q)}}, true, &r); err != nil {
		return SourcingOrder{}, err
	}
	if r.Result == nil || r.Result.OrderStatus == "" {
		return SourcingOrder{}, ErrNotFound
	}
	res := r.Result
	out := SourcingOrder{ExternalID: id, UpdatedAt: p.c.http.now(), Total: money.New(0, p.c.curr)}
	if res.OrderAmount != nil {
		cur := strings.ToUpper(cmp.Or(res.OrderAmount.CurrencyCode, p.c.curr))
		if amt, err := lvAmount(res.OrderAmount.Amount, cur); err == nil {
			out.Total = amt
		}
	}
	for _, l := range res.Logistics {
		if l.LogisticsNo != "" {
			out.TrackingNumber, out.Carrier = lvClean(l.LogisticsNo, 120), lvClean(l.LogisticsService, 60)
			break
		}
	}
	// the tracking API knows the carrier's name and the latest number (best effort)
	var t struct {
		Result struct {
			Ret  bool `json:"ret"`
			Data struct {
				Lines aliList[struct {
					MailNo      string `json:"mail_no"`
					CarrierName string `json:"carrier_name"`
				}] `json:"tracking_detail_line_list"`
			} `json:"data"`
		} `json:"result"`
	}
	if err := p.c.call(ctx, "aliexpress.ds.order.tracking.get", "", url.Values{"ae_order_id": {id}, "language": {p.c.lang}}, true, &t); err == nil {
		for _, l := range t.Result.Data.Lines {
			if l.MailNo != "" {
				out.TrackingNumber, out.Carrier = lvClean(l.MailNo, 120), lvClean(cmp.Or(l.CarrierName, out.Carrier), 60)
				break
			}
		}
	} else if IsRetryable(err) || errors.Is(err, ErrUnauthorized) {
		return SourcingOrder{}, err
	}
	ended := false
	for _, c := range res.ChildOrders {
		if c.EndReason != "" {
			ended = true
		}
	}
	out.Status = aliOrderStatus(res.OrderStatus, out.TrackingNumber != "", ended)
	return out, nil
}
