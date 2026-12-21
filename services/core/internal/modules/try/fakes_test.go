package try_test

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/try"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Fakes embed the port interface and override only what try calls, so a provider adding methods never
// breaks this build (README: "How to build a module").

// --- catalog (stock) -------------------------------------------------------------------------------

type fakeCatalog struct {
	contracts.Catalog
	mu       sync.Mutex
	byID     map[uuid.UUID]contracts.Product
	bySKU    map[string]uuid.UUID
	quotes   map[uuid.UUID]contracts.Quote
	quoteErr error
	getErr   error
}

func newFakeCatalog() *fakeCatalog {
	return &fakeCatalog{byID: map[uuid.UUID]contracts.Product{}, bySKU: map[string]uuid.UUID{}, quotes: map[uuid.UUID]contracts.Quote{}}
}

func (c *fakeCatalog) add(sku, name string, priceMinor int64) contracts.Product {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := contracts.Product{ID: uuid.New(), SKU: sku, Name: name, NameBN: name + " (bn)", Unit: "pcs", BasePrice: money.BDT(priceMinor), Tracked: true, Active: true,
		Images: []string{"https://cdn.example.test/" + sku + ".jpg"}, Attributes: map[string]string{"color": "black"}, Type: contracts.ProductStockable}
	c.byID[p.ID] = p
	c.bySKU[sku] = p.ID
	return p
}

// addWithID registers a product under a given id (the seeder looks products up by SKU).
func (c *fakeCatalog) addWithID(id uuid.UUID, sku, name string, priceMinor int64) contracts.Product {
	p := c.add(sku, name, priceMinor)
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.byID, p.ID)
	p.ID = id
	c.byID[id] = p
	c.bySKU[sku] = id
	return p
}

func (c *fakeCatalog) archive(id uuid.UUID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.byID[id]
	p.Active = false
	c.byID[id] = p
}

func (c *fakeCatalog) remove(id uuid.UUID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.byID, id)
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
	if c.getErr != nil {
		return contracts.Product{}, c.getErr
	}
	p, ok := c.byID[id]
	if !ok {
		return contracts.Product{}, contracts.ErrProductNotFound
	}
	return p, nil
}

func (c *fakeCatalog) GetProductBySKU(_ context.Context, _ uuid.UUID, sku string) (contracts.Product, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.bySKU[sku]
	if !ok {
		return contracts.Product{}, contracts.ErrProductNotFound
	}
	return c.byID[id], nil
}

func (c *fakeCatalog) QuotePrice(_ context.Context, _ uuid.UUID, id uuid.UUID, at time.Time) (contracts.Quote, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.quoteErr != nil {
		return contracts.Quote{}, c.quoteErr
	}
	if q, ok := c.quotes[id]; ok {
		q.At = at
		return q, nil
	}
	p, ok := c.byID[id]
	if !ok {
		return contracts.Quote{}, contracts.ErrProductNotFound
	}
	return contracts.Quote{ProductID: id, Price: p.BasePrice, ListPrice: p.BasePrice, Rule: contracts.RuleBase, Available: p.Active, At: at}, nil
}

// --- links (checkout) ------------------------------------------------------------------------------

type fakeLinks struct {
	contracts.Links
	mu     sync.Mutex
	issued []contracts.LinkInput
	err    error
}

func (f *fakeLinks) IssueOrderLink(_ context.Context, _ uuid.UUID, in contracts.LinkInput) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", "", f.err
	}
	f.issued = append(f.issued, in)
	token := fmt.Sprintf("cart-token-%d", len(f.issued))
	return "https://shop.example.test/o/" + token, token, nil
}

func (f *fakeLinks) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.issued)
}

func (f *fakeLinks) last() contracts.LinkInput {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.issued[len(f.issued)-1]
}

// --- contacts (crm) --------------------------------------------------------------------------------

type fakeContacts struct {
	contracts.Contacts
	mu       sync.Mutex
	contacts map[uuid.UUID]contracts.Contact
	merged   map[uuid.UUID]uuid.UUID // merged-away id -> survivor
	byPhone  map[string]uuid.UUID
}

func newFakeContacts() *fakeContacts {
	return &fakeContacts{contacts: map[uuid.UUID]contracts.Contact{}, merged: map[uuid.UUID]uuid.UUID{}, byPhone: map[string]uuid.UUID{}}
}

func (f *fakeContacts) add(name, phone string) contracts.Contact {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := contracts.Contact{ID: uuid.New(), Name: name, Phone: phone}
	f.contacts[c.ID] = c
	f.byPhone[phone] = c.ID
	return c
}

func (f *fakeContacts) GetContact(_ context.Context, _, id uuid.UUID) (contracts.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if to, ok := f.merged[id]; ok {
		id = to
	}
	c, ok := f.contacts[id]
	if !ok {
		return contracts.Contact{}, contracts.ErrContactNotFound
	}
	return c, nil
}

func (f *fakeContacts) FindByPhone(_ context.Context, _ uuid.UUID, phone string) (contracts.Contact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.byPhone[phone]
	if !ok {
		return contracts.Contact{}, contracts.ErrContactNotFound
	}
	return f.contacts[id], nil
}

// --- the URL checker ---------------------------------------------------------------------------------

// fakeProber answers probes from a script: per URL a list of results consumed in order (the last one
// repeats); URLs without a script are fine.
type fakeProber struct {
	mu     sync.Mutex
	script map[string][]try.ProbeResult
	calls  []try.ProbeRequest
	// hook runs during a probe (outside the lock), the way a concurrent edit would land in production
	hook func(req try.ProbeRequest)
}

func newFakeProber() *fakeProber { return &fakeProber{script: map[string][]try.ProbeResult{}} }

func (p *fakeProber) on(url string, results ...try.ProbeResult) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.script[url] = results
}

func (p *fakeProber) Probe(_ context.Context, req try.ProbeRequest) try.ProbeResult {
	p.mu.Lock()
	hook := p.hook
	p.hook = nil // fires once
	p.mu.Unlock()
	if hook != nil {
		hook(req)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, req)
	if rs := p.script[req.URL]; len(rs) > 0 {
		r := rs[0]
		if len(rs) > 1 {
			p.script[req.URL] = rs[1:]
		}
		return r
	}
	size := int64(2_000_000)
	return try.ProbeResult{OK: true, Status: 200, ContentType: "model/gltf-binary", SizeBytes: &size}
}

func (p *fakeProber) probed() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, c := range p.calls {
		out = append(out, c.URL)
	}
	return out
}

func failed(reason string, status int, transient bool) try.ProbeResult {
	return try.ProbeResult{Reason: reason, Status: status, Transient: transient, Detail: "scripted: " + reason}
}
