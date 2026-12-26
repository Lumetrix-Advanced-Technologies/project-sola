package checkout

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// linksPort implements contracts.Links for closer, live, shield and any other module that needs a signed
// public link. Every method resolves through the same service as the HTTP API. Callers may pass a ctx
// carrying their own tenant transaction (db.WithTx): the link then exists iff the caller commits.
type linksPort struct{ s *service }

var (
	_ contracts.Links          = linksPort{}
	_ contracts.MerchantBrand  = linksPort{}
	_ contracts.ShopSite       = linksPort{}
	_ contracts.ShopperNotices = linksPort{}
)

// IssueOrderLink creates (or, for one-link-per-subject purposes, re-uses) a link and returns its public
// URL and token. The token is a bearer secret: hand it to the customer, never log it.
func (p linksPort) IssueOrderLink(ctx context.Context, tenantID uuid.UUID, in contracts.LinkInput) (string, string, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil { // D-064: a killed module refuses mutating port calls
		return "", "", err
	}
	out, err := p.s.Issue(ctx, tenantID, in, issueOpts{})
	if err != nil {
		return "", "", err
	}
	return out.URL, out.Token, nil
}

// ResolveLink verifies a token for another module's public handler.
func (p linksPort) ResolveLink(ctx context.Context, token string) (contracts.LinkInfo, error) {
	r, err := p.s.resolve(ctx, token, resolveOpts{AllowSubmitted: true, SkipGuard: true})
	if err != nil {
		return contracts.LinkInfo{}, err
	}
	return r.Link.Info(), nil
}

// PublicMerchant is the seller header of the workspace's shopper pages, exactly as checkout's own page shows it
// (contracts.MerchantBrand, BUG-0625): the store's name (else the workspace's), its colour, and whether the "Powered by
// owletly" footer shows (on unless a paid plan turned it off, B-08). Read-only, so it answers while checkout is killed.
func (p linksPort) PublicMerchant(ctx context.Context, tenantID uuid.UUID) (contracts.PublicMerchant, error) {
	cfg, err := p.s.settings(ctx, tenantID)
	if err != nil {
		return contracts.PublicMerchant{}, err
	}
	return p.s.merchant(ctx, tenantID, cfg), nil
}

// CardSiteReady (contracts.ShopSite, BUG-0600): the shop's pages carry everything SSLCommerz's website review lists,
// the rule checkout's own pay-first applies to its card; shield's advance-fee page applies it too. Read-only.
func (p linksPort) CardSiteReady(ctx context.Context, tenantID uuid.UUID) bool {
	return p.s.cardSiteReady(ctx, tenantID)
}

// AdvanceConsent (contracts.ShopSite, BUG-0600): shield's pay refuses an advance whose payer has not agreed to the
// policies the shop publishes now. Read-only, so it answers while checkout is killed.
func (p linksPort) AdvanceConsent(ctx context.Context, tenantID, orderID uuid.UUID) (bool, bool, error) {
	return p.s.advanceConsent(ctx, tenantID, orderID)
}

// NoticeVersion (contracts.ShopperNotices, D-1686): the shopper fraud-check notice version the checkout page showed
// when the order was submitted ("" none). Read-only, so it answers while checkout is killed.
func (p linksPort) NoticeVersion(ctx context.Context, tenantID, orderID uuid.UUID) (string, error) {
	return p.s.noticeVersion(ctx, tenantID, orderID)
}

// DeviceKey (contracts.ShopperNotices, beta D6): the device pseudonym recorded with the order's checkout consent and
// the consent's time ("" none). Read-only, so it answers while checkout is killed.
func (p linksPort) DeviceKey(ctx context.Context, tenantID, orderID uuid.UUID) (string, time.Time, error) {
	return p.s.deviceKey(ctx, tenantID, orderID)
}

// RevokeLink invalidates one link (idempotent: unknown or already revoked links are a no-op).
func (p linksPort) RevokeLink(ctx context.Context, tenantID, linkID uuid.UUID, reason string) error {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return err
	}
	_, err := p.s.RevokeOne(ctx, tenantID, linkID, reason)
	if err != nil && (apperr.IsNotFound(err) || apperr.HasCode(err, "link_used")) {
		return nil
	}
	return err
}

// RevokeLinksFor invalidates every still-active link pointing at an order and/or a stock reservation.
func (p linksPort) RevokeLinksFor(ctx context.Context, tenantID uuid.UUID, ref contracts.LinkRef, reason string) (int, error) {
	if err := p.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return 0, err
	}
	rr, err := normRef("reservation_ref", ref.ReservationRef)
	if err != nil {
		return 0, err
	}
	f := refFilter{OrderID: ref.OrderID, ReservationRef: rr}
	if ref.Purpose != "" {
		if !ValidPurpose(ref.Purpose) {
			return 0, apperr.Invalid("invalid reference", apperr.Field("purpose", "invalid", "unknown link purpose"))
		}
		f.Purposes = []string{ref.Purpose}
	}
	return p.s.revokeByRef(ctx, tenantID, f, reason)
}
