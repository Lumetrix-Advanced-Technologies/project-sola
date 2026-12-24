package shield_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/shield"
)

// A counter sale of owlERP POS (channel pos with a pos sale, public beta track B3) passes ready_for_dispatch on its
// way to delivered: auto-dispatch never books a courier for it and it is never risk-assessed, while a pos-channel
// order taken without a pos sale is booked as before.
func TestCounterSalesAreNeverBooked(t *testing.T) {
	h := newHarness(t)
	h.courierSim(t, "steadfast")
	h.setFlag(t, h.env.Tenant, shield.FlagAutoDispatch, true)

	counter := h.newOrder(t, "+8801711000041", 150000, 0)
	counter.Channel = contracts.ChannelPOS
	sale := uuid.New()
	counter.Source.POSSaleID = &sale
	counter.Status = contracts.StatusReadyForDispatch
	h.orders.put(counter)
	h.orderEvent(t, counter, contracts.StatusReadyForDispatch, nil)
	h.settle(t)
	if st := h.orders.status(counter.ID); st != contracts.StatusReadyForDispatch || len(h.outbox(t, h.env.Tenant, shield.EvParcelBooked)) != 0 {
		t.Fatalf("a counter sale was booked with a courier: %s", st)
	}

	// nor is it assessed: sales approves a counter sale at confirmation, and a counter sale seen pending verification
	// (an older build, a redelivered event) is paid at the till — no risk score, no verification call or SMS
	held := h.newOrder(t, "+8801711000043", 150000, 0)
	held.Channel = contracts.ChannelPOS
	heldSale := uuid.New()
	held.Source.POSSaleID = &heldSale
	h.orders.put(held)
	h.orderEvent(t, held, contracts.StatusPendingVerification, nil)
	h.settle(t)
	if rec := h.env.Do(t, "GET", "/v1/shield/orders/"+held.ID.String(), h.env.Token(t), nil); rec.Code != 404 ||
		len(h.outbox(t, h.env.Tenant, shield.EvAssessmentCompleted)) != 0 || h.orders.status(held.ID) != contracts.StatusPendingVerification {
		t.Fatalf("a counter sale was assessed: %d %s", rec.Code, rec.Body)
	}

	phoned := h.newOrder(t, "+8801711000042", 150000, 6000)
	phoned.Channel = contracts.ChannelPOS
	phoned.Status = contracts.StatusReadyForDispatch
	h.orders.put(phoned)
	h.orderEvent(t, phoned, contracts.StatusReadyForDispatch, nil)
	h.settle(t)
	if st := h.orders.status(phoned.ID); st != contracts.StatusDispatched {
		t.Fatalf("a pos-channel order without a pos sale ships as before: %s", st)
	}
}
