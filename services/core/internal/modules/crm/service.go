package crm

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/settings"
)

// Settings are crm's runtime-tunable settings (the schema and defaults in the field tags).
type Settings struct {
	DefaultPipeline                string `json:"default_pipeline" min:"1" max:"100" default:"Sales Pipeline" doc:"Name (case-insensitive) or id of the pipeline new deals go to. Created with the default stages when missing."`
	DedupeByPhone                  bool   `json:"dedupe_by_phone" default:"true" doc:"Link a chat identity to the existing contact with the same phone (and fold a chat-only contact into it) instead of keeping duplicates."`
	AutoCreateDealFromConversation bool   `json:"auto_create_deal_from_conversation" default:"false" doc:"Open a deal in the default pipeline when a new conversation starts (needs flag crm.deal_automation). Idempotent per conversation."`
	StaleDealDays                  int    `json:"stale_deal_days" min:"1" max:"365" default:"14" doc:"An open deal without a stage move or activity for this many days is stale; with crm.deal_automation a follow-up task is created for its owner."`
	RiskTagging                    bool   `json:"risk_tagging" default:"true" doc:"Tag contacts \"risk:high\" from the latest owlERP Shield assessment."`
	RiskTagMinScore                int    `json:"risk_tag_min_score" min:"0" max:"100" default:"70" doc:"Shield score (0–100, higher = riskier) at or above which a contact is tagged risk:high; a later lower score removes the tag."`
	RequireLostReason              bool   `json:"require_lost_reason" default:"false" doc:"Moving a deal to a lost stage requires a lost reason."`
	DefaultCurrency                string `json:"default_currency" pattern:"^[A-Z]{3}$" default:"BDT" doc:"ISO 4217 currency for new deals and lifetime value."`
	MaxMergeBatch                  int    `json:"max_merge_batch" min:"1" max:"100" default:"20" doc:"Most duplicates folded into one contact per merge request."`
}

var defaultSettings = settings.DefaultsOf[Settings]()

type service struct {
	d  *module.Deps
	st store

	created   *prometheus.CounterVec // source
	merged    *prometheus.CounterVec
	dealMoves *prometheus.CounterVec // outcome
	consumed  *prometheus.CounterVec // type, result
	rewrapped *prometheus.CounterVec // contacts moved to the current pepper version (pepper.go)
}

func newService(d *module.Deps) *service {
	return &service{
		d:         d,
		created:   d.Metrics.Counter(ModuleID, "contacts_created_total", "Contacts created by source", "source"),
		merged:    d.Metrics.Counter(ModuleID, "contacts_merged_total", "Duplicate contacts merged into a winner"),
		dealMoves: d.Metrics.Counter(ModuleID, "deal_stage_moves_total", "Deal stage moves by resulting status", "status"),
		consumed:  d.Metrics.Counter(ModuleID, "events_consumed_total", "Consumed events by type and result", "type", "result"),
		rewrapped: d.Metrics.Counter(ModuleID, "pepper_rewrapped_total", "Contacts whose phone pseudonym was re-derived with the current pepper"),
	}
}

func (s *service) now() time.Time { return s.d.Clock.Now().UTC() }

// dayZone is the workspace's zone (tenant.timezone, D-024; BUG-1043): the day "due today" ends and segment dates are
// counted in. Asia/Dhaka while the profile cannot be read (logged). Inside a transaction pass db.WithTx(ctx, tx): the
// profile is then read through it.
func (s *service) dayZone(ctx context.Context, tenantID uuid.UUID) *time.Location {
	_, loc, err := contracts.WorkspaceZone(ctx, s.d.Ports, tenantID)
	if err != nil && ports.Has[contracts.Workspace](s.d.Ports) {
		s.d.Log.Warn("crm: workspace time zone unavailable; Dhaka days", "tenant_id", tenantID, "err", err)
	}
	return loc
}

// settings returns the effective settings (defaults on a read failure, so a
// settings outage never blocks contact capture).
func (s *service) settings(ctx context.Context, tenantID uuid.UUID) Settings {
	cfg := defaultSettings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		s.d.Log.Warn("crm: settings unavailable, using defaults", "err", err)
		return defaultSettings
	}
	if cfg.DefaultCurrency == "" {
		cfg.DefaultCurrency = defaultCurrency
	}
	if cfg.MaxMergeBatch <= 0 {
		cfg.MaxMergeBatch = defaultSettings.MaxMergeBatch
	}
	if cfg.StaleDealDays <= 0 {
		cfg.StaleDealDays = defaultSettings.StaleDealDays
	}
	return cfg
}

func (s *service) phoneHMAC(e164 string) string {
	if e164 == "" {
		return ""
	}
	return contracts.PhoneHMAC(s.d.Config.PIIPepper, e164)
}

// setPhone sets (or clears) the phone and its HMAC.
func (s *service) setPhone(c *Contact, e164 string) {
	c.Phone = e164
	if e164 == "" {
		// A phone cleared on a live contact means "wrong number": its pseudonym
		// goes too (erasure keeps phone_hmac via store.anonymize instead).
		c.phoneHMAC, c.pepperVersion = "", 0
		return
	}
	c.phoneHMAC, c.pepperVersion = s.phoneHMAC(e164), s.d.Config.PIIPepperVersion
}

func actorString(ctx context.Context) string { return audit.ActorFrom(ctx).String() }

// publish writes an event to the outbox inside tx.
func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ, subject string, data any) (events.Event, error) {
	evt, err := events.New(tenantID, typ, subject, data)
	if err != nil {
		return evt, err
	}
	return evt, s.d.Bus.PublishTx(ctx, tx, evt)
}

// timeline writes a system entry on a contact.
func (s *service) timeline(ctx context.Context, tx pgx.Tx, tenantID, contactID uuid.UUID, kind, summary string, data any, at time.Time, dedupe string) error {
	return s.st.insertTimeline(ctx, tx, tenantID, timelineEvent{ID: ids.New(), ContactID: contactID, Kind: kind, Summary: summary,
		Data: data, OccurredAt: at, DedupeKey: dedupe}, s.now())
}

// ---------------------------------------------------------------------------
// contact create / read / update
// ---------------------------------------------------------------------------

// ContactInput creates a contact (POST /contacts).
type ContactInput struct {
	Kind           Kind             `json:"kind"`
	Name           string           `json:"name"`
	Phone          string           `json:"phone"`
	Email          string           `json:"email"`
	Addresses      []ContactAddress `json:"addresses" ts:"AddressInput[]"`
	Tags           []string         `json:"tags"`
	Lifecycle      Lifecycle        `json:"lifecycle"`
	SourceChannel  string           `json:"source_channel" ts:"'instagram' | 'live_stream' | 'manual' | 'messenger' | 'pos' | 'web' | 'whatsapp'"`
	Locale         string           `json:"locale"`
	MarketingOptIn bool             `json:"marketing_opt_in"`
	OwnerUserID    *uuid.UUID       `json:"owner_user_id" ts:"null"`
	Notes          string           `json:"notes"`
	AvatarURL      string           `json:"avatar_url"`
}

// ContactPatch is a partial update (PATCH /contacts/{id}); absent fields are
// unchanged; nullable fields accept null to clear.
type ContactPatch struct {
	Kind           *Kind               `json:"kind"`
	Name           *string             `json:"name"`
	Phone          Optional[string]    `json:"phone"`
	Email          Optional[string]    `json:"email"`
	Addresses      *[]ContactAddress   `json:"addresses" ts:"AddressInput[]"`
	Tags           *[]string           `json:"tags"`
	Lifecycle      *Lifecycle          `json:"lifecycle"`
	SourceChannel  Optional[string]    `json:"source_channel" ts:"Channel | null"`
	Locale         Optional[string]    `json:"locale"`
	MarketingOptIn *bool               `json:"marketing_opt_in"`
	OwnerUserID    Optional[uuid.UUID] `json:"owner_user_id"`
	Notes          *string             `json:"notes"`
	AvatarURL      Optional[string]    `json:"avatar_url"`
	Version        *int                `json:"version"` // optimistic locking (optional)
}

func (s *service) blankContact(now time.Time, cur string) Contact {
	return Contact{ID: ids.New(), Kind: KindPerson, Lifecycle: LifecycleLead, Addresses: []ContactAddress{}, Tags: []string{},
		FirstSeenAt: now, CreatedAt: now, UpdatedAt: now, Version: 1, Stats: Stats{Currency: cur}}
}

// validateInput normalises a create request into a contact.
func (s *service) contactFromInput(in ContactInput, now time.Time, cur string) (Contact, error) {
	c := s.blankContact(now, cur)
	var fes []apperr.FieldError
	if in.Kind != "" {
		if !in.Kind.Valid() {
			fes = append(fes, apperr.Field("kind", "invalid", "person or company"))
		}
		c.Kind = in.Kind
	}
	name, ok := cleanText(in.Name, 200)
	if !ok {
		fes = append(fes, apperr.Field("name", "too_long", "at most 200 characters"))
	}
	c.Name = name
	if strings.TrimSpace(in.Phone) != "" {
		e164, err := contracts.NormalizePhone(in.Phone)
		if err != nil {
			fes = append(fes, apperr.Field("phone", "invalid_phone", "enter a Bangladesh mobile number like 01712345678"))
		} else {
			s.setPhone(&c, e164)
		}
	}
	if c.Name == "" && c.Phone == "" {
		fes = append(fes, apperr.Field("name", "required", "a contact needs a name or a phone number"))
	}
	if c.Kind == KindCompany && c.Name == "" {
		fes = append(fes, apperr.Field("name", "required", "a company needs a name"))
	}
	if strings.TrimSpace(in.Email) != "" {
		e, ok := normalizeEmail(in.Email)
		if !ok {
			fes = append(fes, apperr.Field("email", "invalid_email", "enter a valid email address"))
		}
		c.Email = e
	}
	if len(fes) > 0 {
		return c, apperr.Invalid("invalid contact", fes...)
	}
	addrs, err := normalizeAddresses("addresses", in.Addresses)
	if err != nil {
		return c, err
	}
	c.Addresses, c.District = addrs, districtOf(addrs)
	tags, err := normalizeTags("tags", in.Tags)
	if err != nil {
		return c, err
	}
	c.Tags = tags
	if in.Lifecycle != "" {
		if !in.Lifecycle.Valid() {
			return c, apperr.Invalid("invalid contact", apperr.Field("lifecycle", "invalid", "lead, customer, vendor or blocked"))
		}
		c.Lifecycle = in.Lifecycle
	}
	if in.SourceChannel != "" {
		if !contracts.Channel(in.SourceChannel).Valid() {
			return c, apperr.Invalid("invalid contact", apperr.Field("source_channel", "invalid", "unknown channel"))
		}
		c.SourceChannel = in.SourceChannel
	} else {
		c.SourceChannel = string(contracts.ChannelManual)
	}
	if in.Locale != "" {
		l, ok := normalizeLocale(in.Locale)
		if !ok {
			return c, apperr.Invalid("invalid contact", apperr.Field("locale", "invalid", "bn, en or banglish"))
		}
		c.Locale = l
	}
	if in.MarketingOptIn {
		c.MarketingOptIn, c.OptedInAt = true, &now
	}
	c.OwnerUserID = in.OwnerUserID
	notes, _ := cleanTextKeepLines(in.Notes, 10000)
	c.Notes = notes
	if len(in.AvatarURL) > 2000 {
		return c, apperr.Invalid("invalid contact", apperr.Field("avatar_url", "too_long", "at most 2000 characters"))
	}
	c.AvatarURL = strings.TrimSpace(in.AvatarURL)
	return c, nil
}

// cleanTextKeepLines trims and limits multi-line text (notes, bodies).
func cleanTextKeepLines(s string, max int) (string, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	r := []rune(s)
	if len(r) > max {
		return string(r[:max]), false
	}
	return s, true
}

// contactSource maps a channel to the crm.contact.created "source" enum.
func contactSource(ch string) string {
	switch contracts.Channel(ch) {
	case contracts.ChannelMessenger, contracts.ChannelInstagram, contracts.ChannelWhatsApp, contracts.ChannelLiveStream:
		return "channel"
	case contracts.ChannelWeb:
		return "checkout"
	}
	return "manual"
}

// contactCreatedSummary is the timeline title of a new contact in merchant words ("Contact created from a
// Messenger chat"), never the internal source enum; the enum stays in the row's data.
func contactCreatedSummary(source, ch string) string {
	names := map[string]string{"messenger": "Messenger", "instagram": "Instagram", "whatsapp": "WhatsApp", "live_stream": "live stream",
		"web": "web", "pos": "shop counter"}
	switch source {
	case "channel":
		if n := names[ch]; n != "" {
			if ch == "live_stream" {
				return "Contact created from a live stream comment"
			}
			return "Contact created from a " + n + " chat"
		}
		return "Contact created from a chat"
	case "checkout":
		return "Contact created at checkout"
	case "import":
		return "Contact imported"
	}
	return "Contact added by your team"
}

type contactCreatedData struct {
	ContactID     uuid.UUID `json:"contact_id"`
	Source        string    `json:"source"`
	Channel       string    `json:"channel,omitempty"`
	PhoneHMAC     string    `json:"phone_hmac,omitempty"`
	PepperVersion int       `json:"pepper_version,omitempty"`
}

type contactUpdatedData struct {
	ContactID     uuid.UUID `json:"contact_id"`
	ChangedFields []string  `json:"changed_fields"`
}

// insertNew inserts c and, when inserted, publishes crm.contact.created and
// writes the timeline entry. inserted=false means c's phone is taken.
func (s *service) insertNew(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, c Contact, source string) (bool, error) {
	ok, err := s.st.insertContact(ctx, tx, tenantID, c)
	if err != nil || !ok {
		return ok, err
	}
	data := contactCreatedData{ContactID: c.ID, Source: source}
	if source == "channel" || source == "checkout" {
		data.Channel = c.SourceChannel
	}
	if c.phoneHMAC != "" {
		data.PhoneHMAC, data.PepperVersion = c.phoneHMAC, c.pepperVersion
	}
	evt, err := s.publish(ctx, tx, tenantID, EventContactCreated, c.ID.String(), data)
	if err != nil {
		return false, err
	}
	if err := s.timeline(ctx, tx, tenantID, c.ID, "contact.created", contactCreatedSummary(source, c.SourceChannel),
		map[string]any{"source": source, "channel": c.SourceChannel}, c.CreatedAt, evt.ID.String()+":contact.created"); err != nil {
		return false, err
	}
	s.created.WithLabelValues(source).Inc()
	return true, nil
}

// saveChanges writes c when it differs from before and publishes
// crm.contact.updated with the changed field names. extra adds pseudo-fields
// (e.g. "archived_at").
func (s *service) saveChanges(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, before, c *Contact, userEdit bool, extra ...string) ([]string, error) {
	changed := append(diffContact(*before, *c), extra...)
	if len(changed) == 0 {
		return nil, nil
	}
	v, err := s.st.updateContact(ctx, tx, *c, s.now(), userEdit)
	if err != nil {
		return nil, err
	}
	c.Version, c.UpdatedAt = v, s.now()
	if _, err := s.publish(ctx, tx, tenantID, EventContactUpdated, c.ID.String(), contactUpdatedData{ContactID: c.ID, ChangedFields: changed}); err != nil {
		return nil, err
	}
	return changed, nil
}

// CreateContact creates a contact; a phone already in use is 409 phone_taken
// (meta contact_id names the existing contact).
func (s *service) CreateContact(ctx context.Context, tenantID uuid.UUID, in ContactInput) (Contact, error) {
	cfg := s.settings(ctx, tenantID)
	c, err := s.contactFromInput(in, s.now(), cfg.DefaultCurrency)
	if err != nil {
		return Contact{}, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		ok, err := s.insertNew(ctx, tx, tenantID, c, contactSource(c.SourceChannel))
		if err != nil {
			return err
		}
		if !ok {
			ex, err := s.st.contactByPhone(ctx, tx, c.Phone, false)
			if err != nil {
				return err
			}
			return errPhoneTaken.WithMeta("contact_id", ex.ID)
		}
		return nil
	})
	if err != nil {
		return Contact{}, err
	}
	c.Identities = []Identity{}
	return c, nil
}

// GetContact returns a contact with its identities. Merged tombstones are
// returned as-is (merged_into_id points to the winner).
func (s *service) GetContact(ctx context.Context, tenantID, id uuid.UUID) (Contact, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Contact, error) {
		return s.loadContact(ctx, tx, id, false)
	})
}

func (s *service) loadContact(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Contact, error) {
	c, err := s.st.contactByID(ctx, tx, id, forUpdate)
	if err != nil {
		return c, err
	}
	c.Identities, err = s.st.identitiesOf(ctx, tx, c.ID)
	return c, err
}

// applyPatch applies p to c (pure apart from the phone HMAC).
func (s *service) applyPatch(c Contact, p ContactPatch, now time.Time) (Contact, error) {
	var fes []apperr.FieldError
	if p.Kind != nil {
		if !p.Kind.Valid() {
			fes = append(fes, apperr.Field("kind", "invalid", "person or company"))
		} else {
			c.Kind = *p.Kind
		}
	}
	if p.Name != nil {
		n, ok := cleanText(*p.Name, 200)
		if !ok {
			fes = append(fes, apperr.Field("name", "too_long", "at most 200 characters"))
		}
		c.Name = n
	}
	if p.Phone.Set {
		raw := ""
		if p.Phone.Value != nil {
			raw = strings.TrimSpace(*p.Phone.Value)
		}
		if raw == "" {
			s.setPhone(&c, "")
		} else if e164, err := contracts.NormalizePhone(raw); err != nil {
			fes = append(fes, apperr.Field("phone", "invalid_phone", "enter a Bangladesh mobile number like 01712345678"))
		} else if e164 != c.Phone {
			s.setPhone(&c, e164)
		}
	}
	if p.Email.Set {
		if p.Email.Value == nil || strings.TrimSpace(*p.Email.Value) == "" {
			c.Email = ""
		} else if e, ok := normalizeEmail(*p.Email.Value); !ok {
			fes = append(fes, apperr.Field("email", "invalid_email", "enter a valid email address"))
		} else {
			c.Email = e
		}
	}
	if p.Lifecycle != nil {
		if !p.Lifecycle.Valid() {
			fes = append(fes, apperr.Field("lifecycle", "invalid", "lead, customer, vendor or blocked"))
		} else {
			c.Lifecycle = *p.Lifecycle
		}
	}
	if p.SourceChannel.Set {
		if p.SourceChannel.Value == nil || *p.SourceChannel.Value == "" {
			c.SourceChannel = ""
		} else if !contracts.Channel(*p.SourceChannel.Value).Valid() {
			fes = append(fes, apperr.Field("source_channel", "invalid", "unknown channel"))
		} else {
			c.SourceChannel = *p.SourceChannel.Value
		}
	}
	if p.Locale.Set {
		if p.Locale.Value == nil || *p.Locale.Value == "" {
			c.Locale = ""
		} else if l, ok := normalizeLocale(*p.Locale.Value); !ok {
			fes = append(fes, apperr.Field("locale", "invalid", "bn, en or banglish"))
		} else {
			c.Locale = l
		}
	}
	if p.AvatarURL.Set {
		v := ""
		if p.AvatarURL.Value != nil {
			v = strings.TrimSpace(*p.AvatarURL.Value)
		}
		if len(v) > 2000 {
			fes = append(fes, apperr.Field("avatar_url", "too_long", "at most 2000 characters"))
		}
		c.AvatarURL = v
	}
	if len(fes) > 0 {
		return c, apperr.Invalid("invalid contact", fes...)
	}
	if c.Name == "" && c.Phone == "" {
		return c, apperr.Invalid("invalid contact", apperr.Field("name", "required", "a contact needs a name or a phone number"))
	}
	if p.Addresses != nil {
		a, err := normalizeAddresses("addresses", *p.Addresses)
		if err != nil {
			return c, err
		}
		c.Addresses, c.District = a, districtOf(a)
	}
	if p.Tags != nil {
		t, err := normalizeTags("tags", *p.Tags)
		if err != nil {
			return c, err
		}
		c.Tags = t
	}
	if p.MarketingOptIn != nil && *p.MarketingOptIn != c.MarketingOptIn {
		c.MarketingOptIn = *p.MarketingOptIn
		if c.MarketingOptIn {
			c.OptedInAt = &now
		} else {
			c.OptedInAt = nil
		}
	}
	if p.OwnerUserID.Set {
		c.OwnerUserID = p.OwnerUserID.Value
	}
	if p.Notes != nil {
		n, ok := cleanTextKeepLines(*p.Notes, 10000)
		if !ok {
			return c, apperr.Invalid("invalid contact", apperr.Field("notes", "too_long", "at most 10000 characters"))
		}
		c.Notes = n
	}
	return c, nil
}

// UpdateContact applies a PATCH. A version mismatch is 409 version_conflict;
// a phone held by another contact is 409 phone_taken.
func (s *service) UpdateContact(ctx context.Context, tenantID, id uuid.UUID, p ContactPatch) (Contact, error) {
	var out Contact
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.loadContact(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if c.MergedIntoID != nil || c.AnonymizedAt != nil {
			return errContactInactive
		}
		if p.Version != nil && *p.Version != c.Version {
			return errVersionConflict.WithMeta("current_version", c.Version)
		}
		next, err := s.applyPatch(c, p, s.now())
		if err != nil {
			return err
		}
		if next.Phone != "" && next.Phone != c.Phone {
			if ex, err := s.st.contactByPhone(ctx, tx, next.Phone, false); err == nil && ex.ID != c.ID {
				return errPhoneTaken.WithMeta("contact_id", ex.ID)
			} else if err != nil && !apperr.IsNotFound(err) {
				return err
			}
		}
		if _, err := s.saveChanges(ctx, tx, tenantID, &c, &next, true); err != nil {
			return err
		}
		out = next
		return nil
	})
	return out, err
}

// UpdateTags atomically adds and removes tags (no lost updates between agents).
func (s *service) UpdateTags(ctx context.Context, tenantID, id uuid.UUID, add, remove []string, userEdit bool) (Contact, error) {
	addN, err := normalizeTags("add", add)
	if err != nil {
		return Contact{}, err
	}
	rmN, err := normalizeTags("remove", remove)
	if err != nil {
		return Contact{}, err
	}
	var out Contact
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cid, err := s.st.resolveContactID(ctx, tx, id)
		if err != nil {
			return err
		}
		c, err := s.loadContact(ctx, tx, cid, true)
		if err != nil {
			return err
		}
		if c.AnonymizedAt != nil {
			return errContactInactive
		}
		next := c
		next.Tags = withoutTags(unionTags(c.Tags, addN), rmN)
		if len(next.Tags) > maxTags {
			return apperr.Invalid("too many tags", apperr.Field("add", "too_many", fmt.Sprintf("at most %d tags", maxTags)))
		}
		if _, err := s.saveChanges(ctx, tx, tenantID, &c, &next, userEdit); err != nil {
			return err
		}
		out = next
		return nil
	})
	return out, err
}

type contactArchivedData struct {
	ContactID uuid.UUID `json:"contact_id"`
	Reason    string    `json:"reason"` // archived | erasure
}

// ArchiveContact soft-deletes a contact (crm.contact.archived, reason archived).
func (s *service) ArchiveContact(ctx context.Context, tenantID, id uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.contactByID(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if c.ArchivedAt != nil {
			return nil // idempotent
		}
		now := s.now()
		before := c
		c.ArchivedAt = &now
		if _, err := s.st.updateContact(ctx, tx, c, now, true); err != nil {
			return err
		}
		if _, err := s.publish(ctx, tx, tenantID, EventContactArchived, c.ID.String(), contactArchivedData{ContactID: c.ID, Reason: "archived"}); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "crm.contact.archived", Resource: "crm.contact", ResourceID: c.ID.String(),
			Before: map[string]any{"archived_at": before.ArchivedAt}, After: map[string]any{"archived_at": now}})
	})
}

// RestoreContact un-archives a contact (not tombstones or erased contacts).
func (s *service) RestoreContact(ctx context.Context, tenantID, id uuid.UUID) (Contact, error) {
	var out Contact
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.loadContact(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if c.MergedIntoID != nil || c.AnonymizedAt != nil {
			return errContactInactive
		}
		if c.ArchivedAt == nil {
			out = c
			return nil
		}
		before := c
		c.ArchivedAt = nil
		if _, err := s.saveChanges(ctx, tx, tenantID, &before, &c, true, "archived_at"); err != nil {
			return err
		}
		out = c
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "crm.contact.restored", Resource: "crm.contact", ResourceID: c.ID.String(),
			Before: map[string]any{"archived_at": before.ArchivedAt}, After: map[string]any{"archived_at": nil}})
	})
	return out, err
}

// ---------------------------------------------------------------------------
// port use cases: upsert by phone / by channel identity
// ---------------------------------------------------------------------------

// fillEmpty copies values into empty fields of c (never overwrites).
func (s *service) fillEmpty(c *Contact, name, email, locale, avatar string, addr *contracts.Address, source string, tags []string) {
	if c.Name == "" && name != "" {
		c.Name = name
	}
	if c.Email == "" && email != "" {
		c.Email = email
	}
	if c.Locale == "" && locale != "" {
		c.Locale = locale
	}
	if c.AvatarURL == "" && avatar != "" {
		c.AvatarURL = avatar
	}
	if addr != nil && len(c.Addresses) == 0 {
		if list, ok := addAddress(c.Addresses, *addr, true); ok {
			c.Addresses, c.District = list, districtOf(list)
		}
	}
	if c.SourceChannel == "" && source != "" {
		c.SourceChannel = source
	}
	if len(tags) > 0 {
		c.Tags = unionTags(c.Tags, tags)
		if len(c.Tags) > maxTags {
			c.Tags = c.Tags[:maxTags]
		}
	}
}

// upsertByPhone implements contracts.Contacts.UpsertByPhone.
func (s *service) upsertByPhone(ctx context.Context, tenantID uuid.UUID, in contracts.UpsertContactInput) (Contact, error) {
	e164, err := contracts.NormalizePhone(in.Phone)
	if err != nil {
		return Contact{}, contracts.ErrInvalidPhone
	}
	tags, err := normalizeTags("tags", in.Tags)
	if err != nil {
		return Contact{}, err
	}
	name, _ := cleanText(in.Name, 200)
	email, _ := normalizeEmail(in.Email)
	source := ""
	if in.Source != "" && in.Source.Valid() {
		source = string(in.Source)
	}
	cfg := s.settings(ctx, tenantID)
	var out Contact
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		now := s.now()
		c, err := s.st.contactByPhone(ctx, tx, e164, true)
		if apperr.IsNotFound(err) {
			nc := s.blankContact(now, cfg.DefaultCurrency)
			s.setPhone(&nc, e164)
			s.fillEmpty(&nc, name, email, "", "", in.Address, source, tags)
			if nc.SourceChannel == "" {
				nc.SourceChannel = string(contracts.ChannelManual)
			}
			ok, ierr := s.insertNew(ctx, tx, tenantID, nc, contactSource(nc.SourceChannel))
			if ierr != nil {
				return ierr
			}
			if ok {
				out = nc
				return nil
			}
			// lost a race: someone created it. err is the outer variable (a `:=` here shadowed it, and every
			// loser of a concurrent upsert of a new phone failed with the first lookup's "not found": BUG found by
			// the E2E scenario TestConnect, 2026-12-04 — a channel order imported by its webhook and the poll at
			// once lost its crm contact)
			c, err = s.st.contactByPhone(ctx, tx, e164, true)
		}
		if err != nil {
			return err
		}
		before := c
		s.fillEmpty(&c, name, email, "", "", in.Address, source, tags)
		var extra []string
		if c.ArchivedAt != nil && c.MergedIntoID == nil && c.AnonymizedAt == nil {
			c.ArchivedAt = nil // a returning customer revives an archived contact
			extra = append(extra, "archived_at")
		}
		if _, err := s.saveChanges(ctx, tx, tenantID, &before, &c, false, extra...); err != nil {
			return err
		}
		out = c
		return nil
	})
	if err != nil {
		return Contact{}, err
	}
	return s.withIdentities(ctx, tenantID, out)
}

func (s *service) withIdentities(ctx context.Context, tenantID uuid.UUID, c Contact) (Contact, error) {
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		c.Identities, err = s.st.identitiesOf(ctx, tx, c.ID)
		return err
	})
	return c, err
}

// sanitizeProfile cleans what a channel told us (invalid parts are dropped —
// a malformed profile must never fail message intake).
func sanitizeProfile(p contracts.Profile) (contracts.Profile, string) {
	out := contracts.Profile{}
	out.Name, _ = cleanText(p.Name, 200)
	if len([]rune(out.Name)) > 200 {
		out.Name = string([]rune(out.Name)[:200])
	}
	if u := strings.TrimSpace(p.AvatarURL); len(u) <= 2000 && (strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")) {
		out.AvatarURL = u
	}
	if l, ok := normalizeLocale(p.Locale); ok {
		out.Locale = l
	}
	if e, ok := normalizeEmail(p.Email); ok {
		out.Email = e
	}
	out.AccountID, _ = cleanText(p.AccountID, 200)
	phone := ""
	if strings.TrimSpace(p.Phone) != "" {
		if e164, err := contracts.NormalizePhone(p.Phone); err == nil {
			phone = e164
			out.Phone = e164
		}
	}
	return out, phone
}

// mergeProfile overlays non-empty fields of b onto a.
func mergeProfile(a, b contracts.Profile) contracts.Profile {
	set := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	set(&a.Name, b.Name)
	set(&a.AvatarURL, b.AvatarURL)
	set(&a.Locale, b.Locale)
	set(&a.Phone, b.Phone)
	set(&a.Email, b.Email)
	set(&a.AccountID, b.AccountID)
	return a
}

type identityLinkedData struct {
	ContactID  uuid.UUID `json:"contact_id"`
	Channel    string    `json:"channel"`
	ExternalID string    `json:"external_id"`
}

// upsertByIdentity implements contracts.Contacts.UpsertByChannelIdentity.
//
//   - known identity → its (surviving) contact; the profile is merged in and
//     empty contact fields are filled; a profile phone is set when free, and
//     with dedupe_by_phone a phone that belongs to another contact merges this
//     (phone-less) contact into that one.
//   - unknown identity → linked to the contact owning the profile phone
//     (dedupe_by_phone), else a new contact is created from the profile.
func (s *service) upsertByIdentity(ctx context.Context, tenantID uuid.UUID, ch contracts.Channel, ext string, prof contracts.Profile) (Contact, error) {
	ext = strings.TrimSpace(ext)
	if !ch.Valid() {
		return Contact{}, apperr.Invalid("invalid channel", apperr.Field("channel", "invalid", fmt.Sprintf("unknown channel %q", ch)))
	}
	if ext == "" || len(ext) > 200 {
		return Contact{}, apperr.Invalid("invalid external id", apperr.Field("external_id", "invalid", "1–200 characters"))
	}
	prof, phone := sanitizeProfile(prof)
	accountID := prof.AccountID
	cfg := s.settings(ctx, tenantID)
	var outID uuid.UUID
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockKey(ctx, tx, "crm:identity:"+tenantID.String()+":"+string(ch)+":"+ext); err != nil {
			return err
		}
		now := s.now()
		x, err := s.st.identityByExternal(ctx, tx, ch, ext, true)
		switch {
		case err == nil:
			id, err := s.refreshIdentity(ctx, tx, tenantID, cfg, x, prof, phone, accountID, now)
			outID = id
			return err
		case apperr.IsNotFound(err):
			id, err := s.linkNewIdentity(ctx, tx, tenantID, cfg, ch, ext, prof, phone, accountID, now)
			outID = id
			return err
		default:
			return err
		}
	})
	if err != nil {
		return Contact{}, err
	}
	return s.GetContact(ctx, tenantID, outID)
}

func (s *service) refreshIdentity(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, x Identity, prof contracts.Profile,
	phone, accountID string, now time.Time) (uuid.UUID, error) {
	cid, err := s.st.resolveContactID(ctx, tx, x.ContactID)
	if err != nil {
		return uuid.Nil, err
	}
	c, err := s.st.contactByID(ctx, tx, cid, true)
	if err != nil {
		return uuid.Nil, err
	}
	x.ContactID = cid
	x.Profile = mergeProfile(x.Profile, prof)
	if accountID != "" {
		x.AccountID = accountID
	}
	x.LastSeenAt = &now
	if err := s.st.updateIdentity(ctx, tx, x, now); err != nil {
		return uuid.Nil, err
	}
	if phone != "" && c.Phone == "" {
		other, err := s.st.contactByPhone(ctx, tx, phone, true)
		switch {
		case err == nil && other.ID != c.ID:
			if cfg.DedupeByPhone && c.AnonymizedAt == nil {
				// The person behind this chat is a known customer: fold the
				// chat-only contact into the phone contact.
				if _, err := s.mergeTx(ctx, tx, tenantID, other.ID, []uuid.UUID{c.ID}, "identity_phone_match", cfg); err != nil {
					return uuid.Nil, err
				}
				c, err = s.st.contactByID(ctx, tx, other.ID, true)
				if err != nil {
					return uuid.Nil, err
				}
			}
		case apperr.IsNotFound(err):
			before := c
			s.setPhone(&c, phone)
			if _, err := s.saveChanges(ctx, tx, tenantID, &before, &c, false); err != nil {
				return uuid.Nil, err
			}
		case err != nil:
			return uuid.Nil, err
		}
	}
	before := c
	s.fillEmpty(&c, prof.Name, prof.Email, prof.Locale, prof.AvatarURL, nil, string(x.Channel), nil)
	var extra []string
	if c.ArchivedAt != nil && c.MergedIntoID == nil && c.AnonymizedAt == nil {
		c.ArchivedAt = nil
		extra = append(extra, "archived_at")
	}
	if _, err := s.saveChanges(ctx, tx, tenantID, &before, &c, false, extra...); err != nil {
		return uuid.Nil, err
	}
	return c.ID, nil
}

func (s *service) linkNewIdentity(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, ch contracts.Channel, ext string,
	prof contracts.Profile, phone, accountID string, now time.Time) (uuid.UUID, error) {
	var contactID uuid.UUID
	if phone != "" && cfg.DedupeByPhone {
		ex, err := s.st.contactByPhone(ctx, tx, phone, true)
		if err == nil {
			before := ex
			s.fillEmpty(&ex, prof.Name, prof.Email, prof.Locale, prof.AvatarURL, nil, string(ch), nil)
			var extra []string
			if ex.ArchivedAt != nil {
				ex.ArchivedAt = nil
				extra = append(extra, "archived_at")
			}
			if _, err := s.saveChanges(ctx, tx, tenantID, &before, &ex, false, extra...); err != nil {
				return uuid.Nil, err
			}
			contactID = ex.ID
		} else if !apperr.IsNotFound(err) {
			return uuid.Nil, err
		}
	}
	if contactID == uuid.Nil {
		nc := s.blankContact(now, cfg.DefaultCurrency)
		nc.SourceChannel = string(ch)
		s.fillEmpty(&nc, prof.Name, prof.Email, prof.Locale, prof.AvatarURL, nil, "", nil)
		if phone != "" {
			s.setPhone(&nc, phone)
		}
		if nc.Name == "" && nc.Phone == "" {
			nc.Name = channelDisplayName(ch)
		}
		ok, err := s.insertNew(ctx, tx, tenantID, nc, "channel")
		if err != nil {
			return uuid.Nil, err
		}
		if !ok { // phone taken (dedupe off, or a concurrent writer): keep the identity's own contact without the phone
			s.setPhone(&nc, "")
			if nc.Name == "" {
				nc.Name = channelDisplayName(ch)
			}
			if ok, err = s.insertNew(ctx, tx, tenantID, nc, "channel"); err != nil {
				return uuid.Nil, err
			} else if !ok {
				return uuid.Nil, apperr.Conflict("retry", "concurrent contact creation, retry")
			}
		}
		contactID = nc.ID
	}
	x := Identity{ID: ids.New(), ContactID: contactID, Channel: ch, ExternalID: ext, AccountID: accountID, Profile: prof,
		LastSeenAt: &now, CreatedAt: now, UpdatedAt: now}
	ok, err := s.st.insertIdentity(ctx, tx, tenantID, x)
	if err != nil {
		return uuid.Nil, err
	}
	if !ok {
		return uuid.Nil, apperr.Conflict("retry", "concurrent identity creation, retry")
	}
	evt, err := s.publish(ctx, tx, tenantID, EventIdentityLinked, contactID.String(), identityLinkedData{ContactID: contactID, Channel: string(ch), ExternalID: ext})
	if err != nil {
		return uuid.Nil, err
	}
	return contactID, s.timeline(ctx, tx, tenantID, contactID, "identity.linked", "Linked "+string(ch)+" identity",
		map[string]any{"channel": ch}, now, evt.ID.String()+":identity.linked")
}

func channelDisplayName(ch contracts.Channel) string {
	switch ch {
	case contracts.ChannelMessenger:
		return "Messenger user"
	case contracts.ChannelInstagram:
		return "Instagram user"
	case contracts.ChannelWhatsApp:
		return "WhatsApp user"
	case contracts.ChannelLiveStream:
		return "Live viewer"
	}
	return "Unknown contact"
}

// LinkIdentity attaches a channel identity to a contact manually
// (POST /contacts/{id}/identities). An identity already linked elsewhere is
// moved only with move=true (409 identity_linked otherwise).
func (s *service) LinkIdentity(ctx context.Context, tenantID, contactID uuid.UUID, ch contracts.Channel, ext, accountID string, move bool) (Identity, error) {
	ext = strings.TrimSpace(ext)
	if !ch.Valid() {
		return Identity{}, apperr.Invalid("invalid channel", apperr.Field("channel", "invalid", fmt.Sprintf("unknown channel %q", ch)))
	}
	if ext == "" || len(ext) > 200 {
		return Identity{}, apperr.Invalid("invalid external id", apperr.Field("external_id", "invalid", "1–200 characters"))
	}
	var out Identity
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.lockKey(ctx, tx, "crm:identity:"+tenantID.String()+":"+string(ch)+":"+ext); err != nil {
			return err
		}
		c, err := s.st.contactByID(ctx, tx, contactID, true)
		if err != nil {
			return err
		}
		if !c.Active() {
			return errContactInactive
		}
		now := s.now()
		x, err := s.st.identityByExternal(ctx, tx, ch, ext, true)
		if err == nil {
			if x.ContactID == contactID {
				out = x
				return nil
			}
			if !move {
				return apperr.Conflict("identity_linked", "this identity belongs to another contact; pass move=true to move it").WithMeta("contact_id", x.ContactID)
			}
			x.ContactID = contactID
			if err := s.st.updateIdentity(ctx, tx, x, now); err != nil {
				return err
			}
		} else if apperr.IsNotFound(err) {
			x = Identity{ID: ids.New(), ContactID: contactID, Channel: ch, ExternalID: ext, AccountID: accountID, CreatedAt: now, UpdatedAt: now}
			if _, err := s.st.insertIdentity(ctx, tx, tenantID, x); err != nil {
				return err
			}
		} else {
			return err
		}
		out = x
		evt, err := s.publish(ctx, tx, tenantID, EventIdentityLinked, contactID.String(), identityLinkedData{ContactID: contactID, Channel: string(ch), ExternalID: ext})
		if err != nil {
			return err
		}
		return s.timeline(ctx, tx, tenantID, contactID, "identity.linked", "Linked "+string(ch)+" identity",
			map[string]any{"channel": ch}, now, evt.ID.String()+":identity.linked")
	})
	return out, err
}

// UnlinkIdentity removes a channel identity from a contact (audited).
func (s *service) UnlinkIdentity(ctx context.Context, tenantID, contactID, identityID uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		x, err := s.st.identityByID(ctx, tx, identityID)
		if err != nil {
			return err
		}
		if x.ContactID != contactID {
			return apperr.NotFound("channel identity", identityID)
		}
		if err := s.st.deleteIdentity(ctx, tx, identityID); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "crm.channel_identity.unlinked", Resource: "crm.contact", ResourceID: contactID.String(),
			Before: map[string]any{"identity_id": x.ID, "channel": x.Channel}})
	})
}

// FindIdentity resolves (channel, external id) → identity (GET /identities).
func (s *service) FindIdentity(ctx context.Context, tenantID uuid.UUID, ch contracts.Channel, ext string) (Identity, error) {
	var out Identity
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.identityByExternal(ctx, tx, ch, strings.TrimSpace(ext), false)
		if err != nil {
			return err
		}
		out.ContactID, err = s.st.resolveContactID(ctx, tx, out.ContactID)
		return err
	})
	return out, err
}

// ---------------------------------------------------------------------------
// merge and erasure
// ---------------------------------------------------------------------------

// MergeResult reports a merge.
type MergeResult struct {
	WinnerID  uuid.UUID        `json:"winner_id"`
	MergedIDs []uuid.UUID      `json:"merged_ids"`
	Repointed map[string]int64 `json:"repointed"`
	Contact   Contact          `json:"contact"`
}

type contactMergedData struct {
	WinnerID  uuid.UUID   `json:"winner_id"`
	MergedIDs []uuid.UUID `json:"merged_ids"`
}

// Merge folds duplicates into primary (API + ops action).
func (s *service) Merge(ctx context.Context, tenantID, primary uuid.UUID, dups []uuid.UUID, reason string) (MergeResult, error) {
	cfg := s.settings(ctx, tenantID)
	var res MergeResult
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		res, err = s.mergeTx(ctx, tx, tenantID, primary, dups, reason, cfg)
		if err != nil {
			return err
		}
		res.Contact, err = s.loadContact(ctx, tx, primary, false)
		return err
	})
	return res, err
}

// mergeTx merges dups into primary inside tx: children are re-pointed,
// fields are combined (primary wins; empty fields filled; tags and addresses
// unioned; strongest lifecycle; opt-in if any record opted in), duplicates
// become tombstones (merged_into_id), stats are recomputed from order facts.
// Merging an already-merged duplicate into the same winner is a no-op.
func (s *service) mergeTx(ctx context.Context, tx pgx.Tx, tenantID, primaryID uuid.UUID, dupIDs []uuid.UUID, reason string, cfg Settings) (MergeResult, error) {
	res := MergeResult{WinnerID: primaryID, MergedIDs: []uuid.UUID{}, Repointed: map[string]int64{}}
	var uniq []uuid.UUID
	for _, d := range dupIDs {
		if d != primaryID && d != uuid.Nil && !slices.Contains(uniq, d) {
			uniq = append(uniq, d)
		}
	}
	if len(uniq) == 0 {
		return res, apperr.Invalid("nothing to merge", apperr.Field("duplicate_ids", "required", "give at least one duplicate other than the primary"))
	}
	if len(uniq) > cfg.MaxMergeBatch {
		return res, apperr.Invalid("too many duplicates", apperr.Field("duplicate_ids", "too_many", fmt.Sprintf("at most %d per merge (max_merge_batch)", cfg.MaxMergeBatch)))
	}
	// lock in id order (deadlock-free with concurrent merges)
	all := append([]uuid.UUID{primaryID}, uniq...)
	slices.SortFunc(all, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	byID := map[uuid.UUID]Contact{}
	for _, id := range all {
		c, err := s.st.contactByID(ctx, tx, id, true)
		if err != nil {
			return res, err
		}
		byID[id] = c
	}
	winner := byID[primaryID]
	if winner.MergedIntoID != nil || winner.AnonymizedAt != nil {
		return res, errContactInactive.WithMessage("the primary contact is merged or erased")
	}
	before := winner
	now := s.now()
	var merge []Contact
	for _, id := range uniq {
		d := byID[id]
		if d.MergedIntoID != nil && *d.MergedIntoID == primaryID {
			continue // already merged (idempotent replay)
		}
		if d.MergedIntoID != nil || d.AnonymizedAt != nil {
			return res, errContactInactive.WithMessage("contact %s is merged or erased", id)
		}
		merge = append(merge, d)
	}
	if len(merge) == 0 {
		return res, nil
	}
	var mergedIDs []uuid.UUID
	var names []string
	var newestRisk *Risk = winner.Risk
	for _, d := range merge {
		mergedIDs = append(mergedIDs, d.ID)
		if d.Name != "" {
			names = append(names, d.Name)
		}
		if winner.Name == "" {
			winner.Name = d.Name
		}
		if winner.Phone == "" && d.Phone != "" {
			winner.Phone, winner.phoneHMAC, winner.pepperVersion = d.Phone, d.phoneHMAC, d.pepperVersion
		}
		if winner.Email == "" {
			winner.Email = d.Email
		}
		winner.Addresses = mergeAddresses(winner.Addresses, d.Addresses)
		winner.Tags = unionTags(winner.Tags, d.Tags)
		if len(winner.Tags) > maxTags {
			winner.Tags = winner.Tags[:maxTags]
		}
		winner.Lifecycle = strongerLifecycle(winner.Lifecycle, d.Lifecycle)
		if d.MarketingOptIn {
			if !winner.MarketingOptIn || (d.OptedInAt != nil && winner.OptedInAt != nil && d.OptedInAt.Before(*winner.OptedInAt)) {
				winner.OptedInAt = d.OptedInAt
			}
			winner.MarketingOptIn = true
		}
		if winner.OwnerUserID == nil {
			winner.OwnerUserID = d.OwnerUserID
		}
		if winner.Locale == "" {
			winner.Locale = d.Locale
		}
		if winner.AvatarURL == "" {
			winner.AvatarURL = d.AvatarURL
		}
		if winner.SourceChannel == "" {
			winner.SourceChannel = d.SourceChannel
		}
		if d.Notes != "" {
			sep := ""
			if winner.Notes != "" {
				sep = "\n\n"
			}
			label := d.Name
			if label == "" {
				label = d.ID.String()
			}
			n, _ := cleanTextKeepLines(winner.Notes+sep+"— merged from "+label+" —\n"+d.Notes, 10000)
			winner.Notes = n
		}
		if d.FirstSeenAt.Before(winner.FirstSeenAt) {
			winner.FirstSeenAt = d.FirstSeenAt
		}
		if d.Risk != nil && (newestRisk == nil || d.Risk.AssessedAt.After(newestRisk.AssessedAt)) {
			newestRisk = d.Risk
		}
	}
	winner.District = districtOf(winner.Addresses)
	if winner.MarketingOptIn && winner.OptedInAt == nil {
		winner.OptedInAt = &now
	}
	rep, err := s.st.repoint(ctx, tx, mergedIDs, primaryID, now)
	if err != nil {
		return res, err
	}
	for _, id := range mergedIDs {
		if err := s.st.tombstone(ctx, tx, id, primaryID, now); err != nil { // frees the duplicates' phones
			return res, err
		}
	}
	if winner.ArchivedAt != nil {
		winner.ArchivedAt = nil
	}
	if _, err := s.st.updateContact(ctx, tx, winner, now, true); err != nil {
		return res, err
	}
	if err := s.st.setFirstSeen(ctx, tx, winner.ID, winner.FirstSeenAt); err != nil {
		return res, err
	}
	if newestRisk != nil && (winner.Risk == nil || newestRisk.AssessedAt.After(winner.Risk.AssessedAt)) {
		if err := s.st.setRisk(ctx, tx, winner.ID, newestRisk.Score, newestRisk.Decision, newestRisk.AssessedAt, winner.Tags, now); err != nil {
			return res, err
		}
	}
	if _, _, err := s.st.recomputeStats(ctx, tx, []uuid.UUID{primaryID}, now); err != nil {
		return res, err
	}
	evt, err := s.publish(ctx, tx, tenantID, EventContactMerged, primaryID.String(), contactMergedData{WinnerID: primaryID, MergedIDs: mergedIDs})
	if err != nil {
		return res, err
	}
	if changed := diffContact(before, winner); len(changed) > 0 {
		if _, err := s.publish(ctx, tx, tenantID, EventContactUpdated, primaryID.String(), contactUpdatedData{ContactID: primaryID, ChangedFields: changed}); err != nil {
			return res, err
		}
	}
	summary := fmt.Sprintf("Merged %d duplicate contact(s)", len(mergedIDs))
	if len(names) > 0 {
		summary += ": " + strings.Join(names, ", ")
	}
	if err := s.timeline(ctx, tx, tenantID, primaryID, "contact.merged", summary,
		map[string]any{"merged_ids": mergedIDs, "reason": reason}, now, evt.ID.String()+":contact.merged"); err != nil {
		return res, err
	}
	if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "crm.contact.merged", Resource: "crm.contact", ResourceID: primaryID.String(),
		Before: map[string]any{"duplicate_ids": mergedIDs}, After: map[string]any{"winner_id": primaryID, "reason": reason, "repointed": rep}}); err != nil {
		return res, err
	}
	s.merged.WithLabelValues().Add(float64(len(mergedIDs)))
	res.MergedIDs, res.Repointed = mergedIDs, rep
	return res, nil
}

// Anonymize erases a contact's personal data (data-subject request): name,
// phone, email, addresses, notes, tags and channel identities are removed;
// activity/deal/timeline text is blanked; phone_hmac and aggregate stats are
// kept. Tombstones merged into the contact are erased too. Emits
// crm.contact.archived (reason erasure) per erased id. Idempotent.
func (s *service) Anonymize(ctx context.Context, tenantID, id uuid.UUID) (map[string]any, error) {
	var out map[string]any
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.contactByID(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if c.MergedIntoID != nil {
			return errContactInactive.WithMessage("contact %s was merged into %s; erase the surviving contact", id, *c.MergedIntoID)
		}
		targets := []uuid.UUID{c.ID}
		for i := 0; i < len(targets) && i < 1000; i++ {
			kids, err := s.st.mergedInto(ctx, tx, targets[i])
			if err != nil {
				return err
			}
			targets = append(targets, kids...)
		}
		already := c.AnonymizedAt != nil
		now := s.now()
		if err := s.st.anonymize(ctx, tx, targets, now); err != nil {
			return err
		}
		for _, t := range targets {
			if _, err := s.publish(ctx, tx, tenantID, EventContactArchived, t.String(), contactArchivedData{ContactID: t, Reason: "erasure"}); err != nil {
				return err
			}
		}
		out = map[string]any{"contact_id": c.ID, "erased_ids": targets, "already_erased": already, "phone_hmac_kept": c.phoneHMAC != ""}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "crm.contact.anonymized", Resource: "crm.contact", ResourceID: c.ID.String(),
			After: map[string]any{"erased_ids": targets}}) // no PII in the audit row
	})
	return out, err
}
