package pilot_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/all"
	"github.com/patihash/owletly/core/internal/modules/pilot"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// world is a workspace on every registered module, signed up by its owner, with the autopilot's flag on.
type world struct {
	t       *testing.T
	env     *testkit.Env
	ctx     context.Context
	tid     uuid.UUID
	owner   string
	ownerID uuid.UUID
	pilot   *pilot.Module
}

func newWorld(t *testing.T) *world {
	t.Helper()
	env := testkit.NewWith(t, all.Modules(), nil)
	rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Pilot Test Ltd.", "slug": "pilot-test",
		"email": "owner@pilot.test", "password": "long-enough-pass", "name": "Owner", "country": "BD"})
	testkit.Status(t, rec, 201)
	sess := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
		Tenant      struct {
			ID uuid.UUID `json:"id"`
		} `json:"tenant"`
	}](t, rec)
	w := &world{t: t, env: env, ctx: context.Background(), tid: sess.Tenant.ID, owner: sess.AccessToken}
	// with notify registered a new owner confirms the address first (E1): done here, before any signed-in request
	if err := env.DB.InPlatformTx(w.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `UPDATE identity.users SET email_verified_at=now() WHERE email='owner@pilot.test' RETURNING id`).Scan(&w.ownerID)
	}); err != nil {
		t.Fatal(err)
	}
	if w.owner == "" { // no session at signup while the address is unconfirmed: sign in now
		rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "owner@pilot.test", "password": "long-enough-pass"})
		testkit.Status(t, rec, 200)
		w.owner = testkit.JSON[struct {
			AccessToken string `json:"access_token"`
		}](t, rec).AccessToken
	}
	if _, err := env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: stock.ActionProvision, TenantID: &w.tid, Actor: audit.System("test")}, nil); err != nil {
		t.Fatal(err)
	}
	for _, m := range env.Deps.Platform.Registry.Modules() {
		if p, ok := m.(*pilot.Module); ok {
			w.pilot = p
		}
	}
	w.flag(true)
	return w
}

func (w *world) flag(on bool) {
	w.t.Helper()
	if err := w.env.Deps.Flags.Set(w.ctx, &w.tid, pilot.FlagEnabled, on, "test"); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) call(method, path string, body any, want int) []byte {
	w.t.Helper()
	rec := w.env.Do(w.t, method, path, w.owner, body)
	if rec.Code != want {
		w.t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, want, rec.Body)
	}
	return rec.Body.Bytes()
}

type idOnly struct {
	ID     uuid.UUID `json:"id"`
	Status string    `json:"status"`
	State  string    `json:"state"`
}

func (w *world) product(sku string) uuid.UUID {
	w.t.Helper()
	p := testkit.JSON[idOnly](w.t, w.env.Do(w.t, "POST", "/v1/stock/products", w.owner, map[string]any{"sku": sku, "name": "Product " + sku,
		"list_price_minor": 120000, "cost_minor": 60000}))
	wh := testkit.JSON[struct {
		Data []idOnly `json:"data"`
	}](w.t, w.env.Do(w.t, "GET", "/v1/stock/warehouses", w.owner, nil))
	w.call("POST", "/v1/stock/moves", map[string]any{"kind": "receipt", "ref": "RCPT-" + sku, "lines": []map[string]any{{"product_id": p.ID,
		"qty": 20, "warehouse_id": wh.Data[0].ID, "unit_cost_minor": 60000}}}, 201)
	return p.ID
}

func (w *world) draftOrder(pid uuid.UUID) uuid.UUID {
	w.t.Helper()
	rec := w.env.Do(w.t, "POST", "/v1/sales/orders", w.owner, map[string]any{"channel": "manual",
		"customer":         map[string]any{"name": "Rahima Khatun", "phone": "01712345678"},
		"shipping_address": map[string]any{"line1": "House 12, Road 5", "area": "Dhanmondi", "district": "Dhaka"},
		"lines":            []map[string]any{{"product_id": pid, "qty": "1"}}, "payment_method": "cod", "submit": false})
	testkit.Status(w.t, rec, 201)
	return testkit.JSON[idOnly](w.t, rec).ID
}

func (w *world) order(id uuid.UUID) idOnly {
	w.t.Helper()
	return testkit.JSON[idOnly](w.t, w.env.Do(w.t, "GET", "/v1/sales/orders/"+id.String(), w.owner, nil))
}

// enable switches actions on as the owner policies of task C3 will: their policies on (the executor's gate) and the
// agent principal given exactly their permissions by the owner.
func (w *world) enable(actions ...string) uuid.UUID {
	w.t.Helper()
	w.pilot.SetEnabled(actions...)
	a, err := w.pilot.SyncAgent(w.ctx, w.tid, w.ownerID, actions...)
	if err != nil || a == nil {
		w.t.Fatalf("sync %v: %v %v", actions, a, err)
	}
	return a.ID
}

func (w *world) run(action string, input map[string]any) (pilot.Outcome, uuid.UUID) {
	w.t.Helper()
	pid := ids.New()
	out, err := w.pilot.Execute(w.ctx, w.tid, pilot.ExecRequest{ProposalID: pid, Action: action, Input: input})
	if err != nil {
		w.t.Fatalf("%s: refused before the call: %v (%+v)", action, err, out.Error)
	}
	return out, pid
}

type auditRow struct{ actorType, actorID, action, resource string }

func (w *world) auditOf(proposal uuid.UUID) []auditRow {
	w.t.Helper()
	var out []auditRow
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(w.ctx, `SELECT actor_type, actor_id, action, resource FROM platform.audit_log WHERE tenant_id=$1 AND request_id=$2
			ORDER BY at, id`, w.tid, pilot.RequestIDOf(proposal))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r auditRow
			if err := rows.Scan(&r.actorType, &r.actorID, &r.action, &r.resource); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	}); err != nil {
		w.t.Fatal(err)
	}
	return out
}

// Every catalogue entry resolves to a route the registered modules serve and to a permission its module declares
// that is not owner-only (task C1's unit test).
func TestCatalogueResolvesToRoutesAndPermissions(t *testing.T) {
	env := testkit.NewWith(t, all.Modules(), nil)
	routes, ok := env.Handler.(chi.Routes)
	if !ok {
		t.Fatalf("the app handler is %T, not a chi router", env.Handler)
	}
	declared := map[string]string{}
	for _, m := range all.Modules() {
		for _, p := range m.Manifest().Permissions {
			declared[p.Key] = m.Manifest().ID
		}
	}
	ownerOnly := rbac.Build(func() []string {
		var keys []string
		for k := range declared {
			keys = append(keys, k)
		}
		return keys
	}()).Role(rbac.Admin)
	for _, a := range pilot.Catalogue() {
		path := a.Path
		for _, v := range []string{"{conversation_id}", "{order_id}", "{po_id}", "{draft_id}", "{advance_id}"} {
			path = strings.ReplaceAll(path, v, ids.New().String())
		}
		if !routes.Match(chi.NewRouteContext(), a.Method, path) {
			t.Errorf("%s: %s %s is no registered route", a.Code, a.Method, a.Path)
		}
		if declared[a.Permission] != a.Module {
			t.Errorf("%s: permission %s is not declared by %s (declared by %q)", a.Code, a.Permission, a.Module, declared[a.Permission])
		}
		if !ownerOnly.Allows(a.Permission) {
			t.Errorf("%s: %s is owner-only", a.Code, a.Permission)
		}
	}
}

// The seven launch actions run through their real command paths as the workspace's agent principal: refused (403
// permission_denied naming the action's permission, nothing done) while the principal lacks the permission, run once
// it holds exactly that permission; every audit row the call writes carries actor type agent, the principal's id and
// the request id "pilot:<proposal id>"; a revoked principal and a switched-off autopilot can do nothing.
func TestCatalogueActionsRunAsTheAgent(t *testing.T) {
	w := newWorld(t)
	pid := w.product("PILOT-1")
	order := w.draftOrder(pid)
	po := testkit.JSON[idOnly](t, w.env.Do(t, "POST", "/v1/stock/purchase-orders", w.owner, map[string]any{"vendor_name": "Rangpur Karkhana",
		"lines": []map[string]any{{"product_id": pid, "qty": 5, "unit_cost_minor": 60000}}}))
	if po.ID == uuid.Nil || po.State != "draft" {
		t.Fatalf("po %+v", po)
	}
	inputs := map[string]map[string]any{
		"closer.conversation.reply":     {"conversation_id": ids.New().String(), "text": "Your parcel leaves today."},
		"sales.order.confirm":           {"order_id": order.String()},
		"shield.order.hold":             {"order_id": order.String(), "decision": "voice_confirm", "reason": "first order from this number"},
		"shield.courier.book":           {"order_id": order.String()},
		"stock.purchase_order.send":     {"po_id": po.ID.String()},
		"connect.listing_draft.publish": {"draft_id": ids.New().String()},
		"shield.advance.record_refund":  {"advance_id": ids.New().String(), "amount_minor": 50000, "reference": "TRX9KD2LQ", "reason": "order cancelled"},
	}

	// nothing switched on (the gate's default until the policies of C3 exist): refused before any call
	if _, err := w.pilot.Execute(w.ctx, w.tid, pilot.ExecRequest{ProposalID: ids.New(), Action: "sales.order.confirm", Input: inputs["sales.order.confirm"]}); err == nil ||
		!strings.Contains(err.Error(), "action_not_enabled") {
		t.Fatalf("nothing enabled: %v", err)
	}
	// no principal yet: refused before any call
	w.pilot.SetEnabled("sales.order.confirm")
	if _, err := w.pilot.Execute(w.ctx, w.tid, pilot.ExecRequest{ProposalID: ids.New(), Action: "sales.order.confirm", Input: inputs["sales.order.confirm"]}); err == nil ||
		!strings.Contains(err.Error(), "agent_not_set_up") {
		t.Fatalf("no principal: %v", err)
	}

	// 1. without the action's permission: the router refuses, naming it, and nothing changes
	for _, a := range pilot.Catalogue() {
		other := "sales.order.confirm"
		if a.Permission == "sales.order.manage" {
			other = "shield.courier.book"
		}
		w.enable(other)
		w.pilot.SetEnabled(a.Code) // its policy on, its permission not on the principal: the router still refuses
		out, _ := w.run(a.Code, inputs[a.Code])
		if out.OK || out.Status != http.StatusForbidden || out.Error == nil || out.Error.Code != "permission_denied" || out.Error.Permission != a.Permission {
			t.Errorf("%s without %s: %+v %+v", a.Code, a.Permission, out, out.Error)
		}
	}
	if o := w.order(order); o.Status != "draft" {
		t.Fatalf("a refused confirmation changed the order: %s", o.Status)
	}

	// 2. holding exactly the action's permission: each runs through its command
	agentID := w.enable("sales.order.confirm")
	out, proposal := w.run("sales.order.confirm", inputs["sales.order.confirm"])
	if !out.OK || out.Status != http.StatusOK || out.AgentID == nil || *out.AgentID != agentID {
		t.Fatalf("confirm: %+v %+v", out, out.Error)
	}
	confirmed := proposal
	if o := w.order(order); o.Status == "draft" {
		t.Fatalf("order still a draft after the agent confirmed it")
	}
	// a retry of the same proposal never confirms twice (Idempotency-Key pilot:<proposal id>)
	again, err := w.pilot.Execute(w.ctx, w.tid, pilot.ExecRequest{ProposalID: proposal, Action: "sales.order.confirm", Input: inputs["sales.order.confirm"]})
	if err != nil || !again.OK || !again.Replayed {
		t.Fatalf("retry: %+v %v", again, err)
	}
	rows := w.auditOf(proposal)
	if len(rows) == 0 {
		t.Fatal("no audit rows for the proposal")
	}
	for _, r := range rows {
		if r.actorType != audit.ActorAgent || r.actorID != agentID.String() {
			t.Errorf("confirm audit row %+v, want actor agent:%s", r, agentID)
		}
	}

	w.enable("shield.order.hold")
	out, proposal = w.run("shield.order.hold", inputs["shield.order.hold"])
	if !out.OK {
		t.Fatalf("hold: %+v %+v", out, out.Error)
	}
	rows = w.auditOf(proposal)
	var shieldRow, pilotRow bool
	for _, r := range rows {
		if r.actorType != audit.ActorAgent || r.actorID != agentID.String() {
			t.Errorf("hold audit row %+v, want actor agent:%s", r, agentID)
		}
		shieldRow = shieldRow || r.action == "shield.override"
		pilotRow = pilotRow || (r.action == pilot.AuditExecuted && r.resource == "pilot.proposal")
	}
	if !shieldRow || !pilotRow {
		t.Fatalf("hold audit rows %+v: want shield's own row and pilot.action.executed", rows)
	}

	w.enable("stock.purchase_order.send")
	out, _ = w.run("stock.purchase_order.send", inputs["stock.purchase_order.send"])
	if !out.OK {
		t.Fatalf("send po: %+v %+v", out, out.Error)
	}
	if got := testkit.JSON[idOnly](t, w.env.Do(t, "GET", "/v1/stock/purchase-orders/"+po.ID.String(), w.owner, nil)); got.State != "sent" {
		t.Fatalf("po state %s", got.State)
	}

	// a courier for an order a person approved
	ready := w.draftOrder(pid)
	w.call("POST", "/v1/sales/orders/"+ready.String()+"/confirm", nil, 200)
	w.env.Drain(t)
	if o := w.order(ready); o.Status != "ready_for_dispatch" {
		w.call("POST", "/v1/shield/orders/"+ready.String()+"/override", map[string]any{"decision": "auto_approve", "reason": "known customer"}, 200)
		w.env.Drain(t)
	}
	w.enable("shield.courier.book")
	out, _ = w.run("shield.courier.book", map[string]any{"order_id": ready.String()})
	if !out.OK || out.Status != http.StatusCreated {
		t.Fatalf("book courier for %s order: %+v %+v", w.order(ready).Status, out, out.Error)
	}

	// a reply in the inbox (the sandbox conversation of "Try the agent")
	turn := testkit.JSON[struct {
		Conversation idOnly `json:"conversation"`
	}](t, w.env.Do(t, "POST", "/v1/closer/sandbox/messages", w.owner, map[string]any{"channel": "messenger", "external_user_id": "pilot-u1", "text": "Is the red saree in stock?"}))
	w.enable("closer.conversation.reply")
	out, _ = w.run("closer.conversation.reply", map[string]any{"conversation_id": turn.Conversation.ID.String(), "text": "Yes, it ships today."})
	if !out.OK || out.Status != http.StatusCreated {
		t.Fatalf("reply: %+v %+v", out, out.Error)
	}

	// publishing a draft and recording a refund need a channel and a paid advance: the agent's call reaches the command
	// and gets exactly the answer the owner gets for the same request (never a permission refusal)
	for _, code := range []string{"connect.listing_draft.publish", "shield.advance.record_refund"} {
		a, _ := pilot.ActionByCode(code)
		w.enable(code)
		out, _ := w.run(code, inputs[code])
		path, body, err := a.Request(inputs[code])
		if err != nil {
			t.Fatal(err)
		}
		person := w.env.Do(t, a.Method, path, w.owner, body)
		if out.Status != person.Code || out.Error == nil || out.Error.Code != testkit.ProblemCode(person) || out.Error.Code == "permission_denied" {
			t.Errorf("%s: the agent got %d %+v, the owner %d %s", code, out.Status, out.Error, person.Code, person.Body)
		}
	}

	// listed on the API keys page as the autopilot's principal
	keys := testkit.JSON[struct {
		Data []struct {
			ID    uuid.UUID `json:"id"`
			Kind  string    `json:"kind"`
			Agent string    `json:"agent"`
			Name  string    `json:"name"`
		} `json:"data"`
	}](t, w.env.Do(t, "GET", "/v1/identity/api-keys", w.owner, nil))
	listed := false
	for _, k := range keys.Data {
		listed = listed || (k.ID == agentID && k.Kind == "agent" && k.Agent == pilot.Agent && k.Name == "pilot@pilot-test")
	}
	if !listed {
		t.Fatalf("the agent principal is not on the keys page: %+v", keys.Data)
	}

	// 3. revoked there: it can do nothing (refused before any call, audited as the pilot system actor)
	order2 := w.draftOrder(pid)
	w.enable("sales.order.confirm")
	testkit.Status(t, w.env.Do(t, "DELETE", "/v1/identity/api-keys/"+agentID.String(), w.owner, nil), 204)
	refused := ids.New()
	out, err = w.pilot.Execute(w.ctx, w.tid, pilot.ExecRequest{ProposalID: refused, Action: "sales.order.confirm", Input: map[string]any{"order_id": order2.String()}})
	if err == nil || out.Status != 0 || out.Error == nil || out.Error.Code != "agent_revoked" {
		t.Fatalf("revoked: %+v %v", out, err)
	}
	if o := w.order(order2); o.Status != "draft" {
		t.Fatalf("a revoked agent confirmed an order: %s", o.Status)
	}
	if rows := w.auditOf(refused); len(rows) != 1 || rows[0].action != pilot.AuditRefused || rows[0].actorType != audit.ActorSystem {
		t.Fatalf("refusal audit %+v", rows)
	}

	// 4. a new principal once an action is enabled again; the flag off stops everything
	newID := w.enable("sales.order.confirm")
	if newID == agentID {
		t.Fatal("the revoked principal was revived")
	}
	// the confirmation retried under the new principal is still replayed, never run twice (the idempotency subject is
	// the agent, not the principal's id)
	if again, err := w.pilot.Execute(w.ctx, w.tid, pilot.ExecRequest{ProposalID: confirmed, Action: "sales.order.confirm",
		Input: inputs["sales.order.confirm"]}); err != nil || !again.OK || !again.Replayed {
		t.Fatalf("retry after revoke and re-sync: %+v %+v %v", again, again.Error, err)
	}
	w.flag(false)
	if _, err := w.pilot.Execute(w.ctx, w.tid, pilot.ExecRequest{ProposalID: ids.New(), Action: "sales.order.confirm",
		Input: map[string]any{"order_id": order2.String()}}); err == nil || !strings.Contains(err.Error(), "pilot_disabled") {
		t.Fatalf("flag off: %v", err)
	}
	w.flag(true)
	// the kill switches apply: pilot's own refuses before any call, the command's module's is the router's guard
	ten := w.env.Deps.Platform.Tenancy
	if _, err := ten.Kill(w.ctx, pilot.ModuleID, &w.tid, "test", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pilot.Execute(w.ctx, w.tid, pilot.ExecRequest{ProposalID: ids.New(), Action: "sales.order.confirm",
		Input: map[string]any{"order_id": order2.String()}}); err == nil || !strings.Contains(err.Error(), "module_killed") {
		t.Fatalf("pilot killed: %v", err)
	}
	if _, err := ten.Revive(w.ctx, pilot.ModuleID, &w.tid); err != nil {
		t.Fatal(err)
	}
	if _, err := ten.Kill(w.ctx, "sales", &w.tid, "test", "test"); err != nil {
		t.Fatal(err)
	}
	if out, _ := w.run("sales.order.confirm", map[string]any{"order_id": order2.String()}); out.OK || out.Status != http.StatusServiceUnavailable ||
		out.Error.Code != "module_killed" {
		t.Fatalf("sales killed: %+v %+v", out, out.Error)
	}
	if _, err := ten.Revive(w.ctx, "sales", &w.tid); err != nil {
		t.Fatal(err)
	}
	// unknown actions and inputs outside the schema never reach a command
	for _, req := range []pilot.ExecRequest{
		{ProposalID: ids.New(), Action: "books.payment.refund", Input: map[string]any{}},
		{ProposalID: ids.New(), Action: "sales.order.confirm", Input: map[string]any{"order_id": order2.String(), "status": "delivered"}},
	} {
		if _, err := w.pilot.Execute(w.ctx, w.tid, req); err == nil {
			t.Errorf("%+v accepted", req)
		}
	}
	if o := w.order(order2); o.Status != "draft" {
		t.Fatalf("order2 %s", o.Status)
	}
}

// GET /v1/pilot/actions lists the catalogue with the caller's permission per action and whether the agent principal
// holds it; GET /v1/pilot/agent shows the principal.
func TestActionsAndAgentRoutes(t *testing.T) {
	w := newWorld(t)
	type list struct {
		Data []struct {
			Code          string `json:"code"`
			Permission    string `json:"permission"`
			MoneyOut      bool   `json:"money_out"`
			DefaultMode   string `json:"default_mode"`
			CallerAllowed bool   `json:"caller_allowed"`
			AgentAllowed  bool   `json:"agent_allowed"`
		} `json:"data"`
		Agent pilot.AgentView `json:"agent"`
	}
	got := testkit.JSON[list](t, w.env.Do(t, "GET", "/v1/pilot/actions", w.owner, nil))
	if len(got.Data) != len(pilot.Catalogue()) || got.Agent.Principal != nil || got.Agent.Active || !got.Agent.Enabled {
		t.Fatalf("actions %+v", got)
	}
	for _, a := range got.Data {
		if !a.CallerAllowed || a.AgentAllowed || a.DefaultMode != pilot.ModeOff {
			t.Errorf("owner, no agent: %+v", a)
		}
	}
	agentID := w.enable("sales.order.confirm", "shield.order.hold")
	// a sales key reads the catalogue: it may confirm orders and reply in chat, nothing else
	key := testkit.JSON[struct {
		Secret string `json:"secret"`
	}](t, w.env.Do(t, "POST", "/v1/identity/api-keys", w.owner, map[string]any{"name": "sales desk", "roles": []string{"sales"}, "scopes": []string{"read", "write"}}))
	got = testkit.JSON[list](t, w.env.Do(t, "GET", "/v1/pilot/actions", key.Secret, nil))
	for _, a := range got.Data {
		wantCaller := a.Code == "sales.order.confirm" || a.Code == "closer.conversation.reply"
		// shield.override covers record_refund too, but its policy is off: the permission alone never makes it runnable
		wantAgent := a.Code == "sales.order.confirm" || a.Code == "shield.order.hold"
		if a.CallerAllowed != wantCaller || a.AgentAllowed != wantAgent {
			t.Errorf("sales key: %+v (caller %v agent %v)", a, wantCaller, wantAgent)
		}
	}
	ag := testkit.JSON[pilot.AgentView](t, w.env.Do(t, "GET", "/v1/pilot/agent", w.owner, nil))
	if ag.Principal == nil || ag.Principal.ID != agentID || !ag.Active || strings.Join(ag.Actions, ",") != "sales.order.confirm,shield.order.hold" ||
		strings.Join(ag.Principal.Permissions, ",") != "sales.order.manage,shield.override" {
		t.Fatalf("agent %+v %+v", ag, ag.Principal)
	}
	// and the executor refuses it before any call, although the principal holds shield.override
	refund := ids.New()
	out, err := w.pilot.Execute(w.ctx, w.tid, pilot.ExecRequest{ProposalID: refund, Action: "shield.advance.record_refund",
		Input: map[string]any{"advance_id": ids.New().String(), "amount_minor": 50000, "reference": "TRX9KD2LQ", "reason": "order cancelled"}})
	if err == nil || out.Status != 0 || out.Error == nil || out.Error.Code != "action_not_enabled" {
		t.Fatalf("record_refund with only hold switched on: %+v %v", out, err)
	}
	if rows := w.auditOf(refund); len(rows) != 1 || rows[0].action != pilot.AuditRefused {
		t.Fatalf("refusal audit %+v", rows)
	}
}

// The agent never reaches a branch its giver cannot (B2): given its rights by a branch manager of CTG, it confirms a
// CTG order and is refused (403 branch_forbidden, nothing changed) on an order of the main branch. When that manager
// is disabled the agent stops (agent_creator_lost_access) and an owner switching the action on again makes the SAME
// principal work again, now narrowed to the owner (every branch): the last giver counts.
func TestAgentStaysInItsGiversBranches(t *testing.T) {
	w := newWorld(t)
	pid := w.product("PILOT-BR")
	ctg := testkit.JSON[struct {
		ID                 uuid.UUID `json:"id"`
		DefaultWarehouseID uuid.UUID `json:"default_warehouse_id"`
	}](t, w.env.Do(t, "POST", "/v1/stock/branches", w.owner, map[string]any{"code": "CTG", "name": "Chattogram Agrabad",
		"address": map[string]any{"line1": "12 Agrabad C/A", "district": "Chattogram", "division": "Chattogram"}}))
	if ctg.ID == uuid.Nil || ctg.DefaultWarehouseID == uuid.Nil {
		t.Fatalf("branch %+v", ctg)
	}
	w.call("POST", "/v1/stock/moves", map[string]any{"kind": "receipt", "ref": "RCPT-CTG", "lines": []map[string]any{{"product_id": pid,
		"qty": 10, "warehouse_id": ctg.DefaultWarehouseID, "unit_cost_minor": 60000}}}, 201)
	mainOrder := w.draftOrder(pid)
	rec := w.env.Do(t, "POST", "/v1/sales/orders", w.owner, map[string]any{"channel": "manual", "branch_id": ctg.ID,
		"customer":         map[string]any{"name": "Karim Uddin", "phone": "01812345678"},
		"shipping_address": map[string]any{"line1": "House 3, Road 1", "area": "Agrabad", "district": "Chattogram"},
		"lines":            []map[string]any{{"product_id": pid, "qty": "1"}}, "payment_method": "cod", "submit": false})
	testkit.Status(t, rec, 201)
	ctgOrder := testkit.JSON[idOnly](t, rec).ID

	inv := testkit.JSON[struct {
		Member struct {
			UserID uuid.UUID `json:"user_id"`
		} `json:"member"`
	}](t, w.env.Do(t, "POST", "/v1/identity/users", w.owner, map[string]any{"email": "ctg-manager@pilot.test", "name": "CTG Manager",
		"roles": []string{"branch_manager"}, "branch_ids": []uuid.UUID{ctg.ID}, "password": "a-strong-password"}))
	mgr := inv.Member.UserID
	if mgr == uuid.Nil {
		t.Fatal("no manager")
	}
	w.pilot.SetEnabled("sales.order.confirm")
	a, err := w.pilot.SyncAgent(w.ctx, w.tid, mgr, "sales.order.confirm")
	if err != nil || a == nil || a.CreatedBy == nil || *a.CreatedBy != mgr {
		t.Fatalf("sync by the manager: %+v %v", a, err)
	}

	out, _ := w.run("sales.order.confirm", map[string]any{"order_id": mainOrder.String()})
	if out.OK || out.Status != http.StatusForbidden || out.Error == nil || out.Error.Code != "branch_forbidden" {
		t.Fatalf("main-branch order by a CTG manager's agent: %+v %+v", out, out.Error)
	}
	if o := w.order(mainOrder); o.Status != "draft" {
		t.Fatalf("the agent confirmed an order outside its giver's branches: %s", o.Status)
	}
	if out, _ := w.run("sales.order.confirm", map[string]any{"order_id": ctgOrder.String()}); !out.OK {
		t.Fatalf("CTG order: %+v %+v", out, out.Error)
	}

	// the manager is disabled: the agent stops; an owner enabling the action again recovers the same principal
	testkit.Status(t, w.env.Do(t, "PATCH", "/v1/identity/users/"+mgr.String(), w.owner, map[string]any{"disabled": true}), 200)
	_ = w.env.Deps.Cache.Del(w.ctx, "identity:principal:"+mgr.String()+":"+w.tid.String())
	if _, err := w.pilot.Execute(w.ctx, w.tid, pilot.ExecRequest{ProposalID: ids.New(), Action: "sales.order.confirm",
		Input: map[string]any{"order_id": mainOrder.String()}}); err == nil || !strings.Contains(err.Error(), "agent_creator_lost_access") {
		t.Fatalf("giver disabled: %v", err)
	}
	if again := w.enable("sales.order.confirm"); again != a.ID {
		t.Fatalf("the owner's re-sync made principal %s, want the same %s", again, a.ID)
	}
	if out, _ := w.run("sales.order.confirm", map[string]any{"order_id": mainOrder.String()}); !out.OK {
		t.Fatalf("after the owner re-enabled the action: %+v %+v", out, out.Error)
	}
}
