package live

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/config"
)

// Settings are live's tenant settings (manifest schema below; defaults ⊕ global ⊕ tenant).
type Settings struct {
	LockTTLMinutes       int                          `json:"lock_ttl_minutes"`
	MaxQtyPerComment     int                          `json:"max_qty_per_comment"`
	CodePattern          string                       `json:"code_pattern"`
	PrivateReplyTemplate map[string]string            `json:"private_reply_template"`
	PublicReplyTemplate  map[string]string            `json:"public_reply_template"`
	ReplyTemplates       map[string]map[string]string `json:"reply_templates"`
	ReplyPublicly        bool                         `json:"reply_publicly"`
	ReplyLanguage        string                       `json:"reply_language"`
	ReplyOn              []string                     `json:"reply_on"`
	// MetaAppSecret and MetaVerifyToken are Owletly's Meta app's (OWLETLY_META_APP_SECRET, OWLETLY_META_VERIFY_TOKEN;
	// D-1676): read from the server environment through the integrations hub, never from a settings layer (json "-").
	MetaAppSecret          string   `json:"-"`
	MetaVerifyToken        string   `json:"-"`
	ClaimKeywords          []string `json:"claim_keywords"`
	PriceKeywords          []string `json:"price_keywords"`
	ExpiryGraceSeconds     int      `json:"expiry_grace_seconds"`
	AllowPartialClaims     bool     `json:"allow_partial_claims"`
	AutoStartOnComment     bool     `json:"auto_start_on_comment"`
	ReleaseOnEnd           bool     `json:"release_on_end"`
	StreamPollMS           int      `json:"stream_poll_ms"`
	StreamHeartbeatSeconds int      `json:"stream_heartbeat_seconds"`
	StreamMaxMinutes       int      `json:"stream_max_minutes"`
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

func strP(max int, desc string) map[string]any {
	return map[string]any{"type": "string", "maxLength": max, "description": desc}
}

func intP(min, max int, desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": min, "maximum": max, "description": desc}
}

func boolP(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }

func langTemplateP(desc string) map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": []any{"bn", "en"}, "description": desc,
		"properties": map[string]any{
			"bn": map[string]any{"type": "string", "minLength": 1, "maxLength": 640},
			"en": map[string]any{"type": "string", "minLength": 1, "maxLength": 640},
		}}
}

func wordListP(desc string) map[string]any {
	return map[string]any{"type": "array", "maxItems": 100, "description": desc,
		"items": map[string]any{"type": "string", "minLength": 1, "maxLength": 40}}
}

var replyKinds = []any{ReplyClaimed, ReplyDuplicate, ReplyOutOfStock, ReplyPrice, ReplyNeedsVariant, ReplyUnknownCode}

const placeholders = "Placeholders: {name} {product} {variant} {code} {qty} {price} {total} {link} {minutes} {expires} {options}."

var settingsSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"properties": map[string]any{
		"lock_ttl_minutes":    intP(1, 1440, "How long a live claim holds stock and its checkout link stays valid (minutes). A session may override it."),
		"max_qty_per_comment": intP(1, 100, "Largest quantity one comment can lock; bigger requests are capped."),
		"code_pattern": strP(200, "Regular expression (RE2) that finds product codes in comments; every capture group is joined into the code. "+
			"Default: 1-3 letters, optional separator, 1-4 digits (A12, #A12, A-12, A 12). A session may override it."),
		"private_reply_template": langTemplateP("Private reply sent to a viewer whose claim locked stock. " + placeholders),
		"public_reply_template":  langTemplateP("Public comment reply under the viewer's comment (only when reply_publicly and the live.public_replies flag are on). " + placeholders),
		"reply_templates": map[string]any{"type": "object", "additionalProperties": false,
			"description": "Private replies for the other outcomes. " + placeholders,
			"properties": map[string]any{
				ReplyClaimedNoURL: langTemplateP("Claim locked but no checkout link could be issued."),
				ReplyDuplicate:    langTemplateP("The viewer already holds this product (re-sends the link)."),
				ReplyOutOfStock:   langTemplateP("Not enough stock (or the product is not sellable now)."),
				ReplyPrice:        langTemplateP("Price / availability question."),
				ReplyNeedsVariant: langTemplateP("Product has sizes/colours and the comment did not pick one."),
				ReplyUnknownCode:  langTemplateP("The code is not featured and not in the catalog."),
			}},
		"reply_publicly": boolP("Also reply publicly under claim comments (social proof). Needs the live.public_replies flag."),
		"reply_language": map[string]any{"type": "string", "enum": []any{"auto", "bn", "en"},
			"description": "Reply language: auto picks Bangla when the comment uses Bangla script or Banglish words."},
		"reply_on": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 6, "items": map[string]any{"type": "string", "enum": replyKinds},
			"description": "Which outcomes get a private reply (Meta allows one private reply per comment)."},
		"claim_keywords": wordListP("Words that claim the product currently on screen without a code (nibo, done, …) and win over a question mark when a code is present."),
		"price_keywords": wordListP("Words that make a comment a price/availability question (dam, koto, price, …): answered, never locked."),
		"expiry_grace_seconds": intP(0, 600, "Extra time the stock reservation outlives the checkout link, so an order submitted at the last second "+
			"is converted (pinned) before the lock expires."),
		"allow_partial_claims":     boolP("When fewer units are left than requested, lock what is left instead of refusing."),
		"auto_start_on_comment":    boolP("A webhook comment on a scheduled session's video starts the session automatically."),
		"release_on_end":           boolP("Ending a session releases every claim still locked (otherwise they run to their expiry)."),
		"stream_poll_ms":           intP(250, 30000, "Live console stream: how often a connection polls for changes made on other API instances."),
		"stream_heartbeat_seconds": intP(5, 120, "Live console stream: keep-alive comment interval."),
		"stream_max_minutes":       intP(1, 240, "Live console stream: a connection is closed after this long (the client reconnects with Last-Event-ID)."),
	},
}

var settingsDefaults = map[string]any{
	"lock_ttl_minutes":    15,
	"max_qty_per_comment": 5,
	"code_pattern":        DefaultCodePattern,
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
	"reply_publicly":           false,
	"reply_language":           "auto",
	"reply_on":                 []any{ReplyClaimed, ReplyDuplicate, ReplyOutOfStock, ReplyPrice, ReplyNeedsVariant},
	"claim_keywords":           toAnySlice(DefaultClaimKeywords),
	"price_keywords":           toAnySlice(DefaultPriceKeywords),
	"expiry_grace_seconds":     60,
	"allow_partial_claims":     true,
	"auto_start_on_comment":    true,
	"release_on_end":           false,
	"stream_poll_ms":           2000,
	"stream_heartbeat_seconds": 15,
	"stream_max_minutes":       30,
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
