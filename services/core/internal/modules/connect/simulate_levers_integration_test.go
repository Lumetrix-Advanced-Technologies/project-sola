package connect_test

import (
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// The simulator levers the black-box E2E suite drives over HTTP (POST /v1/connect/connections/{id}/simulate): a payout
// that is not final yet and its later status change (booked only once paid), and the quantity the channel shows for a
// variant (what every channel received from owletly's stock push). Before 2026-12-04 a payout could only be simulated
// already paid and the channel's stock was visible to white-box tests only, so the E2E scenario could not check
// "booked only when final" or "both channels received the new quantity".
func TestConnectSimulateLevers(t *testing.T) {
	w := newWorld(t)
	tee := w.product("LEVER-TEE", 100000, 7)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, tee), tee)
	path := "/v1/connect/connections/" + shop.String() + "/simulate"

	// inventory: the channel shows what owletly pushed (7); unknown variants are reported, not invented
	inv := testkit.JSON[struct {
		Data []struct {
			ExternalVariantID string `json:"external_variant_id"`
			Known             bool   `json:"known"`
			Available         *int64 `json:"available"`
		} `json:"data"`
	}](t, w.call("POST", path, map[string]any{"action": "inventory", "external_variant_ids": []string{l.ExternalVariantID, "nope"}}, 200))
	if len(inv.Data) != 2 || !inv.Data[0].Known || inv.Data[0].Available == nil || *inv.Data[0].Available != 7 || inv.Data[1].Known || inv.Data[1].Available != nil {
		t.Fatalf("channel inventory %+v", inv.Data)
	}
	w.call("POST", path, map[string]any{"action": "inventory"}, 400)
	many := make([]string, 101)
	for i := range many {
		many[i] = l.ExternalVariantID
	}
	w.call("POST", path, map[string]any{"action": "inventory", "external_variant_ids": many}, 400)

	// owletly's stock changes (a receipt): the debounced push reaches the channel
	w.receive(tee, 3)
	w.settle()
	w.advance(10 * time.Second)
	inv = testkit.JSON[struct {
		Data []struct {
			ExternalVariantID string `json:"external_variant_id"`
			Known             bool   `json:"known"`
			Available         *int64 `json:"available"`
		} `json:"data"`
	}](t, w.call("POST", path, map[string]any{"action": "inventory", "external_variant_ids": []string{l.ExternalVariantID}}, 200))
	if inv.Data[0].Available == nil || *inv.Data[0].Available != 10 {
		t.Fatalf("channel inventory after the receipt %+v", inv.Data)
	}
	w.simulate(shop, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 2)}})
	w.settle()

	// payout in transit: recorded, not booked; then paid (no webhook: the poll reads it) → booked once
	po := testkit.JSON[struct {
		Payout commerce.Payout `json:"payout"`
	}](t, w.call("POST", path, map[string]any{"action": "payout", "status": "in_transit"}, 200)).Payout
	if po.Status != commerce.PayoutInTransit || po.PaidAt != nil || po.ExternalID == "" {
		t.Fatalf("payout %+v", po)
	}
	w.settle()
	ps := w.payouts(shop)
	if len(ps) != 1 || ps[0].PostingStatus != "pending" || ps[0].JournalEntryID != nil {
		t.Fatalf("in transit payout booked %+v", ps)
	}
	w.call("POST", path, map[string]any{"action": "payout", "status": "bogus"}, 400)
	w.call("POST", path, map[string]any{"action": "payout_status", "status": "paid"}, 400)
	w.call("POST", path, map[string]any{"action": "payout_status", "external_payout_id": "nope", "status": "paid"}, 404)
	w.call("POST", path, map[string]any{"action": "payout_status", "external_payout_id": po.ExternalID, "status": "lost"}, 400)
	moved := testkit.JSON[struct {
		Payout commerce.Payout `json:"payout"`
	}](t, w.call("POST", path, map[string]any{"action": "payout_status", "external_payout_id": po.ExternalID, "status": "paid"}, 200)).Payout
	if moved.Status != commerce.PayoutPaidOut || moved.PaidAt == nil {
		t.Fatalf("payout status %+v", moved)
	}
	w.sync(shop, "payouts")
	ps = w.payouts(shop)
	if len(ps) != 1 || ps[0].PostingStatus != "posted" || ps[0].PostingVersion != 1 || ps[0].JournalEntryID == nil {
		t.Fatalf("paid payout %+v", ps)
	}
	// a payout without status is paid at once (unchanged default)
	w.call("POST", path, map[string]any{"action": "payout"}, 409) // nothing left to pay out
	w.call("POST", path, map[string]any{"action": "teleport"}, 400)

	// only the connection's owner drives it
	other := w.env.Do(t, "POST", path, "", map[string]any{"action": "inventory", "external_variant_ids": []string{l.ExternalVariantID}})
	testkit.Status(t, other, 401)
}
