package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

// Provider credentials at rest (2026-12-04, D-745 extended to payments): the merchant's bKash, Nagad and SSLCommerz
// secrets and the platform Stripe account's keys are stored SEALED by platform/vault (AES-256-GCM envelope, key id
// prefix, associated data bound to the owner and the setting path) inside the payments settings documents:
//
//	tenant layer   vault tenant = the workspace   purpose "payments:<setting path>"
//	global layer   vault tenant = uuid.Nil        (the platform Stripe account; operators' global defaults)
//
// The write-only API is unchanged: merchants send plaintext (UpdateSettings seals it before it is stored), every
// read masks, the module opens the values when it needs them (settings). Values written by another path (the ops
// settings editor, older builds) are sealed by the sweep: once when the worker starts (the data migration of the
// existing values), every 10 minutes (job payments.seal_credentials) and on demand (action
// payments.seal_credentials). Opening accepts a plaintext value too, so nothing breaks before the sweep runs.

// secretPaths are the secret leaves of the payments settings document.
var secretPaths = [][]string{
	{"credentials", "bkash", "app_key"},
	{"credentials", "bkash", "app_secret"},
	{"credentials", "bkash", "password"},
	{"credentials", "nagad", "merchant_private_key"},
	{"credentials", "sslcommerz", "store_passwd"},
	{"stripe", "secret_key"},
	{"stripe", "connect_webhook_secret"},
}

func sealedPurpose(path []string) string { return "payments:" + strings.Join(path, ".") }

// isSealed reports whether a stored value is a vault-sealed value.
func isSealed(v string) bool { return strings.HasPrefix(v, vault.Prefix+".") }

// leafParent walks doc to the map holding path's last element (nil when absent).
func leafParent(doc map[string]any, path []string) map[string]any {
	cur := doc
	for _, k := range path[:len(path)-1] {
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

// sealLayer seals, in place, every plaintext secret of one settings layer owned by owner (a workspace, or uuid.Nil
// for the global layer), and moves values sealed with an old vault key to the current one (rotation). It returns how
// many values it changed.
func sealLayer(v *vault.Vault, owner uuid.UUID, doc map[string]any) (int, error) {
	if v == nil || doc == nil {
		return 0, nil
	}
	n := 0
	for _, p := range secretPaths {
		parent := leafParent(doc, p)
		if parent == nil {
			continue
		}
		leaf := p[len(p)-1]
		s, ok := parent[leaf].(string)
		if !ok || s == "" || strings.HasPrefix(s, "•") {
			continue
		}
		if isSealed(s) {
			if v.NeedsRewrap(s) {
				nv, err := v.Rewrap(s)
				if err != nil {
					return n, apperr.Unprocessable("rewrap_failed", "a sealed credential cannot be opened with the configured vault keys")
				}
				parent[leaf] = nv
				n++
			}
			continue
		}
		if len(s) > maxSecretLen { // checked on the value as typed: sealing makes it longer
			return n, apperr.Invalid("invalid payments settings", apperr.Field(strings.Join(p, "."), "too_long",
				fmt.Sprintf("at most %d characters (got %d)", maxSecretLen, len(s))))
		}
		sealed, err := v.SealString(owner, sealedPurpose(p), s)
		if err != nil {
			return n, apperr.Internal(err)
		}
		parent[leaf] = sealed
		n++
	}
	return n, nil
}

// openValue opens one stored value: the workspace's binding first, then the global layer's; a plaintext value (not
// sealed yet) passes through. A value no configured key opens is dropped ("" = not configured) and reported.
func openValue(v *vault.Vault, tid uuid.UUID, path []string, val string) (string, bool) {
	if !isSealed(val) {
		return val, true
	}
	if v == nil {
		return "", false
	}
	if tid != uuid.Nil {
		if out, err := v.OpenString(tid, sealedPurpose(path), val); err == nil {
			return out, true
		}
	}
	if out, err := v.OpenString(uuid.Nil, sealedPurpose(path), val); err == nil {
		return out, true
	}
	return "", false
}

// openCredentials opens the sealed secrets of decoded settings (in place).
func (s *service) openCredentials(tid uuid.UUID, cfg *Settings) {
	fields := []struct {
		path []string
		ptr  *string
	}{
		{secretPaths[0], &cfg.Credentials.Bkash.AppKey},
		{secretPaths[1], &cfg.Credentials.Bkash.AppSecret},
		{secretPaths[2], &cfg.Credentials.Bkash.Password},
		{secretPaths[3], &cfg.Credentials.Nagad.MerchantPrivateKey},
		{secretPaths[4], &cfg.Credentials.SSLCommerz.StorePasswd},
	}
	for _, f := range fields {
		if out, ok := openValue(s.d.Vault, tid, f.path, *f.ptr); ok {
			*f.ptr = out
		} else {
			*f.ptr = ""
			s.d.Log.Warn("payments: a stored credential cannot be opened with the configured vault keys", "tenant_id", tid, "setting", strings.Join(f.path, "."))
		}
	}
}

// openStripe opens the platform Stripe account's sealed keys (global layer).
func (s *service) openStripe(p *StripePlatform) {
	for _, f := range []struct {
		path []string
		ptr  *string
	}{{secretPaths[5], &p.SecretKey}, {secretPaths[6], &p.ConnectWebhookSecret}} {
		if out, ok := openValue(s.d.Vault, uuid.Nil, f.path, *f.ptr); ok {
			*f.ptr = out
		} else {
			*f.ptr = ""
			s.d.Log.Warn("payments: a platform credential cannot be opened with the configured vault keys", "setting", strings.Join(f.path, "."))
		}
	}
}

// openedCopy returns a deep copy of a layer document with its secrets opened (comparisons with plaintext input).
func (s *service) openedCopy(tid uuid.UUID, layer map[string]any) map[string]any {
	b, err := json.Marshal(layer)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if json.Unmarshal(b, &out) != nil || out == nil {
		return map[string]any{}
	}
	for _, p := range secretPaths {
		parent := leafParent(out, p)
		if parent == nil {
			continue
		}
		if v, ok := parent[p[len(p)-1]].(string); ok {
			o, _ := openValue(s.d.Vault, tid, p, v)
			parent[p[len(p)-1]] = o
		}
	}
	return out
}

// SealResult counts what a sweep sealed.
type SealResult struct {
	Layers int `json:"layers"` // settings layers rewritten
	Values int `json:"values"` // secrets sealed
	Failed int `json:"failed"` // layers that could not be sealed (logged; the error lists them)
}

// SealStoredCredentials seals every plaintext secret in the global layer and every workspace layer (idempotent). A
// layer that cannot be sealed (a value too long, a value no configured key opens) is logged and counted, and the
// sweep goes on with the next one; the failures come back joined at the end (2026-12-05 review: one bad workspace
// stopped the sweep, so the workspaces after it were never sealed or re-wrapped and an old vault key could never be
// retired).
func (s *service) SealStoredCredentials(ctx context.Context) (SealResult, error) {
	var res SealResult
	if s.d.Vault == nil {
		return res, nil
	}
	seal := func(tenant *uuid.UUID) error {
		layer, err := s.d.Settings.Get(ctx, tenant, ModuleID)
		if err != nil || len(layer) == 0 {
			return err
		}
		owner := uuid.Nil
		if tenant != nil {
			owner = *tenant
		}
		n, err := sealLayer(s.d.Vault, owner, layer)
		if err != nil || n == 0 {
			return err
		}
		if _, err := s.d.Settings.Set(ctx, tenant, ModuleID, layer, "payments credential sealing"); err != nil {
			return err
		}
		res.Layers++
		res.Values += n
		return nil
	}
	var failed error
	if err := seal(nil); err != nil {
		res.Failed++
		s.d.Log.Warn("payments: the global credentials layer could not be sealed", "code", apperr.From(err).Code)
		failed = errors.Join(failed, fmt.Errorf("global layer: %w", err))
	}
	tenants, err := s.d.Settings.Overrides(ctx, ModuleID)
	if err != nil {
		return res, errors.Join(failed, err)
	}
	for _, tid := range tenants {
		t := tid
		if err := seal(&t); err != nil {
			if ctx.Err() != nil {
				return res, errors.Join(failed, err)
			}
			res.Failed++
			s.d.Log.Warn("payments: a workspace's credentials could not be sealed; the sweep goes on", "tenant_id", t,
				"code", apperr.From(err).Code)
			failed = errors.Join(failed, fmt.Errorf("workspace %s: %w", t, err))
		}
	}
	if res.Values > 0 {
		s.d.Log.Info("payments: provider credentials sealed", "layers", res.Layers, "values", res.Values, "failed", res.Failed)
	}
	return res, failed
}

// paymentsSealed implements contracts.PaymentsSealedSecrets for connect.rewrap_secrets: the same sweep as the action
// payments.seal_credentials (plaintext values are sealed, values under an old vault key re-wrapped).
type paymentsSealed struct{ s *service }

var _ contracts.PaymentsSealedSecrets = paymentsSealed{}

func (p paymentsSealed) RewrapSealed(ctx context.Context) (contracts.SealedRewrap, error) {
	res, err := p.s.SealStoredCredentials(ctx)
	return contracts.SealedRewrap{Module: ModuleID, Rewrapped: res.Values}, err
}
