package billing

import (
	"fmt"
	"strings"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// Nagad collection of Owletly's own Bangladeshi invoices (founders confirmed the team's Nagad merchant account on
// 2026-12-02). Nagad is the second provider of the Bangladesh rail next to bKash: same issuer (Lumetrix · Owletly team),
// same invoice sequence and BD VAT rules — only the settlement account differs. NOT legal advice: Nagad's merchant
// terms, fees, limits and refund rules were NOT researched yet (kb/legal/bangladesh-payments-and-bkash.md §10); every
// value below is configuration with its source and verified_by_adviser false until counsel signs it off.
//
//   - Collection is a pay link per cycle (Nagad check-out: the customer confirms on Nagad's page with wallet number,
//     OTP and PIN). Nothing is debited automatically; Owletly makes no charge attempts of its own.
//   - Limits: Nagad's own limit errors are shown as they come; an operator may set a cap (max_payment_minor).
//   - Refunds: the check-out API Owletly implements has no refund call. A refund is made in the Nagad merchant panel and
//     recorded with billing.record_refund (credit note, Mushak-6.7) like any refund; no refund window is enforced
//     (refund_window_days 0 = unknown) until Nagad's rules are confirmed.

// NagadRules are billing's Nagad collection settings (global).
type NagadRules struct {
	// MaxPaymentMinor caps one Nagad payment (0 = no cap; Nagad enforces its own limits).
	MaxPaymentMinor int64 `json:"max_payment_minor"`
	// RefundWindowDays: refunds through the Nagad merchant panel are possible this many days after the payment
	// (0 = unknown, not enforced).
	RefundWindowDays int `json:"refund_window_days"`
	// SourceNote records where these values come from and whether counsel verified them.
	SourceNote        string `json:"source_note"`
	VerifiedByAdviser bool   `json:"verified_by_adviser"`
}

func nagadRulesSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false,
		"description": "Nagad collection rules for Owletly's own Bangladeshi invoices (Lumetrix's Nagad merchant account, D-1675). Not legal advice; Nagad's merchant terms are not researched yet.",
		"properties": map[string]any{
			"max_payment_minor":   map[string]any{"type": "integer", "minimum": 0, "description": "Cap on one Nagad payment in poisha (0 = none; Nagad's own limit errors are shown as returned)."},
			"refund_window_days":  intRange(0, 365, "Days after a payment within which the Nagad merchant panel accepts a refund (0 = unknown: not enforced)."),
			"source_note":         map[string]any{"type": "string", "maxLength": 1000},
			"verified_by_adviser": map[string]any{"type": "boolean"},
		}}
}

func nagadRulesDefaults() map[string]any {
	return map[string]any{"max_payment_minor": 0, "refund_window_days": 0, "verified_by_adviser": false,
		"source_note": "Nagad check-out API v-0.2.0 (no refund call: refunds are made in the Nagad merchant panel). Nagad's merchant terms, fees, limits and refund window were not researched (kb/legal/bangladesh-payments-and-bkash.md §10, accessed 2026-12-02). Not reviewed by counsel."}
}

// checkPaymentLimit refuses a payment above the operator's cap of the chosen provider (bKash, Nagad).
func checkPaymentLimit(cfg Settings, inv Invoice, provider string) error {
	limit, label := int64(0), provider
	switch provider {
	case payment.NameBkash:
		limit, label = cfg.Bkash.MaxPaymentMinor, "bKash"
	case payment.NameNagad:
		limit, label = cfg.Nagad.MaxPaymentMinor, "Nagad"
	}
	if limit <= 0 {
		return nil
	}
	if due := inv.AmountMinor - inv.VDSWithheldMinor; due > limit {
		return apperr.Unprocessable("payment_amount_over_limit",
			fmt.Sprintf("invoice %s (%s) is above the %s payment limit of %s: pay it another way or contact Owletly support",
				inv.Number, inv.Due().Format(), label, fmtAmount(limit, inv.Currency))).WithMeta("provider", provider)
	}
	return nil
}

// walletList is "bKash or Nagad" (the usable wallets of the Bangladesh rail, in order).
func walletList(names []string, bn bool) string {
	labels := []string{}
	for _, n := range names {
		if l, ok := accountLabels[n]; ok {
			if bn {
				labels = append(labels, l[1])
			} else {
				labels = append(labels, l[0])
			}
		}
	}
	if len(labels) == 0 {
		if bn {
			return "বিকাশ"
		}
		return "bKash"
	}
	sep := " or "
	if bn {
		sep = " অথবা "
	}
	return strings.Join(labels, sep)
}

// isWalletRail reports whether rail is collected by Owletly-run pay links (the Bangladesh rail).
func isWalletRail(rail string) bool { return rail == countrypack.RailBkash }
