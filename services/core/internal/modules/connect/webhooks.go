package connect

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// Webhook ingress /hooks/connect/{platform} (and /hooks/connect/simulator for the commerce simulator):
//
//  1. the signature is verified on the RAW body (constant time) with the platform verifier and owletly's app webhook
//     secret(s), inside the replay window (webhook_replay_window_seconds), BEFORE anything is parsed or stored;
//  2. the account routes the event to its connection (SECURITY DEFINER connect.route_account; the compliance topics
//     to every connection of the account, disconnected ones included: route_account_all; app/uninstalled to the most
//     recent one: route_account_any); the module guard is checked for that tenant (killed / disabled → 503 / 403 so
//     the platform retries later);
//  3. the event is stored in the inbox under its platform event id (a duplicate is acknowledged and dropped) with
//     its raw body, and a job processes it: a webhook is a HINT — the order is pulled again (GetOrder) before
//     anything changes. The body is deleted once processed (and pruned after webhook_body_retention_hours anyway).
//  4. Unknown accounts are acknowledged (200 ignored): telling a sender which accounts exist would leak. A compliance
//     topic for an unknown account is logged.

const maxHookBody = 256 << 10

func readBody(r *http.Request) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, maxHookBody+1))
	if err != nil {
		return nil, apperr.BadRequest("invalid_body", "cannot read body")
	}
	if len(b) > maxHookBody {
		return nil, apperr.BadRequest("body_too_large", "webhook body too large")
	}
	return b, nil
}

// Ingest verifies, routes and stores a webhook; it returns the answer status (queued | duplicate | ignored).
func (s *service) Ingest(ctx context.Context, route string, r *http.Request) (string, error) {
	body, err := readBody(r)
	if err != nil {
		return "", err
	}
	sim := route == "simulator"
	if sim != s.d.Integr.Simulated() {
		return "", apperr.NotFound("webhook endpoint", nil) // simulator hooks only in simulator mode, live hooks only in live mode
	}
	platform := route
	if sim {
		platform = strings.TrimSpace(r.Header.Get(commerce.SimHeaderPlatform))
	}
	if _, ok := commerce.ProfileOf(platform); !ok {
		return "", apperr.NotFound("webhook endpoint", nil)
	}
	verifier, ok := s.d.Integr.CommerceVerifier(platform)
	if !ok {
		return "", apperr.NotFound("webhook endpoint", nil)
	}
	gcfg, err := s.settings(ctx, uuid.Nil)
	if err != nil {
		return "", err
	}
	var secrets []string
	clientID := ""
	if !sim {
		app, _, err := s.appCreds(ctx, platform)
		if err != nil {
			return "", err
		}
		secrets, clientID = []string{app.WebhookSecret, app.ClientSecret}, app.ClientID
	}
	ev, err := verifier.VerifyWebhook(commerce.WebhookRequest{Body: body, Header: r.Header, Query: r.URL.Query(), Secrets: secrets,
		Now: s.now(), Tolerance: gcfg.replayWindow(), ClientID: clientID})
	if err != nil {
		s.d.Log.Warn("connect: webhook refused", "platform", platform, "code", apperr.From(err).Code)
		return "", apperr.Unauthorized("invalid webhook signature")
	}
	if ev.Platform == "" {
		ev.Platform = platform
	}
	if ev.Platform != platform {
		return "", apperr.Unauthorized("invalid webhook signature")
	}
	targets, err := s.routeHook(ctx, ev)
	if err != nil {
		return "", err
	}
	if len(targets) == 0 {
		if complianceTopic(ev.Topic) || ev.Topic == commerce.TopicAppUninstalled {
			// never silently: an operator can see a compliance request for an account owletly never connected
			s.d.Log.Warn("connect: compliance webhook for an unknown account", "platform", ev.Platform, "topic", ev.Topic)
		}
		return "ignored", nil
	}
	status := "duplicate"
	var firstErr error
	for _, t := range targets {
		inserted, err := s.storeHook(ctx, t.TenantID, t.ConnectionID, ev, body)
		switch {
		case err != nil: // e.g. the module is killed in that workspace: the others still get their copy
			if len(targets) > 1 {
				s.d.Log.Warn("connect: compliance webhook not stored for one connection", "connection", t.ConnectionID, "code", apperr.From(err).Code)
			}
			if firstErr == nil {
				firstErr = err
			}
		case inserted:
			status = "queued"
		}
	}
	if firstErr != nil {
		// not answered 2xx: the platform delivers it again, the copies already stored are duplicates by event id
		return "", firstErr
	}
	return status, nil
}

// complianceTopic: the privacy topics a platform requires every app to act on (Shopify's mandatory compliance
// webhooks). They reach every connection of the account, disconnected ones included (2026-12-05 review: shop/redact
// arrives 48 hours after owletly's own disconnect uninstalled the app, and was answered 200 "ignored").
func complianceTopic(topic string) bool {
	switch topic {
	case commerce.TopicCustomerRedact, commerce.TopicShopRedact, commerce.TopicCustomerDataRequest:
		return true
	}
	return false
}

// routeHook is where a verified webhook goes: compliance topics to every connection of the account (any workspace,
// disconnected included), app/uninstalled to the account's most recent connection (disconnected included, so it is
// recorded), everything else to the live connection.
func (s *service) routeHook(ctx context.Context, ev commerce.WebhookEvent) ([]dueRow, error) {
	var out []dueRow
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		if complianceTopic(ev.Topic) {
			var err error
			out, err = routeAccountAll(ctx, tx, ev.Platform, ev.AccountID)
			return err
		}
		route := routeAccount
		if ev.Topic == commerce.TopicAppUninstalled {
			route = routeAccountAny
		}
		tid, cid, err := route(ctx, tx, ev.Platform, ev.AccountID)
		if err != nil {
			return err
		}
		out = []dueRow{{TenantID: tid, ConnectionID: cid}}
		return nil
	})
	if apperr.IsNotFound(err) {
		return nil, nil
	}
	return out, err
}

// storeHook keeps the webhook in one connection's inbox (a duplicate event id is dropped) and queues its job.
func (s *service) storeHook(ctx context.Context, tid, cid uuid.UUID, ev commerce.WebhookEvent, body []byte) (bool, error) {
	if err := httpx.CheckModuleFor(ctx, tid); err != nil {
		return false, err
	}
	row := inboxRow{WebhookRow: WebhookRow{ID: ids.New(), ConnectionID: cid, Platform: ev.Platform, EventID: cleanText(ev.ID, 255),
		Topic: cleanText(ev.Topic, 80), ObjectID: cleanText(ev.ObjectID, 200), ReceivedAt: s.now()}, Body: body}
	if row.EventID == "" {
		row.EventID = "hint_" + row.ID.String()
	}
	var inserted bool
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if _, inserted, err = insertInbox(ctx, tx, tid, row); err != nil || !inserted {
			return err
		}
		return s.enqueue(ctx, tx, tid, JobProcessWebhook, map[string]any{"inbox_id": row.ID}, "connect:webhook:"+row.ID.String(), time.Time{})
	})
	return inserted, err
}

// ProcessWebhook acts on one inbox row (job; replay action).
func (s *service) ProcessWebhook(ctx context.Context, tid, inboxID uuid.UUID, lastAttempt bool) error {
	w, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (WebhookRow, error) {
		return getInbox(ctx, tx, inboxID)
	})
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if w.Status == "processed" || w.Status == "ignored" {
		return nil
	}
	c, err := s.connFor(ctx, tid, w.ConnectionID)
	if err != nil {
		return s.finishWebhook(ctx, tid, w, "ignored", "connection gone", nil)
	}
	perr := s.processTopic(ctx, tid, c, w)
	var out webhookOutcome
	switch {
	case perr == nil:
		return s.finishWebhook(ctx, tid, w, "processed", "", nil)
	case errors.As(perr, &out):
		// handled, with something to say (an object the channel no longer has, an order whose import failed)
		return s.finishWebhook(ctx, tid, w, out.status, out.msg, nil)
	case errors.Is(perr, errSkip):
		// paused / killed / toggled off: keep it for a replay once the connection runs again
		why := "connection not syncing"
		if c.Status == StatusDisconnected {
			why = "connection disconnected"
		}
		return s.finishWebhook(ctx, tid, w, "ignored", why, nil)
	default:
		status := "failed"
		if lastAttempt {
			status = "dead"
		}
		_ = s.finishWebhook(ctx, tid, w, status, apperr.From(perr).Code+": "+apperr.From(perr).Message, perr)
		if d, ok := commerce.RetryAfterOf(perr); ok {
			return jobs.RetryAfter(perr, d)
		}
		return perr
	}
}

// webhookOutcome ends a webhook with a status and a note that is not a failure of the webhook (2026-12-05: a replay
// said "processed" when the channel no longer had the order, or when the order it pulled failed to import).
type webhookOutcome struct{ status, msg string }

func (o webhookOutcome) Error() string { return o.status + ": " + o.msg }

func (s *service) finishWebhook(ctx context.Context, tid uuid.UUID, w WebhookRow, status, msg string, _ error) error {
	drop := status == "processed" || status == "ignored" || status == "dead"
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second) // recorded even after a timeout
	defer cancel()
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return finishInbox(ctx, tx, w.ID, status, msg, drop, s.now()) })
}

func (s *service) processTopic(ctx context.Context, tid uuid.UUID, c Connection, w WebhookRow) error {
	switch w.Topic {
	case commerce.TopicOrderCreated, commerce.TopicOrderUpdated, commerce.TopicOrderCancelled:
		if err := s.gate(ctx, tid, c, commerce.CapOrdersRead, c.Settings.Sync.Orders); err != nil {
			return err
		}
		p, err := s.provider(ctx, tid, c)
		if err != nil {
			return err
		}
		o, err := p.GetOrder(ctx, w.ObjectID) // pull to verify: the webhook only says which order to look at
		if err != nil {
			if apperr.IsNotFound(err) {
				return webhookOutcome{"ignored", "the channel no longer has this order"}
			}
			return err
		}
		r := s.startRun(tid, c, RunWebhook, TriggerWebhook)
		_, err = s.applyExternalOrder(ctx, tid, c, o)
		var itemErr error
		if err == nil {
			r.ItemsOK = 1
		} else if apperr.From(err).Kind != apperr.KindInternal && !commerce.IsRetryable(err) {
			s.orderFailed(ctx, r, o, err) // recorded on the order link (e.g. unlinked listing): the owner fixes it, a retry follows
			itemErr, err = err, nil
		}
		if ferr := s.finish(ctx, r, err, map[string]any{"topic": w.Topic, "external_order_id": w.ObjectID}); ferr != nil {
			return ferr
		}
		if itemErr != nil {
			e := apperr.From(itemErr)
			return webhookOutcome{"processed", cleanText("order not imported: "+e.Code+": "+e.Message, 480)}
		}
		return nil
	case commerce.TopicPayoutCreated:
		return s.PullPayouts(ctx, tid, c.ID, TriggerWebhook)
	case commerce.TopicListingUpdated, commerce.TopicListingDeleted, commerce.TopicInventoryUpdated:
		return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			return s.enqueue(ctx, tx, tid, JobPullCatalog, connJob{ConnectionID: c.ID, Trigger: TriggerWebhook}, "connect:catalog:"+c.ID.String(), time.Time{})
		})
	case commerce.TopicAppUninstalled:
		// the owner removed owletly on the platform: the token is dead; keep history, drop credentials
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			if err := deleteCred(ctx, tx, c.ID); err != nil {
				return err
			}
			return s.markError(ctx, tx, tid, c, "app_uninstalled", "Owletly was removed on "+c.Platform+"; reconnect to sync again")
		}); err != nil {
			return err
		}
		return nil
	case commerce.TopicCustomerRedact, commerce.TopicShopRedact, commerce.TopicCustomerDataRequest:
		// a privacy request (ids only) is recorded and acted on by connect.privacy_request (privacy.go); the body
		// (which may carry the customer's contact details) is deleted once this webhook is processed
		return s.privacyFromWebhook(ctx, tid, c, w)
	}
	return nil
}

// ReplayWebhook re-processes a stored webhook (ops action): its object is pulled again, so a deleted body is fine.
func (s *service) ReplayWebhook(ctx context.Context, tid uuid.UUID, inboxID uuid.UUID, eventID string) (WebhookRow, error) {
	var w WebhookRow
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if inboxID != uuid.Nil {
			w, err = getInbox(ctx, tx, inboxID)
		} else {
			w, err = inboxByEvent(ctx, tx, eventID)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE connect.webhook_inbox SET status='received', error='' WHERE id=$1`, w.ID)
		return err
	}); err != nil {
		return w, err
	}
	err := s.ProcessWebhook(ctx, tid, w.ID, false)
	_ = s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		nw, gerr := getInbox(ctx, tx, w.ID)
		if gerr == nil {
			w = nw
		}
		return gerr
	})
	return w, err
}
