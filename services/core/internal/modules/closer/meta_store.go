package closer

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Persistence of one-click Meta connect (migration 0004_meta_connect.sql). Sealed values never leave this file
// except to be opened by the vault in meta_connect.go; the API views (contracts.MetaLogin / MetaAsset) carry hints.

type metaSession struct {
	ID          uuid.UUID
	Kind        string
	StateHash   string
	Mode        string
	ReturnURL   string
	CodeHash    string
	Picks       channel.MetaSimGrant
	Decision    string
	CreatedBy   string
	ExpiresAt   time.Time
	CompletedAt *time.Time
	CreatedAt   time.Time
}

type metaLogin struct {
	ID                  uuid.UUID
	Kind                string
	ExternalID          string
	Name                string
	BusinessID          string
	Mode                string
	SealedToken         string
	TokenHint           string
	KeyID               string
	TokenType           string
	Scopes              []string
	ExpiresAt           *time.Time
	DataAccessExpiresAt *time.Time
	Status              string
	LastCheckedAt       *time.Time
	LastError           string
	CreatedBy           string
	CreatedAt           time.Time
}

type metaAsset struct {
	ID                    uuid.UUID
	LoginID               uuid.UUID
	ChannelAccountID      *uuid.UUID
	Channel               string
	AccountID             string
	ParentID              string
	Name                  string
	Info                  map[string]string
	SealedToken           string
	TokenHint             string
	KeyID                 string
	TokenExpiresAt        *time.Time
	TokenValid            bool
	TokenCheckedAt        *time.Time
	SubscribedFields      []string
	SubscriptionState     string
	SubscriptionCheckedAt *time.Time
	RegistrationState     string
	SignupAt              *time.Time
	RegisteredAt          *time.Time
	SealedPIN             string
	Status                string
	LastError             string
	NextCheckAt           *time.Time
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// Meta login / asset statuses.
const (
	MetaActive         = "active"
	MetaReauthRequired = "reauth_required"
	MetaDisconnected   = "disconnected"
)

// Subscription and registration states.
const (
	SubUnknown      = "unknown"
	SubSubscribed   = "subscribed"
	SubPartial      = "partial"
	SubFailed       = "failed"
	SubUnsubscribed = "unsubscribed"

	RegNotApplicable = "not_applicable"
	RegPending       = "pending"
	RegRegistered    = "registered"
	RegFailed        = "failed"
	RegExpired       = "expired"
)

// --- sessions -------------------------------------------------------------------------------------------------------

func (store) insertMetaSession(ctx context.Context, tx pgx.Tx, tid uuid.UUID, s metaSession) error {
	_, err := tx.Exec(ctx, `INSERT INTO closer.meta_sessions (id, tenant_id, kind, state_hash, mode, return_url, created_by, expires_at, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, s.ID, tid, s.Kind, s.StateHash, s.Mode, s.ReturnURL, s.CreatedBy, s.ExpiresAt, s.CreatedAt)
	return err
}

func (store) metaSessionByHash(ctx context.Context, tx pgx.Tx, hash string, lock bool) (metaSession, bool, error) {
	q := `SELECT id, kind, state_hash, mode, return_url, code_hash, picks, decision, created_by, expires_at, completed_at, created_at
		FROM closer.meta_sessions WHERE state_hash = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	var s metaSession
	var picks []byte
	err := tx.QueryRow(ctx, q, hash).Scan(&s.ID, &s.Kind, &s.StateHash, &s.Mode, &s.ReturnURL, &s.CodeHash, &picks, &s.Decision,
		&s.CreatedBy, &s.ExpiresAt, &s.CompletedAt, &s.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, false, nil
	}
	if err != nil {
		return s, false, err
	}
	_ = json.Unmarshal(picks, &s.Picks)
	return s, true, nil
}

// setMetaSessionConsent records the TEST consent page's answer once (compare-and-set on an undecided, open session):
// false when another request answered first, so a second "allow" can never replace the first code.
func (store) setMetaSessionConsent(ctx context.Context, tx pgx.Tx, id uuid.UUID, decision, codeHash string, picks channel.MetaSimGrant) (bool, error) {
	b, _ := json.Marshal(picks)
	tag, err := tx.Exec(ctx, `UPDATE closer.meta_sessions SET decision = $2, code_hash = $3, picks = $4
		WHERE id = $1 AND completed_at IS NULL AND decision = ''`, id, decision, codeHash, b)
	return err == nil && tag.RowsAffected() == 1, err
}

func (store) completeMetaSession(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE closer.meta_sessions SET completed_at = $2 WHERE id = $1`, id, at)
	return err
}

// --- logins ---------------------------------------------------------------------------------------------------------

const metaLoginCols = `id, kind, external_id, name, business_id, mode, sealed_token, token_hint, key_id, token_type, scopes, expires_at,
	data_access_expires_at, status, last_checked_at, last_error, created_by, created_at`

func scanMetaLogin(row pgx.Row) (metaLogin, error) {
	var l metaLogin
	err := row.Scan(&l.ID, &l.Kind, &l.ExternalID, &l.Name, &l.BusinessID, &l.Mode, &l.SealedToken, &l.TokenHint, &l.KeyID, &l.TokenType,
		&l.Scopes, &l.ExpiresAt, &l.DataAccessExpiresAt, &l.Status, &l.LastCheckedAt, &l.LastError, &l.CreatedBy, &l.CreatedAt)
	return l, err
}

func (store) metaLoginByRef(ctx context.Context, tx pgx.Tx, kind, externalID string) (metaLogin, bool, error) {
	l, err := scanMetaLogin(tx.QueryRow(ctx, `SELECT `+metaLoginCols+` FROM closer.meta_logins WHERE kind = $1 AND external_id = $2`, kind, externalID))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, false, nil
	}
	return l, err == nil, err
}

func (store) metaLogin(ctx context.Context, tx pgx.Tx, id uuid.UUID) (metaLogin, error) {
	l, err := scanMetaLogin(tx.QueryRow(ctx, `SELECT `+metaLoginCols+` FROM closer.meta_logins WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return l, apperr.NotFound("meta_login", id)
	}
	return l, err
}

func (store) metaLogins(ctx context.Context, tx pgx.Tx, includeDisconnected bool) ([]metaLogin, error) {
	q := `SELECT ` + metaLoginCols + ` FROM closer.meta_logins`
	if !includeDisconnected {
		q += ` WHERE status <> 'disconnected'`
	}
	rows, err := tx.Query(ctx, q+` ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []metaLogin
	for rows.Next() {
		l, err := scanMetaLogin(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// upsertMetaLogin inserts or refreshes a login (unique per tenant, kind and external id).
func (store) upsertMetaLogin(ctx context.Context, tx pgx.Tx, tid uuid.UUID, l metaLogin) (metaLogin, error) {
	if l.Scopes == nil {
		l.Scopes = []string{}
	}
	return scanMetaLogin(tx.QueryRow(ctx, `INSERT INTO closer.meta_logins (id, tenant_id, kind, external_id, name, business_id, mode, sealed_token,
		token_hint, key_id, token_type, scopes, expires_at, data_access_expires_at, status, last_checked_at, last_error, created_by, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,'active',$15,'',$16,$17)
		ON CONFLICT (tenant_id, kind, external_id) DO UPDATE SET name = EXCLUDED.name, business_id = EXCLUDED.business_id,
		  mode = EXCLUDED.mode, sealed_token = EXCLUDED.sealed_token, token_hint = EXCLUDED.token_hint, key_id = EXCLUDED.key_id,
		  token_type = EXCLUDED.token_type, scopes = EXCLUDED.scopes, expires_at = EXCLUDED.expires_at,
		  data_access_expires_at = EXCLUDED.data_access_expires_at, status = 'active', last_checked_at = EXCLUDED.last_checked_at,
		  last_error = ''
		RETURNING `+metaLoginCols, l.ID, tid, l.Kind, l.ExternalID, l.Name, l.BusinessID, l.Mode, l.SealedToken, l.TokenHint, l.KeyID,
		l.TokenType, l.Scopes, l.ExpiresAt, l.DataAccessExpiresAt, l.LastCheckedAt, l.CreatedBy, l.CreatedAt))
}

func (store) updateMetaLogin(ctx context.Context, tx pgx.Tx, l metaLogin) error {
	if l.Scopes == nil {
		l.Scopes = []string{}
	}
	_, err := tx.Exec(ctx, `UPDATE closer.meta_logins SET sealed_token = $2, token_hint = $3, key_id = $4, expires_at = $5,
		data_access_expires_at = $6, status = $7, last_checked_at = $8, last_error = $9, scopes = $10 WHERE id = $1`,
		l.ID, l.SealedToken, l.TokenHint, l.KeyID, l.ExpiresAt, l.DataAccessExpiresAt, l.Status, l.LastCheckedAt, truncate(l.LastError, 500), l.Scopes)
	return err
}

// --- assets ---------------------------------------------------------------------------------------------------------

const metaAssetCols = `id, login_id, channel_account_id, channel, account_id, parent_id, name, info, sealed_token, token_hint, key_id,
	token_expires_at, token_valid, token_checked_at, subscribed_fields, subscription_state, subscription_checked_at, registration_state,
	signup_at, registered_at, sealed_pin, status, last_error, next_check_at, created_at, updated_at`

func scanMetaAsset(row pgx.Row) (metaAsset, error) {
	var a metaAsset
	var info []byte
	err := row.Scan(&a.ID, &a.LoginID, &a.ChannelAccountID, &a.Channel, &a.AccountID, &a.ParentID, &a.Name, &info, &a.SealedToken,
		&a.TokenHint, &a.KeyID, &a.TokenExpiresAt, &a.TokenValid, &a.TokenCheckedAt, &a.SubscribedFields, &a.SubscriptionState,
		&a.SubscriptionCheckedAt, &a.RegistrationState, &a.SignupAt, &a.RegisteredAt, &a.SealedPIN, &a.Status, &a.LastError, &a.NextCheckAt,
		&a.CreatedAt, &a.UpdatedAt)
	if err == nil {
		a.Info = map[string]string{}
		_ = json.Unmarshal(info, &a.Info)
	}
	return a, err
}

func (store) metaAssetByRef(ctx context.Context, tx pgx.Tx, ch, account string) (metaAsset, bool, error) {
	a, err := scanMetaAsset(tx.QueryRow(ctx, `SELECT `+metaAssetCols+` FROM closer.meta_assets WHERE channel = $1 AND account_id = $2`, ch, account))
	if errors.Is(err, pgx.ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

func (store) metaAsset(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (metaAsset, error) {
	q := `SELECT ` + metaAssetCols + ` FROM closer.meta_assets WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	a, err := scanMetaAsset(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return a, apperr.NotFound("meta_asset", id)
	}
	return a, err
}

func (store) metaAssets(ctx context.Context, tx pgx.Tx, includeDisconnected bool) ([]metaAsset, error) {
	q := `SELECT ` + metaAssetCols + ` FROM closer.meta_assets`
	if !includeDisconnected {
		q += ` WHERE status <> 'disconnected'`
	}
	rows, err := tx.Query(ctx, q+` ORDER BY channel, name, account_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []metaAsset
	for rows.Next() {
		a, err := scanMetaAsset(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// activeAssetsOfChannel lists the active, token-valid assets of a channel (provider fallback for threads that
// carry no page id, e.g. comment replies started by another module).
func (store) activeAssetsOfChannel(ctx context.Context, tx pgx.Tx, ch string) ([]metaAsset, error) {
	rows, err := tx.Query(ctx, `SELECT `+metaAssetCols+` FROM closer.meta_assets WHERE channel = $1 AND status = 'active' AND token_valid
		ORDER BY created_at LIMIT 2`, ch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []metaAsset
	for rows.Next() {
		a, err := scanMetaAsset(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// upsertMetaAsset inserts or refreshes an asset (unique per tenant, channel and account id).
func (store) upsertMetaAsset(ctx context.Context, tx pgx.Tx, tid uuid.UUID, a metaAsset) (metaAsset, error) {
	info, _ := json.Marshal(nonNilMap(a.Info))
	if a.SubscribedFields == nil {
		a.SubscribedFields = []string{}
	}
	return scanMetaAsset(tx.QueryRow(ctx, `INSERT INTO closer.meta_assets (id, tenant_id, login_id, channel_account_id, channel, account_id,
		parent_id, name, info, sealed_token, token_hint, key_id, token_expires_at, token_valid, token_checked_at, subscribed_fields,
		subscription_state, subscription_checked_at, registration_state, signup_at, registered_at, sealed_pin, status, last_error, next_check_at,
		created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$26)
		ON CONFLICT (tenant_id, channel, account_id) DO UPDATE SET login_id = EXCLUDED.login_id,
		  channel_account_id = coalesce(EXCLUDED.channel_account_id, closer.meta_assets.channel_account_id), parent_id = EXCLUDED.parent_id,
		  name = EXCLUDED.name, info = EXCLUDED.info, sealed_token = EXCLUDED.sealed_token, token_hint = EXCLUDED.token_hint,
		  key_id = EXCLUDED.key_id, token_expires_at = EXCLUDED.token_expires_at, token_valid = EXCLUDED.token_valid,
		  token_checked_at = EXCLUDED.token_checked_at, subscribed_fields = EXCLUDED.subscribed_fields,
		  subscription_state = EXCLUDED.subscription_state, subscription_checked_at = EXCLUDED.subscription_checked_at,
		  registration_state = EXCLUDED.registration_state,
		  signup_at = coalesce(EXCLUDED.signup_at, closer.meta_assets.signup_at), registered_at = coalesce(EXCLUDED.registered_at, closer.meta_assets.registered_at),
		  sealed_pin = CASE WHEN EXCLUDED.sealed_pin <> '' THEN EXCLUDED.sealed_pin ELSE closer.meta_assets.sealed_pin END,
		  status = EXCLUDED.status, last_error = EXCLUDED.last_error, next_check_at = EXCLUDED.next_check_at, updated_at = EXCLUDED.updated_at
		RETURNING `+metaAssetCols, a.ID, tid, a.LoginID, a.ChannelAccountID, a.Channel, a.AccountID, a.ParentID, a.Name, info, a.SealedToken,
		a.TokenHint, a.KeyID, a.TokenExpiresAt, a.TokenValid, a.TokenCheckedAt, a.SubscribedFields, a.SubscriptionState, a.SubscriptionCheckedAt,
		a.RegistrationState, a.SignupAt, a.RegisteredAt, a.SealedPIN, a.Status, truncate(a.LastError, 500), a.NextCheckAt, a.UpdatedAt))
}

func (store) updateMetaAsset(ctx context.Context, tx pgx.Tx, a metaAsset) error {
	info, _ := json.Marshal(nonNilMap(a.Info))
	if a.SubscribedFields == nil {
		a.SubscribedFields = []string{}
	}
	_, err := tx.Exec(ctx, `UPDATE closer.meta_assets SET channel_account_id = $2, name = $3, info = $4, sealed_token = $5, token_hint = $6,
		key_id = $7, token_expires_at = $8, token_valid = $9, token_checked_at = $10, subscribed_fields = $11, subscription_state = $12,
		subscription_checked_at = $13, registration_state = $14, registered_at = $15, sealed_pin = $16, status = $17, last_error = $18,
		next_check_at = $19 WHERE id = $1`,
		a.ID, a.ChannelAccountID, a.Name, info, a.SealedToken, a.TokenHint, a.KeyID, a.TokenExpiresAt, a.TokenValid, a.TokenCheckedAt,
		a.SubscribedFields, a.SubscriptionState, a.SubscriptionCheckedAt, a.RegistrationState, a.RegisteredAt, a.SealedPIN, a.Status,
		truncate(a.LastError, 500), a.NextCheckAt)
	return err
}

func nonNilMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// --- Conversions API events -------------------------------------------------------------------------------------------

type capiEvent struct {
	ID               uuid.UUID
	EventID          string
	EventName        string
	EventTime        time.Time
	OrderID          *uuid.UUID
	ConversationID   *uuid.UUID
	ActionSource     string
	MessagingChannel string
	DatasetID        string
	ValueMinor       *int64
	Currency         string
	Status           string
	Reason           string
	Attempts         int
	LastAttemptAt    *time.Time
	TestEventCode    bool
	SentAt           *time.Time
	CreatedAt        time.Time
}

// CAPI event statuses.
const (
	CAPIPending = "pending"
	CAPISent    = "sent"
	CAPIFailed  = "failed"
	CAPISkipped = "skipped"
)

const capiCols = `id, event_id, event_name, event_time, order_id, conversation_id, action_source, messaging_channel, dataset_id, value_minor,
	currency, status, reason, attempts, last_attempt_at, test_event_code, sent_at, created_at`

func scanCAPI(row pgx.Row) (capiEvent, error) {
	var e capiEvent
	err := row.Scan(&e.ID, &e.EventID, &e.EventName, &e.EventTime, &e.OrderID, &e.ConversationID, &e.ActionSource, &e.MessagingChannel,
		&e.DatasetID, &e.ValueMinor, &e.Currency, &e.Status, &e.Reason, &e.Attempts, &e.LastAttemptAt, &e.TestEventCode, &e.SentAt, &e.CreatedAt)
	return e, err
}

// insertCAPIEvent records an event once per (tenant, event id); inserted=false when it exists already.
func (store) insertCAPIEvent(ctx context.Context, tx pgx.Tx, tid uuid.UUID, e capiEvent) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO closer.capi_events (id, tenant_id, event_id, event_name, event_time, order_id, conversation_id,
		value_minor, currency, status, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'pending',$10,$10)
		ON CONFLICT (tenant_id, event_id) DO NOTHING`, e.ID, tid, e.EventID, e.EventName, e.EventTime, e.OrderID, e.ConversationID,
		e.ValueMinor, e.Currency, e.CreatedAt)
	return err == nil && tag.RowsAffected() == 1, err
}

func (store) capiEventByKey(ctx context.Context, tx pgx.Tx, eventID string, lock bool) (capiEvent, bool, error) {
	q := `SELECT ` + capiCols + ` FROM closer.capi_events WHERE event_id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	e, err := scanCAPI(tx.QueryRow(ctx, q, eventID))
	if errors.Is(err, pgx.ErrNoRows) {
		return e, false, nil
	}
	return e, err == nil, err
}

func (store) updateCAPIEvent(ctx context.Context, tx pgx.Tx, e capiEvent) error {
	_, err := tx.Exec(ctx, `UPDATE closer.capi_events SET action_source = $2, messaging_channel = $3, dataset_id = $4, status = $5,
		reason = $6, attempts = $7, last_attempt_at = $8, test_event_code = $9, sent_at = $10, value_minor = $11, currency = $12 WHERE id = $1`,
		e.ID, e.ActionSource, e.MessagingChannel, e.DatasetID, e.Status, truncate(e.Reason, 500), e.Attempts, e.LastAttemptAt, e.TestEventCode,
		e.SentAt, e.ValueMinor, e.Currency)
	return err
}

func (store) capiEvents(ctx context.Context, tx pgx.Tx, orderID *uuid.UUID, since time.Time, limit int) ([]capiEvent, error) {
	q := `SELECT ` + capiCols + ` FROM closer.capi_events WHERE event_time >= $1`
	args := []any{since}
	if orderID != nil {
		q += ` AND order_id = $2`
		args = append(args, *orderID)
	}
	rows, err := tx.Query(ctx, q+` ORDER BY event_time DESC LIMIT `+strconv.Itoa(limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []capiEvent
	for rows.Next() {
		e, err := scanCAPI(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (store) capiCounts(ctx context.Context, tx pgx.Tx, since time.Time) (sent, failed, pending int, err error) {
	err = tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status = 'sent' AND coalesce(last_attempt_at, created_at) >= $1),
		count(*) FILTER (WHERE status = 'failed' AND coalesce(last_attempt_at, created_at) >= $1),
		count(*) FILTER (WHERE status = 'pending') FROM closer.capi_events`, since).Scan(&sent, &failed, &pending)
	return
}

// privateReplyState reports whether a private reply to a comment was already sent (or is being sent) and when the
// comment arrived (nil when closer never received it).
func (store) privateReplyState(ctx context.Context, tx pgx.Tx, commentID string) (bool, *time.Time, error) {
	var replied bool
	var at *time.Time
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM closer.messages WHERE direction = 'out' AND payload->>'comment_id' = $1
		AND status <> 'failed'), (SELECT min(created_at) FROM closer.messages WHERE direction = 'in' AND provider_message_id = 'comment:' || $1)`,
		commentID).Scan(&replied, &at)
	return replied, at, err
}
