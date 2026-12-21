package shield

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// The shop's own content on the advance-fee page (BUG-0600, founders' default of 2026-12-18 for Q73). The page shield
// serves on checkout's advance link follows checkout's two rules for its shopper pages, asked through the Links port's
// optional ShopSite extension (contracts.ShopSite; without it neither applies):
//   - SSLCommerz's website review binds the page its card is offered on: the Bangladesh card contingency's card is
//     offered (and accepted by …/pay) only while the shop's details and policies are complete (checkout's setup
//     checklist), as on checkout's pay-first;
//   - when the shop publishes terms, refund or privacy policies, the payer ticks the unchecked box agreeing to them
//     before paying: the page records the consent with checkout first, and …/pay refuses without one naming the
//     versions published now (422 consent_required, with payment_url: the checkout page where the payer agrees).

// errAdvanceConsentRequired: the advance is paid only once its payer agreed to the shop's published policies, on the
// shop's payment page (checkout's advance-fee link, named by payment_url when this advance has one).
var errAdvanceConsentRequired = apperr.Unprocessable("consent_required",
	"agree to the shop's terms, refund and privacy policies on the shop's payment page (payment_url) before paying: "+
		"the page records it with POST /public/v1/checkout/links/{token}/consent")

// shopSite is checkout's view of the shop's pages, when the Links port provides it.
func (s *service) shopSite() (contracts.ShopSite, bool) {
	l, ok := s.links()
	if !ok {
		return nil, false
	}
	ss, ok := l.(contracts.ShopSite)
	return ss, ok
}

// withoutUnreadyCard drops SSLCommerz from the usable advance providers while the shop's pages lack what its website
// review lists; blocked reports that it did.
func (s *service) withoutUnreadyCard(ctx context.Context, tenantID uuid.UUID, usable []string) (_ []string, blocked bool) {
	if !slices.Contains(usable, countrypack.ProviderSSLCommerz) {
		return usable, false
	}
	ss, ok := s.shopSite()
	if !ok || ss.CardSiteReady(ctx, tenantID) {
		return usable, false
	}
	return slices.DeleteFunc(usable, func(p string) bool { return p == countrypack.ProviderSSLCommerz }), true
}

// requireAdvanceConsent refuses to start paying an order's advance while its payer has not agreed to the policies the
// shop publishes now. An advance that can no longer be paid answers 409 payment_closed, as it does without policies,
// never a consent that could not be used (BUG-0600 review). Otherwise the refusal names the page the payer agrees on.
func (s *service) requireAdvanceConsent(ctx context.Context, tenantID uuid.UUID, cfg Settings, adv AdvancePayment) error {
	ss, ok := s.shopSite()
	if !ok {
		return nil
	}
	required, given, err := ss.AdvanceConsent(ctx, tenantID, adv.OrderID)
	if err != nil {
		return err
	}
	if !required || given {
		return nil
	}
	if adv.Status != PayInitiated || !s.now().Before(adv.ExpiresAt) {
		return apperr.Conflict("payment_closed", "this advance payment is no longer open")
	}
	o, err := s.orderOf(ctx, tenantID, adv.OrderID)
	if err != nil {
		return err
	}
	if o.Status != contracts.StatusAdvanceRequired {
		return apperr.Conflict("payment_closed", "this order no longer needs an advance")
	}
	inc(s.met.advance, "consent_required")
	e := apperr.From(errAdvanceConsentRequired)
	if url := s.consentPage(ctx, tenantID, cfg, o, adv); url != "" {
		e = e.WithMeta("payment_url", url)
	}
	return e
}

// consentPage is the shop's payment page where the payer of adv agrees to its policies: the advance's checkout link.
// The consent is recorded only through a checkout link, so an advance sent on shield's own link (sa1.…: checkout could
// not issue one then) gets its checkout page now, kept on the advance like one issued with the request, and a caller
// holding shield's token (that link, or payments' return URL) is sent there (BUG-0600 review). "" while checkout still
// cannot issue it.
func (s *service) consentPage(ctx context.Context, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot, adv AdvancePayment) string {
	if adv.LinkJTI != nil && adv.LinkURL != nil {
		return *adv.LinkURL
	}
	var page string
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.advance(ctx, tx, adv.ID, true)
		if err != nil {
			return err
		}
		if cur.LinkJTI != nil && cur.LinkURL != nil { // issued meanwhile
			page = *cur.LinkURL
			return nil
		}
		if cur.Status != PayInitiated {
			return nil
		}
		url, jti := s.issueLink(ctx, tx, tenantID, cfg, o, cur)
		if jti == nil {
			return nil // shield's own link again: checkout still cannot issue one
		}
		cur.LinkURL, cur.LinkJTI = &url, jti
		if err := s.st.updateAdvance(ctx, tx, &cur, s.now()); err != nil {
			return err
		}
		page = url
		return nil
	})
	if err != nil {
		s.d.Log.Warn("shield: no checkout page for the advance's consent", "advance", adv.ID, "err", err)
		return ""
	}
	return page
}
