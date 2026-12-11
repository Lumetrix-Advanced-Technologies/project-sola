package shield_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// fakeTokens is billing's optional contracts.Tokens: it records the calls and refuses when exhausted (enforce at zero).
type fakeTokens struct {
	contracts.Tokens
	mu        sync.Mutex
	reserves  []contracts.TokenCharge
	settles   []contracts.TokenSettle
	releases  []string
	exhausted bool
	fail      bool
}

func (f *fakeTokens) Reserve(_ context.Context, _ uuid.UUID, in contracts.TokenCharge) (contracts.TokenResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reserves = append(f.reserves, in)
	switch {
	case f.exhausted:
		return contracts.TokenResult{Action: in.Action, ActionID: in.ActionID}, contracts.ErrTokensExhausted(in.Action, 30, 0)
	case f.fail:
		return contracts.TokenResult{}, context.DeadlineExceeded
	}
	return contracts.TokenResult{Action: in.Action, ActionID: in.ActionID, Metered: true, Held: 30}, nil
}

func (f *fakeTokens) Settle(_ context.Context, _ uuid.UUID, in contracts.TokenSettle) (contracts.TokenResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settles = append(f.settles, in)
	return contracts.TokenResult{Action: in.Action, ActionID: in.ActionID, Metered: true, Charged: 30}, nil
}

func (f *fakeTokens) Release(_ context.Context, _ uuid.UUID, action, actionID string) (contracts.TokenResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releases = append(f.releases, actionID)
	return contracts.TokenResult{Action: action, ActionID: actionID, Metered: true}, nil
}

func (f *fakeTokens) snapshot() ([]contracts.TokenCharge, []contracts.TokenSettle, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]contracts.TokenCharge(nil), f.reserves...), append([]contracts.TokenSettle(nil), f.settles...), append([]string(nil), f.releases...)
}

// A confirmation call holds its action tokens before it is placed (ADR-0027 §5): an answered call is settled (one call
// of up to 2 minutes), an unanswered one is freed; at zero (enforce) the call pauses and the order goes to the manual
// call queue (manual review) without a call; a billing failure lets the call go ahead (fail open). The action id is the
// order and the attempt, never the phone number (D-746).
func TestConfirmationCallsHoldAndSettleActionTokens(t *testing.T) {
	h := newHarness(t)
	tok := &fakeTokens{}
	ports.Replace[contracts.Tokens](h.env.Deps.Ports, tok)
	sf := h.courierSim(t, "steadfast")
	h.phoneSim(t)
	voiceOrder := func(phone string) contracts.OrderSnapshot {
		t.Helper()
		sf.SetHistory(phone, courier.History{Delivered: 6, Returned: 4}) // score 32 → voice confirmation
		o := h.newOrder(t, phone, 150000, 12000)
		h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
		h.settle(t) // places call 1
		return o
	}

	// answered (confirmed): held, then settled as one call without extra minutes (the simulator's call lasts 38 s)
	conf := voiceOrder("+8801711000001")
	h.advance(t, 2*time.Minute) // the poll brings the result
	if st := h.orders.status(conf.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("confirmed call: order is %s", st)
	}
	reserves, settles, releases := tok.snapshot()
	wantID := "call:" + conf.ID.String() + ":1"
	if len(reserves) != 1 || reserves[0].Action != contracts.ActionConfirmationCall || reserves[0].ActionID != wantID || reserves[0].Units != 1 ||
		reserves[0].TTL <= 0 {
		t.Fatalf("reserve %+v", reserves)
	}
	if len(settles) != 1 || settles[0].Action != contracts.ActionConfirmationCall || settles[0].ActionID != wantID || settles[0].Units != 1 ||
		settles[0].ExtraUnits != 0 || len(releases) != 0 {
		t.Fatalf("settle %+v releases %v", settles, releases)
	}
	for _, r := range reserves {
		if strings.Contains(r.ActionID, "+880") || strings.Contains(r.ActionID, "1711000001") {
			t.Fatalf("the action id carries the phone: %s", r.ActionID)
		}
	}
	// a duplicate result (the webhook after the poll) settles nothing new
	h.advance(t, 2*time.Minute)
	if _, settles, _ = tok.snapshot(); len(settles) != 1 {
		t.Fatalf("settled twice: %+v", settles)
	}

	// unanswered: freed (unanswered, busy and failed attempts are free)
	na := voiceOrder("+8801711000007")
	h.advance(t, 2*time.Minute)
	_, settles, releases = tok.snapshot()
	if len(releases) != 1 || releases[0] != "call:"+na.ID.String()+":1" || len(settles) != 1 {
		t.Fatalf("unanswered call: releases %v settles %+v", releases, settles)
	}

	// no tokens left (enforce): no call; the order waits in the manual call queue with the reason
	tok.exhausted = true
	zero := voiceOrder("+8801711000003")
	v := h.view(t, zero.ID)
	if v.Verification == nil || v.Verification.State != shield.StManualReview || len(v.Calls) != 0 ||
		v.Verification.ReviewReason == nil || !strings.Contains(*v.Verification.ReviewReason, "action tokens") {
		t.Fatalf("zero balance: %+v calls=%d", v.Verification, len(v.Calls))
	}
	if st := h.orders.status(zero.ID); st == contracts.StatusCancelled {
		t.Fatalf("a zero balance cancelled the order")
	}

	// a billing failure: the call goes ahead (fail open)
	tok.exhausted, tok.fail = false, true
	open := voiceOrder("+8801711000004")
	if v := h.view(t, open.ID); len(v.Calls) != 1 {
		t.Fatalf("fail open: calls=%d state=%s", len(v.Calls), v.Verification.State)
	}
}
