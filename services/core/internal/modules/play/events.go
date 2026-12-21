package play

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
)

// Published event types (kb/architecture/event-catalog.md §3.13). Voucher codes are bearer secrets:
// events carry voucher ids only; consumers resolve the code through contracts.Vouchers.GetVoucher.
const (
	EventCampaignStarted = "play.campaign.started"
	EventCampaignEnded   = "play.campaign.ended"
	EventGamePlayed      = "play.game.played"
	EventVoucherIssued   = "play.voucher.issued"
	EventVoucherRedeemed = "play.voucher.redeemed"
	EventVoucherReleased = "play.voucher.released"
	EventVoucherExpired  = "play.voucher.expired"
	eventOrderCancelled  = "sales.order.cancelled"
	eventOrderConfirmed  = "sales.order.pending_verification"
	eventOrderAmended    = "sales.order.amended"
	eventContactMerged   = "crm.contact.merged"
	eventContactArchived = "crm.contact.archived"
	subReleaseOnCancel   = "release_on_cancel"
	subSyncDiscount      = "sync_discount"
	subRepointContact    = "repoint_contact"
	subEraseContact      = "erase_contact"
	archiveReasonErasure = "erasure"
	quoteCachePrefix     = "play:quote:"
)

func publishedEvents() []string {
	return []string{EventCampaignStarted, EventCampaignEnded, EventGamePlayed, EventVoucherIssued, EventVoucherRedeemed,
		EventVoucherReleased, EventVoucherExpired}
}

func consumedEvents() []string {
	return []string{eventOrderCancelled, eventOrderConfirmed, eventOrderAmended, eventContactMerged, eventContactArchived}
}

// ---- payloads ----------------------------------------------------------------------------------

// campaignEvent is the payload of play.campaign.started / play.campaign.ended (catalog: campaign_id, kind;
// the rest is additive).
type campaignEvent struct {
	CampaignID  uuid.UUID `json:"campaign_id"`
	Kind        string    `json:"kind"` // "spin" | "scratch"
	GameKind    string    `json:"game_kind"`
	Name        string    `json:"name"`
	PlaysCount  int       `json:"plays_count,omitempty"`
	AwardsCount int       `json:"awards_count,omitempty"`
	SpentMinor  int64     `json:"spent_minor,omitempty"`
	Currency    string    `json:"currency,omitempty"`
}

// gamePlayedEvent is the payload of play.game.played (catalog: play_id, campaign_id, contact_id, prize_id?).
type gamePlayedEvent struct {
	PlayID     uuid.UUID  `json:"play_id"`
	CampaignID uuid.UUID  `json:"campaign_id"`
	ContactID  *uuid.UUID `json:"contact_id"`
	PrizeID    *uuid.UUID `json:"prize_id,omitempty"`
	Outcome    string     `json:"outcome"`
	VoucherID  *uuid.UUID `json:"voucher_id,omitempty"`
	Kind       string     `json:"kind"`
}

// voucherIssuedEvent is the payload of play.voucher.issued.
type voucherIssuedEvent struct {
	VoucherID     uuid.UUID  `json:"voucher_id"`
	CampaignID    uuid.UUID  `json:"campaign_id"`
	ContactID     *uuid.UUID `json:"contact_id"`
	PlayID        *uuid.UUID `json:"play_id,omitempty"`
	PrizeID       *uuid.UUID `json:"prize_id,omitempty"`
	Type          string     `json:"type"`
	ValueMinor    *int64     `json:"value_minor,omitempty"` // amount_off
	PercentBP     *int64     `json:"percent_bp,omitempty"`  // percent_off
	GiftProductID *uuid.UUID `json:"gift_product_id,omitempty"`
	MinOrderMinor int64      `json:"min_order_minor"`
	Currency      string     `json:"currency"`
	ExpiresAt     time.Time  `json:"expires_at"`
}

type voucherRedeemedEvent struct {
	VoucherID     uuid.UUID  `json:"voucher_id"`
	OrderID       uuid.UUID  `json:"order_id"`
	DiscountMinor int64      `json:"discount_minor"` // the last quote; the exact figure is voucher_discount_minor on the sales order events
	Currency      string     `json:"currency"`
	CampaignID    uuid.UUID  `json:"campaign_id"`
	ContactID     *uuid.UUID `json:"contact_id,omitempty"`
}

type voucherReleasedEvent struct {
	VoucherID  uuid.UUID `json:"voucher_id"`
	OrderID    uuid.UUID `json:"order_id"`
	CampaignID uuid.UUID `json:"campaign_id"`
}

type voucherExpiredEvent struct {
	VoucherID  uuid.UUID `json:"voucher_id"`
	CampaignID uuid.UUID `json:"campaign_id"`
}

// publish writes an event to the outbox inside the caller's transaction.
func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ string, subject uuid.UUID, data any) error {
	evt, err := events.New(tenantID, typ, subject.String(), data)
	if err != nil {
		return err
	}
	return s.d.Bus.PublishTx(ctx, tx, evt)
}

func (s *service) voucherIssuedPayload(v Voucher) voucherIssuedEvent {
	p := voucherIssuedEvent{VoucherID: v.ID, CampaignID: v.CampaignID, ContactID: v.ContactID, PlayID: v.PlayID, PrizeID: v.PrizeID,
		Type: v.Type, GiftProductID: v.GiftProductID, MinOrderMinor: v.MinOrderMinor, Currency: v.Currency, ExpiresAt: v.ExpiresAt}
	switch v.Type {
	case PrizeAmountOff:
		p.ValueMinor = ptr(v.Value)
	case PrizePercentOff:
		p.PercentBP = ptr(v.Value)
	}
	return p
}

// ---- subscriptions -----------------------------------------------------------------------------

// Subscriptions implements module.Subscriber. Every handler is idempotent (at-least-once delivery).
func (m *Module) Subscriptions() []events.Subscription {
	return []events.Subscription{
		{Name: subReleaseOnCancel, Types: []string{eventOrderCancelled}, Handler: m.svc.onOrderCancelled},
		{Name: subSyncDiscount, Types: []string{eventOrderConfirmed, eventOrderAmended}, Handler: m.svc.onOrderPriced},
		{Name: subRepointContact, Types: []string{eventContactMerged}, Handler: m.svc.onContactMerged},
		{Name: subEraseContact, Types: []string{eventContactArchived}, Handler: m.svc.onContactArchived},
	}
}

// onOrderCancelled frees every voucher the cancelled order still holds. sales also releases through the
// port at cancel time; this is the safety net for orders cancelled by other paths. Idempotent: a second
// delivery finds nothing redeemed by the order.
func (s *service) onOrderCancelled(ctx context.Context, e events.Event) error {
	var data struct {
		OrderID uuid.UUID `json:"order_id"`
	}
	if err := e.Decode(&data); err != nil || data.OrderID == uuid.Nil {
		return events.Permanent(errBadPayload(e.Type))
	}
	ctx = audit.WithActor(ctx, audit.System("play.release_on_cancel"))
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		now := s.now()
		vs, err := s.st.vouchersByOrder(ctx, tx, data.OrderID, true, now)
		if err != nil {
			return err
		}
		for _, v := range vs {
			if err := s.releaseLocked(ctx, tx, e.TenantID, v, data.OrderID, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// onOrderPriced records the exact discount the order applied (sales.order.pending_verification and
// .amended carry voucher_discount_minor), so cost reports use real numbers instead of quotes.
func (s *service) onOrderPriced(ctx context.Context, e events.Event) error {
	var data struct {
		OrderID              uuid.UUID `json:"order_id"`
		VoucherApplied       bool      `json:"voucher_applied"`
		VoucherDiscountMinor int64     `json:"voucher_discount_minor"`
	}
	if err := e.Decode(&data); err != nil || data.OrderID == uuid.Nil {
		return events.Permanent(errBadPayload(e.Type))
	}
	if !data.VoucherApplied || data.VoucherDiscountMinor < 0 {
		return nil
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		now := s.now()
		vs, err := s.st.vouchersByOrder(ctx, tx, data.OrderID, true, now)
		if err != nil {
			return err
		}
		for _, v := range vs {
			if err := s.st.setVoucherDiscount(ctx, tx, v.ID, data.VoucherDiscountMinor, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// onContactMerged re-points a merged-away contact's links, plays and vouchers to the surviving contact.
func (s *service) onContactMerged(ctx context.Context, e events.Event) error {
	var data struct {
		WinnerID  uuid.UUID   `json:"winner_id"`
		MergedIDs []uuid.UUID `json:"merged_ids"`
	}
	if err := e.Decode(&data); err != nil || data.WinnerID == uuid.Nil {
		return events.Permanent(errBadPayload(e.Type))
	}
	if len(data.MergedIDs) == 0 {
		return nil
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		_, err := s.st.repointContact(ctx, tx, data.MergedIDs, data.WinnerID)
		return err
	})
}

// onContactArchived erases a data subject: only reason "erasure" (a plain archive keeps their vouchers).
func (s *service) onContactArchived(ctx context.Context, e events.Event) error {
	var data struct {
		ContactID uuid.UUID `json:"contact_id"`
		Reason    string    `json:"reason"`
	}
	if err := e.Decode(&data); err != nil || data.ContactID == uuid.Nil {
		return events.Permanent(errBadPayload(e.Type))
	}
	if data.Reason != archiveReasonErasure {
		return nil
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		_, err := s.st.eraseContact(ctx, tx, data.ContactID, s.now())
		return err
	})
}

func errBadPayload(eventType string) error {
	return fmt.Errorf("play: undecodable %s payload", eventType)
}
