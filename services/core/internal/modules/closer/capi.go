package closer

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Conversions API server events (ADR-0025 §3-§4) for what came from Meta: Purchase for orders whose source is a Meta
// ad, post or conversation (setting capi_purchase_on: placed or confirmed), InitiateCheckout when the agent sends a
// checkout link in a Meta conversation, LeadSubmitted when a click-to-message ad starts a conversation.
//
//   - Consent per workspace: capi_mode off | meta_sources (default) | all_orders; flag closer.capi (ops). Orders
//     imported from another marketplace are never sent (that platform's buyers are not shared with Meta).
//   - Dedup: event_id owletly.<event>.<object> (Meta counts an event_name + event_id once; a resend never double
//     counts); closer.capi_events keeps one row per event, no customer data.
//   - Customer data is normalised and SHA-256 hashed at send time (ads.Hash*), never stored, never sent raw
//     (ads.ValidateEvent refuses unhashed values). Messaging events carry the documented ids (page_id + PSID,
//     instagram_business_account_id + IGSID, whatsapp_business_account_id + ctwa_clid) with action_source
//     business_messaging; orders without them use system_generated.
//   - Sent with the asset's own token to the page's / WABA's dataset (POST /{id}/dataset); test_event_code from the
//     setting (simulator mode: always a TEST code); retries with backoff (job closer.capi_send, 8 attempts).

// capiJob is the payload of closer.capi_send.
type capiJob struct {
	EventID string `json:"event_id"`
}

func (s *service) capiOn(ctx context.Context, tid uuid.UUID, cfg Settings) bool {
	return cfg.CAPIMode != CAPIModeOff && s.d.Flags.Enabled(ctx, tid, FlagCAPI)
}

// queueCAPI records an event (once per event id) and queues its send in the caller's transaction.
func (s *service) queueCAPI(ctx context.Context, tx pgx.Tx, tid uuid.UUID, cfg Settings, e capiEvent) error {
	if !s.capiOn(ctx, tid, cfg) {
		return nil
	}
	e.ID, e.CreatedAt = ids.New(), s.now()
	if e.EventTime.IsZero() {
		e.EventTime = e.CreatedAt
	}
	inserted, err := s.st.insertCAPIEvent(ctx, tx, tid, e)
	if err != nil || !inserted {
		return err
	}
	_, err = s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobCAPISend, TenantID: &tid, Payload: jobs.MustJSON(capiJob{EventID: e.EventID}),
		UniqueKey: "closer:capi:" + tid.String() + ":" + e.EventID})
	return err
}

// isMetaConversation reports whether a conversation is a real (non-sandbox) Meta chat.
func isMetaConversation(c Conversation) bool {
	return !c.Sandbox && (c.Channel == channel.Messenger || c.Channel == channel.Instagram || c.Channel == channel.WhatsApp)
}

// onOrderCAPI queues a Purchase for an order from Meta (sales.order.pending_verification / ready_for_dispatch).
func (s *service) onOrderCAPI(ctx context.Context, e events.Event) error {
	var d orderEvent
	if err := e.Decode(&d); err != nil {
		return events.Permanent(err)
	}
	tid := e.TenantID
	if tid == uuid.Nil || d.OrderID == uuid.Nil || d.Seeded || d.Snapshot.Source.Marketplace != nil {
		return nil
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	if !s.capiOn(ctx, tid, cfg) {
		return nil
	}
	status := orderStatusOf(e.Type)
	if (cfg.CAPIPurchaseOn == "placed") != (status == string(contracts.StatusPendingVerification)) {
		return nil
	}
	src := d.Snapshot.Source
	fromMeta := src.AdID != "" || src.PostID != ""
	var convID *uuid.UUID
	if id, err := uuid.Parse(src.ConversationID); err == nil {
		var conv Conversation
		var ok bool
		if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			c, err := s.st.getConversation(ctx, tx, id, false)
			if apperr.IsNotFound(err) {
				return nil
			}
			conv, ok = c, err == nil
			return err
		}); err != nil {
			return err
		}
		if ok && isMetaConversation(conv) {
			fromMeta, convID = true, &conv.ID
		}
	}
	if !fromMeta && cfg.CAPIMode != CAPIModeAll {
		return nil
	}
	total := d.TotalMinor
	ev := capiEvent{EventID: "owletly.purchase." + d.OrderID.String(), EventName: ads.EventPurchase, EventTime: e.OccurredAt,
		OrderID: &d.OrderID, ConversationID: convID, ValueMinor: &total, Currency: strings.ToUpper(d.Currency)}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return s.queueCAPI(ctx, tx, tid, cfg, ev) })
}

// leadCAPI queues LeadSubmitted for a conversation an ad started (called in ingest's transaction).
func (s *service) leadCAPI(ctx context.Context, tx pgx.Tx, tid uuid.UUID, cfg Settings, c Conversation, adID string) error {
	if !isMetaConversation(c) {
		return nil
	}
	key := adID
	if key == "" {
		key = "ad"
	}
	return s.queueCAPI(ctx, tx, tid, cfg, capiEvent{EventID: "owletly.lead." + c.ID.String() + "." + truncate(key, 60),
		EventName: ads.EventLeadSubmitted, EventTime: s.now(), ConversationID: &c.ID})
}

// checkoutCAPI queues InitiateCheckout when the agent sends a checkout link (called in the turn's transaction).
func (s *service) checkoutCAPI(ctx context.Context, tx pgx.Tx, tid uuid.UUID, cfg Settings, c Conversation, cart string, value *money.Amount) error {
	if !isMetaConversation(c) {
		return nil
	}
	ev := capiEvent{EventID: "owletly.checkout." + c.ID.String() + "." + truncate(metaDigest("cart:", cart), 16),
		EventName: ads.EventInitiateCheckout, EventTime: s.now(), ConversationID: &c.ID}
	if value != nil && value.Minor > 0 {
		v := value.Minor
		ev.ValueMinor, ev.Currency = &v, strings.ToUpper(value.Currency)
	}
	return s.queueCAPI(ctx, tx, tid, cfg, ev)
}

// capiTarget is where an event goes: dataset, token and the documented messaging ids.
type capiTarget struct {
	datasetID string
	token     string
	source    string
	channel   string
	user      ads.UserData
}

var errCAPISkip = errors.New("skip")

type capiSkip struct{ reason string }

func (e capiSkip) Error() string { return e.reason }
func (e capiSkip) Unwrap() error { return errCAPISkip }

// target resolves the dataset, token and messaging ids of an event: the conversation's asset when the event came
// from a Meta chat, else the configured dataset (or the first connected page's).
func (s *service) capiTarget(ctx context.Context, tid uuid.UUID, cfg Settings, g channel.MetaGraph, ev capiEvent) (capiTarget, error) {
	var conv *Conversation
	var asset *metaAsset
	var pages []metaAsset
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		if ev.ConversationID != nil {
			c, err := s.st.getConversation(ctx, tx, *ev.ConversationID, false)
			if err != nil && !apperr.IsNotFound(err) {
				return err
			}
			if err == nil {
				conv = &c
				if a, ok, err := s.st.metaAssetByRef(ctx, tx, c.Channel, c.AccountID); err != nil {
					return err
				} else if ok && a.Status == MetaActive && a.TokenValid {
					asset = &a
				}
			}
		}
		var err error
		pages, err = s.st.activeAssetsOfChannel(ctx, tx, channel.Messenger)
		return err
	})
	if err != nil {
		return capiTarget{}, err
	}
	t := capiTarget{source: ads.SourceSystemGenerated}
	if conv != nil && asset != nil {
		switch conv.Channel {
		case channel.Messenger:
			t.source, t.channel = ads.SourceBusinessMessaging, ads.ChannelMessenger
			t.user.PageID, t.user.PageScopedUserID = conv.AccountID, conv.ExternalThreadID
		case channel.Instagram:
			t.source, t.channel = ads.SourceBusinessMessaging, ads.ChannelInstagram
			t.user.InstagramBusinessAccountID, t.user.IGSID = conv.AccountID, conv.ExternalThreadID
		case channel.WhatsApp:
			if clid := refString(conv.AdReferral, "ctwa_clid"); clid != "" {
				t.source, t.channel = ads.SourceBusinessMessaging, ads.ChannelWhatsApp
				t.user.WhatsAppBusinessAccountID, t.user.CtwaClid = asset.ParentID, clid
			}
		}
	}
	// the dataset: a messaging event goes to its asset's dataset (page / WABA); other events to capi_dataset_id or the
	// first connected page's dataset
	owner := asset
	if owner == nil || t.source != ads.SourceBusinessMessaging {
		owner = nil
		if len(pages) > 0 {
			owner = &pages[0]
		}
		if asset != nil && t.source != ads.SourceBusinessMessaging {
			owner = asset
		}
	}
	if owner == nil {
		return t, capiSkip{"no Meta page or number is connected with one-click connect"}
	}
	if t.token, err = s.open(tid, assetPurpose(owner.ID), owner.SealedToken); err != nil {
		return t, err
	}
	if cfg.CAPIDatasetID != "" && t.source != ads.SourceBusinessMessaging {
		t.datasetID = cfg.CAPIDatasetID
		return t, nil
	}
	if ds := owner.Info["dataset_id"]; ds != "" {
		t.datasetID = ds
		return t, nil
	}
	dsOwner := owner.AccountID
	switch owner.Channel {
	case channel.Instagram, channel.WhatsApp:
		dsOwner = owner.ParentID // the linked page / the WABA
	}
	if t.datasetID, err = g.Dataset(ctx, dsOwner, t.token); err != nil {
		return t, err
	}
	o := *owner
	o.Info = nonNilMap(o.Info)
	o.Info["dataset_id"] = t.datasetID
	return t, s.saveAssetState(ctx, tid, o)
}

// capiUserData hashes the order's customer (and the contact) per Meta's customer-information rules.
func capiUserData(u *ads.UserData, o *contracts.OrderSnapshot, cc string) {
	if o == nil {
		return
	}
	u.Ph = ads.Hashed(ads.NormalizePhone(o.Customer.Phone, cc))
	u.Em = ads.Hashed(ads.NormalizeEmail(o.Customer.Email))
	fn, ln := ads.SplitName(o.Customer.Name)
	u.Fn, u.Ln = ads.Hashed(ads.NormalizeName(fn)), ads.Hashed(ads.NormalizeName(ln))
	u.Ct = ads.Hashed(ads.NormalizeCity(o.ShippingAddress.District))
	u.Zp = ads.Hashed(ads.NormalizeZip(o.ShippingAddress.PostCode))
	country := o.ShippingAddress.Country
	if country == "" {
		country = "BD"
	}
	u.Country = ads.Hashed(ads.NormalizeCountry(country))
	if o.ContactID != nil {
		u.ExternalID = ads.Hashed(o.ContactID.String())
	}
}

// capiSender resolves the Conversions API sender (ads kind: the simulator or the live Meta adapter with the token).
func (s *service) capiSender(cfg Settings, token string) (ads.EventSender, error) {
	if s.d.Integr == nil {
		return nil, apperr.Unavailable("integrations_unavailable", "integrations are not configured")
	}
	// the Conversions API is a Marketing API call: its own version setting (about 12-month lifetime, meta.md §2)
	creds := map[string]string{ads.CredAccessToken: token, ads.CredGraphVersion: cfg.MarketingAPIVersion, ads.CredGraphBase: cfg.GraphAPIBaseURL}
	if cfg.MetaAppSecret != "" {
		creds[ads.CredAppSecret] = cfg.MetaAppSecret
	}
	p, err := s.d.Integr.Ads(ads.MetaName, creds)
	if err != nil {
		return nil, err
	}
	es, ok := p.(ads.EventSender)
	if !ok {
		return nil, apperr.Unavailable("capi_unavailable", "the ads adapter cannot send Conversions API events")
	}
	return es, nil
}

// runCAPIJob sends one event (closer.capi_send).
func (s *service) runCAPIJob(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(apperr.BadRequest("tenant_required", "capi job without tenant"))
	}
	tid := *j.TenantID
	var p capiJob
	if err := j.Decode(&p); err != nil || p.EventID == "" {
		return jobs.Permanent(apperr.BadRequest("invalid_payload", "capi job without event id"))
	}
	if s.killed(ctx, tid) {
		return jobs.RetryAfter(errKilled, time.Hour)
	}
	var ev capiEvent
	var ok bool
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		ev, ok, err = s.st.capiEventByKey(ctx, tx, p.EventID, false)
		return err
	}); err != nil {
		return err
	}
	if !ok || ev.Status == CAPISent || ev.Status == CAPISkipped {
		return nil
	}
	err := s.sendCAPI(ctx, tid, &ev, j.IsLastAttempt())
	if uerr := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return s.st.updateCAPIEvent(ctx, tx, ev) }); uerr != nil {
		return uerr
	}
	switch {
	case err == nil, errors.Is(err, errCAPISkip):
		return nil
	case ev.Status == CAPIFailed:
		return jobs.Permanent(err)
	}
	return err
}

// sendCAPI builds and sends one event, updating ev (status, reason, attempts). A retryable error leaves it pending.
func (s *service) sendCAPI(ctx context.Context, tid uuid.UUID, ev *capiEvent, last bool) error {
	now := s.now()
	ev.Attempts++
	ev.LastAttemptAt = &now
	skip := func(reason string) error {
		ev.Status, ev.Reason = CAPISkipped, reason
		return capiSkip{reason}
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	if !s.capiOn(ctx, tid, cfg) {
		return skip("the Conversions API is off for this workspace")
	}
	if now.Sub(ev.EventTime) > ads.MaxEventAge-time.Hour {
		return skip("older than Meta's 7-day window")
	}
	g, err := s.metaGraph(cfg)
	if err != nil {
		return skip(apperr.From(err).Message)
	}
	t, err := s.capiTarget(ctx, tid, cfg, g, *ev)
	if errors.Is(err, errCAPISkip) {
		ev.Status, ev.Reason = CAPISkipped, err.Error()
		return err
	}
	if err != nil {
		return s.capiFail(ev, err, last)
	}
	var order *contracts.OrderSnapshot
	if ev.OrderID != nil {
		o, oerr := s.orders()
		if oerr != nil {
			return s.capiFail(ev, oerr, last)
		}
		snap, gerr := o.GetOrder(ctx, tid, *ev.OrderID)
		if gerr != nil {
			if errors.Is(gerr, contracts.ErrOrderNotFound) {
				return skip("the order no longer exists")
			}
			return s.capiFail(ev, gerr, last)
		}
		if snap.Source.Marketplace != nil {
			return skip("marketplace orders are never shared with Meta")
		}
		order = &snap
	}
	capiUserData(&t.user, order, cfg.CAPIDefaultCountryCode)
	se := ads.ServerEvent{EventName: ev.EventName, EventTime: ev.EventTime.Unix(), EventID: ev.EventID, ActionSource: t.source,
		MessagingChannel: t.channel, UserData: t.user}
	if ev.ValueMinor != nil && ev.Currency != "" {
		cd := &ads.CustomData{Currency: ev.Currency, Value: ads.Value(money.New(*ev.ValueMinor, ev.Currency))}
		if order != nil {
			cd.OrderID, cd.ContentType = order.Number, "product"
			for _, l := range order.Lines {
				if l.SKU != "" {
					cd.ContentIDs = append(cd.ContentIDs, l.SKU)
				}
				cd.NumItems += l.Qty.Whole()
			}
		}
		se.CustomData = cd
	}
	if err := ads.ValidateEvent(se, now); err != nil {
		return skip("not enough data for Meta: " + err.Error())
	}
	sender, err := s.capiSender(cfg, t.token)
	if err != nil {
		return s.capiFail(ev, err, last)
	}
	testCode := strings.TrimSpace(cfg.CAPITestEventCode)
	if testCode == "" && s.simulated() {
		testCode = "TEST_OWLETLY_SIM"
	}
	ev.ActionSource, ev.MessagingChannel, ev.DatasetID, ev.TestEventCode = t.source, t.channel, t.datasetID, testCode != ""
	res, err := sender.SendEvents(ctx, t.datasetID, []ads.ServerEvent{se}, testCode)
	if err != nil {
		return s.capiFail(ev, err, last)
	}
	if res.EventsReceived < 1 {
		return s.capiFail(ev, apperr.Unprocessable("capi_not_received", "Meta did not acknowledge the event"), last)
	}
	ev.Status, ev.Reason, ev.SentAt = CAPISent, "", &now
	return nil
}

// capiFail records a failure: retryable errors stay pending (the job retries with backoff) until the last attempt.
func (s *service) capiFail(ev *capiEvent, err error, last bool) error {
	ev.Reason = truncate(apperr.From(err).Message, 500)
	retryable := errors.Is(err, ikit.ErrUnavailable) || apperr.HasCode(err, "port_unavailable")
	if retryable && !last {
		ev.Status = CAPIPending
		return err
	}
	ev.Status = CAPIFailed
	return err
}

// CAPIResendResult reports a resend.
type CAPIResendResult struct {
	Queued int `json:"queued"`
}

// ResendCAPI queues events again (one order's, or the last since_hours'; at most 7 days).
func (s *service) ResendCAPI(ctx context.Context, tid uuid.UUID, orderID *uuid.UUID, sinceHours int, failedOnly bool) (CAPIResendResult, error) {
	if sinceHours <= 0 || sinceHours > 168 {
		sinceHours = 168
	}
	var out CAPIResendResult
	since := s.now().Add(-time.Duration(sinceHours) * time.Hour)
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		evs, err := s.st.capiEvents(ctx, tx, orderID, since, 1000)
		if err != nil {
			return err
		}
		for _, e := range evs {
			if failedOnly && e.Status != CAPIFailed {
				continue
			}
			e.Status, e.Reason = CAPIPending, "resend requested by "+actorName(ctx)
			if err := s.st.updateCAPIEvent(ctx, tx, e); err != nil {
				return err
			}
			if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobCAPISend, TenantID: &tid, Payload: jobs.MustJSON(capiJob{EventID: e.EventID}),
				UniqueKey: "closer:capi:" + tid.String() + ":" + e.EventID + ":resend:" + s.now().Format(time.RFC3339Nano)}); err != nil {
				return err
			}
			out.Queued++
		}
		return nil
	})
	return out, err
}

// checkoutValue is the cart total the link turn quoted (nil when no quote was available).
func (t *turn) checkoutValue() *money.Amount {
	o, _ := t.facts["order"].(map[string]any)
	total, ok := o["total_minor"].(int64)
	cur, _ := o["currency"].(string)
	if !ok || cur == "" {
		return nil
	}
	a := money.New(total, cur)
	return &a
}
