package sales

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Demo data for "Dhaka Threads Ltd." (`owletly seed`).
//
// ~63 orders over the last 90 days, created through the real service (catalog
// prices, VAT, delivery zones, numbering, crm contacts via Contacts.UpsertByPhone)
// and walked through the real state machine with backdated timestamps:
//
//   - history (6–90 days old): delivered / refused / returned / cancelled with
//     a delivered : (refused + returned) mix of ~78 : 22, refusals concentrated
//     on four "risky" customers so shield and pulse have signal. History has
//     NO stock effects (stock is seeded as it is today) and publishes only the
//     outcome events (dispatched, delivered, refused, returned, cancelled) so
//     books, shield and pulse can build history; workflow events are quiet.
//   - open orders (last ~4 days): dispatched, ready_for_dispatch, verification
//     states, pending_verification and drafts. They reserve stock when the
//     catalog/inventory allow it and publish the event of their current status.
//
// Every order id is deterministic (UUIDv5 of tenant + index), so a re-run skips
// existing orders and resumes any order whose path was interrupted. Products
// come from contracts.Catalog (whatever owletly stock seeded); without a catalog
// or sellable products the seed is skipped with a log line (re-run later).

// seedMeta marks an order created by the demo seed.
type seedMeta struct {
	ID         uuid.UUID
	CreatedAt  time.Time
	EmitEvents bool // publish sales.order.created (open drafts only)
}

var seedNamespace = uuid.MustParse("6f1b3c9e-4d0a-5b7e-9c21-5a1e5d0c7a11")

func seedOrderID(tenantID uuid.UUID, i int) uuid.UUID {
	return uuid.NewSHA1(seedNamespace, []byte(fmt.Sprintf("%s:sales-order:%d", tenantID, i)))
}

type seedCustomer struct {
	CRM                                            int // crm demo contact number (crm.md §4.1)
	Name, Line1, Area, Upazila, District, Division string
	Risky                                          bool
	Phone                                          string // derived from CRM (see seedPhone)
}

// seedPhone is crm's coordination key for demo contact n (crm.md §4.1):
// "+880" + operator (cycling 17, 18, 19, 15, 16, 13) + "115000" + NN.
// Using crm's phones makes Contacts.UpsertByPhone return crm's seeded
// contact (name, history, risk tags) instead of creating a duplicate.
func seedPhone(n int) string {
	ops := []string{"17", "18", "19", "15", "16", "13"}
	return fmt.Sprintf("+880%s115000%02d", ops[(n-1)%len(ops)], n)
}

// seedCustomers are crm's demo customers that have a phone (documented in
// kb/architecture/modules/sales.md §9). The four risky ones carry crm's
// risk:high tag and refusal history; sales concentrates refusals on them.
// Contact 40 (blocked prank orders, "do not ship") is deliberately unused.
var seedCustomers = func() []seedCustomer {
	cs := []seedCustomer{
		{CRM: 1, Name: "Farhana Akter", Line1: "House 23, Road 7/A", Area: "Dhanmondi", District: "Dhaka", Division: "Dhaka"},
		{CRM: 2, Name: "Rakibul Hasan", Line1: "Flat 4B, Block C, Section 10", Area: "Mirpur 10", Upazila: "Mirpur", District: "Dhaka", Division: "Dhaka"},
		{CRM: 3, Name: "শারমিন সুলতানা", Line1: "Agrabad C/A, Road 2, House 11", Area: "Agrabad", Upazila: "Double Mooring", District: "Chattogram", Division: "Chattogram"},
		{CRM: 4, Name: "Tanvir Ahmed", Line1: "Road 71, House 9", Area: "Gulshan 2", Upazila: "Gulshan", District: "Dhaka", Division: "Dhaka"},
		{CRM: 5, Name: "Mahmuda Khatun", Line1: "Holding 112, Shaheb Bazar Road", Area: "Shaheb Bazar", Upazila: "Boalia", District: "Rajshahi", Division: "Rajshahi"},
		{CRM: 7, Name: "Jannatul Ferdous", Line1: "Road 18, House 41", Area: "Uttara Sector 7", Upazila: "Uttara", District: "Dhaka", Division: "Dhaka"},
		{CRM: 8, Name: "Arif Hossain", Line1: "Sonadanga R/A, Road 4", Area: "Sonadanga", Upazila: "Sonadanga", District: "Khulna", Division: "Khulna"},
		{CRM: 9, Name: "Nadia Islam", Line1: "Block D, Road 5, House 210", Area: "Bashundhara R/A", Upazila: "Vatara", District: "Dhaka", Division: "Dhaka"},
		{CRM: 11, Name: "Ruma Begum", Line1: "Pagla Bazar, Holding 7", Area: "Fatullah", Upazila: "Narayanganj Sadar", District: "Narayanganj", Division: "Dhaka"},
		{CRM: 12, Name: "Imran Kabir", Line1: "Kandirpar Mor, 2nd floor", Area: "Kandirpar", Upazila: "Cumilla Sadar", District: "Cumilla", Division: "Chattogram"},
		{CRM: 13, Name: "Tasnim Chowdhury", Line1: "Road 11, House 62", Area: "Banani", Upazila: "Banani", District: "Dhaka", Division: "Dhaka"},
		{CRM: 14, Name: "মোঃ জসিম উদ্দিন", Line1: "Jhawtola, Holding 18", Area: "Satmatha", Upazila: "Bogura Sadar", District: "Bogura", Division: "Rajshahi"},
		{CRM: 15, Name: "Sumaiya Rahman", Line1: "Tajmahal Road, House 14/2", Area: "Mohammadpur", Upazila: "Mohammadpur", District: "Dhaka", Division: "Dhaka"},
		{CRM: 17, Name: "Lamia Haque", Line1: "Road 27 (old), House 5", Area: "Dhanmondi", Upazila: "Dhanmondi", District: "Dhaka", Division: "Dhaka"},
		{CRM: 18, Name: "Rafiul Karim", Line1: "Station Road, Holding 31", Area: "Jahaj Company More", Upazila: "Kotwali", District: "Rangpur", Division: "Rangpur"},
		{CRM: 19, Name: "Afsana Mimi", Line1: "Sadar Road, Holding 77", Area: "Sadar Road", Upazila: "Kotwali", District: "Barishal", Division: "Barishal"},
		{CRM: 20, Name: "Zahid Hasan", Line1: "Dilkusha C/A 45, 6th floor", Area: "Motijheel", Upazila: "Motijheel", District: "Dhaka", Division: "Dhaka"},
		{CRM: 31, Name: "Shirin Akter", Line1: "Ring Road, House 3/7", Area: "Shyamoli", Upazila: "Mohammadpur", District: "Dhaka", Division: "Dhaka"},
		{CRM: 32, Name: "Noman Siddique", Line1: "O.R. Nizam Road, House 19", Area: "GEC", Upazila: "Panchlaish", District: "Chattogram", Division: "Chattogram"},
		{CRM: 33, Name: "Fahima Yasmin", Line1: "Balubari, Holding 66", Area: "Sadar", Upazila: "Dinajpur Sadar", District: "Dinajpur", Division: "Rangpur"},
		{CRM: 35, Name: "Rehana Parvin", Line1: "Merul Badda, Road 6", Area: "Badda", Upazila: "Badda", District: "Dhaka", Division: "Dhaka"},
		{CRM: 6, Name: "Sabbir Rahman", Line1: "Lamabazar Lane 3", Area: "Zindabazar", Upazila: "Kotwali", District: "Sylhet", Division: "Sylhet", Risky: true},
		{CRM: 10, Name: "Shakil Mia", Line1: "Station Road, Tongi Bazar", Area: "Tongi", Upazila: "Tongi", District: "Gazipur", Division: "Dhaka", Risky: true},
		{CRM: 16, Name: "Kamrul Islam", Line1: "Choto Bazar Road 9", Area: "Ganginarpar", Upazila: "Mymensingh Sadar", District: "Mymensingh", Division: "Mymensingh", Risky: true},
		{CRM: 34, Name: "Saiful Islam", Line1: "Bashail Road 4", Area: "Sadar", Upazila: "Narsingdi Sadar", District: "Narsingdi", Division: "Dhaka", Risky: true},
	}
	for i := range cs {
		cs[i].Phone = seedPhone(cs[i].CRM)
	}
	return cs
}()

// seedPlanItem is one demo order: its final status and age.
type seedPlanItem struct {
	Final    contracts.OrderStatus
	Age      time.Duration // created this long before now
	ViaVoice bool          // took the voice-confirmation path
	Customer int           // index in seedCustomers
	Channel  contracts.Channel
	Prepaid  string // "" | "full" | "advance"
}

// seedPlan builds the deterministic plan (oldest first, so order numbers rise with time).
func seedPlan() []seedPlanItem {
	r := rand.New(rand.NewPCG(20261118, 7))
	var plan []seedPlanItem
	// history: 25 delivered, 6 refused, 1 returned, 4 cancelled over days 6–90
	hist := []contracts.OrderStatus{}
	for range 25 {
		hist = append(hist, contracts.StatusDelivered)
	}
	for range 6 {
		hist = append(hist, contracts.StatusRefused)
	}
	hist = append(hist, contracts.StatusReturned)
	for range 4 {
		hist = append(hist, contracts.StatusCancelled)
	}
	r.Shuffle(len(hist), func(i, j int) { hist[i], hist[j] = hist[j], hist[i] })
	span := 84 * 24 * time.Hour
	for i, st := range hist {
		age := 90*24*time.Hour - time.Duration(float64(span)*float64(i)/float64(len(hist))) - time.Duration(r.IntN(10))*time.Hour
		plan = append(plan, seedPlanItem{Final: st, Age: age})
	}
	// open orders (age in hours)
	open := []struct {
		st  contracts.OrderStatus
		age float64
	}{
		{contracts.StatusDispatched, 100}, {contracts.StatusDispatched, 80}, {contracts.StatusDispatched, 60},
		{contracts.StatusDispatched, 44}, {contracts.StatusDispatched, 30}, {contracts.StatusDispatched, 26},
		{contracts.StatusAdvanceRequired, 30}, {contracts.StatusDraft, 40}, {contracts.StatusReadyForDispatch, 20},
		{contracts.StatusReadyForDispatch, 14}, {contracts.StatusVoiceConfirming, 12}, {contracts.StatusAdvanceRequired, 10},
		{contracts.StatusReadyForDispatch, 9}, {contracts.StatusPendingVerification, 8}, {contracts.StatusDraft, 7},
		{contracts.StatusReadyForDispatch, 6}, {contracts.StatusVoiceConfirming, 5}, {contracts.StatusPendingVerification, 4},
		{contracts.StatusReadyForDispatch, 4}, {contracts.StatusDraft, 3}, {contracts.StatusVoiceConfirming, 2},
		{contracts.StatusPendingVerification, 2}, {contracts.StatusPendingVerification, 1.2}, {contracts.StatusDraft, 1},
		{contracts.StatusPendingVerification, 0.5}, {contracts.StatusDraft, 0.4}, {contracts.StatusDraft, 0.2},
	}
	for _, x := range open {
		plan = append(plan, seedPlanItem{Final: x.st, Age: time.Duration(x.age * float64(time.Hour))})
	}
	slices.SortStableFunc(plan, func(a, b seedPlanItem) int { return int((b.Age - a.Age) / time.Minute) }) // oldest first
	// customers, channels, payment
	channels := []contracts.Channel{contracts.ChannelMessenger, contracts.ChannelMessenger, contracts.ChannelMessenger,
		contracts.ChannelMessenger, contracts.ChannelInstagram, contracts.ChannelInstagram, contracts.ChannelWhatsApp,
		contracts.ChannelWhatsApp, contracts.ChannelLiveStream, contracts.ChannelWeb, contracts.ChannelWeb, contracts.ChannelManual}
	risky, regular := []int{}, []int{}
	for i, c := range seedCustomers {
		if c.Risky {
			risky = append(risky, i)
		} else {
			regular = append(regular, i)
		}
	}
	refusals, prepaid := 0, 0
	for i := range plan {
		p := &plan[i]
		p.Channel = channels[r.IntN(len(channels))]
		switch {
		case p.Final == contracts.StatusRefused:
			p.Customer = risky[refusals%len(risky)]
			p.ViaVoice = true
			refusals++
		case p.Final == contracts.StatusAdvanceRequired, p.Final == contracts.StatusVoiceConfirming && r.IntN(2) == 0:
			p.Customer = risky[r.IntN(len(risky))]
		default:
			p.Customer = regular[r.IntN(len(regular))]
			p.ViaVoice = r.IntN(5) == 0
		}
		if p.Final == contracts.StatusDelivered && prepaid < 5 && r.IntN(4) == 0 {
			p.Prepaid = []string{"full", "advance"}[prepaid%2]
			prepaid++
		}
	}
	return plan
}

// seedPath is the status path from draft to final.
func seedPath(it seedPlanItem) []contracts.OrderStatus {
	pv, vc, ar, rd, ds := contracts.StatusPendingVerification, contracts.StatusVoiceConfirming, contracts.StatusAdvanceRequired,
		contracts.StatusReadyForDispatch, contracts.StatusDispatched
	verify := []contracts.OrderStatus{pv, rd}
	if it.ViaVoice {
		verify = []contracts.OrderStatus{pv, vc, rd}
	}
	switch it.Final {
	case contracts.StatusDraft:
		return nil
	case pv:
		return []contracts.OrderStatus{pv}
	case vc:
		return []contracts.OrderStatus{pv, vc}
	case ar:
		return []contracts.OrderStatus{pv, ar}
	case rd:
		return verify
	case ds:
		return append(verify, ds)
	case contracts.StatusDelivered, contracts.StatusRefused, contracts.StatusReturned:
		return append(append(verify, ds), it.Final)
	case contracts.StatusCancelled:
		if it.ViaVoice {
			return []contracts.OrderStatus{pv, vc, contracts.StatusCancelled}
		}
		return []contracts.OrderStatus{pv, contracts.StatusCancelled}
	}
	return nil
}

// stepGap is the delay before entering a status (deterministic per order).
func stepGap(st contracts.OrderStatus, zone string, salt int) time.Duration {
	j := time.Duration(salt%7) * 11 * time.Minute
	switch st {
	case contracts.StatusPendingVerification:
		return 15*time.Minute + j
	case contracts.StatusVoiceConfirming, contracts.StatusAdvanceRequired:
		return 20*time.Minute + j
	case contracts.StatusReadyForDispatch:
		return 50*time.Minute + j
	case contracts.StatusDispatched:
		return 5*time.Hour + 3*j
	case contracts.StatusDelivered, contracts.StatusRefused, contracts.StatusReturned:
		if zone == ZoneInsideDhaka {
			return 22*time.Hour + 2*j
		}
		return 50*time.Hour + 3*j
	case contracts.StatusCancelled:
		return 3*time.Hour + j
	}
	return time.Hour
}

var seedCouriers = []string{"steadfast", "pathao", "redx"}

var seedNotes = []string{"", "", "সন্ধ্যার পরে ডেলিভারি দিন", "Call before delivery", "", "Gift wrap please", "", "অফিসের ঠিকানায় পাঠাবেন"}

var seedReasons = map[contracts.OrderStatus][]string{
	contracts.StatusRefused:   {"customer refused at the door", "customer not reachable, parcel refused", "changed mind on delivery"},
	contracts.StatusReturned:  {"wrong address, undeliverable"},
	contracts.StatusCancelled: {"customer cancelled on chat", "duplicate order", "out of budget", "customer did not confirm"},
}

// seed creates the demo orders (idempotent; see the file comment).
func (s *service) seed(ctx context.Context, tenantID uuid.UUID) error {
	cat, err := s.catalog()
	if err != nil {
		s.d.Log.Warn("sales seed skipped: no product catalog (owlERP Stock) registered; run `owletly seed` again once stock is available")
		return nil
	}
	now := s.now()
	found, err := cat.SearchProducts(ctx, tenantID, "", 50)
	if err != nil {
		s.d.Log.Warn("sales seed skipped: catalog search failed", "err", err)
		return nil
	}
	var products []contracts.Product
	for _, p := range found {
		if !p.Active || p.VariantCount > 0 { // templates with variants are not sellable themselves
			continue
		}
		q, err := cat.QuotePrice(ctx, tenantID, p.ID, now)
		if err != nil || !q.Available || q.PreOrder || q.Price.Minor <= 0 {
			continue
		}
		products = append(products, p)
	}
	if len(products) == 0 {
		s.d.Log.Warn("sales seed skipped: the catalog has no sellable products yet; run `owletly seed` again after stock is seeded")
		return nil
	}
	slices.SortFunc(products, func(a, b contracts.Product) int {
		switch {
		case a.SKU < b.SKU:
			return -1
		case a.SKU > b.SKU:
			return 1
		}
		return 0
	})
	ctx = audit.WithActor(ctx, audit.System("sales.seed"))
	plan := seedPlan()
	created, resumed, skipped := 0, 0, 0
	for i, it := range plan {
		res, err := s.seedOrder(ctx, tenantID, i, it, products, now)
		if err != nil {
			return fmt.Errorf("sales seed: order %d (%s): %w", i, it.Final, err)
		}
		switch res {
		case "created":
			created++
		case "resumed":
			resumed++
		default:
			skipped++
		}
	}
	rmas, err := s.seedReturns(ctx, tenantID, plan)
	if err != nil {
		return fmt.Errorf("sales seed: returns: %w", err)
	}
	s.d.Log.Info("sales seed done", "created", created, "resumed", resumed, "unchanged", skipped, "products", len(products),
		"customer_returns_created", rmas)
	return nil
}

// seedReturns gives the returns screens something to show: customer RMAs on
// the two most recently delivered demo orders — one still requested, one
// received and refunded. Idempotent: an order that already has a customer
// return is left alone; nothing happens while the sales.returns flag is off.
func (s *service) seedReturns(ctx context.Context, tenantID uuid.UUID, plan []seedPlanItem) (int, error) {
	if s.returnsEnabled(ctx, tenantID) != nil {
		return 0, nil
	}
	var delivered []int
	for i := len(plan) - 1; i >= 0 && len(delivered) < 2; i-- { // plan is oldest first
		if plan[i].Final == contracts.StatusDelivered {
			delivered = append(delivered, i)
		}
	}
	reasons := []string{"size too small, wants to exchange for L", "colour differs from the photo"}
	created := 0
	for k, i := range delivered {
		id := seedOrderID(tenantID, i)
		o, err := s.get(ctx, tenantID, id)
		if isNotFound(err) || (err == nil && o.Status != contracts.StatusDelivered) || (err == nil && len(o.Lines) == 0) {
			continue
		}
		if err != nil {
			return created, err
		}
		existing, err := s.listReturns(ctx, tenantID, returnFilter{OrderID: &id, Limit: 20})
		if err != nil {
			return created, err
		}
		if slices.ContainsFunc(existing, func(r Return) bool { return r.Origin == ReturnOriginCustomer }) {
			continue
		}
		r, err := s.createReturn(ctx, tenantID, CreateReturnInput{OrderID: id, Reason: reasons[k],
			Lines: []returnLineRequest{{OrderLineID: o.Lines[0].ID, Qty: qty.Int(1)}}})
		if err != nil {
			return created, err
		}
		created++
		if k == 1 { // the older one has been through the whole RMA
			if r, err = s.receiveReturn(ctx, tenantID, r.ID, nil, nil); err != nil {
				return created, err
			}
			if _, err = s.refundReturn(ctx, tenantID, r.ID, nil, nil); err != nil {
				return created, err
			}
		}
	}
	return created, nil
}

func (s *service) seedOrder(ctx context.Context, tenantID uuid.UUID, i int, it seedPlanItem, products []contracts.Product,
	now time.Time) (string, error) {
	id := seedOrderID(tenantID, i)
	path := seedPath(it)
	createdAt := now.Add(-it.Age)
	open := !it.Final.Terminal()
	result := "unchanged"

	o, err := s.get(ctx, tenantID, id)
	switch {
	case err == nil:
	case isNotFound(err):
		if o, err = s.seedCreate(ctx, tenantID, i, it, products, createdAt); err != nil {
			return "", err
		}
		if o.ID == uuid.Nil {
			return "skipped", nil
		}
		result = "created"
	default:
		return "", err
	}
	// resume the path after the current status
	start := 0
	if o.Status != contracts.StatusDraft {
		k := slices.Index(path, o.Status)
		if k < 0 {
			return result, nil // moved elsewhere (e.g. auto-cancelled): leave it
		}
		start = k + 1
	}
	if start >= len(path) {
		return result, nil
	}
	if result == "unchanged" {
		result = "resumed"
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return "", err
	}
	zone := deliveryZone(o.ShippingAddress.District, cfg.InsideDhakaDistricts)
	at := o.CreatedAt
	if o.ConfirmedAt != nil && start > 0 {
		at = *o.ConfirmedAt
		for _, h := range o.History {
			if h.At.After(at) {
				at = h.At
			}
		}
	}
	sys := audit.System("sales.seed")
	for k := start; k < len(path); k++ {
		st := path[k]
		at = at.Add(stepGap(st, zone, i+k))
		if !at.Before(now) {
			at = now.Add(-time.Duration(len(path)-k) * time.Minute)
		}
		t := at
		opts := transitionOpts{Actor: &sys, At: &t, Seeding: true, SeedHold: open, SeedLive: open && k == len(path)-1}
		reason := ""
		switch st {
		case contracts.StatusPendingVerification:
			reason = "customer confirmed in chat"
		case contracts.StatusReadyForDispatch:
			reason = "verified"
			if it.ViaVoice {
				reason = "voice call confirmed"
			}
		case contracts.StatusVoiceConfirming:
			reason = "risk score in voice band"
		case contracts.StatusAdvanceRequired:
			reason = "high risk: advance fee requested"
		case contracts.StatusDispatched:
			reason = "handed to courier"
			opts.Courier = seedCouriers[i%len(seedCouriers)]
			opts.TrackingID = fmt.Sprintf("%s%08d", map[string]string{"steadfast": "SF", "pathao": "PT", "redx": "RX"}[opts.Courier], 26110000+i*37)
		case contracts.StatusDelivered:
			reason = "delivered, COD collected"
		default:
			if rs := seedReasons[st]; len(rs) > 0 {
				reason = rs[i%len(rs)]
			}
		}
		if _, err := s.transition(ctx, tenantID, id, st, reason, opts); err != nil {
			return "", fmt.Errorf("→ %s: %w", st, err)
		}
	}
	return result, nil
}

// seedBranch is the demo's second outlet (stock seeds "CTG", Chattogram Agrabad; public beta, track B1) when the
// workspace has one: every fourth demo order is taken there, so the branch filters, the branch P&L and the
// outlet's own stock moves have something to show. Nil when stock's port or the outlet is absent.
func (s *service) seedBranch(ctx context.Context, tenantID uuid.UUID) *contracts.Branch {
	br, ok := s.branches()
	if !ok {
		return nil
	}
	bs, err := br.ListBranches(ctx, tenantID)
	if err != nil {
		return nil
	}
	for _, b := range bs {
		if b.Code == "CTG" && !b.IsDefault && b.DefaultWarehouseID != nil {
			return &b
		}
	}
	return nil
}

// seedInStock reports whether the outlet's warehouse can serve q of the product right now (the seed reserves and
// ships at seed time, whatever the backdated order date).
func (s *service) seedInStock(ctx context.Context, tenantID uuid.UUID, b *contracts.Branch, productID uuid.UUID, q int64) bool {
	inv, err := s.inventory()
	if err != nil {
		return false
	}
	have, err := inv.Available(ctx, tenantID, productID, b.DefaultWarehouseID)
	return err == nil && have >= qty.Int(q)
}

// seedCreate creates the draft of a demo order, trying other products when a
// product was not sellable at the (backdated) order time.
func (s *service) seedCreate(ctx context.Context, tenantID uuid.UUID, i int, it seedPlanItem, products []contracts.Product,
	createdAt time.Time) (Order, error) {
	c := seedCustomers[it.Customer]
	r := rand.New(rand.NewPCG(uint64(i)+1, 42))
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Order{}, err
	}
	var branch *contracts.Branch
	if i%4 == 1 {
		branch = s.seedBranch(ctx, tenantID)
	}
	for attempt := 0; attempt < 6; attempt++ {
		n := 1 + r.IntN(3)
		if n > len(products) {
			n = len(products)
		}
		picked := map[int]bool{}
		var lines []lineRequest
		for tries := 0; len(lines) < n && tries < 4*len(products); tries++ {
			k := r.IntN(len(products))
			if picked[k] {
				continue
			}
			picked[k] = true
			q := int64(1)
			if r.IntN(4) == 0 {
				q = 2
			}
			if branch != nil && !s.seedInStock(ctx, tenantID, branch, products[k].ID, q) {
				continue // the outlet's own shelves must hold it: its lines ship from its warehouse
			}
			lines = append(lines, lineRequest{ProductID: products[k].ID, Qty: qty.Int(q)})
		}
		if len(lines) == 0 { // the outlet has nothing left to sell: a main-branch order instead
			branch = nil
			continue
		}
		in := createInput{Channel: it.Channel, Customer: contracts.Customer{Name: c.Name, Phone: c.Phone},
			ShippingAddress: contracts.Address{Line1: c.Line1, Area: c.Area, Upazila: c.Upazila, District: c.District,
				Division: c.Division, Country: "BD"},
			Lines: lines, Currency: "BDT", Notes: seedNotes[i%len(seedNotes)],
			seed: &seedMeta{ID: seedOrderID(tenantID, i), CreatedAt: createdAt, EmitEvents: it.Final == contracts.StatusDraft}}
		if branch != nil {
			id := branch.ID
			in.BranchID = &id
		}
		if it.Channel == contracts.ChannelMessenger && i%3 == 0 {
			in.Source = Source{AdID: fmt.Sprintf("dt-ad-%02d", i%5+1), CampaignID: "dt-winter-collection"}
		}
		if it.Prepaid != "" {
			p, err := s.price(ctx, tenantID, cfg, priceRequest{Currency: "BDT", Lines: lines, District: c.District, At: createdAt})
			if err != nil {
				if apperr.HasCode(err, "product_unavailable") {
					continue
				}
				return Order{}, err
			}
			in.PaymentMethod = "bkash"
			in.PrepaidMinor = p.Total
			if it.Prepaid == "advance" {
				in.PrepaidMinor = p.Delivery
			}
		}
		o, err := s.create(ctx, tenantID, in)
		if err == nil {
			return o, nil
		}
		if apperr.HasCode(err, "product_unavailable") || apperr.HasCode(err, "currency_mismatch") {
			continue
		}
		return Order{}, err
	}
	s.d.Log.Warn("sales seed: no sellable product combination for a demo order; skipped", "index", i)
	return Order{}, nil
}
