package payment

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// --- idempotency keys ----------------------------------------------------------------------------------------

var (
	idemPurposeRe = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)
	idemRefRe     = regexp.MustCompile(`^[A-Za-z0-9_.\-]{1,100}$`)
	idemOpRe      = regexp.MustCompile(`^[a-z0-9_\-]{1,40}$`)
)

// MaxIdempotencyKeyLen is Stripe's limit (255).
const MaxIdempotencyKeyLen = 255

// IdempotencyKey builds "owletly:<tenant>:<purpose>:<ref>:<attempt>[:<op>]". attempt is 1-based (a retry after a
// failed attempt is a new attempt); op names a follow-up operation on the same attempt ("capture", "void",
// "refund-2").
func IdempotencyKey(tenant uuid.UUID, purpose, ref string, attempt int, op string) (string, error) {
	k := IdemKey{Tenant: tenant, Purpose: purpose, Ref: ref, Attempt: attempt, Op: op}
	if err := k.validate(); err != nil {
		return "", err
	}
	return k.String(), nil
}

// IdemKey is a parsed idempotency key.
type IdemKey struct {
	Tenant  uuid.UUID
	Purpose string
	Ref     string
	Attempt int
	Op      string
}

func (k IdemKey) String() string {
	s := fmt.Sprintf("owletly:%s:%s:%s:%d", k.Tenant, k.Purpose, k.Ref, k.Attempt)
	if k.Op != "" {
		s += ":" + k.Op
	}
	return s
}

func (k IdemKey) validate() error {
	bad := func(msg string) error {
		return apperr.Invalid("invalid idempotency key", apperr.Field("idempotency_key", "invalid", msg))
	}
	switch {
	case k.Tenant == uuid.Nil:
		return bad("tenant is required")
	case !idemPurposeRe.MatchString(k.Purpose):
		return bad("purpose must be lowercase letters, digits or _")
	case !idemRefRe.MatchString(k.Ref):
		return bad("ref must be 1-100 letters, digits, _ . or -")
	case k.Attempt < 1 || k.Attempt > 9999:
		return bad("attempt must be 1..9999")
	case k.Op != "" && !idemOpRe.MatchString(k.Op):
		return bad("op must be lowercase letters, digits, _ or -")
	}
	return nil
}

// ParseIdempotencyKey parses and validates a key built by IdempotencyKey.
func ParseIdempotencyKey(s string) (IdemKey, error) {
	invalid := apperr.Invalid("invalid idempotency key", apperr.Field("idempotency_key", "invalid",
		"expected owletly:<tenant>:<purpose>:<ref>:<attempt>[:<op>]"))
	if len(s) > MaxIdempotencyKeyLen {
		return IdemKey{}, invalid
	}
	parts := strings.Split(s, ":")
	if (len(parts) != 5 && len(parts) != 6) || parts[0] != "owletly" {
		return IdemKey{}, invalid
	}
	tenant, err := uuid.Parse(parts[1])
	if err != nil {
		return IdemKey{}, invalid
	}
	n, err := strconv.Atoi(parts[4])
	if err != nil || strconv.Itoa(n) != parts[4] {
		return IdemKey{}, invalid
	}
	k := IdemKey{Tenant: tenant, Purpose: parts[2], Ref: parts[3], Attempt: n}
	if len(parts) == 6 {
		k.Op = parts[5]
		if k.Op == "" {
			return IdemKey{}, invalid
		}
	}
	if err := k.validate(); err != nil {
		return IdemKey{}, err
	}
	return k, nil
}

func requireKey(key string) error {
	_, err := ParseIdempotencyKey(key)
	return err
}
