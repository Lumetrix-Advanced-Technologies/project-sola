package pilot_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/pilot"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// The launch catalogue is the seven commands that already exist in core (beta plan C1), each a POST of its own
// module, every one off by default, money-out exactly where money leaves the merchant, and none needing a pilot
// permission (the agent principal can never change its own policies).
func TestLaunchCatalogue(t *testing.T) {
	want := map[string]struct {
		perm             string
		moneyOut, revers bool
	}{
		"closer.conversation.reply":     {"closer.conversation.manage", false, false},
		"sales.order.confirm":           {"sales.order.manage", false, true},
		"shield.order.hold":             {"shield.override", false, true},
		"shield.courier.book":           {"shield.dispatch.manage", false, true},
		"stock.purchase_order.send":     {"stock.purchase.manage", true, true},
		"connect.listing_draft.publish": {"connect.manage", false, true},
		"shield.advance.record_refund":  {"shield.override", true, false},
	}
	cat := pilot.Catalogue()
	if len(cat) != len(want) {
		t.Fatalf("catalogue has %d actions, want %d", len(cat), len(want))
	}
	for _, a := range cat {
		w, ok := want[a.Code]
		if !ok {
			t.Errorf("unexpected action %s", a.Code)
			continue
		}
		if a.Permission != w.perm || a.MoneyOut != w.moneyOut || a.Reversible != w.revers {
			t.Errorf("%s: permission %s money_out %v reversible %v, want %+v", a.Code, a.Permission, a.MoneyOut, a.Reversible, w)
		}
		if a.DefaultMode != pilot.ModeOff || a.Via != pilot.ViaREST || !strings.HasPrefix(a.Path, "/v1/"+a.Module+"/") ||
			strings.HasPrefix(a.Permission, "pilot.") || a.Input["additionalProperties"] != false {
			t.Errorf("%s: %+v", a.Code, a)
		}
		if got, ok := pilot.ActionByCode(a.Code); !ok || got != a {
			t.Errorf("%s: not found by code", a.Code)
		}
	}
	if _, ok := pilot.ActionByCode("books.payment.send"); ok {
		t.Fatal("an action outside the catalogue")
	}
}

func TestPermissionsForEnabledActions(t *testing.T) {
	got, err := pilot.PermissionsFor([]string{"shield.order.hold", "sales.order.confirm", "shield.advance.record_refund", "sales.order.confirm"})
	if err != nil || !slices.Equal(got, []string{"sales.order.manage", "shield.override"}) {
		t.Fatalf("permissions %v %v", got, err)
	}
	if got, err := pilot.PermissionsFor(nil); err != nil || len(got) != 0 {
		t.Fatalf("none enabled: %v %v", got, err)
	}
	if _, err := pilot.PermissionsFor([]string{"sales.order.confirm", "books.journal.post"}); apperr.From(err).Code != "unknown_action" {
		t.Fatalf("unknown action: %v", err)
	}
}

// An action's input becomes exactly one call: path variables filled (escaped) from the input, the rest the body, and
// nothing the schema does not allow (a proposal cannot smuggle a field into the command).
func TestActionRequest(t *testing.T) {
	confirm, _ := pilot.ActionByCode("sales.order.confirm")
	path, body, err := confirm.Request(map[string]any{"order_id": "6f1e8f0c-1b5a-4a43-9f0e-3d6a1b2c3d4e"})
	if err != nil || path != "/v1/sales/orders/6f1e8f0c-1b5a-4a43-9f0e-3d6a1b2c3d4e/confirm" || body != nil {
		t.Fatalf("confirm: %q %v %v", path, body, err)
	}
	hold, _ := pilot.ActionByCode("shield.order.hold")
	path, body, err = hold.Request(map[string]any{"order_id": "6f1e8f0c-1b5a-4a43-9f0e-3d6a1b2c3d4e", "decision": "voice_confirm", "reason": "new customer"})
	if err != nil || path != "/v1/shield/orders/6f1e8f0c-1b5a-4a43-9f0e-3d6a1b2c3d4e/override" || body["decision"] != "voice_confirm" || body["order_id"] != nil {
		t.Fatalf("hold: %q %v %v", path, body, err)
	}
	for name, in := range map[string]map[string]any{
		"approve through hold": {"order_id": "6f1e8f0c-1b5a-4a43-9f0e-3d6a1b2c3d4e", "decision": "auto_approve", "reason": "ok ok"},
		"an extra field":       {"order_id": "6f1e8f0c-1b5a-4a43-9f0e-3d6a1b2c3d4e", "decision": "voice_confirm", "reason": "x y z", "amount_minor": 5},
		"a path in the id":     {"order_id": "../../identity/api-keys", "decision": "voice_confirm", "reason": "x y z"},
		"no order":             {"decision": "voice_confirm", "reason": "x y z"},
	} {
		if _, _, err := hold.Request(in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	refund, _ := pilot.ActionByCode("shield.advance.record_refund")
	if _, _, err := refund.Request(map[string]any{"advance_id": "6f1e8f0c-1b5a-4a43-9f0e-3d6a1b2c3d4e", "reference": "TRX123", "reason": "late"}); err == nil {
		t.Fatal("a money-out action without its amount")
	}
	if n, ok := refund.Amount(map[string]any{"amount_minor": float64(120000)}); !ok || n != 120000 {
		t.Fatalf("amount %d %v", n, ok)
	}
	po, _ := pilot.ActionByCode("stock.purchase_order.send")
	if _, ok := po.Amount(map[string]any{"po_id": "x"}); ok || po.AmountFrom != pilot.AmountFromProposal {
		t.Fatal("a purchase order's amount comes from the proposal")
	}
}

func TestRequestIDsCarryTheProposal(t *testing.T) {
	id := [16]byte{1}
	if got := pilot.RequestIDOf(id); got != "pilot:01000000-0000-0000-0000-000000000000" || pilot.IdempotencyKeyOf(id) != got {
		t.Fatalf("request id %q", got)
	}
}
