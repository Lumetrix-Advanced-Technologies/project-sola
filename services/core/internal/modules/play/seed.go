package play

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/linktoken"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Demo data for "Dhaka Threads Ltd." (`owletly seed`).
//
// Four campaigns tell a believable story:
//
//   - "Winter Spin" (spin_wheel, active): 10% off, ৳100 off, free delivery, try again; ~20 plays in the last
//     three weeks, vouchers in every state (active, redeemed, expired).
//   - "Scratch & Save" (scratch_card, active): ৳50 / ৳200 off, free delivery, better luck; a few plays; the ৳200
//     prize has a stock of 25.
//   - "Monsoon Spin" (spin_wheel, ended two months ago): history for the stats screens.
//   - "Pohela Boishakh Spin" (draft): ready to configure.
//
// Players are crm's demo contacts, found through contracts.Contacts.FindByPhone with crm's documented
// coordination phones (crm.md §4.1: "+880" + op + "115000" + NN, op cycling 17, 18, 19, 15, 16, 13). A
// redeemed demo voucher points at that contact's most recent order (contracts.Orders.ListOrdersByContact)
// when owletly sales is installed; without orders it stays active. Everything has a deterministic id (UUIDv5 of
// tenant + key), so re-running the seed skips campaigns that exist. Seeding publishes NO events (closer
// would otherwise message demo customers) and marks seeded expired vouchers as already announced.

var seedNamespace = uuid.MustParse("6f3a1d52-0c44-5b2a-8e6d-706c61795345")

func seedID(tenantID uuid.UUID, kind, key string) uuid.UUID {
	return uuid.NewSHA1(seedNamespace, []byte(fmt.Sprintf("%s:%s:%s", tenantID, kind, key)))
}

var seedOps = []string{"17", "18", "19", "15", "16", "13"}

// seedPhone is crm's coordination key for demo contact n (1–40).
func seedPhone(n int) string { return fmt.Sprintf("+880%s115000%02d", seedOps[(n-1)%len(seedOps)], n) }

type seedPrize struct {
	label, labelBN, typ string
	value               int64
	weight              int
	maxAwards           *int
	minOrder            int64
	validityDays        int
	maxDiscount         *int64
	color               string
}

type seedPlay struct {
	contact  int // crm demo contact number
	prize    int // index into the campaign's prizes
	hoursAgo int
	redeem   bool // redeem when the contact has an order and the voucher is still valid
}

type seedCampaign struct {
	key, kind, name, nameBN string
	status                  string
	startedDaysAgo          int
	endsInDays              int // > 0: ends_at in the future; 0: no end
	endedDaysAgo            int // > 0: status ended
	budgetMinor             *int64
	maxPlays                int
	theme                   Theme
	prizes                  []seedPrize
	plays                   []seedPlay
	unusedLinks             []int // contacts who received a link and have not opened it
}

func i64(v int64) *int64 { return &v }
func ip(v int) *int      { return &v }

var seedCampaigns = []seedCampaign{
	{
		key: "winter-spin", kind: KindSpinWheel, name: "Winter Spin", nameBN: "শীতের স্পিন", status: StatusActive,
		startedDaysAgo: 22, endsInDays: 24, budgetMinor: i64(6_000_000), maxPlays: 1,
		theme: Theme{BrandName: "Dhaka Threads", Primary: "#CA8A04", Secondary: "#1C1917", Background: "#FBF8F2", Text: "#1C1917",
			Title: "Spin & save this winter", TitleBN: "শীতে স্পিন করুন, ছাড় জিতুন", Subtitle: "One spin per customer. Win a voucher for your next order.",
			SubtitleBN: "প্রত্যেকের জন্য একটি স্পিন। পরের অর্ডারে ব্যবহার করুন ভাউচার।", CTALabel: "Spin!", CTALabelBN: "ঘুরান!"},
		prizes: []seedPrize{
			{"10% off", "১০% ছাড়", PrizePercentOff, 1000, 30, nil, 100_000, 14, i64(50_000), "#F26B0F"},
			{"৳100 off", "১০০ টাকা ছাড়", PrizeAmountOff, 10_000, 25, nil, 80_000, 14, nil, "#CA8A04"},
			{"Free delivery", "ফ্রি ডেলিভারি", PrizeFreeDelivery, 0, 20, nil, 50_000, 7, nil, "#0E8C7E"},
			{"Try again", "আবার চেষ্টা করুন", PrizeNothing, 0, 25, nil, 0, 0, nil, "#57534E"},
		},
		plays: []seedPlay{
			{1, 0, 6, false}, {2, 1, 33, true}, {3, 3, 60, false}, {4, 2, 87, false}, {5, 0, 114, true}, {7, 3, 141, false},
			{8, 1, 168, false}, {9, 0, 195, true}, {10, 2, 222, false}, {11, 3, 249, false}, {12, 1, 276, true}, {13, 0, 303, false},
			{14, 3, 330, false}, {15, 2, 357, true}, {16, 0, 384, false}, {17, 1, 411, false}, {18, 3, 438, false}, {19, 0, 465, true},
			{20, 2, 492, false}, {21, 1, 519, false},
		},
		unusedLinks: []int{23, 24},
	},
	{
		key: "scratch-save", kind: KindScratchCard, name: "Scratch & Save", nameBN: "স্ক্র্যাচ করুন, বাঁচান", status: StatusActive,
		startedDaysAgo: 9, endsInDays: 40, budgetMinor: i64(3_000_000), maxPlays: 1,
		theme: Theme{BrandName: "Dhaka Threads", Primary: "#0E8C7E", Secondary: "#1C1917", Background: "#FBF8F2", Text: "#1C1917",
			Title: "Scratch the card, win a treat", TitleBN: "কার্ড স্ক্র্যাচ করুন, উপহার জিতুন", CTALabel: "Scratch", CTALabelBN: "স্ক্র্যাচ"},
		prizes: []seedPrize{
			{"৳50 off", "৫০ টাকা ছাড়", PrizeAmountOff, 5_000, 40, nil, 60_000, 10, nil, "#CA8A04"},
			{"৳200 off", "২০০ টাকা ছাড়", PrizeAmountOff, 20_000, 8, ip(25), 150_000, 10, nil, "#F26B0F"},
			{"Free delivery", "ফ্রি ডেলিভারি", PrizeFreeDelivery, 0, 22, nil, 0, 7, nil, "#0E8C7E"},
			{"Better luck next time", "পরেরবার ভালো কপাল", PrizeNothing, 0, 30, nil, 0, 0, nil, "#57534E"},
		},
		plays: []seedPlay{
			{26, 0, 9, false}, {27, 3, 40, false}, {28, 2, 71, true}, {29, 0, 102, false}, {31, 3, 133, false}, {32, 1, 164, true},
			{33, 0, 195, false}, {34, 2, 200, false},
		},
	},
	{
		key: "monsoon-spin", kind: KindSpinWheel, name: "Monsoon Spin", nameBN: "বর্ষার স্পিন", status: StatusEnded,
		startedDaysAgo: 96, endedDaysAgo: 62, budgetMinor: i64(1_500_000), maxPlays: 1,
		theme: Theme{BrandName: "Dhaka Threads", Primary: "#2563EB", Title: "Monsoon surprise", TitleBN: "বর্ষার চমক"},
		prizes: []seedPrize{
			{"5% off", "৫% ছাড়", PrizePercentOff, 500, 40, nil, 80_000, 14, i64(30_000), "#2563EB"},
			{"৳50 off", "৫০ টাকা ছাড়", PrizeAmountOff, 5_000, 20, nil, 60_000, 14, nil, "#CA8A04"},
			{"Try again", "আবার চেষ্টা করুন", PrizeNothing, 0, 40, nil, 0, 0, nil, "#57534E"},
		},
		plays: []seedPlay{
			{1, 0, 2200, true}, {2, 2, 2150, false}, {3, 1, 2100, true}, {4, 2, 2050, false}, {5, 0, 2000, false}, {7, 1, 1950, false},
			{8, 2, 1900, false}, {9, 0, 1850, true}, {10, 2, 1800, false}, {11, 1, 1750, false}, {12, 0, 1700, false}, {13, 2, 1650, false},
		},
	},
	{
		key: "boishakh-spin", kind: KindSpinWheel, name: "Pohela Boishakh Spin", nameBN: "পহেলা বৈশাখ স্পিন", status: StatusDraft,
		maxPlays: 2, budgetMinor: i64(4_000_000),
		theme: Theme{BrandName: "Dhaka Threads", Primary: "#D9363E", Title: "Shubho Noboborsho!", TitleBN: "শুভ নববর্ষ!"},
		prizes: []seedPrize{
			{"15% off", "১৫% ছাড়", PrizePercentOff, 1500, 20, nil, 120_000, 14, i64(80_000), "#D9363E"},
			{"Free delivery", "ফ্রি ডেলিভারি", PrizeFreeDelivery, 0, 30, nil, 0, 10, nil, "#0E8C7E"},
			{"Try again", "আবার চেষ্টা করুন", PrizeNothing, 0, 50, nil, 0, 0, nil, "#57534E"},
		},
	},
}

// seed implements module.Seeder.
func (s *service) seed(ctx context.Context, tenantID uuid.UUID) error {
	ctx = audit.WithActor(ctx, audit.System("play.seed"))
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	cp, err := ports.Get[contracts.Contacts](s.d.Ports)
	if err != nil {
		s.d.Log.Warn("play: seed skipped: the contacts port (owlKEEPER CRM) is not available; re-run `owletly seed` later")
		return nil
	}
	orders, _ := ports.Get[contracts.Orders](s.d.Ports) // optional: redeemed demo vouchers need real orders
	people := map[int]seedPerson{}
	person := func(n int) (seedPerson, bool) {
		if p, ok := people[n]; ok {
			return p, p.ID != uuid.Nil
		}
		p := seedPerson{}
		if c, err := cp.FindByPhone(ctx, tenantID, seedPhone(n)); err == nil {
			p.ID = c.ID
			if orders != nil {
				if os, err := orders.ListOrdersByContact(ctx, tenantID, c.ID, 5); err == nil && len(os) > 0 {
					p.OrderID = os[0].ID
				}
			}
		}
		people[n] = p
		return p, p.ID != uuid.Nil
	}
	now := s.now()
	for _, sc := range seedCampaigns {
		cid := seedID(tenantID, "campaign", sc.key)
		exists := false
		if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			_, err := s.st.getCampaign(ctx, tx, cid, false)
			if err == nil {
				exists = true
			} else if apperr.IsNotFound(err) {
				err = nil
			}
			return err
		}); err != nil {
			return err
		}
		if exists {
			continue
		}
		if err := s.seedCampaign(ctx, tenantID, cfg, sc, cid, now, person); err != nil {
			return fmt.Errorf("play: seed %s: %w", sc.key, err)
		}
	}
	return nil
}

type seedPerson struct{ ID, OrderID uuid.UUID }

func (s *service) seedCampaign(ctx context.Context, tenantID uuid.UUID, cfg Settings, sc seedCampaign, cid uuid.UUID, now time.Time,
	person func(int) (seedPerson, bool)) error {
	day := 24 * time.Hour
	c := Campaign{ID: cid, Kind: sc.kind, Name: sc.name, NameBN: sc.nameBN, Status: sc.status, BudgetMinor: sc.budgetMinor, Currency: "BDT",
		MaxPlaysPerContact: sc.maxPlays, Theme: sc.theme, Version: 1, CreatedAt: now.Add(-time.Duration(sc.startedDaysAgo+1) * day), UpdatedAt: now}
	if sc.status == StatusDraft {
		c.CreatedAt = now.Add(-3 * day)
	}
	if sc.startedDaysAgo > 0 {
		st := now.Add(-time.Duration(sc.startedDaysAgo) * day)
		c.StartsAt, c.StartedAt = &st, &st
	}
	if sc.endsInDays > 0 {
		e := now.Add(time.Duration(sc.endsInDays) * day)
		c.EndsAt = &e
	}
	if sc.endedDaysAgo > 0 {
		e := now.Add(-time.Duration(sc.endedDaysAgo) * day)
		c.EndsAt, c.EndedAt, c.UpdatedAt = &e, &e, e
	}
	cm := cfg.costModel()
	prizes := make([]Prize, len(sc.prizes))
	for i, sp := range sc.prizes {
		p := Prize{ID: seedID(cid, "prize", fmt.Sprint(i)), CampaignID: cid, Label: sp.label, LabelBN: sp.labelBN, Type: sp.typ, Value: sp.value,
			Weight: sp.weight, MaxAwards: sp.maxAwards, MinOrderMinor: sp.minOrder, MaxDiscountMinor: sp.maxDiscount, Color: sp.color,
			SortOrder: (i + 1) * 10, Active: true, CreatedAt: c.CreatedAt, UpdatedAt: c.CreatedAt}
		if sp.validityDays > 0 {
			p.ValidityDays = ip(sp.validityDays)
		}
		prizes[i] = p
	}

	type seededPlay struct {
		link    Link
		play    Play
		voucher *Voucher
	}
	var rows []seededPlay
	for i, sp := range sc.plays {
		who, ok := person(sp.contact)
		if !ok || sp.prize >= len(prizes) {
			continue
		}
		at := now.Add(-time.Duration(sp.hoursAgo) * time.Hour)
		pz := &prizes[sp.prize]
		pz.AwardedCount++
		cost := pz.ExpectedCost(cm)
		c.SpentMinor += cost
		c.PlaysCount++
		cand := make([]Candidate, 0, len(prizes))
		var roll, total int64
		for j, q := range prizes {
			cand = append(cand, Candidate{Prize: q, Cost: q.ExpectedCost(cm)})
			if j == sp.prize {
				roll = total + int64(q.Weight)/2 // lands inside the winner's slice, so Replay() re-derives it
			}
			total += int64(q.Weight)
		}
		pid := seedID(cid, "play", fmt.Sprint(i))
		lid := seedID(cid, "link", fmt.Sprint(i))
		cid2 := who.ID
		play := Play{ID: pid, CampaignID: cid, LinkID: &lid, ContactID: &cid2, PrizeID: &pz.ID, Outcome: OutcomeNothing, ExpectedCostMinor: cost,
			Currency: "BDT", PlayedAt: at, Audit: newAudit(cand, nil, Draw{Index: sp.prize, Roll: roll, Total: total}, Limits{})}
		exp := now.Add(day).Truncate(time.Second)
		if c.EndsAt != nil && c.EndsAt.Before(exp) {
			exp = *c.EndsAt
		}
		link := Link{ID: lid, CampaignID: cid, ContactID: &cid2, ExpiresAt: exp, IssuedVia: ViaSeed, CreatedAt: at.Add(-time.Hour),
			OpenedAt: ptr(at.Add(-2 * time.Minute)), LastPlayedAt: &at, PlaysCount: 1}
		link.TokenHash = linktoken.Hash(s.sign.Token(lid, tenantID, link.ExpiresAt))
		sr := seededPlay{link: link, play: play}
		if pz.GivesVoucher() {
			c.AwardsCount++
			days := cfg.DefaultVoucherValidityDays
			if pz.ValidityDays != nil {
				days = *pz.ValidityDays
			}
			v := Voucher{ID: seedID(cid, "voucher", fmt.Sprint(i)), Code: seedCode(tenantID, cid, i, cfg.VoucherCodeLength), ContactID: &cid2, CampaignID: cid,
				PrizeID: &pz.ID, PlayID: &pid, Type: pz.Type, MinOrderMinor: pz.MinOrderMinor, MaxDiscountMinor: pz.MaxDiscountMinor, Currency: "BDT",
				IssuedAt: at, ExpiresAt: at.Add(time.Duration(days) * day), CreatedAt: at}
			if pz.Type == PrizePercentOff || pz.Type == PrizeAmountOff {
				v.Value = pz.Value
			}
			if red := at.Add(30 * time.Hour); sp.redeem && who.OrderID != uuid.Nil && red.Before(now) && red.Before(v.ExpiresAt) {
				d := seedDiscount(v, cfg)
				v.RedeemedAt, v.OrderID, v.DiscountMinor = &red, ptr(who.OrderID), &d
			}
			play.VoucherID, play.Outcome = &v.ID, OutcomeWin
			sr.play = play
			sr.voucher = &v
		}
		rows = append(rows, sr)
	}
	for _, n := range sc.unusedLinks {
		if who, ok := person(n); ok {
			cid2 := who.ID
			lid := seedID(cid, "link-unused", fmt.Sprint(n))
			at := now.Add(-5 * time.Hour)
			link := Link{ID: lid, CampaignID: cid, ContactID: &cid2, ExpiresAt: now.Add(67 * time.Hour).Truncate(time.Second), IssuedVia: ViaSeed, CreatedAt: at}
			link.TokenHash = linktoken.Hash(s.sign.Token(lid, tenantID, link.ExpiresAt))
			rows = append(rows, seededPlay{link: link})
		}
	}

	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.insertCampaign(ctx, tx, tenantID, c); err != nil {
			return err
		}
		for _, p := range prizes {
			if err := s.st.insertPrize(ctx, tx, tenantID, p); err != nil {
				return err
			}
		}
		for _, r := range rows {
			if err := s.st.insertLink(ctx, tx, tenantID, r.link); err != nil {
				return err
			}
			if r.voucher != nil {
				if ok, err := s.st.insertVoucher(ctx, tx, tenantID, *r.voucher); err != nil || !ok {
					if err == nil {
						err = fmt.Errorf("voucher code collision")
					}
					return err
				}
				if !now.Before(r.voucher.ExpiresAt) { // already expired: nothing to announce
					if _, err := tx.Exec(ctx, `UPDATE play.vouchers SET expiry_notified_at=expires_at WHERE id=$1`, r.voucher.ID); err != nil {
						return err
					}
				}
			}
			if r.play.ID != uuid.Nil {
				if err := s.st.insertPlay(ctx, tx, tenantID, r.play, "seed"); err != nil {
					return err
				}
			}
		}
		if c.Status == StatusActive {
			return s.scheduleTick(ctx, tx, tenantID, c.StartsAt, c.EndsAt)
		}
		return nil
	})
}

// seedDiscount is the demo discount a redeemed voucher "applied" (what a typical order would have got).
func seedDiscount(v Voucher, cfg Settings) int64 {
	switch v.Type {
	case PrizePercentOff:
		d := mulDivHalfUp(max(cfg.AssumedOrderValueMinor, v.MinOrderMinor), v.Value, 10000)
		if v.MaxDiscountMinor != nil && d > *v.MaxDiscountMinor {
			d = *v.MaxDiscountMinor
		}
		return d
	case PrizeAmountOff:
		return v.Value
	case PrizeFreeDelivery:
		return 7000
	}
	return 0
}

// seedCode is a deterministic, alphabet-valid voucher code for demo data.
func seedCode(tenantID, campaignID uuid.UUID, n, length int) string {
	h := seedID(tenantID, "code:"+campaignID.String(), fmt.Sprint(n))
	out := make([]byte, 0, length)
	for i := 0; len(out) < length; i++ {
		out = append(out, codeAlphabet[int(h[i%16])%len(codeAlphabet)])
		if i%16 == 15 {
			h = seedID(tenantID, "code:"+h.String(), fmt.Sprint(i))
		}
	}
	return string(out)
}
