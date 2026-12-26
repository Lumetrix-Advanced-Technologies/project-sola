package closer

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// =================================================================================================
// ordering
// =================================================================================================

// addToCart adds (or updates) a cart line for a resolved product.
func (t *turn) addToCart(ctx context.Context, r resolved) {
	c := &t.conv.Context
	for i := range c.Cart {
		if c.Cart[i].ProductID == r.product.ID {
			return
		}
	}
	if len(c.Cart) >= maxCartLines {
		return
	}
	v, err := t.view(ctx, r, "", "")
	if err != nil {
		return
	}
	l := CartLine{ProductID: r.product.ID, SKU: r.product.SKU, Code: productCode(r.product), Name: r.product.Name, Qty: 1,
		Sizes: v.sizes, Colors: v.colors, UnitPriceMinor: v.quote.Price.Minor, Currency: v.quote.Price.Currency, Rule: v.quote.Rule}
	if len(v.variants) > 0 {
		sizes, colors := variantOptions(v.variants)
		l.Sizes, l.Colors = sizes, colors
		if len(colors) == 1 {
			l.Color = colors[0]
		}
		if len(sizes) == 1 {
			l.Size = sizes[0]
		}
	}
	if r.variant != nil {
		vid := r.variant.ID
		l.VariantID = &vid
		l.Size, l.Color = r.variant.Attributes["size"], r.variant.Attributes["color"]
		l.SKU = r.variant.SKU
	}
	c.Cart = append(c.Cart, l)
	id := r.product.ID
	c.FocusProductID = &id
}

// resolveVariants pins each line to a sellable variant once its options are known.
// It returns the name of a line whose chosen option does not exist (asked again).
func (t *turn) resolveVariants(ctx context.Context) string {
	cat, err := t.s.catalog()
	if err != nil {
		return ""
	}
	bad := ""
	for i := range t.conv.Context.Cart {
		l := &t.conv.Context.Cart[i]
		if len(l.Sizes) == 0 && len(l.Colors) == 0 {
			continue
		}
		if l.NeedsSize() || l.NeedsColor() {
			continue
		}
		vs, err := cat.ListVariants(ctx, t.tid, l.ProductID)
		if err != nil {
			continue
		}
		m := matchVariant(vs, l.Size, ifs(len(l.Colors) > 0, l.Color, ""))
		if len(m) == 1 {
			vid := m[0].ID
			l.VariantID, l.SKU = &vid, m[0].SKU
			if q, err := cat.QuotePrice(ctx, t.tid, vid, t.now); err == nil {
				l.UnitPriceMinor, l.Currency, l.Rule = q.Price.Minor, q.Price.Currency, q.Rule
			}
			continue
		}
		bad = l.Name
		if len(m) == 0 { // e.g. XL does not exist in maroon: ask again
			if !containsFold(l.Sizes, l.Size) {
				l.Size = ""
			} else {
				l.Color = ""
			}
			l.VariantID = nil
		}
	}
	return bad
}

func containsFold(list []string, v string) bool {
	for _, x := range list {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}

func (t *turn) needContact() bool { return t.cfg.InChatOrder || t.cfg.CollectDetailsBeforeLink }

// prefillContact copies the customer's known name / phone / address from crm (returning customers do not retype).
func (t *turn) prefillContact(ctx context.Context) {
	c := &t.conv.Context
	if c.Name == "" && t.conv.CustomerName != "" && !t.conv.Sandbox {
		c.Name = t.conv.CustomerName
	}
	if t.conv.ContactID == nil || (c.Phone != "" && c.Address != nil && c.Name != "") {
		return
	}
	cp, ok := t.s.contacts()
	if !ok {
		return
	}
	ct, err := cp.GetContact(ctx, t.tid, *t.conv.ContactID)
	if err != nil {
		return
	}
	if c.Name == "" && ct.Name != "" && ct.Name != "Erased contact" {
		c.Name = ct.Name
	}
	if c.Phone == "" && ct.Phone != "" {
		c.Phone = ct.Phone
	}
	if c.Address == nil && ct.DefaultAddress != nil && !ct.DefaultAddress.IsZero() {
		a := *ct.DefaultAddress
		c.Address = &a
	}
}

func (t *turn) itemsFacts() []any {
	var items []any
	for _, l := range t.conv.Context.Cart {
		it := map[string]any{"name": l.Name, "quantity": l.Qty}
		if l.Size != "" {
			it["size"] = l.Size
		}
		if l.Color != "" {
			it["color"] = l.Color
		}
		items = append(items, it)
	}
	return items
}

func (t *turn) contactFacts() {
	c := t.conv.Context
	if c.Name != "" {
		t.facts["customer_name"] = c.Name
	}
	if c.Phone != "" {
		t.facts["phone"] = contracts.LocalPhone(c.Phone)
	}
	if c.Address != nil && c.Address.Line1 != "" {
		t.facts["address"] = c.Address.String()
	}
}

func (t *turn) orderFlow(ctx context.Context, intent string) {
	c := &t.conv.Context
	if len(t.u.Entities.ProductCodes) > 0 || len(c.Cart) == 0 {
		rs, err := t.resolveProducts(ctx, len(c.Cart) == 0)
		if err != nil {
			t.s.d.Log.Warn("closer: product lookup failed", "err", err)
		}
		for _, r := range rs {
			t.addToCart(ctx, r)
		}
		if len(rs) > 0 {
			t.capture(ctx) // apply size / colour / quantity from the same message to the new line
		}
	}
	if len(c.Cart) == 0 {
		t.intent = brain.IntentProductInquiry // asks for a code or screenshot
		return
	}
	badOption := t.resolveVariants(ctx)
	if t.needContact() {
		t.prefillContact(ctx)
	}
	missing := MissingFields(*c, t.cfg.AskQuantity, t.needContact())
	t.contactFacts()
	t.facts["order"] = map[string]any{"items": t.itemsFacts()}
	if len(missing) > 0 {
		c.Awaiting = missing[0]
		t.stageTo = StageCollecting
		t.intent = brain.IntentOrderIntent
		// Acknowledge a phone / address only when this message really supplied one: a number that is not a
		// valid BD mobile (e.g. 10 digits) used to be answered "thanks, we've noted your number — now your
		// address" while the agent kept waiting for the phone (E2E suite). Otherwise ask for what is missing.
		if (intent == brain.IntentProvidePhone && t.gotPhone) || (intent == brain.IntentProvideAddress && t.gotAddress) {
			t.intent = intent
		}
		t.facts["missing"] = toAny(missing)
		if missing[0] == "size" || missing[0] == "color" || badOption != "" {
			l := c.Cart[t.focusLine()]
			if len(l.Sizes) > 0 {
				t.facts["sizes"] = toAny(l.Sizes)
			}
			if len(l.Colors) > 0 {
				t.facts["colors"] = toAny(l.Colors)
			}
			t.facts["product_name"], t.facts["product_code"] = l.Name, l.Code
		}
		return
	}
	t.facts["missing"] = []any{}
	t.upsertContact(ctx)
	if t.cfg.InChatOrder {
		t.summarize(ctx)
		return
	}
	t.sendLink(ctx)
}

// upsertContact saves the collected phone / name / address in crm (prefills checkout, links the identity).
// Sandbox ("Try the agent") conversations never do: a test phone would create or update the real customer
// who owns that number (crm upserts by phone); the details stay in the conversation context.
func (t *turn) upsertContact(ctx context.Context) {
	c := t.conv.Context
	cp, ok := t.s.contacts()
	if !ok || c.Phone == "" || t.conv.Sandbox {
		return
	}
	ct, err := cp.UpsertByPhone(ctx, t.tid, contracts.UpsertContactInput{Phone: c.Phone, Name: c.Name, Address: c.Address,
		Source: contracts.Channel(t.conv.Channel)})
	if err != nil {
		t.s.d.Log.Info("closer: contact upsert by phone failed", "err", err)
		return
	}
	if t.conv.ContactID == nil {
		id := ct.ID
		t.conv.ContactID = &id
	}
}

func (t *turn) orderInput(idem string) contracts.CreateOrderInput {
	c := t.conv.Context
	in := contracts.CreateOrderInput{IdempotencyKey: idem, Channel: contracts.Channel(t.conv.Channel), ContactID: t.conv.ContactID,
		Customer: contracts.Customer{Name: c.Name, Phone: c.Phone}, PaymentMethod: "cod", Submit: true,
		Source: contracts.OrderSource{ConversationID: t.conv.ID.String(), AdID: refString(t.conv.AdReferral, "ad_id"),
			PostID: refString(t.conv.AdReferral, "post_id")}}
	if c.Address != nil {
		in.ShippingAddress = *c.Address
	}
	for _, l := range c.Cart {
		in.Lines = append(in.Lines, contracts.OrderLineInput{ProductID: l.SellableID(), Qty: qty.Int(int64(max(l.Qty, 1)))})
	}
	return in
}

func (t *turn) orderOptions() contracts.CreateOrderOptions {
	return contracts.CreateOrderOptions{CampaignID: refString(t.conv.AdReferral, "campaign_id")}
}

// summarize prices the cart exactly as the order would be (Orders.QuoteOrder) and asks for confirmation.
func (t *turn) summarize(ctx context.Context) {
	c := &t.conv.Context
	t.intent = brain.IntentOrderIntent
	order := map[string]any{"items": t.itemsFacts(), "payment_method": "cod"}
	if o, err := t.s.orders(); err == nil {
		snap, err := o.QuoteOrder(ctx, t.tid, t.orderInput(""), t.orderOptions())
		switch {
		case err == nil:
			order["total_minor"] = snap.Totals.Total.Minor
			order["delivery_charge_minor"] = snap.Totals.Delivery.Minor
			order["currency"] = snap.Currency
		case apperr.HasCode(err, "product_unavailable") || apperr.HasCode(err, "insufficient_stock"):
			t.intent, t.closerText = "", outOfStockNow(t.lang, c.Cart[len(c.Cart)-1].Name)
			t.stageTo = StageQuoting
			return
		default:
			t.s.d.Log.Info("closer: quote order failed", "err", err)
		}
	}
	t.facts["order"] = order
	c.Awaiting = "confirmation"
	t.stageTo = StageAwaitingConfirmation
	t.quick = []contracts.QuickReply{{Title: phrase(t.lang, "কনফার্ম ✓", "Confirm ✓", "Confirm ✓"), Payload: PayloadConfirmOrder},
		{Title: phrase(t.lang, "পরিবর্তন", "Change", "Change"), Payload: PayloadChangeOrder}}
}

func cartKey(cart []CartLine) string {
	var b strings.Builder
	for _, l := range cart {
		fmt.Fprintf(&b, "%s:%d;", l.SellableID(), l.Qty)
	}
	return b.String()
}

// sendLink issues (or reuses) a prefilled checkout link for the cart.
func (t *turn) sendLink(ctx context.Context) {
	c := &t.conv.Context
	t.intent = brain.IntentOrderIntent
	key := cartKey(c.Cart)
	if c.CheckoutURL == "" || c.CheckoutSentAt == nil || c.CheckoutCartKey != key {
		l, err := t.s.links()
		if err != nil {
			t.s.d.Log.Warn("closer: links unavailable", "err", err)
			t.facts["missing"] = []any{}
			return
		}
		var cart []contracts.CartLine
		for _, line := range c.Cart {
			variant := strings.Trim(strings.Join([]string{line.Size, line.Color}, " / "), " /")
			cart = append(cart, contracts.CartLine{ProductID: line.SellableID(), Qty: qty.Int(int64(max(line.Qty, 1))), Variant: variant})
		}
		in := contracts.LinkInput{Purpose: contracts.LinkCheckout, ContactID: t.conv.ContactID, Channel: contracts.Channel(t.conv.Channel),
			ConversationID: t.conv.ID.String(), Cart: cart, Sandbox: t.conv.Sandbox}
		if t.cfg.CheckoutLinkTTLHours > 0 {
			in.TTL = time.Duration(t.cfg.CheckoutLinkTTLHours) * time.Hour
		}
		url, _, err := l.IssueOrderLink(ctx, t.tid, in)
		if err != nil {
			t.s.d.Log.Warn("closer: issue checkout link failed", "err", err)
			t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffPolicy, Detail: "checkout_link_failed"})
			t.intent, t.closerText = "", orderFailedRetry(t.lang)
			return
		}
		now := t.now
		c.CheckoutURL, c.CheckoutSentAt, c.CheckoutCartKey = url, &now, key
		inc(t.s.m.orders, "checkout_link")
		t.linkIssued = key
	}
	t.checkout = c.CheckoutURL
	t.facts["checkout_url"] = c.CheckoutURL
	t.facts["order"] = t.linkOrderFacts(ctx)
	c.Awaiting = ""
	t.stageTo = StageCheckoutSent
}

// linkOrderFacts are the cart facts of a checkout-link turn, priced exactly as the order would be
// (Orders.QuoteOrder) so the reply states the total next to the link; without a quote, the items only.
func (t *turn) linkOrderFacts(ctx context.Context) map[string]any {
	order := map[string]any{"items": t.itemsFacts()}
	if o, err := t.s.orders(); err == nil && len(t.conv.Context.Cart) > 0 {
		if snap, err := o.QuoteOrder(ctx, t.tid, t.orderInput(""), t.orderOptions()); err == nil {
			order["total_minor"] = snap.Totals.Total.Minor
			order["delivery_charge_minor"] = snap.Totals.Delivery.Minor
			order["currency"] = snap.Currency
		} else {
			t.s.d.Log.Info("closer: quote for the link turn failed", "err", err)
		}
	}
	return order
}

// confirm handles a "yes": place the in-chat order, confirm a cancellation, or resend the link.
func (t *turn) confirm(ctx context.Context) {
	c := &t.conv.Context
	switch {
	case c.Awaiting == "cancel_confirmation" && c.PendingCancelOrder != nil:
		t.doCancel(ctx, *c.PendingCancelOrder)
	case c.Awaiting == "confirmation" && t.cfg.InChatOrder && len(c.Cart) > 0:
		t.placeOrder(ctx)
	case t.conv.Stage == StageCheckoutSent && c.CheckoutURL != "":
		t.intent = brain.IntentOrderIntent
		t.facts["checkout_url"], t.facts["missing"] = c.CheckoutURL, []any{}
		t.facts["order"] = t.linkOrderFacts(ctx)
		t.checkout = c.CheckoutURL
	case t.conv.Stage == StageOrdered && c.OrderID != nil:
		t.orderFacts(ctx, *c.OrderID)
		t.intent = brain.IntentConfirmOrder
	case len(c.Cart) > 0:
		t.orderFlow(ctx, brain.IntentOrderIntent)
	default:
		t.intent = brain.IntentSmalltalk
	}
}

func (t *turn) placeOrder(ctx context.Context) {
	c := &t.conv.Context
	o, err := t.s.orders()
	if err != nil {
		t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffPolicy, Detail: "orders_unavailable"})
		t.intent, t.closerText = "", orderFailedRetry(t.lang)
		return
	}
	snap, err := o.CreateOrderWith(ctx, t.tid, t.orderInput("closer:"+t.in.ID.String()), t.orderOptions())
	switch {
	case err == nil:
	case apperr.HasCode(err, "price_changed"):
		t.summarize(ctx) // re-quote; asks to confirm the new total
		if t.intent != "" {
			t.closerText = priceChanged(t.lang)
		}
		return
	case apperr.HasCode(err, "insufficient_stock") || apperr.HasCode(err, "product_unavailable"):
		t.intent, t.closerText = "", outOfStockNow(t.lang, c.Cart[len(c.Cart)-1].Name)
		c.Awaiting = ""
		t.stageTo = StageQuoting
		return
	default:
		t.s.d.Log.Warn("closer: create order failed", "conversation_id", t.conv.ID, "err", err)
		t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffPolicy, Detail: "order_failed"})
		t.intent, t.closerText = "", orderFailedRetry(t.lang)
		return
	}
	inc(t.s.m.orders, "in_chat")
	id := snap.ID
	t.orderID = &id
	c.OrderID, c.OrderNumber, c.Cart, c.Awaiting, c.CheckoutURL, c.CheckoutSentAt = &id, snap.Number, nil, "", "", nil
	t.stageTo = StageOrdered
	t.intent = brain.IntentConfirmOrder
	t.facts["order"] = snapshotFacts(snap)
	t.facts["order_number"], t.facts["status"] = snap.Number, string(snap.Status)
}

func snapshotFacts(o contracts.OrderSnapshot) map[string]any {
	f := map[string]any{"number": o.Number, "status": string(o.Status), "total_minor": o.Totals.Total.Minor, "currency": o.Currency,
		"payment_method": o.PaymentMethod}
	if !o.Totals.Delivery.IsZero() {
		f["delivery_charge_minor"] = o.Totals.Delivery.Minor
	}
	if o.TrackingID != "" {
		f["tracking_id"], f["courier"] = o.TrackingID, o.Courier
	}
	var items []any
	for _, l := range o.Lines {
		n := l.Qty.Whole()
		items = append(items, map[string]any{"name": l.Name, "quantity": n})
	}
	if len(items) > 0 {
		f["items"] = items
	}
	return f
}

func (t *turn) orderFacts(ctx context.Context, id uuid.UUID) (contracts.OrderSnapshot, bool) {
	o, err := t.s.orders()
	if err != nil {
		return contracts.OrderSnapshot{}, false
	}
	snap, err := o.GetOrder(ctx, t.tid, id)
	if err != nil {
		return snap, false
	}
	t.facts["order"] = snapshotFacts(snap)
	if t.cfg.DeliveryETA != "" {
		t.facts["order"].(map[string]any)["delivery_eta"] = t.cfg.DeliveryETA
	}
	return snap, true
}

var orderNumberRe = regexp.MustCompile(`(?i)\b[a-z]{2,4}-(?:[a-z]-)?\d{2,4}-?\d{2,8}\b`)

// findOrder resolves the order the customer means: a number they typed (only
// their own orders), the conversation's order, else their latest order.
func (t *turn) findOrder(ctx context.Context, preDispatchOnly bool) (contracts.OrderSnapshot, bool) {
	o, err := t.s.orders()
	if err != nil {
		return contracts.OrderSnapshot{}, false
	}
	own := func(s contracts.OrderSnapshot) bool {
		return t.conv.ContactID != nil && s.ContactID != nil && *s.ContactID == *t.conv.ContactID ||
			s.Source.ConversationID == t.conv.ID.String()
	}
	if n := orderNumberRe.FindString(t.text); n != "" {
		if s, err := o.GetOrderByNumber(ctx, t.tid, n); err == nil && own(s) {
			return s, true
		}
	}
	if id := t.conv.Context.OrderID; id != nil {
		if s, err := o.GetOrder(ctx, t.tid, *id); err == nil && (!preDispatchOnly || s.Status.PreDispatch()) {
			return s, true
		}
	}
	if t.conv.ContactID == nil {
		return contracts.OrderSnapshot{}, false
	}
	list, err := o.ListOrdersByContact(ctx, t.tid, *t.conv.ContactID, 5)
	if err != nil || len(list) == 0 {
		return contracts.OrderSnapshot{}, false
	}
	for _, s := range list {
		if s.Status.PreDispatch() || (!preDispatchOnly && s.Status == contracts.StatusDispatched) {
			return s, true
		}
	}
	if preDispatchOnly {
		return list[0], true // report its (post-dispatch) status
	}
	return list[0], true
}

func (t *turn) status(ctx context.Context) {
	t.intent = brain.IntentOrderStatus
	s, ok := t.findOrder(ctx, false)
	if !ok {
		return // brain asks for the order number
	}
	t.facts["order"] = snapshotFacts(s)
	if t.cfg.DeliveryETA != "" && s.Status != contracts.StatusDelivered {
		t.facts["order"].(map[string]any)["delivery_eta"] = t.cfg.DeliveryETA
	}
	if t.conv.Stage == StageOrdered {
		t.stageTo = StageSupport
	}
}

func (t *turn) cancel(ctx context.Context) {
	c := &t.conv.Context
	switch c.Awaiting {
	case "confirmation": // "no" to "shall I confirm the order?"
		c.Awaiting = ""
		t.stageTo = StageQuoting
		t.closerText = orderNotPlaced(t.lang)
		return
	case "cancel_confirmation":
		if c.PendingCancelOrder != nil {
			t.doCancel(ctx, *c.PendingCancelOrder)
			return
		}
	}
	s, ok := t.findOrder(ctx, true)
	if !ok {
		if len(c.Cart) > 0 { // nothing ordered yet: drop the cart
			c.Cart, c.Awaiting, c.CheckoutURL, c.CheckoutSentAt = nil, "", "", nil
			t.stageTo = StageBrowsing
			t.closerText = orderNotPlaced(t.lang)
			return
		}
		t.intent = brain.IntentOrderStatus // asks for the order number
		return
	}
	switch {
	case s.Status == contracts.StatusCancelled:
		t.intent = brain.IntentCancelOrder
		t.facts["order"] = snapshotFacts(s)
	case s.Status.PreDispatch():
		id := s.ID
		c.PendingCancelOrder, c.Awaiting = &id, "cancel_confirmation"
		t.closerText = cancelConfirmQuestion(t.lang, s.Number)
		t.quick = []contracts.QuickReply{{Title: phrase(t.lang, "হ্যাঁ, বাতিল", "Ha, cancel", "Yes, cancel"), Payload: PayloadConfirmCancel},
			{Title: phrase(t.lang, "না, রাখুন", "Na, thak", "No, keep it"), Payload: PayloadKeepOrder}}
	default: // already dispatched / delivered: a human handles returns
		t.facts["order"] = snapshotFacts(s)
		t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffPolicy, Detail: "cancel_after_dispatch"})
		t.intent = brain.IntentCancelOrder
	}
}

func (t *turn) doCancel(ctx context.Context, id uuid.UUID) {
	c := &t.conv.Context
	c.PendingCancelOrder, c.Awaiting = nil, ""
	o, err := t.s.orders()
	if err != nil {
		t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffPolicy, Detail: "orders_unavailable"})
		return
	}
	snap, err := o.Transition(ctx, t.tid, id, contracts.StatusCancelled, closerCancelReason)
	if err != nil {
		cur, gerr := o.GetOrder(ctx, t.tid, id)
		if gerr == nil {
			t.facts["order"] = snapshotFacts(cur)
		}
		t.intent = brain.IntentCancelOrder
		if gerr != nil || !cur.Status.PreDispatch() && cur.Status != contracts.StatusCancelled {
			t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffPolicy, Detail: "cancel_failed"})
			t.intent = brain.IntentCancelOrder
		}
		return
	}
	t.intent = brain.IntentCancelOrder
	t.facts["order"] = snapshotFacts(snap)
	if c.OrderID != nil && *c.OrderID == id {
		c.OrderID, c.OrderNumber = nil, ""
	}
	t.stageTo = StageBrowsing
}

// comment answers a public comment privately (Meta Private Replies): price facts when it names a product.
func (t *turn) comment(ctx context.Context) {
	switch t.u.Intent {
	case brain.IntentProductInquiry, brain.IntentPriceInquiry, brain.IntentAvailability, brain.IntentOrderIntent:
		t.quote(ctx, brain.IntentPriceInquiry)
		if t.intent == "" {
			t.intent = brain.IntentProductInquiry
		}
	case brain.IntentComplaint, brain.IntentHumanHandoff:
		t.doHandoff(HandoffDecision{Handoff: true, Reason: HandoffComplaint, Detail: "comment"})
	default:
		t.intent = brain.IntentGreeting
	}
}
