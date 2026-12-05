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

// DismissImport marks a failed import skipped (dismissed).
func (s *service) DismissImport(ctx context.Context, tid, linkID uuid.UUID, reason, actor string) (OrderLink, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return OrderLink{}, err
	}
	reason = cleanText(reason, 300)
	if len([]rune(reason)) < 3 {
		return OrderLink{}, apperr.Invalid("reason required", apperr.Field("reason", "required", "say why this order will not be imported"))
	}
	var out OrderLink
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		l, err := getOrderLink(ctx, tx, linkID, true)
		if err != nil {
			return err
		}
		if l.State != "failed" {
			return apperr.Conflict("not_failed", "only a failed import can be dismissed (this one is "+l.State+")")
		}
		now := s.now()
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
	return out, err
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
	l, err := m.svc.DismissImport(r.Context(), tid, id, strings.TrimSpace(in.Reason), audit.ActorFrom(r.Context()).String())
	if err != nil {
		return err
	}
	return httpx.OK(w, l)
}
