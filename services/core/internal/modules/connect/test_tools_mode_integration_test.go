package connect_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// D-851 adapted to A-01 option 2 (founders, 2026-12-07): the TEST tools (TEST orders and payouts through
// connect.simulate, the payment simulator's TEST page) follow the INTEGRATIONS MODE, not OWLETLY_ENV. On the alpha —
// OWLETLY_ENV=prod in simulator mode — they work; once the system is switched to live they are gone (404), whatever
// the environment says.
func TestTestToolsFollowTheIntegrationsMode(t *testing.T) {
	t.Run("prod in simulator mode (the alpha)", func(t *testing.T) {
		// OWLETLY_ENV=prod with the simulator hub (the alpha's configuration also sets OWLETLY_ALPHA=1, which closes
		// sign-up; the world signs its workspace up, so the acknowledgement is left out here: the tools do not read it)
		w := newWorldOpts(t, []testkit.Option{testkit.WithConfig(func(c *config.Config) { c.Env = config.EnvProd })}, connect.New())
		tee := w.product("ALPHA-TEE", 90000, 5)
		shop := w.connectPlatform(commerce.PlatformShopify)
		w.settle()
		l := linkFor(t, w.publishTo(shop, tee), tee)
		w.call("POST", "/v1/connect/connections/"+shop.String()+"/simulate",
			map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1)}}, 200)
	})
	t.Run("live mode", func(t *testing.T) {
		env := testkit.NewWith(t, []module.Module{connect.New(), payments.New()}, []testkit.Option{
			testkit.WithIntegrationsMode(config.ModeLive),
			testkit.WithConfig(func(c *config.Config) { c.Env = config.EnvProd }),
		})
		tok := env.Token(t)
		rec := env.Do(t, "POST", "/v1/connect/connections/"+uuid.NewString()+"/simulate", tok,
			map[string]any{"action": "order", "order": map[string]any{"lines": []any{}}})
		if rec.Code != 404 {
			t.Fatalf("TEST order in live mode: %d %s", rec.Code, rec.Body)
		}
		if rec := env.Do(t, "GET", "/public/v1/payments/sim/anything", "", nil); rec.Code != 404 {
			t.Fatalf("TEST payment page in live mode: %d %s", rec.Code, rec.Body)
		}
	})
}
