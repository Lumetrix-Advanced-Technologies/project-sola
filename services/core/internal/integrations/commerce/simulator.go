package commerce

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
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
			URL: "https://" + cmp.Or(a.shop, a.platform+".sim.owletly.test") + "/products/" + lid}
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
