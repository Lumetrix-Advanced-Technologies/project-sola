package notify

import (
	"slices"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// WEB-4, EDGE-3: notify's links open the setting when an operator set one, else the deployment's console and ops
// origins (OWLETLY_CONSOLE_URL / OWLETLY_OPS_URL), else the ones derived from the checkout's host as before.
func TestConsoleAndOpsURLsFollowTheDeployment(t *testing.T) {
	cfg := config.Default()
	cfg.PublicBaseURL = "https://pay.owletly.com"
	s := &service{d: &module.Deps{Config: cfg}}
	if s.consoleURL(Settings{}) != "https://app.owletly.com" || s.opsURL(Settings{}) != "https://ops.owletly.com" {
		t.Fatalf("derived %q %q", s.consoleURL(Settings{}), s.opsURL(Settings{}))
	}
	s.d.Config.ConsoleURL, s.d.Config.OpsURL = "https://console.example.net", "https://admin.example.org"
	if s.consoleURL(Settings{}) != "https://console.example.net" || s.opsURL(Settings{}) != "https://admin.example.org" {
		t.Fatalf("configured %q %q", s.consoleURL(Settings{}), s.opsURL(Settings{}))
	}
	set := Settings{ConsoleURL: "https://shop-console.example.com/", OpsURL: "https://ops.example.com/"}
	if s.consoleURL(set) != "https://shop-console.example.com" || s.opsURL(set) != "https://ops.example.com" {
		t.Fatalf("settings %q %q", s.consoleURL(set), s.opsURL(set))
	}
	s.d.Config = config.Default() // development: the Vite dev servers
	if s.consoleURL(Settings{}) != config.DevConsoleURL || s.opsURL(Settings{}) != config.DevOpsURL {
		t.Fatalf("dev %q %q", s.consoleURL(Settings{}), s.opsURL(Settings{}))
	}
}

// deploy §1.7: console_url and ops_url set by hand keep winning after a console moved, and console_url also drives
// identity's password reset and invitation links, so health names a value on another origin than OWLETLY_CONSOLE_URL
// or OWLETLY_OPS_URL. Empty settings never are, and nothing is without the platform variable.
func TestStaleConsoleURLs(t *testing.T) {
	cfg := config.Default()
	cfg.PublicBaseURL = "https://pay.owletly.com"
	s := &service{d: &module.Deps{Config: cfg}}
	old := Settings{ConsoleURL: "https://app.owletly.com", OpsURL: "https://ops.owletly.com"}
	if got := s.staleConsoleURLs(old); len(got) != 0 {
		t.Fatalf("without the platform variables: %v", got)
	}
	s.d.Config.ConsoleURL = "https://console.example.net"
	if got := s.staleConsoleURLs(old); !slices.Equal(got, []string{"console_url"}) {
		t.Fatalf("console moved: %v", got)
	}
	s.d.Config.OpsURL = "https://admin.example.org"
	if got := s.staleConsoleURLs(old); !slices.Equal(got, []string{"console_url", "ops_url"}) {
		t.Fatalf("both moved: %v", got)
	}
	if got := s.staleConsoleURLs(Settings{ConsoleURL: "https://console.example.net/", OpsURL: "https://admin.example.org"}); len(got) != 0 {
		t.Fatalf("matching values: %v", got)
	}
	if got := s.staleConsoleURLs(Settings{}); len(got) != 0 {
		t.Fatalf("empty settings: %v", got)
	}
}
