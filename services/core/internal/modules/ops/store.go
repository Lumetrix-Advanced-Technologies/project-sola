package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/incidents"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

// store holds ops SQL. ops is platform tier: every statement runs inside
// db.InPlatformTx / InPlatformReadTx and reads the platform.* control-plane
// tables plus its own ops.* schema. It never touches a business module's
// schema; cross-module facts come from platform.outbox (events) and ports.
type store struct{}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// lock serialises the writers of one control-plane resource for the rest of
// tx (a transaction-scoped advisory lock, released at commit or rollback).
// Row locks cannot do this when the row may not exist yet: the first settings
// layer, the first kill switch at a scope, or a tenant's module set where a
// dependency check reads several rows. Keys look like "kill:closer:global".
func (store) lock(ctx context.Context, tx pgx.Tx, key string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "ops:"+key)
	return err
}

func scopeKey(tenantID *uuid.UUID) string {
	if tenantID == nil {
		return ScopeGlobal
	}
	return tenantID.String()
}

// ---------------------------------------------------------------------------
// Tenants
// ---------------------------------------------------------------------------

// TenantRow is a tenant in the ops list.
type TenantRow struct {
	tenancy.Tenant
	DisabledModules int `json:"disabled_modules"`
	KillSwitches    int `json:"kill_switches"`
}

type tenantCursor struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

const tenantCols = `t.id, t.slug::text, t.name, t.status, t.country, t.currency, t.timezone, t.locale, t.plan, t.metadata, t.created_at, t.updated_at`

func scanTenant(row pgx.Row, extra ...any) (tenancy.Tenant, error) {
	var t tenancy.Tenant
	dst := append([]any{&t.ID, &t.Slug, &t.Name, &t.Status, &t.Country, &t.Currency, &t.Timezone, &t.Locale, &t.Plan,
		&t.Metadata, &t.CreatedAt, &t.UpdatedAt}, extra...)
	err := row.Scan(dst...)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, apperr.NotFound("tenant", nil)
	}
	if t.Metadata == nil {
		t.Metadata = map[string]any{}
	}
	return t, err
}

// listTenants returns tenants newest first (keyset on created_at, id).
func (store) listTenants(ctx context.Context, tx pgx.Tx, q, status string, after *tenantCursor, limit int) ([]TenantRow, error) {
	args := []any{q, status, limit}
	cond := ""
	if after != nil {
		args = append(args, after.At, after.ID)
		cond = ` AND (t.created_at, t.id) < ($4, $5)`
	}
	rows, err := tx.Query(ctx, `SELECT `+tenantCols+`,
			(SELECT count(*) FROM platform.tenant_modules tm WHERE tm.tenant_id = t.id AND NOT tm.enabled),
			(SELECT count(*) FROM platform.kill_switches k WHERE k.tenant_id = t.id)
		FROM platform.tenants t
		WHERE ($1 = '' OR t.slug::text ILIKE '%' || $1 || '%' ESCAPE '\' OR t.name ILIKE '%' || $1 || '%' ESCAPE '\')
		  AND ($2 = '' OR t.status = $2)`+cond+`
		ORDER BY t.created_at DESC, t.id DESC LIMIT $3`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TenantRow
	for rows.Next() {
		var r TenantRow
		t, err := scanTenant(rows, &r.DisabledModules, &r.KillSwitches)
		if err != nil {
			return nil, err
		}
		r.Tenant = t
		out = append(out, r)
	}
	return out, rows.Err()
}

func (store) tenant(ctx context.Context, tx pgx.Tx, id uuid.UUID) (tenancy.Tenant, error) {
	return scanTenant(tx.QueryRow(ctx, `SELECT `+tenantCols+` FROM platform.tenants t WHERE t.id = $1`, id))
}

func (store) tenantExists(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.tenants WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}

// tenantAnnounced reports whether the tenant's creation was announced (its ops.tenant.created audit row exists; the
// row and the events commit together, BUG-0133).
func (store) tenantAnnounced(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.audit_log
		WHERE resource = 'platform.tenant' AND resource_id = $1 AND action = $2)`, id.String(), auditTenantCreated).Scan(&ok)
	return ok, err
}

func (store) deleteTenant(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM platform.tenants WHERE id = $1`, id)
	return err
}

// tenantModules returns module -> enabled rows stored for a tenant.
func (store) tenantModules(ctx context.Context, tx pgx.Tx, id uuid.UUID) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT module_id, enabled FROM platform.tenant_modules WHERE tenant_id = $1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var m string
		var on bool
		if err := rows.Scan(&m, &on); err != nil {
			return nil, err
		}
		out[m] = on
	}
	return out, rows.Err()
}

// tenantCounts returns tenants per status.
func (store) tenantCounts(ctx context.Context, tx pgx.Tx) (map[string]int, error) {
	rows, err := tx.Query(ctx, `SELECT status, count(*) FROM platform.tenants GROUP BY status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{tenancy.StatusActive: 0, tenancy.StatusSuspended: 0, tenancy.StatusArchived: 0}
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			return nil, err
		}
		out[s] = n
	}
	return out, rows.Err()
}

// TenantUsage is the usage block of GET /ops/v1/tenants/{id}. Order and event
// counts come from platform.outbox (retained 7 days after publishing).
type TenantUsage struct {
	OrdersToday       int64            `json:"orders_today"`
	Orders7d          int64            `json:"orders_7d"`
	OrderValueToday   map[string]int64 `json:"order_value_today_minor"` // currency -> minor units
	Events24h         int64            `json:"events_24h"`
	EventsBySource24h map[string]int64 `json:"events_by_source_24h"`
	Jobs              map[string]int64 `json:"jobs"` // status -> count
	DeadLetters       int64            `json:"dead_letters"`
	AuditEntries30d   int64            `json:"audit_entries_30d"`
	LastActivityAt    *time.Time       `json:"last_activity_at"`
	SettingsOverrides []string         `json:"settings_overrides"` // module ids with a tenant layer
	FlagOverrides     map[string]bool  `json:"flag_overrides"`     // key -> enabled
	OpenIncidents     int64            `json:"open_incidents"`
}

func (store) tenantUsage(ctx context.Context, tx pgx.Tx, id uuid.UUID, startOfDay, now time.Time) (TenantUsage, error) {
	u := TenantUsage{OrderValueToday: map[string]int64{}, EventsBySource24h: map[string]int64{}, Jobs: map[string]int64{},
		SettingsOverrides: []string{}, FlagOverrides: map[string]bool{}}
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE occurred_at >= $2), count(*)
		FROM platform.outbox WHERE tenant_id = $1 AND type = 'sales.order.created' AND occurred_at >= $3`,
		id, startOfDay, now.Add(-7*24*time.Hour)).Scan(&u.OrdersToday, &u.Orders7d); err != nil {
		return u, err
	}
	rows, err := tx.Query(ctx, `SELECT coalesce(data->>'currency', 'BDT'), coalesce(sum((data->>'total_minor')::bigint), 0)
		FROM platform.outbox WHERE tenant_id = $1 AND type = 'sales.order.created' AND occurred_at >= $2
		  AND jsonb_typeof(data->'total_minor') = 'number' GROUP BY 1`, id, startOfDay)
	if err != nil {
		return u, err
	}
	for rows.Next() {
		var cur string
		var v int64
		if err := rows.Scan(&cur, &v); err != nil {
			rows.Close()
			return u, err
		}
		u.OrderValueToday[cur] = v
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return u, err
	}
	rows, err = tx.Query(ctx, `SELECT source, count(*) FROM platform.outbox WHERE tenant_id = $1 AND created_at >= $2 GROUP BY source`,
		id, now.Add(-24*time.Hour))
	if err != nil {
		return u, err
	}
	for rows.Next() {
		var src string
		var n int64
		if err := rows.Scan(&src, &n); err != nil {
			rows.Close()
			return u, err
		}
		u.EventsBySource24h[src] = n
		u.Events24h += n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return u, err
	}
	rows, err = tx.Query(ctx, `SELECT status, count(*) FROM platform.jobs WHERE tenant_id = $1 GROUP BY status`, id)
	if err != nil {
		return u, err
	}
	for rows.Next() {
		var s string
		var n int64
		if err := rows.Scan(&s, &n); err != nil {
			rows.Close()
			return u, err
		}
		u.Jobs[s] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return u, err
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.inbox WHERE tenant_id = $1 AND status = 'dead'`, id).Scan(&u.DeadLetters); err != nil {
		return u, err
	}
	if err := tx.QueryRow(ctx, `SELECT count(*), max(at) FROM platform.audit_log WHERE tenant_id = $1 AND at >= $2`,
		id, now.Add(-30*24*time.Hour)).Scan(&u.AuditEntries30d, &u.LastActivityAt); err != nil {
		return u, err
	}
	var lastEvent *time.Time
	if err := tx.QueryRow(ctx, `SELECT max(created_at) FROM platform.outbox WHERE tenant_id = $1 AND created_at >= $2`,
		id, now.Add(-7*24*time.Hour)).Scan(&lastEvent); err != nil {
		return u, err
	}
	if lastEvent != nil && (u.LastActivityAt == nil || lastEvent.After(*u.LastActivityAt)) {
		u.LastActivityAt = lastEvent
	}
	rows, err = tx.Query(ctx, `SELECT module_id FROM platform.module_settings WHERE tenant_id = $1 ORDER BY module_id`, id)
	if err != nil {
		return u, err
	}
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			rows.Close()
			return u, err
		}
		u.SettingsOverrides = append(u.SettingsOverrides, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return u, err
	}
	rows, err = tx.Query(ctx, `SELECT key, enabled FROM platform.feature_flags WHERE tenant_id = $1`, id)
	if err != nil {
		return u, err
	}
	for rows.Next() {
		var k string
		var on bool
		if err := rows.Scan(&k, &on); err != nil {
			rows.Close()
			return u, err
		}
		u.FlagOverrides[k] = on
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return u, err
	}
	err = tx.QueryRow(ctx, `SELECT count(*) FROM platform.incidents WHERE tenant_id = $1 AND status <> 'resolved'`, id).Scan(&u.OpenIncidents)
	return u, err
}

// ---------------------------------------------------------------------------
// Overview counts
// ---------------------------------------------------------------------------

// OrdersToday is the platform-wide order intake since midnight Asia/Dhaka.
type OrdersToday struct {
	Count      int64            `json:"count"`
	ValueMinor map[string]int64 `json:"value_minor"` // currency -> minor units
	ByTenant   []TenantOrders   `json:"by_tenant"`   // top 10
	Source     string           `json:"source"`      // how it is counted
}

// TenantOrders is one row of OrdersToday.ByTenant.
type TenantOrders struct {
	TenantID uuid.UUID `json:"tenant_id"`
	Slug     string    `json:"slug"`
	Name     string    `json:"name"`
	Count    int64     `json:"count"`
}

func (store) ordersSince(ctx context.Context, tx pgx.Tx, since time.Time) (OrdersToday, error) {
	o := OrdersToday{ValueMinor: map[string]int64{}, ByTenant: []TenantOrders{}, Source: "platform.outbox sales.order.created"}
	rows, err := tx.Query(ctx, `SELECT coalesce(data->>'currency', 'BDT'), count(*),
			coalesce(sum(CASE WHEN jsonb_typeof(data->'total_minor') = 'number' THEN (data->>'total_minor')::bigint END), 0)
		FROM platform.outbox WHERE type = 'sales.order.created' AND occurred_at >= $1 GROUP BY 1`, since)
	if err != nil {
		return o, err
	}
	for rows.Next() {
		var cur string
		var n, v int64
		if err := rows.Scan(&cur, &n, &v); err != nil {
			rows.Close()
			return o, err
		}
		o.Count += n
		o.ValueMinor[cur] += v
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return o, err
	}
	rows, err = tx.Query(ctx, `SELECT o.tenant_id, coalesce(t.slug::text, ''), coalesce(t.name, ''), count(*)
		FROM platform.outbox o LEFT JOIN platform.tenants t ON t.id = o.tenant_id
		WHERE o.type = 'sales.order.created' AND o.occurred_at >= $1 AND o.tenant_id IS NOT NULL
		GROUP BY 1, 2, 3 ORDER BY 4 DESC, 2 LIMIT 10`, since)
	if err != nil {
		return o, err
	}
	defer rows.Close()
	for rows.Next() {
		var r TenantOrders
		if err := rows.Scan(&r.TenantID, &r.Slug, &r.Name, &r.Count); err != nil {
			return o, err
		}
		o.ByTenant = append(o.ByTenant, r)
	}
	return o, rows.Err()
}

func (store) eventsSince(ctx context.Context, tx pgx.Tx, since time.Time) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.outbox WHERE created_at >= $1`, since).Scan(&n)
	return n, err
}

func (store) openIncidents(ctx context.Context, tx pgx.Tx) (map[string]int64, error) {
	rows, err := tx.Query(ctx, `SELECT severity, count(*) FROM platform.incidents WHERE status <> 'resolved' GROUP BY severity`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var s string
		var n int64
		if err := rows.Scan(&s, &n); err != nil {
			return nil, err
		}
		out[s] = n
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Events (platform.outbox)
// ---------------------------------------------------------------------------

// EventRecord is one outbox row.
type EventRecord struct {
	ID            uuid.UUID       `json:"id"`
	Type          string          `json:"type"`
	TenantID      *uuid.UUID      `json:"tenant_id"`
	Source        string          `json:"source"`
	Subject       string          `json:"subject"`
	Version       int             `json:"version"`
	CorrelationID string          `json:"correlation_id"`
	CausationID   string          `json:"causation_id"`
	Data          json.RawMessage `json:"data"`
	OccurredAt    time.Time       `json:"occurred_at"`
	CreatedAt     time.Time       `json:"created_at"`
	PublishedAt   *time.Time      `json:"published_at"`
	Attempts      int             `json:"attempts"`
	LastError     string          `json:"last_error,omitempty"`
	// Consumed-event views fill these from platform.inbox.
	Consumer     string     `json:"consumer,omitempty"`
	ConsumeState string     `json:"consume_status,omitempty"`
	ConsumedAt   *time.Time `json:"consumed_at,omitempty"`
}

// eventFilter narrows listEvents.
type eventFilter struct {
	Source     string
	TypePrefix string // "sales.order." or exact type
	TenantID   *uuid.UUID
	Since      time.Time
	Pending    bool // only unpublished rows
	After      *tenantCursor
	Limit      int
}

const eventCols = `id, tenant_id, type, source, subject, version, correlation_id, causation_id, data, occurred_at, created_at,
	published_at, attempts, coalesce(last_error, '')`

func scanEvent(row pgx.Row, extra ...any) (EventRecord, error) {
	var e EventRecord
	var data []byte
	dst := append([]any{&e.ID, &e.TenantID, &e.Type, &e.Source, &e.Subject, &e.Version, &e.CorrelationID, &e.CausationID,
		&data, &e.OccurredAt, &e.CreatedAt, &e.PublishedAt, &e.Attempts, &e.LastError}, extra...)
	if err := row.Scan(dst...); err != nil {
		return e, err
	}
	e.Data = data
	return e, nil
}

func (store) listEvents(ctx context.Context, tx pgx.Tx, f eventFilter) ([]EventRecord, error) {
	var where []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	add("created_at >= $%d", f.Since)
	if f.Source != "" {
		add("source = $%d", f.Source)
	}
	if f.TypePrefix != "" {
		if strings.HasSuffix(f.TypePrefix, ".") || strings.HasSuffix(f.TypePrefix, "*") {
			add(`type LIKE $%d ESCAPE '\'`, likeEscape(strings.TrimSuffix(f.TypePrefix, "*"))+"%")
		} else {
			add("type = $%d", f.TypePrefix)
		}
	}
	if f.TenantID != nil {
		add("tenant_id = $%d", *f.TenantID)
	}
	if f.Pending {
		where = append(where, "published_at IS NULL")
	}
	if f.After != nil {
		args = append(args, f.After.At, f.After.ID)
		where = append(where, fmt.Sprintf("(created_at, id) < ($%d, $%d)", len(args)-1, len(args)))
	}
	args = append(args, f.Limit)
	rows, err := tx.Query(ctx, `SELECT `+eventCols+` FROM platform.outbox WHERE `+strings.Join(where, " AND ")+
		fmt.Sprintf(` ORDER BY created_at DESC, id DESC LIMIT $%d`, len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EventRecord
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// consumedEvents lists the module's consumer deliveries (platform.inbox rows
// of consumers "<module>__*") joined with the outbox row when it still exists.
func (store) consumedEvents(ctx context.Context, tx pgx.Tx, moduleID, typePrefix string, tenantID *uuid.UUID, since time.Time, after *tenantCursor, limit int) ([]EventRecord, error) {
	args := []any{likeEscape(moduleID+"__") + "%", since, limit}
	cond := ""
	if tenantID != nil {
		args = append(args, *tenantID)
		cond += fmt.Sprintf(` AND i.tenant_id = $%d`, len(args))
	}
	if typePrefix != "" {
		args = append(args, likeEscape(strings.TrimSuffix(typePrefix, "*"))+"%")
		cond += fmt.Sprintf(` AND i.event_type LIKE $%d ESCAPE '\'`, len(args))
	}
	if after != nil {
		args = append(args, after.At, after.ID)
		cond += fmt.Sprintf(` AND (i.processed_at, i.event_id) < ($%d, $%d)`, len(args)-1, len(args))
	}
	rows, err := tx.Query(ctx, `SELECT i.event_id, i.tenant_id, i.event_type, coalesce(o.source, split_part(i.event_type, '.', 1)),
			coalesce(o.subject, ''), coalesce(o.version, 1), coalesce(o.correlation_id, ''), coalesce(o.causation_id, ''),
			coalesce(o.data, '{}'::jsonb), coalesce(o.occurred_at, i.processed_at), coalesce(o.created_at, i.processed_at),
			o.published_at, i.attempts, coalesce(i.last_error, ''), i.consumer, i.status, i.processed_at
		FROM platform.inbox i LEFT JOIN platform.outbox o ON o.id = i.event_id
		WHERE i.consumer LIKE $1 ESCAPE '\' AND i.processed_at >= $2`+cond+`
		ORDER BY i.processed_at DESC, i.event_id DESC LIMIT $3`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EventRecord
	for rows.Next() {
		var e EventRecord
		var data []byte
		var at time.Time
		if err := rows.Scan(&e.ID, &e.TenantID, &e.Type, &e.Source, &e.Subject, &e.Version, &e.CorrelationID, &e.CausationID,
			&data, &e.OccurredAt, &e.CreatedAt, &e.PublishedAt, &e.Attempts, &e.LastError, &e.Consumer, &e.ConsumeState, &at); err != nil {
			return nil, err
		}
		e.Data = data
		e.ConsumedAt = &at
		out = append(out, e)
	}
	return out, rows.Err()
}

// ModuleEventStats are DB-derived counters for one module.
type ModuleEventStats struct {
	PublishedByType map[string]int64            `json:"published_24h_by_type"`
	Pending         int64                       `json:"outbox_pending"`
	Consumers       map[string]map[string]int64 `json:"consumers_24h"` // consumer -> processed|dead -> n
	DeadLetters     int64                       `json:"dead_letters"`
}

func (store) moduleEventStats(ctx context.Context, tx pgx.Tx, moduleID string, since time.Time) (ModuleEventStats, error) {
	st := ModuleEventStats{PublishedByType: map[string]int64{}, Consumers: map[string]map[string]int64{}}
	rows, err := tx.Query(ctx, `SELECT type, count(*) FROM platform.outbox WHERE source = $1 AND created_at >= $2 GROUP BY type`, moduleID, since)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var t string
		var n int64
		if err := rows.Scan(&t, &n); err != nil {
			rows.Close()
			return st, err
		}
		st.PublishedByType[t] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return st, err
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.outbox WHERE source = $1 AND published_at IS NULL`, moduleID).Scan(&st.Pending); err != nil {
		return st, err
	}
	rows, err = tx.Query(ctx, `SELECT consumer, status, count(*) FROM platform.inbox
		WHERE consumer LIKE $1 ESCAPE '\' AND (processed_at >= $2 OR status = 'dead') GROUP BY consumer, status`,
		likeEscape(moduleID+"__")+"%", since)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var c, s string
		var n int64
		if err := rows.Scan(&c, &s, &n); err != nil {
			return st, err
		}
		if st.Consumers[c] == nil {
			st.Consumers[c] = map[string]int64{}
		}
		st.Consumers[c][s] = n
		if s == "dead" {
			st.DeadLetters += n
		}
	}
	return st, rows.Err()
}

// deadLettersByModule counts dead letters per consumer module.
func (store) deadLettersByModule(ctx context.Context, tx pgx.Tx) (map[string]int64, error) {
	rows, err := tx.Query(ctx, `SELECT split_part(consumer, '__', 1), count(*) FROM platform.inbox WHERE status = 'dead' GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var m string
		var n int64
		if err := rows.Scan(&m, &n); err != nil {
			return nil, err
		}
		out[m] = n
	}
	return out, rows.Err()
}

// jobsByModule counts jobs per kind prefix ("<module>.") and status.
func (store) jobsByModule(ctx context.Context, tx pgx.Tx) (map[string]map[string]int64, error) {
	rows, err := tx.Query(ctx, `SELECT split_part(kind, '.', 1), status, count(*) FROM platform.jobs
		WHERE status IN ('pending', 'running', 'failed', 'dead') GROUP BY 1, 2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]int64{}
	for rows.Next() {
		var m, s string
		var n int64
		if err := rows.Scan(&m, &s, &n); err != nil {
			return nil, err
		}
		if out[m] == nil {
			out[m] = map[string]int64{}
		}
		out[m][s] = n
	}
	return out, rows.Err()
}

// retryFailingOutbox makes failing (attempts > 0) unpublished rows due now.
func (store) retryFailingOutbox(ctx context.Context, tx pgx.Tx, typePrefix string, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE platform.outbox SET next_attempt_at = $1
		WHERE published_at IS NULL AND attempts > 0 AND ($2 = '' OR type LIKE $3 ESCAPE '\')`,
		now, typePrefix, likeEscape(typePrefix)+"%")
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// ---------------------------------------------------------------------------
// Settings / flags
// ---------------------------------------------------------------------------

// layerMeta describes a stored settings layer.
type layerMeta struct {
	Exists    bool       `json:"exists"`
	Version   int        `json:"version"`
	UpdatedBy string     `json:"updated_by,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

func (store) settingsMeta(ctx context.Context, tx pgx.Tx, moduleID string, tenantID *uuid.UUID, lock bool) (layerMeta, error) {
	q := `SELECT version, updated_by, updated_at FROM platform.module_settings WHERE module_id = $1 AND tenant_id IS NOT DISTINCT FROM $2`
	if lock {
		q += ` FOR UPDATE`
	}
	var m layerMeta
	var at time.Time
	err := tx.QueryRow(ctx, q, moduleID, tenantID).Scan(&m.Version, &m.UpdatedBy, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return layerMeta{}, nil
	}
	if err != nil {
		return m, err
	}
	m.Exists, m.UpdatedAt = true, &at
	return m, nil
}

func (store) settingsLayer(ctx context.Context, tx pgx.Tx, moduleID string, tenantID *uuid.UUID) (map[string]any, error) {
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT data FROM platform.module_settings WHERE module_id = $1 AND tenant_id IS NOT DISTINCT FROM $2`,
		moduleID, tenantID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func (store) deleteSettingsLayer(ctx context.Context, tx pgx.Tx, moduleID string, tenantID *uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM platform.module_settings WHERE module_id = $1 AND tenant_id IS NOT DISTINCT FROM $2`, moduleID, tenantID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (store) settingsOverrideCounts(ctx context.Context, tx pgx.Tx) (map[string]int, error) {
	rows, err := tx.Query(ctx, `SELECT module_id, count(*) FROM platform.module_settings WHERE tenant_id IS NOT NULL GROUP BY module_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var m string
		var n int
		if err := rows.Scan(&m, &n); err != nil {
			return nil, err
		}
		out[m] = n
	}
	return out, rows.Err()
}

// FlagOverride is one stored override of a flag.
type FlagOverride struct {
	TenantID  *uuid.UUID `json:"tenant_id"`
	Slug      string     `json:"slug,omitempty"`
	Enabled   bool       `json:"enabled"`
	UpdatedBy string     `json:"updated_by"`
	UpdatedAt time.Time  `json:"updated_at"`
}

func (store) flagOverrides(ctx context.Context, tx pgx.Tx, key string) ([]FlagOverride, error) {
	rows, err := tx.Query(ctx, `SELECT f.tenant_id, coalesce(t.slug::text, ''), f.enabled, f.updated_by, f.updated_at
		FROM platform.feature_flags f LEFT JOIN platform.tenants t ON t.id = f.tenant_id
		WHERE f.key = $1 ORDER BY f.tenant_id NULLS FIRST, f.updated_at DESC`, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FlagOverride{}
	for rows.Next() {
		var o FlagOverride
		if err := rows.Scan(&o.TenantID, &o.Slug, &o.Enabled, &o.UpdatedBy, &o.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (store) flagValue(ctx context.Context, tx pgx.Tx, key string, tenantID *uuid.UUID) (*bool, error) {
	var on bool
	err := tx.QueryRow(ctx, `SELECT enabled FROM platform.feature_flags WHERE key = $1 AND tenant_id IS NOT DISTINCT FROM $2`, key, tenantID).Scan(&on)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &on, nil
}

func (store) clearFlag(ctx context.Context, tx pgx.Tx, key string, tenantID *uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM platform.feature_flags WHERE key = $1 AND tenant_id IS NOT DISTINCT FROM $2`, key, tenantID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// ---------------------------------------------------------------------------
// Kill switches
// ---------------------------------------------------------------------------

func (store) killSwitchAt(ctx context.Context, tx pgx.Tx, moduleID string, tenantID *uuid.UUID, lock bool) (*tenancy.KillSwitch, error) {
	q := `SELECT id, module_id, tenant_id, reason, engaged_by, engaged_at FROM platform.kill_switches
		WHERE module_id = $1 AND tenant_id IS NOT DISTINCT FROM $2`
	if lock {
		q += ` FOR UPDATE`
	}
	var k tenancy.KillSwitch
	err := tx.QueryRow(ctx, q, moduleID, tenantID).Scan(&k.ID, &k.ModuleID, &k.TenantID, &k.Reason, &k.EngagedBy, &k.EngagedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &k, nil
}

// ---------------------------------------------------------------------------
// Incidents (platform.incidents + ops.incident_meta)
// ---------------------------------------------------------------------------

const incidentCols = `i.id, i.tenant_id, i.code, i.title, i.severity, i.status, i.module_id, i.summary, i.timeline, i.root_cause,
	i.opened_by, i.opened_at, i.resolved_at, i.updated_at, coalesce(m.draft, false), coalesce(m.source, 'manual')`

const incidentFrom = ` FROM platform.incidents i LEFT JOIN ops.incident_meta m ON m.incident_id = i.id`

func scanIncident(row pgx.Row) (Incident, error) {
	var in Incident
	var tl []byte
	err := row.Scan(&in.ID, &in.TenantID, &in.Code, &in.Title, &in.Severity, &in.Status, &in.ModuleID, &in.Summary,
		&tl, &in.RootCause, &in.OpenedBy, &in.OpenedAt, &in.ResolvedAt, &in.UpdatedAt, &in.Draft, &in.Source)
	if errors.Is(err, pgx.ErrNoRows) {
		return Incident{}, apperr.NotFound("incident", nil)
	}
	if err != nil {
		return Incident{}, err
	}
	if len(tl) > 0 {
		if err := json.Unmarshal(tl, &in.Timeline); err != nil {
			return Incident{}, err
		}
	}
	if in.Timeline == nil {
		in.Timeline = []incidents.TimelineEntry{}
	}
	return in, nil
}

// getIncident loads by id or code ("INC-0007"); lock takes a row lock.
func (store) getIncident(ctx context.Context, tx pgx.Tx, idOrCode string, lock bool) (Incident, error) {
	suffix := ""
	if lock {
		suffix = ` FOR UPDATE OF i`
	}
	if id, err := uuid.Parse(idOrCode); err == nil {
		return scanIncident(tx.QueryRow(ctx, `SELECT `+incidentCols+incidentFrom+` WHERE i.id = $1`+suffix, id))
	}
	return scanIncident(tx.QueryRow(ctx, `SELECT `+incidentCols+incidentFrom+` WHERE i.code = $1`+suffix, strings.ToUpper(strings.TrimSpace(idOrCode))))
}

func (store) insertIncident(ctx context.Context, tx pgx.Tx, in Incident, killModule string, targetTenant *uuid.UUID, now time.Time) (Incident, error) {
	tl, err := json.Marshal(in.Timeline)
	if err != nil {
		return Incident{}, err
	}
	var code string
	if err := tx.QueryRow(ctx, `INSERT INTO platform.incidents
			(id, tenant_id, title, severity, status, module_id, summary, timeline, root_cause, opened_by, opened_at, resolved_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING code`,
		in.ID, in.TenantID, in.Title, in.Severity, in.Status, in.ModuleID, in.Summary, tl, in.RootCause, in.OpenedBy,
		in.OpenedAt, in.ResolvedAt, in.UpdatedAt).Scan(&code); err != nil {
		return Incident{}, err
	}
	in.Code = code
	if _, err := tx.Exec(ctx, `INSERT INTO ops.incident_meta (incident_id, draft, source, kill_switch_module, target_tenant_id, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$6)`, in.ID, in.Draft, in.Source, killModule, targetTenant, now); err != nil {
		return Incident{}, err
	}
	return in, nil
}

func (store) updateIncident(ctx context.Context, tx pgx.Tx, in Incident, now time.Time) error {
	tl, err := json.Marshal(in.Timeline)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE platform.incidents SET title=$2, severity=$3, status=$4, module_id=$5, summary=$6,
		root_cause=$7, timeline=$8, resolved_at=$9, updated_at=$10 WHERE id=$1`,
		in.ID, in.Title, in.Severity, in.Status, in.ModuleID, in.Summary, in.RootCause, tl, in.ResolvedAt, in.UpdatedAt); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO ops.incident_meta (incident_id, draft, source, created_at, updated_at) VALUES ($1,$2,$3,$4,$4)
		ON CONFLICT (incident_id) DO UPDATE SET draft = EXCLUDED.draft, updated_at = EXCLUDED.updated_at`,
		in.ID, in.Draft, in.Source, now)
	return err
}

func (store) deleteIncident(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM platform.incidents WHERE id = $1`, id)
	return err
}

// incidentFilter narrows listIncidents.
type incidentFilter struct {
	Status   string // "" | "open" | a status
	ModuleID string
	Severity string
	TenantID *uuid.UUID
	Draft    *bool
	After    *tenantCursor
	Limit    int
}

func (store) listIncidents(ctx context.Context, tx pgx.Tx, f incidentFilter) ([]Incident, error) {
	args := []any{f.Status, f.ModuleID, f.Severity, f.Limit}
	cond := ""
	if f.TenantID != nil {
		args = append(args, *f.TenantID)
		cond += fmt.Sprintf(` AND i.tenant_id = $%d`, len(args))
	}
	if f.Draft != nil {
		args = append(args, *f.Draft)
		cond += fmt.Sprintf(` AND coalesce(m.draft, false) = $%d`, len(args))
	}
	if f.After != nil {
		args = append(args, f.After.At, f.After.ID)
		cond += fmt.Sprintf(` AND (i.opened_at, i.id) < ($%d, $%d)`, len(args)-1, len(args))
	}
	rows, err := tx.Query(ctx, `SELECT `+incidentCols+incidentFrom+`
		WHERE ($1 = '' OR ($1 = 'open' AND i.status <> 'resolved') OR i.status = $1)
		  AND ($2 = '' OR i.module_id = $2) AND ($3 = '' OR i.severity = $3)`+cond+`
		ORDER BY i.opened_at DESC, i.id DESC LIMIT $4`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Incident
	for rows.Next() {
		in, err := scanIncident(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// openKillSwitchIncidents finds unresolved incidents opened by (or linked to)
// the kill switch of module at the given scope.
func (store) openKillSwitchIncidents(ctx context.Context, tx pgx.Tx, moduleID string, tenantID *uuid.UUID) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT i.id::text FROM ops.incident_meta m JOIN platform.incidents i ON i.id = m.incident_id
		WHERE m.kill_switch_module = $1 AND m.target_tenant_id IS NOT DISTINCT FROM $2 AND i.status <> 'resolved'
		ORDER BY i.opened_at`, moduleID, tenantID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// linkIncidentToKillSwitch records that a manual incident tracks a switch.
func (store) linkIncidentToKillSwitch(ctx context.Context, tx pgx.Tx, incidentID uuid.UUID, source, moduleID string, tenantID *uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO ops.incident_meta (incident_id, draft, source, kill_switch_module, target_tenant_id, created_at, updated_at)
		VALUES ($1, false, $2, $3, $4, $5, $5)
		ON CONFLICT (incident_id) DO UPDATE SET kill_switch_module = EXCLUDED.kill_switch_module,
			target_tenant_id = EXCLUDED.target_tenant_id, updated_at = EXCLUDED.updated_at`,
		incidentID, source, moduleID, tenantID, now)
	return err
}

// ---------------------------------------------------------------------------
// Audit / actions / maintenance
// ---------------------------------------------------------------------------

// ActionRun is the latest run of an action (from the audit log).
type ActionRun struct {
	At    time.Time `json:"at"`
	Actor string    `json:"actor"`
	OK    bool      `json:"ok"`
}

func (store) lastActionRuns(ctx context.Context, tx pgx.Tx, keys []string) (map[string]ActionRun, error) {
	out := map[string]ActionRun{}
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (action) action, at, actor_type || ':' || actor_id, coalesce((after->>'ok')::boolean, false)
		FROM platform.audit_log WHERE resource = 'action' AND action = ANY($1) ORDER BY action, at DESC`, keys)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var r ActionRun
		if err := rows.Scan(&k, &r.At, &r.Actor, &r.OK); err != nil {
			return nil, err
		}
		out[k] = r
	}
	return out, rows.Err()
}

func (store) auditOlderThan(ctx context.Context, tx pgx.Tx, cutoff time.Time) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.audit_log WHERE at < $1`, cutoff).Scan(&n)
	return n, err
}

// auditPruneFunction reports whether the retention function platform.prune_audit_log(timestamptz) exists (platform
// migration 0004, BUG-0132; false only on a database not migrated since). audit_log is append-only for owletly_app:
// its triggers reject DELETE outside that function, so ops cannot prune by itself.
func (store) auditPruneFunction(ctx context.Context, tx pgx.Tx) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT to_regprocedure('platform.prune_audit_log(timestamptz)') IS NOT NULL`).Scan(&ok)
	return ok, err
}

func (store) pruneAudit(ctx context.Context, tx pgx.Tx, cutoff time.Time) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT platform.prune_audit_log($1)`, cutoff).Scan(&n)
	return n, err
}

// IdempotencyCounts reports platform.idempotency_keys housekeeping.
type IdempotencyCounts struct {
	Expired         int64 `json:"expired"`
	StaleInProgress int64 `json:"stale_in_progress"`
	Remaining       int64 `json:"remaining"`
}

func (store) idempotencyCounts(ctx context.Context, tx pgx.Tx, now, staleBefore time.Time) (IdempotencyCounts, error) {
	var c IdempotencyCounts
	err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE expires_at <= $1),
			count(*) FILTER (WHERE expires_at > $1 AND status_code = 0 AND created_at < $2),
			count(*) FROM platform.idempotency_keys`, now, staleBefore).Scan(&c.Expired, &c.StaleInProgress, &c.Remaining)
	return c, err
}

func (store) vacuumIdempotency(ctx context.Context, tx pgx.Tx, now, staleBefore time.Time) (IdempotencyCounts, error) {
	var c IdempotencyCounts
	t1, err := tx.Exec(ctx, `DELETE FROM platform.idempotency_keys WHERE expires_at <= $1`, now)
	if err != nil {
		return c, err
	}
	t2, err := tx.Exec(ctx, `DELETE FROM platform.idempotency_keys WHERE status_code = 0 AND created_at < $1`, staleBefore)
	if err != nil {
		return c, err
	}
	c.Expired, c.StaleInProgress = t1.RowsAffected(), t2.RowsAffected()
	err = tx.QueryRow(ctx, `SELECT count(*) FROM platform.idempotency_keys`).Scan(&c.Remaining)
	return c, err
}

func (store) publishedOutboxOlderThan(ctx context.Context, tx pgx.Tx, cutoff time.Time) (int64, int64, error) {
	var outbox, inbox int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.outbox WHERE published_at < $1
		AND NOT EXISTS (SELECT 1 FROM platform.inbox i WHERE i.event_id = platform.outbox.id AND i.status = 'dead')`, cutoff).Scan(&outbox); err != nil {
		return 0, 0, err
	}
	err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.inbox WHERE status = 'processed' AND processed_at < $1`, cutoff).Scan(&inbox)
	return outbox, inbox, err
}

// Migration is one applied migration of a module.
type Migration struct {
	Version    int       `json:"version"`
	Name       string    `json:"name"`
	AppliedAt  time.Time `json:"applied_at"`
	DurationMS int       `json:"duration_ms"`
}

func (store) migrations(ctx context.Context, tx pgx.Tx, moduleID string) ([]Migration, error) {
	rows, err := tx.Query(ctx, `SELECT version, name, applied_at, duration_ms FROM platform.schema_migrations WHERE module = $1 ORDER BY version`, moduleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Migration{}
	for rows.Next() {
		var m Migration
		if err := rows.Scan(&m.Version, &m.Name, &m.AppliedAt, &m.DurationMS); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
