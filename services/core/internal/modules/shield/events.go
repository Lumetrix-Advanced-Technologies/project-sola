package shield

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Event consumers (event-catalog §4: shield__assess_order, shield__book_parcel, shield__record_outcome,
// shield__close_verification, shield__repoint_contact, shield__erase_contact). All are idempotent
// and commutative: they check current state instead of assuming the previous event was seen.

// salesOrderEvent is the part of sales' order event payload shield reads.
type salesOrderEvent struct {
	OrderID       uuid.UUID             `json:"order_id"`
	ContactID     *uuid.UUID            `json:"contact_id"`
	Status        contracts.OrderStatus `json:"status"`
	PhoneHMAC     *string               `json:"phone_hmac"`
	PepperVersion *int                  `json:"pepper_version"`
	Seeded        bool                  `json:"seeded"`
	Changed       []string              `json:"changed"`
	DeliveredAt   *time.Time            `json:"delivered_at"`
	RefusedAt     *time.Time            `json:"refused_at"`
	ReturnedAt    *time.Time            `json:"returned_at"`
	CancelReason  *string               `json:"cancel_reason"`
	Reason        *string               `json:"reason"`
	// TotalBeforeMinor / TotalAfterMinor: the order total before and after a sales.order.amended (BUG-1014).
	TotalBeforeMinor *int64                  `json:"total_before_minor"`
	TotalAfterMinor  *int64                  `json:"total_after_minor"`
	Snapshot         contracts.OrderSnapshot `json:"snapshot"`
}

func decodeOrder(e events.Event) (salesOrderEvent, error) {
	var p salesOrderEvent
	if err := e.Decode(&p); err != nil {
		return p, events.Permanent(fmt.Errorf("shield: %s: bad payload: %w", e.Type, err))
	}
	if p.OrderID == uuid.Nil {
		p.OrderID = p.Snapshot.ID
	}
	if p.OrderID == uuid.Nil {
		if id, err := uuid.Parse(e.Subject); err == nil {
			p.OrderID = id
		}
	}
	if p.OrderID == uuid.Nil {
		return p, events.Permanent(fmt.Errorf("shield: %s without order_id", e.Type))
	}
	return p, nil
}

// phoneKeyOf returns the network key of the order's phone (from the event when it was derived
// with the current pepper version, else recomputed from the snapshot).
func (s *service) phoneKeyOf(p salesOrderEvent) string {
	if p.PhoneHMAC != nil && *p.PhoneHMAC != "" && (p.PepperVersion == nil || *p.PepperVersion == pepperVersion) {
		return *p.PhoneHMAC
	}
	if e164, err := contracts.NormalizePhone(p.Snapshot.Customer.Phone); err == nil {
		return s.phoneKey(e164)
	}
	return ""
}

func (s *service) onPendingVerification(ctx context.Context, e events.Event) error {
	p, err := decodeOrder(e)
	if err != nil {
		return err
	}
	ctx = sysCtx(ctx)
	err = s.assessOrder(ctx, e.TenantID, p.OrderID)
	if apperr.HasCode(err, "orders_unavailable") {
		return err // retried; sales will be back
	}
	return err
}

// amendedKeys are the sales.order.amended changes that re-assess an open verification: the address, the delivery
// method (ship or pickup) and anything that re-prices the order. "total" is a channel's total-only reduction of an
// import (connect) and "recalculated" a re-price under the current settings; neither was read before BUG-1014, so the
// open advance kept asking more than the lower total allowed.
var amendedKeys = map[string]bool{"address": true, "lines": true, "discount": true, "delivery": true,
	"delivery_method": true, "total": true, "recalculated": true}

// amendedRelevant reports whether an amendment re-assesses the order: a relevant change, a total that changed, or no
// change list at all (an older publisher).
func amendedRelevant(p salesOrderEvent) bool {
	if len(p.Changed) == 0 {
		return true
	}
	if p.TotalBeforeMinor != nil && p.TotalAfterMinor != nil && *p.TotalBeforeMinor != *p.TotalAfterMinor {
		return true
	}
	for _, c := range p.Changed {
		if amendedKeys[c] {
			return true
		}
	}
	return false
}

// onAmended re-assesses an order still being verified when its amount, address or delivery method changed; the
// re-assessment re-checks its open advance (BUG-1014).
func (s *service) onAmended(ctx context.Context, e events.Event) error {
	p, err := decodeOrder(e)
	if err != nil {
		return err
	}
	if !amendedRelevant(p) {
		return nil
	}
	open := false
	if err := s.d.DB.InTenantReadTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		v, err := s.st.verification(ctx, tx, p.OrderID, false)
		if err != nil {
			if apperr.IsNotFound(err) {
				return nil
			}
			return err
		}
		open = openStates[v.State] && v.State != StManualReview
		return nil
	}); err != nil {
		return err
	}
	if !open {
		return nil
	}
	_, err = s.reassess(sysCtx(ctx), e.TenantID, p.OrderID, "amended")
	if apperr.HasCode(err, "order_not_assessable") || apperr.IsNotFound(err) {
		return nil
	}
	return err
}

// onReadyForDispatch closes a verification approved outside shield and starts auto-dispatch.
func (s *service) onReadyForDispatch(ctx context.Context, e events.Event) error {
	p, err := decodeOrder(e)
	if err != nil {
		return err
	}
	ctx = sysCtx(ctx)
	// never book a courier for an order the marketplace ships itself (Daraz logistics, Amazon FBA), nor for a counter
	// sale of owlERP POS, handed over at the counter (B3)
	auto := s.d.Flags.Enabled(ctx, e.TenantID, FlagAutoDispatch) && !p.Seeded && !channelFulfilled(p.Snapshot) && !counterSale(p.Snapshot)
	if auto {
		// P2j (NEW-20): an imported order is booked automatically only when the merchant switched it on for its
		// connection (off by default: no courier booked or charged unexpectedly)
		if auto, err = s.marketplaceAutoBooking(ctx, e.TenantID, p.Snapshot); err != nil {
			return err
		}
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		v, err := s.st.verification(ctx, tx, p.OrderID, true)
		switch {
		case err == nil && openStates[v.State]:
			why := "order approved outside shield"
			if p.Reason != nil && *p.Reason != "" {
				why += ": " + *p.Reason
			}
			v.State, v.OutcomeReason, v.NextAttemptAt = StApproved, &why, nil
			if err := s.cancelOpenAdvances(ctx, tx, p.OrderID, "order approved"); err != nil {
				return err
			}
			if err := s.st.updateVerification(ctx, tx, &v, s.now()); err != nil {
				return err
			}
		case err != nil && !apperr.IsNotFound(err):
			return err
		}
		if !auto {
			return nil
		}
		tid := e.TenantID
		_, err = s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobBookParcel, TenantID: &tid, Payload: jobs.MustJSON(bookJob{OrderID: p.OrderID}),
			UniqueKey: "shield:book:" + p.OrderID.String()})
		return err
	})
}

// marketplaceAutoBooking reports whether auto-dispatch may book a courier for the order: always for orders taken on
// Owletly's own surfaces; for an order imported from a channel only when the merchant switched automatic courier
// booking on for that connection (contracts.ConnectPolicies; without connect, or for a marketplace order without its
// reference, never).
func (s *service) marketplaceAutoBooking(ctx context.Context, tenantID uuid.UUID, o contracts.OrderSnapshot) (bool, error) {
	m := o.Source.Marketplace
	if m == nil {
		return o.Channel != contracts.ChannelMarketplace, nil
	}
	pol, err := ports.Get[contracts.ConnectPolicies](s.d.Ports)
	if err != nil {
		return false, nil
	}
	return pol.AutoCourierBooking(ctx, tenantID, m.ConnectionID)
}

// outcomeOf maps a final order status to a ledger outcome.
func outcomeOf(st contracts.OrderStatus, typ string) string {
	switch {
	case st == contracts.StatusDelivered || typ == EvOrderDelivered:
		return OutcomeDelivered
	case st == contracts.StatusRefused || typ == EvOrderRefused:
		return OutcomeRefused
	case st == contracts.StatusReturned || typ == EvOrderReturned:
		return OutcomeReturned
	}
	return ""
}

// onOutcome records a finished COD parcel in the merchant-local projection and (participating
// tenants with shield.network_sharing on) in the network ledger; it verifies blacklist reports
// that cite the order.
func (s *service) onOutcome(ctx context.Context, e events.Event) error {
	p, err := decodeOrder(e)
	if err != nil {
		return err
	}
	outcome := outcomeOf("", e.Type)
	phone := s.phoneKeyOf(p)
	if outcome == "" || phone == "" {
		return nil // no phone: nothing to learn from
	}
	at := e.OccurredAt
	for _, t := range []*time.Time{p.DeliveredAt, p.RefusedAt, p.ReturnedAt} {
		if t != nil {
			at = *t
		}
	}
	cfg, err := s.settings(ctx, e.TenantID)
	if err != nil {
		return err
	}
	// P2v: only orders taken on Owletly's own surfaces (and the merchant's noticed WooCommerce shop) reach the
	// network; a platform channel's order stays merchant-local (D-746).
	origin, snap, err := s.originOf(ctx, e.TenantID, p)
	if err != nil {
		return err
	}
	// D-1686: and only when its shopper was shown the fraud-check notice in the version recorded as current
	notice, err := s.noticeOf(ctx, e.TenantID, p.OrderID, origin, cfg)
	if err != nil {
		return err
	}
	share := s.participation(ctx, e.TenantID, cfg)
	prepaid := snap.ID != uuid.Nil && snap.IsPrepaid()
	return s.recordOutcome(ctx, e.TenantID, cfg, p.OrderID, p.ContactID, phone, outcome, at, "event", origin, notice, share && !prepaid)
}

// recordOutcome writes the local and (optionally) network outcome of one order (idempotent). The order's provenance
// and the shopper notice it was taken under are recorded with it; an order that may not reach the network
// (networkEligible) is never shared, whatever share says.
func (s *service) recordOutcome(ctx context.Context, tenantID uuid.UUID, cfg Settings, orderID uuid.UUID, contactID *uuid.UUID,
	phoneHMAC, outcome string, at time.Time, source, origin, notice string, share bool) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := s.st.insertLocalOutcome(ctx, tx, tenantID, ids.New(), orderID, contactID, phoneHMAC, outcome, at, source, s.now()); err != nil {
			return err
		}
		eligible, err := s.st.putOrigin(ctx, tx, tenantID, orderID, origin, notice, networkEligible(origin, notice, cfg), "event", s.now())
		if err != nil {
			return err
		}
		if share && eligible {
			if _, err := s.st.netRecordOutcome(ctx, tx, ids.New(), orderKey(s.d.Config.PIIPepper, orderID), phoneHMAC,
				contributorKey(s.d.Config.PIIPepper, tenantID), outcome, at); err != nil {
				return err
			}
		}
		if outcome == OutcomeDelivered {
			return nil
		}
		// a refusal is the evidence that verifies reports citing this order (fraud-scoring §3.4)
		reports, err := s.st.reportsForOrder(ctx, tx, orderID)
		if err != nil {
			return err
		}
		for _, r := range reports {
			if r.CreatedAt.Sub(at).Abs() > time.Duration(cfg.BlacklistEvidenceWindowDays)*24*time.Hour {
				continue
			}
			if err := s.verifyReportTx(ctx, tx, tenantID, &r, "evidence"); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *service) onCancelled(ctx context.Context, e events.Event) error {
	p, err := decodeOrder(e)
	if err != nil {
		return err
	}
	reason := ""
	if p.CancelReason != nil {
		reason = *p.CancelReason
	} else if p.Reason != nil {
		reason = *p.Reason
	}
	return s.abortOnCancel(sysCtx(ctx), e.TenantID, p.OrderID, reason)
}

func (s *service) onContactMerged(ctx context.Context, e events.Event) error {
	var p struct {
		WinnerID  uuid.UUID   `json:"winner_id"`
		MergedIDs []uuid.UUID `json:"merged_ids"`
	}
	if err := e.Decode(&p); err != nil || p.WinnerID == uuid.Nil {
		return events.Permanent(fmt.Errorf("shield: bad crm.contact.merged payload: %v", err))
	}
	merged := slices.DeleteFunc(slices.Clone(p.MergedIDs), func(id uuid.UUID) bool { return id == p.WinnerID || id == uuid.Nil })
	if len(merged) == 0 {
		return nil
	}
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		_, err := s.st.repointContact(ctx, tx, p.WinnerID, merged)
		return err
	})
}

// onContactArchived erases the contact's traces on erasure requests (security.md §6.5): local rows
// and this merchant's own network contributions for the contact's phones.
func (s *service) onContactArchived(ctx context.Context, e events.Event) error {
	var p struct {
		ContactID uuid.UUID `json:"contact_id"`
		Reason    string    `json:"reason"`
	}
	if err := e.Decode(&p); err != nil || p.ContactID == uuid.Nil {
		return events.Permanent(fmt.Errorf("shield: bad crm.contact.archived payload: %v", err))
	}
	if p.Reason != "erasure" {
		return nil
	}
	contributor := contributorKey(s.d.Config.PIIPepper, e.TenantID)
	return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		phones, err := s.st.phonesOfContact(ctx, tx, p.ContactID)
		if err != nil {
			return err
		}
		for _, h := range phones {
			if _, err := s.st.netEraseContribution(ctx, tx, h, contributor); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE shield.blacklist_reports SET status='withdrawn', withdrawn_at=$2, updated_at=$2
				WHERE phone_hmac=$1 AND status='active'`, h, s.now()); err != nil {
				return err
			}
		}
		_, err = s.st.eraseContact(ctx, tx, p.ContactID)
		return err
	})
}
