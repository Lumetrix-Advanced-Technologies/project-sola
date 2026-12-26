package connect

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// SQL of module connect. Every function runs in the caller's tenant transaction (RLS scopes it); the routing
// helpers call the SECURITY DEFINER functions of migration 0001.

// --- connections ------------------------------------------------------------------------------------------------

const connCols = `id, platform, mode, status, display_name, external_account_id, external_account_name, shop_domain,
	coalesce(currency,''), capabilities, settings, clearing_account_code, api_version, pause_reason, ops_killed, ops_killed_reason,
	last_success_at, last_error_code, last_error, last_error_at, consecutive_failures, rate_limited_until, next_orders_poll_at,
	next_payouts_poll_at, next_reconcile_at, connected_by, connected_at, disconnected_at, created_at, updated_at, version,
	credential_kind, webhooks_url, webhooks_at, webhooks_error, reconnected_at, review_reason, review_ref, review_at, review_due_at,
	review_disconnected_at, account_move_until, moved_from_account`

func scanConn(row pgx.Row) (Connection, error) {
	var c Connection
	var settings []byte
	var review PrivacyReview
	err := row.Scan(&c.ID, &c.Platform, &c.Mode, &c.Status, &c.DisplayName, &c.ExternalAccountID, &c.ExternalAccountName, &c.ShopDomain,
		&c.Currency, &c.Capabilities, &settings, &c.ClearingAccountCode, &c.APIVersion, &c.PauseReason, &c.OpsKilled, &c.OpsKilledReason,
		&c.LastSuccessAt, &c.LastErrorCode, &c.LastError, &c.LastErrorAt, &c.ConsecutiveFailures, &c.RateLimitedUntil, &c.NextOrdersPollAt,
		&c.NextPayoutsPollAt, &c.NextReconcileAt, &c.ConnectedBy, &c.ConnectedAt, &c.DisconnectedAt, &c.CreatedAt, &c.UpdatedAt, &c.Version,
		&c.CredentialKind, &c.WebhooksURL, &c.WebhooksAt, &c.WebhooksError, &c.ReconnectedAt, &review.Reason, &review.Ref, &review.At,
		&review.DueAt, &review.DisconnectedAt, &c.AccountMoveUntil, &c.MovedFromAccount)
	if err == nil && review.Reason != "" {
		c.PrivacyReview = &review
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return c, apperr.NotFound("connection", nil)
	}
	if err != nil {
		return c, err
	}
	if len(settings) > 0 {
		if err := json.Unmarshal(settings, &c.Settings); err != nil {
			return c, err
		}
	}
	if c.Capabilities == nil {
		c.Capabilities = []string{}
	}
	return c, nil
}

func insertConn(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c *Connection) error {
	settings, err := json.Marshal(c.Settings)
	if err != nil {
		return err
	}
	if c.CredentialKind == "" {
		c.CredentialKind = "oauth"
	}
	_, err = tx.Exec(ctx, `INSERT INTO connect.connections (id, tenant_id, platform, mode, status, display_name, external_account_id,
		external_account_name, shop_domain, currency, capabilities, settings, clearing_account_code, api_version, connected_by, connected_at,
		next_orders_poll_at, next_payouts_poll_at, next_reconcile_at, created_at, updated_at, credential_kind)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,nullif($10,''),$11,$12,$13,$14,$15,$16,$16,$16,$16,$16,$16,$17)`,
		c.ID, tid, c.Platform, c.Mode, c.Status, c.DisplayName, c.ExternalAccountID, c.ExternalAccountName, c.ShopDomain, c.Currency,
		c.Capabilities, settings, c.ClearingAccountCode, c.APIVersion, c.ConnectedBy, c.ConnectedAt, c.CredentialKind)
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "connections_account_uidx" {
		return apperr.Conflict("account_already_connected", "this channel account is already connected to an Owletly workspace")
	}
	return err
}

func getConn(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Connection, error) {
	q := `SELECT ` + connCols + ` FROM connect.connections WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanConn(tx.QueryRow(ctx, q, id))
}

func listConns(ctx context.Context, tx pgx.Tx, includeDisconnected bool) ([]Connection, error) {
	q := `SELECT ` + connCols + ` FROM connect.connections`
	if !includeDisconnected {
		q += ` WHERE status <> 'disconnected'`
	}
	return db.All(ctx, tx, scanConn, q+` ORDER BY created_at DESC, id DESC LIMIT 200`)
}

func updateConn(ctx context.Context, tx pgx.Tx, c *Connection, now time.Time) error {
	settings, err := json.Marshal(c.Settings)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE connect.connections SET status=$2, display_name=$3, settings=$4, pause_reason=$5, ops_killed=$6,
		ops_killed_reason=$7, clearing_account_code=$8, disconnected_at=$9, updated_at=$10, version = version + 1
		WHERE id = $1`, c.ID, c.Status, c.DisplayName, settings, c.PauseReason, c.OpsKilled, c.OpsKilledReason,
		c.ClearingAccountCode, c.DisconnectedAt, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.NotFound("connection", c.ID)
	}
	c.Version++
	c.UpdatedAt = now
	return nil
}

// recordOutcome updates the connection's health counters after a sync call.
func recordOutcome(ctx context.Context, tx pgx.Tx, id uuid.UUID, ok bool, code, msg string, rateLimitedUntil *time.Time, now time.Time) (int, error) {
	var failures int
	var err error
	if ok {
		err = tx.QueryRow(ctx, `UPDATE connect.connections SET last_success_at=$2, consecutive_failures=0, rate_limited_until=NULL,
			updated_at=$2 WHERE id=$1 RETURNING consecutive_failures`, id, now).Scan(&failures)
	} else {
		err = tx.QueryRow(ctx, `UPDATE connect.connections SET last_error_code=$2, last_error=left($3, 500), last_error_at=$4,
			consecutive_failures = consecutive_failures + 1, rate_limited_until = coalesce($5, rate_limited_until), updated_at=$4
			WHERE id=$1 RETURNING consecutive_failures`, id, code, msg, now, rateLimitedUntil).Scan(&failures)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return failures, err
}

func setConnError(ctx context.Context, tx pgx.Tx, id uuid.UUID, code, msg string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.connections SET status='error', last_error_code=$2, last_error=left($3,500), last_error_at=$4,
		updated_at=$4, version = version + 1 WHERE id=$1 AND status IN ('active','paused')`, id, code, msg, now)
	return err
}

func setNextPoll(ctx context.Context, tx pgx.Tx, id uuid.UUID, column string, at time.Time) error {
	switch column {
	case "next_orders_poll_at", "next_payouts_poll_at", "next_reconcile_at":
	default:
		return errors.New("connect: unknown poll column")
	}
	_, err := tx.Exec(ctx, `UPDATE connect.connections SET `+column+` = $2 WHERE id = $1`, id, at)
	return err
}

// --- credentials ------------------------------------------------------------------------------------------------

type credRow struct {
	ID            uuid.UUID
	ConnectionID  uuid.UUID
	SealedAccess  string
	SealedRefresh string
	SealedExtra   string
	TokenHint     string
	KeyID         string
	Scopes        []string
	ExpiresAt     *time.Time
	RefreshedAt   *time.Time
}

func upsertCred(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c credRow, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO connect.credentials (id, tenant_id, connection_id, sealed_access, sealed_refresh, sealed_extra,
		token_hint, key_id, scopes, expires_at, refreshed_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$12)
		ON CONFLICT (tenant_id, connection_id) DO UPDATE SET sealed_access=EXCLUDED.sealed_access, sealed_refresh=EXCLUDED.sealed_refresh,
		  sealed_extra=EXCLUDED.sealed_extra, token_hint=EXCLUDED.token_hint, key_id=EXCLUDED.key_id, scopes=EXCLUDED.scopes,
		  expires_at=EXCLUDED.expires_at, refreshed_at=EXCLUDED.refreshed_at, updated_at=EXCLUDED.updated_at`,
		ids.New(), tid, c.ConnectionID, c.SealedAccess, c.SealedRefresh, c.SealedExtra, c.TokenHint, c.KeyID, c.Scopes, c.ExpiresAt,
		c.RefreshedAt, now)
	return err
}

func getCred(ctx context.Context, tx pgx.Tx, connID uuid.UUID) (credRow, error) {
	var c credRow
	err := tx.QueryRow(ctx, `SELECT id, connection_id, sealed_access, sealed_refresh, sealed_extra, token_hint, key_id, scopes,
		expires_at, refreshed_at FROM connect.credentials WHERE connection_id = $1`, connID).
		Scan(&c.ID, &c.ConnectionID, &c.SealedAccess, &c.SealedRefresh, &c.SealedExtra, &c.TokenHint, &c.KeyID, &c.Scopes, &c.ExpiresAt, &c.RefreshedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, apperr.Unprocessable("credentials_missing", "the connection has no credentials; reconnect it")
	}
	return c, err
}

func deleteCred(ctx context.Context, tx pgx.Tx, connID uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM connect.credentials WHERE connection_id = $1`, connID)
	return err
}

// --- oauth states -----------------------------------------------------------------------------------------------

type stateRow struct {
	ID             uuid.UUID
	Platform       string
	SealedVerifier string
	RedirectURI    string
	ReturnURL      string
	ShopDomain     string
	DisplayName    string
	Settings       json.RawMessage
	CreatedBy      string
	ConnectionID   *uuid.UUID
	ExpiresAt      time.Time
	UsedAt         *time.Time
	// ReconnectID: this round trip renews an existing connection's credentials (reconnect.go).
	ReconnectID *uuid.UUID
	// Consent binding (consent.go): BindHash is the digest of the nonce in the starting browser's cookie;
	// SealedPending a grant waiting for that browser or for the starter's confirmation (ConfirmHash: the digest of
	// the one-time token sent to the browser that came back without the cookie).
	BindHash       string
	ConfirmHash    string
	SealedPending  string
	PendingAt      *time.Time
	PendingAccount string
	// Shop verification (P2k, woo_verify.go): the digest of the one-time code placed in the shop, failed tries,
	// where the owner reads it, the adapter's handle and why it could not be placed.
	VerifyHash     string
	VerifyAttempts int
	VerifyWhere    string
	VerifyRef      string
	VerifyError    string
}

func insertState(ctx context.Context, tx pgx.Tx, tid uuid.UUID, hash string, s stateRow, now time.Time) error {
	if len(s.Settings) == 0 {
		s.Settings = json.RawMessage(`{}`)
	}
	_, err := tx.Exec(ctx, `INSERT INTO connect.oauth_states (id, tenant_id, platform, state_hash, sealed_verifier, redirect_uri, return_url,
		shop_domain, display_name, settings, created_by, expires_at, created_at, reconnect_connection_id, bind_hash)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
		s.ID, tid, s.Platform, hash, s.SealedVerifier, s.RedirectURI, s.ReturnURL, s.ShopDomain, s.DisplayName, []byte(s.Settings),
		s.CreatedBy, s.ExpiresAt, now, s.ReconnectID, s.BindHash)
	return err
}

const stateCols = `id, platform, sealed_verifier, redirect_uri, return_url, shop_domain, display_name, settings, created_by, connection_id,
	expires_at, used_at, reconnect_connection_id, bind_hash, confirm_hash, sealed_pending, pending_at, pending_account, verify_hash,
	verify_attempts, verify_where, verify_ref, verify_error`

func scanState(row pgx.Row) (stateRow, error) {
	var s stateRow
	var settings []byte
	err := row.Scan(&s.ID, &s.Platform, &s.SealedVerifier, &s.RedirectURI, &s.ReturnURL, &s.ShopDomain, &s.DisplayName, &settings,
		&s.CreatedBy, &s.ConnectionID, &s.ExpiresAt, &s.UsedAt, &s.ReconnectID, &s.BindHash, &s.ConfirmHash, &s.SealedPending,
		&s.PendingAt, &s.PendingAccount, &s.VerifyHash, &s.VerifyAttempts, &s.VerifyWhere, &s.VerifyRef, &s.VerifyError)
	s.Settings = settings
	return s, err
}

func stateByHash(ctx context.Context, tx pgx.Tx, hash string) (stateRow, error) {
	s, err := scanState(tx.QueryRow(ctx, `SELECT `+stateCols+` FROM connect.oauth_states WHERE state_hash = $1 FOR UPDATE`, hash))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, apperr.BadRequest("invalid_state", "unknown or expired connect request; start again")
	}
	return s, err
}

// stateByConfirm finds the pending consent of a confirmation token (tenant tx: another workspace's is not found).
func stateByConfirm(ctx context.Context, tx pgx.Tx, confirmHash string) (stateRow, error) {
	s, err := scanState(tx.QueryRow(ctx, `SELECT `+stateCols+` FROM connect.oauth_states WHERE confirm_hash = $1 FOR UPDATE`, confirmHash))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, apperr.NotFound("pending connection", nil).WithMessage("this connection request is unknown, was already answered, or belongs to another workspace")
	}
	return s, err
}

// useState marks a state used; with connID the round trip is complete (any pending grant and confirmation are dropped).
func useState(ctx context.Context, tx pgx.Tx, id uuid.UUID, connID *uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.oauth_states SET used_at = $2, connection_id = $3, sealed_verifier = '',
		sealed_pending = CASE WHEN $3::uuid IS NULL THEN sealed_pending ELSE '' END,
		confirm_hash = CASE WHEN $3::uuid IS NULL THEN confirm_hash ELSE '' END WHERE id = $1`, id, now, connID)
	return err
}

// parkGrant keeps a sealed grant on the state until the starting browser returns or the starter confirms it;
// confirmHash "" = no confirmation issued yet.
func parkGrant(ctx context.Context, tx pgx.Tx, id uuid.UUID, sealed, account, confirmHash string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.oauth_states SET sealed_pending = $2, pending_account = $3, confirm_hash = $4, pending_at = $5
		WHERE id = $1`, id, sealed, account, confirmHash, now)
	return err
}

// setConfirm records the digest of a confirmation token issued for a pending grant.
func setConfirm(ctx context.Context, tx pgx.Tx, id uuid.UUID, confirmHash string) error {
	_, err := tx.Exec(ctx, `UPDATE connect.oauth_states SET confirm_hash = $2 WHERE id = $1`, id, confirmHash)
	return err
}

// dropPending forgets a pending grant (declined, confirmed, expired or failed): the state stays used.
func dropPending(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE connect.oauth_states SET sealed_pending = '', confirm_hash = '' WHERE id = $1`, id)
	return err
}

// expirePending forgets every pending grant of the tenant older than the confirmation window.
func expirePending(ctx context.Context, tx pgx.Tx, before time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.oauth_states SET sealed_pending = '', confirm_hash = '', pending_account = ''
		WHERE (sealed_pending <> '' OR confirm_hash <> '') AND pending_at < $1`, before)
	return err
}

func routeState(ctx context.Context, tx pgx.Tx, hash string) (uuid.UUID, error) {
	var tid *uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT connect.route_state($1)`, hash).Scan(&tid); err != nil {
		return uuid.Nil, err
	}
	if tid == nil {
		return uuid.Nil, apperr.BadRequest("invalid_state", "unknown or expired connect request; start again")
	}
	return *tid, nil
}

func routeAccount(ctx context.Context, tx pgx.Tx, platform, account string) (uuid.UUID, uuid.UUID, error) {
	var tid, cid uuid.UUID
	err := tx.QueryRow(ctx, `SELECT tenant_id, connection_id FROM connect.route_account($1, $2)`, platform, account).Scan(&tid, &cid)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, uuid.Nil, apperr.NotFound("connection", nil)
	}
	return tid, cid, err
}

// routeAccountAny is the account's most recent connection, disconnected ones included (app/uninstalled).
func routeAccountAny(ctx context.Context, tx pgx.Tx, platform, account string) (uuid.UUID, uuid.UUID, error) {
	var tid, cid uuid.UUID
	err := tx.QueryRow(ctx, `SELECT tenant_id, connection_id FROM connect.route_account_any($1, $2)`, platform, account).Scan(&tid, &cid)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, uuid.Nil, apperr.NotFound("connection", nil)
	}
	return tid, cid, err
}

// routeAccountAll is every connection of the account in every workspace, disconnected ones included (the compliance
// topics: whatever owletly still holds from that account is covered).
func routeAccountAll(ctx context.Context, tx pgx.Tx, platform, account string) ([]dueRow, error) {
	return db.All(ctx, tx, func(row pgx.Row) (r dueRow, err error) {
		err = row.Scan(&r.TenantID, &r.ConnectionID)
		return r, err
	}, `SELECT tenant_id, connection_id FROM connect.route_account_all($1, $2)`, platform, account)
}

type dueRow struct{ TenantID, ConnectionID uuid.UUID }

func dueConnections(ctx context.Context, tx pgx.Tx, kind string, now, cutoff time.Time, limit int) ([]dueRow, error) {
	return db.All(ctx, tx, func(row pgx.Row) (r dueRow, err error) {
		err = row.Scan(&r.TenantID, &r.ConnectionID)
		return r, err
	}, `SELECT tenant_id, connection_id FROM connect.due_connections($1, $2, $3, $4)`, kind, now, cutoff, limit)
}

// --- listing links ----------------------------------------------------------------------------------------------

const linkCols = `id, connection_id, external_listing_id, external_variant_id, inventory_item_id, external_sku, external_barcode,
	external_title, external_price_minor, coalesce(currency,''), channel_status, product_id, status, match_method, buffer_qty, max_qty,
	paused, paused_reason, paused_at, push_dirty, last_pushed_qty, last_pushed_at, last_push_error, push_failures, created_at, updated_at,
	channel_held, issues, issues_at, channel_qty, channel_qty_at, channel_qty_source`

func scanLink(row pgx.Row) (Link, error) {
	var l Link
	var issues []byte
	err := row.Scan(&l.ID, &l.ConnectionID, &l.ExternalListingID, &l.ExternalVariantID, &l.InventoryItemID, &l.ExternalSKU,
		&l.ExternalBarcode, &l.ExternalTitle, &l.ExternalPriceMinor, &l.Currency, &l.ChannelStatus, &l.ProductID, &l.Status,
		&l.MatchMethod, &l.BufferQty, &l.MaxQty, &l.Paused, &l.PausedReason, &l.PausedAt, &l.PushDirty, &l.LastPushedQty,
		&l.LastPushedAt, &l.LastPushError, &l.PushFailures, &l.CreatedAt, &l.UpdatedAt, &l.ChannelHeld, &issues, &l.IssuesAt,
		&l.ChannelQty, &l.ChannelQtyAt, &l.ChannelQtySource)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, apperr.NotFound("listing link", nil)
	}
	if err == nil && len(issues) > 2 {
		err = json.Unmarshal(issues, &l.Issues)
	}
	if l.Issues == nil {
		l.Issues = []commerce.ListingIssue{}
	}
	return l, err
}

// linkMeta is what a catalog pull / publish learned about a link besides its identity (nil = unknown: keep).
type linkMeta struct {
	ChannelHeld *bool
	Issues      []commerce.ListingIssue // non-nil = replace
	ChannelQty  *int64                  // the channel's own count of channel-held stock (P2l)
}

// setLinkMeta records channel-held stock and issues on a link.
func setLinkMeta(ctx context.Context, tx pgx.Tx, id uuid.UUID, m linkMeta, now time.Time) error {
	if m.ChannelHeld != nil {
		if _, err := tx.Exec(ctx, `UPDATE connect.listing_links SET channel_held=$2, push_dirty = push_dirty AND NOT $2,
			dirty_since = CASE WHEN $2 THEN NULL ELSE dirty_since END, updated_at=$3 WHERE id=$1`, id, *m.ChannelHeld, now); err != nil {
			return err
		}
	}
	if m.ChannelQty != nil && *m.ChannelQty >= 0 {
		if _, err := tx.Exec(ctx, `UPDATE connect.listing_links SET channel_qty=$2, channel_qty_at=$3, channel_qty_source='channel', updated_at=$3
			WHERE id=$1 AND channel_held`, id, *m.ChannelQty, now); err != nil {
			return err
		}
	}
	if m.Issues != nil {
		b, err := json.Marshal(m.Issues)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.listing_links SET issues=$2, issues_at=$3, updated_at=$3 WHERE id=$1`, id, b, now); err != nil {
			return err
		}
	}
	return nil
}

func collectLinks(rows pgx.Rows, err error) ([]Link, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Link{}
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func getLink(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Link, error) {
	return scanLink(tx.QueryRow(ctx, `SELECT `+linkCols+` FROM connect.listing_links WHERE id = $1`, id))
}

func linkByVariant(ctx context.Context, tx pgx.Tx, connID uuid.UUID, variantID string) (Link, bool, error) {
	l, err := scanLink(tx.QueryRow(ctx, `SELECT `+linkCols+` FROM connect.listing_links WHERE connection_id = $1 AND external_variant_id = $2`, connID, variantID))
	if apperr.IsNotFound(err) {
		return l, false, nil
	}
	return l, err == nil, err
}

func listLinks(ctx context.Context, tx pgx.Tx, connID uuid.UUID, status string, limit int) ([]Link, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	return collectLinks(tx.Query(ctx, `SELECT `+linkCols+` FROM connect.listing_links WHERE connection_id = $1 AND ($2 = '' OR status = $2)
		ORDER BY status, external_title, external_variant_id LIMIT $3`, connID, status, limit))
}

func linksForProducts(ctx context.Context, tx pgx.Tx, productIDs []uuid.UUID) ([]Link, error) {
	return collectLinks(tx.Query(ctx, `SELECT `+linkCols+` FROM connect.listing_links WHERE product_id = ANY($1) AND status = 'linked'`, productIDs))
}

// upsertLink records a channel variant (catalog pull / publish); the link state (product, status, buffer, pause)
// is only set on insert or when setLink is true.
func upsertLink(ctx context.Context, tx pgx.Tx, tid uuid.UUID, l Link, setLink bool, now time.Time) (Link, error) {
	return scanLink(tx.QueryRow(ctx, `INSERT INTO connect.listing_links (id, tenant_id, connection_id, external_listing_id, external_variant_id,
		inventory_item_id, external_sku, external_barcode, external_title, external_price_minor, currency, channel_status, product_id, status,
		match_method, push_dirty, dirty_since, last_pushed_qty, last_pushed_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,nullif($11,''),$12,$13,$14,$15,$16,CASE WHEN $16 THEN $19::timestamptz END,$17,$18,$19,$19)
		ON CONFLICT (tenant_id, connection_id, external_variant_id) DO UPDATE SET
		  external_listing_id=EXCLUDED.external_listing_id, inventory_item_id=EXCLUDED.inventory_item_id, external_sku=EXCLUDED.external_sku,
		  external_barcode=EXCLUDED.external_barcode, external_title=EXCLUDED.external_title, external_price_minor=EXCLUDED.external_price_minor,
		  currency=EXCLUDED.currency, channel_status=EXCLUDED.channel_status, updated_at=EXCLUDED.updated_at,
		  product_id = CASE WHEN $20 THEN EXCLUDED.product_id ELSE connect.listing_links.product_id END,
		  status = CASE WHEN $20 THEN EXCLUDED.status ELSE connect.listing_links.status END,
		  match_method = CASE WHEN $20 THEN EXCLUDED.match_method ELSE connect.listing_links.match_method END,
		  push_dirty = connect.listing_links.push_dirty OR EXCLUDED.push_dirty,
		  last_pushed_qty = coalesce(EXCLUDED.last_pushed_qty, connect.listing_links.last_pushed_qty),
		  last_pushed_at = coalesce(EXCLUDED.last_pushed_at, connect.listing_links.last_pushed_at)
		RETURNING `+linkCols,
		ids.New(), tid, l.ConnectionID, l.ExternalListingID, l.ExternalVariantID, l.InventoryItemID, l.ExternalSKU, l.ExternalBarcode,
		l.ExternalTitle, l.ExternalPriceMinor, l.Currency, l.ChannelStatus, l.ProductID, l.Status, l.MatchMethod, l.PushDirty,
		l.LastPushedQty, l.LastPushedAt, now, setLink))
}

func updateLink(ctx context.Context, tx pgx.Tx, l *Link, now time.Time) error {
	if l.ChannelHeld {
		l.PushDirty = false // the channel's stock: never pushed
	}
	_, err := tx.Exec(ctx, `UPDATE connect.listing_links SET product_id=$2, status=$3, match_method=$4, buffer_qty=$5, max_qty=$6,
		paused=$7, paused_reason=$8, paused_at=$9, push_dirty=$10, dirty_since = CASE WHEN $10 THEN coalesce(dirty_since, $11) END,
		updated_at=$11, channel_held=$12 WHERE id=$1`, l.ID, l.ProductID, l.Status, l.MatchMethod, l.BufferQty, l.MaxQty, l.Paused, l.PausedReason,
		l.PausedAt, l.PushDirty, now, l.ChannelHeld)
	l.UpdatedAt = now
	return err
}

// markDirtyProducts flags every linked listing of the products; it returns the connections touched.
func markDirtyProducts(ctx context.Context, tx pgx.Tx, productIDs []uuid.UUID, now time.Time) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `UPDATE connect.listing_links SET push_dirty = true, dirty_since = coalesce(dirty_since, $2), updated_at = $2
		WHERE product_id = ANY($1) AND status = 'linked' AND NOT channel_held RETURNING connection_id`, productIDs, now)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	return uniqueIDs(ids), err
}

func markDirtyConnection(ctx context.Context, tx pgx.Tx, connID uuid.UUID, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE connect.listing_links SET push_dirty = true, dirty_since = coalesce(dirty_since, $2), updated_at = $2
		WHERE connection_id = $1 AND status = 'linked' AND NOT channel_held`, connID, now)
	return tag.RowsAffected(), err
}

// forgetPushed marks a product's linked listings on one connection dirty and forgets the quantity last pushed, so the
// next event push sends owletly's quantity even when it did not change (the channel changed its own count).
func forgetPushed(ctx context.Context, tx pgx.Tx, connID, productID uuid.UUID, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE connect.listing_links SET push_dirty = true, dirty_since = coalesce(dirty_since, $3),
		last_pushed_qty = NULL, updated_at = $3 WHERE connection_id = $1 AND product_id = $2 AND status = 'linked' AND NOT channel_held`,
		connID, productID, now)
	return tag.RowsAffected(), err
}

func dirtyLinks(ctx context.Context, tx pgx.Tx, connID uuid.UUID, limit int) ([]Link, error) {
	return collectLinks(tx.Query(ctx, `SELECT `+linkCols+` FROM connect.listing_links WHERE connection_id = $1 AND push_dirty
		AND status = 'linked' AND NOT channel_held ORDER BY dirty_since NULLS FIRST, id LIMIT $2`, connID, limit))
}

// linkPushed records a successful push of q. seenAt is the link's updated_at when the push read it: a link changed
// since (marked dirty again by a reservation, a release, the oversell guard) stays dirty, because q may predate that
// change — clearing it lost the change until the reconcile (BUG found by E2E TestConnect, 2026-12-04).
func linkPushed(ctx context.Context, tx pgx.Tx, id uuid.UUID, q qty.Qty, seenAt, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.listing_links SET push_dirty = (push_dirty AND updated_at <> $4),
		dirty_since = CASE WHEN push_dirty AND updated_at <> $4 THEN dirty_since END, last_pushed_qty=$2, last_pushed_at=$3,
		last_push_error='', push_failures=0, updated_at=$3 WHERE id=$1`, id, q, now, seenAt)
	return err
}

func linkPushFailed(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string, permanent bool, now time.Time) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `UPDATE connect.listing_links SET last_push_error=left($2,500), push_failures=push_failures+1,
		push_dirty = NOT $3, updated_at=$4 WHERE id=$1 RETURNING push_failures`, id, msg, permanent, now).Scan(&n)
	return n, err
}

// --- cursors ----------------------------------------------------------------------------------------------------

func getCursor(ctx context.Context, tx pgx.Tx, connID uuid.UUID, stream string) (string, error) {
	var c string
	err := tx.QueryRow(ctx, `SELECT cursor FROM connect.sync_cursors WHERE connection_id=$1 AND stream=$2`, connID, stream).Scan(&c)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return c, err
}

func setCursor(ctx context.Context, tx pgx.Tx, tid, connID uuid.UUID, stream, cursor string, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO connect.sync_cursors (id, tenant_id, connection_id, stream, cursor, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (tenant_id, connection_id, stream) DO UPDATE SET cursor=EXCLUDED.cursor, updated_at=EXCLUDED.updated_at`,
		ids.New(), tid, connID, stream, cursor, now)
	return err
}

func resetCursors(ctx context.Context, tx pgx.Tx, connID uuid.UUID, streams []string) error {
	_, err := tx.Exec(ctx, `DELETE FROM connect.sync_cursors WHERE connection_id=$1 AND stream = ANY($2)`, connID, streams)
	return err
}

// --- webhook inbox ----------------------------------------------------------------------------------------------

type inboxRow struct {
	WebhookRow
	Body []byte
}

func insertInbox(ctx context.Context, tx pgx.Tx, tid uuid.UUID, w inboxRow) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO connect.webhook_inbox (id, tenant_id, connection_id, platform, event_id, topic, object_id,
		payload_digest, body, status, received_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'received',$10)
		ON CONFLICT (tenant_id, connection_id, event_id) DO NOTHING RETURNING id`,
		w.ID, tid, w.ConnectionID, w.Platform, w.EventID, w.Topic, w.ObjectID, digestHex(w.Body), w.Body, w.ReceivedAt).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}

const inboxCols = `id, connection_id, platform, event_id, topic, object_id, status, attempts, error, body IS NOT NULL, received_at, processed_at`

func scanInbox(row pgx.Row) (WebhookRow, error) {
	var w WebhookRow
	err := row.Scan(&w.ID, &w.ConnectionID, &w.Platform, &w.EventID, &w.Topic, &w.ObjectID, &w.Status, &w.Attempts, &w.Error,
		&w.BodyRetained, &w.ReceivedAt, &w.ProcessedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return w, apperr.NotFound("webhook", nil)
	}
	return w, err
}

func getInbox(ctx context.Context, tx pgx.Tx, id uuid.UUID) (WebhookRow, error) {
	return scanInbox(tx.QueryRow(ctx, `SELECT `+inboxCols+` FROM connect.webhook_inbox WHERE id=$1`, id))
}

func inboxByEvent(ctx context.Context, tx pgx.Tx, eventID string) (WebhookRow, error) {
	return scanInbox(tx.QueryRow(ctx, `SELECT `+inboxCols+` FROM connect.webhook_inbox WHERE event_id=$1 ORDER BY received_at DESC LIMIT 1`, eventID))
}

func listInbox(ctx context.Context, tx pgx.Tx, connID uuid.UUID, limit int) ([]WebhookRow, error) {
	return db.AllOrEmpty(ctx, tx, scanInbox, `SELECT `+inboxCols+` FROM connect.webhook_inbox WHERE connection_id=$1 ORDER BY received_at DESC LIMIT $2`, connID, limit)
}

func finishInbox(ctx context.Context, tx pgx.Tx, id uuid.UUID, status, msg string, dropBody bool, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.webhook_inbox SET status=$2, error=left($3,500), attempts=attempts+1,
		processed_at = CASE WHEN $2 IN ('processed','ignored') THEN $5::timestamptz ELSE processed_at END,
		body = CASE WHEN $4 THEN NULL ELSE body END WHERE id=$1`, id, status, msg, dropBody, now)
	return err
}

// --- runs ---------------------------------------------------------------------------------------------------------

func insertRun(ctx context.Context, tx pgx.Tx, tid uuid.UUID, r SyncRun) error {
	detail := r.Detail
	if len(detail) == 0 {
		detail = json.RawMessage(`{}`)
	}
	_, err := tx.Exec(ctx, `INSERT INTO connect.sync_runs (id, tenant_id, connection_id, kind, trigger, status, items_ok, items_failed,
		error_code, error, detail, started_at, finished_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,left($10,500),$11,$12,$13)`,
		r.ID, tid, r.ConnectionID, r.Kind, r.Trigger, r.Status, r.ItemsOK, r.ItemsFailed, r.ErrorCode, r.Error, []byte(detail), r.StartedAt, r.FinishedAt)
	return err
}

func listRuns(ctx context.Context, tx pgx.Tx, connID uuid.UUID, kind, status string, before *time.Time, limit int) ([]SyncRun, error) {
	rows, err := tx.Query(ctx, `SELECT id, connection_id, kind, trigger, status, items_ok, items_failed, error_code, error, detail,
		started_at, finished_at FROM connect.sync_runs WHERE connection_id=$1 AND ($2 = '' OR kind = $2) AND ($5 = '' OR status = $5)
		AND ($3::timestamptz IS NULL OR started_at < $3) ORDER BY started_at DESC, id DESC LIMIT $4`, connID, kind, before, limit, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SyncRun{}
	for rows.Next() {
		var r SyncRun
		var detail []byte
		if err := rows.Scan(&r.ID, &r.ConnectionID, &r.Kind, &r.Trigger, &r.Status, &r.ItemsOK, &r.ItemsFailed, &r.ErrorCode, &r.Error,
			&detail, &r.StartedAt, &r.FinishedAt); err != nil {
			return nil, err
		}
		if len(detail) > 2 {
			r.Detail = detail
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func runStats(ctx context.Context, tx pgx.Tx, connID uuid.UUID, since time.Time) (total, failed int, err error) {
	err = tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status = 'failed') FROM connect.sync_runs
		WHERE connection_id=$1 AND started_at > $2`, connID, since).Scan(&total, &failed)
	return
}
