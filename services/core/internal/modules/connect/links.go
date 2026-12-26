package connect

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// priceIn is a new product's price in cur. With no currency it stays without one, so the catalog prices the product
// in the workspace's own currency; money.New would have made it BDT whatever the workspace (BUG-0490).
func priceIn(minor int64, cur string) money.Amount {
	return money.Amount{Minor: minor, Currency: strings.ToUpper(strings.TrimSpace(cur))}
}

// checkLinkable verifies an owletly product can be linked (exists, is a sellable leaf, not a template).
func (s *service) checkLinkable(ctx context.Context, tid, productID uuid.UUID) error {
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return err
	}
	p, err := cat.GetProduct(ctx, tid, productID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return apperr.Invalid("unknown product", apperr.Field("product_id", "not_found", "product not found"))
		}
		return err
	}
	if p.VariantCount > 0 {
		return contracts.ErrVariantRequired.WithMessage("%s has variants: link each channel variant to an Owletly variant", p.SKU)
	}
	return nil
}

// UpdateLink edits a link: buffer, cap, pause, manual (re)link or unlink.
func (s *service) UpdateLink(ctx context.Context, tid, id uuid.UUID, p LinkPatch) (Link, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return Link{}, err
	}
	if p.ProductID != nil {
		if err := s.checkLinkable(ctx, tid, *p.ProductID); err != nil {
			return Link{}, err
		}
	}
	var fes []apperr.FieldError
	if p.BufferQty != nil && (p.BufferQty.Raw() < 0 || *p.BufferQty > qty.Int(100000)) {
		fes = append(fes, apperr.Field("buffer_qty", "out_of_range", "0 to 100000"))
	}
	if p.MaxQty != nil && (p.MaxQty.Raw() < 0 || *p.MaxQty > qty.Int(1000000)) {
		fes = append(fes, apperr.Field("max_qty", "out_of_range", "0 to 1000000"))
	}
	if len(fes) > 0 {
		return Link{}, apperr.Invalid("invalid link", fes...)
	}
	var out Link
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		l, err := getLink(ctx, tx, id)
		if err != nil {
			return err
		}
		c, err := getConn(ctx, tx, l.ConnectionID, false)
		if err != nil {
			return err
		}
		before := l
		now := s.now()
		switch {
		case p.Unlink:
			l.ProductID, l.Status, l.MatchMethod, l.PushDirty = nil, LinkIgnored, "", false
		case p.ProductID != nil:
			pid := *p.ProductID
			l.ProductID, l.Status, l.MatchMethod, l.PushDirty = &pid, LinkLinked, MatchManual, true
		}
		if p.ClearBuffer {
			l.BufferQty = nil
		} else if p.BufferQty != nil {
			b := *p.BufferQty
			l.BufferQty = &b
		}
		if p.ClearMax {
			l.MaxQty = nil
		} else if p.MaxQty != nil {
			mx := *p.MaxQty
			l.MaxQty = &mx
		}
		resumed := false
		if p.Paused != nil && *p.Paused != l.Paused {
			l.Paused = *p.Paused
			if l.Paused {
				l.PausedReason, l.PausedAt = "owner", &now
			} else {
				l.PausedReason, l.PausedAt, resumed = "", nil, true
				l.PushFailures, l.LastPushError = 0, ""
			}
		}
		heldChanged := p.ChannelHeld != nil && *p.ChannelHeld != l.ChannelHeld
		if p.ChannelHeld != nil {
			l.ChannelHeld = *p.ChannelHeld
		}
		if l.Status == LinkLinked && (p.BufferQty != nil || p.MaxQty != nil || p.ClearBuffer || p.ClearMax || p.Paused != nil || p.ProductID != nil || heldChanged) {
			l.PushDirty = true // updateLink clears it again while the channel holds the stock
		}
		if err := updateLink(ctx, tx, &l, now); err != nil {
			return err
		}
		if l.PushDirty && c.Status == StatusActive {
			if err := s.schedulePush(ctx, tx, tid, c.ID, 0); err != nil {
				return err
			}
		}
		ev := contracts.ListingEvent{LinkID: l.ID, ConnectionID: c.ID, Platform: c.Platform, ProductID: l.ProductID,
			ExternalListingID: l.ExternalListingID, ExternalVariantID: l.ExternalVariantID}
		switch {
		case p.Paused != nil && l.Paused && !before.Paused:
			ev.Reason = "owner"
			if err := s.publish(ctx, tx, tid, contracts.EventConnectListingPause, l.ID.String(), ev); err != nil {
				return err
			}
		case resumed:
			ev.Reason = "owner"
			if err := s.publish(ctx, tx, tid, contracts.EventConnectListingResum, l.ID.String(), ev); err != nil {
				return err
			}
		}
		if p.ProductID != nil {
			ev.Reason = MatchManual
			if err := s.publish(ctx, tx, tid, contracts.EventConnectListingLink, l.ID.String(), ev); err != nil {
				return err
			}
		}
		out = l
		return s.audit(ctx, tx, "connect.listing.updated", "connect.listing_link", l.ID.String(), before, l)
	})
	if err == nil && p.ProductID != nil {
		s.retryImportsSoon(ctx, tid, out.ConnectionID)
	}
	return out, err
}

// ConfirmLink accepts a proposed match (or links to productID).
func (s *service) ConfirmLink(ctx context.Context, tid, id uuid.UUID, productID *uuid.UUID) (Link, error) {
	if productID == nil {
		l, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (Link, error) {
			return getLink(ctx, tx, id)
		})
		if err != nil {
			return Link{}, err
		}
		if l.ProductID == nil {
			return Link{}, apperr.Invalid("product required", apperr.Field("product_id", "required", "no proposed product: choose one"))
		}
		productID = l.ProductID
	}
	return s.UpdateLink(ctx, tid, id, LinkPatch{ProductID: productID})
}

// retryImportsSoon re-tries the connection's failed imports after a link changed (they may now resolve).
func (s *service) retryImportsSoon(ctx context.Context, tid, connID uuid.UUID) {
	_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		return s.enqueue(ctx, tx, tid, JobRetryImports, connJob{ConnectionID: connID, Trigger: TriggerManual}, "connect:retry:"+connID.String(), s.now().Add(5*time.Second))
	})
}

// Resync queues streams of a connection now (owner "Sync now", ops action). full resets their cursors first. A stream
// whose job is running or waiting for a retry is never skipped: it runs once more with this request (enqueueRequested).
func (s *service) Resync(ctx context.Context, tid, connID uuid.UUID, streams []string, full, retryFailed bool, trigger string) ([]string, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return nil, err
	}
	c, err := s.getConnection(ctx, tid, connID)
	if err != nil {
		return nil, err
	}
	if c.Status == StatusDisconnected {
		return nil, apperr.Conflict("connection_disconnected", "the connection was disconnected")
	}
	if len(streams) == 0 {
		streams = []string{"orders", "inventory", "catalog", "payouts", "fulfillment", "sourcing"}
	}
	has := func(cap commerce.Capability) bool {
		for _, x := range c.Capabilities {
			if commerce.Capability(x) == cap {
				return true
			}
		}
		return false
	}
	var queued []string
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if full {
			cs := []string{}
			for _, st := range streams {
				if st == "orders" || st == "payouts" || st == "catalog" {
					cs = append(cs, st)
				}
			}
			if err := resetCursors(ctx, tx, c.ID, cs); err != nil {
				return err
			}
		}
		for _, st := range streams {
			var kind string
			payload := connJob{ConnectionID: c.ID, Trigger: trigger, Full: full && st != "inventory"}
			switch st {
			case "orders":
				if !has(commerce.CapOrdersRead) {
					continue
				}
				kind = JobPullOrders
			case "inventory":
				if !has(commerce.CapInventoryWrite) {
					continue
				}
				kind, payload.All = JobPushInventory, true
			case "catalog":
				if !has(commerce.CapCatalogRead) {
					continue
				}
				kind = JobPullCatalog
			case "payouts":
				if !has(commerce.CapPayoutsRead) {
					continue
				}
				kind = JobPullPayouts
			case "fulfillment": // every shipment still owed to the channel is sent again now
				if !has(commerce.CapFulfillmentWrite) {
					continue
				}
				if _, err := rearmFulfillments(ctx, tx, c.ID, s.now()); err != nil {
					return err
				}
				if err := s.enqueueRequested(ctx, tx, tid, JobCatchUp, map[string]any{"connection_id": c.ID, "kind": "fulfillment"},
					"connect:catchup:fulfillment:"+c.ID.String()); err != nil {
					return err
				}
				queued = append(queued, st)
				continue
			case "sourcing": // confirmed supplier orders not placed yet are placed again now
				if !has(commerce.CapSourcing) {
					continue
				}
				if _, err := rearmSourcing(ctx, tx, c.ID, s.now()); err != nil {
					return err
				}
				if err := s.enqueueRequested(ctx, tx, tid, JobCatchUp, map[string]any{"connection_id": c.ID, "kind": "sourcing"},
					"connect:catchup:sourcing:"+c.ID.String()); err != nil {
					return err
				}
				queued = append(queued, st)
				continue
			default:
				return apperr.Invalid("invalid stream", apperr.Field("streams", "invalid", "orders, inventory, catalog, payouts, fulfillment or sourcing"))
			}
			if err := s.enqueueRequested(ctx, tx, tid, kind, payload, "connect:"+st+":"+c.ID.String()); err != nil {
				return err
			}
			queued = append(queued, st)
		}
		if retryFailed && has(commerce.CapOrdersRead) {
			if err := s.enqueueRequested(ctx, tx, tid, JobRetryImports, connJob{ConnectionID: c.ID, Trigger: trigger}, "connect:retry:"+c.ID.String()); err != nil {
				return err
			}
			queued = append(queued, "retry_failed")
		}
		return s.audit(ctx, tx, "connect.connection.resync", "connect.connection", c.ID.String(), nil, map[string]any{"streams": queued, "full": full})
	})
	if queued == nil {
		queued = []string{}
	}
	return queued, err
}
