package connect

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// --- inventory ----------------------------------------------------------------------------------------------------

// schedulePush enqueues a debounced inventory push for a connection: one job per debounce bucket, so a change that
// arrives while a push runs lands in the next bucket's job (never lost).
func (s *service) schedulePush(ctx context.Context, tx pgx.Tx, tid, connID uuid.UUID, debounce time.Duration) error {
	now := s.now()
	runAt := now
	bucket := now.Unix()
	if debounce > 0 {
		b := now.UnixNano() / int64(debounce)
		bucket = b
		runAt = time.Unix(0, (b+1)*int64(debounce)).UTC()
	}
	return s.enqueue(ctx, tx, tid, JobPushInventory, connJob{ConnectionID: connID, Trigger: TriggerEvent, Bucket: bucket},
		fmt.Sprintf("connect:push:%s:%d", connID, bucket), runAt)
}

// ProductsChanged marks every linked listing of the products dirty and schedules the pushes.
func (s *service) ProductsChanged(ctx context.Context, tid uuid.UUID, productIDs []uuid.UUID) error {
	if len(productIDs) == 0 {
		return nil
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	pids := uniqueIDs(productIDs)
	debounce := cfg.debounce()
	if debounce > 0 && s.lastUnitsReached(ctx, tid, pids) {
		debounce = 0 // P2g: sold out (or down to the safety buffer) — every channel at once, in this one transaction
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		conns, err := markDirtyProducts(ctx, tx, pids, s.now())
		if err != nil {
			return err
		}
		for _, cid := range conns {
			if err := s.schedulePush(ctx, tx, tid, cid, debounce); err != nil {
				return err
			}
		}
		return nil
	})
}

// PushInventory pushes dirty links (all linked listings when all is set) of a connection.
func (s *service) PushInventory(ctx context.Context, tid, connID uuid.UUID, trigger string, all bool) error {
	c, err := s.connFor(ctx, tid, connID)
	if err != nil {
		return err
	}
	if err := s.gate(ctx, tid, c, commerce.CapInventoryWrite, c.Settings.Sync.Inventory); err != nil {
		return err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	if all {
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			_, err := markDirtyConnection(ctx, tx, c.ID, s.now())
			return err
		}); err != nil {
			return err
		}
	}
	links, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) ([]Link, error) {
		return dirtyLinks(ctx, tx, c.ID, cfg.MaxPushPerMinute)
	})
	if err != nil {
		return err
	}
	if len(links) == 0 {
		return nil
	}
	inv, err := ports.Get[contracts.Inventory](s.d.Ports)
	if err != nil {
		return err
	}
	r := s.startRun(tid, c, RunInventory, trigger)
	pids := make([]uuid.UUID, 0, len(links))
	for _, l := range links {
		pids = append(pids, *l.ProductID)
	}
	type target struct {
		link Link
		loc  string
		qty  int64
	}
	var targets []target
	// P2g (NEW-10): a slower channel never gets a product's last units — its safety buffer is withheld from it
	safety := map[uuid.UUID]int64{}
	if c.withholdsSafetyBuffer() {
		if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			var err error
			safety, err = safetyBuffers(ctx, tx, pids)
			return err
		}); err != nil {
			return s.finish(ctx, r, err, nil)
		}
	}
	buffer := func(l Link) qty.Qty { return s.bufferOf(l, c).Add(qty.Int(safety[*l.ProductID])) }
	if len(c.Settings.LocationMap) == 0 {
		avail, err := inv.AvailableMany(ctx, tid, pids, c.Settings.WarehouseID)
		if err != nil {
			return s.finish(ctx, r, err, nil)
		}
		for _, l := range links { // the default location (DefaultLocationID, else the channel's primary one)
			targets = append(targets, target{link: l, loc: c.Settings.DefaultLocationID, qty: pushQty(avail[*l.ProductID], buffer(l), l.MaxQty, l.Paused)})
		}
	} else {
		locs := make([]string, 0, len(c.Settings.LocationMap))
		for k := range c.Settings.LocationMap {
			locs = append(locs, k)
		}
		sort.Strings(locs)
		shown := map[uuid.UUID]map[uuid.UUID]qty.Qty{} // warehouse → product → available, for the default location
		for _, loc := range locs {
			wh := c.Settings.LocationMap[loc]
			avail, err := inv.AvailableMany(ctx, tid, pids, &wh)
			if err != nil {
				return s.finish(ctx, r, err, nil)
			}
			shown[wh] = avail
			for _, l := range links {
				targets = append(targets, target{link: l, loc: loc, qty: pushQty(avail[*l.ProductID], buffer(l), l.MaxQty, l.Paused)})
			}
		}
		// NEW-37 (D-1118, CF-19): one explicit default location also gets stock — the warehouses no mapped location
		// shows (the default warehouse when set), never a quantity another location already shows
		if def := c.Settings.DefaultLocationID; def != "" {
			if _, mapped := c.Settings.LocationMap[def]; !mapped {
				avail, err := inv.AvailableMany(ctx, tid, pids, c.Settings.WarehouseID)
				if err != nil {
					return s.finish(ctx, r, err, nil)
				}
				for _, l := range links {
					a := avail[*l.ProductID]
					if c.Settings.WarehouseID == nil { // every warehouse: minus what the mapped locations show
						for _, m := range shown {
							a = a.Sub(m[*l.ProductID])
						}
					}
					targets = append(targets, target{link: l, loc: def, qty: pushQty(a, buffer(l), l.MaxQty, l.Paused)})
				}
			}
		}
	}
	if !all && len(c.Settings.LocationMap) == 0 {
		// event-driven push: a quantity the channel already shows (e.g. a reservation committed at dispatch moves
		// on-hand and reserved together) is not sent again. The reconcile (all) always re-sends.
		kept := targets[:0]
		for _, t := range targets {
			l := t.link
			if l.LastPushedQty != nil && l.LastPushError == "" && *l.LastPushedQty == qty.Int(t.qty) {
				if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
					return linkPushed(ctx, tx, l.ID, qty.Int(t.qty), l.UpdatedAt, s.now())
				}); err != nil {
					return err
				}
				continue
			}
			kept = append(kept, t)
		}
		targets = kept
		if len(targets) == 0 {
			s.pushAgainIfDirty(ctx, tid, c, links, cfg)
			return nil
		}
	}
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return s.finish(ctx, r, err, nil)
	}
	ups := make([]commerce.InventoryUpdate, len(targets))
	for i, t := range targets {
		ups[i] = commerce.InventoryUpdate{ExternalVariantID: t.link.ExternalVariantID, InventoryItemID: t.link.InventoryItemID, LocationID: t.loc, Available: t.qty}
	}
	res, err := p.SetInventory(ctx, ups)
	if err != nil {
		if commerce.IsRetryable(err) { // the links stay dirty: the retried job pushes them
			return s.finish(ctx, r, err, nil)
		}
		res = make([]commerce.InventoryResult, len(ups))
		for i := range ups {
			res[i] = commerce.InventoryResult{ExternalVariantID: ups[i].ExternalVariantID, Error: apperr.From(err).Message, Permanent: true}
		}
	}
	byVariant := map[string]commerce.InventoryResult{}
	for _, x := range res {
		if prev, seen := byVariant[x.ExternalVariantID]; !seen || prev.Error == "" {
			byVariant[x.ExternalVariantID] = x
		}
	}
	now := s.now()
	var failed []Link
	pushed := map[uuid.UUID]int64{}
	for _, t := range targets {
		pushed[t.link.ID] += t.qty
	}
	done := map[uuid.UUID]bool{}
	for _, t := range targets {
		if done[t.link.ID] {
			continue
		}
		done[t.link.ID] = true
		x, ok := byVariant[t.link.ExternalVariantID]
		if !ok {
			x = commerce.InventoryResult{Error: "no result from the channel"}
		}
		if x.ChannelHeld && x.Error == "" { // the channel holds this stock (FBA): mark the link, never push to it again
			r.ItemsOK++
			held := true
			if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
				return setLinkMeta(ctx, tx, t.link.ID, linkMeta{ChannelHeld: &held}, now)
			}); err != nil {
				return s.finish(ctx, r, err, nil)
			}
			continue
		}
		if x.Error == "" {
			r.ItemsOK++
			q := qty.Int(pushed[t.link.ID])
			if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return linkPushed(ctx, tx, t.link.ID, q, t.link.UpdatedAt, now) }); err != nil {
				return s.finish(ctx, r, err, nil)
			}
			continue
		}
		code := "push_failed"
		if x.Permanent {
			code = "push_refused"
		}
		r.itemFailed(t.link.ExternalVariantID, apperr.Unprocessable(code, x.Error))
		n, err := db.TenantWrite(ctx, s.d.DB, tid, func(tx pgx.Tx) (int, error) {
			return linkPushFailed(ctx, tx, t.link.ID, x.Error, x.Permanent, now)
		})
		if err != nil {
			return s.finish(ctx, r, err, nil)
		}
		if (x.Permanent || n >= cfg.PushFailuresBeforeGuard) && !t.link.Paused {
			l := t.link
			l.LastPushError = x.Error
			if x.Permanent {
				l.PausedReason = "push_failed"
			} else {
				l.PausedReason = "push"
			}
			failed = append(failed, l)
		}
	}
	// a push the channel refuses (for good, or again and again) pauses THAT listing and alerts the owner; only an
	// oversell at import pauses the product on every channel
	for _, l := range failed {
		if err := s.pauseFailedLink(ctx, tid, c, l, fmt.Sprintf("stock could not be pushed to %s listing %s: %s", c.Platform, l.ExternalVariantID, l.LastPushError)); err != nil {
			s.d.Log.Error("connect: pausing a failed listing failed", "connection", c.ID, "err", err)
		}
	}
	ferr := s.finish(ctx, r, nil, map[string]any{"pushed": r.ItemsOK, "failed": r.ItemsFailed})
	// more dirty links than one batch: continue in a minute (max_push_per_minute)
	if len(links) >= cfg.MaxPushPerMinute {
		_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			return s.enqueue(ctx, tx, tid, JobPushInventory, connJob{ConnectionID: c.ID, Trigger: TriggerSchedule},
				fmt.Sprintf("connect:push:%s:next:%d", c.ID, now.Unix()/60), now.Add(time.Minute))
		})
	} else {
		s.pushAgainIfDirty(ctx, tid, c, links, cfg)
	}
	return ferr
}

// pushAgainIfDirty queues another push when a link of this batch was marked dirty again while the batch ran (a
// reservation, a release or the oversell guard landed after its quantity was read): linkPushed kept it dirty, and
// the push its change scheduled may have been folded into this very job (same debounce bucket, deduped while
// running). Without it the channel kept a stale, higher quantity until the reconcile (BUG found by E2E TestConnect).
func (s *service) pushAgainIfDirty(ctx context.Context, tid uuid.UUID, c Connection, links []Link, cfg Settings) {
	if len(links) == 0 {
		return
	}
	ids := make([]uuid.UUID, len(links))
	for i, l := range links {
		ids[i] = l.ID
	}
	_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var again bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM connect.listing_links WHERE id = ANY($1) AND push_dirty
			AND status = 'linked' AND NOT channel_held)`, ids).Scan(&again); err != nil || !again {
			return err
		}
		now := s.now()
		return s.enqueue(ctx, tx, tid, JobPushInventory, connJob{ConnectionID: c.ID, Trigger: TriggerEvent},
			fmt.Sprintf("connect:push:%s:again:%d", c.ID, now.UnixNano()), now.Add(cfg.debounce()))
	})
}

func (s *service) bufferOf(l Link, c Connection) qty.Qty {
	if l.BufferQty != nil {
		return *l.BufferQty
	}
	return qty.Int(c.Settings.DefaultBuffer)
}

// pauseFailedLink pauses one listing the channel keeps refusing (push 0 is not sent: the channel refuses the
// listing) and opens an alert for the owner (source push_failed for a permanent refusal, push for repeated
// failures). The product's other listings keep selling.
func (s *service) pauseFailedLink(ctx context.Context, tid uuid.UUID, c Connection, l Link, detail string) error {
	now := s.now()
	source := l.PausedReason
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		cur, err := getLink(ctx, tx, l.ID)
		if err != nil {
			return err
		}
		if cur.Paused {
			return nil
		}
		cur.Paused, cur.PausedReason, cur.PausedAt, cur.PushDirty = true, source, &now, false
		if err := updateLink(ctx, tx, &cur, now); err != nil {
			return err
		}
		ev := contracts.ListingEvent{LinkID: cur.ID, ConnectionID: c.ID, Platform: c.Platform, ProductID: cur.ProductID,
			ExternalListingID: cur.ExternalListingID, ExternalVariantID: cur.ExternalVariantID, Reason: source}
		if err := s.publish(ctx, tx, tid, contracts.EventConnectListingPause, cur.ID.String(), ev); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tid, contracts.EventConnectPushFailed, cur.ID.String(), ev); err != nil {
			return err
		}
		lid := cur.ID
		pid := uuid.Nil
		if cur.ProductID != nil {
			pid = *cur.ProductID
		}
		return insertAlert(ctx, tx, tid, Alert{ID: ids.New(), ProductID: pid, ConnectionID: &c.ID, LinkID: &lid, Source: source,
			Detail: cleanText(detail, 500), LinksPaused: 1, CreatedAt: now})
	})
}

// oversellGuard pauses the product's listings on every channel (auto_pause_on_oversell) and alerts the owner.
func (s *service) oversellGuard(ctx context.Context, tid, productID uuid.UUID, connID, orderID *uuid.UUID, source, detail string) error {
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	now := s.now()
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		links, err := linksForProducts(ctx, tx, []uuid.UUID{productID})
		if err != nil {
			return err
		}
		conns := map[uuid.UUID]Connection{}
		paused := 0
		for i := range links {
			l := &links[i]
			c, ok := conns[l.ConnectionID]
			if !ok {
				if c, err = getConn(ctx, tx, l.ConnectionID, false); err != nil {
					return err
				}
				conns[c.ID] = c
			}
			auto := cfg.AutoPauseOnOversell
			if c.Settings.AutoPauseOnOversell != nil {
				auto = *c.Settings.AutoPauseOnOversell
			}
			if !auto || l.Paused || c.Status == StatusDisconnected {
				continue
			}
			l.Paused, l.PausedReason, l.PausedAt, l.PushDirty = true, "oversell", &now, true
			if err := updateLink(ctx, tx, l, now); err != nil {
				return err
			}
			paused++
			pid := productID
			if err := s.publish(ctx, tx, tid, contracts.EventConnectListingPause, l.ID.String(), contracts.ListingEvent{LinkID: l.ID,
				ConnectionID: l.ConnectionID, Platform: c.Platform, ProductID: &pid, ExternalListingID: l.ExternalListingID,
				ExternalVariantID: l.ExternalVariantID, Reason: "oversell"}); err != nil {
				return err
			}
		}
		for cid, c := range conns {
			if c.Status == StatusActive {
				if err := s.schedulePush(ctx, tx, tid, cid, 0); err != nil { // paused → 0 now, no debounce
					return err
				}
			}
		}
		a := Alert{ID: ids.New(), ProductID: productID, ConnectionID: connID, OrderID: orderID, Source: source, Detail: detail,
			LinksPaused: paused, CreatedAt: now}
		if err := insertAlert(ctx, tx, tid, a); err != nil {
			return err
		}
		return s.publish(ctx, tx, tid, contracts.EventConnectOversell, a.ID.String(), contracts.OversellEvent{AlertID: a.ID,
			ProductID: productID, ConnectionID: connID, OrderID: orderID, Source: source, LinksPaused: paused, Detail: cleanText(detail, 300)})
	})
}
