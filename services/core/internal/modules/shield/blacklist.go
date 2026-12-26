package shield

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// Blacklist reports (fraud-scoring §3.4, §12). A report is a merchant's explicit, consented act of
// sharing: it lives in the tenant table shield.blacklist_reports (what this merchant reported) and in
// the network table shield.network_blacklist (pseudonymous, reached only through SECURITY DEFINER
// functions). Only verified, unexpired reports count; reporters are never disclosed.

// reportExpired is the status of a report past blacklist_report_ttl_days (it no longer counts).
const reportExpired = "expired"

type reportEvent struct {
	ReportID   uuid.UUID  `json:"report_id"`
	OrderID    *uuid.UUID `json:"order_id,omitempty"`
	ReasonCode string     `json:"reason_code"`
	Verified   bool       `json:"verified"`
}

type reportStatusEvent struct {
	ReportID uuid.UUID `json:"report_id"`
	Status   string    `json:"status"`
	By       string    `json:"by"`
}

// ReportInput reports a customer. One of OrderID, ContactID or Phone identifies the customer;
// citing an order lets shield verify the report automatically from its refusal.
type ReportInput struct {
	OrderID    *uuid.UUID `json:"order_id,omitempty"`
	ContactID  *uuid.UUID `json:"contact_id,omitempty"`
	Phone      string     `json:"phone,omitempty"`
	ReasonCode string     `json:"reason_code" ts:"! BlacklistReasonCode"`
	Note       string     `json:"note,omitempty"`
}

func (in ReportInput) validate() error {
	var fes []apperr.FieldError
	if in.OrderID == nil && in.ContactID == nil && strings.TrimSpace(in.Phone) == "" {
		fes = append(fes, apperr.Field("order_id", "required", "order_id, contact_id or phone is required"))
	}
	if !contains(blacklistReasons, in.ReasonCode) {
		fes = append(fes, apperr.Field("reason_code", "invalid", "reason_code must be one of "+strings.Join(blacklistReasons, ", ")))
	}
	if len([]rune(in.Note)) > 500 {
		fes = append(fes, apperr.Field("note", "too_long", "at most 500 characters"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid report", fes...)
	}
	return nil
}

// resolveReportPhone finds the customer phone of a report (order → contact → raw phone) and, when the report cites
// an order, where that order was taken (networkOrigin; "" without an order).
func (s *service) resolveReportPhone(ctx context.Context, tenantID uuid.UUID, in *ReportInput) (phone, origin string, err error) {
	if in.OrderID != nil {
		o, err := s.orderOf(ctx, tenantID, *in.OrderID)
		if err != nil {
			return "", "", err
		}
		if in.ContactID == nil {
			in.ContactID = o.ContactID
		}
		phone, err := contracts.NormalizePhone(o.Customer.Phone)
		return phone, networkOrigin(o), err
	}
	if in.ContactID != nil && strings.TrimSpace(in.Phone) == "" {
		c, ok := s.contacts()
		if !ok {
			return "", "", apperr.Unavailable("contacts_unavailable", "owlKEEPER CRM is not available: report by order or phone")
		}
		ct, err := c.GetContact(ctx, tenantID, *in.ContactID)
		if err != nil {
			return "", "", err
		}
		phone, err := contracts.NormalizePhone(ct.Phone)
		return phone, "", err
	}
	phone, err = contracts.NormalizePhone(in.Phone)
	return phone, "", err
}

// report files (or returns the existing active) report for a customer.
func (s *service) report(ctx context.Context, tenantID uuid.UUID, in ReportInput) (BlacklistReport, error) {
	in.Note = strings.TrimSpace(in.Note)
	if err := in.validate(); err != nil {
		return BlacklistReport{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return BlacklistReport{}, err
	}
	e164, origin, err := s.resolveReportPhone(ctx, tenantID, &in)
	if err != nil {
		return BlacklistReport{}, err
	}
	phone := s.phoneKey(e164)
	share := s.participation(ctx, tenantID, cfg)
	// D-746 (review 2026-12-08): a report citing an order imported from a platform channel (Shopify, Daraz, Amazon,
	// the Meta catalog …) is built on that platform's data, which its terms let serve this merchant only, and the
	// privacy policy (§5.4) tells shoppers platform orders are never shared. It is filed merchant-local: it counts
	// for this merchant (and is still verified from its own outcome) but never reaches other merchants.
	// D-1686: a report citing an order is shared only when that order was taken under the current shopper notice; one
	// citing no order only while a notice version is recorded at all
	switch {
	case origin != "":
		notice, err := s.noticeOf(ctx, tenantID, *in.OrderID, origin, cfg)
		if err != nil {
			return BlacklistReport{}, err
		}
		if !networkEligible(origin, notice, cfg) {
			share = false
		}
	case cfg.NetworkNoticeVersion == "":
		share = false
	}
	actor := audit.ActorFrom(ctx)
	var out BlacklistReport
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		now := s.now()
		if ex, err := s.st.activeReport(ctx, tx, phone); err != nil {
			return err
		} else if ex != nil && now.Before(ex.ExpiresAt) {
			out = *ex
			return nil // one active report per customer and merchant
		} else if ex != nil {
			// past blacklist_report_ttl_days: close it so the customer can be reported again
			ex.Status = reportExpired
			if err := s.st.updateReport(ctx, tx, ex, now); err != nil {
				return err
			}
		}
		r := BlacklistReport{ID: ids.New(), OrderID: in.OrderID, ContactID: in.ContactID, ReasonCode: in.ReasonCode, Status: "active",
			ExpiresAt: now.Add(time.Duration(cfg.BlacklistReportTTLDays) * 24 * time.Hour), CreatedAt: now, UpdatedAt: now}
		if in.Note != "" {
			r.Note = &in.Note
		}
		if actor.Type != "" {
			a := actor.String()
			r.CreatedBy = &a
		}
		// evidence: the cited order was refused/returned within the evidence window
		okey := ""
		if in.OrderID != nil {
			okey = orderKey(s.d.Config.PIIPepper, *in.OrderID)
			lo, err := s.st.localOutcome(ctx, tx, *in.OrderID)
			if err != nil {
				return err
			}
			if lo != nil && lo.Outcome != OutcomeDelivered && lo.PhoneHMAC == phone &&
				now.Sub(lo.OccurredAt) <= time.Duration(cfg.BlacklistEvidenceWindowDays)*24*time.Hour {
				vb := "evidence"
				r.Verified, r.VerifiedAt, r.VerifiedBy = true, &now, &vb
			}
		}
		vb := ""
		if r.VerifiedBy != nil {
			vb = *r.VerifiedBy
		}
		netID, err := s.st.netBlacklistAdd(ctx, tx, r.ID, phone, contributorKey(s.d.Config.PIIPepper, tenantID), okey, r.ReasonCode,
			r.Verified, vb, now, r.ExpiresAt, share)
		if err != nil {
			return err
		}
		r.ID = netID // an orphaned network report of this merchant is adopted
		if err := s.st.insertReport(ctx, tx, tenantID, r, phone); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvBlacklistReported, r.ID.String(), reportEvent{ReportID: r.ID, OrderID: r.OrderID,
			ReasonCode: r.ReasonCode, Verified: r.Verified}); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.blacklist.reported", Resource: "shield.blacklist_report",
			ResourceID: r.ID.String(), After: map[string]any{"reason_code": r.ReasonCode, "order_id": r.OrderID, "verified": r.Verified,
				"shared": share}, At: now}); err != nil {
			return err
		}
		out = r
		return nil
	})
	return out, err
}

// verifyReportTx marks a report verified (evidence or ops) in the tenant and network tables.
func (s *service) verifyReportTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r *BlacklistReport, by string) error {
	now := s.now()
	if r.Verified || r.Status != "active" || !now.Before(r.ExpiresAt) {
		return nil // an expired report no longer counts: nothing to verify
	}
	r.Verified, r.VerifiedAt, r.VerifiedBy = true, &now, &by
	if err := s.st.updateReport(ctx, tx, r, now); err != nil {
		return err
	}
	if _, err := s.st.netBlacklistUpdate(ctx, tx, r.ID, contributorKey(s.d.Config.PIIPepper, tenantID), "active", true, by, now); err != nil {
		return err
	}
	return s.publish(ctx, tx, tenantID, EvBlacklistVerified, r.ID.String(), reportStatusEvent{ReportID: r.ID, Status: "verified", By: by})
}

// setReportStatus withdraws (merchant), verifies or rejects (Owletly trust & safety, ops) a report.
func (s *service) setReportStatus(ctx context.Context, tenantID, reportID uuid.UUID, action string) (BlacklistReport, error) {
	var out BlacklistReport
	actor := audit.ActorFrom(ctx)
	by := "ops"
	if action == "withdraw" {
		by = orDefault(actor.String(), "merchant")
	}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		r, _, err := s.st.report(ctx, tx, reportID, true)
		if err != nil {
			return err
		}
		now := s.now()
		if r.Status == "active" && !now.Before(r.ExpiresAt) {
			r.Status = reportExpired // expired (blacklist_report_ttl_days); stored as such on the next report
		}
		if r.Status != "active" {
			return apperr.Conflict("report_closed", fmt.Sprintf("the report is %s", r.Status))
		}
		contributor := contributorKey(s.d.Config.PIIPepper, tenantID)
		switch action {
		case "verify":
			if err := s.verifyReportTx(ctx, tx, tenantID, &r, "ops"); err != nil {
				return err
			}
		case "withdraw", "reject":
			st, ev := "withdrawn", EvBlacklistWithdrawn
			if action == "reject" {
				st, ev = "rejected", EvBlacklistRejected
			}
			r.Status = st
			if st == "withdrawn" {
				r.WithdrawnAt = &now
			}
			if err := s.st.updateReport(ctx, tx, &r, now); err != nil {
				return err
			}
			if _, err := s.st.netBlacklistUpdate(ctx, tx, r.ID, contributor, st, r.Verified, "", now); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, tenantID, ev, r.ID.String(), reportStatusEvent{ReportID: r.ID, Status: st, By: by}); err != nil {
				return err
			}
		default:
			return apperr.Invalid("unknown report action " + action)
		}
		out = r
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.blacklist." + action, Resource: "shield.blacklist_report",
			ResourceID: r.ID.String(), After: map[string]any{"status": r.Status, "verified": r.Verified}, At: now})
	})
	return out, err
}
