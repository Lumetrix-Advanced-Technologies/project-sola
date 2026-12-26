package live

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/settings"
)

// Settings are live's tenant settings (defaults ⊕ global ⊕ tenant; the schema in the field tags and settingsSpec).
type Settings struct {
	LockTTLMinutes       int                          `json:"lock_ttl_minutes" min:"1" max:"1440" default:"15" doc:"How long a live claim holds stock and its checkout link stays valid (minutes). A session may override it."`
	MaxQtyPerComment     int                          `json:"max_qty_per_comment" min:"1" max:"100" default:"5" doc:"Largest quantity one comment can lock; bigger requests are capped."`
	CodePattern          string                       `json:"code_pattern" max:"200" doc:"Regular expression (RE2) that finds product codes in comments; every capture group is joined into the code. Default: 1-3 letters, optional separator, 1-4 digits (A12, #A12, A-12, A 12). A session may override it."`
	PrivateReplyTemplate map[string]string            `json:"private_reply_template" doc:"Private reply sent to a viewer whose claim locked stock. Placeholders: {name} {product} {variant} {code} {qty} {price} {total} {link} {minutes} {expires} {options}."`
	PublicReplyTemplate  map[string]string            `json:"public_reply_template" doc:"Public comment reply under the viewer's comment (only when reply_publicly and the live.public_replies flag are on). Placeholders: {name} {product} {variant} {code} {qty} {price} {total} {link} {minutes} {expires} {options}."`
	ReplyTemplates       map[string]map[string]string `json:"reply_templates" doc:"Private replies for the other outcomes. Placeholders: {name} {product} {variant} {code} {qty} {price} {total} {link} {minutes} {expires} {options}."`
	ReplyPublicly        bool                         `json:"reply_publicly" default:"false" doc:"Also reply publicly under claim comments (social proof). Needs the live.public_replies flag."`
	ReplyLanguage        string                       `json:"reply_language" enum:"auto,bn,en" default:"auto" doc:"Reply language: auto picks Bangla when the comment uses Bangla script or Banglish words."`
	ReplyOn              []string                     `json:"reply_on" max:"6" unique:"true" elem.enum:"claimed,duplicate,out_of_stock,price,needs_variant,unknown_code" default:"claimed,duplicate,out_of_stock,price,needs_variant" doc:"Which outcomes get a private reply (Meta allows one private reply per comment)."`
	// MetaAppSecret and MetaVerifyToken are Owletly's Meta app's (OWLETLY_META_APP_SECRET, OWLETLY_META_VERIFY_TOKEN;
	// D-1676): read from the server environment through the integrations hub, never from a settings layer (json "-").
	MetaAppSecret          string   `json:"-"`
	MetaVerifyToken        string   `json:"-"`
	ClaimKeywords          []string `json:"claim_keywords" max:"100" elem.min:"1" elem.max:"40" doc:"Words that claim the product currently on screen without a code (nibo, done, …) and win over a question mark when a code is present."`
	PriceKeywords          []string `json:"price_keywords" max:"100" elem.min:"1" elem.max:"40" doc:"Words that make a comment a price/availability question (dam, koto, price, …): answered, never locked."`
	ExpiryGraceSeconds     int      `json:"expiry_grace_seconds" min:"0" max:"600" default:"60" doc:"Extra time the stock reservation outlives the checkout link, so an order submitted at the last second is converted (pinned) before the lock expires."`
	AllowPartialClaims     bool     `json:"allow_partial_claims" default:"true" doc:"When fewer units are left than requested, lock what is left instead of refusing."`
	AutoStartOnComment     bool     `json:"auto_start_on_comment" default:"true" doc:"A webhook comment on a scheduled session's video starts the session automatically."`
	ReleaseOnEnd           bool     `json:"release_on_end" default:"false" doc:"Ending a session releases every claim still locked (otherwise they run to their expiry)."`
	StreamPollMS           int      `json:"stream_poll_ms" min:"250" max:"30000" default:"2000" doc:"Live console stream: how often a connection polls for changes made on other API instances."`
	StreamHeartbeatSeconds int      `json:"stream_heartbeat_seconds" min:"5" max:"120" default:"15" doc:"Live console stream: keep-alive comment interval."`
	StreamMaxMinutes       int      `json:"stream_max_minutes" min:"1" max:"240" default:"30" doc:"Live console stream: a connection is closed after this long (the client reconnects with Last-Event-ID)."`
}

// SettingsView is GET /v1/live/settings: the settings, and whether Owletly's Meta app secret and verify token are set
// in the server environment (never their values; the Settings fields are json "-").
type SettingsView struct {
	Settings
	MetaAppSecretSet   bool `json:"meta_app_secret_set"`
	MetaVerifyTokenSet bool `json:"meta_verify_token_set"`
}

func settingsViewOf(cfg Settings) SettingsView {
	v := SettingsView{Settings: cfg, MetaAppSecretSet: cfg.MetaAppSecret != "", MetaVerifyTokenSet: cfg.MetaVerifyToken != ""}
	if v.CodePattern == "" {
		v.CodePattern = DefaultCodePattern
	}
	return v
}

func langTemplateP(desc string) map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": []any{"bn", "en"}, "description": desc,
		"properties": map[string]any{
			"bn": map[string]any{"type": "string", "minLength": 1, "maxLength": 640},
			"en": map[string]any{"type": "string", "minLength": 1, "maxLength": 640},
		}}
}

const placeholders = "Placeholders: {name} {product} {variant} {code} {qty} {price} {total} {link} {minutes} {expires} {options}."

// settingsSpec is the manifest's settings: Settings, with the parser's code pattern and keywords as defaults and the
// reply templates, each in Bangla and English.
func settingsSpec() module.SettingsSpec {
	opts := []settings.Option{
		settings.Default("code_pattern", DefaultCodePattern),
		settings.Default("claim_keywords", toAnySlice(DefaultClaimKeywords)),
		settings.Default("price_keywords", toAnySlice(DefaultPriceKeywords)),
		settings.Node("private_reply_template", langTemplateP("Private reply sent to a viewer whose claim locked stock. "+placeholders)),
		settings.Node("public_reply_template", langTemplateP("Public comment reply under the viewer's comment (only when reply_publicly and the live.public_replies flag are on). "+placeholders)),
		settings.Node("reply_templates", map[string]any{"type": "object", "additionalProperties": false,
			"description": "Private replies for the other outcomes. " + placeholders,
			"properties": map[string]any{
				ReplyClaimedNoURL: langTemplateP("Claim locked but no checkout link could be issued."),
				ReplyDuplicate:    langTemplateP("The viewer already holds this product (re-sends the link)."),
				ReplyOutOfStock:   langTemplateP("Not enough stock (or the product is not sellable now)."),
				ReplyPrice:        langTemplateP("Price / availability question."),
				ReplyNeedsVariant: langTemplateP("Product has sizes/colours and the comment did not pick one."),
				ReplyUnknownCode:  langTemplateP("The code is not featured and not in the catalog."),
			}}),
	}
	for k, v := range defaultTemplates {
		opts = append(opts, settings.Default(k, v))
	}
	return module.SettingsOf[Settings](opts...)
}

// defaultTemplates are the default reply templates.
var defaultTemplates = map[string]any{
	"private_reply_template": map[string]any{
		"bn": "{name}, {product}{variant} × {qty} আপনার জন্য {minutes} মিনিট হোল্ড করা হলো ✅ মোট {total}। এই লিংকে অর্ডার কনফার্ম করুন ({expires} পর্যন্ত): {link}",
		"en": "Hi {name}! {product}{variant} × {qty} is locked for you for {minutes} minutes ✅ Total {total}. Confirm your order here before {expires}: {link}",
	},
	"public_reply_template": map[string]any{
		"bn": "✅ {name}, {code} আপনার জন্য হোল্ড করা হয়েছে — ইনবক্স চেক করুন!",
		"en": "✅ {name}, {code} is locked for you — check your inbox!",
	},
	"reply_templates": map[string]any{
		ReplyClaimedNoURL: map[string]any{
			"bn": "{name}, {product}{variant} × {qty} আপনার জন্য হোল্ড করা হলো ✅ অর্ডার কনফার্ম করতে আমরা শীঘ্রই মেসেজ করব।",
			"en": "Hi {name}! {product}{variant} × {qty} is locked for you ✅ We'll message you shortly to confirm the order.",
		},
		ReplyDuplicate: map[string]any{
			"bn": "{name}, {product}{variant} আগেই আপনার জন্য হোল্ড করা আছে। অর্ডার করুন: {link}",
			"en": "{name}, {product}{variant} is already locked for you. Order here: {link}",
		},
		ReplyOutOfStock: map[string]any{
			"bn": "দুঃখিত {name}, {product}{variant} এখন স্টকে নেই 😔",
			"en": "Sorry {name}, {product}{variant} is sold out right now 😔",
		},
		ReplyPrice: map[string]any{
			"bn": "{product}: {price}। কিনতে কমেন্ট করুন {code}",
			"en": "{product}: {price}. Comment {code} to buy!",
		},
		ReplyNeedsVariant: map[string]any{
			"bn": "{name}, {product} কোন সাইজ/কালার নেবেন? {options} — যেমন: {code} M",
			"en": "{name}, which size/colour of {product}? {options} — e.g. {code} M",
		},
		ReplyUnknownCode: map[string]any{
			"bn": "দুঃখিত {name}, {code} কোডটি পাওয়া যায়নি।",
			"en": "Sorry {name}, we couldn't find code {code}.",
		},
	},
}

func toAnySlice(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// settings loads the effective settings of a tenant (uuid.Nil = defaults ⊕ global).
func (s *service) settings(ctx context.Context, tenantID uuid.UUID) (Settings, error) {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		return cfg, err
	}
	if cfg.LockTTLMinutes <= 0 {
		cfg.LockTTLMinutes = 15
	}
	if cfg.MaxQtyPerComment <= 0 {
		cfg.MaxQtyPerComment = 5
	}
	if cfg.StreamPollMS <= 0 {
		cfg.StreamPollMS = 2000
	}
	if cfg.StreamHeartbeatSeconds <= 0 {
		cfg.StreamHeartbeatSeconds = 15
	}
	if cfg.StreamMaxMinutes <= 0 {
		cfg.StreamMaxMinutes = 30
	}
	var pc config.PlatformCredentials
	if s.d != nil && s.d.Integr != nil {
		pc = s.d.Integr.Platform()
	}
	applyPlatformMeta(&cfg, pc)
	return cfg, nil
}

// applyPlatformMeta fills Owletly's Meta app secret and verify token from the server environment (OWLETLY_META_APP_ID
// and _APP_SECRET, both required, and _VERIFY_TOKEN; D-1676, read once into the integrations hub): the one source,
// for every workspace's videos (a settings layer cannot carry them: json "-"; migration 0003 cleared the old ones).
// Nothing configured leaves them empty: the handshake then answers nothing and no webhook verifies.
func applyPlatformMeta(cfg *Settings, pc config.PlatformCredentials) {
	cfg.MetaAppSecret, cfg.MetaVerifyToken = "", ""
	if !pc.Configured(config.ProviderMeta) {
		return
	}
	cfg.MetaAppSecret, cfg.MetaVerifyToken = pc.Meta.AppSecret, pc.Meta.VerifyToken
}

// lockTTL is the effective lock duration of a session.
func (cfg Settings) lockTTL(sess Session) time.Duration {
	if sess.LockTTLMinutes != nil && *sess.LockTTLMinutes > 0 {
		return time.Duration(*sess.LockTTLMinutes) * time.Minute
	}
	return time.Duration(cfg.LockTTLMinutes) * time.Minute
}

// grace is the reservation's extra life beyond the link expiry.
func (cfg Settings) grace() time.Duration { return time.Duration(cfg.ExpiryGraceSeconds) * time.Second }

// parseOptions compiles the session's (or the tenant's) code pattern; an unusable pattern falls back to the
// default so a typo never stops a live sale (reported by the session API as pattern_error).
func (cfg Settings) parseOptions(sess Session) (ParseOptions, error) {
	pattern := sess.CodePattern
	if strings.TrimSpace(pattern) == "" {
		pattern = cfg.CodePattern
	}
	re, err := CompileCodePattern(pattern)
	if err != nil {
		re = defaultCodeRe
	}
	return ParseOptions{CodePattern: re, ClaimKeywords: cfg.ClaimKeywords, PriceKeywords: cfg.PriceKeywords}, err
}

// template picks the language variant of a reply template (falls back to English, then Bangla).
func (cfg Settings) template(kind, lang string) string {
	var m map[string]string
	switch kind {
	case ReplyClaimed:
		m = cfg.PrivateReplyTemplate
	case "public":
		m = cfg.PublicReplyTemplate
	default:
		m = cfg.ReplyTemplates[kind]
	}
	if t := strings.TrimSpace(m[lang]); t != "" {
		return t
	}
	if t := strings.TrimSpace(m["en"]); t != "" {
		return t
	}
	return strings.TrimSpace(m["bn"])
}

// repliesTo reports whether outcome kind gets a private reply (claimed_no_link follows claimed).
func (cfg Settings) repliesTo(kind string) bool {
	if kind == ReplyClaimedNoURL {
		kind = ReplyClaimed
	}
	for _, k := range cfg.ReplyOn {
		if k == kind {
			return true
		}
	}
	return false
}

var _ = regexp.Compile
