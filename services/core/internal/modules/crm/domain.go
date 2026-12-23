package crm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// ModuleID is crm's module id.
const ModuleID = "crm"

// Permissions (contract §10). Roles: viewer gets crm.read; sales/admin/owner get crm.*.
const (
	PermRead           = "crm.read"
	PermContactManage  = "crm.contact.manage"
	PermDealManage     = "crm.deal.manage"
	PermActivityManage = "crm.activity.manage"
	PermSegmentManage  = "crm.segment.manage"
)

// Feature flags.
const (
	FlagSegments       = "crm.segments"
	FlagDealAutomation = "crm.deal_automation"
)

// Ops actions.
const (
	ActionMergeContacts         = "crm.merge_contacts"
	ActionRecomputeStats        = "crm.recompute_stats"
	ActionAnonymizeContact      = "crm.anonymize_contact"
	ActionEnsureDefaultPipeline = "crm.ensure_default_pipeline"
	ActionRewrapPepper          = "crm.rewrap_pepper"
)

// Published events (kb/architecture/event-catalog.md §3.3).
const (
	EventContactCreated   = "crm.contact.created"
	EventContactUpdated   = "crm.contact.updated"
	EventContactMerged    = "crm.contact.merged"
	EventContactArchived  = "crm.contact.archived"
	EventIdentityLinked   = "crm.channel_identity.linked"
	EventDealCreated      = "crm.deal.created"
	EventDealStageChanged = "crm.deal.stage_changed"
	EventDealWon          = "crm.deal.won"
	EventDealLost         = "crm.deal.lost"
)

// Consumed events.
const (
	EvSalesOrderAll           = "sales.order.*"
	EvSalesReturnAll          = "sales.return.*"
	EvSalesQuoteAll           = "sales.quote.*"
	EvShieldAssessment        = "shield.assessment.completed"
	EvConversationStarted     = "closer.conversation.started"
	EvConversationHandedOff   = "closer.conversation.handed_off"
	EvIdentityTenantCreated   = "identity.tenant.created"
	EvOpsTenantCreated        = "ops.tenant.created"
	salesOrderPrefix          = "sales.order."
	salesQuotePrefix          = "sales.quote."
	jobStaleDeal              = "crm.deal_stale_check"
	jobPepperRewrap           = "crm.pepper_rewrap" // re-derives phone_hmac with the current pepper (ADR-0010 §4, pepper.go)
	maxTags                   = 50
	maxTagLen                 = 50
	maxAddresses              = 10
	maxMergeChain             = 10
	defaultCurrency           = "BDT"
	defaultPipelineNameFallbk = "Sales Pipeline"
)

// TagRiskHigh is set on contacts whose latest shield assessment scored at or
// above the risk_tag_min_score setting.
const TagRiskHigh = "risk:high"

// Kind is a contact kind.
type Kind string

// Contact kinds.
const (
	KindPerson  Kind = "person"
	KindCompany Kind = "company"
)

// Valid reports a known kind.
func (k Kind) Valid() bool { return k == KindPerson || k == KindCompany }

// Lifecycle is a contact's relationship stage.
type Lifecycle string

// Lifecycles.
const (
	LifecycleLead     Lifecycle = "lead"
	LifecycleCustomer Lifecycle = "customer"
	LifecycleVendor   Lifecycle = "vendor"
	LifecycleBlocked  Lifecycle = "blocked"
)

// Lifecycles lists every lifecycle.
var Lifecycles = []Lifecycle{LifecycleLead, LifecycleCustomer, LifecycleVendor, LifecycleBlocked}

// Valid reports a known lifecycle.
func (l Lifecycle) Valid() bool { return slices.Contains(Lifecycles, l) }

// precedence orders lifecycles for merges: the "strongest" survives
// (blocked > vendor > customer > lead).
func (l Lifecycle) precedence() int {
	switch l {
	case LifecycleBlocked:
		return 3
	case LifecycleVendor:
		return 2
	case LifecycleCustomer:
		return 1
	}
	return 0
}

// strongerLifecycle returns the lifecycle that wins a merge.
func strongerLifecycle(a, b Lifecycle) Lifecycle {
	if b.precedence() > a.precedence() {
		return b
	}
	return a
}

// Locales.
const (
	LocaleBN       = "bn"
	LocaleEN       = "en"
	LocaleBanglish = "banglish"
)

// normalizeLocale maps "bn", "bn-BD", "bn_BD", "en_GB", "banglish" … to the
// crm locale set; ok=false for anything else.
func normalizeLocale(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "", false
	}
	switch {
	case s == LocaleBanglish:
		return LocaleBanglish, true
	case s == "bn" || strings.HasPrefix(s, "bn-") || strings.HasPrefix(s, "bn_"):
		return LocaleBN, true
	case s == "en" || strings.HasPrefix(s, "en-") || strings.HasPrefix(s, "en_"):
		return LocaleEN, true
	}
	return "", false
}

// ContactAddress is a contracts.Address plus a label and the default flag.
type ContactAddress struct {
	contracts.Address
	Label     string `json:"label,omitempty"`
	IsDefault bool   `json:"is_default"`
}

func (a ContactAddress) key() string {
	return strings.ToLower(strings.Join(strings.Fields(a.Address.String()), " "))
}

// Stats are derived from crm.order_facts (never edited by users).
type Stats struct {
	OrdersCount    int        `json:"orders_count"` // orders that left draft (incl. cancelled)
	DeliveredCount int        `json:"delivered_count"`
	RefusedCount   int        `json:"refused_count"`
	ReturnedCount  int        `json:"returned_count"`
	CancelledCount int        `json:"cancelled_count"`
	LTVMinor       int64      `json:"ltv_minor"` // Σ delivered order totals
	Currency       string     `json:"currency"`
	LastOrderAt    *time.Time `json:"last_order_at"`
	// DeliveryRateBP = delivered / (delivered + refused + returned) in basis
	// points; nil when the contact has no outcome yet.
	DeliveryRateBP *int `json:"delivery_rate_bp"`
}

func (s *Stats) fillRate() {
	den := s.DeliveredCount + s.RefusedCount + s.ReturnedCount
	if den == 0 {
		s.DeliveryRateBP = nil
		return
	}
	r := s.DeliveredCount * 10000 / den
	s.DeliveryRateBP = &r
}

// Risk is the latest shield assessment seen for a contact.
type Risk struct {
	Score      int       `json:"score"`
	Decision   string    `json:"decision"`
	AssessedAt time.Time `json:"assessed_at"`
}

// Identity is a contact's id on a channel.
type Identity struct {
	ID         uuid.UUID         `json:"id"`
	ContactID  uuid.UUID         `json:"contact_id"`
	Channel    contracts.Channel `json:"channel"`
	ExternalID string            `json:"external_id"`
	AccountID  string            `json:"account_id"`
	Profile    contracts.Profile `json:"profile"`
	LastSeenAt *time.Time        `json:"last_seen_at"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

// Contact is the CRM contact read model (API shape).
type Contact struct {
	ID             uuid.UUID        `json:"id"`
	Kind           Kind             `json:"kind"`
	Name           string           `json:"name"`
	Phone          string           `json:"phone"` // E.164 or ""
	Email          string           `json:"email"`
	Addresses      []ContactAddress `json:"addresses"`
	District       string           `json:"district"`
	Tags           []string         `json:"tags"`
	Lifecycle      Lifecycle        `json:"lifecycle"`
	SourceChannel  string           `json:"source_channel"`
	Locale         string           `json:"locale"`
	MarketingOptIn bool             `json:"marketing_opt_in"`
	OptedInAt      *time.Time       `json:"opted_in_at"`
	OwnerUserID    *uuid.UUID       `json:"owner_user_id"`
	Notes          string           `json:"notes"`
	AvatarURL      string           `json:"avatar_url"`
	Stats          Stats            `json:"stats"`
	Risk           *Risk            `json:"risk"`
	Identities     []Identity       `json:"identities,omitempty"` // detail endpoints only
	FirstSeenAt    time.Time        `json:"first_seen_at"`
	MergedIntoID   *uuid.UUID       `json:"merged_into_id"`
	ArchivedAt     *time.Time       `json:"archived_at"`
	AnonymizedAt   *time.Time       `json:"anonymized_at"`
	Version        int              `json:"version"`
	CreatedAt      time.Time        `json:"created_at"`
	UpdatedAt      time.Time        `json:"updated_at"`

	phoneHMAC     string
	pepperVersion int // the OWLETLY_PII_PEPPER version phoneHMAC was derived with (config.PIIPepperVersion when set here)
}

// DefaultAddress returns the default address (nil when none).
func (c Contact) DefaultAddress() *ContactAddress {
	for i := range c.Addresses {
		if c.Addresses[i].IsDefault {
			a := c.Addresses[i]
			return &a
		}
	}
	if len(c.Addresses) > 0 {
		a := c.Addresses[0]
		return &a
	}
	return nil
}

// Active reports a live (not merged, archived or erased) contact.
func (c Contact) Active() bool {
	return c.MergedIntoID == nil && c.ArchivedAt == nil && c.AnonymizedAt == nil
}

// toContract renders the port DTO.
func (c Contact) toContract() contracts.Contact {
	out := contracts.Contact{
		ID: c.ID, Name: c.Name, Phone: c.Phone, Email: c.Email, Tags: append([]string{}, c.Tags...),
		Identities: []contracts.ChannelIdentity{}, Source: contracts.Channel(c.SourceChannel),
		MarketingOptIn: c.MarketingOptIn, Blocked: c.Lifecycle == LifecycleBlocked,
		Lifecycle: string(c.Lifecycle), Locale: c.Locale, District: c.District,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
	if a := c.DefaultAddress(); a != nil {
		addr := a.Address
		out.DefaultAddress = &addr
	}
	for _, id := range c.Identities {
		out.Identities = append(out.Identities, contracts.ChannelIdentity{Channel: id.Channel, ExternalID: id.ExternalID, AccountID: id.AccountID})
	}
	return out
}

// ---------------------------------------------------------------------------
// normalisation helpers (pure; table-tested in domain_test.go)
// ---------------------------------------------------------------------------

// cleanText trims, collapses internal whitespace and enforces a rune limit.
func cleanText(s string, max int) (string, bool) {
	s = strings.Join(strings.Fields(s), " ")
	return s, utf8.RuneCountInString(s) <= max
}

// normalizeTag lowercases, trims and replaces inner whitespace with "-".
// Empty, too long or comma-containing tags are rejected.
func normalizeTag(t string) (string, bool) {
	t = strings.ToLower(strings.Join(strings.Fields(t), "-"))
	if t == "" || utf8.RuneCountInString(t) > maxTagLen || strings.ContainsAny(t, ",\"'") {
		return "", false
	}
	for _, r := range t {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return t, true
}

// normalizeTags normalises, dedupes and sorts tags; field names the error path.
func normalizeTags(field string, in []string) ([]string, error) {
	seen := map[string]bool{}
	out := []string{}
	for i, t := range in {
		n, ok := normalizeTag(t)
		if !ok {
			return nil, apperr.Invalid("invalid tag", apperr.Field(fmt.Sprintf("%s[%d]", field, i), "invalid_tag",
				fmt.Sprintf("tags are 1–%d characters without commas or quotes", maxTagLen)))
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	if len(out) > maxTags {
		return nil, apperr.Invalid("too many tags", apperr.Field(field, "too_many", fmt.Sprintf("at most %d tags", maxTags)))
	}
	slices.Sort(out)
	return out, nil
}

// unionTags returns the sorted union of a and b (both already normalised).
func unionTags(a, b []string) []string {
	out := append(append([]string{}, a...), b...)
	slices.Sort(out)
	return slices.Compact(out)
}

// withoutTags removes every tag in rm from a.
func withoutTags(a, rm []string) []string {
	out := []string{}
	for _, t := range a {
		if !slices.Contains(rm, t) {
			out = append(out, t)
		}
	}
	return out
}

// normalizeEmail returns a trimmed email or ok=false when it is not plausible.
func normalizeEmail(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) < 3 || len(s) > 254 || strings.ContainsAny(s, " \t\r\n<>,;") {
		return "", false
	}
	local, domain, found := strings.Cut(s, "@")
	if !found || local == "" || domain == "" || strings.Contains(domain, "@") || !strings.Contains(domain, ".") {
		return "", false
	}
	return s, true
}

// normalizeAddresses validates, dedupes and fixes the default flag (exactly
// one default when the list is non-empty: the first flagged, else the first).
func normalizeAddresses(field string, in []ContactAddress) ([]ContactAddress, error) {
	out := []ContactAddress{}
	seen := map[string]bool{}
	var fes []apperr.FieldError
	for i, a := range in {
		p := fmt.Sprintf("%s[%d]", field, i)
		a.Line1, _ = cleanText(a.Line1, 300)
		a.Area, _ = cleanText(a.Area, 100)
		a.Upazila, _ = cleanText(a.Upazila, 100)
		a.District, _ = cleanText(a.District, 100)
		a.Division, _ = cleanText(a.Division, 100)
		a.PostCode, _ = cleanText(a.PostCode, 20)
		a.Label, _ = cleanText(a.Label, 50)
		a.Country = strings.ToUpper(strings.TrimSpace(a.Country))
		if a.Country == "" {
			a.Country = "BD"
		}
		if len(a.Country) != 2 {
			fes = append(fes, apperr.Field(p+".country", "invalid", "use an ISO 3166-1 alpha-2 code"))
			continue
		}
		if a.Line1 == "" && a.District == "" {
			fes = append(fes, apperr.Field(p, "required", "an address needs at least a line or a district"))
			continue
		}
		k := a.key()
		if seen[k] {
			if a.IsDefault { // a later duplicate may carry the default flag
				for j := range out {
					if out[j].key() == k {
						out[j].IsDefault = true
					}
				}
			}
			continue
		}
		seen[k] = true
		out = append(out, a)
	}
	if len(fes) > 0 {
		return nil, apperr.Invalid("invalid address", fes...)
	}
	if len(out) > maxAddresses {
		return nil, apperr.Invalid("too many addresses", apperr.Field(field, "too_many", fmt.Sprintf("at most %d addresses", maxAddresses)))
	}
	fixDefault(out)
	return out, nil
}

func fixDefault(list []ContactAddress) {
	def := -1
	for i := range list {
		if list[i].IsDefault && def < 0 {
			def = i
		}
		list[i].IsDefault = false
	}
	if len(list) == 0 {
		return
	}
	if def < 0 {
		def = 0
	}
	list[def].IsDefault = true
}

// addAddress appends a (if new) and keeps exactly one default. When the list
// was empty the new address becomes the default.
func addAddress(list []ContactAddress, a contracts.Address, makeDefault bool) ([]ContactAddress, bool) {
	na, err := normalizeAddresses("address", []ContactAddress{{Address: a}})
	if err != nil || len(na) == 0 {
		return list, false
	}
	out := append([]ContactAddress{}, list...)
	for i := range out {
		if out[i].key() == na[0].key() {
			if makeDefault && !out[i].IsDefault {
				for j := range out {
					out[j].IsDefault = j == i
				}
				return out, true
			}
			return out, false
		}
	}
	if len(out) >= maxAddresses {
		return out, false
	}
	na[0].IsDefault = makeDefault || len(out) == 0
	if na[0].IsDefault {
		for j := range out {
			out[j].IsDefault = false
		}
	}
	return append(out, na[0]), true
}

// mergeAddresses appends b's addresses to a (dedupe), keeping a's default.
func mergeAddresses(a, b []ContactAddress) []ContactAddress {
	out := append([]ContactAddress{}, a...)
	seen := map[string]bool{}
	for _, x := range out {
		seen[x.key()] = true
	}
	for _, x := range b {
		if seen[x.key()] || len(out) >= maxAddresses {
			continue
		}
		seen[x.key()] = true
		x.IsDefault = false
		out = append(out, x)
	}
	fixDefault(out)
	return out
}

func districtOf(list []ContactAddress) string {
	for _, a := range list {
		if a.IsDefault {
			return a.District
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// order facts (projection of sales.order.*)
// ---------------------------------------------------------------------------

// statusRank orders statuses so late/duplicate events never move an order
// backwards: terminal outcomes share the highest rank.
func statusRank(s contracts.OrderStatus) int {
	switch s {
	case contracts.StatusDraft:
		return 0
	case contracts.StatusPendingVerification:
		return 1
	case contracts.StatusVoiceConfirming:
		return 2
	case contracts.StatusAdvanceRequired:
		return 3
	case contracts.StatusReadyForDispatch:
		return 4
	case contracts.StatusDispatched:
		return 5
	case contracts.StatusDelivered, contracts.StatusRefused, contracts.StatusReturned, contracts.StatusCancelled:
		return 6
	}
	return -1
}

// orderFact is one row of crm.order_facts.
type orderFact struct {
	OrderID     uuid.UUID
	ContactID   uuid.UUID
	Number      string
	Status      contracts.OrderStatus
	StatusAt    time.Time
	HasTotal    bool
	TotalMinor  int64
	TotalAt     time.Time
	Currency    string
	Channel     string
	PlacedAt    *time.Time
	DeliveredAt *time.Time
	Source      string
}

// mergeOrderFact folds an incoming observation into the stored fact. It is
// commutative and idempotent: the highest-ranked (then newest) status wins,
// the newest total wins, first-seen descriptive fields stick, and the earliest
// placed/delivered timestamps are kept. in.Status may be "" (amount-only
// observation, e.g. sales.order.amended).
func mergeOrderFact(cur *orderFact, in orderFact) (orderFact, bool) {
	if cur == nil {
		out := in
		if out.Status == "" {
			out.Status = contracts.StatusDraft
			out.StatusAt = time.Time{}
		}
		if !out.HasTotal {
			out.TotalAt = time.Time{}
		}
		return out, true
	}
	out := *cur
	if in.Status != "" {
		ri, rc := statusRank(in.Status), statusRank(cur.Status)
		if ri > rc || (ri == rc && in.StatusAt.After(cur.StatusAt)) {
			out.Status, out.StatusAt = in.Status, in.StatusAt
		}
	}
	if in.HasTotal && (!out.HasTotal || !in.TotalAt.Before(out.TotalAt)) {
		out.TotalMinor, out.TotalAt, out.HasTotal = in.TotalMinor, in.TotalAt, true
	}
	if out.Number == "" {
		out.Number = in.Number
	}
	if out.Currency == "" {
		out.Currency = in.Currency
	}
	if out.Channel == "" {
		out.Channel = in.Channel
	}
	out.PlacedAt = earliest(out.PlacedAt, in.PlacedAt)
	out.DeliveredAt = earliest(out.DeliveredAt, in.DeliveredAt)
	return out, !factEqual(*cur, out)
}

func earliest(a, b *time.Time) *time.Time {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	case b.Before(*a):
		return b
	}
	return a
}

func factEqual(a, b orderFact) bool {
	eqT := func(x, y *time.Time) bool { return (x == nil) == (y == nil) && (x == nil || x.Equal(*y)) }
	return a.Status == b.Status && a.StatusAt.Equal(b.StatusAt) && a.HasTotal == b.HasTotal && a.TotalMinor == b.TotalMinor &&
		a.TotalAt.Equal(b.TotalAt) && a.Number == b.Number && a.Currency == b.Currency && a.Channel == b.Channel &&
		eqT(a.PlacedAt, b.PlacedAt) && eqT(a.DeliveredAt, b.DeliveredAt)
}

// statsFromFacts computes contact stats from its order facts (the SQL
// recompute in store.go implements the same rules; tests assert both agree).
func statsFromFacts(facts []orderFact, currency string) Stats {
	st := Stats{Currency: currency}
	for _, f := range facts {
		if f.Status == contracts.StatusDraft {
			continue
		}
		st.OrdersCount++
		switch f.Status {
		case contracts.StatusDelivered:
			st.DeliveredCount++
			if f.Currency == currency {
				st.LTVMinor += f.TotalMinor
			}
		case contracts.StatusRefused:
			st.RefusedCount++
		case contracts.StatusReturned:
			st.ReturnedCount++
		case contracts.StatusCancelled:
			st.CancelledCount++
		}
		if f.PlacedAt != nil && (st.LastOrderAt == nil || f.PlacedAt.After(*st.LastOrderAt)) {
			t := *f.PlacedAt
			st.LastOrderAt = &t
		}
	}
	st.fillRate()
	return st
}

// promoteLifecycle applies "first delivered order → customer" (leads only;
// vendors and blocked contacts are never changed by order outcomes).
func promoteLifecycle(cur Lifecycle, delivered int) Lifecycle {
	if cur == LifecycleLead && delivered > 0 {
		return LifecycleCustomer
	}
	return cur
}

// ---------------------------------------------------------------------------
// contact diff (crm.contact.updated changed_fields)
// ---------------------------------------------------------------------------

func diffContact(a, b Contact) []string {
	var out []string
	add := func(cond bool, f string) {
		if cond {
			out = append(out, f)
		}
	}
	jsonEq := func(x, y any) bool {
		bx, _ := json.Marshal(x)
		by, _ := json.Marshal(y)
		return bytes.Equal(bx, by)
	}
	add(a.Kind != b.Kind, "kind")
	add(a.Name != b.Name, "name")
	add(a.Phone != b.Phone, "phone")
	add(a.Email != b.Email, "email")
	add(!jsonEq(a.Addresses, b.Addresses), "addresses")
	add(!slices.Equal(a.Tags, b.Tags), "tags")
	add(a.Lifecycle != b.Lifecycle, "lifecycle")
	add(a.SourceChannel != b.SourceChannel, "source_channel")
	add(a.Locale != b.Locale, "locale")
	add(a.MarketingOptIn != b.MarketingOptIn, "marketing_opt_in")
	add(!jsonEq(a.OwnerUserID, b.OwnerUserID), "owner_user_id")
	add(a.Notes != b.Notes, "notes")
	add(a.AvatarURL != b.AvatarURL, "avatar_url")
	return out
}

// ---------------------------------------------------------------------------
// Optional: PATCH fields that distinguish "absent" from "null"
// ---------------------------------------------------------------------------

// Optional is a JSON field that records whether it was present; Value nil
// with Set true means an explicit null (clear).
type Optional[T any] struct {
	Set   bool
	Value *T
}

// UnmarshalJSON implements json.Unmarshaler.
func (o *Optional[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(bytes.TrimSpace(b)) == "null" {
		o.Value = nil
		return nil
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	o.Value = &v
	return nil
}

// MarshalJSON implements json.Marshaler (round-trips for tests/SDK fixtures).
func (o Optional[T]) MarshalJSON() ([]byte, error) {
	if o.Value == nil {
		return []byte("null"), nil
	}
	return json.Marshal(*o.Value)
}

// ---------------------------------------------------------------------------
// errors (stable problem codes)
// ---------------------------------------------------------------------------

var (
	errContactNotFound  = contracts.ErrContactNotFound
	errVersionConflict  = apperr.Conflict("version_conflict", "the record was changed by someone else; reload and retry")
	errFeatureDisabled  = apperr.Forbidden("feature_disabled", "this feature is disabled for the workspace")
	errContactInactive  = apperr.Unprocessable("contact_inactive", "the contact is merged, archived or erased")
	errPhoneTaken       = apperr.Conflict("phone_taken", "another contact already has this phone number")
	errStageNotFound    = apperr.NotFound("stage", nil)
	errPipelineNotFound = apperr.NotFound("pipeline", nil)
	errDealNotFound     = apperr.NotFound("deal", nil)
)
