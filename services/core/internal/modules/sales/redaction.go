package sales

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// redactionPort implements contracts.OrderRedaction (added 2026-12-04 for connect's privacy requests: Shopify
// customers/redact and shop/redact, disconnect erasure). Same rules as the contact erasure (onContactArchived):
// drafts and finished orders are erased at once; orders still on their way keep what the courier needs and are
// erased when they reach a final status. Lines, amounts and statuses stay (books).
type redactionPort struct{ s *service }

var _ contracts.OrderRedaction = redactionPort{}

// maxRedactOrders bounds one call (connect pages larger requests).
const maxRedactOrders = 1000

func (p redactionPort) RedactOrders(ctx context.Context, tenantID uuid.UUID, orderIDs []uuid.UUID, reason string) (int, int, error) {
	s := p.s
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return 0, 0, err
	}
	if len(orderIDs) > maxRedactOrders {
		return 0, 0, apperr.Invalid("too many orders", apperr.Field("order_ids", "too_many", "at most 1000 orders per call"))
	}
	var erased, scheduled int
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		now := s.now()
		seen := map[uuid.UUID]bool{}
		for _, id := range orderIDs {
			if id == uuid.Nil || seen[id] {
				continue
			}
			seen[id] = true
			o, err := s.st.getOrder(tctx, tx, id, true)
			if err != nil {
				if apperr.IsNotFound(err) {
					continue
				}
				return err
			}
			gone, later, err := s.eraseOrder(tctx, tx, &o, now)
			if err != nil {
				return err
			}
			if gone {
				erased++
			}
			if later {
				scheduled++
			}
		}
		if erased+scheduled == 0 {
			return nil
		}
		return s.d.Audit.Record(tctx, tx, audit.Entry{Action: "sales.orders.redacted", Resource: "sales.order_redaction", ResourceID: tenantID.String(),
			After: map[string]any{"orders_erased": erased, "orders_scheduled": scheduled, "reason": cleanText(strings.TrimSpace(reason), 200)},
			Actor: audit.System("sales"), At: now})
	})
	return erased, scheduled, err
}

// eraseOrder erases the personal data of a locked order at once (a draft, or an order that has ended), or marks one
// still with the courier or being verified to be erased when it ends (later); an order erased or marked already is
// left as it is (neither).
func (s *service) eraseOrder(tctx context.Context, tx pgx.Tx, o *Order, now time.Time) (gone, later bool, err error) {
	switch {
	case o.PIIErasedAt != nil:
		return false, false, nil
	case o.Status != contracts.StatusDraft && !o.Status.Terminal(): // with the courier / being verified
		if o.erasureRequestedAt != nil {
			return false, false, nil
		}
		o.erasureRequestedAt = &now
		later = true
	default:
		if err := s.erasePII(tctx, tx, o, now); err != nil {
			return false, false, err
		}
		gone = true
	}
	o.UpdatedAt = now
	return gone, later, s.st.updateOrder(tctx, tx, o)
}
