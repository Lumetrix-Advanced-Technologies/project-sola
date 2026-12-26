package checkout_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// crmDemoPhone re-derives crm's demo phones (kb/architecture/modules/crm.md): +880 + operator cycling
// 17,18,19,15,16,13 + "115000" + NN.
func crmDemoPhone(n int) string {
	ops := []string{"17", "18", "19", "15", "16", "13"}
	return fmt.Sprintf("+880%s115000%02d", ops[(n-1)%len(ops)], n)
}

// seedWorld gives the harness what the seeders of crm and sales leave behind: demo customers and their orders.
func (h *harness) seedWorld(t *testing.T) (placed []contracts.OrderSnapshot) {
	t.Helper()
	line := func(p contracts.Product, n int64) contracts.OrderLineInput {
		return contracts.OrderLineInput{ProductID: p.ID, Qty: qty.Int(n)}
	}
	type spec struct {
		ch  contracts.Channel
		st  contracts.OrderStatus
		age time.Duration
	}
	orders := []spec{
		{contracts.ChannelMessenger, contracts.StatusDispatched, 30 * time.Hour},
		{contracts.ChannelInstagram, contracts.StatusAdvanceRequired, 5 * time.Hour},
		{contracts.ChannelWhatsApp, contracts.StatusDelivered, 9 * 24 * time.Hour},
		{contracts.ChannelWeb, contracts.StatusDelivered, 20 * 24 * time.Hour},
		{contracts.ChannelMessenger, contracts.StatusReturned, 12 * 24 * time.Hour},
		{contracts.ChannelPOS, contracts.StatusDelivered, 3 * 24 * time.Hour}, // not a chat/web order: never a checkout link
		{contracts.ChannelMessenger, contracts.StatusDraft, time.Hour},        // a draft was never submitted
		{contracts.ChannelInstagram, contracts.StatusDelivered, 26 * 24 * time.Hour},
	}
	prods := []contracts.Product{h.hoodie, h.saree, h.shawl}
	for i, sp := range orders {
		ct := h.crm.add(contracts.Contact{Name: fmt.Sprintf("Demo Customer %d", i+1), Phone: crmDemoPhone(i + 1)})
		placed = append(placed, h.ord.addOrder(ct, sp.ch, sp.st, sp.age, line(prods[i%3], int64(1+i%2))))
	}
	return placed
}

func (h *harness) seed(t *testing.T) {
	t.Helper()
	if err := h.mod.(module.Seeder).Seed(context.Background(), h.env.Deps, h.tenant); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

func (h *harness) allLinks(t *testing.T) []checkout.LinkView {
	t.Helper()
	return testkit.StatusJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?limit=200", nil), 200).Data
}

func TestSeedMakesTheDemoTenantLookAlive(t *testing.T) {
	h := setup(t)
	placed := h.seedWorld(t)
	h.seed(t)

	// the three clickable demo carts: open, with the right customer context
	byKey := func(key string) checkout.LinkDetail {
		return h.detail(t, checkout.SeedLinkID(h.tenant, key))
	}
	winter := byKey("cart-winter-messenger")
	if winter.State != "open" || winter.Purpose != "checkout" || winter.Channel != contracts.ChannelMessenger || !winter.Seeded ||
		len(winter.Cart) != 2 || winter.URL == "" || winter.ContactID == nil {
		t.Fatalf("winter cart = %+v", winter.LinkView)
	}
	if ig := byKey("cart-instagram-new"); ig.State != "open" || ig.ContactID != nil || len(ig.Cart) != 1 {
		t.Errorf("instagram cart = %+v", ig.LinkView)
	}
	if wa := byKey("cart-whatsapp-bulk"); wa.State != "open" || wa.Channel != contracts.ChannelWhatsApp || wa.ContactID == nil {
		t.Errorf("whatsapp cart = %+v", wa.LinkView)
	}
	// the printed URL really opens the page, with the returning customer masked
	token := winter.URL[strings.LastIndex(winter.URL, "/")+1:]
	view := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200)
	if view.Prefill == nil || view.Prefill.Name != "Demo Customer 1" || !strings.Contains(view.Prefill.PhoneMasked, "•") || len(view.Lines) != 2 {
		t.Errorf("demo page = %+v / %+v", view.Prefill, view.Lines)
	}
	if view.Merchant.Name != "Dhaka Threads" {
		t.Errorf("merchant = %+v", view.Merchant)
	}

	// links that point at sales' orders: tracking for the dispatched one, an advance fee for the advance_required one
	links := h.allLinks(t)
	var status, advance, submitted, dead, revoked int
	for _, l := range links {
		switch {
		case l.Purpose == "order_status" && l.OrderID != nil && *l.OrderID == placed[0].ID && l.State == "open":
			status++
		case l.Purpose == "advance_fee" && l.OrderID != nil && *l.OrderID == placed[1].ID && l.State == "open" && l.AmountMinor != nil && *l.AmountMinor > 0:
			advance++
		}
		if l.Purpose == "checkout" && l.State == "submitted" {
			submitted++
		}
		if l.Purpose == "checkout" && (l.State == "expired") {
			dead++
		}
		if l.State == "revoked" {
			revoked++
		}
	}
	if status != 1 || advance != 1 {
		t.Errorf("status links = %d, advance links = %d, want 1 each", status, advance)
	}
	if submitted == 0 || submitted > 6 { // at most the six chat/web orders that are not draft, tracking or advance
		t.Errorf("submitted history = %d", submitted)
	}
	if dead != 12 || revoked != 2 {
		t.Errorf("unconverted history: expired = %d, revoked = %d (want 12 and 2)", dead, revoked)
	}

	// the funnel has real shape: opened < issued, some conversions, some rejected submits
	st := testkit.StatusJSON[checkout.Stats](t, h.api(t, "owner", "GET", "/stats?days=30", nil), 200)
	if st.Funnel.Issued < 15 || st.Funnel.Opened == 0 || st.Funnel.Opened >= st.Funnel.Issued || st.Funnel.Submitted != int64(submitted) ||
		st.Rates.Conversion == nil || st.Submissions.Rejected == 0 || st.Submissions.Accepted != int64(submitted) {
		t.Errorf("funnel = %+v rates = %+v submissions = %+v", st.Funnel, st.Rates, st.Submissions)
	}

	// settings: the demo store name and the stricter address form
	eff, err := h.env.Deps.Settings.Effective(context.Background(), h.tenant, checkout.ModuleID)
	if err != nil || eff["require_address_area"] != true {
		t.Errorf("settings after seed = %v, %v", eff, err)
	}

	// history is silent (consumers get live traffic only); the demo links announce themselves once
	h.env.Drain(t)
	ev := h.events(t, "checkout.")
	if n := count(ev, "checkout.link.issued"); n != 5 {
		t.Errorf("link.issued events = %d, want 5 (3 carts + status + advance)", n)
	}
	if count(ev, "checkout.link.completed") != 0 || count(ev, "checkout.submission.received") != 0 {
		t.Error("seeded history must not publish completed/submission events")
	}
}

func TestSeedIsIdempotentAndSurvivesUse(t *testing.T) {
	h := setup(t)
	h.seedWorld(t)
	h.seed(t)
	first := h.allLinks(t)
	h.env.Drain(t)
	issued := count(h.events(t, "checkout."), "checkout.link.issued")

	h.seed(t)
	h.seed(t)
	if again := h.allLinks(t); len(again) != len(first) {
		t.Fatalf("re-seeding changed the link count: %d -> %d", len(first), len(again))
	}
	h.env.Drain(t)
	if n := count(h.events(t, "checkout."), "checkout.link.issued"); n != issued {
		t.Errorf("re-seeding re-announced links: %d -> %d", issued, n)
	}

	// somebody orders through a demo link: the next `owletly seed` must not fail, and a fresh demo link takes its place
	id := checkout.SeedLinkID(h.tenant, "cart-instagram-new")
	d := h.detail(t, id)
	token := d.URL[strings.LastIndex(d.URL, "/")+1:]
	testkit.Status(t, h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit()), 201)
	h.seed(t)
	if got := h.detail(t, id); got.State != "submitted" {
		t.Errorf("the used demo link was touched: %s", got.State)
	}
	next := h.detail(t, checkout.SeedLinkID(h.tenant, "cart-instagram-new-r2"))
	if next.State != "open" || next.URL == "" || next.URL == d.URL {
		t.Errorf("replacement demo link = %+v", next.LinkView)
	}
	h.seed(t) // and that is stable too
	if h.detail(t, checkout.SeedLinkID(h.tenant, "cart-instagram-new-r2")).URL != next.URL {
		t.Error("the replacement demo link changed on re-seed")
	}
}

func TestSeedRenewsExpiredDemoLinks(t *testing.T) {
	h := setup(t)
	h.seedWorld(t)
	h.seed(t)
	id := checkout.SeedLinkID(h.tenant, "cart-winter-messenger")
	before := h.detail(t, id)

	// a month later the demo carts have died; revoke one by hand as well
	h.env.Clock.Advance(31 * 24 * time.Hour)
	h.env.RunJobs(t, checkout.JobExpire)
	if got := h.detail(t, id); got.State != "expired" {
		t.Fatalf("demo link after a month = %s", got.State)
	}
	if err := h.links.RevokeLink(context.Background(), h.tenant, checkout.SeedLinkID(h.tenant, "cart-whatsapp-bulk"), "demo cleanup"); err != nil {
		t.Fatal(err)
	}
	h.seed(t)
	after := h.detail(t, id)
	if after.State != "open" || after.URL == "" || after.URL == before.URL || after.ID != before.ID {
		t.Errorf("renewed link = %+v (before %s)", after.LinkView, before.URL)
	}
	if wa := h.detail(t, checkout.SeedLinkID(h.tenant, "cart-whatsapp-bulk")); wa.State != "open" {
		t.Errorf("revoked demo link was not brought back: %s", wa.State)
	}
	// the renewed URL works and the old one does not
	tok := after.URL[strings.LastIndex(after.URL, "/")+1:]
	testkit.Status(t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	old := before.URL[strings.LastIndex(before.URL, "/")+1:]
	if rec := h.pub(t, "GET", "/links/"+old, nil); rec.Code != 404 {
		t.Errorf("the old demo URL still works: %d", rec.Code)
	}
}

func TestSeedWithoutACatalogIsAHarmlessNoOp(t *testing.T) {
	mod := checkout.New()
	env := testkit.New(t, mod) // no stock/sales/crm providers at all
	if err := mod.(module.Seeder).Seed(context.Background(), env.Deps, env.Tenant); err != nil {
		t.Fatalf("seed without ports: %v", err)
	}
	var n int
	err := env.DB.InTenantReadTx(context.Background(), env.Tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM checkout.links`).Scan(&n)
	})
	if err != nil || n != 0 {
		t.Errorf("links after a no-op seed = %d, %v", n, err)
	}
	_ = uuid.Nil
}
