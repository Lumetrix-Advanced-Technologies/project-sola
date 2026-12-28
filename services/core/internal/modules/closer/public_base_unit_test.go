package closer

import (
	"testing"

	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// EDGE-7: without meta_public_base_url and without connect's Meta app, the data deletion status page is on
// owletly-core's public API origin (which serves /public/v1), not on the checkout's host (a static host once the web
// apps are hosted apart from the API).
func TestDeletionStatusURLFallsBackToTheAPIOrigin(t *testing.T) {
	cfg := config.Default()
	cfg.Env, cfg.PublicBaseURL, cfg.PublicAPIURL = config.EnvProd, "https://pay.owletly.com", "https://api.owletly.com"
	s := &service{d: &module.Deps{Config: cfg, Ports: ports.NewRegistry()}}
	if got := s.deletionStatusURL(Settings{}, "ABC"); got != "https://api.owletly.com"+MetaDataDeletionPath+"/ABC" {
		t.Fatalf("status URL %q", got)
	}
	if got := s.deletionStatusURL(Settings{MetaPublicBaseURL: "https://hooks.example.org/"}, "ABC"); got != "https://hooks.example.org"+MetaDataDeletionPath+"/ABC" {
		t.Fatalf("setting ignored: %q", got)
	}
}
