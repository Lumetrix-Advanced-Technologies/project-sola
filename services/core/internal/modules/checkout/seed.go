package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/linktoken"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// SeedNamespace is the UUIDv5 namespace of demo link and submission ids. Link id =
// uuid.NewSHA1(SeedNamespace, "<tenant_id>:checkout-link:<key>"), so the seeder is idempotent and other
// seeders (or tests) can derive the same ids.
var SeedNamespace = uuid.MustParse("c4e0d1a2-7b53-5c8e-9f61-636865636b00")

// SeedLinkID is the deterministic id of a demo link.
func SeedLinkID(tenantID uuid.UUID, key string) uuid.UUID {
	return uuid.NewSHA1(SeedNamespace, []byte(tenantID.String()+":checkout-link:"+key))
}

// SeedSubmissionID is the deterministic id of a demo submission.
func SeedSubmissionID(tenantID uuid.UUID, key string) uuid.UUID {
	return uuid.NewSHA1(SeedNamespace, []byte(tenantID.String()+":checkout-submission:"+key))
}

// crm's demo phones (kb/architecture/modules/crm.md: SeedPhone): +880 + operator cycling 17,18,19,15,16,13
// + "115000" + NN. Re-derived here because modules do not import each other.
var seedOperators = []string{"17", "18", "19", "15", "16", "13"}

func demoPhone(n int) string {
	return fmt.Sprintf("+880%s115000%02d", seedOperators[(n-1)%len(seedOperators)], n)
}

const (
	seedActiveTTL   = 30 * 24 * time.Hour
	seedHistoryDays = 30
)

// demoChannels cycles the chat channels the demo links "came from".
var demoChannels = []contracts.Channel{contracts.ChannelMessenger, contracts.ChannelInstagram, contracts.ChannelWhatsApp,
	contracts.ChannelMessenger, contracts.ChannelWeb}

func seedJitter(key string, mod int) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return int(h.Sum32() % uint32(mod))
}

// Seed implements module.Seeder (tenant "Dhaka Threads Ltd."): the store name on the page, a few open links
// whose URLs are printed to the seed log, and ~30 days of link history (opened, ordered, expired, revoked)
// tied to sales' demo orders so the funnel on the console looks alive. Idempotent: every row has a
// deterministic id, existing rows are left alone, and expired demo links are renewed.
func (m *Module) Seed(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	if err := m.seedSettings(ctx, d, tenantID); err != nil {
		return err
	}
	cfg, err := m.svc.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	cat, err := ports.Get[contracts.Catalog](d.Ports)
	if err != nil {
		d.Log.Warn("checkout seed: no catalog provider (is stock registered?); skipping demo links")
		return nil
	}
	products := seedProducts(ctx, cat, tenantID)
	if len(products) < 2 {
		d.Log.Warn("checkout seed: the catalog has no sellable products yet (seed stock first); skipping demo links")
		return nil
	}
	var crm contracts.Contacts
	if c, ok := m.svc.contacts(); ok {
		crm = c
	}
	var orders contracts.Orders
	if o, err := m.svc.orders(); err == nil {
		orders = o
	}
	contactID := func(n int) *uuid.UUID {
		if crm == nil {
			return nil
		}
		c, err := crm.FindByPhone(ctx, tenantID, demoPhone(n))
		if err != nil {
			return nil
		}
		id := c.ID
		return &id
	}

	// 1. open demo links (these are the ones to click)
	now := d.Clock.Now()
	pick := func(i int) contracts.Product { return products[i%len(products)] }
	active := []struct {
		key  string
		desc string
		in   contracts.LinkInput
	}{
		{"cart-winter-messenger", "Messenger cart for a returning customer (name and masked phone prefilled)", contracts.LinkInput{
			Purpose: PurposeCheckout, Channel: contracts.ChannelMessenger, ContactID: contactID(1), ConversationID: "demo-conv-001",
			Cart: []contracts.CartLine{{ProductID: pick(0).ID, Qty: qty.Int(1)}, {ProductID: pick(1).ID, Qty: qty.Int(2)}}, TTL: seedActiveTTL}},
		{"cart-instagram-new", "Instagram cart for a brand-new customer (empty form)", contracts.LinkInput{
			Purpose: PurposeCheckout, Channel: contracts.ChannelInstagram, ConversationID: "demo-conv-014",
			Cart: []contracts.CartLine{{ProductID: pick(2).ID, Qty: qty.Int(1)}}, TTL: seedActiveTTL}},
		{"cart-whatsapp-bulk", "WhatsApp cart with a larger quantity", contracts.LinkInput{
			Purpose: PurposeCheckout, Channel: contracts.ChannelWhatsApp, ContactID: contactID(4), ConversationID: "demo-conv-021",
			Cart: []contracts.CartLine{{ProductID: pick(3).ID, Qty: qty.Int(3)}, {ProductID: pick(4).ID, Qty: qty.Int(1)}}, TTL: seedActiveTTL}},
	}
	for _, a := range active {
		url, err := m.seedActiveLink(ctx, tenantID, cfg, a.key, a.in)
		if err != nil {
			return fmt.Errorf("checkout seed: link %s: %w", a.key, err)
		}
		d.Log.Info("checkout demo link", "name", a.key, "purpose", PurposeCheckout, "url", url, "about", a.desc)
	}

	// 2. links that point at sales' demo orders: tracking, advance fee, and the history behind them
	if orders != nil && crm != nil {
		history, err := m.seedOrderLinks(ctx, d, tenantID, cfg, crm, orders)
		if err != nil {
			return err
		}
		d.Log.Info("checkout demo history", "submitted_links", history)
	}

	// 3. the ones that did not convert
	n, err := m.seedDeadLinks(ctx, tenantID, now, products)
	if err != nil {
		return err
	}
	d.Log.Info("checkout demo history", "unconverted_links", n)
	return nil
}

func (m *Module) seedSettings(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	cur, err := d.Settings.Get(ctx, &tenantID, ModuleID)
	if err != nil {
		return err
	}
	want := map[string]any{"merchant_name": "Dhaka Threads", "logo_color": "#F26B0F", "require_address_area": true}
	changed := false
	for k, v := range want {
		if _, ok := cur[k]; !ok {
			cur[k] = v
			changed = true
		}
	}
	if !changed {
		return nil
	}
	_, err = d.Settings.Set(ctx, &tenantID, ModuleID, cur, "seed")
	return err
}

// seedProducts returns sellable, priced catalog products in SKU order (stock's browse listing).
func seedProducts(ctx context.Context, cat contracts.Catalog, tenantID uuid.UUID) []contracts.Product {
	list, err := cat.SearchProducts(ctx, tenantID, "", 60)
	if err != nil {
		return nil
	}
	var out []contracts.Product
	for _, p := range list {
		if p.Active && p.BasePrice.Minor > 0 && p.VariantCount == 0 && p.Type != contracts.ProductService {
			out = append(out, p)
		}
		if len(out) == 24 {
			break
		}
	}
	return out
}

// seedMaxGenerations bounds how many replacement demo links one key can accumulate.
const seedMaxGenerations = 9

// seedActiveLink makes sure a live demo link exists for key and returns its URL. A missing link is issued
// through the normal path (event, audit, expiry job); an expired or revoked one is renewed in place. A demo
// link that was already used (someone placed an order through it) is left as the history it now is and the
// next generation of the key ("<key>-r2", ...) takes over, so re-seeding never fails and always leaves the
// demo tenant with a link to click.
func (m *Module) seedActiveLink(ctx context.Context, tenantID uuid.UUID, cfg Settings, key string, in contracts.LinkInput) (string, error) {
	// A subject that may have only one live link (D-117: an order's advance fee or tracking link, a stock lock)
	// and already has one that the seeder did not make (shield's advance-fee link, a status link issued at
	// submit) keeps it: the demo shows that link. Issuing ours would supersede it, and renewing ours in place
	// later would leave two payable links for one order.
	if url, ok, err := m.seedExistingFor(ctx, tenantID, cfg, in); err != nil || ok {
		return url, err
	}
	for gen := 1; gen <= seedMaxGenerations; gen++ {
		k := key
		if gen > 1 {
			k = fmt.Sprintf("%s-r%d", key, gen)
		}
		url, used, err := m.seedActiveGeneration(ctx, tenantID, cfg, k, in)
		if err != nil {
			return "", err
		}
		if !used {
			return url, nil
		}
	}
	return "", fmt.Errorf("demo link %s was used %d times; delete the used demo links to reseed", key, seedMaxGenerations)
}

// seedExistingFor returns the URL of a live, non-seeded link for the subject of in, when its purpose allows only
// one live link per subject.
func (m *Module) seedExistingFor(ctx context.Context, tenantID uuid.UUID, cfg Settings, in contracts.LinkInput) (string, bool, error) {
	plan, err := planLink(in, cfg)
	if err != nil || reuseKey(plan) == "" {
		return "", false, nil // not a one-per-subject purpose (or invalid: Issue reports it)
	}
	var found *Link
	err = m.deps.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		ls, err := m.svc.st.activeByRef(ctx, tx, reuseFilter(plan), m.deps.Clock.Now(), false)
		if err != nil {
			return err
		}
		for i := range ls {
			if !ls[i].Seeded {
				found = &ls[i]
				return nil
			}
		}
		return nil
	})
	if err != nil || found == nil {
		return "", false, err
	}
	return m.svc.linkURL(cfg, m.svc.sign.Token(found.ID, tenantID, found.ExpiresAt)), true, nil
}

// seedActiveGeneration handles one generation of a demo link. used reports a link that already produced an order.
func (m *Module) seedActiveGeneration(ctx context.Context, tenantID uuid.UUID, cfg Settings, key string, in contracts.LinkInput) (url string, used bool, err error) {
	id := SeedLinkID(tenantID, key)
	var existing *Link
	err = m.deps.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		l, err := m.svc.st.getLink(ctx, tx, id, false)
		if err == nil {
			existing = &l
			return nil
		}
		if errors.Is(err, errLinkNotFound) {
			return nil
		}
		return err
	})
	if err != nil {
		return "", false, err
	}
	now := m.deps.Clock.Now()
	switch {
	case existing == nil:
		out, err := m.svc.Issue(ctx, tenantID, in, issueOpts{ID: id, Seeded: true, Actor: "system:seed"})
		if err != nil {
			return "", false, err
		}
		return out.URL, false, nil
	case existing.Uses > 0 || existing.SubmittedAt != nil:
		return "", true, nil
	case existing.State(now) == StateOpen && existing.ExpiresAt.Sub(now) > 24*time.Hour:
		return m.svc.linkURL(cfg, m.svc.sign.Token(existing.ID, tenantID, existing.ExpiresAt)), false, nil
	}
	expires := now.Add(seedActiveTTL).Truncate(time.Second)
	token := m.svc.sign.Token(id, tenantID, expires)
	err = m.deps.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE checkout.links SET expires_at=$2, token_hash=$3, revoked_at=NULL, revoke_reason=NULL, expired_at=NULL,
			updated_at=$4 WHERE id=$1`, id, expires, linktoken.Hash(token), now)
		if err != nil {
			return err
		}
		return m.svc.scheduleExpiry(ctx, tx, tenantID, expires)
	})
	return m.svc.linkURL(cfg, token), false, err
}

// seedOrderLinks ties checkout to sales' demo orders: one order-status link and one advance-fee link as
// live examples, and a submitted checkout link (with its submission and status link) for a share of the
// orders that came in through chat or the web, so the funnel has real conversions behind it.
func (m *Module) seedOrderLinks(ctx context.Context, d *module.Deps, tenantID uuid.UUID, cfg Settings, crm contracts.Contacts,
	orders contracts.Orders) (int, error) {
	now := d.Clock.Now()
	var statusDone, advanceDone bool
	converted := 0
	for n := 1; n <= 40; n++ {
		c, err := crm.FindByPhone(ctx, tenantID, demoPhone(n))
		if err != nil {
			continue
		}
		history, err := orders.ListOrdersByContact(ctx, tenantID, c.ID, 6)
		if err != nil {
			continue
		}
		for _, o := range history {
			key := "hist-" + strings.ToLower(o.Number)
			switch {
			case o.Status == contracts.StatusAdvanceRequired && !advanceDone:
				in := contracts.LinkInput{Purpose: PurposeAdvanceFee, OrderID: &o.ID, ContactID: &c.ID, Channel: o.Channel, TTL: seedActiveTTL}
				fee := o.Totals.Delivery
				if fee.Minor <= 0 {
					fee.Minor = 7000
				}
				in.Amount = &fee
				if url, err := m.seedActiveLink(ctx, tenantID, cfg, "advance-"+strings.ToLower(o.Number), in); err == nil {
					d.Log.Info("checkout demo link", "name", "advance-"+strings.ToLower(o.Number), "purpose", PurposeAdvanceFee, "url", url,
						"about", "pay the advance fee for an order shield asked an advance for")
					advanceDone = true
				}
				continue
			case !statusDone && o.Status == contracts.StatusDispatched:
				in := contracts.LinkInput{Purpose: PurposeOrderStatus, OrderID: &o.ID, ContactID: &c.ID, Channel: o.Channel, TTL: seedActiveTTL}
				if url, err := m.seedActiveLink(ctx, tenantID, cfg, "status-"+strings.ToLower(o.Number), in); err == nil {
					d.Log.Info("checkout demo link", "name", "status-"+strings.ToLower(o.Number), "purpose", PurposeOrderStatus, "url", url,
						"about", "track an order that is on its way")
					statusDone = true
				}
				continue
			}
			if o.Status == contracts.StatusDraft || !(o.Channel == contracts.ChannelMessenger || o.Channel == contracts.ChannelInstagram ||
				o.Channel == contracts.ChannelWhatsApp || o.Channel == contracts.ChannelWeb) {
				continue
			}
			if seedJitter(key, 3) == 2 { // two of three orders came through a checkout link
				continue
			}
			ok, err := m.seedSubmittedLink(ctx, tenantID, now, key, o, c.ID)
			if err != nil {
				return converted, fmt.Errorf("checkout seed: %s: %w", key, err)
			}
			if ok {
				converted++
			}
		}
	}
	return converted, nil
}

// seedSubmittedLink inserts one historical, completed checkout link for an order (and its submission and
// status link). No events are published for history (consumers get live traffic only).
func (m *Module) seedSubmittedLink(ctx context.Context, tenantID uuid.UUID, now time.Time, key string, o contracts.OrderSnapshot, contactID uuid.UUID) (bool, error) {
	id := SeedLinkID(tenantID, key)
	placed := o.CreatedAt
	if o.ConfirmedAt != nil {
		placed = *o.ConfirmedAt
	}
	if placed.After(now) {
		placed = now.Add(-time.Hour)
	}
	created := placed.Add(-time.Duration(8+seedJitter(key+"c", 40)) * time.Minute)
	opened := created.Add(time.Duration(1+seedJitter(key+"o", 6)) * time.Minute)
	if opened.After(placed) {
		opened = placed.Add(-time.Minute)
	}
	var cart []contracts.CartLine
	for _, l := range o.Lines {
		cart = append(cart, contracts.CartLine{ProductID: l.ProductID, Qty: l.Qty})
	}
	if len(cart) == 0 {
		return false, nil
	}
	oid := o.ID
	cid := contactID
	link := Link{ID: id, TenantID: tenantID, Kind: KindCart, Purpose: PurposeCheckout, OrderID: &oid, Cart: cart, ContactID: &cid, Channel: o.Channel,
		Source: LinkSource{ConversationID: "demo-" + strings.ToLower(o.Number)}, ExpiresAt: created.Add(72 * time.Hour).Truncate(time.Second),
		OpenedAt: &opened, LastOpenedAt: &opened, OpenCount: 1 + seedJitter(key+"n", 4), SubmittedAt: &placed, Uses: 1, MaxUses: 1,
		CreatedBy: "system:seed", Seeded: true, CreatedAt: created, UpdatedAt: placed}
	link.TokenHash = linktoken.Hash(m.svc.sign.Token(link.ID, tenantID, link.ExpiresAt))

	pm := PayCOD
	if o.PaymentMethod != "" && o.PaymentMethod != "cod" {
		pm = PayBkash
	}
	payload, _ := json.Marshal(map[string]any{"lines": orderLines(o), "totals": totalsOf(o), "district": o.ShippingAddress.District,
		"payment_method": pm, "client": "mobile", "link_purpose": PurposeCheckout, "seeded": true})
	sub := Submission{ID: SeedSubmissionID(tenantID, key), LinkID: id, Outcome: OutcomeCreated, OrderID: &oid, OrderNumber: o.Number,
		PaymentMethod: pm, IP: fmt.Sprintf("203.0.113.%d", 10+seedJitter(key+"ip", 200)), UserAgent: "Mozilla/5.0 (Linux; Android 13) FBAV/seed",
		Payload: payload, SubmittedAt: placed, PhoneHMAC: contracts.PhoneHMAC(m.deps.Config.PIIPepper, o.Customer.Phone)}

	inserted := false
	err := m.deps.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		exists, err := m.svc.st.linkExists(ctx, tx, id)
		if err != nil || exists {
			return err
		}
		if err := m.svc.st.insertLink(ctx, tx, &link); err != nil {
			return err
		}
		if err := m.svc.st.insertSubmission(ctx, tx, tenantID, sub); err != nil {
			return err
		}
		inserted = true
		if now.Sub(placed) < 29*24*time.Hour { // a tracking link for recent orders
			sid := SeedLinkID(tenantID, key+"-status")
			exp := placed.Add(30 * 24 * time.Hour).Truncate(time.Second)
			st := Link{ID: sid, TenantID: tenantID, Kind: KindOrder, Purpose: PurposeOrderStatus, OrderID: &oid, ParentLinkID: &id, Cart: []contracts.CartLine{},
				ContactID: &cid, Channel: o.Channel, ExpiresAt: exp, MaxUses: 1, CreatedBy: "system:checkout", Seeded: true, CreatedAt: placed, UpdatedAt: placed}
			st.TokenHash = linktoken.Hash(m.svc.sign.Token(sid, tenantID, exp))
			return m.svc.st.insertLink(ctx, tx, &st)
		}
		return nil
	})
	return inserted, err
}

// seedDeadLinks inserts links that never produced an order: opened-but-abandoned, never opened, and revoked,
// spread over the last month, plus a few rejected submissions (out of stock, price changed).
func (m *Module) seedDeadLinks(ctx context.Context, tenantID uuid.UUID, now time.Time, products []contracts.Product) (int, error) {
	type spec struct {
		kind    string // abandoned | unopened | revoked
		daysAgo int
	}
	var specs []spec
	for i := 0; i < 7; i++ {
		specs = append(specs, spec{"abandoned", 4 + i*4%seedHistoryDays}) // >= 4 days: a 72 h link created then is long dead
	}
	for i := 0; i < 5; i++ {
		specs = append(specs, spec{"unopened", 4 + i*5%seedHistoryDays})
	}
	specs = append(specs, spec{"revoked", 9}, spec{"revoked", 17})
	count := 0
	for i, sp := range specs {
		key := fmt.Sprintf("dead-%02d-%s", i, sp.kind)
		id := SeedLinkID(tenantID, key)
		created := now.Add(-time.Duration(sp.daysAgo)*24*time.Hour - time.Duration(seedJitter(key, 600))*time.Minute)
		p1, p2 := products[(i*3)%len(products)], products[(i*3+1)%len(products)]
		cart := []contracts.CartLine{{ProductID: p1.ID, Qty: qty.Int(1)}}
		if i%2 == 0 {
			cart = append(cart, contracts.CartLine{ProductID: p2.ID, Qty: qty.Int(int64(1 + i%3))})
		}
		ch := demoChannels[i%len(demoChannels)]
		l := Link{ID: id, TenantID: tenantID, Kind: KindCart, Purpose: PurposeCheckout, Cart: cart, Channel: ch,
			Source: LinkSource{ConversationID: fmt.Sprintf("demo-conv-%03d", 100+i)}, ExpiresAt: created.Add(72 * time.Hour).Truncate(time.Second),
			MaxUses: 1, CreatedBy: "system:seed", Seeded: true, CreatedAt: created, UpdatedAt: created}
		switch sp.kind {
		case "abandoned":
			opened := created.Add(time.Duration(2+seedJitter(key+"o", 30)) * time.Minute)
			l.OpenedAt, l.LastOpenedAt, l.OpenCount, l.UpdatedAt = &opened, &opened, 1+seedJitter(key+"n", 3), opened
			if exp := l.ExpiresAt; exp.Before(now) {
				l.ExpiredAt = &exp
			}
		case "unopened":
			if exp := l.ExpiresAt; exp.Before(now) {
				l.ExpiredAt = &exp
			}
		case "revoked":
			rv := created.Add(3 * time.Hour)
			reason := []string{"customer asked for a different size", "wrong product on the link"}[i%2]
			l.RevokedAt, l.RevokeReason, l.UpdatedAt = &rv, reason, rv
		}
		l.TokenHash = linktoken.Hash(m.svc.sign.Token(l.ID, tenantID, l.ExpiresAt))
		rejected := sp.kind == "abandoned" && i%3 == 0
		inserted := false
		err := m.deps.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			exists, err := m.svc.st.linkExists(ctx, tx, id)
			if err != nil || exists {
				return err
			}
			if err := m.svc.st.insertLink(ctx, tx, &l); err != nil {
				return err
			}
			inserted = true
			if rejected {
				code := []string{"insufficient_stock", "price_changed", "insufficient_stock"}[(i/3)%3]
				payload, _ := json.Marshal(map[string]any{"district": "Dhaka", "payment_method": PayCOD, "client": "mobile", "link_purpose": PurposeCheckout, "seeded": true})
				at := *l.OpenedAt
				at = at.Add(4 * time.Minute)
				return m.svc.st.insertSubmission(ctx, tx, tenantID, Submission{ID: SeedSubmissionID(tenantID, key), LinkID: id, Outcome: OutcomeRejected,
					RejectCode: code, PaymentMethod: PayCOD, IP: fmt.Sprintf("203.0.113.%d", 10+seedJitter(key+"ip", 200)), UserAgent: "Mozilla/5.0 (iPhone) Instagram/seed",
					Payload: payload, SubmittedAt: at})
			}
			return nil
		})
		if err != nil {
			return count, fmt.Errorf("checkout seed: %s: %w", key, err)
		}
		if inserted {
			count++
		}
	}
	return count, nil
}
