// Owned by module crm. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// ChannelIdentity is a contact's id on a messaging channel (PSID, IGSID, WA id).
type ChannelIdentity struct {
	Channel    Channel `json:"channel"`
	ExternalID string  `json:"external_id"`
	AccountID  string  `json:"account_id,omitempty"` // page / IG account / WA number the identity belongs to
}

// Profile is what a channel tells us about a person.
type Profile struct {
	Name      string `json:"name,omitempty"`
	AvatarURL string `json:"avatar_url,omitempty"`
	Locale    string `json:"locale,omitempty"`
	Phone     string `json:"phone,omitempty"` // any format; normalised by crm
	Email     string `json:"email,omitempty"`
	AccountID string `json:"account_id,omitempty"`
}

// UpsertContactInput finds a contact by phone (normalised) or creates it,
// filling empty fields; existing non-empty values are not overwritten.
type UpsertContactInput struct {
	Phone   string   `json:"phone"` // any format; NormalizePhone is applied
	Name    string   `json:"name,omitempty"`
	Email   string   `json:"email,omitempty"`
	Address *Address `json:"address,omitempty"`
	Source  Channel  `json:"source,omitempty"`
	Tags    []string `json:"tags,omitempty"`
}

// Contact is a CRM contact.
type Contact struct {
	ID             uuid.UUID         `json:"id"`
	Name           string            `json:"name"`
	Phone          string            `json:"phone,omitempty"` // E.164
	Email          string            `json:"email,omitempty"`
	DefaultAddress *Address          `json:"default_address,omitempty"`
	Identities     []ChannelIdentity `json:"identities"`
	Tags           []string          `json:"tags"`
	Source         Channel           `json:"source,omitempty"`
	MarketingOptIn bool              `json:"marketing_opt_in"`
	Blocked        bool              `json:"blocked"`
	Lifecycle      string            `json:"lifecycle,omitempty"` // lead | customer | vendor | blocked
	Locale         string            `json:"locale,omitempty"`    // bn | en | banglish ("" = unknown)
	District       string            `json:"district,omitempty"`  // of the default address
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

// ErrContactNotFound is the sentinel for unknown contacts (404).
var ErrContactNotFound = apperr.NotFound("contact", nil)

// Contacts is provided by crm.
type Contacts interface {
	UpsertByPhone(ctx context.Context, tenantID uuid.UUID, in UpsertContactInput) (Contact, error)
	// UpsertByChannelIdentity resolves (channel, externalID) to a contact,
	// creating one from profile when unknown; a profile phone links/merges by phone.
	UpsertByChannelIdentity(ctx context.Context, tenantID uuid.UUID, channel Channel, externalID string, profile Profile) (Contact, error)
	// GetContact returns a contact. A merged duplicate resolves to the
	// surviving contact (the returned ID then differs from contactID).
	GetContact(ctx context.Context, tenantID, contactID uuid.UUID) (Contact, error)
	// FindByPhone looks a contact up by phone (any format) without creating
	// one: ErrContactNotFound when unknown, ErrInvalidPhone when unparsable.
	FindByPhone(ctx context.Context, tenantID uuid.UUID, phone string) (Contact, error)
	// TagContact atomically adds and removes tags (normalised: lower-case,
	// spaces → "-"). Removing a tag the contact lacks is a no-op.
	TagContact(ctx context.Context, tenantID, contactID uuid.UUID, add, remove []string) (Contact, error)
}
