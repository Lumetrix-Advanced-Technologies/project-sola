package notify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// Receipts, bounces, complaints and opt-outs. They touch platform rows (suppressions) and messages of any
// workspace found by the provider's reference, so they run in platform transactions; they never read message
// bodies and never return them.

// hint masks an address for the suppression list.
func hint(channel, addr string) string {
	if channel == ChannelSMS {
		return messaging.MaskPhone(addr)
	}
	return messaging.MaskEmail(addr)
}

// normAddr normalises an address for a channel ("" when invalid).
func normAddr(channel, addr string) string {
	if channel == ChannelEmail {
		return normEmail(addr)
	}
	p, err := normPhone(addr)
	if err != nil {
		return ""
	}
	return p
}

// suppressAddr adds an address to the suppression list (audited). It returns whether the list changed.
func (s *service) suppressAddr(ctx context.Context, channel, addr, reason, detail string, expires *time.Time) (bool, error) {
	a := normAddr(channel, addr)
	if a == "" {
		return false, apperr.Invalid("invalid address", apperr.Field("address", "invalid", "not a valid "+channel+" address"))
	}
	var changed bool
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var err error
		changed, err = s.st.suppress(ctx, tx, ids.New(), channel, addressHash(s.pepper, channel, a), hint(channel, a), reason, detail,
			audit.ActorFrom(ctx).String(), s.now(), expires)
		if err != nil || !changed {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "notify.suppression.added", Resource: "notify.suppression",
			ResourceID: hint(channel, a), After: map[string]any{"channel": channel, "reason": reason, "detail": clip(detail, 200)}})
	})
	return changed, err
}

// unsuppress removes an address from the suppression list (audited).
func (s *service) unsuppress(ctx context.Context, channel, addr string) (int64, error) {
	a := normAddr(channel, addr)
	if a == "" {
		return 0, nil
	}
	var n int64
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var err error
		if n, err = s.st.unsuppress(ctx, tx, channel, addressHash(s.pepper, channel, a)); err != nil || n == 0 {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "notify.suppression.removed", Resource: "notify.suppression",
			ResourceID: hint(channel, a), After: map[string]any{"channel": channel}})
	})
	return n, err
}

// --- email bounces ---------------------------------------------------------------------------------------------

// runBouncePoll drains the bounce mailbox (when OWLETLY_MAIL_BOUNCE_URL is set).
func (s *service) runBouncePoll(ctx context.Context, _ jobs.Job) error {
	if s.tr.bounce == nil {
		return nil
	}
	_, err := s.tr.bounce.Drain(ctx, 200, func(raw []byte) error {
		reports, err := messaging.ParseBounce(raw)
		if errors.Is(err, messaging.ErrNotAReport) {
			return nil // auto-replies and junk: delete
		}
		if err != nil {
			return err
		}
		for _, r := range reports {
			if err := s.applyBounce(ctx, r); err != nil {
				return err
			}
		}
		return nil
	})
	return err
}

// applyBounce records one bounce or complaint: hard bounces and complaints suppress the address, the message (when
// the report names it) becomes bounced / complained. Soft and policy bounces are recorded on the message only.
func (s *service) applyBounce(ctx context.Context, r messaging.BounceReport) error {
	ctx = audit.WithActor(ctx, audit.System("notify.bounces"))
	s.bounces.WithLabelValues(r.Kind).Inc()
	switch r.Kind {
	case messaging.BounceHard:
		if _, err := s.suppressAddr(ctx, ChannelEmail, r.Recipient, "hard_bounce", strings.TrimSpace(r.Status+" "+r.Diagnostic), nil); err != nil && !apperr.IsConflict(err) {
			if apperr.From(err).Code != "validation_failed" {
				return err
			}
		}
	case messaging.BounceComplaint:
		if _, err := s.suppressAddr(ctx, ChannelEmail, r.Recipient, "complaint", r.Diagnostic, nil); err != nil && apperr.From(err).Code != "validation_failed" {
			return err
		}
	}
	id, err := uuid.Parse(r.MessageRef)
	if err != nil {
		return nil
	}
	now := s.now()
	return s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		m, err := s.st.message(ctx, tx, id, true)
		if apperr.IsNotFound(err) {
			return nil
		}
		if err != nil || m.Channel != ChannelEmail {
			return err
		}
		switch r.Kind {
		case messaging.BounceHard:
			m.Status = StatusBounced
		case messaging.BounceComplaint:
			m.Status = StatusComplained
		case messaging.BouncePolicy:
			m.Status = StatusBounced
		}
		m.StatusReason = clip(strings.TrimSpace(r.Kind+" "+r.Status+" "+r.Diagnostic), 300)
		return s.st.updateMessage(ctx, tx, m, now)
	})
}

// --- SMS receipts and replies ------------------------------------------------------------------------------------

// stopWords opt a number out of every Owletly SMS (replying to the route); startWords opt it back in.
var (
	stopWords  = map[string]bool{"STOP": true, "STOPALL": true, "UNSUBSCRIBE": true, "CANCEL": true, "END": true, "QUIT": true, "বন্ধ": true}
	startWords = map[string]bool{"START": true, "UNSTOP": true, "চালু": true}
)

// callbackReplayTTL is how long a signed SMS callback is remembered: longer than the Android gateway's ±5 minute
// timestamp window (messaging.AndroidSignatureOK), so a captured callback cannot be replayed while its signature is
// still accepted. Providers without a timestamp (the simulator) are covered for this long only.
const callbackReplayTTL = 11 * time.Minute

// replayedCallback is the nonce store of signed SMS callbacks (phase-1 review gap, 2026-12-07): it remembers each
// accepted callback and reports a second arrival. Called only after the signature checked out, so forged requests
// cannot fill it. A cache failure lets the callback through (receipts are idempotent; a lost STOP or delivery report
// would be worse).
//
// The key is the provider and the callback's canonical signature (messaging.CallbackIdentity), not the raw headers
// and body (review 2026-12-08): the gateway's hex signature verifies in any letter case and Twilio's covers its
// parameters in any order, so a raw-bytes key let the same capture through again with the signature upper-cased.
// Only the headers that provider verified count (review 2026-12-11: another provider's signature header added to a
// capture made it "new" again). A provider without a signature scheme there falls back to the body.
func (s *service) replayedCallback(ctx context.Context, provider string, r *http.Request, body []byte) bool {
	h := sha256.New()
	h.Write([]byte(provider))
	h.Write([]byte{0})
	if id := messaging.CallbackIdentity(provider, r); id != "" {
		h.Write([]byte(id))
	} else {
		h.Write(body)
	}
	n, err := s.d.Cache.Incr(ctx, "notify:sms_callback:"+hex.EncodeToString(h.Sum(nil)), callbackReplayTTL)
	if err != nil {
		s.d.Log.Warn("notify: SMS callback nonce store unavailable", "err", err)
		return false
	}
	if n > 1 {
		s.d.Log.Warn("notify: replayed SMS callback ignored", "provider", provider)
		return true
	}
	return false
}

// applyReceipts records delivery reports and replies from a provider.
func (s *service) applyReceipts(ctx context.Context, provider string, rcs []messaging.Receipt) error {
	ctx = audit.WithActor(ctx, audit.System("notify.sms_receipts"))
	for _, rc := range rcs {
		if rc.Inbound != nil {
			word := strings.ToUpper(strings.TrimSpace(strings.Trim(rc.Inbound.Text, ".!")))
			switch {
			case stopWords[word]:
				if _, err := s.suppressAddr(ctx, ChannelSMS, rc.Inbound.From, "unsubscribe", "replied "+word+" to "+provider, nil); err != nil &&
					apperr.From(err).Code != "validation_failed" {
					return err
				}
			case startWords[word]:
				if err := s.unsuppressOptOut(ctx, rc.Inbound.From); err != nil {
					return err
				}
			}
			continue
		}
		if err := s.applyStatus(ctx, provider, rc); err != nil {
			return err
		}
	}
	return nil
}

// unsuppressOptOut lifts only an opt-out (never a bounce, complaint or operator block).
func (s *service) unsuppressOptOut(ctx context.Context, from string) error {
	a := normAddr(ChannelSMS, from)
	if a == "" {
		return nil
	}
	return s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM notify.suppressions WHERE channel='sms' AND address_hash=$1 AND reason='unsubscribe'`,
			addressHash(s.pepper, ChannelSMS, a))
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "notify.suppression.removed", Resource: "notify.suppression",
			ResourceID: hint(ChannelSMS, a), After: map[string]any{"channel": ChannelSMS, "reason": "replied START"}})
	})
}

// applyStatus moves a sent SMS to delivered or failed. Statuses only move forward (a late "sent" never overwrites
// "delivered").
func (s *service) applyStatus(ctx context.Context, provider string, rc messaging.Receipt) error {
	now := s.now()
	return s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var m Message
		var err error
		if id, perr := uuid.Parse(rc.MessageID); perr == nil {
			m, err = s.st.message(ctx, tx, id, true)
		} else if rc.ProviderRef != "" {
			m, err = s.st.messageByRef(ctx, tx, provider, rc.ProviderRef)
		} else {
			return nil
		}
		if apperr.IsNotFound(err) {
			return nil // not ours, or purged
		}
		if err != nil {
			return err
		}
		if m.Channel != ChannelSMS || m.Provider != provider {
			return nil
		}
		switch rc.Status {
		case messaging.SMSDelivered:
			if m.Status == StatusDelivered {
				return nil
			}
			m.Status, m.DeliveredAt, m.StatusReason = StatusDelivered, &now, ""
		case messaging.SMSFailed:
			if m.Status == StatusDelivered || m.Status == StatusFailed {
				return nil
			}
			m.Status, m.StatusReason = StatusFailed, clip("receipt: "+rc.Error, 300)
		case messaging.SMSSent:
			if m.Status != StatusSending && m.Status != StatusQueued {
				return nil
			}
			m.Status = StatusSent
		default:
			return nil
		}
		if m.SentAt == nil {
			m.SentAt = &now
		}
		s.sent.WithLabelValues(ChannelSMS, m.Status).Inc()
		return s.st.updateMessage(ctx, tx, m, now)
	})
}

// runSMSPoll asks polling providers (Alpha SMS) for the status of messages sent in the last two days.
func (s *service) runSMSPoll(ctx context.Context, _ jobs.Job) error {
	if len(s.tr.pollers) == 0 {
		return nil
	}
	now := s.now()
	type pending struct {
		provider, ref string
	}
	var todo []pending
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		names := make([]string, 0, len(s.tr.pollers))
		for n := range s.tr.pollers {
			names = append(names, n)
		}
		rows, err := tx.Query(ctx, `SELECT provider, provider_ref FROM notify.messages WHERE status='sent' AND channel='sms'
			AND provider = ANY($1) AND provider_ref <> '' AND sent_at BETWEEN $2 AND $3 ORDER BY sent_at LIMIT 100`,
			names, now.Add(-48*time.Hour), now.Add(-time.Minute))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p pending
			if err := rows.Scan(&p.provider, &p.ref); err != nil {
				return err
			}
			todo = append(todo, p)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	for _, p := range todo {
		rc, err := s.tr.pollers[p.provider].Poll(ctx, p.ref)
		if err != nil {
			s.d.Log.Warn("notify: sms status poll failed", "provider", p.provider, "err", err)
			continue
		}
		if err := s.applyStatus(ctx, p.provider, rc); err != nil {
			return err
		}
	}
	return nil
}
