package commerce

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Simulator plays every platform Profile offline (ADR-0012, ADR-0025 §1): consent (a hosted TEST consent page,
// simulator_consent.go), tokens that expire and refresh, a deterministic seeded catalog per account, inventory,
// orders that arrive on demand or over time, status changes, fulfillments, payouts with the platform's fees,
// AliExpress-style sourcing, throttling and failure injection, and signed webhooks (X-Owletly-Signature,
// timestamped HMAC-SHA256 with a key derived from OWLETLY_LINK_SECRET) delivered to POST /hooks/connect/simulator.
//
// Determinism: account ids, tokens and seeded catalogs are derived from the account id with HMAC/SHA-256, so a
// restarted owletly-core rehydrates an account lazily from a valid token (catalog and inventory come back
// seeded; orders, payouts and published listings live in memory and start empty again). Order and payout cursors
// carry the simulator's epoch: a cursor from a previous process restarts from the beginning of this one.
//
// Tokens: "simtok.<platform>.<account>.<exp unix|0>.<mac>" and "simrt.<platform>.<account>.<mac>"; they are
// secrets like real tokens (connect seals them).
type Simulator struct {
	cfg      ikit.Config
	secret   string // webhook signing secret
	tokenKey []byte
	epoch    string

	mu         simMutex // its Unlock writes the accounts the critical section touched (simulator_state.go)
	deliver    Deliverer
	accounts   map[string]*simAccount // platform/account → state
	codes      map[string]*simCode
	deliveries []SimDelivery
	configs    map[string]SimConfigSeen // platform/account → the last Config a provider was built with (tests, ops)
	// Phase 2 (phase2.go, memory only): shop verification codes and gateway settlement reports per platform/account
	verifications map[string]simVerification
	verifySeq     uint64 // placement counter of verifications (SimLatestVerificationCode)
	settlements   map[string][]SettlementReport
	locAvail      map[string]int64 // platform/account|variant|location → the last quantity set there

	// persistence (simulator_state.go): "" = memory only
	stateDir  string
	saved     map[string]string    // platform/account → sha256 of the file as last read or written
	stamps    map[string]fileStamp // platform/account → the file's size and mtime as last read or written
	touched   map[string]bool      // accounts the current critical section used (written at Unlock)
	lockFile  *os.File             // <dir>/.lock: the cross-process lock of the state directory
	locked    bool                 // the lock is held (inside a critical section)
	stop      chan struct{}
	closeOnce sync.Once
}

// SimConfigSeen is what the simulator saw of the last Config a connection's provider was built with (never
// secrets): connect passes the connection's platform settings and region on every call.
type SimConfigSeen struct {
	Region   string            `json:"region,omitempty"`
	Settings map[string]string `json:"settings,omitempty"`
	At       time.Time         `json:"at"`
}

// Deliverer posts a simulator webhook (body + headers) to owletly-core (POST /hooks/connect/simulator). It is
// called without the simulator's lock held.
type Deliverer func(ctx context.Context, body []byte, hdr http.Header) error

// SimOptions configure NewSimulator.
type SimOptions struct {
	Deliver Deliverer
	// StateDir keeps the simulated accounts across restarts (simulator_state.go; dev / test only, "" = memory).
	StateDir string
}

// SimDelivery records one webhook the simulator sent (tests, ops).
type SimDelivery struct {
	Event WebhookEvent `json:"event"`
	Error string       `json:"error,omitempty"`
}

// Simulator webhook headers.
const (
	SimHeaderTopic    = "X-Owletly-Topic"
	SimHeaderPlatform = "X-Owletly-Platform"
	SimHeaderAccount  = "X-Owletly-Account"
	SimHeaderEvent    = "X-Owletly-Event-Id"
)

type simCode struct {
	platform, account, name, shop, currency string
	challenge, redirect                     string
	scopes                                  []string
	expires                                 time.Time
}

type simVariant struct {
	listing string
	v       Variant
	avail   int64
	held    bool // the channel holds the stock (FBA-like): quantity writes are skipped
	// rehydrated: a variant id the simulator did not know (published before the account was kept on disk) recreated
	// as a price-0 stub; connect restores it from its links (RestoreListings)
	rehydrated bool
}

type simAccount struct {
	platform, id, name, shop, currency, country string
	created                                     time.Time
	revoked                                     bool
	listings                                    map[string]*Listing
	listingRef                                  map[string]string // ref → listing id
	variants                                    map[string]*simVariant
	order                                       []string // listing ids in creation order
	orders                                      map[string]*simOrder
	rev                                         int64
	seq                                         int64
	payouts                                     []simPayout
	paidOut                                     map[string]bool // order id → included in a payout
	fulfillments                                map[string]Fulfillment
	sourcing                                    map[string]*SourcingOrder
	held                                        map[string]bool // variant ids whose stock the channel holds (FBA-like)
	webhookTarget                               string          // EnsureWebhooks target (WebhookRegistrar)
	webhookCalls                                int
	autoEvery                                   time.Duration
	lastArrival                                 time.Time
	throttle                                    int
	throttleFor                                 time.Duration
	failNext                                    map[string]error
	inventoryCalls                              int
	rtChains                                    map[string]int64 // refresh-token chain → current generation (issue)
}

// refundedOut is what the payouts so far took back for an order's refunds (their refund lines).
func (a *simAccount) refundedOut(id string) int64 {
	t := int64(0)
	for _, sp := range a.payouts {
		for _, l := range sp.p.Lines {
			if l.Type == PayoutRefund && l.ExternalOrderID == id {
				t -= l.Amount.Minor
			}
		}
	}
	return t
}

type simOrder struct {
	o   ExternalOrder
	rev int64
}

type simPayout struct {
	p   Payout
	rev int64
}

// NewSimulator builds the commerce simulator (one per Hub; it plays every platform).
func NewSimulator(cfg ikit.Config, opts SimOptions) *Simulator {
	base := cfg.WebhookSecret
	if base == "" {
		base = "owletly-commerce-simulator-dev"
	}
	e := make([]byte, 4)
	_, _ = rand.Read(e)
	s := &Simulator{cfg: cfg, secret: hex.EncodeToString(mac(base, []byte("owletly:commerce-simulator:webhook"))),
		tokenKey: mac(base, []byte("owletly:commerce-simulator:token")), epoch: hex.EncodeToString(e),
		deliver: opts.Deliver, accounts: map[string]*simAccount{}, codes: map[string]*simCode{}, configs: map[string]SimConfigSeen{},
		verifications: map[string]simVerification{}, settlements: map[string][]SettlementReport{}, locAvail: map[string]int64{},
		saved: map[string]string{}, stamps: map[string]fileStamp{}, touched: map[string]bool{}}
	s.mu.s = s
	if dir := opts.StateDir; dir != "" {
		s.stateDir = filepath.Clean(dir)
		if err := s.initState(); err != nil {
			s.log().Warn("commerce simulator: state directory unusable; keeping simulated channels in memory only", "err", err)
			s.stateDir = ""
		} else {
			s.stop = make(chan struct{})
			go s.persistLoop()
		}
	}
	return s
}

// SetDeliverer replaces the webhook deliverer (nil = record only).
func (s *Simulator) SetDeliverer(d Deliverer) {
	s.mu.Lock()
	s.deliver = d
	s.mu.Unlock()
}

// WebhookSecret is the key simulator webhooks are signed with (connect verifies with it).
func (s *Simulator) WebhookSecret() string { return s.secret }

func (s *Simulator) now() time.Time {
	if s.cfg.Clock != nil {
		return s.cfg.Clock.Now().UTC()
	}
	return time.Now().UTC()
}

// Deliveries returns the webhooks sent so far.
func (s *Simulator) Deliveries() []SimDelivery {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]SimDelivery(nil), s.deliveries...)
}

// --- tokens -----------------------------------------------------------------------------------------------------

func (s *Simulator) sig(parts ...string) string {
	return hex.EncodeToString(mac(string(s.tokenKey), []byte(strings.Join(parts, "|"))))[:32]
}

func tokenTTL(platform string) time.Duration {
	switch platform {
	case PlatformWhop, PlatformAmazon, PlatformGoogleMerchant:
		return time.Hour
	case PlatformDaraz, PlatformAliExpress:
		return 7 * 24 * time.Hour
	}
	return 0 // Shopify offline tokens, WooCommerce keys, Meta system-user tokens: no expiry
}

// issue mints an access token and, for platforms whose tokens expire, a refresh token. Refresh tokens rotate like
// Whop's and Shopify's expiring offline tokens (2026-12-05 review): each consent starts a chain, every refresh moves
// the chain to its next generation and the previous refresh token stops working (invalid_grant), so a test sees what
// two concurrent refreshes with the same token do. chain "" = a new chain. Caller does NOT hold s.mu.
func (s *Simulator) issue(platform, account, chain string) (access, refresh string, exp *time.Time) {
	expUnix := int64(0)
	if ttl := tokenTTL(platform); ttl > 0 {
		t := s.now().Add(ttl)
		exp, expUnix = &t, t.Unix()
	}
	e := strconv.FormatInt(expUnix, 10)
	access = "simtok." + platform + "." + account + "." + e + "." + s.sig("access", platform, account, e)
	if exp != nil {
		if chain == "" {
			b := make([]byte, 6)
			_, _ = rand.Read(b)
			chain = hex.EncodeToString(b)
		}
		s.mu.Lock()
		a := s.account(platform, account, "", "")
		if a.rtChains == nil {
			a.rtChains = map[string]int64{}
		}
		a.rtChains[chain]++
		gen := strconv.FormatInt(a.rtChains[chain], 10)
		s.mu.Unlock()
		refresh = "simrt." + platform + "." + account + "." + chain + "." + gen + "." + s.sig("refresh", platform, account, chain, gen)
	}
	return access, refresh, exp
}

// parseAccess validates an access token for platform; it returns the account id.
func (s *Simulator) parseAccess(platform, tok string) (string, error) {
	f := strings.Split(tok, ".")
	if len(f) != 5 || f[0] != "simtok" || f[1] != platform {
		return "", ErrUnauthorized
	}
	if !hmac.Equal([]byte(f[4]), []byte(s.sig("access", f[1], f[2], f[3]))) {
		return "", ErrUnauthorized
	}
	exp, err := strconv.ParseInt(f[3], 10, 64)
	if err != nil {
		return "", ErrUnauthorized
	}
	if exp > 0 && !s.now().Before(time.Unix(exp, 0)) {
		return "", ErrUnauthorized.WithMessage("the simulated access token expired; refresh it")
	}
	return f[2], nil
}

// --- accounts ---------------------------------------------------------------------------------------------------

func newAccountID(platform, currency string) string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return platform + "-" + strings.ToLower(currency) + "-" + hex.EncodeToString(b)
}

func currencyOfAccount(id string) string {
	f := strings.Split(id, "-")
	if len(f) >= 3 && len(f[len(f)-2]) == 3 {
		return strings.ToUpper(f[len(f)-2])
	}
	return "BDT"
}

func key(platform, account string) string { return platform + "/" + account }

// account returns (creating / rehydrating) the account's state. Caller holds s.mu.
func (s *Simulator) account(platform, id, name, shop string) *simAccount {
	k := key(platform, id)
	s.syncAccount(k, platform, id) // another process (the CLI seed, a second server) may have written it
	s.touch(k)
	if a, ok := s.accounts[k]; ok {
		return a
	}
	if a, ok := s.loadAccount(platform, id); ok { // saved before a restart (simulator_state.go)
		s.accounts[k] = a
		return a
	}
	a := s.newAccount(platform, id, name, shop)
	s.accounts[k] = a
	return a
}

// newAccount is a fresh account with its seeded catalog (caller holds s.mu).
func (s *Simulator) newAccount(platform, id, name, shop string) *simAccount {
	cur := currencyOfAccount(id)
	if name == "" {
		name = "Demo " + profiles[platform].Name + " shop"
	}
	country := "BD"
	if cur != "BDT" {
		country = ""
	}
	a := &simAccount{platform: platform, id: id, name: name, shop: shop, currency: cur, country: country, created: s.now(),
		listings: map[string]*Listing{}, listingRef: map[string]string{}, variants: map[string]*simVariant{},
		orders: map[string]*simOrder{}, paidOut: map[string]bool{}, fulfillments: map[string]Fulfillment{},
		sourcing: map[string]*SourcingOrder{}, failNext: map[string]error{}, lastArrival: s.now(), held: map[string]bool{}}
	if p := profiles[platform]; p.Has(CapCatalogRead) {
		s.seedCatalog(a)
	}
	return a
}

var simProducts = []struct {
	title string
	price int64 // major units
	sizes []string
}{
	{"Handloom Cotton Panjabi", 2450, []string{"M", "L", "XL"}},
	{"Jamdani Silk Saree", 8900, nil},
	{"Jute Tote Bag", 650, nil},
	{"Leather Card Wallet", 1200, []string{"Brown", "Black"}},
	{"Nakshi Kantha Cushion Cover", 950, nil},
	{"Clay Tea Cup Set (4)", 780, nil},
}

func hashN(parts ...string) uint64 {
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return binary.BigEndian.Uint64(sum[:8])
}

func short(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:5])
}

// seedCatalog creates the account's deterministic channel catalog (4 of the products above).
func (s *Simulator) seedCatalog(a *simAccount) {
	start := int(hashN(a.id, "catalog") % uint64(len(simProducts)))
	tag := strings.ToUpper(a.platform[:3])
	for i := 0; i < 4; i++ {
		n := (start + i) % len(simProducts)
		p := simProducts[n]
		lid := a.id + "-L-s" + strconv.Itoa(n)
		l := &Listing{ExternalID: lid, Title: p.title, Description: "Seeded " + profiles[a.platform].Name + " listing (simulator)",
			Status: ListingActive, Images: []Image{{URL: "https://cdn.owletly.test/sim/" + strconv.Itoa(n) + ".jpg"}}, UpdatedAt: a.created,
			URL: "https://" + orDefault(a.shop, a.platform+".sim.owletly.test") + "/products/" + lid}
		sizes := p.sizes
		if len(sizes) == 0 {
			sizes = []string{""}
		}
		for _, sz := range sizes {
			sku := fmt.Sprintf("SIM-%s-%d", tag, n+1)
			vid := a.id + "-V-s" + strconv.Itoa(n)
			title := "Default"
			var opts map[string]string
			if sz != "" {
				sku += "-" + strings.ToUpper(sz)
				vid += "-" + strings.ToLower(sz)
				title, opts = sz, map[string]string{"option": sz}
			}
			avail := int64(5 + hashN(a.id, vid)%20)
			v := Variant{ExternalID: vid, InventoryItemID: "inv-" + vid, SKU: sku, Title: title, Options: opts,
				Price: money.New(p.price*100, a.currency)}
			l.Variants = append(l.Variants, v)
			a.variants[vid] = &simVariant{listing: lid, v: v, avail: avail}
		}
		a.listings[lid] = l
		a.order = append(a.order, lid)
	}
}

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
	l.Status = orDefault(in.Status, ListingActive)
	l.URL = "https://" + orDefault(a.shop, a.platform+".sim.owletly.test") + "/products/" + lid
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
		v := Variant{ExternalID: vid, InventoryItemID: "inv-" + vid, SKU: vi.SKU, Barcode: vi.Barcode, Title: orDefault(vi.Title, "Default"),
			Options: vi.Options, Price: money.New(vi.Price.Minor, orDefault(vi.Price.Currency, a.currency)), CompareAt: vi.CompareAt}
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
	name := orDefault(spec.Name, buyerNames[h%uint64(len(buyerNames))])
	phone := spec.Phone
	if phone == "" {
		phone = fmt.Sprintf("+88017%08d", h%100000000)
	}
	dist := orDefault(spec.District, districts[(h>>8)%uint64(len(districts))])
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
	a.rev++
	o.rev = a.rev
	ev := p.s.event(a, TopicOrderUpdated, id)
	view := p.s.orderView(a, o.o)
	p.s.mu.Unlock()
	p.s.send([]WebhookEvent{ev})
	return view, nil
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
	a.rev++
	o.rev = a.rev
	ev := p.s.event(a, TopicOrderUpdated, id)
	view := p.s.orderView(a, o.o)
	p.s.mu.Unlock()
	p.s.send([]WebhookEvent{ev})
	return view, nil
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
				l = &Listing{ExternalID: in.ExternalID, Title: in.Title, Status: orDefault(in.Status, ListingActive), UpdatedAt: p.s.now(),
					URL: "https://" + orDefault(a.shop, a.platform+".sim.owletly.test") + "/products/" + in.ExternalID}
				a.listings[in.ExternalID] = l
				a.order = append(a.order, in.ExternalID)
			} else if a.stubListing(l.ExternalID) && l.Title == SimStubTitle && strings.TrimSpace(in.Title) != "" {
				// restored into the stub's own listing (connect's links were re-read from the stub by a catalog pull and
				// name it): it takes the published title, so orders on it are no longer "Rehydrated listing"
				l.Title, l.UpdatedAt = in.Title, p.s.now()
				if l.URL == "" {
					l.URL = "https://" + orDefault(a.shop, a.platform+".sim.owletly.test") + "/products/" + in.ExternalID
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

// --- webhooks ---------------------------------------------------------------------------------------------------

func (s *Simulator) event(a *simAccount, topic, object string) WebhookEvent {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return WebhookEvent{ID: "simevt_" + hex.EncodeToString(b), Platform: a.platform, Topic: topic, AccountID: a.id, ObjectID: object,
		OccurredAt: s.now(), Verified: true}
}

type simBody struct {
	ID         string          `json:"id"`
	Platform   string          `json:"platform"`
	AccountID  string          `json:"account_id"`
	Topic      string          `json:"topic"`
	ObjectID   string          `json:"object_id"`
	OccurredAt time.Time       `json:"occurred_at"`
	Privacy    *PrivacyRequest `json:"privacy,omitempty"`
}

// SignedWebhook builds the body and headers of a simulator webhook for ev (also used by tests to forge deliveries).
func (s *Simulator) SignedWebhook(ev WebhookEvent) ([]byte, http.Header) {
	return s.signed(ev, nil)
}

func (s *Simulator) signed(ev WebhookEvent, privacy *PrivacyRequest) ([]byte, http.Header) {
	body, _ := json.Marshal(simBody{ID: ev.ID, Platform: ev.Platform, AccountID: ev.AccountID, Topic: ev.Topic, ObjectID: ev.ObjectID,
		OccurredAt: ev.OccurredAt, Privacy: privacy})
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set(ikit.SignatureHeader, SignTimestamped(s.secret, s.now(), body))
	h.Set(SimHeaderTopic, ev.Topic)
	h.Set(SimHeaderPlatform, ev.Platform)
	h.Set(SimHeaderAccount, ev.AccountID)
	h.Set(SimHeaderEvent, ev.ID)
	return body, h
}

// sendPrivacy delivers one privacy webhook (lock NOT held).
func (s *Simulator) sendPrivacy(ev WebhookEvent, req *PrivacyRequest) {
	s.mu.Lock()
	d := s.deliver
	s.mu.Unlock()
	rec := SimDelivery{Event: ev}
	if d != nil {
		body, h := s.signed(ev, req)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := d(ctx, body, h); err != nil {
			rec.Error = err.Error()
		}
		cancel()
	}
	s.mu.Lock()
	s.deliveries = append(s.deliveries, rec)
	s.mu.Unlock()
}

// DecodePrivacy implements PrivacyDecoder for simulator privacy webhooks.
func (s *Simulator) DecodePrivacy(topic string, body []byte) (PrivacyRequest, error) {
	var b simBody
	if err := json.Unmarshal(body, &b); err != nil {
		return PrivacyRequest{}, apperrInvalid(fmt.Errorf("malformed simulator webhook"))
	}
	if b.Privacy == nil {
		return PrivacyRequest{Topic: topic}, nil
	}
	out := *b.Privacy
	out.Topic = topic
	return out, nil
}

// send delivers events (lock NOT held).
func (s *Simulator) send(evs []WebhookEvent) {
	if len(evs) == 0 {
		return
	}
	s.mu.Lock()
	d := s.deliver
	s.mu.Unlock()
	for _, ev := range evs {
		rec := SimDelivery{Event: ev}
		if d != nil {
			body, h := s.SignedWebhook(ev)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			if err := d(ctx, body, h); err != nil {
				rec.Error = err.Error()
				s.log().Warn("commerce simulator: webhook delivery failed", "topic", ev.Topic, "platform", ev.Platform, "err", err)
			}
			cancel()
		}
		s.mu.Lock()
		s.deliveries = append(s.deliveries, rec)
		if len(s.deliveries) > 500 {
			s.deliveries = s.deliveries[len(s.deliveries)-500:]
		}
		s.mu.Unlock()
	}
}

func (s *Simulator) log() interface {
	Warn(msg string, args ...any)
} {
	if s.cfg.Log != nil {
		return s.cfg.Log
	}
	return nopLog{}
}

type nopLog struct{}

func (nopLog) Warn(string, ...any) {}

// VerifyWebhook implements WebhookVerifier for simulator deliveries (X-Owletly-Signature over the raw body).
func (s *Simulator) VerifyWebhook(req WebhookRequest) (WebhookEvent, error) {
	now := req.Now
	if now.IsZero() {
		now = s.now()
	}
	secrets := append([]string{s.secret}, req.Secrets...)
	if _, err := VerifyTimestamped(req.Header.Get(ikit.SignatureHeader), req.Body, secrets, req.Tolerance, now); err != nil {
		return WebhookEvent{}, err
	}
	var b simBody
	dec := json.NewDecoder(bytes.NewReader(req.Body))
	if err := dec.Decode(&b); err != nil || b.ID == "" || b.AccountID == "" || b.Topic == "" {
		return WebhookEvent{}, apperrInvalid(fmt.Errorf("malformed simulator webhook"))
	}
	if _, ok := profiles[b.Platform]; !ok {
		return WebhookEvent{}, apperrInvalid(fmt.Errorf("unknown platform"))
	}
	return WebhookEvent{ID: b.ID, Platform: b.Platform, Topic: b.Topic, AccountID: b.AccountID, ObjectID: b.ObjectID,
		OccurredAt: b.OccurredAt, Verified: true}, nil
}

// --- authorization ----------------------------------------------------------------------------------------------

// Authorizer returns the simulator's connect flow for platform (every auth kind is simulated as a consent page
// that redirects back with a code; key-grant and API-key platforms receive their keys through Exchange).
func (s *Simulator) Authorizer(platform string) (Authorizer, error) {
	if _, ok := profiles[platform]; !ok {
		return nil, ikit.NotConfigured("commerce."+platform, "unknown platform")
	}
	return &simAuth{s: s, platform: platform}, nil
}

type simAuth struct {
	s        *Simulator
	platform string
}

// ConsentPath is where the simulator's TEST consent page is served (connect's public route), on the origin of
// the redirect URI.
const ConsentPath = "/public/v1/connect/simulator/consent"

func originOf(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid redirect URI")
	}
	return u.Scheme + "://" + u.Host, nil
}

func (a *simAuth) AuthorizeURL(req AuthRequest) (string, error) {
	prof := profiles[a.platform]
	if req.State == "" || req.RedirectURI == "" {
		return "", fmt.Errorf("state and redirect_uri are required")
	}
	if prof.Auth == AuthOAuth2PKCE && req.CodeChallenge == "" {
		return "", fmt.Errorf("%s needs PKCE", prof.Name)
	}
	origin, err := originOf(req.RedirectURI)
	if err != nil {
		return "", err
	}
	q := url.Values{"platform": {a.platform}, "state": {req.State}, "redirect_uri": {req.RedirectURI}}
	if req.CodeChallenge != "" {
		q.Set("code_challenge", req.CodeChallenge)
		q.Set("code_challenge_method", "S256")
	}
	if req.ShopDomain != "" {
		q.Set("shop", req.ShopDomain)
	}
	if req.Currency != "" {
		q.Set("currency", strings.ToUpper(req.Currency))
	}
	if req.Account != "" { // reconnect: the TEST page signs in to the same simulated account by default
		q.Set("account", req.Account)
	}
	scopes := req.Scopes
	if len(scopes) == 0 {
		scopes = prof.Scopes
	}
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	return origin + ConsentPath + "?" + q.Encode(), nil
}

func (a *simAuth) Exchange(_ context.Context, cb Callback) (Grant, error) {
	s := a.s
	s.mu.Lock()
	c, ok := s.codes[cb.Code]
	if ok {
		delete(s.codes, cb.Code) // single use
	}
	s.mu.Unlock()
	if !ok || c.platform != a.platform || s.now().After(c.expires) {
		return Grant{}, ErrUnauthorized.WithMessage("unknown, used or expired authorization code")
	}
	if c.redirect != "" && cb.RedirectURI != "" && c.redirect != cb.RedirectURI {
		return Grant{}, ErrUnauthorized.WithMessage("redirect_uri does not match the authorization request")
	}
	if c.challenge != "" && !hmac.Equal([]byte(ChallengeS256(cb.Verifier)), []byte(c.challenge)) {
		return Grant{}, ErrUnauthorized.WithMessage("PKCE verification failed")
	}
	access, refresh, exp := s.issue(a.platform, c.account, "")
	g := Grant{AccessToken: access, RefreshToken: refresh, ExpiresAt: exp, Scopes: c.scopes, AccountID: c.account,
		AccountName: c.name, ShopDomain: c.shop}
	if a.platform == PlatformMetaCatalog { // the simulated Facebook user who granted the catalog
		g.UserID = SimMetaUserID(c.account)
	}
	if profiles[a.platform].Auth == AuthKeyGrant { // WooCommerce posts consumer key + secret
		g.Extra = map[string]string{"consumer_key": "ck_" + short("ck", c.account), "consumer_secret": "cs_" + s.sig("cs", c.account)}
	}
	s.mu.Lock()
	s.account(a.platform, c.account, c.name, c.shop)
	s.mu.Unlock()
	return g, nil
}

// ListLocations plays a two-location shop (LocationLister) for the platforms whose live adapter lists locations
// (Shopify): the primary warehouse and a pickup point that does not fulfil online orders (deterministic per account,
// so a location map survives restarts). Every other platform answers ErrUnsupported, as live.
func (p *simProvider) ListLocations(_ context.Context) ([]Location, error) {
	if p.profile.Platform != PlatformShopify {
		return nil, ErrUnsupported
	}
	a, err := p.begin("list_locations", CapInventoryWrite)
	if err != nil {
		return nil, err
	}
	defer p.s.mu.Unlock() // begin returns holding the lock
	return []Location{
		{ExternalID: a.id + "-LOC-1", Name: "Main warehouse", Active: true, Primary: true, FulfillsOnlineOrders: true, City: "Dhaka", Country: "BD"},
		{ExternalID: a.id + "-LOC-2", Name: "Gulshan pickup point", Active: true, FulfillsOnlineOrders: false, City: "Dhaka", Country: "BD"},
	}, nil
}

// SimMetaUserID is the app-scoped Facebook user id of the simulated person who connected a simulated Meta catalog
// account (deterministic, 15 digits): tests and the TEST data-deletion request use it.
func SimMetaUserID(account string) string {
	return strconv.FormatUint(100000000000000+hashN("owletly:sim:fb-user", account)%899999999999999, 10)
}

func (a *simAuth) Refresh(_ context.Context, g Grant) (Grant, error) {
	s := a.s
	f := strings.Split(g.RefreshToken, ".")
	chain := ""
	switch {
	case len(f) == 6 && f[0] == "simrt" && f[1] == a.platform && hmac.Equal([]byte(f[5]), []byte(s.sig("refresh", f[1], f[2], f[3], f[4]))):
		chain = f[3]
	case len(f) == 4 && f[0] == "simrt" && f[1] == a.platform && hmac.Equal([]byte(f[3]), []byte(s.sig("refresh", f[1], f[2]))):
		// a token minted before rotation (2026-12-05): accepted, and the refresh starts a chain
	default:
		return Grant{}, ErrUnauthorized.WithMessage("invalid refresh token")
	}
	s.mu.Lock()
	acct := s.account(a.platform, f[2], "", "")
	revoked := acct.revoked
	stale := chain != "" && strconv.FormatInt(acct.rtChains[chain], 10) != f[4]
	s.mu.Unlock()
	if revoked {
		return Grant{}, ErrUnauthorized.WithMessage("the simulated app was uninstalled")
	}
	if stale { // rotated: the refresh token was already used (invalid_grant)
		return Grant{}, ErrUnauthorized.WithMessage("invalid_grant: the refresh token was already used")
	}
	access, refresh, exp := s.issue(a.platform, f[2], chain)
	out := g
	out.AccessToken, out.RefreshToken, out.ExpiresAt = access, refresh, exp
	return out, nil
}
