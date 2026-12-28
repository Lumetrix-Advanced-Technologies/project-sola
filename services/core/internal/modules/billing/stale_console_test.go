package billing

import (
	"testing"

	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// deploy §1.7: a console_billing_url set by hand before the console moved keeps winning over OWLETLY_CONSOLE_URL, so
// health names it; the unset default follows the console, and nothing is stale without OWLETLY_CONSOLE_URL.
func TestStaleConsoleURLs(t *testing.T) {
	s := &service{d: &module.Deps{Config: testkit.ProdURLs()}}
	stale := func(u string) []string { return s.staleConsoleURLs(Settings{ConsoleBillingURL: u}) }
	resolved := func() string { _, r := s.publicURLs("", ""); return r }
	testkit.StaleConsoleURLs(t, &s.d.Config, stale, "https://app.owletly.com/billing", "console_billing_url", resolved,
		"https://console.example.net/billing")
}
