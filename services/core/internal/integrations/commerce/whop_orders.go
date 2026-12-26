package commerce

import (
	"cmp"
	"context"
	"crypto/hmac"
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

// --- orders (payments) -------------------------------------------------------------------------------------------------

type whopPayment struct {
	ID              string     `json:"id"`
	AccountID       string     `json:"account_id"`
	Status          string     `json:"status"`
	Substatus       string     `json:"substatus"`
	Currency        string     `json:"currency"`
	Total           *whopMoney `json:"total"`
	AmountAfterFees *whopMoney `json:"amount_after_fees"` // what the account keeps: total less Whop's fees
	Subtotal        *whopMoney `json:"subtotal"`
	TaxAmount       *whopMoney `json:"tax_amount"`
	TaxBehavior     string     `json:"tax_behavior"`
	RefundedAmount  *whopMoney `json:"refunded_amount"`
	PaymentMethod   string     `json:"payment_method_type"`
	CreatedAt       string     `json:"created_at"`
	UpdatedAt       string     `json:"updated_at"`
	PaidAt          string     `json:"paid_at"`
	RefundedAt      string     `json:"refunded_at"`
	ProductID       string     `json:"product_id"`
	VariantID       string     `json:"variant_id"`
	MembershipID    string     `json:"membership_id"`
	CustomerEmail   string     `json:"customer_email"`
	CustomerPhone   string     `json:"customer_phone"`
	BillingReason   string     `json:"billing_reason"`
	ShipmentID      string     `json:"shipment_id"`
	ShippingAddress *struct {
		Name       string `json:"name"`
		Line1      string `json:"line1"`
		Line2      string `json:"line2"`
		City       string `json:"city"`
		State      string `json:"state"`
		PostalCode string `json:"postal_code"`
		Country    string `json:"country"`
	} `json:"shipping_address"`
	User *struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Username string `json:"username"`
	} `json:"user"`
	LineItems []struct {
		ID             string      `json:"id"`
		Label          string      `json:"label"`
		ProductID      string      `json:"product_id"`
		VariantID      string      `json:"variant_id"`
		SKU            string      `json:"sku"`
		Quantity       json.Number `json:"quantity"`
		Subtotal       *whopMoney  `json:"subtotal"`
		DiscountAmount *whopMoney  `json:"discount_amount"`
	} `json:"line_items"`
}

// whopOrderStatus maps (status, substatus) and whether the order ships physically.
func whopOrderStatus(p whopPayment, physical bool) (status, payment string) {
	sub := strings.ToLower(p.Substatus)
	switch strings.ToLower(p.Status) {
	case "paid":
		switch sub {
		case "refunded", "auto_refunded", "dispute_lost", "resolution_lost":
			return OrderRefunded, PaymentRefunded
		case "partially_refunded":
			if physical {
				return OrderPaid, PaymentPartRef
			}
			return OrderDelivered, PaymentPartRef
		}
		if physical {
			return OrderPaid, PaymentPaid
		}
		return OrderDelivered, PaymentPaid // Whop grants the digital access at payment
	case "void", "uncollectible":
		return OrderCancelled, PaymentPending
	}
	return OrderPending, PaymentPending // draft, open, pending, authorized, unresolved
}

func (p *whopProvider) mapPayment(w whopPayment) ExternalOrder {
	cur := strings.ToUpper(w.Currency)
	if cur == "" && w.Total != nil {
		cur = strings.ToUpper(w.Total.Currency)
	}
	z := func(v int64) money.Amount { return money.New(v, cur) }
	physical := w.ShippingAddress != nil && w.ShippingAddress.Line1 != ""
	st, pay := whopOrderStatus(w, physical)
	o := ExternalOrder{ExternalID: w.ID, Number: w.ID, Status: st, PaymentStatus: pay, PaymentMethod: "whop", PlatformCollected: true,
		Currency: cur, FulfilledByChannel: !physical, PlacedAt: lvTime(cmp.Or(w.PaidAt, w.CreatedAt)), UpdatedAt: lvTime(cmp.Or(w.UpdatedAt, w.CreatedAt)),
		Shipping: z(0), Discount: z(0)}
	if w.PaymentMethod != "" {
		o.PaymentMethod = "whop:" + w.PaymentMethod
	}
	for i, li := range w.LineItems {
		qty, _ := lvWhole(string(li.Quantity))
		if qty <= 0 {
			qty = 1
		}
		total := li.Subtotal.minor(cur)
		unit, extra := lvSplitLine(total, qty)
		id := li.ID
		if id == "" {
			id = w.ID + "-" + strconv.Itoa(i+1)
		}
		o.Lines = append(o.Lines, ExternalLine{ExternalLineID: id, ExternalListingID: li.ProductID, ExternalVariantID: li.VariantID,
			SKU: li.SKU, Title: lvClean(li.Label, 300), Quantity: qty, UnitPrice: z(unit), Discount: z(li.DiscountAmount.minor(cur) + extra)})
	}
	if len(o.Lines) == 0 { // payments before item snapshots: the variant itself
		sub := w.Subtotal.minor(cur)
		if w.Subtotal == nil {
			sub = w.Total.minor(cur) - w.TaxAmount.minor(cur)
		}
		o.Lines = []ExternalLine{{ExternalLineID: w.ID + "-1", ExternalListingID: w.ProductID, ExternalVariantID: w.VariantID, Quantity: 1,
			UnitPrice: z(max(sub, 0)), Discount: z(0)}}
	}
	o.Tax = z(w.TaxAmount.minor(cur))
	o.Total = z(w.Total.minor(cur))
	o.Refunded = z(max(w.RefundedAmount.minor(cur), 0)) // partial refunds add up (ExternalOrder.Refunded)
	o.ChannelFee = z(0)
	if w.AmountAfterFees != nil && w.Total != nil { // Whop keeps its fee at payment: the balance gets amount_after_fees
		if fee := o.Total.Minor - w.AmountAfterFees.minor(cur); fee > 0 && fee <= o.Total.Minor {
			o.ChannelFee = z(fee)
		}
	}
	if w.Total != nil {
		// whatever the line items do not explain (a promo code on the whole payment) is the order discount
		sum := int64(0)
		for _, l := range o.Lines {
			sum += l.UnitPrice.Minor*l.Quantity - l.Discount.Minor
		}
		tax := o.Tax.Minor
		if strings.EqualFold(w.TaxBehavior, "inclusive") {
			tax = 0
		}
		if d := sum + tax - o.Total.Minor; d > 0 {
			o.Discount = z(d)
		}
	}
	if w.User != nil || w.CustomerEmail != "" {
		o.Customer = Customer{Email: lvClean(w.CustomerEmail, 200), Phone: lvClean(w.CustomerPhone, 40)}
		if w.User != nil {
			o.Customer.ExternalID = w.User.ID
			o.Customer.Name = lvClean(cmp.Or(w.User.Name, w.User.Username), 200)
		}
	} else {
		o.Customer = Customer{Masked: true}
	}
	if physical {
		a := w.ShippingAddress
		o.ShippingAddress = Address{Name: lvClean(a.Name, 200), Line1: lvClean(a.Line1, 300), Line2: lvClean(a.Line2, 300), City: lvClean(a.City, 120),
			Region: lvClean(a.State, 120), PostCode: lvClean(a.PostalCode, 20), Country: strings.ToUpper(a.Country), IsComplete: a.City != ""}
	}
	if st == OrderRefunded {
		o.CancelReason = "refunded on Whop"
	}
	return o
}

// whopOrderCursor: phase c reads new paid payments by created_after; phase r reads payments refunded after the
// refund watermark; After is the page cursor inside the current phase.
type whopOrderCursor struct {
	Phase    string `json:"p"`
	Created  string `json:"c"`
	Refunded string `json:"r"`
	After    string `json:"a,omitempty"`
	Max      string `json:"m,omitempty"`
}

// ListOrders pages paid payments (oldest first), then payments refunded since the last pass. The first sync looks
// back 30 days; every poll re-reads the last hour (idempotent imports).
func (p *whopProvider) ListOrders(ctx context.Context, q OrderQuery) (Page[ExternalOrder], error) {
	var c whopOrderCursor
	if err := lvDecodeCursor(q.Cursor, &c); err != nil {
		return Page[ExternalOrder]{}, err
	}
	now := p.c.http.now()
	if lvTime(c.Created).IsZero() {
		start := now.Add(-whopInitialWindow).Format(time.RFC3339)
		c = whopOrderCursor{Phase: "c", Created: start, Refunded: start}
	}
	if c.Phase != "r" {
		c.Phase = "c"
	}
	params := url.Values{"account_id": {p.account}, "first": {strconv.Itoa(lvLimit(q.Limit, 50, 100))}, "order": {"created_at"}, "direction": {"asc"}}
	if c.Phase == "c" {
		params.Set("created_after", c.Created)
		params.Add("statuses", "paid")
	} else {
		params.Set("refunded_after", c.Refunded)
	}
	if c.After != "" {
		params.Set("after", c.After)
	}
	var resp struct {
		Data     []whopPayment `json:"data"`
		PageInfo whopPageInfo  `json:"page_info"`
	}
	if err := p.c.call(ctx, http.MethodGet, "/payments", params, nil, "", &resp); err != nil {
		return Page[ExternalOrder]{}, err
	}
	out := Page[ExternalOrder]{Items: make([]ExternalOrder, 0, len(resp.Data))}
	maxSeen := lvTime(c.Max)
	for _, w := range resp.Data {
		out.Items = append(out.Items, p.mapPayment(w))
		t := lvTime(w.CreatedAt)
		if c.Phase == "r" {
			t = lvTime(w.RefundedAt)
		}
		if t.After(maxSeen) {
			maxSeen = t
		}
	}
	next := c
	next.Max = ""
	if !maxSeen.IsZero() {
		next.Max = maxSeen.Format(time.RFC3339)
	}
	switch {
	case resp.PageInfo.HasNextPage && resp.PageInfo.EndCursor != "":
		next.After, out.HasMore = resp.PageInfo.EndCursor, true
	case c.Phase == "c":
		// new payments read: move the watermark (keeping the lag) and read refunds now
		next.Created = whopWatermark(lvTime(c.Created), maxSeen, now)
		next.Phase, next.After, next.Max, out.HasMore = "r", "", "", true
	default:
		next.Refunded = whopWatermark(lvTime(c.Refunded), maxSeen, now)
		next.Phase, next.After, next.Max = "c", "", ""
	}
	out.Next = lvEncodeCursor(next)
	return out, nil
}

// whopWatermark advances a window start to the newest item seen, but never past now − lag.
func whopWatermark(start, seen, now time.Time) string {
	if seen.After(start) {
		start = seen
	}
	if limit := now.Add(-whopOrderLag); start.After(limit) {
		start = limit
	}
	return start.UTC().Format(time.RFC3339)
}

// GetOrder reads a payment (pay_), a membership's latest payment (mem_) or a refund's payment (rf_): webhooks name
// any of them.
func (p *whopProvider) GetOrder(ctx context.Context, id string) (ExternalOrder, error) {
	id = strings.TrimSpace(id)
	switch {
	case id == "":
		return ExternalOrder{}, ErrNotFound
	case strings.HasPrefix(id, "mem_"):
		var resp struct {
			Data []whopPayment `json:"data"`
		}
		if err := p.c.call(ctx, http.MethodGet, "/payments", url.Values{"account_id": {p.account}, "membership_id": {id}, "first": {"1"},
			"order": {"created_at"}, "direction": {"desc"}}, nil, "", &resp); err != nil {
			return ExternalOrder{}, err
		}
		if len(resp.Data) == 0 {
			return ExternalOrder{}, ErrNotFound // a free membership: nothing was sold
		}
		return p.mapPayment(resp.Data[0]), nil
	case strings.HasPrefix(id, "rf_"):
		var rf struct {
			PaymentID string `json:"payment_id"`
		}
		if err := p.c.call(ctx, http.MethodGet, "/refunds/"+url.PathEscape(id), nil, nil, "", &rf); err != nil {
			return ExternalOrder{}, err
		}
		if rf.PaymentID == "" {
			return ExternalOrder{}, ErrNotFound
		}
		id = rf.PaymentID
	}
	var w whopPayment
	if err := p.c.call(ctx, http.MethodGet, "/payments/"+url.PathEscape(id), nil, nil, "", &w); err != nil {
		return ExternalOrder{}, err
	}
	if w.AccountID != "" && w.AccountID != p.account {
		return ExternalOrder{}, ErrNotFound // another business's payment
	}
	return p.mapPayment(w), nil
}

// --- payouts ---------------------------------------------------------------------------------------------------------

type whopPayout struct {
	ID         string `json:"id"`
	Amount     string `json:"amount"`
	FeeAmount  string `json:"fee_amount"`
	MarkupFee  string `json:"markup_fee"`
	NetAmount  string `json:"net_amount"`
	FeePaidBy  string `json:"fee_paid_by"`
	Currency   string `json:"currency"`
	Status     string `json:"status"`
	CreatedAt  string `json:"created_at"`
	ArrivalEst string `json:"estimated_arrival"`
}

// whopPayoutFinal reports whether a withdrawal's amounts and outcome are final (completed = money reached the bank).
func whopPayoutFinal(status string) (final, paid bool) {
	switch strings.ToLower(status) {
	case "completed":
		return true, true
	case "reversed", "canceled", "failed", "denied":
		return true, false
	}
	return false, false // requested, in_review, processing
}

func (w whopPayout) payout() (Payout, error) {
	cur := strings.ToUpper(w.Currency)
	gross, err := lvMinor(w.Amount, cur)
	if err != nil {
		return Payout{}, err
	}
	var fees int64
	if !strings.EqualFold(w.FeePaidBy, "platform") {
		f1, _ := lvMinor(w.FeeAmount, cur)
		f2, _ := lvMinor(w.MarkupFee, cur)
		fees = max(f1+f2, 0)
	}
	net := gross - fees
	if w.NetAmount != "" {
		if v, err := lvMinor(w.NetAmount, cur); err == nil {
			net = v
		}
	}
	m := func(v int64) money.Amount { return money.New(v, cur) }
	po := Payout{ExternalID: w.ID, Status: PayoutPaidOut, Currency: cur, Gross: m(gross), Fees: m(fees), Shipping: m(0), Refunds: m(0),
		Adjustments: m(net - (gross - fees)), Net: m(net), PaidAt: lvTimePtr(cmp.Or(w.ArrivalEst, w.CreatedAt))}
	po.Lines = []PayoutLine{{Type: PayoutSale, Amount: m(gross), Description: "Whop balance withdrawn"}}
	if fees > 0 {
		po.Lines = append(po.Lines, PayoutLine{Type: PayoutFee, Amount: m(-fees), Description: "Whop payout fee"})
	}
	if po.Adjustments.Minor != 0 {
		po.Lines = append(po.Lines, PayoutLine{Type: PayoutAdjustment, Amount: po.Adjustments, Description: "payout adjustment"})
	}
	return po, nil
}

// whopPayoutCursor: created_after window start, page cursor, the oldest non-final withdrawal seen in this scan, and
// the floor (the first scan's window start: a recheck never reads further back).
type whopPayoutCursor struct {
	After   string `json:"a"`
	Page    string `json:"p,omitempty"`
	Pending string `json:"o,omitempty"`
	Max     string `json:"m,omitempty"`
	Floor   string `json:"f,omitempty"`
}

// whopPayoutRecheck is how far back every scan re-reads withdrawals: a completed withdrawal Whop reverses later
// (status reversed) is returned again with its new status so connect reverses the posting (2026-12-05 review: the
// window moved past it and the reversal never reached books).
const whopPayoutRecheck = 14 * 24 * time.Hour

// ListPayouts returns completed withdrawals and final withdrawals that did not pay out (reversed, canceled, failed,
// denied → PayoutFailed: connect books nothing for them and reverses a posting whose withdrawal was reversed later).
// Pending withdrawals are held back until final. Every scan re-reads the last whopPayoutRecheck days.
func (p *whopProvider) ListPayouts(ctx context.Context, q PayoutQuery) (Page[Payout], error) {
	var c whopPayoutCursor
	if err := lvDecodeCursor(q.Cursor, &c); err != nil {
		return Page[Payout]{}, err
	}
	now := p.c.http.now()
	if lvTime(c.After).IsZero() {
		start := now.Add(-amzPayoutWindow).Format(time.RFC3339)
		c = whopPayoutCursor{After: start, Floor: start}
	}
	after := c.After
	if c.Page == "" { // a new scan: re-read the recheck window (never before the first scan's window)
		re := now.Add(-whopPayoutRecheck)
		if f := lvTime(c.Floor); !f.IsZero() && re.Before(f) {
			re = f
		}
		if a := lvTime(after); !lvTime(c.Floor).IsZero() && re.Before(a) {
			after = re.UTC().Format(time.RFC3339)
		}
	}
	params := url.Values{"account_id": {p.account}, "created_after": {after}, "first": {strconv.Itoa(lvLimit(q.Limit, 50, 100))}}
	if c.Page != "" {
		params.Set("after", c.Page)
	}
	var resp struct {
		Data     []whopPayout `json:"data"`
		PageInfo whopPageInfo `json:"page_info"`
	}
	if err := p.c.call(ctx, http.MethodGet, "/payouts", params, nil, "", &resp); err != nil {
		return Page[Payout]{}, err
	}
	pending, maxSeen := lvTime(c.Pending), lvTime(c.Max)
	out := Page[Payout]{}
	for _, w := range resp.Data {
		at := lvTime(w.CreatedAt)
		if at.After(maxSeen) {
			maxSeen = at
		}
		final, paid := whopPayoutFinal(w.Status)
		if !final {
			if !at.IsZero() && (pending.IsZero() || at.Before(pending)) {
				pending = at
			}
			continue
		}
		po, err := w.payout()
		if err != nil {
			continue
		}
		if !paid {
			po.Status = PayoutFailed // never reached the bank (or came back): connect posts nothing / reverses
		}
		out.Items = append(out.Items, po)
	}
	next := whopPayoutCursor{After: c.After, Floor: c.Floor}
	if !pending.IsZero() {
		next.Pending = pending.Format(time.RFC3339)
	}
	if !maxSeen.IsZero() {
		next.Max = maxSeen.Format(time.RFC3339)
	}
	if resp.PageInfo.HasNextPage && resp.PageInfo.EndCursor != "" {
		next.Page, out.HasMore = resp.PageInfo.EndCursor, true
	} else {
		start := lvTime(c.After)
		switch {
		case !pending.IsZero():
			start = pending.Add(-time.Second) // created_after: keep the oldest pending withdrawal inside the window
		case maxSeen.After(start):
			start = maxSeen
		}
		next = whopPayoutCursor{After: start.Format(time.RFC3339), Floor: c.Floor}
	}
	out.Next = lvEncodeCursor(next)
	return out, nil
}

// --- webhooks (Standard Webhooks) ---------------------------------------------------------------------------------------

type whopWebhooks struct{}

// whopKey derives the HMAC key: the ws_ secret's own bytes (Whop's helper), or the base64 key of a Standard
// Webhooks whsec_ secret.
func whopKey(secret string) []byte {
	if rest, ok := strings.CutPrefix(secret, "whsec_"); ok {
		if k, err := base64.StdEncoding.DecodeString(rest); err == nil {
			return k
		}
	}
	return []byte(secret)
}

// whopTopics maps Whop event types to normalised topics (unknown types stay "whop.<type>": stored, not acted on).
var whopTopics = map[string]string{
	"payment.succeeded": TopicOrderCreated, "payment.created": TopicOrderUpdated, "payment.pending": TopicOrderUpdated,
	"payment.failed": TopicOrderUpdated, "payment.canceled": TopicOrderUpdated, "payment.authorized": TopicOrderUpdated,
	"refund.created": TopicOrderUpdated, "refund.updated": TopicOrderUpdated, "dispute.created": TopicOrderUpdated,
	"dispute.updated": TopicOrderUpdated, "membership.activated": TopicOrderCreated, "membership.updated": TopicOrderUpdated,
	"payout.created": TopicPayoutCreated, "payout.updated": TopicPayoutCreated, "payout.reversed": TopicPayoutCreated,
	"product.created": TopicListingUpdated, "product.updated": TopicListingUpdated, "product.published": TopicListingUpdated,
	"product.unpublished": TopicListingUpdated, "product.deleted": TopicListingDeleted, "app_installation.deleted": TopicAppUninstalled,
}

// VerifyWebhook checks webhook-signature over "{webhook-id}.{webhook-timestamp}.{raw body}" in constant time and
// the timestamp window, then reads the envelope ({id, type, timestamp, account_id | company_id, data}).
func (whopWebhooks) VerifyWebhook(req WebhookRequest) (WebhookEvent, error) {
	id := strings.TrimSpace(req.Header.Get("webhook-id"))
	tsRaw := strings.TrimSpace(req.Header.Get("webhook-timestamp"))
	sigs := strings.Fields(req.Header.Get("webhook-signature"))
	ts, err := strconv.ParseInt(tsRaw, 10, 64)
	if id == "" || err != nil || ts <= 0 || len(sigs) == 0 {
		return WebhookEvent{}, ErrInvalidSignature
	}
	matched := false
	for _, s := range req.Secrets {
		if s == "" {
			continue
		}
		m := hmac.New(sha256.New, whopKey(s))
		m.Write([]byte(id + "." + tsRaw + "."))
		m.Write(req.Body)
		want := m.Sum(nil)
		for _, sig := range sigs {
			v, b64, ok := strings.Cut(sig, ",")
			if !ok || v != "v1" {
				continue
			}
			got, err := base64.StdEncoding.DecodeString(b64)
			if err == nil && hmac.Equal(got, want) {
				matched = true
			}
		}
	}
	if !matched {
		return WebhookEvent{}, ErrInvalidSignature
	}
	at := time.Unix(ts, 0).UTC()
	now := req.Now
	if now.IsZero() {
		now = time.Now()
	}
	if !WithinWindow(at, now, req.Tolerance) {
		return WebhookEvent{}, ErrSignatureExpired
	}
	var env struct {
		ID        string `json:"id"`
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		AccountID string `json:"account_id"`
		CompanyID string `json:"company_id"`
		Data      struct {
			ID           string `json:"id"`
			PaymentID    string `json:"payment_id"`
			AccountID    string `json:"account_id"`
			CompanyID    string `json:"company_id"`
			MembershipID string `json:"membership_id"`
			Payment      *struct {
				ID string `json:"id"`
			} `json:"payment"`
		} `json:"data"`
	}
	if err := json.Unmarshal(req.Body, &env); err != nil {
		return WebhookEvent{}, apperr.BadRequest("invalid_webhook", "unreadable Whop webhook body")
	}
	ev := WebhookEvent{ID: id, Platform: PlatformWhop, Topic: whopTopics[env.Type], ObjectID: env.Data.ID, OccurredAt: at, Verified: true,
		AccountID: cmp.Or(env.AccountID, cmp.Or(env.CompanyID, cmp.Or(env.Data.AccountID, env.Data.CompanyID)))}
	if ev.Topic == "" {
		ev.Topic = "whop." + lvClean(env.Type, 60)
	}
	if t := lvTime(env.Timestamp); !t.IsZero() {
		ev.OccurredAt = t
	}
	switch {
	case strings.HasPrefix(env.Type, "refund."), strings.HasPrefix(env.Type, "dispute."):
		switch {
		case env.Data.PaymentID != "":
			ev.ObjectID = env.Data.PaymentID
		case env.Data.Payment != nil && env.Data.Payment.ID != "":
			ev.ObjectID = env.Data.Payment.ID
		}
	}
	return ev, nil
}
