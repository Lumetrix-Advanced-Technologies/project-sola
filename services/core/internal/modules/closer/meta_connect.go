package closer

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

// One-click Meta connect (ADR-0025 §4, D-744). The seller clicks "Connect Facebook & Instagram" (Facebook Login for
// Business) or "Connect WhatsApp" (Embedded Signup v4, owletly as Tech Provider); closer exchanges the code, keeps
// every token sealed (vault, one purpose per login and per asset), subscribes owletly's app to the webhooks and
// fills its channel accounts, so the inbox, the AI agent, comment replies and broadcasts run with no pasted token.
// The pasted-token settings (meta_page_access_token, whatsapp_access_token) stay as the DEVELOPER fallback: in live
// mode a send for an account without a one-click asset is refused (pasted_token_refused) unless the operator-only flag
// closer.pasted_token_fallback allows it (beta plan A6), and closer's health lists the workspaces that hold a pasted
// token (pastedTokenHealth). connect mounts the owner API (/v1/connect/meta) on the contracts.MetaChannels port this
// file implements; doc kb/architecture/integrations/meta.md.

// Flags, actions and jobs of Meta connect and the Conversions API (manifest: module.go).
const (
	FlagMetaConnect = "closer.meta_connect"
	FlagCAPI        = "closer.capi"
	// FlagPastedTokenFallback (operator-only, default off) lets a LIVE deployment send with a pasted page / WhatsApp
	// token from closer's settings when a conversation's account has no one-click asset: the developer fallback.
	// Off, such a send fails with pasted_token_refused and the owner connects the account with one click (A6).
	FlagPastedTokenFallback = "closer.pasted_token_fallback"

	ActionMetaResubscribe = "closer.meta_resubscribe"
	ActionMetaRefresh     = "closer.meta_refresh_tokens"
	ActionMetaDisconnect  = "closer.meta_disconnect"
	ActionCAPIResend      = "closer.capi_resend"

	JobMetaSweep = "closer.meta_sweep"
	JobMetaCheck = "closer.meta_check"
	JobCAPISend  = "closer.capi_send"
)

// Conversions API consent modes (setting capi_mode).
const (
	CAPIModeOff         = "off"
	CAPIModeMetaSources = "meta_sources"
	CAPIModeAll         = "all_orders"
)

const (
	metaSessionTTL     = 15 * time.Minute
	metaRegisterWindow = 14 * 24 * time.Hour // Meta: register the number within 14 days of the signup
	metaShortLived     = 24 * time.Hour      // a user token expiring sooner is made long-lived
)

// Error codes of a live send without a one-click asset (accountProvider).
const (
	// CodePastedTokenRefused: the account has no one-click asset and the pasted-token fallback is off in live mode.
	CodePastedTokenRefused = "pasted_token_refused"
	// CodeChannelNotConnected: the account has no one-click asset and no pasted token either.
	CodeChannelNotConnected = "channel_not_connected"
)

// Permissions a Facebook login must carry for closer to work (App Review checklist in meta.md).
var metaFacebookScopes = []string{"pages_show_list", "pages_manage_metadata", "pages_messaging"}

// ... and a WhatsApp business token.
var metaWhatsAppScopes = []string{"whatsapp_business_management", "whatsapp_business_messaging"}

func loginPurpose(id uuid.UUID) string { return "closer:meta_login:" + id.String() + ":token" }
func assetPurpose(id uuid.UUID) string { return "closer:meta_asset:" + id.String() + ":token" }
func pinPurpose(id uuid.UUID) string   { return "closer:meta_asset:" + id.String() + ":pin" }

func metaDigest(prefix, v string) string {
	sum := sha256.Sum256([]byte(prefix + v))
	return hex.EncodeToString(sum[:])
}

func metaStateHash(state string) string { return metaDigest("owletly:closer:meta:state:", state) }
func metaCodeHash(code string) string   { return metaDigest("owletly:closer:meta:code:", code) }

func randomURLToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func randomPIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// simulated reports whether Meta is played by the simulator (OWLETLY_INTEGRATIONS_MODE=simulator).
func (s *service) simulated() bool { return s.d.Integr == nil || s.d.Integr.Simulated() }

func (s *service) metaMode() string {
	if s.simulated() {
		return "simulator"
	}
	return "live"
}

// metaApp is Owletly's Meta app as the effective settings carry it (the environment's id and secret, connect's or
// closer's configuration ids).
func (s *service) metaApp(cfg Settings) channel.MetaApp {
	return channel.MetaApp{AppID: strings.TrimSpace(cfg.MetaAppID), AppSecret: strings.TrimSpace(cfg.MetaAppSecret),
		LoginConfigID: strings.TrimSpace(cfg.MetaLoginConfigID), WhatsAppConfigID: strings.TrimSpace(cfg.WhatsAppSignupConfigID),
		GraphBase: cfg.GraphAPIBaseURL, GraphVersion: cfg.GraphAPIVersion}
}

// metaSimulator is the process's Meta connect simulator (stateless for the consent round trip).
func (s *service) metaSimulator() *channel.MetaSimulator {
	s.simMu.Lock()
	defer s.simMu.Unlock()
	if s.metaSim == nil {
		s.metaSim = channel.NewMetaSimulator(s.d.Clock)
	}
	return s.metaSim
}

// metaGraph resolves the onboarding adapter: the simulator, or the live Graph client of owletly's app.
func (s *service) metaGraph(cfg Settings) (channel.MetaGraph, error) {
	if s.simulated() {
		return s.metaSimulator(), nil
	}
	return channel.NewMetaGraph(s.metaApp(cfg), ikit.Config{Name: "meta", Clock: s.d.Clock})
}

// webhookSecret is the secret Meta webhooks and signed requests (data deletion, deauthorize) are verified with:
// Owletly's app secret (OWLETLY_META_APP_SECRET), or in simulator mode when none is configured the simulated app's secret. That secret is public
// (channel.SimulatorAppSecret, in the source) and used only in OWLETLY_ENV dev / test; a simulator-mode deployment
// with OWLETLY_ENV=prod (staging, D-026) uses a secret derived from its own OWLETLY_LINK_SECRET instead, so nobody
// can sign Meta webhooks or deletion requests for it from the source code (2026-12-05 review). The simulated inbound
// messages ops sends sign with the same value, so they keep working there.
func (s *service) webhookSecret(cfg Settings) string {
	if cfg.MetaAppSecret != "" {
		return cfg.MetaAppSecret
	}
	if !s.simulated() {
		return ""
	}
	if s.d == nil || s.d.Config.DevExceptions() {
		return channel.SimulatorAppSecret
	}
	m := hmac.New(sha256.New, []byte(s.d.Config.LinkSecret))
	m.Write([]byte("owletly:closer:simulated-meta-app-secret"))
	return hex.EncodeToString(m.Sum(nil))
}

func (s *service) seal(tid uuid.UUID, purpose, secret string) (sealed, hint, keyID string, err error) {
	if secret == "" {
		return "", "", "", nil
	}
	if s.d.Vault == nil {
		return "", "", "", apperr.Internal(vault.ErrNoKey)
	}
	sealed, err = s.d.Vault.SealString(tid, purpose, secret)
	if err != nil {
		return "", "", "", apperr.Internal(err)
	}
	return sealed, vault.Hint(secret), s.d.Vault.KeyID(), nil
}

func (s *service) open(tid uuid.UUID, purpose, sealed string) (string, error) {
	if sealed == "" {
		return "", apperr.Unprocessable("meta_token_missing", "the Meta connection has no token; connect it again")
	}
	v, err := s.d.Vault.OpenString(tid, purpose, sealed)
	if err != nil {
		return "", apperr.Internal(errors.New("closer: cannot open a sealed Meta token"))
	}
	return v, nil
}

// metaGate checks the flag, the kill switch and loads the settings of a mutating Meta connect call.
func (s *service) metaGate(ctx context.Context, tid uuid.UUID) (Settings, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return Settings{}, err
	}
	if !s.d.Flags.Enabled(ctx, tid, FlagMetaConnect) {
		return Settings{}, apperr.Unavailable("meta_connect_disabled", "connecting Meta accounts is switched off by operations")
	}
	return s.settings(ctx, tid)
}

// --- views ----------------------------------------------------------------------------------------------------------

func loginView(l metaLogin) contracts.MetaLogin {
	scopes := l.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	return contracts.MetaLogin{ID: l.ID, Kind: l.Kind, ExternalID: l.ExternalID, Name: l.Name, BusinessID: l.BusinessID, Mode: l.Mode,
		TokenType: l.TokenType, TokenHint: l.TokenHint, Scopes: scopes, ExpiresAt: l.ExpiresAt, Status: l.Status, LastCheckedAt: l.LastCheckedAt,
		LastError: l.LastError, CreatedAt: l.CreatedAt}
}

// loginAuditView is what the (append-only) audit log keeps of a login: never the person's Facebook id or name, so a
// Meta data deletion request can be honoured completely (the login row itself is scrubbed then).
func loginAuditView(l metaLogin) contracts.MetaLogin {
	v := loginView(l)
	v.ExternalID, v.Name = "", ""
	if l.Kind == contracts.MetaKindWhatsApp { // a WABA id is the business's, not a person's
		v.ExternalID = l.ExternalID
	}
	return v
}

func assetView(a metaAsset) contracts.MetaAsset {
	v := contracts.MetaAsset{ID: a.ID, LoginID: a.LoginID, ChannelAccountID: a.ChannelAccountID, Channel: a.Channel, AccountID: a.AccountID,
		ParentID: a.ParentID, Name: a.Name, Info: a.Info, Status: a.Status, TokenHint: a.TokenHint, TokenExpiresAt: a.TokenExpiresAt,
		TokenValid: a.TokenValid, TokenCheckedAt: a.TokenCheckedAt, SubscribedFields: a.SubscribedFields, SubscriptionState: a.SubscriptionState,
		RegistrationState: a.RegistrationState, LastError: a.LastError, ReauthRequired: a.Status == MetaReauthRequired || !a.TokenValid}
	if v.SubscribedFields == nil {
		v.SubscribedFields = []string{}
	}
	if a.SignupAt != nil && (a.RegistrationState == RegPending || a.RegistrationState == RegFailed) {
		by := a.SignupAt.Add(metaRegisterWindow)
		v.RegisterBy = &by
	}
	return v
}

// MetaStatus implements contracts.MetaChannels.
func (s *service) MetaStatus(ctx context.Context, tid uuid.UUID) (contracts.MetaConnectStatus, error) {
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return contracts.MetaConnectStatus{}, err
	}
	out := contracts.MetaConnectStatus{Mode: s.metaMode(), Enabled: s.d.Flags.Enabled(ctx, tid, FlagMetaConnect),
		AppReady: s.simulated() || s.metaApp(cfg).Ready(), AppSource: cfg.MetaAppSource, GraphVersion: cfg.GraphAPIVersion, Logins: []contracts.MetaLogin{},
		Assets: []contracts.MetaAsset{}, CAPI: contracts.MetaCAPIStatus{Enabled: s.d.Flags.Enabled(ctx, tid, FlagCAPI) && cfg.CAPIMode != CAPIModeOff,
			Mode: cfg.CAPIMode}}
	err = s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		ls, err := s.st.metaLogins(ctx, tx, false)
		if err != nil {
			return err
		}
		for _, l := range ls {
			out.Logins = append(out.Logins, loginView(l))
		}
		as, err := s.st.metaAssets(ctx, tx, false)
		if err != nil {
			return err
		}
		for _, a := range as {
			out.Assets = append(out.Assets, assetView(a))
		}
		out.CAPI.Sent24h, out.CAPI.Failed, out.CAPI.Pending, err = s.st.capiCounts(ctx, tx, s.now().Add(-24*time.Hour))
		return err
	})
	return out, err
}

// --- start ----------------------------------------------------------------------------------------------------------

// validReturnURL accepts an absolute http(s) URL without credentials (the caller restricts it to the console).
func validReturnURL(raw string) bool {
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil && len(raw) <= 500
}

// StartMetaConnect implements contracts.MetaChannels.
func (s *service) StartMetaConnect(ctx context.Context, tid uuid.UUID, in contracts.MetaStartInput) (contracts.MetaStart, error) {
	cfg, err := s.metaGate(ctx, tid)
	if err != nil {
		return contracts.MetaStart{}, err
	}
	if in.Kind != contracts.MetaKindFacebook && in.Kind != contracts.MetaKindWhatsApp {
		return contracts.MetaStart{}, apperr.Invalid("invalid kind", apperr.Field("kind", "invalid", "facebook or whatsapp"))
	}
	if !validReturnURL(in.ReturnURL) {
		return contracts.MetaStart{}, apperr.Invalid("invalid return url", apperr.Field("return_url", "invalid", "an http(s) URL of the console"))
	}
	app := s.metaApp(cfg)
	if !s.simulated() {
		cid := app.LoginConfigID
		if in.Kind == contracts.MetaKindWhatsApp {
			cid = app.WhatsAppConfigID
		}
		if !app.Ready() || cid == "" {
			return contracts.MetaStart{}, apperr.Unprocessable(channel.CodeMetaNotConfigured,
				"Owletly's Meta app is not configured yet (OWLETLY_META_APP_ID and OWLETLY_META_APP_SECRET in the server environment, and the "+in.Kind+" configuration id)")
		}
	}
	state, err := randomURLToken(32)
	if err != nil {
		return contracts.MetaStart{}, apperr.Internal(err)
	}
	now := s.now()
	sess := metaSession{ID: ids.New(), Kind: in.Kind, StateHash: metaStateHash(state), Mode: s.metaMode(), ReturnURL: in.ReturnURL,
		CreatedBy: truncate(actorName(ctx), 200), ExpiresAt: now.Add(metaSessionTTL), CreatedAt: now}
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return s.st.insertMetaSession(ctx, tx, tid, sess) }); err != nil {
		return contracts.MetaStart{}, err
	}
	out := contracts.MetaStart{Kind: in.Kind, Mode: sess.Mode, State: state, ExpiresAt: sess.ExpiresAt, GraphVersion: cfg.GraphAPIVersion}
	if s.simulated() {
		base := strings.TrimRight(cfg.MetaPublicBaseURL, "/")
		if base == "" && validReturnURL(in.PublicBaseURL) {
			base = strings.TrimRight(in.PublicBaseURL, "/")
		}
		if base == "" {
			// the API's own origin serves /public/v1 (EDGE-7); a relative path would land on the console's origin, a
			// static host that does not proxy /public once the console is hosted apart from the API
			base = strings.TrimRight(s.d.Config.APIBaseURL(), "/")
		}
		out.ConsentURL = base + MetaConsentPath + "?" + url.Values{"state": {state}}.Encode()
		out.AppID = channel.SimulatorAppID
		return out, nil
	}
	out.AppID = app.AppID
	opts := map[string]any{"response_type": "code", "override_default_response_type": true}
	if in.Kind == contracts.MetaKindWhatsApp {
		out.ConfigID = app.WhatsAppConfigID
		opts["extras"] = map[string]any{"setup": map[string]any{}}
	} else {
		out.ConfigID = app.LoginConfigID
	}
	opts["config_id"] = out.ConfigID
	out.LoginOptions = opts
	return out, nil
}

// consumeSession checks a completion against its session (tenant, kind, unexpired, unused; in simulator mode the
// code must be the one the TEST consent page issued) and marks it used: a state completes once.
func (s *service) consumeSession(ctx context.Context, tid uuid.UUID, kind, state, code string, check func(metaSession) error) (metaSession, error) {
	state, code = strings.TrimSpace(state), strings.TrimSpace(code)
	if state == "" || len(state) > 200 || code == "" || len(code) > 4096 {
		return metaSession{}, apperr.Invalid("invalid completion", apperr.Field("code", "required", "state and code are required"))
	}
	var sess metaSession
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var ok bool
		var err error
		sess, ok, err = s.st.metaSessionByHash(ctx, tx, metaStateHash(state), true)
		if err != nil {
			return err
		}
		switch {
		case !ok || sess.Kind != kind:
			return apperr.Unprocessable("meta_session_invalid", "this connect attempt is unknown; start again")
		case sess.CompletedAt != nil:
			return apperr.Conflict("meta_session_used", "this connect attempt was already completed; start again")
		case !s.now().Before(sess.ExpiresAt):
			return apperr.Unprocessable("meta_session_expired", "the connect attempt expired (15 minutes); start again")
		case sess.Mode == "simulator" && (sess.Decision != "allowed" || sess.CodeHash == "" || sess.CodeHash != metaCodeHash(code)):
			return apperr.Unprocessable("meta_consent_mismatch", "the code does not belong to this connect attempt")
		case sess.Mode != s.metaMode():
			return apperr.Unprocessable("meta_session_invalid", "the integrations mode changed; start again")
		}
		if check != nil {
			if err := check(sess); err != nil {
				return err // the session stays usable: the owner can retry with the right values
			}
		}
		return s.st.completeMetaSession(ctx, tx, sess.ID, s.now())
	})
	return sess, err
}

func missingScopes(info channel.MetaTokenInfo, need []string) []string {
	if len(info.Scopes) == 0 { // not reported: the Graph calls themselves will fail when a permission is missing
		return nil
	}
	var out []string
	for _, n := range need {
		if !info.HasScope(n) {
			out = append(out, n)
		}
	}
	return out
}

// subscriptionState compares what a page is subscribed to with what closer needs.
func subscriptionState(got []string) string {
	if got == nil {
		return SubUnsubscribed
	}
	n := 0
	for _, f := range channel.PageWebhookFields {
		if slices.Contains(got, f) {
			n++
		}
	}
	switch {
	case n == len(channel.PageWebhookFields):
		return SubSubscribed
	case n == 0:
		return SubUnsubscribed
	}
	return SubPartial
}

// attachChannel creates or reconnects closer's channel account for an asset (claims the webhook route; another
// workspace's active route is a conflict).
func (s *service) attachChannel(ctx context.Context, tx pgx.Tx, tid uuid.UUID, cfg Settings, ch, account, name string) (ChannelAccount, error) {
	acct, err := s.st.upsertAccount(ctx, tx, tid, ChannelAccount{ID: ids.New(), Channel: ch, AccountID: account, Name: truncate(name, 120),
		CreatedAt: s.now()}, tokenHash(cfg.MetaVerifyToken))
	if err != nil {
		return acct, err
	}
	if err := s.publish(ctx, tx, tid, EvAccountConnected, acct.ID.String(), map[string]any{"channel_account_id": acct.ID,
		"channel": acct.Channel, "status": acct.Status, "detail": "meta_connect"}); err != nil {
		return acct, err
	}
	return acct, s.audit(ctx, tx, "closer.channel_account.connected", "closer.channel_account", acct.ID.String(), nil,
		map[string]any{"channel": ch, "account_id": account, "name": acct.Name, "via": "meta_connect"})
}

// --- send-time credentials --------------------------------------------------------------------------------------------

// managedToken returns the sealed token of the one-click asset that serves (ch, account): the asset itself, or —
// for threads without a page id (comment replies started by another module) — the channel's only active asset.
func (s *service) managedToken(ctx context.Context, tid uuid.UUID, ch, account string) (string, bool) {
	var a metaAsset
	found := false
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		x, ok, err := s.st.metaAssetByRef(ctx, tx, ch, account)
		if err != nil {
			return err
		}
		if ok && x.Status == MetaActive && x.TokenValid && x.SealedToken != "" {
			a, found = x, true
			return nil
		}
		if ok {
			return nil // the asset exists but cannot send: never fall back to another page's token
		}
		all, err := s.st.activeAssetsOfChannel(ctx, tx, ch)
		if err == nil && len(all) == 1 && all[0].SealedToken != "" {
			a, found = all[0], true
		}
		return err
	})
	if err != nil || !found {
		return "", false
	}
	tok, err := s.open(tid, assetPurpose(a.ID), a.SealedToken)
	if err != nil {
		s.d.Log.Warn("closer: open Meta asset token", "asset_id", a.ID, "err", apperr.From(err).Code)
		return "", false
	}
	return tok, true
}

// accountProvider resolves the provider of a conversation: the sandbox simulator, the hub simulator, or the live
// Graph adapter with the one-click asset's token. Without an asset, the pasted-token settings are the developer
// fallback, refused in live mode unless the operator-only flag closer.pasted_token_fallback allows it (A6); with no
// pasted token either the account is simply not connected. Both refusals are final (no retry): the owner connects the
// account with one click.
func (s *service) accountProvider(ctx context.Context, tid uuid.UUID, cfg Settings, ch, account string, sandbox bool) (channel.Provider, string, error) {
	if sandbox || s.d.Integr == nil || s.d.Integr.Simulated() {
		return s.provider(cfg, ch, sandbox)
	}
	creds := cfg.MetaCredentials(ch)
	if tok, ok := s.managedToken(ctx, tid, ch, account); ok {
		creds[channel.CredAccessToken] = tok
		if ch == channel.WhatsApp && channel.ValidMetaID(account) {
			creds[channel.CredPhoneNumberID] = account
		}
	} else if err := s.pastedTokenAllowed(ctx, tid, ch, account, creds[channel.CredAccessToken]); err != nil {
		return nil, "", err
	}
	p, err := s.d.Integr.Channel(ch, creds)
	if err != nil {
		return nil, "", err
	}
	return p, ch, nil
}

// pastedTokenAllowed decides a live send for an account without a one-click asset: refused when there is no pasted
// token (the account is not connected) and when there is one but the operator has not allowed the fallback.
func (s *service) pastedTokenAllowed(ctx context.Context, tid uuid.UUID, ch, account, pasted string) error {
	if strings.TrimSpace(pasted) == "" {
		return apperr.Unavailable(CodeChannelNotConnected, "the "+ch+" account "+account+" is not connected: connect it with one click (Settings → Channels)")
	}
	if !s.d.Flags.Enabled(ctx, tid, FlagPastedTokenFallback) {
		return apperr.Unavailable(CodePastedTokenRefused, "the "+ch+" account "+account+" has no one-click connection and pasted tokens are not "+
			"used in live mode: connect it with one click (Settings → Channels); operators may allow the developer fallback with closer.pasted_token_fallback")
	}
	s.d.Log.Warn("closer: sending with a pasted token (developer fallback allowed by closer.pasted_token_fallback)", "tenant_id", tid, "channel", ch, "account", account)
	return nil
}

// pastedTokenHealth lists the workspaces whose closer settings hold a pasted Meta token (meta_page_access_token,
// whatsapp_access_token), with their active one-click assets and whether the fallback flag lets them send with it,
// under details.meta_pasted_tokens; the global layer is reported too. In live mode any pasted token degrades health:
// the workspace either sends on the developer fallback or cannot send at all (A6). Ids and counts only, never a token.
func (s *service) pastedTokenHealth(ctx context.Context, details map[string]any) (degraded bool) {
	type row struct {
		TenantID        uuid.UUID `json:"tenant_id"`
		Channels        []string  `json:"channels"`
		OneClickAssets  int64     `json:"one_click_assets"`
		FallbackAllowed bool      `json:"fallback_allowed"`
	}
	rows := []row{}
	global := false
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT coalesce(bool_or(coalesce(data->>'meta_page_access_token', '') <> '' OR coalesce(data->>'whatsapp_access_token', '') <> ''), false)
			FROM platform.module_settings WHERE module_id = $1 AND tenant_id IS NULL`, ModuleID).Scan(&global); err != nil {
			return err
		}
		rs, err := tx.Query(ctx, `SELECT s.tenant_id, coalesce(s.data->>'meta_page_access_token', '') <> '', coalesce(s.data->>'whatsapp_access_token', '') <> '',
			(SELECT count(*) FROM closer.meta_assets a WHERE a.tenant_id = s.tenant_id AND a.status = 'active')
			FROM platform.module_settings s
			WHERE s.module_id = $1 AND s.tenant_id IS NOT NULL
			  AND (coalesce(s.data->>'meta_page_access_token', '') <> '' OR coalesce(s.data->>'whatsapp_access_token', '') <> '')
			ORDER BY s.tenant_id LIMIT $2`, ModuleID, metaHealthCap)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r row
			var page, wa bool
			if err := rs.Scan(&r.TenantID, &page, &wa, &r.OneClickAssets); err != nil {
				return err
			}
			r.Channels = []string{}
			if page {
				r.Channels = append(r.Channels, channel.Messenger, channel.Instagram)
			}
			if wa {
				r.Channels = append(r.Channels, channel.WhatsApp)
			}
			rows = append(rows, r)
		}
		return rs.Err()
	})
	if err != nil {
		details["meta_pasted_tokens"] = map[string]any{"error": apperr.From(err).Code}
		return true
	}
	for i := range rows {
		rows[i].FallbackAllowed = s.d.Flags.Enabled(ctx, rows[i].TenantID, FlagPastedTokenFallback)
	}
	live := !s.simulated()
	details["meta_pasted_tokens"] = map[string]any{"mode": s.metaMode(), "fallback_allowed_globally": s.d.Flags.Enabled(ctx, uuid.Nil, FlagPastedTokenFallback),
		"global_layer": global, "workspaces": rows, "truncated": len(rows) >= metaHealthCap}
	return live && (global || len(rows) > 0)
}
