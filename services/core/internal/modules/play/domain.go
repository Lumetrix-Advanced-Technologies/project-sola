package play

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// ModuleID is play's module id.
const ModuleID = "play"

// Permissions.
const (
	PermRead   = "play.read"
	PermManage = "play.campaign.manage"
)

// Feature flags (one per game kind).
const (
	FlagSpinWheel   = "play.spin_wheel"
	FlagScratchCard = "play.scratch_card"
)

// CampaignKind is one of the campaign kinds below.
type CampaignKind = string

// Campaign kinds.
const (
	KindSpinWheel   CampaignKind = contracts.GameSpinWheel
	KindScratchCard CampaignKind = contracts.GameScratchCard
)

// CampaignStatus is one of the campaign statuses below.
type CampaignStatus = string

// Campaign statuses.
const (
	StatusDraft  CampaignStatus = "draft"
	StatusActive CampaignStatus = "active"
	StatusPaused CampaignStatus = "paused"
	StatusEnded  CampaignStatus = "ended"
)

// CampaignPhase is one of the campaign phases are the derived, time-aware view of a status (the API returns both) below.
type CampaignPhase = string

// Campaign phases are the derived, time-aware view of a status (the API returns both).
const (
	PhaseDraft     CampaignPhase = "draft"
	PhaseScheduled CampaignPhase = "scheduled" // active but starts_at is still in the future
	PhaseLive      CampaignPhase = "live"
	PhasePaused    CampaignPhase = "paused"
	PhaseEnded     CampaignPhase = "ended" // ended, or active past ends_at (the tick job will record it)
)

// PrizeType is one of the constants below.
type PrizeType = string

// Prize types. Voucher-bearing types are the contract's voucher types.
const (
	PrizePercentOff   PrizeType = contracts.VoucherPercentOff
	PrizeAmountOff    PrizeType = contracts.VoucherAmountOff
	PrizeFreeDelivery PrizeType = contracts.VoucherFreeDelivery
	PrizeGiftProduct  PrizeType = contracts.VoucherGiftProduct
	PrizeNothing      PrizeType = "nothing"
)

// PlayOutcome is one of the play outcomes below.
type PlayOutcome = string

// Play outcomes.
const (
	OutcomeWin     PlayOutcome = "win"
	OutcomeNothing PlayOutcome = "nothing"
)

// VoucherStatus is one of the voucher statuses (derived) below.
type VoucherStatus = string

// Voucher statuses (derived).
const (
	VoucherActive   VoucherStatus = contracts.VoucherStatusActive
	VoucherRedeemed VoucherStatus = contracts.VoucherStatusRedeemed
	VoucherExpired  VoucherStatus = contracts.VoucherStatusExpired
	VoucherVoided   VoucherStatus = contracts.VoucherStatusVoided
)

// IssuedVia is one of the issue channels recorded on links below.
type IssuedVia = string

// Issue channels recorded on links.
const (
	ViaAPI  IssuedVia = "api"
	ViaPort IssuedVia = "port"
	ViaSeed IssuedVia = "seed"
)

// Hard limits.
const (
	maxPrizesPerCampaign = 24
	maxSimulationN       = 1_000_000
	maxThemeBytes        = 4096
)

// ------------------------------------------------------------------------------------------------
// Errors (stable snake_case codes → problem+json)
// ------------------------------------------------------------------------------------------------

var (
	errLinkNotFound = &apperr.Error{Kind: apperr.KindNotFound, Code: "link_not_found", Message: "this link is not valid"}
	errLinkExpired  = &apperr.Error{Kind: apperr.KindNotFound, Code: "link_expired", Message: "this link has expired"}
	errLinkRevoked  = &apperr.Error{Kind: apperr.KindNotFound, Code: "link_revoked", Message: "this link is no longer valid"}

	errAlreadyPlayed      = apperr.Conflict("already_played", "you have already played this game")
	errCampaignInactive   = apperr.Conflict("campaign_not_active", "this campaign is not running")
	errCampaignNotStarted = apperr.Conflict("campaign_not_started", "this campaign has not started yet")
	errCampaignEnded      = apperr.Conflict("campaign_ended", "this campaign has ended")
	errExhausted          = apperr.Conflict("campaign_exhausted", "all prizes have been claimed for now; please try again later")
	errGameDisabled       = apperr.Unprocessable("game_disabled", "this game type is switched off for the workspace")
	errNotEligible        = apperr.Unprocessable("not_eligible", "this customer is not eligible for the campaign")
	errContactRequired    = apperr.Unprocessable("contact_required", "a customer is required (anonymous play is switched off)")
	errCRMUnavailable     = apperr.Unavailable("crm_unavailable", "the customer directory is not available")
)

// ------------------------------------------------------------------------------------------------
// Optional[T]: distinguishes "absent" from "null" in PATCH bodies.
// ------------------------------------------------------------------------------------------------

// Opt is a PATCH field that can be absent (Set=false), null (Set && Null) or a value.
type Opt[T any] struct {
	Set  bool
	Null bool
	Val  T
}

// UnmarshalJSON implements json.Unmarshaler.
func (o *Opt[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		o.Null = true
		return nil
	}
	return json.Unmarshal(b, &o.Val)
}

// Ptr returns the value pointer (nil when absent or null).
func (o Opt[T]) Ptr() *T {
	if !o.Set || o.Null {
		return nil
	}
	v := o.Val
	return &v
}

// ------------------------------------------------------------------------------------------------
// Campaign
// ------------------------------------------------------------------------------------------------

// Eligibility restricts who may play (checked when a link is issued and again on play).
type Eligibility struct {
	// SegmentID needs the crm port to expose segment membership (optional capability, see service.segmentCheck).
	SegmentID *uuid.UUID `json:"segment_id,omitempty"`
	// NewCustomersOnly excludes contacts whose lifecycle is "customer" (they have bought before).
	NewCustomersOnly bool `json:"new_customers_only"`
	// TagsAny: the contact must carry at least one of these tags.
	TagsAny []string `json:"tags_any,omitempty"`
}

// Empty reports whether no restriction needs the contact record.
func (e Eligibility) needsContact() bool {
	return e.NewCustomersOnly || len(e.TagsAny) > 0 || e.SegmentID != nil
}

// Theme is the public look & feel of the game page. Typed on purpose: the public API only ever
// returns these fields, so nothing private can leak through a free-form blob.
type Theme struct {
	BrandName  string `json:"brand_name,omitempty"`
	LogoURL    string `json:"logo_url,omitempty"`
	Primary    string `json:"primary,omitempty"`
	Secondary  string `json:"secondary,omitempty"`
	Background string `json:"background,omitempty"`
	Text       string `json:"text,omitempty"`
	Title      string `json:"title,omitempty"`
	TitleBN    string `json:"title_bn,omitempty"`
	Subtitle   string `json:"subtitle,omitempty"`
	SubtitleBN string `json:"subtitle_bn,omitempty"`
	CTALabel   string `json:"cta_label,omitempty"`
	CTALabelBN string `json:"cta_label_bn,omitempty"`
	Sound      *bool  `json:"sound,omitempty"`
	Confetti   *bool  `json:"confetti,omitempty"`
}

// Campaign is a game campaign.
type Campaign struct {
	ID                 uuid.UUID      `json:"id"`
	Kind               CampaignKind   `json:"kind"`
	Name               string         `json:"name"`
	NameBN             string         `json:"name_bn"`
	Status             CampaignStatus `json:"status"`
	Phase              CampaignPhase  `json:"phase"`
	StartsAt           *time.Time     `json:"starts_at"`
	EndsAt             *time.Time     `json:"ends_at"`
	BudgetMinor        *int64         `json:"budget_minor"` // null = unlimited
	SpentMinor         int64          `json:"spent_minor"`  // expected cost of every prize awarded so far
	Currency           string         `json:"currency"`
	MaxPlaysPerContact int            `json:"max_plays_per_contact"`
	Eligibility        Eligibility    `json:"eligibility"`
	Theme              Theme          `json:"theme"`
	PlaysCount         int            `json:"plays_count"`
	AwardsCount        int            `json:"awards_count"`
	StartedAt          *time.Time     `json:"started_at"`
	EndedAt            *time.Time     `json:"ended_at"`
	Version            int            `json:"version"`
	CreatedBy          *uuid.UUID     `json:"created_by,omitempty"`
	CreatedAt          time.Time      `json:"created_at"`
	UpdatedAt          time.Time      `json:"updated_at"`
	Prizes             []Prize        `json:"prizes,omitempty" ts:"-"`
}

// PhaseAt derives the time-aware phase.
func (c Campaign) PhaseAt(now time.Time) string {
	switch c.Status {
	case StatusDraft:
		return PhaseDraft
	case StatusPaused:
		return PhasePaused
	case StatusEnded:
		return PhaseEnded
	}
	if c.EndsAt != nil && !now.Before(*c.EndsAt) {
		return PhaseEnded
	}
	if c.StartsAt != nil && now.Before(*c.StartsAt) {
		return PhaseScheduled
	}
	return PhaseLive
}

// BudgetRemaining returns the expected-cost budget left (nil = unlimited).
func (c Campaign) BudgetRemaining() *int64 {
	if c.BudgetMinor == nil {
		return nil
	}
	r := max(*c.BudgetMinor-c.SpentMinor, 0)
	return &r
}

// ErrorIfNotPlayable returns the typed error that explains why the campaign cannot be played at now.
func (c Campaign) ErrorIfNotPlayable(now time.Time) error {
	switch c.PhaseAt(now) {
	case PhaseLive:
		return nil
	case PhaseScheduled:
		return errCampaignNotStarted
	case PhaseEnded:
		return errCampaignEnded
	}
	return errCampaignInactive
}

// Kind → flag key.
func flagForKind(kind string) string {
	if kind == KindScratchCard {
		return FlagScratchCard
	}
	return FlagSpinWheel
}

// kindEvent maps the API kind to the event catalog's vocabulary ("spin" | "scratch").
func kindEvent(kind string) string {
	if kind == KindScratchCard {
		return "scratch"
	}
	return "spin"
}

// ------------------------------------------------------------------------------------------------
// Prize
// ------------------------------------------------------------------------------------------------

// Prize is one wheel segment / scratch outcome.
type Prize struct {
	ID               uuid.UUID  `json:"id"`
	CampaignID       uuid.UUID  `json:"campaign_id"`
	Label            string     `json:"label"`
	LabelBN          string     `json:"label_bn"`
	Type             PrizeType  `json:"type"`
	Value            int64      `json:"value"` // percent_off: basis points; amount_off: minor units; gift_product: gift cost (minor)
	Weight           int        `json:"weight"`
	MaxAwards        *int       `json:"max_awards"` // null = unlimited
	AwardedCount     int        `json:"awarded_count"`
	MinOrderMinor    int64      `json:"min_order_minor"`
	ValidityDays     *int       `json:"validity_days"` // null = setting default_voucher_validity_days
	GiftProductID    *uuid.UUID `json:"gift_product_id,omitempty"`
	MaxDiscountMinor *int64     `json:"max_discount_minor"`
	CostMinor        *int64     `json:"cost_minor"` // null = computed
	Color            string     `json:"color"`
	SortOrder        int        `json:"sort_order"`
	Active           bool       `json:"active"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`

	// ExpectedCostMinor is the per-award cost used for budget accounting (filled by the service).
	ExpectedCostMinor int64 `json:"expected_cost_minor"`
	// Available reports whether the prize can still be drawn ignoring budgets (filled by the service).
	Available bool `json:"available"`
}

// GivesVoucher reports whether winning this prize issues a voucher.
func (p Prize) GivesVoucher() bool { return p.Type != PrizeNothing }

// Exhausted reports whether the prize's stock is used up.
func (p Prize) Exhausted() bool { return p.MaxAwards != nil && p.AwardedCount >= *p.MaxAwards }

// CostModel carries the assumptions behind expected-cost accounting.
type CostModel struct {
	AssumedOrderMinor    int64
	AssumedDeliveryMinor int64
}

// ExpectedCost is what one award of p is expected to cost (minor units):
// an explicit cost_minor wins; otherwise amount_off = value, percent_off = value% of the larger of the
// assumed order value and the prize's minimum order (capped by max_discount_minor), free_delivery = the
// assumed delivery cost, gift_product = value (the gift's cost), nothing = 0.
func (p Prize) ExpectedCost(m CostModel) int64 {
	if p.CostMinor != nil {
		return *p.CostMinor
	}
	switch p.Type {
	case PrizePercentOff:
		base := max(m.AssumedOrderMinor, p.MinOrderMinor)
		c := mulDivHalfUp(base, p.Value, 10000)
		if p.MaxDiscountMinor != nil && c > *p.MaxDiscountMinor {
			c = *p.MaxDiscountMinor
		}
		return c
	case PrizeAmountOff, PrizeGiftProduct:
		return p.Value
	case PrizeFreeDelivery:
		return m.AssumedDeliveryMinor
	}
	return 0
}

func mulDivHalfUp(a, b, d int64) int64 {
	if a <= 0 || b <= 0 || d <= 0 {
		return 0
	}
	// a·b stays below 2^63 for any realistic a (≤ 10^12 minor units) and b ≤ 10^6; guard anyway.
	if a > (1<<62)/b {
		return a / d * b
	}
	return (a*b + d/2) / d
}

// ------------------------------------------------------------------------------------------------
// Plays and links
// ------------------------------------------------------------------------------------------------

// Play is one recorded play.
type Play struct {
	ID                uuid.UUID   `json:"id"`
	CampaignID        uuid.UUID   `json:"campaign_id"`
	LinkID            *uuid.UUID  `json:"link_id,omitempty"`
	ContactID         *uuid.UUID  `json:"contact_id,omitempty"`
	PrizeID           *uuid.UUID  `json:"prize_id,omitempty"`
	VoucherID         *uuid.UUID  `json:"voucher_id,omitempty"`
	Outcome           PlayOutcome `json:"outcome"`
	ExpectedCostMinor int64       `json:"expected_cost_minor"`
	Currency          string      `json:"currency"`
	Audit             PlayAudit   `json:"audit"`
	PlayedAt          time.Time   `json:"played_at"`
	PrizeLabel        string      `json:"prize_label,omitempty"`
	PrizeType         string      `json:"prize_type,omitempty" ts:"'amount_off' | 'free_delivery' | 'gift_product' | 'nothing' | 'percent_off'"`
	VerifiedFair      bool        `json:"audit_replay_ok"`
}

// Link is a public play link.
type Link struct {
	ID           uuid.UUID  `json:"id"`
	CampaignID   uuid.UUID  `json:"campaign_id"`
	ContactID    *uuid.UUID `json:"contact_id,omitempty"`
	TokenHash    string     `json:"-"`
	ExpiresAt    time.Time  `json:"expires_at"`
	OpenedAt     *time.Time `json:"opened_at"`
	LastPlayedAt *time.Time `json:"last_played_at"`
	PlaysCount   int        `json:"plays_count"`
	RevokedAt    *time.Time `json:"revoked_at"`
	IssuedVia    IssuedVia  `json:"issued_via"`
	CreatedBy    *uuid.UUID `json:"created_by,omitempty" ts:"-"`
	CreatedAt    time.Time  `json:"created_at"`
}

// ------------------------------------------------------------------------------------------------
// Input validation
// ------------------------------------------------------------------------------------------------

var (
	hexColorRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}([0-9A-Fa-f]{2})?$`)
	tagRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9_:-]{0,39}$`)
)

func runeLen(s string) int { return utf8.RuneCountInString(s) }

type fieldErrs []apperr.FieldError

func (f *fieldErrs) add(field, code, msg string) { *f = append(*f, apperr.Field(field, code, msg)) }
func (f fieldErrs) err() error {
	if len(f) == 0 {
		return nil
	}
	return apperr.Invalid("validation failed", f...)
}

func (f *fieldErrs) text(field, v string, lo, hi int, required bool) {
	n := runeLen(strings.TrimSpace(v))
	switch {
	case required && n < max(lo, 1):
		f.add(field, "required", field+" is required")
	case n > hi:
		f.add(field, "too_long", fmt.Sprintf("%s must be at most %d characters", field, hi))
	}
}

func (f *fieldErrs) color(field, v string) {
	if v != "" && !hexColorRe.MatchString(v) {
		f.add(field, "invalid_color", field+" must be a hex colour like #CA8A04")
	}
}

// Validate checks and normalises the theme (trims, lower-cases nothing, rejects bad colours and URLs).
func (t *Theme) Validate(prefix string) error {
	var fe fieldErrs
	t.BrandName, t.Title, t.TitleBN = strings.TrimSpace(t.BrandName), strings.TrimSpace(t.Title), strings.TrimSpace(t.TitleBN)
	t.Subtitle, t.SubtitleBN = strings.TrimSpace(t.Subtitle), strings.TrimSpace(t.SubtitleBN)
	t.CTALabel, t.CTALabelBN = strings.TrimSpace(t.CTALabel), strings.TrimSpace(t.CTALabelBN)
	fe.text(prefix+"brand_name", t.BrandName, 0, 60, false)
	fe.text(prefix+"title", t.Title, 0, 80, false)
	fe.text(prefix+"title_bn", t.TitleBN, 0, 80, false)
	fe.text(prefix+"subtitle", t.Subtitle, 0, 160, false)
	fe.text(prefix+"subtitle_bn", t.SubtitleBN, 0, 160, false)
	fe.text(prefix+"cta_label", t.CTALabel, 0, 40, false)
	fe.text(prefix+"cta_label_bn", t.CTALabelBN, 0, 40, false)
	fe.color(prefix+"primary", t.Primary)
	fe.color(prefix+"secondary", t.Secondary)
	fe.color(prefix+"background", t.Background)
	fe.color(prefix+"text", t.Text)
	if t.LogoURL != "" && (len(t.LogoURL) > 300 || !strings.HasPrefix(t.LogoURL, "https://")) {
		fe.add(prefix+"logo_url", "invalid_url", "logo_url must be an https:// URL of at most 300 characters")
	}
	if b, err := json.Marshal(t); err != nil || len(b) > maxThemeBytes {
		fe.add(prefix[:max(len(prefix)-1, 0)], "too_large", "theme is too large")
	}
	return fe.err()
}

// Validate normalises the eligibility rules.
func (e *Eligibility) Validate(prefix string) error {
	var fe fieldErrs
	if len(e.TagsAny) > 20 {
		fe.add(prefix+"tags_any", "too_many", "at most 20 tags")
	}
	seen := map[string]bool{}
	var tags []string
	for _, t := range e.TagsAny {
		n := NormalizeTag(t)
		if !tagRe.MatchString(n) {
			fe.add(prefix+"tags_any", "invalid_tag", fmt.Sprintf("invalid tag %q", t))
			continue
		}
		if !seen[n] {
			seen[n] = true
			tags = append(tags, n)
		}
	}
	e.TagsAny = tags
	if e.SegmentID != nil && *e.SegmentID == uuid.Nil {
		fe.add(prefix+"segment_id", "invalid", "segment_id must be a UUID")
	}
	return fe.err()
}

// NormalizeTag lower-cases a tag and turns spaces into "-" (the crm convention).
func NormalizeTag(t string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(t)), " ", "-")
}

// CampaignInput creates a campaign (optionally with its prizes).
type CampaignInput struct {
	Kind               CampaignKind `json:"kind" ts:"!"`
	Name               string       `json:"name" ts:"!"`
	NameBN             string       `json:"name_bn"`
	StartsAt           *time.Time   `json:"starts_at" ts:"null"`
	EndsAt             *time.Time   `json:"ends_at" ts:"null"`
	BudgetMinor        *int64       `json:"budget_minor" ts:"null"`
	Currency           string       `json:"currency"`
	MaxPlaysPerContact *int         `json:"max_plays_per_contact"`
	Eligibility        *Eligibility `json:"eligibility" ts:"{ new_customers_only?: boolean; segment_id?: string; tags_any?: string[] }"`
	Theme              *Theme       `json:"theme"`
	Prizes             []PrizeInput `json:"prizes"`
}

// CampaignPatch edits a campaign; absent fields are untouched, nullable fields accept null.
type CampaignPatch struct {
	Kind               *string        `json:"kind" ts:"'scratch_card' | 'spin_wheel'"`
	Name               *string        `json:"name"`
	NameBN             *string        `json:"name_bn"`
	StartsAt           Opt[time.Time] `json:"starts_at"`
	EndsAt             Opt[time.Time] `json:"ends_at"`
	BudgetMinor        Opt[int64]     `json:"budget_minor"`
	MaxPlaysPerContact *int           `json:"max_plays_per_contact"`
	Eligibility        *Eligibility   `json:"eligibility" ts:"{ new_customers_only?: boolean; segment_id?: string; tags_any?: string[] }"`
	Theme              *Theme         `json:"theme"`
	Version            *int           `json:"version"` // optimistic lock (optional)
}

// validateCampaignShape checks the scalar fields shared by create and update.
func validateCampaignShape(kind, name, nameBN, currency string, budget *int64, maxPlays int, starts, ends *time.Time) fieldErrs {
	var fe fieldErrs
	if kind != KindSpinWheel && kind != KindScratchCard {
		fe.add("kind", "invalid", "kind must be spin_wheel or scratch_card")
	}
	fe.text("name", name, 1, 120, true)
	fe.text("name_bn", nameBN, 0, 120, false)
	if len(currency) != 3 {
		fe.add("currency", "invalid", "currency must be a 3-letter ISO 4217 code")
	}
	if budget != nil && *budget < 0 {
		fe.add("budget_minor", "out_of_range", "budget_minor cannot be negative (null = unlimited)")
	}
	if maxPlays < 1 || maxPlays > 100 {
		fe.add("max_plays_per_contact", "out_of_range", "max_plays_per_contact must be between 1 and 100")
	}
	if starts != nil && ends != nil && !ends.After(*starts) {
		fe.add("ends_at", "before_start", "ends_at must be after starts_at")
	}
	return fe
}

// Normalise validates a create input and fills defaults.
func (in *CampaignInput) Normalise(now time.Time) error {
	in.Name, in.NameBN = strings.TrimSpace(in.Name), strings.TrimSpace(in.NameBN)
	if in.Currency == "" {
		in.Currency = money.DefaultCurrency
	}
	in.Currency = strings.ToUpper(in.Currency)
	if in.MaxPlaysPerContact == nil {
		in.MaxPlaysPerContact = ptr(1)
	}
	fe := validateCampaignShape(in.Kind, in.Name, in.NameBN, in.Currency, in.BudgetMinor, *in.MaxPlaysPerContact, in.StartsAt, in.EndsAt)
	if in.EndsAt != nil && !in.EndsAt.After(now) {
		fe.add("ends_at", "in_past", "ends_at must be in the future")
	}
	if in.Eligibility == nil {
		in.Eligibility = &Eligibility{}
	}
	if err := in.Eligibility.Validate("eligibility."); err != nil {
		fe = append(fe, apperr.From(err).Fields...)
	}
	if in.Theme == nil {
		in.Theme = &Theme{}
	}
	if err := in.Theme.Validate("theme."); err != nil {
		fe = append(fe, apperr.From(err).Fields...)
	}
	if len(in.Prizes) > maxPrizesPerCampaign {
		fe.add("prizes", "too_many", fmt.Sprintf("at most %d prizes per campaign", maxPrizesPerCampaign))
	}
	for i := range in.Prizes {
		if err := in.Prizes[i].Normalise(fmt.Sprintf("prizes[%d].", i)); err != nil {
			fe = append(fe, apperr.From(err).Fields...)
		}
	}
	return fe.err()
}

// PrizeInput creates a prize.
type PrizeInput struct {
	Label            string     `json:"label" ts:"!"`
	LabelBN          string     `json:"label_bn"`
	Type             PrizeType  `json:"type" ts:"!"`
	Value            int64      `json:"value"`
	Weight           int        `json:"weight" ts:"!"`
	MaxAwards        *int       `json:"max_awards" ts:"null"`
	MinOrderMinor    int64      `json:"min_order_minor"`
	ValidityDays     *int       `json:"validity_days" ts:"null"`
	GiftProductID    *uuid.UUID `json:"gift_product_id"`
	MaxDiscountMinor *int64     `json:"max_discount_minor" ts:"null"`
	CostMinor        *int64     `json:"cost_minor" ts:"null"`
	Color            string     `json:"color"`
	SortOrder        *int       `json:"sort_order"`
	Active           *bool      `json:"active"`
}

// PrizePatch edits a prize.
type PrizePatch struct {
	Label            *string        `json:"label"`
	LabelBN          *string        `json:"label_bn"`
	Type             *string        `json:"type"`
	Value            *int64         `json:"value"`
	Weight           *int           `json:"weight"`
	MaxAwards        Opt[int]       `json:"max_awards"`
	MinOrderMinor    *int64         `json:"min_order_minor"`
	ValidityDays     Opt[int]       `json:"validity_days"`
	GiftProductID    Opt[uuid.UUID] `json:"gift_product_id"`
	MaxDiscountMinor Opt[int64]     `json:"max_discount_minor"`
	CostMinor        Opt[int64]     `json:"cost_minor"`
	Color            *string        `json:"color"`
	SortOrder        *int           `json:"sort_order"`
	Active           *bool          `json:"active"`
}

// Normalise validates a prize input (field paths are prefixed for nested use).
func (in *PrizeInput) Normalise(prefix string) error {
	in.Label, in.LabelBN = strings.TrimSpace(in.Label), strings.TrimSpace(in.LabelBN)
	p := Prize{Label: in.Label, LabelBN: in.LabelBN, Type: in.Type, Value: in.Value, Weight: in.Weight, MaxAwards: in.MaxAwards,
		MinOrderMinor: in.MinOrderMinor, ValidityDays: in.ValidityDays, GiftProductID: in.GiftProductID,
		MaxDiscountMinor: in.MaxDiscountMinor, CostMinor: in.CostMinor, Color: in.Color}
	return p.validate(prefix)
}

// validate checks a fully-formed prize against the per-type rules.
func (p Prize) validate(prefix string) error {
	var fe fieldErrs
	fe.text(prefix+"label", p.Label, 1, 60, true)
	fe.text(prefix+"label_bn", p.LabelBN, 0, 60, false)
	fe.color(prefix+"color", p.Color)
	switch p.Type {
	case PrizePercentOff:
		if p.Value < 1 || p.Value > 10000 {
			fe.add(prefix+"value", "out_of_range", "percent_off value is basis points between 1 and 10000 (1000 = 10%)")
		}
	case PrizeAmountOff:
		if p.Value < 1 {
			fe.add(prefix+"value", "out_of_range", "amount_off value must be a positive amount in minor units")
		}
	case PrizeFreeDelivery, PrizeNothing:
		if p.Value != 0 {
			fe.add(prefix+"value", "not_allowed", p.Type+" prizes have no value")
		}
	case PrizeGiftProduct:
		if p.GiftProductID == nil || *p.GiftProductID == uuid.Nil {
			fe.add(prefix+"gift_product_id", "required", "gift_product prizes need gift_product_id")
		}
		if p.Value < 0 {
			fe.add(prefix+"value", "out_of_range", "value is the gift's cost in minor units (>= 0)")
		}
	default:
		fe.add(prefix+"type", "invalid", "type must be percent_off, amount_off, free_delivery, gift_product or nothing")
	}
	if p.Type != PrizeGiftProduct && p.GiftProductID != nil {
		fe.add(prefix+"gift_product_id", "not_allowed", "only gift_product prizes have a gift_product_id")
	}
	if p.Weight < 0 || p.Weight > 1_000_000 {
		fe.add(prefix+"weight", "out_of_range", "weight must be between 0 and 1000000")
	}
	if p.MaxAwards != nil && *p.MaxAwards < 0 {
		fe.add(prefix+"max_awards", "out_of_range", "max_awards cannot be negative")
	}
	if p.MinOrderMinor < 0 {
		fe.add(prefix+"min_order_minor", "out_of_range", "min_order_minor cannot be negative")
	}
	if p.ValidityDays != nil && (*p.ValidityDays < 1 || *p.ValidityDays > 365) {
		fe.add(prefix+"validity_days", "out_of_range", "validity_days must be between 1 and 365")
	}
	if p.MaxDiscountMinor != nil {
		if p.Type != PrizePercentOff {
			fe.add(prefix+"max_discount_minor", "not_allowed", "max_discount_minor only applies to percent_off")
		} else if *p.MaxDiscountMinor < 1 {
			fe.add(prefix+"max_discount_minor", "out_of_range", "max_discount_minor must be positive")
		}
	}
	if p.CostMinor != nil && *p.CostMinor < 0 {
		fe.add(prefix+"cost_minor", "out_of_range", "cost_minor cannot be negative")
	}
	if p.Type == PrizeNothing && (p.MinOrderMinor != 0 || p.ValidityDays != nil || p.MaxDiscountMinor != nil || p.CostMinor != nil) {
		fe.add(prefix+"type", "inconsistent", "a 'nothing' prize carries no voucher terms")
	}
	return fe.err()
}

// ------------------------------------------------------------------------------------------------
// Simulation report (action play.simulate_distribution)
// ------------------------------------------------------------------------------------------------

// SimRow compares one prize's configured and simulated probability.
type SimRow struct {
	PrizeID      uuid.UUID `json:"prize_id"`
	Label        string    `json:"label"`
	Type         string    `json:"type"`
	Weight       int       `json:"weight"`
	ConfiguredBP int       `json:"configured_bp"` // weight / Σweight in basis points
	Wins         int       `json:"wins"`
	EmpiricalBP  int       `json:"empirical_bp"`
	DeltaBP      int       `json:"delta_bp"` // empirical − configured
	// WithinTolerance: |empirical − configured| ≤ 4σ of a binomial(n, p) (false only for a real bias).
	WithinTolerance bool `json:"within_tolerance"`
}

// SimResult is the Monte-Carlo fairness report.
type SimResult struct {
	CampaignID    uuid.UUID `json:"campaign_id"`
	N             int       `json:"n"`
	RespectLimits bool      `json:"respect_limits"`
	Rows          []SimRow  `json:"rows"`
	// NoPrize counts draws where nothing could be drawn (only with respect_limits).
	NoPrize     int     `json:"no_prize"`
	ChiSquare   float64 `json:"chi_square"`
	DegreesFree int     `json:"degrees_of_freedom"`
	// Fair is true when every row is within tolerance (only meaningful with respect_limits=false).
	Fair bool `json:"fair"`
}

// ------------------------------------------------------------------------------------------------
// misc helpers
// ------------------------------------------------------------------------------------------------

func ptr[T any](v T) *T { return &v }
