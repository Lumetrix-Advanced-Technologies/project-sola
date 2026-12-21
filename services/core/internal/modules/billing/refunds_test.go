package billing

import (
	"regexp"
	"strings"
	"testing"
)

// N-04: an owner's refund notice names what paid by its display name ("the bKash wallet that paid"), never the provider
// id in lower case ("the bkash that paid", "the card (stripe) it came from").
func TestRefundNoticeNamesThePayer(t *testing.T) {
	for _, c := range []struct{ provider, payer string }{
		{"bkash", "bKash wallet"}, {"BKASH ", "bKash wallet"}, {"nagad", "Nagad wallet"}, {"stripe", "card"},
		{"sslcommerz", "card"}, {"card", "card"}, {"", "account"}, {"pigeon", "account"},
	} {
		if got := payerText(c.provider); got != c.payer {
			t.Fatalf("payerText(%q) = %q, want %q", c.provider, got, c.payer)
		}
	}
	rawID := regexp.MustCompile(`\b(bkash|nagad|stripe|sslcommerz)\b`) // case-sensitive: the display names are bKash, Nagad
	for _, c := range []struct {
		provider, reason, title, want string
	}{
		{"bkash", RefundPackUnused, "We will refund your token pack", "৳450.00 will be refunded to the bKash wallet that paid."},
		{"nagad", RefundPackUnused, "We will refund your token pack", "will be refunded to the Nagad wallet that paid."},
		{"stripe", RefundPackUnused, "We will refund your token pack", "will be refunded to the card that paid."},
		{"bkash", RefundClosedInvoice, "We will refund a duplicate payment", "The extra ৳450.00 will be refunded to the bKash wallet it came from."},
		{"stripe", RefundDuplicateSubscription, "We will refund a duplicate payment", "will be refunded to the card it came from."},
	} {
		title, body := refundNotice(PaymentRefund{Provider: c.provider, Reason: c.reason, AmountMinor: 45_000, Currency: "BDT"})
		if title != c.title || !strings.Contains(body, c.want) || rawID.MatchString(body) || strings.Contains(body, "(Stripe)") {
			t.Fatalf("%s %s: %q / %q, want %q", c.provider, c.reason, title, body, c.want)
		}
	}
}
