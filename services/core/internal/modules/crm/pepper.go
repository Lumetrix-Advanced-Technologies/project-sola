package crm

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// The pepper rewrap (ADR-0010 §4, beta E10): OWLETLY_PII_PEPPER may hold "<version>:<pepper>,<old version>:<old
// pepper>" (config.PIIPeppers). New pseudonyms are derived with the first entry and stamped with its version
// (Contact.pepperVersion → crm.contacts.pepper_version). This job finds the contacts still carrying an older version,
// re-derives phone_hmac from phone_e164 with the current pepper and stamps the new version — in batches, every
// workspace, idempotent (a second run finds nothing). It runs at every worker start and hourly (module.go), and on
// demand as the global action crm.rewrap_pepper, which also reports what is left.
//
// Erased contacts have no phone any more (store.anonymize keeps phone_hmac, drops phone_e164): their pseudonym cannot
// be re-derived and stays at the version it was made with. While that version is still listed in OWLETLY_PII_PEPPER a
// consumer may read it (config.PepperFor); once the retired pepper is dropped from the ring those pseudonyms match
// nothing any more, which is the intended end of their life (security.md §6.5). The action counts them (kept_old_version)
// so the operator knows the rewrap is complete even though the count is not zero.

const (
	pepperRewrapBatch  = 500             // rows per transaction: short locks, no long transaction on a big table
	pepperRewrapBudget = 5 * time.Minute // one job run; a follow-up is enqueued when more remains
)

// PepperRewrapResult is what the action returns (and what the job logs).
type PepperRewrapResult struct {
	CurrentVersion int `json:"current_version"`
	// Rewrapped contacts moved to the current version by this call.
	Rewrapped int `json:"rewrapped"`
	// Remaining contacts with a phone that still carry another version (0 when the rewrap is complete; the job
	// continues until it is).
	Remaining int `json:"remaining"`
	// KeptOldVersion is erased contacts (no phone) whose pseudonym stays at an older version: not rewrappable.
	KeptOldVersion int `json:"kept_old_version"`
}

// RewrapPepper rewraps until nothing remains (the action: an operator wants it done now). Bounded by the batch loop
// only; the HTTP timeout of the ops action is the caller's.
func (s *service) RewrapPepper(ctx context.Context) (PepperRewrapResult, error) {
	res, _, err := s.rewrapPepper(ctx, time.Time{})
	return res, err
}

// pepperRewrapJob is the hourly job: rewraps within its time budget and enqueues a follow-up when work remains.
func (s *service) pepperRewrapJob(ctx context.Context, _ jobs.Job) error {
	res, more, err := s.rewrapPepper(ctx, s.d.Clock.Now().Add(pepperRewrapBudget))
	if err != nil {
		return err
	}
	if res.Rewrapped > 0 || more {
		s.d.Log.Info("crm: pepper rewrap", "version", res.CurrentVersion, "rewrapped", res.Rewrapped, "remaining", res.Remaining,
			"kept_old_version", res.KeptOldVersion)
	}
	if more {
		// the next run, now, rather than the hourly one: a rotation should finish in minutes
		if _, err := s.d.Jobs.Enqueue(ctx, jobs.Job{Kind: jobPepperRewrap, RunAt: s.d.Clock.Now(), UniqueKey: "crm:pepper:followup"}); err != nil {
			return err
		}
	}
	return nil
}

// rewrapPepper runs batches until none remains or until (a zero time means no deadline); more=true when it stopped
// with work left.
func (s *service) rewrapPepper(ctx context.Context, until time.Time) (PepperRewrapResult, bool, error) {
	version, pepper := s.d.Config.PIIPepperVersion, s.d.Config.PIIPepper
	if version < 1 || pepper == "" {
		return PepperRewrapResult{}, false, jobs.Permanent(errors.New("crm: no pepper configured"))
	}
	res := PepperRewrapResult{CurrentVersion: version}
	more := false
	for {
		if ctx.Err() != nil {
			return res, true, ctx.Err()
		}
		n, err := s.rewrapBatch(ctx, version, pepper)
		if err != nil {
			return res, true, err
		}
		res.Rewrapped += n
		if n < pepperRewrapBatch {
			break
		}
		if !until.IsZero() && !s.d.Clock.Now().Before(until) {
			more = true
			break
		}
	}
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT
				count(*) FILTER (WHERE phone_e164 IS NOT NULL),
				count(*) FILTER (WHERE phone_e164 IS NULL)
			FROM crm.contacts WHERE phone_hmac IS NOT NULL AND pepper_version IS DISTINCT FROM $1`, version).
			Scan(&res.Remaining, &res.KeptOldVersion)
	}); err != nil {
		return res, more, err
	}
	if res.Rewrapped > 0 {
		s.rewrapped.WithLabelValues().Add(float64(res.Rewrapped))
	}
	return res, more, nil
}

// rewrapBatch moves up to pepperRewrapBatch contacts to the current version in one platform transaction (RLS bypassed:
// every workspace). Rows another worker holds are skipped, a phone changed meanwhile is left to its own write (which
// already stamped the current version).
func (s *service) rewrapBatch(ctx context.Context, version int, pepper string) (int, error) {
	n := 0
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, phone_e164 FROM crm.contacts
			WHERE phone_e164 IS NOT NULL AND pepper_version IS DISTINCT FROM $1
			ORDER BY id LIMIT $2 FOR UPDATE SKIP LOCKED`, version, pepperRewrapBatch)
		if err != nil {
			return err
		}
		type row struct {
			id    uuid.UUID
			phone string
		}
		var batch []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.phone); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, r := range batch {
			tag, err := tx.Exec(ctx, `UPDATE crm.contacts SET phone_hmac=$2, pepper_version=$3 WHERE id=$1 AND phone_e164=$4`,
				r.id, contracts.PhoneHMAC(pepper, r.phone), version, r.phone)
			if err != nil {
				return fmt.Errorf("crm: rewrap %s: %w", r.id, err)
			}
			n += int(tag.RowsAffected())
		}
		return nil
	})
	return n, err
}
