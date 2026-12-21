package billing

import (
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// Early warning when one of the team's own Bangladeshi wallets has no credentials (founders' P3-13 clean-up 4,
// D-1098; it replaces D-551's "degraded only when NEITHER wallet is configured"): outside simulator mode, a wallet
// whose provider switch is on but whose platform credentials are incomplete degrades billing's health at once and is
// named in its details, so ops fixes it before a customer is offered a wallet that cannot collect. A wallet switched
// off on purpose (billing.provider.<name>.enabled) is not a warning.
func walletsMissingCredentials(cfg Settings, enabled func(provider string) bool) []string {
	missing := []string{}
	for _, n := range railProviders(countrypack.RailBkash) {
		if enabled(n) && !cfg.credentialsComplete(n) {
			missing = append(missing, n)
		}
	}
	return missing
}
