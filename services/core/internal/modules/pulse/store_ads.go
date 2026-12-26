package pulse

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// --- ad hierarchy -------------------------------------------------------------------------------

// AdAccount is a connected Meta ad account.
type AdAccount struct {
	ID            uuid.UUID  `json:"id" db:"id"`
	TenantID      uuid.UUID  `json:"-" db:"tenant_id"`
	ExternalID    string     `json:"external_id" db:"external_id"`
	Name          string     `json:"name" db:"name"`
	Provider      string     `json:"provider" db:"provider" ts:"'meta' | (string & {})"`
	Currency      string     `json:"currency" db:"currency"`
	Status        string     `json:"status" db:"status" ts:"AdAccountStatus"` // active | paused | error
	LastSyncedAt  *time.Time `json:"last_synced_at" db:"last_synced_at"`
	SyncedThrough *time.Time `json:"-" db:"synced_through"`
	LastError     *string    `json:"last_error" db:"last_error"`
	CreatedAt     time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at" db:"updated_at"`
}

func (store) adAccounts(ctx context.Context, tx pgx.Tx) ([]AdAccount, error) {
	rows, err := tx.Query(ctx, `SELECT * FROM pulse.ad_accounts ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByName[AdAccount])
}

func (store) adAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID) (AdAccount, error) {
	rows, err := tx.Query(ctx, `SELECT * FROM pulse.ad_accounts WHERE id = $1`, id)
	if err != nil {
		return AdAccount{}, err
	}
	a, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[AdAccount])
	if errors.Is(err, pgx.ErrNoRows) {
		return a, apperr.NotFound("ad account", id)
	}
	return a, err
}

func (store) adAccountByExternal(ctx context.Context, tx pgx.Tx, external string) (AdAccount, bool, error) {
	rows, err := tx.Query(ctx, `SELECT * FROM pulse.ad_accounts WHERE external_id = $1`, external)
	if err != nil {
		return AdAccount{}, false, err
	}
	a, err := pgx.CollectOneRow(rows, pgx.RowToStructByName[AdAccount])
	if errors.Is(err, pgx.ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

func (store) insertAdAccount(ctx context.Context, tx pgx.Tx, a AdAccount) error {
	_, err := tx.Exec(ctx, `INSERT INTO pulse.ad_accounts (id, tenant_id, external_id, name, provider, currency, status, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8)`, a.ID, a.TenantID, a.ExternalID, a.Name, a.Provider, a.Currency, a.Status, a.CreatedAt)
	return err
}

func (store) updateAdAccount(ctx context.Context, tx pgx.Tx, id uuid.UUID, name, status string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE pulse.ad_accounts SET name = CASE WHEN $2 <> '' THEN $2 ELSE name END, status = $3, updated_at = $4 WHERE id = $1`,
		id, name, status, at)
	return err
}

// markSynced records a successful sync (and the account's billing currency).
func (store) markSynced(ctx context.Context, tx pgx.Tx, id uuid.UUID, through string, currency string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE pulse.ad_accounts SET last_synced_at = $2, synced_through = $3::date, last_error = NULL,
		  status = CASE WHEN status = 'paused' THEN status ELSE 'active' END,
		  currency = CASE WHEN $4 <> '' THEN $4 ELSE currency END, updated_at = $2 WHERE id = $1`, id, at, through, currency)
	return err
}

func (store) markSyncFailed(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE pulse.ad_accounts SET last_error = $2, status = CASE WHEN status = 'paused' THEN status ELSE 'error' END,
		  updated_at = $3 WHERE id = $1`, id, truncate(msg, 500), at)
	return err
}

func (store) insertSyncRun(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r syncRun) error {
	_, err := tx.Exec(ctx, `INSERT INTO pulse.sync_runs (id, tenant_id, ad_account_id, trigger, from_date, to_date, status, rows,
		  spend_base_minor, error, started_at, finished_at)
		VALUES ($1,$2,$3,$4,$5::date,$6::date,$7,$8,$9,$10,$11,$12)`,
		ids.New(), tenantID, r.AdAccountID, r.Trigger, r.From, r.To, r.Status, r.Rows, r.SpendBaseMinor, nullable(r.Error),
		r.StartedAt, r.FinishedAt)
	return err
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// syncRun is one ads sync attempt.
type syncRun struct {
	AdAccountID    uuid.UUID `json:"ad_account_id"`
	Trigger        string    `json:"trigger"`
	From           string    `json:"from"`
	To             string    `json:"to"`
	Status         string    `json:"status"`
	Rows           int       `json:"rows"`
	SpendBaseMinor int64     `json:"spend_base_minor"`
	Error          string    `json:"error,omitempty"`
	StartedAt      time.Time `json:"started_at"`
	FinishedAt     time.Time `json:"finished_at"`
}

func (store) syncRuns(ctx context.Context, tx pgx.Tx, limit int) ([]syncRun, error) {
	rows, err := tx.Query(ctx, `SELECT ad_account_id, trigger, from_date::text, to_date::text, status, rows, spend_base_minor,
		  coalesce(error, ''), started_at, finished_at FROM pulse.sync_runs ORDER BY started_at DESC, id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []syncRun{}
	for rows.Next() {
		var r syncRun
		var acct *uuid.UUID
		if err := rows.Scan(&acct, &r.Trigger, &r.From, &r.To, &r.Status, &r.Rows, &r.SpendBaseMinor, &r.Error, &r.StartedAt, &r.FinishedAt); err != nil {
			return nil, err
		}
		if acct != nil {
			r.AdAccountID = *acct
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (store) upsertCampaign(ctx context.Context, tx pgx.Tx, tenantID, accountID uuid.UUID, ext, name, status, objective string, at time.Time) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO pulse.campaigns (id, tenant_id, ad_account_id, external_id, name, status, objective, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8)
		ON CONFLICT (tenant_id, external_id) DO UPDATE SET ad_account_id = EXCLUDED.ad_account_id,
		  name = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name ELSE pulse.campaigns.name END,
		  status = EXCLUDED.status,
		  objective = CASE WHEN EXCLUDED.objective <> '' THEN EXCLUDED.objective ELSE pulse.campaigns.objective END,
		  updated_at = EXCLUDED.updated_at
		RETURNING id`, ids.New(), tenantID, accountID, ext, name, status, objective, at).Scan(&id)
	return id, err
}

func (store) upsertAdset(ctx context.Context, tx pgx.Tx, tenantID, campaignID uuid.UUID, ext, name string, at time.Time) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO pulse.adsets (id, tenant_id, campaign_id, external_id, name, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$6)
		ON CONFLICT (tenant_id, external_id) DO UPDATE SET campaign_id = EXCLUDED.campaign_id,
		  name = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name ELSE pulse.adsets.name END, updated_at = EXCLUDED.updated_at
		RETURNING id`, ids.New(), tenantID, campaignID, ext, name, at).Scan(&id)
	return id, err
}

func (store) upsertAd(ctx context.Context, tx pgx.Tx, tenantID, campaignID uuid.UUID, adsetID *uuid.UUID, ext, name, postID string, at time.Time) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO pulse.ads (id, tenant_id, campaign_id, adset_id, external_id, name, post_id, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8)
		ON CONFLICT (tenant_id, external_id) DO UPDATE SET campaign_id = EXCLUDED.campaign_id, adset_id = EXCLUDED.adset_id,
		  name = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name ELSE pulse.ads.name END,
		  post_id = CASE WHEN EXCLUDED.post_id <> '' THEN EXCLUDED.post_id ELSE pulse.ads.post_id END,
		  updated_at = EXCLUDED.updated_at
		RETURNING id`, ids.New(), tenantID, campaignID, adsetID, ext, name, postID, at).Scan(&id)
	return id, err
}

type spendRow struct {
	AccountID, CampaignID, AdID   uuid.UUID
	Date                          string
	SpendMinor, SpendBaseMinor    int64
	Currency                      string
	Impressions, Clicks, Messages int64
	SyncedAt                      time.Time
}

func (store) upsertSpend(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r spendRow) error {
	_, err := tx.Exec(ctx, `INSERT INTO pulse.ad_spend_daily (id, tenant_id, ad_account_id, campaign_id, ad_id, date, spend_minor, currency,
		  spend_base_minor, impressions, clicks, messages, synced_at)
		VALUES ($1,$2,$3,$4,$5,$6::date,$7,$8,$9,$10,$11,$12,$13)
		ON CONFLICT (tenant_id, ad_id, date) DO UPDATE SET ad_account_id = EXCLUDED.ad_account_id, campaign_id = EXCLUDED.campaign_id,
		  spend_minor = EXCLUDED.spend_minor, currency = EXCLUDED.currency, spend_base_minor = EXCLUDED.spend_base_minor,
		  impressions = EXCLUDED.impressions, clicks = EXCLUDED.clicks, messages = EXCLUDED.messages, synced_at = EXCLUDED.synced_at`,
		ids.New(), tenantID, r.AccountID, r.CampaignID, r.AdID, r.Date, r.SpendMinor, r.Currency, r.SpendBaseMinor,
		r.Impressions, r.Clicks, r.Messages, r.SyncedAt)
	return err
}

// deleteStaleSpend drops rows of an account inside [from, to] that this run did not refresh (keep lists the
// refreshed ad ids and dates pairwise): Meta restated them away (or the ad was deleted), and keeping them would
// double count. Key based, so it does not depend on the clock moving between two syncs.
func (store) deleteStaleSpend(ctx context.Context, tx pgx.Tx, accountID uuid.UUID, from, to string, keepAds []uuid.UUID, keepDates []string) (int64, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM pulse.ad_spend_daily d WHERE d.ad_account_id = $1 AND d.date BETWEEN $2::date AND $3::date
		AND NOT EXISTS (SELECT 1 FROM unnest($4::uuid[], $5::text[]) AS k(ad_id, dt) WHERE k.ad_id = d.ad_id AND k.dt = d.date::text)`,
		accountID, from, to, keepAds, keepDates)
	return tag.RowsAffected(), err
}

// spendGroups lists the (campaign, day) pairs with attributed orders inside [from, to] (to re-allocate after a sync).
func (store) attributedGroups(ctx context.Context, tx pgx.Tx, from, to string) ([]groupKey, error) {
	return db.All(ctx, tx, func(row pgx.Row) (g groupKey, err error) {
		err = row.Scan(&g.CampaignID, &g.Day)
		return g, err
	}, `SELECT DISTINCT campaign_id, order_on::text FROM pulse.attributions
		WHERE campaign_id IS NOT NULL AND order_on BETWEEN $1::date AND $2::date ORDER BY order_on, campaign_id`, from, to)
}

// groupKey identifies one ad-cost allocation group.
type groupKey struct {
	CampaignID uuid.UUID
	Day        string
}
