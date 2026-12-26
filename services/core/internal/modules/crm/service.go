package crm

import (
	"context"
	"fmt"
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
