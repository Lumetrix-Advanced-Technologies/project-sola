package crm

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
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Subscriptions (durable consumers crm__<name>). Every handler is idempotent
// and commutative (event-catalog §2.9–2.10): order facts merge by status rank
// and occurred_at, risk keeps the newest assessment, timeline rows and
// automated deals/tasks carry unique dedupe keys derived from the event id.
func (m *Module) subscriptions() []events.Subscription {
	s := m.svc
	return []events.Subscription{
		{Name: "order_stats", Types: []string{EvSalesOrderAll}, Handler: s.onOrderEvent},
		{Name: "return_activity", Types: []string{EvSalesReturnAll}, Handler: s.onReturnEvent},
		{Name: "risk_tag", Types: []string{EvShieldAssessment}, Handler: s.onAssessment},
		{Name: "conversation_activity", Types: []string{EvConversationStarted, EvConversationHandedOff}, Handler: s.onConversation},
		{Name: "quote_activity", Types: []string{EvSalesQuoteAll}, Handler: s.onQuote},
		{Name: "provision_tenant", Types: []string{EvIdentityTenantCreated, EvOpsTenantCreated}, Handler: s.onTenantCreated},
	}
}

func (s *service) count(typ, result string) { s.consumed.WithLabelValues(typ, result).Inc() }

// ---------------------------------------------------------------------------
// sales.order.* → order facts, stats, lifecycle, timeline
// ---------------------------------------------------------------------------

// orderEventData is the subset of the sales OrderEvent payload crm reads
// (event-catalog §3.5; unknown fields are ignored).
type orderEventData struct {
	OrderID         uuid.UUID  `json:"order_id"`
	Number          string     `json:"number"`
	ToStatus        string     `json:"to_status"`
	Status          string     `json:"status"`
	ContactID       *uuid.UUID `json:"contact_id"`
	Channel         string     `json:"channel"`
	PhoneHMAC       *string    `json:"phone_hmac"`
	Currency        string     `json:"currency"`
	TotalMinor      *int64     `json:"total_minor"`
	TotalAfterMinor *int64     `json:"total_after_minor"`
	ConfirmedAt     *time.Time `json:"confirmed_at"`
	CreatedAt       *time.Time `json:"created_at"`
	DeliveredAt     *time.Time `json:"delivered_at"`
	RefusalReason   *string    `json:"refusal_reason"`
}

// orderObservation turns an order event into an order-fact observation.
// ok=false means the event carries nothing crm tracks.
func orderObservation(e events.Event, d orderEventData) (orderFact, bool) {
	suffix := strings.TrimPrefix(e.Type, salesOrderPrefix)
	var st contracts.OrderStatus
	switch {
	case contracts.OrderStatus(suffix).Valid():
		st = contracts.OrderStatus(suffix)
	case suffix == "created":
		st = contracts.StatusDraft
	case contracts.OrderStatus(d.ToStatus).Valid():
		st = contracts.OrderStatus(d.ToStatus)
	case contracts.OrderStatus(d.Status).Valid():
		st = contracts.OrderStatus(d.Status)
	}
	at := e.OccurredAt.UTC()
	f := orderFact{OrderID: d.OrderID, Number: strings.TrimSpace(d.Number), Status: st, StatusAt: at, Channel: d.Channel, Source: "sales"}
	if cur, ok := validCurrency(d.Currency); ok {
		f.Currency = cur
	}
	switch {
	case suffix == "amended" && d.TotalAfterMinor != nil:
		f.HasTotal, f.TotalMinor = true, *d.TotalAfterMinor
	case d.TotalMinor != nil:
		f.HasTotal, f.TotalMinor = true, *d.TotalMinor
	}
	f.TotalAt = at
	if st != "" && st != contracts.StatusDraft {
		switch {
		case d.ConfirmedAt != nil:
			f.PlacedAt = utcPtr(d.ConfirmedAt)
		case d.CreatedAt != nil:
			f.PlacedAt = utcPtr(d.CreatedAt)
		default:
			f.PlacedAt = &at
		}
	}
	if st == contracts.StatusDelivered {
		if d.DeliveredAt != nil {
			f.DeliveredAt = utcPtr(d.DeliveredAt)
		} else {
			f.DeliveredAt = &at
		}
	}
	return f, d.OrderID != uuid.Nil && (st != "" || f.HasTotal)
}

// orderTimeline returns the timeline entry for an order status (ok=false:
// not worth a timeline row).
func orderTimeline(st contracts.OrderStatus, number string, total int64, cur string) (string, string, bool) {
	label := "Order"
	if number != "" {
		label += " " + number
	}
	amt := ""
	if cur != "" {
		amt = " (" + money.New(total, cur).Format() + ")"
	}
	switch st {
	case contracts.StatusPendingVerification:
		return "order.placed", label + " placed" + amt, true
	case contracts.StatusDispatched:
		return "order.dispatched", label + " dispatched", true
	case contracts.StatusDelivered:
		return "order.delivered", label + " delivered" + amt, true
	case contracts.StatusRefused:
		return "order.refused", label + " refused at the door", true
	case contracts.StatusReturned:
		return "order.returned", label + " returned", true
	case contracts.StatusCancelled:
		return "order.cancelled", label + " cancelled", true
	}
	return "", "", false
}

// resolveOrderContact maps an order payload to a live crm contact: the
// payload contact (following merges), else the phone_hmac, else the
// contact already on the fact. uuid.Nil = unknown to crm.
func (s *service) resolveOrderContact(ctx context.Context, tx pgx.Tx, d orderEventData, cur *orderFact) (uuid.UUID, error) {
	if d.ContactID != nil && *d.ContactID != uuid.Nil {
		id, err := s.st.resolveContactID(ctx, tx, *d.ContactID)
		if err == nil {
			return id, nil
		}
		if !apperr.IsNotFound(err) {
			return uuid.Nil, err
		}
	}
	if d.PhoneHMAC != nil && *d.PhoneHMAC != "" {
		c, err := s.st.contactByHMAC(ctx, tx, *d.PhoneHMAC)
		if err == nil {
			return c.ID, nil
		}
		if !apperr.IsNotFound(err) {
			return uuid.Nil, err
		}
	}
	if cur != nil {
		return s.st.resolveContactID(ctx, tx, cur.ContactID)
	}
	return uuid.Nil, nil
}

func (s *service) onOrderEvent(ctx context.Context, e events.Event) error {
	var d orderEventData
	if err := e.Decode(&d); err != nil {
		s.count(e.Type, "bad_payload")
		return events.Permanent(fmt.Errorf("crm: decode %s: %w", e.Type, err))
	}
	obs, ok := orderObservation(e, d)
	if !ok || e.TenantID == uuid.Nil {
		s.count(e.Type, "ignored")
		return nil
	}
	result := "applied"
	err := s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		if err := s.st.lockKey(ctx, tx, "crm:order:"+obs.OrderID.String()); err != nil {
			return err
		}
		cur, err := s.st.orderFact(ctx, tx, obs.OrderID, true)
		if err != nil {
			return err
		}
		contactID, err := s.resolveOrderContact(ctx, tx, d, cur)
		if err != nil {
			return err
		}
		if contactID == uuid.Nil {
			result = "no_contact"
			return nil
		}
		obs.ContactID = contactID
		next, changed := mergeOrderFact(cur, obs)
		next.ContactID = contactID
		now := s.now()
		touched := []uuid.UUID{contactID}
		if changed || cur == nil {
			if err := s.st.writeOrderFact(ctx, tx, e.TenantID, next, cur != nil, now); err != nil {
				return err
			}
		}
		if cur != nil && cur.ContactID != contactID {
			if err := s.st.setOrderFactContact(ctx, tx, obs.OrderID, contactID, now); err != nil {
				return err
			}
			if old, err := s.st.resolveContactID(ctx, tx, cur.ContactID); err == nil && old != contactID {
				touched = append(touched, old)
			}
		}
		if !changed && cur != nil && cur.ContactID == contactID {
			result = "unchanged"
		}
		if kind, summary, ok := orderTimeline(obs.Status, next.Number, next.TotalMinor, next.Currency); ok {
			if err := s.timeline(ctx, tx, e.TenantID, contactID, kind, summary,
				map[string]any{"order_id": obs.OrderID, "number": next.Number, "status": obs.Status, "total_minor": next.TotalMinor,
					"currency": next.Currency}, e.OccurredAt.UTC(), "order:"+obs.OrderID.String()+":"+kind); err != nil { // one row per order status, whatever the event id
				return err
			}
		}
		return s.recomputeAndAnnounce(ctx, tx, e.TenantID, touched, now, e.ID.String())
	})
	if err != nil {
		s.count(e.Type, "error")
		return err
	}
	s.count(e.Type, result)
	return nil
}

// returnEventData is the part of sales.return.* crm reads.
type returnEventData struct {
	ReturnID    uuid.UUID  `json:"return_id"`
	Number      string     `json:"number"`
	OrderID     uuid.UUID  `json:"order_id"`
	OrderNumber string     `json:"order_number"`
	RefundMinor int64      `json:"refund_minor"`
	Currency    string     `json:"currency"`
	ContactID   *uuid.UUID `json:"contact_id"`
	Reason      string     `json:"reason"`
}

// onReturnEvent puts customer returns on the contact's timeline and, for sales.return.refunded, takes the
// refund off the contact's lifetime value (crm.order_refunds; one row per return, replays are no-ops).
func (s *service) onReturnEvent(ctx context.Context, e events.Event) error {
	var d returnEventData
	if err := e.Decode(&d); err != nil {
		s.count(e.Type, "bad_payload")
		return events.Permanent(fmt.Errorf("crm: decode %s: %w", e.Type, err))
	}
	state := strings.TrimPrefix(e.Type, "sales.return.")
	if d.ReturnID == uuid.Nil || d.OrderID == uuid.Nil || e.TenantID == uuid.Nil {
		s.count(e.Type, "ignored")
		return nil
	}
	result := "applied"
	err := s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		cur, err := s.st.orderFact(ctx, tx, d.OrderID, false)
		if err != nil {
			return err
		}
		contactID := uuid.Nil
		switch {
		case cur != nil:
			contactID = cur.ContactID
		case d.ContactID != nil:
			contactID = *d.ContactID
		}
		if contactID == uuid.Nil {
			result = "no_contact"
			return nil
		}
		if contactID, err = s.st.resolveContactID(ctx, tx, contactID); err != nil {
			if apperr.IsNotFound(err) {
				result = "no_contact"
				return nil
			}
			return err
		}
		cur3, ok := validCurrency(d.Currency)
		if !ok {
			cur3 = "BDT"
		}
		kind, summary, ok := returnTimeline(state, d.Number, d.OrderNumber, d.RefundMinor, cur3)
		if !ok {
			result = "ignored"
			return nil
		}
		data := map[string]any{"return_id": d.ReturnID, "number": d.Number, "order_id": d.OrderID, "order_number": d.OrderNumber,
			"state": state, "refund_minor": d.RefundMinor, "currency": cur3}
		if d.Reason != "" {
			data["reason"] = d.Reason
		}
		if err := s.timeline(ctx, tx, e.TenantID, contactID, kind, summary, data, e.OccurredAt.UTC(),
			"return:"+d.ReturnID.String()+":"+kind); err != nil {
			return err
		}
		if state != "refunded" || d.RefundMinor <= 0 {
			return nil
		}
		if _, err := tx.Exec(ctx, `INSERT INTO crm.order_refunds (id, tenant_id, order_id, refund_minor, currency, refunded_at, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (id) DO NOTHING`, d.ReturnID, e.TenantID, d.OrderID, d.RefundMinor, cur3,
			e.OccurredAt.UTC(), s.now()); err != nil {
			return err
		}
		return s.recomputeAndAnnounce(ctx, tx, e.TenantID, []uuid.UUID{contactID}, s.now(), e.ID.String())
	})
	if err != nil {
		s.count(e.Type, "error")
		return err
	}
	s.count(e.Type, result)
	return nil
}

// returnTimeline is the timeline row of a return state (merchant wording).
func returnTimeline(state, number, orderNumber string, refund int64, cur string) (string, string, bool) {
	ret := "Return"
	if number != "" {
		ret += " " + number
	}
	of := ""
	if orderNumber != "" {
		of = " for order " + orderNumber
	}
	switch state {
	case "requested":
		return "return.requested", ret + " requested" + of, true
	case "received":
		return "return.received", ret + " received back" + of, true
	case "refunded":
		return "return.refunded", "Refunded " + money.New(refund, cur).Format() + of, true
	case "rejected":
		return "return.rejected", ret + " rejected" + of, true
	}
	return "", "", false
}

// recomputeAndAnnounce rebuilds stats for ids and publishes crm.contact.updated
// (changed_fields ["lifecycle"]) plus a timeline row for each promotion.
func (s *service) recomputeAndAnnounce(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, ids []uuid.UUID, now time.Time, dedupe string) error {
	_, changes, err := s.st.recomputeStats(ctx, tx, ids, now)
	if err != nil {
		return err
	}
	return s.announceLifecycle(ctx, tx, tenantID, changes, now, dedupe)
}

func (s *service) announceLifecycle(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, changes []lifecycleChange, now time.Time, dedupe string) error {
	for _, ch := range changes {
		if _, err := s.publish(ctx, tx, tenantID, EventContactUpdated, ch.ContactID.String(),
			contactUpdatedData{ContactID: ch.ContactID, ChangedFields: []string{"lifecycle"}}); err != nil {
			return err
		}
		key := ""
		if dedupe != "" {
			key = dedupe + ":lifecycle:" + ch.ContactID.String()
		}
		if err := s.timeline(ctx, tx, tenantID, ch.ContactID, "lifecycle.changed",
			fmt.Sprintf("Became a %s (was %s)", ch.To, ch.From), map[string]any{"from": ch.From, "to": ch.To}, now, key); err != nil {
			return err
		}
	}
	return nil
}

// RecomputeStats rebuilds every contact's stats from the order facts (ops
// action crm.recompute_stats; also repairs drift after manual DB fixes).
func (s *service) RecomputeStats(ctx context.Context, tenantID uuid.UUID) (map[string]any, error) {
	var n int
	var promoted int
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		now := s.now()
		var changes []lifecycleChange
		var err error
		n, changes, err = s.st.recomputeStats(ctx, tx, nil, now)
		if err != nil {
			return err
		}
		promoted = len(changes)
		return s.announceLifecycle(ctx, tx, tenantID, changes, now, "")
	})
	return map[string]any{"contacts_updated": n, "lifecycle_changes": promoted}, err
}

// ---------------------------------------------------------------------------
// shield.assessment.completed → latest risk + "risk:high" tag
// ---------------------------------------------------------------------------

type assessmentData struct {
	AssessmentID  uuid.UUID  `json:"assessment_id"`
	OrderID       uuid.UUID  `json:"order_id"`
	ContactID     *uuid.UUID `json:"contact_id"` // optional (additive extension; not in catalog v1)
	Score         int        `json:"score"`
	Decision      string     `json:"decision"`
	DecisionBasis string     `json:"decision_basis"`
}

// errAssessmentEarly is retried: the order fact (or the Orders port) that maps
// the order to a contact is not there yet.
var errAssessmentEarly = errors.New("crm: order of the assessment not known yet")

// riskTags returns the tag set after an assessment with score.
func riskTags(tags []string, score int, cfg Settings) []string {
	if !cfg.RiskTagging {
		return tags
	}
	if score >= cfg.RiskTagMinScore {
		return unionTags(tags, []string{TagRiskHigh})
	}
	return withoutTags(tags, []string{TagRiskHigh})
}

func (s *service) onAssessment(ctx context.Context, e events.Event) error {
	var d assessmentData
	if err := e.Decode(&d); err != nil || (d.OrderID == uuid.Nil && d.ContactID == nil) {
		s.count(e.Type, "bad_payload")
		return events.Permanent(fmt.Errorf("crm: decode %s: %v", e.Type, err))
	}
	if e.TenantID == uuid.Nil {
		s.count(e.Type, "ignored")
		return nil
	}
	score := min(max(d.Score, 0), 100)
	cfg := s.settings(ctx, e.TenantID)

	// 1. resolve the contact: payload → crm's order facts → Orders port.
	var contactID uuid.UUID
	err := s.d.DB.InTenantReadTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		if d.ContactID != nil {
			if id, err := s.st.resolveContactID(ctx, tx, *d.ContactID); err == nil {
				contactID = id
				return nil
			}
		}
		f, err := s.st.orderFact(ctx, tx, d.OrderID, false)
		if err != nil || f == nil {
			return err
		}
		contactID, err = s.st.resolveContactID(ctx, tx, f.ContactID)
		return err
	})
	if err != nil {
		s.count(e.Type, "error")
		return err
	}
	if contactID == uuid.Nil {
		orders, perr := ports.Get[contracts.Orders](s.d.Ports)
		if perr != nil {
			s.count(e.Type, "retry")
			return errAssessmentEarly
		}
		snap, oerr := orders.GetOrder(ctx, e.TenantID, d.OrderID)
		switch {
		case apperr.IsNotFound(oerr):
			s.count(e.Type, "no_contact")
			return nil
		case oerr != nil:
			s.count(e.Type, "error")
			return oerr
		case snap.ContactID == nil:
			s.count(e.Type, "no_contact")
			return nil
		}
		err := s.d.DB.InTenantReadTx(ctx, e.TenantID, func(tx pgx.Tx) error {
			id, err := s.st.resolveContactID(ctx, tx, *snap.ContactID)
			if apperr.IsNotFound(err) {
				return nil
			}
			contactID = id
			return err
		})
		if err != nil {
			s.count(e.Type, "error")
			return err
		}
		if contactID == uuid.Nil {
			s.count(e.Type, "no_contact")
			return nil
		}
	}

	// 2. apply (newest assessment wins).
	result := "applied"
	at := e.OccurredAt.UTC()
	err = s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		c, err := s.st.contactByID(ctx, tx, contactID, true)
		if err != nil {
			return err
		}
		if c.AnonymizedAt != nil {
			result = "erased"
			return nil
		}
		now := s.now()
		summary := fmt.Sprintf("Shield risk %d/100 → %s", score, strings.ReplaceAll(d.Decision, "_", " "))
		if err := s.timeline(ctx, tx, e.TenantID, c.ID, "risk.assessed", summary,
			map[string]any{"assessment_id": d.AssessmentID, "order_id": d.OrderID, "score": score, "decision": d.Decision,
				"decision_basis": d.DecisionBasis}, at, e.ID.String()+":risk.assessed"); err != nil {
			return err
		}
		if c.Risk != nil && !at.After(c.Risk.AssessedAt) {
			result = "stale"
			return nil
		}
		tags := riskTags(c.Tags, score, cfg)
		if err := s.st.setRisk(ctx, tx, c.ID, score, d.Decision, at, tags, now); err != nil {
			return err
		}
		if !equalStrings(tags, c.Tags) {
			if _, err := s.publish(ctx, tx, e.TenantID, EventContactUpdated, c.ID.String(),
				contactUpdatedData{ContactID: c.ID, ChangedFields: []string{"tags"}}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.count(e.Type, "error")
		return err
	}
	s.count(e.Type, result)
	return nil
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// closer.conversation.* → timeline, automated deals and hand-off tasks
// ---------------------------------------------------------------------------

type conversationData struct {
	ConversationID string     `json:"conversation_id"`
	ContactID      *uuid.UUID `json:"contact_id"`
	Channel        string     `json:"channel"`
	Source         string     `json:"source"` // organic | ad | live_reply
	Reason         string     `json:"reason"` // handed_off
	AssignedUserID *uuid.UUID `json:"assigned_user_id"`
	AdID           string     `json:"ad_id"`       // optional (CTWA)
	CampaignID     string     `json:"campaign_id"` // optional
}

func channelLabel(ch string) string {
	switch contracts.Channel(ch) {
	case contracts.ChannelMessenger:
		return "Messenger"
	case contracts.ChannelInstagram:
		return "Instagram"
	case contracts.ChannelWhatsApp:
		return "WhatsApp"
	case contracts.ChannelLiveStream:
		return "live stream"
	case "":
		return "chat"
	}
	return ch
}

func (s *service) onConversation(ctx context.Context, e events.Event) error {
	var d conversationData
	if err := e.Decode(&d); err != nil {
		s.count(e.Type, "bad_payload")
		return events.Permanent(fmt.Errorf("crm: decode %s: %w", e.Type, err))
	}
	if e.TenantID == uuid.Nil || d.ContactID == nil || d.ConversationID == "" {
		s.count(e.Type, "ignored")
		return nil
	}
	cfg := s.settings(ctx, e.TenantID)
	automate := s.d.Flags.Enabled(ctx, e.TenantID, FlagDealAutomation)
	result := "applied"
	err := s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		cid, err := s.st.resolveContactID(ctx, tx, *d.ContactID)
		if apperr.IsNotFound(err) {
			result = "no_contact"
			return nil
		}
		if err != nil {
			return err
		}
		c, err := s.st.contactByID(ctx, tx, cid, false)
		if err != nil {
			return err
		}
		if c.AnonymizedAt != nil {
			result = "erased"
			return nil
		}
		at := e.OccurredAt.UTC()
		label := channelLabel(d.Channel)
		switch e.Type {
		case EvConversationStarted:
			summary := "Conversation started on " + label
			if d.Source == "ad" {
				summary += " (from an ad)"
			}
			if err := s.timeline(ctx, tx, e.TenantID, cid, "conversation.started", summary,
				map[string]any{"conversation_id": d.ConversationID, "channel": d.Channel, "source": d.Source}, at,
				e.ID.String()+":conversation.started"); err != nil {
				return err
			}
			if !cfg.AutoCreateDealFromConversation || !automate {
				return nil
			}
			kind := "conversation"
			if d.Source == "ad" {
				kind = "ad"
			}
			name := c.Name
			if name == "" {
				name = contracts.LocalPhone(c.Phone)
			}
			_, created, err := s.createDealTx(ctx, tx, e.TenantID, DealInput{ContactID: cid, Title: truncate(label+" enquiry — "+name, 200),
				Source:      DealSource{Kind: kind, Channel: d.Channel, ConversationID: d.ConversationID, AdID: d.AdID, CampaignID: d.CampaignID},
				OwnerUserID: c.OwnerUserID, sourceRef: "conversation:" + d.ConversationID}, cfg)
			if err != nil {
				return err
			}
			if created {
				result = "deal_created"
			}
			return nil
		case EvConversationHandedOff:
			reason := strings.ReplaceAll(d.Reason, "_", " ")
			if err := s.timeline(ctx, tx, e.TenantID, cid, "conversation.handed_off", "Bot handed the "+label+" chat to a person ("+reason+")",
				map[string]any{"conversation_id": d.ConversationID, "reason": d.Reason, "assigned_user_id": d.AssignedUserID}, at,
				e.ID.String()+":conversation.handed_off"); err != nil {
				return err
			}
			if !automate {
				return nil
			}
			assignee := d.AssignedUserID
			if assignee == nil {
				assignee = c.OwnerUserID
			}
			name := c.Name
			if name == "" {
				name = contracts.LocalPhone(c.Phone)
			}
			due := at
			_, created, err := s.createActivityTx(ctx, tx, e.TenantID, ActivityInput{Type: ActivityTask,
				Subject: truncate("Reply to "+name+" on "+label, 200), Body: "The sales bot handed this conversation over: " + reason + ".",
				DueAt: &due, ContactID: &cid, UserID: assignee, sourceRef: "handoff:" + e.ID.String()}, cfg)
			if err != nil {
				return err
			}
			if created {
				result = "task_created"
			}
		}
		return nil
	})
	if err != nil {
		s.count(e.Type, "error")
		return err
	}
	s.count(e.Type, result)
	return nil
}

// ---------------------------------------------------------------------------
// sales.quote.* → timeline
// ---------------------------------------------------------------------------

type quoteData struct {
	QuoteID    uuid.UUID  `json:"quote_id"`
	ContactID  *uuid.UUID `json:"contact_id"`
	Number     string     `json:"number"`
	TotalMinor int64      `json:"total_minor"`
	Currency   string     `json:"currency"`
	ValidUntil string     `json:"valid_until"`
}

func (s *service) onQuote(ctx context.Context, e events.Event) error {
	var d quoteData
	if err := e.Decode(&d); err != nil {
		s.count(e.Type, "bad_payload")
		return events.Permanent(fmt.Errorf("crm: decode %s: %w", e.Type, err))
	}
	verb := strings.TrimPrefix(e.Type, salesQuotePrefix)
	if e.TenantID == uuid.Nil || d.ContactID == nil || verb == "" {
		s.count(e.Type, "ignored")
		return nil
	}
	result := "applied"
	err := s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		cid, err := s.st.resolveContactID(ctx, tx, *d.ContactID)
		if apperr.IsNotFound(err) {
			result = "no_contact"
			return nil
		}
		if err != nil {
			return err
		}
		label := "Quote"
		if d.Number != "" {
			label += " " + d.Number
		}
		amt := ""
		if cur, ok := validCurrency(d.Currency); ok {
			amt = " (" + money.New(d.TotalMinor, cur).Format() + ")"
		}
		return s.timeline(ctx, tx, e.TenantID, cid, "quote."+verb, label+" "+verb+amt,
			map[string]any{"quote_id": d.QuoteID, "total_minor": d.TotalMinor, "currency": d.Currency, "valid_until": d.ValidUntil},
			e.OccurredAt.UTC(), e.ID.String()+":quote."+verb)
	})
	if err != nil {
		s.count(e.Type, "error")
		return err
	}
	s.count(e.Type, result)
	return nil
}

// ---------------------------------------------------------------------------
// tenant provisioning → default pipeline
// ---------------------------------------------------------------------------

func (s *service) onTenantCreated(ctx context.Context, e events.Event) error {
	tenantID := e.TenantID
	if tenantID == uuid.Nil {
		var d struct {
			TenantID uuid.UUID `json:"tenant_id"`
		}
		if err := e.Decode(&d); err != nil {
			return events.Permanent(err)
		}
		tenantID = d.TenantID
	}
	if tenantID == uuid.Nil {
		s.count(e.Type, "ignored")
		return nil
	}
	if _, _, err := s.EnsureDefaultPipeline(ctx, tenantID); err != nil {
		s.count(e.Type, "error")
		return err
	}
	s.count(e.Type, "applied")
	return nil
}
