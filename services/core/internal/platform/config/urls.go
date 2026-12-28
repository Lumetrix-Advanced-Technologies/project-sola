package config

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
)

// PublicBase is the public origin of a module's links (no trailing slash): the workspace's own setting when it has
// one, else OWLETLY_PUBLIC_BASE_URL.
func (c Config) PublicBase(setting string) string {
	if b := strings.TrimRight(strings.TrimSpace(setting), "/"); b != "" {
		return b
	}
	return strings.TrimRight(strings.TrimSpace(c.PublicBaseURL), "/")
}

// DeriveHost is the origin of one of Owletly's consoles next to base: the first label of base's host (pay, api, app or
// ops; none for a bare domain) swapped for label ("app" → https://app.<domain>, the port kept). A local base
// (localhost, *.localhost, a loopback address), an IP address, a host without a dot or an unparsable base gives
// fallback. It is the fallback of ConsoleBaseURL and OpsBaseURL only: OWLETLY_CONSOLE_URL and OWLETLY_OPS_URL name
// the consoles (WEB-4, EDGE-3).
func DeriveHost(base, label, fallback string) string {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Host == "" {
		return fallback
	}
	host := u.Hostname()
	if isLocalHost(host) || !strings.Contains(host, ".") {
		return fallback
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return fallback // no label to swap on an address
	}
	if first, rest, ok := strings.Cut(host, "."); ok && (first == "pay" || first == "api" || first == "app" || first == "ops") {
		host = rest
	}
	host = label + "." + host
	if p := u.Port(); p != "" {
		host = net.JoinHostPort(host, p)
	}
	return u.Scheme + "://" + host
}

// APIBaseURL is the public origin of owletly-core's API (no trailing slash): OWLETLY_PUBLIC_API_URL, else in dev and
// test http://localhost:<port of OWLETLY_HTTP_ADDR>, else OWLETLY_PUBLIC_BASE_URL (only a configuration that skipped
// Validate: a production start requires OWLETLY_PUBLIC_API_URL, EDGE-8).
func (c Config) APIBaseURL() string {
	if c.PublicAPIURL != "" {
		return c.PublicAPIURL
	}
	if c.Env == EnvDev || c.Env == EnvTest {
		if _, port, err := net.SplitHostPort(strings.TrimSpace(c.HTTPAddr)); err == nil && port != "" {
			return "http://localhost:" + port
		}
	}
	return c.PublicBaseURL
}

// DevConsoleURL is the merchant console's origin in development (apps/console's Vite dev server).
const DevConsoleURL = "http://localhost:5173"

// DevOpsURL is the ops console's origin in development (apps/ops's Vite dev server).
const DevOpsURL = "http://localhost:5174"

// ConsoleBaseURL is the public origin of the merchant console (no trailing slash), for every link that sends a
// merchant back into it (WEB-4, EDGE-3): OWLETLY_CONSOLE_URL, else (prod) the first OWLETLY_CORS_CREDENTIAL_ORIGINS
// entry, else app.<domain> derived from OWLETLY_PUBLIC_BASE_URL (DeriveHost: https://pay.<domain> →
// https://app.<domain>, the port kept), else the dev console when that base is local. The modules' own console settings (notify console_url, connect console_url, payments connect_return_url,
// billing console_billing_url, identity oauth consent_url) are overrides of it; unset, they use it (BUG-0464).
func (c Config) ConsoleBaseURL() string {
	if c.ConsoleURL != "" {
		return strings.TrimRight(c.ConsoleURL, "/")
	}
	if o := c.credentialConsole(); o != "" {
		return o
	}
	return DeriveHost(c.PublicBaseURL, "app", DevConsoleURL)
}

// credentialConsole is the first entry of OWLETLY_CORS_CREDENTIAL_ORIGINS with OWLETLY_ENV=prod ("" otherwise): only
// the merchant console gets credentialed CORS, so an operator who named it there named the console's origin, a
// better guess than a label of the checkout's host (the knowledge identity's consent redirect kept before WEB-4). In
// prod the list is always the operator's own (FromLookup drops the dev default there); outside prod it is not used,
// so the dev console default never replaces a derived app.<domain>. An entry that is not a public origin (local, with
// a path, unparsable; Validate refuses most of them anyway) is skipped.
func (c Config) credentialConsole() string {
	if c.Env != EnvProd {
		return ""
	}
	for _, o := range c.CORSCredentialOrigins {
		o = strings.TrimRight(strings.TrimSpace(o), "/")
		u, err := url.Parse(o)
		if err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.Path == "" && u.RawQuery == "" &&
			u.Fragment == "" && u.User == nil && !isLocalHost(u.Hostname()) {
			return o
		}
	}
	return ""
}

// OpsBaseURL is the public origin of the ops console (no trailing slash): OWLETLY_OPS_URL, else ops.<domain> derived
// from OWLETLY_PUBLIC_BASE_URL like ConsoleBaseURL, else the dev ops console.
func (c Config) OpsBaseURL() string {
	if c.OpsURL != "" {
		return strings.TrimRight(c.OpsURL, "/")
	}
	return DeriveHost(c.PublicBaseURL, "ops", DevOpsURL)
}

// URLWarnings are the start-up warnings about the public URLs (owletly-core logs each): with OWLETLY_ENV=prod, a
// console origin guessed because OWLETLY_CONSOLE_URL or OWLETLY_OPS_URL is unset (from the credentialed CORS list or
// the checkout's host). A wrong guess sends every e-mailed link, autopilot approval and provider return to a host
// that does not exist (WEB-4). None outside prod.
func (c Config) URLWarnings() []string {
	if c.Env != EnvProd {
		return nil
	}
	var out []string
	if c.ConsoleURL == "" {
		from := "OWLETLY_PUBLIC_BASE_URL"
		if c.credentialConsole() != "" {
			from = "the first entry of OWLETLY_CORS_CREDENTIAL_ORIGINS"
		}
		out = append(out, fmt.Sprintf("OWLETLY_CONSOLE_URL is not set: links into the merchant console use %s, derived from "+
			"%s; set it to the console's origin", c.ConsoleBaseURL(), from))
	}
	if c.OpsURL == "" {
		out = append(out, fmt.Sprintf("OWLETLY_OPS_URL is not set: links into the ops console use %s, derived from "+
			"OWLETLY_PUBLIC_BASE_URL; set it to the ops console's origin", c.OpsBaseURL()))
	}
	return out
}

// StaleConsoleURL reports whether raw, a module's own console setting an operator set (notify console_url, connect
// console_url, payments connect_return_url, billing console_billing_url, identity oauth consent_url), names another
// origin than OWLETLY_CONSOLE_URL. Such a setting wins over the deployment's console, so after the console moved it
// keeps sending owners to the old host; the modules' health reports it (stale_console_urls). Never without
// OWLETLY_CONSOLE_URL: a setting that corrects a derived guess is the operator's fix, not a leftover.
func (c Config) StaleConsoleURL(raw string) bool {
	return c.ConsoleURL != "" && otherOrigin(raw, c.ConsoleURL)
}

// StaleOpsURL is StaleConsoleURL for the ops console (notify ops_url against OWLETLY_OPS_URL).
func (c Config) StaleOpsURL(raw string) bool {
	return c.OpsURL != "" && otherOrigin(raw, c.OpsURL)
}

// otherOrigin reports whether the absolute URL raw is on another origin than origin (scheme and host compare without
// case, as origins do). An empty or relative raw is on none.
func otherOrigin(raw, origin string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	return !strings.EqualFold(u.Scheme+"://"+u.Host, strings.TrimRight(strings.TrimSpace(origin), "/"))
}

// UnreachableURL reports whether a public link built on raw reaches no one: a production deployment (OWLETLY_ENV=prod,
// not Disposable) whose raw names this machine (localhost, a loopback address). Only an operator's explicit setting can
// do that since the modules derive unset URLs from the deployment (APIBaseURL, ConsoleBaseURL; BUG-0464), so the
// payments and billing health report such a setting.
func (c Config) UnreachableURL(raw string) bool {
	if !c.IsProd() || c.Disposable() {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && u.Host != "" && isLocalHost(u.Hostname())
}

// isLocalHost reports a host that names this machine: localhost, *.localhost, a loopback or the unspecified address.
func isLocalHost(h string) bool {
	h = strings.ToLower(strings.Trim(h, "[]"))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	a, err := netip.ParseAddr(h)
	return err == nil && (a.IsLoopback() || a.IsUnspecified())
}
