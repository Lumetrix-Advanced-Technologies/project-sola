package integrations

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
)

func TestHubCommerceSimulatorMode(t *testing.T) {
	h := NewHub(Options{WebhookSecret: "link-secret-0123456789abcdef0123456789"})
	for _, p := range commerce.PlatformNames() {
		a, err := h.CommerceAuthorizer(p, commerce.Config{})
		if err != nil || a == nil {
			t.Fatalf("%s authorizer: %v", p, err)
		}
		if _, ok := h.CommerceVerifier(p); !ok {
			t.Fatalf("%s verifier", p)
		}
	}
	if h.CommerceSimulator() != h.CommerceSimulator() {
		t.Fatal("one shared simulator")
	}
	if _, err := h.Commerce("ebay", commerce.Config{}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("unknown platform: %v", err)
	}
	if _, err := h.CommerceAuthorizer("ebay", commerce.Config{}); err == nil {
		t.Fatal("unknown platform authorizer")
	}
	found := false
	for _, k := range h.Kinds() {
		if k.Kind == KindCommerce && k.Owner == "connect" {
			found = true
		}
	}
	if !found {
		t.Fatal("commerce kind listed for ops")
	}
}

func TestHubCommerceLiveModeWithoutAdapter(t *testing.T) {
	h := NewHub(Options{Mode: config.ModeLive})
	checked := 0
	for _, p := range commerce.Profiles() {
		if _, registered := commerce.Lookup(p.Platform); registered {
			if !h.CommerceLive(p.Platform) {
				t.Fatalf("%s: registered live adapter not reported live", p.Platform)
			}
			continue
		}
		checked++
		if _, err := h.Commerce(p.Platform, commerce.Config{Grant: commerce.Grant{AccessToken: "x"}}); !apperr.HasCode(err, "integration_not_configured") {
			t.Fatalf("%s: live without adapter: %v", p.Platform, err)
		}
		if _, err := h.CommerceAuthorizer(p.Platform, commerce.Config{}); !apperr.HasCode(err, "integration_not_configured") {
			t.Fatalf("%s: live authorizer: %v", p.Platform, err)
		}
		if _, ok := h.CommerceVerifier(p.Platform); ok {
			t.Fatalf("%s: live verifier without adapter", p.Platform)
		}
		if h.CommerceLive(p.Platform) {
			t.Fatalf("%s: reported live without an adapter", p.Platform)
		}
	}
	t.Logf("%d platforms without a live adapter checked", checked)
}

// The simulator's webhooks are POSTed to <SelfURL>/hooks/connect/simulator with the signature header.
func TestHubCommerceSimulatorDeliversToSelf(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/hooks/connect/simulator" || r.Header.Get(ikit.SignatureHeader) == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		hits.Add(1)
	}))
	defer srv.Close()
	h := NewHub(Options{WebhookSecret: "link-secret-0123456789abcdef0123456789", SelfURL: srv.URL})
	sim := h.CommerceSimulator()
	ev := commerce.WebhookEvent{ID: "simevt_x", Platform: commerce.PlatformShopify, Topic: commerce.TopicOrderCreated, AccountID: "shopify-bdt-1"}
	body, hdr := sim.SignedWebhook(ev)
	d := h.commerceDeliverer()
	if d == nil {
		t.Fatal("deliverer")
	}
	if err := d(context.Background(), body, hdr); err != nil || hits.Load() != 1 {
		t.Fatalf("delivery: %v hits=%d", err, hits.Load())
	}
	// override (tests: in-process)
	var got int
	h.SetCommerceDeliverer(func(context.Context, []byte, http.Header) error { got++; return nil })
	h.SetCommerceDeliverer(nil)
	if h.commerceDeliverer() == nil || got != 0 {
		t.Fatal("reset to the default deliverer")
	}
}
