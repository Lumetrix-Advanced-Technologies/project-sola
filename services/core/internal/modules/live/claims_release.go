package live

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// ---- release / expire / convert ---------------------------------------------------------------

// ReleaseClaim releases a locked claim on staff request (or when a session ends with release_on_end).
func (s *service) ReleaseClaim(ctx context.Context, tenantID, id uuid.UUID, reason string) (Claim, error) {
	inv, err := s.inventory()
	if err != nil {
		return Claim{}, err
	}
	by := actorString(ctx)
	reason = cleanText(reason, 200)
	if reason == "" {
		reason = "released_by_staff"
	}
	var out Claim
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		c, err := s.st.getClaim(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if c.Status != ClaimLocked {
			return apperr.Conflict("claim_not_locked", "only a locked claim can be released (status "+c.Status+")")
		}
		rerr := db.Savepoint(tctx, tx, func() error { return inv.Release(tctx, tenantID, c.ReservationRef) })
		if rerr != nil && !apperr.IsNotFound(rerr) {
			if apperr.HasCode(rerr, "reservation_not_active") {
				return apperr.Conflict("claim_converted", "the stock was already handed to an order")
			}
			return rerr
		}
		if links, ok := s.links(); ok {
			_ = db.Savepoint(tctx, tx, func() error {
				_, err := links.RevokeLinksFor(tctx, tenantID, contracts.LinkRef{ReservationRef: c.ReservationRef,
					Purpose: contracts.LinkLiveCheckout}, "live_lock_released")
				return err
			})
		}
		now := s.now()
		c.Status, c.ReleasedAt, c.ReleasedBy, c.ReleaseReason, c.CheckoutURL, c.UpdatedAt = ClaimReleased, &now, by, reason, "", now
		if err := s.st.updateClaim(ctx, tx, c); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvLockReleased, c.ID, lockEndedEvent{LockID: c.ID, ReservationRef: c.ReservationRef,
			By: by, SessionID: c.SessionID, Reason: reason}); err != nil {
			return err
		}
		out = c
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "live.claim.released", Resource: "live.claim", ResourceID: id.String(),
			Before: map[string]any{"status": ClaimLocked}, After: map[string]any{"status": ClaimReleased, "reason": reason}})
	})
	if err != nil {
		return Claim{}, err
	}
	inc(s.m.claims, ClaimReleased)
	s.bus.notify(tenantID, out.SessionID)
	return out, nil
}

// expireClaim ends a locked claim whose link expired (+grace). Before releasing it checks, through the Orders
// port, whether the viewer's order already adopted the reservation (the conversion event may still be in flight)
// and converts instead: stock is never released under an order.
func (s *service) expireClaim(ctx context.Context, tenantID, id uuid.UUID) (bool, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return false, err
	}
	inv, err := s.inventory()
	if err != nil {
		return false, err
	}
	var sessionID uuid.UUID
	expired := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		c, err := s.st.getClaim(ctx, tx, id, true)
		if err != nil {
			if apperr.IsNotFound(err) {
				return nil
			}
			return err
		}
		sessionID = c.SessionID
		if c.Status != ClaimLocked {
			return nil
		}
		now := s.now()
		due := c.ExpiresAt.Add(cfg.grace())
		if now.Before(due) {
			_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobExpireClaim, RunAt: due,
				UniqueKey: fmt.Sprintf("live.expire:%s:%d", c.ID, due.Unix()), Payload: jobs.MustJSON(map[string]any{"claim_id": c.ID})})
			return err
		}
		if o, ok := s.adoptingOrder(tctx, tenantID, c); ok {
			return s.convertTx(tctx, tx, tenantID, &c, o.ID, o.Number, o.Totals.Total, o.ConfirmedAt, "expiry_check")
		}
		// the lock's time is up: its reservation ends as expired, exactly as stock's own TTL job (due at the same
		// moment) would end it, whichever runs first (BUG-0561: Release recorded "released" when live won the race)
		rerr := db.Savepoint(tctx, tx, func() error {
			if x, ok := inv.(contracts.ReservationExpirer); ok {
				return x.ExpireReservation(tctx, tenantID, c.ReservationRef)
			}
			return inv.Release(tctx, tenantID, c.ReservationRef)
		})
		if rerr != nil && !apperr.IsNotFound(rerr) {
			if apperr.HasCode(rerr, "reservation_not_active") { // committed by a dispatched order we never heard of
				s.d.Log.Warn("live: expiring claim found its reservation committed", "tenant_id", tenantID, "claim_id", c.ID)
				c.Status, c.CheckoutURL, c.UpdatedAt = ClaimOrdered, "", now
				c.OrderedAt = &now
				return s.st.updateClaim(ctx, tx, c)
			}
			return rerr
		}
		c.Status, c.ExpiredAt, c.CheckoutURL, c.UpdatedAt = ClaimExpired, &now, "", now
		if err := s.st.updateClaim(ctx, tx, c); err != nil {
			return err
		}
		expired = true
		return s.publish(ctx, tx, tenantID, EvLockExpired, c.ID, lockEndedEvent{LockID: c.ID, ReservationRef: c.ReservationRef,
			SessionID: c.SessionID, Reason: "ttl_elapsed"})
	})
	if err != nil {
		return false, err
	}
	if expired {
		inc(s.m.claims, ClaimExpired)
	}
	if sessionID != uuid.Nil {
		s.bus.notify(tenantID, sessionID)
	}
	return expired, nil
}

// adoptingOrder looks for a live (not cancelled) order of the claim's contact that adopted its reservation.
func (s *service) adoptingOrder(ctx context.Context, tenantID uuid.UUID, c Claim) (contracts.OrderSnapshot, bool) {
	orders, ok := s.orders()
	if !ok || c.ContactID == nil {
		return contracts.OrderSnapshot{}, false
	}
	list, err := orders.ListOrdersByContact(ctx, tenantID, *c.ContactID, 20)
	if err != nil {
		return contracts.OrderSnapshot{}, false
	}
	for _, o := range list {
		if o.ReservationRef == c.ReservationRef && o.Status != contracts.StatusCancelled && o.Status != contracts.StatusDraft {
			return o, true
		}
	}
	return contracts.OrderSnapshot{}, false
}

// convertTx marks a claim ordered. When the claim still held its lock, the adopted reservation is pinned (its TTL
// removed) so stock is never released early under the order.
func (s *service) convertTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, c *Claim, orderID uuid.UUID, number string,
	total money.Amount, confirmedAt *time.Time, via string) error {
	if c.Status == ClaimOrdered && c.OrderID != nil && *c.OrderID == orderID {
		return nil
	}
	if !CanTransitionClaim(c.Status, ClaimOrdered) {
		return nil
	}
	if c.Status == ClaimLocked {
		c.Pinned = s.pin(ctx, tx, tenantID, c.ReservationRef)
	}
	now := s.now()
	at := now
	if confirmedAt != nil && !confirmedAt.IsZero() {
		at = *confirmedAt
	}
	oid := orderID
	tot := total.Minor
	c.Status, c.OrderID, c.OrderNumber, c.OrderTotalMinor, c.OrderCurrency = ClaimOrdered, &oid, number, &tot, total.Currency
	c.OrderedAt, c.CheckoutURL, c.UpdatedAt = &at, "", now
	if c.OrderCurrency == "" {
		c.OrderCurrency = c.Currency
	}
	if err := s.st.updateClaim(ctx, tx, *c); err != nil {
		return err
	}
	inc(s.m.claims, ClaimOrdered)
	return s.publish(ctx, tx, tenantID, EvLockConverted, c.ID, lockConvertedEvent{LockID: c.ID, OrderID: orderID, SessionID: c.SessionID,
		ReservationRef: c.ReservationRef, OrderTotalMinor: tot, Currency: c.OrderCurrency, Pinned: c.Pinned})
}

// pin removes the TTL of an adopted live reservation inside the caller's transaction: Release + Reserve(TTL 0)
// on the same ref, with the same lines and warehouses, under the quant row locks the release took — no other
// transaction can take the stock in between. It never fails the conversion: on any problem the savepoint rolls
// back, the reservation keeps its TTL and sales re-reserves at dispatch if it lapses (D-087 commitReservation).
func (s *service) pin(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, ref string) bool {
	inv, err := s.inventory()
	if err != nil {
		return false
	}
	r, err := inv.GetReservation(ctx, tenantID, ref)
	if err != nil || r.Status != contracts.ReservationActive {
		return false
	}
	if r.ExpiresAt == nil {
		return true
	}
	lines := make([]contracts.ReserveLine, 0, len(r.Lines))
	for _, l := range r.Lines {
		wh := l.WarehouseID
		lines = append(lines, contracts.ReserveLine{ProductID: l.ProductID, WarehouseID: &wh, Qty: l.Qty})
	}
	if len(lines) == 0 {
		return false
	}
	err = db.Savepoint(ctx, tx, func() error {
		if err := inv.Release(ctx, tenantID, ref); err != nil {
			return err
		}
		after, err := inv.GetReservation(ctx, tenantID, ref)
		if err != nil {
			return err
		}
		if after.Status != contracts.ReservationReleased {
			return errStop
		}
		_, err = inv.Reserve(ctx, tenantID, contracts.ReserveRequest{Ref: ref, Lines: lines, TTL: 0})
		return err
	})
	if err != nil {
		s.d.Log.Warn("live: could not pin the adopted reservation", "tenant_id", tenantID, "ref", ref, "err", err)
		return false
	}
	return true
}

// SweepResult reports live.release_expired_claims.
type SweepResult struct {
	Checked int         `json:"checked"`
	Expired int         `json:"expired"`
	IDs     []uuid.UUID `json:"expired_claim_ids"`
}

// sweepExpired expires every locked claim past its expiry + grace (repair action; the per-claim job is the
// normal path).
func (s *service) sweepExpired(ctx context.Context, tenantID uuid.UUID, sessionID *uuid.UUID) (SweepResult, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return SweepResult{}, err
	}
	res := SweepResult{IDs: []uuid.UUID{}}
	due, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]uuid.UUID, error) {
		return s.st.dueClaims(ctx, tx, s.now().Add(-cfg.grace()), sessionID, 5000)
	})
	if err != nil {
		return res, err
	}
	for _, id := range due {
		res.Checked++
		ok, err := s.expireClaim(ctx, tenantID, id)
		if err != nil {
			return res, err
		}
		if ok {
			res.Expired++
			res.IDs = append(res.IDs, id)
		}
	}
	return res, nil
}

// ReplayResult reports live.replay_comments.
type ReplayResult struct {
	SessionID uuid.UUID      `json:"session_id"`
	Processed int            `json:"processed"`
	ByAction  map[string]int `json:"by_action"`
	Claimed   int            `json:"claimed"`
	Truncated bool           `json:"truncated"`
}

// replay re-parses the session's comments that never produced a claim (after a code pattern or featured list
// fix), oldest first. On a live session they are processed again (claims, replies to comments never answered);
// on a scheduled or ended session they are only re-classified.
func (s *service) replay(ctx context.Context, tenantID, sessionID uuid.UUID, limit int) (ReplayResult, error) {
	if limit <= 0 || limit > 5000 {
		limit = 2000
	}
	res := ReplayResult{SessionID: sessionID, ByAction: map[string]int{}}
	var list []Comment
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := s.st.getSession(ctx, tx, sessionID, ""); err != nil {
			return err
		}
		var err error
		list, err = s.st.commentsForReplay(ctx, tx, sessionID, limit+1)
		return err
	}); err != nil {
		return res, err
	}
	if len(list) > limit {
		list, res.Truncated = list[:limit], true
	}
	for _, c := range list {
		if c.Action == ActionDuplicate {
			continue
		}
		pr, err := s.processComment(ctx, tenantID, c.ID, processOpts{replay: true})
		if err != nil {
			return res, err
		}
		res.Processed++
		res.ByAction[pr.Comment.Action]++
		if pr.Comment.Action == ActionClaimed {
			res.Claimed++
		}
	}
	return res, nil
}

// ManualClaimInput is POST /comments/{id}/claim.
type ManualClaimInput struct {
	ProductID *uuid.UUID `json:"product_id"`
	Code      string     `json:"code"`
	Qty       int        `json:"qty"`
	Size      string     `json:"size"`
	Color     string     `json:"color"`
}

// ClaimComment claims a comment on staff request (wrong code, auto-claim off, a variant to pick).
func (s *service) ClaimComment(ctx context.Context, tenantID, commentID uuid.UUID, in ManualClaimInput) (ProcessResult, error) {
	if in.Qty < 0 || in.Qty > 100 {
		return ProcessResult{}, fieldErr("qty", "out_of_range", "1..100")
	}
	cur, err := s.result(ctx, tenantID, commentID)
	if err != nil {
		return ProcessResult{}, err
	}
	if cur.Comment.Action == ActionClaimed {
		return ProcessResult{}, apperr.Conflict("comment_claimed", "this comment already holds a claim")
	}
	res, err := s.processComment(ctx, tenantID, commentID, processOpts{manual: &manualClaim{ProductID: in.ProductID, Code: in.Code,
		Qty: in.Qty, Size: in.Size, Color: in.Color}})
	if err != nil {
		return res, err
	}
	if res.Comment.Action != ActionClaimed {
		return res, apperr.Unprocessable("claim_not_possible", "could not lock stock: "+res.Comment.Action+" ("+res.Comment.ActionReason+")").
			WithMeta("comment", res.Comment)
	}
	return res, nil
}

// SimulateInput is POST /sessions/{id}/simulate-comment.
type SimulateInput struct {
	Text       string `json:"text" ts:"!"`
	AuthorID   string `json:"author_id"`
	AuthorName string `json:"author_name"`
	CommentID  string `json:"comment_id"`
}

// Simulate stores a comment as if Meta had sent it and processes it right away (console demo, tests).
func (s *service) Simulate(ctx context.Context, tenantID, sessionID uuid.UUID, in SimulateInput) (ProcessResult, error) {
	in.Text = cleanText(in.Text, 2000)
	if in.Text == "" {
		return ProcessResult{}, fieldErr("text", "required", "text is required")
	}
	sess, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Session, error) {
		return s.st.getSession(ctx, tx, sessionID, "")
	})
	if err != nil {
		return ProcessResult{}, err
	}
	if sess.Status == SessionEnded {
		return ProcessResult{}, apperr.Conflict("session_ended", "the session has ended")
	}
	if strings.TrimSpace(in.AuthorID) == "" {
		in.AuthorID = "sim_viewer"
	}
	if strings.TrimSpace(in.AuthorName) == "" {
		in.AuthorName = "Test Viewer"
	}
	if strings.TrimSpace(in.CommentID) == "" {
		in.CommentID = "sim_" + ids.New().String()
	}
	c, _, err := s.ingest(ctx, tenantID, IncomingComment{SessionID: sessionID, Platform: sess.Platform, ExternalCommentID: in.CommentID,
		AuthorExternalID: in.AuthorID, AuthorName: in.AuthorName, Text: in.Text, Source: SourceSimulated, CommentedAt: s.now()})
	if err != nil {
		return ProcessResult{}, err
	}
	return s.processComment(ctx, tenantID, c.ID, processOpts{})
}
