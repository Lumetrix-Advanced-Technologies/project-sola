package payments

import (
	"slices"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// deploy §1.7: a connect_return_url set by hand before the console moved keeps winning over OWLETLY_CONSOLE_URL, so
// health names it; the unset default follows the console and never is stale, and nothing is without
// OWLETLY_CONSOLE_URL (a value that corrects a guess is the operator's fix).
func TestStaleConsoleURLs(t *testing.T) {
	cfg := config.Default()
	cfg.Env, cfg.PublicBaseURL, cfg.PublicAPIURL = config.EnvProd, "https://pay.owletly.com", "https://api.owletly.com"
	s := &service{d: &module.Deps{Config: cfg}}
	old := Settings{ConnectReturnURL: "https://app.owletly.com/payments/providers"}
	if got := s.staleConsoleURLs(old); len(got) != 0 {
		t.Fatalf("without OWLETLY_CONSOLE_URL: %v", got)
	}
	s.d.Config.ConsoleURL = "https://console.example.net"
	if got := s.staleConsoleURLs(old); !slices.Equal(got, []string{"connect_return_url"}) {
		t.Fatalf("moved console: %v", got)
	}
	_, resolved := s.publicURLs("", "")
	if got := s.staleConsoleURLs(Settings{ConnectReturnURL: resolved}); len(got) != 0 || resolved != "https://console.example.net/payments/providers" {
		t.Fatalf("the default %q: %v", resolved, got)
	}
}
