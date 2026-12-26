package checkout

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// --- the shopper side ----------------------------------------------------------------------------------------------

// PublicPolicy answers GET /public/v1/checkout/links/{token}/policies/{kind}: the policy's current text for whoever
// holds a live (or used) link of the shop.
func (s *service) PublicPolicy(ctx context.Context, token, kind string) (PublicPolicy, error) {
	r, err := s.resolve(ctx, token, resolveOpts{AllowSubmitted: true, UsedAfterExpiry: true})
	if err != nil {
		return PublicPolicy{}, err
	}
	errNone := apperr.NotFound("policy", kind)
	errNone.Code = "policy_not_found"
	if !slices.Contains(PolicyKinds, kind) {
		return PublicPolicy{}, errNone
	}
	var p ShopPolicy
	var found bool
	err = s.d.DB.InTenantReadTx(ctx, r.Link.TenantID, func(tx pgx.Tx) error {
		ps, err := s.st.currentPolicies(ctx, tx)
		for _, x := range ps {
			if x.Kind == kind {
				p, found = x, true
			}
		}
		return err
	})
	if err != nil {
		return PublicPolicy{}, err
	}
	if !found {
		return PublicPolicy{}, errNone
	}
	return PublicPolicy{Kind: p.Kind, Version: p.Version, Body: p.Body, PublishedAt: p.PublishedAt}, nil
}

// errConsentRequired is the submit's field error when the shopper pays online without agreeing to the shop's
// published terms, refund and privacy policies.
func errConsentRequired() error {
	return apperr.Invalid("agree to the shop's policies to pay online",
		apperr.Field("accept_terms", "required", "tick the box to agree to the shop's terms, refund and privacy policies before paying online"))
}

// errPoliciesChanged: the versions the shopper agreed to (accepted_policies, what the page showed) are not the ones the
// shop publishes now (one edited, withdrawn or added since the page was opened). Nothing is recorded: the page shows the
// current policies (meta policies) and asks again, so a consent always names the text the shopper was offered.
func errPoliciesChanged(now []PolicyVersion) error {
	return apperr.Conflict("policies_changed", "the shop's terms, refund or privacy policy changed since this page was opened: "+
		"show them again and ask the shopper to tick the box again (accepted_policies must name the versions published now)").WithMeta("policies", now)
}

// sameConsent reports whether the versions a page showed are the ones published now (in any order).
func sameConsent(shown, now []PolicyVersion) bool {
	if len(shown) != len(now) {
		return false
	}
	for _, p := range now {
		if !slices.Contains(shown, p) {
			return false
		}
	}
	return true
}

// RecordAdvanceConsent answers POST /public/v1/checkout/links/{token}/consent: the shopper on an advance-fee page agreed
// to the shop's policies before paying (the page calls it before shield's pay, which refuses without it:
// AdvanceConsent). recorded is false when the shop published none (there is no checkbox then).
func (s *service) RecordAdvanceConsent(ctx context.Context, token string, in ConsentRequest, meta reqMeta) (map[string]any, error) {
	r, err := s.resolve(ctx, token, resolveOpts{Meta: meta})
	if err != nil {
		return nil, err
	}
	l := r.Link
	if l.Purpose != PurposeAdvanceFee {
		return nil, apperr.Unprocessable("link_purpose_mismatch", "consent is recorded here only for an advance payment; a checkout records it with the order")
	}
	if err := s.hit(ctx, "consent", l, meta, r.Cfg.SubmitAttemptsPerHour); err != nil {
		return nil, err
	}
	if !in.AcceptTerms {
		return nil, errConsentRequired()
	}
	site, err := s.loadSite(ctx, l.TenantID)
	if err != nil {
		return nil, err
	}
	agreed := site.consent()
	if len(agreed) == 0 {
		return map[string]any{"recorded": false, "policies": agreed}, nil
	}
	if !sameConsent(in.AcceptedPolicies, agreed) {
		return nil, errPoliciesChanged(agreed)
	}
	c := Consent{ID: ids.New(), LinkID: l.ID, OrderID: l.OrderID, Context: ConsentAdvance, Policies: agreed, IP: meta.IP,
		NetworkNoticeVersion: shownNotice(in.NetworkNoticeVersion), UserAgent: truncateRunes(meta.UserAgent, maxUserAgent), CreatedAt: s.now()}
	if err := s.d.DB.InTenantTx(ctx, l.TenantID, func(tx pgx.Tx) error { return s.st.insertConsent(ctx, tx, l.TenantID, c) }); err != nil {
		return nil, err
	}
	return map[string]any{"recorded": true, "policies": agreed, "consented_at": c.CreatedAt}, nil
}

// shownNotice is the shopper fraud-check notice version a page says it showed, when it is one the pages have shown
// (contracts.KnownShopperNotice); "" otherwise, so a consent never names a text that does not exist (D-1686).
func shownNotice(v string) string {
	if v = strings.TrimSpace(v); contracts.KnownShopperNotice(v) {
		return v
	}
	return ""
}

// noticeVersion (contracts.ShopperNotices): the notice version the checkout page showed when the order was submitted,
// from the order's checkout consent ("" when it has none naming one: an order not taken on a page that showed it).
func (s *service) noticeVersion(ctx context.Context, tenantID, orderID uuid.UUID) (string, error) {
	var v string
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT network_notice_version FROM checkout.consents
			WHERE order_id=$1 AND context=$2 AND network_notice_version <> '' ORDER BY created_at, id LIMIT 1`, orderID, ConsentCheckout).Scan(&v)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return v, err
}

// advanceConsent (contracts.ShopSite): whether the payer of an order's advance must agree to the shop's published
// consent policies first, and whether a consent on the advance page names exactly the versions published now.
func (s *service) advanceConsent(ctx context.Context, tenantID, orderID uuid.UUID) (required, given bool, err error) {
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		ps, err := s.st.currentPolicies(ctx, tx)
		if err != nil {
			return err
		}
		now := shopSite{Policies: policiesByKind(ps)}.consent()
		if required = len(now) > 0; !required {
			return nil
		}
		given, err = s.st.hasConsent(ctx, tx, orderID, ConsentAdvance, now)
		return err
	})
	return required, given, err
}

func policiesByKind(ps []ShopPolicy) map[string]ShopPolicy {
	out := make(map[string]ShopPolicy, len(ps))
	for _, p := range ps {
		out[p.Kind] = p
	}
	return out
}
