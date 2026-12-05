package shield_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Auto-dispatch never books a courier for a marketplace order the channel ships itself (Daraz logistics, Amazon
// FBA), and a manual booking is refused; a marketplace order the merchant ships is booked as usual.
func TestChannelFulfilledOrdersAreNeverBooked(t *testing.T) {
	h := newHarness(t)
	h.courierSim(t, "steadfast")
	h.setFlag(t, h.env.Tenant, shield.FlagAutoDispatch, true)

	byChannel := h.newOrder(t, "+8801711000031", 150000, 6000)
	byChannel.Channel = contracts.ChannelMarketplace
	byChannel.Source.Marketplace = &contracts.MarketplaceRef{ConnectionID: uuid.New(), Platform: "daraz", ExternalOrderID: "D-1",
		PlatformCollected: true, FulfilledByChannel: true}
	byChannel.Status = contracts.StatusReadyForDispatch
	h.orders.put(byChannel)
	h.orderEvent(t, byChannel, contracts.StatusReadyForDispatch, nil)
	h.settle(t)
	if st := h.orders.status(byChannel.ID); st != contracts.StatusReadyForDispatch || len(h.outbox(t, h.env.Tenant, shield.EvParcelBooked)) != 0 {
		t.Fatalf("a channel-fulfilled order was booked: %s", st)
	}
	rec := h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": byChannel.ID, "courier": "steadfast"})
	if rec.Code != 409 || testkit.ProblemCode(rec) != "channel_fulfilled" {
		t.Fatalf("manual booking of a channel-fulfilled order: %d %s", rec.Code, rec.Body.String())
	}

	merchant := h.newOrder(t, "+8801711000032", 150000, 6000)
	merchant.Channel = contracts.ChannelMarketplace
	merchant.Source.Marketplace = &contracts.MarketplaceRef{ConnectionID: uuid.New(), Platform: "shopify", ExternalOrderID: "S-1",
		PlatformCollected: true}
	merchant.Status = contracts.StatusReadyForDispatch
	h.orders.put(merchant)
	h.orderEvent(t, merchant, contracts.StatusReadyForDispatch, nil)
	h.settle(t)
	if st := h.orders.status(merchant.ID); st != contracts.StatusDispatched {
		t.Fatalf("a merchant-shipped marketplace order must be auto-dispatched: %s", st)
	}
}
