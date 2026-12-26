package pilot

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

type fakeOrders struct {
	contracts.Orders
	orders map[uuid.UUID]contracts.OrderSnapshot
}

func (f fakeOrders) GetOrder(_ context.Context, _, id uuid.UUID) (contracts.OrderSnapshot, error) {
	o, ok := f.orders[id]
	if !ok {
		return o, apperr.NotFound("sales.order", id.String())
	}
	return o, nil
}

type fakePOs map[uuid.UUID]contracts.PurchaseOrderSnapshot

func (f fakePOs) GetPurchaseOrder(_ context.Context, _, id uuid.UUID) (contracts.PurchaseOrderSnapshot, error) {
	po, ok := f[id]
	if !ok {
		return po, contracts.ErrPurchaseOrderNotFound
	}
	return po, nil
}

func ruleService(orders map[uuid.UUID]contracts.OrderSnapshot, pos ...contracts.PurchaseOrderSnapshot) *service {
	reg := ports.NewRegistry()
	ports.Provide[contracts.Orders](reg, fakeOrders{orders: orders})
	f := fakePOs{}
	for _, po := range pos {
		f[po.ID] = po
	}
	ports.Provide[contracts.PurchaseOrders](reg, f)
	return &service{d: &module.Deps{Ports: reg}}
}

// noRule are the catalogue actions no deterministic rule proposes, and why (rules.go): no event carries a refund the
// merchant made; shield asks for a review only when no call and no fixed hold settles the order; every handoff already
// tells the customer a person will answer (or a person took it over).
var noRule = map[string]string{
	"shield.advance.record_refund": "the merchant's own refund reference is in no event",
	"shield.order.hold":            "a review is what shield's own flow could not settle by a call",
	"closer.conversation.reply":    "the handoff's own message already tells the customer",
}

// One rule per catalogue action, except the three of noRule; each rule names a real action and reads at least one
// event type; the manifest consumes them, and none of the events the unruled actions would answer.
func TestEveryActionHasOneRuleButThree(t *testing.T) {
	per := map[string]int{}
	names := map[string]bool{}
	for _, r := range rules {
		if _, ok := ActionByCode(r.Action); !ok {
			t.Errorf("%s: action %s is not in the catalogue", r.Name, r.Action)
		}
		if len(r.Types) == 0 || r.When == "" || r.Doc == "" || r.propose == nil {
			t.Errorf("%s: incomplete rule %+v", r.Name, r)
		}
		for _, typ := range r.Types {
			if !events.ValidType(typ) {
				t.Errorf("%s: event type %q", r.Name, typ)
			}
		}
		if names[r.Name] {
			t.Errorf("rule %s twice", r.Name)
		}
		names[r.Name] = true
		per[r.Action]++
	}
	for _, a := range catalogue {
		want := 1
		if _, ok := noRule[a.Code]; ok {
			want = 0
		}
		if per[a.Code] != want {
			t.Errorf("%s: %d rules, want %d", a.Code, per[a.Code], want)
		}
	}
	for code := range noRule {
		if _, ok := ActionByCode(code); !ok {
			t.Errorf("noRule names %s, not in the catalogue", code)
		}
	}
	got := (&Module{}).Manifest().Consumes
	if len(got) != len(rules) || !slices.Equal(got, consumedTypes()) {
		t.Errorf("manifest consumes %v, want %v", got, consumedTypes())
	}
	// a shield review, a closer handoff and a channel import (sales publishes its ready_for_dispatch) propose nothing
	for _, typ := range []string{"shield.verification.review_requested", "closer.conversation.handed_off", "connect.order.imported"} {
		if slices.Contains(got, typ) {
			t.Errorf("the autopilot consumes %s", typ)
		}
	}
}

func event(t *testing.T, typ string, data any) events.Event {
	t.Helper()
	e, err := events.New(ids.New(), typ, "subject", data)
	must.NoErr(t, err)
	return e
}

// Every rule (but booking a courier, whose condition reads shield's flag: the integration test runs it) builds an
// input valid against its action's schema, from ids and fixed text only, with the dedupe key (its entity) and amount
// it documents; the events it does not act on (a channel import among them) propose nothing.
func TestRulesProposeValidInput(t *testing.T) {
	ctx := context.Background()
	branch := ids.New()
	draft, done := ids.New(), ids.New()
	total := contracts.OrderTotals{Total: money.New(240000, "BDT")}
	orders := map[uuid.UUID]contracts.OrderSnapshot{
		draft: {ID: draft, Status: contracts.StatusDraft, Currency: "BDT", BranchID: branch, Totals: total},
		done:  {ID: done, Status: contracts.StatusDelivered, Currency: "BDT", BranchID: branch, Totals: total},
	}
	po, manualPO, sentPO := ids.New(), ids.New(), ids.New()
	s := ruleService(orders,
		contracts.PurchaseOrderSnapshot{ID: po, State: contracts.POStateDraft, Origin: contracts.POOriginReorder, BranchID: branch, Currency: "BDT", TotalMinor: 60000},
		contracts.PurchaseOrderSnapshot{ID: manualPO, State: contracts.POStateDraft, Origin: "manual", BranchID: branch, Currency: "BDT"},
		contracts.PurchaseOrderSnapshot{ID: sentPO, State: contracts.POStateSent, Origin: contracts.POOriginReorder, BranchID: branch, Currency: "BDT"})
	type tc struct {
		rule    string
		data    any
		propose bool
		key     string
		amount  *int64
	}
	n := func(v int64) *int64 { return &v }
	draftID := ids.New()
	imported := contracts.OrderSnapshot{Source: contracts.OrderSource{Marketplace: &contracts.MarketplaceRef{ConnectionID: ids.New(), Platform: "daraz"}}}
	order := func(id uuid.UUID, extra map[string]any) map[string]any {
		m := map[string]any{"order_id": id, "to_status": "draft", "branch_id": branch, "currency": "BDT", "total_minor": 240000, "channel": "messenger"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	for name, c := range map[string]tc{
		"confirm a draft": {rule: RuleConfirmNewDraft, data: order(draft, nil), propose: true, key: draft.String(), amount: n(240000)},
		// an event that disagrees with its order (another branch, a smaller total): weighed as sales holds the order
		"confirm: the order's own branch and total": {rule: RuleConfirmNewDraft, data: order(draft, map[string]any{"branch_id": ids.New(), "total_minor": 1}),
			propose: true, key: draft.String(), amount: n(240000)},
		"confirm: seeded":           {rule: RuleConfirmNewDraft, data: order(draft, map[string]any{"seeded": true})},
		"confirm: no longer draft":  {rule: RuleConfirmNewDraft, data: order(done, nil)},
		"confirm: a counter sale":   {rule: RuleConfirmNewDraft, data: order(draft, map[string]any{"channel": "pos"})},
		"confirm: not a draft":      {rule: RuleConfirmNewDraft, data: order(draft, map[string]any{"to_status": "pending_verification"})},
		"confirm: a channel import": {rule: RuleConfirmNewDraft, data: order(draft, map[string]any{"snapshot": imported})},
		"send a reorder PO":         {rule: RuleSendReorderPO, data: map[string]any{"po_id": po, "origin": "reorder", "total_minor": 60000, "currency": "BDT"}, propose: true, key: po.String()},
		// the origin, the state and the branch are stock's: an event that disagrees with its PO changes nothing
		"send: the PO's own origin and branch": {rule: RuleSendReorderPO, data: map[string]any{"po_id": po, "origin": "manual", "branch_id": ids.New()},
			propose: true, key: po.String()},
		"send: a person's PO":       {rule: RuleSendReorderPO, data: map[string]any{"po_id": manualPO, "origin": "reorder"}},
		"send: already sent":        {rule: RuleSendReorderPO, data: map[string]any{"po_id": sentPO, "origin": "reorder"}},
		"send: another workspace's": {rule: RuleSendReorderPO, data: map[string]any{"po_id": ids.New(), "origin": "reorder"}},
		"publish an approved draft": {rule: RulePublishApprovedDraft, data: contracts.ListingDraftEvent{DraftID: draftID, ConnectionID: ids.New(), Platform: "shopify"}, propose: true, key: draftID.String()},
		"malformed":                 {rule: RuleSendReorderPO, data: map[string]any{"po_id": "not-a-uuid"}},
	} {
		r, _ := ruleByName(c.rule)
		e := event(t, r.Types[0], c.data)
		got, ok, err := r.propose(ctx, s, e)
		if err != nil || ok != c.propose {
			t.Errorf("%s: proposed %v (%+v), err %v; want %v", name, ok, got, err, c.propose)
			continue
		}
		if !ok {
			continue
		}
		a, _ := ActionByCode(got.Action)
		if a.Code != r.Action {
			t.Errorf("%s: proposed %s, the rule's action is %s", name, a.Code, r.Action)
		}
		if _, _, err := a.request(got.Input); err != nil {
			t.Errorf("%s: input %v outside the schema: %v", name, got.Input, err)
		}
		if (a.Code == "sales.order.confirm" || a.Code == "stock.purchase_order.send") && (got.BranchID == nil || *got.BranchID != branch) {
			t.Errorf("%s: branch %v, the source's is %s", name, got.BranchID, branch)
		}
		if got.DedupeKey != c.key {
			t.Errorf("%s: dedupe key %s, want %s", name, got.DedupeKey, c.key)
		}
		switch {
		case c.amount == nil && got.Amount != nil, c.amount != nil && (got.Amount == nil || got.Amount.Minor != *c.amount || got.Amount.Currency != "BDT"):
			t.Errorf("%s: amount %v, want %v", name, got.Amount, c.amount)
		}
	}
	// re-checked before it runs: a draft no longer a draft is skipped
	r, _ := ruleByName(RuleConfirmNewDraft)
	if ok, err := r.still(ctx, s, ids.New(), Proposal{Subject: done.String()}); ok || err != nil {
		t.Errorf("still: %v %v", ok, err)
	}
	if ok, _ := r.still(ctx, s, ids.New(), Proposal{Subject: draft.String()}); !ok {
		t.Error("still: the draft is still a draft")
	}
	// and a reorder PO sent by a person in the meantime is skipped
	r, _ = ruleByName(RuleSendReorderPO)
	if ok, err := r.still(ctx, s, ids.New(), Proposal{Subject: sentPO.String()}); ok || err != nil {
		t.Errorf("still (sent PO): %v %v", ok, err)
	}
	if ok, err := r.still(ctx, s, ids.New(), Proposal{Subject: po.String()}); !ok || err != nil {
		t.Errorf("still (draft PO): %v %v", ok, err)
	}
	// without stock's port the reorder rule proposes nothing (fail closed)
	bare := &service{d: &module.Deps{Ports: ports.NewRegistry()}}
	if _, ok, err := r.propose(ctx, bare, event(t, evPOCreated, map[string]any{"po_id": po, "origin": "reorder"})); ok || err != nil {
		t.Errorf("no port: %v %v", ok, err)
	}
}

// What each decision makes of a proposal.
func TestStatusOfDecision(t *testing.T) {
	now := time.Now()
	for d, want := range map[*Decision]string{
		{Outcome: OutcomeOff}:                                     StatusSkipped,
		{Outcome: OutcomeAct, DryRun: true}:                       StatusDryRun,
		{Outcome: OutcomeRefused, DryRun: true}:                   StatusDryRun,
		{Outcome: OutcomeRefused}:                                 StatusRefused,
		{Outcome: OutcomeSuggest}:                                 StatusSuggested,
		{Outcome: OutcomeApprove, TwoStep: true}:                  StatusAwaitingApproval,
		{Outcome: OutcomeAct, Execute: true}:                      StatusQueued,
		{Outcome: OutcomeAct, NotBefore: &now}:                    StatusQueued,
		{Outcome: OutcomeApprove, Reasons: []string{"x"}}:         StatusAwaitingApproval,
		{Outcome: OutcomeSuggest, DryRun: true, Mode: ModeDryRun}: StatusDryRun,
	} {
		if got := statusOf(*d); got != want {
			t.Errorf("%+v: %s, want %s", *d, got, want)
		}
	}
	p := Proposal{Mode: ModeAct, Outcome: OutcomeAct, Reasons: []string{ReasonQuietHours}}
	applyDecision(&p, Decision{Outcome: OutcomeOff, Mode: ModeOff}, Policy{Version: 3})
	if p.Status != StatusSkipped || p.Mode != ModeAct || p.Outcome != OutcomeAct || p.PolicyVersion != 3 {
		t.Errorf("an off decision keeps what it was: %+v", p)
	}
	if rs := appendReason([]string{"a"}, "a"); len(rs) != 1 {
		t.Errorf("appendReason %v", rs)
	}
}
