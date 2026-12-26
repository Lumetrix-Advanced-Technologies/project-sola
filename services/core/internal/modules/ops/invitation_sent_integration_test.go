package ops_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// When the notifications module emails a new person's one-time password (A-27, P2-12), the operator who created the
// account must be told so: ops' answers carry invitation_sent and no password. Before 2026-12-07 the flag was
// dropped on the way from identity, so the CLI and the ops console said nothing and the operator looked for a password
// that was never shown (found in the alpha rehearsal).
func TestOperatorLearnsTheInvitationWasEmailed(t *testing.T) {
	h := newHarness(t)
	h.identity.emailed.Store(true)

	created := decode[ops.CreatedTenant](t, h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{
		"slug": "mailed-shop", "name": "Mailed Shop", "owner": map[string]any{"email": "owner@mailed.test", "name": "Owner"},
	}, http.StatusCreated))
	if created.Owner == nil || !created.Owner.InvitationSent || created.Owner.TemporaryPassword != "" {
		t.Fatalf("owner = %+v, want invitation_sent and no password", created.Owner)
	}

	rec := h.do(t, "POST", "/ops/v1/modules/ops/actions/"+ops.ActionAddWorkspaceMember, h.admin, map[string]any{
		"tenant_id": created.Tenant.ID, "reason": "a tester", "confirm": true,
		"input": map[string]any{"email": "rafi@mailed.test", "name": "Rafi", "role": "sales"},
	}, http.StatusOK)
	var res struct {
		Result map[string]any `json:"result"`
	}
	must.NoErr(t, json.Unmarshal(rec.Body.Bytes(), &res))
	if res.Result["invitation_sent"] != true || res.Result["temporary_password"] != nil {
		t.Fatalf("add member = %v, want invitation_sent and no password", res.Result)
	}

	// without a notifications module the password is shown once, as before
	h.identity.emailed.Store(false)
	created = decode[ops.CreatedTenant](t, h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{
		"slug": "shown-shop", "name": "Shown Shop", "owner": map[string]any{"email": "owner@shown.test", "name": "Owner"},
	}, http.StatusCreated))
	if created.Owner == nil || created.Owner.InvitationSent || created.Owner.TemporaryPassword == "" {
		t.Fatalf("owner = %+v, want the password shown once", created.Owner)
	}
}
