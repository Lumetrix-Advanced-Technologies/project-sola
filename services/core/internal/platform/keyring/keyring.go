// Package keyring parses the "<id>:<secret>,<old id>:<old secret>" form of a rotatable secret (beta E10, D-1687).
//
// OWLETLY_JWT_SECRET and OWLETLY_PII_PEPPER may hold one plain secret (the alpha, every environment before a first
// rotation) or a ring: the FIRST entry is the one new tokens are signed and new pseudonyms are derived with, every
// entry still verifies. A rotation therefore is "put the new secret first, keep the old one behind it, restart,
// and drop the old one when nothing it signed is alive any more": twelve hours for sessions (auth.DefaultTTL), the
// pepper rewrap job's completion for crm's contacts. The id travels with what was signed (the JWT `kid` header, the
// `pepper_version` column), so a verifier picks the right secret without trying them all.
//
// Ids are 1-32 characters of [A-Za-z0-9_-]. A plain value (no ',' and no id prefix) is a ring of one key with the
// empty id; gen-secrets.sh writes base64, which holds neither ':' nor ',', so a plain secret is never mistaken for a
// ring. The parser never includes a secret in an error: ids and positions only.
package keyring

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Key is one entry of a ring.
type Key struct {
	ID     string // "" for a plain secret without an id
	Secret string
}

// Ring is an ordered set of keys: the first one is current.
type Ring []Key

// MaxKeys bounds a ring: one current and a few retired secrets, never a dumping ground.
const MaxKeys = 8

var idShape = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// Parse reads a plain secret or a ring. It does not judge secret strength (config.Validate does, per key).
func Parse(v string) (Ring, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil, errors.New("empty")
	}
	parts := strings.Split(v, ",")
	if len(parts) == 1 && !looksKeyed(parts[0]) {
		return Ring{{Secret: parts[0]}}, nil
	}
	if len(parts) > MaxKeys {
		return nil, fmt.Errorf("%d keys, at most %d (drop the retired ones)", len(parts), MaxKeys)
	}
	ring := make(Ring, 0, len(parts))
	seen := map[string]bool{}
	for i, p := range parts {
		p = strings.TrimSpace(p)
		id, secret, ok := strings.Cut(p, ":")
		if !ok || !idShape.MatchString(id) {
			return nil, fmt.Errorf("entry %d is not <id>:<secret> (an id is 1-32 characters of A-Z a-z 0-9 _ -)", i+1)
		}
		if secret == "" {
			return nil, fmt.Errorf("entry %d (%s) has no secret", i+1, id)
		}
		if seen[id] {
			return nil, fmt.Errorf("entry %d repeats the id %s", i+1, id)
		}
		seen[id] = true
		ring = append(ring, Key{ID: id, Secret: secret})
	}
	return ring, nil
}

// looksKeyed reports whether a single value is "<id>:<secret>" rather than a plain secret.
func looksKeyed(v string) bool {
	id, _, ok := strings.Cut(strings.TrimSpace(v), ":")
	return ok && idShape.MatchString(id)
}

// Current is the key new signatures use (the first entry).
func (r Ring) Current() Key { return r[0] }

// Lookup finds the key with id; ok=false when none has it.
func (r Ring) Lookup(id string) (Key, bool) {
	for _, k := range r {
		if k.ID == id {
			return k, true
		}
	}
	return Key{}, false
}

// Secrets lists every secret, current first (for checks that treat each one as a secret in its own right).
func (r Ring) Secrets() []string {
	out := make([]string, len(r))
	for i, k := range r {
		out[i] = k.Secret
	}
	return out
}

// IDs lists the ids in order ("" for a plain secret): safe to log.
func (r Ring) IDs() []string {
	out := make([]string, len(r))
	for i, k := range r {
		out[i] = k.ID
	}
	return out
}
