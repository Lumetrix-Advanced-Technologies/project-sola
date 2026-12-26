// Package ids generates and parses Owletly identifiers.
//
// Every primary key in Owletly is a UUIDv7 generated in Go (time-ordered, so
// B-tree inserts stay append-mostly and ids sort by creation time).
package ids

import (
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
