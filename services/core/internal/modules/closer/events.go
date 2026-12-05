package closer

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

func publishedEvents() []string {
	return []string{EvConversationStarted, EvConversationAttributed, EvConversationHandedOff, EvConversationClosed, EvQuoteSent,
		EvBrainDegraded, EvBrainRecovered, EvAccountConnected, EvAccountDisconnected, EvAccountNeedsAttention, EvMetaAPIVersionWarned}
}

func consumedEvents() []string {
	return []string{EvOrderPending, EvOrderReady, EvOrderDispatched, EvOrderDelivered, EvOrderCancelled, EvOrderRefused, EvOrderReturned,
		EvSeasonStarting, EvContactMerged, EvContactArchived, EvVoucherIssued}
}

func (s *service) subscriptions() []events.Subscription {
	return []events.Subscription{
		{Name: "on_order", Types: []string{EvOrderPending, EvOrderDispatched, EvOrderDelivered, EvOrderCancelled, EvOrderRefused,
			EvOrderReturned}, Handler: s.onOrder},
		{Name: "capi_purchase", Types: []string{EvOrderPending, EvOrderReady}, Handler: s.onOrderCAPI},
		{Name: "season_reengage", Types: []string{EvSeasonStarting}, Handler: s.onSeasonStarting},
		{Name: "repoint_contact", Types: []string{EvContactMerged}, Handler: s.onContactMerged},
		{Name: "erase_contact", Types: []string{EvContactArchived}, Handler: s.onContactArchived},
		{Name: "deliver_voucher", Types: []string{EvVoucherIssued}, Handler: s.onVoucherIssued},
	}
}

// orderEvent is the part of sales' common order payload closer reads (event-catalog §3.5).
type orderEvent struct {
	OrderID    uuid.UUID  `json:"order_id"`
	Number     string     `json:"number"`
	Reason     *string    `json:"reason"`
	ContactID  *uuid.UUID `json:"contact_id"`
	Channel    string     `json:"channel"`
	Currency   string     `json:"currency"`
	TotalMinor int64      `json:"total_minor"`
	Courier    *string    `json:"courier"`
	TrackingID *string    `json:"tracking_id"`
	Seeded     bool       `json:"seeded"`
	Lines      []struct {
		ProductID       uuid.UUID  `json:"product_id"`
		ParentProductID *uuid.UUID `json:"parent_product_id"`
		Qty             qty.Qty    `json:"qty"`
	} `json:"lines"`
	ConfirmedAt *time.Time `json:"confirmed_at"`
	CreatedAt   time.Time  `json:"created_at"`
	Snapshot    struct {
		Source contracts.OrderSource `json:"source"`
	} `json:"snapshot"`
}

func orderStatusOf(eventType string) string { return strings.TrimPrefix(eventType, "sales.order.") }

// onOrder keeps the past-buyers table, links orders to their conversation
// (stage ordered) and sends order updates. Idempotent: purchases upsert by
// (order, product), notifications carry the idempotency key notify:<order>:<status>.
func (s *service) onOrder(ctx context.Context, e events.Event) error {
	var d orderEvent
	if err := e.Decode(&d); err != nil {
		return events.Permanent(fmt.Errorf("closer: decode %s: %w", e.Type, err))
	}
	if e.TenantID == uuid.Nil || d.OrderID == uuid.Nil {
		return nil
	}
	tid := e.TenantID
	status := orderStatusOf(e.Type)
	switch status {
	case "pending_verification", "dispatched", "delivered":
		if err := s.recordPurchases(ctx, tid, d, e.OccurredAt); err != nil {
			return err
		}
	case "cancelled", "refused", "returned":
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return s.st.voidPurchases(ctx, tx, d.OrderID) }); err != nil {
			return err
		}
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	conv, linked, err := s.orderConversation(ctx, tid, d)
	if err != nil || conv == nil {
		return err
	}
	if linked && status == "pending_verification" {
		if _, err := s.mutate(ctx, tid, conv.ID, "", func(tx pgx.Tx, c *Conversation) error {
			id := d.OrderID
			c.OrderID = &id
			c.Context.OrderID, c.Context.OrderNumber = &id, d.Number
			c.Context.Cart, c.Context.CheckoutURL, c.Context.CheckoutSentAt, c.Context.CheckoutCartKey = nil, "", nil, ""
			if c.Context.Awaiting == "confirmation" {
				c.Context.Awaiting = ""
			}
			if CanMoveStage(c.Stage, StageOrdered) {
				c.Stage = StageOrdered
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if !cfg.NotifyOrderUpdates || d.Seeded || conv.Sandbox && !linked {
		return nil
	}
	// in-chat orders were already confirmed in the reply; closer's own cancellations too
	if status == "pending_verification" && linked && d.Snapshot.Source.CheckoutLinkID == nil {
		return nil
	}
	if status == "cancelled" && d.Reason != nil && *d.Reason == closerCancelReason {
		return nil
	}
	if status == "refused" || status == "returned" {
		return nil
	}
	lang := ReplyLanguage(conv.Language, conv.Language, cfg.ReplyLanguages, cfg.DefaultLanguage)
	text := orderNotification(lang, status, d.Number, d.TotalMinor, d.Currency, deref(d.Courier), deref(d.TrackingID))
	if text == "" {
		return nil
	}
	ob := outbound{ConvID: conv.ID, Sender: SenderSystem, Body: text, Purpose: contracts.PurposeTransactional, TextProvider: "closer",
		IdempotencyKey: "notify:" + d.OrderID.String() + ":" + status, OrderUpdate: true}
	if cfg.OrderUpdateTemplate != "" {
		ob.Template, ob.TemplateLang, ob.TemplateParams = cfg.OrderUpdateTemplate, cfg.WhatsAppTemplateLanguage, []string{text}
	}
	_, err = s.deliver(ctx, tid, cfg, ob)
	return notifyErr(s, err, "order", d.OrderID)
}

// notifyErr decides whether a notification failure is retried: window / identity problems are final.
func notifyErr(s *service, err error, what string, id uuid.UUID) error {
	if err == nil {
		return nil
	}
	if apperr.HasCode(err, "outside_messaging_window") || apperr.HasCode(err, "no_channel_identity") ||
		apperr.HasCode(err, "no_marketing_consent") || apperr.IsNotFound(err) {
		s.d.Log.Info("closer: notification not sent", "what", what, "id", id, "reason", apperr.From(err).Code)
		return nil
	}
	var ae *apperr.Error
	if errors.As(err, &ae) && ae.Status() < 500 { // provider rejected: final
		s.d.Log.Warn("closer: notification rejected", "what", what, "id", id, "err", err)
		return nil
	}
	return err
}

// orderConversation finds the conversation an order belongs to: the source
// conversation (linked=true), else the contact's latest thread on the order's channel.
func (s *service) orderConversation(ctx context.Context, tid uuid.UUID, d orderEvent) (*Conversation, bool, error) {
	var out *Conversation
	linked := false
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		if cid, err := uuid.Parse(d.Snapshot.Source.ConversationID); err == nil {
			c, err := s.st.getConversation(ctx, tx, cid, false)
			if err == nil {
				out, linked = &c, true
				return nil
			}
			if !apperr.IsNotFound(err) {
				return err
			}
		}
		if d.ContactID == nil || !ValidChannel(d.Channel) {
			return nil
		}
		cs, err := s.st.contactConversations(ctx, tx, *d.ContactID, d.Channel, false)
		if err != nil || len(cs) == 0 {
			return err
		}
		out = &cs[0]
		return nil
	})
	return out, linked, err
}

// recordPurchases upserts one purchase row per order line (category resolved through the catalog).
func (s *service) recordPurchases(ctx context.Context, tid uuid.UUID, d orderEvent, at time.Time) error {
	if d.ContactID == nil || len(d.Lines) == 0 {
		return nil
	}
	cat, _ := s.catalog()
	type catInfo struct {
		id     *uuid.UUID
		name   string
		parent *uuid.UUID
	}
	cache := map[uuid.UUID]catInfo{}
	category := func(id uuid.UUID) catInfo {
		if c, ok := cache[id]; ok || cat == nil {
			return c
		}
		p, err := cat.GetProduct(ctx, tid, id)
		c := catInfo{}
		if err == nil {
			c = catInfo{p.CategoryID, p.Category, p.ParentID}
			if c.id == nil && c.name == "" && p.ParentID != nil {
				if tpl, err := cat.GetProduct(ctx, tid, *p.ParentID); err == nil {
					c.id, c.name = tpl.CategoryID, tpl.Category
				}
			}
		}
		cache[id] = c
		return c
	}
	ordered := at
	if d.ConfirmedAt != nil {
		ordered = *d.ConfirmedAt
	} else if !d.CreatedAt.IsZero() {
		ordered = d.CreatedAt
	}
	var rows []Purchase
	for _, l := range d.Lines {
		ci := category(l.ProductID)
		parent := l.ParentProductID
		if parent == nil {
			parent = ci.parent // a variant line without parent_product_id: remember its template
		}
		rows = append(rows, Purchase{ID: ids.New(), ContactID: *d.ContactID, OrderID: d.OrderID, ProductID: l.ProductID,
			ParentProductID: parent, CategoryID: ci.id, Category: ci.name, OrderedAt: ordered})
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		for _, p := range rows {
			if err := s.st.upsertPurchase(ctx, tx, tid, p); err != nil {
				return err
			}
		}
		return nil
	})
}

// seasonStarting is stock.season.starting (stock jobs.go seasonStartingEvent).
type seasonStarting struct {
	ProductID      uuid.UUID  `json:"product_id"`
	SKU            string     `json:"sku"`
	CategoryID     *uuid.UUID `json:"category_id"`
	SeasonStartsOn string     `json:"season_starts_on"`
}

// onSeasonStarting drafts a re-engagement broadcast to past buyers of the product's category (merchant reviews and sends).
func (s *service) onSeasonStarting(ctx context.Context, e events.Event) error {
	var d seasonStarting
	if err := e.Decode(&d); err != nil || d.ProductID == uuid.Nil {
		return events.Permanent(fmt.Errorf("closer: decode %s: %v", e.Type, err))
	}
	tid := e.TenantID
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	if !cfg.ReengageOnSeasonStart || !s.d.Flags.Enabled(ctx, tid, FlagBroadcasts) {
		return nil
	}
	_, _, err = s.seasonDraft(ctx, tid, cfg, d)
	return err
}

func (s *service) seasonDraft(ctx context.Context, tid uuid.UUID, cfg Settings, d seasonStarting) (Broadcast, bool, error) {
	name := d.SKU
	categoryID := d.CategoryID
	var category string
	if cat, err := s.catalog(); err == nil {
		if p, err := cat.GetProduct(ctx, tid, d.ProductID); err == nil {
			name = p.Name
			if categoryID == nil {
				categoryID = p.CategoryID
			}
			category = p.Category
		}
	}
	aud := Audience{Kind: AudiencePastBuyers, CategoryID: categoryID, Category: category}
	if categoryID == nil && category == "" {
		pid := d.ProductID
		aud.ProductID = &pid
	}
	b := Broadcast{ID: ids.New(), Name: truncate(fmt.Sprintf("Season start: %s (%s)", name, d.SeasonStartsOn), 160), Audience: aud,
		Channel: "any", TemplateName: cfg.SeasonBroadcastTemplate, TemplateLanguage: cfg.WhatsAppTemplateLanguage,
		TemplateParams: []string{name, d.SeasonStartsOn}, Body: seasonBroadcastBody(cfg.DefaultLanguage, name, d.SeasonStartsOn),
		Status: BroadcastDraft, Source: "season_start", CreatedBy: "system:closer", CreatedAt: s.now()}
	ref := "season:" + d.ProductID.String() + ":" + d.SeasonStartsOn
	b.SourceRef = &ref
	created := false
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		created, err = s.st.insertBroadcast(ctx, tx, tid, b, true)
		return err
	})
	return b, created, err
}

type mergedEvent struct {
	WinnerID  uuid.UUID   `json:"winner_id"`
	MergedIDs []uuid.UUID `json:"merged_ids"`
}

func (s *service) onContactMerged(ctx context.Context, e events.Event) error {
	var d mergedEvent
	if err := e.Decode(&d); err != nil || d.WinnerID == uuid.Nil {
		return events.Permanent(fmt.Errorf("closer: decode %s: %v", e.Type, err))
	}
	if len(d.MergedIDs) == 0 {
		return nil
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		_, err := s.st.repointContact(ctx, tx, d.WinnerID, d.MergedIDs)
		return err
	})
}

func (s *service) onContactArchived(ctx context.Context, e events.Event) error {
	var d struct {
		ContactID uuid.UUID `json:"contact_id"`
		Reason    string    `json:"reason"`
	}
	if err := e.Decode(&d); err != nil || d.ContactID == uuid.Nil {
		return events.Permanent(fmt.Errorf("closer: decode %s: %v", e.Type, err))
	}
	if d.Reason != "erasure" {
		return nil
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		n, err := s.st.eraseContact(ctx, tx, d.ContactID)
		if err != nil {
			return err
		}
		return s.audit(ctx, tx, "closer.contact.erased", "closer.contact", d.ContactID.String(), nil, map[string]any{"messages": n})
	})
}

func (s *service) onVoucherIssued(ctx context.Context, e events.Event) error {
	var d struct {
		VoucherID uuid.UUID  `json:"voucher_id"`
		ContactID *uuid.UUID `json:"contact_id"`
	}
	if err := e.Decode(&d); err != nil || d.VoucherID == uuid.Nil {
		return events.Permanent(fmt.Errorf("closer: decode %s: %v", e.Type, err))
	}
	if d.ContactID == nil {
		return nil
	}
	tid := e.TenantID
	cfg, err := s.settings(ctx, tid)
	if err != nil || !cfg.DeliverVouchers {
		return err
	}
	vp, ok := s.vouchers()
	if !ok {
		return nil
	}
	v, err := vp.GetVoucher(ctx, tid, d.VoucherID)
	if err != nil {
		if errors.Is(err, contracts.ErrVoucherNotFound) || apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if v.Status != contracts.VoucherStatusActive {
		return nil
	}
	lang := cfg.DefaultLanguage
	value := voucherValue(v)
	text := voucherNotification(lang, firstNonEmpty(v.DisplayCode, v.Code), value, v.ExpiresAt.Format("2006-01-02"))
	_, err = s.sendToContact(ctx, tid, *d.ContactID, "", contracts.Message{Text: text, Purpose: contracts.PurposeTransactional,
		IdempotencyKey: "voucher:" + d.VoucherID.String()})
	return notifyErr(s, err, "voucher", d.VoucherID)
}

func voucherValue(v contracts.VoucherInfo) string {
	switch v.Type {
	case contracts.VoucherPercentOff:
		return fmt.Sprintf("%d%% off", v.Value/100)
	case contracts.VoucherAmountOff:
		return formatMoney(v.Value, v.MinOrder.Currency) + " off"
	case contracts.VoucherFreeDelivery:
		return "free delivery"
	case contracts.VoucherGiftProduct:
		return "a gift"
	}
	return "a voucher"
}
