package notify

import (
	"crypto/hmac"
	"crypto/sha256"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/platform/config"
)

// transports are the email and SMS routes built from the server's environment (messaging.Config). They never
// depend on OWLETLY_INTEGRATIONS_MODE (see the messaging package doc); dev and test refuse real SMS routes unless
// OWLETLY_SMS_ALLOW_REAL_IN_DEV=1, and live mode refuses the Android gateway (Validate).
type transports struct {
	cfg      messaging.Config
	mailer   messaging.Mailer
	mailSim  *messaging.MailSimulator // set when mailer is the simulator
	sms      map[string]messaging.SMSProvider
	smsSim   *messaging.SMSSimulator
	receipts map[string]messaging.ReceiptParser
	pollers  map[string]messaging.StatusPoller
	bounce   *messaging.BounceReader
	chat     []messaging.ChatForwarder
	ignored  []string // real SMS providers configured but refused here (dev/test)
}

// simKey derives the simulator receipts' signing key from OWLETLY_LINK_SECRET (like the payment simulators).
func simKey(linkSecret string) []byte {
	m := hmac.New(sha256.New, []byte(linkSecret))
	m.Write([]byte("owletly:notify:sms-simulator"))
	return m.Sum(nil)
}

func buildTransports(mc messaging.Config, c config.Config, log *slog.Logger) (*transports, error) {
	if err := mc.Validate(c.Env, c.IntegrationsMode); err != nil {
		return nil, err
	}
	t := &transports{cfg: mc, sms: map[string]messaging.SMSProvider{}, receipts: map[string]messaging.ReceiptParser{},
		pollers: map[string]messaging.StatusPoller{}}
	if mc.SMTP.Configured() {
		m, err := messaging.NewSMTPMailer(mc.SMTP, 30*time.Second)
		if err != nil {
			return nil, err
		}
		t.mailer = m
	} else {
		t.mailSim = messaging.NewMailSimulator(200)
		t.mailer = t.mailSim
	}
	if mc.Bounce.Configured() {
		r, err := messaging.NewBounceReader(mc.Bounce, time.Minute)
		if err != nil {
			return nil, err
		}
		t.bounce = r
	}
	t.smsSim = messaging.NewSMSSimulator(simKey(c.LinkSecret))
	t.sms[messaging.ProviderSimulator] = t.smsSim
	t.receipts[messaging.ProviderSimulator] = t.smsSim
	realAllowed := c.Env == config.EnvProd || mc.AllowRealSMSInDev
	callback := strings.TrimRight(c.APIBaseURL(), "/") + "/hooks/notify/sms/" + messaging.ProviderTwilio
	for _, name := range mc.SMSConfigured() {
		if !realAllowed {
			t.ignored = append(t.ignored, name)
			continue
		}
		switch name {
		case messaging.ProviderSSLWireless:
			t.sms[name] = messaging.NewSSLWireless(mc.SSLWireless, nil)
		case messaging.ProviderAlphaSMS:
			p := messaging.NewAlphaSMS(mc.AlphaSMS, nil)
			t.sms[name], t.pollers[name] = p, p
		case messaging.ProviderTwilio:
			p := messaging.NewTwilio(mc.Twilio, nil, callback)
			t.sms[name], t.receipts[name] = p, p
		case messaging.ProviderAndroid:
			p := messaging.NewAndroid(mc.Android, nil)
			t.sms[name], t.receipts[name] = p, p
		}
	}
	if len(t.ignored) > 0 && log != nil {
		log.Warn("notify: real SMS routes are configured but ignored outside production (set OWLETLY_SMS_ALLOW_REAL_IN_DEV=1 to use them)",
			"providers", strings.Join(t.ignored, ","))
	}
	t.chat = messaging.ChatForwarders(mc.Feedback, nil)
	return t, nil
}

// realEmail reports whether email leaves the server.
func (t *transports) realEmail() bool { return t.mailer != nil && t.mailer.Real() }

// realSMS lists the real SMS routes.
func (t *transports) realSMS() []string {
	var out []string
	for n, p := range t.sms {
		if p.Real() {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// smsRoute returns the providers to try for a destination: the configured ones listed in routes (in order); the
// simulator when none of them is configured.
func (t *transports) smsRoute(routes map[string][]string, phone string) []messaging.SMSProvider {
	key := countryOfPhone(phone)
	names := routes[key]
	if len(names) == 0 {
		names = routes["default"]
	}
	var out []messaging.SMSProvider
	for _, n := range names {
		if p, ok := t.sms[n]; ok && p.Real() {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		out = append(out, t.smsSim)
	}
	return out
}

// Status describes the transports for ops and health (never a secret).
type TransportStatus struct {
	Email struct {
		Transport string `json:"transport"` // smtp | simulator
		Server    string `json:"server,omitempty"`
		Bounces   string `json:"bounces,omitempty"`
	} `json:"email"`
	SMS struct {
		Real    []string `json:"real"`
		Ignored []string `json:"ignored,omitempty"`
	} `json:"sms"`
	Chat []string `json:"chat,omitempty"`
}

func (t *transports) status() TransportStatus {
	var s TransportStatus
	s.Email.Transport = t.mailer.Name()
	if t.realEmail() {
		s.Email.Server = t.cfg.SMTP.Redacted()
	}
	if t.bounce != nil {
		s.Email.Bounces = t.cfg.Bounce.Redacted()
	}
	s.SMS.Real = t.realSMS()
	s.SMS.Ignored = t.ignored
	for _, c := range t.chat {
		s.Chat = append(s.Chat, c.Name())
	}
	return s
}
