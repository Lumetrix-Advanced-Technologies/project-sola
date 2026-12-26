// Owned by module closer. Consumers must not edit; request changes from the owner.

package channel

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/metaapi"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// One-click Meta connect (ADR-0025 §4, D-744): the Graph API calls that onboard a seller's Facebook Pages,
// Instagram professional accounts and WhatsApp Business numbers to owletly's Meta app, so closer's inbox, AI agent,
// comment replies and broadcasts work without a pasted token. Official APIs only (ADR-0013); documentation read
// 2026-12-04 (kb/architecture/integrations/meta.md cites every page):
//
//   - Facebook Login for Business: the console runs FB.login with the configuration id (config_id,
//     response_type=code, override_default_response_type=true); the code is exchanged here with
//     GET /oauth/access_token?client_id&client_secret&code. A user access token is turned into a long-lived one
//     (grant_type=fb_exchange_token, about 60 days); a business integration system user token never expires.
//   - Pages: GET /me/accounts (page access tokens; derived from a long-lived user token they do not expire),
//     instagram_business_account on each page (Instagram API with Facebook Login: one app uses ONE login type).
//   - Webhooks: POST /{page-id}/subscribed_apps (subscribed_fields), GET to read, DELETE to remove (Page reference).
//   - WhatsApp Embedded Signup v4 (Tech Provider): code → business token; POST /{waba-id}/subscribed_apps;
//     POST /{phone-number-id}/register {messaging_product: whatsapp, pin} within 14 days of the signup.
//   - Token health: GET /debug_token?input_token= with the app access token (app_id|app_secret).
//   - Conversions API for business messaging: POST /{page-id}/dataset returns (or creates) the page's dataset id.
//
// Tokens travel only in the Authorization header (the code exchange sends the app secret in the query, as Meta
// documents it; URLs are never logged and transport errors drop them). Every call with a token carries
// appsecret_proof.

// MetaGraphVersion is the Graph API version every Meta integration of owletly pins (channel, ads, catalog): the
// one pin of integrations/metaapi (D-793), whose table records each version's Graph and Marketing expiry.
const MetaGraphVersion = metaapi.GraphPin

// Webhook fields closer needs on a Page: Messenger messages, postbacks, referrals (ads, m.me links), delivery
// and read receipts, and the Page feed (comments → private replies). Instagram messaging of the linked
// professional account rides on the same Page subscription; Instagram comments need the app-level Instagram
// topic (App Dashboard, go-live step in meta.md).
var PageWebhookFields = []string{"messages", "messaging_postbacks", "messaging_referrals", "message_deliveries", "message_reads", "feed"}

// MetaApp is Owletly's Meta app: the id and secret from the server environment (OWLETLY_META_APP_ID /
// OWLETLY_META_APP_SECRET, D-1676, read once into the integrations hub), the configuration ids from connect's public
// extras or closer's settings (meta_login_config_id, whatsapp_signup_config_id), graph_api_base_url / graph_api_version.
type MetaApp struct {
	AppID            string
	AppSecret        string
	LoginConfigID    string // Facebook Login for Business configuration (Pages + Instagram)
	WhatsAppConfigID string // Embedded Signup v4 configuration
	GraphBase        string
	GraphVersion     string
}

// Ready reports whether the live flows can run (app id and secret set).
func (a MetaApp) Ready() bool {
	return strings.TrimSpace(a.AppID) != "" && strings.TrimSpace(a.AppSecret) != ""
}

// MetaToken is a token Meta issued. AccessToken is a secret: sealed by closer, never logged or returned.
type MetaToken struct {
	AccessToken string     `json:"-"`
	TokenType   string     `json:"token_type,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"` // nil = does not expire
}

// GranularScope is one permission with the assets it was granted on (debug_token granular_scopes).
type GranularScope struct {
	Scope     string   `json:"scope"`
	TargetIDs []string `json:"target_ids,omitempty"`
}

// MetaTokenInfo is what debug_token says about a token.
type MetaTokenInfo struct {
	AppID               string          `json:"app_id"`
	Type                string          `json:"type"` // USER | PAGE | SYSTEM_USER | ...
	UserID              string          `json:"user_id,omitempty"`
	Valid               bool            `json:"is_valid"`
	ExpiresAt           *time.Time      `json:"expires_at,omitempty"`             // nil = never
	DataAccessExpiresAt *time.Time      `json:"data_access_expires_at,omitempty"` // nil = none reported
	Scopes              []string        `json:"scopes,omitempty"`
	Granular            []GranularScope `json:"granular_scopes,omitempty"`
	Error               string          `json:"error,omitempty"`
}

// HasScope reports whether the token carries scope.
func (i MetaTokenInfo) HasScope(scope string) bool {
	for _, s := range i.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// Targets returns the asset ids a scope was granted on (empty = all the user's assets or not reported).
func (i MetaTokenInfo) Targets(scope string) []string {
	for _, g := range i.Granular {
		if g.Scope == scope {
			return g.TargetIDs
		}
	}
	return nil
}

// MetaInstagram is an Instagram professional account linked to a Page.
type MetaInstagram struct {
	ID       string `json:"id"`
	Username string `json:"username,omitempty"`
	Name     string `json:"name,omitempty"`
}

// MetaPage is a Facebook Page the seller granted. AccessToken is the page token (secret).
type MetaPage struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Category    string         `json:"category,omitempty"`
	Tasks       []string       `json:"tasks,omitempty"`
	AccessToken string         `json:"-"`
	Instagram   *MetaInstagram `json:"instagram,omitempty"`
}

// CanMessage reports whether the granting user may message as the page (task MESSAGING or MANAGE; no tasks
// reported = unknown, allowed).
func (p MetaPage) CanMessage() bool {
	if len(p.Tasks) == 0 {
		return true
	}
	for _, t := range p.Tasks {
		if t == "MESSAGING" || t == "MANAGE" || t == "MODERATE" {
			return true
		}
	}
	return false
}

// MetaPhone is a WhatsApp Business phone number.
type MetaPhone struct {
	ID                     string `json:"id"`
	DisplayPhoneNumber     string `json:"display_phone_number"`
	VerifiedName           string `json:"verified_name,omitempty"`
	QualityRating          string `json:"quality_rating,omitempty"`
	CodeVerificationStatus string `json:"code_verification_status,omitempty"`
	NameStatus             string `json:"name_status,omitempty"`
	Status                 string `json:"status,omitempty"`
}

// MetaGraph is the onboarding surface of the Graph API (live adapter and simulator).
type MetaGraph interface {
	// ExchangeCode trades a login code (Facebook Login for Business / Embedded Signup) for a token.
	ExchangeCode(ctx context.Context, code, redirectURI string) (MetaToken, error)
	// LongLived turns a short-lived user token into a long-lived one (about 60 days).
	LongLived(ctx context.Context, token string) (MetaToken, error)
	// DebugToken inspects a token with the app access token.
	DebugToken(ctx context.Context, token string) (MetaTokenInfo, error)
	// Me returns the token owner's id and name.
	Me(ctx context.Context, token string) (id, name string, err error)
	// Pages lists the Pages the token's user granted, with page tokens and linked Instagram accounts.
	Pages(ctx context.Context, userToken string) ([]MetaPage, error)
	SubscribePage(ctx context.Context, pageID, pageToken string, fields []string) error
	// PageSubscription returns the fields owletly's app is subscribed to on the page (nil = not subscribed).
	PageSubscription(ctx context.Context, pageID, pageToken string) ([]string, error)
	UnsubscribePage(ctx context.Context, pageID, pageToken string) error
	PhoneNumbers(ctx context.Context, wabaID, token string) ([]MetaPhone, error)
	PhoneNumber(ctx context.Context, phoneNumberID, token string) (MetaPhone, error)
	SubscribeWABA(ctx context.Context, wabaID, token string) error
	WABASubscribed(ctx context.Context, wabaID, token string) (bool, error)
	UnsubscribeWABA(ctx context.Context, wabaID, token string) error
	// RegisterPhone registers a number for the Cloud API with its two-step verification PIN (6 digits).
	RegisterPhone(ctx context.Context, phoneNumberID, token, pin string) error
	// Dataset returns (creating when missing) the Conversions API dataset of a Page or WhatsApp Business account.
	Dataset(ctx context.Context, ownerID, token string) (string, error)
}

// Errors of the connect flows (problem+json codes).
const (
	CodeMetaNotConfigured = "meta_app_not_configured"
	CodeMetaDenied        = "meta_permission_missing"
	CodeMetaBadAsset      = "meta_asset_not_granted"
	CodeMetaBadPIN        = "whatsapp_invalid_pin"
)

var (
	metaIDRe  = regexp.MustCompile(`^[0-9]{3,32}$`)
	metaPINRe = regexp.MustCompile(`^[0-9]{6}$`)
)

// ValidMetaID reports whether id looks like a Graph object id (digits). Simulator ids are digits too.
func ValidMetaID(id string) bool { return metaIDRe.MatchString(id) }

// ValidPIN reports whether pin is a 6-digit WhatsApp two-step verification PIN.
func ValidPIN(pin string) bool { return metaPINRe.MatchString(pin) }

// --- live adapter --------------------------------------------------------------------------------------------------

type metaGraphLive struct {
	app  MetaApp
	base string
	ver  string
	http *http.Client
	clk  clock.Clock
}

// NewMetaGraph builds the live onboarding adapter. cfg.BaseURL overrides the Graph base (tests).
func NewMetaGraph(app MetaApp, cfg ikit.Config) (MetaGraph, error) {
	if !app.Ready() {
		return nil, apperr.Unprocessable(CodeMetaNotConfigured, "Owletly's Meta app is not configured (set OWLETLY_META_APP_ID and OWLETLY_META_APP_SECRET in the server .env)")
	}
	g := &metaGraphLive{app: app, base: strings.TrimRight(strings.TrimSpace(app.GraphBase), "/"), ver: strings.TrimSpace(app.GraphVersion),
		http: cfg.HTTP, clk: cfg.Clock}
	if cfg.BaseURL != "" {
		g.base = strings.TrimRight(cfg.BaseURL, "/")
	}
	if g.base == "" {
		g.base = DefaultGraphBase
	}
	if g.ver == "" {
		g.ver = MetaGraphVersion
	}
	if !metaapi.ValidGraphBase(g.base) {
		return nil, ikit.NotConfigured("meta", "graph_api_base must be an https URL")
	}
	if !metaapi.ValidGraphVersion(g.ver) {
		return nil, ikit.NotConfigured("meta", "graph_api_version must look like v26.0")
	}
	if g.http == nil {
		g.http = ikit.DefaultHTTPClient()
	}
	if g.clk == nil {
		g.clk = clock.Real{}
	}
	return g, nil
}

func (g *metaGraphLive) proof(token string) string {
	m := hmac.New(sha256.New, []byte(g.app.AppSecret))
	m.Write([]byte(token))
	return hex.EncodeToString(m.Sum(nil))
}

// call sends one Graph request. token "" = no user/page token (the query carries the app credentials).
func (g *metaGraphLive) call(ctx context.Context, method, path string, q url.Values, body any, token string, out any) error {
	if q == nil {
		q = url.Values{}
	}
	if token != "" && g.app.AppSecret != "" {
		q.Set("appsecret_proof", g.proof(token))
	}
	u := g.base + "/" + g.ver + "/" + strings.TrimLeft(path, "/")
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return errors.New("meta: building the request failed")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := g.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ikit.Unavailable("meta", redactURLError(err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return ikit.Unavailable("meta", errors.New("reading the response failed"))
	}
	if resp.StatusCode >= 300 {
		return mapGraphError("meta", resp.StatusCode, b)
	}
	if out == nil || len(b) == 0 {
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return apperr.Unprocessable(CodeRejected, "meta: unreadable response")
	}
	return nil
}

type tokenResp struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   any    `json:"expires_in"`
}

func (t tokenResp) token(now time.Time) (MetaToken, error) {
	if strings.TrimSpace(t.AccessToken) == "" {
		return MetaToken{}, apperr.Unprocessable(CodeRejected, "meta: the token response carried no access token")
	}
	out := MetaToken{AccessToken: t.AccessToken, TokenType: t.TokenType}
	if secs := anyInt(t.ExpiresIn); secs > 0 {
		at := now.Add(time.Duration(secs) * time.Second).UTC()
		out.ExpiresAt = &at
	}
	return out, nil
}

func anyInt(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	}
	return 0
}

func unixPtr(v any) *time.Time {
	n := anyInt(v)
	if n <= 0 {
		return nil
	}
	t := time.Unix(n, 0).UTC()
	return &t
}

// ExchangeCode implements MetaGraph (GET /oauth/access_token). redirectURI is "" for codes from the JS SDK.
func (g *metaGraphLive) ExchangeCode(ctx context.Context, code, redirectURI string) (MetaToken, error) {
	code = strings.TrimSpace(code)
	if code == "" || len(code) > 2048 {
		return MetaToken{}, apperr.BadRequest("oauth_code_missing", "Meta did not return an authorization code")
	}
	q := url.Values{"client_id": {g.app.AppID}, "client_secret": {g.app.AppSecret}, "code": {code}}
	if redirectURI != "" {
		q.Set("redirect_uri", redirectURI)
	}
	var tr tokenResp
	if err := g.call(ctx, http.MethodGet, "oauth/access_token", q, nil, "", &tr); err != nil {
		if apperr.HasCode(err, CodeRejected) || apperr.HasCode(err, CodeAuthFailed) {
			return MetaToken{}, apperr.Unprocessable(CodeAuthFailed, "Meta refused the login code (expired or already used); connect again")
		}
		return MetaToken{}, err
	}
	return tr.token(g.clk.Now())
}

// LongLived implements MetaGraph (grant_type=fb_exchange_token).
func (g *metaGraphLive) LongLived(ctx context.Context, token string) (MetaToken, error) {
	q := url.Values{"grant_type": {"fb_exchange_token"}, "client_id": {g.app.AppID}, "client_secret": {g.app.AppSecret},
		"fb_exchange_token": {token}}
	var tr tokenResp
	if err := g.call(ctx, http.MethodGet, "oauth/access_token", q, nil, "", &tr); err != nil {
		return MetaToken{}, err
	}
	return tr.token(g.clk.Now())
}

// DebugToken implements MetaGraph (app access token = app_id|app_secret, sent as the bearer).
func (g *metaGraphLive) DebugToken(ctx context.Context, token string) (MetaTokenInfo, error) {
	var resp struct {
		Data struct {
			AppID               string `json:"app_id"`
			Type                string `json:"type"`
			UserID              string `json:"user_id"`
			IsValid             bool   `json:"is_valid"`
			ExpiresAt           any    `json:"expires_at"`
			DataAccessExpiresAt any    `json:"data_access_expires_at"`
			Scopes              []string
			GranularScopes      []struct {
				Scope     string   `json:"scope"`
				TargetIDs []string `json:"target_ids"`
			} `json:"granular_scopes"`
			Error *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"data"`
	}
	appToken := g.app.AppID + "|" + g.app.AppSecret
	// the app token is the bearer; appsecret_proof is not used with app tokens
	u := g.base + "/" + g.ver + "/debug_token?" + url.Values{"input_token": {token}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return MetaTokenInfo{}, errors.New("meta: building the request failed")
	}
	req.Header.Set("Authorization", "Bearer "+appToken)
	resp2, err := g.http.Do(req)
	if err != nil {
		return MetaTokenInfo{}, ikit.Unavailable("meta", redactURLError(err))
	}
	defer resp2.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp2.Body, 1<<20))
	if resp2.StatusCode >= 300 {
		return MetaTokenInfo{}, mapGraphError("meta", resp2.StatusCode, b)
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		return MetaTokenInfo{}, apperr.Unprocessable(CodeRejected, "meta: unreadable debug_token response")
	}
	d := resp.Data
	info := MetaTokenInfo{AppID: d.AppID, Type: d.Type, UserID: d.UserID, Valid: d.IsValid, Scopes: d.Scopes,
		ExpiresAt: unixPtr(d.ExpiresAt), DataAccessExpiresAt: unixPtr(d.DataAccessExpiresAt)}
	for _, gs := range d.GranularScopes {
		info.Granular = append(info.Granular, GranularScope{Scope: gs.Scope, TargetIDs: gs.TargetIDs})
	}
	if d.Error != nil {
		info.Error = truncateRunes(fmt.Sprintf("%d %s", d.Error.Code, d.Error.Message), 200)
	}
	if info.AppID != "" && info.AppID != g.app.AppID {
		info.Valid, info.Error = false, "the token belongs to another app"
	}
	return info, nil
}

// Me implements MetaGraph.
func (g *metaGraphLive) Me(ctx context.Context, token string) (string, string, error) {
	var me struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := g.call(ctx, http.MethodGet, "me", url.Values{"fields": {"id,name"}}, nil, token, &me); err != nil {
		return "", "", err
	}
	return me.ID, me.Name, nil
}

// Pages implements MetaGraph (GET /me/accounts, paged with the after cursor; paging.next is never followed
// because it embeds the token).
func (g *metaGraphLive) Pages(ctx context.Context, userToken string) ([]MetaPage, error) {
	var out []MetaPage
	after := ""
	for i := 0; i < 20; i++ {
		q := url.Values{"fields": {"id,name,category,tasks,access_token,instagram_business_account{id,username,name}"}, "limit": {"100"}}
		if after != "" {
			q.Set("after", after)
		}
		var resp struct {
			Data []struct {
				ID          string         `json:"id"`
				Name        string         `json:"name"`
				Category    string         `json:"category"`
				Tasks       []string       `json:"tasks"`
				AccessToken string         `json:"access_token"`
				IG          *MetaInstagram `json:"instagram_business_account"`
			} `json:"data"`
			Paging struct {
				Cursors struct {
					After string `json:"after"`
				} `json:"cursors"`
				Next string `json:"next"`
			} `json:"paging"`
		}
		if err := g.call(ctx, http.MethodGet, "me/accounts", q, nil, userToken, &resp); err != nil {
			return nil, err
		}
		for _, p := range resp.Data {
			out = append(out, MetaPage{ID: p.ID, Name: truncateRunes(p.Name, 120), Category: p.Category, Tasks: p.Tasks, AccessToken: p.AccessToken, Instagram: p.IG})
		}
		if resp.Paging.Next == "" || resp.Paging.Cursors.After == "" {
			return out, nil
		}
		after = resp.Paging.Cursors.After
	}
	return out, nil
}

type successResp struct {
	Success any `json:"success"`
}

func (s successResp) ok() bool {
	switch v := s.Success.(type) {
	case bool:
		return v
	case string:
		return v == "true"
	}
	return false
}

func checkSuccess(op string, s successResp) error {
	if !s.ok() {
		return apperr.Unprocessable(CodeRejected, "meta: "+op+" was not confirmed")
	}
	return nil
}

// SubscribePage implements MetaGraph (POST /{page-id}/subscribed_apps).
func (g *metaGraphLive) SubscribePage(ctx context.Context, pageID, pageToken string, fields []string) error {
	var r successResp
	if err := g.call(ctx, http.MethodPost, url.PathEscape(pageID)+"/subscribed_apps",
		url.Values{"subscribed_fields": {strings.Join(fields, ",")}}, nil, pageToken, &r); err != nil {
		return err
	}
	return checkSuccess("the page webhook subscription", r)
}

// PageSubscription implements MetaGraph (GET /{page-id}/subscribed_apps; owletly's entry by app id).
func (g *metaGraphLive) PageSubscription(ctx context.Context, pageID, pageToken string) ([]string, error) {
	var resp struct {
		Data []struct {
			ID               string   `json:"id"`
			SubscribedFields []string `json:"subscribed_fields"`
		} `json:"data"`
	}
	if err := g.call(ctx, http.MethodGet, url.PathEscape(pageID)+"/subscribed_apps", nil, nil, pageToken, &resp); err != nil {
		return nil, err
	}
	for _, a := range resp.Data {
		if a.ID == g.app.AppID {
			if a.SubscribedFields == nil {
				return []string{}, nil
			}
			return a.SubscribedFields, nil
		}
	}
	return nil, nil
}

// UnsubscribePage implements MetaGraph (DELETE /{page-id}/subscribed_apps).
func (g *metaGraphLive) UnsubscribePage(ctx context.Context, pageID, pageToken string) error {
	var r successResp
	if err := g.call(ctx, http.MethodDelete, url.PathEscape(pageID)+"/subscribed_apps", nil, nil, pageToken, &r); err != nil {
		return err
	}
	return checkSuccess("the page webhook removal", r)
}

const phoneFields = "id,display_phone_number,verified_name,quality_rating,code_verification_status,name_status,status"

// PhoneNumbers implements MetaGraph (GET /{waba-id}/phone_numbers).
func (g *metaGraphLive) PhoneNumbers(ctx context.Context, wabaID, token string) ([]MetaPhone, error) {
	var resp struct {
		Data []MetaPhone `json:"data"`
	}
	if err := g.call(ctx, http.MethodGet, url.PathEscape(wabaID)+"/phone_numbers", url.Values{"fields": {phoneFields}}, nil, token, &resp); err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// PhoneNumber implements MetaGraph.
func (g *metaGraphLive) PhoneNumber(ctx context.Context, phoneNumberID, token string) (MetaPhone, error) {
	var p MetaPhone
	err := g.call(ctx, http.MethodGet, url.PathEscape(phoneNumberID), url.Values{"fields": {phoneFields}}, nil, token, &p)
	return p, err
}

// SubscribeWABA implements MetaGraph (POST /{waba-id}/subscribed_apps with the business token).
func (g *metaGraphLive) SubscribeWABA(ctx context.Context, wabaID, token string) error {
	var r successResp
	if err := g.call(ctx, http.MethodPost, url.PathEscape(wabaID)+"/subscribed_apps", nil, nil, token, &r); err != nil {
		return err
	}
	return checkSuccess("the WhatsApp Business account subscription", r)
}

// WABASubscribed implements MetaGraph (GET /{waba-id}/subscribed_apps).
func (g *metaGraphLive) WABASubscribed(ctx context.Context, wabaID, token string) (bool, error) {
	var resp struct {
		Data []struct {
			API struct {
				ID string `json:"id"`
			} `json:"whatsapp_business_api_data"`
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := g.call(ctx, http.MethodGet, url.PathEscape(wabaID)+"/subscribed_apps", nil, nil, token, &resp); err != nil {
		return false, err
	}
	for _, a := range resp.Data {
		if a.API.ID == g.app.AppID || a.ID == g.app.AppID {
			return true, nil
		}
	}
	return false, nil
}

// UnsubscribeWABA implements MetaGraph (DELETE /{waba-id}/subscribed_apps).
func (g *metaGraphLive) UnsubscribeWABA(ctx context.Context, wabaID, token string) error {
	var r successResp
	if err := g.call(ctx, http.MethodDelete, url.PathEscape(wabaID)+"/subscribed_apps", nil, nil, token, &r); err != nil {
		return err
	}
	return checkSuccess("the WhatsApp Business account unsubscription", r)
}

// RegisterPhone implements MetaGraph (POST /{phone-number-id}/register).
func (g *metaGraphLive) RegisterPhone(ctx context.Context, phoneNumberID, token, pin string) error {
	if !ValidPIN(pin) {
		return apperr.Invalid("invalid PIN", apperr.Field("pin", CodeMetaBadPIN, "the two-step verification PIN has 6 digits"))
	}
	var r successResp
	if err := g.call(ctx, http.MethodPost, url.PathEscape(phoneNumberID)+"/register", nil,
		map[string]any{"messaging_product": "whatsapp", "pin": pin}, token, &r); err != nil {
		return err
	}
	return checkSuccess("the phone number registration", r)
}

// Dataset implements MetaGraph (POST /{owner-id}/dataset: returns the existing dataset or creates one).
func (g *metaGraphLive) Dataset(ctx context.Context, ownerID, token string) (string, error) {
	var r struct {
		ID string `json:"id"`
	}
	if err := g.call(ctx, http.MethodPost, url.PathEscape(ownerID)+"/dataset", nil, nil, token, &r); err != nil {
		return "", err
	}
	if !ValidMetaID(r.ID) {
		return "", apperr.Unprocessable(CodeRejected, "meta: no dataset id returned")
	}
	return r.ID, nil
}
