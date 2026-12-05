package connect

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Demo data (`owletly seed`, idempotent; simulator mode only): the demo workspace gets two simulated channels —
// "Dhaka Threads on Shopify" and "Dhaka Threads on Daraz" — with four demo products published (linked listings,
// quantities pushed) and a few buyer orders imported through the real sync path, so the console shows real data.
// A second run finds the connections and changes nothing.

var seedChannels = []struct{ platform, name string }{
	{commerce.PlatformShopify, "Dhaka Threads on Shopify"},
	{commerce.PlatformDaraz, "Dhaka Threads on Daraz"},
}

// Seed implements module.Seeder.
func (m *Module) Seed(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	s := m.svc
	if s == nil {
		s = newService(d)
	}
	if !s.d.Integr.Simulated() {
		d.Log.Info("connect seed: live mode; no simulated channels seeded")
		return nil
	}
	ctx = audit.WithActor(ctx, audit.System("seed"))
	existing, err := s.List(ctx, tenantID, false)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, c := range existing {
		have[c.Platform] = true
	}
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		d.Log.Info("connect seed: no catalog; skipped")
		return nil
	}
	products, err := cat.SearchProducts(ctx, tenantID, "", 8)
	if err != nil {
		return err
	}
	inv, _ := ports.Get[contracts.Inventory](s.d.Ports)
	var pick []uuid.UUID
	for _, p := range products {
		if !p.Tracked || !p.Active {
			continue
		}
		if inv != nil {
			if a, err := inv.Available(ctx, tenantID, p.ID, nil); err != nil || a.Whole() < 3 {
				continue
			}
		}
		pick = append(pick, p.ID)
		if len(pick) == 4 {
			break
		}
	}
	// the seed runs in the CLI: simulator webhooks stay in this process (the server's simulator does not know them)
	s.d.Integr.SetCommerceDeliverer(func(context.Context, []byte, http.Header) error { return nil })
	defer s.d.Integr.SetCommerceDeliverer(nil)
	for i, ch := range seedChannels {
		if have[ch.platform] {
			continue
		}
		c, err := s.seedConnection(ctx, tenantID, ch.platform, ch.name)
		if err != nil {
			return fmt.Errorf("connect seed: %s: %w", ch.platform, err)
		}
		if len(pick) == 0 {
			continue
		}
		if _, err := s.Publish(ctx, tenantID, c.ID, pick, TriggerConnect); err != nil {
			d.Log.Warn("connect seed: publish failed", "platform", ch.platform, "code", apperr.From(err).Code)
			continue
		}
		if err := s.seedOrders(ctx, tenantID, c, i+1); err != nil {
			d.Log.Warn("connect seed: orders not imported", "platform", ch.platform, "code", apperr.From(err).Code)
		}
	}
	return nil
}

// seedConnection runs the simulator's consent round trip server-side and stores the connection.
func (s *service) seedConnection(ctx context.Context, tid uuid.UUID, platform, name string) (Connection, error) {
	prof, err := profileOf(platform)
	if err != nil {
		return Connection{}, err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return Connection{}, err
	}
	sim := s.d.Integr.CommerceSimulator()
	auth, err := sim.Authorizer(platform)
	if err != nil {
		return Connection{}, err
	}
	state, _ := commerce.NewState()
	verifier, challenge, _ := commerce.NewPKCE()
	redirect := cfg.CallbackBaseURL + CallbackPath
	currency := "BDT"
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if p, err := ws.Profile(ctx, tid); err == nil && p.Currency != "" {
			currency = p.Currency
		}
	}
	authURL, err := auth.AuthorizeURL(commerce.AuthRequest{State: state, RedirectURI: redirect, CodeChallenge: challenge, Currency: currency})
	if err != nil {
		return Connection{}, err
	}
	u, err := url.Parse(authURL)
	if err != nil {
		return Connection{}, err
	}
	view, err := sim.ConsentPage(u.Query(), "")
	if err != nil {
		return Connection{}, err
	}
	next, err := sim.Approve(commerce.ConsentDecision{View: view, Allow: true, ShopName: name})
	if err != nil {
		return Connection{}, err
	}
	nu, _ := url.Parse(next)
	g, err := auth.Exchange(ctx, commerce.Callback{Code: nu.Query().Get("code"), State: state, Verifier: verifier, RedirectURI: redirect})
	if err != nil {
		return Connection{}, err
	}
	return s.createConnection(ctx, tid, prof, stateRow{ID: ids.New(), Platform: platform, DisplayName: name, CreatedBy: "seed"}, g, "oauth")
}

// seedOrders has n buyers order on the channel and imports them through the normal pull.
func (s *service) seedOrders(ctx context.Context, tid uuid.UUID, c Connection, n int) error {
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return err
	}
	ctl, ok := commerce.AsSimControl(p)
	if !ok {
		return nil
	}
	var links []Link
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		links, err = listLinks(ctx, tx, c.ID, LinkLinked, 50)
		return err
	}); err != nil || len(links) == 0 {
		return err
	}
	for i := 0; i < n; i++ {
		l := links[i%len(links)]
		if _, err := ctl.SimulateOrder(ctx, commerce.SimOrderSpec{Lines: []commerce.SimOrderLine{{ExternalVariantID: l.ExternalVariantID, Quantity: 1}}}); err != nil {
			return err
		}
	}
	if err := s.PullOrders(ctx, tid, c.ID, TriggerConnect); err != nil {
		return err
	}
	return s.PushInventory(ctx, tid, c.ID, TriggerConnect, true)
}
