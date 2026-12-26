package crm

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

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
