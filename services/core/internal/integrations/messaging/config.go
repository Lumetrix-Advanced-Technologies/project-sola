// Package messaging holds Owletly's own email and SMS transports (P2-12: self-managed email and SMS, founders
// 2026-12-07; A-27; ADR-0026 §3). It is used only by the notify module (internal/modules/notify), which owns the
// templates, the queue, rate limits, opt-outs, receipts and the audit trail; this package only moves bytes:
//
//   - Email: an SMTP submission client (STARTTLS or implicit TLS, AUTH PLAIN) towards Owletly's own mail server
//     (deploy/prod/mail: Postfix with OpenDKIM in docker-mailserver), a MIME builder (UTF-8, multipart/alternative,
//     List-Unsubscribe one-click), a bounce-mailbox reader (POP3) and a parser for delivery status notifications
//     (RFC 3464) and complaint reports (RFC 5965). A simulator captures mail in memory (dev and test).
//   - SMS: one Provider interface with adapters for two Bangladeshi A2P aggregators (SSL Wireless ISMS Plus, Alpha
//     SMS), an international route (Twilio's Messages API), the alpha-only Android phone gateway (SMS Gateway for
//     Android, local-server mode through the deploy/sms WireGuard tunnel) and a simulator; GSM-7 / UCS-2 segment
//     counting for Bangla.
//
// Transports are chosen by their own configuration (OWLETLY_SMTP_*, OWLETLY_SMS_*), never by OWLETLY_INTEGRATIONS_MODE:
// the alpha runs every commerce and payment integration on simulators but must still send real invitations to its
// testers (A-27). Without configuration every transport is the simulator, so a developer's laptop never sends real
// mail or SMS unless it is pointed at a server on purpose (deploy/mail/compose.dev.yml runs Mailpit, a local catcher).
// Secrets are read from the environment only and are never logged or returned.
package messaging

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Environment variable names (documented in kb/runbooks/email-and-sms.md §6 and deploy/mail/notify.env.example).
const (
	EnvSMTPURL      = "OWLETLY_SMTP_URL"      // smtp://user@mail.owletly.com:587 | smtps://…:465 | smtp://localhost:51025?tls=none
	EnvSMTPPassword = "OWLETLY_SMTP_PASSWORD" // overrides the URL's password (keep the URL itself non-secret)

	EnvBounceURL      = "OWLETLY_MAIL_BOUNCE_URL"      // pop3s://bounces%40owletly.com@mail.owletly.com:995
	EnvBouncePassword = "OWLETLY_MAIL_BOUNCE_PASSWORD" // overrides the URL's password

	EnvSSLWirelessToken = "OWLETLY_SMS_SSLWIRELESS_API_TOKEN"
	EnvSSLWirelessSID   = "OWLETLY_SMS_SSLWIRELESS_SID"
	EnvSSLWirelessURL   = "OWLETLY_SMS_SSLWIRELESS_URL"

	EnvAlphaSMSKey    = "OWLETLY_SMS_ALPHASMS_API_KEY"
	EnvAlphaSMSSender = "OWLETLY_SMS_ALPHASMS_SENDER_ID"
	EnvAlphaSMSURL    = "OWLETLY_SMS_ALPHASMS_URL"

	EnvTwilioSID     = "OWLETLY_SMS_TWILIO_ACCOUNT_SID"
	EnvTwilioToken   = "OWLETLY_SMS_TWILIO_AUTH_TOKEN"
	EnvTwilioFrom    = "OWLETLY_SMS_TWILIO_FROM"
	EnvTwilioService = "OWLETLY_SMS_TWILIO_MESSAGING_SERVICE_SID"
	EnvTwilioURL     = "OWLETLY_SMS_TWILIO_URL"

	EnvAndroidURL        = "OWLETLY_SMS_ANDROID_URL"
	EnvAndroidUser       = "OWLETLY_SMS_ANDROID_USERNAME"
	EnvAndroidPassword   = "OWLETLY_SMS_ANDROID_PASSWORD"
	EnvAndroidWebhookKey = "OWLETLY_SMS_ANDROID_WEBHOOK_KEY"
	EnvAndroidSIM        = "OWLETLY_SMS_ANDROID_SIM"

	EnvAllowRealSMSInDev = "OWLETLY_SMS_ALLOW_REAL_IN_DEV"

	EnvFeedbackSlackURL   = "OWLETLY_FEEDBACK_SLACK_WEBHOOK_URL"
	EnvFeedbackTGToken    = "OWLETLY_FEEDBACK_TELEGRAM_BOT_TOKEN"
	EnvFeedbackTGChatID   = "OWLETLY_FEEDBACK_TELEGRAM_CHAT_ID"
	EnvFeedbackTGEndpoint = "OWLETLY_FEEDBACK_TELEGRAM_URL" // default https://api.telegram.org (tests point it elsewhere)
)

// SMS provider names (the notify module's `sms_routes` setting lists them in order of preference).
const (
	ProviderSimulator   = "simulator"
	ProviderSSLWireless = "sslwireless"
	ProviderAlphaSMS    = "alphasms"
	ProviderTwilio      = "twilio"
	ProviderAndroid     = "android"
)

// TLS modes of an SMTP or POP3 connection.
const (
	TLSStartTLS = "starttls" // plain connect, then STARTTLS / STLS (required: refuses a server without it)
	TLSImplicit = "implicit" // TLS from the first byte (smtps 465, pop3s 995)
	TLSNone     = "none"     // no TLS: a local catcher (Mailpit) or a test server; refused in production
)

// ServerConfig is an SMTP or POP3 endpoint parsed from a URL.
type ServerConfig struct {
	Host       string
	Port       int
	TLS        string // TLSStartTLS | TLSImplicit | TLSNone
	ServerName string // certificate name to verify (default Host)
	CAFile     string // extra CA bundle to trust (a rehearsal with Caddy's local CA); "" = system roots
	Username   string
	Password   string
	HELO       string // EHLO name (SMTP only; default "localhost")
}

// Addr is host:port.
func (s ServerConfig) Addr() string { return net.JoinHostPort(s.Host, strconv.Itoa(s.Port)) }

// Configured reports whether the endpoint is set.
func (s ServerConfig) Configured() bool { return s.Host != "" }

// Redacted describes the endpoint without its password (logs, ops).
func (s ServerConfig) Redacted() string {
	if !s.Configured() {
		return ""
	}
	u := s.Username
	if u != "" {
		u += "@"
	}
	return fmt.Sprintf("%s%s (tls=%s)", u, s.Addr(), s.TLS)
}

// SSLWirelessConfig is SSL Wireless ISMS Plus (Bangladesh, A2P aggregator).
type SSLWirelessConfig struct{ APIToken, SID, URL string }

// AlphaSMSConfig is Alpha SMS (sms.net.bd, Bangladesh).
type AlphaSMSConfig struct{ APIKey, SenderID, URL string }

// TwilioConfig is the international route (Twilio Programmable Messaging).
type TwilioConfig struct{ AccountSID, AuthToken, From, MessagingServiceSID, URL string }

// AndroidConfig is SMS Gateway for Android (local-server mode) reached through the deploy/sms tunnel. Alpha only.
type AndroidConfig struct {
	URL, Username, Password, WebhookKey string
	SIM                                 int
}

// FeedbackForwardConfig are the optional team-chat webhooks feedback is forwarded to (besides email).
type FeedbackForwardConfig struct {
	SlackWebhookURL, TelegramBotToken, TelegramChatID, TelegramURL string
}

// Config is every transport setting read from the environment.
type Config struct {
	SMTP              ServerConfig
	Bounce            ServerConfig
	SSLWireless       SSLWirelessConfig
	AlphaSMS          AlphaSMSConfig
	Twilio            TwilioConfig
	Android           AndroidConfig
	AllowRealSMSInDev bool
	Feedback          FeedbackForwardConfig
	// Errors found while parsing (a malformed URL): Validate reports them.
	parseErrs []error
}

// FromEnv reads the configuration from the process environment.
func FromEnv() Config { return FromLookup(os.Getenv) }

// FromLookup reads the configuration through get (tests pass a map's lookup).
func FromLookup(get func(string) string) Config {
	var c Config
	v := func(k string) string { return strings.TrimSpace(get(k)) }
	if raw := v(EnvSMTPURL); raw != "" {
		s, err := ParseServerURL(raw, "smtp")
		if err != nil {
			c.parseErrs = append(c.parseErrs, fmt.Errorf("%s: %w", EnvSMTPURL, err))
		} else {
			if p := get(EnvSMTPPassword); p != "" {
				s.Password = p
			}
			c.SMTP = s
		}
	}
	if raw := v(EnvBounceURL); raw != "" {
		s, err := ParseServerURL(raw, "pop3")
		if err != nil {
			c.parseErrs = append(c.parseErrs, fmt.Errorf("%s: %w", EnvBounceURL, err))
		} else {
			if p := get(EnvBouncePassword); p != "" {
				s.Password = p
			}
			c.Bounce = s
		}
	}
	c.SSLWireless = SSLWirelessConfig{APIToken: v(EnvSSLWirelessToken), SID: v(EnvSSLWirelessSID), URL: v(EnvSSLWirelessURL)}
	c.AlphaSMS = AlphaSMSConfig{APIKey: v(EnvAlphaSMSKey), SenderID: v(EnvAlphaSMSSender), URL: v(EnvAlphaSMSURL)}
	c.Twilio = TwilioConfig{AccountSID: v(EnvTwilioSID), AuthToken: v(EnvTwilioToken), From: v(EnvTwilioFrom),
		MessagingServiceSID: v(EnvTwilioService), URL: v(EnvTwilioURL)}
	c.Android = AndroidConfig{URL: v(EnvAndroidURL), Username: v(EnvAndroidUser), Password: get(EnvAndroidPassword),
		WebhookKey: get(EnvAndroidWebhookKey)}
	if s := v(EnvAndroidSIM); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 3 {
			c.parseErrs = append(c.parseErrs, fmt.Errorf("%s must be 1, 2 or 3, got %q", EnvAndroidSIM, s))
		} else {
			c.Android.SIM = n
		}
	}
	switch strings.ToLower(v(EnvAllowRealSMSInDev)) {
	case "1", "true", "yes":
		c.AllowRealSMSInDev = true
	}
	c.Feedback = FeedbackForwardConfig{SlackWebhookURL: v(EnvFeedbackSlackURL), TelegramBotToken: v(EnvFeedbackTGToken),
		TelegramChatID: v(EnvFeedbackTGChatID), TelegramURL: v(EnvFeedbackTGEndpoint)}
	return c
}

var (
	errNotAServerURL = errors.New("not a URL (percent-encode any '/', '?', '#' or '@' in the user name or password)")
	// an '@' that url.Parse did not read as the end of a user name and password: an unescaped '/', '?' or '#' in the
	// password moved it into the path, query or fragment, and what it read as host and port is the user name and the
	// start of the password (smtp://owletly:1234/abc@mail.test parses as host "owletly", port 1234)
	errMisreadUserinfo = errors.New("the user name or password is not where a URL expects it (percent-encode any '/', '?', '#' or '@' in them, and any '@' elsewhere)")
)

// ParseServerURL parses smtp://, smtps://, pop3:// or pop3s:// URLs. Query parameters: tls=starttls|implicit|none,
// server_name=<certificate name>, ca_file=<path>, helo=<name>. kind is "smtp" or "pop3".
func ParseServerURL(raw, kind string) (ServerConfig, error) {
	u, err := url.Parse(raw)
	if err != nil {
		// neither the URL nor the parser's detail is quoted: both may carry the password (Validate's errors reach the
		// startup log)
		return ServerConfig{}, errNotAServerURL
	}
	// an '@' url.Parse did not take as the end of the userinfo, or one left outside the authority (a user name that is
	// an e-mail address with a password holding an unescaped '/', '?' or '#': smtp://a@b.test:1234/x@mail.test parses
	// as user "a", host "b.test", port 1234), is refused before anything quotes a part of the URL (R2 F5 reviews)
	if (u.User == nil && strings.Contains(raw, "@")) || strings.ContainsRune(u.Opaque+u.EscapedPath()+u.RawQuery+u.EscapedFragment(), '@') {
		return ServerConfig{}, errMisreadUserinfo
	}
	var s ServerConfig
	defPort := 0
	switch {
	case kind == "smtp" && u.Scheme == "smtp":
		s.TLS, defPort = TLSStartTLS, 587
	case kind == "smtp" && u.Scheme == "smtps":
		s.TLS, defPort = TLSImplicit, 465
	case kind == "pop3" && u.Scheme == "pop3":
		s.TLS, defPort = TLSStartTLS, 110
	case kind == "pop3" && u.Scheme == "pop3s":
		s.TLS, defPort = TLSImplicit, 995
	default:
		return ServerConfig{}, fmt.Errorf("scheme must be %s:// or %ss://, got %q", kind, kind, u.Scheme)
	}
	s.Host = u.Hostname()
	if s.Host == "" {
		return ServerConfig{}, errors.New("host is required")
	}
	s.Port = defPort
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return ServerConfig{}, errors.New("bad port (want 1-65535)") // not quoted: it may be the start of a password
		}
		s.Port = n
	}
	if u.User != nil {
		s.Username = u.User.Username()
		s.Password, _ = u.User.Password()
	}
	q := u.Query()
	if t := strings.ToLower(q.Get("tls")); t != "" {
		switch t {
		case TLSStartTLS, TLSImplicit, TLSNone:
			s.TLS = t
		default:
			return ServerConfig{}, fmt.Errorf("tls must be starttls, implicit or none, got %q", t)
		}
	}
	s.ServerName = q.Get("server_name")
	if s.ServerName == "" {
		s.ServerName = s.Host
	}
	s.CAFile = q.Get("ca_file")
	s.HELO = q.Get("helo")
	if s.HELO == "" {
		s.HELO = "localhost"
	}
	return s, nil
}

// SMSConfigured lists the SMS providers with complete credentials (never the simulator).
func (c Config) SMSConfigured() []string {
	var out []string
	if c.SSLWireless.APIToken != "" && c.SSLWireless.SID != "" {
		out = append(out, ProviderSSLWireless)
	}
	if c.AlphaSMS.APIKey != "" {
		out = append(out, ProviderAlphaSMS)
	}
	if c.Twilio.AccountSID != "" && c.Twilio.AuthToken != "" && (c.Twilio.From != "" || c.Twilio.MessagingServiceSID != "") {
		out = append(out, ProviderTwilio)
	}
	if c.Android.URL != "" && c.Android.Username != "" && c.Android.Password != "" {
		out = append(out, ProviderAndroid)
	}
	return out
}

// Environment kinds Validate understands (the values of OWLETLY_ENV / OWLETLY_INTEGRATIONS_MODE).
const (
	envProd  = "prod"
	modeLive = "live"
)

// Validate checks the configuration for a deployment (env = OWLETLY_ENV, mode = OWLETLY_INTEGRATIONS_MODE). Errors
// refuse the start; it never prints a secret.
//
//   - a malformed URL or SIM number;
//   - production: plain SMTP / POP3 (tls=none) is refused, so passwords never cross a network in clear;
//   - live mode: the Android phone gateway is refused (alpha only: CF-10, operator terms and Bangladesh's A2P rules);
//   - the Android gateway needs its webhook signing key (receipts and STOP replies are verified);
//   - Twilio needs a sender (From or a messaging service).
func (c Config) Validate(env, mode string) error {
	errs := append([]error{}, c.parseErrs...)
	if env == envProd {
		if c.SMTP.Configured() && c.SMTP.TLS == TLSNone {
			errs = append(errs, fmt.Errorf("%s: tls=none is not allowed with OWLETLY_ENV=prod (use STARTTLS on 587 or smtps on 465)", EnvSMTPURL))
		}
		if c.Bounce.Configured() && c.Bounce.TLS == TLSNone {
			errs = append(errs, fmt.Errorf("%s: tls=none is not allowed with OWLETLY_ENV=prod (use pop3s on 995)", EnvBounceURL))
		}
	}
	if c.Android.URL != "" {
		if mode == modeLive {
			errs = append(errs, fmt.Errorf("%s: the Android phone gateway is for the internal alpha only (simulator mode); unset it before going live (CF-10)", EnvAndroidURL))
		}
		if c.Android.WebhookKey == "" {
			errs = append(errs, fmt.Errorf("%s is required with %s (delivery receipts and STOP replies are signed)", EnvAndroidWebhookKey, EnvAndroidURL))
		}
		if u, err := url.Parse(c.Android.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("%s must be an http(s) URL", EnvAndroidURL))
		}
	}
	if (c.Twilio.AccountSID != "" || c.Twilio.AuthToken != "") && c.Twilio.From == "" && c.Twilio.MessagingServiceSID == "" {
		errs = append(errs, fmt.Errorf("%s or %s is required with the Twilio route", EnvTwilioFrom, EnvTwilioService))
	}
	if (c.Feedback.TelegramBotToken == "") != (c.Feedback.TelegramChatID == "") {
		errs = append(errs, fmt.Errorf("%s and %s go together", EnvFeedbackTGToken, EnvFeedbackTGChatID))
	}
	if c.Feedback.SlackWebhookURL != "" && !strings.HasPrefix(c.Feedback.SlackWebhookURL, "https://") {
		errs = append(errs, fmt.Errorf("%s must be an https URL", EnvFeedbackSlackURL))
	}
	return errors.Join(errs...)
}
