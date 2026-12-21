package connect

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// MCP tools. Each one is a curated call into owletly's own REST API (mcp.go rest): the module behind it enforces
// RBAC (the key's roles narrowed to its creator's), kill switches, validation and its own audit; the MCP layer adds
// the scope check (mcp:read / mcp:write), argument validation, data minimisation (no full phone numbers or street
// addresses) and an audit row per write call. Descriptions are written for LLM agents: what the tool does, when to
// use it, units and what it never does.

type mcpTool struct {
	Name        string
	Title       string
	Description string
	Write       bool
	Idempotent  bool
	Destructive bool
	Input       map[string]any
	schema      *jsonschemax.Schema
	run         func(c *mcpCall, args map[string]any) (any, string, error)
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func uuidArg(desc string) map[string]any {
	return map[string]any{"type": "string", "format": "uuid", "pattern": "^[0-9a-fA-F-]{36}$", "description": desc}
}
func dateArg(desc string) map[string]any {
	return map[string]any{"type": "string", "pattern": `^\d{4}-\d{2}-\d{2}$`, "description": desc}
}
func limitArg() map[string]any {
	return map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "description": "Most rows to return (default 20; capped by the workspace's MCP limit)."}
}
func idemArg() map[string]any {
	return map[string]any{"type": "string", "minLength": 8, "maxLength": 100, "pattern": `^[A-Za-z0-9._:-]+$`,
		"description": "A fresh unique value per intended action (e.g. a UUID). Retrying with the same key returns the first result instead of acting twice."}
}
func qtyArg(desc string) map[string]any {
	return map[string]any{"type": []any{"string", "number"}, "description": desc}
}

func obj(required []any, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var mcpTools = []*mcpTool{
	{Name: "sales_summary", Title: "Sales summary",
		Description: "Sales totals for a period: number of orders, GMV (gross merchandise value of confirmed, not cancelled orders), " +
			"average order value, delivered / refused / returned / cancelled counts, delivery rate and a split by sales channel. " +
			"period: today | last_7_days | last_30_days (the workspace's business days, in its timezone; figures in its currency, orders in " +
			"other currencies listed apart in other_currencies) or custom with from and to (YYYY-MM-DD, inclusive; " +
			"custom ranges add up at most 1000 orders and say so with truncated=true). Money in minor units (100 = 1.00).",
		Idempotent: true, run: toolSalesSummary,
		Input: obj([]any{"period"}, map[string]any{"period": map[string]any{"type": "string", "enum": []any{"today", "last_7_days", "last_30_days", "custom"}},
			"from": dateArg("custom: first day (YYYY-MM-DD)"), "to": dateArg("custom: last day (YYYY-MM-DD)")})},
	{Name: "list_orders", Title: "List orders",
		Description: "Lists orders newest first with their status, channel, totals and courier tracking. Filter by status (e.g. " +
			"pending_verification, ready_for_dispatch, dispatched, delivered, cancelled), sales channel (messenger, whatsapp, web, manual, " +
			"marketplace...), a date range (YYYY-MM-DD) or a search query (order number, customer name or phone). Pass next_cursor back as cursor for " +
			"the next page. Customer contact details are not included; use get_order for one order.",
		Idempotent: true, run: toolListOrders,
		Input: obj(nil, map[string]any{"status": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 10},
			"channel": str("Sales channel"), "from": dateArg("Created on or after (YYYY-MM-DD)"), "to": dateArg("Created on or before (YYYY-MM-DD)"),
			"query": map[string]any{"type": "string", "maxLength": 100}, "limit": limitArg(), "cursor": map[string]any{"type": "string", "maxLength": 500}})},
	{Name: "get_order", Title: "Get one order",
		Description: "One order in full: status and allowed next statuses, lines (sku, name, qty, prices), totals, payment, courier and " +
			"tracking, the customer's name with a MASKED phone and the delivery district (never the full phone or street address). " +
			"Identify it by order_id or by its number (e.g. ORD-2026-000123).",
		Idempotent: true, run: toolGetOrder,
		Input: obj(nil, map[string]any{"order_id": uuidArg("Order id"), "number": map[string]any{"type": "string", "maxLength": 60, "description": "Order number"}})},
	{Name: "search_products", Title: "Search products with live stock and price",
		Description: "Finds products by name, SKU, barcode or chat code (Bangla and English) and returns each one's CURRENT selling price " +
			"(seasonal and event prices applied, the rule that set it), whether it can be sold now, and live available stock " +
			"(on hand minus reserved, all warehouses). A product with variants (sizes, colours) lists them under variants with " +
			"their own variant_id and stock: stock adjustments and orders use the variant_id. Use it before quoting a customer or " +
			"creating an order.",
		Idempotent: true, run: toolSearchProducts,
		Input: obj([]any{"query"}, map[string]any{"query": map[string]any{"type": "string", "minLength": 1, "maxLength": 200},
			"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 20, "description": "Most products (default 10)"}})},
	{Name: "list_low_stock", Title: "Low-stock items",
		Description: "Products at or below their reorder point or the low-stock threshold, per warehouse: on hand, reserved, available, " +
			"incoming purchase orders, the threshold, a suggested reorder quantity and out_of_stock. Quantities are decimal strings.",
		Idempotent: true, run: toolLowStock,
		Input: obj(nil, map[string]any{"warehouse_id": uuidArg("Only this warehouse"), "limit": limitArg()})},
	{Name: "list_conversations_awaiting_reply", Title: "Inbox conversations awaiting a reply",
		Description: "Open customer conversations (Messenger, Instagram, WhatsApp) whose last message came from the customer, oldest " +
			"wait first: who is waiting, for how long, the last message text, unread count, whether Meta's 24-hour reply window is still " +
			"open (window_open=false: a free-text reply will be refused) and whether the AI agent is handling it (autopilot).",
		Idempotent: true, run: toolAwaitingReply,
		Input: obj(nil, map[string]any{"channel": map[string]any{"type": "string", "enum": []any{"messenger", "instagram", "whatsapp"}}, "limit": limitArg()})},
	{Name: "list_connections", Title: "Connected sales channels and their health",
		Description: "Every connected store, marketplace and catalog (Shopify, WooCommerce, Daraz, Amazon, Whop, Meta catalog, Google " +
			"Merchant Center, AliExpress) with status, simulator or live mode and sync health: last successful sync, lag, error rate, " +
			"open oversell alerts, rate limiting and the last error code.",
		Idempotent: true, run: toolConnections, Input: obj(nil, map[string]any{})},
	{Name: "payout_summary", Title: "Channel payouts and money still owed",
		Description: "What each connected channel still owes the shop (its clearing balance: money collected by the channel and not " +
			"paid out yet, aged in buckets of days) and its most recent payouts (gross, fees, shipping, refunds, net, posting status). " +
			"Optionally for one connection_id. Money in minor units.",
		Idempotent: true, run: toolPayouts, Input: obj(nil, map[string]any{"connection_id": uuidArg("Only this connection")})},
	{Name: "list_product_listings", Title: "Where a product is listed",
		Description: "The channel listings linked to one Owletly product: platform, connection, listing ids, paused, the quantity last " +
			"pushed, channel_held (stock held by the channel, e.g. Amazon FBA: never pushed) and disapproved. The link_id is what " +
			"set_listing_paused needs.",
		Idempotent: true, run: toolProductListings, Input: obj([]any{"product_id"}, map[string]any{"product_id": uuidArg("Owletly product (or variant) id")})},
	{Name: "adjust_stock", Title: "Adjust stock (with a reason)", Write: true,
		Description: "Corrects the stock of one product (the variant_id for products with variants) in one warehouse after a count, damage or loss: either delta (signed change, e.g. " +
			"\"-2\") or counted_qty (set on hand IN THAT WAREHOUSE to this count; search_products' available is the total of all " +
			"warehouses). A reason is required and kept in the stock history and the audit log. available_now in the answer is the " +
			"total of all warehouses. " +
			"Every connected channel's stock follows automatically. Confirm with the user first.",
		run: toolAdjustStock,
		Input: obj([]any{"product_id", "reason"}, map[string]any{"product_id": uuidArg("Product (or variant) id"),
			"delta": qtyArg("Signed change, e.g. -2 or \"5\""), "counted_qty": qtyArg("The counted quantity on hand"),
			"warehouse_id": uuidArg("Warehouse (default: the default warehouse)"),
			"reason":       map[string]any{"type": "string", "minLength": 3, "maxLength": 500}, "idempotency_key": idemArg()})},
	{Name: "create_manual_order", Title: "Create a manual order", Write: true,
		Description: "Creates an order taken by phone or in person (channel manual) at the current catalog prices, reserving stock. " +
			"Lines by product_id (the variant_id for products with variants, see search_products) or exact sku, and qty. payment_method defaults to cod (cash on delivery). submit=true (default) confirms " +
			"it at once so verification and dispatch start; false keeps a draft. idempotency_key is required: retries with the same key " +
			"never create a second order. Confirm items, quantities and the address with the user first.",
		run: toolCreateOrder,
		Input: obj([]any{"customer", "shipping_address", "lines", "idempotency_key"}, map[string]any{
			"customer": obj([]any{"name", "phone"}, map[string]any{"name": map[string]any{"type": "string", "minLength": 1, "maxLength": 120},
				"phone": map[string]any{"type": "string", "minLength": 6, "maxLength": 20, "description": "Mobile number, e.g. 01712345678 or +8801712345678"}}),
			"shipping_address": obj([]any{"line1", "district"}, map[string]any{"line1": map[string]any{"type": "string", "minLength": 3, "maxLength": 300},
				"area": map[string]any{"type": "string", "maxLength": 120}, "upazila": map[string]any{"type": "string", "maxLength": 120},
				"district": map[string]any{"type": "string", "minLength": 2, "maxLength": 60}, "post_code": map[string]any{"type": "string", "maxLength": 12}}),
			"lines": map[string]any{"type": "array", "minItems": 1, "maxItems": 50, "items": obj([]any{"qty"}, map[string]any{
				"product_id": uuidArg("Product id"), "sku": map[string]any{"type": "string", "maxLength": 100}, "qty": qtyArg("Quantity")})},
			"payment_method":                 map[string]any{"type": "string", "enum": []any{"cod", "prepaid", "bkash", "nagad", "card", "bank"}},
			"delivery_charge_override_minor": map[string]any{"type": "integer", "minimum": 0},
			"notes":                          map[string]any{"type": "string", "maxLength": 1000}, "submit": map[string]any{"type": "boolean"}, "idempotency_key": idemArg()})},
	{Name: "reply_to_conversation", Title: "Reply in an inbox conversation", Write: true,
		Description: "Sends a text reply to the customer in one inbox conversation, through owlKEEPER's rules: Meta's 24-hour window " +
			"(outside it a free-text reply is refused), the channel account must be connected, and the reply is logged as a human " +
			"takeover (the AI agent stops unless keep_autopilot=true). Never send prices or stock you did not read from Owletly. " +
			"Confirm the wording with the user first.",
		run: toolReply,
		Input: obj([]any{"conversation_id", "text"}, map[string]any{"conversation_id": uuidArg("Conversation id"),
			"text": map[string]any{"type": "string", "minLength": 1, "maxLength": 1000}, "keep_autopilot": map[string]any{"type": "boolean"},
			"idempotency_key": idemArg()})},
	{Name: "publish_product", Title: "Publish a product to a connected channel", Write: true, Idempotent: true,
		Description: "Creates or updates the product's listing on one connected channel (connection_id from list_connections): title, " +
			"description (the owner-approved AI listing draft when there is one), images, every variant with its current price and " +
			"available stock. The channel may need a category and attributes first (the call then fails and says so).",
		run: toolPublish,
		Input: obj([]any{"connection_id", "product_id"}, map[string]any{"connection_id": uuidArg("Connection id"), "product_id": uuidArg("Product id"),
			"idempotency_key": idemArg()})},
	{Name: "set_listing_paused", Title: "Pause or resume a channel listing", Write: true, Idempotent: true,
		Description: "paused=true stops selling one listing on its channel (its stock is pushed as 0); paused=false resumes it (the real " +
			"available stock is pushed again and its failure count cleared). link_id comes from list_product_listings.",
		run:   toolSetPaused,
		Input: obj([]any{"link_id", "paused"}, map[string]any{"link_id": uuidArg("Listing link id"), "paused": map[string]any{"type": "boolean"}})},
}

var toolByName = func() map[string]*mcpTool {
	m := map[string]*mcpTool{}
	for _, t := range mcpTools {
		t.schema = jsonschemax.MustCompile("mcp/"+t.Name, t.Input)
		m[t.Name] = t
	}
	return m
}()

// toolList is tools/list for a key (write tools only with mcp:write), in a fixed order.
func (op *openPlatform) toolList(write bool) []map[string]any {
	out := []map[string]any{}
	for _, t := range mcpTools {
		if t.Write && !write {
			continue
		}
		out = append(out, toolDef(t))
	}
	return out
}

func toolDef(t *mcpTool) map[string]any {
	return map[string]any{"name": t.Name, "title": t.Title, "description": t.Description, "inputSchema": t.Input,
		"annotations": map[string]any{"title": t.Title, "readOnlyHint": !t.Write, "destructiveHint": t.Destructive,
			"idempotentHint": t.Idempotent || !t.Write, "openWorldHint": false}}
}

// --- helpers ---------------------------------------------------------------------------------------------------------

func decodeArgs(args map[string]any, dst any) error {
	b, err := json.Marshal(args)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

func (c *mcpCall) limit(asked int) int {
	maxN := c.sess.cfg.OpenPlatform.MCPMaxResults
	if asked <= 0 {
		asked = 20
	}
	return min(asked, maxN)
}

// maskPhone keeps the country prefix and the last 3 digits: "+8801•••••••678".
func maskPhone(p string) string {
	r := []rune(strings.TrimSpace(p))
	if len(r) <= 6 {
		return strings.Repeat("•", len(r))
	}
	head := 4
	if strings.HasPrefix(p, "+") {
		head = 5
	}
	return string(r[:head]) + strings.Repeat("•", len(r)-head-3) + string(r[len(r)-3:])
}

func numText(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	}
	return ""
}

type orderRow struct {
	ID            uuid.UUID  `json:"id"`
	Number        string     `json:"number"`
	Status        string     `json:"status"`
	Channel       string     `json:"channel"`
	PaymentMethod string     `json:"payment_method"`
	Currency      string     `json:"currency"`
	SubtotalMinor int64      `json:"subtotal_minor"`
	DiscountMinor int64      `json:"discount_minor"`
	DeliveryMinor int64      `json:"delivery_charge_minor"`
	TaxMinor      int64      `json:"tax_minor"`
	TotalMinor    int64      `json:"total_minor"`
	PaidMinor     int64      `json:"paid_minor"`
	DueMinor      int64      `json:"due_minor"`
	Courier       string     `json:"courier"`
	TrackingID    string     `json:"tracking_id"`
	CreatedAt     time.Time  `json:"created_at"`
	ConfirmedAt   *time.Time `json:"confirmed_at"`
	DispatchedAt  *time.Time `json:"dispatched_at"`
	DeliveredAt   *time.Time `json:"delivered_at"`
	CancelReason  string     `json:"cancel_reason"`
	AllowedNext   []string   `json:"allowed_transitions"`
	HasPreOrder   bool       `json:"has_pre_order"`
	Customer      struct {
		Name  string `json:"name"`
		Phone string `json:"phone"`
	} `json:"customer"`
	ShippingAddress struct {
		District string `json:"district"`
	} `json:"shipping_address"`
	Lines []struct {
		ProductID      uuid.UUID         `json:"product_id"`
		SKU            string            `json:"sku"`
		Name           string            `json:"name"`
		Attributes     map[string]string `json:"attributes"`
		Qty            string            `json:"qty"`
		UnitPriceMinor int64             `json:"unit_price_minor"`
		LineTotalMinor int64             `json:"line_total_minor"`
		PreOrder       bool              `json:"pre_order"`
	} `json:"lines"`
}

func (o orderRow) summary() map[string]any {
	return map[string]any{"order_id": o.ID, "number": o.Number, "status": o.Status, "channel": o.Channel, "total_minor": o.TotalMinor,
		"due_minor": o.DueMinor, "currency": o.Currency, "payment_method": o.PaymentMethod, "items": len(o.Lines), "created_at": o.CreatedAt,
		"courier": o.Courier, "tracking_id": o.TrackingID}
}

func (o orderRow) detail() map[string]any {
	lines := []map[string]any{}
	for _, l := range o.Lines {
		lines = append(lines, map[string]any{"product_id": l.ProductID, "sku": l.SKU, "name": l.Name, "attributes": l.Attributes, "qty": l.Qty,
			"unit_price_minor": l.UnitPriceMinor, "line_total_minor": l.LineTotalMinor, "pre_order": l.PreOrder})
	}
	d := o.summary()
	for k, v := range map[string]any{"subtotal_minor": o.SubtotalMinor, "discount_minor": o.DiscountMinor, "delivery_charge_minor": o.DeliveryMinor,
		"tax_minor": o.TaxMinor, "paid_minor": o.PaidMinor, "confirmed_at": o.ConfirmedAt, "dispatched_at": o.DispatchedAt,
		"delivered_at": o.DeliveredAt, "cancel_reason": o.CancelReason, "allowed_next_statuses": o.AllowedNext, "has_pre_order": o.HasPreOrder,
		"customer":          map[string]any{"name": o.Customer.Name, "phone_masked": maskPhone(o.Customer.Phone)},
		"delivery_district": o.ShippingAddress.District, "lines": lines} {
		d[k] = v
	}
	return d
}

// --- read tools ---------------------------------------------------------------------------------------------------------

func toolSalesSummary(c *mcpCall, args map[string]any) (any, string, error) {
	var a struct{ Period, From, To string }
	if err := decodeArgs(args, &a); err != nil {
		return nil, "", err
	}
	if a.Period != "custom" {
		var st map[string]any
		if err := c.rest(http.MethodGet, "/v1/sales/stats", nil, &st); err != nil {
			return nil, "", err
		}
		w, _ := st[a.Period].(map[string]any)
		out := map[string]any{"period": a.Period, "currency": st["currency"], "timezone": st["timezone"], "business_date": st["business_date"],
			"open_by_status": st["open_by_status"]}
		for k, v := range w {
			out[k] = v
		}
		return out, fmt.Sprintf("Sales %s: %s orders, GMV %s (minor units, %v).", a.Period, numText(w["orders"]), numText(w["gmv_minor"]), st["currency"]), nil
	}
	if a.From == "" || a.To == "" {
		return nil, "", badArg("from", "custom periods need from and to (YYYY-MM-DD)")
	}
	agg := map[string]any{}
	byStatus, byChannel := map[string]int64{}, map[string]map[string]int64{}
	var orders, gmv, delivered, refused, returned, cancelled int64
	currency, cursor, truncated := "", "", false
	for page := 0; page < 5; page++ {
		q := url.Values{"from": {a.From}, "to": {a.To}, "limit": {"200"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var res struct {
			Data       []orderRow `json:"data"`
			NextCursor string     `json:"next_cursor"`
		}
		if err := c.rest(http.MethodGet, "/v1/sales/orders?"+q.Encode(), nil, &res); err != nil {
			return nil, "", err
		}
		for _, o := range res.Data {
			if o.Status == "draft" {
				continue
			}
			orders++
			byStatus[o.Status]++
			if currency == "" {
				currency = o.Currency
			}
			switch o.Status {
			case "delivered":
				delivered++
			case "refused":
				refused++
			case "returned":
				returned++
			case "cancelled":
				cancelled++
			}
			ch := byChannel[o.Channel]
			if ch == nil {
				ch = map[string]int64{}
				byChannel[o.Channel] = ch
			}
			ch["orders"]++
			if o.Status != "cancelled" {
				gmv += o.TotalMinor
				ch["gmv_minor"] += o.TotalMinor
			}
		}
		cursor = res.NextCursor
		if cursor == "" {
			break
		}
		if page == 4 {
			truncated = true
		}
	}
	agg["period"], agg["from"], agg["to"], agg["currency"] = "custom", a.From, a.To, currency
	agg["orders"], agg["gmv_minor"], agg["delivered"], agg["refused"], agg["returned"], agg["cancelled"] = orders, gmv, delivered, refused, returned, cancelled
	if n := orders - cancelled; n > 0 {
		agg["aov_minor"] = gmv / n
	}
	if d := delivered + refused + returned; d > 0 {
		agg["delivery_rate"] = float64(delivered) / float64(d)
	}
	agg["by_status"], agg["by_channel"], agg["truncated"] = byStatus, byChannel, truncated
	return agg, fmt.Sprintf("Sales %s..%s: %d orders, GMV %d (minor units, %s).", a.From, a.To, orders, gmv, currency), nil
}

func toolListOrders(c *mcpCall, args map[string]any) (any, string, error) {
	var a struct {
		Status         []string
		Channel, Query string
		From, To       string
		Limit          int
		Cursor         string
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, "", err
	}
	q := url.Values{"limit": {strconv.Itoa(c.limit(a.Limit))}}
	if len(a.Status) > 0 {
		q.Set("status", strings.Join(a.Status, ","))
	}
	for k, v := range map[string]string{"channel": a.Channel, "q": a.Query, "from": a.From, "to": a.To, "cursor": a.Cursor} {
		if v != "" {
			q.Set(k, v)
		}
	}
	var res struct {
		Data       []orderRow `json:"data"`
		NextCursor string     `json:"next_cursor"`
	}
	if err := c.rest(http.MethodGet, "/v1/sales/orders?"+q.Encode(), nil, &res); err != nil {
		return nil, "", err
	}
	rows := make([]map[string]any, 0, len(res.Data))
	for _, o := range res.Data {
		rows = append(rows, o.summary())
	}
	out := map[string]any{"orders": rows, "next_cursor": res.NextCursor}
	return out, fmt.Sprintf("%d orders.", len(rows)), nil
}

func toolGetOrder(c *mcpCall, args map[string]any) (any, string, error) {
	var a struct {
		OrderID string `json:"order_id"`
		Number  string `json:"number"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, "", err
	}
	var path string
	switch {
	case a.OrderID != "":
		path = "/v1/sales/orders/" + url.PathEscape(a.OrderID)
	case a.Number != "":
		path = "/v1/sales/orders/by-number/" + url.PathEscape(strings.TrimSpace(a.Number))
	default:
		return nil, "", badArg("order_id", "pass order_id or number")
	}
	var o orderRow
	if err := c.rest(http.MethodGet, path, nil, &o); err != nil {
		return nil, "", err
	}
	return o.detail(), fmt.Sprintf("Order %s is %s.", o.Number, o.Status), nil
}

func toolSearchProducts(c *mcpCall, args map[string]any) (any, string, error) {
	var a struct {
		Query string
		Limit int
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, "", err
	}
	n := a.Limit
	if n <= 0 {
		n = 10
	}
	var res struct {
		Data []struct {
			ID           uuid.UUID  `json:"id"`
			SKU          string     `json:"sku"`
			Name         string     `json:"name"`
			NameBN       string     `json:"name_bn"`
			ParentID     *uuid.UUID `json:"parent_id"`
			VariantCount int        `json:"variant_count"`
			Attributes   map[string]string
			ExactMatch   bool `json:"exact_match"`
			Quote        struct {
				Price struct {
					Minor    int64  `json:"minor"`
					Currency string `json:"currency"`
				} `json:"price"`
				ListPrice struct {
					Minor int64 `json:"minor"`
				} `json:"list_price"`
				Rule      string `json:"rule"`
				Available bool   `json:"available"`
				PreOrder  bool   `json:"pre_order"`
				Detail    string `json:"detail"`
			} `json:"quote"`
		} `json:"data"`
	}
	if err := c.rest(http.MethodGet, "/v1/stock/search?"+url.Values{"q": {a.Query}, "limit": {strconv.Itoa(n)}}.Encode(), nil, &res); err != nil {
		return nil, "", err
	}
	rows := []map[string]any{}
	for _, p := range res.Data {
		var av struct {
			Available any `json:"available"`
		}
		avail := ""
		if err := c.rest(http.MethodGet, "/v1/stock/available?product_id="+p.ID.String(), nil, &av); err == nil {
			avail = numText(av.Available)
		}
		row := map[string]any{"product_id": p.ID, "sku": p.SKU, "name": p.Name, "name_bn": p.NameBN, "parent_id": p.ParentID,
			"variant_count": p.VariantCount, "attributes": p.Attributes, "exact_match": p.ExactMatch,
			"price_minor": p.Quote.Price.Minor, "list_price_minor": p.Quote.ListPrice.Minor, "currency": p.Quote.Price.Currency,
			"price_rule": p.Quote.Rule, "price_detail": p.Quote.Detail, "sellable_now": p.Quote.Available, "pre_order": p.Quote.PreOrder,
			"available": avail}
		if p.VariantCount > 0 {
			row["variants"] = c.variantStock(p.ID)
		}
		rows = append(rows, row)
	}
	return map[string]any{"products": rows}, fmt.Sprintf("%d products match %q.", len(rows), a.Query), nil
}

// variantStock lists a template's variants (the ids stock moves, orders and listings use) with live availability.
func (c *mcpCall) variantStock(id uuid.UUID) []map[string]any {
	var vs struct {
		Data []struct {
			ID         uuid.UUID         `json:"id"`
			SKU        string            `json:"sku"`
			Attributes map[string]string `json:"attributes"`
		} `json:"data"`
	}
	var st struct {
		VariantStock map[uuid.UUID][]struct {
			Available qty.Qty `json:"available"`
		} `json:"variant_stock"`
	}
	if c.rest(http.MethodGet, "/v1/stock/products/"+id.String()+"/variants", nil, &vs) != nil {
		return nil
	}
	_ = c.rest(http.MethodGet, "/v1/stock/products/"+id.String()+"/stock", nil, &st)
	out := []map[string]any{}
	for i, v := range vs.Data {
		if i == 30 {
			break
		}
		var sum qty.Qty
		for _, l := range st.VariantStock[v.ID] {
			sum += l.Available
		}
		out = append(out, map[string]any{"variant_id": v.ID, "sku": v.SKU, "attributes": v.Attributes, "available": sum.String()})
	}
	return out
}

func toolLowStock(c *mcpCall, args map[string]any) (any, string, error) {
	var a struct {
		WarehouseID string `json:"warehouse_id"`
		Limit       int
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, "", err
	}
	path := "/v1/stock/low-stock"
	if a.WarehouseID != "" {
		path += "?warehouse_id=" + url.QueryEscape(a.WarehouseID)
	}
	var res struct {
		Threshold any              `json:"low_stock_threshold"`
		Data      []map[string]any `json:"data"`
	}
	if err := c.rest(http.MethodGet, path, nil, &res); err != nil {
		return nil, "", err
	}
	n := c.limit(a.Limit)
	truncated := len(res.Data) > n
	if truncated {
		res.Data = res.Data[:n]
	}
	return map[string]any{"low_stock_threshold": res.Threshold, "items": res.Data, "truncated": truncated},
		fmt.Sprintf("%d low-stock items.", len(res.Data)), nil
}

func toolAwaitingReply(c *mcpCall, args map[string]any) (any, string, error) {
	var a struct {
		Channel string
		Limit   int
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, "", err
	}
	q := url.Values{"status": {"open"}, "sandbox": {"false"}, "limit": {"200"}}
	if a.Channel != "" {
		q.Set("channel", a.Channel)
	}
	var res struct {
		Data []struct {
			ID             uuid.UUID  `json:"id"`
			Channel        string     `json:"channel"`
			CustomerName   string     `json:"customer_name"`
			Stage          string     `json:"stage"`
			Autopilot      bool       `json:"autopilot"`
			HandedOffAt    *time.Time `json:"handed_off_at"`
			HandoffReason  *string    `json:"handoff_reason"`
			LastInboundAt  *time.Time `json:"last_inbound_at"`
			LastOutboundAt *time.Time `json:"last_outbound_at"`
			UnreadCount    int        `json:"unread_count"`
			WindowOpen     bool       `json:"window_open"`
			LastMessage    *struct {
				Direction string `json:"direction"`
				Body      string `json:"body"`
			} `json:"last_message"`
		} `json:"data"`
	}
	if err := c.rest(http.MethodGet, "/v1/closer/conversations?"+q.Encode(), nil, &res); err != nil {
		return nil, "", err
	}
	now := c.sess.op.s.now()
	rows := []map[string]any{}
	for _, cv := range res.Data {
		if cv.LastInboundAt == nil || (cv.LastOutboundAt != nil && !cv.LastInboundAt.After(*cv.LastOutboundAt)) {
			continue
		}
		last := ""
		if cv.LastMessage != nil && (cv.LastMessage.Direction == "in" || cv.LastMessage.Direction == "inbound") {
			last = cleanText(cv.LastMessage.Body, 300)
		}
		rows = append(rows, map[string]any{"conversation_id": cv.ID, "channel": cv.Channel, "customer_name": cv.CustomerName,
			"waiting_since": cv.LastInboundAt, "waiting_minutes": int(now.Sub(*cv.LastInboundAt).Minutes()), "unread_count": cv.UnreadCount,
			"last_message": last, "window_open": cv.WindowOpen, "autopilot": cv.Autopilot, "handed_off": cv.HandedOffAt != nil,
			"handoff_reason": cv.HandoffReason, "stage": cv.Stage})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return rows[i]["waiting_since"].(*time.Time).Before(*rows[j]["waiting_since"].(*time.Time))
	})
	n := c.limit(a.Limit)
	if len(rows) > n {
		rows = rows[:n]
	}
	return map[string]any{"conversations": rows}, fmt.Sprintf("%d conversations await a reply.", len(rows)), nil
}

func toolConnections(c *mcpCall, _ map[string]any) (any, string, error) {
	var res struct {
		Data []Connection `json:"data"`
	}
	if err := c.rest(http.MethodGet, "/v1/connect/connections", nil, &res); err != nil {
		return nil, "", err
	}
	rows := []map[string]any{}
	for _, cn := range res.Data {
		r := map[string]any{"connection_id": cn.ID, "platform": cn.Platform, "platform_name": cn.PlatformName, "display_name": cn.DisplayName,
			"status": cn.Status, "mode": cn.Mode, "last_success_at": cn.LastSuccessAt, "last_error_code": cn.LastErrorCode,
			"consecutive_failures": cn.ConsecutiveFailures, "capabilities": cn.Capabilities}
		if h := cn.Health; h != nil {
			r["health"] = map[string]any{"status": h.Status, "lag_seconds": h.LagSeconds, "error_rate": h.ErrorRate, "open_alerts": h.OpenAlerts,
				"dead_webhooks": h.DeadWebhooks, "rate_limited": h.RateLimited, "runs_24h": h.Runs24h}
		}
		rows = append(rows, r)
	}
	return map[string]any{"connections": rows}, fmt.Sprintf("%d connections.", len(rows)), nil
}

func toolPayouts(c *mcpCall, args map[string]any) (any, string, error) {
	var a struct {
		ConnectionID string `json:"connection_id"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, "", err
	}
	q := ""
	if a.ConnectionID != "" {
		q = "?connection_id=" + url.QueryEscape(a.ConnectionID)
	}
	var clr struct {
		Data []ClearingView `json:"data"`
	}
	if err := c.rest(http.MethodGet, "/v1/connect/clearing"+q, nil, &clr); err != nil {
		return nil, "", err
	}
	var pays struct {
		Data []Payout `json:"data"`
	}
	if err := c.rest(http.MethodGet, "/v1/connect/payouts"+q, nil, &pays); err != nil {
		return nil, "", err
	}
	owed := []map[string]any{}
	for _, v := range clr.Data {
		owed = append(owed, map[string]any{"connection_id": v.ConnectionID, "platform": v.Platform, "display_name": v.DisplayName,
			"currency": v.Currency, "outstanding_minor": v.OutstandingMinor, "clearing_balance_minor": v.BalanceMinor,
			"unexplained_minor": v.UnexplainedMinor, "buckets_days": v.Buckets, "by_method": v.ByMethod, "oldest_days": v.OldestDays,
			"outstanding_orders": len(v.Orders)})
	}
	recent := []map[string]any{}
	for i, p := range pays.Data {
		if i == 10 {
			break
		}
		recent = append(recent, map[string]any{"payout_id": p.ID, "connection_id": p.ConnectionID, "external_payout_id": p.ExternalPayoutID,
			"status": p.Status, "currency": p.Currency, "gross_minor": p.GrossMinor, "fees_minor": p.FeesMinor, "shipping_minor": p.ShippingMinor,
			"refunds_minor": p.RefundsMinor, "net_minor": p.NetMinor, "paid_at": p.PaidAt, "posting_status": p.PostingStatus})
	}
	return map[string]any{"owed_by_channel": owed, "recent_payouts": recent},
		fmt.Sprintf("%d channels with clearing balances, %d recent payouts.", len(owed), len(recent)), nil
}

func toolProductListings(c *mcpCall, args map[string]any) (any, string, error) {
	var a struct {
		ProductID uuid.UUID `json:"product_id"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, "", badArg("product_id", "a product id (uuid)")
	}
	if !c.sess.perms.Allows(PermRead) {
		return nil, "", &toolErr{Status: 403, Code: "permission_denied", Message: "missing permission " + PermRead}
	}
	ls, err := c.sess.op.s.listingsForProduct(c.ctx, c.sess.tid, a.ProductID)
	if err != nil {
		return nil, "", err
	}
	return map[string]any{"listings": ls}, fmt.Sprintf("Listed on %d channel listings.", len(ls)), nil
}

// --- write tools --------------------------------------------------------------------------------------------------------

func (c *mcpCall) defaultWarehouse() (string, error) {
	var res struct {
		Data []struct {
			ID        uuid.UUID `json:"id"`
			IsDefault bool      `json:"is_default"`
		} `json:"data"`
	}
	if err := c.rest(http.MethodGet, "/v1/stock/warehouses", nil, &res); err != nil {
		return "", err
	}
	for _, w := range res.Data {
		if w.IsDefault {
			return w.ID.String(), nil
		}
	}
	if len(res.Data) > 0 {
		return res.Data[0].ID.String(), nil
	}
	return "", &toolErr{Status: 422, Code: "no_warehouse", Message: "the workspace has no warehouse"}
}

func toolAdjustStock(c *mcpCall, args map[string]any) (any, string, error) {
	var a struct {
		ProductID   string `json:"product_id"`
		Delta       any    `json:"delta"`
		CountedQty  any    `json:"counted_qty"`
		WarehouseID string `json:"warehouse_id"`
		Reason      string `json:"reason"`
		Idem        string `json:"idempotency_key"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, "", err
	}
	c.idemKey = a.Idem
	delta, counted := numText(a.Delta), numText(a.CountedQty)
	if (delta == "") == (counted == "") {
		return nil, "", badArg("delta", "pass exactly one of delta (signed change) or counted_qty (the count)")
	}
	wh := a.WarehouseID
	if wh == "" {
		var err error
		if wh, err = c.defaultWarehouse(); err != nil {
			return nil, "", err
		}
	}
	line := map[string]any{"product_id": a.ProductID, "warehouse_id": wh}
	if delta != "" {
		line["qty"] = delta
	} else {
		line["counted_qty"] = counted
	}
	var op map[string]any
	if err := c.rest(http.MethodPost, "/v1/stock/moves", map[string]any{"kind": "adjustment", "ref": "mcp:adjust_stock",
		"note": cleanText("MCP: "+a.Reason, 2000), "lines": []any{line}}, &op); err != nil {
		return nil, "", err
	}
	var av struct {
		Available any `json:"available"`
	}
	_ = c.rest(http.MethodGet, "/v1/stock/available?product_id="+url.QueryEscape(a.ProductID), nil, &av)
	out := map[string]any{"operation_id": op["id"], "state": op["state"], "kind": "adjustment", "product_id": a.ProductID, "warehouse_id": wh,
		"available_now": numText(av.Available)}
	return out, fmt.Sprintf("Stock adjusted; %s available now.", numText(av.Available)), nil
}

func (c *mcpCall) productBySKU(sku string) (string, error) {
	var res struct {
		Data []struct {
			ID           uuid.UUID `json:"id"`
			SKU          string    `json:"sku"`
			VariantCount int       `json:"variant_count"`
		} `json:"data"`
	}
	if err := c.rest(http.MethodGet, "/v1/stock/search?"+url.Values{"q": {sku}, "limit": {"10"}}.Encode(), nil, &res); err != nil {
		return "", err
	}
	for _, p := range res.Data {
		if strings.EqualFold(p.SKU, sku) && p.VariantCount == 0 {
			return p.ID.String(), nil
		}
		if p.VariantCount > 0 {
			for _, v := range c.variantStock(p.ID) {
				if strings.EqualFold(fmt.Sprint(v["sku"]), sku) {
					return fmt.Sprint(v["variant_id"]), nil
				}
			}
		}
	}
	return "", badArg("lines.sku", "no product has the sku "+sku+"; use search_products")
}

func toolCreateOrder(c *mcpCall, args map[string]any) (any, string, error) {
	var a struct {
		Customer struct {
			Name  string `json:"name"`
			Phone string `json:"phone"`
		} `json:"customer"`
		Address struct {
			Line1    string `json:"line1"`
			Area     string `json:"area"`
			Upazila  string `json:"upazila"`
			District string `json:"district"`
			PostCode string `json:"post_code"`
		} `json:"shipping_address"`
		Lines []struct {
			ProductID string `json:"product_id"`
			SKU       string `json:"sku"`
			Qty       any    `json:"qty"`
		} `json:"lines"`
		PaymentMethod string `json:"payment_method"`
		Delivery      *int64 `json:"delivery_charge_override_minor"`
		Notes         string `json:"notes"`
		Submit        *bool  `json:"submit"`
		Idem          string `json:"idempotency_key"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, "", err
	}
	c.idemKey = a.Idem
	lines := []map[string]any{}
	for i, l := range a.Lines {
		pid := l.ProductID
		if pid == "" {
			if l.SKU == "" {
				return nil, "", badArg(fmt.Sprintf("lines.%d", i), "each line needs product_id or sku")
			}
			var err error
			if pid, err = c.productBySKU(l.SKU); err != nil {
				return nil, "", err
			}
		}
		q := numText(l.Qty)
		if q == "" {
			return nil, "", badArg(fmt.Sprintf("lines.%d.qty", i), "qty is required")
		}
		lines = append(lines, map[string]any{"product_id": pid, "qty": q})
	}
	submit := true
	if a.Submit != nil {
		submit = *a.Submit
	}
	pm := a.PaymentMethod
	if pm == "" {
		pm = "cod"
	}
	// NEW-18: the order is created as a draft first; above the workspace's confirmation amount it stays one until a
	// person confirms it in the console (mcp_confirm.go), below it the assistant's submit confirms it at once
	body := map[string]any{"channel": "manual", "customer": map[string]any{"name": a.Customer.Name, "phone": a.Customer.Phone},
		"shipping_address": map[string]any{"line1": a.Address.Line1, "area": a.Address.Area, "upazila": a.Address.Upazila,
			"district": a.Address.District, "post_code": a.Address.PostCode},
		"lines": lines, "payment_method": pm, "notes": a.Notes, "submit": false, "idempotency_key": "mcp:" + a.Idem}
	if a.Delivery != nil {
		body["delivery_charge_override_minor"] = *a.Delivery
	}
	var o orderRow
	if err := c.rest(http.MethodPost, "/v1/sales/orders", body, &o); err != nil {
		return nil, "", err
	}
	if !submit {
		return o.detail(), fmt.Sprintf("Draft order %s saved, total %d %s.", o.Number, o.TotalMinor, o.Currency), nil
	}
	if wait, limit := c.sess.cfg.needsConfirmation(o.TotalMinor, o.Currency); wait {
		cf, err := c.holdForConfirmation(o, limit)
		if err != nil {
			return nil, "", err
		}
		out := o.detail()
		out["awaiting_owner_confirmation"] = true
		out["confirmation_id"] = cf.ID
		out["confirmation_threshold_minor"] = limit
		out["confirmation_expires_at"] = cf.ExpiresAt
		out["next_step"] = "Tell the user the order is saved as a draft and waits for a person to confirm it in the Owletly console " +
			"(Developer → AI assistants → Waiting for you). Do not create it again; get_order shows when it is confirmed."
		return out, fmt.Sprintf("Order %s saved as a draft: its total %d %s is above the amount the owner set for AI assistants, "+
			"so a person must confirm it in the Owletly console.", o.Number, o.TotalMinor, o.Currency), nil
	}
	key := c.idemKey
	c.idemKey = key + ":confirm" // its own idempotency key: a retry replays the confirmation instead of failing on a non-draft
	err := c.rest(http.MethodPost, "/v1/sales/orders/"+o.ID.String()+"/confirm", nil, &o)
	c.idemKey = key
	if err != nil {
		return nil, "", err
	}
	return o.detail(), fmt.Sprintf("Order %s created (%s), total %d %s.", o.Number, o.Status, o.TotalMinor, o.Currency), nil
}

func toolReply(c *mcpCall, args map[string]any) (any, string, error) {
	var a struct {
		ConversationID string `json:"conversation_id"`
		Text           string `json:"text"`
		KeepAutopilot  bool   `json:"keep_autopilot"`
		Idem           string `json:"idempotency_key"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, "", err
	}
	c.idemKey = a.Idem
	body := map[string]any{"text": a.Text, "keep_autopilot": a.KeepAutopilot}
	if a.Idem != "" {
		body["idempotency_key"] = "mcp:" + a.Idem
	}
	var msg map[string]any
	if err := c.rest(http.MethodPost, "/v1/closer/conversations/"+url.PathEscape(a.ConversationID)+"/messages", body, &msg); err != nil {
		return nil, "", err
	}
	out := map[string]any{"message_id": msg["id"], "status": msg["status"], "conversation_id": a.ConversationID, "sent_at": msg["created_at"]}
	return out, fmt.Sprintf("Reply %v.", msg["status"]), nil
}

func toolPublish(c *mcpCall, args map[string]any) (any, string, error) {
	var a struct {
		ConnectionID string `json:"connection_id"`
		ProductID    string `json:"product_id"`
		Idem         string `json:"idempotency_key"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, "", err
	}
	c.idemKey = a.Idem
	var res struct {
		Published int    `json:"published"`
		Links     []Link `json:"links"`
	}
	if err := c.rest(http.MethodPost, "/v1/connect/connections/"+url.PathEscape(a.ConnectionID)+"/publish",
		map[string]any{"product_ids": []string{a.ProductID}}, &res); err != nil {
		return nil, "", err
	}
	links := []map[string]any{}
	for _, l := range res.Links {
		if l.ProductID == nil {
			continue
		}
		links = append(links, map[string]any{"link_id": l.ID, "product_id": l.ProductID, "external_listing_id": l.ExternalListingID,
			"external_variant_id": l.ExternalVariantID, "paused": l.Paused})
	}
	if len(links) > 50 {
		links = links[:50]
	}
	return map[string]any{"published": res.Published, "connection_id": a.ConnectionID, "links": links},
		fmt.Sprintf("Published %d product(s).", res.Published), nil
}

func toolSetPaused(c *mcpCall, args map[string]any) (any, string, error) {
	var a struct {
		LinkID string `json:"link_id"`
		Paused bool   `json:"paused"`
	}
	if err := decodeArgs(args, &a); err != nil {
		return nil, "", err
	}
	var l Link
	if err := c.rest(http.MethodPatch, "/v1/connect/links/"+url.PathEscape(a.LinkID), map[string]any{"paused": a.Paused}, &l); err != nil {
		return nil, "", err
	}
	state := "resumed"
	if l.Paused {
		state = "paused"
	}
	return map[string]any{"link_id": l.ID, "connection_id": l.ConnectionID, "product_id": l.ProductID, "paused": l.Paused,
		"external_listing_id": l.ExternalListingID}, "Listing " + state + ".", nil
}

// listMCPTools is GET /v1/connect/mcp/tools: the console's developer page (every tool, read and write).
func (m *Module) listMCPTools(w http.ResponseWriter, r *http.Request) error {
	defs := []map[string]any{}
	for _, t := range mcpTools {
		d := toolDef(t)
		d["scope"] = "mcp:read"
		if t.Write {
			d["scope"] = "mcp:write"
		}
		defs = append(defs, d)
	}
	// endpoint is absolute (2026-12-05): an assistant outside the browser cannot resolve "/mcp". Base: config
	// OWLETLY_PUBLIC_API_URL, else http://localhost:<port> in dev / test, else OWLETLY_PUBLIC_BASE_URL.
	return httpx.OK(w, map[string]any{"data": defs, "protocol_versions": mcpSupportedVersions(),
		"endpoint": m.svc.d.Config.APIBaseURL() + "/mcp", "endpoint_path": "/mcp"})
}
