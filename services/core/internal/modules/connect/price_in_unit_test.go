package connect

import (
	"testing"

	"github.com/patihash/owletly/core/internal/platform/money"
)

// BUG-0490 (review): a channel listing without a currency on a connection without one (Meta catalog and Google
// Merchant accounts report none) became a BDT product, because money.New turns "" into BDT. priceIn keeps it
// without a currency, so the catalog prices it in the workspace's (stock's TestNewRecordsTakeTheWorkspaceCurrency).
func TestPriceInLeavesAnUnknownCurrencyToTheCatalog(t *testing.T) {
	if got := priceIn(1500, orDefault("", "")); got != (money.Amount{Minor: 1500}) {
		t.Fatalf("no currency: %+v", got)
	}
	if got := priceIn(1500, orDefault("", " aud ")); got != money.New(1500, "AUD") {
		t.Fatalf("the connection's currency: %+v", got)
	}
	if got := priceIn(1500, orDefault("usd", "AUD")); got != money.New(1500, "USD") {
		t.Fatalf("the listing's currency: %+v", got)
	}
}
