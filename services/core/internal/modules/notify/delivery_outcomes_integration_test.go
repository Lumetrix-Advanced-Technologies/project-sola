package notify

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Review 2026-12-08: the NotifyDeliveryFailing alert read notify_messages_total, a counter of the process that sends —
// the worker after the live split, which serves no /metrics — and a bounce never incremented it. notify.delivery_outcomes
// (migration 0042) gives the monitoring role (postgres exporter) the outcomes from the database, as aggregate counts:
// a bounce counts, so does a message that never left the queue ("stuck"), and the caller needs no RLS bypass of its own.
func TestDeliveryOutcomesForMonitoring(t *testing.T) {
	h := newHarness(t)
	s := h.m.svc
	n := notifier{s}
	_, _ = n.Notify(h.ctx, uuid.Nil, contracts.Notice{Template: TplGeneric, Audience: contracts.NoticeEmail, Email: "ghost@example.com",
		Data: map[string]string{"title": "T", "body": "B"}})
	h.env.RunJobs(t, JobDeliver)
	first := h.messages()[0]
	must.NoErr(t, s.applyBounce(h.ctx, messaging.BounceReport{Kind: messaging.BounceHard, Recipient: "ghost@example.com", Status: "5.1.1",
		Diagnostic: "user unknown", MessageRef: first.ID.String()}))
	// a message nobody delivers (the delivery job does not run): queued long after it was due
	_, _ = n.Notify(h.ctx, uuid.Nil, contracts.Notice{Template: TplGeneric, Audience: contracts.NoticeEmail, Email: "late@example.com",
		Data: map[string]string{"title": "T2", "body": "B"}, DedupeKey: "late"})
	// the test clock is in the past: the bounce happened "now" as far as the database's window is concerned
	must.NoErr(t, h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `UPDATE notify.messages SET updated_at = now() WHERE id = $1`, first.ID)
		return err
	}))

	got := map[string]int64{}
	rows, err := h.env.DB.Pool().Query(h.ctx, `SELECT channel, status, messages FROM notify.delivery_outcomes('1 hour')`)
	must.NoErr(t, err)
	for rows.Next() {
		var ch, st string
		var c int64
		must.NoErr(t, rows.Scan(&ch, &st, &c))
		got[ch+"/"+st] = c
	}
	rows.Close()
	must.NoErr(t, rows.Err())
	if got["email/bounced"] != 1 || got["email/stuck"] != 1 {
		t.Fatalf("delivery outcomes %v", got)
	}
	// the caller itself sees no message (RLS forced, no bypass): only the aggregate leaves the function
	var visible int
	if err := h.env.DB.Pool().QueryRow(h.ctx, `SELECT count(*) FROM notify.messages`).Scan(&visible); err != nil || visible != 0 {
		t.Fatalf("the runtime role sees %d messages without a bypass (%v)", visible, err)
	}
}
