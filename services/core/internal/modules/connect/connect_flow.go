package connect

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// --- connect flow ------------------------------------------------------------------------------------------------

var shopifyDomainRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,60}\.myshopify\.com$`)

// shopifyShopHelp is the shop_domain field message (BUG-0698): the forms the owner may type, in a sentence.
const shopifyShopHelp = "Enter your Shopify store name (my-store), its address (my-store.myshopify.com) or your Shopify admin link " +
	"(admin.shopify.com/store/my-store). A custom domain such as shop.example.com does not work here: use the store's " +
	"myshopify.com address (Shopify admin → Settings → Domains)."

// shopifyShop turns what an owner typed into the shop's myshopify.com domain (BUG-0698, 2026-12-05): the store name
// ("my-store"), its address with or without a scheme or a path ("https://my-store.myshopify.com/admin"), or the admin
// link ("admin.shopify.com/store/my-store/products"). Only <name>.myshopify.com ever comes out (validated by
// shopifyDomainRe), so no form can point owletly at another host. ok is false for anything else.
func shopifyShop(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	host, path, _ := strings.Cut(s, "/")
	host, _, _ = strings.Cut(host, "?")
	switch host {
	case "admin.shopify.com", "www.admin.shopify.com":
		// admin.shopify.com/store/<name>[/...]
		parts := strings.Split(strings.Trim(path, "/"), "/")
		if len(parts) < 2 || parts[0] != "store" {
			return "", false
		}
		host = parts[1]
	}
	host, _, _ = strings.Cut(host, "?")
	host = strings.TrimSuffix(host, ".")
	if !strings.Contains(host, ".") {
		host += ".myshopify.com"
	}
	if !shopifyDomainRe.MatchString(host) {
		return "", false
	}
	return host, true
}

// CallbackPath is the OAuth redirect path (register <callback_base_url><CallbackPath> with every platform).
const CallbackPath = "/public/v1/connect/oauth/callback"

// normShop normalises the shop the owner names, per platform: a Shopify shop domain is case-insensitive (lower-cased
// and validated), a WooCommerce shop is an https URL (SSRF guard); every other platform's value is an account id the
// platform compares exactly (Whop business ids are case-sensitive): trimmed only.
func (s *service) normShop(ctx context.Context, platform, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	switch platform {
	case commerce.PlatformShopify:
		if raw == "" {
			if s.d.Integr.Simulated() {
				return "", nil
			}
			return "", apperr.Invalid("shop required", apperr.Field("shop_domain", "required", shopifyShopHelp))
		}
		shop, ok := shopifyShop(raw)
		if !ok {
			return "", apperr.Invalid("invalid shop", apperr.Field("shop_domain", "invalid", shopifyShopHelp))
		}
		return shop, nil
	case commerce.PlatformWooCommerce:
		if raw == "" && s.d.Integr.Simulated() {
			return "", nil
		}
		// BUG-0699 (2026-12-05): http and private / internal shop addresses are a development exception only
		// (simulator AND OWLETLY_ENV dev / test, like the other D-831 exceptions); a simulator-mode staging deployment
		// (OWLETLY_ENV=prod) keeps the https and public-address rules for the start request too.
		u, err := commerce.ValidateMerchantURL(ctx, raw, commerce.URLPolicy{AllowInsecure: s.devExceptions()})
		if err != nil {
			return "", err
		}
		return u.String(), nil
	}
	if len(raw) > 200 || strings.ContainsAny(raw, " \t\r\n") {
		return "", apperr.Invalid("invalid shop", apperr.Field("shop_domain", "invalid", "an account id of at most 200 characters, without spaces"))
	}
	return raw, nil
}

func (s *service) returnURL(cfg Settings, path string) (string, error) {
	base := strings.TrimRight(cfg.ConsoleURL, "/")
	path = strings.TrimSpace(path)
	if path == "" {
		return base, nil
	}
	// a path on the console only: never another origin (open redirect)
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\\\r\n") || len(path) > 200 {
		return "", apperr.Invalid("invalid return path", apperr.Field("return_path", "invalid", "a console path such as /apps"))
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", apperr.Internal(err)
	}
	return u.Scheme + "://" + u.Host + path, nil
}

// Start begins a connection: it stores the (hashed) state and the sealed PKCE verifier and returns the consent URL.
func (s *service) Start(ctx context.Context, tid uuid.UUID, in StartInput, actor string) (StartResult, error) {
	return s.start(ctx, tid, in, actor, nil)
}

// start runs Start; re (reconnect.go) renews that connection's credentials instead of creating a connection: its
// shop, account and platform settings are reused and the state remembers the connection.
func (s *service) start(ctx context.Context, tid uuid.UUID, in StartInput, actor string, re *Connection) (StartResult, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return StartResult{}, err
	}
	in.Platform = strings.ToLower(strings.TrimSpace(in.Platform))
	prof, err := profileOf(in.Platform)
	if err != nil {
		return StartResult{}, err
	}
	if !s.platformEnabled(ctx, tid, prof.Platform) {
		return StartResult{}, apperr.Unavailable("platform_disabled", prof.Name+" is switched off by operations").WithMeta("platform", prof.Platform)
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return StartResult{}, err
	}
	var shop string
	switch {
	case re != nil && strings.TrimSpace(in.ShopDomain) != "" && re.moveAllowed(s.now()):
		// an account move an operator allowed (P2n, NEW-35): the owner names the other shop
		if shop, err = s.normShop(ctx, prof.Platform, in.ShopDomain); err != nil {
			return StartResult{}, err
		}
	case re != nil:
		shop = re.ShopDomain // already normalised when the connection was made
	default:
		if shop, err = s.normShop(ctx, prof.Platform, in.ShopDomain); err != nil {
			return StartResult{}, err
		}
	}
	ret, err := s.returnURL(cfg, in.ReturnPath)
	if err != nil {
		return StartResult{}, err
	}
	var initial json.RawMessage
	if in.Settings != nil {
		if _, err := in.Settings.apply(defaultConnSettings(prof, cfg.DefaultBuffer), prof); err != nil {
			return StartResult{}, err
		}
		initial, _ = json.Marshal(in.Settings)
	}
	app := commerce.AppCredentials{}
	if !s.d.Integr.Simulated() {
		var ok bool
		if app, ok, err = s.appCreds(ctx, prof.Platform); err != nil {
			return StartResult{}, err
		} else if !ok {
			return StartResult{}, apperr.Unprocessable("live_gate_pending", prof.Name+" is not available yet: "+prof.LiveGate).WithMeta("platform", prof.Platform)
		}
	}
	acfg := commerce.Config{App: app, ShopDomain: shop, Region: in.Region}
	if in.Settings != nil && in.Settings.Platform != nil { // validated above (apply)
		acfg.Settings = *in.Settings.Platform
		if r := (ConnSettings{Platform: acfg.Settings}).region(prof); r != "" {
			acfg.Region = r
		}
	}
	if re != nil && len(re.Settings.Platform) > 0 { // a reconnect keeps the connection's platform settings
		acfg.Settings = map[string]string{}
		for k, v := range re.Settings.Platform {
			acfg.Settings[k] = v
		}
		acfg.Region = re.Settings.region(prof)
	}
	auth, err := s.d.Integr.CommerceAuthorizer(prof.Platform, acfg)
	if err != nil {
		return StartResult{}, err
	}
	state, err := commerce.NewState()
	if err != nil {
		return StartResult{}, apperr.Internal(err)
	}
	var verifier, challenge string
	if prof.Auth == commerce.AuthOAuth2PKCE {
		if verifier, challenge, err = commerce.NewPKCE(); err != nil {
			return StartResult{}, apperr.Internal(err)
		}
	}
	redirect := strings.TrimRight(cfg.CallbackBaseURL, "/") + CallbackPath
	currency := ""
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if p, err := ws.Profile(ctx, tid); err == nil {
			currency = p.Currency
		}
	}
	areq := commerce.AuthRequest{State: state, RedirectURI: redirect, Scopes: prof.Scopes, CodeChallenge: challenge,
		ShopDomain: shop, Region: acfg.Region, UserRef: state, Currency: currency}
	if re != nil {
		areq.Account = re.ExternalAccountID
	}
	authURL, err := auth.AuthorizeURL(areq)
	if err != nil {
		return StartResult{}, apperr.Unprocessable("authorize_failed", err.Error())
	}
	now := s.now()
	bind, bindHash, err := newBindCookie(state, redirect, stateTTL) // consent binding (consent.go)
	if err != nil {
		return StartResult{}, apperr.Internal(err)
	}
	row := stateRow{ID: ids.New(), Platform: prof.Platform, RedirectURI: redirect, ReturnURL: ret, ShopDomain: shop,
		DisplayName: cleanText(in.DisplayName, 120), Settings: initial, CreatedBy: actor, ExpiresAt: now.Add(stateTTL), BindHash: bindHash}
	action := "connect.connection.started"
	if re != nil {
		row.ReconnectID, row.DisplayName, row.Settings = &re.ID, "", nil
		action = "connect.connection.reconnect_started"
	}
	if verifier != "" {
		if row.SealedVerifier, err = s.d.Vault.SealString(tid, "connect:pkce:"+row.ID.String(), verifier); err != nil {
			return StartResult{}, apperr.Internal(err)
		}
	}
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if err := expirePending(ctx, tx, now.Add(-confirmWindow)); err != nil { // forget unanswered grants
			return err
		}
		if err := insertState(ctx, tx, tid, hashState(state), row, now); err != nil {
			return err
		}
		after := map[string]any{"platform": prof.Platform, "shop_domain": shop, "mode": s.mode()}
		if re != nil {
			after["connection_id"] = re.ID
		}
		return s.audit(ctx, tx, action, "connect.oauth_state", row.ID.String(), nil, after)
	}); err != nil {
		return StartResult{}, err
	}
	out := StartResult{AuthorizeURL: authURL, ExpiresAt: row.ExpiresAt, Mode: s.mode(), Platform: prof.Platform, bind: bind}
	if re != nil {
		out.ConnectionID, out.Reconnect = &re.ID, true
	}
	return out, nil
}

func cleanText(s string, n int) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if len(s) <= n {
		return s
	}
	for n > 0 && !isRuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// withQuery appends query parameters to a URL.
func withQuery(raw string, kv ...string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	for i := 0; i+1 < len(kv); i += 2 {
		q.Set(kv[i], kv[i+1])
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// Callback completes a consent round trip (public route): it returns where to send the browser. Errors after the
// state was resolved are turned into a redirect with ?connect=error&code=… (never a page that leaks detail).
// kind is "redirect" (the browser, bind = the value of its binding cookie, "" when absent) or "key_post"
// (WooCommerce posting keys server-to-server). Consent binding: see consent.go.
func (s *service) Callback(ctx context.Context, q url.Values, body []byte, kind, bind string) (string, error) {
	return s.callback(ctx, q, body, kind, bind, nil)
}

// callback is Callback; seen, when set, is called with the state row once it is resolved (the HTTP handler takes the
// binding cookie's attributes from its redirect URI, consent.go expireBindCookie).
func (s *service) callback(ctx context.Context, q url.Values, body []byte, kind, bind string, seen func(stateRow)) (string, error) {
	state := q.Get("state")
	if state == "" && len(body) > 0 { // key-grant platforms POST {user_id: <state>, ...}
		var b struct {
			UserID any `json:"user_id"`
		}
		if json.Unmarshal(body, &b) == nil && b.UserID != nil {
			state = fmt.Sprint(b.UserID)
		}
	}
	if state == "" || len(state) > 200 {
		return "", apperr.BadRequest("invalid_state", "missing state")
	}
	hash := hashState(state)
	var tid uuid.UUID
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		tid, err = routeState(ctx, tx, hash)
		return err
	}); err != nil {
		return "", err
	}
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return "", err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return "", err
	}
	ctx = audit.WithActor(ctx, audit.Actor{Type: "user", Name: "connect callback"})
	var st stateRow
	now := s.now()
	// returning: the browser comes back after WooCommerce posted the keys (a grant is pending). The first return
	// settles it (a confirmation token is recorded either way); any later one is refused.
	returning, confirmTok := false, ""
	// claim the state (single use) before any network call
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if st, err = stateByHash(ctx, tx, hash); err != nil {
			return err
		}
		if seen != nil {
			seen(st)
		}
		if st.UsedAt != nil {
			if kind == "redirect" && st.ConnectionID == nil && st.SealedPending != "" && st.ConfirmHash == "" {
				if st.PendingAt == nil || now.After(st.PendingAt.Add(confirmWindow)) {
					return apperr.BadRequest("state_expired", "the connect request expired; start again")
				}
				returning = true
				var digest string
				if confirmTok, digest, err = newConfirmToken(); err != nil {
					return err
				}
				return setConfirm(ctx, tx, st.ID, digest)
			}
			return apperr.Conflict("state_used", "this connect request was already used")
		}
		if now.After(st.ExpiresAt) {
			return apperr.BadRequest("state_expired", "the connect request expired; start again")
		}
		return useState(ctx, tx, st.ID, nil, now)
	}); err != nil {
		if apperr.HasCode(err, "state_used") && st.ConnectionID != nil { // a browser refresh after success
			outcome := "connected"
			if st.ReconnectID != nil {
				outcome = "reconnected"
			}
			return withQuery(orDefault(st.ReturnURL, cfg.ConsoleURL), "connect", outcome, "platform", st.Platform,
				"connection", st.ConnectionID.String()), nil
		}
		return "", err
	}
	back := orDefault(st.ReturnURL, cfg.ConsoleURL)
	// fail: the browser goes back to the console with the error code; WooCommerce's key POST gets the error itself
	// (WooCommerce then shows it to the shop owner and does not send the browser back)
	fail := func(code string) (string, error) {
		if kind == "key_post" {
			return "", apperr.Unprocessable(code, "the connection could not be completed ("+code+")")
		}
		kv := []string{"connect", "error", "platform", st.Platform, "code", code}
		if st.ReconnectID != nil {
			kv = append(kv, "connection", st.ReconnectID.String())
		}
		return withQuery(back, kv...), nil
	}
	prof, err := profileOf(st.Platform)
	if err != nil {
		return fail("unknown_platform")
	}
	shopCode := needsShopCode(prof, st, cfg) // P2k: a WooCommerce connection is confirmed with the code placed in the shop
	confirmURL := func(tok string) string {
		kv := []string{"connect", "confirm", "platform", st.Platform, "confirm", tok}
		if st.ReconnectID != nil {
			kv = append(kv, "connection", st.ReconnectID.String())
		}
		if shopCode {
			kv = append(kv, "verify", "1")
		}
		return withQuery(back, kv...)
	}
	var g commerce.Grant
	if returning {
		if !st.bound(bind) || st.verificationRequired() { // another browser, or the shop code is still owed: the starter confirms in the console
			shopCode = shopCode || st.verificationRequired()
			return confirmURL(confirmTok), nil
		}
		if g, err = s.openPending(tid, st); err != nil {
			return fail("state_invalid")
		}
	} else {
		if e := q.Get("error"); e != "" {
			return fail(cleanCode(e))
		}
		verifier := ""
		if st.SealedVerifier != "" {
			if verifier, err = s.d.Vault.OpenString(tid, "connect:pkce:"+st.ID.String(), st.SealedVerifier); err != nil {
				return fail("state_invalid")
			}
		}
		app := commerce.AppCredentials{}
		if !s.d.Integr.Simulated() {
			app, _, _ = s.appCreds(ctx, prof.Platform)
		}
		acfg := commerce.Config{App: app, ShopDomain: st.ShopDomain}
		if len(st.Settings) > 2 { // the platform settings chosen at Start (Amazon region, Daraz country, ...)
			var p SettingsPatch
			if json.Unmarshal(st.Settings, &p) == nil && p.Platform != nil {
				acfg.Settings = *p.Platform
				acfg.Region = (ConnSettings{Platform: acfg.Settings}).region(prof)
			}
		}
		auth, err := s.d.Integr.CommerceAuthorizer(prof.Platform, acfg)
		if err != nil {
			return fail("not_configured")
		}
		shop := q.Get("shop")
		if shop == "" {
			shop = st.ShopDomain
		}
		if g, err = auth.Exchange(ctx, commerce.Callback{Code: q.Get("code"), State: state, ShopDomain: shop, Verifier: verifier,
			RedirectURI: st.RedirectURI, Query: q, Body: body, ReceivedAt: now, CallbackKind: kind}); err != nil {
			s.d.Log.Warn("connect: code exchange failed", "platform", prof.Platform, "code", apperr.From(err).Code)
			return fail(cleanCode(apperr.From(err).Code))
		}
		if kind == "key_post" || !st.bound(bind) || shopCode {
			// not the starting browser (or no browser at all): the grant waits sealed for the browser's return
			// (key_post) or for the starter's confirmation in the console; a WooCommerce grant always waits for the
			// starter to type the code owletly places in the shop with the received keys (P2k)
			tok, err := s.parkForConfirmation(ctx, tid, st, g, kind != "key_post")
			if err != nil {
				return fail(cleanCode(apperr.From(err).Code))
			}
			if shopCode {
				if err := s.placeShopCode(ctx, tid, prof, st, g, cfg); err != nil {
					return fail(cleanCode(apperr.From(err).Code))
				}
			}
			if kind == "key_post" {
				return "", nil
			}
			return confirmURL(tok), nil
		}
	}
	c, outcome, err := s.completeGrant(ctx, tid, prof, st, g)
	if err != nil {
		s.d.Log.Warn("connect: connection not completed", "platform", prof.Platform, "code", apperr.From(err).Code)
		if returning {
			_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return dropPending(ctx, tx, st.ID) })
		}
		return fail(cleanCode(apperr.From(err).Code))
	}
	return withQuery(back, "connect", outcome, "platform", prof.Platform, "connection", c.ID.String()), nil
}

func cleanCode(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' {
			out = append(out, r)
		}
		if len(out) >= 40 {
			break
		}
	}
	if len(out) == 0 {
		return "error"
	}
	return string(out)
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

// createConnection stores a new connection from a grant (sealed credentials, clearing account, first syncs).
func (s *service) createConnection(ctx context.Context, tid uuid.UUID, prof commerce.Profile, st stateRow, g commerce.Grant, kind string) (Connection, error) {
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return Connection{}, err
	}
	now := s.now()
	c := Connection{ID: ids.New(), Platform: prof.Platform, Mode: s.mode(), Status: StatusActive, ExternalAccountID: g.AccountID,
		ExternalAccountName: cleanText(g.AccountName, 200), ShopDomain: orDefault(g.ShopDomain, st.ShopDomain), Capabilities: prof.Capabilities.Strings(),
		Settings: defaultConnSettings(prof, cfg.DefaultBuffer), APIVersion: prof.APIVersion, ConnectedBy: st.CreatedBy, ConnectedAt: now,
		CredentialKind: kind}
	if app, ok, _ := s.appCreds(ctx, prof.Platform); ok && app.APIVersion != "" {
		c.APIVersion = app.APIVersion
	}
	if len(st.Settings) > 2 {
		var p SettingsPatch
		if err := json.Unmarshal(st.Settings, &p); err == nil {
			if ns, err := p.apply(c.Settings, prof); err == nil {
				c.Settings = ns
			}
		}
	}
	// the account itself (name, currency) from the platform
	if p, err := s.d.Integr.Commerce(prof.Platform, s.commerceConfig(ctx, c, g)); err == nil {
		if acct, err := p.Account(ctx); err == nil {
			if c.ExternalAccountID == "" {
				c.ExternalAccountID = acct.ExternalID
			}
			c.ExternalAccountName = orDefault(c.ExternalAccountName, acct.Name)
			c.ShopDomain = orDefault(c.ShopDomain, acct.Domain)
			c.Currency = strings.ToUpper(acct.Currency)
		}
	}
	if c.ExternalAccountID == "" {
		return Connection{}, apperr.Unprocessable("account_unknown", "the platform did not identify the account")
	}
	c.DisplayName = orDefault(st.DisplayName, orDefault(c.ExternalAccountName, prof.Name))
	// the same account connected before and disconnected: its connection comes back (revive.go), never a second one
	if prev, err := s.disconnectedPredecessor(ctx, tid, c); err != nil {
		return Connection{}, err
	} else if prev != nil {
		return s.reviveConnection(ctx, tid, prof, st, g, kind, *prev, c)
	}
	cr, err := s.sealGrant(tid, c.ID, g)
	if err != nil {
		return Connection{}, err
	}
	metaHash := s.metaUserHashOf(ctx, prof.Platform, g) // meta_catalog: matched to that person's deletion requests
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		if err := insertConn(tctx, tx, tid, &c); err != nil {
			return err
		}
		if err := setMetaUserHash(tctx, tx, c.ID, metaHash); err != nil {
			return err
		}
		if err := upsertCred(tctx, tx, tid, cr, now); err != nil {
			return err
		}
		if err := useState(tctx, tx, st.ID, &c.ID, now); err != nil {
			return err
		}
		if code, err := s.ensureClearing(tctx, tid, c); err == nil && code != "" {
			c.ClearingAccountCode = code
			if _, err := tx.Exec(tctx, `UPDATE connect.connections SET clearing_account_code=$2 WHERE id=$1`, c.ID, code); err != nil {
				return err
			}
		} else if err != nil {
			s.d.Log.Info("connect: clearing account not created yet (books unavailable)", "connection", c.ID, "code", apperr.From(err).Code)
		}
		if err := s.publish(tctx, tx, tid, contracts.EventConnectConnected, c.ID.String(), contracts.ConnectionEvent{ConnectionID: c.ID,
			Platform: c.Platform, Mode: c.Mode, Status: c.Status, DisplayName: c.DisplayName, OccurredAt: now}); err != nil {
			return err
		}
		if err := s.audit(tctx, tx, "connect.connection.connected", "connect.connection", c.ID.String(), nil,
			map[string]any{"platform": c.Platform, "mode": c.Mode, "account": c.ExternalAccountID, "token_hint": cr.TokenHint}); err != nil {
			return err
		}
		return s.enqueueInitialSync(tctx, tx, tid, c)
	})
	if err != nil {
		return Connection{}, err
	}
	return c, nil
}

func (s *service) enqueueInitialSync(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c Connection) error {
	caps := commerce.Capabilities{}
	for _, x := range c.Capabilities {
		caps = append(caps, commerce.Capability(x))
	}
	if caps.Has(commerce.CapCatalogRead) && c.Settings.Sync.Catalog {
		if err := s.enqueue(ctx, tx, tid, JobPullCatalog, connJob{ConnectionID: c.ID, Trigger: TriggerConnect}, "connect:catalog:"+c.ID.String(), time.Time{}); err != nil {
			return err
		}
	}
	if caps.Has(commerce.CapOrdersRead) && c.Settings.Sync.Orders {
		if err := s.enqueue(ctx, tx, tid, JobPullOrders, connJob{ConnectionID: c.ID, Trigger: TriggerConnect}, "connect:orders:"+c.ID.String(), time.Time{}); err != nil {
			return err
		}
	}
	return nil
}

// ensureClearing creates the connection's clearing account (1158.<id>) under "Marketplace & platform clearing".
func (s *service) ensureClearing(ctx context.Context, tid uuid.UUID, c Connection) (string, error) {
	led, err := ports.Get[contracts.Ledger](s.d.Ports)
	if err != nil {
		return "", err
	}
	if _, err := led.EnsureAccount(ctx, tid, contracts.AccountSpec{Code: "1158", Name: "Marketplace & platform clearing",
		Type: contracts.AccountAsset, Subtype: "platform_clearing", Reconcilable: true}); err != nil {
		return "", err
	}
	prof, _ := commerce.ProfileOf(c.Platform)
	name := cleanText(prof.Name+" clearing — "+orDefault(c.DisplayName, c.ExternalAccountName), 200)
	a, err := led.EnsureAccount(ctx, tid, contracts.AccountSpec{Code: clearingCode(c.ID), Name: name, Type: contracts.AccountAsset,
		Subtype: "platform_clearing", ParentCode: "1158", Reconcilable: true})
	if err != nil {
		return "", err
	}
	return a.Code, nil
}
