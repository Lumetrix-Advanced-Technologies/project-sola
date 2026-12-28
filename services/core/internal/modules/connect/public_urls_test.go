package connect

import (
	"slices"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// EDGE-7: callback_base_url and console_url left at their development defaults come from the deployment on a
// production server (the API's public origin; the console's origin + /apps), so a fresh install never registers
// localhost redirect and webhook URLs; an operator's own value always wins, and development keeps the dev server.
func TestPublicURLsFollowTheDeployment(t *testing.T) {
	prod := config.Default()
	prod.Env, prod.PublicBaseURL, prod.PublicAPIURL = config.EnvProd, "https://pay.owletly.com", "https://api.owletly.com"
	for _, tc := range []struct {
		name                   string
		cfg                    config.Config
		callback, console      string
		wantCallback, wantBack string
	}{
		{"dev keeps the dev server", config.Default(), devCallbackBaseURL, devConsoleURL, devCallbackBaseURL, devConsoleURL},
		{"prod at the defaults", prod, devCallbackBaseURL, devConsoleURL, "https://api.owletly.com", "https://app.owletly.com/apps"},
		{"prod at the defaults with a trailing slash", prod, devCallbackBaseURL + "/", devConsoleURL + "/", "https://api.owletly.com", "https://app.owletly.com/apps"},
		{"prod with OWLETLY_CONSOLE_URL", func() config.Config { c := prod; c.ConsoleURL = "https://console.example.net"; return c }(),
			devCallbackBaseURL, devConsoleURL, "https://api.owletly.com", "https://console.example.net/apps"},
		{"dev with OWLETLY_CONSOLE_URL", func() config.Config { c := config.Default(); c.ConsoleURL = "http://localhost:3000"; return c }(),
			devCallbackBaseURL, devConsoleURL, devCallbackBaseURL, "http://localhost:3000/apps"},
		{"an operator's values win", prod, "https://hooks.example.org", "https://app.example.org/apps", "https://hooks.example.org", "https://app.example.org/apps"},
	} {
		cb, back := publicURLs(tc.callback, tc.console, tc.cfg)
		if cb != tc.wantCallback || back != tc.wantBack {
			t.Errorf("%s: %q %q, want %q %q", tc.name, cb, back, tc.wantCallback, tc.wantBack)
		}
	}
	// health names a localhost value an operator left on a production server (the defaults never are: they resolve)
	s := &service{d: &module.Deps{Config: prod}}
	if got := s.unreachableURLs(Settings{CallbackBaseURL: "http://localhost:8080", ConsoleURL: "https://app.owletly.com/apps"}); !slices.Equal(got, []string{"callback_base_url"}) {
		t.Fatalf("unreachable %v", got)
	}
	if got := s.unreachableURLs(Settings{CallbackBaseURL: "https://api.owletly.com", ConsoleURL: "http://127.0.0.1:5173/apps"}); !slices.Equal(got, []string{"console_url"}) {
		t.Fatalf("unreachable %v", got)
	}
	s.d.Config = config.Default()
	if got := s.unreachableURLs(Settings{CallbackBaseURL: devCallbackBaseURL, ConsoleURL: devConsoleURL}); len(got) != 0 {
		t.Fatalf("dev unreachable %v", got)
	}
}

// deploy §1.7: a console_url set by hand (the old §6.4 step, https://app.owletly.com/apps) keeps winning after the
// console moved to OWLETLY_CONSOLE_URL, so health names it; the development default resolves to the new console and
// never is stale, and nothing is without OWLETLY_CONSOLE_URL.
func TestStaleConsoleURLs(t *testing.T) {
	prod := config.Default()
	prod.Env, prod.PublicBaseURL, prod.PublicAPIURL = config.EnvProd, "https://pay.owletly.com", "https://api.owletly.com"
	s := &service{d: &module.Deps{Config: prod}}
	old := Settings{ConsoleURL: "https://app.owletly.com/apps"}
	if got := s.staleConsoleURLs(old); len(got) != 0 {
		t.Fatalf("without OWLETLY_CONSOLE_URL: %v", got)
	}
	s.d.Config.ConsoleURL = "https://console.example.net"
	if got := s.staleConsoleURLs(old); !slices.Equal(got, []string{"console_url"}) {
		t.Fatalf("moved console: %v", got)
	}
	_, back := publicURLs(devCallbackBaseURL, devConsoleURL, s.d.Config)
	if got := s.staleConsoleURLs(Settings{ConsoleURL: back}); len(got) != 0 || back != "https://console.example.net/apps" {
		t.Fatalf("the default %q: %v", back, got)
	}
}
