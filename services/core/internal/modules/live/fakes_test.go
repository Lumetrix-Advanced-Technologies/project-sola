package live_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Fakes embed the port interface so providers adding methods never break this build; only the methods live
// calls are overridden.

// ---- catalog + inventory ----------------------------------------------------------------------

type fakeStock struct {
	contracts.Catalog
	mu       sync.Mutex
	clk      clock.Clock
	products map[uuid.UUID]contracts.Product
	variants map[uuid.UUID][]uuid.UUID
	onHand   map[uuid.UUID]int64
	res      map[string]*fakeRes
	preOrder map[uuid.UUID]bool
	calls    []string
}

type fakeRes struct {
	r       contracts.Reservation
	product uuid.UUID
	qty     int64
}

func newFakeStock(clk clock.Clock) *fakeStock {
	return &fakeStock{clk: clk, products: map[uuid.UUID]contracts.Product{}, variants: map[uuid.UUID][]uuid.UUID{},
		onHand: map[uuid.UUID]int64{}, res: map[string]*fakeRes{}, preOrder: map[uuid.UUID]bool{}}
}

func (f *fakeStock) add(code, sku, name string, priceTaka, stock int64) contracts.Product {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := contracts.Product{ID: uuid.New(), SKU: sku, Code: code, Codes: []string{code}, Name: name, NameBN: name + " (বাংলা)",
		Unit: "pcs", BasePrice: money.New(priceTaka*100, "BDT"), Tracked: true, Active: true}
	f.products[p.ID] = p
	f.onHand[p.ID] = stock
	return p
}

// addVariants adds a template with size variants (stock per size).
func (f *fakeStock) addVariants(code, sku, name string, priceTaka int64, sizes map[string]int64, order []string) (contracts.Product, map[string]contracts.Product) {
	t := f.add(code, sku, name, priceTaka, 0)
	f.mu.Lock()
	defer f.mu.Unlock()
	t.VariantCount = len(order)
	f.products[t.ID] = t
	out := map[string]contracts.Product{}
	for _, s := range order {
		v := contracts.Product{ID: uuid.New(), SKU: sku + "-" + s, Code: code + "-" + s, Name: name + " " + s, Unit: "pcs",
			BasePrice: t.BasePrice, Tracked: true, Active: true, ParentID: &t.ID, Attributes: map[string]string{"size": s}}
		f.products[v.ID] = v
		f.onHand[v.ID] = sizes[s]
		f.variants[t.ID] = append(f.variants[t.ID], v.ID)
		out[s] = v
	}
	return t, out
}

func (f *fakeStock) GetProduct(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.Product, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.products[id]
	if !ok {
		return p, contracts.ErrProductNotFound
	}
	return p, nil
}

func (f *fakeStock) GetProductBySKU(_ context.Context, _ uuid.UUID, sku string) (contracts.Product, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.products {
		if strings.EqualFold(p.SKU, sku) {
			return p, nil
		}
	}
	return contracts.Product{}, contracts.ErrProductNotFound
}

func (f *fakeStock) GetProductByCode(_ context.Context, _ uuid.UUID, code string) (contracts.Product, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, p := range f.products {
		if strings.EqualFold(p.Code, code) {
			return p, nil
		}
	}
	return contracts.Product{}, contracts.ErrProductNotFound
}

func (f *fakeStock) ListVariants(_ context.Context, _ uuid.UUID, id uuid.UUID) ([]contracts.Product, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []contracts.Product
	for _, v := range f.variants[id] {
		out = append(out, f.products[v])
	}
	return out, nil
}

func (f *fakeStock) QuotePrice(_ context.Context, _ uuid.UUID, id uuid.UUID, at time.Time) (contracts.Quote, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.products[id]
	if !ok {
		return contracts.Quote{}, contracts.ErrProductNotFound
	}
	return contracts.Quote{ProductID: id, Price: p.BasePrice, ListPrice: p.BasePrice, Rule: "base", Available: !f.preOrder[id],
		PreOrder: f.preOrder[id], At: at}, nil
}

// inventory (a separate value so it satisfies contracts.Inventory by embedding)
type fakeInventory struct {
	contracts.Inventory
	s *fakeStock
}

func (f *fakeStock) reservedLocked(id uuid.UUID) int64 {
	var n int64
	for _, r := range f.res {
		if r.product == id && r.r.Status == contracts.ReservationActive {
			n += r.qty
		}
	}
	return n
}

func (fi fakeInventory) Reserve(_ context.Context, _ uuid.UUID, req contracts.ReserveRequest) (contracts.Reservation, error) {
	f := fi.s
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "reserve:"+req.Ref)
	if cur, ok := f.res[req.Ref]; ok && cur.r.Status == contracts.ReservationActive {
		return cur.r, nil
	}
	if len(req.Lines) != 1 {
		return contracts.Reservation{}, apperr.Invalid("one line only in the fake")
	}
	l := req.Lines[0]
	p, ok := f.products[l.ProductID]
	if !ok {
		return contracts.Reservation{}, contracts.ErrProductNotFound
	}
	if p.VariantCount > 0 {
		return contracts.Reservation{}, contracts.ErrVariantRequired
	}
	n := l.Qty.Whole()
	if f.onHand[l.ProductID]-f.reservedLocked(l.ProductID) < n {
		return contracts.Reservation{}, contracts.ErrInsufficientStock
	}
	r := contracts.Reservation{ID: uuid.New(), Ref: req.Ref, Status: contracts.ReservationActive, CreatedAt: f.clk.Now(),
		Lines: []contracts.ReservedLine{{ProductID: l.ProductID, WarehouseID: uuid.Nil, Qty: l.Qty}}}
	if req.TTL > 0 {
		t := f.clk.Now().Add(req.TTL)
		r.ExpiresAt = &t
	}
	f.res[req.Ref] = &fakeRes{r: r, product: l.ProductID, qty: n}
	return r, nil
}

func (fi fakeInventory) Release(_ context.Context, _ uuid.UUID, ref string) error {
	f := fi.s
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "release:"+ref)
	r, ok := f.res[ref]
	if !ok {
		return contracts.ErrReservationNotFound
	}
	switch r.r.Status {
	case contracts.ReservationCommitted:
		return contracts.ErrReservationNotActive
	case contracts.ReservationActive:
		r.r.Status = contracts.ReservationReleased
	}
	return nil
}

// ExpireReservation implements contracts.ReservationExpirer as stock does: an active reservation ends expired.
func (fi fakeInventory) ExpireReservation(_ context.Context, _ uuid.UUID, ref string) error {
	f := fi.s
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "expire:"+ref)
	r, ok := f.res[ref]
	if !ok {
		return contracts.ErrReservationNotFound
	}
	switch r.r.Status {
	case contracts.ReservationCommitted:
		return contracts.ErrReservationNotActive
	case contracts.ReservationActive:
		r.r.Status = contracts.ReservationExpired
	}
	return nil
}

func (fi fakeInventory) Commit(_ context.Context, _ uuid.UUID, ref string) error {
	f := fi.s
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.res[ref]
	if !ok {
		return contracts.ErrReservationNotFound
	}
	r.r.Status = contracts.ReservationCommitted
	f.onHand[r.product] -= r.qty
	return nil
}

func (fi fakeInventory) Available(_ context.Context, _ uuid.UUID, id uuid.UUID, _ *uuid.UUID) (qty.Qty, error) {
	f := fi.s
	f.mu.Lock()
	defer f.mu.Unlock()
	return qty.Int(f.onHand[id] - f.reservedLocked(id)), nil
}

func (fi fakeInventory) GetReservation(_ context.Context, _ uuid.UUID, ref string) (contracts.Reservation, error) {
	f := fi.s
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.res[ref]
	if !ok {
		return contracts.Reservation{}, contracts.ErrReservationNotFound
	}
	return r.r, nil
}

func (f *fakeStock) reservation(ref string) (contracts.Reservation, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.res[ref]
	if !ok {
		return contracts.Reservation{}, false
	}
	return r.r, true
}

// callsFor returns the inventory calls made for ref ("reserve:", "release:", "expire:"), oldest first.
func (f *fakeStock) callsFor(ref string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if strings.HasSuffix(c, ":"+ref) {
			out = append(out, strings.TrimSuffix(c, ":"+ref))
		}
	}
	return out
}

func (f *fakeStock) available(id uuid.UUID) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.onHand[id] - f.reservedLocked(id)
}

// ---- crm --------------------------------------------------------------------------------------

type fakeContacts struct {
	contracts.Contacts
	mu      sync.Mutex
	byExt   map[string]contracts.Contact
	byPhone map[string]contracts.Contact
	blocked map[string]bool
	fail    bool
}

func newFakeContacts() *fakeContacts {
	return &fakeContacts{byExt: map[string]contracts.Contact{}, byPhone: map[string]contracts.Contact{}, blocked: map[string]bool{}}
}

func (f *fakeContacts) UpsertByChannelIdentity(_ context.Context, _ uuid.UUID, ch contracts.Channel, ext string, p contracts.Profile) (contracts.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return contracts.Contact{}, apperr.Unavailable("crm_down", "crm down")
	}
	k := string(ch) + "|" + ext
	c, ok := f.byExt[k]
	if !ok {
		c = contracts.Contact{ID: uuid.NewSHA1(uuid.NameSpaceURL, []byte(k)), Name: p.Name,
			Identities: []contracts.ChannelIdentity{{Channel: ch, ExternalID: ext}}}
	}
	c.Blocked = f.blocked[ext]
	f.byExt[k] = c
	return c, nil
}

// TagContact records tags by contact id (simulated viewers get "sandbox").
func (f *fakeContacts) TagContact(_ context.Context, _ uuid.UUID, id uuid.UUID, add, _ []string) (contracts.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, c := range f.byExt {
		if c.ID == id {
			for _, t := range add {
				if !slices.Contains(c.Tags, t) {
					c.Tags = append(c.Tags, t)
				}
			}
			f.byExt[k] = c
			return c, nil
		}
	}
	return contracts.Contact{}, contracts.ErrContactNotFound
}

func (f *fakeContacts) tagsOf(ext string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, c := range f.byExt {
		if strings.HasSuffix(k, "|"+ext) {
			return c.Tags
		}
	}
	return nil
}

func (f *fakeContacts) FindByPhone(_ context.Context, _ uuid.UUID, phone string) (contracts.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.byPhone[phone]
	if !ok {
		return c, contracts.ErrContactNotFound
	}
	return c, nil
}

// ---- checkout links ---------------------------------------------------------------------------

type fakeLinks struct {
	contracts.Links
	mu      sync.Mutex
	issued  []contracts.LinkInput
	byToken map[string]contracts.LinkInfo
	revoked []contracts.LinkRef
	fail    bool
}

func newFakeLinks() *fakeLinks { return &fakeLinks{byToken: map[string]contracts.LinkInfo{}} }

func (f *fakeLinks) IssueOrderLink(_ context.Context, tenantID uuid.UUID, in contracts.LinkInput) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return "", "", apperr.Unavailable("checkout_down", "checkout down")
	}
	f.issued = append(f.issued, in)
	token := fmt.Sprintf("tok%04d", len(f.issued))
	f.byToken[token] = contracts.LinkInfo{ID: uuid.New(), TenantID: tenantID, Purpose: in.Purpose, ReservationRef: in.ReservationRef,
		LiveSessionID: in.LiveSessionID, ContactID: in.ContactID}
	return "https://pay.test/c/" + token, token, nil
}

func (f *fakeLinks) ResolveLink(_ context.Context, token string) (contracts.LinkInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	li, ok := f.byToken[token]
	if !ok {
		return li, apperr.NotFound("link", token)
	}
	return li, nil
}

func (f *fakeLinks) RevokeLinksFor(_ context.Context, _ uuid.UUID, ref contracts.LinkRef, _ string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revoked = append(f.revoked, ref)
	return 1, nil
}

// ---- closer messenger -------------------------------------------------------------------------

type sentReply struct {
	Kind      string // private | dm | public
	CommentID string
	ContactID *uuid.UUID
	Msg       contracts.Message
}

type fakeMessenger struct {
	contracts.Messenger
	mu   sync.Mutex
	sent []sentReply
	fail error
}

func (f *fakeMessenger) ReplyToComment(_ context.Context, _ uuid.UUID, _ contracts.Channel, commentID string, contactID *uuid.UUID, msg contracts.Message) (contracts.SentMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return contracts.SentMessage{}, f.fail
	}
	f.sent = append(f.sent, sentReply{Kind: "private", CommentID: commentID, ContactID: contactID, Msg: msg})
	return contracts.SentMessage{MessageID: uuid.NewString(), SentAt: time.Now().UTC()}, nil
}

func (f *fakeMessenger) SendToContact(_ context.Context, _ uuid.UUID, contactID uuid.UUID, _ contracts.Channel, msg contracts.Message) (contracts.SentMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := contactID
	f.sent = append(f.sent, sentReply{Kind: "dm", ContactID: &id, Msg: msg})
	return contracts.SentMessage{MessageID: uuid.NewString(), SentAt: time.Now().UTC()}, nil
}

func (f *fakeMessenger) replies() []sentReply {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentReply(nil), f.sent...)
}

// publicMessenger also answers publicly (the optional capability live type-asserts).
type publicMessenger struct {
	*fakeMessenger
}

func (p publicMessenger) PublicReplyToComment(_ context.Context, _ uuid.UUID, _ contracts.Channel, commentID string, msg contracts.Message) (contracts.SentMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, sentReply{Kind: "public", CommentID: commentID, Msg: msg})
	return contracts.SentMessage{MessageID: uuid.NewString()}, nil
}

// ---- sales orders -----------------------------------------------------------------------------

type fakeOrders struct {
	contracts.Orders
	mu     sync.Mutex
	orders map[uuid.UUID]contracts.OrderSnapshot
}

func newFakeOrders() *fakeOrders { return &fakeOrders{orders: map[uuid.UUID]contracts.OrderSnapshot{}} }

func (f *fakeOrders) put(o contracts.OrderSnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.orders[o.ID] = o
}

func (f *fakeOrders) GetOrder(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.OrderSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orders[id]
	if !ok {
		return o, contracts.ErrOrderNotFound
	}
	return o, nil
}

func (f *fakeOrders) ListOrdersByContact(_ context.Context, _ uuid.UUID, contactID uuid.UUID, _ int) ([]contracts.OrderSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []contracts.OrderSnapshot
	for _, o := range f.orders {
		if o.ContactID != nil && *o.ContactID == contactID {
			out = append(out, o)
		}
	}
	return out, nil
}

// syncRecorder is a ResponseRecorder safe to read while a streaming handler writes in another goroutine.
type syncRecorder struct {
	*httptest.ResponseRecorder
	mu sync.Mutex
}

func (s *syncRecorder) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ResponseRecorder.Write(b)
}

func (s *syncRecorder) Flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ResponseRecorder.Flush()
}

func (s *syncRecorder) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Body.String()
}

func mustQty(t testing.TB, s string) qty.Qty {
	t.Helper()
	q, err := qty.Parse(s)
	must.NoErr(t, err)
	return q
}
