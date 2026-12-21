package ops

// Payments and billing in the control plane (ADR-0021): the tenant's subscription (contracts.Billing), the payment
// providers of a tenant with their country-pack availability, enablement, readiness, mode and masked credential
// presence (contracts.Payments + the payments module's masked settings), and platform-wide billing counts and MRR
// in the overview. Both ports are resolved lazily: ops works without either module.

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

// billingScanLimit bounds the per-tenant scan of the overview's billing block when the billing port offers no
// platform-wide statistics (Complete is false beyond it).
const billingScanLimit = 2000

// tenantInvoicesLimit is how many of a workspace's latest invoices the tenant billing view lists.
const tenantInvoicesLimit = 25

// TenantBilling is GET /ops/v1/tenants/{tid}/billing.
type TenantBilling struct {
	TenantID       uuid.UUID                     `json:"tenant_id"`
	Subscription   contracts.SubscriptionSummary `json:"subscription"`
	Entitlements   contracts.Entitlements        `json:"entitlements"`
	InGoodStanding bool                          `json:"in_good_standing"`
	// Invoices are the workspace's latest invoices, newest first, with the ids billing's invoice actions take
	// (contracts.BillingInvoices, BUG-0453); null when billing cannot list them (the ops app then folds billing's invoice
	// events). InvoicesMore: older invoices exist beyond these.
	Invoices     []contracts.InvoiceSummary `json:"invoices"`
	InvoicesMore bool                       `json:"invoices_more,omitempty"`
}

// BillingOverview is the overview's billing block: subscriptions by status and monthly recurring revenue per
// currency (paid-up and dunning subscriptions; yearly prices / 12; trials and free plans are 0).
type BillingOverview struct {
	Subscriptions map[string]int   `json:"subscriptions"` // status → count (active, trialing, past_due, grace, suspended, cancelled, none)
	MRRMinor      map[string]int64 `json:"mrr_minor"`     // currency → minor units per month
	Source        string           `json:"source"`        // port_stats | per_tenant
	Scanned       int              `json:"tenants_scanned,omitempty"`
	Complete      bool             `json:"complete"`
}

// PaymentProviderView is one payment provider of a tenant in GET /ops/v1/integrations?tenant_id=.
type PaymentProviderView struct {
	contracts.PaymentProviderStatus
	CredentialsConfigured bool           `json:"credentials_configured"` // the merchant's own credentials are stored (masked below)
	Credentials           []MaskedSecret `json:"credentials"`
}

// billingStatser is an optional extension of contracts.Billing (requested from billing, ADR-0021 report): the
// platform-wide subscription counts and MRR billing already computes for its health. Without it ops scans tenants.
type billingStatser interface {
	Stats(ctx context.Context) (counts map[string]int, mrrMinor map[string]int64, err error)
}

func (s *service) tenantBilling(ctx context.Context, tenantID uuid.UUID, reason string) (TenantBilling, error) {
	if err := s.inReadTx(ctx, func(tx pgx.Tx) error { return s.requireTenant(ctx, tx, &tenantID) }); err != nil {
		return TenantBilling{}, err
	}
	b, err := ports.Get[contracts.Billing](s.d.Ports)
	if err != nil {
		return TenantBilling{}, apperr.Unavailable("billing_unavailable", "the billing module is not available")
	}
	sub, err := b.Subscription(ctx, tenantID)
	if err != nil {
		return TenantBilling{}, err
	}
	ent, err := b.Entitlements(ctx, tenantID)
	if err != nil {
		return TenantBilling{}, err
	}
	if ent.Modules == nil {
		ent.Modules = []string{}
	}
	out := TenantBilling{TenantID: tenantID, Subscription: sub, Entitlements: ent, InGoodStanding: sub.InGoodStanding()}
	if bi, ok := b.(contracts.BillingInvoices); ok {
		invs, more, err := bi.RecentInvoices(ctx, tenantID, tenantInvoicesLimit)
		if err != nil { // the subscription is still worth showing
			s.d.Log.Warn("ops: tenant invoices unavailable", "tenant", tenantID, "err", err)
		} else {
			if invs == nil {
				invs = []contracts.InvoiceSummary{}
			}
			out.Invoices, out.InvoicesMore = invs, more
		}
	}
	return out, s.viewedTenantData(ctx, tenantID, "billing", "", reason)
}

// billingOverview counts subscriptions and MRR through contracts.Billing (nil when billing is not registered).
func (s *service) billingOverview(ctx context.Context) (*BillingOverview, error) {
	b, err := ports.Get[contracts.Billing](s.d.Ports)
	if err != nil {
		return nil, nil
	}
	out := &BillingOverview{Subscriptions: map[string]int{}, MRRMinor: map[string]int64{}}
	if bs, ok := b.(billingStatser); ok {
		counts, mrr, err := bs.Stats(ctx)
		if err != nil {
			return nil, err
		}
		for k, v := range counts {
			out.Subscriptions[k] = v
		}
		for k, v := range mrr {
			out.MRRMinor[k] = v
		}
		out.Source, out.Complete = "port_stats", true
		return out, nil
	}
	out.Source, out.Complete = "per_tenant", true
	var after *tenantCursor
	for {
		rows, err := s.listTenants(ctx, "", "", after, 200)
		if err != nil {
			return nil, err
		}
		for _, t := range rows {
			if t.Status == tenancy.StatusArchived {
				continue
			}
			if out.Scanned >= billingScanLimit {
				out.Complete = false
				return out, nil
			}
			out.Scanned++
			sub, err := b.Subscription(ctx, t.ID)
			if err != nil {
				s.d.Log.Warn("ops: subscription unavailable for the overview", "tenant", t.ID, "err", err)
				out.Complete = false
				continue
			}
			out.Subscriptions[sub.Status]++
			if mrr, cur := monthlyRevenue(sub); mrr > 0 {
				out.MRRMinor[cur] += mrr
			}
		}
		if len(rows) < 200 {
			return out, nil
		}
		last := rows[len(rows)-1]
		after = &tenantCursor{At: last.CreatedAt, ID: last.ID}
	}
}

// monthlyRevenue is a subscription's contribution to MRR: its price per month while it is paid up or in dunning.
func monthlyRevenue(sub contracts.SubscriptionSummary) (int64, string) {
	switch sub.Status {
	case contracts.SubscriptionActive, contracts.SubscriptionPastDue, contracts.SubscriptionGrace:
	default:
		return 0, ""
	}
	amt, cur := sub.Amount.Minor, strings.ToUpper(orDefault(sub.Amount.Currency, sub.Currency))
	if sub.Interval == contracts.BillingYearly {
		amt /= 12
	}
	return amt, cur
}

// paymentsModuleID owns Flow B and the merchant's own payment credentials (ADR-0021). billing also declares the
// payment.* integrations, but with the Owletly team's platform accounts: those never belong to a tenant's providers.
const paymentsModuleID = "payments"

// paymentProviders lists a tenant's payment providers for the integrations view, with the masked presence of the
// credentials the payments module stores for each (only the payments module's integrations: the platform
// credentials billing holds for Flow A are listed under billing's own integrations, never as the merchant's).
func (s *service) paymentProviders(ctx context.Context, tenantID uuid.UUID, mods []ModuleIntegrations) []PaymentProviderView {
	pay, err := ports.Get[contracts.Payments](s.d.Ports)
	if err != nil {
		return nil
	}
	ps, err := pay.ListProviders(ctx, tenantID)
	if err != nil {
		s.d.Log.Warn("ops: payment providers unavailable", "tenant", tenantID, "err", err)
		return nil
	}
	out := make([]PaymentProviderView, 0, len(ps))
	for _, p := range ps {
		v := PaymentProviderView{PaymentProviderStatus: p, Credentials: []MaskedSecret{}}
		seen := map[string]bool{}
		for _, mi := range mods {
			if mi.ModuleID != paymentsModuleID {
				continue
			}
			for _, prov := range mi.Providers {
				if prov.Kind != "payment" || prov.Name != p.Name {
					continue
				}
				for _, c := range prov.Credentials {
					if !seen[c.Path] {
						seen[c.Path] = true
						v.Credentials = append(v.Credentials, c)
					}
				}
				v.CredentialsConfigured = v.CredentialsConfigured || prov.Configured
			}
		}
		out = append(out, v)
	}
	return out
}

// paymentProviderOverride is the operator's override of a tenant's payment providers for the integrations view (nil
// without payments or its optional contracts.PaymentProviderOverrides extension, or when it cannot be read: the
// providers above still show reason operator_override). BUG-0481.
func (s *service) paymentProviderOverride(ctx context.Context, tenantID uuid.UUID) *contracts.PaymentProviderOverride {
	pay, err := ports.Get[contracts.Payments](s.d.Ports)
	if err != nil {
		return nil
	}
	ext, ok := pay.(contracts.PaymentProviderOverrides)
	if !ok {
		return nil
	}
	ov, err := ext.ProviderOverride(ctx, tenantID)
	if err != nil {
		s.d.Log.Warn("ops: payment provider override unavailable", "tenant", tenantID, "err", err)
		return nil
	}
	return &ov
}

// paymentStates is the per-tenant matrix cell of the global integrations view: provider → "ready" or the reason it
// cannot take a payment (not_in_country_pack, disabled_for_tenant, credentials_missing, …).
func (s *service) paymentStates(ctx context.Context, tenantID uuid.UUID) map[string]string {
	pay, err := ports.Get[contracts.Payments](s.d.Ports)
	if err != nil {
		return nil
	}
	ps, err := pay.ListProviders(ctx, tenantID)
	if err != nil {
		return map[string]string{"error": "unavailable"}
	}
	out := map[string]string{}
	for _, p := range ps {
		switch {
		case p.Available && p.Enabled && p.Ready:
			out[p.Name] = "ready (" + p.Mode + ")"
		case p.Reason != "":
			out[p.Name] = p.Reason
		case !p.Available:
			out[p.Name] = contracts.PaymentReasonNotInPack
		default:
			out[p.Name] = "not_ready"
		}
	}
	return out
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

// --- HTTP ---------------------------------------------------------------------------------------------------

func (m *Module) tenantBilling(w http.ResponseWriter, r *http.Request) error {
	id, err := tenantID(r)
	if err != nil {
		return err
	}
	out, err := m.svc.tenantBilling(r.Context(), id, readReason(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}
