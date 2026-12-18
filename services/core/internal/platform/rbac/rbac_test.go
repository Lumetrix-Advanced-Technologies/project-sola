package rbac

import "testing"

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
