package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// The staging set (kb/runbooks/deploy.md §7.3, deploy/prod/staging.sh; beta plan A1): the production compose in LIVE
// mode on a throwaway host, where every sandbox run of the campaign happens with each provider's TEST or sandbox
// credentials (D-1676, accounts-and-secrets.md §1.4). It is the mirror image of a live server: a live server refuses
// test credentials (PlatformCredentials.Validate), the staging set refuses the live keys it can recognise, and never
// answers the production names. Like Disposable, it is told apart by its public origins — not by a switch an env file
// could carry onto the production server by mistake: a staging set's origins all carry a `staging` label
// (app.staging.owletly.com and its siblings, NEW-2) or sit on a reserved test domain (the workstation copy on
// staging.owletly.test). The staging set is never Disposable (live mode never is): the TEST tools, the as_of levers
// and the E2E suite stay off it.

// StagingSet reports the staging set: OWLETLY_ENV=prod in live mode with every public origin (OWLETLY_PUBLIC_BASE_URL
// and, when set, OWLETLY_PUBLIC_API_URL) on a staging host. The alpha, the rehearsal and dev or test are not one.
func (c Config) StagingSet() bool {
	if c.Env != EnvProd || c.IntegrationsMode != ModeLive {
		return false
	}
	for i, raw := range []string{c.PublicBaseURL, c.PublicAPIURL} {
		if raw == "" && i > 0 {
			continue // the API origin defaults to the public base URL in prod
		}
		u, err := url.Parse(raw)
		if err != nil || !stagingHost(u.Hostname()) {
			return false
		}
	}
	return true
}

// stagingHost reports a host with a DNS label that is exactly `staging` (pay.staging.owletly.com), or one under a
// reserved test domain (staging.owletly.test). A look-alike such as owletly-staging.com is not one: the label rule is
// the same one deploy/prod/staging.sh and gen-secrets.sh --check apply to OWLETLY_DOMAIN.
func stagingHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	if reservedTestDomain(h) {
		return true
	}
	for _, label := range strings.Split(h, ".") {
		if label == "staging" {
			return true
		}
	}
	return false
}

// ValidateStaging refuses, on the staging set, the live credentials this section can recognise: Stripe's sk_/rk_/pk_
// live_ prefixes (Stripe is the one provider whose key names its mode). Real money never reaches a throwaway set.
func (c PlatformCredentials) ValidateStaging() error {
	var errs []error
	const fix = "the staging set takes TEST credentials only (sk_test_… / rk_test_…, D-1676; kb/runbooks/accounts-and-secrets.md §1.4)"
	if c.Stripe.SecretKey != "" && c.Stripe.Mode() == "live" {
		errs = append(errs, fmt.Errorf("OWLETLY_STRIPE_SECRET_KEY is a LIVE key on a staging host: %s", fix))
	}
	if strings.HasPrefix(c.Stripe.PublishableKey, "pk_live_") {
		errs = append(errs, fmt.Errorf("OWLETLY_STRIPE_PUBLISHABLE_KEY is a LIVE key on a staging host: %s", fix))
	}
	return errors.Join(errs...)
}
