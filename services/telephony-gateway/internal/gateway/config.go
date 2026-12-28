package gateway

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Config is the gateway's settings (environment, kb/runbooks/voice.md §4). The credentials follow D-1676: the
// gateway's own API key, webhook secret and caller id are the platform variables owletly-core reads too
// (OWLETLY_VOICE_GATEWAY_*), so the two sides cannot disagree; the trunk's login (OWLETLY_SIP_*) is Asterisk's.
type Config struct {
	Listen        string // OWLETLY_VOICE_LISTEN (default :8070)
	APIKey        string // OWLETLY_VOICE_GATEWAY_API_KEY: core's bearer key (required, ≥ 32 characters)
	WebhookSecret string // OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET: signs the result webhook (required, ≥ 32)
	CallerID      string // OWLETLY_VOICE_GATEWAY_CALLER_ID: the trunk number shown to the customer ("" = the trunk's)
	MediaDir      string // OWLETLY_VOICE_MEDIA_DIR: the rendered prompts, a tmpfs Asterisk mounts read-only (default /run/owletly-voice/media)

	ARIURL      string // OWLETLY_VOICE_ARI_URL (default http://voice-asterisk:8088)
	ARIUser     string // OWLETLY_VOICE_ARI_USER (default owletly)
	ARIPassword string // OWLETLY_VOICE_ARI_PASSWORD (required)
	App         string // the Stasis application (owletly-voice)
	Trunk       string // the PJSIP endpoint calls leave through (trunk)
	DialFormat  string // OWLETLY_VOICE_DIAL_FORMAT: e164 (+8801711…, default) or national (01711…)

	AllowedPrefixes []string      // OWLETLY_VOICE_ALLOWED_PREFIXES (default +8801: Bangladeshi mobiles only)
	CallbackHosts   []string      // OWLETLY_VOICE_CALLBACK_HOSTS: hosts (or origins, kept as their host) the result webhook may go to ("" = any)
	Quiet           QuietHours    // OWLETLY_VOICE_QUIET_HOURS (default 21:00-09:00) in OWLETLY_VOICE_TIMEZONE (Asia/Dhaka)
	MaxDuration     time.Duration // OWLETLY_VOICE_MAX_DURATION_SECONDS (default 180): the cap on any call, answered time
	RingTimeout     time.Duration // OWLETLY_VOICE_RING_SECONDS (default 30)
	InputTimeout    time.Duration // OWLETLY_VOICE_INPUT_SECONDS (default 8): the longest wait for a key after a question
	MaxConcurrent   int           // OWLETLY_VOICE_MAX_CONCURRENT (default 4)
	MaxPerDay       int           // OWLETLY_VOICE_MAX_CALLS_PER_DAY (default 500, rolling 24 hours)
	MaxPerNumber    int           // OWLETLY_VOICE_MAX_CALLS_PER_NUMBER (default 6 per number, rolling 24 hours)

	TTS        string // OWLETLY_VOICE_TTS (default brain,espeak)
	BrainURL   string // OWLETLY_BRAIN_URL
	BrainKey   string // OWLETLY_BRAIN_API_KEY
	BrainVoice string // OWLETLY_VOICE_TTS_VOICE: a voice of the brain's speech server ("" = its default)
	EspeakBin  string // OWLETLY_VOICE_ESPEAK_BIN (default espeak-ng)
	StateDir   string // OWLETLY_VOICE_STATE_DIR (default /var/lib/owletly-voice; "" = memory only)
	Retention  time.Duration
	Drain      time.Duration // OWLETLY_VOICE_DRAIN_SECONDS (default 60): how long a stop waits for calls in progress
	LogVerbose bool          // OWLETLY_VOICE_LOG_DEBUG=1
}

// Defaults are the settings without any variable.
func Defaults() Config {
	return Config{Listen: ":8070", MediaDir: "/run/owletly-voice/media", ARIURL: "http://voice-asterisk:8088", ARIUser: "owletly",
		App: "owletly-voice", Trunk: "trunk", DialFormat: "e164", AllowedPrefixes: []string{"+8801"},
		Quiet: QuietHours{Start: 21 * 60, End: 9 * 60, Loc: dhaka()}, MaxDuration: 180 * time.Second, RingTimeout: 30 * time.Second,
		InputTimeout: 8 * time.Second, MaxConcurrent: 4, MaxPerDay: 500, MaxPerNumber: 6, TTS: "brain,espeak", EspeakBin: "espeak-ng",
		StateDir: "/var/lib/owletly-voice", Retention: 7 * 24 * time.Hour, Drain: 60 * time.Second}
}

func dhaka() *time.Location {
	if l, err := time.LoadLocation("Asia/Dhaka"); err == nil {
		return l
	}
	return time.FixedZone("Asia/Dhaka", 6*3600) // no DST in Bangladesh
}

// FromEnv reads the configuration (lookup = os.LookupEnv in production).
func FromEnv(lookup func(string) (string, bool)) (Config, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	c := Defaults()
	get := func(k string) string { v, _ := lookup(k); return strings.TrimSpace(v) }
	str := func(dst *string, k string) {
		if v, ok := lookup(k); ok {
			*dst = strings.TrimSpace(v)
		}
	}
	var errs []error
	secs := func(dst *time.Duration, k string, lo, hi int) {
		v := get(k)
		if v == "" {
			return
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < lo || n > hi {
			errs = append(errs, fmt.Errorf("%s must be %d-%d seconds", k, lo, hi))
			return
		}
		*dst = time.Duration(n) * time.Second
	}
	num := func(dst *int, k string, lo, hi int) {
		v := get(k)
		if v == "" {
			return
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < lo || n > hi {
			errs = append(errs, fmt.Errorf("%s must be %d-%d", k, lo, hi))
			return
		}
		*dst = n
	}
	list := func(dst *[]string, k string) {
		if v, ok := lookup(k); ok {
			*dst = nil
			for _, p := range strings.Split(v, ",") {
				if p = strings.TrimSpace(p); p != "" {
					*dst = append(*dst, p)
				}
			}
		}
	}
	str(&c.Listen, "OWLETLY_VOICE_LISTEN")
	c.APIKey = get("OWLETLY_VOICE_GATEWAY_API_KEY")
	c.WebhookSecret = get("OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET")
	c.CallerID = get("OWLETLY_VOICE_GATEWAY_CALLER_ID")
	str(&c.MediaDir, "OWLETLY_VOICE_MEDIA_DIR")
	str(&c.ARIURL, "OWLETLY_VOICE_ARI_URL")
	str(&c.ARIUser, "OWLETLY_VOICE_ARI_USER")
	c.ARIPassword = get("OWLETLY_VOICE_ARI_PASSWORD")
	str(&c.DialFormat, "OWLETLY_VOICE_DIAL_FORMAT")
	list(&c.AllowedPrefixes, "OWLETLY_VOICE_ALLOWED_PREFIXES")
	list(&c.CallbackHosts, "OWLETLY_VOICE_CALLBACK_HOSTS")
	for i, h := range c.CallbackHosts {
		// an entry may be an origin (https://api.example.com[:port]): compose defaults the list to owletly-core's
		// OWLETLY_PUBLIC_API_URL, so moving the API moves the allow-list with it (hosting-topology T2)
		if !strings.Contains(h, "://") {
			continue
		}
		u, err := url.Parse(h)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
			errs = append(errs, fmt.Errorf("OWLETLY_VOICE_CALLBACK_HOSTS: %q is not a host or an http(s) origin", h))
			continue
		}
		c.CallbackHosts[i] = u.Host
	}
	tz := get("OWLETLY_VOICE_TIMEZONE")
	if tz != "" {
		loc, err := time.LoadLocation(tz)
		if err != nil {
			errs = append(errs, fmt.Errorf("OWLETLY_VOICE_TIMEZONE: %w", err))
		} else {
			c.Quiet.Loc = loc
		}
	}
	if v, ok := lookup("OWLETLY_VOICE_QUIET_HOURS"); ok {
		q, err := ParseQuietHours(v, c.Quiet.Loc)
		if err != nil {
			errs = append(errs, err)
		} else {
			c.Quiet = q
		}
	}
	secs(&c.MaxDuration, "OWLETLY_VOICE_MAX_DURATION_SECONDS", 30, 900)
	secs(&c.RingTimeout, "OWLETLY_VOICE_RING_SECONDS", 5, 120)
	secs(&c.InputTimeout, "OWLETLY_VOICE_INPUT_SECONDS", 2, 30)
	secs(&c.Drain, "OWLETLY_VOICE_DRAIN_SECONDS", 0, 900)
	num(&c.MaxConcurrent, "OWLETLY_VOICE_MAX_CONCURRENT", 1, 64)
	num(&c.MaxPerDay, "OWLETLY_VOICE_MAX_CALLS_PER_DAY", 1, 100_000)
	num(&c.MaxPerNumber, "OWLETLY_VOICE_MAX_CALLS_PER_NUMBER", 1, 50)
	days := 0
	num(&days, "OWLETLY_VOICE_RETENTION_DAYS", 1, 90)
	if days > 0 {
		c.Retention = time.Duration(days) * 24 * time.Hour
	}
	str(&c.TTS, "OWLETLY_VOICE_TTS")
	c.BrainURL = get("OWLETLY_BRAIN_URL")
	c.BrainKey = get("OWLETLY_BRAIN_API_KEY")
	c.BrainVoice = get("OWLETLY_VOICE_TTS_VOICE")
	str(&c.EspeakBin, "OWLETLY_VOICE_ESPEAK_BIN")
	str(&c.StateDir, "OWLETLY_VOICE_STATE_DIR")
	c.LogVerbose = get("OWLETLY_VOICE_LOG_DEBUG") == "1"
	if err := c.Validate(); err != nil {
		errs = append(errs, err)
	}
	return c, errors.Join(errs...)
}

// Validate checks the settings a running gateway depends on.
var voiceRe = regexp.MustCompile(`^[A-Za-z0-9_.:/-]{0,64}$`)

func (c Config) Validate() error {
	var errs []error
	if len(c.APIKey) < 32 {
		errs = append(errs, errors.New("OWLETLY_VOICE_GATEWAY_API_KEY must be set (at least 32 characters: openssl rand -hex 32)"))
	}
	if len(c.WebhookSecret) < 32 {
		errs = append(errs, errors.New("OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET must be set (at least 32 characters: openssl rand -hex 32)"))
	}
	if c.APIKey != "" && c.APIKey == c.WebhookSecret {
		errs = append(errs, errors.New("OWLETLY_VOICE_GATEWAY_API_KEY and _WEBHOOK_SECRET must differ"))
	}
	if len(c.ARIPassword) < 16 {
		errs = append(errs, errors.New("OWLETLY_VOICE_ARI_PASSWORD must be set (at least 16 characters)"))
	}
	if c.CallerID != "" && !callerIDRe.MatchString(c.CallerID) {
		errs = append(errs, errors.New("OWLETLY_VOICE_GATEWAY_CALLER_ID must be a number (digits, an optional leading +)"))
	}
	if p, err := url.Parse(c.ARIURL); err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
		errs = append(errs, errors.New("OWLETLY_VOICE_ARI_URL must be an http(s) URL"))
	}
	if !filepath.IsAbs(c.MediaDir) || strings.ContainsAny(c.MediaDir, ",; \t\n") {
		errs = append(errs, errors.New("OWLETLY_VOICE_MEDIA_DIR must be an absolute path without spaces or commas (Asterisk reads it)"))
	}
	if c.DialFormat != "e164" && c.DialFormat != "national" {
		errs = append(errs, errors.New("OWLETLY_VOICE_DIAL_FORMAT must be e164 or national"))
	}
	if !voiceRe.MatchString(c.BrainVoice) {
		errs = append(errs, errors.New("OWLETLY_VOICE_TTS_VOICE must be a voice name (letters, digits, . _ : / -; at most 64)"))
	}
	if len(c.AllowedPrefixes) == 0 {
		errs = append(errs, errors.New("OWLETLY_VOICE_ALLOWED_PREFIXES must name at least one prefix (+8801)"))
	}
	for _, p := range c.AllowedPrefixes {
		if !prefixRe.MatchString(p) {
			errs = append(errs, fmt.Errorf("OWLETLY_VOICE_ALLOWED_PREFIXES: %q is not +<digits>", p))
		}
	}
	return errors.Join(errs...)
}
