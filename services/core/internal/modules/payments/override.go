package payments

// Operator overrides of a workspace's payment providers (ADR-0021 §3 "ops can override per tenant"; the founders'
// default of 2026-12-18 for BUG-0481). An operator may change which providers one workspace may use ONLY within what
// its country pack offers now: never a provider the country does not offer (Stripe or cards for a Bangladeshi
// workspace outside the counsel-gated card contingency, D-585 / D-586; bKash elsewhere; Nagad collects Owletly's own
// subscriptions only, D-1120), and a contingency provider only while its switch is on. So an override narrows the pack:
// it withholds providers (an empty list leaves cash on delivery only), or keeps one workspace out of an engaged
// contingency, or leaves only the contingency's card provider. Each override needs a reason, is audited
// (payments.provider_override.set / .cleared here, besides ops' own action audit), is shown on the ops tenant page
// (contracts.PaymentProviderOverrides) and in the console (SettingsView.Override, reason included: operators are told
// the merchant reads it), and is cleared back to the pack's own choice. No override exists by default.
//
// effectivePack applies it after the contingency, so everything payments decides from the pack follows it: rail
// states (a withheld provider is unavailable with reason operator_override), enablement, settings validation and
// CreatePayment's default provider. Payments already started on a withheld provider still finish (webhooks, pulls,
// refunds), as behind every other gate. The merchant's own providers_enabled is left as it is, so clearing the
// override restores what the merchant had chosen.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// Override reason bounds (the table's CHECK repeats them).
const (
	overrideReasonMin = 3
	overrideReasonMax = 500
)

// providerOverride is a stored override (payments.provider_overrides, one row per workspace; SetAt is its updated_at,
// Version its optimistic lock).
type providerOverride struct {
	Providers []string
	Reason    string
	SetBy     string
	SetAt     time.Time
	Version   int
}

// ProviderOverrideView is the override as the merchant's console shows it (SettingsView.Override): which providers
// the operator kept and withheld, why and since when; never who (operators are not named to merchants).
type ProviderOverrideView struct {
	Active    bool       `json:"active"`
	Providers []string   `json:"providers" ts:"AnyProviderName[]"`
	Withheld  []string   `json:"withheld" ts:"AnyProviderName[]"`
	Reason    string     `json:"reason,omitempty"`
	SetAt     *time.Time `json:"set_at,omitempty"`
}

func getOverride(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) (providerOverride, bool, error) {
	var o providerOverride
	err := tx.QueryRow(ctx, `SELECT providers, reason, set_by, updated_at, version FROM payments.provider_overrides WHERE tenant_id = $1`,
		tenantID).Scan(&o.Providers, &o.Reason, &o.SetBy, &o.SetAt, &o.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return providerOverride{}, false, nil
	}
	if err != nil {
		return providerOverride{}, false, err
	}
	if o.Providers == nil {
		o.Providers = []string{}
	}
	return o, true, nil
}

// errOverrideChanged: another operator changed or cleared the override between this write's read and its write.
var errOverrideChanged = apperr.Conflict("retry", "the workspace's provider override changed concurrently; reload and try again")

// putOverride stores o as the workspace's override: a new row when prev was not found, else a change of exactly the
// version read as prev (optimistic lock, data-model C11), so the audit row's "before" is what was replaced.
func putOverride(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, prev providerOverride, found bool, o providerOverride) error {
	q := `INSERT INTO payments.provider_overrides (id, tenant_id, providers, reason, set_by, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $6) ON CONFLICT (tenant_id) DO NOTHING`
	args := []any{newID(), tenantID, o.Providers, o.Reason, o.SetBy, o.SetAt}
	if found {
		q = `UPDATE payments.provider_overrides SET providers = $2, reason = $3, set_by = $4, updated_at = $5, version = version + 1
			WHERE tenant_id = $1 AND version = $6`
		args = []any{tenantID, o.Providers, o.Reason, o.SetBy, o.SetAt, prev.Version}
	}
	tag, err := tx.Exec(ctx, q, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errOverrideChanged
	}
	return nil
}

// deleteOverride removes the override at the version read as prev (optimistic lock, as putOverride).
func deleteOverride(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, prev providerOverride) error {
	tag, err := tx.Exec(ctx, `DELETE FROM payments.provider_overrides WHERE tenant_id = $1 AND version = $2`, tenantID, prev.Version)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errOverrideChanged
	}
	return nil
}

// storedOverride reads the workspace's override (found false: none, the pack decides).
func (s *service) storedOverride(ctx context.Context, tenantID uuid.UUID) (providerOverride, bool, error) {
	var o providerOverride
	var found bool
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		o, found, err = getOverride(ctx, tx, tenantID)
		return err
	})
	return o, found, err
}

// overrideState is the override as ops sees it (contracts.PaymentProviderOverride); base is the workspace's pack with
// the contingency applied and without the override.
func overrideState(base countrypack.Pack, o providerOverride, found bool) contracts.PaymentProviderOverride {
	out := contracts.PaymentProviderOverride{Allowed: slices.Clone(base.CheckoutPaymentProviders), Providers: []string{}, Withheld: []string{}}
	if out.Allowed == nil {
		out.Allowed = []string{}
	}
	if !found {
		return out
	}
	at := o.SetAt
	out.Active, out.Providers, out.Reason, out.SetBy, out.SetAt = true, slices.Clone(o.Providers), o.Reason, o.SetBy, &at
	if w := base.WithProviderOverride(o.Providers).CheckoutPaymentProvidersWithheld; len(w) > 0 {
		out.Withheld = w
	}
	return out
}

// overrideView is the merchant's view of the override (no operator identity).
func overrideView(st contracts.PaymentProviderOverride) ProviderOverrideView {
	return ProviderOverrideView{Active: st.Active, Providers: st.Providers, Withheld: st.Withheld, Reason: st.Reason, SetAt: st.SetAt}
}

// ProviderOverride implements contracts.PaymentProviderOverrides: the workspace's override and the providers an
// operator may choose from now.
func (s *service) ProviderOverride(ctx context.Context, tenantID uuid.UUID) (contracts.PaymentProviderOverride, error) {
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return contracts.PaymentProviderOverride{}, err
	}
	o, found, err := s.storedOverride(ctx, tenantID)
	if err != nil {
		return contracts.PaymentProviderOverride{}, err
	}
	return overrideState(s.contingencyPack(ctx, tenantID, prof.Pack), o, found), nil
}

// checkOverrideReason validates the reason an override (or its removal) needs: 3–500 characters, never a card-like
// number (it is stored, audited and shown to the merchant).
func checkOverrideReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	switch n := utf8.RuneCountInString(reason); {
	case n < overrideReasonMin:
		return "", apperr.Invalid("a reason is required", apperr.Field("reason", "required",
			"say why the workspace's payment providers are overridden (at least 3 characters; the merchant sees it)"))
	case n > overrideReasonMax:
		return "", apperr.Invalid("reason too long", apperr.Field("reason", "too_long", "at most 500 characters"))
	case containsCardNumber(reason):
		return "", apperr.Invalid("invalid reason", apperr.Field("reason", "card_data", "must not contain a card-like number"))
	}
	return reason, nil
}

// SetProviderOverride stores the operator's override for the workspace: only providers its country pack offers now
// may be kept (any other is refused with 422 provider_unavailable, reason not_in_country_pack or contingency_off; an
// unknown name with 422 invalid), the rest of the pack's providers are withheld. It replaces an earlier override; the
// same providers with the same reason change nothing. Audited (payments.provider_override.set, with the reason).
func (s *service) SetProviderOverride(ctx context.Context, tenantID uuid.UUID, providers []string, reason, actor string) (contracts.PaymentProviderOverride, error) {
	reason, err := checkOverrideReason(reason)
	if err != nil {
		return contracts.PaymentProviderOverride{}, err
	}
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return contracts.PaymentProviderOverride{}, err
	}
	base := s.contingencyPack(ctx, tenantID, prof.Pack)
	known := knownProviders()
	want := map[string]bool{}
	for _, p := range providers {
		n := strings.ToLower(strings.TrimSpace(p))
		if !slices.Contains(known, n) {
			return contracts.PaymentProviderOverride{}, apperr.Invalid("unknown payment provider",
				apperr.Field("providers", "unknown_provider", "unknown payment provider "+truncate(p, 40)))
		}
		if !base.OffersProvider(n) { // never a provider the country does not offer (nor a dormant contingency's)
			return contracts.PaymentProviderOverride{}, providerUnavailable(n, base)
		}
		want[n] = true
	}
	kept := []string{} // in the pack's order
	for _, n := range base.CheckoutPaymentProviders {
		if want[n] {
			kept = append(kept, n)
		}
	}
	next := providerOverride{Providers: kept, Reason: reason, SetBy: truncate(orDefault(actor, "operator"), 200), SetAt: s.now()}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		prev, found, err := getOverride(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		if found && slices.Equal(prev.Providers, kept) && prev.Reason == reason {
			return nil // nothing to change
		}
		if err := putOverride(ctx, tx, tenantID, prev, found, next); err != nil {
			return err
		}
		var before any
		if found {
			before = map[string]any{"providers": prev.Providers, "reason": prev.Reason, "set_by": prev.SetBy, "set_at": prev.SetAt}
		}
		return s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.provider_override.set", "payments.provider_override", tenantID.String(),
			before, map[string]any{"providers": kept, "withheld": base.WithProviderOverride(kept).CheckoutPaymentProvidersWithheld,
				"allowed": base.CheckoutPaymentProviders, "reason": reason}))
	})
	if err != nil {
		return contracts.PaymentProviderOverride{}, err
	}
	if err := s.syncLocalAccounts(ctx, tenantID); err != nil { // a withheld wallet's account shows disabled, a kept one active
		s.d.Log.Warn("payments: provider account sync after a provider override failed", "tenant_id", tenantID, "code", apperr.From(err).Code)
	}
	return s.ProviderOverride(ctx, tenantID)
}

// ClearProviderOverride removes the workspace's override: its country pack (and the merchant's own enablement, which
// the override left as it was) decides again. Clearing needs a reason too; clearing when there is none changes
// nothing. Audited (payments.provider_override.cleared, with the override removed and the reason).
func (s *service) ClearProviderOverride(ctx context.Context, tenantID uuid.UUID, reason string) (contracts.PaymentProviderOverride, error) {
	reason, err := checkOverrideReason(reason)
	if err != nil {
		return contracts.PaymentProviderOverride{}, err
	}
	cleared := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		prev, found, err := getOverride(ctx, tx, tenantID)
		if err != nil || !found {
			return err
		}
		if err := deleteOverride(ctx, tx, tenantID, prev); err != nil {
			return err
		}
		cleared = true
		return s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.provider_override.cleared", "payments.provider_override", tenantID.String(),
			map[string]any{"providers": prev.Providers, "reason": prev.Reason, "set_by": prev.SetBy, "set_at": prev.SetAt},
			map[string]any{"reason": reason}))
	})
	if err != nil {
		return contracts.PaymentProviderOverride{}, err
	}
	if cleared {
		if err := s.syncLocalAccounts(ctx, tenantID); err != nil {
			s.d.Log.Warn("payments: provider account sync after clearing a provider override failed", "tenant_id", tenantID, "code", apperr.From(err).Code)
		}
	}
	return s.ProviderOverride(ctx, tenantID)
}
