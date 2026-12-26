// Package audit records who did what to which resource, inside the same
// transaction as the change (platform.audit_log, append-only).
//
//	err := d.Audit.Record(ctx, tx, audit.Entry{
//	    TenantID: &tenantID, Action: "books.journal.posted",
//	    Resource: "books.journal_entry", ResourceID: id.String(), After: entry,
//	})
//
// Actor, IP and request id are filled from ctx when empty (httpx's authn
// middleware stores them with WithActor / WithRequestMeta).
package audit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// ActorType is one of the actor types below.
type ActorType = string

// Actor types.
const (
	ActorUser          ActorType = "user"
	ActorAPIKey        ActorType = "api_key"
	ActorSystem        ActorType = "system"
	ActorPlatformAdmin ActorType = "platform_admin"
	// ActorAgent is the owner-controlled autopilot (pilot, ADR-0030): a workspace's agent principal acting through the
	// same REST routes and permission checks as a person. ID is the principal's id; the request id of every row the
	// agent's call writes is "pilot:<proposal id>".
	ActorAgent ActorType = "agent"
)

// ActorTypes lists every actor type (platform.audit_log.actor_type).
var ActorTypes = []string{ActorUser, ActorAPIKey, ActorAgent, ActorSystem, ActorPlatformAdmin}

// Actor identifies who performed an action.
type Actor struct {
	Type string `json:"type"` // user | api_key | agent | system | platform_admin
	ID   string `json:"id"`
	Name string `json:"name"`
}

// System returns a system actor (jobs, consumers, migrations).
func System(name string) Actor { return Actor{Type: ActorSystem, ID: name, Name: name} }

// String renders "type:id" (used in updated_by columns).
func (a Actor) String() string {
	if a.Type == "" {
		return "system:unknown"
	}
	if a.Name != "" && a.Name != a.ID {
		return a.Type + ":" + a.ID + " (" + a.Name + ")"
	}
	return a.Type + ":" + a.ID
}

// Entry is one audit record to write.
type Entry struct {
	TenantID   *uuid.UUID
	Actor      Actor
	Action     string // "<module>.<entity>.<verb>", e.g. "ops.settings.updated"
	Resource   string // "<module>.<entity>", e.g. "books.invoice"
	ResourceID string
	Before     any
	After      any
	IP         string
	RequestID  string
	At         time.Time
}

// Record is a stored audit entry.
type Record struct {
	ID         uuid.UUID       `json:"id"`
	TenantID   *uuid.UUID      `json:"tenant_id"`
	Actor      Actor           `json:"actor" ts:"{ id: string; name: string; type: 'agent' | 'api_key' | 'platform_admin' | 'system' | 'user' | (string & {}) }"`
	Action     string          `json:"action"`
	Resource   string          `json:"resource"`
	ResourceID string          `json:"resource_id"`
	Before     json.RawMessage `json:"before,omitempty"`
	After      json.RawMessage `json:"after,omitempty"`
	IP         string          `json:"ip,omitempty"`
	RequestID  string          `json:"request_id,omitempty"`
	At         time.Time       `json:"at"`
}

type ctxKey int

const (
	actorKey ctxKey = iota
	metaKey
)

type reqMeta struct{ ip, requestID string }

// WithActor stores the acting principal in ctx.
func WithActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, actorKey, a)
}

// ActorFrom returns the actor in ctx (or a system "unknown" actor).
func ActorFrom(ctx context.Context) Actor {
	if a, ok := ctx.Value(actorKey).(Actor); ok {
		return a
	}
	return System("unknown")
}

// WithRequestMeta stores client IP and request id in ctx.
func WithRequestMeta(ctx context.Context, ip, requestID string) context.Context {
	return context.WithValue(ctx, metaKey, reqMeta{ip: ip, requestID: requestID})
}

// Logger writes and queries audit records.
type Logger struct {
	db  *db.DB
	clk clock.Clock
}

// NewLogger builds a Logger.
func NewLogger(database *db.DB, clk clock.Clock) *Logger {
	if clk == nil {
		clk = clock.Real{}
	}
	return &Logger{db: database, clk: clk}
}

// Record inserts e using tx (the caller's business transaction).
func (l *Logger) Record(ctx context.Context, tx pgx.Tx, e Entry) error {
	if e.Action == "" {
		return fmt.Errorf("audit: action required")
	}
	if e.Actor.Type == "" {
		e.Actor = ActorFrom(ctx)
	}
	if m, ok := ctx.Value(metaKey).(reqMeta); ok {
		if e.IP == "" {
			e.IP = m.ip
		}
		if e.RequestID == "" {
			e.RequestID = m.requestID
		}
	}
	if e.At.IsZero() {
		e.At = l.clk.Now()
	}
	if e.TenantID == nil {
		if t := db.CurrentTenant(tx); t != uuid.Nil {
			e.TenantID = &t
		}
	}
	before, err := toJSON(e.Before)
	if err != nil {
		return fmt.Errorf("audit: before: %w", err)
	}
	after, err := toJSON(e.After)
	if err != nil {
		return fmt.Errorf("audit: after: %w", err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO platform.audit_log
		(id, tenant_id, actor_type, actor_id, actor_name, action, resource, resource_id, before, after, ip, request_id, at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		ids.New(), e.TenantID, e.Actor.Type, e.Actor.ID, e.Actor.Name, e.Action, e.Resource, e.ResourceID,
		before, after, e.IP, e.RequestID, e.At)
	if err != nil {
		return fmt.Errorf("audit: insert: %w", err)
	}
	return nil
}

// RecordStandalone writes e in its own platform transaction (for actions
// with no business transaction, e.g. failed logins).
func (l *Logger) RecordStandalone(ctx context.Context, e Entry) error {
	return l.db.InPlatformTx(ctx, func(tx pgx.Tx) error { return l.Record(ctx, tx, e) })
}

func toJSON(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	switch b := v.(type) {
	case json.RawMessage:
		if len(b) == 0 {
			return nil, nil
		}
		return b, nil
	case []byte:
		if len(b) == 0 {
			return nil, nil
		}
		return b, nil
	}
	return json.Marshal(v)
}

// Filter narrows Query. Zero values are ignored.
type Filter struct {
	TenantID     *uuid.UUID
	ActorType    string // one of ActorTypes
	ActorID      string
	ActionPrefix string // "books." or "ops.settings"
	Resource     string
	ResourceID   string
	From, To     time.Time
	Limit        int    // default 50, max 200
	Cursor       string // opaque, from a previous page
}

type cursor struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

// Query returns records newest first plus the next cursor ("" when done).
// Cross-tenant: platform/ops code only.
func (l *Logger) Query(ctx context.Context, f Filter) ([]Record, string, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var where []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if f.TenantID != nil {
		add("tenant_id = $%d", *f.TenantID)
	}
	if f.ActorType != "" {
		add("actor_type = $%d", f.ActorType)
	}
	if f.ActorID != "" {
		add("actor_id = $%d", f.ActorID)
	}
	if f.ActionPrefix != "" {
		add("action LIKE $%d", escapeLike(f.ActionPrefix)+"%")
	}
	if f.Resource != "" {
		add("resource = $%d", f.Resource)
	}
	if f.ResourceID != "" {
		add("resource_id = $%d", f.ResourceID)
	}
	if !f.From.IsZero() {
		add("at >= $%d", f.From)
	}
	if !f.To.IsZero() {
		add("at < $%d", f.To)
	}
	if f.Cursor != "" {
		var c cursor
		raw, err := base64.RawURLEncoding.DecodeString(f.Cursor)
		if err != nil || json.Unmarshal(raw, &c) != nil {
			return nil, "", apperr.BadRequest("invalid_cursor", "cursor is malformed")
		}
		args = append(args, c.At, c.ID)
		where = append(where, fmt.Sprintf("(at, id) < ($%d, $%d)", len(args)-1, len(args)))
	}
	q := `SELECT id, tenant_id, actor_type, actor_id, actor_name, action, resource, resource_id,
	             before, after, ip, request_id, at FROM platform.audit_log`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	args = append(args, limit+1)
	q += fmt.Sprintf(" ORDER BY at DESC, id DESC LIMIT $%d", len(args))

	var out []Record
	err := l.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r Record
			var before, after []byte
			if err := rows.Scan(&r.ID, &r.TenantID, &r.Actor.Type, &r.Actor.ID, &r.Actor.Name, &r.Action,
				&r.Resource, &r.ResourceID, &before, &after, &r.IP, &r.RequestID, &r.At); err != nil {
				return err
			}
			r.Before, r.After = before, after
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		last := out[limit-1]
		b, _ := json.Marshal(cursor{At: last.At, ID: last.ID})
		next = base64.RawURLEncoding.EncodeToString(b)
		out = out[:limit]
	}
	return out, next, nil
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
