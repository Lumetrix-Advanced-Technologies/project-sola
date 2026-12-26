package billing

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// The legal footer line (alpha plan CF-02; D-1675: Lumetrix is the sole owner and issuer; beta E15): "Owletly is a
// business name of <legal name>, ABN …" under everything published as Owletly — the owletly.com footer (apps/site) and
// the invoices Stripe issues on the international rail, through the customer's invoice_settings.footer set when the
// workspace's Stripe customer is created (lifecycle_stripe.go ensureCustomer; a Stripe invoice has Stripe's own PDF, mushak.go)
// and refreshed when the issuer setting changes (refreshLegalFooter: the line last sent is kept on the subscription,
// provider_invoice_footer; the sweep and every checkout compare it with the current line and update the customer whose
// line differs, so a customer created before the ABN was recorded prints it on its next invoice).
// The two templates are those of brand/legal-entity.json, the one file the site reads too
// (TestLegalFooterMatchesTheSharedFile holds them equal); the values come from the billing setting issuer (D-1697,
// operators enter them in ops), never from code.
const (
	legalFooterWithABN    = "Owletly is a business name of {legal_name}, ABN {abn}."
	legalFooterWithoutABN = "Owletly is a business name of {legal_name}."
)

// legalFooter is the line for the issuer as recorded: with the ABN once an operator entered it (D-1698), the legal name
// alone until then (an empty ABN is never printed). "" when no legal name is recorded at all.
func (s Settings) legalFooter() string {
	name := s.holderEntity()
	if name == "" {
		return ""
	}
	if abn := s.abn(); abn != "" {
		return strings.NewReplacer("{legal_name}", name, "{abn}", formatABN(abn)).Replace(legalFooterWithABN)
	}
	return strings.ReplaceAll(legalFooterWithoutABN, "{legal_name}", name)
}

// formatABN writes an 11-digit ABN the way the Australian Business Register prints it (12 345 678 901); any other
// length is printed as entered.
func formatABN(abn string) string {
	if len(abn) != 11 {
		return abn
	}
	return abn[:2] + " " + abn[2:5] + " " + abn[5:8] + " " + abn[8:]
}

// refreshLegalFooter sends the current legal line to the provider for the workspace's customer when it differs from
// the line last sent (Subscription.ProviderInvoiceFooter) and records what was sent. Nothing happens without a provider
// customer, without a recorded legal name (the provider's default footer stays) or when the line is unchanged. The
// provider call comes first: a line is recorded only once the provider holds it.
func (s *service) refreshLegalFooter(ctx context.Context, cfg Settings, sub Subscription, p payment.Provider) (Subscription, error) {
	footer := cfg.legalFooter()
	if sub.ProviderCustomerID == "" || footer == "" || sub.ProviderInvoiceFooter == footer {
		return sub, nil
	}
	if _, err := p.UpdateCustomer(ctx, payment.UpdateCustomerRequest{CustomerID: sub.ProviderCustomerID, InvoiceFooter: footer}); err != nil {
		return Subscription{}, err
	}
	var out Subscription
	err := s.transition(ctx, sub.TenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if prev.ProviderCustomerID != sub.ProviderCustomerID || prev.ProviderInvoiceFooter == footer {
			out = prev // another writer replaced the customer or sent the line meanwhile
			return nil
		}
		next := prev
		next.ProviderInvoiceFooter = footer
		out, err = t.save(prev, next)
		return err
	})
	return out, err
}

// sweepLegalFooter is the sweep step "legal_footer" (sweep.go processTenant; a candidate when the line last sent differs
// from the current one): the workspace's provider customer gets the current legal line. Provider-held customers are
// Stripe's on every rail (the Bangladesh card contingency creates its customer on Stripe too, contingency.go).
func (s *service) sweepLegalFooter(ctx context.Context, cfg Settings, tenantID uuid.UUID) (bool, error) {
	footer := cfg.legalFooter()
	if footer == "" {
		return false, nil
	}
	sub, err := s.read(ctx, tenantID)
	if err != nil {
		if apperr.From(err).Kind == apperr.KindNotFound {
			return false, nil
		}
		return false, err
	}
	if sub.ProviderCustomerID == "" || sub.ProviderInvoiceFooter == footer {
		return false, nil
	}
	p, err := s.provider(ctx, cfg, payment.NameStripe)
	if err != nil {
		return false, err
	}
	if _, err := s.refreshLegalFooter(ctx, cfg, sub, p); err != nil {
		return false, err
	}
	return true, nil
}
