package books

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// eventPayloads returns the payloads of the tenant's outbox events of type typ, oldest first.
func (e *testEnv) eventPayloads(t *testing.T, typ string) []map[string]any {
	t.Helper()
	var out []map[string]any
	err := e.DB.InPlatformReadTx(e.ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(e.ctx, `SELECT data FROM platform.outbox WHERE tenant_id = $1 AND type = $2 ORDER BY created_at, id`, e.Tenant, typ)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var b []byte
			if err := rows.Scan(&b); err != nil {
				return err
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("outbox %s: %v", typ, err)
	}
	return out
}

// TestPeriodEventsArePublished (BUG-0424, D-054): a lock publishes books.period.closed for every period it closes,
// and one with period_id null when the lock date falls inside a period; a reopen publishes books.period.reopened for
// every period it opens again, with the reason. Payload as in event-catalog.md §3.6.
func TestPeriodEventsArePublished(t *testing.T) {
	e := newTestEnv(t)
	tok := e.Token(t, "accountant")
	c := e.company(t)

	rec := e.Do(t, "POST", "/v1/books/fiscal-periods/lock", tok, map[string]any{"through_date": "2026-08-31"})
	testkit.Status(t, rec, http.StatusOK)
	lr := testkit.JSON[LockResult](t, rec)
	closed := e.eventPayloads(t, EventPeriodClosed)
	if len(closed) != len(lr.LockedPeriods) || len(closed) < 2 {
		t.Fatalf("%d period.closed events for %d locked periods", len(closed), len(lr.LockedPeriods))
	}
	byName := map[string]map[string]any{}
	for _, ev := range closed {
		name, _ := ev["name"].(string)
		byName[name] = ev
	}
	for _, p := range lr.LockedPeriods {
		ev := byName[p.Name]
		if ev == nil || ev["company_id"] != c.ID.String() || ev["period_id"] != p.ID.String() || ev["starts_on"] != p.StartsOn.String() ||
			ev["ends_on"] != p.EndsOn.String() || ev["by"] == nil {
			t.Fatalf("period.closed for %s: %v", p.Name, ev)
		}
	}
	if ev := byName["2026-08"]; ev == nil || ev["starts_on"] != "2026-08-01" || ev["ends_on"] != "2026-08-31" {
		t.Fatalf("period.closed for August: %v", ev)
	}
	if byName["2026-09"] != nil {
		t.Fatal("September announced closed")
	}

	// a lock date inside a period closes no period and is still announced
	testkit.Status(t, e.Do(t, "POST", "/v1/books/fiscal-periods/lock", tok, map[string]any{"through_date": "2026-09-15"}), http.StatusOK)
	closed = e.eventPayloads(t, EventPeriodClosed)
	if len(closed) != len(lr.LockedPeriods)+1 {
		t.Fatalf("%d period.closed events after the mid-period lock", len(closed))
	}
	if ev := closed[len(closed)-1]; ev["company_id"] != c.ID.String() || ev["period_id"] != nil || ev["name"] != "lock_date" ||
		ev["starts_on"] != nil || ev["ends_on"] != "2026-09-15" {
		t.Fatalf("mid-period lock: %v", ev)
	}

	// reopening from 1 August opens August only (September never closed)
	testkit.Status(t, e.Do(t, "POST", "/v1/books/fiscal-periods/reopen", tok,
		map[string]any{"from_date": "2026-08-01", "reason": "late supplier bill"}), http.StatusOK)
	reopened := e.eventPayloads(t, EventPeriodReopened)
	if len(reopened) != 1 {
		t.Fatalf("%d period.reopened events: %v", len(reopened), reopened)
	}
	if ev := reopened[0]; ev["company_id"] != c.ID.String() || ev["period_id"] != byName["2026-08"]["period_id"] || ev["name"] != "2026-08" ||
		ev["starts_on"] != "2026-08-01" || ev["ends_on"] != "2026-08-31" || ev["reason"] != "late supplier bill" || ev["by"] == nil {
		t.Fatalf("period.reopened: %v", ev)
	}
}
