package notify

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// BUG-0852 end to end: an operator's two-step reset (identity.reset_two_step, `owletly admin reset-two-step`) emails
// the person the two_step_reset notice through this module: platform-wide (no workspace), no password, the "not me"
// security address; identity answers notice_sent=true. identity's TestResetTwoStepTellsThePerson covers the fallbacks.
func TestTwoStepResetNoticeThroughIdentity(t *testing.T) {
	h := newHarness(t, identity.New())
	mailer := &fakeMailer{}
	h.m.svc.tr.mailer = mailer
	const email = "rafi@lumetrix.example"
	invoke := func(key, in string) map[string]any {
		t.Helper()
		res, err := h.env.Deps.Platform.Registry.Invoke(h.ctx, module.ActionCall{Key: key, Input: json.RawMessage(in), Confirm: true,
			Actor: audit.System("test")}, nil)
		must.NoErr(t, err)
		b, _ := json.Marshal(res)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return out
	}
	if out := invoke(identity.ActionCreatePlatformAdmin, `{"email":"`+email+`","name":"Rafi"}`); out["invitation_sent"] != true {
		t.Fatalf("create operator %v", out)
	}
	// two-step login on (its set-up is identity's to test)
	must.NoErr(t, h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `UPDATE identity.users SET totp_enabled_at=now() WHERE lower(email)=$1`, email)
		return err
	}))
	out := invoke(identity.ActionResetTwoStep, `{"email":"`+email+`"}`)
	if out["two_step_enabled"] != false || out["was_enabled"] != true || out["notice_sent"] != true {
		t.Fatalf("reset %v", out)
	}
	sent := mailer.all()
	if len(sent) != 2 || sent[1].To.Address != email {
		t.Fatalf("emails %+v", sent)
	}
	if n := sent[1]; !strings.Contains(n.Subject, "Two-step login was turned off") || !strings.Contains(n.Text, "Hello Rafi") ||
		!strings.Contains(n.Text, "security@owletly.com") || strings.Contains(n.Text, "password: ") {
		t.Fatalf("notice %q\n%s", n.Subject, n.Text)
	}
	ms := h.messages()
	if len(ms) != 2 || ms[1].Template != TplTwoStepReset || ms[1].Status != StatusSent || ms[1].TenantID != nil {
		t.Fatalf("stored %+v", ms)
	}
}
