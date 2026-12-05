package crm

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
)

// erasurePort implements contracts.ChannelContactErasure (added 2026-12-04 for owletly connect: disconnecting a
// channel deletes the buyer data that came only from it; Shopify customers/redact and shop/redact).
type erasurePort struct{ s *service }

var _ contracts.ChannelContactErasure = erasurePort{}

// maxEraseOrders bounds one call.
const maxEraseOrders = 5000

// EraseChannelContacts erases the contacts whose every known order is in the given set and that have no other
// footprint: created from a marketplace import (source_channel marketplace), no messaging identity, no deal, no
// activity, no notes and no order outside the set. Others are kept (counted). Erasure is Anonymize (idempotent).
func (p erasurePort) EraseChannelContacts(ctx context.Context, tenantID uuid.UUID, in contracts.EraseChannelContactsInput) (contracts.EraseChannelContactsResult, error) {
	s := p.s
	out := contracts.EraseChannelContactsResult{Erased: []uuid.UUID{}}
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return out, err
	}
	if len(in.OrderIDs) == 0 {
		return out, nil
	}
	if len(in.OrderIDs) > maxEraseOrders {
		return out, apperr.Invalid("too many orders", apperr.Field("order_ids", "too_many", "at most 5000 orders per call"))
	}
	var erasable []uuid.UUID
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT c.id,
			       c.merged_into_id IS NULL AND c.anonymized_at IS NULL
			   AND coalesce(c.source_channel, '') = 'marketplace'
			   AND c.notes = ''
			   AND NOT EXISTS (SELECT 1 FROM crm.order_facts f WHERE f.contact_id = c.id AND NOT (f.id = ANY($1)))
			   AND NOT EXISTS (SELECT 1 FROM crm.channel_identities i WHERE i.contact_id = c.id)
			   AND NOT EXISTS (SELECT 1 FROM crm.deals d WHERE d.contact_id = c.id)
			   AND NOT EXISTS (SELECT 1 FROM crm.activities a WHERE a.contact_id = c.id) AS only_channel
			  FROM crm.contacts c
			 WHERE c.id IN (SELECT DISTINCT contact_id FROM crm.order_facts WHERE id = ANY($1))`, in.OrderIDs)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var only bool
			if err := rows.Scan(&id, &only); err != nil {
				return err
			}
			if only {
				erasable = append(erasable, id)
			} else {
				out.Kept++
			}
		}
		return rows.Err()
	}); err != nil {
		return out, err
	}
	for _, id := range erasable {
		if _, err := s.Anonymize(ctx, tenantID, id); err != nil {
			if apperr.IsNotFound(err) {
				continue
			}
			return out, err
		}
		out.Erased = append(out.Erased, id)
	}
	if len(out.Erased) > 0 {
		if err := s.d.Audit.RecordStandalone(ctx, audit.Entry{TenantID: &tenantID, Action: "crm.contacts.channel_erased", Resource: "crm.contact",
			ResourceID: tenantID.String(), After: map[string]any{"erased": len(out.Erased), "kept": out.Kept,
				"reason": strings.TrimSpace(in.Reason)}, Actor: audit.System("crm"), At: s.now()}); err != nil {
			return out, err
		}
	}
	return out, nil
}
