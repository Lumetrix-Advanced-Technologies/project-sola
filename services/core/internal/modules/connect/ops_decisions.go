package connect

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Decisions that stay with Owletly's operators (P2n, 2026-12-07):
//
//   - NEW-33 (D-1115): the owner dismisses a failed import, except when the channel may already have paid the order
//     out — a channel-collected order (the money is in a payout or on its way) or one a payout line names. Then the
//     owner's dismissal becomes a REQUEST (dismiss_requested_at / by / reason on the order link, 202) and an
//     operator decides with connect.dismiss_import (which records it), so a clearing account never hides money a
//     channel paid. Ops dismissals are never refused.
//   - NEW-35 (D-1117): a connection keeps its platform account; an operator may open a move window
//     (connect.allow_account_move {connection_id, reason, hours ≤ 72}); within it the owner's reconnect may sign in to
//     another account of the same platform (Shopify / WooCommerce: reconnect {shop_domain}). The connection keeps its
//     id, links, orders, payouts and books; the old account is kept (moved_from_account); the move is audited and the
//     window closes. A target account connected elsewhere is refused (account_already_connected).

const (
	ActionAllowAccountMove = "connect.allow_account_move"
	maxMoveHours           = 72
)

// moveAllowed reports whether an operator's account-move window is open.
func (c Connection) moveAllowed(now time.Time) bool {
	return c.AccountMoveUntil != nil && now.Before(*c.AccountMoveUntil)
}

// AllowAccountMove opens a move window on a connection (ops; audited; the owner is told).
func (s *service) AllowAccountMove(ctx context.Context, tid, connID uuid.UUID, reason string, hours int) (Connection, error) {
	reason = cleanText(reason, 300)
	if len([]rune(reason)) < 3 {
		return Connection{}, apperr.Invalid("reason required", apperr.Field("reason", "required", "why the shop moves (e.g. the store was sold)"))
	}
	if hours <= 0 {
		hours = 24
	}
	if hours > maxMoveHours {
		return Connection{}, apperr.Invalid("invalid hours", apperr.Field("hours", "out_of_range", "1 to 72 hours"))
	}
	until := s.now().Add(time.Duration(hours) * time.Hour)
	c, err := s.mutateConnAlways(ctx, tid, connID, func(ctx context.Context, tx pgx.Tx, c *Connection) error {
		if _, err := tx.Exec(ctx, `UPDATE connect.connections SET account_move_until=$2, account_move_by=left($3,200),
			account_move_reason=$4, updated_at=$5 WHERE id=$1`, c.ID, until, audit.ActorFrom(ctx).String(), reason, s.now()); err != nil {
			return err
		}
		return s.audit(ctx, tx, "connect.connection.account_move_allowed", "connect.connection", c.ID.String(), nil,
			map[string]any{"until": until, "reason": reason, "account": c.ExternalAccountID})
	})
	if err != nil {
		return Connection{}, err
	}
	if n, nerr := ports.Get[contracts.Notifier](s.d.Ports); nerr == nil {
		_, _ = n.Notify(ctx, tid, contracts.Notice{Template: "generic_alert", DedupeKey: "account-move:" + connID.String() + ":" + until.Format(time.RFC3339),
			Data: map[string]string{"title": "You can move " + orDefault(c.DisplayName, "your connection") + " to another account",
				"title_bn":    "আপনি সংযোগটি অন্য অ্যাকাউন্টে সরাতে পারবেন",
				"body":        "Owletly's team allowed this connection to move to another account until " + until.UTC().Format("2 Jan 2006 15:04 UTC") + ". Open it and choose Reconnect, then sign in to the other account. Your listings, orders and money history stay.",
				"body_bn":     "Owletly টিম " + until.UTC().Format("2 Jan 2006 15:04 UTC") + " পর্যন্ত সংযোগটি অন্য অ্যাকাউন্টে সরানোর অনুমতি দিয়েছে। সংযোগটি খুলে আবার সংযুক্ত করুন এবং অন্য অ্যাকাউন্টে সাইন ইন করুন। আপনার লিস্টিং, অর্ডার ও টাকার ইতিহাস থাকবে।",
				"action_path": "/apps/connections/" + connID.String(), "action_label": "Open the connection"}})
	}
	return s.getConnection(ctx, tid, connID)
}

// moveAccount switches a connection to another platform account inside renewCredentialsMove's transaction.
func (s *service) moveAccount(ctx context.Context, tx pgx.Tx, cur Connection, to, shop, name string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.connections SET moved_from_account=external_account_id, external_account_id=$2,
		external_account_name=CASE WHEN $4 <> '' THEN $4 ELSE external_account_name END,
		shop_domain=CASE WHEN $3 <> '' THEN $3 ELSE shop_domain END, account_move_until=NULL, updated_at=$5 WHERE id=$1`,
		cur.ID, to, strings.ToLower(strings.TrimSpace(shop)), name, now)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return apperr.Conflict("account_already_connected", "that account is already connected to an Owletly workspace")
	}
	if err != nil {
		return err
	}
	return s.audit(ctx, tx, "connect.connection.account_moved", "connect.connection", cur.ID.String(),
		map[string]any{"account": cur.ExternalAccountID}, map[string]any{"account": to})
}

// mayBePaidOut reports whether the channel may already have paid a failed import's order out (NEW-33): it collects
// the buyer's money, or a payout line names the order.
func mayBePaidOut(ctx context.Context, tx pgx.Tx, l OrderLink) (bool, error) {
	if l.PlatformCollected {
		return true, nil
	}
	var named bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM connect.payout_lines pl JOIN connect.payouts p ON p.id = pl.payout_id
		WHERE p.connection_id = $1 AND pl.external_order_id = $2)`, l.ConnectionID, l.ExternalOrderID).Scan(&named)
	return named, err
}

// requestOpsDismissal records the owner's dismissal request on a failed import that only ops may dismiss.
func (s *service) requestOpsDismissal(ctx context.Context, tx pgx.Tx, l OrderLink, actor, reason string, now time.Time) error {
	if _, err := tx.Exec(ctx, `UPDATE connect.order_links SET dismiss_requested_at=$2, dismiss_requested_by=left($3,200),
		dismiss_request_reason=$4, updated_at=$2 WHERE id=$1`, l.ID, now, actor, reason); err != nil {
		return err
	}
	return s.audit(ctx, tx, "connect.order.dismiss_requested", "connect.order_link", l.ID.String(), nil,
		map[string]any{"reason": reason, "connection_id": l.ConnectionID, "external_order_id": l.ExternalOrderID})
}
