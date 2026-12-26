package commerce

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
)

// --- webhooks ---------------------------------------------------------------------------------------------------

func (s *Simulator) event(a *simAccount, topic, object string) WebhookEvent {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return WebhookEvent{ID: "simevt_" + hex.EncodeToString(b), Platform: a.platform, Topic: topic, AccountID: a.id, ObjectID: object,
		OccurredAt: s.now(), Verified: true}
}

type simBody struct {
	ID         string          `json:"id"`
	Platform   string          `json:"platform"`
	AccountID  string          `json:"account_id"`
	Topic      string          `json:"topic"`
	ObjectID   string          `json:"object_id"`
	OccurredAt time.Time       `json:"occurred_at"`
	Privacy    *PrivacyRequest `json:"privacy,omitempty"`
}

// SignedWebhook builds the body and headers of a simulator webhook for ev (also used by tests to forge deliveries).
func (s *Simulator) SignedWebhook(ev WebhookEvent) ([]byte, http.Header) {
	return s.signed(ev, nil)
}

func (s *Simulator) signed(ev WebhookEvent, privacy *PrivacyRequest) ([]byte, http.Header) {
	body, _ := json.Marshal(simBody{ID: ev.ID, Platform: ev.Platform, AccountID: ev.AccountID, Topic: ev.Topic, ObjectID: ev.ObjectID,
		OccurredAt: ev.OccurredAt, Privacy: privacy})
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set(ikit.SignatureHeader, SignTimestamped(s.secret, s.now(), body))
	h.Set(SimHeaderTopic, ev.Topic)
	h.Set(SimHeaderPlatform, ev.Platform)
	h.Set(SimHeaderAccount, ev.AccountID)
	h.Set(SimHeaderEvent, ev.ID)
	return body, h
}

// sendPrivacy delivers one privacy webhook (lock NOT held).
func (s *Simulator) sendPrivacy(ev WebhookEvent, req *PrivacyRequest) {
	s.mu.Lock()
	d := s.deliver
	s.mu.Unlock()
	rec := SimDelivery{Event: ev}
	if d != nil {
		body, h := s.signed(ev, req)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := d(ctx, body, h); err != nil {
			rec.Error = err.Error()
		}
		cancel()
	}
	s.mu.Lock()
	s.deliveries = append(s.deliveries, rec)
	s.mu.Unlock()
}

// DecodePrivacy implements PrivacyDecoder for simulator privacy webhooks.
func (s *Simulator) DecodePrivacy(topic string, body []byte) (PrivacyRequest, error) {
	var b simBody
	if err := json.Unmarshal(body, &b); err != nil {
		return PrivacyRequest{}, apperrInvalid(fmt.Errorf("malformed simulator webhook"))
	}
	if b.Privacy == nil {
		return PrivacyRequest{Topic: topic}, nil
	}
	out := *b.Privacy
	out.Topic = topic
	return out, nil
}

// send delivers events (lock NOT held).
func (s *Simulator) send(evs []WebhookEvent) {
	if len(evs) == 0 {
		return
	}
	s.mu.Lock()
	d := s.deliver
	s.mu.Unlock()
	for _, ev := range evs {
		rec := SimDelivery{Event: ev}
		if d != nil {
			body, h := s.SignedWebhook(ev)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			if err := d(ctx, body, h); err != nil {
				rec.Error = err.Error()
				s.log().Warn("commerce simulator: webhook delivery failed", "topic", ev.Topic, "platform", ev.Platform, "err", err)
			}
			cancel()
		}
		s.mu.Lock()
		s.deliveries = append(s.deliveries, rec)
		if len(s.deliveries) > 500 {
			s.deliveries = s.deliveries[len(s.deliveries)-500:]
		}
		s.mu.Unlock()
	}
}

func (s *Simulator) log() interface {
	Warn(msg string, args ...any)
} {
	if s.cfg.Log != nil {
		return s.cfg.Log
	}
	return nopLog{}
}

type nopLog struct{}

func (nopLog) Warn(string, ...any) {}

// VerifyWebhook implements WebhookVerifier for simulator deliveries (X-Owletly-Signature over the raw body).
func (s *Simulator) VerifyWebhook(req WebhookRequest) (WebhookEvent, error) {
	now := req.Now
	if now.IsZero() {
		now = s.now()
	}
	secrets := append([]string{s.secret}, req.Secrets...)
	if _, err := VerifyTimestamped(req.Header.Get(ikit.SignatureHeader), req.Body, secrets, req.Tolerance, now); err != nil {
		return WebhookEvent{}, err
	}
	var b simBody
	dec := json.NewDecoder(bytes.NewReader(req.Body))
	if err := dec.Decode(&b); err != nil || b.ID == "" || b.AccountID == "" || b.Topic == "" {
		return WebhookEvent{}, apperrInvalid(fmt.Errorf("malformed simulator webhook"))
	}
	if _, ok := profiles[b.Platform]; !ok {
		return WebhookEvent{}, apperrInvalid(fmt.Errorf("unknown platform"))
	}
	return WebhookEvent{ID: b.ID, Platform: b.Platform, Topic: b.Topic, AccountID: b.AccountID, ObjectID: b.ObjectID,
		OccurredAt: b.OccurredAt, Verified: true}, nil
}

// --- authorization ----------------------------------------------------------------------------------------------

// Authorizer returns the simulator's connect flow for platform (every auth kind is simulated as a consent page
// that redirects back with a code; key-grant and API-key platforms receive their keys through Exchange).
func (s *Simulator) Authorizer(platform string) (Authorizer, error) {
	if _, ok := profiles[platform]; !ok {
		return nil, ikit.NotConfigured("commerce."+platform, "unknown platform")
	}
	return &simAuth{s: s, platform: platform}, nil
}

type simAuth struct {
	s        *Simulator
	platform string
}

// ConsentPath is where the simulator's TEST consent page is served (connect's public route), on the origin of
// the redirect URI.
const ConsentPath = "/public/v1/connect/simulator/consent"

func originOf(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid redirect URI")
	}
	return u.Scheme + "://" + u.Host, nil
}

func (a *simAuth) AuthorizeURL(req AuthRequest) (string, error) {
	prof := profiles[a.platform]
	if req.State == "" || req.RedirectURI == "" {
		return "", fmt.Errorf("state and redirect_uri are required")
	}
	if prof.Auth == AuthOAuth2PKCE && req.CodeChallenge == "" {
		return "", fmt.Errorf("%s needs PKCE", prof.Name)
	}
	origin, err := originOf(req.RedirectURI)
	if err != nil {
		return "", err
	}
	q := url.Values{"platform": {a.platform}, "state": {req.State}, "redirect_uri": {req.RedirectURI}}
	if req.CodeChallenge != "" {
		q.Set("code_challenge", req.CodeChallenge)
		q.Set("code_challenge_method", "S256")
	}
	if req.ShopDomain != "" {
		q.Set("shop", req.ShopDomain)
	}
	if req.Currency != "" {
		q.Set("currency", strings.ToUpper(req.Currency))
	}
	if req.Account != "" { // reconnect: the TEST page signs in to the same simulated account by default
		q.Set("account", req.Account)
	}
	scopes := req.Scopes
	if len(scopes) == 0 {
		scopes = prof.Scopes
	}
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	return origin + ConsentPath + "?" + q.Encode(), nil
}

func (a *simAuth) Exchange(_ context.Context, cb Callback) (Grant, error) {
	s := a.s
	s.mu.Lock()
	c, ok := s.codes[cb.Code]
	if ok {
		delete(s.codes, cb.Code) // single use
	}
	s.mu.Unlock()
	if !ok || c.platform != a.platform || s.now().After(c.expires) {
		return Grant{}, ErrUnauthorized.WithMessage("unknown, used or expired authorization code")
	}
	if c.redirect != "" && cb.RedirectURI != "" && c.redirect != cb.RedirectURI {
		return Grant{}, ErrUnauthorized.WithMessage("redirect_uri does not match the authorization request")
	}
	if c.challenge != "" && !hmac.Equal([]byte(ChallengeS256(cb.Verifier)), []byte(c.challenge)) {
		return Grant{}, ErrUnauthorized.WithMessage("PKCE verification failed")
	}
	access, refresh, exp := s.issue(a.platform, c.account, "")
	g := Grant{AccessToken: access, RefreshToken: refresh, ExpiresAt: exp, Scopes: c.scopes, AccountID: c.account,
		AccountName: c.name, ShopDomain: c.shop}
	if a.platform == PlatformMetaCatalog { // the simulated Facebook user who granted the catalog
		g.UserID = SimMetaUserID(c.account)
	}
	if profiles[a.platform].Auth == AuthKeyGrant { // WooCommerce posts consumer key + secret
		g.Extra = map[string]string{"consumer_key": "ck_" + short("ck", c.account), "consumer_secret": "cs_" + s.sig("cs", c.account)}
	}
	s.mu.Lock()
	s.account(a.platform, c.account, c.name, c.shop)
	s.mu.Unlock()
	return g, nil
}

// ListLocations plays a two-location shop (LocationLister) for the platforms whose live adapter lists locations
// (Shopify): the primary warehouse and a pickup point that does not fulfil online orders (deterministic per account,
// so a location map survives restarts). Every other platform answers ErrUnsupported, as live.
func (p *simProvider) ListLocations(_ context.Context) ([]Location, error) {
	if p.profile.Platform != PlatformShopify {
		return nil, ErrUnsupported
	}
	a, err := p.begin("list_locations", CapInventoryWrite)
	if err != nil {
		return nil, err
	}
	defer p.s.mu.Unlock() // begin returns holding the lock
	return []Location{
		{ExternalID: a.id + "-LOC-1", Name: "Main warehouse", Active: true, Primary: true, FulfillsOnlineOrders: true, City: "Dhaka", Country: "BD"},
		{ExternalID: a.id + "-LOC-2", Name: "Gulshan pickup point", Active: true, FulfillsOnlineOrders: false, City: "Dhaka", Country: "BD"},
	}, nil
}

// SimMetaUserID is the app-scoped Facebook user id of the simulated person who connected a simulated Meta catalog
// account (deterministic, 15 digits): tests and the TEST data-deletion request use it.
func SimMetaUserID(account string) string {
	return strconv.FormatUint(100000000000000+hashN("owletly:sim:fb-user", account)%899999999999999, 10)
}

func (a *simAuth) Refresh(_ context.Context, g Grant) (Grant, error) {
	s := a.s
	f := strings.Split(g.RefreshToken, ".")
	chain := ""
	switch {
	case len(f) == 6 && f[0] == "simrt" && f[1] == a.platform && hmac.Equal([]byte(f[5]), []byte(s.sig("refresh", f[1], f[2], f[3], f[4]))):
		chain = f[3]
	case len(f) == 4 && f[0] == "simrt" && f[1] == a.platform && hmac.Equal([]byte(f[3]), []byte(s.sig("refresh", f[1], f[2]))):
		// a token minted before rotation (2026-12-05): accepted, and the refresh starts a chain
	default:
		return Grant{}, ErrUnauthorized.WithMessage("invalid refresh token")
	}
	s.mu.Lock()
	acct := s.account(a.platform, f[2], "", "")
	revoked := acct.revoked
	stale := chain != "" && strconv.FormatInt(acct.rtChains[chain], 10) != f[4]
	s.mu.Unlock()
	if revoked {
		return Grant{}, ErrUnauthorized.WithMessage("the simulated app was uninstalled")
	}
	if stale { // rotated: the refresh token was already used (invalid_grant)
		return Grant{}, ErrUnauthorized.WithMessage("invalid_grant: the refresh token was already used")
	}
	access, refresh, exp := s.issue(a.platform, f[2], chain)
	out := g
	out.AccessToken, out.RefreshToken, out.ExpiresAt = access, refresh, exp
	return out, nil
}
