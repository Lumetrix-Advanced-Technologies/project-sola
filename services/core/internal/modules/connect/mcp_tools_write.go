package connect

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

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
