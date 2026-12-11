package billing

import (
	"slices"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/payment"
)

// P3-13 (D-1098): one switched-on wallet without credentials is already a warning (before, only both missing were).
func TestWalletsMissingCredentials(t *testing.T) {
	on := func(string) bool { return true }
	var cfg Settings
	if got := walletsMissingCredentials(cfg, on); !slices.Equal(got, []string{payment.NameBkash, payment.NameNagad}) {
		t.Fatalf("none configured: %v", got)
	}
	cfg.Credentials.Bkash = BkashCredentials{AppKey: "k", AppSecret: "s", Username: "u", Password: "p"}
	if got := walletsMissingCredentials(cfg, on); !slices.Equal(got, []string{payment.NameNagad}) {
		t.Fatalf("bKash configured, Nagad not: %v", got)
	}
	if got := walletsMissingCredentials(cfg, func(n string) bool { return n != payment.NameNagad }); len(got) != 0 {
		t.Fatalf("a wallet switched off on purpose is not a warning: %v", got)
	}
}
