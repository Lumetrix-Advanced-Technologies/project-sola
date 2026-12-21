package live

import (
	"context"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Demo data for "Dhaka Threads Ltd." (owletly seed). live seeds after stock, sales, checkout and closer, so it reads
// their demo data through ports and never the other way round:
//
//   - products by their live codes A1…A25 (stock.md §4.1) through Catalog.GetProductByCode;
//   - crm demo contacts by phone (+880 <17|18|19|15|16|13> 115000 NN, crm.md) through Contacts.FindByPhone;
//   - sales' demo orders taken on the live_stream channel through Orders.ListOrdersByContact.
//
// Ended sessions are anchored on those live-stream orders: each order becomes the converted claim of a past
// session (same product, quantity, price, contact; ordered_at = the order's confirmation), surrounded by the
// chatter, price questions, expired and released locks, sold-out and unknown-code comments of a real live sale.
// One scheduled session ("tonight 21:00") features the winter collection so the console can start it and
// simulate comments. Ids are UUIDv5 (SeedNamespace) so re-running the seed changes nothing; history is silent
// (no events, no stock effects: seeded claims never held a reservation).

// SeedNamespace is the UUIDv5 namespace of live's demo ids: uuid.NewSHA1(SeedNamespace, "<tenant>:live-<kind>:<key>").
var SeedNamespace = uuid.MustParse("6c697665-5eed-5a00-9000-736f6c616c76")

// SeedSessionID is the deterministic id of a demo session ("scheduled", "ended-1", "ended-2", ...).
func SeedSessionID(tenantID uuid.UUID, key string) uuid.UUID {
	return uuid.NewSHA1(SeedNamespace, []byte(tenantID.String()+":live-session:"+key))
}

func seedUUID(tenantID uuid.UUID, kind, key string) uuid.UUID {
	return uuid.NewSHA1(SeedNamespace, []byte(tenantID.String()+":live-"+kind+":"+key))
}

// crm's demo phones (re-derived: modules do not import each other).
var seedOperators = []string{"17", "18", "19", "15", "16", "13"}

func seedPhone(n int) string {
	return fmt.Sprintf("+880%s115000%02d", seedOperators[(n-1)%len(seedOperators)], n)
}

func seedHash(key string, mod int) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return int(h.Sum32() % uint32(mod))
}

// seedViewer is a demo commenter.
type seedViewer struct {
	PSID    string
	Name    string
	Contact *uuid.UUID
}

var seedViewerNames = []string{"Nusrat Jahan", "Tania Akter", "Sumaiya Islam", "Rafiq Ahmed", "Mithila Rahman", "Farhana Yasmin",
	"Jannatul Ferdous", "Shirin Sultana", "Arif Hossain", "Lamia Chowdhury", "Sadia Afrin", "Rubina Khatun", "Mahin Alam",
	"Puja Saha", "Tasnim Haque", "Rehana Parvin"}

var seedChatter = []string{"Assalamu alaikum apu 🌸", "wow sundor 😍", "live ta clear na apu", "❤️❤️❤️", "valo laglo",
	"next product dekhan plz", "Dhaka te delivery koto din lage?", "apu fabric ta ki?", "Chittagong e delivery hobe?",
	"অনেক সুন্দর আপু", "first comment 🙌", "COD ache?", "দারুণ কালেকশন"}

// seedProduct is a demo product resolved through the catalog.
type seedProduct struct {
	Template contracts.Product
	Sellable contracts.Product // the variant (or the product itself)
	Variant  string            // "M / Black"
	Size     string
	Code     string
	Price    contracts.Quote
}

func (s *service) seedProducts(ctx context.Context, cat contracts.Catalog, tenantID uuid.UUID, now time.Time, codes []string) []seedProduct {
	var out []seedProduct
	for i, code := range codes {
		p, err := cat.GetProductByCode(ctx, tenantID, code)
		if err != nil || !p.Active {
			continue
		}
		sp := seedProduct{Template: p, Sellable: p, Code: NormalizeCode(code)}
		if p.VariantCount > 0 {
			vs, err := cat.ListVariants(ctx, tenantID, p.ID)
			if err != nil || len(vs) == 0 {
				continue
			}
			v := vs[i%len(vs)]
			for _, cand := range vs {
				if strings.EqualFold(cand.Attributes["size"], "M") || strings.EqualFold(cand.Attributes["size"], "40") {
					v = cand
					break
				}
			}
			sp.Sellable, sp.Variant, sp.Size = v, VariantLabel(v), strings.TrimSpace(v.Attributes["size"])
		}
		q, err := cat.QuotePrice(ctx, tenantID, sp.Sellable.ID, now)
		if err != nil {
			continue
		}
		sp.Price = q
		out = append(out, sp)
	}
	return out
}

// seedLiveOrder is a sales demo order taken on the live_stream channel.
type seedLiveOrder struct {
	Order   contracts.OrderSnapshot
	Contact int // crm demo contact number
}

func (s *service) seed(ctx context.Context, tenantID uuid.UUID) error {
	cat, err := s.catalog()
	if err != nil {
		s.d.Log.Warn("live seed: no catalog provider (is stock registered?); skipping demo sessions")
		return nil
	}
	now := s.now()
	products := s.seedProducts(ctx, cat, tenantID, now, []string{"A1", "A2", "A3", "A4", "A5", "A6", "A13", "A15", "A23", "A24"})
	if len(products) < 3 {
		s.d.Log.Warn("live seed: the catalog has no demo products with live codes yet (seed stock first); skipping")
		return nil
	}
	// crm demo contacts and sales' live-stream orders
	contacts := map[int]contracts.Contact{}
	var liveOrders []seedLiveOrder
	if crm, ok := s.contacts(); ok {
		orders, hasOrders := s.orders()
		for n := 1; n <= 40; n++ {
			c, err := crm.FindByPhone(ctx, tenantID, seedPhone(n))
			if err != nil {
				continue
			}
			contacts[n] = c
			if !hasOrders {
				continue
			}
			list, err := orders.ListOrdersByContact(ctx, tenantID, c.ID, 50)
			if err != nil {
				continue
			}
			for _, o := range list {
				if o.Channel == contracts.ChannelLiveStream && o.Status != contracts.StatusDraft && len(o.Lines) > 0 {
					liveOrders = append(liveOrders, seedLiveOrder{Order: o, Contact: n})
				}
			}
		}
	}
	slices.SortFunc(liveOrders, func(a, b seedLiveOrder) int { return b.Order.CreatedAt.Compare(a.Order.CreatedAt) })
	viewers := make([]seedViewer, 0, len(seedViewerNames))
	nums := make([]int, 0, len(contacts))
	for n := range contacts {
		nums = append(nums, n)
	}
	slices.Sort(nums)
	for i, name := range seedViewerNames {
		v := seedViewer{PSID: fmt.Sprintf("seed-psid-%04d", 1000+i), Name: name}
		if len(nums) > 0 && i%2 == 0 {
			n := nums[(i/2)%len(nums)]
			c := contacts[n]
			id := c.ID
			v.Contact = &id
			if c.Name != "" {
				v.Name = c.Name
			}
			v.PSID = fmt.Sprintf("seed-psid-c%02d", n)
		}
		viewers = append(viewers, v)
	}

	// ended sessions: one per recent live-stream order (at most 3, at least one even without orders)
	anchors := liveOrders
	if len(anchors) > 3 {
		anchors = anchors[:3]
	}
	titles := []string{"Winter Collection Live — Friday Night", "Hoodie & Shawl Flash Live", "Weekend Mega Live Sale"}
	if len(anchors) == 0 {
		if err := s.seedEndedSession(ctx, tenantID, "ended-1", titles[0], now.Add(-50*time.Hour), nil, products, viewers); err != nil {
			return err
		}
	}
	for i, a := range anchors {
		a := a
		start := a.Order.CreatedAt.Add(-35 * time.Minute)
		if err := s.seedEndedSession(ctx, tenantID, fmt.Sprintf("ended-%d", i+1), titles[i%len(titles)], start, &a, products,
			viewers); err != nil {
			return err
		}
	}
	return s.seedScheduledSession(ctx, tenantID, now, products)
}

// seedComment is one demo comment being built.
type seedComment struct {
	c     Comment
	claim *Claim
}

func (s *service) seedEndedSession(ctx context.Context, tenantID uuid.UUID, key, title string, start time.Time, anchor *seedLiveOrder,
	products []seedProduct, viewers []seedViewer) error {
	sid := SeedSessionID(tenantID, key)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	ttl := time.Duration(cfg.LockTTLMinutes) * time.Minute
	end := start.Add(80 * time.Minute)
	if anchor != nil && anchor.Order.CreatedAt.Add(10*time.Minute).After(end) {
		end = anchor.Order.CreatedAt.Add(10 * time.Minute)
	}
	sess := Session{ID: sid, Title: title, Platform: PlatformFacebook, AccountID: "102938475610",
		ExternalVideoID: fmt.Sprintf("102938475610_%d", 880000000+seedHash(key, 99999999)), Status: SessionEnded,
		ScheduledAt: &start, StartedAt: &start, EndedAt: &end, CodePattern: "", CurrentCode: products[0].Code,
		Notes: "Demo history (owletly seed).", Stats: map[string]any{}, CreatedBy: "seed", Seeded: true,
		CreatedAt: start.Add(-24 * time.Hour), UpdatedAt: end}
	featured := make([]Featured, 0, len(products))
	for i, p := range products {
		featured = append(featured, Featured{Code: p.Code, ProductID: p.Template.ID, SKU: p.Template.SKU, Name: p.Template.Name,
			Currency: "BDT", Position: i})
	}
	var items []seedComment
	at := start.Add(2 * time.Minute)
	n := 0
	add := func(v seedViewer, text string, gap time.Duration) *seedComment {
		n++
		at = at.Add(gap)
		cid := seedUUID(tenantID, "comment", fmt.Sprintf("%s:%d", key, n))
		c := Comment{ID: cid, SessionID: sid, Platform: PlatformFacebook,
			ExternalCommentID: fmt.Sprintf("%s_%d", sess.ExternalVideoID, 7000+n), AuthorExternalID: v.PSID, AuthorName: v.Name,
			Text: text, Source: SourceSeed, Parsed: Parse(text, ParseOptions{}), ContactID: v.Contact, ReplyStatus: ReplyNone,
			PublicReplyStatus: ReplyNone, CommentedAt: at, CreatedAt: at, UpdatedAt: at}
		processed := at.Add(400 * time.Millisecond)
		c.ProcessedAt = &processed
		items = append(items, seedComment{c: c})
		return &items[len(items)-1]
	}
	replied := func(sc *seedComment, kind string, rc replyContext) {
		t := sc.c.CreatedAt.Add(2 * time.Second)
		sc.c.ReplyKind, sc.c.replyCtx, sc.c.ReplyStatus, sc.c.RepliedAt = kind, rc, ReplySent, &t
	}
	claim := func(sc *seedComment, v seedViewer, p seedProduct, q int, status string) *Claim {
		pid := p.Sellable.ID
		cl := &Claim{ID: seedUUID(tenantID, "claim", sc.c.ID.String()), SessionID: sid, CommentID: sc.c.ID, AuthorExternalID: v.PSID,
			AuthorName: v.Name, ContactID: v.Contact, ProductID: pid, Code: p.Code, SKU: p.Sellable.SKU, ProductName: p.Template.Name,
			VariantLabel: p.Variant, Qty: qty.Int(int64(q)), RequestedQty: qty.Int(int64(q)), UnitPriceMinor: p.Price.Price.Minor,
			Currency: "BDT", ReservationRef: ReservationRef(sc.c.ID), Status: status, ExpiresAt: sc.c.CreatedAt.Add(ttl).Truncate(time.Second),
			Seeded: true, CreatedAt: sc.c.CreatedAt, UpdatedAt: sc.c.CreatedAt}
		switch status {
		case ClaimExpired:
			t := cl.ExpiresAt.Add(cfg.grace())
			cl.ExpiredAt, cl.UpdatedAt = &t, t
		case ClaimReleased:
			t := sc.c.CreatedAt.Add(4 * time.Minute)
			cl.ReleasedAt, cl.ReleasedBy, cl.ReleaseReason, cl.UpdatedAt = &t, "user", "customer changed mind in chat", t
		}
		cid := cl.ID
		sc.c.Action, sc.c.ProductID, sc.c.ClaimID = ActionClaimed, &pid, &cid
		replied(sc, ReplyClaimed, replyContext{Product: p.Template.Name, ProductBN: p.Template.NameBN, Variant: p.Variant, Code: p.Code,
			PriceMinor: p.Price.Price.Minor, Currency: "BDT", Qty: q, Minutes: int(ttl / time.Minute)})
		sc.claim = cl
		return cl
	}
	vw := func(i int) seedViewer { return viewers[(i+seedHash(key, 7))%len(viewers)] }
	prod := func(i int) seedProduct { return products[i%len(products)] }
	codeText := func(p seedProduct, q int, style int) string {
		size := ""
		if p.Size != "" {
			size = " " + p.Size
		}
		switch style % 4 {
		case 0:
			return fmt.Sprintf("%s%s %dta nibo", p.Code, size, q)
		case 1:
			return fmt.Sprintf("#%s%s x%d", p.Code, size, q)
		case 2:
			return fmt.Sprintf("%s%s ৳ %d টা", strings.ToLower(p.Code), size, q)
		default:
			return fmt.Sprintf("%s-%s%s", p.Code[:1], p.Code[1:], size)
		}
	}

	// the story of the session
	for i := 0; i < 4; i++ {
		sc := add(vw(i), seedChatter[(i+seedHash(key, 5))%len(seedChatter)], 40*time.Second)
		sc.c.Action, sc.c.ActionReason = ActionNone, "not_a_claim"
	}
	// price questions (answered with the price, never locked)
	for i := 0; i < 3; i++ {
		p := prod(i + 1)
		texts := []string{p.Code + " dam koto?", p.Code + " price?", p.Code + " er দাম কত?"}
		sc := add(vw(i+4), texts[i], 50*time.Second)
		pid := p.Template.ID
		sc.c.Action, sc.c.ActionReason, sc.c.ProductID = ActionNone, "price_question", &pid
		replied(sc, ReplyPrice, replyContext{Product: p.Template.Name, ProductBN: p.Template.NameBN, Code: p.Code,
			PriceMinor: p.Price.Price.Minor, Currency: "BDT"})
	}
	// claims that never converted: two expired, one released
	for i, status := range []string{ClaimExpired, ClaimReleased, ClaimExpired} {
		v, p := vw(i+7), prod(i+2)
		q := 1 + i%2
		sc := add(v, codeText(p, q, i), 70*time.Second)
		claim(sc, v, p, q, status)
	}
	// a duplicate of the first expired claim (same viewer, same product, while it was still locked)
	{
		v, p := vw(7), prod(2)
		sc := add(v, p.Code+" "+p.Size+" nibo apu", 30*time.Second)
		pid := p.Sellable.ID
		var dupID *uuid.UUID
		for _, it := range items {
			if it.claim != nil && it.claim.AuthorExternalID == v.PSID && it.claim.ProductID == pid {
				id := it.claim.ID
				dupID = &id
			}
		}
		sc.c.Action, sc.c.ActionReason, sc.c.ProductID, sc.c.ClaimID = ActionDuplicate, "already_locked", &pid, dupID
	}
	// pre-order / sold out, unknown code, missing size
	{
		sc := add(vw(10), "A9 L nibo", 45*time.Second)
		sc.c.Action, sc.c.ActionReason = ActionOutOfStock, "pre_order"
		if p, err := s.catalogProductByCode(ctx, tenantID, "A9"); err == nil {
			pid := p.ID
			sc.c.ProductID = &pid
			replied(sc, ReplyOutOfStock, replyContext{Product: p.Name, ProductBN: p.NameBN, Code: "A9"})
		}
		sc = add(vw(11), "Z99 nibo", 35*time.Second)
		sc.c.Action, sc.c.ActionReason = ActionUnknownCode, "code_not_found"
		for _, p := range products {
			if p.Template.VariantCount > 0 {
				sc = add(vw(12), p.Code+" nibo", 40*time.Second)
				pid := p.Template.ID
				sc.c.Action, sc.c.ActionReason, sc.c.ProductID = ActionNeedsVariant, "variant_ambiguous", &pid
				replied(sc, ReplyNeedsVariant, replyContext{Product: p.Template.Name, ProductBN: p.Template.NameBN, Code: p.Code,
					Options: "M, L, XL"})
				break
			}
		}
	}
	// the converted claim: the real demo order taken during this live
	if anchor != nil {
		o := anchor.Order
		line := o.Lines[0]
		p := seedProduct{Code: products[0].Code, Template: products[0].Template, Sellable: products[0].Sellable, Price: products[0].Price}
		if pr, err := seedCatalog(s).GetProduct(ctx, tenantID, line.ProductID); err == nil {
			p.Sellable, p.Template = pr, pr
			if pr.ParentID != nil {
				if t, err := seedCatalog(s).GetProduct(ctx, tenantID, *pr.ParentID); err == nil {
					p.Template = t
				}
				p.Variant, p.Size = VariantLabel(pr), strings.TrimSpace(pr.Attributes["size"])
			}
			p.Code = NormalizeCode(p.Template.Code)
			if p.Code == "" {
				p.Code = NormalizeCode(pr.Code)
			}
		}
		p.Price.Price = line.UnitPrice
		q := int(line.Qty.Whole())
		if q < 1 {
			q = 1
		}
		v := seedViewer{PSID: fmt.Sprintf("seed-psid-c%02d", anchor.Contact), Name: o.Customer.Name, Contact: o.ContactID}
		if v.Name == "" {
			v.Name = "Live customer"
		}
		claimAt := o.CreatedAt.Add(-6 * time.Minute)
		if claimAt.After(at) {
			at = claimAt.Add(-time.Second)
		}
		sc := add(v, codeText(p, q, 0), time.Second)
		cl := claim(sc, v, p, q, ClaimOrdered)
		oid, num, tot := o.ID, o.Number, o.Totals.Total.Minor
		ordered := o.CreatedAt
		if o.ConfirmedAt != nil {
			ordered = *o.ConfirmedAt
		}
		cl.OrderID, cl.OrderNumber, cl.OrderTotalMinor, cl.OrderCurrency, cl.OrderedAt, cl.UpdatedAt = &oid, num, &tot, o.Totals.Total.Currency, &ordered, ordered
		if o.Status == contracts.StatusCancelled {
			cl.Status, cl.CancelledAt = ClaimCancelled, &ordered
		}
		if cl.OrderCurrency == "" {
			cl.OrderCurrency = "BDT"
		}
	}
	// a thank-you and a last question
	sc := add(vw(13), "order korlam apu, thank you 🥰", 2*time.Minute)
	sc.c.Action, sc.c.ActionReason = ActionNone, "not_a_claim"

	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := s.st.getSession(ctx, tx, sid, ""); err == nil {
			return nil // seeded before: leave it alone
		}
		if err := s.st.insertSession(ctx, tx, tenantID, sess); err != nil {
			return err
		}
		if err := s.st.replaceMappings(ctx, tx, tenantID, sid, featured, sess.CreatedAt); err != nil {
			return err
		}
		for _, it := range items {
			c := it.c
			claimID := c.ClaimID
			if it.claim != nil {
				c.ClaimID = nil // the FK points at the comment: insert the comment first, then the claim, then link
			}
			if _, _, err := s.st.insertComment(ctx, tx, tenantID, c); err != nil {
				return err
			}
			if it.claim != nil {
				it.claim.value()
				if err := s.st.insertClaim(ctx, tx, tenantID, *it.claim); err != nil {
					return err
				}
				c.ClaimID = claimID
				if err := s.st.updateComment(ctx, tx, c); err != nil {
					return err
				}
			}
		}
		st, err := s.statsTx(ctx, tx, sess)
		if err != nil {
			return err
		}
		st.ComputedAt = end
		sess.Stats = st.snapshot()
		return s.st.updateSession(ctx, tx, sess)
	})
}

// seedCatalog is a small helper for the seeder (the catalog was checked at the start of seed).
func seedCatalog(s *service) contracts.Catalog {
	c, _ := s.catalog()
	return c
}

func (s *service) catalogProductByCode(ctx context.Context, tenantID uuid.UUID, code string) (contracts.Product, error) {
	c, err := s.catalog()
	if err != nil {
		return contracts.Product{}, err
	}
	return s.productByCode(ctx, c, tenantID, code)
}

// seedScheduledSession creates tonight's (21:00 Dhaka) winter live with featured products and live prices.
func (s *service) seedScheduledSession(ctx context.Context, tenantID uuid.UUID, now time.Time, products []seedProduct) error {
	sid := SeedSessionID(tenantID, "scheduled")
	d := clock.InDhaka(now)
	at := time.Date(d.Year(), d.Month(), d.Day(), 21, 0, 0, 0, clock.Dhaka)
	if !at.After(now.Add(time.Hour)) {
		at = at.AddDate(0, 0, 1)
	}
	at = at.UTC()
	ttl := 20
	sess := Session{ID: sid, Title: "Winter Collection Live — Tonight 9 PM", Platform: PlatformFacebook, AccountID: "102938475610",
		Status: SessionScheduled, ScheduledAt: &at, LockTTLMinutes: &ttl, CurrentCode: products[0].Code,
		Notes: "Start it from the console, then use Simulate comment (try \"" + products[0].Code + " M 2ta\", \"A3 dam koto?\", \"nibo\").",
		Stats: map[string]any{}, CreatedBy: "seed", Seeded: true, CreatedAt: now, UpdatedAt: now}
	featured := make([]Featured, 0, len(products))
	for i, p := range products {
		f := Featured{Code: p.Code, ProductID: p.Template.ID, SKU: p.Template.SKU, Name: p.Template.Name, Currency: "BDT", Position: i}
		if p.Price.Price.Minor > 0 && i%2 == 0 {
			// the overlay price equals the catalog quote: orders are always priced by the catalog (a live-only
			// discount is a stock price event for the session window, see live.md §3)
			lp := p.Price.Price.Minor
			f.LivePriceMinor = &lp
		}
		if i < 2 {
			mx := 3
			f.MaxPerCustomer = &mx
		}
		featured = append(featured, f)
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := s.st.getSession(ctx, tx, sid, ""); err == nil {
			return nil
		}
		if err := s.st.insertSession(ctx, tx, tenantID, sess); err != nil {
			return err
		}
		return s.st.replaceMappings(ctx, tx, tenantID, sid, featured, now)
	})
}
