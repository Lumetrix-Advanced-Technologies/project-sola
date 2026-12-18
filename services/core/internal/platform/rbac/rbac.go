// Package rbac computes the role → permission map from module manifests
// (contract §10). The identity module owns the policy (it serves
// GET /v1/identity/roles and stamps permissions onto principals); the
// computation lives here so httpx/testkit can use the same rules without
// importing a module package.
//
// Roles:
//
//	owner       everything (always; also implies permissions added later)
//	admin       everything except identity.owner.* and billing.manage
//	accountant  books.*, billing.read                        + viewer
//	sales       crm.*, sales.*, closer.*, checkout.*, live.*, try.link.* + viewer
//	warehouse   stock.*, shield.dispatch.*                   + viewer
//	marketer    pulse.*, play.*, try.*                       + viewer
//	viewer      every permission whose last segment is read/list/view/export
//	            or ends in "_read" (e.g. "books.report.read"), except the
//	            keys in ReadExempt (billing.read)
package rbac

import (
	"sort"
	"strings"
)

// Role names.
const (
	Owner      = "owner"
	Admin      = "admin"
	Accountant = "accountant"
	Sales      = "sales"
	Warehouse  = "warehouse"
	Marketer   = "marketer"
	Viewer     = "viewer"
)

// Roles lists every role, most privileged first.
var Roles = []string{Owner, Admin, Accountant, Sales, Warehouse, Marketer, Viewer}

// Descriptions of each role (GET /v1/identity/roles).
var Descriptions = map[string]string{
	Owner:      "Full control of the workspace, including ownership and billing.",
	Admin:      "Everything except ownership transfer, owner-only settings and paying for Owletly.",
	Accountant: "Books: ledger, invoices, payments, taxes and reports; sees the Owletly plan and invoices. Read-only elsewhere.",
	Sales:      "CRM, orders, the AI sales inbox, checkout and try-on links and live selling.",
	Warehouse:  "Stock, warehouses, purchasing and courier dispatch.",
	Marketer:   "Ad attribution, profit dashboards, try-on and gamification.",
	Viewer:     "Read-only access to everything except the Owletly plan and invoices.",
}

// Grants are glob patterns per role ("*" matches the rest of the key).
var Grants = map[string][]string{
	Admin: {"*"},
	// billing.read: what the workspace pays Owletly is for the owner, admins and accountants (BUG-0439)
	Accountant: {"books.*", "billing.read"},
	// try.link.*: sales agents send try-on viewer links in chat like checkout links (try.md platform request)
	Sales:     {"crm.*", "sales.*", "closer.*", "checkout.*", "live.*", "try.link.*"},
	Warehouse: {"stock.*", "shield.dispatch.*"},
	Marketer:  {"pulse.*", "play.*", "try.*"},
}

// Denies are removed from a role after grants (admin may not act as owner; buying, changing or cancelling the
// Owletly plan and paying its invoices is the owner's alone, BUG-0439).
var Denies = map[string][]string{
	Admin: {"identity.owner.*", "billing.manage"},
}

// ReadExempt are read permissions the viewer rule does not give every role: a role holds them only through Grants
// (BUG-0439: the workspace's Owletly plan and invoices are not for sales, warehouse, marketer or viewer).
var ReadExempt = []string{"billing.read"}

// ValidRole reports whether r is a known role.
func ValidRole(r string) bool {
	for _, x := range Roles {
		if x == r {
			return true
		}
	}
	return false
}

// IsReadOnly reports whether a permission key is a read permission (granted to viewer).
func IsReadOnly(key string) bool {
	last := key
	if i := strings.LastIndexByte(key, '.'); i >= 0 {
		last = key[i+1:]
	}
	switch last {
	case "read", "list", "view", "export":
		return true
	}
	return strings.HasSuffix(last, "_read")
}

// Match reports whether key matches a glob pattern ("books.*", "*", exact).
func Match(pattern, key string) bool {
	if pattern == "*" || pattern == key {
		return true
	}
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(key, strings.TrimSuffix(pattern, "*"))
	}
	return false
}

func matchAny(patterns []string, key string) bool {
	for _, p := range patterns {
		if Match(p, key) {
			return true
		}
	}
	return false
}

// Set is an immutable permission set. A nil Set allows nothing; use
// Set.Allows, which also honours the owner wildcard.
type Set struct {
	all   bool
	perms map[string]struct{}
}

// All returns a set that allows every permission (owner).
func All() Set { return Set{all: true} }

// Allows reports whether perm is in the set.
func (s Set) Allows(perm string) bool {
	if s.all {
		return true
	}
	_, ok := s.perms[perm]
	return ok
}

// IsAll reports whether the set allows everything.
func (s Set) IsAll() bool { return s.all }

// Keys lists the permissions (sorted; ["*"] for owner).
func (s Set) Keys() []string {
	if s.all {
		return []string{"*"}
	}
	out := make([]string, 0, len(s.perms))
	for k := range s.perms {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Map is the computed role → permission map for a set of declared permissions.
type Map struct {
	all    []string
	byRole map[string]Set
}

// Build computes the map from every declared permission key.
func Build(declared []string) *Map {
	uniq := map[string]struct{}{}
	for _, k := range declared {
		uniq[k] = struct{}{}
	}
	all := make([]string, 0, len(uniq))
	for k := range uniq {
		all = append(all, k)
	}
	sort.Strings(all)
	m := &Map{all: all, byRole: map[string]Set{Owner: All()}}
	for _, role := range Roles {
		if role == Owner {
			continue
		}
		set := map[string]struct{}{}
		for _, k := range all {
			if role != Admin && IsReadOnly(k) && !matchAny(ReadExempt, k) {
				set[k] = struct{}{} // every non-admin role can read everything not exempt
			}
			for _, g := range Grants[role] {
				if Match(g, k) {
					set[k] = struct{}{}
				}
			}
			for _, d := range Denies[role] {
				if Match(d, k) {
					delete(set, k)
				}
			}
		}
		m.byRole[role] = Set{perms: set}
	}
	// The map is immutable after Build: safe for concurrent use.
	return m
}

// Declared returns every declared permission key (sorted).
func (m *Map) Declared() []string { return append([]string(nil), m.all...) }

// Role returns the set for one role.
func (m *Map) Role(role string) Set { return m.byRole[role] }

// ForRoles returns the union of the given roles' permissions. Unknown roles
// grant nothing. "owner" short-circuits to All.
func (m *Map) ForRoles(roles []string) Set {
	union := map[string]struct{}{}
	for _, r := range roles {
		s, ok := m.byRole[r]
		if !ok {
			continue
		}
		if s.all {
			return All()
		}
		for k := range s.perms {
			union[k] = struct{}{}
		}
	}
	return Set{perms: union}
}
