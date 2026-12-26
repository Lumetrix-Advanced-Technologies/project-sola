package commerce

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- orders -----------------------------------------------------------------------------------------------------

type wooAddress struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Company   string `json:"company"`
	Address1  string `json:"address_1"`
	Address2  string `json:"address_2"`
	City      string `json:"city"`
	State     string `json:"state"`
	Postcode  string `json:"postcode"`
	Country   string `json:"country"`
	Email     string `json:"email"`
	Phone     string `json:"phone"`
}

type wooOrder struct {
	ID              flexString `json:"id"`
	Number          string     `json:"number"`
	Status          string     `json:"status"`
	Currency        string     `json:"currency"`
	DateCreatedGMT  string     `json:"date_created_gmt"`
	DateModifiedGMT string     `json:"date_modified_gmt"`
	DatePaidGMT     *string    `json:"date_paid_gmt"`
	ShippingTotal   string     `json:"shipping_total"`
	TotalTax        string     `json:"total_tax"`
	Total           string     `json:"total"`
	CustomerID      flexString `json:"customer_id"`
	CustomerNote    string     `json:"customer_note"`
	PaymentMethod   string     `json:"payment_method"`
	Billing         wooAddress `json:"billing"`
	Shipping        wooAddress `json:"shipping"`
	LineItems       []struct {
		ID          flexString `json:"id"`
		Name        string     `json:"name"`
		ProductID   flexString `json:"product_id"`
		VariationID flexString `json:"variation_id"`
		Quantity    int64      `json:"quantity"`
		SKU         string     `json:"sku"`
		Subtotal    string     `json:"subtotal"`
		Total       string     `json:"total"`
	} `json:"line_items"`
	Refunds  []json.RawMessage `json:"refunds"`
	MetaData []wooMeta         `json:"meta_data"`
}

// wooStatus maps an order status (table in the integration doc §6). Custom statuses from shipping plugins are
// matched by name.
func wooStatus(s string) string {
	s = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "wc-")
	switch s {
	case "pending", "on-hold", "checkout-draft":
		return OrderPending
	case "processing":
		return OrderPaid
	case "completed":
		return OrderShipped
	case "cancelled", "failed", "trash":
		return OrderCancelled
	case "refunded":
		return OrderRefunded
	}
	switch {
	case strings.Contains(s, "deliver"):
		return OrderDelivered
	case strings.Contains(s, "return"):
		return OrderReturned
	case strings.Contains(s, "ship") || strings.Contains(s, "dispatch") || strings.Contains(s, "transit"):
		return OrderShipped
	case strings.Contains(s, "pack") || strings.Contains(s, "ready"):
		return OrderProcessing
	}
	return OrderPending
}

func wooMetaString(ms []wooMeta, key string) string {
	for _, m := range ms {
		if m.Key == key {
			switch v := m.Value.(type) {
			case string:
				return v
			default:
				b, _ := json.Marshal(v)
				return string(b)
			}
		}
	}
	return ""
}

func (w wooOrder) order() ExternalOrder {
	cur := strings.ToUpper(w.Currency)
	o := ExternalOrder{ExternalID: w.ID.String(), Number: cmp.Or(w.Number, w.ID.String()), Currency: cur, Status: wooStatus(w.Status),
		PaymentMethod: strings.ToLower(w.PaymentMethod), Shipping: mustMinor(w.ShippingTotal, cur), Tax: mustMinor(w.TotalTax, cur),
		Total: mustMinor(w.Total, cur), Discount: money.New(0, cur), Note: w.CustomerNote, PlacedAt: wooTime(w.DateCreatedGMT),
		UpdatedAt: wooTime(w.DateModifiedGMT)}
	cod := o.PaymentMethod == "cod"
	o.PlatformCollected = !cod
	paid := w.DatePaidGMT != nil && strings.TrimSpace(*w.DatePaidGMT) != ""
	switch {
	case o.Status == OrderRefunded:
		o.PaymentStatus = PaymentRefunded
	case len(w.Refunds) > 0:
		o.PaymentStatus = PaymentPartRef
	case paid && !cod:
		o.PaymentStatus = PaymentPaid
	case cod:
		o.PaymentStatus = PaymentCOD
	default:
		o.PaymentStatus = PaymentPending
	}
	// refunds are listed with negative totals ("-10.00"); total stays the order's original total
	refunded := int64(0)
	for _, raw := range w.Refunds {
		var r struct {
			Total string `json:"total"`
		}
		if json.Unmarshal(raw, &r) == nil {
			if v := mustMinor(r.Total, cur).Minor; v < 0 {
				refunded -= v
			} else {
				refunded += v
			}
		}
	}
	o.Refunded = money.New(refunded, cur)
	for _, li := range w.LineItems {
		if li.Quantity <= 0 {
			continue
		}
		sub, tot := mustMinor(li.Subtotal, cur), mustMinor(li.Total, cur)
		unit := (sub.Minor + li.Quantity - 1) / li.Quantity // ceil: the residual becomes discount, never negative
		disc := unit*li.Quantity - tot.Minor
		if disc < 0 {
			disc = 0
		}
		o.Lines = append(o.Lines, ExternalLine{ExternalLineID: li.ID.String(), ExternalListingID: li.ProductID.String(),
			ExternalVariantID: wooVariantID(li.ProductID.String(), li.VariationID.String()), SKU: li.SKU, Title: li.Name,
			Quantity: li.Quantity, UnitPrice: money.New(unit, cur), Discount: money.New(disc, cur)})
	}
	balanceOrder(&o) // fee lines (COD / bKash charges) become shipping; unallocated discounts become order discount
	ship := w.Shipping
	if strings.TrimSpace(ship.Address1) == "" {
		ship = w.Billing
	}
	o.ShippingAddress = Address{Name: strings.TrimSpace(ship.FirstName + " " + ship.LastName), Line1: ship.Address1, Line2: ship.Address2,
		City: ship.City, Region: ship.State, PostCode: ship.Postcode, Country: strings.ToUpper(ship.Country), Phone: cmp.Or(ship.Phone, w.Billing.Phone)}
	o.Customer = Customer{ExternalID: w.CustomerID.String(), Name: strings.TrimSpace(w.Billing.FirstName + " " + w.Billing.LastName),
		Email: w.Billing.Email, Phone: cmp.Or(w.Billing.Phone, ship.Phone)}
	if o.Customer.ExternalID == "0" {
		o.Customer.ExternalID = "" // guest checkout
	}
	o.NoticeVersion = strings.TrimSpace(wooMetaString(w.MetaData, wooNoticeMeta))
	if raw := wooMetaString(w.MetaData, wooFulfilMeta); raw != "" {
		var f Fulfillment
		if json.Unmarshal([]byte(raw), &f) == nil && f.TrackingNumber != "" {
			o.Fulfillments = append(o.Fulfillments, f)
		}
	}
	return o
}

// ListOrders scans orders modified at or after the cursor (stable id order; dates in GMT). The first scan reads 30
// days; orders closed before the connection's first scan are history and never imported (skipHistory).
func (p *wooProvider) ListOrders(ctx context.Context, q OrderQuery) (Page[ExternalOrder], error) {
	sc := openScan(q.Cursor, p.now(), initialOrderLookback)
	limit := q.Limit
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	page, _ := strconv.Atoi(sc.Page)
	page = max(page, 1)
	var ws []wooOrder
	res, err := p.call(ctx, http.MethodGet, wooAPIPath+"/orders", url.Values{"modified_after": {wooDate(sc.Since)}, "dates_are_gmt": {"true"},
		"orderby": {"id"}, "order": {"asc"}, "per_page": {strconv.Itoa(limit)}, "page": {strconv.Itoa(page)}}, nil, &ws)
	if err != nil {
		return Page[ExternalOrder]{}, err
	}
	out := Page[ExternalOrder]{}
	for _, w := range ws {
		sc.see(wooTime(w.DateModifiedGMT))
		o := w.order()
		if sc.skipHistory(o) {
			continue
		}
		out.Items = append(out.Items, o)
	}
	if page < wooPages(res.Header) && len(ws) > 0 {
		out.HasMore, out.Next = true, sc.more(strconv.Itoa(page+1))
	} else {
		out.Next = sc.done(p.now())
	}
	return out, nil
}

// GetOrder pulls one order (webhooks are hints).
func (p *wooProvider) GetOrder(ctx context.Context, externalOrderID string) (ExternalOrder, error) {
	var w wooOrder
	if _, err := p.call(ctx, http.MethodGet, wooAPIPath+"/orders/"+url.PathEscape(strings.TrimSpace(externalOrderID)), nil, nil, &w); err != nil {
		return ExternalOrder{}, err
	}
	return w.order(), nil
}

// --- fulfillment ------------------------------------------------------------------------------------------------

// CreateFulfillment records the shipment on the order: a note with carrier and tracking (visible to the buyer when
// NotifyCustomer), owletly's fulfillment meta, and the status "completed" (WooCommerce core's "fulfilled"; it sends
// the shop's completed-order email). A retry with the same Ref returns the recorded fulfillment.
func (p *wooProvider) CreateFulfillment(ctx context.Context, in FulfillmentInput) (Fulfillment, error) {
	id := strings.TrimSpace(in.ExternalOrderID)
	var w wooOrder
	if _, err := p.call(ctx, http.MethodGet, wooAPIPath+"/orders/"+url.PathEscape(id), nil, nil, &w); err != nil {
		return Fulfillment{}, err
	}
	if in.Ref != "" && wooMetaString(w.MetaData, wooFulfilRefMeta) == in.Ref {
		if fs := w.order().Fulfillments; len(fs) > 0 {
			return fs[0], nil
		}
	}
	f := Fulfillment{ExternalID: cmp.Or(in.Ref, "wc-"+id+"-"+in.TrackingNumber), ExternalOrderID: id, Status: "shipped",
		Carrier: strings.TrimSpace(in.Carrier), TrackingNumber: strings.TrimSpace(in.TrackingNumber), CreatedAt: p.now()}
	if strings.HasPrefix(in.TrackingURL, "https://") {
		f.TrackingURL = in.TrackingURL
	}
	note := "Shipped"
	if f.Carrier != "" {
		note += " with " + f.Carrier
	}
	if f.TrackingNumber != "" {
		note += ". Tracking number: " + f.TrackingNumber
	}
	if f.TrackingURL != "" {
		note += " (" + f.TrackingURL + ")"
	}
	if _, err := p.call(ctx, http.MethodPost, wooAPIPath+"/orders/"+url.PathEscape(id)+"/notes", nil,
		map[string]any{"note": note + ".", "customer_note": in.NotifyCustomer}, nil); err != nil {
		return Fulfillment{}, err
	}
	meta, _ := json.Marshal(f)
	body := map[string]any{"meta_data": []wooMeta{{Key: wooFulfilMeta, Value: string(meta)}, {Key: wooFulfilRefMeta, Value: in.Ref}}}
	switch wooStatus(w.Status) {
	case OrderPending, OrderPaid, OrderProcessing:
		body["status"] = "completed"
	}
	if _, err := p.call(ctx, http.MethodPut, wooAPIPath+"/orders/"+url.PathEscape(id), nil, body, nil); err != nil {
		return Fulfillment{}, err
	}
	return f, nil
}

// --- webhooks management ----------------------------------------------------------------------------------------

type wooWebhook struct {
	ID          flexString `json:"id"`
	Name        string     `json:"name"`
	Status      string     `json:"status"`
	Topic       string     `json:"topic"`
	DeliveryURL string     `json:"delivery_url"`
}

// wooOwnWebhookName reports whether a webhook is one owletly created: "Owletly <topic>", or "owletly <topic>" from
// before D-1081 (never another plugin's webhook that merely mentions the name).
func wooOwnWebhookName(name string) bool {
	return strings.HasPrefix(strings.ToLower(name), strings.ToLower(wooAppName)+" ")
}

func (p *wooProvider) ownWebhooks(ctx context.Context) ([]wooWebhook, error) {
	var hs []wooWebhook
	// WooCommerce's search is a case-insensitive LIKE on the name; the prefix check keeps only owletly's own
	// webhooks (another plugin's "Zapier owletly bridge" is never touched), old lower-case names included.
	if _, err := p.call(ctx, http.MethodGet, wooAPIPath+"/webhooks", url.Values{"per_page": {"100"}, "search": {"owletly"}}, nil, &hs); err != nil {
		return nil, err
	}
	out := hs[:0]
	for _, h := range hs {
		if wooOwnWebhookName(h.Name) {
			out = append(out, h)
		}
	}
	return out, nil
}

// EnsureWebhooks implements WebhookRegistrar: owletly's webhooks (one per topic) deliver to
// <target>?account=<shop> signed with the shop's own secret; owletly webhooks pointing anywhere else (an old public
// origin) are deleted. Without an app webhook secret the connection is poll-only (nothing is created).
func (p *wooProvider) EnsureWebhooks(ctx context.Context, t WebhookTarget) (int, error) {
	if p.master == "" {
		return 0, nil
	}
	target := strings.TrimSpace(t.HooksURL)
	if !strings.HasPrefix(target, "https://") {
		return 0, apperr.Unprocessable("callback_not_https", "WooCommerce delivers webhooks to an https URL only (connect setting callback_base_url)")
	}
	return p.ensureWebhooks(ctx, target+"?account="+url.QueryEscape(p.account), wooWebhookSecret(p.master, p.account))
}

// ensureWebhooks creates owletly's webhooks (once per topic and delivery URL) and removes owletly's webhooks with
// another delivery URL.
func (p *wooProvider) ensureWebhooks(ctx context.Context, deliveryURL, secret string) (int, error) {
	have, err := p.ownWebhooks(ctx)
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, h := range have {
		if h.DeliveryURL != deliveryURL {
			if _, err := p.call(ctx, http.MethodDelete, wooAPIPath+"/webhooks/"+url.PathEscape(h.ID.String()), url.Values{"force": {"true"}}, nil, nil); err != nil &&
				!apperr.IsNotFound(err) {
				return changed, err
			}
			changed++
		}
	}
	for _, topic := range wooWebhookTopics {
		found := false
		for _, h := range have {
			if h.Topic == topic && h.DeliveryURL == deliveryURL && h.Status == "active" {
				found = true
			}
		}
		if found {
			continue
		}
		if _, err := p.call(ctx, http.MethodPost, wooAPIPath+"/webhooks", nil, map[string]any{"name": wooAppName + " " + topic, "topic": topic,
			"delivery_url": deliveryURL, "secret": secret, "status": "active"}, nil); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

// Revoke deletes owletly's webhooks. WooCommerce has no API to revoke the key itself: ErrUnsupported tells
// connect so (the owner deletes the key under WooCommerce → Settings → Advanced → REST API).
func (p *wooProvider) Revoke(ctx context.Context) error {
	if hs, err := p.ownWebhooks(ctx); err == nil {
		for _, h := range hs {
			_, _ = p.call(ctx, http.MethodDelete, wooAPIPath+"/webhooks/"+url.PathEscape(h.ID.String()), url.Values{"force": {"true"}}, nil, nil)
		}
	}
	return ErrUnsupported
}

// --- webhook verification ---------------------------------------------------------------------------------------

type wooWebhooks struct{}

var wooTopics = map[string]string{
	"order.created":    TopicOrderCreated,
	"order.updated":    TopicOrderUpdated,
	"order.restored":   TopicOrderUpdated,
	"order.deleted":    TopicOrderUpdated, // pulled again: a trashed order reads as cancelled, a deleted one as gone
	"product.created":  TopicListingUpdated,
	"product.updated":  TopicListingUpdated,
	"product.restored": TopicListingUpdated,
	"product.deleted":  TopicListingDeleted,
}

// VerifyWebhook checks X-WC-Webhook-Signature against the shop's derived secret(s) in constant time BEFORE parsing
// the body, then the signed modification date against the delivery horizon. The shop is named by the ?account= of
// owletly's delivery URL (set when the webhook was created), or by X-WC-Webhook-Source.
func (wooWebhooks) VerifyWebhook(req WebhookRequest) (WebhookEvent, error) {
	account := ""
	if req.Query != nil {
		account = strings.TrimSpace(req.Query.Get("account"))
	}
	if account == "" {
		account = wooAccountKey(req.Header.Get("X-WC-Webhook-Source"))
	}
	if account == "" || len(account) > 300 {
		return WebhookEvent{}, ErrInvalidSignature
	}
	var secrets []string
	for _, m := range req.Secrets {
		if m != "" {
			secrets = append(secrets, wooWebhookSecret(m, account))
		}
	}
	if !VerifyHMACBase64(req.Body, req.Header.Get("X-WC-Webhook-Signature"), secrets...) {
		return WebhookEvent{}, ErrInvalidSignature
	}
	var b struct {
		ID              flexString `json:"id"`
		DateModifiedGMT string     `json:"date_modified_gmt"`
		DateCreatedGMT  string     `json:"date_created_gmt"`
	}
	if err := json.Unmarshal(req.Body, &b); err != nil {
		return WebhookEvent{}, apperr.BadRequest("invalid_body", "the WooCommerce webhook body is not JSON")
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	occurred := now
	if t := wooTime(cmp.Or(b.DateModifiedGMT, b.DateCreatedGMT)); !t.IsZero() {
		if !WithinWindow(t, now, max(req.Tolerance, wooWebhookHorizon)) {
			return WebhookEvent{}, ErrSignatureExpired
		}
		occurred = t
	}
	raw := strings.TrimSpace(req.Header.Get("X-WC-Webhook-Topic"))
	topic, ok := wooTopics[raw]
	if !ok {
		topic = "unhandled." + truncate(raw, 60)
	}
	id := strings.TrimSpace(req.Header.Get("X-WC-Webhook-Delivery-ID"))
	if id == "" {
		sum := sha256.Sum256(req.Body)
		id = base64.RawURLEncoding.EncodeToString(sum[:12])
	}
	return WebhookEvent{ID: truncate("wc:"+strings.TrimSpace(req.Header.Get("X-WC-Webhook-ID"))+":"+id, 200), Platform: PlatformWooCommerce,
		Topic: topic, AccountID: account, ObjectID: b.ID.String(), OccurredAt: occurred, Verified: true}, nil
}
