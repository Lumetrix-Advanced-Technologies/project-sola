package pilot

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// The daily digest (task C6, ADR-0030 §6): once a day, at DigestHour in the workspace's own zone, every owner and admin
// of a workspace whose autopilot did anything in the last 24 hours (a proposal, or an approval still open) is told by
// notify's pilot_digest — email and SMS, NOT urgent, so the person's quiet hours hold it (notify sends it when they end)
// — what it did: done, failed, not done, waiting for an approval, suggested, the dry run's would-haves (act and
// approve), the actions the anomaly stop paused, the largest items, and their own signed stop link (stoplink.go): one
// tap stops it.
//
// pilot.digest runs every hour and fans out per workspace: it lists the active workspaces (pilot.digest_workspaces, a
// SECURITY DEFINER id list like due_approvals) and enqueues one pilot.digest_workspace job for each whose local hour is
// DigestHour (or, when the drifting hourly run skipped it, up to DigestCatchUpHours later), unique per workspace and
// local date; notify's dedupe key ("pilot:digest:<date>") sends each person one digest a day whatever retries happen.

// Jobs of the digest.
const (
	JobDigest          = "pilot.digest"           // every hour: the workspaces whose digest hour it is
	JobDigestWorkspace = "pilot.digest_workspace" // one workspace's digest
)

// DigestTemplate is notify's template of the digest.
const DigestTemplate = "pilot_digest"

// DigestHour is the local hour (the workspace's zone) the digest is sent at.
const DigestHour = 9

// DigestCatchUpHours is how long after DigestHour a late fan-out still sends the day's digest (09:00 to noon).
const DigestCatchUpHours = 3

// digestEvery is how often the fan-out runs.
const digestEvery = time.Hour

type digestJob struct {
	Date string `json:"date"` // the workspace's local date (YYYY-MM-DD)
}

// runDigest is the job pilot.digest.
func (s *service) runDigest(ctx context.Context, _ jobs.Job) error {
	_, err := s.fanOutDigests(ctx, s.d.Clock.Now())
	return err
}

// fanOutDigests enqueues the digest of every active workspace whose local time at now is in its digest hours (how
// many).
func (s *service) fanOutDigests(ctx context.Context, now time.Time) (int, error) {
	var list []uuid.UUID
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id FROM pilot.digest_workspaces($1, $2)`, now.Add(-24*time.Hour), 10000)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var tid uuid.UUID
			if err := rows.Scan(&tid); err != nil {
				return err
			}
			list = append(list, tid)
		}
		return rows.Err()
	}); err != nil {
		return 0, err
	}
	n := 0
	for _, tid := range list {
		_, loc, _ := contracts.WorkspaceZone(ctx, s.d.Ports, tid) // Asia/Dhaka when the profile names none
		local := now.In(loc)
		// DigestHour or a later run within DigestCatchUpHours (BUG-1427): the hourly fan-out is scheduled an hour after the
		// last run finished, so it drifts and may skip the digest hour; the unique key and notify's dedupe key send the
		// day's digest once whichever run enqueues it
		if h := local.Hour(); h < DigestHour || h >= DigestHour+DigestCatchUpHours {
			continue
		}
		date := local.Format(time.DateOnly)
		id := tid
		if _, err := s.d.Jobs.Enqueue(ctx, jobs.Job{Kind: JobDigestWorkspace, TenantID: &id, Payload: jobs.MustJSON(digestJob{Date: date}),
			UniqueKey: "pilot:digest:" + tid.String() + ":" + date}); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// Digest is what one workspace's digest says (the last 24 hours).
type Digest struct {
	Date      string
	Done      int
	Failed    int
	Refused   int
	Waiting   int // proposals of the period still waiting for an approval
	Suggested int
	DryRun    int
	WouldAct  int
	WouldAsk  int
	Other     int // skipped, rejected, expired, queued, executing
	Pending   int // every approval still open (any age)
	Paused    []string
	Top       []digestItem
}

type digestItem struct {
	Action string
	Amount *money.Amount
	Status string
}

func (d Digest) total() int {
	return d.Done + d.Failed + d.Refused + d.Waiting + d.Suggested + d.DryRun + d.Other
}

// digestOf reads one workspace's last 24 hours.
func (s *service) digestOf(ctx context.Context, tid uuid.UUID, now time.Time) (Digest, error) {
	var d Digest
	since := now.Add(-24 * time.Hour)
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT status, outcome, count(*) FROM pilot.proposals WHERE tenant_id=$1 AND created_at >= $2
			GROUP BY status, outcome`, tid, since)
		if err != nil {
			return err
		}
		for rows.Next() {
			var st, outcome string
			var n int
			if err := rows.Scan(&st, &outcome, &n); err != nil {
				rows.Close()
				return err
			}
			switch st {
			case StatusExecuted:
				d.Done += n
			case StatusFailed:
				d.Failed += n
			case StatusRefused:
				d.Refused += n
			case StatusAwaitingApproval:
				d.Waiting += n
			case StatusSuggested:
				d.Suggested += n
			case StatusDryRun:
				d.DryRun += n
				switch outcome {
				case OutcomeAct:
					d.WouldAct += n
				case OutcomeApprove:
					d.WouldAsk += n
				}
			default:
				d.Other += n
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM pilot.approvals WHERE tenant_id=$1 AND status='pending'`, tid).Scan(&d.Pending); err != nil {
			return err
		}
		paused, err := tx.Query(ctx, `SELECT action FROM pilot.policies WHERE tenant_id=$1 AND branch_id IS NULL AND paused_at IS NOT NULL
			ORDER BY action`, tid)
		if err != nil {
			return err
		}
		for paused.Next() {
			var code string
			if err := paused.Scan(&code); err != nil {
				paused.Close()
				return err
			}
			d.Paused = append(d.Paused, code)
		}
		paused.Close()
		if err := paused.Err(); err != nil {
			return err
		}
		top, err := tx.Query(ctx, `SELECT action, amount_minor, currency, status FROM pilot.proposals
			WHERE tenant_id=$1 AND created_at >= $2 AND status IN ('executed', 'failed', 'awaiting_approval', 'refused')
			ORDER BY amount_minor DESC NULLS LAST, created_at DESC LIMIT 3`, tid, since)
		if err != nil {
			return err
		}
		defer top.Close()
		for top.Next() {
			var it digestItem
			var minor *int64
			var cur *string
			if err := top.Scan(&it.Action, &minor, &cur, &it.Status); err != nil {
				return err
			}
			if minor != nil && cur != nil {
				a := money.New(*minor, strings.TrimSpace(*cur))
				it.Amount = &a
			}
			d.Top = append(d.Top, it)
		}
		return top.Err()
	})
	return d, err
}

var digestStatus = map[string][2]string{
	StatusExecuted:         {"done", "সম্পন্ন"},
	StatusFailed:           {"failed", "ব্যর্থ"},
	StatusAwaitingApproval: {"waiting for an approval", "অনুমোদনের অপেক্ষায়"},
	StatusRefused:          {"not done (a limit or a refusal)", "করা হয়নি (সীমা বা প্রত্যাখ্যান)"},
}

// data is the template's data of a digest (every value plain text).
func (d Digest) data() map[string]string {
	itoa := strconv.Itoa
	out := map[string]string{"date": d.Date, "done": itoa(d.Done), "failed": itoa(d.Failed), "refused": itoa(d.Refused),
		"waiting": itoa(d.Waiting), "suggested": itoa(d.Suggested), "dry_run": itoa(d.DryRun), "would_act": itoa(d.WouldAct),
		"would_approve": itoa(d.WouldAsk), "pending": itoa(d.Pending), "total": itoa(d.total())}
	var en, bn []string
	for _, it := range d.Top {
		title, tbn := it.Action, titleBN[it.Action]
		if a, ok := ActionByCode(it.Action); ok {
			title = a.Title
		}
		if tbn == "" {
			tbn = title
		}
		amt := ""
		if it.Amount != nil {
			amt = ", " + it.Amount.Format()
		}
		st := digestStatus[it.Status]
		en = append(en, "- "+title+amt+": "+st[0])
		bn = append(bn, "- "+tbn+amt+": "+st[1])
	}
	if len(en) > 0 {
		out["lines"], out["lines_bn"] = strings.Join(en, "\n"), strings.Join(bn, "\n")
	}
	if len(d.Paused) > 0 {
		var pe, pb []string
		for _, code := range d.Paused {
			t := code
			if a, ok := ActionByCode(code); ok {
				t = a.Title
			}
			pe = append(pe, t)
			if b := titleBN[code]; b != "" {
				t = b
			}
			pb = append(pb, t)
		}
		out["paused"], out["paused_bn"] = strings.Join(pe, ", "), strings.Join(pb, ", ")
	}
	return out
}

// runDigestWorkspace is the job pilot.digest_workspace: one workspace's digest to each owner and admin, each with
// their own stop link. Nothing happened: nothing is sent. Without notify: nothing (the console shows it all).
func (s *service) runDigestWorkspace(ctx context.Context, j jobs.Job) error {
	var in digestJob
	if err := j.Decode(&in); err != nil || j.TenantID == nil || in.Date == "" {
		return jobs.Permanent(fmt.Errorf("pilot: bad digest payload: %v", err))
	}
	tid := *j.TenantID
	now := s.d.Clock.Now()
	d, err := s.digestOf(ctx, tid, now)
	if err != nil {
		return err
	}
	d.Date = in.Date
	if d.total() == 0 && d.Pending == 0 && len(d.Paused) == 0 {
		return nil
	}
	n, err := ports.Get[contracts.Notifier](s.d.Ports)
	if err != nil {
		s.d.Log.Warn("pilot: notify is not available: no digest", "tenant_id", tid)
		return nil
	}
	people, err := s.approvers(ctx, tid)
	if err != nil {
		return err
	}
	data := d.data()
	data["action_url"] = strings.TrimRight(s.d.Config.ConsoleBaseURL(), "/") + "/pilot/activity"
	var firstErr error
	for _, person := range people {
		pd := make(map[string]string, len(data)+1)
		for k, v := range data {
			pd[k] = v
		}
		pd["stop_url"] = s.stopURL(tid, person.ID, now.Add(StopLinkTTL))
		if _, err := n.Notify(ctx, tid, contracts.Notice{Template: DigestTemplate, Audience: contracts.NoticeUser, UserID: person.ID,
			Data: pd, DedupeKey: "pilot:digest:" + in.Date}); err != nil {
			if apperr.IsNotFound(err) { // left the workspace meanwhile
				continue
			}
			s.d.Log.Warn("pilot: send a digest", "tenant_id", tid, "err", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr // retried: notify's dedupe key sends nobody twice
}
