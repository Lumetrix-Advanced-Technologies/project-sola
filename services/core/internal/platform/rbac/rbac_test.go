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
