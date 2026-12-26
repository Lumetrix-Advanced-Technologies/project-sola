package jobs

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Get loads one job.
func (q *Queue) Get(ctx context.Context, id uuid.UUID) (Job, error) {
	var j Job
	err := q.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		j, err = scanJob(tx.QueryRow(ctx, `SELECT `+jobCols+` FROM platform.jobs WHERE id=$1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("job", id)
		}
		return err
	})
	return j, err
}

// Retry resets a failed/dead job to run now with a fresh attempt budget.
func (q *Queue) Retry(ctx context.Context, id uuid.UUID) (Job, error) {
	now := q.clk.Now()
	var j Job
	err := q.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var err error
		j, err = scanJob(tx.QueryRow(ctx, `UPDATE platform.jobs SET status='pending', attempts=0, run_at=$2,
			finished_at=NULL, updated_at=$2 WHERE id=$1 AND status IN ('failed','dead') RETURNING `+jobCols, id, now))
		if errors.Is(err, pgx.ErrNoRows) {
			if _, gerr := q.Get(ctx, id); gerr != nil {
				return gerr
			}
			return apperr.Conflict("job_not_retryable", "only failed or dead jobs can be retried")
		}
		if err != nil && apperr.IsConflict(err) {
			return apperr.Conflict("job_duplicate_active", "another job with the same unique key is active")
		}
		return err
	})
	if err == nil {
		q.signal()
	}
	return j, err
}

// Cancel dead-letters a pending/failed job with reason.
func (q *Queue) Cancel(ctx context.Context, id uuid.UUID, reason string) (Job, error) {
	now := q.clk.Now()
	var j Job
	err := q.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var err error
		j, err = scanJob(tx.QueryRow(ctx, `UPDATE platform.jobs SET status='dead', last_error=$3, finished_at=$2, updated_at=$2
			WHERE id=$1 AND status IN ('pending','failed') RETURNING `+jobCols, id, now, "cancelled: "+reason))
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.Conflict("job_not_cancellable", "only pending or failed jobs can be cancelled")
		}
		return err
	})
	return j, err
}

// Filter narrows List.
type Filter struct {
	Status   string
	Kind     string // exact, or prefix ending with "." / "*"
	TenantID *uuid.UUID
	Limit    int
	Before   uuid.UUID // keyset cursor: ids lower than this (newest first)
}

// List returns jobs newest first.
func (q *Queue) List(ctx context.Context, f Filter) ([]Job, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	kind, prefix := f.Kind, ""
	if strings.HasSuffix(kind, "*") || strings.HasSuffix(kind, ".") {
		prefix, kind = strings.TrimSuffix(kind, "*"), ""
	}
	var out []Job
	err := q.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+jobCols+` FROM platform.jobs
			WHERE ($1 = '' OR status = $1) AND ($2 = '' OR kind = $2) AND ($3 = '' OR kind LIKE $3 || '%')
			  AND ($4::uuid IS NULL OR tenant_id = $4) AND ($5::uuid = '00000000-0000-0000-0000-000000000000' OR id < $5)
			ORDER BY id DESC LIMIT $6`, f.Status, kind, prefix, f.TenantID, f.Before, f.Limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			j, err := scanJob(rows)
			if err != nil {
				return err
			}
			out = append(out, j)
		}
		return rows.Err()
	})
	return out, err
}

// KindStats aggregates one kind.
type KindStats struct {
	Kind    string `json:"kind"`
	Pending int    `json:"pending"`
	Running int    `json:"running"`
	Failed  int    `json:"failed"`
	Dead    int    `json:"dead"`
	Done    int    `json:"done"`
}

// Stats is a queue overview.
type Stats struct {
	ByStatus map[string]int `json:"by_status"`
	ByKind   []KindStats    `json:"by_kind"`
	// OldestDueSeconds is how long the oldest due row (pending or failed, run_at passed) of any kind has waited: rows
	// of a kind no worker runs count too (the ops Jobs page and the vmalert rule should see them).
	OldestDueSeconds float64 `json:"oldest_due_seconds"`
	// OldestDueRegisteredSeconds is the same for the kinds this process's workers run (RegisteredKinds), the rows a
	// worker will claim: how far behind the queue is. 0 when none is due or none is registered. Added 2026-12-18
	// (BUG-1041) for the e2e harness's wait for the backlog, which an older row of an unregistered kind would pin.
	OldestDueRegisteredSeconds float64    `json:"oldest_due_registered_seconds" ts:"?"`
	RegisteredKinds            []KindInfo `json:"registered_kinds"`
}

// Stats summarises the queue for ops.
func (q *Queue) Stats(ctx context.Context) (Stats, error) {
	st := Stats{ByStatus: map[string]int{}, RegisteredKinds: q.Kinds()}
	now := q.clk.Now()
	err := q.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT kind, status, count(*) FROM platform.jobs GROUP BY kind, status ORDER BY kind`)
		if err != nil {
			return err
		}
		byKind := map[string]*KindStats{}
		var order []string
		for rows.Next() {
			var k, s string
			var n int
			if err := rows.Scan(&k, &s, &n); err != nil {
				rows.Close()
				return err
			}
			st.ByStatus[s] += n
			ks, ok := byKind[k]
			if !ok {
				ks = &KindStats{Kind: k}
				byKind[k] = ks
				order = append(order, k)
			}
			switch s {
			case StatusPending:
				ks.Pending = n
			case StatusRunning:
				ks.Running = n
			case StatusFailed:
				ks.Failed = n
			case StatusDead:
				ks.Dead = n
			case StatusDone:
				ks.Done = n
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, k := range order {
			st.ByKind = append(st.ByKind, *byKind[k])
		}
		var oldest *time.Time
		if err := tx.QueryRow(ctx, `SELECT min(run_at) FROM platform.jobs WHERE status IN ('pending','failed') AND run_at <= $1`, now).Scan(&oldest); err != nil {
			return err
		}
		if oldest != nil {
			st.OldestDueSeconds = now.Sub(*oldest).Seconds()
		}
		// the rows claim would pick (its predicate), so an unclaimable older row does not hide how far behind it is
		if kinds := q.kindNames(); len(kinds) > 0 {
			var oldestReg *time.Time
			if err := tx.QueryRow(ctx, `SELECT min(run_at) FROM platform.jobs WHERE status IN ('pending','failed') AND run_at <= $1
				AND kind = ANY($2)`, now, kinds).Scan(&oldestReg); err != nil {
				return err
			}
			if oldestReg != nil {
				st.OldestDueRegisteredSeconds = now.Sub(*oldestReg).Seconds()
			}
		}
		return nil
	})
	return st, err
}

// Prune deletes done/dead jobs finished before now-olderThan.
func (q *Queue) Prune(ctx context.Context, olderThan time.Duration) (int64, error) {
	var n int64
	err := q.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM platform.jobs WHERE status IN ('done','dead') AND finished_at < $1`, q.clk.Now().Add(-olderThan))
		n = tag.RowsAffected()
		return err
	})
	return n, err
}
