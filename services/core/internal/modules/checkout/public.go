package checkout

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/linktoken"
)

// Sample districts used to price the two delivery zones for the page (sales decides the real zone at
// quote and order time from its own inside_dhaka_districts setting; the page re-quotes per district).
const (
	insideSampleDistrict  = "Dhaka"
	outsideSampleDistrict = "Chattogram"
	maxVariantQuotes      = 24
)

// reqMeta is what the HTTP layer knows about the caller.
type reqMeta struct {
	IP        string
	UserAgent string
}

// ---------------------------------------------------------------------------------------------------
// Resolving a token
// ---------------------------------------------------------------------------------------------------

type resolveOpts struct {
	MarkOpen       bool
	Meta           reqMeta
	AllowSubmitted bool // return a used link instead of treating it as an error
	SkipGuard      bool // port callers: the calling module's own guard applies
	// UsedAfterExpiry lets a used link through after its token's lifetime (the public checkout endpoints: a used
	// link keeps leading to its order, module doc §3.1). The port keeps the contract: an expired token is an error.
	UsedAfterExpiry bool
}

type resolved struct {
	Link Link
	Cfg  Settings
}

// verifyToken checks signature and expiry. expired reports a correctly signed token whose lifetime is over: its
// link id and tenant are still authentic (the MAC covers them), so the row may be read to tell a used link, which
// keeps leading to its order, from a dead one. Every other failure is the opaque link_not_found.
func (s *service) verifyToken(token string) (p linktoken.Parsed, expired bool, err error) {
	p, err = s.sign.Verify(token, s.now())
	switch {
	case err == nil:
		return p, false, nil
	case errors.Is(err, linktoken.ErrExpired):
		return p, true, nil
	}
	return linktoken.Parsed{}, false, errLinkNotFound
}

// usedLinkUntil is how long a used link keeps answering after its token expired: as long as the tracking link
// issued at that moment lives (order_status_ttl_hours from the submission, capped like every lifetime).
func usedLinkUntil(l Link, cfg Settings) time.Time {
	at := l.ExpiresAt
	if l.SubmittedAt != nil {
		at = *l.SubmittedAt
	}
	return at.Add(cfg.ttlFor(PurposeOrderStatus, 0))
}

// resolve verifies a token, honours module enablement / kill switches for its tenant, loads the row (RLS
// scoped) and applies revocation / expiry. Opens are recorded here, in the same transaction.
func (s *service) resolve(ctx context.Context, token string, o resolveOpts) (resolved, error) {
	tp, tokenExpired, err := s.verifyToken(token)
	if err != nil {
		return resolved{}, err
	}
	if tokenExpired && !o.UsedAfterExpiry {
		return resolved{}, errLinkExpired
	}
	if !o.SkipGuard {
		if err := httpx.CheckModuleFor(ctx, tp.TenantID); err != nil {
			return resolved{}, err
		}
	}
	cfg, err := s.settings(ctx, tp.TenantID)
	if err != nil {
		return resolved{}, err
	}
	var l Link
	body := func(tx pgx.Tx) error {
		var err error
		if l, err = s.st.getLink(ctx, tx, tp.LinkID, false); err != nil {
			return err
		}
		// the token issued (its stored fingerprint), or the same link re-derived under a listed secret: a link shown
		// again after an OWLETLY_LINK_SECRET rotation carries the new secret's token (BUG-1001)
		if l.TenantID != tp.TenantID || !(linktoken.Matches(token, l.TokenHash) || s.sign.Derives(token, l.ID, l.TenantID, l.ExpiresAt)) {
			return errLinkNotFound
		}
		now := s.now()
		if tokenExpired && (l.State(now) != StateSubmitted || !now.Before(usedLinkUntil(l, cfg))) {
			return errLinkExpired // only a used link outlives its token, and only for a tracking link's lifetime
		}
		switch l.State(now) {
		case StateRevoked:
			return errLinkRevoked
		case StateExpired:
			return errLinkExpired
		case StateSubmitted:
			if !o.AllowSubmitted {
				return apperr.Conflict("link_used", "this link has already been used")
			}
		}
		if o.MarkOpen {
			first, err := s.st.markOpened(ctx, tx, l.ID, now, openThrottle)
			if err != nil {
				return err
			}
			if first {
				s.opens.WithLabelValues(l.Purpose).Inc()
				l.OpenedAt = &now
				return s.publish(ctx, tx, tp.TenantID, EventLinkOpened, l.ID, linkOpenedData{linkContext: contextOf(l), JTI: l.ID, eventPurpose: purposeOf(l.Purpose),
					Channel: string(l.Channel), OpenedAt: now, UserAgentClass: clientClass(o.Meta.UserAgent)})
			}
		}
		return nil
	}
	if o.MarkOpen {
		err = s.d.DB.InTenantTx(ctx, tp.TenantID, body)
	} else {
		err = s.d.DB.InTenantReadTx(ctx, tp.TenantID, body)
	}
	if err != nil {
		return resolved{}, err
	}
	return resolved{Link: l, Cfg: cfg}, nil
}

// hit counts one request against the hourly budget of a link for one client (security.md §9: "link jti + IP"). The
// budget is per client so that whoever else holds the link (forwarded, posted in a group) cannot burn it and lock the
// customer out of their own checkout; the platform's per-IP limit on /public/v1 bounds what one client can do across
// links. Fails open when the cache is down.
func (s *service) hit(ctx context.Context, what string, l Link, meta reqMeta, limit int) error {
	if limit <= 0 || s.d.Cache == nil {
		return nil
	}
	n, err := s.d.Cache.Incr(ctx, fmt.Sprintf("checkout:%s:%s:%s:%s", l.TenantID, l.ID, what, meta.IP), time.Hour)
	if err != nil {
		s.d.Log.Warn("checkout: rate counter unavailable; allowing request", "err", err)
		return nil
	}
	if n > int64(limit) {
		return apperr.RateLimited("too many attempts on this link; please try again later").WithMeta("retry_after", 3600)
	}
	return nil
}
