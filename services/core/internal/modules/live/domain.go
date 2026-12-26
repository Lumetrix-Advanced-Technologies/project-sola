package live

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ModuleID is the live module's id.
const ModuleID = "live"

// Permissions.
const (
	PermRead          = "live.read"
	PermSessionManage = "live.session.manage"
)

// Flags.
const (
	FlagPublicReplies = "live.public_replies"
	FlagAutoClaim     = "live.auto_claim"
)

// Actions.
const (
	ActionEndSession          = "live.end_session"
	ActionReleaseExpiredClaim = "live.release_expired_claims"
	ActionReplayComments      = "live.replay_comments"
)

// Events published (event catalog §3.10; a claim is a "lock" there and "ordered" is "converted").
const (
	EvSessionStarted = "live.session.started"
	EvSessionEnded   = "live.session.ended"
	EvLockCreated    = "live.lock.created"
	EvLockConverted  = "live.lock.converted"
	EvLockExpired    = "live.lock.expired"
	EvLockReleased   = "live.lock.released"
)

// Events consumed.
const (
	EvOrderPendingVerification = "sales.order.pending_verification"
	EvOrderCancelled           = "sales.order.cancelled"
	EvReservationExpired       = "stock.reservation.expired"
	EvReservationReleased      = "stock.reservation.released"
	EvContactMerged            = "crm.contact.merged"
)

// Job kinds.
const (
	JobProcessComment = "live.process_comment" // one per comment (webhook fast path persists, the worker decides)
	JobReply          = "live.reply"           // private (and optional public) reply after the business tx committed
	JobExpireClaim    = "live.expire_claim"    // one per claim, at expires_at + expiry_grace_seconds
)

// LivePlatform is one of the platforms below.
type LivePlatform = string

// Platforms.
const (
	PlatformFacebook  LivePlatform = "facebook"
	PlatformInstagram LivePlatform = "instagram"
)

// ValidPlatform reports whether p is a supported live platform.
func ValidPlatform(p string) bool { return p == PlatformFacebook || p == PlatformInstagram }

// PlatformChannel maps a live platform to the messaging channel used for contacts and replies.
func PlatformChannel(p string) contracts.Channel {
	if p == PlatformInstagram {
		return contracts.ChannelInstagram
	}
	return contracts.ChannelMessenger
}

// ChannelPlatform maps a Meta webhook channel (messenger | instagram) to a live platform ("" = unsupported).
func ChannelPlatform(ch string) string {
	switch ch {
	case "messenger", "page", "facebook":
		return PlatformFacebook
	case "instagram":
		return PlatformInstagram
	}
	return ""
}

// LiveSessionStatus is one of the session statuses below.
type LiveSessionStatus = string

// Session statuses.
const (
	SessionScheduled LiveSessionStatus = "scheduled"
	SessionLive      LiveSessionStatus = "live"
	SessionEnded     LiveSessionStatus = "ended"
)

// LiveCommentAction is one of the comment actions (what live did with a comment) below.
type LiveCommentAction = string

// Comment actions (what live did with a comment).
const (
	ActionPending      LiveCommentAction = "pending" // persisted, not processed yet (webhook fast path)
	ActionNone         LiveCommentAction = "none"    // not a claim (chatter, price question answered)
	ActionClaimed      LiveCommentAction = "claimed"
	ActionDuplicate    LiveCommentAction = "duplicate"
	ActionOutOfStock   LiveCommentAction = "out_of_stock"
	ActionUnknownCode  LiveCommentAction = "unknown_code"
	ActionNeedsVariant LiveCommentAction = "needs_variant"
	ActionIgnored      LiveCommentAction = "ignored" // session not live, auto-claim off, blocked...
)

// CommentActions lists every comment action (API filter validation).
var CommentActions = []string{ActionPending, ActionNone, ActionClaimed, ActionDuplicate, ActionOutOfStock,
	ActionUnknownCode, ActionNeedsVariant, ActionIgnored}

// CommentSource is one of the comment sources below.
type CommentSource = string

// Comment sources.
const (
	SourceWebhook   CommentSource = "webhook"
	SourceSimulated CommentSource = "simulated"
	SourceSeed      CommentSource = "seed"
)

// SandboxContactTag marks crm contacts created by simulated comments (rehearsals), like closer's sandbox.
const SandboxContactTag = "sandbox"

// LiveClaimStatus is one of the constants below.
type LiveClaimStatus = string

// Claim statuses. Event catalog naming: claim = lock, ordered = converted.
const (
	ClaimLocked    LiveClaimStatus = "locked"
	ClaimOrdered   LiveClaimStatus = "ordered"
	ClaimExpired   LiveClaimStatus = "expired"
	ClaimReleased  LiveClaimStatus = "released"
	ClaimCancelled LiveClaimStatus = "cancelled" // the order placed for the claim was cancelled
)

// ClaimStatuses lists every claim status.
var ClaimStatuses = []string{ClaimLocked, ClaimOrdered, ClaimExpired, ClaimReleased, ClaimCancelled}

// claimTransitions is the claim state machine. Late conversions are accepted (an order may be confirmed while
// the expiry or a release raced it: the customer did order); cancelled is terminal.
var claimTransitions = map[string][]string{
	ClaimLocked:    {ClaimOrdered, ClaimExpired, ClaimReleased, ClaimCancelled},
	ClaimOrdered:   {ClaimCancelled},
	ClaimExpired:   {ClaimOrdered, ClaimCancelled},
	ClaimReleased:  {ClaimOrdered, ClaimCancelled},
	ClaimCancelled: {},
}

// CanTransitionClaim reports whether a claim may move from → to.
func CanTransitionClaim(from, to string) bool {
	for _, s := range claimTransitions[from] {
		if s == to {
			return true
		}
	}
	return false
}

// Reply kinds (which template a private reply uses).
const (
	ReplyClaimed      = "claimed"
	ReplyClaimedNoURL = "claimed_no_link"
	ReplyDuplicate    = "duplicate"
	ReplyOutOfStock   = "out_of_stock"
	ReplyPrice        = "price"
	ReplyNeedsVariant = "needs_variant"
	ReplyUnknownCode  = "unknown_code"
)

// LiveReplyStatus is one of the reply statuses below.
type LiveReplyStatus = string

// Reply statuses.
const (
	ReplyNone        LiveReplyStatus = "none"
	ReplyPending     LiveReplyStatus = "pending"
	ReplySent        LiveReplyStatus = "sent"
	ReplyFailed      LiveReplyStatus = "failed"
	ReplySkipped     LiveReplyStatus = "skipped"
	ReplyUnsupported LiveReplyStatus = "unsupported" // public replies: the messenger port has no public-reply capability
)

// ReservationRef is the stock reservation ref of a comment's lock (event catalog §3.4, sales D-087).
func ReservationRef(commentID uuid.UUID) string { return "live:" + commentID.String() }

// IsLiveRef reports whether ref is a live lock reservation ref.
func IsLiveRef(ref string) bool { return strings.HasPrefix(ref, "live:") }

// ---- aggregates -------------------------------------------------------------------------------

// Featured is a product featured in a session under a code (stored in live.code_mappings).
type Featured struct {
	Code           string    `json:"code"`
	ProductID      uuid.UUID `json:"product_id"`
	SKU            string    `json:"sku"`
	Name           string    `json:"name"`
	LivePriceMinor *int64    `json:"live_price_minor"`
	Currency       string    `json:"currency"`
	MaxPerCustomer *int      `json:"max_per_customer"`
	Position       int       `json:"position"`
}

// Session is a live-selling session.
type Session struct {
	ID                      uuid.UUID         `json:"id"`
	Title                   string            `json:"title"`
	Platform                LivePlatform      `json:"platform"`
	AccountID               string            `json:"account_id"`
	ExternalVideoID         string            `json:"external_video_id"`
	Status                  LiveSessionStatus `json:"status"`
	ScheduledAt             *time.Time        `json:"scheduled_at"`
	StartedAt               *time.Time        `json:"started_at"`
	EndedAt                 *time.Time        `json:"ended_at"`
	LockTTLMinutes          *int              `json:"lock_ttl_minutes"`
	EffectiveLockTTLMinutes int               `json:"effective_lock_ttl_minutes"`
	CodePattern             string            `json:"code_pattern"`
	CurrentCode             string            `json:"current_code"`
	Notes                   string            `json:"notes"`
	Featured                []Featured        `json:"featured"`
	Stats                   map[string]any    `json:"stats"`
	Counts                  *SessionCounts    `json:"counts,omitempty"`
	CreatedBy               string            `json:"created_by"`
	Seeded                  bool              `json:"seeded,omitempty"`
	Version                 int               `json:"version"`
	Rev                     int               `json:"rev"`
	CreatedAt               time.Time         `json:"created_at"`
	UpdatedAt               time.Time         `json:"updated_at"`
}

// SessionCounts is the light summary shown in session lists.
type SessionCounts struct {
	Comments int `json:"comments"`
	Claims   int `json:"claims"`
	Locked   int `json:"locked"`
	Ordered  int `json:"ordered"`
}

// Comment is one live comment.
type Comment struct {
	ID                uuid.UUID         `json:"id"`
	SessionID         uuid.UUID         `json:"session_id"`
	Platform          LivePlatform      `json:"platform"`
	ExternalCommentID string            `json:"external_comment_id"`
	AuthorExternalID  string            `json:"author_external_id"`
	AuthorName        string            `json:"author_name"`
	Text              string            `json:"text"`
	Source            CommentSource     `json:"source"`
	Parsed            Parsed            `json:"parsed"`
	Action            LiveCommentAction `json:"action"`
	ActionReason      string            `json:"action_reason"`
	ProductID         *uuid.UUID        `json:"product_id"`
	ClaimID           *uuid.UUID        `json:"claim_id"`
	ContactID         *uuid.UUID        `json:"contact_id"`
	ReplyKind         string            `json:"reply_kind" ts:"LiveReplyKind"`
	ReplyStatus       LiveReplyStatus   `json:"reply_status"`
	ReplyError        string            `json:"reply_error"`
	RepliedAt         *time.Time        `json:"replied_at"`
	PublicReplyStatus LiveReplyStatus   `json:"public_reply_status"`
	CommentedAt       time.Time         `json:"commented_at"`
	ProcessedAt       *time.Time        `json:"processed_at"`
	Rev               int               `json:"rev"`
	CreatedAt         time.Time         `json:"created_at"`
	UpdatedAt         time.Time         `json:"updated_at"`
	changedAt         time.Time
	replyCtx          replyContext
}

// replyContext are the template facts captured when a comment is processed, so the reply job renders the
// message without calling the catalog again. It never holds the checkout link (that stays on the claim).
type replyContext struct {
	Product    string `json:"product,omitempty"`
	ProductBN  string `json:"product_bn,omitempty"`
	Variant    string `json:"variant,omitempty"`
	Code       string `json:"code,omitempty"`
	PriceMinor int64  `json:"price_minor,omitempty"`
	Currency   string `json:"currency,omitempty"`
	Qty        int    `json:"qty,omitempty"`
	Options    string `json:"options,omitempty"`
	Minutes    int    `json:"minutes,omitempty"`
}

// Claim is a timed stock lock for one viewer (event catalog: lock).
type Claim struct {
	ID               uuid.UUID       `json:"id"`
	SessionID        uuid.UUID       `json:"session_id"`
	CommentID        uuid.UUID       `json:"comment_id"`
	AuthorExternalID string          `json:"author_external_id"`
	AuthorName       string          `json:"author_name"`
	ContactID        *uuid.UUID      `json:"contact_id"`
	ProductID        uuid.UUID       `json:"product_id"`
	Code             string          `json:"code"`
	SKU              string          `json:"sku"`
	ProductName      string          `json:"product_name"`
	VariantLabel     string          `json:"variant_label"`
	Qty              qty.Qty         `json:"qty"`
	RequestedQty     qty.Qty         `json:"requested_qty"`
	UnitPriceMinor   int64           `json:"unit_price_minor"`
	Currency         string          `json:"currency"`
	ValueMinor       int64           `json:"value_minor"`
	ReservationRef   string          `json:"reservation_ref"`
	ReservationID    *uuid.UUID      `json:"reservation_id"`
	LinkID           *uuid.UUID      `json:"link_id"`
	CheckoutURL      string          `json:"checkout_url"`
	Status           LiveClaimStatus `json:"status"`
	ExpiresAt        time.Time       `json:"expires_at"`
	OrderID          *uuid.UUID      `json:"order_id"`
	OrderNumber      string          `json:"order_number"`
	OrderTotalMinor  *int64          `json:"order_total_minor"`
	OrderCurrency    string          `json:"order_currency"`
	OrderedAt        *time.Time      `json:"ordered_at"`
	ExpiredAt        *time.Time      `json:"expired_at"`
	ReleasedAt       *time.Time      `json:"released_at"`
	CancelledAt      *time.Time      `json:"cancelled_at"`
	ReleasedBy       string          `json:"released_by"`
	ReleaseReason    string          `json:"release_reason"`
	Pinned           bool            `json:"pinned"`
	Seeded           bool            `json:"seeded,omitempty"`
	Rev              int             `json:"rev"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
	changedAt        time.Time
}

// value computes ValueMinor = unit price × qty (banker's rounding; 0 on overflow).
func (c *Claim) value() {
	v, err := money.New(c.UnitPriceMinor, c.Currency).MulQty(c.Qty)
	if err == nil {
		c.ValueMinor = v.Minor
	}
}

// Stats are the live console numbers for one session.
type Stats struct {
	SessionID          uuid.UUID         `json:"session_id"`
	Status             LiveSessionStatus `json:"status"`
	Comments           int               `json:"comments"`
	CommentsByAction   map[string]int    `json:"comments_by_action" ts:"Record<LiveCommentAction, number>"`
	Viewers            int               `json:"viewers"` // distinct commenters
	Claims             int               `json:"claims"`
	ClaimsByStatus     map[string]int    `json:"claims_by_status" ts:"Record<LiveClaimStatus, number>"`
	Locked             int               `json:"locked"`
	Ordered            int               `json:"ordered"`
	Expired            int               `json:"expired"`
	Released           int               `json:"released"`
	Cancelled          int               `json:"cancelled"`
	Orders             int               `json:"orders"`              // distinct orders
	ConversionBP       int               `json:"conversion_bp"`       // ordered (incl. later cancelled) / claims, basis points
	ConversionRate     float64           `json:"conversion_rate"`     // display convenience (0..1), never used for money
	RevenueMinor       int64             `json:"revenue_minor"`       // Σ distinct order totals, excluding cancelled
	ClaimedValueMinor  int64             `json:"claimed_value_minor"` // Σ unit price × qty over every claim
	LockedValueMinor   int64             `json:"locked_value_minor"`  // Σ over claims still locked
	OrderedValueMinor  int64             `json:"ordered_value_minor"` // Σ claim values that converted
	Currency           string            `json:"currency"`
	RepliesSent        int               `json:"replies_sent"`
	RepliesFailed      int               `json:"replies_failed"`
	AvgLockToOrderSecs *int64            `json:"avg_lock_to_order_seconds"`
	TopProducts        []ProductStat     `json:"top_products"`
	ComputedAt         time.Time         `json:"computed_at"`
}

// ProductStat is a per-product line of the session stats.
type ProductStat struct {
	ProductID   uuid.UUID `json:"product_id"`
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	Claims      int       `json:"claims"`
	Ordered     int       `json:"ordered"`
	QtyClaimed  qty.Qty   `json:"qty_claimed"`
	QtyOrdered  qty.Qty   `json:"qty_ordered"`
	ValueMinor  int64     `json:"value_minor"`
	OutOfStock  int       `json:"out_of_stock"`
	PriceAsks   int       `json:"price_asks"`
	LastClaimAt time.Time `json:"last_claim_at"`
}

// ---- event payloads (event catalog §3.10; additive fields beyond the catalog are marked) --------

type sessionEvent struct {
	SessionID        uuid.UUID          `json:"session_id"`
	ChannelAccountID string             `json:"channel_account_id"`
	VideoID          string             `json:"video_id"`
	Platform         string             `json:"platform"`             // additive
	Title            string             `json:"title"`                // additive (merchant text, not PII)
	StartedAt        *time.Time         `json:"started_at,omitempty"` // additive
	EndedAt          *time.Time         `json:"ended_at,omitempty"`   // additive
	Stats            *sessionEventStats `json:"stats,omitempty"`
}

type sessionEventStats struct {
	Comments     int    `json:"comments"`
	Locks        int    `json:"locks"`
	Conversions  int    `json:"conversions"`
	Expired      int    `json:"expired"`
	Released     int    `json:"released"`      // additive
	RevenueMinor int64  `json:"revenue_minor"` // additive
	Currency     string `json:"currency"`      // additive
}

type lockCreatedEvent struct {
	LockID         uuid.UUID  `json:"lock_id"`
	SessionID      uuid.UUID  `json:"session_id"`
	CommentID      uuid.UUID  `json:"comment_id"`
	ProductID      uuid.UUID  `json:"product_id"`
	VariantID      *uuid.UUID `json:"variant_id,omitempty"`
	Qty            qty.Qty    `json:"qty"`
	ReservationRef string     `json:"reservation_ref"`
	ExpiresAt      time.Time  `json:"expires_at"`
	ContactID      *uuid.UUID `json:"contact_id,omitempty"` // additive
	UnitPriceMinor int64      `json:"unit_price_minor"`     // additive
	Currency       string     `json:"currency"`             // additive
	LinkIssued     bool       `json:"link_issued"`          // additive
	LinkID         *uuid.UUID `json:"link_id,omitempty"`    // additive (checkout jti)
	Platform       string     `json:"platform"`             // additive
}

type lockConvertedEvent struct {
	LockID          uuid.UUID `json:"lock_id"`
	OrderID         uuid.UUID `json:"order_id"`
	SessionID       uuid.UUID `json:"session_id"`        // additive
	ReservationRef  string    `json:"reservation_ref"`   // additive
	OrderTotalMinor int64     `json:"order_total_minor"` // additive
	Currency        string    `json:"currency"`          // additive
	Pinned          bool      `json:"pinned"`            // additive: the adopted reservation no longer expires
}

type lockEndedEvent struct {
	LockID         uuid.UUID `json:"lock_id"`
	ReservationRef string    `json:"reservation_ref"`
	By             string    `json:"by,omitempty"`     // released only
	SessionID      uuid.UUID `json:"session_id"`       // additive
	Reason         string    `json:"reason,omitempty"` // additive
}

// ---- input validation helpers -----------------------------------------------------------------

func fieldErr(field, code, msg string) error {
	return apperr.Invalid("invalid input", apperr.Field(field, code, msg))
}

// NormalizeCode turns a typed or configured code into its compact comparable form ("a-12" → "A12").
func NormalizeCode(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r - 'a' + 'A')
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= '০' && r <= '৯':
			b.WriteRune('0' + (r - '০'))
		}
	}
	return b.String()
}

// codeLookupKeys are the catalog codes to try for a compact code: as typed ("A12") and with a dash between
// the letter prefix and the digits ("A-12"), because stock stores codes as the merchant wrote them.
func codeLookupKeys(code string) []string {
	keys := []string{code}
	i := 0
	for i < len(code) && code[i] >= 'A' && code[i] <= 'Z' {
		i++
	}
	if i > 0 && i < len(code) && code[i] >= '0' && code[i] <= '9' {
		keys = append(keys, code[:i]+"-"+code[i:])
	}
	return keys
}

func cleanText(s string, max int) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if len([]rune(s)) > max {
		s = string([]rune(s)[:max])
	}
	return s
}

func firstName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if f := strings.Fields(name); len(f) > 0 {
		return f[0]
	}
	return name
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("live: marshal: %v", err))
	}
	return b
}
