package commerce

import (
	"cmp"
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- provider view ----------------------------------------------------------------------------------------------

// Provider returns the connection's view of platform (simulator mode resolves every platform here).
func (s *Simulator) Provider(platform string, cfg Config) (Provider, error) {
	p, ok := profiles[platform]
	if !ok {
		return nil, ikit.NotConfigured("commerce."+platform, "unknown platform")
	}
	acct, err := s.parseAccess(platform, cfg.Grant.AccessToken)
	if err != nil && !strings.Contains(cfg.Grant.AccessToken, ".") {
		return nil, err // not a simulator token at all
	}
	if acct == "" { // expired: keep the account so calls answer ErrUnauthorized (connect refreshes)
		if f := strings.Split(cfg.Grant.AccessToken, "."); len(f) == 5 {
			acct = f[2]
		}
	}
	if acct != "" {
		seen := SimConfigSeen{Region: cfg.Region, At: s.now()}
		if len(cfg.Settings) > 0 {
			seen.Settings = map[string]string{}
			for k, v := range cfg.Settings {
				seen.Settings[k] = v
			}
		}
		s.mu.Lock()
		s.configs[key(platform, acct)] = seen
		s.mu.Unlock()
	}
	return &simProvider{s: s, profile: p, acct: acct, token: cfg.Grant.AccessToken}, nil
}

// ConfigSeen returns the last Config (settings and region, never secrets) a provider of platform/account was built
// with.
func (s *Simulator) ConfigSeen(platform, account string) (SimConfigSeen, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.configs[key(platform, account)]
	return c, ok
}

// APIKey issues a non-expiring simulated account API key for a new account on platform (the paste flow of
// platforms whose Profile.APIKeyPaste is set). It returns the key and the account id.
func (s *Simulator) APIKey(platform, name, currency string) (string, string, error) {
	p, ok := profiles[platform]
	if !ok || !p.APIKeyPaste {
		return "", "", fmt.Errorf("%s has no account API keys", platform)
	}
	if currency == "" {
		currency = "USD"
	}
	id := newAccountID(platform, currency)
	e := "0"
	tok := "simtok." + platform + "." + id + "." + e + "." + s.sig("access", platform, id, e)
	s.mu.Lock()
	s.account(platform, id, name, "")
	s.mu.Unlock()
	return tok, id, nil
}

type simProvider struct {
	s       *Simulator
	profile Profile
	acct    string
	token   string
}

func (p *simProvider) Platform() string           { return p.profile.Platform }
func (p *simProvider) Capabilities() Capabilities { return p.profile.Capabilities }

// begin validates the token and capability, applies throttling / injected failures and returns the account with
// the lock held (callers must unlock).
func (p *simProvider) begin(op string, need Capability) (*simAccount, error) {
	if need != "" && !p.profile.Has(need) {
		return nil, ErrUnsupported
	}
	if _, err := p.s.parseAccess(p.profile.Platform, p.token); err != nil {
		return nil, err
	}
	p.s.mu.Lock()
	a := p.s.account(p.profile.Platform, p.acct, "", "")
	if a.revoked {
		p.s.mu.Unlock()
		return nil, ErrUnauthorized.WithMessage("the simulated app was uninstalled")
	}
	if a.throttle > 0 {
		a.throttle--
		d := a.throttleFor
		p.s.mu.Unlock()
		return nil, &RateLimitError{Platform: p.profile.Platform, RetryAfter: d}
	}
	if err, ok := a.failNext[op]; ok {
		delete(a.failNext, op)
		p.s.mu.Unlock()
		return nil, err
	}
	return a, nil
}

func (p *simProvider) Account(context.Context) (AccountInfo, error) {
	a, err := p.begin("account", "")
	if err != nil {
		return AccountInfo{}, err
	}
	defer p.s.mu.Unlock()
	return AccountInfo{ExternalID: a.id, Name: a.name, Domain: a.shop, Currency: a.currency, Country: a.country, Timezone: "Asia/Dhaka"}, nil
}

func copyListing(l *Listing, vs map[string]*simVariant) Listing {
	c := *l
	c.Images = append([]Image(nil), l.Images...)
	c.Variants = make([]Variant, len(l.Variants))
	for i, v := range l.Variants {
		c.Variants[i] = v
		if sv, ok := vs[v.ExternalID]; ok {
			av := sv.avail
			c.Variants[i].Available = &av
			c.Variants[i].ChannelHeld = sv.held
		}
	}
	c.Issues = append([]ListingIssue(nil), l.Issues...)
	return c
}

func (p *simProvider) ListListings(_ context.Context, q ListingQuery) (Page[Listing], error) {
	a, err := p.begin("list_listings", CapCatalogRead)
	if err != nil {
		return Page[Listing]{}, err
	}
	defer p.s.mu.Unlock()
	start := 0
	if q.Cursor != "" {
		if n, err := strconv.Atoi(string(q.Cursor)); err == nil && n >= 0 {
			start = n
		}
	}
	limit := q.Limit
	if limit <= 0 || limit > 250 {
		limit = 50
	}
	var out []Listing
	i := start
	for ; i < len(a.order) && len(out) < limit; i++ {
		l := a.listings[a.order[i]]
		if q.UpdatedSince != nil && l.UpdatedAt.Before(*q.UpdatedSince) {
			continue
		}
		out = append(out, copyListing(l, a.variants))
	}
	return Page[Listing]{Items: out, Next: Cursor(strconv.Itoa(i)), HasMore: i < len(a.order)}, nil
}

func (p *simProvider) UpsertListing(_ context.Context, in ListingInput) (Listing, error) {
	if err := in.Validate(); err != nil {
		return Listing{}, apperrInvalid(err)
	}
	a, err := p.begin("upsert_listing", CapCatalogWrite)
	if err != nil {
		return Listing{}, err
	}
	defer p.s.mu.Unlock()
	now := p.s.now()
	lid := in.ExternalID
	if lid == "" && in.Ref != "" {
		lid = a.listingRef[in.Ref]
	}
	if lid == "" {
		lid = a.id + "-L-" + short(a.id, "ref", in.Ref, in.Title)
	}
	l, ok := a.listings[lid]
	if !ok {
		if in.ExternalID != "" && !strings.HasPrefix(in.ExternalID, a.id+"-L-") {
			return Listing{}, ErrNotFound
		}
		l = &Listing{ExternalID: lid}
		a.listings[lid] = l
		a.order = append(a.order, lid)
	}
	if in.Ref != "" {
		a.listingRef[in.Ref] = lid
	}
	l.Title, l.Description, l.Images, l.UpdatedAt = in.Title, in.Description, append([]Image(nil), in.Images...), now
	l.Status = cmp.Or(in.Status, ListingActive)
	l.URL = "https://" + cmp.Or(a.shop, a.platform+".sim.owletly.test") + "/products/" + lid
	l.Issues = nil
	if in.CheckoutURL != "" {
		l.URL = in.CheckoutURL
	} else if profiles[a.platform].LandingLink {
		// like Merchant Center: a product without a landing page link is disapproved and not shown
		l.Status = ListingPaused
		l.Issues = []ListingIssue{{Code: "missing_link", Severity: IssueDisapproved, Attribute: "link",
			Message: "Missing value [link]", Resolution: "Add the product's landing page (the shop's Owletly checkout link)"}}
	}
	l.Variants = l.Variants[:0]
	for _, vi := range in.Variants {
		vid := vi.ExternalID
		if vid == "" {
			vid = a.id + "-V-" + short(a.id, "ref", vi.Ref, vi.SKU)
		}
		v := Variant{ExternalID: vid, InventoryItemID: "inv-" + vid, SKU: vi.SKU, Barcode: vi.Barcode, Title: cmp.Or(vi.Title, "Default"),
			Options: vi.Options, Price: money.New(vi.Price.Minor, cmp.Or(vi.Price.Currency, a.currency)), CompareAt: vi.CompareAt}
		sv, ok := a.variants[vid]
		if !ok {
			sv = &simVariant{}
			a.variants[vid] = sv
		}
		sv.listing, sv.v = lid, v
		if vi.Quantity != nil {
			sv.avail = max(*vi.Quantity, 0)
		}
		l.Variants = append(l.Variants, v)
	}
	return copyListing(l, a.variants), nil
}

func (p *simProvider) SetListingStatus(_ context.Context, id, status string) error {
	a, err := p.begin("set_listing_status", CapCatalogWrite)
	if err != nil {
		return err
	}
	defer p.s.mu.Unlock()
	l, ok := a.listings[id]
	if !ok {
		return ErrNotFound
	}
	switch status {
	case ListingActive, ListingPaused, ListingDraft, ListingArchived:
	default:
		return apperrInvalid(fmt.Errorf("unknown listing status %q", status))
	}
	l.Status, l.UpdatedAt = status, p.s.now()
	return nil
}

// SimStubTitle is the title of the listing a rehydrated variant is put in (variantFor): a price-0 stub of a variant
// owletly published that the simulator no longer knew.
const SimStubTitle = "Rehydrated listing"

// stubListing reports whether a listing id is one variantFor made for a variant it did not know
// ("<account>-L-r<hex>"; published listings are "-L-<hex>", seeded ones "-L-s<n>").
func (a *simAccount) stubListing(lid string) bool { return strings.HasPrefix(lid, a.id+"-L-r") }

// variantFor finds (or rehydrates) a variant id belonging to the account. Caller holds the lock.
func (a *simAccount) variantFor(id string) (*simVariant, bool) {
	if v, ok := a.variants[id]; ok {
		return v, true
	}
	if !strings.HasPrefix(id, a.id+"-V-") {
		return nil, false
	}
	lid := a.id + "-L-r" + short(id)
	l, ok := a.listings[lid]
	if !ok {
		l = &Listing{ExternalID: lid, Title: SimStubTitle, Status: ListingActive}
		a.listings[lid] = l
		a.order = append(a.order, lid)
	}
	v := Variant{ExternalID: id, InventoryItemID: "inv-" + id, Title: "Default", Price: money.Zero(a.currency)}
	l.Variants = append(l.Variants, v)
	sv := &simVariant{listing: lid, v: v, rehydrated: true}
	a.variants[id] = sv
	return sv, true
}

func (p *simProvider) SetInventory(_ context.Context, ups []InventoryUpdate) ([]InventoryResult, error) {
	a, err := p.begin("set_inventory", CapInventoryWrite)
	if err != nil {
		return nil, err
	}
	defer p.s.mu.Unlock()
	a.inventoryCalls++
	out := make([]InventoryResult, 0, len(ups))
	for _, u := range ups {
		r := InventoryResult{ExternalVariantID: u.ExternalVariantID, Available: u.Available}
		sv, ok := a.variantFor(u.ExternalVariantID)
		switch {
		case !ok:
			r.Error, r.Permanent = "unknown variant", true
		case sv.held:
			r.ChannelHeld, r.Available = true, sv.avail // the channel's own stock: never written
		case u.Available < 0:
			r.Error, r.Permanent = "available must not be negative", true
		default:
			sv.avail = u.Available
			if u.LocationID != "" { // per-location quantities (Shopify locations; phase2.go SimLocationAvailable)
				p.s.locAvail[key(a.platform, a.id)+"|"+u.ExternalVariantID+"|"+u.LocationID] = u.Available
			}
		}
		out = append(out, r)
	}
	return out, nil
}

func (p *simProvider) GetInventory(_ context.Context, ids []string) ([]InventoryLevel, error) {
	a, err := p.begin("get_inventory", CapInventoryRead)
	if err != nil {
		return nil, err
	}
	defer p.s.mu.Unlock()
	var out []InventoryLevel
	for _, id := range ids {
		if sv, ok := a.variants[id]; ok {
			out = append(out, InventoryLevel{ExternalVariantID: id, LocationID: "fba", Available: sv.avail, UpdatedAt: p.s.now()})
		}
	}
	return out, nil
}

// --- orders -----------------------------------------------------------------------------------------------------

func (s *Simulator) cursor(rev int64) Cursor {
	return Cursor(s.epoch + ":" + strconv.FormatInt(rev, 10))
}

func (s *Simulator) fromCursor(c Cursor) int64 {
	ep, n, ok := strings.Cut(string(c), ":")
	if !ok || ep != s.epoch {
		return 0
	}
	v, err := strconv.ParseInt(n, 10, 64)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

func (p *simProvider) ListOrders(_ context.Context, q OrderQuery) (Page[ExternalOrder], error) {
	a, err := p.begin("list_orders", CapOrdersRead)
	if err != nil {
		return Page[ExternalOrder]{}, err
	}
	pending := p.s.arrive(a)
	after := p.s.fromCursor(q.Cursor)
	limit := q.Limit
	if limit <= 0 || limit > 250 {
		limit = 50
	}
	all := make([]*simOrder, 0, len(a.orders))
	since := p.s.now().Add(-HistoryWindow)
	for _, o := range a.orders {
		if o.rev > after && (after > 0 || !o.o.PlacedAt.Before(since)) { // the first scan reads HistoryWindow back
			all = append(all, o)
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].rev < all[j].rev })
	page := Page[ExternalOrder]{Next: p.s.cursor(after)}
	for i, o := range all {
		if i >= limit {
			page.HasMore = true
			break
		}
		page.Items = append(page.Items, p.s.orderView(a, o.o))
		page.Next = p.s.cursor(o.rev)
	}
	p.s.mu.Unlock()
	p.s.send(pending)
	return page, nil
}

// orderView applies the customers.read capability (PII withheld otherwise).
func (s *Simulator) orderView(a *simAccount, o ExternalOrder) ExternalOrder {
	o.Lines = append([]ExternalLine(nil), o.Lines...)
	o.Fulfillments = append([]Fulfillment(nil), o.Fulfillments...)
	if !profiles[a.platform].Has(CapCustomersRead) {
		o.Customer = Customer{Name: o.Customer.Name, Masked: true}
		o.ShippingAddress.Phone = ""
	}
	return o
}

func (p *simProvider) GetOrder(_ context.Context, id string) (ExternalOrder, error) {
	a, err := p.begin("get_order", CapOrdersRead)
	if err != nil {
		return ExternalOrder{}, err
	}
	defer p.s.mu.Unlock()
	o, ok := a.orders[id]
	if !ok {
		return ExternalOrder{}, ErrNotFound
	}
	return p.s.orderView(a, o.o), nil
}

func (p *simProvider) CreateFulfillment(_ context.Context, in FulfillmentInput) (Fulfillment, error) {
	a, err := p.begin("create_fulfillment", CapFulfillmentWrite)
	if err != nil {
		return Fulfillment{}, err
	}
	o, ok := a.orders[in.ExternalOrderID]
	if !ok {
		p.s.mu.Unlock()
		return Fulfillment{}, ErrNotFound
	}
	if f, ok := a.fulfillments[in.Ref]; ok && in.Ref != "" {
		p.s.mu.Unlock()
		return f, nil
	}
	if o.o.Status == OrderCancelled {
		p.s.mu.Unlock()
		return Fulfillment{}, apperrConflict("order_cancelled", "the order was cancelled on the channel")
	}
	now := p.s.now()
	f := Fulfillment{ExternalID: a.id + "-F-" + short(in.ExternalOrderID, in.Ref, in.TrackingNumber), ExternalOrderID: in.ExternalOrderID,
		Status: "shipped", Carrier: in.Carrier, TrackingNumber: in.TrackingNumber, TrackingURL: in.TrackingURL, CreatedAt: now}
	status := OrderShipped
	if strings.TrimSpace(in.TrackingNumber) == "" {
		if !o.o.FulfilledByChannel {
			p.s.mu.Unlock()
			return Fulfillment{}, apperrInvalid(fmt.Errorf("a tracking number is required for an order the merchant ships"))
		}
		// pack + ready to ship on the channel's logistics: the channel allocates the carrier, tracking and label
		f.Status, f.ByChannel, status = "pending", true, OrderProcessing
		f.Carrier, f.TrackingNumber = profiles[a.platform].Name+" Logistics", "DZ"+strings.ToUpper(short(in.ExternalOrderID, "rts"))
		f.LabelRef = "PKG-" + strings.ToUpper(short(in.ExternalOrderID, "package"))
	}
	if in.Ref != "" {
		a.fulfillments[in.Ref] = f
	}
	o.o.Fulfillments = append(o.o.Fulfillments, f)
	o.o.Status, o.o.UpdatedAt = status, now
	a.rev++
	o.rev = a.rev
	ev := p.s.event(a, TopicOrderUpdated, o.o.ExternalID)
	p.s.mu.Unlock()
	p.s.send([]WebhookEvent{ev})
	return f, nil
}

// --- payouts ----------------------------------------------------------------------------------------------------

func (p *simProvider) ListPayouts(_ context.Context, q PayoutQuery) (Page[Payout], error) {
	a, err := p.begin("list_payouts", CapPayoutsRead)
	if err != nil {
		return Page[Payout]{}, err
	}
	defer p.s.mu.Unlock()
	after := p.s.fromCursor(q.Cursor)
	page := Page[Payout]{Next: p.s.cursor(after)}
	for _, po := range a.payouts {
		if po.rev <= after {
			continue
		}
		if q.Limit > 0 && len(page.Items) >= q.Limit {
			page.HasMore = true
			break
		}
		c := po.p
		c.Lines = append([]PayoutLine(nil), po.p.Lines...)
		page.Items = append(page.Items, c)
		page.Next = p.s.cursor(po.rev)
	}
	return page, nil
}

// --- sourcing (AliExpress profile) ------------------------------------------------------------------------------

// simSuppliers are the simulated suppliers (offers alternate between them; trusted-supplier ordering, P2m).
var simSuppliers = []string{"Sim Supplier Co.", "Sim Wholesale Ltd."}

func (p *simProvider) offer(id string) SourcingOffer {
	n := hashN(id)
	price := int64(300+n%2000) * 100
	return SourcingOffer{ExternalID: id, Title: "Supplier item " + id[len(id)-4:], Description: "Simulated dropshipping offer",
		Images: []Image{{URL: "https://cdn.owletly.test/sim/offer-" + id + ".jpg"}}, Supplier: simSuppliers[n%uint64(len(simSuppliers))],
		Price: money.New(price, "USD"), ShippingCost: money.New(int64(200+n%500), "USD"), ShipsFrom: "CN", DeliveryDays: int(10 + n%15),
		Variants: []Variant{{ExternalID: id + "-v1", SKU: "AE-" + strings.ToUpper(id[len(id)-6:]), Title: "Default", Price: money.New(price, "USD")}},
		URL:      "https://aliexpress.sim.owletly.test/item/" + id}
}

func (p *simProvider) SearchOffers(_ context.Context, q OfferQuery) (Page[SourcingOffer], error) {
	_, err := p.begin("search_offers", CapSourcing)
	if err != nil {
		return Page[SourcingOffer]{}, err
	}
	p.s.mu.Unlock()
	limit := q.Limit
	if limit <= 0 || limit > 20 {
		limit = 5
	}
	var out []SourcingOffer
	for i := 0; i < limit; i++ {
		out = append(out, p.offer("ae"+short("offer", strings.ToLower(strings.TrimSpace(q.Text)), strconv.Itoa(i))))
	}
	return Page[SourcingOffer]{Items: out}, nil
}

func (p *simProvider) GetOffer(_ context.Context, id string) (SourcingOffer, error) {
	_, err := p.begin("get_offer", CapSourcing)
	if err != nil {
		return SourcingOffer{}, err
	}
	p.s.mu.Unlock()
	if !strings.HasPrefix(id, "ae") || len(id) < 8 {
		return SourcingOffer{}, ErrNotFound
	}
	return p.offer(id), nil
}

func (p *simProvider) PlaceSourcingOrder(_ context.Context, in SourcingOrderInput) (SourcingOrder, error) {
	a, err := p.begin("place_sourcing_order", CapSourcing)
	if err != nil {
		return SourcingOrder{}, err
	}
	defer p.s.mu.Unlock()
	if in.Quantity <= 0 || in.OfferID == "" || in.Ref == "" {
		return SourcingOrder{}, apperrInvalid(fmt.Errorf("offer_id, quantity and ref are required"))
	}
	id := a.id + "-SO-" + short(in.Ref)
	if o, ok := a.sourcing[id]; ok {
		return *o, nil
	}
	off := p.offer(in.OfferID)
	total, _ := off.Price.Mul(in.Quantity)
	o := &SourcingOrder{ExternalID: id, Status: "placed", Total: money.New(total.Minor+off.ShippingCost.Minor, "USD"), UpdatedAt: p.s.now()}
	a.sourcing[id] = o
	return *o, nil
}

func (p *simProvider) GetSourcingOrder(_ context.Context, id string) (SourcingOrder, error) {
	a, err := p.begin("get_sourcing_order", CapSourcing)
	if err != nil {
		return SourcingOrder{}, err
	}
	defer p.s.mu.Unlock()
	o, ok := a.sourcing[id]
	if !ok {
		return SourcingOrder{}, ErrNotFound
	}
	if o.Status == "placed" && p.s.now().Sub(o.UpdatedAt) >= time.Minute {
		o.Status, o.Carrier, o.TrackingNumber, o.UpdatedAt = "shipped", "Cainiao", "LP"+strings.ToUpper(short(id)), p.s.now()
	}
	return *o, nil
}

func (p *simProvider) Revoke(context.Context) error {
	a, err := p.begin("revoke", "")
	if err != nil {
		return err
	}
	a.revoked = true
	p.s.mu.Unlock()
	return nil
}
