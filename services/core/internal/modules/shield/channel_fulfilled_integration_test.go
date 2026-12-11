package shield_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/ports"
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

	// P2j (NEW-20): a marketplace order the merchant ships is booked automatically only when the merchant switched
	// automatic courier booking on for its connection — off by default (and without connect)
	off := h.newOrder(t, "+8801711000033", 150000, 6000)
	off.Channel = contracts.ChannelMarketplace
	off.Source.Marketplace = &contracts.MarketplaceRef{ConnectionID: uuid.New(), Platform: "shopify", ExternalOrderID: "S-0",
		PlatformCollected: true}
	off.Status = contracts.StatusReadyForDispatch
	h.orders.put(off)
	h.orderEvent(t, off, contracts.StatusReadyForDispatch, nil)
	h.settle(t)
	if st := h.orders.status(off.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("a marketplace order was booked without the connection's switch: %s", st)
	}
	pol := &fakePolicies{on: map[uuid.UUID]bool{}}
	ports.Replace[contracts.ConnectPolicies](h.env.Deps.Ports, pol)
	switchedOff := h.newOrder(t, "+8801711000034", 150000, 6000)
	switchedOff.Channel = contracts.ChannelMarketplace
	switchedOff.Source.Marketplace = &contracts.MarketplaceRef{ConnectionID: uuid.New(), Platform: "woocommerce", ExternalOrderID: "W-1"}
	switchedOff.Status = contracts.StatusReadyForDispatch
	h.orders.put(switchedOff)
	h.orderEvent(t, switchedOff, contracts.StatusReadyForDispatch, nil)
	h.settle(t)
	if st := h.orders.status(switchedOff.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("a marketplace order was booked with the connection's switch off: %s", st)
	}

	merchant := h.newOrder(t, "+8801711000032", 150000, 6000)
	merchant.Channel = contracts.ChannelMarketplace
	conn := uuid.New()
	pol.on[conn] = true
	merchant.Source.Marketplace = &contracts.MarketplaceRef{ConnectionID: conn, Platform: "shopify", ExternalOrderID: "S-1",
		PlatformCollected: true}
	merchant.Status = contracts.StatusReadyForDispatch
	h.orders.put(merchant)
	h.orderEvent(t, merchant, contracts.StatusReadyForDispatch, nil)
	h.settle(t)
	if st := h.orders.status(merchant.ID); st != contracts.StatusDispatched {
		t.Fatalf("a merchant-shipped marketplace order with the switch on must be auto-dispatched: %s", st)
	}
	// an order taken on Owletly's own surface is booked as before
	native := h.newOrder(t, "+8801711000035", 150000, 6000)
	native.Status = contracts.StatusReadyForDispatch
	h.orders.put(native)
	h.orderEvent(t, native, contracts.StatusReadyForDispatch, nil)
	h.settle(t)
	if st := h.orders.status(native.ID); st != contracts.StatusDispatched {
		t.Fatalf("an Owletly order must be auto-dispatched: %s", st)
	}
}

type fakePolicies struct{ on map[uuid.UUID]bool }

func (f *fakePolicies) AutoCourierBooking(_ context.Context, _ uuid.UUID, conn uuid.UUID) (bool, error) {
	return f.on[conn], nil
}
