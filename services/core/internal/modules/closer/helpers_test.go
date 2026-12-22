package closer_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// --- fakes (embed the port interfaces so providers adding methods never break this build) -------

var winterCat = uuid.MustParse("0b1a0000-0000-4000-8000-0000000000a7")

type fakeCatalog struct {
	contracts.Catalog
	mu       sync.Mutex
	products map[uuid.UUID]contracts.Product
	prices   map[uuid.UUID]int64
	order    []uuid.UUID
}

func newFakeCatalog() *fakeCatalog {
	c := &fakeCatalog{products: map[uuid.UUID]contracts.Product{}, prices: map[uuid.UUID]int64{}}
	hoodie := c.add(contracts.Product{Code: "A2", SKU: "DT-HOOD-001", Name: "Fleece Hoodie", NameBN: "ফ্লিস হুডি", Category: "Winter Wear",
		CategoryID: &winterCat, Type: contracts.ProductStockable, Description: "Warm brushed fleece."}, 185000)
	for _, v := range [][2]string{{"M", "Black"}, {"L", "Black"}, {"XL", "Black"}, {"M", "Maroon"}} {
		pid := hoodie
		c.add(contracts.Product{Code: "A2-" + v[0] + "-" + strings.ToUpper(v[1][:3]), SKU: "DT-HOOD-001-" + v[0] + "-" + strings.ToUpper(v[1]),
			Name: "Fleece Hoodie (" + v[0] + ", " + v[1] + ")", ParentID: &pid, Type: contracts.ProductStockable,
			Attributes: map[string]string{"size": v[0], "color": v[1]}}, 185000)
	}
	c.mu.Lock()
	p := c.products[hoodie]
	p.VariantCount = 4
	c.products[hoodie] = p
	c.mu.Unlock()
	c.add(contracts.Product{Code: "A6", SKU: "DT-PNJ-001", Name: "Eid Cotton Panjabi", Category: "Panjabi", Type: contracts.ProductStockable}, 245000)
	c.add(contracts.Product{Code: "A21", SKU: "DT-RAIN-001", Name: "Monsoon Raincoat", Category: "Rainwear", Type: contracts.ProductStockable}, 120000)
	// more of the demo catalog (seed transcripts)
	c.add(contracts.Product{Code: "A3", SKU: "DT-JKT-001", Name: "Puffer Jacket", Category: "Winter Wear", CategoryID: &winterCat, Type: contracts.ProductStockable}, 345000)
	c.add(contracts.Product{Code: "A8", SKU: "DT-SHW-001", Name: "Wedding Sherwani", Category: "Panjabi", Type: contracts.ProductStockable}, 1250000)
	c.add(contracts.Product{Code: "A11", SKU: "DT-SAR-002", Name: "Puja Special Jamdani Saree", Category: "Saree", Type: contracts.ProductStockable}, 750000)
	c.add(contracts.Product{Code: "A15", SKU: "DT-HJB-001", Name: "Jersey Hijab", Category: "Hijab", Type: contracts.ProductStockable}, 29900)
	return c
}

func (c *fakeCatalog) add(p contracts.Product, price int64) uuid.UUID {
	c.mu.Lock()
	defer c.mu.Unlock()
	p.ID = ids.New()
	p.Active = true
	if p.Code != "" {
		p.Codes = []string{p.Code}
	}
	c.products[p.ID] = p
	c.prices[p.ID] = price
	c.order = append(c.order, p.ID)
	return p.ID
}

func (c *fakeCatalog) byCode(code string) contracts.Product {
	p, err := c.GetProductByCode(context.Background(), uuid.Nil, code)
	if err != nil {
		panic(err)
	}
	return p
}

func (c *fakeCatalog) setPrice(code string, minor int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, p := range c.products {
		if strings.EqualFold(p.Code, code) || (p.ParentID != nil && strings.EqualFold(c.products[*p.ParentID].Code, code)) {
			c.prices[id] = minor
		}
	}
}

func (c *fakeCatalog) GetProduct(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.Product, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.products[id]
	if !ok {
		return p, contracts.ErrProductNotFound
	}
	return p, nil
}

func (c *fakeCatalog) GetProductByCode(_ context.Context, _ uuid.UUID, code string) (contracts.Product, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range c.order {
		if strings.EqualFold(c.products[id].Code, code) {
			return c.products[id], nil
		}
	}
	return contracts.Product{}, contracts.ErrProductNotFound
}

func (c *fakeCatalog) SearchProducts(_ context.Context, _ uuid.UUID, q string, limit int) ([]contracts.Product, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []contracts.Product
	for _, id := range c.order {
		p := c.products[id]
		if p.ParentID != nil {
			continue
		}
		match := q == ""
		for _, w := range strings.Fields(strings.ToLower(q)) {
			if strings.Contains(strings.ToLower(p.Name), w) {
				match = true
			}
		}
		if match {
			out = append(out, p)
		}
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (c *fakeCatalog) ListVariants(_ context.Context, _ uuid.UUID, parent uuid.UUID) ([]contracts.Product, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []contracts.Product
	for _, id := range c.order {
		if p := c.products[id]; p.ParentID != nil && *p.ParentID == parent {
			out = append(out, p)
		}
	}
	return out, nil
}

func (c *fakeCatalog) QuotePrice(_ context.Context, _ uuid.UUID, id uuid.UUID, at time.Time) (contracts.Quote, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.prices[id]
	if !ok {
		return contracts.Quote{}, contracts.ErrProductNotFound
	}
	return contracts.Quote{ProductID: id, Price: money.BDT(p), ListPrice: money.BDT(p), Rule: contracts.RuleBase, Available: true, At: at}, nil
}

type fakeInventory struct {
	contracts.Inventory
	mu  sync.Mutex
	out map[uuid.UUID]bool
}

func (f *fakeInventory) Available(_ context.Context, _ uuid.UUID, id uuid.UUID, _ *uuid.UUID) (qty.Qty, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.out[id] {
		return qty.Int(0), nil
	}
	return qty.Int(25), nil
}

type fakeContacts struct {
	contracts.Contacts
	mu    sync.Mutex
	byID  map[uuid.UUID]contracts.Contact
	byKey map[string]uuid.UUID
}

func newFakeContacts() *fakeContacts {
	return &fakeContacts{byID: map[uuid.UUID]contracts.Contact{}, byKey: map[string]uuid.UUID{}}
}

func (f *fakeContacts) UpsertByChannelIdentity(_ context.Context, _ uuid.UUID, ch contracts.Channel, ext string, p contracts.Profile) (contracts.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := string(ch) + ":" + ext
	if id, ok := f.byKey[key]; ok {
		return f.byID[id], nil
	}
	c := contracts.Contact{ID: ids.New(), Name: p.Name, Phone: p.Phone, Identities: []contracts.ChannelIdentity{{Channel: ch, ExternalID: ext}},
		Tags: []string{}}
	f.byID[c.ID], f.byKey[key] = c, c.ID
	if c.Phone != "" {
		f.byKey["phone:"+c.Phone] = c.ID
	}
	return c, nil
}

func (f *fakeContacts) UpsertByPhone(_ context.Context, _ uuid.UUID, in contracts.UpsertContactInput) (contracts.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, err := contracts.NormalizePhone(in.Phone)
	if err != nil {
		return contracts.Contact{}, err
	}
	if id, ok := f.byKey["phone:"+p]; ok {
		c := f.byID[id]
		if c.Name == "" {
			c.Name = in.Name
		}
		f.byID[id] = c
		return c, nil
	}
	c := contracts.Contact{ID: ids.New(), Name: in.Name, Phone: p, DefaultAddress: in.Address, Tags: []string{}}
	f.byID[c.ID], f.byKey["phone:"+p] = c, c.ID
	return c, nil
}

func (f *fakeContacts) GetContact(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.byID[id]
	if !ok {
		return c, contracts.ErrContactNotFound
	}
	return c, nil
}

func (f *fakeContacts) FindByPhone(_ context.Context, _ uuid.UUID, phone string) (contracts.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, err := contracts.NormalizePhone(phone)
	if err != nil {
		return contracts.Contact{}, err
	}
	if id, ok := f.byKey["phone:"+p]; ok {
		return f.byID[id], nil
	}
	return contracts.Contact{}, contracts.ErrContactNotFound
}

func (f *fakeContacts) TagContact(_ context.Context, _ uuid.UUID, id uuid.UUID, add, _ []string) (contracts.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.byID[id]
	c.Tags = append(c.Tags, add...)
	f.byID[id] = c
	return c, nil
}

func (f *fakeContacts) put(c contracts.Contact) contracts.Contact {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c.ID == uuid.Nil {
		c.ID = ids.New()
	}
	f.byID[c.ID] = c
	for _, x := range c.Identities {
		f.byKey[string(x.Channel)+":"+x.ExternalID] = c.ID
	}
	if c.Phone != "" {
		f.byKey["phone:"+c.Phone] = c.ID
	}
	return c
}

func (f *fakeContacts) update(id uuid.UUID, fn func(c *contracts.Contact)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.byID[id]
	fn(&c)
	f.byID[id] = c
}

type createCall struct {
	In   contracts.CreateOrderInput
	Opts contracts.CreateOrderOptions
}

type fakeOrders struct {
	contracts.Orders
	cat     *fakeCatalog
	mu      sync.Mutex
	orders  map[uuid.UUID]*contracts.OrderSnapshot
	byKey   map[string]uuid.UUID
	creates []createCall
	seq     int
	created int
	fail    error
}

func newFakeOrders(cat *fakeCatalog) *fakeOrders {
	return &fakeOrders{cat: cat, orders: map[uuid.UUID]*contracts.OrderSnapshot{}, byKey: map[string]uuid.UUID{}}
}

func (f *fakeOrders) price(in contracts.CreateOrderInput) (contracts.OrderSnapshot, error) {
	o := contracts.OrderSnapshot{Channel: in.Channel, ContactID: in.ContactID, Customer: in.Customer, ShippingAddress: in.ShippingAddress,
		Currency: "BDT", PaymentMethod: "cod", Source: in.Source, Status: contracts.StatusDraft}
	var sub int64
	for _, l := range in.Lines {
		p, err := f.cat.GetProduct(context.Background(), uuid.Nil, l.ProductID)
		if err != nil {
			return o, apperr.Unprocessable("product_unavailable", "unknown product")
		}
		q, _ := f.cat.QuotePrice(context.Background(), uuid.Nil, l.ProductID, time.Now())
		line := q.Price.Minor * l.Qty.Whole()
		sub += line
		o.Lines = append(o.Lines, contracts.OrderLine{Line: contracts.Line{ProductID: l.ProductID, SKU: p.SKU, Name: p.Name, Qty: l.Qty,
			UnitPrice: q.Price}, LineTotal: money.BDT(line)})
	}
	o.Totals = contracts.OrderTotals{Subtotal: money.BDT(sub), Delivery: money.BDT(6000), Total: money.BDT(sub + 6000), Due: money.BDT(sub + 6000)}
	return o, nil
}

func (f *fakeOrders) QuoteOrder(_ context.Context, _ uuid.UUID, in contracts.CreateOrderInput, _ contracts.CreateOrderOptions) (contracts.OrderSnapshot, error) {
	return f.price(in)
}

func (f *fakeOrders) CreateOrderWith(_ context.Context, _ uuid.UUID, in contracts.CreateOrderInput, opts contracts.CreateOrderOptions) (contracts.OrderSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return contracts.OrderSnapshot{}, f.fail
	}
	if id, ok := f.byKey[in.IdempotencyKey]; ok && in.IdempotencyKey != "" {
		return *f.orders[id], nil
	}
	o, err := f.price(in)
	if err != nil {
		return o, err
	}
	f.seq++
	f.created++
	o.ID, o.Number, o.Status = ids.New(), fmt.Sprintf("SO-2026-%06d", f.created), contracts.StatusPendingVerification
	o.CreatedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(f.seq) * time.Hour)
	f.orders[o.ID] = &o
	f.byKey[in.IdempotencyKey] = o.ID
	f.creates = append(f.creates, createCall{in, opts})
	return o, nil
}

func (f *fakeOrders) put(o contracts.OrderSnapshot) contracts.OrderSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	if o.ID == uuid.Nil {
		o.ID = ids.New()
	}
	if o.CreatedAt.IsZero() {
		f.seq++
		o.CreatedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(f.seq) * time.Hour)
	}
	c := o
	f.orders[o.ID] = &c
	return c
}

func (f *fakeOrders) GetOrder(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.OrderSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orders[id]
	if !ok {
		return contracts.OrderSnapshot{}, contracts.ErrOrderNotFound
	}
	return *o, nil
}

func (f *fakeOrders) GetOrderByNumber(_ context.Context, _ uuid.UUID, n string) (contracts.OrderSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, o := range f.orders {
		if strings.EqualFold(o.Number, n) {
			return *o, nil
		}
	}
	return contracts.OrderSnapshot{}, contracts.ErrOrderNotFound
}

func (f *fakeOrders) ListOrdersByContact(_ context.Context, _ uuid.UUID, contactID uuid.UUID, _ int) ([]contracts.OrderSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []contracts.OrderSnapshot
	for _, o := range f.orders {
		if o.ContactID != nil && *o.ContactID == contactID {
			out = append(out, *o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) }) // newest first, like sales
	return out, nil
}

func (f *fakeOrders) Transition(_ context.Context, _ uuid.UUID, id uuid.UUID, to contracts.OrderStatus, reason string) (contracts.OrderSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.orders[id]
	if !ok {
		return contracts.OrderSnapshot{}, contracts.ErrOrderNotFound
	}
	if to == contracts.StatusCancelled && !o.Status.PreDispatch() {
		return *o, apperr.Unprocessable("invalid_transition", "cannot cancel after dispatch")
	}
	o.Status, o.Notes = to, reason
	return *o, nil
}

type fakeLinks struct {
	contracts.Links
	mu     sync.Mutex
	issued []contracts.LinkInput
}

func (f *fakeLinks) IssueOrderLink(_ context.Context, _ uuid.UUID, in contracts.LinkInput) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issued = append(f.issued, in)
	return fmt.Sprintf("https://shop.test/o/tok%d", len(f.issued)), "tok", nil
}

// --- harness --------------------------------------------------------------------------------------

type harness struct {
	env      *testkit.Env
	mod      module.Module
	cat      *fakeCatalog
	inv      *fakeInventory
	contacts *fakeContacts
	orders   *fakeOrders
	links    *fakeLinks
	ctx      context.Context
}

func newHarness(t *testing.T, opts ...testkit.Option) *harness {
	t.Helper()
	mod := closer.New()
	env := testkit.NewWith(t, []module.Module{mod}, opts)
	cat := newFakeCatalog()
	h := &harness{env: env, mod: mod, cat: cat, inv: &fakeInventory{out: map[uuid.UUID]bool{}}, contacts: newFakeContacts(),
		orders: newFakeOrders(cat), links: &fakeLinks{}, ctx: context.Background()}
	ports.Replace[contracts.Catalog](env.Deps.Ports, h.cat)
	ports.Replace[contracts.Inventory](env.Deps.Ports, h.inv)
	ports.Replace[contracts.Contacts](env.Deps.Ports, h.contacts)
	ports.Replace[contracts.Orders](env.Deps.Ports, h.orders)
	ports.Replace[contracts.Links](env.Deps.Ports, h.links)
	// business hours off: the tests do not depend on the wall clock in Dhaka
	h.setSettings(t, map[string]any{"business_hours": map[string]any{"enabled": false}})
	return h
}

func (h *harness) setSettings(t *testing.T, values map[string]any) {
	t.Helper()
	tid := h.env.Tenant
	cur, err := h.env.Deps.Settings.Get(h.ctx, &tid, "closer")
	if err != nil {
		t.Fatalf("get settings: %v", err)
	}
	merged := map[string]any{}
	for k, v := range cur {
		merged[k] = v
	}
	for k, v := range values {
		merged[k] = v
	}
	if _, err := h.env.Deps.Settings.Set(h.ctx, &tid, "closer", merged, "test"); err != nil {
		t.Fatalf("set settings: %v", err)
	}
}

// setMetaApp puts Owletly's Meta app in the integrations hub, as the server environment does (OWLETLY_META_APP_ID,
// _APP_SECRET, _VERIFY_TOKEN; D-1676): the one place closer reads the secret and the verify token from.
func (h *harness) setMetaApp(t *testing.T, appID, appSecret, verifyToken string) {
	t.Helper()
	h.env.Deps.Integr.SetPlatformCredentials(config.PlatformCredentials{Meta: config.MetaApp{AppID: appID, AppSecret: appSecret, VerifyToken: verifyToken}})
}

func (h *harness) setGlobalSettings(t *testing.T, values map[string]any) {
	t.Helper()
	if _, err := h.env.Deps.Settings.Set(h.ctx, nil, "closer", values, "test"); err != nil {
		t.Fatalf("set global settings: %v", err)
	}
}

func (h *harness) sandbox(t *testing.T, ch, user, text string, extra ...map[string]any) closer.TurnResult {
	t.Helper()
	body := map[string]any{"channel": ch, "external_user_id": user, "text": text}
	for _, e := range extra {
		for k, v := range e {
			body[k] = v
		}
	}
	rec := h.env.Do(t, "POST", "/v1/closer/sandbox/messages", h.env.Token(t, "sales"), body)
	testkit.Status(t, rec, 200)
	return testkit.JSON[closer.TurnResult](t, rec)
}

func reply(t *testing.T, r closer.TurnResult) closer.Message {
	t.Helper()
	if len(r.Replies) == 0 {
		t.Fatalf("no reply (skipped=%q)", r.Skipped)
	}
	return r.Replies[len(r.Replies)-1]
}

// outboxEvents returns the data of every outbox event of type typ (any tenant).
func (h *harness) outboxEvents(t *testing.T, typ string) []map[string]any {
	t.Helper()
	var out []map[string]any
	err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `SELECT data FROM platform.outbox WHERE type = $1 ORDER BY occurred_at, id`, typ)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("outbox: %v", err)
	}
	return out
}

// publish delivers an event of another module to closer's subscriptions (outbox → Drain).
func (h *harness) publish(t *testing.T, typ string, data any) {
	t.Helper()
	evt, err := events.New(h.env.Tenant, typ, "test", data)
	if err != nil {
		t.Fatal(err)
	}
	evt.Source = strings.SplitN(typ, ".", 2)[0]
	if err := h.env.DB.InTenantTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error { return h.env.Deps.Bus.PublishTx(h.ctx, tx, evt) }); err != nil {
		t.Fatal(err)
	}
	h.env.Drain(t)
}

func (h *harness) action(t *testing.T, key string, input any) (any, error) {
	t.Helper()
	raw, _ := json.Marshal(input)
	tid := h.env.Tenant
	return h.mod.(module.ActionRunner).RunAction(h.ctx, module.ActionCall{Key: key, TenantID: &tid, Input: raw, Confirm: true})
}

func (h *harness) conversation(t *testing.T, id uuid.UUID) closer.Conversation {
	t.Helper()
	rec := h.env.Do(t, "GET", "/v1/closer/conversations/"+id.String(), h.env.Token(t, "viewer"), nil)
	testkit.Status(t, rec, 200)
	return testkit.JSON[closer.Conversation](t, rec)
}

func (h *harness) messages(t *testing.T, id uuid.UUID) []closer.Message {
	t.Helper()
	rec := h.env.Do(t, "GET", "/v1/closer/conversations/"+id.String()+"/messages?limit=200", h.env.Token(t, "viewer"), nil)
	testkit.Status(t, rec, 200)
	return testkit.JSON[struct {
		Data []closer.Message `json:"data"`
	}](t, rec).Data
}

func contains(s string, subs ...string) bool {
	for _, x := range subs {
		if !strings.Contains(s, x) {
			return false
		}
	}
	return true
}

func moneyBDT(minor int64) money.Amount { return money.BDT(minor) }
