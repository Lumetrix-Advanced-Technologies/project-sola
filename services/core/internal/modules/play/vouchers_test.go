package play_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/play"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// won is a voucher won through the public API.
type won struct {
	Campaign campaignView
	Contact  contracts.Contact
	ID       uuid.UUID
	Code     string
}

// win plays a campaign whose only prize is spec, so the play always wins, and returns the voucher.
func (h *harness) win(spec prizeSpec, extra ...map[string]any) won {
	h.t.Helper()
	var e map[string]any
	if len(extra) > 0 {
		e = extra[0]
	}
	c := h.liveCampaign(e, spec)
	who := h.person("Winner")
	r := h.mustPlay(h.link(c.ID, who.ID).Token)
	if r.VoucherCode == nil {
		h.t.Fatalf("expected a win: %+v", r)
	}
	vs := api[page[play.Voucher]](h, "GET", "/vouchers?code="+*r.VoucherCode, nil, 200).Data
	if len(vs) != 1 {
		h.t.Fatalf("voucher lookup: %+v", vs)
	}
	return won{Campaign: c, Contact: who, ID: vs[0].ID, Code: *r.VoucherCode}
}

func check(h *harness, code string, contact *uuid.UUID, subtotalMinor int64) (contracts.VoucherQuote, error) {
	return h.vouchers().Validate(context.Background(), h.env.Tenant, contracts.VoucherCheck{Code: code, ContactID: contact,
		Subtotal: money.BDT(subtotalMinor), Delivery: money.BDT(7000)})
}

func TestVoucherValidate(t *testing.T) {
	h := setup(t)
	w := h.win(percent("10% off", 1000, 1))
	me := &w.Contact.ID

	q, err := check(h, w.Code, me, 200000)
	if err != nil || q.Type != contracts.VoucherPercentOff || q.Discount.Minor != 20000 || q.Discount.Currency != "BDT" || q.FreeDelivery ||
		q.CampaignID != w.Campaign.ID || q.Code != w.Code || !q.ExpiresAt.After(h.env.Clock.Now()) {
		t.Fatalf("quote: %+v %v", q, err)
	}
	// customers type codes in lower case, with the group separator, with stray spaces
	typed := " " + strings.ToLower(w.Code[:4]) + "-" + strings.ToLower(w.Code[4:]) + " "
	if q2, err := check(h, typed, me, 200000); err != nil || q2.Code != w.Code {
		t.Fatalf("typed code: %+v %v", q2, err)
	}
	for name, tc := range map[string]struct {
		code    string
		contact *uuid.UUID
		sub     int64
		want    error
	}{
		"unknown":        {"ZZZZZZZZ", me, 200000, contracts.ErrVoucherNotFound},
		"wrong shape":    {"123", me, 200000, contracts.ErrVoucherNotFound},
		"empty":          {"", me, 200000, contracts.ErrVoucherNotFound},
		"below minimum":  {w.Code, me, 99999, contracts.ErrVoucherMinOrder},
		"other customer": {w.Code, ptrTo(ids.New()), 200000, contracts.ErrVoucherWrongContact},
		"no customer":    {w.Code, nil, 200000, contracts.ErrVoucherWrongContact},
	} {
		if _, err := check(h, tc.code, tc.contact, tc.sub); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	// validating is read-only
	if vs := api[page[play.Voucher]](h, "GET", "/vouchers?code="+w.Code, nil, 200).Data; vs[0].Status != "active" || vs[0].OrderID != nil {
		t.Fatalf("validate consumed the voucher: %+v", vs[0])
	}
	// a capped percentage
	capped := h.win(prizeSpec{"label": "10% up to ৳50", "type": "percent_off", "value": 1000, "weight": 1, "max_discount_minor": 5000})
	if q, err := check(h, capped.Code, &capped.Contact.ID, 1_000_000); err != nil || q.Discount.Minor != 5000 {
		t.Fatalf("capped: %+v %v", q, err)
	}
	// free delivery and amount off
	fd := h.win(freeDelivery(1))
	if q, err := check(h, fd.Code, &fd.Contact.ID, 5000); err != nil || !q.FreeDelivery || q.Discount.Minor != 0 || q.Type != contracts.VoucherFreeDelivery {
		t.Fatalf("free delivery: %+v %v", q, err)
	}
	ao := h.win(amountOff("৳100 off", 10000, 1))
	if q, err := check(h, ao.Code, &ao.Contact.ID, 4000); err != nil || q.Discount.Minor != 4000 {
		t.Fatalf("amount off is capped at the subtotal: %+v %v", q, err)
	}
	// expiry
	h.advance(15 * 24 * time.Hour)
	if _, err := check(h, w.Code, me, 200000); !errors.Is(err, contracts.ErrVoucherExpired) {
		t.Fatalf("expired: %v", err)
	}
}

func ptrTo[T any](v T) *T { return &v }

func TestVoucherRedeemAndRelease(t *testing.T) {
	h := setup(t)
	w := h.win(percent("10% off", 1000, 1))
	ctx := context.Background()
	vs := h.vouchers()
	order1, order2 := ids.New(), ids.New()

	if _, err := check(h, w.Code, &w.Contact.ID, 200000); err != nil { // sales prices the draft: quote 20 000
		t.Fatal(err)
	}
	if err := vs.Redeem(ctx, h.env.Tenant, w.Code, order1); err != nil {
		t.Fatal(err)
	}
	if err := vs.Redeem(ctx, h.env.Tenant, w.Code, order1); err != nil { // idempotent for the same order
		t.Fatalf("replay: %v", err)
	}
	if err := vs.Redeem(ctx, h.env.Tenant, w.Code, order2); !errors.Is(err, contracts.ErrVoucherUsed) {
		t.Fatalf("second order: %v", err)
	}
	if _, err := check(h, w.Code, &w.Contact.ID, 200000); !errors.Is(err, contracts.ErrVoucherUsed) {
		t.Fatalf("validate after redeem: %v", err)
	}
	v := api[play.Voucher](h, "GET", "/vouchers/"+w.ID.String(), nil, 200)
	if v.Status != "redeemed" || v.OrderID == nil || *v.OrderID != order1 || v.DiscountMinor == nil || *v.DiscountMinor != 20000 {
		t.Fatalf("voucher: %+v", v)
	}

	// release: wrong order is a no-op, the right one frees it, replays are harmless, then it works again
	if err := vs.Release(ctx, h.env.Tenant, w.Code, order2); err != nil {
		t.Fatalf("release by a stranger: %v", err)
	}
	if v := api[play.Voucher](h, "GET", "/vouchers/"+w.ID.String(), nil, 200); v.Status != "redeemed" {
		t.Fatal("a stranger's release freed the voucher")
	}
	for i := 0; i < 2; i++ {
		if err := vs.Release(ctx, h.env.Tenant, w.Code, order1); err != nil {
			t.Fatalf("release %d: %v", i, err)
		}
	}
	v = api[play.Voucher](h, "GET", "/vouchers/"+w.ID.String(), nil, 200)
	if v.Status != "active" || v.OrderID != nil || v.DiscountMinor != nil || v.ReleasedCount != 1 {
		t.Fatalf("released: %+v", v)
	}
	if err := vs.Redeem(ctx, h.env.Tenant, w.Code, order2); err != nil {
		t.Fatalf("redeem after release: %v", err)
	}
	if err := vs.Release(ctx, h.env.Tenant, "ZZZZZZZZ", order1); !errors.Is(err, contracts.ErrVoucherNotFound) {
		t.Fatalf("release unknown: %v", err)
	}
	if err := vs.Redeem(ctx, h.env.Tenant, "ZZZZZZZZ", order1); !errors.Is(err, contracts.ErrVoucherNotFound) {
		t.Fatalf("redeem unknown: %v", err)
	}

	// events: redeemed twice (order1, order2), released once; carry ids, never the code
	h.env.Drain(t)
	red := h.eventsOf(play.EventVoucherRedeemed)
	if len(red) != 2 || red[0]["voucher_id"] != w.ID.String() || red[0]["order_id"] != order1.String() || red[0]["discount_minor"] != float64(20000) || red[0]["currency"] != "BDT" {
		t.Fatalf("redeemed events: %v", red)
	}
	if rel := h.eventsOf(play.EventVoucherReleased); len(rel) != 1 || rel[0]["order_id"] != order1.String() {
		t.Fatalf("released events: %v", rel)
	}
	for _, typ := range []string{play.EventVoucherRedeemed, play.EventVoucherReleased, play.EventVoucherIssued} {
		for _, e := range h.eventsOf(typ) {
			for k, val := range e {
				if s, ok := val.(string); ok && strings.EqualFold(s, w.Code) {
					t.Fatalf("%s carries the code in %q", typ, k)
				}
			}
		}
	}
	// expiry beats redeem
	h.advance(15 * 24 * time.Hour)
	other := h.win(amountOff("৳50 off", 5000, 1))
	h.advance(15 * 24 * time.Hour)
	if err := vs.Redeem(ctx, h.env.Tenant, other.Code, ids.New()); !errors.Is(err, contracts.ErrVoucherExpired) {
		t.Fatalf("redeem expired: %v", err)
	}
}

func TestVoucherRedeemIsAtomicUnderRaces(t *testing.T) {
	h := setup(t)
	w := h.win(amountOff("৳50 off", 5000, 1))
	var wg sync.WaitGroup
	var okN, usedN atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch err := h.vouchers().Redeem(context.Background(), h.env.Tenant, w.Code, ids.New()); {
			case err == nil:
				okN.Add(1)
			case errors.Is(err, contracts.ErrVoucherUsed):
				usedN.Add(1)
			default:
				t.Errorf("unexpected: %v", err)
			}
		}()
	}
	wg.Wait()
	if okN.Load() != 1 || usedN.Load() != 7 {
		t.Fatalf("ok=%d used=%d", okN.Load(), usedN.Load())
	}
	h.env.Drain(t)
	if n := h.eventCount(play.EventVoucherRedeemed); n != 1 {
		t.Fatalf("%d redeemed events for one redemption", n)
	}
}

// sales calls the port inside its own transaction (db.WithTx): the redemption must commit or roll back with it.
func TestVoucherRedeemJoinsTheCallersTransaction(t *testing.T) {
	h := setup(t)
	w := h.win(amountOff("৳50 off", 5000, 1))
	order := ids.New()
	boom := errors.New("order failed after the voucher was redeemed")
	err := h.env.DB.InTenantTx(context.Background(), h.env.Tenant, func(tx pgx.Tx) error {
		ctx := db.WithTx(context.Background(), tx)
		if err := h.vouchers().Redeem(ctx, h.env.Tenant, w.Code, order); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("tx: %v", err)
	}
	if v := api[play.Voucher](h, "GET", "/vouchers/"+w.ID.String(), nil, 200); v.Status != "active" {
		t.Fatalf("a rolled-back order left the voucher %s", v.Status)
	}
	if h.eventCount(play.EventVoucherRedeemed) != 0 {
		t.Fatal("the redeemed event escaped the rollback")
	}
	// committing keeps it
	err = h.env.DB.InTenantTx(context.Background(), h.env.Tenant, func(tx pgx.Tx) error {
		return h.vouchers().Redeem(db.WithTx(context.Background(), tx), h.env.Tenant, w.Code, order)
	})
	if err != nil {
		t.Fatal(err)
	}
	if v := api[play.Voucher](h, "GET", "/vouchers/"+w.ID.String(), nil, 200); v.Status != "redeemed" {
		t.Fatalf("committed: %s", v.Status)
	}
}

func TestVoidVoucher(t *testing.T) {
	h := setup(t)
	w := h.win(amountOff("৳50 off", 5000, 1))
	id := "/vouchers/" + w.ID.String()
	v := api[play.Voucher](h, "POST", id+"/void", map[string]any{"reason": "issued by mistake"}, 200)
	if v.Status != "voided" || v.VoidReason != "issued by mistake" || v.VoidedAt == nil {
		t.Fatalf("void: %+v", v)
	}
	// a voided voucher is "not found" for the shop, and cannot be redeemed
	if _, err := check(h, w.Code, &w.Contact.ID, 100000); !errors.Is(err, contracts.ErrVoucherNotFound) {
		t.Fatalf("validate voided: %v", err)
	}
	if err := h.vouchers().Redeem(context.Background(), h.env.Tenant, w.Code, ids.New()); !errors.Is(err, contracts.ErrVoucherNotFound) {
		t.Fatalf("redeem voided: %v", err)
	}
	api[play.Voucher](h, "POST", id+"/void", nil, 200) // idempotent, keeps the first reason
	if again := api[play.Voucher](h, "GET", id, nil, 200); again.VoidReason != "issued by mistake" {
		t.Fatalf("reason overwritten: %+v", again)
	}
	if st := api[page[play.Voucher]](h, "GET", "/vouchers?status=voided", nil, 200).Data; len(st) != 1 {
		t.Fatalf("status filter: %+v", st)
	}
	// a redeemed voucher cannot be voided: the order owns it
	w2 := h.win(amountOff("৳50 off", 5000, 1))
	if err := h.vouchers().Redeem(context.Background(), h.env.Tenant, w2.Code, ids.New()); err != nil {
		t.Fatal(err)
	}
	h.problem("POST", "/v1/play/vouchers/"+w2.ID.String()+"/void", h.owner, nil, 409, "voucher_redeemed")
	h.problem("POST", "/v1/play/vouchers/"+uuid.NewString()+"/void", h.owner, nil, 404, "not_found")
	h.problem("POST", "/v1/play/vouchers/"+w2.ID.String()+"/void", h.owner, map[string]any{"reason": strings.Repeat("x", 201)}, 400, "validation_failed")
}

func TestVoucherListFilters(t *testing.T) {
	h := setup(t)
	a := h.win(amountOff("৳50 off", 5000, 1), map[string]any{"name": "A"})
	b := h.win(amountOff("৳50 off", 5000, 1), map[string]any{"name": "B"})
	if err := h.vouchers().Redeem(context.Background(), h.env.Tenant, b.Code, ids.New()); err != nil {
		t.Fatal(err)
	}
	list := func(q string) []play.Voucher { return api[page[play.Voucher]](h, "GET", "/vouchers"+q, nil, 200).Data }
	if len(list("")) != 2 || len(list("?campaign_id="+a.Campaign.ID.String())) != 1 || len(list("?contact_id="+b.Contact.ID.String())) != 1 ||
		len(list("?status=redeemed")) != 1 || len(list("?status=active")) != 1 || len(list("?status=expired")) != 0 || len(list("?code="+strings.ToLower(a.Code))) != 1 {
		t.Fatal("voucher filters")
	}
	h.problem("GET", "/v1/play/vouchers?status=lost", h.owner, nil, 400, "validation_failed")
	if got := list("?status=active")[0]; got.PrizeLabel != "৳50 off" || got.DisplayCode != play.FormatCode(got.Code) {
		t.Fatalf("list row: %+v", got)
	}
	h.advance(15 * 24 * time.Hour)
	if len(list("?status=expired")) != 1 || len(list("?status=active")) != 0 {
		t.Fatal("expiry is derived from the clock")
	}
}

func TestPortExtrasForCloser(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	vs := h.vouchers()
	w := h.win(prizeSpec{"label": "৳50 off", "type": "amount_off", "value": 5000, "weight": 1, "validity_days": 5})

	info, err := vs.GetVoucher(ctx, h.env.Tenant, w.ID)
	if err != nil || info.Code != w.Code || info.DisplayCode != play.FormatCode(w.Code) || info.Status != "active" || info.Type != "amount_off" ||
		info.Value != 5000 || info.ContactID == nil || *info.ContactID != w.Contact.ID || info.CampaignID != w.Campaign.ID {
		t.Fatalf("GetVoucher: %+v %v", info, err)
	}
	if _, err := vs.GetVoucher(ctx, h.env.Tenant, ids.New()); !errors.Is(err, contracts.ErrVoucherNotFound) {
		t.Fatalf("GetVoucher unknown: %v", err)
	}
	// the closer flow: play.voucher.issued → GetVoucher(voucher_id) → the code to send
	h.env.Drain(t)
	issued := h.eventsOf(play.EventVoucherIssued)
	if len(issued) != 1 || issued[0]["voucher_id"] != w.ID.String() || issued[0]["value_minor"] != float64(5000) || issued[0]["contact_id"] != w.Contact.ID.String() {
		t.Fatalf("issued event: %v", issued)
	}

	// ContactVouchers: usable ones only, soonest expiry first
	long := h.win(prizeSpec{"label": "long", "type": "amount_off", "value": 100, "weight": 1, "validity_days": 30})
	_ = long
	mine, err := vs.ContactVouchers(ctx, h.env.Tenant, w.Contact.ID)
	if err != nil || len(mine) != 1 || mine[0].ID != w.ID {
		t.Fatalf("ContactVouchers: %+v %v", mine, err)
	}
	if err := vs.Redeem(ctx, h.env.Tenant, w.Code, ids.New()); err != nil {
		t.Fatal(err)
	}
	if mine, _ := vs.ContactVouchers(ctx, h.env.Tenant, w.Contact.ID); len(mine) != 0 {
		t.Fatalf("redeemed vouchers still listed: %+v", mine)
	}
	if none, err := vs.ContactVouchers(ctx, h.env.Tenant, ids.New()); err != nil || len(none) != 0 {
		t.Fatalf("stranger: %+v %v", none, err)
	}

	// IssueGameLink / ActiveCampaigns
	camps, err := vs.ActiveCampaigns(ctx, h.env.Tenant)
	if err != nil || len(camps) != 2 || camps[0].Kind != contracts.GameSpinWheel {
		t.Fatalf("ActiveCampaigns: %+v %v", camps, err)
	}
	target := h.liveCampaign(map[string]any{"kind": "scratch_card", "name": "Scratch"}, amountOff("৳50 off", 5000, 1))
	who := h.person("Karim")
	link, err := vs.IssueGameLink(ctx, h.env.Tenant, contracts.GameLinkInput{CampaignID: target.ID, ContactID: &who.ID, TTL: 90 * time.Minute})
	if err != nil || !strings.HasSuffix(link.URL, link.Token) || link.ExpiresAt.Sub(h.env.Clock.Now()) != 2*time.Hour {
		t.Fatalf("IssueGameLink: %+v %v", link, err)
	}
	if again, err := vs.IssueGameLink(ctx, h.env.Tenant, contracts.GameLinkInput{CampaignID: target.ID, ContactID: &who.ID}); err != nil || again.Token != link.Token || again.ID != link.ID {
		t.Fatalf("IssueGameLink is not idempotent: %+v %v", again, err)
	}
	if r := h.mustPlay(link.Token); r.Outcome != "win" {
		t.Fatalf("play through the issued link: %+v", r)
	}
	if _, err := vs.IssueGameLink(ctx, h.env.Tenant, contracts.GameLinkInput{CampaignID: ids.New(), ContactID: &who.ID}); err == nil {
		t.Fatal("link for an unknown campaign")
	}
	// paused / draft / switched-off campaigns are not offered
	api[campaignView](h, "POST", "/campaigns/"+target.ID.String()+"/pause", nil, 200)
	h.campaign(nil)
	h.setFlag(play.FlagSpinWheel, false)
	if camps, _ := vs.ActiveCampaigns(ctx, h.env.Tenant); len(camps) != 0 {
		t.Fatalf("offered: %+v", camps)
	}
}

func TestSubscriptions(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	vs := h.vouchers()

	t.Run("order cancelled releases the voucher", func(t *testing.T) {
		w := h.win(amountOff("৳50 off", 5000, 1))
		order := ids.New()
		if err := vs.Redeem(ctx, h.env.Tenant, w.Code, order); err != nil {
			t.Fatal(err)
		}
		h.publish("sales.order.cancelled", map[string]any{"order_id": order, "reason": "customer changed mind"})
		h.publish("sales.order.cancelled", map[string]any{"order_id": ids.New()}) // someone else's order: untouched
		h.env.Drain(t)
		if v := api[play.Voucher](h, "GET", "/vouchers/"+w.ID.String(), nil, 200); v.Status != "active" || v.ReleasedCount != 1 {
			t.Fatalf("after cancel: %+v", v)
		}
		// re-redeemed by a new order, then the OLD order's cancel event arrives again (at-least-once): leave it alone
		order2 := ids.New()
		if err := vs.Redeem(ctx, h.env.Tenant, w.Code, order2); err != nil {
			t.Fatal(err)
		}
		h.publish("sales.order.cancelled", map[string]any{"order_id": order})
		h.env.Drain(t)
		if v := api[play.Voucher](h, "GET", "/vouchers/"+w.ID.String(), nil, 200); v.Status != "redeemed" || *v.OrderID != order2 {
			t.Fatalf("a replayed cancel freed another order's voucher: %+v", v)
		}
	})

	t.Run("order priced records the exact discount", func(t *testing.T) {
		w := h.win(percent("10% off", 1000, 1))
		order := ids.New()
		if err := vs.Redeem(ctx, h.env.Tenant, w.Code, order); err != nil {
			t.Fatal(err)
		}
		if v := api[play.Voucher](h, "GET", "/vouchers/"+w.ID.String(), nil, 200); *v.DiscountMinor != 0 {
			t.Fatalf("no quote was made: %+v", v.DiscountMinor)
		}
		h.publish("sales.order.pending_verification", map[string]any{"order_id": order, "voucher_applied": true, "voucher_discount_minor": 18750, "currency": "BDT"})
		h.env.Drain(t)
		if v := api[play.Voucher](h, "GET", "/vouchers/"+w.ID.String(), nil, 200); v.DiscountMinor == nil || *v.DiscountMinor != 18750 {
			t.Fatalf("discount: %+v", v.DiscountMinor)
		}
		h.publish("sales.order.amended", map[string]any{"order_id": order, "voucher_applied": true, "voucher_discount_minor": 12500})
		h.publish("sales.order.pending_verification", map[string]any{"order_id": ids.New(), "voucher_applied": false, "voucher_discount_minor": 0})
		h.env.Drain(t)
		if v := api[play.Voucher](h, "GET", "/vouchers/"+w.ID.String(), nil, 200); *v.DiscountMinor != 12500 {
			t.Fatalf("amended discount: %+v", v.DiscountMinor)
		}
		if st := h.stats(w.Campaign); st.Vouchers.DiscountMinor != 12500 || st.Cost.RealizedDiscountMinor != 12500 || st.Vouchers.Redeemed != 1 || st.Vouchers.RedemptionRateBP != 10000 {
			t.Fatalf("stats: %+v", st)
		}
	})

	t.Run("merged contacts keep their vouchers, plays and links", func(t *testing.T) {
		w := h.win(amountOff("৳50 off", 5000, 1))
		winner := h.person("Survivor")
		h.publish("crm.contact.merged", map[string]any{"winner_id": winner.ID, "merged_ids": []uuid.UUID{w.Contact.ID}})
		h.env.Drain(t)
		mine, _ := vs.ContactVouchers(ctx, h.env.Tenant, winner.ID)
		if len(mine) != 1 || mine[0].ID != w.ID {
			t.Fatalf("vouchers after merge: %+v", mine)
		}
		if _, err := check(h, w.Code, &winner.ID, 100000); err != nil {
			t.Fatalf("the surviving contact cannot use the voucher: %v", err)
		}
		if _, err := check(h, w.Code, &w.Contact.ID, 100000); !errors.Is(err, contracts.ErrVoucherWrongContact) {
			t.Fatalf("the merged-away id still matches: %v", err)
		}
		if n := len(api[page[play.Play]](h, "GET", "/plays?contact_id="+winner.ID.String(), nil, 200).Data); n != 1 {
			t.Fatalf("plays after merge: %d", n)
		}
	})

	t.Run("erasure voids what the person holds and revokes their links", func(t *testing.T) {
		c := h.liveCampaign(nil, amountOff("৳50 off", 5000, 1))
		who := h.person("Erased")
		l := h.link(c.ID, who.ID)
		r := h.mustPlay(l.Token)
		keeper := h.person("Keeper")
		l2 := h.link(c.ID, keeper.ID)

		h.publish("crm.contact.archived", map[string]any{"contact_id": who.ID, "reason": "archived"}) // plain archive: untouched
		h.env.Drain(t)
		if g := h.game(l.Token); g.State != "already_played" {
			t.Fatalf("a plain archive changed the page: %+v", g)
		}
		h.publish("crm.contact.archived", map[string]any{"contact_id": who.ID, "reason": "erasure"})
		h.env.Drain(t)
		vs := api[page[play.Voucher]](h, "GET", "/vouchers?code="+*r.VoucherCode, nil, 200).Data
		if len(vs) != 1 || vs[0].Status != "voided" || vs[0].ContactID != nil || vs[0].VoidReason != "contact erased" {
			t.Fatalf("voucher after erasure: %+v", vs)
		}
		if pl := api[page[play.Play]](h, "GET", "/plays?campaign_id="+c.ID.String(), nil, 200).Data; len(pl) != 1 || pl[0].ContactID != nil {
			t.Fatalf("play still names the erased contact: %+v", pl)
		}
		h.problem("GET", "/public/v1/play/games/"+l.Token, "", nil, 404, "link_revoked")
		h.problem("POST", "/public/v1/play/games/"+l.Token+"/play", "", nil, 404, "link_revoked")
		if g := h.game(l2.Token); g.State != "ready" { // other people's links are untouched
			t.Fatalf("collateral damage: %+v", g)
		}
	})

	t.Run("malformed payloads are dead-lettered, not retried forever", func(t *testing.T) {
		h.publish("sales.order.cancelled", map[string]any{"nonsense": true})
		h.publish("crm.contact.merged", map[string]any{"winner_id": uuid.Nil})
		h.env.Drain(t)
		var dead int
		err := h.env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM platform.inbox WHERE consumer LIKE 'play\_\_%' AND status='dead' AND tenant_id=$1`,
				h.env.Tenant).Scan(&dead)
		})
		if err != nil || dead != 2 {
			t.Fatalf("dead letters: %d (%v), want 2", dead, err)
		}
	})
}
