// Owned by the platform team (vault key rotation). Added 2026-12-04 (owletly connect follow-up); additive.

package contracts

import "context"

// SealedSecrets moves a module's vault-sealed values (platform/vault) to the current OWLETLY_VAULT_KEY after a
// rotation, so one operator action (connect.rewrap_secrets) covers every sealed column of every module: connect's
// connection credentials, app secrets and webhook-endpoint secrets, closer's Meta tokens and WhatsApp PINs, and
// payments' provider credentials. Implementations are idempotent (a value already under the current key is left
// alone), never return or log a secret, and keep each value's tenant and purpose binding.
type SealedSecrets interface {
	RewrapSealed(ctx context.Context) (SealedRewrap, error)
}

// SealedRewrap counts what one module moved.
type SealedRewrap struct {
	Module    string `json:"module"`
	Rewrapped int    `json:"rewrapped"`        // values re-wrapped with the current key
	Sealed    int    `json:"sealed,omitempty"` // plaintext values found and sealed (payments' settings sweep)
}

// MetaSealedSecrets is provided by closer: Meta login and asset tokens, WhatsApp two-step PINs.
type MetaSealedSecrets interface{ SealedSecrets }

// PaymentsSealedSecrets is provided by payments: provider credentials stored in its settings layers.
type PaymentsSealedSecrets interface{ SealedSecrets }

// IdentitySealedSecrets is provided by identity: the two-step login (TOTP) secrets of people (added 2026-12-07).
type IdentitySealedSecrets interface{ SealedSecrets }
