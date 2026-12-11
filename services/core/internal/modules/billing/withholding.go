package billing

import (
	"context"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Customers who withhold VAT at source (Bangladesh VDS; founders' P2-07 option 1, D-1053, alpha-plan P2u; tax
// runbook): before, any Bangladeshi workspace could declare itself a withholding entity, type a certificate number
// and pay about 13 % less. Now:
//
//   - the declaration needs the workspace's BIN (tax_id: 9 to 13 digits) — refused without it;
//   - and an operator's review (ops action billing.review_withholding, from the queue billing.withholding_queue):
//     until it is approved every invoice carries the full VAT, and changing the declaration or the BIN clears it;
//   - each invoice paid net of VAT has its Mushak-6.6 certificate due withholding.certificate_days (30) after payment:
//     owners are reminded withholding.reminder_days_before (7) days before and told when it is late (once each);
//   - the named chaser (withholding.chaser_name / chaser_email, an operator setting) gets a daily list of late
//     certificates by email and chases them; the queue action shows the same list in ops.
//
// Pending the Bangladeshi tax adviser on whether withholding applies to Owletly's service at all (P2-07, CF-04).

// Withholding manifest keys.
const (
	JobVDSAlerts            = "billing.vds_certificate_alerts"
	ActionReviewWithholding = "billing.review_withholding"
	ActionWithholdingQueue  = "billing.withholding_queue"

	WithholdingApproved = "approved"
	WithholdingRejected = "rejected"
)

// WithholdingSettings is billing's settings object "withholding".
type WithholdingSettings struct {
	// RequireReview: a declaration takes effect only after an operator approved it (P2-07). Default true.
	RequireReview bool `json:"require_review"`
	// CertificateDays: the Mushak-6.6 certificate is due this many days after the invoice was paid.
	CertificateDays int `json:"certificate_days"`
	// ReminderDaysBefore: owners are reminded this many days before the certificate is due (0 = no reminder).
	ReminderDaysBefore int `json:"reminder_days_before"`
	// ChaserName / ChaserEmail: the named person who chases late certificates (P2-07: "a named person who chases").
	ChaserName  string `json:"chaser_name"`
	ChaserEmail string `json:"chaser_email"`
}

func withholdingSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "x-global-only": true,
		"description": "Customers who withhold VAT at source (Bangladesh VDS, P2-07): BIN plus an operator's review, the Mushak-6.6 certificate deadline and the named person who chases late certificates.",
		"properties": map[string]any{
			"require_review": map[string]any{"type": "boolean",
				"description": "A withholding declaration takes effect only after an operator approved it (billing.review_withholding). Until then invoices carry the full VAT."},
			"certificate_days": map[string]any{"type": "integer", "minimum": 1, "maximum": 180,
				"description": "The Mushak-6.6 certificate is due this many days after the invoice paid net of VAT (founders: 30)."},
			"reminder_days_before": map[string]any{"type": "integer", "minimum": 0, "maximum": 60,
				"description": "Owners are reminded this many days before the certificate is due (0 = no reminder)."},
			"chaser_name": map[string]any{"type": "string", "maxLength": 120,
				"description": "The named person who chases late certificates (P2-07). Empty = nobody named yet: the queue still lists them."},
			"chaser_email": map[string]any{"type": "string", "maxLength": 254, "pattern": `^([^@\s<>]+@[^@\s<>]+\.[^@\s<>]+)?$`,
				"description": "Where the daily list of late certificates goes."},
		}}
}

func withholdingDefaults() map[string]any {
	return map[string]any{"require_review": true, "certificate_days": 30, "reminder_days_before": 7, "chaser_name": "", "chaser_email": ""}
}

func (w WithholdingSettings) certificateDays() int {
	if w.CertificateDays <= 0 {
		return 30
	}
	return w.CertificateDays
}

// validBIN accepts a Bangladeshi BIN loosely: 9 to 13 digits once spaces, '-' and '/' are removed (the 13-digit BIN
// of the VAT online system, the 9-digit e-BIN). Never stricter until the adviser confirms the formats.
func validBIN(s string) bool {
	n := 0
	for _, r := range s {
		switch {
		case unicode.IsDigit(r) && r < 128:
			n++
		case r == ' ' || r == '-' || r == '/':
		default:
			return false
		}
	}
	return n >= 9 && n <= 13
}

// withholdingAccepted reports whether invoices may be issued net of VAT for this profile: declared, and (with
// require_review) approved by an operator.
func withholdingAccepted(cfg Settings, p TaxProfile) bool {
	if !p.WithholdingEntity {
		return false
	}
	return !cfg.Withholding.RequireReview || p.WithholdingReview == WithholdingApproved
}

// checkWithholdingDeclaration refuses a Bangladeshi withholding declaration without a BIN, and clears the review
// when the declaration or the BIN changed (putTaxProfile).
func checkWithholdingDeclaration(country string, cur, next *TaxProfile) error {
	if strings.ToUpper(country) == countrypack.CodeBD && next.WithholdingEntity && !validBIN(next.TaxID) {
		return apperr.Invalid("BIN required", apperr.Field("tax_id", "bin_required",
			"declaring that you withhold VAT at source needs your BIN (9 to 13 digits)"))
	}
	if next.WithholdingEntity != cur.WithholdingEntity || next.TaxID != cur.TaxID {
		next.WithholdingReview, next.WithholdingReviewedAt, next.WithholdingReviewedBy, next.WithholdingReviewNote = "", nil, "", ""
	}
	return nil
}

func withholdingActionSpecs() []module.ActionSpec {
	return []module.ActionSpec{
		{Key: ActionReviewWithholding, Title: "Review a VAT withholding declaration (P2-07)", Scope: module.ScopeTenant, Dangerous: true,
			Description: "Approves (invoices are then issued net of VAT, settled by a Mushak-6.6 certificate) or rejects a Bangladeshi workspace's declaration that it withholds VAT at source. Check the BIN on the NBR's register and that the customer is a limited company or has turnover of Tk 10 crore or more. Changing the declaration or the BIN clears the review.",
			InputSchema: objectSchema([]any{"approve"}, map[string]any{
				"approve": map[string]any{"type": "boolean"},
				"note":    map[string]any{"type": "string", "maxLength": 500},
			})},
		{Key: ActionWithholdingQueue, Title: "VAT withholding: reviews and late certificates", Scope: module.ScopeGlobal,
			Description: "Declarations waiting for an operator's review, and invoices paid net of VAT whose Mushak-6.6 certificate is missing (with its due date; late ones first) — the chaser's list.",
			InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}}},
	}
}

// runWithholdingAction handles the withholding actions (handled = false for every other key).
func (s *service) runWithholdingAction(ctx context.Context, call module.ActionCall) (any, bool, error) {
	switch call.Key {
	case ActionWithholdingQueue:
		out, err := s.withholdingQueue(ctx)
		return out, true, err
	case ActionReviewWithholding:
		if call.TenantID == nil {
			return nil, true, apperr.BadRequest("tenant_required", "this action runs per workspace; pass tenant_id")
		}
		var in struct {
			Approve bool   `json:"approve"`
			Note    string `json:"note"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, true, apperr.BadRequest("invalid_input", err.Error())
		}
		out, err := s.reviewWithholding(ctx, *call.TenantID, in.Approve, in.Note)
		return out, true, err
	}
	return nil, false, nil
}

// reviewWithholding records the operator's decision on a declaration (audited).
func (s *service) reviewWithholding(ctx context.Context, tenantID uuid.UUID, approve bool, note string) (TaxProfile, error) {
	var out TaxProfile
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, found, err := s.st.taxProfile(ctx, tx, tenantID, true)
		if err != nil {
			return err
		}
		if !found || !cur.WithholdingEntity {
			return apperr.Unprocessable("no_withholding_declaration", "this workspace has not declared that it withholds VAT at source")
		}
		if approve && !validBIN(cur.TaxID) {
			return apperr.Unprocessable("bin_required", "the declaration has no valid BIN: ask the owner to enter it first")
		}
		next := cur
		now := s.now()
		next.WithholdingReview = WithholdingRejected
		if approve {
			next.WithholdingReview = WithholdingApproved
		}
		next.WithholdingReviewedAt, next.WithholdingReviewedBy, next.WithholdingReviewNote = &now, audit.ActorFrom(ctx).String(), strings.TrimSpace(note)
		if err := s.st.saveTaxProfile(ctx, tx, tenantID, next, now); err != nil {
			return err
		}
		out = next
		tid := tenantID
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tid, Action: "billing.withholding.reviewed", Resource: "billing.tax_profile",
			ResourceID: tenantID.String(), Before: map[string]any{"withholding_review": cur.WithholdingReview},
			After: map[string]any{"withholding_review": next.WithholdingReview, "tax_id": next.TaxID, "note": next.WithholdingReviewNote}})
	})
	return out, err
}

// pendingCertificate is one invoice paid net of VAT whose Mushak-6.6 certificate is missing.
type pendingCertificate struct {
	TenantID     uuid.UUID  `json:"tenant_id"`
	Workspace    string     `json:"workspace"`
	InvoiceID    uuid.UUID  `json:"invoice_id"`
	Number       string     `json:"number"`
	WithheldVAT  int64      `json:"vat_withheld_minor"`
	Currency     string     `json:"currency"`
	PaidAt       time.Time  `json:"paid_at"`
	DueAt        time.Time  `json:"due_at"`
	Late         bool       `json:"late"`
	RemindedAt   *time.Time `json:"reminded_at,omitempty"`
	OverdueAt    *time.Time `json:"overdue_notified_at,omitempty"`
	CustomerBIN  string     `json:"customer_bin"`
	CustomerName string     `json:"customer_name"`
}

// pendingCertificates lists every missing certificate (platform read: the chaser works across workspaces).
func (s *service) pendingCertificates(ctx context.Context, cfg Settings, now time.Time) ([]pendingCertificate, error) {
	days := cfg.Withholding.certificateDays()
	out := []pendingCertificate{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT i.tenant_id, t.slug, i.id, i.number, i.vds_withheld_minor, i.currency, i.paid_at,
				i.vds_reminded_at, i.vds_overdue_at, coalesce(p.tax_id, ''), coalesce(p.legal_name, '')
			FROM billing.invoices i
			JOIN platform.tenants t ON t.id = i.tenant_id
			LEFT JOIN billing.tax_profiles p ON p.tenant_id = i.tenant_id
			WHERE i.vds_status = 'pending' AND i.vds_withheld_minor > 0 AND i.paid_at IS NOT NULL
			ORDER BY i.paid_at LIMIT 2000`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c pendingCertificate
			if err := rows.Scan(&c.TenantID, &c.Workspace, &c.InvoiceID, &c.Number, &c.WithheldVAT, &c.Currency, &c.PaidAt,
				&c.RemindedAt, &c.OverdueAt, &c.CustomerBIN, &c.CustomerName); err != nil {
				return err
			}
			c.Currency = strings.TrimSpace(c.Currency)
			c.DueAt = c.PaidAt.Add(time.Duration(days) * 24 * time.Hour)
			c.Late = now.After(c.DueAt)
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, err
}

// withholdingQueue is the ops view: declarations to review and missing certificates (late first), with the chaser.
func (s *service) withholdingQueue(ctx context.Context) (map[string]any, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	certs, err := s.pendingCertificates(ctx, cfg, now)
	if err != nil {
		return nil, err
	}
	late := []pendingCertificate{}
	upcoming := []pendingCertificate{}
	for _, c := range certs {
		if c.Late {
			late = append(late, c)
		} else {
			upcoming = append(upcoming, c)
		}
	}
	type review struct {
		TenantID   uuid.UUID  `json:"tenant_id"`
		Workspace  string     `json:"workspace"`
		LegalName  string     `json:"legal_name"`
		TaxID      string     `json:"tax_id"`
		BINValid   bool       `json:"bin_valid"`
		Review     string     `json:"withholding_review"`
		DeclaredAt *time.Time `json:"declared_at,omitempty"`
	}
	reviews := []review{}
	err = s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT p.tenant_id, t.slug, p.legal_name, p.tax_id, p.withholding_review, p.declared_at
			FROM billing.tax_profiles p JOIN platform.tenants t ON t.id = p.tenant_id
			WHERE p.withholding_entity AND p.withholding_review <> 'approved' ORDER BY p.declared_at NULLS LAST LIMIT 500`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r review
			if err := rows.Scan(&r.TenantID, &r.Workspace, &r.LegalName, &r.TaxID, &r.Review, &r.DeclaredAt); err != nil {
				return err
			}
			r.BINValid = validBIN(r.TaxID)
			reviews = append(reviews, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"reviews": reviews, "late_certificates": late, "upcoming_certificates": upcoming,
		"chaser": map[string]any{"name": cfg.Withholding.ChaserName, "email": cfg.Withholding.ChaserEmail,
			"named": cfg.Withholding.ChaserName != "" && cfg.Withholding.ChaserEmail != ""},
		"certificate_days": cfg.Withholding.certificateDays()}, nil
}

// runVDSAlerts is the daily certificate deadline job: owners are reminded before the due date and told when it is
// late (once each, recorded on the invoice), and the chaser gets the list of late certificates (one email a day).
func (s *service) runVDSAlerts(ctx context.Context, _ jobs.Job) error {
	cfg, err := s.settings(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	certs, err := s.pendingCertificates(ctx, cfg, now)
	if err != nil {
		return err
	}
	n, nerr := ports.Get[contracts.Notifier](s.d.Ports)
	before := time.Duration(cfg.Withholding.ReminderDaysBefore) * 24 * time.Hour
	var late []pendingCertificate
	for _, c := range certs {
		var col, title, body string
		switch {
		case c.Late && c.OverdueAt == nil:
			col, title = "vds_overdue_at", "Your VAT withholding certificate is late"
			body = fmt.Sprintf("Invoice %s was paid without its VAT (%s %.2f withheld at source). Its Mushak-6.6 certificate was due on %s. Record it on the invoice in Billing now.",
				c.Number, c.Currency, float64(c.WithheldVAT)/100, c.DueAt.Format("2 January 2006"))
		case !c.Late && c.RemindedAt == nil && before > 0 && !now.Before(c.DueAt.Add(-before)):
			col, title = "vds_reminded_at", "Send your VAT withholding certificate"
			body = fmt.Sprintf("Invoice %s was paid without its VAT. Please record its Mushak-6.6 certificate on the invoice in Billing by %s.",
				c.Number, c.DueAt.Format("2 January 2006"))
		}
		if c.Late {
			late = append(late, c)
		}
		if col == "" {
			continue
		}
		if nerr == nil { // owners hear it once; a missing notify module never blocks the job
			if _, err := n.Notify(ctx, c.TenantID, contracts.Notice{Template: "generic_alert", Data: map[string]string{"title": title,
				"body": body, "action_path": "/billing/invoices", "action_label": "Open invoices"}, DedupeKey: "billing:" + col + ":" + c.InvoiceID.String()}); err != nil {
				s.d.Log.Warn("billing: vds alert", "invoice", c.Number, "err", err)
			}
		}
		action := "billing.invoice.vds_reminder_sent"
		if col == "vds_overdue_at" {
			action = "billing.invoice.vds_overdue_notified"
		}
		if err := s.d.DB.InTenantTx(ctx, c.TenantID, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE billing.invoices SET `+col+`=$2 WHERE id=$1 AND `+col+` IS NULL`, c.InvoiceID, now); err != nil {
				return err
			}
			tid := c.TenantID
			return s.d.Audit.Record(audit.WithActor(ctx, audit.System("billing.vds_alerts")), tx, audit.Entry{TenantID: &tid,
				Action: action, Resource: "billing.invoice", ResourceID: c.InvoiceID.String(), After: map[string]any{"number": c.Number, "due_at": c.DueAt}})
		}); err != nil {
			return err
		}
	}
	if len(late) > 0 && nerr == nil {
		if _, err := mail.ParseAddress(cfg.Withholding.ChaserEmail); err == nil {
			var b strings.Builder
			fmt.Fprintf(&b, "%d VAT withholding certificate(s) (Mushak-6.6) are late:\n", len(late))
			for _, c := range late {
				fmt.Fprintf(&b, "- %s, invoice %s: %s %.2f withheld, due %s (BIN %s)\n", c.Workspace, c.Number, c.Currency,
					float64(c.WithheldVAT)/100, c.DueAt.Format("2006-01-02"), orStr(c.CustomerBIN, "missing"))
			}
			b.WriteString("Chase each customer; record a certificate with the ops action billing.record_vds_certificate.")
			if _, err := n.Notify(ctx, uuid.Nil, contracts.Notice{Template: "generic_alert", Audience: contracts.NoticeEmail,
				Email: cfg.Withholding.ChaserEmail, Name: cfg.Withholding.ChaserName, Data: map[string]string{"title": "Late VAT withholding certificates",
					"body": b.String()}, DedupeKey: "billing:vds_chaser:" + now.Format("2006-01-02")}); err != nil {
				s.d.Log.Warn("billing: vds chaser digest", "err", err)
			}
		} else {
			s.d.Log.Warn("billing: late VAT withholding certificates and no chaser named (billing settings withholding.chaser_email)", "late", len(late))
		}
	}
	return nil
}
