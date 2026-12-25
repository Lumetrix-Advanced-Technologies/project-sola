package pulse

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
	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/settings"
)

// Demo data for "Dhaka Threads Ltd." (`owletly seed`).
//
//   - Ads: the simulated Meta account act_dt_demo (integrations/ads/demo.go) is connected and synced for 60 days:
//     two campaigns (dt-winter-collection, dt-hijab-ctwa), six ads dt-ad-01…06, ≈৳220/day.
//   - Orders: sales' seeded orders are found through ports only — crm contacts by the documented demo phone
//     (crm.md §4.1, the key sales also uses), then Orders.ListOrdersByContact — and replayed through the SAME
//     projection code the live events use, walking each order along the status path its final status implies with
//     timestamps estimated from the snapshot (order_version 0, so the real sales events override them whenever
//     the relay delivers them).
//   - Marketing: a share of the orders earns an ad touch (a minority has two touches so first and last touch
//     differ), most orders get a checkout-link cart, and every past day gets a few conversations that never
//     ordered, so funnel and conversion rate are plausible. All of it is deterministic: ids are UUIDv5 of the
//     tenant and a stable key, so a second run changes nothing.
//   - Economics and KPIs are rebuilt and the alerts evaluated at the end.
//
// Everything degrades gracefully: without sales/crm ports only the ad spend is seeded and a log line says to
// run `owletly seed` again later; in live integration mode the demo ad account is not created (it would not exist
// at Meta).

var seedNS = uuid.MustParse("5b3d7e62-1f0a-5c4e-8d19-2e6a0b9c4f71")

func seedID(tenantID uuid.UUID, parts ...string) uuid.UUID {
	return uuid.NewSHA1(seedNS, []byte(tenantID.String()+":"+strings.Join(parts, ":")))
}

// hashOf is a stable 32-bit hash of its parts (deterministic "randomness" of the demo data).
func hashOf(parts ...string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.Join(parts, "|")))
	return h.Sum32()
}

// seedPhone is crm's coordination key for demo contact n (crm.md §4.1): "+880" + operator (cycling 17, 18, 19,
// 15, 16, 13) + "115000" + NN. sales uses the same key; pulse finds sales' seeded orders through it.
func seedPhone(n int) string {
	ops := []string{"17", "18", "19", "15", "16", "13"}
	return fmt.Sprintf("+880%s115000%02d", ops[(n-1)%len(ops)], n)
}

// demoAdSlots weights the demo ads: winter collection ads earn most conversations, the hijab CTWA ads the rest.
var demoAdSlots = []struct{ ad, campaign string }{
	{"dt-ad-01", "dt-winter-collection"}, {"dt-ad-01", "dt-winter-collection"}, {"dt-ad-01", "dt-winter-collection"}, {"dt-ad-01", "dt-winter-collection"},
	{"dt-ad-02", "dt-winter-collection"}, {"dt-ad-02", "dt-winter-collection"}, {"dt-ad-02", "dt-winter-collection"},
	{"dt-ad-03", "dt-winter-collection"}, {"dt-ad-03", "dt-winter-collection"}, {"dt-ad-03", "dt-winter-collection"},
	{"dt-ad-04", "dt-winter-collection"}, {"dt-ad-04", "dt-winter-collection"},
	{"dt-ad-05", "dt-hijab-ctwa"}, {"dt-ad-05", "dt-hijab-ctwa"}, {"dt-ad-05", "dt-hijab-ctwa"}, {"dt-ad-05", "dt-hijab-ctwa"}, {"dt-ad-05", "dt-hijab-ctwa"},
	{"dt-ad-06", "dt-hijab-ctwa"}, {"dt-ad-06", "dt-hijab-ctwa"}, {"dt-ad-06", "dt-hijab-ctwa"},
}

func demoAdFor(key string) (ad, campaign string) {
	s := demoAdSlots[hashOf("ad", key)%uint32(len(demoAdSlots))]
	return s.ad, s.campaign
}

// Seed implements module.Seeder.
func (m *Module) Seed(ctx context.Context, _ *module.Deps, tenantID uuid.UUID) error {
	return m.svc.seed(ctx, tenantID)
}

func (s *service) seed(ctx context.Context, tenantID uuid.UUID) error {
	ctx = audit.WithActor(ctx, audit.System("pulse.seed"))
	if err := s.seedAds(ctx, tenantID); err != nil {
		return fmt.Errorf("pulse seed: ads: %w", err)
	}
	orders := s.seedFindOrders(ctx, tenantID)
	if err := s.seedFunnel(ctx, tenantID, orders); err != nil {
		return fmt.Errorf("pulse seed: funnel: %w", err)
	}
	if err := s.seedOrders(ctx, tenantID, orders); err != nil {
		return fmt.Errorf("pulse seed: orders: %w", err)
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	today := clock.StartOfDayIn(s.now(), cfg.Zone())
	if _, err := s.rebuildEconomics(ctx, tenantID, DateRange{From: today.AddDate(0, 0, -89), To: today}); err != nil {
		return fmt.Errorf("pulse seed: rebuild: %w", err)
	}
	if _, err := s.evaluateAlerts(ctx, tenantID, cfg); err != nil {
		return fmt.Errorf("pulse seed: alerts: %w", err)
	}
	s.d.Log.Info("pulse seed done", "orders", len(orders))
	return nil
}

// seedAds connects the demo ad account and syncs 60 days of spend.
func (s *service) seedAds(ctx context.Context, tenantID uuid.UUID) error {
	if !s.d.Integr.Simulated() {
		s.d.Log.Warn("pulse seed: live integrations — the demo ad account is not created; connect a real Meta ad account instead")
		return nil
	}
	layer, err := s.d.Settings.Get(ctx, &tenantID, ModuleID)
	if err != nil {
		return err
	}
	eff, err := s.d.Settings.Effective(ctx, tenantID, ModuleID)
	if err != nil {
		return err
	}
	list, _ := eff["ad_account_ids"].([]any)
	if !slices.Contains(list, any(ads.DemoAccountID)) {
		next := settings.DeepMerge(layer, nil)
		next["ad_account_ids"] = append(append([]any{}, list...), ads.DemoAccountID)
		if _, err := s.d.Settings.Set(ctx, &tenantID, ModuleID, next, "seed"); err != nil {
			return err
		}
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	accounts, err := s.reconcileAccounts(ctx, tenantID, cfg)
	if err != nil {
		return err
	}
	for _, a := range accounts {
		if a.ExternalID != ads.DemoAccountID {
			continue
		}
		if a.Name == a.ExternalID {
			if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
				return s.st.updateAdAccount(ctx, tx, a.ID, "Dhaka Threads — Meta Ads", "active", s.now())
			}); err != nil {
				return err
			}
		}
		today := clock.DateIn(s.now(), cfg.Zone())
		if a.SyncedThrough != nil && a.SyncedThrough.Format("2006-01-02") >= today {
			continue // already up to date: seeding twice must not write another sync run
		}
		days := 0 // incremental when it has been synced before
		if a.SyncedThrough == nil {
			days = cfg.AdsBackfillDays
		}
		if res := s.syncAccount(ctx, tenantID, cfg, a, TriggerSeed, days); res.Status != "ok" {
			return fmt.Errorf("demo ad sync failed: %s", res.Error)
		}
	}
	s.ensureAdsSync(ctx, tenantID, cfg)
	return nil
}

// seedFindOrders returns sales' seeded orders (oldest first) found through crm and sales ports.
func (s *service) seedFindOrders(ctx context.Context, tenantID uuid.UUID) []contracts.OrderSnapshot {
	contacts, err := ports.Get[contracts.Contacts](s.d.Ports)
	if err != nil {
		s.d.Log.Warn("pulse seed: no contacts port (crm) — orders are not seeded; run `owletly seed` again once crm and sales are seeded")
		return nil
	}
	orders, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil {
		s.d.Log.Warn("pulse seed: no orders port (sales) — orders are not seeded; run `owletly seed` again once sales is seeded")
		return nil
	}
	seen := map[uuid.UUID]bool{}
	var out []contracts.OrderSnapshot
	for n := 1; n <= 45; n++ {
		c, err := contacts.FindByPhone(ctx, tenantID, seedPhone(n))
		if err != nil {
			continue
		}
		list, err := orders.ListOrdersByContact(ctx, tenantID, c.ID, 100)
		if err != nil {
			s.d.Log.Warn("pulse seed: listing orders failed", "contact", c.ID, "err", err)
			continue
		}
		for _, o := range list {
			if !seen[o.ID] {
				seen[o.ID] = true
				out = append(out, o)
			}
		}
	}
	slices.SortFunc(out, func(a, b contracts.OrderSnapshot) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return compareStrings(a.ID.String(), b.ID.String())
	})
	if len(out) == 0 {
		s.d.Log.Warn("pulse seed: no seeded orders found (sales/crm not seeded yet?) — only ad spend and funnel top are seeded")
	}
	return out
}

// seedFunnel writes the marketing side: touches / conversations / carts of the seeded orders and the
// conversations that never ordered.
func (s *service) seedFunnel(ctx context.Context, tenantID uuid.UUID, orders []contracts.OrderSnapshot) error {
	loc, err := s.dayZone(ctx, tenantID)
	if err != nil {
		return err
	}
	today := clock.StartOfDayIn(s.now(), loc)
	spendFrom := today.AddDate(0, 0, -59)
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		simulated := s.d.Integr.Simulated()
		for _, o := range orders {
			key := o.ID.String()
			conv := seedID(tenantID, "conversation", key)
			created := o.CreatedAt
			if o.Source.ConversationID != "" {
				if id, err := uuid.Parse(o.Source.ConversationID); err == nil {
					conv = id // closer's own conversation: pulse attaches its touch to it
				}
			}
			adOrder := simulated && !created.Before(spendFrom) && o.Source.AdID == "" && hashOf("share", key)%100 < 55
			startedAt := created.Add(-time.Duration(20+hashOf("lead", key)%220) * time.Minute)
			if adOrder {
				ad, camp := demoAdFor(key)
				if err := s.st.upsertConversation(ctx, tx, tenantID, conversation{ConversationID: conv, ContactID: o.ContactID, Channel: string(o.Channel),
					Source: "ad", AdRef: ad, CampaignRef: camp, StartedAt: startedAt, Seeded: true}, loc); err != nil {
					return err
				}
				if err := s.st.insertTouch(ctx, tx, tenantID, touchRow{ConversationID: conv, ContactID: o.ContactID, Channel: string(o.Channel), AdRef: ad,
					CampaignRef: camp, Source: "ad", TouchedAt: startedAt}); err != nil {
					return err
				}
				if hashOf("two", key)%10 == 0 { // an earlier touch on another ad: first touch ≠ last touch
					ad0, camp0 := demoAdFor(key + ":earlier")
					if ad0 != ad {
						earlier := startedAt.Add(-time.Duration(24+hashOf("gap", key)%48) * time.Hour)
						if err := s.st.insertTouch(ctx, tx, tenantID, touchRow{ConversationID: conv, ContactID: o.ContactID, Channel: string(o.Channel), AdRef: ad0,
							CampaignRef: camp0, Source: "ad", TouchedAt: earlier}); err != nil {
							return err
						}
					}
				}
			} else if o.Source.ConversationID == "" && hashOf("organic", key)%100 < 80 {
				if err := s.st.upsertConversation(ctx, tx, tenantID, conversation{ConversationID: conv, ContactID: o.ContactID, Channel: string(o.Channel),
					Source: "organic", StartedAt: startedAt, Seeded: true}, loc); err != nil {
					return err
				}
			}
			if hashOf("cart", key)%100 < 88 && o.Status != contracts.StatusDraft || o.Status == contracts.StatusDraft && hashOf("cart", key)%100 < 60 {
				issued := created.Add(-time.Duration(3+hashOf("cartlead", key)%25) * time.Minute)
				c := cart{JTI: seedID(tenantID, "cart", key), Channel: string(o.Channel), ConversationID: &conv, ContactID: o.ContactID, OrderID: &o.ID,
					Currency: o.Currency, IssuedAt: issued, Seeded: true}
				amt := o.Totals.Total.Minor
				c.AmountMinor = &amt
				if hashOf("open", key)%100 < 94 {
					t := issued.Add(time.Duration(1+hashOf("openlag", key)%9) * time.Minute)
					c.OpenedAt, c.CompletedAt = &t, &created
				}
				if err := s.st.upsertCart(ctx, tx, tenantID, c, loc); err != nil {
					return err
				}
			}
		}
		// conversations that never ordered, day by day (Friday and Saturday are busier)
		for d := spendFrom; d.Before(today); d = d.AddDate(0, 0, 1) {
			date := d.Format("2006-01-02")
			n := 4 + int(hashOf("convs", date)%7)
			if wd := d.Weekday(); wd == time.Friday || wd == time.Saturday {
				n += 3
			}
			for i := 0; i < n; i++ {
				key := fmt.Sprintf("%s:%d", date, i)
				at := d.Add(time.Duration(9*60+int(hashOf("t", key)%780)) * time.Minute)
				conv := seedID(tenantID, "top", key)
				ad, camp := "", ""
				source := "organic"
				if simulated && hashOf("src", key)%100 < 62 {
					ad, camp = demoAdFor(key)
					source = "ad"
				}
				channel := []string{"messenger", "messenger", "messenger", "instagram", "whatsapp"}[hashOf("ch", key)%5]
				if err := s.st.upsertConversation(ctx, tx, tenantID, conversation{ConversationID: conv, Channel: channel, Source: source, AdRef: ad,
					CampaignRef: camp, StartedAt: at, Seeded: true}, loc); err != nil {
					return err
				}
				if ad != "" {
					if err := s.st.insertTouch(ctx, tx, tenantID, touchRow{ConversationID: conv, Channel: channel, AdRef: ad, CampaignRef: camp, Source: "ad", TouchedAt: at}); err != nil {
						return err
					}
				}
				if hashOf("abandoned", key)%100 < 38 { // asked for a checkout link, never ordered
					issued := at.Add(time.Duration(4+hashOf("al", key)%20) * time.Minute)
					c := cart{JTI: seedID(tenantID, "cart", "top", key), Channel: channel, ConversationID: &conv, Currency: "BDT", IssuedAt: issued, Seeded: true}
					if hashOf("aopen", key)%100 < 55 {
						t := issued.Add(5 * time.Minute)
						c.OpenedAt = &t
					}
					if err := s.st.upsertCart(ctx, tx, tenantID, c, loc); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

// seedOrders replays the seeded orders through the live projection path.
func (s *service) seedOrders(ctx context.Context, tenantID uuid.UUID, orders []contracts.OrderSnapshot) error {
	for _, o := range orders {
		for _, f := range seedFactsPath(tenantID, o) {
			if err := s.projectOrderEvent(ctx, tenantID, f); err != nil {
				return fmt.Errorf("order %s (%s): %w", o.Number, f.Status, err)
			}
		}
	}
	return nil
}

// seedFactsPath turns an order snapshot into the sequence of facts its status history implies. Version 0 marks
// them as estimates: the real events (version ≥ 1) override every field.
func seedFactsPath(tenantID uuid.UUID, o contracts.OrderSnapshot) []orderFacts {
	base := orderFacts{OrderID: o.ID, Number: o.Number, Version: 0, Channel: string(o.Channel), ContactID: o.ContactID, Currency: o.Currency,
		PaymentMethod: o.PaymentMethod, TotalMinor: o.Totals.Total.Minor, TaxMinor: o.Totals.Tax.Minor, DeliveryChargeMinor: o.Totals.Delivery.Minor,
		DiscountMinor: o.Totals.Discount.Minor, PrepaidMinor: o.Totals.Paid.Minor, CreatedAt: o.CreatedAt, Seeded: true, Source: "organic",
		DeliveryZone: "outside_dhaka"}
	if d := strings.ToLower(strings.TrimSpace(o.ShippingAddress.District)); d == "dhaka" || d == "ঢাকা" {
		base.DeliveryZone = "inside_dhaka"
	}
	if o.BranchID != uuid.Nil { // the snapshot's branch (beta B1); a snapshot without one leaves the default branch
		b := o.BranchID
		base.BranchID = &b
	}
	if o.Source.AdID != "" {
		base.Source, base.AdRef = "ad", o.Source.AdID
	}
	base.PostID = o.Source.PostID
	if id, err := uuid.Parse(o.Source.ConversationID); err == nil {
		base.ConversationID = &id
	} else {
		id := seedID(tenantID, "conversation", o.ID.String())
		base.ConversationID = &id
	}
	for _, l := range o.Lines {
		base.Lines = append(base.Lines, factLine{ProductID: l.ProductID, SKU: l.SKU, Qty: l.Qty.String(), LineTotal: l.LineTotal.Minor})
	}
	placed := o.CreatedAt.Add(3 * time.Minute)
	if o.ConfirmedAt != nil {
		placed = *o.ConfirmedAt
	}
	final := o.UpdatedAt
	if final.Before(placed) {
		final = placed
	}
	base.ConfirmedAt = nil
	step := func(status string, at time.Time, confirmed bool) orderFacts {
		f := base
		f.Status, f.At = string(status), at
		if confirmed {
			c := placed
			f.ConfirmedAt = &c
		}
		return f
	}
	ready := placed.Add(min(50*time.Minute, final.Sub(placed)/4))
	transit := 50 * time.Hour
	if base.DeliveryZone == "inside_dhaka" {
		transit = 22 * time.Hour
	}
	dispatched := final.Add(-transit)
	if dispatched.Before(ready) {
		dispatched = ready.Add(final.Sub(ready) / 2)
	}
	switch o.Status {
	case contracts.StatusDraft:
		return []orderFacts{step("draft", o.CreatedAt, false)}
	case contracts.StatusPendingVerification:
		return []orderFacts{step("pending_verification", placed, true)}
	case contracts.StatusVoiceConfirming, contracts.StatusAdvanceRequired:
		return []orderFacts{step("pending_verification", placed, true), step(string(o.Status), final, true)}
	case contracts.StatusReadyForDispatch:
		return []orderFacts{step("pending_verification", placed, true), step("ready_for_dispatch", final, true)}
	case contracts.StatusDispatched:
		return []orderFacts{step("pending_verification", placed, true), step("ready_for_dispatch", ready, true), step("dispatched", final, true)}
	case contracts.StatusDelivered, contracts.StatusRefused, contracts.StatusReturned:
		fin := step(string(o.Status), final, true)
		if o.Status == contracts.StatusDelivered {
			c := o.Totals.Total.Minor - o.Totals.Paid.Minor
			fin.CODCollectedMinor = &c
		}
		return []orderFacts{step("pending_verification", placed, true), step("ready_for_dispatch", ready, true), step("dispatched", dispatched, true), fin}
	case contracts.StatusCancelled:
		if o.ConfirmedAt != nil {
			return []orderFacts{step("pending_verification", placed, true), step("cancelled", final, true)}
		}
		return []orderFacts{step("cancelled", final, false)}
	}
	return []orderFacts{step(string(o.Status), final, o.ConfirmedAt != nil)}
}
