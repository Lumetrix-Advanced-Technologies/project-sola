package testkit

import (
	"slices"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/config"
)

// ProdURLs is config.Default() as a production deployment at owletly.com: the checkout on https://pay.owletly.com, the
// API on https://api.owletly.com, no OWLETLY_CONSOLE_URL.
func ProdURLs() config.Config {
	c := config.Default()
	c.Env, c.PublicBaseURL, c.PublicAPIURL = config.EnvProd, "https://pay.owletly.com", "https://api.owletly.com"
	return c
}

// StaleConsoleURLs checks a module's stale_console_urls health (deploy §1.7) on cfg, the module's configuration: a
// console setting set by hand before the console moved (old, which stale reads as that setting) is named, as want,
// only once OWLETLY_CONSOLE_URL is set (to https://console.example.net, on cfg), and the module's default after the move
// (resolved) is wantDefault and never stale: a value that corrects a guess is the operator's fix.
func StaleConsoleURLs(t testing.TB, cfg *config.Config, stale func(setting string) []string, old, want string, resolved func() string, wantDefault string) {
	t.Helper()
	if got := stale(old); len(got) != 0 {
		t.Fatalf("without OWLETLY_CONSOLE_URL: %v", got)
	}
	cfg.ConsoleURL = "https://console.example.net"
	if got := stale(old); !slices.Equal(got, []string{want}) {
		t.Fatalf("moved console: %v", got)
	}
	if r := resolved(); r != wantDefault || len(stale(r)) != 0 {
		t.Fatalf("the default %q: %v", r, stale(r))
	}
}
