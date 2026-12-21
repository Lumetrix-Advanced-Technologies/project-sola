package play

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// store is the SQL layer: every method takes the caller's tenant transaction (RLS scopes every row to
// the tenant), uses parameterised statements only and never calls now() — times come from the service.
type store struct{}

// ------------------------------------------------------------------------------------------------
// campaigns
// ------------------------------------------------------------------------------------------------

const campaignCols = `c.id, c.kind, c.name, c.name_bn, c.status, c.starts_at, c.ends_at, c.budget_minor, c.spent_minor,
	c.currency, c.max_plays_per_contact, c.eligibility, c.theme, c.plays_count, c.awards_count, c.started_at, c.ended_at,
	c.version, c.created_by, c.created_at, c.updated_at`

func scanCampaign(r pgx.Row) (Campaign, error) {
	var c Campaign
	var elig, theme []byte
	if err := r.Scan(&c.ID, &c.Kind, &c.Name, &c.NameBN, &c.Status, &c.StartsAt, &c.EndsAt, &c.BudgetMinor, &c.SpentMinor,
		&c.Currency, &c.MaxPlaysPerContact, &elig, &theme, &c.PlaysCount, &c.AwardsCount, &c.StartedAt, &c.EndedAt,
		&c.Version, &c.CreatedBy, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return Campaign{}, err
	}
	if len(elig) > 0 {
		if err := json.Unmarshal(elig, &c.Eligibility); err != nil {
			return Campaign{}, err
		}
	}
	if len(theme) > 0 {
		if err := json.Unmarshal(theme, &c.Theme); err != nil {
			return Campaign{}, err
		}
	}
	return c, nil
}

func (store) insertCampaign(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, c Campaign) error {
	elig, _ := json.Marshal(c.Eligibility)
	theme, _ := json.Marshal(c.Theme)
	_, err := tx.Exec(ctx, `INSERT INTO play.campaigns
		(id, tenant_id, kind, name, name_bn, status, starts_at, ends_at, budget_minor, spent_minor, currency,
		 max_plays_per_contact, eligibility, theme, plays_count, awards_count, started_at, ended_at, version,
		 created_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22)`,
		c.ID, tenantID, c.Kind, c.Name, c.NameBN, c.Status, c.StartsAt, c.EndsAt, c.BudgetMinor, c.SpentMinor, c.Currency,
		c.MaxPlaysPerContact, elig, theme, c.PlaysCount, c.AwardsCount, c.StartedAt, c.EndedAt, c.Version,
		c.CreatedBy, c.CreatedAt, c.UpdatedAt)
	return err
}

// getCampaign loads a campaign; forUpdate takes the row lock that serialises plays on it.
func (store) getCampaign(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Campaign, error) {
	q := `SELECT ` + campaignCols + ` FROM play.campaigns c WHERE c.id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	c, err := scanCampaign(tx.QueryRow(ctx, q, id))
	if err == pgx.ErrNoRows {
		return Campaign{}, apperr.NotFound("campaign", id)
	}
	return c, err
}

// updateCampaignDef writes the editable definition (not counters, not status).
func (store) updateCampaignDef(ctx context.Context, tx pgx.Tx, c Campaign) error {
	elig, _ := json.Marshal(c.Eligibility)
	theme, _ := json.Marshal(c.Theme)
	_, err := tx.Exec(ctx, `UPDATE play.campaigns SET kind=$2, name=$3, name_bn=$4, starts_at=$5, ends_at=$6,
		budget_minor=$7, max_plays_per_contact=$8, eligibility=$9, theme=$10, version=version+1, updated_at=$11
		WHERE id=$1`, c.ID, c.Kind, c.Name, c.NameBN, c.StartsAt, c.EndsAt, c.BudgetMinor, c.MaxPlaysPerContact, elig, theme, c.UpdatedAt)
	return err
}

func (store) setCampaignStatus(ctx context.Context, tx pgx.Tx, id uuid.UUID, status string, startedAt, endedAt *time.Time, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE play.campaigns SET status=$2, started_at=COALESCE(started_at,$3), ended_at=COALESCE($4, ended_at),
		version=version+1, updated_at=$5 WHERE id=$1`, id, status, startedAt, endedAt, now)
	return err
}

// markCampaignStarted records that the window opened (tick job).
func (store) markCampaignStarted(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE play.campaigns SET started_at=$2, updated_at=$2 WHERE id=$1 AND started_at IS NULL`, id, at)
	return err
}

func (store) applyPlayToCampaign(ctx context.Context, tx pgx.Tx, id uuid.UUID, cost int64, win bool, now time.Time) error {
	award := 0
	if win {
		award = 1
	}
	_, err := tx.Exec(ctx, `UPDATE play.campaigns SET spent_minor = spent_minor + $2, plays_count = plays_count + 1,
		awards_count = awards_count + $3, updated_at=$4 WHERE id=$1`, id, cost, award, now)
	return err
}

func (store) deleteCampaign(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM play.campaigns WHERE id=$1`, id)
	return err
}

type campaignFilter struct {
	Status string
	Kind   string
	After  *pageKey
}

type pageKey struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

func (store) listCampaigns(ctx context.Context, tx pgx.Tx, f campaignFilter, limit int) ([]Campaign, error) {
	var status, kind *string
	if f.Status != "" {
		status = &f.Status
	}
	if f.Kind != "" {
		kind = &f.Kind
	}
	var at *time.Time
	var aid *uuid.UUID
	if f.After != nil {
		at, aid = &f.After.At, &f.After.ID
	}
	rows, err := tx.Query(ctx, `SELECT `+campaignCols+` FROM play.campaigns c
		WHERE ($1::text IS NULL OR c.status = $1) AND ($2::text IS NULL OR c.kind = $2)
		  AND ($3::timestamptz IS NULL OR (c.created_at, c.id) < ($3, $4::uuid))
		ORDER BY c.created_at DESC, c.id DESC LIMIT $5`, status, kind, at, aid, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Campaign
	for rows.Next() {
		c, err := scanCampaign(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// activeCampaigns lists campaigns with status active (the caller filters by window).
func (store) activeCampaigns(ctx context.Context, tx pgx.Tx) ([]Campaign, error) {
	rows, err := tx.Query(ctx, `SELECT `+campaignCols+` FROM play.campaigns c WHERE c.status = 'active' ORDER BY c.created_at DESC, c.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Campaign
	for rows.Next() {
		c, err := scanCampaign(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ------------------------------------------------------------------------------------------------
// prizes
// ------------------------------------------------------------------------------------------------

const prizeCols = `p.id, p.campaign_id, p.label, p.label_bn, p.type, p.value, p.weight, p.max_awards, p.awarded_count,
	p.min_order_minor, p.validity_days, p.gift_product_id, p.max_discount_minor, p.cost_minor, p.color, p.sort_order,
	p.active, p.created_at, p.updated_at`

func scanPrize(r pgx.Row) (Prize, error) {
	var p Prize
	err := r.Scan(&p.ID, &p.CampaignID, &p.Label, &p.LabelBN, &p.Type, &p.Value, &p.Weight, &p.MaxAwards, &p.AwardedCount,
		&p.MinOrderMinor, &p.ValidityDays, &p.GiftProductID, &p.MaxDiscountMinor, &p.CostMinor, &p.Color, &p.SortOrder,
		&p.Active, &p.CreatedAt, &p.UpdatedAt)
	return p, err
}

func (store) insertPrize(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p Prize) error {
	_, err := tx.Exec(ctx, `INSERT INTO play.prizes
		(id, tenant_id, campaign_id, label, label_bn, type, value, weight, max_awards, awarded_count, min_order_minor,
		 validity_days, gift_product_id, max_discount_minor, cost_minor, color, sort_order, active, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)`,
		p.ID, tenantID, p.CampaignID, p.Label, p.LabelBN, p.Type, p.Value, p.Weight, p.MaxAwards, p.AwardedCount, p.MinOrderMinor,
		p.ValidityDays, p.GiftProductID, p.MaxDiscountMinor, p.CostMinor, p.Color, p.SortOrder, p.Active, p.CreatedAt, p.UpdatedAt)
	return err
}

func (store) getPrize(ctx context.Context, tx pgx.Tx, campaignID, id uuid.UUID, forUpdate bool) (Prize, error) {
	q := `SELECT ` + prizeCols + ` FROM play.prizes p WHERE p.id = $1 AND p.campaign_id = $2`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	p, err := scanPrize(tx.QueryRow(ctx, q, id, campaignID))
	if err == pgx.ErrNoRows {
		return Prize{}, apperr.NotFound("prize", id)
	}
	return p, err
}

// listPrizes returns a campaign's prizes in display order. forUpdate locks them in id order (the draw
// path), which is deadlock-free because every writer takes the campaign lock first.
func (store) listPrizes(ctx context.Context, tx pgx.Tx, campaignID uuid.UUID, forUpdate bool) ([]Prize, error) {
	var rows pgx.Rows
	var err error
	if forUpdate {
		// FOR UPDATE with ORDER BY cannot be combined with different lock/display order: lock first, sort in Go.
		rows, err = tx.Query(ctx, `SELECT `+prizeCols+` FROM play.prizes p WHERE p.campaign_id = $1 ORDER BY p.id FOR UPDATE`, campaignID)
	} else {
		rows, err = tx.Query(ctx, `SELECT `+prizeCols+` FROM play.prizes p WHERE p.campaign_id = $1 ORDER BY p.sort_order, p.created_at, p.id`, campaignID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Prize
	for rows.Next() {
		p, err := scanPrize(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if forUpdate {
		sortPrizes(out)
	}
	return out, nil
}

func (store) updatePrize(ctx context.Context, tx pgx.Tx, p Prize) error {
	_, err := tx.Exec(ctx, `UPDATE play.prizes SET label=$2, label_bn=$3, type=$4, value=$5, weight=$6, max_awards=$7,
		min_order_minor=$8, validity_days=$9, gift_product_id=$10, max_discount_minor=$11, cost_minor=$12, color=$13,
		sort_order=$14, active=$15, updated_at=$16 WHERE id=$1`,
		p.ID, p.Label, p.LabelBN, p.Type, p.Value, p.Weight, p.MaxAwards, p.MinOrderMinor, p.ValidityDays, p.GiftProductID,
		p.MaxDiscountMinor, p.CostMinor, p.Color, p.SortOrder, p.Active, p.UpdatedAt)
	return err
}

// takePrize counts one award; the stock guard makes an over-award impossible even if a caller forgot to lock.
func (store) takePrize(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) (bool, error) {
	ct, err := tx.Exec(ctx, `UPDATE play.prizes SET awarded_count = awarded_count + 1, updated_at=$2
		WHERE id=$1 AND (max_awards IS NULL OR awarded_count < max_awards)`, id, now)
	return ct.RowsAffected() == 1, err
}

func (store) deletePrize(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM play.prizes WHERE id=$1`, id)
	return err
}

func (store) countPrizes(ctx context.Context, tx pgx.Tx, campaignID uuid.UUID) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM play.prizes WHERE campaign_id=$1`, campaignID).Scan(&n)
	return n, err
}

// ------------------------------------------------------------------------------------------------
// links
// ------------------------------------------------------------------------------------------------

const linkCols = `l.id, l.campaign_id, l.contact_id, l.token_hash, l.expires_at, l.opened_at, l.last_played_at, l.plays_count,
	l.revoked_at, l.issued_via, l.created_by, l.created_at`

func scanLink(r pgx.Row) (Link, error) {
	var l Link
	err := r.Scan(&l.ID, &l.CampaignID, &l.ContactID, &l.TokenHash, &l.ExpiresAt, &l.OpenedAt, &l.LastPlayedAt, &l.PlaysCount,
		&l.RevokedAt, &l.IssuedVia, &l.CreatedBy, &l.CreatedAt)
	return l, err
}

func (store) insertLink(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, l Link) error {
	_, err := tx.Exec(ctx, `INSERT INTO play.play_links
		(id, tenant_id, campaign_id, contact_id, token_hash, expires_at, opened_at, last_played_at, plays_count, revoked_at,
		 issued_via, created_by, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		l.ID, tenantID, l.CampaignID, l.ContactID, l.TokenHash, l.ExpiresAt, l.OpenedAt, l.LastPlayedAt, l.PlaysCount, l.RevokedAt,
		l.IssuedVia, l.CreatedBy, l.CreatedAt)
	return err
}

func (store) getLink(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Link, error) {
	q := `SELECT ` + linkCols + ` FROM play.play_links l WHERE l.id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	l, err := scanLink(tx.QueryRow(ctx, q, id))
	if err == pgx.ErrNoRows {
		return Link{}, errLinkNotFound
	}
	return l, err
}

// findLiveLink returns the newest unexpired, unrevoked link of a contact for a campaign (re-issue is idempotent).
func (store) findLiveLink(ctx context.Context, tx pgx.Tx, campaignID, contactID uuid.UUID, now time.Time) (Link, bool, error) {
	l, err := scanLink(tx.QueryRow(ctx, `SELECT `+linkCols+` FROM play.play_links l
		WHERE l.campaign_id=$1 AND l.contact_id=$2 AND l.revoked_at IS NULL AND l.expires_at > $3
		ORDER BY l.created_at DESC, l.id DESC LIMIT 1`, campaignID, contactID, now))
	if err == pgx.ErrNoRows {
		return Link{}, false, nil
	}
	return l, err == nil, err
}

func (store) markLinkOpened(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE play.play_links SET opened_at=$2 WHERE id=$1 AND opened_at IS NULL`, id, at)
	return err
}

func (store) bumpLinkPlayed(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE play.play_links SET plays_count = plays_count + 1, last_played_at=$2 WHERE id=$1`, id, at)
	return err
}

func (store) revokeLink(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE play.play_links SET revoked_at=$2 WHERE id=$1 AND revoked_at IS NULL`, id, at)
	return err
}

// ------------------------------------------------------------------------------------------------
// plays
// ------------------------------------------------------------------------------------------------

func (store) insertPlay(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p Play, fingerprint string) error {
	audit, _ := json.Marshal(p.Audit)
	_, err := tx.Exec(ctx, `INSERT INTO play.plays
		(id, tenant_id, campaign_id, link_id, contact_id, prize_id, voucher_id, outcome, expected_cost_minor, currency,
		 client_fingerprint_hash, audit, played_at, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$13)`,
		p.ID, tenantID, p.CampaignID, p.LinkID, p.ContactID, p.PrizeID, p.VoucherID, p.Outcome, p.ExpectedCostMinor, p.Currency,
		fingerprint, audit, p.PlayedAt)
	return err
}

// countPlays counts a player's plays of a campaign: by contact when known, else by device fingerprint
// among contact-less plays.
func (store) countPlays(ctx context.Context, tx pgx.Tx, campaignID uuid.UUID, contactID *uuid.UUID, fingerprint string) (int, error) {
	var n int
	var err error
	if contactID != nil {
		err = tx.QueryRow(ctx, `SELECT count(*) FROM play.plays WHERE campaign_id=$1 AND contact_id=$2`, campaignID, *contactID).Scan(&n)
	} else {
		err = tx.QueryRow(ctx, `SELECT count(*) FROM play.plays WHERE campaign_id=$1 AND contact_id IS NULL AND client_fingerprint_hash=$2`,
			campaignID, fingerprint).Scan(&n)
	}
	return n, err
}

func (store) countPlaysByDeviceSince(ctx context.Context, tx pgx.Tx, fingerprint string, since time.Time) (int, error) {
	if fingerprint == "" {
		return 0, nil
	}
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM play.plays WHERE client_fingerprint_hash=$1 AND played_at >= $2`, fingerprint, since).Scan(&n)
	return n, err
}

// spentSince sums the expected cost of every prize awarded since t (all campaigns of the tenant).
func (store) spentSince(ctx context.Context, tx pgx.Tx, since time.Time) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT COALESCE(sum(expected_cost_minor), 0) FROM play.plays WHERE played_at >= $1`, since).Scan(&n)
	return n, err
}

// lockDaily serialises budget decisions of a tenant across campaigns for the transaction's duration.
func (store) lockDaily(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "play:daily:"+tenantID.String())
	return err
}

const playSelect = `SELECT p.id, p.campaign_id, p.link_id, p.contact_id, p.prize_id, p.voucher_id, p.outcome, p.expected_cost_minor,
	p.currency, p.audit, p.played_at, COALESCE(z.label,''), COALESCE(z.type,'')
	FROM play.plays p LEFT JOIN play.prizes z ON z.id = p.prize_id`

func scanPlay(r pgx.Row) (Play, error) {
	var p Play
	var audit []byte
	if err := r.Scan(&p.ID, &p.CampaignID, &p.LinkID, &p.ContactID, &p.PrizeID, &p.VoucherID, &p.Outcome, &p.ExpectedCostMinor,
		&p.Currency, &audit, &p.PlayedAt, &p.PrizeLabel, &p.PrizeType); err != nil {
		return Play{}, err
	}
	if len(audit) > 0 {
		if err := json.Unmarshal(audit, &p.Audit); err != nil {
			return Play{}, err
		}
	}
	p.VerifiedFair = p.PrizeID != nil && p.Audit.Replay() == *p.PrizeID
	return p, nil
}

type playFilter struct {
	CampaignID *uuid.UUID
	ContactID  *uuid.UUID
	Outcome    string
	After      *pageKey
}

func (store) listPlays(ctx context.Context, tx pgx.Tx, f playFilter, limit int) ([]Play, error) {
	var outcome *string
	if f.Outcome != "" {
		outcome = &f.Outcome
	}
	var at *time.Time
	var aid *uuid.UUID
	if f.After != nil {
		at, aid = &f.After.At, &f.After.ID
	}
	rows, err := tx.Query(ctx, playSelect+`
		WHERE ($1::uuid IS NULL OR p.campaign_id = $1) AND ($2::uuid IS NULL OR p.contact_id = $2) AND ($3::text IS NULL OR p.outcome = $3)
		  AND ($4::timestamptz IS NULL OR (p.played_at, p.id) < ($4, $5::uuid))
		ORDER BY p.played_at DESC, p.id DESC LIMIT $6`, f.CampaignID, f.ContactID, outcome, at, aid, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Play
	for rows.Next() {
		p, err := scanPlay(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// lastPlay returns the most recent play of a player (contact, else fingerprint among contact-less plays) in a campaign.
func (store) lastPlay(ctx context.Context, tx pgx.Tx, campaignID uuid.UUID, contactID *uuid.UUID, fingerprint string) (Play, bool, error) {
	var row pgx.Row
	if contactID != nil {
		row = tx.QueryRow(ctx, playSelect+` WHERE p.campaign_id=$1 AND p.contact_id=$2 ORDER BY p.played_at DESC, p.id DESC LIMIT 1`, campaignID, *contactID)
	} else {
		row = tx.QueryRow(ctx, playSelect+` WHERE p.campaign_id=$1 AND p.contact_id IS NULL AND p.client_fingerprint_hash=$2
			ORDER BY p.played_at DESC, p.id DESC LIMIT 1`, campaignID, fingerprint)
	}
	p, err := scanPlay(row)
	if err == pgx.ErrNoRows {
		return Play{}, false, nil
	}
	return p, err == nil, err
}

// ------------------------------------------------------------------------------------------------
// vouchers
// ------------------------------------------------------------------------------------------------

const voucherCols = `v.id, v.code, v.contact_id, v.campaign_id, v.prize_id, v.play_id, v.type, v.value, v.min_order_minor,
	v.max_discount_minor, v.gift_product_id, v.currency, v.issued_at, v.expires_at, v.redeemed_at, v.order_id, v.discount_minor,
	v.released_count, v.voided_at, v.void_reason, v.created_at`

func scanVoucher(r pgx.Row, now time.Time) (Voucher, error) {
	var v Voucher
	if err := r.Scan(&v.ID, &v.Code, &v.ContactID, &v.CampaignID, &v.PrizeID, &v.PlayID, &v.Type, &v.Value, &v.MinOrderMinor,
		&v.MaxDiscountMinor, &v.GiftProductID, &v.Currency, &v.IssuedAt, &v.ExpiresAt, &v.RedeemedAt, &v.OrderID, &v.DiscountMinor,
		&v.ReleasedCount, &v.VoidedAt, &v.VoidReason, &v.CreatedAt); err != nil {
		return Voucher{}, err
	}
	v.DisplayCode = FormatCode(v.Code)
	v.Status = v.StatusAt(now)
	return v, nil
}

// insertVoucher inserts v unless its code is taken in the tenant (returns false then).
func (store) insertVoucher(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, v Voucher) (bool, error) {
	ct, err := tx.Exec(ctx, `INSERT INTO play.vouchers
		(id, tenant_id, code, contact_id, campaign_id, prize_id, play_id, type, value, min_order_minor, max_discount_minor,
		 gift_product_id, currency, issued_at, expires_at, redeemed_at, order_id, discount_minor, released_count,
		 voided_at, void_reason, expiry_notified_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,NULL,$22,$22)
		ON CONFLICT (tenant_id, code) DO NOTHING`,
		v.ID, tenantID, v.Code, v.ContactID, v.CampaignID, v.PrizeID, v.PlayID, v.Type, v.Value, v.MinOrderMinor, v.MaxDiscountMinor,
		v.GiftProductID, v.Currency, v.IssuedAt, v.ExpiresAt, v.RedeemedAt, v.OrderID, v.DiscountMinor, v.ReleasedCount,
		v.VoidedAt, v.VoidReason, v.CreatedAt)
	return ct.RowsAffected() == 1, err
}

func (store) getVoucherByCode(ctx context.Context, tx pgx.Tx, code string, forUpdate bool, now time.Time) (Voucher, error) {
	q := `SELECT ` + voucherCols + ` FROM play.vouchers v WHERE v.code = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	v, err := scanVoucher(tx.QueryRow(ctx, q, code), now)
	if err == pgx.ErrNoRows {
		return Voucher{}, errVoucherMissing
	}
	return v, err
}

func (store) getVoucher(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool, now time.Time) (Voucher, error) {
	q := `SELECT ` + voucherCols + ` FROM play.vouchers v WHERE v.id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	v, err := scanVoucher(tx.QueryRow(ctx, q, id), now)
	if err == pgx.ErrNoRows {
		return Voucher{}, errVoucherMissing
	}
	return v, err
}

// vouchersByOrder returns the vouchers currently redeemed by an order (locked when forUpdate).
func (store) vouchersByOrder(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, forUpdate bool, now time.Time) ([]Voucher, error) {
	q := `SELECT ` + voucherCols + ` FROM play.vouchers v WHERE v.order_id = $1 ORDER BY v.id`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return queryVouchers(ctx, tx, now, q, orderID)
}

func queryVouchers(ctx context.Context, tx pgx.Tx, now time.Time, q string, args ...any) ([]Voucher, error) {
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Voucher
	for rows.Next() {
		v, err := scanVoucher(rows, now)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (store) redeemVoucher(ctx context.Context, tx pgx.Tx, id, orderID uuid.UUID, discount *int64, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE play.vouchers SET redeemed_at=$3, order_id=$2, discount_minor=$4, updated_at=$3 WHERE id=$1`,
		id, orderID, now, discount)
	return err
}

func (store) releaseVoucher(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE play.vouchers SET redeemed_at=NULL, order_id=NULL, discount_minor=NULL,
		released_count = released_count + 1, updated_at=$2 WHERE id=$1`, id, now)
	return err
}

func (store) setVoucherDiscount(ctx context.Context, tx pgx.Tx, id uuid.UUID, discount int64, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE play.vouchers SET discount_minor=$2, updated_at=$3 WHERE id=$1 AND discount_minor IS DISTINCT FROM $2`, id, discount, now)
	return err
}

func (store) voidVoucher(ctx context.Context, tx pgx.Tx, id uuid.UUID, reason string, by *uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE play.vouchers SET voided_at=$2, void_reason=$3, voided_by=$4, updated_at=$2 WHERE id=$1`, id, now, reason, by)
	return err
}

// repointContact moves a merged-away contact's records to the winner (returns rows changed).
func (store) repointContact(ctx context.Context, tx pgx.Tx, from []uuid.UUID, to uuid.UUID) (int64, error) {
	var total int64
	for _, q := range []string{
		`UPDATE play.vouchers SET contact_id=$2 WHERE contact_id = ANY($1)`,
		`UPDATE play.plays SET contact_id=$2 WHERE contact_id = ANY($1)`,
		`UPDATE play.play_links SET contact_id=$2 WHERE contact_id = ANY($1)`,
	} {
		ct, err := tx.Exec(ctx, q, from, to)
		if err != nil {
			return total, err
		}
		total += ct.RowsAffected()
	}
	return total, nil
}

// eraseContact detaches a contact from every record (data-subject erasure), voids the vouchers they
// still hold and revokes their links. Returns the rows touched.
func (store) eraseContact(ctx context.Context, tx pgx.Tx, contactID uuid.UUID, now time.Time) (int64, error) {
	var total int64
	exec := func(q string, args ...any) error {
		ct, err := tx.Exec(ctx, q, args...)
		total += ct.RowsAffected()
		return err
	}
	if err := exec(`UPDATE play.vouchers SET voided_at=$2, void_reason='contact erased', updated_at=$2
		WHERE contact_id=$1 AND voided_at IS NULL AND redeemed_at IS NULL`, contactID, now); err != nil {
		return total, err
	}
	if err := exec(`UPDATE play.vouchers SET contact_id=NULL WHERE contact_id=$1`, contactID); err != nil {
		return total, err
	}
	if err := exec(`UPDATE play.plays SET contact_id=NULL WHERE contact_id=$1`, contactID); err != nil {
		return total, err
	}
	err := exec(`UPDATE play.play_links SET contact_id=NULL, revoked_at=COALESCE(revoked_at,$2) WHERE contact_id=$1`, contactID, now)
	return total, err
}

type voucherFilter struct {
	CampaignID *uuid.UUID
	ContactID  *uuid.UUID
	Status     string
	Code       string
	After      *pageKey
}

func (store) listVouchers(ctx context.Context, tx pgx.Tx, f voucherFilter, now time.Time, limit int) ([]Voucher, error) {
	var status, code *string
	if f.Status != "" {
		status = &f.Status
	}
	if f.Code != "" {
		code = &f.Code
	}
	var at *time.Time
	var aid *uuid.UUID
	if f.After != nil {
		at, aid = &f.After.At, &f.After.ID
	}
	rows, err := tx.Query(ctx, `SELECT `+voucherCols+`, COALESCE(z.label, '')
		FROM play.vouchers v LEFT JOIN play.prizes z ON z.id = v.prize_id
		WHERE ($1::uuid IS NULL OR v.campaign_id = $1) AND ($2::uuid IS NULL OR v.contact_id = $2)
		  AND ($3::text IS NULL OR v.code = $3)
		  AND ($4::text IS NULL OR $4 = CASE
		        WHEN v.voided_at IS NOT NULL THEN 'voided'
		        WHEN v.redeemed_at IS NOT NULL THEN 'redeemed'
		        WHEN v.expires_at <= $5 THEN 'expired'
		        ELSE 'active' END)
		  AND ($6::timestamptz IS NULL OR (v.created_at, v.id) < ($6, $7::uuid))
		ORDER BY v.created_at DESC, v.id DESC LIMIT $8`, f.CampaignID, f.ContactID, code, status, now, at, aid, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Voucher
	for rows.Next() {
		var v Voucher
		if err := rows.Scan(&v.ID, &v.Code, &v.ContactID, &v.CampaignID, &v.PrizeID, &v.PlayID, &v.Type, &v.Value, &v.MinOrderMinor,
			&v.MaxDiscountMinor, &v.GiftProductID, &v.Currency, &v.IssuedAt, &v.ExpiresAt, &v.RedeemedAt, &v.OrderID, &v.DiscountMinor,
			&v.ReleasedCount, &v.VoidedAt, &v.VoidReason, &v.CreatedAt, &v.PrizeLabel); err != nil {
			return nil, err
		}
		v.DisplayCode = FormatCode(v.Code)
		v.Status = v.StatusAt(now)
		out = append(out, v)
	}
	return out, rows.Err()
}

// activeVouchersOfContact lists a contact's usable vouchers, soonest expiry first.
func (store) activeVouchersOfContact(ctx context.Context, tx pgx.Tx, contactID uuid.UUID, now time.Time) ([]Voucher, error) {
	return queryVouchers(ctx, tx, now, `SELECT `+voucherCols+` FROM play.vouchers v
		WHERE v.contact_id=$1 AND v.voided_at IS NULL AND v.redeemed_at IS NULL AND v.expires_at > $2
		ORDER BY v.expires_at, v.id`, contactID, now)
}

// expiredUnnotified selects vouchers whose expiry passed and that have not been announced yet.
func (store) expiredUnnotified(ctx context.Context, tx pgx.Tx, now time.Time, campaignID *uuid.UUID, limit int, lock bool) ([]Voucher, error) {
	q := `SELECT ` + voucherCols + ` FROM play.vouchers v
		WHERE v.redeemed_at IS NULL AND v.voided_at IS NULL AND v.expiry_notified_at IS NULL AND v.expires_at <= $1
		  AND ($2::uuid IS NULL OR v.campaign_id = $2)
		ORDER BY v.expires_at, v.id LIMIT $3`
	if lock {
		q += ` FOR UPDATE OF v SKIP LOCKED`
	}
	return queryVouchers(ctx, tx, now, q, now, campaignID, limit)
}

func (store) countExpiredUnnotified(ctx context.Context, tx pgx.Tx, now time.Time, campaignID *uuid.UUID) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM play.vouchers v
		WHERE v.redeemed_at IS NULL AND v.voided_at IS NULL AND v.expiry_notified_at IS NULL AND v.expires_at <= $1
		  AND ($2::uuid IS NULL OR v.campaign_id = $2)`, now, campaignID).Scan(&n)
	return n, err
}

func (store) markExpiryNotified(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE play.vouchers SET expiry_notified_at=$2, updated_at=$2 WHERE id = ANY($1)`, ids, now)
	return err
}

// ------------------------------------------------------------------------------------------------
// tick support
// ------------------------------------------------------------------------------------------------

// campaignsToStart: active campaigns whose window has opened but that were never marked started.
func (store) campaignsToStart(ctx context.Context, tx pgx.Tx, now time.Time) ([]Campaign, error) {
	return queryCampaigns(ctx, tx, `SELECT `+campaignCols+` FROM play.campaigns c
		WHERE c.status='active' AND c.started_at IS NULL AND (c.starts_at IS NULL OR c.starts_at <= $1)
		ORDER BY c.id FOR UPDATE`, now)
}

// campaignsToEnd: active or paused campaigns whose ends_at passed.
func (store) campaignsToEnd(ctx context.Context, tx pgx.Tx, now time.Time) ([]Campaign, error) {
	return queryCampaigns(ctx, tx, `SELECT `+campaignCols+` FROM play.campaigns c
		WHERE c.status IN ('active','paused') AND c.ends_at IS NOT NULL AND c.ends_at <= $1
		ORDER BY c.id FOR UPDATE`, now)
}

func queryCampaigns(ctx context.Context, tx pgx.Tx, q string, args ...any) ([]Campaign, error) {
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Campaign
	for rows.Next() {
		c, err := scanCampaign(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// tickPending reports whether the tenant still has time-driven work: a campaign that will start or end,
// or a voucher that will expire unannounced.
func (store) tickPending(ctx context.Context, tx pgx.Tx) (bool, error) {
	var pending bool
	err := tx.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM play.campaigns WHERE status IN ('active','paused') AND (ends_at IS NOT NULL OR started_at IS NULL))
		OR EXISTS (SELECT 1 FROM play.vouchers WHERE redeemed_at IS NULL AND voided_at IS NULL AND expiry_notified_at IS NULL)`).Scan(&pending)
	return pending, err
}

// pauseAllActive pauses every active campaign and returns their ids.
func (store) pauseAllActive(ctx context.Context, tx pgx.Tx, now time.Time) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `UPDATE play.campaigns SET status='paused', version=version+1, updated_at=$1
		WHERE status='active' RETURNING id`, now)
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

// errVoucherMissing is the store's "no such voucher"; the service maps it to the contract error or a 404.
var errVoucherMissing = errors.New("play: voucher not found")

func sortPrizes(ps []Prize) {
	sort.SliceStable(ps, func(i, j int) bool {
		a, b := ps[i], ps[j]
		if a.SortOrder != b.SortOrder {
			return a.SortOrder < b.SortOrder
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID.String() < b.ID.String()
	})
}
