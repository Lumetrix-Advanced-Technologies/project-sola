package billing

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// SQL of the action tokens (ADR-0027; tables of migration 0072). Every statement filters on tenant_id (tenant
// transactions under forced RLS). The ledger is append-only: rows are only ever inserted.

// Bucket is one grant of tokens.
type Bucket struct {
	ID             uuid.UUID    `json:"id"`
	TenantID       uuid.UUID    `json:"-"`
	Source         BucketSource `json:"source"` // free_start | grant | plan | pack
	Product        string       `json:"product,omitempty"`
	Tier           string       `json:"tier,omitempty"`
	Pack           string       `json:"pack,omitempty"`
	PeriodStart    *time.Time   `json:"period_start,omitempty"`
	PeriodEnd      *time.Time   `json:"period_end,omitempty"`
	TokensGranted  int64        `json:"tokens_granted"`
	TokensLeft     int64        `json:"tokens_left"`
	ValueMinor     int64        `json:"value_minor"`
	ValueLeftMinor int64        `json:"value_left_minor"`
	Currency       string       `json:"currency,omitempty"`
	Holder         string       `json:"holder,omitempty" ts:"-"`
	Account        string       `json:"account,omitempty" ts:"-"`
	ExpiresAt      time.Time    `json:"expires_at"`
	InvoiceID      *uuid.UUID   `json:"invoice_id,omitempty"`
	GrantKind      string       `json:"grant_kind,omitempty" ts:"'goodwill' | 'compensation' | 'alpha' | 'pilot' | 'correction'"`
	Reason         string       `json:"reason,omitempty"`
	DedupeKey      string       `json:"-"`
	State          string       `json:"state" ts:"'open' | 'expired' | 'refunded'"` // open | expired | refunded
	ClosedAt       *time.Time   `json:"closed_at,omitempty" ts:"-"`
	CreatedBy      string       `json:"created_by" ts:"-"`
	CreatedAt      time.Time    `json:"created_at"`
	UpdatedAt      time.Time    `json:"updated_at" ts:"-"`
	// Rollover: rolled-over plan tokens (D-1131; set on views). RefundableUntil: an untouched pack refundable on request
	// until then (D-1133; set on the workspace's view).
	Rollover        bool       `json:"rollover,omitempty"`
	RefundableUntil *time.Time `json:"refundable_until,omitempty"`
}

// Bucket states.
const (
	BucketOpen     = "open"
	BucketExpired  = "expired"
	BucketRefunded = "refunded"
)

// LedgerKind is one of the ledger kinds below.
type LedgerKind = string

// Ledger kinds.
const (
	LedgerGrant       LedgerKind = "grant"
	LedgerConsume     LedgerKind = "consume"
	LedgerReserve     LedgerKind = "reserve"
	LedgerSettle      LedgerKind = "settle"
	LedgerRelease     LedgerKind = "release"
	LedgerExpire      LedgerKind = "expire"
	LedgerAdjust      LedgerKind = "adjust"
	LedgerRefund      LedgerKind = "refund"
	LedgerDebt        LedgerKind = "debt"
	LedgerWouldRefuse LedgerKind = "would_refuse"
)

// actionOverdraft is the action code of a debt repayment (a consume row whose action id is "<debt row id>:<repayment
// id>": a debt may be repaid in parts, several from the same bucket; repaymentID). A bare debt row id is also accepted.
const actionOverdraft = "overdraft"

// actionRevenueReversal marks a refund row that reverses revenue already recognised (no tokens): a pack refund beyond its
// tokens' unspent value (refundPack). Every other refund row reverses deferred revenue.
const actionRevenueReversal = "revenue_reversal"

// LedgerEntry is one ledger row.
type LedgerEntry struct {
	ID       uuid.UUID  `json:"id"`
	TenantID uuid.UUID  `json:"-"`
	At       time.Time  `json:"at"`
	Kind     LedgerKind `json:"kind"`
	Action   string     `json:"action,omitempty"`
	ActionID string     `json:"action_id,omitempty"`
	BucketID *uuid.UUID `json:"bucket_id,omitempty"`
	Tokens   int64      `json:"tokens"`
	// ValueMinor: the deferred revenue booked (grant of a paid bucket), recognised (consume, settle: usage; expire:
	// breakage) or reversed (refund: negative); 0 for zero-value buckets.
	ValueMinor int64  `json:"value_minor"`
	Currency   string `json:"currency,omitempty"`
	Source     string `json:"source,omitempty" ts:"'free_start' | 'grant' | 'pack' | 'plan'"`
	Mode       string `json:"mode,omitempty" ts:"'enforce' | 'off' | 'shadow'"`
	Actor      string `json:"actor"`
	Reason     string `json:"reason,omitempty"`
	// Billed (read views, not stored): on a customer conversation's rows (auto_reply, ai_chat), what the conversation is
	// billed as: the highest type charged for its action id (founders, 2026-12-12). Upgrade marks the row that charged
	// only the difference of an auto-reply conversation that became an AI chat.
	Billed  string `json:"billed,omitempty" ts:"'auto_reply' | 'ai_chat'"`
	Upgrade bool   `json:"upgrade,omitempty"`
}

// Reasons the meter writes on its own rows.
const (
	// reasonHold marks a reservation's shadow refusal (a would_refuse row of a hold, not of a charge): a conversation's
	// charges never count it.
	reasonHold = "hold"
	// reasonUpgradePrefix + the cheaper action: the row charged only the difference of a conversation upgraded to the
	// dearer action of its pair (auto_reply → ai_chat).
	reasonUpgradePrefix = "upgrade from "
)

// Reservation is tokens held by an action.
type Reservation struct {
	ID            uuid.UUID `json:"id"`
	TenantID      uuid.UUID `json:"-"`
	Action        string    `json:"action"`
	ActionID      string    `json:"action_id"`
	Units         int64     `json:"units"`
	Tokens        int64     `json:"tokens"`
	Mode          string    `json:"mode"`
	State         string    `json:"state"` // held | settled | released | expired
	ExpiresAt     time.Time `json:"expires_at"`
	SettledTokens *int64    `json:"settled_tokens,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Reservation states.
const (
	ResHeld     = "held"
	ResSettled  = "settled"
	ResReleased = "released"
	ResExpired  = "expired"
)

// WorkspaceTier is the tier a workspace holds of one product.
type WorkspaceTier struct {
	ID          uuid.UUID  `json:"id" ts:"-"`
	TenantID    uuid.UUID  `json:"-"`
	Product     string     `json:"product"`
	Tier        string     `json:"tier"`
	Kind        TierKind   `json:"kind"`
	Quantity    int        `json:"quantity"`
	Source      TierSource `json:"source"`
	StartedAt   time.Time  `json:"started_at"`
	PeriodStart *time.Time `json:"period_start,omitempty"`
	PeriodEnd   *time.Time `json:"period_end,omitempty"`
	CreatedAt   time.Time  `json:"created_at" ts:"-"`
	UpdatedAt   time.Time  `json:"updated_at" ts:"-"`
}

// TierSource is one of the tier sources below.
type TierSource = string

// Tier sources.
const (
	TierSourceDefault   TierSource = "default"
	TierSourceMigration TierSource = "migration"
	TierSourceOperator  TierSource = "operator"
	TierSourcePurchase  TierSource = "purchase"
	TierSourcePilot     TierSource = "pilot"
	TierSourceAlpha     TierSource = "alpha"
)

// GrantRequest is an ops grant waiting for a second approver.
type GrantRequest struct {
	ID          uuid.UUID  `json:"id"`
	TenantID    uuid.UUID  `json:"tenant_id"`
	Tokens      int64      `json:"tokens"`
	Kind        string     `json:"kind"`
	Reason      string     `json:"reason"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	Status      string     `json:"status"` // pending | approved | rejected
	RequestedBy string     `json:"requested_by"`
	RequestedAt time.Time  `json:"requested_at"`
	DecidedBy   string     `json:"decided_by,omitempty"`
	DecidedAt   *time.Time `json:"decided_at,omitempty"`
	Note        string     `json:"note,omitempty"`
	BucketID    *uuid.UUID `json:"bucket_id,omitempty"`
}

// lockTokens serialises the token operations of one workspace (the idempotency checks and the bucket spending run
// under it; the buckets are also locked FOR UPDATE in spending order).
func (store) lockTokens(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('billing.tokens:' || $1::text, 0))`, tenantID)
	return err
}

const bucketCols = `id, tenant_id, source, coalesce(product,''), coalesce(tier,''), coalesce(pack,''), period_start, period_end,
	tokens_granted, tokens_left, value_minor, value_left_minor, coalesce(currency,''), coalesce(holder,''), coalesce(account,''),
	expires_at, invoice_id, coalesce(grant_kind,''), coalesce(reason,''), coalesce(dedupe_key,''), state, closed_at, created_by,
	created_at, updated_at`

func scanBucket(row pgx.Row) (Bucket, error) {
	var b Bucket
	err := row.Scan(&b.ID, &b.TenantID, &b.Source, &b.Product, &b.Tier, &b.Pack, &b.PeriodStart, &b.PeriodEnd, &b.TokensGranted,
		&b.TokensLeft, &b.ValueMinor, &b.ValueLeftMinor, &b.Currency, &b.Holder, &b.Account, &b.ExpiresAt, &b.InvoiceID,
		&b.GrantKind, &b.Reason, &b.DedupeKey, &b.State, &b.ClosedAt, &b.CreatedBy, &b.CreatedAt, &b.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Bucket{}, apperr.NotFound("token bucket", nil)
	}
	return b, err
}

func scanBuckets(rows pgx.Rows, err error) ([]Bucket, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Bucket{}
	for rows.Next() {
		b, err := scanBucket(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// insertBucket inserts a bucket; false when its free start, plan period, invoice or dedupe key exists already.
func (store) insertBucket(ctx context.Context, tx pgx.Tx, b Bucket) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO billing.token_buckets (id, tenant_id, source, product, tier, pack, period_start, period_end,
		tokens_granted, tokens_left, value_minor, value_left_minor, currency, holder, account, expires_at, invoice_id, grant_kind, reason,
		dedupe_key, state, created_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,'open',$21,$22,$22) ON CONFLICT DO NOTHING`,
		b.ID, b.TenantID, b.Source, nullStr(b.Product), nullStr(b.Tier), nullStr(b.Pack), b.PeriodStart, b.PeriodEnd, b.TokensGranted,
		b.TokensLeft, b.ValueMinor, b.ValueLeftMinor, nullStr(b.Currency), nullStr(b.Holder), nullStr(b.Account), b.ExpiresAt, b.InvoiceID,
		nullStr(b.GrantKind), nullStr(b.Reason), nullStr(b.DedupeKey), b.CreatedBy, b.CreatedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// updateBucket writes a bucket's balance and state.
func (store) updateBucket(ctx context.Context, tx pgx.Tx, b Bucket, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE billing.token_buckets SET tokens_granted=$3, tokens_left=$4, value_left_minor=$5, state=$6,
		closed_at=$7, updated_at=$8 WHERE tenant_id=$1 AND id=$2`, b.TenantID, b.ID, b.TokensGranted, b.TokensLeft, b.ValueLeftMinor,
		b.State, b.ClosedAt, now)
	return err
}

// bucket loads one bucket (lock: FOR UPDATE).
func (store) bucket(ctx context.Context, tx pgx.Tx, tenantID, id uuid.UUID, lock bool) (Bucket, error) {
	q := `SELECT ` + bucketCols + ` FROM billing.token_buckets WHERE tenant_id=$1 AND id=$2`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanBucket(tx.QueryRow(ctx, q, tenantID, id))
}

// bucketByInvoice loads the bucket a pack invoice created.
func (store) bucketByInvoice(ctx context.Context, tx pgx.Tx, tenantID, invoiceID uuid.UUID, lock bool) (Bucket, error) {
	q := `SELECT ` + bucketCols + ` FROM billing.token_buckets WHERE tenant_id=$1 AND invoice_id=$2`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanBucket(tx.QueryRow(ctx, q, tenantID, invoiceID))
}

// spendable lists the workspace's open, unexpired buckets with tokens left (FOR UPDATE); the caller orders them.
func (store) spendable(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, now time.Time) ([]Bucket, error) {
	return scanBuckets(tx.Query(ctx, `SELECT `+bucketCols+` FROM billing.token_buckets
		WHERE tenant_id=$1 AND state='open' AND tokens_left > 0 AND expires_at > $2 ORDER BY expires_at, created_at, id FOR UPDATE`, tenantID, now))
}

// buckets lists the workspace's buckets (open first, then the newest closed ones), at most limit.
func (store) buckets(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, openOnly bool, limit int) ([]Bucket, error) {
	return scanBuckets(tx.Query(ctx, `SELECT `+bucketCols+` FROM billing.token_buckets WHERE tenant_id=$1 AND ($2 = false OR state='open')
		ORDER BY (state='open') DESC, expires_at, created_at DESC LIMIT $3`, tenantID, openOnly, limit))
}

// dueToExpire lists open buckets that expired at now (FOR UPDATE).
func (store) dueToExpire(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, now time.Time) ([]Bucket, error) {
	return scanBuckets(tx.Query(ctx, `SELECT `+bucketCols+` FROM billing.token_buckets
		WHERE tenant_id=$1 AND state='open' AND expires_at <= $2 ORDER BY expires_at, id FOR UPDATE`, tenantID, now))
}

const ledgerCols = `id, tenant_id, at, kind, action, action_id, bucket_id, tokens, value_minor, coalesce(currency,''), coalesce(source,''),
	coalesce(mode,''), actor, coalesce(reason,'')`

func scanLedger(rows pgx.Rows, err error) ([]LedgerEntry, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LedgerEntry{}
	for rows.Next() {
		var e LedgerEntry
		if err := rows.Scan(&e.ID, &e.TenantID, &e.At, &e.Kind, &e.Action, &e.ActionID, &e.BucketID, &e.Tokens, &e.ValueMinor,
			&e.Currency, &e.Source, &e.Mode, &e.Actor, &e.Reason); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// insertLedger appends one row; false when the (tenant, kind, action, action id, bucket) row exists (a replay).
func (store) insertLedger(ctx context.Context, tx pgx.Tx, e LedgerEntry) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO billing.token_ledger (id, tenant_id, at, kind, action, action_id, bucket_id, tokens, value_minor,
		currency, source, mode, actor, reason) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) ON CONFLICT DO NOTHING`,
		e.ID, e.TenantID, e.At, e.Kind, e.Action, e.ActionID, e.BucketID, e.Tokens, e.ValueMinor, nullStr(e.Currency), nullStr(e.Source),
		nullStr(e.Mode), e.Actor, nullStr(e.Reason))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// actionRows lists the ledger rows of one action (kinds), oldest first.
func (store) actionRows(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, action, actionID string, kinds ...string) ([]LedgerEntry, error) {
	return scanLedger(tx.Query(ctx, `SELECT `+ledgerCols+` FROM billing.token_ledger WHERE tenant_id=$1 AND action=$2 AND action_id=$3
		AND kind = ANY($4) ORDER BY at, id`, tenantID, action, actionID, kinds))
}

// convPaid is what one customer conversation (an action id of a conversation pair, contracts.ConversationActions) has
// been charged so far.
type convPaid struct {
	billed      string // the dearest action charged for it ("" = nothing yet)
	lowerTokens int64  // what the cheaper action cost it (taken, owed or refused in shadow mode): an upgrade pays the rest
}

// conversationPaid reads a conversation's charge rows (consume, settle, debt and would_refuse rows of the pair under its
// action id; a hold's shadow refusal is not a charge).
func (store) conversationPaid(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, lower, higher, actionID string) (convPaid, error) {
	rows, err := tx.Query(ctx, `SELECT action, coalesce(-sum(tokens), 0) FROM billing.token_ledger
		WHERE tenant_id = $1 AND kind IN ('consume', 'settle', 'debt', 'would_refuse') AND action = ANY($2) AND action_id = $3
		  AND coalesce(reason, '') <> $4 GROUP BY action`, tenantID, []string{lower, higher}, actionID, reasonHold)
	if err != nil {
		return convPaid{}, err
	}
	defer rows.Close()
	var p convPaid
	for rows.Next() {
		var action string
		var tokens int64
		if err := rows.Scan(&action, &tokens); err != nil {
			return convPaid{}, err
		}
		switch action {
		case higher:
			p.billed = higher
		case lower:
			p.lowerTokens = tokens
			if p.billed == "" {
				p.billed = lower
			}
		}
	}
	return p, rows.Err()
}

// conversationActions lists, per conversation action id, the actions of a pair charged for it (for the statement's rows).
func (store) conversationActions(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, actions, actionIDs []string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(actionIDs) == 0 || len(actions) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT action_id, array_agg(DISTINCT action) FROM billing.token_ledger
		WHERE tenant_id = $1 AND kind IN ('consume', 'settle', 'debt', 'would_refuse') AND action = ANY($2) AND action_id = ANY($3)
		  AND coalesce(reason, '') <> $4
		GROUP BY action_id`, tenantID, actions, actionIDs, reasonHold)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var acts []string
		if err := rows.Scan(&id, &acts); err != nil {
			return nil, err
		}
		out[id] = acts
	}
	return out, rows.Err()
}

// ledger lists the workspace's rows in [from, to), newest first, at most limit.
func (store) ledger(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, from, to time.Time, limit int) ([]LedgerEntry, error) {
	return scanLedger(tx.Query(ctx, `SELECT `+ledgerCols+` FROM billing.token_ledger WHERE tenant_id=$1 AND at >= $2 AND at < $3
		ORDER BY at DESC, id DESC LIMIT $4`, tenantID, from, to, limit))
}

// owedDebt is one debt row still (partly) unpaid.
type owedDebt struct {
	ID   uuid.UUID
	Owed int64
}

// debts lists the workspace's debt rows still owed (oldest first): a debt row's tokens less its repayments (consume
// rows of action overdraft whose action id is the debt row's id, or starts with it and a colon: repaymentID).
func (store) debts(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) ([]owedDebt, error) {
	rows, err := tx.Query(ctx, `SELECT d.id, (-d.tokens) - coalesce((SELECT sum(-c.tokens) FROM billing.token_ledger c
			WHERE c.tenant_id = d.tenant_id AND c.kind = 'consume' AND c.action = 'overdraft'
			  AND (c.action_id = d.id::text OR c.action_id LIKE d.id::text || ':%')), 0) AS owed
		FROM billing.token_ledger d WHERE d.tenant_id = $1 AND d.kind = 'debt' ORDER BY d.at, d.id`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []owedDebt
	for rows.Next() {
		var d owedDebt
		if err := rows.Scan(&d.ID, &d.Owed); err != nil {
			return nil, err
		}
		if d.Owed > 0 {
			out = append(out, d)
		}
	}
	return out, rows.Err()
}

// totals sums the balance figures: tokens left in open unexpired buckets, tokens held by live reservations.
func (store) totals(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, now time.Time) (left, held int64, err error) {
	err = tx.QueryRow(ctx, `SELECT
		coalesce((SELECT sum(tokens_left) FROM billing.token_buckets WHERE tenant_id=$1 AND state='open' AND expires_at > $2), 0),
		coalesce((SELECT sum(tokens) FROM billing.token_reservations WHERE tenant_id=$1 AND state='held' AND expires_at > $2), 0)`,
		tenantID, now).Scan(&left, &held)
	return left, held, err
}

// allowance is this period's plan tokens plus valid pack tokens (granted, open, unexpired): the low-balance base.
func (store) allowance(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, now time.Time) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT coalesce(sum(tokens_granted), 0) FROM billing.token_buckets WHERE tenant_id=$1 AND state='open'
		AND expires_at > $2 AND source IN ('plan', 'pack')`, tenantID, now).Scan(&n)
	return n, err
}

// recognisedValue is the revenue a paid bucket recognised (usage and breakage) not yet reversed by a refund.
func (store) recognisedValue(ctx context.Context, tx pgx.Tx, tenantID, bucketID uuid.UUID) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT coalesce(sum(value_minor) FILTER (WHERE kind IN ('consume', 'settle', 'expire')), 0)
		+ coalesce(sum(value_minor) FILTER (WHERE kind = 'refund' AND action = 'revenue_reversal'), 0)
		FROM billing.token_ledger WHERE tenant_id=$1 AND bucket_id=$2`, tenantID, bucketID).Scan(&n)
	return n, err
}

// recentOpsGrants sums the tokens operators granted the workspace since (grant buckets not created by the system: the
// second-approver threshold counts them, so a grant split into pieces still needs a second operator).
func (store) recentOpsGrants(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, since time.Time) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT coalesce(sum(tokens_granted), 0) FROM billing.token_buckets WHERE tenant_id=$1 AND source='grant'
		AND created_at >= $2 AND created_by NOT LIKE 'system:%'`, tenantID, since).Scan(&n)
	return n, err
}

// planPeriodGranted reports whether any plan bucket of the product exists for the period starting at periodStart (any
// tier: the period's grant, or an upgrade's top-up).
func (store) planPeriodGranted(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, product string, periodStart time.Time) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM billing.token_buckets WHERE tenant_id=$1 AND source='plan' AND product=$2
		AND period_start=$3)`, tenantID, product, periodStart).Scan(&ok)
	return ok, err
}

// newestBucket is the id of the workspace's newest bucket (the low-balance notices are deduplicated per newest bucket).
func (store) newestBucket(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) (string, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM billing.token_buckets WHERE tenant_id=$1 ORDER BY created_at DESC, id DESC LIMIT 1`, tenantID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "none", nil
	}
	return id.String(), err
}

// --- reservations -----------------------------------------------------------------------------------------------------

const resCols = `id, tenant_id, action, action_id, units, tokens, mode, state, expires_at, settled_tokens, created_at, updated_at`

func scanReservation(row pgx.Row) (Reservation, error) {
	var r Reservation
	err := row.Scan(&r.ID, &r.TenantID, &r.Action, &r.ActionID, &r.Units, &r.Tokens, &r.Mode, &r.State, &r.ExpiresAt, &r.SettledTokens,
		&r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Reservation{}, apperr.NotFound("token reservation", nil)
	}
	return r, err
}

func (store) reservation(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, action, actionID string, lock bool) (Reservation, error) {
	q := `SELECT ` + resCols + ` FROM billing.token_reservations WHERE tenant_id=$1 AND action=$2 AND action_id=$3`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanReservation(tx.QueryRow(ctx, q, tenantID, action, actionID))
}

func (store) insertReservation(ctx context.Context, tx pgx.Tx, r Reservation) error {
	_, err := tx.Exec(ctx, `INSERT INTO billing.token_reservations (id, tenant_id, action, action_id, units, tokens, mode, state, expires_at,
		created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$10)`, r.ID, r.TenantID, r.Action, r.ActionID, r.Units, r.Tokens, r.Mode,
		r.State, r.ExpiresAt, r.CreatedAt)
	return err
}

func (store) updateReservation(ctx context.Context, tx pgx.Tx, r Reservation, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE billing.token_reservations SET state=$3, settled_tokens=$4, updated_at=$5 WHERE tenant_id=$1 AND id=$2`,
		r.TenantID, r.ID, r.State, r.SettledTokens, now)
	return err
}

// expiredHolds lists held reservations past their expiry (FOR UPDATE).
func (store) expiredHolds(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, now time.Time) ([]Reservation, error) {
	return db.All(ctx, tx, scanReservation, `SELECT `+resCols+` FROM billing.token_reservations WHERE tenant_id=$1 AND state='held' AND expires_at <= $2
		ORDER BY expires_at FOR UPDATE`, tenantID, now)
}

// --- workspace tiers ----------------------------------------------------------------------------------------------------

const tierCols = `id, tenant_id, product, tier, kind, quantity, source, started_at, period_start, period_end, created_at, updated_at`

func (store) tiers(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, lock bool) ([]WorkspaceTier, error) {
	q := `SELECT ` + tierCols + ` FROM billing.workspace_tiers WHERE tenant_id=$1 ORDER BY product`
	if lock {
		q += ` FOR UPDATE`
	}
	rows, err := tx.Query(ctx, q, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WorkspaceTier{}
	for rows.Next() {
		var t WorkspaceTier
		if err := rows.Scan(&t.ID, &t.TenantID, &t.Product, &t.Tier, &t.Kind, &t.Quantity, &t.Source, &t.StartedAt, &t.PeriodStart,
			&t.PeriodEnd, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// upsertTier writes the workspace's tier of a product (one per product).
func (store) upsertTier(ctx context.Context, tx pgx.Tx, t WorkspaceTier) error {
	_, err := tx.Exec(ctx, `INSERT INTO billing.workspace_tiers (id, tenant_id, product, tier, kind, quantity, source, started_at, period_start,
		period_end, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11)
		ON CONFLICT (tenant_id, product) DO UPDATE SET tier=EXCLUDED.tier, kind=EXCLUDED.kind, quantity=EXCLUDED.quantity,
		source=EXCLUDED.source, started_at=EXCLUDED.started_at, period_start=EXCLUDED.period_start, period_end=EXCLUDED.period_end,
		updated_at=EXCLUDED.updated_at`,
		t.ID, t.TenantID, t.Product, t.Tier, t.Kind, t.Quantity, t.Source, t.StartedAt, t.PeriodStart, t.PeriodEnd, t.UpdatedAt)
	return err
}

// --- grant requests -----------------------------------------------------------------------------------------------------

const grantReqCols = `id, tenant_id, tokens, kind, reason, expires_at, status, requested_by, requested_at, coalesce(decided_by,''),
	decided_at, coalesce(note,''), bucket_id`

func scanGrantRequest(row pgx.Row) (GrantRequest, error) {
	var g GrantRequest
	err := row.Scan(&g.ID, &g.TenantID, &g.Tokens, &g.Kind, &g.Reason, &g.ExpiresAt, &g.Status, &g.RequestedBy, &g.RequestedAt,
		&g.DecidedBy, &g.DecidedAt, &g.Note, &g.BucketID)
	if errors.Is(err, pgx.ErrNoRows) {
		return GrantRequest{}, apperr.NotFound("token grant request", nil)
	}
	return g, err
}

func (store) insertGrantRequest(ctx context.Context, tx pgx.Tx, g GrantRequest) error {
	_, err := tx.Exec(ctx, `INSERT INTO billing.token_grant_requests (id, tenant_id, tokens, kind, reason, expires_at, status, requested_by,
		requested_at) VALUES ($1,$2,$3,$4,$5,$6,'pending',$7,$8)`, g.ID, g.TenantID, g.Tokens, g.Kind, g.Reason, g.ExpiresAt, g.RequestedBy,
		g.RequestedAt)
	return err
}

func (store) grantRequest(ctx context.Context, tx pgx.Tx, tenantID, id uuid.UUID, lock bool) (GrantRequest, error) {
	q := `SELECT ` + grantReqCols + ` FROM billing.token_grant_requests WHERE tenant_id=$1 AND id=$2`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanGrantRequest(tx.QueryRow(ctx, q, tenantID, id))
}

func (store) decideGrantRequest(ctx context.Context, tx pgx.Tx, g GrantRequest) error {
	_, err := tx.Exec(ctx, `UPDATE billing.token_grant_requests SET status=$3, decided_by=$4, decided_at=$5, note=$6, bucket_id=$7
		WHERE tenant_id=$1 AND id=$2`, g.TenantID, g.ID, g.Status, g.DecidedBy, g.DecidedAt, nullStr(g.Note), g.BucketID)
	return err
}
