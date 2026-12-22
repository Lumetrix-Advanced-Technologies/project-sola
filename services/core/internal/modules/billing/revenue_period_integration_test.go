package billing

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// BUG-0548: the token figures follow each rail's days too. With a period of calendar dates, a Bangladesh-rail pack bought at
// 23:30 on 30 November in Dhaka is November's and one bought at 00:30 on 1 December (18:30 UTC on 30 November)
// December's; likewise an international-rail pack either side of midnight in Sydney (the ledger's per-rail bounds), and
// the liability is each rail's at its own month end. A free grant (a promotional bucket, which has no settlement account)
// follows its workspace's subscription rail (ADR-0028). With instants (UTC midnights) all of them fall into November. The
// test keeps its BUG-0548 name.
func TestTokenRevenueFollowsEachHoldersDays(t *testing.T) {
	h := newHarness(t)
	at := func(hh, mm int) time.Time { return time.Date(2026, 11, 30, hh, mm, 0, 0, time.UTC) }
	h.env.Clock.Set(at(10, 0))
	h.tokenMode(nil, contracts.TokenModeShadow)
	bd, au := h.tenant("BD", "BDT"), h.tenant("AU", "AUD")
	if h.view(bd).Rail != "bkash" || h.view(au).Rail != "stripe" { // their subscriptions name a grant's holder
		t.Fatal("rails")
	}
	pack := func(tid uuid.UUID, when time.Time, value int64, cur, holder, account string) {
		t.Helper()
		h.env.Clock.Set(when)
		op, err := h.s.tokenOpFor(h.ctx, tid)
		if err != nil {
			t.Fatal(err)
		}
		b := Bucket{ID: uuid.New(), TenantID: tid, Source: SourcePack, Pack: "pack_1k", TokensGranted: 1_000, ValueMinor: value, Currency: cur,
			Holder: holder, Account: account, ExpiresAt: when.AddDate(1, 0, 0)}
		if err := h.env.DB.InTenantTx(h.ctx, tid, func(tx pgx.Tx) error { _, err := h.s.grantBucket(h.ctx, tx, op, b); return err }); err != nil {
			t.Fatal(err)
		}
	}
	grant := func(tid uuid.UUID, when time.Time, tokens int64) {
		t.Helper()
		h.env.Clock.Set(when)
		h.grantTokens(tid, tokens)
	}
	pack(bd, at(17, 30), 9_000, "BDT", contracts.HolderLumetrix, contracts.AccountBkash) // Dhaka 30 Nov 23:30
	pack(bd, at(18, 30), 9_100, "BDT", contracts.HolderLumetrix, contracts.AccountBkash) // Dhaka 1 Dec 00:30
	pack(au, at(12, 30), 500, "AUD", contracts.HolderLumetrix, contracts.AccountStripe)  // Sydney 30 Nov 23:30 (AEDT)
	pack(au, at(13, 30), 510, "AUD", contracts.HolderLumetrix, contracts.AccountStripe)  // Sydney 1 Dec 00:30
	grant(bd, at(17, 30), 100)                                                           // Dhaka 30 Nov
	grant(bd, at(18, 30), 200)                                                           // Dhaka 1 Dec
	grant(au, at(12, 30), 400)                                                           // Sydney 30 Nov
	grant(au, at(13, 30), 800)                                                           // Sydney 1 Dec
	h.env.Clock.Set(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))

	b, err := ports.Get[contracts.Billing](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	type figures struct{ deferred, liability map[string]int64 }
	report := func(q contracts.RevenueQuery) (figures, int64) {
		t.Helper()
		rep, err := b.Revenue(h.ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		f := figures{map[string]int64{}, map[string]int64{}}
		for _, r := range rep.Tokens.Rows {
			if r.Holder != contracts.HolderLumetrix {
				t.Fatalf("token row of a holder other than Lumetrix: %+v", r)
			}
			f.deferred[r.Account] += r.DeferredInMinor // by settlement account: the rail's days follow the account (ADR-0028)
			f.liability[r.Account] += r.LiabilityMinor
		}
		var granted int64
		for _, r := range rep.Tokens.Promotional {
			if r.Source == SourceGrant {
				granted += r.Tokens
			}
		}
		return f, granted
	}
	nov, novGranted := report(contracts.RevenueQuery{FromDate: "2026-11-01", ToDate: "2026-12-01"})
	if nov.deferred[contracts.AccountBkash] != 9_000 || nov.deferred[contracts.AccountStripe] != 500 ||
		nov.liability[contracts.AccountBkash] != 9_000 || nov.liability[contracts.AccountStripe] != 500 {
		t.Fatalf("November by each rail's days: %+v", nov)
	}
	dec, decGranted := report(contracts.RevenueQuery{FromDate: "2026-12-01", ToDate: "2027-01-01"})
	if dec.deferred[contracts.AccountBkash] != 9_100 || dec.deferred[contracts.AccountStripe] != 510 ||
		dec.liability[contracts.AccountBkash] != 18_100 || dec.liability[contracts.AccountStripe] != 1_010 {
		t.Fatalf("December by each rail's days: %+v", dec)
	}
	if novGranted != 100+400 || decGranted != 200+800 {
		t.Fatalf("free grants by their workspace's rail's days: November %d, December %d", novGranted, decGranted)
	}
	// instants: the same bounds for every rail, so UTC November holds all of them
	inst, instGranted := report(contracts.RevenueQuery{From: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)})
	if inst.deferred[contracts.AccountBkash] != 18_100 || inst.deferred[contracts.AccountStripe] != 1_010 || instGranted != 1_500 {
		t.Fatalf("UTC November %+v, %d granted", inst, instGranted)
	}
}
