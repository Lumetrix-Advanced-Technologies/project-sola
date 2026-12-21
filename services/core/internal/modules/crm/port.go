package crm

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// contactsPort implements contracts.Contacts for other modules. Calls join
// the caller's tenant transaction when ctx carries one (db.WithTx).
type contactsPort struct{ s *service }

var _ contracts.Contacts = contactsPort{}

// UpsertByPhone implements contracts.Contacts.
func (p contactsPort) UpsertByPhone(ctx context.Context, tenantID uuid.UUID, in contracts.UpsertContactInput) (contracts.Contact, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil { // D-064: a killed module refuses mutating port calls
		return contracts.Contact{}, err
	}
	c, err := p.s.upsertByPhone(ctx, tenantID, in)
	if err != nil {
		return contracts.Contact{}, err
	}
	return c.toContract(), nil
}

// UpsertByChannelIdentity implements contracts.Contacts.
func (p contactsPort) UpsertByChannelIdentity(ctx context.Context, tenantID uuid.UUID, channel contracts.Channel, externalID string,
	profile contracts.Profile) (contracts.Contact, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return contracts.Contact{}, err
	}
	c, err := p.s.upsertByIdentity(ctx, tenantID, channel, externalID, profile)
	if err != nil {
		return contracts.Contact{}, err
	}
	return c.toContract(), nil
}

// GetContact implements contracts.Contacts. A merged duplicate resolves to
// the surviving contact (the returned ID differs from the one asked for, so
// callers can re-point their references).
func (p contactsPort) GetContact(ctx context.Context, tenantID, contactID uuid.UUID) (contracts.Contact, error) {
	c, err := p.s.GetContact(ctx, tenantID, contactID)
	if err != nil {
		return contracts.Contact{}, err
	}
	if c.MergedIntoID != nil {
		if c, err = p.s.resolveAndGet(ctx, tenantID, contactID); err != nil {
			return contracts.Contact{}, err
		}
	}
	return c.toContract(), nil
}

// FindByPhone implements contracts.Contacts: lookup without creating.
func (p contactsPort) FindByPhone(ctx context.Context, tenantID uuid.UUID, phone string) (contracts.Contact, error) {
	e164, err := contracts.NormalizePhone(phone)
	if err != nil {
		return contracts.Contact{}, contracts.ErrInvalidPhone
	}
	c, err := p.s.findByPhone(ctx, tenantID, e164)
	if err != nil {
		return contracts.Contact{}, err
	}
	return c.toContract(), nil
}

// TagContact implements contracts.Contacts (atomic add/remove; system edit).
func (p contactsPort) TagContact(ctx context.Context, tenantID, contactID uuid.UUID, add, remove []string) (contracts.Contact, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return contracts.Contact{}, err
	}
	c, err := p.s.UpdateTags(ctx, tenantID, contactID, add, remove, false)
	if err != nil {
		return contracts.Contact{}, err
	}
	return c.toContract(), nil
}

// resolveAndGet follows merge pointers and loads the surviving contact.
func (s *service) resolveAndGet(ctx context.Context, tenantID, id uuid.UUID) (Contact, error) {
	var c Contact
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		cid, err := s.st.resolveContactID(ctx, tx, id)
		if err != nil {
			return err
		}
		c, err = s.loadContact(ctx, tx, cid, false)
		return err
	})
	return c, err
}

// findByPhone returns the live contact holding e164 (404 otherwise).
func (s *service) findByPhone(ctx context.Context, tenantID uuid.UUID, e164 string) (Contact, error) {
	var c Contact
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		c, err = s.st.contactByPhone(ctx, tx, e164, false)
		if err != nil {
			return errContactNotFound.WithMessage("no contact with phone %s", contracts.LocalPhone(e164))
		}
		c.Identities, err = s.st.identitiesOf(ctx, tx, c.ID)
		return err
	})
	if err == nil && c.AnonymizedAt != nil {
		return Contact{}, errContactNotFound
	}
	return c, err
}

// identityQuery parses GET /identities?channel=&external_id=.
func identityQuery(channel, ext string) (contracts.Channel, string, error) {
	ch := contracts.Channel(strings.TrimSpace(channel))
	ext = strings.TrimSpace(ext)
	var fes []apperr.FieldError
	if !ch.Valid() {
		fes = append(fes, apperr.Field("channel", "invalid", "unknown channel"))
	}
	if ext == "" {
		fes = append(fes, apperr.Field("external_id", "required", "external_id is required"))
	}
	if len(fes) > 0 {
		return "", "", apperr.Invalid("invalid identity lookup", fes...)
	}
	return ch, ext, nil
}

// SegmentMembers is an optional capability of the Contacts provider (not in contracts.Contacts; closer
// probes for it to resolve audience.kind=segment broadcasts): the ids of the contacts a saved segment
// selects right now (live rules, newest first, at most limit). Merged, archived and erased contacts never
// match a segment.
func (p contactsPort) SegmentMembers(ctx context.Context, tenantID, segmentID uuid.UUID, limit int) ([]uuid.UUID, error) {
	if limit <= 0 || limit > 10000 {
		limit = 10000
	}
	cs, err := p.s.SegmentMembers(ctx, tenantID, segmentID, nil, limit)
	if err != nil {
		return nil, err
	}
	out := make([]uuid.UUID, len(cs))
	for i, c := range cs {
		out[i] = c.ID
	}
	return out, nil
}

// InSegment is an optional capability of the Contacts provider (play probes for it to enforce a
// campaign's eligibility.segment_id): whether the contact (a merged duplicate resolves to its survivor)
// matches the segment's rules now.
func (p contactsPort) InSegment(ctx context.Context, tenantID, contactID, segmentID uuid.UUID) (bool, error) {
	if err := p.s.segmentsEnabled(ctx, tenantID); err != nil {
		return false, err
	}
	in := false
	err := p.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		seg, err := p.s.st.segmentByID(ctx, tx, segmentID)
		if err != nil {
			return err
		}
		id, err := p.s.st.resolveContactID(ctx, tx, contactID)
		if err != nil {
			return err
		}
		a := &sqlArgs{}
		where := compileRules(seg.Rules, p.s.now(), p.s.dayZone(db.WithTx(ctx, tx), tenantID), a) + " AND c.id = " + a.add(id)
		n, err := p.s.st.countContacts(ctx, tx, where, a)
		in = n > 0
		return err
	})
	return in, err
}
