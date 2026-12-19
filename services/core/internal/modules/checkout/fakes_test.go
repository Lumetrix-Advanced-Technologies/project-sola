package checkout_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Fakes embed the port interface and override only what checkout calls, so a provider adding methods
// never breaks this build (README: "How to build a module").

// --- catalog ------------------------------------------------------------------------------------

type fakeCatalog struct {
	contracts.Catalog
	mu       sync.Mutex
	products map[uuid.UUID]contracts.Product
	quotes   map[uuid.UUID]contracts.Quote
	missing  map[uuid.UUID]bool // GetProduct → not found
}

func newFakeCatalog() *fakeCatalog {
	return &fakeCatalog{products: map[uuid.UUID]contracts.Product{}, quotes: map[uuid.UUID]contracts.Quote{}, missing: map[uuid.UUID]bool{}}
}

func (c *fakeCatalog) add(sku, name string, priceMinor int64) contracts.Product {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := contracts.Product{ID: uuid.New(), SKU: sku, Name: name, NameBN: name + " (bn)", Unit: "pcs", BasePrice: money.BDT(priceMinor), Tracked: true, Active: true,
		Images: []string{"https://cdn.example.test/" + sku + ".jpg"}, Attributes: map[string]string{"size": "M"}, Type: contracts.ProductStockable}
	c.products[p.ID] = p
	return p
}

// addTemplate adds a template with variants (stock models variants as products with a ParentID).
func (c *fakeCatalog) addTemplate(sku, name string, priceMinor int64, sizes ...string) (contracts.Product, []contracts.Product) {
	tpl := c.add(sku, name, priceMinor)
	var vs []contracts.Product
	for _, sz := range sizes {
		v := c.add(sku+"-"+sz, name+" "+sz, priceMinor)
		c.mu.Lock()
		v.ParentID, v.Attributes = &tpl.ID, map[string]string{"size": sz}
		c.products[v.ID] = v
		c.mu.Unlock()
		vs = append(vs, v)
	}
	c.mu.Lock()
	tpl.VariantCount = len(vs)
	c.products[tpl.ID] = tpl
	c.mu.Unlock()
	return tpl, vs
}

func (c *fakeCatalog) setQuote(id uuid.UUID, q contracts.Quote) {
	c.mu.Lock()
	defer c.mu.Unlock()
	q.ProductID = id
	c.quotes[id] = q
}

func (c *fakeCatalog) GetProduct(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.Product, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.products[id]
	if !ok || c.missing[id] {
		return contracts.Product{}, contracts.ErrProductNotFound
	}
	return p, nil
}

func (c *fakeCatalog) QuotePrice(_ context.Context, _ uuid.UUID, id uuid.UUID, at time.Time) (contracts.Quote, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.products[id]
	if !ok {
		return contracts.Quote{}, contracts.ErrProductNotFound
	}
	if q, ok := c.quotes[id]; ok {
		if q.ListPrice.Minor == 0 {
			q.ListPrice = p.BasePrice
		}
		q.At = at
		return q, nil
	}
	return contracts.Quote{ProductID: id, Price: p.BasePrice, ListPrice: p.BasePrice, Rule: contracts.RuleBase, Available: true, At: at}, nil
}

func (c *fakeCatalog) ListVariants(_ context.Context, _ uuid.UUID, id uuid.UUID) ([]contracts.Product, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []contracts.Product
	for _, p := range c.products {
		if p.ParentID != nil && *p.ParentID == id {
			out = append(out, p)
		}
	}
	return out, nil
}

func (c *fakeCatalog) SearchProducts(_ context.Context, _ uuid.UUID, _ string, limit int) ([]contracts.Product, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []contracts.Product
	for _, p := range c.products {
		if p.VariantCount == 0 {
			out = append(out, p)
		}
	}
	// stable SKU order, like stock's browse listing
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].SKU < out[j-1].SKU; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// --- orders -------------------------------------------------------------------------------------

type createCall struct {
	In   contracts.CreateOrderInput
	Opts contracts.CreateOrderOptions
}

type addrCall struct {
	OrderID uuid.UUID
	Addr    contracts.Address
	Reason  string
}

type transCall struct {
	OrderID uuid.UUID
	To      contracts.OrderStatus
	Reason  string
}

// fakeOrders prices from the fake catalog: delivery ৳70 inside Dhaka, ৳130 elsewhere, voucher WELCOME10 = 10 %.
type fakeOrders struct {
	contracts.Orders
	mu      sync.Mutex
	cat     *fakeCatalog
	orders  map[uuid.UUID]*contracts.OrderSnapshot
	byKey   map[string]uuid.UUID
	seq     int
	created []createCall
	quoted  []createCall
	addrs   []addrCall
	trans   []transCall
	// failCreate, when set, is returned by CreateOrderWith (a business rejection such as insufficient stock).
	failCreate error
	// createDelay widens the race window for the concurrency test.
	createDelay time.Duration
	// failQuote, when set, is returned by QuoteOrder (the order system is down or refuses to price).
	failQuote error
	// payments recorded through RecordPayment (dedupe keys and calls)
	payKeys  map[string]bool
	recorded []recordCall
	// flatRate, when set, prices delivery like sales' merchant shipping (outside Bangladesh, BUG-0490): this flat rate
	// per order whatever the district, nothing for pickup.
	flatRate *int64
}

func newFakeOrders(cat *fakeCatalog) *fakeOrders {
	return &fakeOrders{cat: cat, orders: map[uuid.UUID]*contracts.OrderSnapshot{}, byKey: map[string]uuid.UUID{}}
}

func isDhaka(d string) bool { return strings.EqualFold(strings.TrimSpace(d), "dhaka") }

// price builds a draft snapshot for the input exactly like sales would (no side effects).
func (o *fakeOrders) price(in contracts.CreateOrderInput, opts contracts.CreateOrderOptions) (contracts.OrderSnapshot, error) {
	if len(in.Lines) == 0 {
		return contracts.OrderSnapshot{}, apperr.Unprocessable("order_empty", "an order needs at least one line")
	}
	snap := contracts.OrderSnapshot{Status: contracts.StatusDraft, Channel: in.Channel, ContactID: in.ContactID, Customer: in.Customer,
		ShippingAddress: in.ShippingAddress, Currency: "BDT", PaymentMethod: in.PaymentMethod, Source: in.Source, ReservationRef: opts.ReservationRef,
		Notes: in.Notes, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(), Version: 1}
	var items int64
	for i, l := range in.Lines {
		p, err := o.cat.GetProduct(context.Background(), uuid.Nil, l.ProductID)
		if err != nil {
			return snap, apperr.Invalid("unknown product", apperr.Field(fmt.Sprintf("lines[%d].product_id", i), "not_found", "product not found"))
		}
		if p.VariantCount > 0 {
			return snap, contracts.ErrVariantRequired
		}
		q, _ := o.cat.QuotePrice(context.Background(), uuid.Nil, l.ProductID, time.Now())
		if !q.Available && !q.PreOrder {
			return snap, apperr.Unprocessable("product_unavailable", p.SKU+" is not available")
		}
		if l.UnitPrice != nil && l.UnitPrice.Minor != q.Price.Minor {
			return snap, apperr.Unprocessable("price_changed", "the price changed")
		}
		sub := q.Price.Minor * l.Qty.Whole()
		items += sub
		snap.Lines = append(snap.Lines, contracts.OrderLine{Line: contracts.Line{ProductID: p.ID, SKU: p.SKU, Name: p.Name, Qty: l.Qty, UnitPrice: q.Price},
			LineTotal: money.BDT(sub)})
	}
	delivery := int64(13000)
	if isDhaka(in.ShippingAddress.District) {
		delivery = 7000
	}
	snap.DeliveryMethod = contracts.DeliveryShip
	if o.flatRate != nil {
		delivery = *o.flatRate
		if in.DeliveryMethod == contracts.DeliveryPickup {
			delivery, snap.DeliveryMethod = 0, contracts.DeliveryPickup
		}
	}
	var discount int64
	if code := strings.TrimSpace(opts.VoucherCode); code != "" {
		switch {
		case strings.EqualFold(code, "WELCOME10"):
			discount = items / 10
		case strings.EqualFold(code, "FREESHIP"): // a play free_delivery voucher: no discount, no delivery charge
			delivery = 0
		default:
			return snap, apperr.Unprocessable("voucher_not_found", "voucher not found")
		}
	}
	snap.Totals = contracts.OrderTotals{Subtotal: money.BDT(items), Discount: money.BDT(discount), Tax: money.BDT(0), Delivery: money.BDT(delivery),
		Total: money.BDT(items - discount + delivery), Paid: money.BDT(0), Due: money.BDT(items - discount + delivery)}
	return snap, nil
}

func (o *fakeOrders) QuoteOrder(_ context.Context, _ uuid.UUID, in contracts.CreateOrderInput, opts contracts.CreateOrderOptions) (contracts.OrderSnapshot, error) {
	o.mu.Lock()
	o.quoted = append(o.quoted, createCall{in, opts})
	fail := o.failQuote
	o.mu.Unlock()
	if fail != nil {
		return contracts.OrderSnapshot{}, fail
	}
	return o.price(in, opts)
}

func (o *fakeOrders) CreateOrder(ctx context.Context, tenantID uuid.UUID, in contracts.CreateOrderInput) (contracts.OrderSnapshot, error) {
	return o.CreateOrderWith(ctx, tenantID, in, contracts.CreateOrderOptions{})
}

func (o *fakeOrders) CreateOrderWith(_ context.Context, _ uuid.UUID, in contracts.CreateOrderInput, opts contracts.CreateOrderOptions) (contracts.OrderSnapshot, error) {
	if o.createDelay > 0 {
		time.Sleep(o.createDelay)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if in.IdempotencyKey != "" {
		if id, ok := o.byKey[in.IdempotencyKey]; ok {
			return *o.orders[id], nil
		}
	}
	if o.failCreate != nil {
		return contracts.OrderSnapshot{}, o.failCreate
	}
	snap, err := o.price(in, opts)
	if err != nil {
		return snap, err
	}
	o.seq++
	snap.ID = uuid.New()
	snap.Number = fmt.Sprintf("SO-2026-%06d", o.seq)
	if in.Submit {
		now := time.Now().UTC()
		snap.Status, snap.ConfirmedAt = contracts.StatusPendingVerification, &now
	}
	o.created = append(o.created, createCall{in, opts})
	o.orders[snap.ID] = &snap
	if in.IdempotencyKey != "" {
		o.byKey[in.IdempotencyKey] = snap.ID
	}
	return snap, nil
}

// addDraft inserts a draft order directly (the staff-created "confirm this order" scenario).
func (o *fakeOrders) addDraft(name, phone string, lines ...contracts.OrderLineInput) contracts.OrderSnapshot {
	snap, err := o.price(contracts.CreateOrderInput{Channel: contracts.ChannelManual, Customer: contracts.Customer{Name: name, Phone: phone},
		ShippingAddress: contracts.Address{Line1: "House 9, Road 2", District: "Dhaka"}, Lines: lines}, contracts.CreateOrderOptions{})
	if err != nil {
		panic(err)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.seq++
	snap.ID, snap.Number = uuid.New(), fmt.Sprintf("SO-2026-%06d", o.seq)
	o.orders[snap.ID] = &snap
	return snap
}

// addOrder inserts a placed order of a CRM contact (what sales' seeder leaves behind for checkout's seeder to find).
func (o *fakeOrders) addOrder(ct contracts.Contact, ch contracts.Channel, st contracts.OrderStatus, age time.Duration, lines ...contracts.OrderLineInput) contracts.OrderSnapshot {
	snap, err := o.price(contracts.CreateOrderInput{Channel: ch, ContactID: &ct.ID, Customer: contracts.Customer{Name: ct.Name, Phone: ct.Phone},
		ShippingAddress: contracts.Address{Line1: "House 3, Road 7", District: "Dhaka"}, PaymentMethod: "cod", Lines: lines}, contracts.CreateOrderOptions{})
	if err != nil {
		panic(err)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.seq++
	placed := time.Now().UTC().Add(-age)
	snap.ID, snap.Number, snap.Status = uuid.New(), fmt.Sprintf("SO-2026-%06d", o.seq), st
	snap.CreatedAt, snap.UpdatedAt = placed, placed
	if st != contracts.StatusDraft {
		snap.ConfirmedAt = &placed
	}
	o.orders[snap.ID] = &snap
	return snap
}

// ListOrdersByContact returns the contact's orders newest first, like sales.
func (o *fakeOrders) ListOrdersByContact(_ context.Context, _ uuid.UUID, contactID uuid.UUID, limit int) ([]contracts.OrderSnapshot, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	var out []contracts.OrderSnapshot
	for _, s := range o.orders {
		if s.ContactID != nil && *s.ContactID == contactID {
			out = append(out, *s)
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].CreatedAt.After(out[j-1].CreatedAt); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (o *fakeOrders) setStatus(id uuid.UUID, s contracts.OrderStatus) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.orders[id].Status = s
}

func (o *fakeOrders) setTracking(id uuid.UUID, courier, tracking string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.orders[id].Courier, o.orders[id].TrackingID = courier, tracking
}

func (o *fakeOrders) GetOrder(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.OrderSnapshot, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	s, ok := o.orders[id]
	if !ok {
		return contracts.OrderSnapshot{}, contracts.ErrOrderNotFound
	}
	return *s, nil
}

func (o *fakeOrders) UpdateShippingAddress(_ context.Context, _ uuid.UUID, id uuid.UUID, addr contracts.Address, reason string) (contracts.OrderSnapshot, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	s, ok := o.orders[id]
	if !ok {
		return contracts.OrderSnapshot{}, contracts.ErrOrderNotFound
	}
	s.ShippingAddress = addr
	o.addrs = append(o.addrs, addrCall{id, addr, reason})
	return *s, nil
}

func (o *fakeOrders) Transition(_ context.Context, _ uuid.UUID, id uuid.UUID, to contracts.OrderStatus, reason string) (contracts.OrderSnapshot, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	s, ok := o.orders[id]
	if !ok {
		return contracts.OrderSnapshot{}, contracts.ErrOrderNotFound
	}
	if err := contracts.CheckTransition(s.Status, to); err != nil {
		return *s, err
	}
	s.Status = to
	if to != contracts.StatusDraft && s.ConfirmedAt == nil {
		now := time.Now().UTC()
		s.ConfirmedAt = &now
	}
	o.trans = append(o.trans, transCall{id, to, reason})
	return *s, nil
}

func (o *fakeOrders) createCount() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.created)
}

// --- contacts -----------------------------------------------------------------------------------

type fakeContacts struct {
	contracts.Contacts
	mu       sync.Mutex
	byID     map[uuid.UUID]contracts.Contact
	upserts  []contracts.UpsertContactInput
	channels []contracts.Profile
}

func newFakeContacts() *fakeContacts { return &fakeContacts{byID: map[uuid.UUID]contracts.Contact{}} }

func (c *fakeContacts) add(ct contracts.Contact) contracts.Contact {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ct.ID == uuid.Nil {
		ct.ID = uuid.New()
	}
	c.byID[ct.ID] = ct
	return ct
}

func (c *fakeContacts) GetContact(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.Contact, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ct, ok := c.byID[id]
	if !ok {
		return contracts.Contact{}, contracts.ErrContactNotFound
	}
	return ct, nil
}

func (c *fakeContacts) FindByPhone(_ context.Context, _ uuid.UUID, phone string) (contracts.Contact, error) {
	p, err := contracts.NormalizePhone(phone)
	if err != nil {
		return contracts.Contact{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ct := range c.byID {
		if ct.Phone == p {
			return ct, nil
		}
	}
	return contracts.Contact{}, contracts.ErrContactNotFound
}

func (c *fakeContacts) UpsertByPhone(_ context.Context, _ uuid.UUID, in contracts.UpsertContactInput) (contracts.Contact, error) {
	p, err := contracts.NormalizePhone(in.Phone)
	if err != nil {
		return contracts.Contact{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.upserts = append(c.upserts, in)
	for _, ct := range c.byID {
		if ct.Phone == p {
			return ct, nil
		}
	}
	ct := contracts.Contact{ID: uuid.New(), Name: in.Name, Phone: p, DefaultAddress: in.Address}
	c.byID[ct.ID] = ct
	return ct, nil
}

func (c *fakeContacts) UpsertByChannelIdentity(_ context.Context, _ uuid.UUID, ch contracts.Channel, ext string, prof contracts.Profile) (contracts.Contact, error) {
	p, err := contracts.NormalizePhone(prof.Phone)
	if err != nil {
		return contracts.Contact{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.channels = append(c.channels, prof)
	for id, ct := range c.byID {
		for _, ident := range ct.Identities {
			if ident.Channel == ch && ident.ExternalID == ext {
				ct.Phone = p
				c.byID[id] = ct
				return ct, nil
			}
		}
	}
	return contracts.Contact{}, contracts.ErrContactNotFound
}

var _ = qty.Int
