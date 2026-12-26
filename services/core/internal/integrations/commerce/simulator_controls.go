package commerce

import (
	"cmp"
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- simulation controls (dev console, tests) -------------------------------------------------------------------

// SimOrderSpec describes an order a buyer places on the simulated channel. Empty Lines = one unit of a
// deterministic in-stock variant.
type SimOrderSpec struct {
	Lines         []SimOrderLine `json:"lines,omitempty"`
	PaymentMethod string         `json:"payment_method,omitempty"` // default per platform
	Phone         string         `json:"phone,omitempty"`
	Name          string         `json:"name,omitempty"`
	District      string         `json:"district,omitempty"`
	// PlacedDaysAgo places the order in the past (history before a connection; 0 = now).
	PlacedDaysAgo int `json:"placed_days_ago,omitempty"`
	// PlacedSecondsAgo places the order that many seconds earlier still (the channel's own order time; the last-unit
	// tie-break compares it, P2g).
	PlacedSecondsAgo int `json:"placed_seconds_ago,omitempty"`
	// Status is the order's status on the channel (default paid / pending for COD); e.g. delivered for closed history.
	Status string `json:"status,omitempty"`
	// TaxMinor is tax the channel charged on top of the line prices (tax-exclusive channels).
	TaxMinor int64 `json:"tax_minor,omitempty"`
	// TaxInclusive: TaxMinor is already inside the line prices and the shipping (tax-inclusive channels; the total is
	// lines + shipping). With small lines and a taxed shipping the tax may not fit the lines (sales keeps the order
	// tax-exclusive then, source.marketplace.shipping_tax_minor).
	TaxInclusive bool `json:"tax_inclusive,omitempty"`
	// TaxRemittedByChannel: the channel collects and remits TaxMinor itself (Amazon marketplace facilitator): the
	// order the merchant is owed excludes it (ExternalOrder.RemitTax).
	TaxRemittedByChannel bool `json:"tax_remitted_by_channel,omitempty"`
	// ChannelFeeMinor is the fee the channel reports on the order (default: the profile's fee for FeesAtPayment
	// platforms such as Whop, 0 elsewhere).
	ChannelFeeMinor int64 `json:"channel_fee_minor,omitempty"`
	// FulfilledByChannel overrides the platform default (Daraz: true; Amazon: false = merchant-fulfilled).
	FulfilledByChannel *bool `json:"fulfilled_by_channel,omitempty"`
	// Test marks the order a test order (Shopify order.test).
	Test bool `json:"test,omitempty"`
	// ExternalID sets the order's channel id (unique per simulated account; default generated). Platforms whose ids
	// are per-shop counters (WooCommerce post ids) repeat across shops: tests use it to reproduce that.
	ExternalID string `json:"external_id,omitempty"`
	// NoticeVersion is the Owletly shopper notice version the shop's checkout recorded on the order (WooCommerce only:
	// the snippet's order meta, ExternalOrder.NoticeVersion; D-1686).
	NoticeVersion string `json:"notice_version,omitempty"`
}

// SimOrderLine is one line of a simulated order.
type SimOrderLine struct {
	ExternalVariantID string `json:"external_variant_id"`
	Quantity          int64  `json:"quantity"`
}

// SimControl drives a simulated connection (simulator mode only; AsSimControl).
type SimControl interface {
	SimulateOrder(ctx context.Context, spec SimOrderSpec) (ExternalOrder, error)
	// SimulateOrderStatus moves an order (paid | processing | shipped | delivered | cancelled | returned).
	SimulateOrderStatus(ctx context.Context, externalOrderID, status string) (ExternalOrder, error)
	// SimulateRefund pays part of a collected order back to the buyer (Shopify / WooCommerce partial refunds):
	// Refunded grows, the payment becomes partially_refunded (refunded once nothing is left).
	SimulateRefund(ctx context.Context, externalOrderID string, amountMinor int64) (ExternalOrder, error)
	// SimulateCancelLine cancels one line of an order while the rest still ships (Daraz item cancellation): the line
	// leaves the order and the total drops by its amount.
	SimulateCancelLine(ctx context.Context, externalOrderID, externalVariantID string) (ExternalOrder, error)
	// SimulatePayout settles every collected, not yet paid-out order (fees per the platform profile).
	SimulatePayout(ctx context.Context) (Payout, error)
	// SimulatePayoutWith is SimulatePayout with an initial status (scheduled | in_transit | paid).
	SimulatePayoutWith(ctx context.Context, status string) (Payout, error)
	// SetPayoutStatus changes a payout's status (paid → failed, in_transit → paid, ...): it is listed again.
	SetPayoutStatus(ctx context.Context, externalPayoutID, status string) (Payout, error)
	// AdjustPayout adds a signed adjustment to a payout (net changes): it is listed again.
	AdjustPayout(ctx context.Context, externalPayoutID string, deltaMinor int64) (Payout, error)
	// SetChannelHeld marks a variant's stock as held by the channel (FBA-like): quantity writes are skipped.
	SetChannelHeld(externalVariantID string, held bool)
	// WebhookTarget is the delivery URL the last EnsureWebhooks registered and how many times it changed.
	WebhookTarget() (string, int)
	// SimulatePrivacy sends a privacy webhook (customer.redact | shop.redact | customer.data_request) naming
	// external order ids.
	SimulatePrivacy(ctx context.Context, topic string, externalOrderIDs []string) error
	// SetAutoOrders makes a buyer order arrive every interval (0 = off).
	SetAutoOrders(every time.Duration)
	// Throttle makes the next n calls answer a RateLimitError(retryAfter).
	Throttle(n int, retryAfter time.Duration)
	// FailNext makes the next call of op ("set_inventory", "list_orders", ...) fail with err.
	FailNext(op string, err error)
	// ChannelAvailable is the quantity the channel shows for a variant.
	ChannelAvailable(externalVariantID string) (int64, bool)
	// ListingStatus is a listing's status on the channel.
	ListingStatus(externalListingID string) (string, bool)
	// InventoryCalls counts SetInventory calls (tests).
	InventoryCalls() int
	// Uninstall simulates the owner removing the app on the platform (app.uninstalled webhook; tokens stop working).
	Uninstall(ctx context.Context) error
	// RestoreListings puts back listings owletly published that the simulator no longer knows (published before the
	// account was kept on disk, or a wiped state directory): each variant id of the account it does not know, or
	// knows only as a price-0 stub, is recreated with the given listing, title, SKU, price and quantity. Known
	// variants are left alone. It returns how many variants it restored.
	RestoreListings(ctx context.Context, listings []Listing, quantities map[string]int64) (int, error)
}

// AsSimControl returns the simulator controls of a simulated provider.
func AsSimControl(p Provider) (SimControl, bool) { c, ok := p.(*simProvider); return c, ok }

var districts = []string{"Dhaka", "Chattogram", "Gazipur", "Sylhet", "Khulna", "Rajshahi", "Cumilla", "Narayanganj"}
var buyerNames = []string{"Ayesha Rahman", "Tanvir Hasan", "Nusrat Jahan", "Rafiq Islam", "Sadia Akter", "Imran Hossain", "Farhana Kabir", "Mahmud Alam"}

func defaultMethod(platform string) (method string, collected bool, payStatus string) {
	switch platform {
	case PlatformShopify:
		return "shopify_payments", true, PaymentPaid
	case PlatformDaraz:
		return "daraz_cod", true, PaymentCOD
	case PlatformAmazon:
		return "amazon_pay", true, PaymentPaid
	case PlatformWhop:
		return "whop", true, PaymentPaid
	}
	return "cod", false, PaymentCOD
}

// newOrder builds a deterministic order on the account (caller holds the lock).
func (s *Simulator) newOrder(a *simAccount, spec SimOrderSpec) (*simOrder, error) {
	prof := profiles[a.platform]
	if !prof.Has(CapOrdersRead) {
		return nil, ErrUnsupported
	}
	a.seq++
	seq := a.seq
	now := s.now()
	id := a.id + "-O-" + strconv.FormatInt(now.UnixMilli(), 36) + "-" + strconv.FormatInt(seq, 10)
	if x := strings.TrimSpace(spec.ExternalID); x != "" {
		if _, dup := a.orders[x]; dup || len(x) > 100 {
			a.seq--
			return nil, apperrInvalid(fmt.Errorf("external_id %q is taken or too long", x))
		}
		id = x
	}
	placed := now
	if spec.PlacedDaysAgo > 0 {
		placed = now.Add(-time.Duration(spec.PlacedDaysAgo) * 24 * time.Hour)
	}
	if spec.PlacedSecondsAgo > 0 {
		placed = placed.Add(-time.Duration(spec.PlacedSecondsAgo) * time.Second)
	}
	h := hashN(id)
	var lines []ExternalLine
	if len(spec.Lines) == 0 {
		var cands []string
		for _, lid := range a.order {
			l := a.listings[lid]
			if l.Status != ListingActive {
				continue
			}
			for _, v := range l.Variants {
				if sv := a.variants[v.ExternalID]; sv != nil && sv.avail > 0 {
					cands = append(cands, v.ExternalID)
				}
			}
		}
		if len(cands) == 0 {
			a.seq--
			return nil, apperrConflict("nothing_in_stock", "no active listing has stock on the simulated channel")
		}
		spec.Lines = append(spec.Lines, SimOrderLine{ExternalVariantID: cands[h%uint64(len(cands))], Quantity: 1})
	}
	sub := int64(0)
	for i, sl := range spec.Lines {
		sv, ok := a.variantFor(sl.ExternalVariantID)
		if !ok {
			a.seq--
			return nil, apperrInvalid(fmt.Errorf("lines[%d]: unknown variant %s", i, sl.ExternalVariantID))
		}
		q := max(sl.Quantity, 1)
		sv.avail = max(sv.avail-q, 0) // the channel decrements its own count; owletly's push corrects it
		price := sv.v.Price
		if price.Currency == "" {
			price = money.New(price.Minor, a.currency)
		}
		lines = append(lines, ExternalLine{ExternalLineID: id + "-" + strconv.Itoa(i+1), ExternalListingID: sv.listing,
			ExternalVariantID: sv.v.ExternalID, SKU: sv.v.SKU, Title: a.listings[sv.listing].Title, Quantity: q,
			UnitPrice: price, Discount: money.Zero(a.currency)})
		sub += price.Minor * q
	}
	method, collected, pay := defaultMethod(a.platform)
	if spec.PaymentMethod != "" {
		method = spec.PaymentMethod
		cod := method == "cod" || strings.HasSuffix(method, "_cod")
		collected = !cod
		if a.platform == PlatformDaraz {
			collected = true // Daraz collects every order's money, cash on delivery included (its riders collect it)
		}
		pay = PaymentPaid
		if cod {
			pay = PaymentCOD
		}
	}
	ship := int64(0)
	if prof.Platform != PlatformWhop {
		ship = 6000
	}
	name := cmp.Or(spec.Name, buyerNames[h%uint64(len(buyerNames))])
	phone := spec.Phone
	if phone == "" {
		phone = fmt.Sprintf("+88017%08d", h%100000000)
	}
	dist := cmp.Or(spec.District, districts[(h>>8)%uint64(len(districts))])
	status := OrderPaid
	if pay == PaymentCOD && !collected {
		status = OrderPending
	}
	if spec.Status != "" {
		switch spec.Status {
		case OrderPending, OrderPaid, OrderProcessing, OrderShipped, OrderDelivered, OrderCancelled, OrderReturned, OrderRefunded:
			status = spec.Status
		default:
			a.seq--
			return nil, apperrInvalid(fmt.Errorf("unknown status %q", spec.Status))
		}
	}
	tax := max(spec.TaxMinor, 0)
	fee := max(spec.ChannelFeeMinor, 0)
	if fee == 0 && prof.FeesAtPayment && collected {
		fee = (sub + ship + tax) * prof.SimFeeBps / 10000
	}
	total := sub + ship + tax
	if spec.TaxInclusive {
		total = sub + ship
		if tax > total {
			a.seq--
			return nil, apperrInvalid(fmt.Errorf("an inclusive tax of %d does not fit a total of %d", tax, total))
		}
	}
	byChannel := prof.ChannelFulfils && a.platform == PlatformDaraz
	if spec.FulfilledByChannel != nil {
		byChannel = *spec.FulfilledByChannel && prof.ChannelFulfils
	}
	o := ExternalOrder{ExternalID: id, Number: fmt.Sprintf("#%s-%d", strings.ToUpper(a.platform[:2]), 1000+h%9000), Status: status,
		PaymentStatus: pay, PaymentMethod: method, PlatformCollected: collected, Currency: a.currency, Lines: lines,
		Shipping: money.New(ship, a.currency), Discount: money.Zero(a.currency), Tax: money.New(tax, a.currency),
		Total: money.New(total, a.currency), ChannelFee: money.New(fee, a.currency),
		Customer: Customer{ExternalID: "cust-" + short(phone), Name: name, Email: strings.ReplaceAll(strings.ToLower(name), " ", ".") + "@buyer.sim.owletly.test", Phone: phone},
		ShippingAddress: Address{Name: name, Line1: fmt.Sprintf("House %d, Road %d", 1+h%90, 1+(h>>4)%30), Area: "Sector " + strconv.Itoa(int(1+(h>>12)%14)),
			City: dist, District: dist, Country: "BD", Phone: phone},
		FulfilledByChannel: byChannel, PlacedAt: placed, UpdatedAt: placed, Test: spec.Test}
	if spec.TaxRemittedByChannel {
		o.RemitTax()
	}
	if a.platform == PlatformWooCommerce { // only the merchant's own shop runs Owletly's notice snippet
		o.NoticeVersion = strings.TrimSpace(spec.NoticeVersion)
	}
	a.rev++
	so := &simOrder{o: o, rev: a.rev}
	a.orders[id] = so
	return so, nil
}

// arrive generates the orders due by the account's auto-order interval (at most 5 per call). Caller holds the
// lock; the returned events must be sent after unlocking.
func (s *Simulator) arrive(a *simAccount) []WebhookEvent {
	if a.autoEvery <= 0 {
		return nil
	}
	var evs []WebhookEvent
	for i := 0; i < 5 && !s.now().Before(a.lastArrival.Add(a.autoEvery)); i++ {
		a.lastArrival = a.lastArrival.Add(a.autoEvery)
		o, err := s.newOrder(a, SimOrderSpec{})
		if err != nil {
			break
		}
		evs = append(evs, s.event(a, TopicOrderCreated, o.o.ExternalID))
	}
	return evs
}

func (p *simProvider) SimulateOrder(_ context.Context, spec SimOrderSpec) (ExternalOrder, error) {
	a, err := p.begin("simulate_order", CapOrdersRead)
	if err != nil {
		return ExternalOrder{}, err
	}
	o, err := p.s.newOrder(a, spec)
	if err != nil {
		p.s.mu.Unlock()
		return ExternalOrder{}, err
	}
	ev := p.s.event(a, TopicOrderCreated, o.o.ExternalID)
	view := p.s.orderView(a, o.o)
	p.s.mu.Unlock()
	p.s.send([]WebhookEvent{ev})
	return view, nil
}

func (p *simProvider) SimulateOrderStatus(_ context.Context, id, status string) (ExternalOrder, error) {
	a, err := p.begin("simulate_status", CapOrdersRead)
	if err != nil {
		return ExternalOrder{}, err
	}
	o, ok := a.orders[id]
	if !ok {
		p.s.mu.Unlock()
		return ExternalOrder{}, ErrNotFound
	}
	switch status {
	case OrderPaid, OrderProcessing, OrderShipped, OrderDelivered, OrderCancelled, OrderReturned, OrderRefunded:
	default:
		p.s.mu.Unlock()
		return ExternalOrder{}, apperrInvalid(fmt.Errorf("unknown status %q", status))
	}
	now := p.s.now()
	topic := TopicOrderUpdated
	o.o.Status, o.o.UpdatedAt = status, now
	switch status {
	case OrderCancelled:
		topic = TopicOrderCancelled
		o.o.CancelReason = "buyer cancelled (simulated)"
		for _, l := range o.o.Lines { // the channel restores its own count
			if sv, ok := a.variants[l.ExternalVariantID]; ok {
				sv.avail += l.Quantity
			}
		}
		if o.o.PaymentStatus == PaymentPaid {
			o.o.PaymentStatus = PaymentRefunded
		}
	case OrderShipped:
		if o.o.FulfilledByChannel && len(o.o.Fulfillments) == 0 {
			o.o.Fulfillments = append(o.o.Fulfillments, Fulfillment{ExternalID: id + "-F-ch", ExternalOrderID: id, Status: "shipped",
				Carrier: profiles[a.platform].Name + " Logistics", TrackingNumber: "DZ" + strings.ToUpper(short(id)), ByChannel: true, CreatedAt: now})
		}
	case OrderDelivered:
		if o.o.PaymentStatus == PaymentCOD && o.o.PlatformCollected {
			o.o.PaymentStatus = PaymentPaid
		}
	case OrderRefunded, OrderReturned:
		o.o.PaymentStatus = PaymentRefunded
	}
	return p.orderChanged(a, o, topic, id)
}

// orderChanged records a change of order o (a revision of the account) and answers the order as the platform shows it;
// the caller holds p.s.mu, which is released before the webhook of topic is sent.
func (p *simProvider) orderChanged(a *simAccount, o *simOrder, topic, id string) (ExternalOrder, error) {
	a.rev++
	o.rev = a.rev
	ev := p.s.event(a, topic, id)
	view := p.s.orderView(a, o.o)
	p.s.mu.Unlock()
	p.s.send([]WebhookEvent{ev})
	return view, nil
}

func (p *simProvider) SimulateRefund(_ context.Context, id string, amount int64) (ExternalOrder, error) {
	a, err := p.begin("simulate_refund", CapOrdersRead)
	if err != nil {
		return ExternalOrder{}, err
	}
	o, ok := a.orders[id]
	if !ok {
		p.s.mu.Unlock()
		return ExternalOrder{}, ErrNotFound
	}
	if !o.o.PlatformCollected || (o.o.PaymentStatus != PaymentPaid && o.o.PaymentStatus != PaymentPartRef) {
		p.s.mu.Unlock()
		return ExternalOrder{}, apperrInvalid(fmt.Errorf("only a paid order the channel collected can be refunded"))
	}
	left := o.o.Total.Minor - o.o.Refunded.Minor
	if amount <= 0 || amount > left {
		p.s.mu.Unlock()
		return ExternalOrder{}, apperrInvalid(fmt.Errorf("the refund must be between 1 and %d", left))
	}
	o.o.Refunded = money.New(o.o.Refunded.Minor+amount, a.currency)
	o.o.PaymentStatus = PaymentPartRef
	if o.o.Refunded.Minor >= o.o.Total.Minor {
		o.o.PaymentStatus, o.o.Status = PaymentRefunded, OrderRefunded
	}
	o.o.UpdatedAt = p.s.now()
	return p.orderChanged(a, o, TopicOrderUpdated, id)
}

func (p *simProvider) SimulateCancelLine(_ context.Context, id, variant string) (ExternalOrder, error) {
	a, err := p.begin("simulate_cancel_line", CapOrdersRead)
	if err != nil {
		return ExternalOrder{}, err
	}
	o, ok := a.orders[id]
	if !ok {
		p.s.mu.Unlock()
		return ExternalOrder{}, ErrNotFound
	}
	at := -1
	for i, l := range o.o.Lines {
		if l.ExternalVariantID == variant {
			at = i
			break
		}
	}
	switch {
	case at < 0:
		p.s.mu.Unlock()
		return ExternalOrder{}, ErrNotFound
	case len(o.o.Lines) == 1:
		p.s.mu.Unlock()
		return ExternalOrder{}, apperrInvalid(fmt.Errorf("the order's last line: cancel the order instead"))
	case o.o.Tax.Minor > 0:
		p.s.mu.Unlock()
		return ExternalOrder{}, apperrInvalid(fmt.Errorf("lines of a taxed order are not cancelled one by one"))
	}
	l := o.o.Lines[at]
	if sv, ok := a.variants[l.ExternalVariantID]; ok { // the channel restores its own count
		sv.avail += l.Quantity
	}
	o.o.Lines = append(append([]ExternalLine{}, o.o.Lines[:at]...), o.o.Lines[at+1:]...)
	o.o.Total = money.New(max(o.o.Total.Minor-(l.UnitPrice.Minor*l.Quantity-l.Discount.Minor), 0), a.currency)
	o.o.UpdatedAt = p.s.now()
	return p.orderChanged(a, o, TopicOrderUpdated, id)
}

func (p *simProvider) SimulatePayout(ctx context.Context) (Payout, error) {
	return p.SimulatePayoutWith(ctx, PayoutPaidOut)
}

func (p *simProvider) SimulatePayoutWith(_ context.Context, status string) (Payout, error) {
	switch status {
	case "":
		status = PayoutPaidOut
	case PayoutScheduled, PayoutInTransit, PayoutPaidOut:
	default:
		return Payout{}, apperrInvalid(fmt.Errorf("unknown payout status %q", status))
	}
	a, err := p.begin("simulate_payout", CapPayoutsRead)
	if err != nil {
		return Payout{}, err
	}
	prof := profiles[a.platform]
	now := p.s.now()
	po := Payout{Status: status, Currency: a.currency}
	if status == PayoutPaidOut {
		po.PaidAt = &now
	}
	gross, fees, ship, refunds := int64(0), int64(0), int64(0), int64(0)
	ids := make([]string, 0, len(a.orders))
	for id := range a.orders {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		o := a.orders[id].o
		if o.PlatformCollected && a.paidOut[id] && !a.paidOut["refund:"+id] &&
			(o.PaymentStatus == PaymentRefunded || o.PaymentStatus == PaymentPartRef) {
			// refunded (in full or in part) after it was paid out: the channel takes the money back from the next
			// payout (a refund line for what it did not take back yet)
			amt := o.Total.Minor
			if o.PaymentStatus == PaymentPartRef {
				amt = o.Refunded.Minor
			}
			if prof.FeesAtPayment && o.PaymentStatus == PaymentRefunded {
				amt -= o.ChannelFee.Minor
			}
			if amt -= a.refundedOut(id); amt > 0 {
				refunds += amt
				po.Lines = append(po.Lines, PayoutLine{Type: PayoutRefund, ExternalOrderID: id, Amount: money.New(-amt, a.currency),
					Description: "Refund of order " + o.Number})
			}
			if o.PaymentStatus == PaymentRefunded {
				a.paidOut["refund:"+id] = true
			}
			continue
		}
		if !o.PlatformCollected || a.paidOut[id] {
			continue
		}
		switch {
		case o.Status == OrderCancelled || o.Status == OrderRefunded || o.Status == OrderReturned:
			continue // never collected (or returned before the payout)
		case o.PaymentStatus == PaymentPaid:
		case o.PaymentStatus == PaymentPartRef: // partly refunded before the payout: the sale and its refund
			if r := o.Refunded.Minor; r > 0 {
				refunds += r
				po.Lines = append(po.Lines, PayoutLine{Type: PayoutRefund, ExternalOrderID: id, Amount: money.New(-r, a.currency),
					Description: "Refund of order " + o.Number})
			}
		default:
			continue // COD not collected yet
		}
		if prof.FeesAtPayment { // the fee was kept at payment: the balance (and the payout) carries what is left
			gross += o.Total.Minor - o.ChannelFee.Minor
			ship += prof.SimShippingFeeMinor
			po.Lines = append(po.Lines, PayoutLine{Type: PayoutSale, ExternalOrderID: id, Amount: money.New(o.Total.Minor-o.ChannelFee.Minor, a.currency),
				Description: "Order " + o.Number + " (after fees)"})
			a.paidOut[id] = true
			continue
		}
		fee := o.Total.Minor * prof.SimFeeBps / 10000
		if o.ChannelFee.Minor > 0 {
			fee = o.ChannelFee.Minor // the fee the order reported (booked per order by connect, netted from the payout)
		}
		gross += o.Total.Minor
		fees += fee
		ship += prof.SimShippingFeeMinor
		po.Lines = append(po.Lines,
			PayoutLine{Type: PayoutSale, ExternalOrderID: id, Amount: o.Total, Description: "Order " + o.Number},
			PayoutLine{Type: PayoutFee, ExternalOrderID: id, Amount: money.New(-fee, a.currency), Description: "Commission"})
		if prof.SimShippingFeeMinor > 0 {
			po.Lines = append(po.Lines, PayoutLine{Type: PayoutShipping, ExternalOrderID: id, Amount: money.New(-prof.SimShippingFeeMinor, a.currency), Description: "Shipping fee"})
		}
		a.paidOut[id] = true
	}
	if gross == 0 && refunds == 0 {
		p.s.mu.Unlock()
		return Payout{}, apperrConflict("nothing_to_pay_out", "no collected order is waiting for a payout")
	}
	po.ExternalID = a.id + "-P-" + strconv.FormatInt(now.UnixMilli(), 36) + "-" + strconv.Itoa(len(a.payouts)+1)
	po.Gross, po.Fees, po.Shipping, po.Refunds = money.New(gross, a.currency), money.New(fees, a.currency), money.New(ship, a.currency), money.New(refunds, a.currency)
	po.Adjustments = money.Zero(a.currency)
	po.Net = money.New(gross-fees-ship-refunds, a.currency)
	a.rev++
	a.payouts = append(a.payouts, simPayout{p: po, rev: a.rev})
	ev := p.s.event(a, TopicPayoutCreated, po.ExternalID)
	p.s.mu.Unlock()
	p.s.send([]WebhookEvent{ev})
	return po, nil
}

// payoutAt finds a payout by external id (caller holds the lock).
func (a *simAccount) payoutAt(id string) (int, bool) {
	for i := range a.payouts {
		if a.payouts[i].p.ExternalID == id {
			return i, true
		}
	}
	return 0, false
}

func (p *simProvider) SetPayoutStatus(_ context.Context, id, status string) (Payout, error) {
	switch status {
	case PayoutScheduled, PayoutInTransit, PayoutPaidOut, PayoutFailed:
	default:
		return Payout{}, apperrInvalid(fmt.Errorf("unknown payout status %q", status))
	}
	a, err := p.begin("set_payout_status", CapPayoutsRead)
	if err != nil {
		return Payout{}, err
	}
	defer p.s.mu.Unlock()
	i, ok := a.payoutAt(id)
	if !ok {
		return Payout{}, ErrNotFound
	}
	po := &a.payouts[i]
	po.p.Status = status
	if status == PayoutPaidOut && po.p.PaidAt == nil {
		now := p.s.now()
		po.p.PaidAt = &now
	}
	a.rev++
	po.rev = a.rev
	return po.p, nil
}

func (p *simProvider) AdjustPayout(_ context.Context, id string, delta int64) (Payout, error) {
	a, err := p.begin("adjust_payout", CapPayoutsRead)
	if err != nil {
		return Payout{}, err
	}
	defer p.s.mu.Unlock()
	i, ok := a.payoutAt(id)
	if !ok {
		return Payout{}, ErrNotFound
	}
	po := &a.payouts[i]
	po.p.Adjustments = money.New(po.p.Adjustments.Minor+delta, a.currency)
	po.p.Net = money.New(po.p.Net.Minor+delta, a.currency)
	po.p.Lines = append(po.p.Lines, PayoutLine{Type: PayoutAdjustment, Amount: money.New(delta, a.currency), Description: "Adjustment"})
	a.rev++
	po.rev = a.rev
	return po.p, nil
}

func (p *simProvider) SetChannelHeld(id string, held bool) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	if sv, ok := p.s.account(p.profile.Platform, p.acct, "", "").variantFor(id); ok {
		sv.held = held
	}
}

// EnsureWebhooks implements WebhookRegistrar for every simulated platform (idempotent).
func (p *simProvider) EnsureWebhooks(_ context.Context, t WebhookTarget) (int, error) {
	if !strings.HasPrefix(t.HooksURL, "http://") && !strings.HasPrefix(t.HooksURL, "https://") {
		return 0, apperrInvalid(fmt.Errorf("the webhook target must be an absolute URL"))
	}
	a, err := p.begin("ensure_webhooks", "")
	if err != nil {
		return 0, err
	}
	defer p.s.mu.Unlock()
	if a.webhookTarget == t.HooksURL {
		return 0, nil
	}
	a.webhookTarget = t.HooksURL
	a.webhookCalls++
	return 1, nil
}

func (p *simProvider) WebhookTarget() (string, int) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	a := p.s.account(p.profile.Platform, p.acct, "", "")
	return a.webhookTarget, a.webhookCalls
}

func (p *simProvider) SimulatePrivacy(_ context.Context, topic string, orders []string) error {
	switch topic {
	case TopicCustomerRedact, TopicShopRedact, TopicCustomerDataRequest:
	default:
		return apperrInvalid(fmt.Errorf("unknown privacy topic %q", topic))
	}
	// a platform sends its compliance requests whether or not the app is still installed (Shopify: shop/redact 48 hours
	// after an uninstall, customers/redact up to months later), so a revoked app does not stop them
	if _, err := p.s.parseAccess(p.profile.Platform, p.token); err != nil {
		return err
	}
	p.s.mu.Lock()
	a := p.s.account(p.profile.Platform, p.acct, "", "")
	ev := p.s.event(a, topic, "")
	req := &PrivacyRequest{Topic: topic, RequestID: "simreq_" + short(ev.ID)}
	if topic != TopicShopRedact {
		req.ExternalOrderIDs = append([]string(nil), orders...)
		req.CustomerExternalID = "cust-" + short(strings.Join(orders, ","))
		if len(orders) > 0 {
			if o, ok := a.orders[orders[0]]; ok {
				req.CustomerExternalID = o.o.Customer.ExternalID
			}
		}
	}
	p.s.mu.Unlock()
	p.s.sendPrivacy(ev, req)
	return nil
}

func (p *simProvider) SetAutoOrders(every time.Duration) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	a := p.s.account(p.profile.Platform, p.acct, "", "")
	if every > 0 && a.autoEvery <= 0 {
		a.lastArrival = p.s.now()
	}
	a.autoEvery = every
}

func (p *simProvider) Throttle(n int, d time.Duration) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	a := p.s.account(p.profile.Platform, p.acct, "", "")
	a.throttle, a.throttleFor = n, d
}

func (p *simProvider) FailNext(op string, err error) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	p.s.account(p.profile.Platform, p.acct, "", "").failNext[op] = err
}

func (p *simProvider) ChannelAvailable(id string) (int64, bool) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	sv, ok := p.s.account(p.profile.Platform, p.acct, "", "").variants[id]
	if !ok {
		return 0, false
	}
	return sv.avail, true
}

func (p *simProvider) ListingStatus(id string) (string, bool) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	l, ok := p.s.account(p.profile.Platform, p.acct, "", "").listings[id]
	if !ok {
		return "", false
	}
	return l.Status, true
}

func (p *simProvider) InventoryCalls() int {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return p.s.account(p.profile.Platform, p.acct, "", "").inventoryCalls
}

func (p *simProvider) Uninstall(context.Context) error {
	p.s.mu.Lock()
	a := p.s.account(p.profile.Platform, p.acct, "", "")
	a.revoked = true
	ev := p.s.event(a, TopicAppUninstalled, a.id)
	p.s.mu.Unlock()
	p.s.send([]WebhookEvent{ev})
	return nil
}

func (p *simProvider) RestoreListings(_ context.Context, listings []Listing, quantities map[string]int64) (int, error) {
	if _, err := p.s.parseAccess(p.profile.Platform, p.token); err != nil {
		return 0, err
	}
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	a := p.s.account(p.profile.Platform, p.acct, "", "")
	restored := 0
	for _, in := range listings {
		if !strings.HasPrefix(in.ExternalID, a.id+"-L-") {
			continue
		}
		for _, v := range in.Variants {
			if !strings.HasPrefix(v.ExternalID, a.id+"-V-") {
				continue
			}
			old, known := a.variants[v.ExternalID]
			if known && !old.rehydrated {
				continue
			}
			if known { // drop the stub from its listing (and the listing when nothing else is in it)
				if sl, ok := a.listings[old.listing]; ok {
					kept := sl.Variants[:0]
					for _, x := range sl.Variants {
						if x.ExternalID != v.ExternalID {
							kept = append(kept, x)
						}
					}
					sl.Variants = kept
					if len(kept) == 0 && old.listing != in.ExternalID {
						delete(a.listings, old.listing)
						for i, id := range a.order {
							if id == old.listing {
								a.order = append(a.order[:i], a.order[i+1:]...)
								break
							}
						}
					}
				}
			}
			l, ok := a.listings[in.ExternalID]
			if !ok {
				l = &Listing{ExternalID: in.ExternalID, Title: in.Title, Status: cmp.Or(in.Status, ListingActive), UpdatedAt: p.s.now(),
					URL: "https://" + cmp.Or(a.shop, a.platform+".sim.owletly.test") + "/products/" + in.ExternalID}
				a.listings[in.ExternalID] = l
				a.order = append(a.order, in.ExternalID)
			} else if a.stubListing(l.ExternalID) && l.Title == SimStubTitle && strings.TrimSpace(in.Title) != "" {
				// restored into the stub's own listing (connect's links were re-read from the stub by a catalog pull and
				// name it): it takes the published title, so orders on it are no longer "Rehydrated listing"
				l.Title, l.UpdatedAt = in.Title, p.s.now()
				if l.URL == "" {
					l.URL = "https://" + cmp.Or(a.shop, a.platform+".sim.owletly.test") + "/products/" + in.ExternalID
				}
			}
			nv := v
			if nv.InventoryItemID == "" {
				nv.InventoryItemID = "inv-" + v.ExternalID
			}
			if nv.Price.Currency == "" {
				nv.Price = money.New(nv.Price.Minor, a.currency)
			}
			l.Variants = append(l.Variants, nv)
			a.variants[v.ExternalID] = &simVariant{listing: in.ExternalID, v: nv, avail: max(quantities[v.ExternalID], 0)}
			restored++
		}
	}
	return restored, nil
}
