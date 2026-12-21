// Package ids generates and parses Owletly identifiers.
//
// Every primary key in Owletly is a UUIDv7 generated in Go (time-ordered, so
// B-tree inserts stay append-mostly and ids sort by creation time).
package ids

import (
	"fmt"

	"github.com/google/uuid"
)

// New returns a new UUIDv7. It never returns uuid.Nil.
func New() uuid.UUID {
	for {
		id, err := uuid.NewV7()
		if err == nil {
			return id
		}
		// NewV7 only fails if the system random source fails; retry.
	}
}

// Parse parses a canonical UUID string.
func Parse(s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, fmt.Errorf("invalid id %q: %w", s, err)
	}
	return id, nil
}

// MustParse is Parse that panics; for constants and tests only.
func MustParse(s string) uuid.UUID { return uuid.MustParse(s) }

// Ptr returns a pointer to id (handy for optional uuid fields).
func Ptr(id uuid.UUID) *uuid.UUID { return &id }

// Deref returns *p or uuid.Nil when p is nil.
func Deref(p *uuid.UUID) uuid.UUID {
	if p == nil {
		return uuid.Nil
	}
	return *p
}
