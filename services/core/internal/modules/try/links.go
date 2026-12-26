package try

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/linktoken"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// resolveTTL turns a requested lifetime (hours, nil = default) into a duration within the tenant's cap.
func resolveTTL(requested *int, cfg Settings) (time.Duration, error) {
	hours := cfg.ShareLinkTTLHours
	if requested != nil {
		hours = *requested
	}
	switch {
	case hours < 1:
		return 0, apperr.Invalid("invalid link", apperr.Field("ttl_hours", "out_of_range", "ttl_hours must be at least 1"))
	case hours > cfg.MaxShareLinkTTLHours:
		return 0, apperr.Invalid("invalid link", apperr.Field("ttl_hours", "out_of_range",
			fmt.Sprintf("ttl_hours must be at most %d for this workspace", cfg.MaxShareLinkTTLHours)))
	}
	return time.Duration(hours) * time.Hour, nil
}

// decorate fills the derived fields of a link; withSecret also re-derives the URL and token (bearer secrets,
// only for callers who may issue links, and only while the link still works).
func (s *service) decorate(l *ShareLink, tenantID uuid.UUID, cfg Settings, now time.Time, withSecret bool) {
	l.State = l.StateAt(now)
	if withSecret && l.State == LinkActive {
		l.Token = s.sign.Token(l.ID, tenantID, l.ExpiresAt.Truncate(time.Second))
		l.URL = s.linkURL(cfg, l.Token)
	}
}

// CreateShareLink issues a signed, expiring link to a product's try page. For a link bound to a contact an
// existing active link of the same product with at least half its life left is returned instead of minting a
// duplicate (created=false), so "send the viewer" is safe to press twice.
func (s *service) CreateShareLink(ctx context.Context, tenantID uuid.UUID, in ShareLinkInput, by string) (ShareLink, bool, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return ShareLink{}, false, err
	}
	var fes []apperr.FieldError
	if in.ProductID == uuid.Nil {
		fes = append(fes, apperr.Field("product_id", "required", "product_id is required"))
	}
	label := strings.TrimSpace(in.Label)
	if utf8.RuneCountInString(label) > maxLabelLen {
		fes = append(fes, apperr.Field("label", "too_long", fmt.Sprintf("label must be at most %d characters", maxLabelLen)))
	}
	channel := strings.TrimSpace(in.Channel)
	if channel == "" {
		channel = string(contracts.ChannelWeb)
	} else if !contracts.Channel(channel).Valid() {
		fes = append(fes, apperr.Field("channel", "invalid", "unknown channel"))
	}
	if in.ContactID != nil && *in.ContactID == uuid.Nil {
		fes = append(fes, apperr.Field("contact_id", "invalid", "contact_id is not valid"))
	}
	ttl, ttlErr := resolveTTL(in.TTLHours, cfg)
	if ttlErr != nil {
		var ae *apperr.Error
		if errors.As(ttlErr, &ae) {
			fes = append(fes, ae.Fields...)
		}
	}
	if len(fes) > 0 {
		return ShareLink{}, false, apperr.Invalid("invalid share link", fes...)
	}
	p, err := s.requireProduct(ctx, tenantID, in.ProductID, "product_id")
	if err != nil {
		return ShareLink{}, false, err
	}
	if !p.Active {
		return ShareLink{}, false, apperr.Unprocessable("product_unavailable", "this product is archived; customers cannot be sent to it")
	}
	contactID := in.ContactID
	if contactID != nil {
		if cp, err := ports.Get[contracts.Contacts](s.d.Ports); err == nil {
			c, err := cp.GetContact(ctx, tenantID, *contactID)
			if err != nil {
				if apperr.IsNotFound(err) {
					return ShareLink{}, false, apperr.Invalid("invalid share link", apperr.Field("contact_id", "not_found", "no such contact"))
				}
				return ShareLink{}, false, err
			}
			contactID = &c.ID // a merged duplicate resolves to the survivor
		}
	}

	now := s.now()
	var out ShareLink
	created := true
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if contactID != nil {
			l, ok, err := s.st.reusableLink(ctx, tx, in.ProductID, *contactID, now, ttl/2)
			if err != nil {
				return err
			}
			if ok {
				out, created = l, false
				return nil
			}
		}
		id := ids.New()
		expires := now.Add(ttl).Truncate(time.Second)
		token := s.sign.Token(id, tenantID, expires)
		l := ShareLink{ID: id, ProductID: in.ProductID, ContactID: contactID, TokenHash: linktoken.Hash(token), Label: label, Channel: channel,
			ExpiresAt: expires, CreatedBy: by, CreatedAt: now, UpdatedAt: now}
		if err := s.st.insertLink(ctx, tx, tenantID, l); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EventShareLinkCreated, id, shareLinkCreatedEvent{LinkID: id, ProductID: in.ProductID,
			ContactID: contactID, Channel: channel, ExpiresAt: expires}); err != nil {
			return err
		}
		if err := s.scheduleMaintenance(ctx, tx, tenantID); err != nil {
			return err
		}
		out = l
		return s.auditTx(ctx, tx, "try.share_link.create", "try.share_link", id, nil,
			map[string]any{"product_id": in.ProductID, "contact_id": contactID, "channel": channel, "expires_at": expires})
	})
	if err != nil {
		return ShareLink{}, false, err
	}
	if created {
		s.linksMade.WithLabelValues("created").Inc()
	} else {
		s.linksMade.WithLabelValues("reused").Inc()
	}
	s.decorate(&out, tenantID, cfg, now, true)
	return out, created, nil
}

// GetShareLink loads one link.
func (s *service) GetShareLink(ctx context.Context, tenantID, id uuid.UUID, withSecret bool) (ShareLink, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return ShareLink{}, err
	}
	var l ShareLink
	l, err = db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (ShareLink, error) { return s.st.getLink(ctx, tx, id, false) })
	if err != nil {
		return ShareLink{}, err
	}
	s.decorate(&l, tenantID, cfg, s.now(), withSecret)
	return l, nil
}

// ListShareLinks lists links newest first (fetch limit+1 for the next page).
func (s *service) ListShareLinks(ctx context.Context, tenantID uuid.UUID, f linkFilter, limit int, withSecret bool) ([]ShareLink, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	f.Now = now
	var out []ShareLink
	out, err = db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]ShareLink, error) { return s.st.listLinks(ctx, tx, f, limit) })
	for i := range out {
		s.decorate(&out[i], tenantID, cfg, now, withSecret)
	}
	return out, err
}

// RevokeShareLink stops a link from working (idempotent).
func (s *service) RevokeShareLink(ctx context.Context, tenantID, id uuid.UUID, reason string) (ShareLink, error) {
	reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(reason) > 200 {
		return ShareLink{}, apperr.Invalid("invalid revoke", apperr.Field("reason", "too_long", "reason must be at most 200 characters"))
	}
	if reason == "" {
		reason = "revoked by staff"
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return ShareLink{}, err
	}
	now := s.now()
	var l ShareLink
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if l, err = s.st.getLink(ctx, tx, id, true); err != nil {
			return err
		}
		if l.RevokedAt != nil {
			return nil
		}
		if err := s.st.revokeLink(ctx, tx, id, reason, now); err != nil {
			return err
		}
		l.RevokedAt, l.RevokedReason, l.UpdatedAt = &now, reason, now
		return s.auditTx(ctx, tx, "try.share_link.revoke", "try.share_link", id, map[string]any{"state": LinkActive}, map[string]any{"state": LinkRevoked, "reason": reason})
	})
	if err != nil {
		return ShareLink{}, err
	}
	s.decorate(&l, tenantID, cfg, now, false)
	return l, nil
}

// ------------------------------------------------------------------------------------------------
// maintenance chain
// ------------------------------------------------------------------------------------------------

// JobMaintenance is the per-tenant clean-up job. Business modules cannot enumerate tenants, so (like play's
// tick and sales' stale sweep) it is a self-rescheduling chain started by the first share link (or the seed).
const JobMaintenance = "try.maintenance"

// nextMaintenance is 03:00 Asia/Dhaka of the next calendar day (D-024): after the evening peak, before the morning one.
func nextMaintenance(now time.Time) time.Time {
	d := now.In(clock.Dhaka)
	next := time.Date(d.Year(), d.Month(), d.Day()+1, 3, 0, 0, 0, clock.Dhaka)
	return next.UTC()
}

// scheduleMaintenance enqueues the next clean-up for the tenant, unique per run date so repeated calls cost nothing.
func (s *service) scheduleMaintenance(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) error {
	at := nextMaintenance(s.now())
	tid := tenantID
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobMaintenance, TenantID: &tid, RunAt: at, Payload: jobs.MustJSON(map[string]any{}),
		UniqueKey: fmt.Sprintf("%s:%s:%s", JobMaintenance, tenantID, at.In(clock.Dhaka).Format("20060102"))})
	return err
}
