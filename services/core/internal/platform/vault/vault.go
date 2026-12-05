// Package vault seals third-party tokens and secrets (ADR-0025 §1, D-745): AES-256-GCM envelope encryption with a
// key id prefix so the master key can rotate.
//
//	sealed, err := d.Vault.Seal(tenantID, "connect:token:<connection id>", []byte(accessToken))
//	plain, err := d.Vault.Open(tenantID, "connect:token:<connection id>", sealed)
//
// Envelope: every Seal draws a fresh 256-bit data key (DEK), encrypts the plaintext with it (AES-256-GCM, random
// 96-bit nonce) and wraps the DEK with the master key (KEK, AES-256-GCM). The sealed string is
//
//	owv1.<kid>.<base64url(nonce‖wrapped DEK)>.<base64url(nonce‖ciphertext)>
//
// The payload is authenticated with associated data "owletly:vault:v1:<tenant id>:<purpose>": a ciphertext cannot be
// moved to another tenant or reused for another purpose (Open fails). The wrapped DEK is bound to the key id.
//
// Keys come from OWLETLY_VAULT_KEY (the current key: base64 of 32 bytes, optionally "<kid>:<base64>") and
// OWLETLY_VAULT_OLD_KEYS (comma-separated, same format; decrypt only). Seal always uses the current key; Open uses
// whichever configured key the sealed value names; Rewrap moves a value to the current key without touching its
// payload. A key without an explicit id gets the id "k" + the first 8 hex digits of SHA-256(key).
//
// Plaintexts are never logged and never returned by any API; show Hint() (last four characters) instead.
// Errors never carry key material or plaintext.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

// Prefix is the version tag of every sealed value.
const Prefix = "owv1"

// DevKey is the insecure development key (base64 of 32 ASCII bytes). config.Validate refuses it with
// OWLETLY_ENV=prod; .env.example carries it marked DEV ONLY.
const DevKey = "ZGV2LW9ubHktaW5zZWN1cmUtdmF1bHQta2V5LTAwMDA=" // "dev-only-insecure-vault-key-0000"

// Errors (no detail: a failure must not reveal which part was wrong).
var (
	ErrNoKey     = errors.New("vault: no key configured")
	ErrMalformed = errors.New("vault: malformed sealed value")
	ErrUnknownID = errors.New("vault: sealed with a key that is not configured")
	ErrOpen      = errors.New("vault: cannot open sealed value (wrong tenant, purpose or key, or tampered)")
)

var kidRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// Key is one master key.
type Key struct {
	ID  string
	raw []byte
}

// ParseKey parses "<base64 32 bytes>" or "<kid>:<base64 32 bytes>" (standard or URL base64, padded or not).
func ParseKey(spec string) (Key, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return Key{}, ErrNoKey
	}
	id, b64 := "", spec
	if i := strings.IndexByte(spec, ':'); i > 0 {
		id, b64 = spec[:i], spec[i+1:]
		if !kidRe.MatchString(id) {
			return Key{}, fmt.Errorf("vault: key id must match %s", kidRe)
		}
	}
	raw, err := decodeB64(b64)
	if err != nil {
		return Key{}, errors.New("vault: key is not valid base64")
	}
	if len(raw) != 32 {
		return Key{}, fmt.Errorf("vault: key must be 32 bytes (AES-256), got %d", len(raw))
	}
	if id == "" {
		sum := sha256.Sum256(raw)
		id = "k" + hex.EncodeToString(sum[:4])
	}
	return Key{ID: id, raw: raw}, nil
}

func decodeB64(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, nil
		}
	}
	return nil, errors.New("invalid base64")
}

// Vault seals and opens secrets. Safe for concurrent use (immutable after New).
type Vault struct {
	current Key
	keys    map[string]Key
}

// New builds a vault from the current key spec and optional old (decrypt-only) key specs.
func New(current string, old ...string) (*Vault, error) {
	cur, err := ParseKey(current)
	if err != nil {
		return nil, err
	}
	v := &Vault{current: cur, keys: map[string]Key{cur.ID: cur}}
	for _, spec := range old {
		if strings.TrimSpace(spec) == "" {
			continue
		}
		k, err := ParseKey(spec)
		if err != nil {
			return nil, fmt.Errorf("vault: old key: %w", err)
		}
		if prev, dup := v.keys[k.ID]; dup && string(prev.raw) != string(k.raw) {
			return nil, fmt.Errorf("vault: two different keys share the id %q", k.ID)
		}
		v.keys[k.ID] = k
	}
	return v, nil
}

// MustNew is New that panics (tests).
func MustNew(current string, old ...string) *Vault {
	v, err := New(current, old...)
	if err != nil {
		panic(err)
	}
	return v
}

// KeyID is the id of the key new values are sealed with.
func (v *Vault) KeyID() string { return v.current.ID }

// KeyIDs lists every configured key id (current first).
func (v *Vault) KeyIDs() []string {
	out := []string{v.current.ID}
	for id := range v.keys {
		if id != v.current.ID {
			out = append(out, id)
		}
	}
	return out
}

func aad(tenantID uuid.UUID, purpose string) []byte {
	return []byte("owletly:vault:v1:" + tenantID.String() + ":" + purpose)
}

func gcmFor(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func sealWith(key, plaintext, ad []byte) ([]byte, error) {
	g, err := gcmFor(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return g.Seal(nonce, nonce, plaintext, ad), nil
}

func openWith(key, sealed, ad []byte) ([]byte, error) {
	g, err := gcmFor(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < g.NonceSize()+g.Overhead() {
		return nil, ErrMalformed
	}
	pt, err := g.Open(nil, sealed[:g.NonceSize()], sealed[g.NonceSize():], ad)
	if err != nil {
		return nil, ErrOpen
	}
	return pt, nil
}

func validPurpose(p string) bool {
	return p != "" && len(p) <= 200 && !strings.ContainsAny(p, "\x00\n")
}

// Seal encrypts plaintext for (tenantID, purpose). tenantID may be uuid.Nil for platform-owned secrets.
func (v *Vault) Seal(tenantID uuid.UUID, purpose string, plaintext []byte) (string, error) {
	if v == nil {
		return "", ErrNoKey
	}
	if !validPurpose(purpose) {
		return "", errors.New("vault: purpose is required")
	}
	dek := make([]byte, 32)
	if _, err := rand.Read(dek); err != nil {
		return "", err
	}
	wrapped, err := sealWith(v.current.raw, dek, []byte(Prefix+"."+v.current.ID))
	if err != nil {
		return "", err
	}
	body, err := sealWith(dek, plaintext, aad(tenantID, purpose))
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	return Prefix + "." + v.current.ID + "." + enc.EncodeToString(wrapped) + "." + enc.EncodeToString(body), nil
}

// SealedLen is the longest sealed string a plaintext of n bytes can produce (a 32-character key id): schemas that
// store sealed values size their limits with it, and check the plaintext's own limit before sealing (2026-12-05
// review: a 3,272-character key passed a 4,096 limit as typed and failed it once sealed).
func SealedLen(n int) int {
	enc := base64.RawURLEncoding
	const nonce, tag, dek = 12, 16, 32
	return len(Prefix) + 1 + 32 + 1 + enc.EncodedLen(nonce+dek+tag) + 1 + enc.EncodedLen(nonce+max(n, 0)+tag)
}

// SealString is Seal for a string.
func (v *Vault) SealString(tenantID uuid.UUID, purpose, plaintext string) (string, error) {
	return v.Seal(tenantID, purpose, []byte(plaintext))
}

type parts struct {
	kid           string
	wrapped, body []byte
}

func parse(sealed string) (parts, error) {
	f := strings.Split(strings.TrimSpace(sealed), ".")
	if len(f) != 4 || f[0] != Prefix || !kidRe.MatchString(f[1]) {
		return parts{}, ErrMalformed
	}
	w, err1 := base64.RawURLEncoding.DecodeString(f[2])
	b, err2 := base64.RawURLEncoding.DecodeString(f[3])
	if err1 != nil || err2 != nil {
		return parts{}, ErrMalformed
	}
	return parts{kid: f[1], wrapped: w, body: b}, nil
}

func (v *Vault) unwrap(p parts) ([]byte, error) {
	k, ok := v.keys[p.kid]
	if !ok {
		return nil, ErrUnknownID
	}
	dek, err := openWith(k.raw, p.wrapped, []byte(Prefix+"."+p.kid))
	if err != nil {
		return nil, ErrOpen
	}
	if len(dek) != 32 {
		return nil, ErrOpen
	}
	return dek, nil
}

// Open decrypts a value sealed for (tenantID, purpose).
func (v *Vault) Open(tenantID uuid.UUID, purpose, sealed string) ([]byte, error) {
	if v == nil {
		return nil, ErrNoKey
	}
	p, err := parse(sealed)
	if err != nil {
		return nil, err
	}
	dek, err := v.unwrap(p)
	if err != nil {
		return nil, err
	}
	return openWith(dek, p.body, aad(tenantID, purpose))
}

// OpenString is Open returning a string.
func (v *Vault) OpenString(tenantID uuid.UUID, purpose, sealed string) (string, error) {
	b, err := v.Open(tenantID, purpose, sealed)
	return string(b), err
}

// SealJSON marshals v and seals it.
func (v *Vault) SealJSON(tenantID uuid.UUID, purpose string, value any) (string, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return v.Seal(tenantID, purpose, b)
}

// OpenJSON opens a value sealed with SealJSON into dst.
func (v *Vault) OpenJSON(tenantID uuid.UUID, purpose, sealed string, dst any) error {
	b, err := v.Open(tenantID, purpose, sealed)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

// KeyIDOf returns the key id a sealed value names ("" when malformed).
func KeyIDOf(sealed string) string {
	p, err := parse(sealed)
	if err != nil {
		return ""
	}
	return p.kid
}

// NeedsRewrap reports whether sealed was sealed with a key other than the current one.
func (v *Vault) NeedsRewrap(sealed string) bool {
	id := KeyIDOf(sealed)
	return id != "" && id != v.current.ID
}

// Rewrap re-wraps the data key of sealed with the current key (the payload, tenant and purpose binding are kept).
// A value already on the current key is returned unchanged.
func (v *Vault) Rewrap(sealed string) (string, error) {
	if v == nil {
		return "", ErrNoKey
	}
	p, err := parse(sealed)
	if err != nil {
		return "", err
	}
	if p.kid == v.current.ID {
		return sealed, nil
	}
	dek, err := v.unwrap(p)
	if err != nil {
		return "", err
	}
	wrapped, err := sealWith(v.current.raw, dek, []byte(Prefix+"."+v.current.ID))
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	return Prefix + "." + v.current.ID + "." + enc.EncodeToString(wrapped) + "." + enc.EncodeToString(p.body), nil
}

// IsSealed reports whether s looks like a sealed value (format only).
func IsSealed(s string) bool { _, err := parse(s); return err == nil }

// Hint is the masked display of a secret: "••••" + its last four characters (all bullets when shorter than 9).
func Hint(secret string) string {
	r := []rune(secret)
	if len(r) < 9 {
		return strings.Repeat("•", 4)
	}
	return "••••" + string(r[len(r)-4:])
}

// IsDevKey reports whether spec is (or names) the development key.
func IsDevKey(spec string) bool {
	k, err := ParseKey(spec)
	if err != nil {
		return false
	}
	dev, _ := ParseKey(DevKey)
	return string(k.raw) == string(dev.raw)
}
