package payments

// Live gates of payments (module.LiveGater; `owletly alpha status` / `alpha graduate`, platform/alpha; beta plan A5).
// They say whether the deployment may leave the simulators for live money on the merchants' rails (Flow B):
//
//   - the Lumetrix platform Stripe account (OWLETLY_STRIPE_*, D-1676): keys present, the key's mode (sk_live_ / sk_test_)
//     consistent with the stored mode and with what is open for live, the Connect endpoint secret present;
//   - one gate per rail (bkash, stripe, sslcommerz): payments.live_mode on — globally or for any workspace — needs the
//     rail's recorded sandbox run named in payments.open_live_rail (status.go; ADR-0021 §9);
//   - no provider account from the simulator left behind (payments.provider_accounts, mode simulator): the alpha's
//     connected accounts are purged with their workspaces by graduation; one left in live is a workspace that was never
//     an alpha one and connected on the simulator.
//
// Gates report; they never change anything.

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// globalScope is the flags' and settings' global layer.
var globalScope = uuid.Nil

// stripeKeyMode is the mode a platform Stripe key belongs to: live for sk_live_ / rk_live_ keys, test otherwise
// (config.StripeAccount.Mode; "" for no key).
func stripeKeyMode(secretKey string) string {
	if strings.TrimSpace(secretKey) == "" {
		return ""
	}
	return config.StripeAccount{SecretKey: secretKey}.Mode()
}

// liveModeRequested says where payments.live_mode is on: the global layer, and how many workspaces have their own
// override on (a tenant flag opens live money for that workspace alone, so it counts).
type liveModeRequested struct {
	Global  bool
	Tenants int64
}

func (l liveModeRequested) any() bool { return l.Global || l.Tenants > 0 }

func (l liveModeRequested) String() string {
	switch {
	case l.Global && l.Tenants > 0:
		return fmt.Sprintf("on globally and for %d workspace(s)", l.Tenants)
	case l.Global:
		return "on globally"
	case l.Tenants > 0:
		return fmt.Sprintf("on for %d workspace(s)", l.Tenants)
	}
	return "off"
}

func (s *service) liveModeRequested(ctx context.Context) (liveModeRequested, error) {
	l := liveModeRequested{Global: s.d.Flags.Enabled(ctx, globalScope, FlagLiveMode)}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.feature_flags WHERE key = $1 AND enabled AND tenant_id IS NOT NULL`,
			FlagLiveMode).Scan(&l.Tenants)
	})
	return l, err
}

// simulatedAccounts counts provider accounts connected on the simulator (every workspace).
func (s *service) simulatedAccounts(ctx context.Context) (int64, error) {
	var n int64
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM payments.provider_accounts WHERE mode = 'simulator'`).Scan(&n)
	})
	return n, err
}

// LiveGates implements module.LiveGater (see the file comment).
func (m *Module) LiveGates(ctx context.Context) []module.LiveGate {
	s := m.svc
	failed := func(key, title, detail string) []module.LiveGate {
		return []module.LiveGate{{Key: key, Module: ModuleID, Title: title, Blocking: true, Detail: detail}}
	}
	stripe, err := s.platformStripe(ctx)
	if err != nil {
		return failed("payments.settings", "Payments settings", err.Error())
	}
	rails, err := s.LiveRails(ctx)
	if err != nil {
		return failed("payments.live_rails", "The live-rail record", err.Error())
	}
	open := map[string]LiveRail{}
	for _, r := range rails {
		open[r.Provider] = r
	}
	requested, err := s.liveModeRequested(ctx)
	if err != nil {
		return failed("payments.live_mode", "Flag payments.live_mode", err.Error())
	}
	g := stripeGates(stripe, open, requested)
	for _, p := range knownProviders() {
		g = append(g, railGate(p, open, requested))
	}
	sim := module.LiveGate{Key: "payments.no_simulated_accounts", Module: ModuleID, Title: "No provider account from the simulator left", Blocking: true}
	if n, err := s.simulatedAccounts(ctx); err != nil {
		sim.Detail = err.Error()
	} else if n > 0 {
		sim.Detail = fmt.Sprintf("%d provider account(s) connected on the simulator are still stored: graduation purges them with their alpha workspaces; "+
			"one left afterwards belongs to a workspace that connected on the simulator and must connect again", n)
	} else {
		sim.OK, sim.Detail = true, "every stored provider account was connected on a real rail (test or live)"
	}
	return append(g, sim)
}

// stripeGates are the platform Stripe account's gates: keys present (blocking once the Stripe rail is open), the key's
// mode consistent, the Connect endpoint secret present.
func stripeGates(p StripePlatform, open map[string]LiveRail, requested liveModeRequested) []module.LiveGate {
	hasKey := strings.TrimSpace(p.SecretKey) != ""
	hasConnect := strings.TrimSpace(p.ConnectWebhookSecret) != ""
	keyMode := stripeKeyMode(p.SecretKey)
	_, stripeOpen := open[countrypack.ProviderStripe]
	keys := module.LiveGate{Key: "payments.stripe_keys", Module: ModuleID, Title: "Platform Stripe keys (OWLETLY_STRIPE_SECRET_KEY, _CONNECT_WEBHOOK_SECRET)",
		OK: p.Configured(), Blocking: stripeOpen}
	switch {
	case keys.OK:
		keys.Detail = "present (" + keyMode + " key); needed by workspaces outside Bangladesh (Stripe Connect)"
	case stripeOpen:
		keys.Detail = "the Stripe rail is open for live money but the platform keys are missing: set OWLETLY_STRIPE_SECRET_KEY and " +
			"OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET in the server .env (D-1676), or close the rail"
	default:
		keys.Detail = "reported: not needed until workspaces outside Bangladesh take payments (set OWLETLY_STRIPE_SECRET_KEY and " +
			"OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET in the server .env, D-1676, before opening the Stripe rail)"
	}
	mode := module.LiveGate{Key: "payments.stripe_mode", Module: ModuleID, Title: "Platform Stripe key mode consistent (sk_live_ only with live mode)", Blocking: true}
	liveWanted := stripeOpen && requested.any()
	switch {
	case !hasKey:
		mode.OK, mode.Detail = true, "no platform Stripe key"
	case keyMode == "live" && !liveWanted:
		why := "the Stripe rail is not open (no sandbox run named in payments.open_live_rail)"
		if stripeOpen {
			why = "payments.live_mode is off"
		}
		mode.Detail = "a LIVE key is configured while " + why + ": every Stripe request would be refused (live_mode_gated); keep the test key until the rail opens"
	case keyMode == "test" && liveWanted:
		mode.Detail = "the Stripe rail is open and payments.live_mode is " + requested.String() + " but the platform key is a TEST key: " +
			"set the live key (OWLETLY_STRIPE_SECRET_KEY=sk_live_…, OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET of the live Connect endpoint)"
	default:
		mode.OK, mode.Detail = true, keyMode+" key with "+keyMode+" mode"
	}
	connect := module.LiveGate{Key: "payments.stripe_connect_secret", Module: ModuleID, Title: "Stripe Connect endpoint secret (POST /hooks/payments/stripe)", Blocking: true}
	switch {
	case !hasKey:
		connect.OK, connect.Detail = true, "no platform Stripe key: no Connect endpoint to verify"
	case hasConnect:
		connect.OK, connect.Detail = true, "present: Connect webhooks are verified before they are parsed"
	default:
		connect.Detail = "a platform Stripe key without the Connect endpoint secret: every Connect webhook would be refused; set " +
			"OWLETLY_STRIPE_CONNECT_WEBHOOK_SECRET (whsec_… of the endpoint https://<core>/hooks/payments/stripe) in the server .env"
	}
	return []module.LiveGate{keys, mode, connect}
}

// railGate is one rail's gate: live money requested (payments.live_mode on anywhere) needs the rail's recorded run.
func railGate(provider string, open map[string]LiveRail, requested liveModeRequested) module.LiveGate {
	g := module.LiveGate{Key: "payments.live_rail." + provider, Module: ModuleID, Title: "Rail " + provider + ": a recorded sandbox run before live money",
		Blocking: true}
	r, isOpen := open[provider]
	switch {
	case isOpen && requested.any():
		g.OK = true
		g.Detail = fmt.Sprintf("open for live money: sandbox run %q (opened by %s on %s); payments.live_mode %s", r.SandboxRun, r.OpenedBy,
			r.OpenedAt.UTC().Format("2006-01-02"), requested)
	case isOpen:
		g.OK = true
		g.Detail = fmt.Sprintf("sandbox run %q recorded (opened by %s on %s); payments.live_mode is off, so no live money yet", r.SandboxRun,
			r.OpenedBy, r.OpenedAt.UTC().Format("2006-01-02"))
	case requested.any():
		g.Detail = "payments.live_mode is " + requested.String() + " with no recorded sandbox run for " + provider + ": record the run in " +
			"kb/logbook/sandbox-runs.md (payments.md §9) and name its heading in payments.open_live_rail, or switch the flag off"
	default:
		g.OK = true
		g.Detail = "closed: no live money on this rail until its sandbox run is recorded and named in payments.open_live_rail (and payments.live_mode is on)"
	}
	return g
}
