package billing

import (
	"slices"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// deploy §1.7: a console_billing_url set by hand before the console moved keeps winning over OWLETLY_CONSOLE_URL, so
// health names it; the unset default follows the console, and nothing is stale without OWLETLY_CONSOLE_URL.
func TestStaleConsoleURLs(t *testing.T) {
	cfg := config.Default()
	cfg.Env, cfg.PublicBaseURL, cfg.PublicAPIURL = config.EnvProd, "https://pay.owletly.com", "https://api.owletly.com"
	s := &service{d: &module.Deps{Config: cfg}}
	old := Settings{ConsoleBillingURL: "https://app.owletly.com/billing"}
	if got := s.staleConsoleURLs(old); len(got) != 0 {
		t.Fatalf("without OWLETLY_CONSOLE_URL: %v", got)
	}
	s.d.Config.ConsoleURL = "https://console.example.net"
	if got := s.staleConsoleURLs(old); !slices.Equal(got, []string{"console_billing_url"}) {
		t.Fatalf("moved console: %v", got)
	}
	_, resolved := s.publicURLs("", "")
	if got := s.staleConsoleURLs(Settings{ConsoleBillingURL: resolved}); len(got) != 0 || resolved != "https://console.example.net/billing" {
		t.Fatalf("the default %q: %v", resolved, got)
	}
}
