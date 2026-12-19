package payments

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// bKash IPN subscriptions (review of BUG-0501). bKash's support sets IPN up for the merchant's wallet with the listener
// URL the merchant gave (bkashIPNURL), and that sends AWS SNS's one-time subscription confirmation, often before the
// merchant has the topic ARN to enter (credentials.bkash.ipn_topic_arn). The listener used to refuse it (no topic: 404),
// so the subscription was never confirmed and no IPN ever came. Now a confirmation whose SNS signature checks out is
// kept (payments.ipn_subscriptions) when its topic is not the saved one, and confirmed once the merchant saves that
// topic (confirmHeldIPN, after every merchant settings write); one for the saved topic is confirmed at once, as before.
// The settings view reports the state (ipnState), so the merchant knows whether to save the topic, check it, or ask
// bKash to send the confirmation again (an SNS confirmation can be confirmed for two days only: payment.SNSConfirmTTL).

const (
	ipnPending   = "pending"
	ipnConfirmed = "confirmed"
	ipnFailed    = "failed"
	// maxHeldIPN bounds the confirmations kept per workspace: anyone can subscribe the public listener URL to a topic of
	// their own, and each such confirmation is signed by SNS
	maxHeldIPN = 5
)

// ipnSubscription is a row of payments.ipn_subscriptions.
type ipnSubscription struct {
	ID          uuid.UUID
	Provider    string
	Topic       string
	ConfirmURL  string
	MessageID   string
	SentAt      time.Time
	Status      string
	Error       string
	ConfirmedAt *time.Time
	UpdatedAt   time.Time
}

const ipnCols = `id, provider, topic_arn, confirm_url, message_id, sent_at, status, error, confirmed_at, updated_at`

func scanIPN(row pgx.Row) (ipnSubscription, error) {
	var r ipnSubscription
	var errText *string
	err := row.Scan(&r.ID, &r.Provider, &r.Topic, &r.ConfirmURL, &r.MessageID, &r.SentAt, &r.Status, &errText, &r.ConfirmedAt, &r.UpdatedAt)
	r.Error = deref(errText)
	return r, err
}

// putIPN records a subscription confirmation for (provider, topic): a newer confirmation replaces the row (its own URL
// and token), and the pending rows beyond the newest maxHeldIPN are dropped.
func putIPN(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r ipnSubscription, now time.Time) error {
	if _, err := tx.Exec(ctx, `INSERT INTO payments.ipn_subscriptions (id, tenant_id, provider, topic_arn, confirm_url, message_id, sent_at,
		status, error, confirmed_at, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11)
		ON CONFLICT (tenant_id, provider, topic_arn) DO UPDATE SET confirm_url = EXCLUDED.confirm_url, message_id = EXCLUDED.message_id,
		sent_at = EXCLUDED.sent_at, status = EXCLUDED.status, error = EXCLUDED.error, confirmed_at = EXCLUDED.confirmed_at,
		updated_at = EXCLUDED.updated_at`,
		newID(), tenantID, r.Provider, truncate(r.Topic, 400), truncate(r.ConfirmURL, 2000), truncate(r.MessageID, 255), r.SentAt,
		r.Status, nullStr(truncate(r.Error, 500)), r.ConfirmedAt, now); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM payments.ipn_subscriptions WHERE tenant_id = $1 AND provider = $2 AND status <> 'confirmed' AND id NOT IN (
		SELECT id FROM payments.ipn_subscriptions WHERE tenant_id = $1 AND provider = $2 AND status <> 'confirmed'
		ORDER BY updated_at DESC, id DESC LIMIT $3)`, tenantID, r.Provider, maxHeldIPN)
	return err
}

// ipnRows lists the workspace's subscription confirmations of provider, newest first.
func ipnRows(ctx context.Context, tx pgx.Tx, provider string) ([]ipnSubscription, error) {
	rows, err := tx.Query(ctx, `SELECT `+ipnCols+` FROM payments.ipn_subscriptions WHERE provider = $1
		ORDER BY updated_at DESC, id DESC LIMIT 20`, provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ipnSubscription
	for rows.Next() {
		r, err := scanIPN(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// isSNSSubscription reports whether a webhook body is an SNS subscription confirmation and for which topic (routing only:
// nothing in it is trusted before the adapter verified it).
func isSNSSubscription(h interface{ Get(string) string }, body []byte) (topic string, ok bool) {
	var m struct{ Type, TopicArn string }
	_ = json.Unmarshal(body, &m)
	if h.Get("x-amz-sns-message-type") != "SubscriptionConfirmation" && m.Type != "SubscriptionConfirmation" {
		return "", false
	}
	return strings.TrimSpace(m.TopicArn), true
}

// holdIPN keeps a signed IPN subscription confirmation for a topic the workspace has not saved (none yet, or another
// one) until the merchant saves it (confirmHeldIPN). The adapter verifies the SNS signature, age and confirmation URL
// before anything is stored; nothing is confirmed or trusted here. "held" (200) tells SNS it was delivered.
func (s *service) holdIPN(ctx context.Context, tenantID uuid.UUID, client payment.Provider, in payment.WebhookInput) (string, error) {
	h, ok := client.(payment.SubscriptionHolder)
	if !ok {
		return "", apperr.NotFound("webhook endpoint", nil)
	}
	sub, err := h.HoldSubscription(ctx, in)
	if err != nil {
		inc(s.met.webhooks, countrypack.ProviderBkash, "rejected")
		return "", err
	}
	now := s.now()
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return putIPN(ctx, tx, tenantID, ipnSubscription{Provider: countrypack.ProviderBkash, Topic: sub.Topic, ConfirmURL: sub.ConfirmURL,
			MessageID: sub.MessageID, SentAt: sub.SentAt, Status: ipnPending}, now)
	}); err != nil {
		return "", err
	}
	inc(s.met.webhooks, countrypack.ProviderBkash, "held")
	s.d.Log.Info("payments: bKash IPN subscription confirmation held until the workspace saves its topic", "tenant_id", tenantID,
		"topic", sub.Topic)
	return "held", nil
}

// recordIPNConfirmed records a subscription the listener confirmed for the saved topic.
func (s *service) recordIPNConfirmed(ctx context.Context, tenantID uuid.UUID, topic string, ev payment.Event) {
	now := s.now()
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return putIPN(ctx, tx, tenantID, ipnSubscription{Provider: countrypack.ProviderBkash, Topic: topic, ConfirmURL: ev.HostedURL,
			MessageID: orDefault(strings.TrimPrefix(ev.ID, "sns:"), "-"), SentAt: now, Status: ipnConfirmed, ConfirmedAt: &now}, now)
	}); err != nil {
		s.d.Log.Warn("payments: recording a confirmed bKash IPN subscription", "tenant_id", tenantID, "err", err)
	}
}

// confirmHeldIPN confirms the held subscription confirmation for the workspace's saved IPN topic, if there is one that
// has not been confirmed (after a merchant settings write; saving again retries one that failed). A confirmation older
// than payment.SNSConfirmTTL is left for the view to call expired: SNS would refuse its token, and bKash has to send a
// new one. Errors are logged and recorded on the row, never returned: the settings were saved.
func (s *service) confirmHeldIPN(ctx context.Context, tenantID uuid.UUID) {
	if s.d.Integr.Simulated() {
		return
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return
	}
	topic := strings.TrimSpace(cfg.Credentials.Bkash.IPNTopicARN)
	if topic == "" {
		return
	}
	var held *ipnSubscription
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := ipnRows(ctx, tx, countrypack.ProviderBkash)
		for i := range rows {
			if rows[i].Topic == topic && rows[i].Status != ipnConfirmed {
				held = &rows[i]
				break
			}
		}
		return err
	}); err != nil || held == nil {
		return
	}
	now := s.now()
	if now.Sub(held.SentAt) > payment.SNSConfirmTTL {
		return
	}
	client, err := s.clientFor(ctx, tenantID, countrypack.ProviderBkash)
	if err == nil {
		sub, ok := client.(payment.WebhookSubscriber)
		if !ok {
			return
		}
		// Verified: the row holds only a confirmation the adapter verified (holdIPN); the adapter checks its URL again
		// (an SNS host, the saved topic) before it GETs it
		err = sub.ConfirmWebhookSubscription(ctx, payment.Event{Type: payment.EventWebhookSubscription, Verified: true,
			Provider: payment.NameBkash, HostedURL: held.ConfirmURL})
	}
	held.Status, held.Error, held.ConfirmedAt = ipnConfirmed, "", &now
	if err != nil {
		e := apperr.From(err)
		held.Status, held.Error, held.ConfirmedAt = ipnFailed, orDefault(e.Message, e.Code), nil
		s.d.Log.Warn("payments: a held bKash IPN subscription could not be confirmed", "tenant_id", tenantID, "code", e.Code)
	} else {
		s.d.Log.Info("payments: held bKash IPN subscription confirmed", "tenant_id", tenantID)
	}
	if err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return putIPN(ctx, tx, tenantID, *held, now)
	}); err != nil {
		s.d.Log.Warn("payments: recording a held bKash IPN subscription", "tenant_id", tenantID, "err", err)
	}
}

// IPN subscription states (the settings view's credentials.bkash.ipn_subscription.status).
const (
	ipnStateOff        = "off"                   // no topic saved, no confirmation received
	ipnStateHeld       = "held"                  // a confirmation is waiting for its topic to be saved
	ipnStateOtherTopic = "other_topic"           // the confirmation received names another topic than the saved one
	ipnStateAwaiting   = "awaiting_confirmation" // topic saved, no confirmation received for it
	ipnStateConfirmed  = "confirmed"
	ipnStateFailed     = "failed"    // confirming it failed (saving again retries)
	ipnStateExpired    = "expired"   // its confirmation is too old to confirm: bKash has to send a new one
	ipnStateSimulator  = "simulator" // simulator mode: no IPN listener
)

// ipnState is the workspace's bKash IPN subscription as the settings view shows it.
func (s *service) ipnState(ctx context.Context, tenantID uuid.UUID, topic string) map[string]any {
	if s.d.Integr.Simulated() {
		return map[string]any{"status": ipnStateSimulator}
	}
	topic = strings.TrimSpace(topic)
	var rows []ipnSubscription
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		rows, err = ipnRows(ctx, tx, countrypack.ProviderBkash)
		return err
	}); err != nil && !errors.Is(err, context.Canceled) {
		s.d.Log.Warn("payments: reading bKash IPN subscriptions", "tenant_id", tenantID, "err", err)
	}
	now := s.now()
	view := func(status string, r *ipnSubscription) map[string]any {
		out := map[string]any{"status": status}
		if r != nil {
			out["topic_arn"], out["received_at"] = r.Topic, r.UpdatedAt
			if r.ConfirmedAt != nil {
				out["confirmed_at"] = *r.ConfirmedAt
			}
			if r.Status != ipnConfirmed {
				out["expires_at"] = r.SentAt.Add(payment.SNSConfirmTTL)
			}
			if r.Error != "" {
				out["error"] = r.Error
			}
		}
		return out
	}
	unconfirmed := func(r *ipnSubscription, otherwise string) map[string]any {
		switch {
		case now.Sub(r.SentAt) > payment.SNSConfirmTTL:
			return view(ipnStateExpired, r)
		case r.Status == ipnFailed:
			return view(ipnStateFailed, r)
		}
		return view(otherwise, r)
	}
	var newestOther *ipnSubscription
	for i := range rows {
		r := &rows[i]
		if topic != "" && r.Topic == topic {
			if r.Status == ipnConfirmed {
				return view(ipnStateConfirmed, r)
			}
			return unconfirmed(r, ipnStateHeld) // saved by an operator, say: the merchant's next save confirms it
		}
		if newestOther == nil && r.Status != ipnConfirmed {
			newestOther = r
		}
	}
	switch {
	case newestOther != nil && topic == "":
		return unconfirmed(newestOther, ipnStateHeld)
	case newestOther != nil && now.Sub(newestOther.SentAt) <= payment.SNSConfirmTTL:
		return view(ipnStateOtherTopic, newestOther)
	case topic != "":
		return view(ipnStateAwaiting, nil)
	}
	return view(ipnStateOff, nil)
}
