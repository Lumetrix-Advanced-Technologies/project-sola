package sales_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Fakes embed the port interface and override only what sales calls, so a
// provider adding methods never breaks this build.

// --- catalog ------------------------------------------------------------------

type fakeCatalog struct {
	contracts.Catalog
	mu       sync.Mutex
	products map[uuid.UUID]contracts.Product
	quotes   map[uuid.UUID]contracts.Quote // explicit quote overrides (seasonal, hidden, pre-order)
	cost     map[uuid.UUID]int64
}

func newFakeCatalog() *fakeCatalog {
	return &fakeCatalog{products: map[uuid.UUID]contracts.Product{}, quotes: map[uuid.UUID]contracts.Quote{}, cost: map[uuid.UUID]int64{}}
}

func (c *fakeCatalog) add(sku, name string, priceMinor int64, tracked bool) contracts.Product {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := contracts.Product{ID: uuid.New(), SKU: sku, Name: name, Unit: "pcs", BasePrice: money.BDT(priceMinor), Tracked: tracked,
		Active: true, Attributes: map[string]string{"size": "M"}, Type: contracts.ProductStockable}
	c.products[p.ID] = p
	return p
}

// addVariants adds a template product with n sellable variants (stock models variants as products with ParentID).
func (c *fakeCatalog) addVariants(sku, name string, priceMinor int64, sizes ...string) (contracts.Product, []contracts.Product) {
	tpl := c.add(sku, name, priceMinor, true)
	var vs []contracts.Product
	for _, sz := range sizes {
		v := c.add(sku+"-"+sz, name+" "+sz, priceMinor, true)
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

func (c *fakeCatalog) setTax(id uuid.UUID, bp int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.products[id]
	p.TaxRateBP = bp
	c.products[id] = p
}

func (c *fakeCatalog) GetProduct(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.Product, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.products[id]
	if !ok {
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
		q.At = at
		return q, nil
	}
	return contracts.Quote{ProductID: id, Price: p.BasePrice, ListPrice: p.BasePrice, Rule: contracts.RuleBase, Available: true, At: at}, nil
}

func (c *fakeCatalog) SearchProducts(_ context.Context, _ uuid.UUID, q string, limit int) ([]contracts.Product, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []contracts.Product
	for _, p := range c.products {
		if q == "" || strings.Contains(strings.ToLower(p.Name), strings.ToLower(q)) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b contracts.Product) int { return strings.Compare(a.SKU, b.SKU) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// UnitCost implements sales' optional unitCoster extension.
func (c *fakeCatalog) UnitCost(_ context.Context, _ uuid.UUID, id uuid.UUID) (money.Amount, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return money.BDT(c.cost[id]), nil
}

// --- inventory -------------------------------------------------------------------

type fakeRes struct {
	lines    []contracts.ReserveLine
	status   string
	ttl      time.Duration
	allowNeg bool // ReserveRequest.AllowNegative (a POS register selling past its stock, B3)
}

type fakeInventory struct {
	contracts.Inventory
	mu     sync.Mutex
	onHand map[uuid.UUID]qty.Qty
	res    map[string]*fakeRes
	calls  []string
}

func newFakeInventory() *fakeInventory {
	return &fakeInventory{onHand: map[uuid.UUID]qty.Qty{}, res: map[string]*fakeRes{}}
}

func (f *fakeInventory) stock(id uuid.UUID, n int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onHand[id] = qty.Int(n)
}

func (f *fakeInventory) reservedLocked(id uuid.UUID) qty.Qty {
	var q qty.Qty
	for _, r := range f.res {
		if r.status != contracts.ReservationActive {
			continue
		}
		for _, l := range r.lines {
			if l.ProductID == id {
				q = q.Add(l.Qty)
			}
		}
	}
	return q
}

func (f *fakeInventory) Reserve(_ context.Context, _ uuid.UUID, req contracts.ReserveRequest) (contracts.Reservation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "reserve:"+req.Ref)
	if r, ok := f.res[req.Ref]; ok && r.status == contracts.ReservationActive {
		return contracts.Reservation{Ref: req.Ref, Status: r.status}, nil
	}
	need := map[uuid.UUID]qty.Qty{}
	for _, l := range req.Lines {
		need[l.ProductID] = need[l.ProductID].Add(l.Qty)
	}
	for id, q := range need {
		if f.onHand[id].Sub(f.reservedLocked(id)) < q && !req.AllowNegative {
			return contracts.Reservation{}, contracts.ErrInsufficientStock
		}
	}
	f.res[req.Ref] = &fakeRes{lines: req.Lines, status: contracts.ReservationActive, ttl: req.TTL, allowNeg: req.AllowNegative}
	return contracts.Reservation{ID: uuid.New(), Ref: req.Ref, Status: contracts.ReservationActive}, nil
}

func (f *fakeInventory) Release(_ context.Context, _ uuid.UUID, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "release:"+ref)
	if r, ok := f.res[ref]; ok && r.status == contracts.ReservationActive {
		r.status = contracts.ReservationReleased
	}
	return nil
}

func (f *fakeInventory) Commit(_ context.Context, _ uuid.UUID, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "commit:"+ref)
	r, ok := f.res[ref]
	if !ok {
		return contracts.ErrReservationNotFound
	}
	switch r.status {
	case contracts.ReservationCommitted:
		return nil
	case contracts.ReservationActive:
	default:
		return contracts.ErrReservationNotActive
	}
	r.status = contracts.ReservationCommitted
	for _, l := range r.lines {
		f.onHand[l.ProductID] = f.onHand[l.ProductID].Sub(l.Qty)
	}
	return nil
}

func (f *fakeInventory) Available(_ context.Context, _ uuid.UUID, id uuid.UUID, _ *uuid.UUID) (qty.Qty, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.onHand[id].Sub(f.reservedLocked(id)), nil
}

func (f *fakeInventory) status(ref string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ok := f.res[ref]; ok {
		return r.status
	}
	return ""
}

func (f *fakeInventory) ttl(ref string) time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r, ok := f.res[ref]; ok {
		return r.ttl
	}
	return -1
}

// --- contacts -----------------------------------------------------------------------

type fakeContacts struct {
	contracts.Contacts
	mu      sync.Mutex
	byID    map[uuid.UUID]contracts.Contact
	byPhone map[string]uuid.UUID
}

func newFakeContacts() *fakeContacts {
	return &fakeContacts{byID: map[uuid.UUID]contracts.Contact{}, byPhone: map[string]uuid.UUID{}}
}

func (f *fakeContacts) UpsertByPhone(_ context.Context, _ uuid.UUID, in contracts.UpsertContactInput) (contracts.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	phone, err := contracts.NormalizePhone(in.Phone)
	if err != nil {
		return contracts.Contact{}, err
	}
	if id, ok := f.byPhone[phone]; ok {
		return f.byID[id], nil
	}
	c := contracts.Contact{ID: uuid.New(), Name: in.Name, Phone: phone, Email: in.Email, DefaultAddress: in.Address}
	f.byID[c.ID], f.byPhone[phone] = c, c.ID
	return c, nil
}

func (f *fakeContacts) GetContact(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.byID[id]
	if !ok {
		return contracts.Contact{}, contracts.ErrOrderNotFound.WithMessage("contact not found") // any 404
	}
	return c, nil
}

func (f *fakeContacts) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.byID)
}

// --- vouchers ----------------------------------------------------------------------------

type fakeVouchers struct {
	contracts.Vouchers
	mu       sync.Mutex
	percent  map[string]int64 // code → basis points
	free     map[string]bool
	gift     map[string]uuid.UUID // code → gift product
	redeemed map[string]uuid.UUID
}

func newFakeVouchers() *fakeVouchers {
	return &fakeVouchers{percent: map[string]int64{}, free: map[string]bool{}, gift: map[string]uuid.UUID{}, redeemed: map[string]uuid.UUID{}}
}

func (f *fakeVouchers) Validate(_ context.Context, _ uuid.UUID, in contracts.VoucherCheck) (contracts.VoucherQuote, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	code := strings.ToUpper(in.Code)
	if _, used := f.redeemed[code]; used {
		return contracts.VoucherQuote{}, contracts.ErrVoucherUsed
	}
	if id, ok := f.gift[code]; ok {
		return contracts.VoucherQuote{Code: code, Type: contracts.VoucherGiftProduct, GiftProductID: &id, Discount: money.Zero(in.Subtotal.Currency)}, nil
	}
	if f.free[code] {
		return contracts.VoucherQuote{Code: code, Type: contracts.VoucherFreeDelivery, FreeDelivery: true, Discount: money.Zero(in.Subtotal.Currency)}, nil
	}
	bp, ok := f.percent[code]
	if !ok {
		return contracts.VoucherQuote{}, contracts.ErrVoucherNotFound
	}
	d, _ := in.Subtotal.Percent(bp)
	return contracts.VoucherQuote{Code: code, Type: contracts.VoucherPercentOff, Discount: d}, nil
}

func (f *fakeVouchers) Redeem(_ context.Context, _ uuid.UUID, code string, orderID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	code = strings.ToUpper(code)
	if by, used := f.redeemed[code]; used && by != orderID {
		return contracts.ErrVoucherUsed
	}
	f.redeemed[code] = orderID
	return nil
}

func (f *fakeVouchers) Release(_ context.Context, _ uuid.UUID, code string, orderID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	code = strings.ToUpper(code)
	if f.redeemed[code] == orderID {
		delete(f.redeemed, code)
	}
	return nil
}

func (f *fakeVouchers) isRedeemed(code string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.redeemed[strings.ToUpper(code)]
	return ok
}

// --- risk (presence only: shield verifies asynchronously) ------------------------------------

type fakeRisk struct{ contracts.Risk }
