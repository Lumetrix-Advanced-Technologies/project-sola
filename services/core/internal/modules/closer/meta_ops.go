package closer

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/metaapi"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Maintenance of one-click Meta connect: webhook re-subscription, token health (debug_token, expiry, page tokens
// re-derived and re-sealed), WhatsApp registration retries inside the 14-day window, disconnect, the simulated
// inbound webhook, the hourly sweep and the ops health view.

func (s *service) loadAssets(ctx context.Context, tid uuid.UUID, assetID *uuid.UUID) ([]metaAsset, error) {
	var out []metaAsset
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		if assetID != nil {
			a, err := s.st.metaAsset(ctx, tx, *assetID, false)
			if err != nil {
				return err
			}
			if a.Status != MetaDisconnected {
				out = append(out, a)
			}
			return nil
		}
		var err error
		out, err = s.st.metaAssets(ctx, tx, false)
		return err
	})
	return out, err
}

func (s *service) saveAssetState(ctx context.Context, tid uuid.UUID, a metaAsset) error {
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return s.st.updateMetaAsset(ctx, tx, a) })
}

// subscribeAsset subscribes owletly's app for one asset (a page for Messenger and its Instagram account; the WABA
// for a WhatsApp number) and records the state. done caches per page / WABA within one call.
func (s *service) subscribeAsset(ctx context.Context, tid uuid.UUID, g channel.MetaGraph, a *metaAsset, token string, done map[string]error) {
	now := s.now()
	key, err := "", error(nil)
	switch a.Channel {
	case channel.WhatsApp:
		key = "waba:" + a.ParentID
		if prev, ok := done[key]; ok {
			err = prev
		} else {
			err = g.SubscribeWABA(ctx, a.ParentID, token)
			done[key] = err
		}
		if err == nil {
			a.SubscribedFields = []string{"messages"}
		}
	default:
		page := a.AccountID
		if a.Channel == channel.Instagram {
			page = a.ParentID
		}
		key = "page:" + page
		if prev, ok := done[key]; ok {
			err = prev
		} else {
			err = g.SubscribePage(ctx, page, token, channel.PageWebhookFields)
			done[key] = err
		}
		if err == nil {
			a.SubscribedFields = append([]string(nil), channel.PageWebhookFields...)
		}
	}
	a.SubscriptionCheckedAt = &now
	if err != nil {
		a.SubscriptionState, a.LastError = SubFailed, "webhook subscription failed: "+apperr.From(err).Message
		if apperr.HasCode(err, channel.CodeAuthFailed) {
			a.TokenValid, a.Status = false, MetaReauthRequired
		}
		return
	}
	a.SubscriptionState = SubSubscribed
	if strings.HasPrefix(a.LastError, "webhook subscription failed") {
		a.LastError = ""
	}
}

// ResubscribeMeta implements contracts.MetaChannels.
func (s *service) ResubscribeMeta(ctx context.Context, tid uuid.UUID, assetID *uuid.UUID) (contracts.MetaConnectStatus, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	g, err := s.metaGraph(cfg)
	if err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	assets, err := s.loadAssets(ctx, tid, assetID)
	if err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	done := map[string]error{}
	var warnings []string
	for i := range assets {
		a := &assets[i]
		tok, err := s.open(tid, assetPurpose(a.ID), a.SealedToken)
		if err != nil {
			warnings = append(warnings, a.Name+": "+apperr.From(err).Message)
			continue
		}
		s.subscribeAsset(ctx, tid, g, a, tok, done)
		if a.SubscriptionState != SubSubscribed {
			warnings = append(warnings, a.Name+": "+a.LastError)
		}
		if err := s.saveAssetState(ctx, tid, *a); err != nil {
			return contracts.MetaConnectStatus{}, err
		}
	}
	st, err := s.MetaStatus(ctx, tid)
	st.Warnings = warnings
	return st, err
}

// CheckMetaTokens implements contracts.MetaChannels.
func (s *service) CheckMetaTokens(ctx context.Context, tid uuid.UUID, loginID *uuid.UUID) (contracts.MetaConnectStatus, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	warnings, err := s.checkMeta(ctx, tid, loginID)
	if err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	st, err := s.MetaStatus(ctx, tid)
	st.Warnings = warnings
	return st, err
}

// checkMeta checks every login (or one) and its assets; see CheckMetaTokens.
func (s *service) checkMeta(ctx context.Context, tid uuid.UUID, loginID *uuid.UUID) ([]string, error) {
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return nil, err
	}
	g, err := s.metaGraph(cfg)
	if err != nil {
		return nil, err
	}
	var logins []metaLogin
	var assets []metaAsset
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		if logins, err = s.st.metaLogins(ctx, tx, false); err != nil {
			return err
		}
		assets, err = s.st.metaAssets(ctx, tx, false)
		return err
	}); err != nil {
		return nil, err
	}
	now := s.now()
	next := now.Add(time.Duration(cfg.MetaCheckIntervalHours) * time.Hour)
	var warnings []string
	for _, l := range logins {
		if loginID != nil && l.ID != *loginID {
			continue
		}
		var mine []*metaAsset
		for i := range assets {
			if assets[i].LoginID == l.ID {
				mine = append(mine, &assets[i])
			}
		}
		w, err := s.checkLogin(ctx, tid, cfg, g, l, mine, now)
		if err != nil {
			return warnings, err
		}
		warnings = append(warnings, w...)
	}
	// every asset (also of logins not checked above) gets its next check time
	for i := range assets {
		if loginID != nil && assets[i].LoginID != *loginID {
			continue
		}
		assets[i].NextCheckAt = &next
		if err := s.saveAssetState(ctx, tid, assets[i]); err != nil {
			return warnings, err
		}
	}
	return warnings, nil
}

func (s *service) checkLogin(ctx context.Context, tid uuid.UUID, cfg Settings, g channel.MetaGraph, l metaLogin, assets []*metaAsset, now time.Time) ([]string, error) {
	var warnings []string
	l.LastCheckedAt = &now
	tok, err := s.open(tid, loginPurpose(l.ID), l.SealedToken)
	if err != nil {
		return nil, err
	}
	info, err := g.DebugToken(ctx, tok)
	if err != nil {
		l.LastError = "token check failed: " + apperr.From(err).Message
		return []string{l.Name + ": " + l.LastError}, s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return s.st.updateMetaLogin(ctx, tx, l) })
	}
	if !info.Valid || (l.ExpiresAt != nil && !now.Before(*l.ExpiresAt)) {
		reason := "Meta no longer accepts this login" + suffix(info.Error) + "; connect again"
		l.Status, l.LastError = MetaReauthRequired, reason
		for _, a := range assets {
			a.TokenValid, a.Status, a.LastError, a.TokenCheckedAt = false, MetaReauthRequired, reason, &now
			s.flagAccountAttention(ctx, tid, a.Channel, a.AccountID, reason)
		}
		warnings = append(warnings, l.Name+": "+reason)
		return warnings, s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return s.st.updateMetaLogin(ctx, tx, l) })
	}
	// still valid: re-seal with the current vault key (rotation) and keep the expiry Meta reports
	if l.SealedToken, l.TokenHint, l.KeyID, err = s.seal(tid, loginPurpose(l.ID), tok); err != nil {
		return nil, err
	}
	if info.ExpiresAt != nil {
		l.ExpiresAt = info.ExpiresAt
	}
	if info.DataAccessExpiresAt != nil {
		l.DataAccessExpiresAt = info.DataAccessExpiresAt
	}
	if len(info.Scopes) > 0 {
		l.Scopes = info.Scopes
	}
	l.Status, l.LastError = MetaActive, ""
	done := map[string]error{}
	switch l.Kind {
	case contracts.MetaKindFacebook:
		pages, err := g.Pages(ctx, tok)
		if err != nil {
			l.LastError = "listing pages failed: " + apperr.From(err).Message
			warnings = append(warnings, l.Name+": "+l.LastError)
			break
		}
		byID := map[string]channel.MetaPage{}
		for _, p := range pages {
			byID[p.ID] = p
		}
		for _, a := range assets {
			page := a.AccountID
			if a.Channel == channel.Instagram {
				page = a.ParentID
			}
			p, ok := byID[page]
			if !ok {
				a.TokenValid, a.Status, a.LastError = false, MetaReauthRequired, "the page is no longer granted to Owletly; connect again"
				a.TokenCheckedAt = &now
				s.flagAccountAttention(ctx, tid, a.Channel, a.AccountID, a.LastError)
				warnings = append(warnings, a.Name+": "+a.LastError)
				continue
			}
			if err := s.refreshAssetToken(ctx, tid, a, p.AccessToken, l.ExpiresAt, now); err != nil {
				return warnings, err
			}
			s.ensureSubscribed(ctx, tid, g, a, p.AccessToken, done)
			if a.SubscriptionState != SubSubscribed {
				warnings = append(warnings, a.Name+": "+a.LastError)
			}
		}
	case contracts.MetaKindWhatsApp:
		for _, a := range assets {
			if err := s.refreshAssetToken(ctx, tid, a, tok, l.ExpiresAt, now); err != nil {
				return warnings, err
			}
			if p, err := g.PhoneNumber(ctx, a.AccountID, tok); err == nil {
				a.Info["quality_rating"], a.Info["display_phone_number"], a.Info["name_status"] = p.QualityRating, p.DisplayPhoneNumber, p.NameStatus
			}
			s.ensureSubscribed(ctx, tid, g, a, tok, done)
			s.retryRegistration(ctx, tid, g, a, tok, now)
			if a.LastError != "" {
				warnings = append(warnings, a.Name+": "+a.LastError)
			}
		}
	}
	return warnings, s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return s.st.updateMetaLogin(ctx, tx, l) })
}

// refreshAssetToken re-seals an asset's (possibly re-derived) token and brings a recovered asset back.
func (s *service) refreshAssetToken(ctx context.Context, tid uuid.UUID, a *metaAsset, token string, exp *time.Time, now time.Time) error {
	var err error
	if a.SealedToken, a.TokenHint, a.KeyID, err = s.seal(tid, assetPurpose(a.ID), token); err != nil {
		return err
	}
	recovered := !a.TokenValid || a.Status == MetaReauthRequired
	a.TokenValid, a.Status, a.TokenCheckedAt = true, MetaActive, &now
	if a.Channel != channel.WhatsApp {
		a.TokenExpiresAt = nil // page tokens derived from a long-lived user token do not expire
	} else {
		a.TokenExpiresAt = exp
	}
	if recovered {
		a.LastError = ""
		return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			acct, ok, err := s.st.accountByRef(ctx, tx, a.Channel, a.AccountID)
			if err != nil || !ok || acct.Status != AccountNeedsAttention {
				return err
			}
			if acct, err = s.st.setAccountStatus(ctx, tx, tid, acct.ID, AccountConnected, ""); err != nil {
				return err
			}
			// announced like the needs_attention it ends, so whoever acts on that learns it is over (BUG-0424)
			return s.publish(ctx, tx, tid, EvAccountConnected, acct.ID.String(), map[string]any{"channel_account_id": acct.ID,
				"channel": acct.Channel, "status": acct.Status, "detail": "recovered"})
		})
	}
	return nil
}

// ensureSubscribed reads the subscription and repairs it when owletly's fields are missing.
func (s *service) ensureSubscribed(ctx context.Context, tid uuid.UUID, g channel.MetaGraph, a *metaAsset, token string, done map[string]error) {
	now := s.now()
	ok := false
	switch a.Channel {
	case channel.WhatsApp:
		sub, err := g.WABASubscribed(ctx, a.ParentID, token)
		ok = err == nil && sub
	default:
		page := a.AccountID
		if a.Channel == channel.Instagram {
			page = a.ParentID
		}
		fields, err := g.PageSubscription(ctx, page, token)
		if err == nil && subscriptionState(fields) == SubSubscribed {
			ok, a.SubscribedFields = true, fields
		}
	}
	if ok {
		a.SubscriptionState, a.SubscriptionCheckedAt = SubSubscribed, &now
		if strings.HasPrefix(a.LastError, "webhook subscription failed") {
			a.LastError = ""
		}
		return
	}
	s.subscribeAsset(ctx, tid, g, a, token, done)
}

// retryRegistration registers a WhatsApp number that is not registered yet, inside Meta's 14-day window.
func (s *service) retryRegistration(ctx context.Context, tid uuid.UUID, g channel.MetaGraph, a *metaAsset, token string, now time.Time) {
	if a.RegistrationState != RegPending && a.RegistrationState != RegFailed {
		return
	}
	if a.SignupAt != nil && now.After(a.SignupAt.Add(metaRegisterWindow)) {
		a.RegistrationState, a.LastError = RegExpired, "the 14-day registration window passed; run WhatsApp signup again"
		return
	}
	if a.SealedPIN == "" {
		a.LastError = "the number is not registered; register it with your PIN (connect WhatsApp again)"
		return
	}
	pin, err := s.open(tid, pinPurpose(a.ID), a.SealedPIN)
	if err != nil {
		a.LastError = apperr.From(err).Message
		return
	}
	if err := g.RegisterPhone(ctx, a.AccountID, token, pin); err != nil {
		a.LastError = "registration failed (retried automatically within 14 days): " + apperr.From(err).Message
		return
	}
	a.RegistrationState, a.RegisteredAt = RegRegistered, &now
	if strings.HasPrefix(a.LastError, "registration failed") || strings.HasPrefix(a.LastError, "the number is not registered") {
		a.LastError = ""
	}
}

// DisconnectMeta implements contracts.MetaChannels. owletly does not revoke the app's permissions at Meta (the
// same person's Meta catalog connection uses the same app); it unsubscribes the webhooks and deletes the tokens.
// The owner can also remove owletly in Facebook Business Integrations.
func (s *service) DisconnectMeta(ctx context.Context, tid uuid.UUID, in contracts.MetaDisconnectInput) (contracts.MetaConnectStatus, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	return s.disconnectMeta(ctx, tid, in)
}

// disconnectMeta is DisconnectMeta without the kill-switch refusal (a Meta data deletion request is not postponed).
func (s *service) disconnectMeta(ctx context.Context, tid uuid.UUID, in contracts.MetaDisconnectInput) (contracts.MetaConnectStatus, error) {
	n := 0
	for _, b := range []bool{in.AssetID != nil, in.LoginID != nil, in.All} {
		if b {
			n++
		}
	}
	if n != 1 {
		return contracts.MetaConnectStatus{}, apperr.Invalid("invalid disconnect", apperr.Field("asset_id", "invalid", "give exactly one of asset_id, login_id or all"))
	}
	reason := truncate(strings.TrimSpace(in.Reason), 200)
	if reason == "" {
		reason = "disconnected by " + actorName(ctx)
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	g, gerr := s.metaGraph(cfg) // live without app config: tokens are still deleted (Meta calls skipped)
	var all []metaAsset
	var logins []metaLogin
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		if all, err = s.st.metaAssets(ctx, tx, false); err != nil {
			return err
		}
		logins, err = s.st.metaLogins(ctx, tx, false)
		return err
	}); err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	pick := map[uuid.UUID]bool{}
	for _, a := range all {
		switch {
		case in.All, in.LoginID != nil && a.LoginID == *in.LoginID, in.AssetID != nil && a.ID == *in.AssetID:
			pick[a.ID] = true
		}
	}
	if in.AssetID != nil && !pick[*in.AssetID] {
		return contracts.MetaConnectStatus{}, apperr.NotFound("meta_asset", *in.AssetID)
	}
	// a page takes its Instagram account along (Instagram messaging uses the page's token and subscription)
	for _, a := range all {
		if pick[a.ID] && a.Channel == channel.Messenger {
			for _, b := range all {
				if b.Channel == channel.Instagram && b.ParentID == a.AccountID {
					pick[b.ID] = true
				}
			}
		}
	}
	remains := func(match func(metaAsset) bool) bool {
		for _, a := range all {
			if !pick[a.ID] && match(a) {
				return true
			}
		}
		return false
	}
	var warnings []string
	for _, a := range all {
		if !pick[a.ID] {
			continue
		}
		if gerr == nil {
			if tok, err := s.open(tid, assetPurpose(a.ID), a.SealedToken); err == nil {
				var uerr error
				switch a.Channel {
				case channel.Messenger:
					uerr = g.UnsubscribePage(ctx, a.AccountID, tok)
				case channel.WhatsApp:
					if !remains(func(b metaAsset) bool { return b.Channel == channel.WhatsApp && b.ParentID == a.ParentID }) {
						uerr = g.UnsubscribeWABA(ctx, a.ParentID, tok)
					}
				}
				if uerr != nil && !apperr.HasCode(uerr, channel.CodeAuthFailed) {
					warnings = append(warnings, a.Name+": removing the webhook subscription failed ("+apperr.From(uerr).Message+"); remove Owletly in Meta Business Settings")
				}
			}
		}
		a.Status, a.SealedToken, a.SealedPIN, a.TokenHint, a.KeyID = MetaDisconnected, "", "", "", ""
		a.TokenValid, a.SubscribedFields, a.SubscriptionState, a.LastError, a.NextCheckAt = false, []string{}, SubUnsubscribed, reason, nil
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			if err := s.st.updateMetaAsset(ctx, tx, a); err != nil {
				return err
			}
			if acct, ok, err := s.st.accountByRef(ctx, tx, a.Channel, a.AccountID); err != nil {
				return err
			} else if ok && acct.Status != AccountDisconnected {
				if acct, err = s.st.setAccountStatus(ctx, tx, tid, acct.ID, AccountDisconnected, truncate(reason, 300)); err != nil {
					return err
				}
				if err := s.publish(ctx, tx, tid, EvAccountDisconnected, acct.ID.String(), map[string]any{"channel_account_id": acct.ID,
					"channel": acct.Channel, "status": acct.Status, "detail": "meta_connect"}); err != nil {
					return err
				}
			}
			return s.audit(ctx, tx, "closer.meta_asset.disconnected", "closer.meta_asset", a.ID.String(), nil, assetView(a))
		}); err != nil {
			return contracts.MetaConnectStatus{}, err
		}
	}
	for _, l := range logins {
		drop := in.All || (in.LoginID != nil && l.ID == *in.LoginID) ||
			!remains(func(b metaAsset) bool { return b.LoginID == l.ID })
		if !drop {
			continue
		}
		l.Status, l.SealedToken, l.TokenHint, l.KeyID, l.LastError = MetaDisconnected, "", "", "", reason
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			if err := s.st.updateMetaLogin(ctx, tx, l); err != nil {
				return err
			}
			return s.audit(ctx, tx, "closer.meta_login.disconnected", "closer.meta_login", l.ID.String(), nil, loginAuditView(l))
		}); err != nil {
			return contracts.MetaConnectStatus{}, err
		}
	}
	st, err := s.MetaStatus(ctx, tid)
	st.Warnings = warnings
	return st, err
}

// SimulateMetaInbound implements contracts.MetaChannels (simulator mode only): a Meta-format webhook for a connected
// asset, signed like Meta signs it, through closer's real webhook path (signature check, routing, ingest).
func (s *service) SimulateMetaInbound(ctx context.Context, tid uuid.UUID, in contracts.MetaSimulatedInbound) (contracts.MetaSimulatedResult, error) {
	if !s.simulated() {
		return contracts.MetaSimulatedResult{}, apperr.NotFound("route", nil)
	}
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return contracts.MetaSimulatedResult{}, err
	}
	in.Text = strings.TrimSpace(in.Text)
	if in.Text == "" || len([]rune(in.Text)) > 2000 {
		return contracts.MetaSimulatedResult{}, apperr.Invalid("invalid message", apperr.Field("text", "required", "1 to 2000 characters"))
	}
	if in.Kind == "" {
		in.Kind = channel.KindMessage
	}
	if in.Kind != channel.KindMessage && in.Kind != channel.KindComment {
		return contracts.MetaSimulatedResult{}, apperr.Invalid("invalid kind", apperr.Field("kind", "invalid", "message or comment"))
	}
	a, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (metaAsset, error) {
		return s.st.metaAsset(ctx, tx, in.AssetID, false)
	})
	if err != nil {
		return contracts.MetaSimulatedResult{}, err
	}
	if a.Status != MetaActive {
		return contracts.MetaSimulatedResult{}, apperr.Unprocessable("meta_asset_inactive", "the asset is not connected")
	}
	if in.Kind == channel.KindComment && a.Channel == channel.WhatsApp {
		return contracts.MetaSimulatedResult{}, apperr.Invalid("invalid kind", apperr.Field("kind", "invalid", "WhatsApp has no comments"))
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return contracts.MetaSimulatedResult{}, err
	}
	sender := strings.TrimSpace(in.SenderID)
	if sender == "" {
		sender = "7" + strings.ReplaceAll(a.AccountID, "-", "")[:min(len(a.AccountID), 12)]
		if a.Channel == channel.WhatsApp {
			sender = "8801700000777"
		}
	}
	if len(sender) > 64 {
		return contracts.MetaSimulatedResult{}, apperr.Invalid("invalid sender", apperr.Field("sender_id", "too_long", "at most 64 characters"))
	}
	ib := channel.Inbound{Kind: in.Kind, Channel: a.Channel, AccountID: a.AccountID, SenderID: sender, SenderName: truncate(strings.TrimSpace(in.Name), 80),
		MessageID: "m_sim_" + ids.New().String(), Text: in.Text, Timestamp: s.now()}
	if in.Kind == channel.KindComment {
		ib.CommentID, ib.PostID = a.AccountID+"_"+ids.New().String()[:8], a.AccountID+"_post1"
	}
	if ad := strings.TrimSpace(in.AdID); ad != "" {
		ib.Referral = &channel.Referral{AdID: ad, Source: "ADS", Type: "OPEN_THREAD"}
		if a.Channel == channel.WhatsApp {
			ib.Referral.CtwaClid = "sim_ctwa_" + ids.New().String()[:12]
		}
	}
	body, hdr := channel.NewSimulator(ikit.Config{Name: a.Channel, Clock: s.d.Clock}).InboundWebhook(ib, s.webhookSecret(cfg))
	res, err := s.handleMetaWebhook(ctx, body, hdr, a.Channel == channel.WhatsApp)
	if err != nil {
		return contracts.MetaSimulatedResult{}, err
	}
	out := contracts.MetaSimulatedResult{Status: res.Status, Stored: res.Stored, Duplicates: res.Duplicates, Ignored: res.Ignored, MessageID: ib.MessageID}
	thread := sender
	if in.Kind == channel.KindComment {
		thread = "" // comment threads are looked up by the message below
	}
	_ = s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var convID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT c.id FROM closer.messages m JOIN closer.conversations c ON c.id = m.conversation_id
			WHERE m.provider_message_id = $1 LIMIT 1`, messageKey(ib)).Scan(&convID)
		if err == nil {
			out.ConversationID = &convID
		} else if thread != "" {
			if c, ok, err := s.st.findConversation(ctx, tx, a.Channel, a.AccountID, thread, false); err == nil && ok {
				out.ConversationID = &c.ID
			}
		}
		return nil
	})
	return out, nil
}

// messageKey is the provider message id closer stores for an inbound item (comments: "comment:<id>").
func messageKey(in channel.Inbound) string {
	if in.Kind == channel.KindComment {
		return "comment:" + in.CommentID
	}
	return in.MessageID
}

// --- jobs -------------------------------------------------------------------------------------------------------------

// runMetaSweep (hourly, cluster-wide) queues a check for every workspace whose Meta assets are due.
func (s *service) runMetaSweep(ctx context.Context, _ jobs.Job) error {
	var tids []uuid.UUID
	if err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id FROM closer.meta_due_tenants($1, 200)`, s.now())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			tids = append(tids, id)
		}
		return rows.Err()
	}); err != nil {
		return err
	}
	for _, tid := range tids {
		t := tid
		if _, err := s.d.Jobs.Enqueue(ctx, jobs.Job{Kind: JobMetaCheck, TenantID: &t, Payload: jobs.MustJSON(map[string]any{}),
			UniqueKey: "closer:meta_check:" + t.String()}); err != nil {
			s.d.Log.Warn("closer: meta sweep could not enqueue", "tenant_id", t, "code", apperr.From(err).Code)
		}
	}
	return nil
}

// runMetaCheck checks one workspace's Meta logins and assets.
func (s *service) runMetaCheck(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(apperr.BadRequest("tenant_required", "meta check without tenant"))
	}
	if s.killed(ctx, *j.TenantID) {
		return jobs.RetryAfter(errKilled, time.Hour)
	}
	_, err := s.checkMeta(ctx, *j.TenantID, nil)
	if err != nil && errors.Is(err, ikit.ErrUnavailable) {
		return jobs.RetryAfter(err, 10*time.Minute)
	}
	return err
}

// --- ops ----------------------------------------------------------------------------------------------------------------

func metaActionSpecs() []module.ActionSpec {
	return []module.ActionSpec{
		{Key: ActionMetaResubscribe, Title: "Re-subscribe Meta webhooks", Scope: module.ScopeTenant,
			Description: "Subscribes Owletly's Meta app again to the connected pages (messages, postbacks, referrals, deliveries, reads, feed) " +
				"and WhatsApp Business accounts: one channel account, or all of the workspace's.",
			InputSchema: objectSchema(nil, map[string]any{"channel_account_id": map[string]any{"type": "string", "format": "uuid"}})},
		{Key: ActionMetaRefresh, Title: "Check and refresh Meta tokens", Scope: module.ScopeTenant,
			Description: "Checks every Meta login with debug_token (validity, expiry), re-derives the page tokens, re-seals them with the current " +
				"vault key, repairs missing webhook subscriptions and retries a pending WhatsApp registration inside the 14-day window. " +
				"Invalid logins mark their channel accounts needs_attention (the owner reconnects).",
			InputSchema: objectSchema(nil, map[string]any{"login_id": map[string]any{"type": "string", "format": "uuid"}})},
		{Key: ActionMetaDisconnect, Title: "Disconnect a Meta login or asset", Scope: module.ScopeTenant, Dangerous: true,
			Description: "Unsubscribes the webhooks, deletes the sealed tokens and disconnects the channel accounts (a page takes its Instagram " +
				"account along). Conversations, messages and orders stay.",
			InputSchema: objectSchema(nil, map[string]any{"channel_account_id": map[string]any{"type": "string", "format": "uuid"},
				"login_id": map[string]any{"type": "string", "format": "uuid"}, "all": map[string]any{"type": "boolean"},
				"reason": map[string]any{"type": "string", "maxLength": 200}})},
		{Key: ActionCAPIResend, Title: "Resend Conversions API events", Scope: module.ScopeTenant,
			Description: "Sends the workspace's Conversions API events again (one order, or every event of the last since_hours, at most 168: Meta " +
				"refuses events older than 7 days). Meta deduplicates on event_id, so a resend never double counts.",
			InputSchema: objectSchema(nil, map[string]any{"order_id": map[string]any{"type": "string", "format": "uuid"},
				"since_hours": map[string]any{"type": "integer", "minimum": 1, "maximum": 168},
				"failed_only": map[string]any{"type": "boolean"}})},
	}
}

// runMetaAction runs the Meta / CAPI actions (handled=false: not one of them).
func (s *service) runMetaAction(ctx context.Context, tid uuid.UUID, call module.ActionCall) (any, bool, error) {
	var in struct {
		ChannelAccountID *uuid.UUID `json:"channel_account_id"`
		LoginID          *uuid.UUID `json:"login_id"`
		All              bool       `json:"all"`
		Reason           string     `json:"reason"`
		OrderID          *uuid.UUID `json:"order_id"`
		SinceHours       int        `json:"since_hours"`
		FailedOnly       bool       `json:"failed_only"`
	}
	switch call.Key {
	case ActionMetaResubscribe, ActionMetaRefresh, ActionMetaDisconnect, ActionCAPIResend:
	default:
		return nil, false, nil
	}
	if err := call.DecodeInput(&in); err != nil {
		return nil, true, apperr.BadRequest("invalid_input", err.Error())
	}
	assetOf := func() (*uuid.UUID, error) {
		if in.ChannelAccountID == nil {
			return nil, nil
		}
		var id *uuid.UUID
		err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			acct, err := s.st.getAccount(ctx, tx, *in.ChannelAccountID)
			if err != nil {
				return err
			}
			a, ok, err := s.st.metaAssetByRef(ctx, tx, acct.Channel, acct.AccountID)
			if err != nil {
				return err
			}
			if !ok {
				return apperr.Unprocessable("not_meta_connect", "this channel account was connected with a pasted token, not with one-click connect")
			}
			id = &a.ID
			return nil
		})
		return id, err
	}
	switch call.Key {
	case ActionMetaResubscribe:
		id, err := assetOf()
		if err != nil {
			return nil, true, err
		}
		st, err := s.ResubscribeMeta(ctx, tid, id)
		return st, true, err
	case ActionMetaRefresh:
		st, err := s.CheckMetaTokens(ctx, tid, in.LoginID)
		return st, true, err
	case ActionMetaDisconnect:
		id, err := assetOf()
		if err != nil {
			return nil, true, err
		}
		st, err := s.DisconnectMeta(ctx, tid, contracts.MetaDisconnectInput{AssetID: id, LoginID: in.LoginID, All: in.All, Reason: in.Reason})
		return st, true, err
	}
	out, err := s.ResendCAPI(ctx, tid, in.OrderID, in.SinceHours, in.FailedOnly)
	return out, true, err
}

// metaHealth adds Meta connect and CAPI health across workspaces (ids and counters only). The list stops at
// metaHealthCap workspaces (ordered by id) and then says "truncated": true; the counts cover the listed ones (BUG-1028).
func (s *service) metaHealth(ctx context.Context, details map[string]any) (degraded bool) {
	type row struct {
		TenantID             uuid.UUID `json:"tenant_id"`
		Assets               int64     `json:"assets"`
		InvalidTokens        int64     `json:"invalid_tokens"`
		Expiring7d           int64     `json:"tokens_expiring_7d"`
		SubscriptionProblems int64     `json:"subscription_problems"`
		RegistrationPending  int64     `json:"registration_pending"`
		RegistrationOverdue  int64     `json:"registration_overdue"`
		CAPIFailed24h        int64     `json:"capi_failed_24h"`
		CAPISent24h          int64     `json:"capi_sent_24h"`
	}
	var rows []row
	err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		rs, err := tx.Query(ctx, `SELECT * FROM closer.meta_health($1)`, s.now())
		if err != nil {
			return err
		}
		defer rs.Close()
		for len(rows) < metaHealthCap && rs.Next() {
			var r row
			if err := rs.Scan(&r.TenantID, &r.Assets, &r.InvalidTokens, &r.Expiring7d, &r.SubscriptionProblems, &r.RegistrationPending,
				&r.RegistrationOverdue, &r.CAPIFailed24h, &r.CAPISent24h); err != nil {
				return err
			}
			rows = append(rows, r)
		}
		return rs.Err()
	})
	if err != nil {
		details["meta_connect"] = map[string]any{"error": apperr.From(err).Code}
		return true
	}
	var invalid, problems, overdue, capiFailed int64
	for _, r := range rows {
		invalid += r.InvalidTokens
		problems += r.SubscriptionProblems
		overdue += r.RegistrationOverdue
		capiFailed += r.CAPIFailed24h
	}
	if rows == nil {
		rows = []row{}
	}
	details["meta_connect"] = map[string]any{"graph_version": channel.MetaGraphVersion, "marketing_version": metaapi.MarketingPin, "mode": s.metaMode(), "workspaces": rows,
		"truncated": len(rows) >= metaHealthCap,
		"counts": map[string]any{"invalid_tokens": invalid, "subscription_problems": problems, "registration_overdue": overdue,
			"capi_failed_24h": capiFailed}}
	return invalid > 0 || problems > 0 || overdue > 0
}
