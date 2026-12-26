package testkit

import (
	"context"
	"sync"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
)

// Contacts is an in-memory contracts.Contacts (crm's port, without crm) for module tests: contacts by id and by
// phone, and the merges crm made (a merged-away id reads as its survivor). A module's fake embeds it and adds what
// its tests need; the methods it leaves out answer as the nil contracts.Contacts does.
type Contacts struct {
	contracts.Contacts
	Mu      sync.Mutex
	ByID    map[uuid.UUID]contracts.Contact
	ByPhone map[string]uuid.UUID
	Merged  map[uuid.UUID]uuid.UUID // merged-away id → survivor
}

// NewContacts is an empty Contacts.
func NewContacts() *Contacts {
	return &Contacts{ByID: map[uuid.UUID]contracts.Contact{}, ByPhone: map[string]uuid.UUID{}, Merged: map[uuid.UUID]uuid.UUID{}}
}

// Put stores c (found by its phone when it has one): the contact as stored.
func (f *Contacts) Put(c contracts.Contact) contracts.Contact {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	if c.ID == uuid.Nil {
		c.ID = uuid.New()
	}
	f.ByID[c.ID] = c
	if c.Phone != "" {
		f.ByPhone[c.Phone] = c.ID
	}
	return c
}

// Update changes contact id with fn.
func (f *Contacts) Update(id uuid.UUID, fn func(c *contracts.Contact)) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	c := f.ByID[id]
	fn(&c)
	f.ByID[id] = c
}

// GetContact implements contracts.Contacts (a merged-away id answers its survivor).
func (f *Contacts) GetContact(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.Contact, error) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	if to, ok := f.Merged[id]; ok {
		id = to
	}
	c, ok := f.ByID[id]
	if !ok {
		return contracts.Contact{}, contracts.ErrContactNotFound
	}
	return c, nil
}

// FindByPhone implements contracts.Contacts for the phone exactly as stored.
func (f *Contacts) FindByPhone(_ context.Context, _ uuid.UUID, phone string) (contracts.Contact, error) {
	f.Mu.Lock()
	defer f.Mu.Unlock()
	id, ok := f.ByPhone[phone]
	if !ok {
		return contracts.Contact{}, contracts.ErrContactNotFound
	}
	return f.ByID[id], nil
}
