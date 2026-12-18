package billing

import (
	"slices"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// BUG-0439: the platform RBAC map gives billing's permissions to exactly the roles billing's own gate admits
// (readRoles / manageRoles), so GET /v1/identity/roles and /me never list a billing permission a role cannot use. It
// also catches a renamed permission that rbac's ReadExempt / Grants / Denies no longer name.
func TestRBACGrantsBillingToTheGatedRolesOnly(t *testing.T) {
	m := rbac.Build([]string{PermRead, PermManage})
	for _, role := range rbac.Roles {
		set := m.ForRoles([]string{role})
		if got, want := set.Allows(PermRead), slices.Contains(readRoles, role); got != want {
			t.Errorf("%s holds %s = %v, billing's gate admits it = %v", role, PermRead, got, want)
		}
		if got, want := set.Allows(PermManage), slices.Contains(manageRoles, role); got != want {
			t.Errorf("%s holds %s = %v, billing's gate admits it = %v", role, PermManage, got, want)
		}
	}
}
