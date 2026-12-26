package rbac

import (
	"encoding/json"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"os"
	"testing"
)

func TestBuildRoleGrants(t *testing.T) {
	m := Build([]string{
		"books.journal.post", "books.report.read", "stock.item.write", "stock.item.read",
		"shield.dispatch.book", "shield.rule.write", "pulse.campaign.write", "crm.contact.write",
		"identity.owner.manage", "identity.user.read", "closer.inbox.reply", "try.asset.write", "try.link.manage", "play.game.write",
	})
	cases := []struct {
		role, perm string
		want       bool
	}{
		{Owner, "anything.not.declared", true},
		{Admin, "books.journal.post", true},
		{Admin, "identity.owner.manage", false},
		{Accountant, "books.journal.post", true},
		{Accountant, "stock.item.write", false},
		{Accountant, "stock.item.read", true}, // reads for every role
		{Sales, "crm.contact.write", true},
		{Sales, "closer.inbox.reply", true},
		{Sales, "books.journal.post", false},
		{Sales, "try.link.manage", true},  // platform request (try.md): sales send try-on links in chat
		{Sales, "try.asset.write", false}, // assets stay with marketers
		{Warehouse, "stock.item.write", true},
		{Warehouse, "shield.dispatch.book", true},
		{Warehouse, "shield.rule.write", false},
		{Marketer, "pulse.campaign.write", true},
		{Marketer, "try.asset.write", true},
		{Marketer, "play.game.write", true},
		{Viewer, "books.report.read", true},
		{Viewer, "identity.user.read", true},
		{Viewer, "books.journal.post", false},
		{"ghost", "books.report.read", false},
	}
	for _, c := range cases {
		if got := m.ForRoles([]string{c.role}).Allows(c.perm); got != c.want {
			t.Errorf("%s / %s = %v, want %v", c.role, c.perm, got, c.want)
		}
	}
	if !m.ForRoles([]string{Viewer, Owner}).IsAll() {
		t.Fatal("owner in a role list must short-circuit to all")
	}
	u := m.ForRoles([]string{Accountant, Warehouse})
	if !u.Allows("books.journal.post") || !u.Allows("stock.item.write") {
		t.Fatal("union of roles")
	}
	if !IsReadOnly("books.report.read") || !IsReadOnly("stock.item.list") || !IsReadOnly("books.ledger_read") || IsReadOnly("books.journal.post") {
		t.Fatal("IsReadOnly")
	}
	// BUG-1479: an export hands data out of Owletly; the viewer rule and read-only operators never get one
	for _, k := range []string{"ops.training.export", "books.report.export", "crm.contact.export"} {
		if IsReadOnly(k) {
			t.Errorf("%s counts as a read", k)
		}
	}
	if Build([]string{"crm.contact.export"}).ForRoles([]string{Viewer}).Allows("crm.contact.export") {
		t.Error("the viewer rule grants an export")
	}
}

// BUG-0439: billing.read belongs to owner, admin and accountant only (not through the viewer rule), billing.manage to
// the owner only (denied to admin), so GET /v1/identity/roles lists only what billing lets each role use.
func TestBillingPermissions(t *testing.T) {
	m := Build([]string{"billing.read", "billing.manage", "books.read", "crm.read", "ops.billing.read"})
	type check struct {
		role, perm string
		want       bool
	}
	cases := []check{
		{Owner, "billing.read", true},
		{Owner, "billing.manage", true},
		{Admin, "billing.read", true},
		{Admin, "billing.manage", false},
		{Accountant, "billing.read", true},
		{Accountant, "billing.manage", false},
		{Accountant, "books.read", true},
	}
	for _, role := range []string{Sales, Warehouse, Marketer, Viewer} {
		cases = append(cases, check{role, "billing.read", false}, check{role, "billing.manage", false},
			check{role, "books.read", true}, check{role, "crm.read", true}, // the viewer rule still gives every other read
			check{role, "ops.billing.read", true}) // exempt is the exact key, not every key ending in it
	}
	for _, c := range cases {
		if got := m.ForRoles([]string{c.role}).Allows(c.perm); got != c.want {
			t.Errorf("%s / %s = %v, want %v", c.role, c.perm, got, c.want)
		}
	}
	if u := m.ForRoles([]string{Viewer, Accountant}); !u.Allows("billing.read") || u.Allows("billing.manage") {
		t.Error("an accountant who is also a viewer reads billing and manages nothing")
	}
}

// Public beta, track B2: the two branch roles. A branch manager holds what a branch does (stock, orders, the
// counter, customers, dispatch, the branch's members) and every read, never the workspace-wide knobs; a cashier
// holds the counter and the reads a counter needs and NOT the viewer rule. Owners and admins are never branch-scoped.
func TestBranchRoles(t *testing.T) {
	m := Build([]string{
		"stock.read", "stock.move.manage", "stock.pricing.manage", "stock.product.manage",
		"sales.read", "sales.order.manage", "sales.settings.manage",
		"pos.read", "pos.sell", "pos.return", "pos.register.manage", "pos.session.manage",
		"books.read", "books.reports.read", "books.journal.post", "books.settings.manage", "books.period.lock",
		"pulse.read", "pulse.settings.manage", "crm.read", "crm.contact.manage", "shield.dispatch.book", "shield.rule.write",
		"identity.user.read", "identity.user.invite", "identity.user.manage", "identity.api_key.read", "identity.api_key.manage",
		"identity.owner.manage", "billing.read", "billing.manage", "connect.webhook.manage",
		"pilot.read", "pilot.policy.manage", "pilot.approve", "pilot.stop",
	})
	cases := []struct {
		role, perm string
		want       bool
	}{
		{BranchManager, "stock.move.manage", true},
		{BranchManager, "stock.product.manage", true},
		{BranchManager, "stock.pricing.manage", false}, // prices are the workspace's until B7
		{BranchManager, "sales.order.manage", true},
		{BranchManager, "sales.settings.manage", false},
		{BranchManager, "pos.register.manage", true},
		{BranchManager, "crm.contact.manage", true},
		{BranchManager, "shield.dispatch.book", true},
		{BranchManager, "shield.rule.write", false},
		{BranchManager, "books.reports.read", true}, // the branch's P&L (scoped by httpx.BranchScope)
		{BranchManager, "books.journal.post", false},
		{BranchManager, "books.settings.manage", false},
		{BranchManager, "books.period.lock", false},
		{BranchManager, "pulse.read", true},
		{BranchManager, "pulse.settings.manage", false},
		{BranchManager, "identity.user.invite", true},
		{BranchManager, "identity.user.manage", true},
		{BranchManager, "identity.api_key.read", false},
		{BranchManager, "identity.api_key.manage", false},
		{BranchManager, "identity.owner.manage", false},
		{BranchManager, "billing.read", false},
		{BranchManager, "billing.manage", false},
		{BranchManager, "connect.webhook.manage", false},
		{BranchManager, "pilot.read", true},
		{BranchManager, "pilot.policy.manage", true}, // their branches' policies only (pilot checks the branch scope, C3)
		{BranchManager, "pilot.approve", false},
		{BranchManager, "pilot.stop", false},
		{Cashier, "pos.sell", true},
		{Cashier, "pos.return", true},
		{Cashier, "pos.register.manage", false}, // selling past the stock and the methods are the manager's (B3)
		{Cashier, "pos.session.manage", true},
		{Cashier, "pos.read", true},
		{BranchManager, "pos.session.manage", true},
		{BranchManager, "pos.return", true},
		{Cashier, "stock.read", true},
		{Cashier, "sales.read", true},
		{Cashier, "crm.read", true},
		{Cashier, "books.read", false}, // no viewer rule
		{Cashier, "books.reports.read", false},
		{Cashier, "pulse.read", false},
		{Cashier, "identity.user.read", false},
		{Cashier, "stock.move.manage", false},
		{Cashier, "sales.order.manage", false},
		{Viewer, "pos.read", true},
		{Viewer, "pos.sell", false},
	}
	for _, c := range cases {
		if got := m.ForRoles([]string{c.role}).Allows(c.perm); got != c.want {
			t.Errorf("%s / %s = %v, want %v", c.role, c.perm, got, c.want)
		}
	}
	if !Match("*.settings.manage", "books.settings.manage") || Match("*.settings.manage", "books.settings.read") || Match("*.settings.manage", "settings.manage") {
		t.Error("Match with a leading *. segment")
	}
	for _, r := range Roles {
		if !ValidRole(r) {
			t.Errorf("ValidRole(%s)", r)
		}
	}
	if !BranchUnscoped([]string{Cashier, Admin}) || BranchUnscoped([]string{BranchManager, Cashier}) || BranchUnscoped(nil) {
		t.Error("BranchUnscoped: owners and admins only")
	}
}

// TestMatchCases runs the cases the console's permission rule is tested with too (testdata/match.json; apps/console
// src/lib/me.test.ts), so the two cannot drift apart (BUG-1545).
func TestMatchCases(t *testing.T) {
	raw, err := os.ReadFile("testdata/match.json")
	must.NoErr(t, err)
	var file struct {
		Cases [][3]any `json:"cases"`
	}
	must.NoErr(t, json.Unmarshal(raw, &file))
	if len(file.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range file.Cases {
		pattern, key, want := c[0].(string), c[1].(string), c[2].(bool)
		if got := Match(pattern, key); got != want {
			t.Errorf("Match(%q, %q) = %v, want %v", pattern, key, got, want)
		}
	}
}
