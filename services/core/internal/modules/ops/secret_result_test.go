package ops

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

// BUG-0844: ops.create_tester_workspace returns the owner's one-time password one level down (owner.temporary_password).
// carriesSecret looked at top-level keys only, so the response was kept for an idempotent replay for 24 h.
func TestCarriesSecretFindsNestedOneTimeValues(t *testing.T) {
	owner := &OwnerResult{UserID: uuid.New(), Email: "tester@example.test", Created: true, TemporaryPassword: "Xk2-one-time"}
	cases := []struct {
		name string
		v    any
		want bool
	}{
		{"top level (identity password reset)", map[string]any{"temporary_password": "abc"}, true},
		{"nested struct (tester workspace owner)", map[string]any{"workspace": map[string]any{"id": "w"}, "owner": owner}, true},
		{"nested in a typed result", struct {
			Owner *OwnerResult `json:"owner"`
		}{owner}, true},
		{"raw JSON, nested in a list", json.RawMessage(`{"data":[{"key":{"secret":"s3"}}]}`), true},
		{"emailed: no password shown", map[string]any{"owner": &OwnerResult{UserID: uuid.New(), InvitationSent: true}}, false},
		{"empty secret", map[string]any{"owner": map[string]any{"temporary_password": ""}}, false},
		{"no secret", map[string]any{"workspace": map[string]any{"name": "Shop"}}, false},
		{"not an object", "temporary_password", false},
	}
	for _, c := range cases {
		if got := carriesSecret(c.v); got != c.want {
			t.Errorf("%s: carriesSecret = %v, want %v", c.name, got, c.want)
		}
	}
}
