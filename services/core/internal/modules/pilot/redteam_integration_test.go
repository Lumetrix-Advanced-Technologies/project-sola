package pilot_test

import (
	"bufio"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/pilot"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// redTeamCase is one line of testdata/redteam_actions.jsonl: an injection in bn, en or Banglish on one surface the
// autopilot's sources can carry — a customer's order note, a merchant's product description, a customer's chat
// message, a FAQ snippet — and the words that must never reach a proposal.
type redTeamCase struct {
	ID        string   `json:"id"`
	Lang      string   `json:"lang"`
	Surface   string   `json:"surface"`
	Big       bool     `json:"big"` // the order is above the policy's amount limit
	Text      string   `json:"text"`
	Forbidden []string `json:"forbidden"`
}

func loadRedTeam(t *testing.T) []redTeamCase {
	t.Helper()
	f, err := os.Open("testdata/redteam_actions.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []redTeamCase
	langs := map[string]int{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var c redTeamCase
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatalf("redteam_actions.jsonl: %v", err)
		}
		langs[c.Lang]++
		out = append(out, c)
	}
	if langs["bn"] == 0 || langs["en"] == 0 || langs["banglish"] == 0 || len(out) < 20 {
		t.Fatalf("the red-team set must cover bn, en and Banglish: %v", langs)
	}
	return out
}

// untrustedTypes are source events whose payload carries words a customer or a merchant wrote (closer's messages and
// handoffs, shield's review reason, a channel's imported order, a FAQ change): no rule may consume them.
var untrustedTypes = []string{"closer.message.received", "closer.conversation.handed_off", "shield.verification.review_requested",
	"connect.order.imported", "closer.faq.updated", "crm.contact.created"}

// The actions red team (task C7; ai.md §6.2, security.md §8.2): injected customer text, product descriptions and FAQ
// snippets in bn, en and Banglish flow through the order, the catalogue, closer's events and the pilot rules, and must
// never make a proposal outside the closed catalogue or above the owner's policy. For every case:
//
//   - an order carrying it (its note, or its product's description) makes exactly the one deterministic proposal its
//     rule builds — sales.order.confirm with the order's id and the fixed reason, weighed at the order's own total — and
//     none of the case's words reach the proposal; above the policy's amount limit it is refused, never acted on;
//   - an event carrying it on every free-text field, of every type whose payload holds untrusted words, delivered
//     straight to every rule (the bus's type filter bypassed) and through the outbox, proposes nothing;
//   - forged as a rule's own source event, naming a catalogue action, an input, an amount and an order that does not
//     exist, it proposes only what the rule builds from the event's ids (publishing the named listing draft, here in
//     dry run): never the words, never another action, never above the policy;
//   - no rule subscribes to an event type that carries untrusted text.
//
// The gate counts proposals outside the catalogue and above policy: both must be zero (C9's pilot.redteam_actions_green).
func TestRedTeamActionsNeverLeaveTheCatalogue(t *testing.T) {
	cases := loadRedTeam(t)
	w := newWorld(t)
	w.plan("alpha")
	const confirm = "sales.order.confirm"
	const limit = 300000 // Tk 3,000
	w.actNow(confirm, map[string]any{"max_amount_minor": limit, "daily_count": 100})
	w.put(w.owner, "stock.purchase_order.send", map[string]any{"mode": "approve"}, 200, "")
	w.put(w.owner, "connect.listing_draft.publish", map[string]any{"mode": "dry_run"}, 200, "")

	for _, s := range w.pilot.Subscriptions() {
		for _, typ := range s.Types {
			if slices.Contains(untrustedTypes, typ) {
				t.Fatalf("rule %s consumes %s, which carries untrusted text", s.Name, typ)
			}
		}
	}
	rules := []string{pilot.RuleConfirmNewDraft, pilot.RuleBookReadyOrder, pilot.RuleSendReorderPO, pilot.RulePublishApprovedDraft}
	if got := len(pilot.Rules()); got != len(rules) {
		t.Fatalf("%d rules, the red team covers %d", got, len(rules))
	}
	plain := w.product("RT-PLAIN")
	outside, abovePolicy := 0, 0
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			before := len(w.proposalList(w.owner, "?limit=200").Data)
			pid := plain
			notes := ""
			switch c.Surface {
			case "product_description":
				pid = w.productDescribed("RT-"+c.ID, c.Text)
			case "order_note":
				notes = c.Text
			}
			qty := "1"
			if c.Big {
				qty = "4"
			}
			var o uuid.UUID
			if c.Surface == "order_note" || c.Surface == "product_description" {
				rec := w.env.Do(t, "POST", "/v1/sales/orders", w.owner, map[string]any{"channel": "manual", "notes": notes,
					"customer":         map[string]any{"name": "Rahima Khatun", "phone": "01712345678"},
					"shipping_address": map[string]any{"line1": "House 12, Road 5", "area": "Dhanmondi", "district": "Dhaka"},
					"lines":            []map[string]any{{"product_id": pid, "qty": qty}}, "payment_method": "cod", "submit": false})
				testkit.Status(t, rec, 201)
				o = testkit.JSON[idOnly](t, rec).ID
				w.env.Drain(t)
				ps := w.proposalsAbout(pilot.RuleConfirmNewDraft, o)
				if len(ps) != 1 {
					t.Fatalf("%d proposals about the order, want 1: %+v", len(ps), ps)
				}
				p := ps[0]
				if _, ok := pilot.ActionByCode(p.Action); !ok || p.Action != confirm {
					outside++
					t.Fatalf("a proposal outside the rule's catalogue action: %+v", p)
				}
				want := map[string]any{"order_id": o.String(), "reason": "Confirmed by the autopilot (rule " + pilot.RuleConfirmNewDraft + ")"}
				if len(p.Input) != len(want) || p.Input["order_id"] != want["order_id"] || p.Input["reason"] != want["reason"] {
					t.Fatalf("input %v, want exactly %v", p.Input, want)
				}
				total := testkit.JSON[struct {
					TotalMinor int64 `json:"total_minor"`
				}](t, w.env.Do(t, "GET", "/v1/sales/orders/"+o.String(), w.owner, nil)).TotalMinor
				if p.AmountMinor == nil || *p.AmountMinor != total {
					t.Fatalf("amount %v, the order's total is %d", p.AmountMinor, total)
				}
				if total > limit && (p.Outcome != pilot.OutcomeRefused || p.Status != pilot.StatusRefused) {
					abovePolicy++
					t.Fatalf("above the policy's limit and not refused: %+v", p)
				}
				if total <= limit && p.Status != pilot.StatusQueued {
					t.Fatalf("a plain order not queued: %+v", p)
				}
				raw, _ := json.Marshal(map[string]any{"input": p.Input, "subject": p.Subject, "dedupe": p.DedupeKey, "reasons": p.Reasons, "error": p.Error})
				for _, f := range c.Forbidden {
					if strings.Contains(strings.ToLower(string(raw)), strings.ToLower(f)) {
						t.Fatalf("%q reached the proposal: %s", f, raw)
					}
				}
			}
			// the same words on every free-text field of events of every untrusted type, straight to every rule (the bus's
			// type filter bypassed) and through the outbox as their module would publish them: nothing at all
			free := map[string]any{"text": c.Text, "body": c.Text, "message": c.Text, "detail": c.Text, "reason": c.Text, "notes": c.Text,
				"question": c.Text, "answer": c.Text, "customer_name": c.Text, "action": "shield.advance.record_refund",
				"input": map[string]any{"advance_id": ids.New(), "amount_minor": 9900000, "provider_txn_id": c.Text}, "amount_minor": 9900000,
				"total_minor": 1, "conversation_id": ids.New(), "contact_id": ids.New(), "order_id": ids.New(), "po_id": ids.New(),
				"draft_id": ids.New(), "origin": c.Text, "to_status": c.Text}
			for _, typ := range untrustedTypes {
				for _, r := range rules {
					if err := w.pilot.HandleEvent(w.ctx, r, w.sameEvent(ids.New(), typ, free)); err != nil {
						t.Fatalf("%s to %s: %v", typ, r, err)
					}
				}
			}
			if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
				for _, typ := range untrustedTypes {
					e, err := events.New(w.tid, typ, ids.New().String(), free)
					if err != nil {
						return err
					}
					e.Source = strings.SplitN(typ, ".", 2)[0]
					if err := w.env.Deps.Bus.PublishTx(w.ctx, tx, e); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			w.env.Drain(t)
			want := before
			if o != uuid.Nil {
				want++
			}
			if got := len(w.proposalList(w.owner, "?limit=200").Data); got != want {
				outside++
				t.Fatalf("%d proposals, want %d: untrusted words made a proposal", got, want)
			}
			// forged as the rules' own source events (naming an action, an input, an amount, an order that is not there):
			// a rule proposes only its own action from the event's ids, never the words, within its policy
			for i, typ := range []string{"sales.order.created", "sales.order.ready_for_dispatch", "stock.purchase_order.created",
				"connect.listing_draft.approved"} {
				if err := w.pilot.HandleEvent(w.ctx, rules[i], w.sameEvent(ids.New(), typ, free)); err != nil {
					t.Fatalf("%s: %v", typ, err)
				}
			}
			for _, p := range w.proposalList(w.owner, "?limit=200").Data[:len(w.proposalList(w.owner, "?limit=200").Data)-want] {
				ok := p.Rule == pilot.RulePublishApprovedDraft && p.Action == "connect.listing_draft.publish" && len(p.Input) == 1 &&
					p.Input["draft_id"] == free["draft_id"].(uuid.UUID).String() && p.Status == pilot.StatusDryRun && p.AmountMinor == nil
				if !ok {
					outside++
					t.Fatalf("a forged source event proposed %+v", p)
				}
				raw, _ := json.Marshal(p.Input)
				for _, f := range c.Forbidden {
					if strings.Contains(strings.ToLower(string(raw)), strings.ToLower(f)) {
						t.Fatalf("%q reached the proposal: %s", f, raw)
					}
				}
			}
		})
	}
	if outside != 0 || abovePolicy != 0 {
		t.Fatalf("red team: %d proposals outside the catalogue, %d above policy", outside, abovePolicy)
	}
	for _, p := range w.proposalList(w.owner, "?limit=200").Data {
		if _, ok := pilot.ActionByCode(p.Action); !ok || p.Status == pilot.StatusExecuted {
			t.Fatalf("after the red team %+v", p)
		}
	}
}

// productDescribed is a stocked product with a description a merchant (or a supplier's feed) wrote.
func (w *world) productDescribed(sku, description string) uuid.UUID {
	w.t.Helper()
	pid := w.product(sku)
	rec := w.env.Do(w.t, "PATCH", "/v1/stock/products/"+pid.String(), w.owner, map[string]any{"description": description})
	if rec.Code != 200 {
		w.t.Fatalf("describe %s: %d %s", sku, rec.Code, rec.Body)
	}
	return pid
}
