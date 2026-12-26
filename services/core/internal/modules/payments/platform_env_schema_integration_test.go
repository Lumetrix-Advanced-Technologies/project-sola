package payments_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// D-1676 / CRED-2: the Lumetrix Stripe keys are no settings any more. The schema refuses stripe.secret_key,
// publishable_key, connect_webhook_secret and mode on the global layer (where they used to live) and on a workspace
// layer alike — what the ops settings editor answers as 400 validation_failed — while the non-credential Stripe
// settings (api_version, base_url, connect_client_id) are still accepted.
func TestPlatformStripeKeysRefusedBySchema(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	tid := h.env.Tenant
	for _, layer := range []*uuid.UUID{nil, &tid} {
		for _, stripe := range []map[string]any{
			{"secret_key": "sk_test_Qm9ndXNLZXlGb3JUZXN0cw"},
			{"publishable_key": "pk_test_Qm9ndXNQdWJsaXNoYWJsZQ"},
			{"connect_webhook_secret": "whsec_Qm9ndXNXZWJob29r"},
			{"mode": "live"},
		} {
			_, err := h.env.Deps.Settings.Set(h.ctx, layer, payments.ModuleID, map[string]any{"stripe": stripe}, "test")
			if err == nil || apperr.From(err).Code != "validation_failed" {
				t.Fatalf("layer %v accepted stripe %v: %v", layer, stripe, err)
			}
		}
	}
	_, err := h.env.Deps.Settings.Set(context.Background(), nil, payments.ModuleID,
		map[string]any{"stripe": map[string]any{"api_version": "2026-10-29.clover", "connect_client_id": "ca_Qm9ndXNDbGllbnQ"}}, "test")
	must.NoErr(t, err, "the non-credential stripe settings are refused too")
}
