package billing

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
)

// bKash subscription collection and the Bangladeshi rules that bear on it (kb/legal/bangladesh-payments-and-bkash.md
// §3.3–3.6, §4.6, §6 R4–R11, R16, R23; NOT legal advice — every value is configuration with its source, and
// unverified until counsel signs it off):
//
//   - Collection is a pay link per cycle (bKash Checkout: the customer enters wallet number, OTP and PIN on bKash's
//     page for EVERY payment). Nothing is debited automatically: bKash's Subscription Payment / Direct Charge
//     auto-debit products need separate enablement on the team's account and fixed amounts (R5, R6, counsel Q6).
//     The sign-up and invoice copy says so (R7); Owletly never makes charge attempts of its own.
//   - Limits: bKash's own limit errors are shown as they come; an operator may set caps (R11). Customer-to-merchant
//     PGW limits are not published (Q6).
//   - Refunds: within 60 days of the payment, at most 10 partial refunds, paid from the merchant's current
//     collection balance (R8); after the window only an off-platform refund (bank transfer) with a reason.
//   - VAT withheld at source by withholding entities (VDS): the invoice is paid net of VAT; the VAT part is settled
//     by a Mushak-6.6 certificate, never dunned (C-BD-3).
//   - Records: Bangladeshi financial records are kept for 12 years (R16; billing deletes no invoice or credit note).

// BkashRules are billing's bKash collection settings (global).
type BkashRules struct {
	// CollectionMode is how a cycle is paid. Only pay_link_per_cycle is implemented (bKash Checkout per invoice).
	// agreement_pin_each_cycle (tokenized checkout with agreement) would still need the payer's PIN on bKash's page
	// every cycle, so it is not auto-debit; auto_debit_fixed (Subscription Payment / Direct Charge) needs bKash
	// enablement and counsel (Q2, Q6). Neither is built (BUG-0500).
	CollectionMode string `json:"collection_mode" enum:"pay_link_per_cycle" default:"pay_link_per_cycle" doc:"pay_link_per_cycle: the customer authorises every payment with wallet + OTP + PIN on bKash's page. Auto-debit (Subscription Payment / Direct Charge) needs bKash enablement and counsel first."`
	// MaxPaymentMinor caps one bKash payment (0 = no cap; bKash enforces its own limits).
	MaxPaymentMinor int64 `json:"max_payment_minor" min:"0" default:"0" doc:"Cap on one bKash payment in poisha (0 = none; bKash's own limit errors are shown as returned)."`
	// RefundWindowDays: bKash refunds are possible this many days after the payment (bKash docs: 60).
	RefundWindowDays int `json:"refund_window_days" min:"1" max:"365" default:"60" doc:"Days after a payment within which bKash accepts a refund (bKash docs: 60)."`
	// MaxPartialRefunds per payment (bKash docs: 10).
	MaxPartialRefunds int `json:"max_partial_refunds" min:"1" max:"100" default:"10" doc:"Partial refunds allowed per payment (bKash docs: 10)."`
	// SourceNote records where these values come from and whether counsel verified them.
	SourceNote        string `json:"source_note" max:"1000" default:"bKash developer documentation (tokenized checkout v2: refund within 60 days, up to 10 partial refunds, refunds paid from the current collection balance) and bKash Subscription Payment T&C, accessed 2026-12-02; kb/legal/bangladesh-payments-and-bkash.md §3.3-3.6. Not reviewed by counsel."`
	VerifiedByAdviser bool   `json:"verified_by_adviser" default:"false"`
}

// Collection modes.
const CollectionPayLinkPerCycle = "pay_link_per_cycle"

// CollectionNotice is the copy the console shows next to a Bangladeshi plan purchase and on every Bangladeshi
// invoice (R7). Since 2026-12-02 the payer chooses bKash or Nagad (Providers: the usable ones, default first).
type CollectionNotice struct {
	Method    string   `json:"method" ts:"'bkash_pay_link'"`       // bkash_pay_link: a Owletly pay link per invoice on the Bangladesh rail (bKash or Nagad)
	Providers []string `json:"providers" ts:"? BillingProvider[]"` // the wallets the payer can choose now (bkash, nagad)
	Automatic bool     `json:"automatic" ts:"false"`               // false: every payment is authorised by the customer
	Text      string   `json:"text"`
	TextBN    string   `json:"text_bn"`
	Cancel    string   `json:"cancel"`
	VDS       string   `json:"vds,omitempty"`
}

// collectionNotice is the Bangladesh rail's notice (nil on other rails). wallets are the usable providers.
func collectionNotice(cfg Settings, sub Subscription, vds bool, wallets []string) *CollectionNotice {
	if !isWalletRail(sub.Rail) {
		return nil
	}
	en, bn := walletList(wallets, false), walletList(wallets, true)
	n := &CollectionNotice{Method: "bkash_pay_link", Providers: append([]string{}, wallets...), Automatic: false,
		Text: fmt.Sprintf("You pay each Owletly invoice yourself with %s: we send an invoice and a pay link every %s; you confirm the payment with your wallet number, OTP and PIN on the wallet's own page. Nothing is debited automatically.",
			en, orStr(sub.Interval, IntervalMonth)),
		TextBN: fmt.Sprintf("প্রতিটি Owletly ইনভয়েস আপনি নিজে %s দিয়ে পরিশোধ করবেন: প্রতি বিলিং সময়ে আমরা একটি ইনভয়েস ও পেমেন্ট লিংক পাঠাই; ওয়ালেটের নিজের পেজে আপনার ওয়ালেট নম্বর, OTP ও PIN দিয়ে পেমেন্ট নিশ্চিত করবেন। স্বয়ংক্রিয়ভাবে কোনো টাকা কাটা হয় না।", bn),
		Cancel: "Cancel any time from Billing: the plan ends with the paid period and no further invoices are issued."}
	if vds {
		n.VDS = fmt.Sprintf("You declared that you withhold VAT at source: pay the invoice amount excluding VAT by %s, then record your Mushak-6.6 certificate number on the invoice.", en)
	}
	return n
}

// --- VAT withheld at source (VDS) ------------------------------------------------------------------------------

// VDSStatus is one of the constants below.
type VDSStatus = string

// VDS statuses (billing.invoices.vds_status).
const (
	VDSNone     VDSStatus = "none"
	VDSPending  VDSStatus = "pending"  // the customer withholds the VAT; the Mushak-6.6 certificate is not recorded yet
	VDSReceived VDSStatus = "received" // the certificate is recorded
)

// VDSCertificateInput records a Mushak-6.6 certificate against an invoice.
type VDSCertificateInput struct {
	InvoiceID         uuid.UUID `json:"invoice_id"`
	CertificateNumber string    `json:"certificate_number"`
	CertificateDate   string    `json:"certificate_date"`
}

// recordVDSCertificate records the Mushak-6.6 certificate of an invoice paid net of VAT (owner or operator).
func (s *service) recordVDSCertificate(ctx context.Context, tenantID uuid.UUID, in VDSCertificateInput) (Invoice, error) {
	num := strings.TrimSpace(in.CertificateNumber)
	var fes []apperr.FieldError
	if len(num) < 1 || len(num) > 80 {
		fes = append(fes, apperr.Field("certificate_number", "invalid", "1..80 characters"))
	}
	d, err := time.Parse(time.DateOnly, strings.TrimSpace(in.CertificateDate))
	if err != nil {
		fes = append(fes, apperr.Field("certificate_date", "invalid", "a date YYYY-MM-DD"))
	} else if d.After(s.now().Add(24 * time.Hour)) {
		fes = append(fes, apperr.Field("certificate_date", "invalid", "the certificate date cannot be in the future"))
	}
	if len(fes) > 0 {
		return Invoice{}, apperr.Invalid("invalid certificate", fes...)
	}
	var out Invoice
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		inv, err := s.st.invoice(ctx, tx, tenantID, in.InvoiceID, true)
		if err != nil {
			return err
		}
		if inv.VDSStatus == VDSNone || inv.VDSWithheldMinor == 0 {
			return apperr.Unprocessable("vds_not_applicable", "invoice "+inv.Number+" was not issued with VAT withheld at source")
		}
		before := map[string]any{"vds_status": inv.VDSStatus, "vds_certificate": inv.VDSCertificate}
		inv.VDSStatus, inv.VDSCertificate, inv.VDSCertificateDate = VDSReceived, num, &d
		if err := s.st.updateInvoice(ctx, tx, inv, s.now()); err != nil {
			return err
		}
		out = inv
		tid := tenantID
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tid, Action: "billing.invoice.vds_certificate", Resource: "billing.invoice",
			ResourceID: inv.ID.String(), Before: before, After: map[string]any{"vds_status": inv.VDSStatus, "vds_certificate": num,
				"vds_certificate_date": d.Format(time.DateOnly), "vat_withheld_minor": inv.VDSWithheldMinor, "number": inv.Number}})
	})
	return out, err
}
