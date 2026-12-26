package testkit

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
)

// Catalog is an in-memory contracts.Catalog (stock's port, without stock) for module tests: products by id, explicit
// quotes, and each product's base price quoted otherwise. A module's fake embeds it and adds its own oddities; the
// methods it leaves out answer as the nil contracts.Catalog does (a panic: the test called what it never set up).
type Catalog struct {
	contracts.Catalog
	Mu       sync.Mutex
	Products map[uuid.UUID]contracts.Product
	Quotes   map[uuid.UUID]contracts.Quote // explicit quotes (seasonal, hidden, pre-order …)
}

// NewCatalog is an empty Catalog.
func NewCatalog() *Catalog {
	return &Catalog{Products: map[uuid.UUID]contracts.Product{}, Quotes: map[uuid.UUID]contracts.Quote{}}
}

// Put stores p, with a new id when it has none: the product as stored.
func (c *Catalog) Put(p contracts.Product) contracts.Product {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	if p.ID == uuid.Nil {
		p.ID = uuid.New()
	}
	c.Products[p.ID] = p
	return p
}

// Update changes product id with fn: the product as stored.
func (c *Catalog) Update(id uuid.UUID, fn func(p *contracts.Product)) contracts.Product {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	p := c.Products[id]
	fn(&p)
	c.Products[id] = p
	return p
}

// AddVariants makes tpl a template with one variant per size (stock models variants as products with a ParentID):
// add(sku, name) creates each, named and coded after tpl and its size. It returns tpl and the variants.
func (c *Catalog) AddVariants(tpl contracts.Product, add func(sku, name string) contracts.Product, sizes ...string) (contracts.Product, []contracts.Product) {
	var vs []contracts.Product
	for _, sz := range sizes {
		v := add(tpl.SKU+"-"+sz, tpl.Name+" "+sz)
		vs = append(vs, c.Update(v.ID, func(p *contracts.Product) { p.ParentID, p.Attributes = &tpl.ID, map[string]string{"size": sz} }))
	}
	return c.Update(tpl.ID, func(p *contracts.Product) { p.VariantCount = len(vs) }), vs
}

// SetQuote makes q product id's quote.
func (c *Catalog) SetQuote(id uuid.UUID, q contracts.Quote) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	q.ProductID = id
	c.Quotes[id] = q
}

// GetProduct implements contracts.Catalog.
func (c *Catalog) GetProduct(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.Product, error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	p, ok := c.Products[id]
	if !ok {
		return contracts.Product{}, contracts.ErrProductNotFound
	}
	return p, nil
}

// QuotePrice implements contracts.Catalog: the product's explicit quote at at, else its base price, available.
func (c *Catalog) QuotePrice(_ context.Context, _ uuid.UUID, id uuid.UUID, at time.Time) (contracts.Quote, error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	p, ok := c.Products[id]
	if !ok {
		return contracts.Quote{}, contracts.ErrProductNotFound
	}
	if q, ok := c.Quotes[id]; ok {
		q.At = at
		return q, nil
	}
	return contracts.Quote{ProductID: id, Price: p.BasePrice, ListPrice: p.BasePrice, Rule: contracts.RuleBase, Available: true, At: at}, nil
}

// ListVariants implements contracts.Catalog: the products whose parent is id, in no particular order.
func (c *Catalog) ListVariants(_ context.Context, _ uuid.UUID, id uuid.UUID) ([]contracts.Product, error) {
	c.Mu.Lock()
	defer c.Mu.Unlock()
	var out []contracts.Product
	for _, p := range c.Products {
		if p.ParentID != nil && *p.ParentID == id {
			out = append(out, p)
		}
	}
	return out, nil
}
