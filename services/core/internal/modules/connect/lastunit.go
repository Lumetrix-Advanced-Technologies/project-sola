package connect

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// The last unit (P2g; NEW-10, D-1074, CF-18; 2026-12-07). The founders: the first order gets the unit and is
// processed, the next is declined; simultaneous orders are told apart by a standard deterministic rule; the product
// then shows out of stock on every channel.
//
//  1. Arrival order. Importing an order reserves its stock atomically and conditionally (stock.Reserve locks the
//     product's quants FOR UPDATE and holds all or nothing), so the import that commits first gets the unit; the
//     second is recorded without stock (the channel already sold it: Oversold) and the oversell guard pauses the
//     product on every channel (push 0) in the same transaction as its alert.
//     A contest is opened only when another channel's order (another connection) imported within
//     last_unit_lookback_hours (default 24) holds enough of the product that the shortfall is its reservation: two
//     channels sold the last unit. An order that finds no stock for any other reason (an owletly order or an earlier
//     order of the same channel holds it, or owletly's count is simply wrong) is never cancelled automatically: the
//     product is paused everywhere and the owner decides, as before.
//  2. Tie-break. Imports that reach owletly within last_unit_tie_window_seconds (default 120) of each other count as
//     simultaneous: the earlier order time on its own channel wins; equal times → the fixed channel order
//     last_unit_channel_order (default amazon, daraz, shopify, woocommerce, whop: a seller cancellation hurts a
//     marketplace's seller metrics, a store's does not, so a marketplace wins a perfect tie); then the external id.
//     When the reserved order loses, its stock goes to the winner (contracts.MarketplaceReservations) once it is
//     cancelled.
//  3. The losing order. On channels in last_unit_auto_cancel (default shopify, woocommerce; flag
//     connect.last_unit_auto_cancel) it is cancelled automatically on the channel (commerce.OrderCanceller: the
//     channel refunds the buyer it charged) and in owletly. When the channel cannot be cancelled that way (no
//     OrderCanceller — Whop —, ErrUnsupported, the connection gone) the decision is "failed" and the owner is told to
//     cancel and refund it on the channel: owletly never cancels a paid channel order only on its own side.
//     Elsewhere — Daraz, Amazon, Whop; CF-18 interim — it waits in the owner's approval queue (GET
//     /v1/connect/last-unit, POST …/{id}/approve | keep): approve cancels it the same way (or, where the channel has no
//     cancel API, the owner cancels it there and owletly records it: cancel_on_channel by_hand); keep leaves both
//     orders (the owner restocks). The owner is told either way.
//  4. Safety buffer. PUT /v1/connect/products/{id}/safety-buffer {safety_qty} withholds a product's last units from
//     slower channels (connection setting withhold_safety_buffer; default: marketplaces), so the last unit sells
//     where owletly hears of the order first. A product reaching its safety buffer or 0 is pushed at once, no
//     debounce, to every channel in one transaction (ProductsChanged).

// luStatus is one of the constants below.
type luStatus = string

const (
	JobCancelLosing        = "connect.cancel_losing_order"
	FlagLastUnitAutoCancel = "connect.last_unit_auto_cancel"

	luPending    luStatus = "pending_approval"
	luCancelling luStatus = "cancelling"
	luCancelled  luStatus = "cancelled"
	luKept       luStatus = "kept"
	luFailed     luStatus = "failed"
)

// LastUnitDecision is one contest for a last unit.
type LastUnitDecision struct {
	ID                uuid.UUID         `json:"id"`
	ProductID         uuid.UUID         `json:"product_id"`
	WinnerOrderID     uuid.UUID         `json:"winner_order_id"`
	LoserOrderID      uuid.UUID         `json:"loser_order_id"`
	LoserLinkID       uuid.UUID         `json:"loser_link_id"`
	LoserConnectionID uuid.UUID         `json:"loser_connection_id"`
	LoserPlatform     commerce.Platform `json:"loser_platform"`
	LoserExternalID   string            `json:"loser_external_order_id"`
	// LoserNumber is the losing order's number on its channel (what the owner looks up there; "" when the channel
	// has none); Winner* name the order that kept the unit the same way.
	LoserNumber      string     `json:"loser_order_number" ts:"?"`
	WinnerPlatform   string     `json:"winner_platform" ts:"? '' | 'aliexpress' | 'amazon' | 'daraz' | 'google_merchant' | 'meta_catalog' | 'shopify' | 'whop' | 'woocommerce'"`
	WinnerExternalID string     `json:"winner_external_order_id" ts:"?"`
	WinnerNumber     string     `json:"winner_order_number" ts:"?"`
	Rule             string     `json:"rule" ts:"'arrival' | 'channel_order' | 'channel_time'"` // arrival | channel_time | channel_order
	Action           string     `json:"action" ts:"'auto_cancel' | 'owner_approval'"`           // auto_cancel | owner_approval
	Status           luStatus   `json:"status"`                                                 // pending_approval | cancelling | cancelled | kept | failed
	CancelOnChannel  string     `json:"cancel_on_channel,omitempty" ts:"'' | 'by_hand' | 'done' | 'failed'"`
	Error            string     `json:"error,omitempty"`
	DecidedBy        string     `json:"decided_by,omitempty"`
	DecidedAt        *time.Time `json:"decided_at,omitempty"`
	Note             string     `json:"note,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

const luCols = `d.id, d.product_id, d.winner_order_id, d.loser_order_id, d.loser_link_id, d.loser_connection_id, d.loser_platform,
	d.loser_external_id, d.rule, d.action, d.status, d.cancel_on_channel, d.error, d.decided_by, d.decided_at, d.note, d.created_at, d.updated_at,
	coalesce((SELECT l.external_number FROM connect.order_links l WHERE l.id = d.loser_link_id), ''),
	coalesce(w.platform, ''), coalesce(w.external_order_id, ''), coalesce(w.external_number, '')`

// luFrom is the FROM clause luCols reads (the winner's channel order, when owletly imported it).
const luFrom = ` FROM connect.last_unit_decisions d LEFT JOIN LATERAL (SELECT cn.platform, l.external_order_id, l.external_number
	FROM connect.order_links l JOIN connect.connections cn ON cn.id = l.connection_id WHERE l.order_id = d.winner_order_id
	ORDER BY l.created_at LIMIT 1) w ON true`

func scanLU(row pgx.Row) (LastUnitDecision, error) {
	var d LastUnitDecision
	err := row.Scan(&d.ID, &d.ProductID, &d.WinnerOrderID, &d.LoserOrderID, &d.LoserLinkID, &d.LoserConnectionID, &d.LoserPlatform,
		&d.LoserExternalID, &d.Rule, &d.Action, &d.Status, &d.CancelOnChannel, &d.Error, &d.DecidedBy, &d.DecidedAt, &d.Note,
		&d.CreatedAt, &d.UpdatedAt, &d.LoserNumber, &d.WinnerPlatform, &d.WinnerExternalID, &d.WinnerNumber)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, apperr.NotFound("last-unit decision", nil)
	}
	return d, err
}

// contender is an imported order in a last-unit contest.
type contender struct {
	LinkID, ConnectionID, OrderID uuid.UUID
	Platform, ExternalID, Number  string
	PlacedAt, ArrivedAt           time.Time
	Reserved                      bool
}

// channelRank is a platform's place in the fixed tie-break order (unknown platforms last).
func channelRank(order []string, platform string) int {
	if i := slices.Index(order, platform); i >= 0 {
		return i
	}
	return len(order)
}

// before reports whether a wins a simultaneous contest against b, and by which rule.
func (a contender) before(b contender, order []string) (bool, string) {
	if !a.PlacedAt.Equal(b.PlacedAt) {
		return a.PlacedAt.Before(b.PlacedAt), "channel_time"
	}
	ra, rb := channelRank(order, a.Platform), channelRank(order, b.Platform)
	if ra != rb {
		return ra < rb, "channel_order"
	}
	return a.ExternalID < b.ExternalID, "channel_order"
}

// qtyOf is how much of a product an order's lines take.
func qtyOf(lines []contracts.OrderLine, productID uuid.UUID) qty.Qty {
	n := qty.Int(0)
	for _, l := range lines {
		if l.ProductID == productID {
			n = n.Add(l.Qty)
		}
	}
	return n
}

// contestLastUnit decides who keeps the last unit of productID after the import of orderID could not reserve it.
func (s *service) contestLastUnit(ctx context.Context, tid uuid.UUID, c Connection, o commerce.ExternalOrder, orderID, productID uuid.UUID) error {
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	orders, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil {
		return err
	}
	var self OrderLink
	var cands []contender
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var ok bool
		var err error
		if self, ok, err = orderLinkByExternal(ctx, tx, c.ID, o.ExternalID, false); err != nil || !ok {
			if err == nil {
				err = apperr.NotFound("order link", nil)
			}
			return err
		}
		lookback := time.Duration(cfg.lastUnitLookbackHours()) * time.Hour
		// only ANOTHER channel's orders: an earlier order of the same connection holding the product is not a second
		// channel selling the last unit (the shortfall has another cause; the owner decides)
		rows, err := tx.Query(ctx, `SELECT l.id, l.connection_id, l.order_id, coalesce(l.placed_at, l.created_at), l.created_at,
				l.external_order_id, cn.platform, l.external_number
			FROM connect.order_links l JOIN connect.connections cn ON cn.id = l.connection_id
			WHERE l.state = 'imported' AND l.order_id IS NOT NULL AND l.order_id <> $1 AND l.created_at BETWEEN $2 AND $3
			  AND l.connection_id <> $4
			  AND NOT EXISTS (SELECT 1 FROM connect.last_unit_decisions d WHERE d.loser_order_id = l.order_id)
			ORDER BY l.created_at DESC, l.id LIMIT 50`, orderID, self.CreatedAt.Add(-lookback), self.CreatedAt, c.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k contender
			if err := rows.Scan(&k.LinkID, &k.ConnectionID, &k.OrderID, &k.PlacedAt, &k.ArrivedAt, &k.ExternalID, &k.Platform, &k.Number); err != nil {
				return err
			}
			cands = append(cands, k)
		}
		return rows.Err()
	}); err != nil {
		return err
	}
	me := contender{LinkID: self.ID, ConnectionID: c.ID, OrderID: orderID, Platform: c.Platform, ExternalID: o.ExternalID, Number: o.Number,
		PlacedAt: orTime(o.PlacedAt, self.CreatedAt), ArrivedAt: self.CreatedAt}
	// what this order needs of the product, and what is left of it
	need := qty.Int(0)
	if mine, err := orders.GetOrder(ctx, tid, orderID); err == nil {
		need = qtyOf(mine.Lines, productID)
	}
	avail := qty.Int(0)
	if inv, err := ports.Get[contracts.Inventory](s.d.Ports); err == nil {
		if a, err := inv.Available(ctx, tid, productID, nil); err == nil {
			avail = a
		}
	}
	// the other channels' orders that hold this product's stock now, each holding enough of it that the shortfall is
	// theirs: without that order's reservation this one would have been served (a shortfall the holder does not
	// account for — a count lowered by hand, a larger order — is not two channels selling the last unit)
	var holders []contender
	for _, k := range cands {
		snap, err := orders.GetOrder(ctx, tid, k.OrderID)
		if err != nil || !snap.Status.PreDispatch() || snap.ReservationRef == "" {
			continue
		}
		held := qtyOf(snap.Lines, productID)
		if held.IsZero() || (!need.IsZero() && avail.Add(held) < need) {
			continue
		}
		k.Reserved = true
		holders = append(holders, k)
	}
	if len(holders) == 0 {
		// no other channel order holds this product: not two channels selling the last unit (owletly's stock may
		// simply be wrong, or an order taken on owletly holds it) — the oversell guard's pause and alert stand and
		// the owner decides, as before
		return nil
	}
	window := time.Duration(cfg.lastUnitWindowSeconds()) * time.Second
	var simultaneous []contender
	for _, h := range holders {
		if me.ArrivedAt.Sub(h.ArrivedAt) <= window {
			simultaneous = append(simultaneous, h)
		}
	}
	// arrival: the order that reached owletly first keeps the unit; this one (the following request) is declined
	winner, loser, rule := holders[0], me, "arrival" // holders[0]: the most recent earlier holder
	if len(simultaneous) > 0 {
		worst := simultaneous[0] // the simultaneous holder the tie-break ranks last
		for _, h := range simultaneous[1:] {
			if first, _ := worst.before(h, cfg.lastUnitOrder()); first {
				worst = h
			}
		}
		first, why := me.before(worst, cfg.lastUnitOrder())
		rule = why
		if first {
			winner, loser = me, worst
		} else {
			winner, loser = worst, me
		}
	}
	return s.recordLastUnit(ctx, tid, cfg, productID, winner, loser, rule)
}

// recordLastUnit stores the decision and starts the losing order's cancellation (auto) or asks the owner.
func (s *service) recordLastUnit(ctx context.Context, tid uuid.UUID, cfg Settings, productID uuid.UUID, winner, loser contender, rule string) error {
	action, status := "owner_approval", luPending
	if s.d.Flags.Enabled(ctx, tid, FlagLastUnitAutoCancel) && slices.Contains(cfg.lastUnitAutoCancel(), loser.Platform) {
		action, status = "auto_cancel", luCancelling
	}
	now := s.now()
	id := ids.New()
	inserted := false
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO connect.last_unit_decisions (id, tenant_id, product_id, winner_order_id, loser_order_id,
			loser_link_id, loser_connection_id, loser_platform, loser_external_id, rule, action, status, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$13) ON CONFLICT (tenant_id, loser_order_id) DO NOTHING`,
			id, tid, productID, winner.OrderID, loser.OrderID, loser.LinkID, loser.ConnectionID, loser.Platform, loser.ExternalID, rule,
			action, status, now)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		inserted = true
		if err := s.audit(ctx, tx, "connect.last_unit.decided", "connect.last_unit_decision", id.String(), nil,
			map[string]any{"product_id": productID, "winner_order_id": winner.OrderID, "loser_order_id": loser.OrderID,
				"loser_platform": loser.Platform, "rule": rule, "action": action}); err != nil {
			return err
		}
		if action == "auto_cancel" {
			return s.enqueue(ctx, tx, tid, JobCancelLosing, map[string]any{"decision_id": id}, "connect:lastunit:"+id.String(), time.Time{})
		}
		return nil
	}); err != nil || !inserted {
		return err
	}
	title, body := "Two channels sold the last unit", "Order "+orDefault(loser.Number, loser.ExternalID)+" on "+platformName(loser.Platform)+
		" came second and is being cancelled there automatically (no penalty on that channel). The product is paused on every channel."
	if action == "owner_approval" {
		body = "Order " + orDefault(loser.Number, loser.ExternalID) + " on " + platformName(loser.Platform) + " came second. Cancelling it there can count " +
			"against your seller rating, so it waits for you: approve the cancellation, or keep both orders if you can restock."
	}
	if n, err := ports.Get[contracts.Notifier](s.d.Ports); err == nil {
		_, _ = n.Notify(ctx, tid, contracts.Notice{Template: "generic_alert", DedupeKey: "last-unit:" + id.String(),
			Data: map[string]string{"title": title, "title_bn": "শেষ ইউনিটটি দুটি চ্যানেলে বিক্রি হয়েছে", "body": body, "body_bn": body,
				"action_path": "/apps?tab=last-unit", "action_label": "Review"}})
	}
	return nil
}

func platformName(p string) string {
	if prof, ok := commerce.ProfileOf(p); ok {
		return prof.Name
	}
	return p
}

// runCancelLosing cancels the losing order on its channel and in owletly, then holds the freed stock for the winner.
func (s *service) runCancelLosing(ctx context.Context, j jobs.Job) error {
	var in struct {
		DecisionID uuid.UUID `json:"decision_id"`
	}
	if err := j.Decode(&in); err != nil || in.DecisionID == uuid.Nil || j.TenantID == nil {
		return jobs.Permanent(errors.New("connect: bad last-unit job"))
	}
	tid := *j.TenantID
	ctx = audit.WithActor(ctx, audit.System("connect:last_unit"))
	d, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (LastUnitDecision, error) {
		return scanLU(tx.QueryRow(ctx, `SELECT `+luCols+luFrom+` WHERE d.id=$1`, in.DecisionID))
	})
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if d.Status != luCancelling {
		return nil
	}
	reason := "lost the last unit to another channel's order (Owletly)"
	onChannel := d.CancelOnChannel
	why := "" // why the channel was not cancelled by Owletly
	if onChannel != "done" && onChannel != "by_hand" {
		onChannel = "by_hand"
		why = platformName(d.LoserPlatform) + " offers Owletly no way to cancel and refund an order"
		c, err := s.connFor(ctx, tid, d.LoserConnectionID)
		if err == nil {
			var p commerce.Provider
			if p, err = s.provider(ctx, tid, c); err == nil {
				if cn, ok := p.(commerce.OrderCanceller); ok {
					switch cerr := cn.CancelOrder(ctx, d.LoserExternalID, reason); {
					case cerr == nil:
						onChannel = "done"
					case errors.Is(cerr, commerce.ErrUnsupported):
						if m := apperr.From(cerr).Message; m != "" && m != apperr.From(commerce.ErrUnsupported).Message {
							why = platformName(d.LoserPlatform) + " could not cancel it automatically: " + m
						}
					case commerce.IsRetryable(cerr) && !j.IsLastAttempt():
						return cerr
					default:
						return s.failLastUnit(ctx, tid, d, "the channel refused the cancellation: "+apperr.From(cerr).Message)
					}
				}
			}
		}
		if err != nil {
			if !j.IsLastAttempt() && !apperr.IsNotFound(err) && !errors.Is(err, errSkip) {
				return err
			}
			why = "the " + platformName(d.LoserPlatform) + " connection could not be reached"
		}
	}
	if onChannel == "by_hand" && d.DecidedAt == nil {
		// an automatic cancellation that did not reach the channel: the buyer paid the channel, so cancelling only in
		// owletly would leave a paid order nobody ships and nobody refunds. The owner cancels (and refunds) it on the
		// channel; owletly follows the channel's status (or the owner's approval in the queue).
		return s.failLastUnit(ctx, tid, d, why)
	}
	if orders, err := ports.Get[contracts.Orders](s.d.Ports); err == nil {
		if _, err := orders.Transition(ctx, tid, d.LoserOrderID, contracts.StatusCancelled, reason); err != nil &&
			!apperr.HasCode(err, contracts.ErrInvalidTransition.Code) {
			return err
		}
	}
	if d.WinnerOrderID != uuid.Nil {
		if rp, err := ports.Get[contracts.MarketplaceReservations](s.d.Ports); err == nil {
			if _, err := rp.ReserveImportedOrder(ctx, tid, d.WinnerOrderID); err != nil && !apperr.HasCode(err, "not_marketplace") {
				s.d.Log.Warn("connect: the last unit's winner could not be reserved yet", "order", d.WinnerOrderID, "code", apperr.From(err).Code)
			}
		}
	}
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE connect.last_unit_decisions SET status=$2, cancel_on_channel=$3, error='', updated_at=$4
			WHERE id=$1`, d.ID, luCancelled, onChannel, s.now()); err != nil {
			return err
		}
		return s.audit(ctx, tx, "connect.last_unit.cancelled", "connect.last_unit_decision", d.ID.String(), nil,
			map[string]any{"loser_order_id": d.LoserOrderID, "cancel_on_channel": onChannel})
	}); err != nil {
		return err
	}
	if onChannel == "done" {
		s.repushAfterChannelCancel(ctx, tid, d)
	}
	return nil
}

// repushAfterChannelCancel corrects the count a channel restores when Owletly cancels the losing order there (Shopify's
// orderCancel restocks, WooCommerce restocks a cancelled order, the simulator restores its count). Owletly had already
// pushed the product's quantity (0 while the winner holds the last unit and the oversell guard pauses it), so an event
// push would skip the unchanged quantity and the channel would offer the unit again until the next reconcile
// (inventory_reconcile_minutes, default 30): a second oversell. The product's listing on the losing channel forgets the
// quantity last pushed and is pushed again at once. Best effort: the reconcile still corrects a failure.
func (s *service) repushAfterChannelCancel(ctx context.Context, tid uuid.UUID, d LastUnitDecision) {
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		n, err := forgetPushed(ctx, tx, d.LoserConnectionID, d.ProductID, s.now())
		if err != nil || n == 0 {
			return err
		}
		return s.schedulePush(ctx, tx, tid, d.LoserConnectionID, 0)
	}); err != nil {
		s.d.Log.Warn("connect: push again after the channel cancellation", "decision", d.ID, "err", err)
	}
}

// failLastUnit records that the losing order was NOT cancelled (neither on its channel nor in owletly) and tells the
// owner to cancel and refund it on the channel; the owner may then approve it in the queue (DecideLastUnit), which
// records the cancellation in owletly.
func (s *service) failLastUnit(ctx context.Context, tid uuid.UUID, d LastUnitDecision, msg string) error {
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE connect.last_unit_decisions SET status=$2, cancel_on_channel='failed', error=left($3,500),
			updated_at=$4 WHERE id=$1`, d.ID, luFailed, msg, s.now()); err != nil {
			return err
		}
		return s.audit(ctx, tx, "connect.last_unit.failed", "connect.last_unit_decision", d.ID.String(), nil, map[string]any{"error": msg})
	}); err != nil {
		return err
	}
	ch := platformName(d.LoserPlatform)
	body := "Order " + orDefault(d.LoserNumber, d.LoserExternalID) + " on " + ch + " lost the last unit, but Owletly could not cancel it there (" + msg +
		"). The buyer has paid " + ch + ": cancel and refund the order on " + ch + " yourself. Owletly has not cancelled it either."
	if n, err := ports.Get[contracts.Notifier](s.d.Ports); err == nil {
		_, _ = n.Notify(ctx, tid, contracts.Notice{Template: "generic_alert", DedupeKey: "last-unit-failed:" + d.ID.String(),
			Data: map[string]string{"title": "Cancel an order on " + ch + " yourself", "title_bn": ch + "-এ অর্ডারটি নিজে বাতিল করুন",
				"body": body, "body_bn": body, "action_path": "/apps?tab=last-unit", "action_label": "Review"}})
	}
	return nil
}

// ListLastUnit lists the workspace's last-unit decisions (newest first; status filter optional).
func (s *service) ListLastUnit(ctx context.Context, tid uuid.UUID, status string) ([]LastUnitDecision, error) {
	out := []LastUnitDecision{}
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+luCols+luFrom+` WHERE ($1 = '' OR d.status = $1)
			ORDER BY d.created_at DESC, d.id DESC LIMIT 200`, status)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanLU(rows)
			if err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// DecideLastUnit is the owner's answer on a decision waiting for approval: approve (cancel the losing order) or keep.
func (s *service) DecideLastUnit(ctx context.Context, tid, id uuid.UUID, approve bool, note string) (LastUnitDecision, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return LastUnitDecision{}, err
	}
	note = cleanText(note, 500)
	if !approve && len([]rune(note)) < 3 {
		return LastUnitDecision{}, apperr.Invalid("note required", apperr.Field("note", "required", "say how both orders will be fulfilled"))
	}
	var d LastUnitDecision
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if d, err = scanLU(tx.QueryRow(ctx, `SELECT `+luCols+luFrom+` WHERE d.id=$1 FOR UPDATE OF d`, id)); err != nil {
			return err
		}
		if d.Status != luPending && d.Status != luFailed {
			return apperr.Conflict("decision_closed", "this decision is "+d.Status)
		}
		next := luKept
		if approve {
			next = luCancelling
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.last_unit_decisions SET status=$2, decided_by=left($3,200), decided_at=$4, note=$5,
			updated_at=$4 WHERE id=$1`, id, next, audit.ActorFrom(ctx).String(), s.now(), note); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "connect.last_unit.owner_decided", "connect.last_unit_decision", id.String(),
			map[string]any{"status": d.Status}, map[string]any{"status": next, "note": note}); err != nil {
			return err
		}
		if approve {
			return s.enqueue(ctx, tx, tid, JobCancelLosing, map[string]any{"decision_id": id}, "connect:lastunit:"+id.String(), time.Time{})
		}
		return nil
	})
	if err != nil {
		return LastUnitDecision{}, err
	}
	if !approve { // keep both: hold stock for the order that came second as soon as it exists (best effort)
		if rp, err := ports.Get[contracts.MarketplaceReservations](s.d.Ports); err == nil {
			_, _ = rp.ReserveImportedOrder(ctx, tid, d.LoserOrderID)
		}
	}
	err = s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		d, err = scanLU(tx.QueryRow(ctx, `SELECT `+luCols+luFrom+` WHERE d.id=$1`, id))
		return err
	})
	return d, err
}

// --- safety buffers ----------------------------------------------------------------------------------------------

// withholdsSafetyBuffer: the connection does not get a product's last units (P2g).
func (c Connection) withholdsSafetyBuffer() bool {
	if c.Settings.WithholdSafetyBuffer != nil {
		return *c.Settings.WithholdSafetyBuffer
	}
	p, ok := commerce.ProfileOf(c.Platform)
	return ok && p.Kind == "marketplace"
}

func safetyBuffers(ctx context.Context, tx pgx.Tx, pids []uuid.UUID) (map[uuid.UUID]int64, error) {
	out := map[uuid.UUID]int64{}
	if len(pids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT product_id, safety_qty FROM connect.product_safety_buffers WHERE product_id = ANY($1)`, pids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var n int64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// SafetyBuffer is a product's safety buffer.
type SafetyBuffer struct {
	ProductID uuid.UUID  `json:"product_id"`
	SafetyQty int64      `json:"safety_qty"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

// GetSafetyBuffer reads a product's safety buffer (0 when none).
func (s *service) GetSafetyBuffer(ctx context.Context, tid, pid uuid.UUID) (SafetyBuffer, error) {
	out := SafetyBuffer{ProductID: pid}
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var at time.Time
		err := tx.QueryRow(ctx, `SELECT safety_qty, updated_by, updated_at FROM connect.product_safety_buffers WHERE product_id=$1`, pid).
			Scan(&out.SafetyQty, &out.UpdatedBy, &at)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		out.UpdatedAt = &at
		return err
	})
	return out, err
}

// SetSafetyBuffer sets a product's safety buffer (0 removes it) and re-pushes its listings at once.
func (s *service) SetSafetyBuffer(ctx context.Context, tid, pid uuid.UUID, n int64) (SafetyBuffer, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return SafetyBuffer{}, err
	}
	if n < 0 || n > 100000 {
		return SafetyBuffer{}, apperr.Invalid("invalid safety buffer", apperr.Field("safety_qty", "out_of_range", "0 to 100000 units"))
	}
	if cat, err := ports.Get[contracts.Catalog](s.d.Ports); err == nil {
		if _, err := cat.GetProduct(ctx, tid, pid); err != nil {
			return SafetyBuffer{}, err
		}
	}
	now := s.now()
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var before int64
		_ = tx.QueryRow(ctx, `SELECT safety_qty FROM connect.product_safety_buffers WHERE product_id=$1`, pid).Scan(&before)
		if n == 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM connect.product_safety_buffers WHERE product_id=$1`, pid); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `INSERT INTO connect.product_safety_buffers (tenant_id, product_id, safety_qty, updated_by, updated_at)
			VALUES ($1,$2,$3,left($4,200),$5) ON CONFLICT (tenant_id, product_id) DO UPDATE SET safety_qty=EXCLUDED.safety_qty,
			updated_by=EXCLUDED.updated_by, updated_at=EXCLUDED.updated_at`, tid, pid, n, audit.ActorFrom(ctx).String(), now); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "connect.product.safety_buffer_set", "stock.product", pid.String(), map[string]any{"safety_qty": before},
			map[string]any{"safety_qty": n}); err != nil {
			return err
		}
		conns, err := markDirtyProducts(ctx, tx, []uuid.UUID{pid}, now)
		if err != nil {
			return err
		}
		for _, cid := range conns {
			if err := s.schedulePush(ctx, tx, tid, cid, 0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return SafetyBuffer{}, err
	}
	return s.GetSafetyBuffer(ctx, tid, pid)
}

// lastUnitsReached reports whether any of the products is at or below its safety buffer (0 without one): such a
// change is pushed to every channel at once, without the debounce.
func (s *service) lastUnitsReached(ctx context.Context, tid uuid.UUID, pids []uuid.UUID) bool {
	inv, err := ports.Get[contracts.Inventory](s.d.Ports)
	if err != nil || len(pids) == 0 {
		return false
	}
	avail, err := inv.AvailableMany(ctx, tid, pids, nil)
	if err != nil {
		return false
	}
	safety, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (map[uuid.UUID]int64, error) {
		return safetyBuffers(ctx, tx, pids)
	})
	if err != nil {
		return false
	}
	for _, p := range pids {
		if a, ok := avail[p]; ok && a <= qty.Int(safety[p]) {
			return true
		}
	}
	return false
}

// --- HTTP ---------------------------------------------------------------------------------------------------------

func (m *Module) listLastUnit(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	st := strings.TrimSpace(r.URL.Query().Get("status"))
	switch st {
	case "", luPending, luCancelling, luCancelled, luKept, luFailed:
	default:
		return apperr.Invalid("invalid status", apperr.Field("status", "invalid", "pending_approval, cancelling, cancelled, kept or failed"))
	}
	v, err := m.svc.ListLastUnit(r.Context(), tid, st)
	return httpx.Reply(w, httpx.ListOf(v), err)
}

func (m *Module) decideLastUnit(approve bool) func(w http.ResponseWriter, r *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		tid, err := tenant(r)
		if err != nil {
			return err
		}
		id, err := idParam(r)
		if err != nil {
			return err
		}
		var in struct {
			Note string `json:"note"`
		}
		if r.ContentLength != 0 {
			if err := httpx.Decode(r, &in); err != nil {
				return err
			}
		}
		v, err := m.svc.DecideLastUnit(r.Context(), tid, id, approve, in.Note)
		return httpx.Reply(w, v, err)
	}
}

func (m *Module) getSafetyBuffer(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	pid, err := httpx.URLParamUUID(r, "product_id")
	if err != nil {
		return err
	}
	v, err := m.svc.GetSafetyBuffer(r.Context(), tid, pid)
	return httpx.Reply(w, v, err)
}

func (m *Module) putSafetyBuffer(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	pid, err := httpx.URLParamUUID(r, "product_id")
	if err != nil {
		return err
	}
	var in struct {
		SafetyQty int64 `json:"safety_qty"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.SetSafetyBuffer(r.Context(), tid, pid, in.SafetyQty)
	return httpx.Reply(w, v, err)
}
