package notify

import (
	"encoding/json"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// notify.send_test answers with the outcome it recorded: an SMS through the simulator route is "simulated" by
// "simulator", as the delivery log says. Before 2026-12-07 the answer carried the message as it was before the attempt
// ("sending", no provider) although the log was right (found in the alpha rehearsal).
func TestSendTestReportsTheRecordedOutcome(t *testing.T) {
	h := newHarness(t)
	res, err := h.env.Deps.Platform.Registry.Invoke(h.ctx, module.ActionCall{Key: ActionSendTest, Actor: audit.System("ops-test"),
		Input: json.RawMessage(`{"channel":"sms","to":"+8801712345671"}`)}, nil)
	must.NoErr(t, err)
	out := res.(map[string]any)
	if out["status"] != StatusSimulated || out["provider"] != "simulator" || out["left_the_server"] != false {
		t.Fatalf("send_test answered %v, want status simulated by the simulator", out)
	}
	ms := h.messages()
	if len(ms) != 1 || ms[0].Status != StatusSimulated || ms[0].Provider != "simulator" {
		t.Fatalf("delivery log %+v", ms)
	}
}
