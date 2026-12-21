package connect

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// Dismissing a failed channel import (run 4, 2026-12-05). A failed import (unlinked listing, invalid order, an order
// the simulator forgot after a restart) stays in the failed list and is retried after every listing link; when the
// owner or ops decide it will never be imported (a test order, an order handled outside owletly), they dismiss it:
// state skipped, skip_reason dismissed, who, why and when (audited). A dismissed order is never imported later, even
// if the channel sends it again (the history rule for skipped orders). Nothing is booked or reversed: money a payout
// already paid out for it stays in the clearing view as unexplained (reconcile in books).
//
//	POST /v1/connect/order-links/{id}/dismiss {reason}   manage; 200 the order link; 409 not_failed
//	ops action connect.dismiss_import {order_link_id, reason}

const (
	SkipDismissed       = "dismissed"
	ActionDismissImport = "connect.dismiss_import"
)

// DismissImport marks a failed import skipped (dismissed). byOps: an operator's decision. The owner's dismissal of an
// import the channel may already have paid out becomes a request for ops instead (P2n, NEW-33): requested is true and
// nothing else changes.
func (s *service) DismissImport(ctx context.Context, tid, linkID uuid.UUID, reason, actor string, byOps bool) (out OrderLink, requested bool, err error) {
	if !byOps {
		if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
			return OrderLink{}, false, err
		}
	}
	reason = cleanText(reason, 300)
	if len([]rune(reason)) < 3 {
		return OrderLink{}, false, apperr.Invalid("reason required", apperr.Field("reason", "required", "say why this order will not be imported"))
	}
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		l, err := getOrderLink(ctx, tx, linkID, true)
		if err != nil {
			return err
		}
		if l.State != "failed" {
			return apperr.Conflict("not_failed", "only a failed import can be dismissed (this one is "+l.State+")")
		}
		now := s.now()
		if !byOps {
			paid, err := mayBePaidOut(ctx, tx, l)
			if err != nil {
				return err
			}
			if paid { // the channel may have paid it out: ops decides (NEW-33)
				requested = true
				if err := s.requestOpsDismissal(ctx, tx, l, actor, reason, now); err != nil {
					return err
				}
				out, err = getOrderLink(ctx, tx, l.ID, false)
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.order_links SET state='skipped', skip_reason=$2, dismissed_by=left($3,200),
			dismissed_reason=$4, dismissed_at=$5, updated_at=$5 WHERE id=$1`, l.ID, SkipDismissed, actor, reason, now); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "connect.order.import_dismissed", "connect.order_link", l.ID.String(),
			map[string]any{"state": l.State, "import_error": l.ImportError},
			map[string]any{"state": "skipped", "skip_reason": SkipDismissed, "reason": reason, "connection_id": l.ConnectionID,
				"external_order_id": l.ExternalOrderID}); err != nil {
			return err
		}
		out, err = getOrderLink(ctx, tx, l.ID, false)
		return err
	})
	return out, requested, err
}

func (m *Module) dismissImport(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	l, requested, err := m.svc.DismissImport(r.Context(), tid, id, strings.TrimSpace(in.Reason), audit.ActorFrom(r.Context()).String(), false)
	if err != nil {
		return err
	}
	if requested { // NEW-33: the channel may have paid it out — Owletly's team decides
		return httpx.JSON(w, http.StatusAccepted, map[string]any{"requested": true, "order_link": l,
			"message": "The channel may already have paid this order out, so Owletly's team decides. Your request and reason were sent to them."})
	}
	return httpx.OK(w, l)
}
