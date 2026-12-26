package closer

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// --- Facebook & Instagram -------------------------------------------------------------------------------------------

// CompleteFacebook implements contracts.MetaChannels.
func (s *service) CompleteFacebook(ctx context.Context, tid uuid.UUID, in contracts.MetaFacebookComplete) (contracts.MetaConnectStatus, error) {
	cfg, err := s.metaGate(ctx, tid)
	if err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	for _, id := range append(append([]string{}, in.PageIDs...), in.InstagramIDs...) {
		if !channel.ValidMetaID(id) {
			return contracts.MetaConnectStatus{}, apperr.Invalid("invalid asset id", apperr.Field("page_ids", "invalid", "Meta ids are digits"))
		}
	}
	if _, err := s.consumeSession(ctx, tid, contracts.MetaKindFacebook, in.State, in.Code, nil); err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	g, tok, info, err := s.metaExchange(ctx, cfg, in.Code, "login")
	if err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	if miss := missingScopes(info, metaFacebookScopes); len(miss) > 0 {
		return contracts.MetaConnectStatus{}, apperr.Unprocessable(channel.CodeMetaDenied,
			"allow these permissions when you connect: "+strings.Join(miss, ", ")).WithMeta("missing", miss)
	}
	if info.Type != "SYSTEM_USER" && tok.ExpiresAt != nil && tok.ExpiresAt.Sub(s.now()) < metaShortLived {
		if tok, err = g.LongLived(ctx, tok.AccessToken); err != nil {
			return contracts.MetaConnectStatus{}, err
		}
	}
	meID, meName, err := g.Me(ctx, tok.AccessToken)
	if err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	pages, err := g.Pages(ctx, tok.AccessToken)
	if err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	pages, err = pickPages(pages, in.PageIDs, in.InstagramIDs, info.HasScope("instagram_manage_messages") || len(info.Scopes) == 0)
	if err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	now := s.now()
	login := metaLogin{Kind: contracts.MetaKindFacebook, ExternalID: meID, Name: truncate(meName, 200), Mode: s.metaMode(), TokenType: info.Type,
		Scopes: info.Scopes, ExpiresAt: tok.ExpiresAt, DataAccessExpiresAt: info.DataAccessExpiresAt, LastCheckedAt: &now,
		CreatedBy: truncate(actorName(ctx), 200), CreatedAt: now}
	if login, err = s.saveLogin(ctx, tid, login, tok.AccessToken); err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	var warnings []string
	for _, p := range pages {
		fields, serr := []string(nil), g.SubscribePage(ctx, p.ID, p.AccessToken, channel.PageWebhookFields)
		state, lastErr := SubSubscribed, ""
		if serr == nil {
			fields = append(fields, channel.PageWebhookFields...)
		} else {
			state, lastErr = SubFailed, "webhook subscription failed: "+apperr.From(serr).Message
			warnings = append(warnings, p.Name+": "+lastErr)
		}
		base := metaAsset{LoginID: login.ID, Channel: string(contracts.ChannelMessenger), AccountID: p.ID, Name: p.Name,
			Info: map[string]string{"category": p.Category, "tasks": strings.Join(p.Tasks, ",")}, TokenValid: true, TokenCheckedAt: &now,
			SubscribedFields: fields, SubscriptionState: state, SubscriptionCheckedAt: &now, RegistrationState: RegNotApplicable,
			Status: MetaActive, LastError: lastErr}
		if err := s.saveAsset(ctx, tid, cfg, base, p.AccessToken); err != nil {
			warnings = append(warnings, p.Name+": "+apperr.From(err).Message)
			continue
		}
		if ig := p.Instagram; ig != nil {
			igName := ig.Username
			if igName != "" {
				igName = "@" + igName
			} else {
				igName = ig.Name
			}
			igAsset := base
			igAsset.Channel, igAsset.AccountID, igAsset.ParentID, igAsset.Name = string(contracts.ChannelInstagram), ig.ID, p.ID, igName
			igAsset.Info = map[string]string{"username": ig.Username, "page_id": p.ID, "page_name": p.Name}
			if err := s.saveAsset(ctx, tid, cfg, igAsset, p.AccessToken); err != nil {
				warnings = append(warnings, igName+": "+apperr.From(err).Message)
			}
		}
	}
	st, err := s.MetaStatus(ctx, tid)
	st.Warnings = warnings
	return st, err
}

// pickPages keeps the granted pages the owner chose (all when none chosen), with their Instagram accounts when
// Instagram messaging was granted (and chosen). A page the user cannot message from is refused.
func pickPages(pages []channel.MetaPage, pageIDs, igIDs []string, igAllowed bool) ([]channel.MetaPage, error) {
	byID := map[string]channel.MetaPage{}
	for _, p := range pages {
		byID[p.ID] = p
	}
	var out []channel.MetaPage
	if len(pageIDs) == 0 {
		out = append(out, pages...)
	} else {
		for _, id := range pageIDs {
			p, ok := byID[id]
			if !ok {
				return nil, apperr.Unprocessable(channel.CodeMetaBadAsset, "page "+id+" was not granted in the Facebook dialog").WithMeta("page_id", id)
			}
			out = append(out, p)
		}
	}
	for i := range out {
		if !out[i].CanMessage() {
			return nil, apperr.Unprocessable(channel.CodeMetaDenied, "you cannot send messages as the page "+out[i].Name+" (ask an admin for the Messages task)")
		}
		if ig := out[i].Instagram; ig != nil && (!igAllowed || (len(igIDs) > 0 && !slices.Contains(igIDs, ig.ID))) {
			out[i].Instagram = nil
		}
	}
	for _, id := range igIDs {
		found := false
		for _, p := range out {
			found = found || (p.Instagram != nil && p.Instagram.ID == id)
		}
		if !found {
			return nil, apperr.Unprocessable(channel.CodeMetaBadAsset, "Instagram account "+id+" is not linked to a granted page").WithMeta("instagram_id", id)
		}
	}
	if len(out) == 0 {
		return nil, apperr.Unprocessable(channel.CodeMetaBadAsset, "no Facebook Page was granted; connect again and choose your shop's page")
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func suffix(s string) string {
	if s == "" {
		return ""
	}
	return ": " + truncate(s, 200)
}

// saveLogin seals the login token under the login's purpose (the id is kept on reconnect) and upserts it.
func (s *service) saveLogin(ctx context.Context, tid uuid.UUID, l metaLogin, token string) (metaLogin, error) {
	var out metaLogin
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		prev, ok, err := s.st.metaLoginByRef(ctx, tx, l.Kind, l.ExternalID)
		if err != nil {
			return err
		}
		l.ID = ids.New()
		if ok {
			l.ID = prev.ID
		}
		if l.SealedToken, l.TokenHint, l.KeyID, err = s.seal(tid, loginPurpose(l.ID), token); err != nil {
			return err
		}
		if out, err = s.st.upsertMetaLogin(ctx, tx, tid, l); err != nil {
			return err
		}
		return s.audit(ctx, tx, "closer.meta_login.connected", "closer.meta_login", out.ID.String(), nil, loginAuditView(out))
	})
	return out, err
}

// saveAsset seals the asset's token under the asset's purpose, attaches closer's channel account and upserts the
// asset, in one transaction (a page another workspace has connected is refused).
func (s *service) saveAsset(ctx context.Context, tid uuid.UUID, cfg Settings, a metaAsset, token string) error {
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		prev, ok, err := s.st.metaAssetByRef(ctx, tx, a.Channel, a.AccountID)
		if err != nil {
			return err
		}
		a.ID = ids.New()
		if ok {
			a.ID = prev.ID
			if a.SignupAt == nil {
				a.SignupAt = prev.SignupAt
			}
		}
		return s.writeAsset(ctx, tx, tid, cfg, a, token)
	})
}

// --- WhatsApp Embedded Signup ---------------------------------------------------------------------------------------

// CompleteWhatsApp implements contracts.MetaChannels.
func (s *service) CompleteWhatsApp(ctx context.Context, tid uuid.UUID, in contracts.MetaWhatsAppComplete) (contracts.MetaConnectStatus, error) {
	cfg, err := s.metaGate(ctx, tid)
	if err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	in.WABAID, in.PhoneNumberID, in.BusinessID, in.PIN = strings.TrimSpace(in.WABAID), strings.TrimSpace(in.PhoneNumberID),
		strings.TrimSpace(in.BusinessID), strings.TrimSpace(in.PIN)
	var fes []apperr.FieldError
	if !channel.ValidMetaID(in.WABAID) {
		fes = append(fes, apperr.Field("waba_id", "invalid", "the WhatsApp Business account id from the signup session"))
	}
	if !channel.ValidMetaID(in.PhoneNumberID) {
		fes = append(fes, apperr.Field("phone_number_id", "invalid", "the phone number id from the signup session"))
	}
	if in.BusinessID != "" && !channel.ValidMetaID(in.BusinessID) {
		fes = append(fes, apperr.Field("business_id", "invalid", "the business portfolio id"))
	}
	if in.PIN != "" && !channel.ValidPIN(in.PIN) {
		fes = append(fes, apperr.Field("pin", channel.CodeMetaBadPIN, "the two-step verification PIN has 6 digits"))
	}
	if len(fes) > 0 {
		return contracts.MetaConnectStatus{}, apperr.Invalid("invalid signup session", fes...)
	}
	if _, err := s.consumeSession(ctx, tid, contracts.MetaKindWhatsApp, in.State, in.Code, func(sess metaSession) error {
		if sess.Mode == "simulator" && (sess.Picks.WABA != in.WABAID || sess.Picks.Phone != in.PhoneNumberID) {
			return apperr.Unprocessable(channel.CodeMetaBadAsset, "the number does not match the signup session")
		}
		return nil
	}); err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	g, tok, info, err := s.metaExchange(ctx, cfg, in.Code, "signup token")
	if err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	if miss := missingScopes(info, metaWhatsAppScopes); len(miss) > 0 {
		return contracts.MetaConnectStatus{}, apperr.Unprocessable(channel.CodeMetaDenied, "the signup did not grant: "+strings.Join(miss, ", ")).WithMeta("missing", miss)
	}
	// the browser reported the WABA and the number: both must be what the token was granted on
	if t := info.Targets("whatsapp_business_management"); len(t) > 0 && !slices.Contains(t, in.WABAID) {
		return contracts.MetaConnectStatus{}, apperr.Unprocessable(channel.CodeMetaBadAsset, "the WhatsApp Business account was not shared with Owletly in the signup")
	}
	phones, err := g.PhoneNumbers(ctx, in.WABAID, tok.AccessToken)
	if err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	var phone channel.MetaPhone
	for _, p := range phones {
		if p.ID == in.PhoneNumberID {
			phone = p
		}
	}
	if phone.ID == "" {
		return contracts.MetaConnectStatus{}, apperr.Unprocessable(channel.CodeMetaBadAsset, "the phone number is not part of the WhatsApp Business account")
	}
	now := s.now()
	var warnings []string
	subState, subErr := SubSubscribed, ""
	if err := g.SubscribeWABA(ctx, in.WABAID, tok.AccessToken); err != nil {
		subState, subErr = SubFailed, "webhook subscription failed: "+apperr.From(err).Message
		warnings = append(warnings, subErr)
	}
	pin, chosen := in.PIN, false
	if pin == "" {
		if pin, err = randomPIN(); err != nil {
			return contracts.MetaConnectStatus{}, apperr.Internal(err)
		}
		chosen = true
	}
	reg, regErr := RegRegistered, ""
	var regAt *time.Time
	if err := g.RegisterPhone(ctx, in.PhoneNumberID, tok.AccessToken, pin); err != nil {
		reg, regErr = RegPending, "registration failed (retried automatically within 14 days): "+apperr.From(err).Message
		if !errors.Is(err, ikit.ErrUnavailable) {
			reg = RegFailed
		}
		warnings = append(warnings, regErr)
	} else {
		regAt = &now
	}
	name := strings.TrimSpace(phone.VerifiedName)
	if name == "" {
		name = phone.DisplayPhoneNumber
	}
	login := metaLogin{Kind: contracts.MetaKindWhatsApp, ExternalID: in.WABAID, Name: truncate(name, 200), BusinessID: in.BusinessID,
		Mode: s.metaMode(), TokenType: info.Type, Scopes: info.Scopes, ExpiresAt: tok.ExpiresAt, DataAccessExpiresAt: info.DataAccessExpiresAt,
		LastCheckedAt: &now, CreatedBy: truncate(actorName(ctx), 200), CreatedAt: now}
	if login, err = s.saveLogin(ctx, tid, login, tok.AccessToken); err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	lastErr := strings.TrimSpace(strings.Join([]string{subErr, regErr}, " "))
	a := metaAsset{LoginID: login.ID, Channel: string(contracts.ChannelWhatsApp), AccountID: in.PhoneNumberID, ParentID: in.WABAID,
		Name: strings.TrimSpace(name + " " + phone.DisplayPhoneNumber),
		Info: map[string]string{"display_phone_number": phone.DisplayPhoneNumber, "verified_name": phone.VerifiedName,
			"quality_rating": phone.QualityRating, "waba_id": in.WABAID, "business_id": in.BusinessID, "name_status": phone.NameStatus},
		TokenValid: true, TokenCheckedAt: &now, SubscriptionState: subState, SubscriptionCheckedAt: &now, RegistrationState: reg,
		SignupAt: &now, RegisteredAt: regAt, Status: MetaActive, LastError: lastErr}
	if subState == SubSubscribed {
		a.SubscribedFields = []string{"messages"}
	}
	if chosen {
		// owletly chose the two-step PIN: keep it sealed (the owner can reset it in WhatsApp Manager)
		pinAsset := a
		if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			prev, ok, err := s.st.metaAssetByRef(ctx, tx, a.Channel, a.AccountID)
			if ok {
				pinAsset.ID = prev.ID
			}
			return err
		}); err != nil {
			return contracts.MetaConnectStatus{}, err
		}
		if pinAsset.ID == uuid.Nil {
			pinAsset.ID = ids.New()
		}
		a.ID = pinAsset.ID
		if a.SealedPIN, _, _, err = s.seal(tid, pinPurpose(a.ID), pin); err != nil {
			return contracts.MetaConnectStatus{}, err
		}
	}
	if err := s.saveAssetWithID(ctx, tid, cfg, a, tok.AccessToken); err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	st, err := s.MetaStatus(ctx, tid)
	st.Warnings = warnings
	return st, err
}

// writeAsset seals the asset's token, attaches its channel account and stores it, audited (caller's transaction).
func (s *service) writeAsset(ctx context.Context, tx pgx.Tx, tid uuid.UUID, cfg Settings, a metaAsset, token string) error {
	var err error
	if a.SealedToken, a.TokenHint, a.KeyID, err = s.seal(tid, assetPurpose(a.ID), token); err != nil {
		return err
	}
	next := s.now().Add(time.Duration(cfg.MetaCheckIntervalHours) * time.Hour)
	a.NextCheckAt, a.UpdatedAt = &next, s.now()
	acct, err := s.attachChannel(ctx, tx, tid, cfg, a.Channel, a.AccountID, a.Name)
	if err != nil {
		return err
	}
	a.ChannelAccountID = &acct.ID
	out, err := s.st.upsertMetaAsset(ctx, tx, tid, a)
	if err != nil {
		return err
	}
	return s.audit(ctx, tx, "closer.meta_asset.connected", "closer.meta_asset", out.ID.String(), nil, assetView(out))
}

// metaExchange trades a login code for a token and has Meta inspect it: the graph to go on with, the token and what
// Meta says of it. A token Meta says is not valid is refused (meta_token_invalid; what is "login" or "signup token").
func (s *service) metaExchange(ctx context.Context, cfg Settings, code, what string) (channel.MetaGraph, channel.MetaToken, channel.MetaTokenInfo, error) {
	g, err := s.metaGraph(cfg)
	if err != nil {
		return nil, channel.MetaToken{}, channel.MetaTokenInfo{}, err
	}
	tok, err := g.ExchangeCode(ctx, code, "")
	if err != nil {
		return nil, channel.MetaToken{}, channel.MetaTokenInfo{}, err
	}
	info, err := g.DebugToken(ctx, tok.AccessToken)
	if err != nil {
		return nil, channel.MetaToken{}, channel.MetaTokenInfo{}, err
	}
	if !info.Valid {
		return nil, channel.MetaToken{}, channel.MetaTokenInfo{}, apperr.Unprocessable("meta_token_invalid", "Meta says the "+what+" is not valid"+suffix(info.Error))
	}
	return g, tok, info, nil
}

// saveAssetWithID is saveAsset for an asset whose id was fixed beforehand (its PIN is sealed under that id).
func (s *service) saveAssetWithID(ctx context.Context, tid uuid.UUID, cfg Settings, a metaAsset, token string) error {
	if a.ID == uuid.Nil {
		return s.saveAsset(ctx, tid, cfg, a, token)
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		return s.writeAsset(ctx, tx, tid, cfg, a, token)
	})
}
