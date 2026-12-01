package crm

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/sola/core/internal/contracts"
	"github.com/patihash/sola/core/internal/platform/apperr"
)

// contactsPort implements contracts.Contacts for other modules. Calls join
// the caller's tenant transaction when ctx carries one (db.WithTx).
type contactsPort struct{ s *service }

var _ contracts.Contacts = contactsPort{}

// UpsertByPhone implements contracts.Contacts.
func (p contactsPort) UpsertByPhone(ctx context.Context, tenantID uuid.UUID, in contracts.UpsertContactInput) (contracts.Contact, error) {
	c, err := p.s.upsertByPhone(ctx, tenantID, in)
	if err != nil {
		return contracts.Contact{}, err
	}
	return c.toContract(), nil
}

// UpsertByChannelIdentity implements contracts.Contacts.
func (p contactsPort) UpsertByChannelIdentity(ctx context.Context, tenantID uuid.UUID, channel contracts.Channel, externalID string,
	profile contracts.Profile) (contracts.Contact, error) {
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
