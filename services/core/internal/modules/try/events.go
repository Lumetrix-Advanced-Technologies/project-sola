package try

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
)

// Published event types (kb/architecture/event-catalog.md §3.12). Payloads carry ids and codes only: never a
// URL with a signature, a token or a name (event-catalog §2.5). Per-visit analytics are NOT events (§5: high
// volume); only the rare, valuable facts are: an asset going live or dead, a link being issued, a visit that
// ended in an order.
const (
	EventAssetPublished   = "try.asset.published"
	EventAssetFailed      = "try.asset.failed"
	EventShareLinkCreated = "try.share_link.created"
	EventSessionConverted = "try.session.converted"
)

// Consumed event types.
const (
	eventProductArchived = "stock.product.archived"
	eventLinkCompleted   = "checkout.link.completed"
	eventContactMerged   = "crm.contact.merged"
	eventContactArchived = "crm.contact.archived"

	subRevokeOnArchive = "revoke_links_on_product_archived"
	subMarkConverted   = "mark_session_converted"
	subRepointContact  = "repoint_contact"
	subEraseContact    = "erase_contact"

	archiveReasonErasure = "erasure"
	outcomeOrderCreated  = "order_created"
	outcomeOrderUpdated  = "order_updated"
)

func publishedEvents() []string {
	return []string{EventAssetPublished, EventAssetFailed, EventShareLinkCreated, EventSessionConverted}
}

func consumedEvents() []string {
	return []string{eventProductArchived, eventLinkCompleted, eventContactMerged, eventContactArchived}
}

// ---- payloads ----------------------------------------------------------------------------------------------

// assetPublishedEvent is the payload of try.asset.published (catalog: asset_id, product_id, kind; the rest is additive).
type assetPublishedEvent struct {
	AssetID   uuid.UUID `json:"asset_id"`
	ProductID uuid.UUID `json:"product_id"`
	Kind      string    `json:"kind"`
	SizeBytes *int64    `json:"size_bytes,omitempty"`
}

// assetFailedEvent is the payload of try.asset.failed (catalog: asset_id, product_id, reason).
type assetFailedEvent struct {
	AssetID   uuid.UUID `json:"asset_id"`
	ProductID uuid.UUID `json:"product_id"`
	Kind      string    `json:"kind"`
	Reason    string    `json:"reason"`
	Detail    string    `json:"detail,omitempty"`
}

type shareLinkCreatedEvent struct {
	LinkID    uuid.UUID  `json:"link_id"`
	ProductID uuid.UUID  `json:"product_id"`
	ContactID *uuid.UUID `json:"contact_id,omitempty"`
	Channel   string     `json:"channel"`
	ExpiresAt time.Time  `json:"expires_at"`
}

type sessionConvertedEvent struct {
	SessionID  uuid.UUID  `json:"session_id"`
	LinkID     uuid.UUID  `json:"link_id"`
	ProductID  uuid.UUID  `json:"product_id"`
	ContactID  *uuid.UUID `json:"contact_id,omitempty"`
	OrderID    *uuid.UUID `json:"order_id,omitempty"`
	Device     string     `json:"device"`
	ARLaunched bool       `json:"ar_launched"`
}

// publish writes an event to the outbox inside the caller's transaction.
func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ string, subject uuid.UUID, data any) error {
	evt, err := events.New(tenantID, typ, subject.String(), data)
	if err != nil {
		return err
	}
	return s.d.Bus.PublishTx(ctx, tx, evt)
}

// auditTx records a staff / system mutation inside the business transaction.
func (s *service) auditTx(ctx context.Context, tx pgx.Tx, action, resource string, id uuid.UUID, before, after any) error {
	return s.d.Audit.Record(ctx, tx, audit.Entry{Action: action, Resource: resource, ResourceID: id.String(), Before: before, After: after})
}

func errBadPayload(eventType string) error {
	return fmt.Errorf("try: undecodable %s payload", eventType)
}

// ---- consumers ---------------------------------------------------------------------------------------------

// onProductArchived revokes the working links of a product that left the catalog: a customer must not be
// offered a product the shop no longer sells. Idempotent (already revoked links are untouched).
func (s *service) onProductArchived(ctx context.Context, e events.Event) error {
	var p struct {
		ProductID uuid.UUID `json:"product_id"`
	}
	if err := e.Decode(&p); err != nil || p.ProductID == uuid.Nil {
		return events.Permanent(errBadPayload(e.Type))
	}
	ctx = audit.WithActor(ctx, audit.System("try.product_archived"))
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		n, err := s.st.revokeByProduct(ctx, tx, p.ProductID, "product_archived", s.now())
		if err != nil || n == 0 {
			return err
		}
		return s.auditTx(ctx, tx, "try.share_link.revoke", "try.share_link", p.ProductID, nil,
			map[string]any{"product_id": p.ProductID, "revoked": n, "reason": "product_archived"})
	})
}

// onLinkCompleted attributes an order to the try visit whose cart link produced it. checkout echoes the
// link's conversation_id on checkout.link.completed (D-122); try issues cart links with a "try:<link>[:<session>]"
// reference, so every other completion is ignored here. The session flips to converted at most once, so a
// redelivered event (or a second order from the same link) changes nothing.
func (s *service) onLinkCompleted(ctx context.Context, e events.Event) error {
	var p struct {
		ConversationID string     `json:"conversation_id"`
		OrderID        *uuid.UUID `json:"order_id"`
		Outcome        string     `json:"outcome"`
	}
	if err := e.Decode(&p); err != nil {
		return events.Permanent(errBadPayload(e.Type))
	}
	linkID, sessionID, ok := parseConversationRef(p.ConversationID)
	if !ok {
		return nil // not a try cart link
	}
	if p.Outcome != "" && p.Outcome != outcomeOrderCreated && p.Outcome != outcomeOrderUpdated {
		return nil // an advance-fee payment is not a purchase of the viewed product
	}
	ctx = audit.WithActor(ctx, audit.System("try.conversion"))
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		sess, found, err := s.st.conversionCandidate(ctx, tx, linkID, sessionID)
		if err != nil || !found {
			return err
		}
		now := s.now()
		if err := s.st.markConverted(ctx, tx, sess.ID, now); err != nil {
			return err
		}
		link, err := s.st.getLink(ctx, tx, linkID, false)
		var contact *uuid.UUID
		if err == nil {
			contact = link.ContactID
		}
		s.converted.WithLabelValues(sess.Device).Inc()
		return s.publish(ctx, tx, e.TenantID, EventSessionConverted, sess.ID, sessionConvertedEvent{SessionID: sess.ID, LinkID: sess.LinkID,
			ProductID: sess.ProductID, ContactID: contact, OrderID: p.OrderID, Device: sess.Device, ARLaunched: sess.ARLaunched})
	})
}

// onContactMerged re-points the links of merged-away contacts to the surviving contact.
func (s *service) onContactMerged(ctx context.Context, e events.Event) error {
	var p struct {
		WinnerID  uuid.UUID   `json:"winner_id"`
		MergedIDs []uuid.UUID `json:"merged_ids"`
	}
	if err := e.Decode(&p); err != nil || p.WinnerID == uuid.Nil {
		return events.Permanent(errBadPayload(e.Type))
	}
	if len(p.MergedIDs) == 0 {
		return nil
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		_, err := s.st.repointContact(ctx, tx, p.MergedIDs, p.WinnerID, s.now())
		return err
	})
}

// onContactArchived erases a data subject (reason "erasure" only; a plain archive keeps their links).
func (s *service) onContactArchived(ctx context.Context, e events.Event) error {
	var p struct {
		ContactID uuid.UUID `json:"contact_id"`
		Reason    string    `json:"reason"`
	}
	if err := e.Decode(&p); err != nil || p.ContactID == uuid.Nil {
		return events.Permanent(errBadPayload(e.Type))
	}
	if p.Reason != archiveReasonErasure {
		return nil
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		_, err := s.st.eraseContact(ctx, tx, p.ContactID, s.now())
		return err
	})
}
