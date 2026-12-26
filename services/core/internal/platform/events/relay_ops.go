package events

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// --- ops ------------------------------------------------------------------------

// RecentEvent is a relayed event kept in the ring buffer.
type RecentEvent struct {
	Event
	PublishedAt time.Time         `json:"published_at"`
	Mode        string            `json:"mode"`
	Deliveries  map[string]string `json:"deliveries,omitempty"` // in-process: consumer -> processed|duplicate|dead
}

// Recent returns up to limit relayed events, newest first, optionally
// filtered by type prefix (e.g. "sales.") and tenant.
func (r *Relay) Recent(limit int, typePrefix string, tenantID uuid.UUID) []RecentEvent {
	return r.ring.list(limit, func(e RecentEvent) bool {
		return strings.HasPrefix(e.Type, typePrefix) && (tenantID == uuid.Nil || e.TenantID == tenantID)
	})
}

// OutboxStatus summarises the outbox for ops.
type OutboxStatus struct {
	Mode              string         `json:"mode"`
	Pending           int64          `json:"pending"`
	Retrying          int64          `json:"retrying"` // pending rows that failed at least once
	OldestPendingSec  float64        `json:"oldest_pending_seconds"`
	PublishedLastHour int64          `json:"published_last_hour"`
	DeadLetters       int64          `json:"dead_letters"`
	LastErrors        []OutboxError  `json:"last_errors"`
	Consumers         []ConsumerInfo `json:"consumers"`
}

// OutboxError is a failing outbox row.
type OutboxError struct {
	ID        uuid.UUID `json:"id"`
	Type      string    `json:"type"`
	Attempts  int       `json:"attempts"`
	LastError string    `json:"last_error"`
	NextAt    time.Time `json:"next_attempt_at"`
}

// Status reports outbox lag and failures.
func (r *Relay) Status(ctx context.Context) (OutboxStatus, error) {
	st := OutboxStatus{Mode: r.Mode(), Consumers: r.Consumers(), LastErrors: []OutboxError{}}
	now := r.clk.Now()
	err := r.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var oldest *time.Time
		if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE attempts > 0), min(created_at)
			FROM platform.outbox WHERE published_at IS NULL`).Scan(&st.Pending, &st.Retrying, &oldest); err != nil {
			return err
		}
		if oldest != nil {
			st.OldestPendingSec = now.Sub(*oldest).Seconds()
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.outbox WHERE published_at >= $1`, now.Add(-time.Hour)).Scan(&st.PublishedLastHour); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.inbox WHERE status='dead'`).Scan(&st.DeadLetters); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id, type, attempts, coalesce(last_error,''), next_attempt_at FROM platform.outbox
			WHERE published_at IS NULL AND attempts > 0 ORDER BY next_attempt_at LIMIT 20`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e OutboxError
			if err := rows.Scan(&e.ID, &e.Type, &e.Attempts, &e.LastError, &e.NextAt); err != nil {
				return err
			}
			st.LastErrors = append(st.LastErrors, e)
		}
		return rows.Err()
	})
	return st, err
}

// DeadLetter is a dead-lettered delivery.
type DeadLetter struct {
	Consumer  string     `json:"consumer"`
	EventID   uuid.UUID  `json:"event_id"`
	TenantID  *uuid.UUID `json:"tenant_id"`
	EventType string     `json:"event_type"`
	Attempts  int        `json:"attempts"`
	LastError string     `json:"last_error"`
	At        time.Time  `json:"at"`
}

// DeadLetters lists dead-lettered deliveries, newest first.
func (r *Relay) DeadLetters(ctx context.Context, consumer string, limit int) ([]DeadLetter, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []DeadLetter
	err := r.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT consumer, event_id, tenant_id, event_type, attempts, coalesce(last_error,''), processed_at
			FROM platform.inbox WHERE status='dead' AND ($1 = '' OR consumer = $1) ORDER BY processed_at DESC LIMIT $2`, consumer, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d DeadLetter
			if err := rows.Scan(&d.Consumer, &d.EventID, &d.TenantID, &d.EventType, &d.Attempts, &d.LastError, &d.At); err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// Replay re-delivers dead letters. With eventID == uuid.Nil every dead letter
// of consumer (or of all consumers when consumer == "") is replayed. The dead
// inbox rows are removed and the outbox rows are reset to pending, so other
// consumers that already processed them skip them via the inbox. Returns the
// number of events re-queued.
func (r *Relay) Replay(ctx context.Context, consumer string, eventID uuid.UUID) (int64, error) {
	var n int64
	now := r.clk.Now()
	err := r.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM platform.inbox WHERE status='dead'
			AND ($1 = '' OR consumer = $1) AND ($2::uuid = '00000000-0000-0000-0000-000000000000' OR event_id = $2)
			RETURNING event_id`, consumer, eventID)
		if err != nil {
			return err
		}
		idsList, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		if len(idsList) == 0 {
			return apperr.NotFound("dead letter", nil)
		}
		tag, err := tx.Exec(ctx, `UPDATE platform.outbox SET published_at=NULL, attempts=0, next_attempt_at=$2, last_error=NULL
			WHERE id = ANY($1)`, idsList, now)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

// Prune deletes published outbox rows and processed inbox rows older than
// olderThan (dead letters are kept until replayed).
func (r *Relay) Prune(ctx context.Context, olderThan time.Duration) (int64, error) {
	cut := r.clk.Now().Add(-olderThan)
	var n int64
	err := r.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		t1, err := tx.Exec(ctx, `DELETE FROM platform.outbox WHERE published_at < $1
			AND NOT EXISTS (SELECT 1 FROM platform.inbox i WHERE i.event_id = platform.outbox.id AND i.status='dead')`, cut)
		if err != nil {
			return err
		}
		t2, err := tx.Exec(ctx, `DELETE FROM platform.inbox WHERE status='processed' AND processed_at < $1`, cut)
		n = t1.RowsAffected() + t2.RowsAffected()
		return err
	})
	return n, err
}

// --- ring buffer ------------------------------------------------------------

type ring struct {
	mu   sync.Mutex
	buf  []RecentEvent
	next int
	full bool
}

func newRing(n int) *ring { return &ring{buf: make([]RecentEvent, n)} }

func (r *ring) add(e RecentEvent) {
	r.mu.Lock()
	r.buf[r.next] = e
	r.next = (r.next + 1) % len(r.buf)
	if r.next == 0 {
		r.full = true
	}
	r.mu.Unlock()
}

func (r *ring) list(limit int, keep func(RecentEvent) bool) []RecentEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	if limit <= 0 || limit > len(r.buf) {
		limit = len(r.buf)
	}
	n := r.next
	if r.full {
		n = len(r.buf)
	}
	out := make([]RecentEvent, 0, min(limit, n))
	for i := 0; i < n && len(out) < limit; i++ {
		idx := (r.next - 1 - i + len(r.buf)) % len(r.buf)
		if keep(r.buf[idx]) {
			out = append(out, r.buf[idx])
		}
	}
	return out
}
