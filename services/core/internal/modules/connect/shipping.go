package connect

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Ready to ship on the channel's logistics (Daraz delivery, run 2): the owner marks a channel-fulfilled order packed
// in owletly; connect asks the channel to pack it and set it ready to ship (Daraz: /order/fulfill/pack with TFS, then
// /order/package/rts) and stores the carrier, tracking number and label (package) reference the channel allocated.
// The tracking is attached to the owletly order; the channel's own statuses then move it (shipped → dispatched,
// delivered). No courier is booked (shield never books one for channel-fulfilled orders).

// ReadyToShip packs a channel-fulfilled order on its channel. queued = a transient failure left it to the job.
func (s *service) ReadyToShip(ctx context.Context, tid, orderID uuid.UUID, actor string) (OrderLink, bool, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return OrderLink{}, false, err
	}
	link, err := s.orderLinkOf(ctx, tid, orderID)
	if err != nil {
		return OrderLink{}, false, err
	}
	if !link.FulfilledByChannel {
		return link, false, apperr.Unprocessable("not_channel_fulfilled", "the merchant ships this order: book a courier (its tracking is pushed to the channel)")
	}
	if link.RTSAt != nil {
		return link, false, nil // already ready to ship (idempotent)
	}
	err = s.readyToShip(ctx, tid, link, actor)
	if err != nil && commerce.IsRetryable(err) {
		// queued for the channel: the order link says so (rts_requested_at / rts_pending, rts_error) until the job gets
		// it ready to ship or gives up (2026-12-05 review: the queued state lived only in the browser)
		if qerr := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			if err := setRTSQueued(ctx, tx, link.ID, "waiting for "+orDefault(platformOfLink(ctx, tx, link), "the channel")+": "+rtsErrText(err), s.now()); err != nil {
				return err
			}
			return s.enqueue(ctx, tx, tid, JobReadyToShip, map[string]any{"order_id": orderID, "actor": actor}, "connect:rts:"+orderID.String(), s.now().Add(time.Minute))
		}); qerr != nil {
			return link, false, qerr
		}
		link, lerr := s.orderLinkOf(ctx, tid, orderID)
		return link, true, lerr
	}
	if err != nil {
		return link, false, err
	}
	link, err = s.orderLinkOf(ctx, tid, orderID)
	return link, false, err
}

// rtsErrText is a ready-to-ship failure in words (no internal detail).
func rtsErrText(err error) string {
	e := apperr.From(err)
	if e.Kind == apperr.KindInternal {
		return e.Code + ": internal error"
	}
	return cleanText(e.Code+": "+e.Message, 400)
}

func platformOfLink(ctx context.Context, tx pgx.Tx, l OrderLink) string {
	c, err := getConn(ctx, tx, l.ConnectionID, false)
	if err != nil {
		return ""
	}
	if p, ok := commerce.ProfileOf(c.Platform); ok {
		return p.Name
	}
	return c.Platform
}

func (s *service) orderLinkOf(ctx context.Context, tid, orderID uuid.UUID) (OrderLink, error) {
	var link OrderLink
	var ok bool
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		link, ok, err = orderLinkByOrder(ctx, tx, orderID)
		return err
	}); err != nil {
		return link, err
	}
	if !ok {
		return link, apperr.NotFound("channel order", orderID)
	}
	return link, nil
}

// readyToShip calls the channel and records what it allocated.
func (s *service) readyToShip(ctx context.Context, tid uuid.UUID, link OrderLink, actor string) error {
	c, err := s.connFor(ctx, tid, link.ConnectionID)
	if err != nil {
		if errors.Is(err, errSkip) {
			return apperr.NotFound("connection", link.ConnectionID)
		}
		return err
	}
	if err := s.gate(ctx, tid, c, commerce.CapFulfillmentWrite, c.Settings.Sync.Fulfillment); err != nil {
		if errors.Is(err, errSkip) {
			return apperr.Unprocessable("fulfillment_unavailable", "this connection cannot send shipments now (paused, switched off or fulfillment sync off)")
		}
		return err
	}
	r := s.startRun(tid, c, RunFulfillment, TriggerManual)
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return s.finish(ctx, r, err, nil)
	}
	f, err := p.CreateFulfillment(ctx, commerce.FulfillmentInput{ExternalOrderID: link.ExternalOrderID, Ref: "owletly-rts:" + link.ID.String()})
	if err != nil {
		return s.finish(ctx, r, err, map[string]any{"ready_to_ship": false})
	}
	r.ItemsOK = 1
	now := s.now()
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if err := setOrderLinkRTS(ctx, tx, link.ID, f, now); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "connect.order.ready_to_ship", "connect.order_link", link.ID.String(), nil,
			map[string]any{"carrier": f.Carrier, "tracking": f.TrackingNumber, "label_ref": orDefault(f.LabelRef, f.ExternalID), "by": actor}); err != nil {
			return err
		}
		return s.publish(ctx, tx, tid, contracts.EventConnectShipmentReady, link.OrderID.String(), contracts.ReadyToShipEvent{ConnectionID: c.ID,
			Platform: c.Platform, OrderID: *link.OrderID, ExternalOrderID: link.ExternalOrderID, Carrier: cleanText(f.Carrier, 80),
			TrackingNumber: cleanText(f.TrackingNumber, 120), LabelRef: cleanText(orDefault(f.LabelRef, f.ExternalID), 120)})
	}); err != nil {
		return err
	}
	if f.TrackingNumber != "" && link.OrderID != nil {
		if orders, err := ports.Get[contracts.Orders](s.d.Ports); err == nil {
			_ = orders.AttachTracking(ctx, tid, *link.OrderID, cleanText(orDefault(f.Carrier, c.Platform), 60), cleanText(f.TrackingNumber, 120))
		}
	}
	return s.finish(ctx, r, nil, map[string]any{"ready_to_ship": true, "carrier": f.Carrier})
}

func (s *service) runReadyToShip(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(errors.New("connect: job without tenant"))
	}
	var in struct {
		OrderID uuid.UUID `json:"order_id"`
		Actor   string    `json:"actor"`
	}
	if err := j.Decode(&in); err != nil || in.OrderID == uuid.Nil {
		return jobs.Permanent(errors.New("connect: bad job payload"))
	}
	tid := *j.TenantID
	link, err := s.orderLinkOf(ctx, tid, in.OrderID)
	if err != nil || link.RTSAt != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	err = s.readyToShip(ctx, tid, link, in.Actor)
	if err == nil || errors.Is(err, errSkip) {
		return nil
	}
	now := s.now()
	retry := commerce.IsRetryable(err) && !j.IsLastAttempt()
	nctx := context.WithoutCancel(ctx)
	_ = s.d.DB.InTenantTx(nctx, tid, func(tx pgx.Tx) error {
		if retry {
			return setRTSQueued(nctx, tx, link.ID, "waiting for the channel: "+rtsErrText(err), now)
		}
		msg := "not ready to ship: " + rtsErrText(err)
		if commerce.IsRetryable(err) {
			msg = "gave up after retries: " + rtsErrText(err)
		}
		return setRTSFailed(nctx, tx, link.ID, msg, now)
	})
	if !retry {
		return jobs.Permanent(err)
	}
	return err
}

func (m *Module) readyToShip(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	oid, err := httpx.URLParamUUID(r, "order_id")
	if err != nil {
		return err
	}
	link, queued, err := m.svc.ReadyToShip(r.Context(), tid, oid, audit.ActorFrom(r.Context()).String())
	if err != nil {
		return err
	}
	if queued {
		return httpx.JSON(w, http.StatusAccepted, map[string]any{"queued": true, "order": link})
	}
	return httpx.OK(w, link)
}
