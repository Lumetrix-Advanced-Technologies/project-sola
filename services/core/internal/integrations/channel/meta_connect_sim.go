// Owned by module closer. Consumers must not edit; request changes from the owner.

package channel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// The Meta connect simulator (ADR-0012): plays Facebook Login for Business and WhatsApp Embedded Signup for dev and
// e2e without Meta. Every workspace has a deterministic simulated Meta world (two Pages, one with a linked Instagram
// professional account, and one WhatsApp Business account with two numbers) derived from a seed (the tenant id),
// so reconnecting finds the same ids and two workspaces never share one.
//
// The simulator is stateless for the consent round trip: the TEST consent page (closer) mints a code that encodes
// what the owner picked (SimMetaCode); closer stores its hash with the session and checks it before the exchange,
// and the tokens the exchange returns encode the same grant, so any process can serve any step. Webhook
// subscriptions and revocations are remembered per process (a restart forgets them; closer's periodic check
// resubscribes).

// SimulatorAppID and SimulatorAppSecret are the simulated owletly Meta app. In simulator mode closer verifies
// X-Hub-Signature-256 with SimulatorAppSecret while the environment holds no OWLETLY_META_APP_SECRET (never in live mode).
const (
	SimulatorAppID     = "1000000000000001"
	SimulatorAppSecret = "owletly-simulator-meta-app-secret"
)

// MetaSimPage is a simulated Page.
type MetaSimPage struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Category  string         `json:"category"`
	Instagram *MetaInstagram `json:"instagram,omitempty"`
}

// MetaSimNumber is a simulated WhatsApp Business number.
type MetaSimNumber struct {
	BusinessID    string `json:"business_id"`
	WABAID        string `json:"waba_id"`
	PhoneNumberID string `json:"phone_number_id"`
	Display       string `json:"display_phone_number"`
	VerifiedName  string `json:"verified_name"`
}

// MetaSimWorld is one workspace's simulated Meta assets.
type MetaSimWorld struct {
	Pages   []MetaSimPage   `json:"pages"`
	Numbers []MetaSimNumber `json:"numbers"`
}

func simDigits(seed, salt string, n int) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(salt + "|" + seed))
	s := fmt.Sprintf("%020d", h.Sum64())
	return s[len(s)-n:]
}

var simSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

// SimulatedMetaWorld returns the simulated assets of a workspace (seed: the tenant id; shop: its name).
func SimulatedMetaWorld(seed, shop string) MetaSimWorld {
	shop = strings.TrimSpace(shop)
	if shop == "" {
		shop = "Your shop"
	}
	d := simDigits(seed, "meta", 12)
	slug := strings.Trim(simSlugRe.ReplaceAllString(strings.ToLower(shop), "."), ".")
	if slug == "" {
		slug = "shop"
	}
	tail := simDigits(seed, "wa", 6)
	return MetaSimWorld{
		Pages: []MetaSimPage{
			{ID: "10" + d, Name: shop + " (TEST page)", Category: "Clothing store",
				Instagram: &MetaInstagram{ID: "1784" + d, Username: truncateRunes(slug, 24) + ".test", Name: shop + " (TEST Instagram)"}},
			{ID: "11" + d, Name: shop + " Outlet (TEST page)", Category: "Shopping & retail"},
		},
		Numbers: []MetaSimNumber{
			{BusinessID: "40" + d, WABAID: "30" + d, PhoneNumberID: "20" + d, Display: "+880 1711-" + tail, VerifiedName: shop + " (TEST)"},
			{BusinessID: "40" + d, WABAID: "30" + d, PhoneNumberID: "21" + d, Display: "+880 1811-" + tail, VerifiedName: shop + " Outlet (TEST)"},
		},
	}
}

// Page finds a simulated page.
func (w MetaSimWorld) Page(id string) (MetaSimPage, bool) {
	for _, p := range w.Pages {
		if p.ID == id {
			return p, true
		}
	}
	return MetaSimPage{}, false
}

// Number finds a simulated number by phone number id.
func (w MetaSimWorld) Number(id string) (MetaSimNumber, bool) {
	for _, n := range w.Numbers {
		if n.PhoneNumberID == id {
			return n, true
		}
	}
	return MetaSimNumber{}, false
}

// MetaSimGrant is what the owner allowed on the TEST consent page (encoded into codes and tokens; no secrets).
type MetaSimGrant struct {
	Kind      string   `json:"k"` // facebook | whatsapp
	Seed      string   `json:"s"`
	Shop      string   `json:"n"`
	Pages     []string `json:"p,omitempty"`
	Instagram []string `json:"i,omitempty"`
	WABA      string   `json:"w,omitempty"`
	Phone     string   `json:"ph,omitempty"`
	Nonce     string   `json:"x"`
}

const (
	simCodePrefix  = "SIMCODE."
	simUserPrefix  = "SIMUSER."
	simLongPrefix  = "SIMLONG."
	simBizPrefix   = "SIMBIZ."
	simPagePrefix  = "SIMPAGE."
	simPrefixBytes = 4096
)

func encodeSimGrant(prefix string, g MetaSimGrant) string {
	b, _ := json.Marshal(g)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

func decodeSimGrant(prefix, s string) (MetaSimGrant, bool) {
	var g MetaSimGrant
	if !strings.HasPrefix(s, prefix) || len(s) > simPrefixBytes {
		return g, false
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(s, prefix))
	if err != nil || json.Unmarshal(b, &g) != nil || g.Seed == "" || (g.Kind != "facebook" && g.Kind != "whatsapp") {
		return g, false
	}
	return g, true
}

// SimMetaCode is the code the TEST consent page hands back (like Meta's login code).
func SimMetaCode(g MetaSimGrant) string { return encodeSimGrant(simCodePrefix, g) }

// MetaSimulator implements MetaGraph without Meta. It also records calls (tests) and can be told to fail.
type MetaSimulator struct {
	clk clock.Clock

	mu         sync.Mutex
	pageSubs   map[string][]string
	wabaSubs   map[string]bool
	registered map[string]string // phone number id → PIN
	revoked    map[string]bool   // token nonce → revoked
	revokedAll bool              // the seller removed the app (RevokeEverything)
	failures   ikit.Failures
	calls      []string
}

// NewMetaSimulator builds the simulator.
func NewMetaSimulator(clk clock.Clock) *MetaSimulator {
	if clk == nil {
		clk = clock.Real{}
	}
	return &MetaSimulator{clk: clk, pageSubs: map[string][]string{}, wabaSubs: map[string]bool{}, registered: map[string]string{},
		revoked: map[string]bool{}, failures: map[string]error{}}
}

var _ MetaGraph = (*MetaSimulator)(nil)

// FailWith makes op fail until cleared with nil. Ops: exchange, long_lived, debug_token, pages, subscribe_page,
// page_subscription, unsubscribe_page, phone_numbers, phone_number, subscribe_waba, waba_subscription, unsubscribe_waba, register,
// dataset, me.
func (s *MetaSimulator) FailWith(op string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures.Set(op, err)
}

// Calls returns "op:object" for every call (tests).
func (s *MetaSimulator) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

// Registered returns the PIN a number was registered with ("" = not registered).
func (s *MetaSimulator) Registered(phoneNumberID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.registered[phoneNumberID]
}

// RevokeEverything invalidates every simulated token (the seller removed owletly in Meta); Restore undoes it.
func (s *MetaSimulator) RevokeEverything() {
	s.mu.Lock()
	s.revokedAll = true
	s.mu.Unlock()
}

// Restore makes tokens valid again (tests: the seller re-granted the app).
func (s *MetaSimulator) Restore() {
	s.mu.Lock()
	s.revokedAll, s.revoked = false, map[string]bool{}
	s.mu.Unlock()
}

// DropSubscriptions forgets every webhook subscription (tests: Meta lost them, or a restart).
func (s *MetaSimulator) DropSubscriptions() {
	s.mu.Lock()
	s.pageSubs, s.wabaSubs = map[string][]string{}, map[string]bool{}
	s.mu.Unlock()
}

// Subscribed reports the fields a page is subscribed to (nil = none).
func (s *MetaSimulator) Subscribed(pageID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.pageSubs[pageID]...)
}

// WABASubscription reports whether owletly's app is subscribed to a WABA.
func (s *MetaSimulator) WABASubscription(wabaID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wabaSubs[wabaID]
}

func (s *MetaSimulator) begin(op, obj string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, op+":"+obj)
	return s.failures[op]
}

func simNonce(token string) string {
	for _, p := range []string{simUserPrefix, simLongPrefix, simBizPrefix} {
		if g, ok := decodeSimGrant(p, token); ok {
			return g.Nonce
		}
	}
	if strings.HasPrefix(token, simPagePrefix) {
		parts := strings.Split(token, ".")
		if len(parts) == 3 {
			return parts[2]
		}
	}
	return ""
}

func (s *MetaSimulator) grantOf(token string) (MetaSimGrant, error) {
	for _, p := range []string{simUserPrefix, simLongPrefix, simBizPrefix} {
		if g, ok := decodeSimGrant(p, token); ok {
			s.mu.Lock()
			revoked := s.revoked[g.Nonce] || s.revokedAll
			s.mu.Unlock()
			if revoked {
				return g, simUnauthorized()
			}
			return g, nil
		}
	}
	return MetaSimGrant{}, simUnauthorized()
}

func simUnauthorized() error {
	return apperr.Unprocessable(CodeAuthFailed, "meta (simulated): Error validating access token: the session has been invalidated (code 190)").
		WithMeta("graph_code", 190)
}

// pageToken returns the simulated page token of a page in a grant.
func simPageToken(pageID string, g MetaSimGrant) string {
	return simPagePrefix + pageID + "." + g.Nonce
}

func (s *MetaSimulator) checkPageToken(pageID, token string) error {
	if !strings.HasPrefix(token, simPagePrefix+pageID+".") {
		return simUnauthorized()
	}
	s.mu.Lock()
	revoked := s.revoked[simNonce(token)] || s.revokedAll
	s.mu.Unlock()
	if revoked {
		return simUnauthorized()
	}
	return nil
}

// ExchangeCode implements MetaGraph: a SIMCODE becomes a short-lived user token (facebook) or a business token
// (whatsapp, no expiry).
func (s *MetaSimulator) ExchangeCode(_ context.Context, code, _ string) (MetaToken, error) {
	if err := s.begin("exchange", ""); err != nil {
		return MetaToken{}, err
	}
	g, ok := decodeSimGrant(simCodePrefix, strings.TrimSpace(code))
	if !ok {
		return MetaToken{}, apperr.Unprocessable(CodeAuthFailed, "meta (simulated): invalid or expired login code")
	}
	if g.Kind == "whatsapp" {
		return MetaToken{AccessToken: encodeSimGrant(simBizPrefix, g), TokenType: "bearer"}, nil
	}
	exp := s.clk.Now().Add(2 * time.Hour).UTC()
	return MetaToken{AccessToken: encodeSimGrant(simUserPrefix, g), TokenType: "bearer", ExpiresAt: &exp}, nil
}

// LongLived implements MetaGraph (60 days).
func (s *MetaSimulator) LongLived(_ context.Context, token string) (MetaToken, error) {
	if err := s.begin("long_lived", ""); err != nil {
		return MetaToken{}, err
	}
	g, err := s.grantOf(token)
	if err != nil {
		return MetaToken{}, err
	}
	exp := s.clk.Now().Add(60 * 24 * time.Hour).UTC()
	return MetaToken{AccessToken: encodeSimGrant(simLongPrefix, g), TokenType: "bearer", ExpiresAt: &exp}, nil
}

var simFacebookScopes = []string{"pages_show_list", "pages_manage_metadata", "pages_messaging", "pages_read_engagement",
	"instagram_basic", "instagram_manage_messages", "instagram_manage_comments", "business_management", "page_events"}

var simWhatsAppScopes = []string{"whatsapp_business_management", "whatsapp_business_messaging", "whatsapp_business_manage_events", "business_management"}

// DebugToken implements MetaGraph.
func (s *MetaSimulator) DebugToken(_ context.Context, token string) (MetaTokenInfo, error) {
	if err := s.begin("debug_token", ""); err != nil {
		return MetaTokenInfo{}, err
	}
	now := s.clk.Now().UTC()
	if strings.HasPrefix(token, simPagePrefix) {
		parts := strings.Split(token, ".")
		info := MetaTokenInfo{AppID: SimulatorAppID, Type: "PAGE", Valid: len(parts) == 3, Scopes: simFacebookScopes}
		s.mu.Lock()
		if s.revoked[simNonce(token)] || s.revokedAll {
			info.Valid, info.Error = false, "190 the session has been invalidated"
		}
		s.mu.Unlock()
		return info, nil
	}
	g, err := s.grantOf(token)
	if err != nil {
		return MetaTokenInfo{AppID: SimulatorAppID, Valid: false, Error: "190 the session has been invalidated"}, nil
	}
	if g.Kind == "whatsapp" {
		return MetaTokenInfo{AppID: SimulatorAppID, Type: "SYSTEM_USER", UserID: "51" + simDigits(g.Seed, "meta", 12), Valid: true,
			Scopes: simWhatsAppScopes, Granular: []GranularScope{{Scope: "whatsapp_business_management", TargetIDs: []string{g.WABA}},
				{Scope: "whatsapp_business_messaging", TargetIDs: []string{g.WABA}}}}, nil
	}
	info := MetaTokenInfo{AppID: SimulatorAppID, Type: "USER", UserID: "50" + simDigits(g.Seed, "meta", 12), Valid: true,
		Scopes: simFacebookScopes, Granular: []GranularScope{{Scope: "pages_show_list", TargetIDs: g.Pages},
			{Scope: "pages_messaging", TargetIDs: g.Pages}, {Scope: "instagram_manage_messages", TargetIDs: g.Instagram}}}
	exp := now.Add(2 * time.Hour)
	if strings.HasPrefix(token, simLongPrefix) {
		exp = now.Add(60 * 24 * time.Hour)
	}
	da := now.Add(90 * 24 * time.Hour)
	info.ExpiresAt, info.DataAccessExpiresAt = &exp, &da
	return info, nil
}

// Me implements MetaGraph.
func (s *MetaSimulator) Me(_ context.Context, token string) (string, string, error) {
	if err := s.begin("me", ""); err != nil {
		return "", "", err
	}
	g, err := s.grantOf(token)
	if err != nil {
		return "", "", err
	}
	if g.Kind == "whatsapp" {
		return "51" + simDigits(g.Seed, "meta", 12), g.Shop + " (TEST system user)", nil
	}
	return "50" + simDigits(g.Seed, "meta", 12), "TEST owner of " + g.Shop, nil
}

// Pages implements MetaGraph: the pages picked on the consent page (Instagram only when it was picked too).
func (s *MetaSimulator) Pages(_ context.Context, userToken string) ([]MetaPage, error) {
	if err := s.begin("pages", ""); err != nil {
		return nil, err
	}
	g, err := s.grantOf(userToken)
	if err != nil {
		return nil, err
	}
	if g.Kind != "facebook" {
		return nil, apperr.Unprocessable(CodeMetaDenied, "meta (simulated): the token has no pages_show_list permission")
	}
	w := SimulatedMetaWorld(g.Seed, g.Shop)
	var out []MetaPage
	for _, p := range w.Pages {
		if !slices.Contains(g.Pages, p.ID) {
			continue
		}
		mp := MetaPage{ID: p.ID, Name: p.Name, Category: p.Category, Tasks: []string{"MANAGE", "MESSAGING", "MODERATE", "ADVERTISE", "CREATE_CONTENT"},
			AccessToken: simPageToken(p.ID, g)}
		if p.Instagram != nil && slices.Contains(g.Instagram, p.Instagram.ID) {
			ig := *p.Instagram
			mp.Instagram = &ig
		}
		out = append(out, mp)
	}
	return out, nil
}

// SubscribePage implements MetaGraph.
func (s *MetaSimulator) SubscribePage(_ context.Context, pageID, pageToken string, fields []string) error {
	if err := s.begin("subscribe_page", pageID); err != nil {
		return err
	}
	if err := s.checkPageToken(pageID, pageToken); err != nil {
		return err
	}
	if len(fields) == 0 {
		return apperr.Unprocessable(CodeRejected, "meta (simulated): subscribed_fields is required (code 100)")
	}
	s.mu.Lock()
	s.pageSubs[pageID] = append([]string(nil), fields...)
	s.mu.Unlock()
	return nil
}

// PageSubscription implements MetaGraph.
func (s *MetaSimulator) PageSubscription(_ context.Context, pageID, pageToken string) ([]string, error) {
	if err := s.begin("page_subscription", pageID); err != nil {
		return nil, err
	}
	if err := s.checkPageToken(pageID, pageToken); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.pageSubs[pageID]
	if !ok {
		return nil, nil
	}
	return append([]string{}, f...), nil
}

// UnsubscribePage implements MetaGraph.
func (s *MetaSimulator) UnsubscribePage(_ context.Context, pageID, pageToken string) error {
	if err := s.begin("unsubscribe_page", pageID); err != nil {
		return err
	}
	if err := s.checkPageToken(pageID, pageToken); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.pageSubs, pageID)
	s.mu.Unlock()
	return nil
}

func (s *MetaSimulator) wabaGrant(wabaID, token string) (MetaSimGrant, MetaSimWorld, error) {
	g, err := s.grantOf(token)
	if err != nil {
		return g, MetaSimWorld{}, err
	}
	if g.Kind != "whatsapp" || g.WABA != wabaID {
		return g, MetaSimWorld{}, apperr.Unprocessable(CodeAuthFailed, "meta (simulated): the token has no access to this WhatsApp Business account (code 200)").
			WithMeta("graph_code", 200)
	}
	return g, SimulatedMetaWorld(g.Seed, g.Shop), nil
}

func simPhone(n MetaSimNumber, registered bool) MetaPhone {
	p := MetaPhone{ID: n.PhoneNumberID, DisplayPhoneNumber: n.Display, VerifiedName: n.VerifiedName, QualityRating: "GREEN",
		CodeVerificationStatus: "VERIFIED", NameStatus: "APPROVED", Status: "PENDING"}
	if registered {
		p.Status = "CONNECTED"
	}
	return p
}

// PhoneNumbers implements MetaGraph.
func (s *MetaSimulator) PhoneNumbers(_ context.Context, wabaID, token string) ([]MetaPhone, error) {
	if err := s.begin("phone_numbers", wabaID); err != nil {
		return nil, err
	}
	_, w, err := s.wabaGrant(wabaID, token)
	if err != nil {
		return nil, err
	}
	var out []MetaPhone
	for _, n := range w.Numbers {
		if n.WABAID == wabaID {
			out = append(out, simPhone(n, s.Registered(n.PhoneNumberID) != ""))
		}
	}
	return out, nil
}

// PhoneNumber implements MetaGraph.
func (s *MetaSimulator) PhoneNumber(_ context.Context, phoneNumberID, token string) (MetaPhone, error) {
	if err := s.begin("phone_number", phoneNumberID); err != nil {
		return MetaPhone{}, err
	}
	g, err := s.grantOf(token)
	if err != nil {
		return MetaPhone{}, err
	}
	n, ok := SimulatedMetaWorld(g.Seed, g.Shop).Number(phoneNumberID)
	if !ok || g.Kind != "whatsapp" || n.WABAID != g.WABA {
		return MetaPhone{}, apperr.Unprocessable(CodeAuthFailed, "meta (simulated): unknown phone number for this token (code 100)")
	}
	return simPhone(n, s.Registered(phoneNumberID) != ""), nil
}

// SubscribeWABA implements MetaGraph.
func (s *MetaSimulator) SubscribeWABA(_ context.Context, wabaID, token string) error {
	if err := s.begin("subscribe_waba", wabaID); err != nil {
		return err
	}
	if _, _, err := s.wabaGrant(wabaID, token); err != nil {
		return err
	}
	s.mu.Lock()
	s.wabaSubs[wabaID] = true
	s.mu.Unlock()
	return nil
}

// WABASubscribed implements MetaGraph.
func (s *MetaSimulator) WABASubscribed(_ context.Context, wabaID, token string) (bool, error) {
	if err := s.begin("waba_subscription", wabaID); err != nil {
		return false, err
	}
	if _, _, err := s.wabaGrant(wabaID, token); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wabaSubs[wabaID], nil
}

// UnsubscribeWABA implements MetaGraph.
func (s *MetaSimulator) UnsubscribeWABA(_ context.Context, wabaID, token string) error {
	if err := s.begin("unsubscribe_waba", wabaID); err != nil {
		return err
	}
	if _, _, err := s.wabaGrant(wabaID, token); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.wabaSubs, wabaID)
	s.mu.Unlock()
	return nil
}

// RegisterPhone implements MetaGraph.
func (s *MetaSimulator) RegisterPhone(ctx context.Context, phoneNumberID, token, pin string) error {
	if err := s.begin("register", phoneNumberID); err != nil {
		return err
	}
	if !ValidPIN(pin) {
		return apperr.Invalid("invalid PIN", apperr.Field("pin", CodeMetaBadPIN, "the two-step verification PIN has 6 digits"))
	}
	g, err := s.grantOf(token)
	if err != nil {
		return err
	}
	if g.Phone != phoneNumberID {
		return apperr.Unprocessable(CodeAuthFailed, "meta (simulated): the token has no access to this phone number (code 200)")
	}
	s.mu.Lock()
	s.registered[phoneNumberID] = pin
	s.mu.Unlock()
	return nil
}

// Dataset implements MetaGraph.
func (s *MetaSimulator) Dataset(_ context.Context, ownerID, token string) (string, error) {
	if err := s.begin("dataset", ownerID); err != nil {
		return "", err
	}
	if strings.HasPrefix(token, simPagePrefix) {
		if err := s.checkPageToken(ownerID, token); err != nil {
			return "", err
		}
	} else if _, err := s.grantOf(token); err != nil {
		return "", err
	}
	return "60" + simDigits(ownerID, "dataset", 13), nil
}
