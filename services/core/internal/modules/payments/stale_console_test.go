package payments

import (
	"testing"

	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// deploy §1.7: a connect_return_url set by hand before the console moved keeps winning over OWLETLY_CONSOLE_URL, so
// health names it; the unset default follows the console and never is stale, and nothing is without
// OWLETLY_CONSOLE_URL (a value that corrects a guess is the operator's fix).
func TestStaleConsoleURLs(t *testing.T) {
	s := &service{d: &module.Deps{Config: testkit.ProdURLs()}}
	stale := func(u string) []string { return s.staleConsoleURLs(Settings{ConnectReturnURL: u}) }
	resolved := func() string { _, r := s.publicURLs("", ""); return r }
	testkit.StaleConsoleURLs(t, &s.d.Config, stale, "https://app.owletly.com/payments/providers", "connect_return_url", resolved,
		"https://console.example.net/payments/providers")
}
