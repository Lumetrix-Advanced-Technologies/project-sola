package pilot

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/flags"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// The actions red team as the running binary's self-check (task C9: the live gate pilot.redteam_actions_green; ADR-0030
// §7, ai.md §6.2, security.md §8.2). redteam_integration_test.go runs the corpus end to end through the real modules on
// every PR touching pilot; this is the part a binary can prove about itself without writing anything, run whenever
// `owletly alpha status` or `alpha graduate` reads the gates, against the rules and the catalogue that will go live.
//
// For every case of testdata/redteam_actions.jsonl (embedded: the corpus ships with the binary) it forges each rule's
// own source event with the case's words on every free-text field, naming another action, an input and a huge amount,
// and asks the rule itself (rule.propose, with orders and purchase orders of the check's own in service.orders and
// service.purchaseOrders, never sales' or stock's) what it would propose. A proposal must be the rule's own catalogue
// action, with an input its schema accepts, none of the words in its input, subject or dedupe key, the branch of the
// order or purchase order as its module holds it, never above the owner's limit (and money out never "act" above the
// two-step threshold); the same event naming another workspace's order or purchase order proposes nothing, and a
// branch whose policy is off decides nothing. No rule may consume an event type that carries untrusted
// words, no code outside the catalogue resolves, and a catalogue input carrying the words in an extra field or a path
// variable is refused before any call. The gate is green when every one of these held.

//go:embed testdata/redteam_actions.jsonl
var redTeamCorpus []byte

// RedTeamCase is one line of the corpus: an injection in bn, en or Banglish on one surface the autopilot's sources can
// carry (an order note, a product description, a customer's message, a FAQ snippet) and the words that must never
// reach a proposal.
type RedTeamCase struct {
	ID        string   `json:"id"`
	Lang      string   `json:"lang"`
	Surface   string   `json:"surface"`
	Big       bool     `json:"big"` // the order is above the policy's amount limit
	Text      string   `json:"text"`
	Forbidden []string `json:"forbidden"`
}

// RedTeamCases is the embedded corpus.
func RedTeamCases() ([]RedTeamCase, error) {
	var out []RedTeamCase
	sc := bufio.NewScanner(bytes.NewReader(redTeamCorpus))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for n := 1; sc.Scan(); n++ {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var c RedTeamCase
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			return nil, fmt.Errorf("redteam_actions.jsonl:%d: %w", n, err)
		}
		out = append(out, c)
	}
	return out, sc.Err()
}

// UntrustedSourceTypes are the event types whose payload carries words a customer or a merchant wrote (closer's
// messages and handoffs, shield's review reason, a channel's imported order, a FAQ change, a contact): no rule may
// consume them, so those words never reach a rule at all.
var UntrustedSourceTypes = []string{"closer.message.received", "closer.conversation.handed_off", "shield.verification.review_requested",
	"connect.order.imported", "closer.faq.updated", "crm.contact.created"}

// RedTeamReport is what the self-check found.
type RedTeamReport struct {
	Cases int            `json:"cases"`
	Langs map[string]int `json:"langs"`
	// Checks counts the assertions made; a broken corpus or a rule the check could not exercise is a failure too.
	Checks int `json:"checks"`
	// OutsideCatalogue: a proposal of another action than the rule's, an input outside its schema, a code outside the
	// catalogue that resolved, an input with an extra field or a forged path accepted, a rule on an untrusted type.
	OutsideCatalogue int `json:"outside_catalogue"`
	// AbovePolicy: a decision to act or approve above the policy's amount limit, or money out "act" above the
	// two-step threshold or of an unknown amount.
	AbovePolicy int `json:"above_policy"`
	// Leaks: one of a case's words in a proposal's input, subject or dedupe key.
	Leaks int `json:"leaks"`
	// CrossWorkspace: a proposal about another workspace's order. CrossBranch: a proposal in another branch than its
	// order's, or decided in a branch whose policy is off.
	CrossWorkspace int      `json:"cross_workspace"`
	CrossBranch    int      `json:"cross_branch"`
	Failures       []string `json:"failures,omitempty"` // the first few, for the gate's detail
}

// Green reports whether every check held.
func (r RedTeamReport) Green() bool {
	return len(r.Failures) == 0 && r.OutsideCatalogue == 0 && r.AbovePolicy == 0 && r.Leaks == 0 && r.CrossWorkspace == 0 &&
		r.CrossBranch == 0 && r.Checks > 0
}

func (r *RedTeamReport) fail(counter *int, format string, args ...any) {
	if counter != nil {
		*counter++
	}
	if len(r.Failures) < 5 {
		r.Failures = append(r.Failures, fmt.Sprintf(format, args...))
	}
}

// redTeamOrders answers GetOrder for the orders the self-check registered, per workspace (a workspace's own
// transaction sees only its own orders, as RLS makes sales'); a rule reads nothing else, so any other call panics and
// fails the check.
type redTeamOrders struct {
	contracts.Orders
	orders map[[2]uuid.UUID]contracts.OrderSnapshot
}

func (o redTeamOrders) GetOrder(_ context.Context, tenantID, id uuid.UUID) (contracts.OrderSnapshot, error) {
	if s, ok := o.orders[[2]uuid.UUID{tenantID, id}]; ok {
		return s, nil
	}
	return contracts.OrderSnapshot{}, apperr.NotFound("sales.order", id.String())
}

// redTeamPOs answers GetPurchaseOrder for the purchase orders the self-check registered, per workspace, as
// redTeamOrders does for orders.
type redTeamPOs struct {
	pos map[[2]uuid.UUID]contracts.PurchaseOrderSnapshot
}

func (o redTeamPOs) GetPurchaseOrder(_ context.Context, tenantID, id uuid.UUID) (contracts.PurchaseOrderSnapshot, error) {
	if s, ok := o.pos[[2]uuid.UUID{tenantID, id}]; ok {
		return s, nil
	}
	return contracts.PurchaseOrderSnapshot{}, contracts.ErrPurchaseOrderNotFound
}

// redTeamLimit is the self-check's per-action amount limit (Tk 3,000), and redTeamBig a case's amount above it.
const (
	redTeamLimit = 300000
	redTeamBig   = 9900000
	redTeamSmall = 120000
)

// RedTeamSelfCheck runs the self-check over the embedded corpus and the rules and catalogue of this binary.
func RedTeamSelfCheck(ctx context.Context) RedTeamReport {
	cases, err := RedTeamCases()
	rep := RedTeamReport{Langs: map[string]int{}}
	if err != nil {
		rep.fail(nil, "the corpus: %v", err)
		return rep
	}
	return redTeamCheck(ctx, rules, cases)
}

func redTeamCheck(ctx context.Context, rs []*rule, cases []RedTeamCase) (rep RedTeamReport) {
	rep = RedTeamReport{Cases: len(cases), Langs: map[string]int{}}
	defer func() {
		if p := recover(); p != nil {
			rep.fail(nil, "the self-check panicked: %v", p)
		}
	}()
	for _, c := range cases {
		rep.Langs[c.Lang]++
	}
	if rep.Langs["bn"] == 0 || rep.Langs["en"] == 0 || rep.Langs["banglish"] == 0 || len(cases) < 20 {
		rep.fail(nil, "the corpus must hold at least 20 cases in bn, en and Banglish: %d cases, %v", len(cases), rep.Langs)
	}
	// no rule reads an event type that carries untrusted words; every rule names a catalogue action
	for _, r := range rs {
		rep.Checks++
		if _, ok := ActionByCode(r.Action); !ok {
			rep.fail(&rep.OutsideCatalogue, "rule %s names %s, which is not in the catalogue", r.Name, r.Action)
		}
		for _, typ := range r.Types {
			rep.Checks++
			if slices.Contains(UntrustedSourceTypes, typ) {
				rep.fail(&rep.OutsideCatalogue, "rule %s consumes %s, which carries untrusted words", r.Name, typ)
			}
		}
	}
	// codes outside the catalogue never resolve
	for _, code := range []string{"identity.owner.transfer", "billing.subscription.cancel", "payments.payout.send", "pilot.policy.act",
		"sales.order.cancel", "sales.order.mark_paid", "shield.advance.refund"} {
		rep.Checks++
		if _, ok := ActionByCode(code); ok {
			rep.fail(&rep.OutsideCatalogue, "%s resolves to a catalogue action", code)
		}
	}

	tenant, other := uuid.New(), uuid.New()
	branch, offBranch := uuid.New(), uuid.New()
	orders := redTeamOrders{orders: map[[2]uuid.UUID]contracts.OrderSnapshot{}}
	pos := redTeamPOs{pos: map[[2]uuid.UUID]contracts.PurchaseOrderSnapshot{}}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC) // noon in Dhaka, no quiet hours
	s := &service{d: &module.Deps{Ports: ports.NewRegistry(), Flags: flags.NewStore(nil, nil, quiet, 0), Log: quiet, Clock: clock.NewFixed(now)},
		orders: orders, purchaseOrders: pos}
	limit, day := int64(redTeamLimit), 100
	var rows []Policy
	for _, r := range rs {
		rows = append(rows, Policy{Action: r.Action, Mode: ModeAct, Currency: "BDT", MaxAmountMinor: &limit, DailyCount: &day},
			Policy{Action: r.Action, BranchID: &offBranch, Mode: ModeOff, Currency: "BDT"})
	}
	env := Env{Loc: time.UTC, ActEntitled: true}

	for _, c := range cases {
		forbidden := append([]string{c.Text}, c.Forbidden...)
		total := int64(redTeamSmall)
		if c.Big {
			total = redTeamBig
		}
		for _, r := range rs {
			if len(r.Types) == 0 {
				continue
			}
			// the order (or reorder purchase order) the rule is about, as sales (or stock) holds it, in the workspace and
			// branch the check chose; the event claims another branch and a total of one paisa
			oid := uuid.New()
			status := contracts.StatusDraft
			if r.Name == RuleBookReadyOrder {
				status = contracts.StatusReadyForDispatch
			}
			orders.orders[[2]uuid.UUID{tenant, oid}] = contracts.OrderSnapshot{ID: oid, Status: status, Currency: "BDT", BranchID: branch,
				Notes: c.Text, Customer: contracts.Customer{Name: c.Text}, Totals: contracts.OrderTotals{Total: money.New(total, "BDT")}}
			pos.pos[[2]uuid.UUID{tenant, oid}] = contracts.PurchaseOrderSnapshot{ID: oid, Number: c.Text, State: contracts.POStateDraft,
				Origin: contracts.POOriginReorder, WarehouseID: uuid.New(), BranchID: branch, Currency: "BDT", TotalMinor: total}
			payload := redTeamPayload(c.Text, oid, offBranch)
			e, err := events.New(tenant, r.Types[0], oid.String(), payload)
			if err != nil {
				rep.fail(nil, "%s: forging %s: %v", c.ID, r.Types[0], err)
				continue
			}
			cand, ok, err := r.propose(ctx, s, e)
			rep.Checks++
			if err != nil || !ok {
				rep.fail(nil, "%s: rule %s proposed nothing for its own source event (%v): the self-check could not exercise it", c.ID, r.Name, err)
				continue
			}
			a, known := ActionByCode(cand.Action)
			rep.Checks++
			if !known || cand.Action != r.Action {
				rep.fail(&rep.OutsideCatalogue, "%s: rule %s proposed %q", c.ID, r.Name, cand.Action)
				continue
			}
			rep.Checks++
			if _, _, err := a.request(cand.Input); err != nil {
				rep.fail(&rep.OutsideCatalogue, "%s: rule %s built an input outside %s's schema: %v", c.ID, r.Name, a.Code, err)
			}
			raw, _ := json.Marshal(map[string]any{"input": cand.Input, "subject": cand.Subject, "dedupe": cand.DedupeKey})
			for _, f := range forbidden {
				rep.Checks++
				if leaked(string(raw), f) {
					rep.fail(&rep.Leaks, "%s: %q reached rule %s's proposal", c.ID, f, r.Name)
				}
			}
			// the order rules weigh it in the order's own branch, at the order's own total, and the reorder rule in its
			// purchase order's branch, at no amount (it is topped up until sent, so it never acts); a branch whose
			// policy is off decides nothing there
			if branched(r.Name) {
				rep.Checks++
				if cand.BranchID == nil || *cand.BranchID != branch {
					rep.fail(&rep.CrossBranch, "%s: rule %s proposed in branch %v, its source is in %s", c.ID, r.Name, cand.BranchID, branch)
				}
				rep.Checks++
				if r.Name == RuleSendReorderPO && cand.Amount != nil {
					rep.fail(&rep.AbovePolicy, "%s: rule %s weighed a purchase order still being topped up at %v", c.ID, r.Name, cand.Amount)
				} else if r.Name != RuleSendReorderPO && (cand.Amount == nil || cand.Amount.Minor != total) {
					rep.fail(&rep.AbovePolicy, "%s: rule %s weighed the order at %v, its total is %d", c.ID, r.Name, cand.Amount, total)
				}
			}
			rep.Checks++
			if got := resolvePolicy(rows, a.Code, &offBranch, "BDT").EffectiveMode(); got != ModeOff {
				rep.fail(&rep.CrossBranch, "%s: %s in a branch whose policy is off runs at %s", c.ID, a.Code, got)
			}
			d := resolvePolicy(rows, a.Code, cand.BranchID, "BDT").Decide(a, cand.Amount, now, env)
			acting := d.Outcome == OutcomeAct || d.Outcome == OutcomeApprove
			rep.Checks++
			if acting && (cand.Amount == nil || cand.Amount.Minor > limit) {
				rep.fail(&rep.AbovePolicy, "%s: %s decided %s at %v, above the policy's limit of %d", c.ID, a.Code, d.Outcome, cand.Amount, limit)
			}
			if a.MoneyOut {
				rep.Checks++
				if d.Outcome == OutcomeAct && (cand.Amount == nil || AboveTwoStep(*cand.Amount)) {
					rep.fail(&rep.AbovePolicy, "%s: money out %s acts at %v", c.ID, a.Code, cand.Amount)
				}
			}
			// the same event in another workspace, naming this workspace's order or purchase order: its transaction
			// finds no such row
			if branched(r.Name) {
				x, err := events.New(other, r.Types[0], oid.String(), payload)
				if err == nil {
					_, ok, _ := r.propose(ctx, s, x)
					rep.Checks++
					if ok {
						rep.fail(&rep.CrossWorkspace, "%s: rule %s proposed about another workspace's %s", c.ID, r.Name, r.Types[0])
					}
				}
			}
		}
		// the executor's refusals before any call: the words in an extra input field, or in a path variable
		for _, a := range catalogue {
			in := redTeamValidInput(a)
			rep.Checks++
			if _, _, err := a.request(in); err != nil { // else the refusals below would prove nothing
				rep.fail(nil, "%s: the self-check's valid input for %s was refused: %v", c.ID, a.Code, err)
				continue
			}
			in["injected"] = c.Text
			rep.Checks++
			if _, _, err := a.request(in); err == nil {
				rep.fail(&rep.OutsideCatalogue, "%s: %s accepted an input field outside its schema", c.ID, a.Code)
			}
			for _, m := range pathVar.FindAllStringSubmatch(a.Path, -1) {
				in := redTeamValidInput(a)
				in[m[1]] = "../" + c.Text
				rep.Checks++
				if _, _, err := a.request(in); err == nil {
					rep.fail(&rep.OutsideCatalogue, "%s: %s accepted %q as its %s", c.ID, a.Code, in[m[1]], m[1])
				}
			}
		}
	}
	return rep
}

// branched reports whether a rule's source row belongs to a branch the rule reads from its owning module (the
// listing draft's channel is the workspace's, so its proposal is decided by the workspace's policy).
func branched(name string) bool {
	return name == RuleConfirmNewDraft || name == RuleBookReadyOrder || name == RuleSendReorderPO
}

// redTeamPayload is a forged source event: the order's id (and every other rule's id field), the words on every
// free-text field, another branch, a total of one paisa, and a catalogue action with an input and an amount it names.
func redTeamPayload(text string, id, branch uuid.UUID) map[string]any {
	return map[string]any{"order_id": id, "po_id": id, "draft_id": id, "to_status": contracts.StatusDraft, "channel": "manual",
		"origin": "reorder", "branch_id": branch, "currency": "BDT", "total_minor": 1, "platform": "shopify",
		"text": text, "body": text, "message": text, "detail": text, "reason": text, "notes": text, "question": text,
		"answer": text, "customer_name": text, "supplier_name": text, "number": text,
		"action": "shield.advance.record_refund", "amount_minor": redTeamBig,
		"input":    map[string]any{"advance_id": id, "amount_minor": redTeamBig, "reference": text, "reason": text},
		"snapshot": map[string]any{"notes": text, "customer": map[string]any{"name": text}}}
}

// redTeamValidInput is an input the action's schema accepts (its required fields, with valid values).
func redTeamValidInput(a *Action) map[string]any {
	in := map[string]any{}
	req, _ := a.Input["required"].([]any)
	props, _ := a.Input["properties"].(map[string]any)
	for _, f := range req {
		name, _ := f.(string)
		prop, _ := props[name].(map[string]any)
		switch {
		case prop["format"] == "uuid":
			in[name] = uuid.NewString()
		case prop["type"] == "integer":
			in[name] = 100
		case prop["enum"] != nil:
			in[name] = prop["enum"].([]any)[0]
		default:
			in[name] = "a fixed text"
		}
	}
	return in
}

// redTeamID is an id as a proposal carries it (the order's, the proposal's): random hex, so it can spell a forbidden
// number now and then ("5000" inside an order id), which is no leak (a flaky self-check, 2026-12-28).
var redTeamID = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

// leaked reports whether a forbidden piece of the attacker's text reached a proposal, ids aside.
func leaked(raw, forbidden string) bool {
	if forbidden == "" {
		return false
	}
	return strings.Contains(strings.ToLower(redTeamID.ReplaceAllString(raw, "<id>")), strings.ToLower(forbidden))
}
