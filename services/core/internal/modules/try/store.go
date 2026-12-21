package try

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// store is the SQL layer: every method takes the caller's tenant transaction (forced RLS scopes every row to
// the tenant), uses parameterised statements only and never calls now(): times come from the service.
type store struct{}

// pageKey is the keyset cursor of every newest-first list.
type pageKey struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

// ------------------------------------------------------------------------------------------------
// assets
// ------------------------------------------------------------------------------------------------

const assetCols = `a.id, a.product_id, a.kind, a.name, a.url, a.poster_url, a.metadata, a.status, a.status_reason,
	a.size_bytes, a.content_type, a.position, a.checked_at, a.version, a.created_by, a.created_at, a.updated_at`

func scanAsset(r pgx.Row) (Asset, error) {
	var a Asset
	var meta []byte
	if err := r.Scan(&a.ID, &a.ProductID, &a.Kind, &a.Name, &a.URL, &a.PosterURL, &meta, &a.Status, &a.StatusReason,
		&a.SizeBytes, &a.ContentType, &a.Position, &a.CheckedAt, &a.Version, &a.CreatedBy, &a.CreatedAt, &a.UpdatedAt); err != nil {
		return Asset{}, err
	}
	if len(meta) > 0 {
		if err := json.Unmarshal(meta, &a.Metadata); err != nil {
			return Asset{}, err
		}
	}
	return a, nil
}

func (store) insertAsset(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a Asset) error {
	meta, err := json.Marshal(a.Metadata)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO try.assets
		(id, tenant_id, product_id, kind, name, url, poster_url, metadata, status, status_reason, size_bytes,
		 content_type, position, checked_at, created_by, version, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)`,
		a.ID, tenantID, a.ProductID, a.Kind, a.Name, a.URL, a.PosterURL, meta, a.Status, a.StatusReason, a.SizeBytes,
		a.ContentType, a.Position, a.CheckedAt, a.CreatedBy, a.Version, a.CreatedAt, a.UpdatedAt)
	return err
}

// insertAssetIfMissing is the seeder's insert: a re-run leaves existing rows (and the demo's later edits) alone.
func (store) insertAssetIfMissing(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a Asset) error {
	meta, err := json.Marshal(a.Metadata)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO try.assets
		(id, tenant_id, product_id, kind, name, url, poster_url, metadata, status, status_reason, size_bytes,
		 content_type, position, checked_at, created_by, version, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
		ON CONFLICT DO NOTHING`,
		a.ID, tenantID, a.ProductID, a.Kind, a.Name, a.URL, a.PosterURL, meta, a.Status, a.StatusReason, a.SizeBytes,
		a.ContentType, a.Position, a.CheckedAt, a.CreatedBy, a.Version, a.CreatedAt, a.UpdatedAt)
	return err
}

func (store) getAsset(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Asset, error) {
	q := `SELECT ` + assetCols + ` FROM try.assets a WHERE a.id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	a, err := scanAsset(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Asset{}, apperr.NotFound("asset", id)
	}
	return a, err
}

type assetFilter struct {
	ProductID *uuid.UUID
	Kind      string
	Status    string
	After     *pageKey
}

func (store) listAssets(ctx context.Context, tx pgx.Tx, f assetFilter, limit int) ([]Asset, error) {
	var after *time.Time
	var afterID *uuid.UUID
	if f.After != nil {
		after, afterID = &f.After.At, &f.After.ID
	}
	rows, err := tx.Query(ctx, `SELECT `+assetCols+` FROM try.assets a
		WHERE ($1::uuid IS NULL OR a.product_id = $1)
		  AND ($2 = '' OR a.kind = $2)
		  AND ($3 = '' OR a.status = $3)
		  AND ($4::timestamptz IS NULL OR (a.created_at, a.id) < ($4, $5))
		ORDER BY a.created_at DESC, a.id DESC LIMIT $6`,
		f.ProductID, f.Kind, f.Status, after, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Asset
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// readyAssets are what a customer sees: the product's ready assets in display order.
func (store) readyAssets(ctx context.Context, tx pgx.Tx, productID uuid.UUID) ([]Asset, error) {
	rows, err := tx.Query(ctx, `SELECT `+assetCols+` FROM try.assets a
		WHERE a.product_id = $1 AND a.status = 'ready'
		ORDER BY a.position, a.created_at, a.id LIMIT 100`, productID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Asset
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// productAssetStats returns how many assets a product has and the next free display position.
func (store) productAssetStats(ctx context.Context, tx pgx.Tx, productID uuid.UUID) (count, nextPosition int, err error) {
	err = tx.QueryRow(ctx, `SELECT count(*), COALESCE(max(position) + 1, 0) FROM try.assets WHERE product_id = $1`,
		productID).Scan(&count, &nextPosition)
	return
}

// updateAssetDef writes the editable definition and bumps the version. resetProbe puts the asset back to
// "processing" (or "ready" when probing is off, which the caller decides through a.Status).
func (store) updateAssetDef(ctx context.Context, tx pgx.Tx, a Asset) error {
	meta, err := json.Marshal(a.Metadata)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE try.assets SET name=$2, url=$3, poster_url=$4, metadata=$5, position=$6, status=$7,
		status_reason=$8, size_bytes=$9, content_type=$10, checked_at=$11, version=version+1, updated_at=$12 WHERE id=$1`,
		a.ID, a.Name, a.URL, a.PosterURL, meta, a.Position, a.Status, a.StatusReason, a.SizeBytes, a.ContentType, a.CheckedAt, a.UpdatedAt)
	return err
}

// setAssetProbe records a probe verdict, but only when the asset has not been edited since the probe started
// (version guard): a stale verdict about an old URL must never mark the new URL ready.
func (store) setAssetProbe(ctx context.Context, tx pgx.Tx, id uuid.UUID, version int, status, reason string,
	size *int64, contentType string, at time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE try.assets SET status=$3, status_reason=$4, size_bytes=$5, content_type=$6,
		checked_at=$7, updated_at=$7 WHERE id=$1 AND version=$2`, id, version, status, reason, size, contentType, at)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (store) deleteAsset(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM try.assets WHERE id = $1`, id)
	return tag.RowsAffected() == 1, err
}

// assetIDsForValidation lists the assets a validation sweep should (re)check.
func (store) assetIDsForValidation(ctx context.Context, tx pgx.Tx, productID *uuid.UUID, statuses []string, limit int) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT a.id FROM try.assets a
		WHERE ($1::uuid IS NULL OR a.product_id = $1) AND a.status = ANY($2)
		ORDER BY a.checked_at NULLS FIRST, a.created_at, a.id LIMIT $3`, productID, statuses, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ------------------------------------------------------------------------------------------------
// share links
// ------------------------------------------------------------------------------------------------

const linkCols = `l.id, l.product_id, l.contact_id, l.token_hash, l.label, l.channel, l.expires_at, l.revoked_at,
	l.revoked_reason, l.opened_at, l.last_viewed_at, l.views_count, l.created_by, l.created_at, l.updated_at`

func scanLink(r pgx.Row) (ShareLink, error) {
	var l ShareLink
	err := r.Scan(&l.ID, &l.ProductID, &l.ContactID, &l.TokenHash, &l.Label, &l.Channel, &l.ExpiresAt, &l.RevokedAt,
		&l.RevokedReason, &l.OpenedAt, &l.LastViewedAt, &l.ViewsCount, &l.CreatedBy, &l.CreatedAt, &l.UpdatedAt)
	return l, err
}

func (store) insertLink(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, l ShareLink) error {
	_, err := tx.Exec(ctx, `INSERT INTO try.share_links
		(id, tenant_id, product_id, contact_id, token_hash, label, channel, expires_at, revoked_at, revoked_reason,
		 opened_at, last_viewed_at, views_count, created_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
		ON CONFLICT DO NOTHING`,
		l.ID, tenantID, l.ProductID, l.ContactID, l.TokenHash, l.Label, l.Channel, l.ExpiresAt, l.RevokedAt, l.RevokedReason,
		l.OpenedAt, l.LastViewedAt, l.ViewsCount, l.CreatedBy, l.CreatedAt, l.UpdatedAt)
	return err
}

func (store) getLink(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (ShareLink, error) {
	q := `SELECT ` + linkCols + ` FROM try.share_links l WHERE l.id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	l, err := scanLink(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return ShareLink{}, apperr.NotFound("share link", id)
	}
	return l, err
}

type linkFilter struct {
	ProductID *uuid.UUID
	ContactID *uuid.UUID
	State     string // active | expired | revoked | "" (all)
	Now       time.Time
	After     *pageKey
}

func (store) listLinks(ctx context.Context, tx pgx.Tx, f linkFilter, limit int) ([]ShareLink, error) {
	var after *time.Time
	var afterID *uuid.UUID
	if f.After != nil {
		after, afterID = &f.After.At, &f.After.ID
	}
	rows, err := tx.Query(ctx, `SELECT `+linkCols+` FROM try.share_links l
		WHERE ($1::uuid IS NULL OR l.product_id = $1)
		  AND ($2::uuid IS NULL OR l.contact_id = $2)
		  AND ($3 = '' OR ($3 = 'revoked' AND l.revoked_at IS NOT NULL)
		       OR ($3 = 'expired' AND l.revoked_at IS NULL AND l.expires_at <= $4)
		       OR ($3 = 'active' AND l.revoked_at IS NULL AND l.expires_at > $4))
		  AND ($5::timestamptz IS NULL OR (l.created_at, l.id) < ($5, $6))
		ORDER BY l.created_at DESC, l.id DESC LIMIT $7`,
		f.ProductID, f.ContactID, f.State, f.Now, after, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShareLink
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// reusableLink returns an active link of the product for the contact with at least minLeft of its life left
// (the newest one), so a second "send the viewer" does not mint a duplicate.
func (store) reusableLink(ctx context.Context, tx pgx.Tx, productID, contactID uuid.UUID, now time.Time, minLeft time.Duration) (ShareLink, bool, error) {
	l, err := scanLink(tx.QueryRow(ctx, `SELECT `+linkCols+` FROM try.share_links l
		WHERE l.product_id = $1 AND l.contact_id = $2 AND l.revoked_at IS NULL AND l.expires_at > $3
		ORDER BY l.created_at DESC, l.id DESC LIMIT 1 FOR UPDATE`, productID, contactID, now.Add(minLeft)))
	if errors.Is(err, pgx.ErrNoRows) {
		return ShareLink{}, false, nil
	}
	return l, err == nil, err
}

func (store) revokeLink(ctx context.Context, tx pgx.Tx, id uuid.UUID, reason string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE try.share_links SET revoked_at = $2, revoked_reason = $3, updated_at = $2
		WHERE id = $1 AND revoked_at IS NULL`, id, now, reason)
	return err
}

// revokeByProduct revokes every still-working link of a product (the product was archived).
func (store) revokeByProduct(ctx context.Context, tx pgx.Tx, productID uuid.UUID, reason string, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE try.share_links SET revoked_at = $2, revoked_reason = $3, updated_at = $2
		WHERE product_id = $1 AND revoked_at IS NULL AND expires_at > $2`, productID, now, reason)
	return tag.RowsAffected(), err
}

// markLinkViewed stamps the first open and counts a new visit.
func (store) markLinkViewed(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE try.share_links SET opened_at = COALESCE(opened_at, $2), last_viewed_at = $2,
		views_count = views_count + 1, updated_at = $2 WHERE id = $1`, id, now)
	return err
}

func (store) repointContact(ctx context.Context, tx pgx.Tx, from []uuid.UUID, to uuid.UUID, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE try.share_links SET contact_id = $2, updated_at = $3 WHERE contact_id = ANY($1)`, from, to, now)
	return tag.RowsAffected(), err
}

// eraseContact removes a data subject from their links: the link stops working, the contact reference and
// the free-text label (which may name them) are cleared.
func (store) eraseContact(ctx context.Context, tx pgx.Tx, contactID uuid.UUID, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE try.share_links SET contact_id = NULL, label = '',
		revoked_reason = CASE WHEN revoked_at IS NULL THEN 'contact_erased' ELSE revoked_reason END,
		revoked_at = COALESCE(revoked_at, $2), updated_at = $2 WHERE contact_id = $1`, contactID, now)
	return tag.RowsAffected(), err
}

// purgeLinks deletes links that stopped working before cutoff (expired or revoked). dryRun only counts.
func (store) purgeLinks(ctx context.Context, tx pgx.Tx, cutoff time.Time, dryRun bool) (int64, error) {
	if dryRun {
		var n int64
		err := tx.QueryRow(ctx, `SELECT count(*) FROM try.share_links
			WHERE (revoked_at IS NOT NULL AND revoked_at < $1) OR (revoked_at IS NULL AND expires_at < $1)`, cutoff).Scan(&n)
		return n, err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM try.share_links
		WHERE (revoked_at IS NOT NULL AND revoked_at < $1) OR (revoked_at IS NULL AND expires_at < $1)`, cutoff)
	return tag.RowsAffected(), err
}

func (store) purgeSessions(ctx context.Context, tx pgx.Tx, cutoff time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM try.sessions WHERE started_at < $1`, cutoff)
	return tag.RowsAffected(), err
}

// maintenancePending reports whether the tenant still has rows the clean-up chain should keep watching.
func (store) maintenancePending(ctx context.Context, tx pgx.Tx) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM try.share_links) OR EXISTS (SELECT 1 FROM try.sessions)`).Scan(&exists)
	return exists, err
}

// ------------------------------------------------------------------------------------------------
// sessions
// ------------------------------------------------------------------------------------------------

const sessionCols = `s.id, s.link_id, s.product_id, s.started_at, s.last_event_at, s.duration_ms, s.ar_launched,
	s.ar_launches, s.rotations, s.cta_clicked, s.cta_clicks, s.converted, s.converted_at, s.device, s.os`

func scanSession(r pgx.Row) (Session, error) {
	var s Session
	err := r.Scan(&s.ID, &s.LinkID, &s.ProductID, &s.StartedAt, &s.LastEventAt, &s.DurationMS, &s.ARLaunched,
		&s.ARLaunches, &s.Rotations, &s.CTAClicked, &s.CTAClicks, &s.Converted, &s.ConvertedAt, &s.Device, &s.OS)
	return s, err
}

func (store) insertSession(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, s Session) error {
	_, err := tx.Exec(ctx, `INSERT INTO try.sessions
		(id, tenant_id, link_id, product_id, started_at, last_event_at, duration_ms, ar_launched, ar_launches, rotations,
		 cta_clicked, cta_clicks, converted, converted_at, device, os)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
		ON CONFLICT DO NOTHING`,
		s.ID, tenantID, s.LinkID, s.ProductID, s.StartedAt, s.LastEventAt, s.DurationMS, s.ARLaunched, s.ARLaunches, s.Rotations,
		s.CTAClicked, s.CTAClicks, s.Converted, s.ConvertedAt, s.Device, s.OS)
	return err
}

// getSessionOfLink loads a session that must belong to the link (a forged id of another link is "not found").
func (store) getSessionOfLink(ctx context.Context, tx pgx.Tx, id, linkID uuid.UUID, forUpdate bool) (Session, error) {
	q := `SELECT ` + sessionCols + ` FROM try.sessions s WHERE s.id = $1 AND s.link_id = $2`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	s, err := scanSession(tx.QueryRow(ctx, q, id, linkID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, apperr.NotFound("session", id)
	}
	return s, err
}

// latestSession returns the link's newest session whose last event is at or after since.
func (store) latestSession(ctx context.Context, tx pgx.Tx, linkID uuid.UUID, since time.Time) (Session, bool, error) {
	s, err := scanSession(tx.QueryRow(ctx, `SELECT `+sessionCols+` FROM try.sessions s
		WHERE s.link_id = $1 AND s.last_event_at >= $2 ORDER BY s.started_at DESC, s.id DESC LIMIT 1 FOR UPDATE`, linkID, since))
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, false, nil
	}
	return s, err == nil, err
}

func (store) saveSession(ctx context.Context, tx pgx.Tx, s Session) error {
	_, err := tx.Exec(ctx, `UPDATE try.sessions SET last_event_at=$2, duration_ms=$3, ar_launched=$4, ar_launches=$5,
		rotations=$6, cta_clicked=$7, cta_clicks=$8 WHERE id=$1`,
		s.ID, s.LastEventAt, s.DurationMS, s.ARLaunched, s.ARLaunches, s.Rotations, s.CTAClicked, s.CTAClicks)
	return err
}

// conversionCandidate finds the session an order belongs to: the named one when the cart link carried it,
// otherwise the link's latest session that clicked the CTA and has not converted yet. FOR UPDATE serialises
// two completions racing for the same session.
func (store) conversionCandidate(ctx context.Context, tx pgx.Tx, linkID uuid.UUID, sessionID *uuid.UUID) (Session, bool, error) {
	var row pgx.Row
	if sessionID != nil {
		row = tx.QueryRow(ctx, `SELECT `+sessionCols+` FROM try.sessions s WHERE s.id = $1 AND s.link_id = $2 AND NOT s.converted FOR UPDATE`,
			*sessionID, linkID)
	} else {
		row = tx.QueryRow(ctx, `SELECT `+sessionCols+` FROM try.sessions s
			WHERE s.link_id = $1 AND s.cta_clicked AND NOT s.converted ORDER BY s.started_at DESC, s.id DESC LIMIT 1 FOR UPDATE`, linkID)
	}
	s, err := scanSession(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, false, nil
	}
	return s, err == nil, err
}

func (store) markConverted(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE try.sessions SET converted = true, converted_at = $2 WHERE id = $1 AND NOT converted`, id, at)
	return err
}

type sessionFilter struct {
	ProductID *uuid.UUID
	LinkID    *uuid.UUID
	Device    string
	Converted *bool
	After     *pageKey
}

func (store) listSessions(ctx context.Context, tx pgx.Tx, f sessionFilter, limit int) ([]Session, error) {
	var after *time.Time
	var afterID *uuid.UUID
	if f.After != nil {
		after, afterID = &f.After.At, &f.After.ID
	}
	rows, err := tx.Query(ctx, `SELECT `+sessionCols+`, l.contact_id FROM try.sessions s
		LEFT JOIN try.share_links l ON l.id = s.link_id
		WHERE ($1::uuid IS NULL OR s.product_id = $1)
		  AND ($2::uuid IS NULL OR s.link_id = $2)
		  AND ($3 = '' OR s.device = $3)
		  AND ($4::boolean IS NULL OR s.converted = $4)
		  AND ($5::timestamptz IS NULL OR (s.started_at, s.id) < ($5, $6))
		ORDER BY s.started_at DESC, s.id DESC LIMIT $7`,
		f.ProductID, f.LinkID, f.Device, f.Converted, after, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var s Session
		if err := rows.Scan(&s.ID, &s.LinkID, &s.ProductID, &s.StartedAt, &s.LastEventAt, &s.DurationMS, &s.ARLaunched,
			&s.ARLaunches, &s.Rotations, &s.CTAClicked, &s.CTAClicks, &s.Converted, &s.ConvertedAt, &s.Device, &s.OS, &s.ContactID); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ------------------------------------------------------------------------------------------------
// analytics
// ------------------------------------------------------------------------------------------------

// Counts is the funnel of a group of sessions. Visits are sessions; AR and CTA are counted both per session
// (how many visits did it: the basis of the rates) and in total (how many times).
type Counts struct {
	Views         int64 `json:"views"`
	Links         int64 `json:"links"`
	ARSessions    int64 `json:"ar_sessions"`
	ARLaunches    int64 `json:"ar_launches"`
	CTASessions   int64 `json:"cta_sessions"`
	CTAClicks     int64 `json:"cta_clicks"`
	Conversions   int64 `json:"conversions"`
	AvgDurationMS int64 `json:"avg_duration_ms"`
}

const countsSQL = `count(*), count(DISTINCT link_id), count(*) FILTER (WHERE ar_launched), COALESCE(sum(ar_launches), 0),
	count(*) FILTER (WHERE cta_clicked), COALESCE(sum(cta_clicks), 0), count(*) FILTER (WHERE converted),
	COALESCE(avg(duration_ms), 0)::bigint`

func scanCounts(r pgx.Row, extra ...any) (Counts, error) {
	var c Counts
	dst := append(extra, &c.Views, &c.Links, &c.ARSessions, &c.ARLaunches, &c.CTASessions, &c.CTAClicks, &c.Conversions, &c.AvgDurationMS)
	return c, r.Scan(dst...)
}

func (store) totals(ctx context.Context, tx pgx.Tx, from, to time.Time, productID *uuid.UUID) (Counts, error) {
	return scanCounts(tx.QueryRow(ctx, `SELECT `+countsSQL+` FROM try.sessions
		WHERE started_at >= $1 AND started_at < $2 AND ($3::uuid IS NULL OR product_id = $3)`, from, to, productID))
}

type productCounts struct {
	ProductID uuid.UUID
	Counts
}

func (store) byProduct(ctx context.Context, tx pgx.Tx, from, to time.Time, productID *uuid.UUID, limit int) ([]productCounts, error) {
	rows, err := tx.Query(ctx, `SELECT product_id, `+countsSQL+` FROM try.sessions
		WHERE started_at >= $1 AND started_at < $2 AND ($3::uuid IS NULL OR product_id = $3)
		GROUP BY product_id ORDER BY count(*) DESC, product_id LIMIT $4`, from, to, productID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []productCounts
	for rows.Next() {
		var p productCounts
		c, err := scanCounts(rows, &p.ProductID)
		if err != nil {
			return nil, err
		}
		p.Counts = c
		out = append(out, p)
	}
	return out, rows.Err()
}

type dayCounts struct {
	Day string
	Counts
}

// byDay groups by the calendar day of zone, the workspace's (D-024, BUG-1043).
func (store) byDay(ctx context.Context, tx pgx.Tx, from, to time.Time, productID *uuid.UUID, zone string) ([]dayCounts, error) {
	rows, err := tx.Query(ctx, `SELECT (started_at AT TIME ZONE $4::text)::date, `+countsSQL+` FROM try.sessions
		WHERE started_at >= $1 AND started_at < $2 AND ($3::uuid IS NULL OR product_id = $3)
		GROUP BY 1 ORDER BY 1`, from, to, productID, zone)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []dayCounts
	for rows.Next() {
		var day time.Time
		c, err := scanCounts(rows, &day)
		if err != nil {
			return nil, err
		}
		out = append(out, dayCounts{Day: day.Format("2006-01-02"), Counts: c})
	}
	return out, rows.Err()
}

type groupCounts struct {
	Key string
	Counts
}

// byColumn groups by device or os (column is one of two literals, never user input).
func (store) byColumn(ctx context.Context, tx pgx.Tx, column string, from, to time.Time, productID *uuid.UUID) ([]groupCounts, error) {
	if column != "device" && column != "os" {
		return nil, errors.New("try: invalid group column")
	}
	rows, err := tx.Query(ctx, `SELECT `+column+`, `+countsSQL+` FROM try.sessions
		WHERE started_at >= $1 AND started_at < $2 AND ($3::uuid IS NULL OR product_id = $3)
		GROUP BY 1 ORDER BY count(*) DESC, 1`, from, to, productID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []groupCounts
	for rows.Next() {
		var g groupCounts
		c, err := scanCounts(rows, &g.Key)
		if err != nil {
			return nil, err
		}
		g.Counts = c
		out = append(out, g)
	}
	return out, rows.Err()
}

// renewLink puts an expired or revoked link back to work with a new expiry (and so a new token): the seeder
// renews its demo links this way so the demo URLs never rot.
func (store) renewLink(ctx context.Context, tx pgx.Tx, id uuid.UUID, expiresAt time.Time, tokenHash string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE try.share_links SET expires_at = $2, token_hash = $3, revoked_at = NULL, revoked_reason = '',
		updated_at = $4 WHERE id = $1`, id, expiresAt, tokenHash, now)
	return err
}
