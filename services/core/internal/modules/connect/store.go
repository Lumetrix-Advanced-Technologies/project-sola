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
	rows, err := tx.Query(ctx, q+` ORDER BY created_at DESC, id DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Connection
	for rows.Next() {
		c, err := scanConn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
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
	rows, err := tx.Query(ctx, `SELECT tenant_id, connection_id FROM connect.route_account_all($1, $2)`, platform, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []dueRow
	for rows.Next() {
		var r dueRow
		if err := rows.Scan(&r.TenantID, &r.ConnectionID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type dueRow struct{ TenantID, ConnectionID uuid.UUID }

func dueConnections(ctx context.Context, tx pgx.Tx, kind string, now, cutoff time.Time, limit int) ([]dueRow, error) {
	rows, err := tx.Query(ctx, `SELECT tenant_id, connection_id FROM connect.due_connections($1, $2, $3, $4)`, kind, now, cutoff, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []dueRow
	for rows.Next() {
		var r dueRow
		if err := rows.Scan(&r.TenantID, &r.ConnectionID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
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

// --- order links ------------------------------------------------------------------------------------------------

const orderLinkCols = `id, connection_id, external_order_id, external_number, order_id, state, external_status, payment_status,
	platform_collected, fulfilled_by_channel, total_minor, coalesce(currency,''), payment_recorded, fulfillment_pushed_at, import_error,
	attempts, placed_at, last_synced_at, created_at, payment_method, tax_minor, fee_minor, fee_entry_id, collected_at, settled_payout_id,
	settled_at, settlement, channel_carrier, channel_tracking, channel_label_ref, rts_at, skip_reason, dismissed_by, dismissed_reason,
	dismissed_at, payment_ref, refund_recorded_at, status_sync_error, status_sync_failed_at, fulfillment_due_at, fulfillment_error,
	pii_redacted_at, rts_requested_at, rts_error, reduced_minor, fulfillment_retry_at, closed_at, channel_remitted_tax_minor,
	dismiss_requested_at, dismiss_requested_by, dismiss_request_reason`

func scanOrderLink(row pgx.Row) (OrderLink, error) {
	var o OrderLink
	err := row.Scan(&o.ID, &o.ConnectionID, &o.ExternalOrderID, &o.ExternalNumber, &o.OrderID, &o.State, &o.ExternalStatus,
		&o.PaymentStatus, &o.PlatformCollected, &o.FulfilledByChannel, &o.TotalMinor, &o.Currency, &o.PaymentRecorded,
		&o.FulfillmentPushedAt, &o.ImportError, &o.Attempts, &o.PlacedAt, &o.LastSyncedAt, &o.CreatedAt, &o.PaymentMethod, &o.TaxMinor,
		&o.FeeMinor, &o.FeeEntryID, &o.CollectedAt, &o.SettledPayoutID, &o.SettledAt, &o.Settlement, &o.ChannelCarrier, &o.ChannelTracking,
		&o.ChannelLabelRef, &o.RTSAt, &o.SkipReason, &o.DismissedBy, &o.DismissedReason, &o.DismissedAt, &o.PaymentRef, &o.RefundRecordedAt,
		&o.StatusSyncError, &o.StatusSyncFailedAt, &o.FulfillmentDueAt, &o.FulfillmentError, &o.PIIRedactedAt, &o.RTSRequestedAt, &o.RTSError,
		&o.ReducedMinor, &o.FulfillmentRetryAt, &o.ClosedAt, &o.ChannelRemittedTaxMinor, &o.DismissRequestedAt, &o.DismissRequestedBy,
		&o.DismissRequestReason)
	o.RTSPending = o.RTSRequestedAt != nil && o.RTSAt == nil
	if errors.Is(err, pgx.ErrNoRows) {
		return o, apperr.NotFound("order link", nil)
	}
	return o, err
}

// orderLinkQuery filters GET /v1/connect/orders (2026-12-05: order_id, keyset paging beyond 100).
type orderLinkQuery struct {
	ConnID  *uuid.UUID
	OrderID *uuid.UUID
	State   string
	After   *orderLinkCursor
	Limit   int
}

type orderLinkCursor struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

// queryOrderLinks lists order links newest first (Limit rows; the caller asks one more to know if a page follows).
func queryOrderLinks(ctx context.Context, tx pgx.Tx, q orderLinkQuery) ([]OrderLink, error) {
	var at *time.Time
	var after *uuid.UUID
	if q.After != nil {
		at, after = &q.After.At, &q.After.ID
	}
	rows, err := tx.Query(ctx, `SELECT `+orderLinkCols+` FROM connect.order_links WHERE ($1::uuid IS NULL OR connection_id = $1)
		AND ($2 = '' OR state = $2) AND ($3::uuid IS NULL OR order_id = $3)
		AND ($4::timestamptz IS NULL OR (created_at, id) < ($4, $5::uuid)) ORDER BY created_at DESC, id DESC LIMIT $6`,
		q.ConnID, q.State, q.OrderID, at, after, q.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OrderLink{}
	for rows.Next() {
		o, err := scanOrderLink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func getOrderLink(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (OrderLink, error) {
	q := `SELECT ` + orderLinkCols + ` FROM connect.order_links WHERE id=$1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanOrderLink(tx.QueryRow(ctx, q, id))
}

func orderLinkByExternal(ctx context.Context, tx pgx.Tx, connID uuid.UUID, ext string, forUpdate bool) (OrderLink, bool, error) {
	q := `SELECT ` + orderLinkCols + ` FROM connect.order_links WHERE connection_id=$1 AND external_order_id=$2`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	o, err := scanOrderLink(tx.QueryRow(ctx, q, connID, ext))
	if apperr.IsNotFound(err) {
		return o, false, nil
	}
	return o, err == nil, err
}

func orderLinkByOrder(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (OrderLink, bool, error) {
	o, err := scanOrderLink(tx.QueryRow(ctx, `SELECT `+orderLinkCols+` FROM connect.order_links WHERE order_id=$1`, orderID))
	if apperr.IsNotFound(err) {
		return o, false, nil
	}
	return o, err == nil, err
}

func upsertOrderLink(ctx context.Context, tx pgx.Tx, tid uuid.UUID, o OrderLink, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO connect.order_links (id, tenant_id, connection_id, external_order_id, external_number, order_id, state,
		external_status, payment_status, platform_collected, fulfilled_by_channel, total_minor, currency, payment_recorded, import_error,
		attempts, placed_at, last_synced_at, created_at, updated_at, payment_method, tax_minor, fee_minor, skip_reason, payment_ref, closed_at,
		channel_remitted_tax_minor)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,nullif($13,''),$14,$15,$16,$17,$18,$18,$18,left($19,80),$20,$21,$22,$23,
		  CASE WHEN $8 IN ('delivered','cancelled','returned','refunded') THEN $18::timestamptz END, $24)
		ON CONFLICT (tenant_id, connection_id, external_order_id) DO UPDATE SET external_number=EXCLUDED.external_number,
		  closed_at=CASE WHEN EXCLUDED.external_status IN ('delivered','cancelled','returned','refunded')
		    THEN coalesce(connect.order_links.closed_at, EXCLUDED.last_synced_at) END,
		  order_id=coalesce(EXCLUDED.order_id, connect.order_links.order_id), state=EXCLUDED.state, external_status=EXCLUDED.external_status,
		  payment_status=EXCLUDED.payment_status, platform_collected=EXCLUDED.platform_collected, fulfilled_by_channel=EXCLUDED.fulfilled_by_channel,
		  total_minor=EXCLUDED.total_minor, currency=EXCLUDED.currency,
		  payment_recorded=connect.order_links.payment_recorded OR EXCLUDED.payment_recorded, import_error=EXCLUDED.import_error,
		  attempts=connect.order_links.attempts + 1, last_synced_at=EXCLUDED.last_synced_at, updated_at=EXCLUDED.updated_at,
		  payment_method=EXCLUDED.payment_method, tax_minor=EXCLUDED.tax_minor, channel_remitted_tax_minor=EXCLUDED.channel_remitted_tax_minor,
		  fee_minor=CASE WHEN connect.order_links.fee_entry_id IS NULL THEN EXCLUDED.fee_minor ELSE connect.order_links.fee_minor END,
		  skip_reason=EXCLUDED.skip_reason,
		  payment_ref=CASE WHEN connect.order_links.payment_ref <> '' THEN connect.order_links.payment_ref ELSE EXCLUDED.payment_ref END`,
		ids.New(), tid, o.ConnectionID, o.ExternalOrderID, o.ExternalNumber, o.OrderID, o.State, o.ExternalStatus, o.PaymentStatus,
		o.PlatformCollected, o.FulfilledByChannel, o.TotalMinor, o.Currency, o.PaymentRecorded, o.ImportError, max(o.Attempts, 1),
		o.PlacedAt, now, o.PaymentMethod, o.TaxMinor, max(o.FeeMinor, 0), o.SkipReason, o.PaymentRef, max(o.ChannelRemittedTaxMinor, 0))
	return err
}

func setOrderLinkPaymentRef(ctx context.Context, tx pgx.Tx, id uuid.UUID, ref string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET payment_ref=$2, updated_at=$3 WHERE id=$1 AND payment_ref=''`, id, ref, now)
	return err
}

func setStatusSyncError(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET status_sync_error=left($2,480), status_sync_failed_at=$3, updated_at=$3
		WHERE id=$1`, id, msg, now)
	return err
}

func clearStatusSyncError(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET status_sync_error='', status_sync_failed_at=NULL, updated_at=$2
		WHERE id=$1 AND (status_sync_error <> '' OR status_sync_failed_at IS NOT NULL)`, id, now)
	return err
}

// orderLinksToResync are the links to pull again: imported orders whose last status sync failed, and failed imports
// whose error may pass (a dependency, not the order: module_killed, unavailable, timeout, internal), oldest first.
// A link is retried at most every minute.
func orderLinksToResync(ctx context.Context, tx pgx.Tx, connID uuid.UUID, now time.Time, limit int) ([]OrderLink, error) {
	rows, err := tx.Query(ctx, `SELECT `+orderLinkCols+` FROM connect.order_links WHERE connection_id=$1
		AND ((status_sync_error <> '' AND order_id IS NOT NULL AND status_sync_failed_at < $2)
		  OR (state='failed' AND last_synced_at < $2 AND (import_error LIKE 'module_killed:%' OR import_error LIKE 'unavailable:%'
		      OR import_error LIKE 'timeout:%' OR import_error LIKE 'internal:%' OR import_error LIKE 'canceled:%')))
		ORDER BY coalesce(status_sync_failed_at, last_synced_at), id LIMIT $3`, connID, now.Add(-time.Minute), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OrderLink{}
	for rows.Next() {
		o, err := scanOrderLink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func setOrderLinkPayment(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET payment_recorded=true, collected_at=coalesce(collected_at, $2), updated_at=$2
		WHERE id=$1`, id, now)
	return err
}

func setOrderLinkFee(ctx context.Context, tx pgx.Tx, id uuid.UUID, fee int64, entry uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET fee_minor=$2, fee_entry_id=$3, updated_at=$4 WHERE id=$1`, id, fee, entry, now)
	return err
}

// settleOrderLinks marks channel-collected orders settled (by a payout or a manual settlement).
func settleOrderLinks(ctx context.Context, tx pgx.Tx, connID uuid.UUID, externalIDs []string, payoutID *uuid.UUID, kind string, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE connect.order_links SET settled_payout_id=$3, settled_at=$5, settlement=$4, updated_at=$5
		WHERE connection_id=$1 AND external_order_id = ANY($2) AND settled_at IS NULL`, connID, externalIDs, payoutID, kind, now)
	return tag.RowsAffected(), err
}

func setOrderLinkRTS(ctx context.Context, tx pgx.Tx, id uuid.UUID, f commerce.Fulfillment, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET channel_carrier=left($2,80), channel_tracking=left($3,120),
		channel_label_ref=left($4,120), rts_at=coalesce(rts_at, $5), rts_error='', updated_at=$5 WHERE id=$1`, id, f.Carrier, f.TrackingNumber,
		orDefault(f.LabelRef, f.ExternalID), now)
	return err
}

// setRTSQueued records a ready-to-ship request waiting for the channel (a transient failure left it to the job):
// the order link shows it pending (rts_requested_at, rts_pending) with why (rts_error) until it is ready to ship.
func setRTSQueued(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET rts_requested_at=coalesce(rts_requested_at, $3), rts_error=left($2,480),
		updated_at=$3 WHERE id=$1 AND rts_at IS NULL`, id, msg, now)
	return err
}

// setRTSFailed ends a queued request that cannot succeed (refused, or retries exhausted): no longer pending, the
// error stays for the owner (who may ask again).
func setRTSFailed(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET rts_requested_at=NULL, rts_error=left($2,480), updated_at=$3
		WHERE id=$1 AND rts_at IS NULL`, id, msg, now)
	return err
}

func setOrderLinkFulfilled(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET fulfillment_pushed_at=$2, fulfillment_error='', fulfillment_retry_at=NULL,
		updated_at=$2 WHERE id=$1`, id, now)
	return err
}

// markFulfillmentDue records that owletly owes the channel a shipment of a merchant-shipped order (dispatched, or
// its tracking changed): due until pushed, retried by the tick (catch-up) from fulfillment_retry_at.
func markFulfillmentDue(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE connect.order_links SET fulfillment_due_at=coalesce(fulfillment_due_at, $2), fulfillment_retry_at=$2,
		fulfillment_error='', updated_at=$2 WHERE order_id=$1 AND NOT fulfilled_by_channel AND fulfillment_pushed_at IS NULL`, orderID, now)
	return tag.RowsAffected() > 0, err
}

// setFulfillmentRetry records why a due fulfillment was not pushed and when the tick tries again (nil = not by
// itself: a refusal the owner fixes, e.g. with a new tracking number, which marks it due again).
func setFulfillmentRetry(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string, retryAt *time.Time, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET fulfillment_error=left($2,480), fulfillment_retry_at=$3, updated_at=$4
		WHERE id=$1 AND fulfillment_pushed_at IS NULL AND fulfillment_due_at IS NOT NULL`, id, msg, retryAt, now)
	return err
}

// clearFulfillmentDue drops a due fulfillment that has nothing to send (no tracking; the channel ships it).
func clearFulfillmentDue(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET fulfillment_due_at=NULL, fulfillment_retry_at=NULL, fulfillment_error=left($2,480),
		updated_at=$3 WHERE id=$1 AND fulfillment_pushed_at IS NULL`, id, msg, now)
	return err
}

// dueFulfillments are a connection's fulfillments owed to the channel whose retry time has come, oldest first.
func dueFulfillments(ctx context.Context, tx pgx.Tx, connID uuid.UUID, now time.Time, limit int) ([]OrderLink, error) {
	rows, err := tx.Query(ctx, `SELECT `+orderLinkCols+` FROM connect.order_links WHERE connection_id=$1 AND fulfillment_due_at IS NOT NULL
		AND fulfillment_pushed_at IS NULL AND fulfillment_retry_at <= $2 AND order_id IS NOT NULL
		ORDER BY fulfillment_due_at, id LIMIT $3`, connID, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OrderLink{}
	for rows.Next() {
		o, err := scanOrderLink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// rearmFulfillments makes every due fulfillment of a connection eligible now (resume, ops un-kill, "Sync now").
func rearmFulfillments(ctx context.Context, tx pgx.Tx, connID uuid.UUID, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE connect.order_links SET fulfillment_retry_at=$2, updated_at=$2 WHERE connection_id=$1
		AND fulfillment_due_at IS NOT NULL AND fulfillment_pushed_at IS NULL`, connID, now)
	return tag.RowsAffected(), err
}

// rearmSourcing makes every confirmed, unplaced sourcing order of a connection eligible now.
func rearmSourcing(ctx context.Context, tx pgx.Tx, connID uuid.UUID, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE connect.sourcing_orders SET place_retry_at=$2 WHERE connection_id=$1 AND status='confirmed'`, connID, now)
	return tag.RowsAffected(), err
}

type catchUpRow struct {
	TenantID, ConnectionID uuid.UUID
	Kind                   string
}

// catchUpDue lists the connections with fulfillments or sourcing orders to retry now (SECURITY DEFINER, ids only).
func catchUpDue(ctx context.Context, tx pgx.Tx, now time.Time, limit int) ([]catchUpRow, error) {
	rows, err := tx.Query(ctx, `SELECT tenant_id, connection_id, kind FROM connect.catchup_due($1, $2)`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []catchUpRow
	for rows.Next() {
		var r catchUpRow
		if err := rows.Scan(&r.TenantID, &r.ConnectionID, &r.Kind); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func listOrderLinks(ctx context.Context, tx pgx.Tx, connID *uuid.UUID, state string, limit int) ([]OrderLink, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := tx.Query(ctx, `SELECT `+orderLinkCols+` FROM connect.order_links WHERE ($1::uuid IS NULL OR connection_id = $1)
		AND ($2 = '' OR state = $2) ORDER BY created_at DESC, id DESC LIMIT $3`, connID, state, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OrderLink{}
	for rows.Next() {
		o, err := scanOrderLink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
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
	rows, err := tx.Query(ctx, `SELECT `+inboxCols+` FROM connect.webhook_inbox WHERE connection_id=$1 ORDER BY received_at DESC LIMIT $2`, connID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WebhookRow{}
	for rows.Next() {
		w, err := scanInbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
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

// --- alerts / payouts ---------------------------------------------------------------------------------------------

func insertAlert(ctx context.Context, tx pgx.Tx, tid uuid.UUID, a Alert) error {
	_, err := tx.Exec(ctx, `INSERT INTO connect.oversell_alerts (id, tenant_id, product_id, connection_id, order_id, source, detail,
		links_paused, status, created_at, link_id) VALUES ($1,$2,$3,$4,$5,$6,left($7,500),$8,'open',$9,$10)`,
		a.ID, tid, a.ProductID, a.ConnectionID, a.OrderID, a.Source, a.Detail, a.LinksPaused, a.CreatedAt, a.LinkID)
	return err
}

func listAlerts(ctx context.Context, tx pgx.Tx, status string, limit int) ([]Alert, error) {
	rows, err := tx.Query(ctx, `SELECT id, product_id, connection_id, order_id, source, detail, links_paused, status, created_at,
		resolved_at, resolved_by, link_id FROM connect.oversell_alerts WHERE ($1 = '' OR status = $1) ORDER BY created_at DESC, id DESC LIMIT $2`, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Alert{}
	for rows.Next() {
		var a Alert
		if err := rows.Scan(&a.ID, &a.ProductID, &a.ConnectionID, &a.OrderID, &a.Source, &a.Detail, &a.LinksPaused, &a.Status, &a.CreatedAt,
			&a.ResolvedAt, &a.ResolvedBy, &a.LinkID); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func resolveAlert(ctx context.Context, tx pgx.Tx, id uuid.UUID, by string, now time.Time) (Alert, error) {
	var a Alert
	err := tx.QueryRow(ctx, `UPDATE connect.oversell_alerts SET status='resolved', resolved_at=$2, resolved_by=$3 WHERE id=$1
		RETURNING id, product_id, connection_id, order_id, source, detail, links_paused, status, created_at, resolved_at, resolved_by, link_id`, id, now, by).
		Scan(&a.ID, &a.ProductID, &a.ConnectionID, &a.OrderID, &a.Source, &a.Detail, &a.LinksPaused, &a.Status, &a.CreatedAt, &a.ResolvedAt, &a.ResolvedBy, &a.LinkID)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, apperr.NotFound("alert", id)
	}
	return a, err
}

const payoutCols = `id, connection_id, external_payout_id, status, currency, gross_minor, fees_minor, shipping_minor, refunds_minor,
	adjustments_minor, net_minor, paid_at, posting_status, posting_error, journal_entry_id, created_at, posted_fingerprint, posting_version,
	reversal_entry_ids, prebooked_fees_minor, lines_count`

func scanPayout(row pgx.Row) (Payout, error) {
	var p Payout
	err := row.Scan(&p.ID, &p.ConnectionID, &p.ExternalPayoutID, &p.Status, &p.Currency, &p.GrossMinor, &p.FeesMinor, &p.ShippingMinor,
		&p.RefundsMinor, &p.AdjustmentsMinor, &p.NetMinor, &p.PaidAt, &p.PostingStatus, &p.PostingError, &p.JournalEntryID, &p.CreatedAt,
		&p.postedFingerprint, &p.PostingVersion, &p.ReversalEntryIDs, &p.PrebookedFeesMinor, &p.LinesCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, apperr.NotFound("payout", nil)
	}
	return p, err
}

// upsertPayout records a payout by its external id: a new one is inserted; a known one takes the channel's current
// status and amounts (the posting logic compares them with what was booked). It returns the row.
func upsertPayout(ctx context.Context, tx pgx.Tx, tid uuid.UUID, p Payout, now time.Time) (Payout, error) {
	return scanPayout(tx.QueryRow(ctx, `INSERT INTO connect.payouts (id, tenant_id, connection_id, external_payout_id, status, currency,
		gross_minor, fees_minor, shipping_minor, refunds_minor, adjustments_minor, net_minor, paid_at, posting_status, created_at, updated_at,
		lines_count)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'pending',$14,$14,$15)
		ON CONFLICT (tenant_id, connection_id, external_payout_id) DO UPDATE SET status=EXCLUDED.status, currency=EXCLUDED.currency,
		  gross_minor=EXCLUDED.gross_minor, fees_minor=EXCLUDED.fees_minor, shipping_minor=EXCLUDED.shipping_minor,
		  refunds_minor=EXCLUDED.refunds_minor, adjustments_minor=EXCLUDED.adjustments_minor, net_minor=EXCLUDED.net_minor,
		  paid_at=coalesce(EXCLUDED.paid_at, connect.payouts.paid_at), lines_count=EXCLUDED.lines_count, updated_at=EXCLUDED.updated_at
		RETURNING `+payoutCols,
		p.ID, tid, p.ConnectionID, p.ExternalPayoutID, p.Status, p.Currency, p.GrossMinor, p.FeesMinor, p.ShippingMinor, p.RefundsMinor,
		p.AdjustmentsMinor, p.NetMinor, p.PaidAt, now, p.LinesCount))
}

// replacePayoutLines stores a payout's settlement lines (the channel's latest version).
func replacePayoutLines(ctx context.Context, tx pgx.Tx, tid uuid.UUID, p Payout, lines []commerce.PayoutLine, now time.Time) error {
	if _, err := tx.Exec(ctx, `DELETE FROM connect.payout_lines WHERE payout_id=$1`, p.ID); err != nil {
		return err
	}
	for i, l := range lines {
		typ := l.Type
		switch typ {
		case commerce.PayoutSale, commerce.PayoutRefund, commerce.PayoutFee, commerce.PayoutShipping, commerce.PayoutAdjustment:
		default:
			typ = commerce.PayoutAdjustment
		}
		if _, err := tx.Exec(ctx, `INSERT INTO connect.payout_lines (id, tenant_id, payout_id, connection_id, line_no, type, external_order_id,
			amount_minor, description, created_at) VALUES ($1,$2,$3,$4,$5,$6,left($7,150),$8,left($9,300),$10)`,
			ids.New(), tid, p.ID, p.ConnectionID, i+1, typ, l.ExternalOrderID, l.Amount.Minor, l.Description, now); err != nil {
			return err
		}
	}
	return nil
}

func payoutLines(ctx context.Context, tx pgx.Tx, payoutID uuid.UUID) ([]PayoutLine, error) {
	rows, err := tx.Query(ctx, `SELECT line_no, type, external_order_id, amount_minor, description FROM connect.payout_lines
		WHERE payout_id=$1 ORDER BY line_no`, payoutID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PayoutLine{}
	for rows.Next() {
		var l PayoutLine
		if err := rows.Scan(&l.LineNo, &l.Type, &l.ExternalOrderID, &l.AmountMinor, &l.Description); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func getPayout(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Payout, error) {
	return scanPayout(tx.QueryRow(ctx, `SELECT `+payoutCols+` FROM connect.payouts WHERE id=$1`, id))
}

func setPayoutPosting(ctx context.Context, tx pgx.Tx, id uuid.UUID, status, msg string, entry *uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.payouts SET posting_status=$2, posting_error=left($3,500), journal_entry_id=coalesce($4, journal_entry_id),
		updated_at=$5 WHERE id=$1`, id, status, msg, entry, now)
	return err
}

// setPayoutPosted records a posting (its version, what it was made from and the order fees netted out).
func setPayoutPosted(ctx context.Context, tx pgx.Tx, id uuid.UUID, entry uuid.UUID, fingerprint string, version int, prebooked int64, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.payouts SET posting_status='posted', posting_error='', journal_entry_id=$2, posted_fingerprint=$3,
		posting_version=$4, prebooked_fees_minor=$5, updated_at=$6 WHERE id=$1`, id, entry, fingerprint, version, prebooked, now)
	return err
}

// setPayoutReversed records the reversal of the posted version.
func setPayoutReversed(ctx context.Context, tx pgx.Tx, id uuid.UUID, reversal uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.payouts SET posting_status='reversed', posted_fingerprint='', reversal_entry_ids = array_append(reversal_entry_ids, $2),
		updated_at=$3 WHERE id=$1`, id, reversal, now)
	return err
}

// unsettledPayouts are the payouts whose books state may not match the channel: never posted, failed, reversed, or
// posted from other amounts / another status than the channel shows now.
func pendingPayouts(ctx context.Context, tx pgx.Tx, connID uuid.UUID) ([]Payout, error) {
	rows, err := tx.Query(ctx, `SELECT `+payoutCols+` FROM connect.payouts WHERE connection_id=$1 AND (posting_status <> 'posted'
		OR posted_fingerprint <> (status || ':' || gross_minor || ':' || fees_minor || ':' || shipping_minor || ':' || refunds_minor || ':' ||
		   adjustments_minor || ':' || net_minor)) ORDER BY created_at`, connID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Payout{}
	for rows.Next() {
		p, err := scanPayout(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func listPayouts(ctx context.Context, tx pgx.Tx, connID *uuid.UUID, limit int) ([]Payout, error) {
	rows, err := tx.Query(ctx, `SELECT `+payoutCols+` FROM connect.payouts WHERE ($1::uuid IS NULL OR connection_id=$1)
		ORDER BY created_at DESC, id DESC LIMIT $2`, connID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Payout{}
	for rows.Next() {
		p, err := scanPayout(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// --- app credentials (global) -------------------------------------------------------------------------------------

type appCredRow struct {
	Platform            string
	ClientID            string
	SealedClientSecret  string
	SealedWebhookSecret string
	ClientSecretHint    string
	APIVersion          string
	Extra               map[string]string // public extras (application id, version, pii_role, config id)
	SealedExtra         string            // secret extras, sealed JSON (vault purpose connect:app:<platform>:extra)
	SecretEnvs          map[string]string // the OWLETLY_CONNECT_* variable each secret was read from (names only)
	UpdatedBy           string
	UpdatedAt           time.Time
}

func getAppCred(ctx context.Context, tx pgx.Tx, platform string) (appCredRow, bool, error) {
	var a appCredRow
	var extra, envs []byte
	err := tx.QueryRow(ctx, `SELECT platform, client_id, sealed_client_secret, sealed_webhook_secret, client_secret_hint, api_version,
		updated_by, updated_at, extra, sealed_extra, secret_envs FROM connect.app_credentials WHERE platform=$1`, platform).
		Scan(&a.Platform, &a.ClientID, &a.SealedClientSecret, &a.SealedWebhookSecret, &a.ClientSecretHint, &a.APIVersion, &a.UpdatedBy, &a.UpdatedAt,
			&extra, &a.SealedExtra, &envs)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, false, nil
	}
	if err == nil && len(extra) > 2 {
		err = json.Unmarshal(extra, &a.Extra)
	}
	if err == nil && len(envs) > 2 {
		err = json.Unmarshal(envs, &a.SecretEnvs)
	}
	return a, err == nil, err
}

func upsertAppCred(ctx context.Context, tx pgx.Tx, a appCredRow) error {
	extra := a.Extra
	if extra == nil {
		extra = map[string]string{}
	}
	eb, err := json.Marshal(extra)
	if err != nil {
		return err
	}
	envs := a.SecretEnvs
	if envs == nil {
		envs = map[string]string{}
	}
	nb, err := json.Marshal(envs)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO connect.app_credentials (platform, client_id, sealed_client_secret, sealed_webhook_secret,
		client_secret_hint, api_version, updated_by, updated_at, extra, sealed_extra, secret_envs) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		ON CONFLICT (platform) DO UPDATE SET client_id=EXCLUDED.client_id, sealed_client_secret=EXCLUDED.sealed_client_secret,
		  sealed_webhook_secret=EXCLUDED.sealed_webhook_secret, client_secret_hint=EXCLUDED.client_secret_hint,
		  api_version=EXCLUDED.api_version, updated_by=EXCLUDED.updated_by, updated_at=EXCLUDED.updated_at,
		  extra=EXCLUDED.extra, sealed_extra=EXCLUDED.sealed_extra, secret_envs=EXCLUDED.secret_envs`,
		a.Platform, a.ClientID, a.SealedClientSecret, a.SealedWebhookSecret, a.ClientSecretHint, a.APIVersion, a.UpdatedBy, a.UpdatedAt, eb, a.SealedExtra, nb)
	return err
}

func uniqueIDs(in []uuid.UUID) []uuid.UUID {
	seen := map[uuid.UUID]bool{}
	out := make([]uuid.UUID, 0, len(in))
	for _, id := range in {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}
