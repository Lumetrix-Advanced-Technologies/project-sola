package commerce

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

var epoch = time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)

func newSim(t *testing.T) (*Simulator, *clock.Fixed) {
	t.Helper()
	clk := clock.NewFixed(epoch)
	return NewSimulator(ikit.Config{Clock: clk, WebhookSecret: "test-link-secret-0123456789abcdef"}, SimOptions{}), clk
}

// connectSim runs the consent round trip for platform and returns the grant and provider.
func connectSim(t *testing.T, s *Simulator, platform string) (Grant, Provider) {
	t.Helper()
	auth, err := s.Authorizer(platform)
	if err != nil {
		t.Fatal(err)
	}
	state, _ := NewState()
	verifier, challenge, _ := NewPKCE()
	redirect := "http://localhost:5173/public/v1/connect/oauth/callback"
	u, err := auth.AuthorizeURL(AuthRequest{State: state, RedirectURI: redirect, CodeChallenge: challenge, Currency: "bdt"})
	if err != nil {
		t.Fatal(err)
	}
	pu, _ := url.Parse(u)
	if pu.Path != ConsentPath || pu.Host != "localhost:5173" {
		t.Fatalf("consent url %s", u)
	}
	view, err := s.ConsentPage(pu.Query(), "http://localhost:5173")
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	if err := RenderConsent(&sb, view, ConsentPath); err != nil || !strings.Contains(sb.String(), "TEST MODE") {
		t.Fatalf("render: %v", err)
	}
	next, err := s.Approve(ConsentDecision{View: view, Allow: true, ShopName: "Dhaka Threads <script>"})
	if err != nil {
		t.Fatal(err)
	}
	nu, _ := url.Parse(next)
	if nu.Query().Get("state") != state || nu.Query().Get("code") == "" {
		t.Fatalf("callback %s", next)
	}
	g, err := auth.Exchange(context.Background(), Callback{Code: nu.Query().Get("code"), State: state, Verifier: verifier, RedirectURI: redirect})
	if err != nil {
		t.Fatal(err)
	}
	if g.AccessToken == "" || g.AccountID == "" || !strings.HasPrefix(g.AccountID, platform+"-bdt-") {
		t.Fatalf("grant %+v", g)
	}
	// codes are single use
	if _, err := auth.Exchange(context.Background(), Callback{Code: nu.Query().Get("code"), Verifier: verifier}); !apperr.HasCode(err, "channel_unauthorized") {
		t.Fatalf("code reuse: %v", err)
	}
	p, err := s.Provider(platform, Config{Grant: g})
	if err != nil {
		t.Fatal(err)
	}
	return g, p
}

func TestProfilesDeclareEveryADRPlatform(t *testing.T) {
	want := []string{PlatformAliExpress, PlatformAmazon, PlatformDaraz, PlatformGoogleMerchant, PlatformMetaCatalog, PlatformShopify, PlatformWhop, PlatformWooCommerce}
	got := PlatformNames()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("platforms %v", got)
	}
	for _, p := range Profiles() {
		if p.Name == "" || p.Auth == "" || len(p.Capabilities) == 0 || p.APIVersion == "" || p.Docs == "" || p.LiveGate == "" {
			t.Errorf("incomplete profile %+v", p)
		}
		for _, c := range p.Capabilities {
			found := false
			for _, a := range AllCapabilities {
				found = found || a == c
			}
			if !found {
				t.Errorf("%s: unknown capability %s", p.Platform, c)
			}
		}
	}
	if !profiles[PlatformAliExpress].Has(CapSourcing) || profiles[PlatformMetaCatalog].Has(CapOrdersRead) {
		t.Fatal("ADR §3: AliExpress sources, Meta has no orders (Shops checkout ended)")
	}
}

func TestSimulatorConsentDenyAndValidation(t *testing.T) {
	s, _ := newSim(t)
	auth, _ := s.Authorizer(PlatformWhop)
	if _, err := auth.AuthorizeURL(AuthRequest{State: "abcdefghijklmnop", RedirectURI: "http://x.test/cb"}); err == nil {
		t.Fatal("whop needs PKCE")
	}
	q := url.Values{"platform": {PlatformShopify}, "state": {"abcdefghijklmnopqrst"}, "redirect_uri": {"https://evil.test/cb"}}
	if _, err := s.ConsentPage(q, "http://localhost:5173"); !apperr.HasCode(err, "invalid_redirect_uri") {
		t.Fatalf("open redirect: %v", err)
	}
	q.Set("redirect_uri", "http://localhost:5173/public/v1/connect/oauth/callback")
	q.Set("state", "short")
	if _, err := s.ConsentPage(q, "http://localhost:5173"); !apperr.HasCode(err, "invalid_state") {
		t.Fatalf("state: %v", err)
	}
	q.Set("state", "abcdefghijklmnopqrst")
	v, err := s.ConsentPage(q, "http://localhost:5173")
	if err != nil {
		t.Fatal(err)
	}
	next, _ := s.Approve(ConsentDecision{View: v, Allow: false})
	if u, _ := url.Parse(next); u.Query().Get("error") != "access_denied" || u.Query().Get("code") != "" {
		t.Fatalf("deny %s", next)
	}
}

func TestSimulatorPKCEMismatchAndTokenExpiryRefresh(t *testing.T) {
	s, clk := newSim(t)
	auth, _ := s.Authorizer(PlatformWhop)
	_, challenge, _ := NewPKCE()
	redirect := "http://localhost:5173/public/v1/connect/oauth/callback"
	u, _ := auth.AuthorizeURL(AuthRequest{State: "abcdefghijklmnopqrst", RedirectURI: redirect, CodeChallenge: challenge})
	pu, _ := url.Parse(u)
	v, err := s.ConsentPage(pu.Query(), "")
	if err != nil {
		t.Fatal(err)
	}
	next, _ := s.Approve(ConsentDecision{View: v, Allow: true})
	nu, _ := url.Parse(next)
	if _, err := auth.Exchange(context.Background(), Callback{Code: nu.Query().Get("code"), Verifier: "wrong-verifier", RedirectURI: redirect}); !apperr.HasCode(err, "channel_unauthorized") {
		t.Fatalf("PKCE mismatch accepted: %v", err)
	}
	// a full flow: whop tokens expire after an hour and refresh
	g, p := connectSim(t, s, PlatformWhop)
	if g.ExpiresAt == nil || g.RefreshToken == "" {
		t.Fatalf("whop grant %+v", g)
	}
	if _, err := p.ListOrders(context.Background(), OrderQuery{}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(2 * time.Hour)
	if !NeedsRefresh(g, clk.Now(), time.Minute) {
		t.Fatal("needs refresh")
	}
	if _, err := p.ListOrders(context.Background(), OrderQuery{}); !apperr.HasCode(err, "channel_unauthorized") {
		t.Fatalf("expired token: %v", err)
	}
	g2, err := auth.Refresh(context.Background(), g)
	if err != nil || g2.AccessToken == g.AccessToken {
		t.Fatalf("refresh %v", err)
	}
	p2, _ := s.Provider(PlatformWhop, Config{Grant: g2})
	if _, err := p2.ListOrders(context.Background(), OrderQuery{}); err != nil {
		t.Fatalf("after refresh: %v", err)
	}
	if _, err := auth.Refresh(context.Background(), Grant{RefreshToken: "simrt.whop.x.forged"}); err == nil {
		t.Fatal("forged refresh token accepted")
	}
	// a token of another platform is refused
	if pp, _ := s.Provider(PlatformShopify, Config{Grant: g2}); pp != nil {
		if _, err := pp.Account(context.Background()); err == nil {
			t.Fatal("cross-platform token accepted")
		}
	}
}

func TestSimulatorCatalogInventoryOrdersFulfillmentPayout(t *testing.T) {
	s, clk := newSim(t)
	var got []WebhookEvent
	s.SetDeliverer(func(_ context.Context, body []byte, h http.Header) error {
		ev, err := s.VerifyWebhook(WebhookRequest{Body: body, Header: h, Now: clk.Now()})
		if err != nil {
			return err
		}
		got = append(got, ev)
		return nil
	})
	ctx := context.Background()
	g, p := connectSim(t, s, PlatformDaraz)
	acct, err := p.Account(ctx)
	if err != nil || acct.ExternalID != g.AccountID || acct.Currency != "BDT" {
		t.Fatalf("account %+v %v", acct, err)
	}
	page, err := p.ListListings(ctx, ListingQuery{})
	if err != nil || len(page.Items) != 4 || page.HasMore {
		t.Fatalf("listings %d %v", len(page.Items), err)
	}
	// deterministic: the same account id seeds the same catalog
	page2, _ := p.ListListings(ctx, ListingQuery{})
	if page.Items[0].Variants[0].SKU != page2.Items[0].Variants[0].SKU {
		t.Fatal("catalog not deterministic")
	}
	// publish an owletly product
	l, err := p.UpsertListing(ctx, ListingInput{Ref: "prod-1", Title: "Owl Tee", Variants: []VariantInput{{Ref: "var-1", SKU: "OWL-TEE-M", Price: money.BDT(99000)}}})
	if err != nil || len(l.Variants) != 1 {
		t.Fatalf("upsert %v", err)
	}
	l2, _ := p.UpsertListing(ctx, ListingInput{Ref: "prod-1", Title: "Owl Tee v2", Variants: []VariantInput{{Ref: "var-1", SKU: "OWL-TEE-M", Price: money.BDT(99000)}}})
	if l2.ExternalID != l.ExternalID || l2.Variants[0].ExternalID != l.Variants[0].ExternalID {
		t.Fatal("upsert by ref is not idempotent")
	}
	vid := l.Variants[0].ExternalID
	res, err := p.SetInventory(ctx, []InventoryUpdate{{ExternalVariantID: vid, Available: 7}, {ExternalVariantID: "foreign-V-x", Available: 1}})
	if err != nil || res[0].Error != "" || !res[1].Permanent {
		t.Fatalf("inventory %+v %v", res, err)
	}
	ctl, ok := AsSimControl(p)
	if !ok {
		t.Fatal("sim control")
	}
	if n, _ := ctl.ChannelAvailable(vid); n != 7 {
		t.Fatalf("available %d", n)
	}
	if err := p.SetListingStatus(ctx, l.ExternalID, ListingPaused); err != nil {
		t.Fatal(err)
	}
	if st, _ := ctl.ListingStatus(l.ExternalID); st != ListingPaused {
		t.Fatal("paused")
	}
	_ = p.SetListingStatus(ctx, l.ExternalID, ListingActive)
	// an order arrives (webhook) and is listed since the cursor
	o, err := ctl.SimulateOrder(ctx, SimOrderSpec{Lines: []SimOrderLine{{ExternalVariantID: vid, Quantity: 2}}})
	if err != nil || o.Total.Minor != 2*99000+6000 || !o.PlatformCollected || !o.FulfilledByChannel || o.Validate() != nil {
		t.Fatalf("order %+v %v", o, err)
	}
	if !o.Customer.Masked || o.Customer.Phone != "" {
		t.Fatal("daraz has no customers.read: PII must be withheld")
	}
	if len(got) != 1 || got[0].Topic != TopicOrderCreated || got[0].ObjectID != o.ExternalID || got[0].AccountID != g.AccountID {
		t.Fatalf("webhooks %+v", got)
	}
	op, err := p.ListOrders(ctx, OrderQuery{})
	if err != nil || len(op.Items) != 1 || op.Next == "" {
		t.Fatalf("orders %+v %v", op, err)
	}
	empty, _ := p.ListOrders(ctx, OrderQuery{Cursor: op.Next})
	if len(empty.Items) != 0 || empty.Next != op.Next {
		t.Fatalf("cursor %+v", empty)
	}
	// a status change shows up after the cursor again
	if _, err := ctl.SimulateOrderStatus(ctx, o.ExternalID, OrderDelivered); err != nil {
		t.Fatal(err)
	}
	upd, _ := p.ListOrders(ctx, OrderQuery{Cursor: op.Next})
	if len(upd.Items) != 1 || upd.Items[0].Status != OrderDelivered || upd.Items[0].PaymentStatus != PaymentPaid {
		t.Fatalf("updated %+v", upd.Items)
	}
	// a cursor of another process restarts from the beginning
	if all, _ := p.ListOrders(ctx, OrderQuery{Cursor: "deadbeef:99"}); len(all.Items) != 1 {
		t.Fatal("foreign epoch cursor")
	}
	// fulfillment (idempotent by ref)
	f, err := p.CreateFulfillment(ctx, FulfillmentInput{ExternalOrderID: o.ExternalID, Carrier: "Pathao", TrackingNumber: "PT1", Ref: "r1"})
	f2, _ := p.CreateFulfillment(ctx, FulfillmentInput{ExternalOrderID: o.ExternalID, Carrier: "Pathao", TrackingNumber: "PT1", Ref: "r1"})
	if err != nil || f.ExternalID != f2.ExternalID {
		t.Fatalf("fulfillment %v", err)
	}
	// payout: gross − 10 % commission − shipping fee
	po, err := ctl.SimulatePayout(ctx)
	if err != nil || po.Validate() != nil {
		t.Fatalf("payout %+v %v", po, err)
	}
	if po.Gross.Minor != o.Total.Minor || po.Fees.Minor != o.Total.Minor/10 || po.Shipping.Minor != 6000 {
		t.Fatalf("payout amounts %+v", po)
	}
	if _, err := ctl.SimulatePayout(ctx); !apperr.HasCode(err, "nothing_to_pay_out") {
		t.Fatal("an order is paid out once")
	}
	pp, _ := p.ListPayouts(ctx, PayoutQuery{})
	if len(pp.Items) != 1 || pp.Items[0].ExternalID != po.ExternalID {
		t.Fatalf("payouts %+v", pp)
	}
	// capabilities: daraz has no sourcing and no inventory.read
	if _, err := p.SearchOffers(ctx, OfferQuery{Text: "tee"}); !errors.Is(err, ErrUnsupported) {
		t.Fatal("sourcing must be unsupported")
	}
	if _, err := p.GetInventory(ctx, []string{vid}); !errors.Is(err, ErrUnsupported) {
		t.Fatal("inventory.read must be unsupported")
	}
	// throttling and failure injection
	ctl.Throttle(1, 3*time.Second)
	if _, err := p.ListOrders(ctx, OrderQuery{}); err == nil {
		t.Fatal("throttle")
	} else if d, ok := RetryAfterOf(err); !ok || d != 3*time.Second || !IsRetryable(err) {
		t.Fatalf("retry after %v %v", d, ok)
	}
	ctl.FailNext("set_inventory", ikit.Unavailable("daraz", errors.New("502")))
	if _, err := p.SetInventory(ctx, nil); !IsRetryable(err) {
		t.Fatalf("injected: %v", err)
	}
	// uninstall: webhook + tokens stop working
	if err := ctl.Uninstall(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Account(ctx); !apperr.HasCode(err, "channel_unauthorized") {
		t.Fatalf("after uninstall: %v", err)
	}
	if got[len(got)-1].Topic != TopicAppUninstalled {
		t.Fatal("uninstall webhook")
	}
	_ = clk
}

func TestSimulatorAutoOrdersAndRehydration(t *testing.T) {
	s, clk := newSim(t)
	ctx := context.Background()
	g, p := connectSim(t, s, PlatformShopify)
	ctl, _ := AsSimControl(p)
	ctl.SetAutoOrders(10 * time.Minute)
	clk.Advance(25 * time.Minute)
	page, err := p.ListOrders(ctx, OrderQuery{})
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("auto orders %d %v", len(page.Items), err)
	}
	if !page.Items[0].PlatformCollected || page.Items[0].Customer.Phone == "" {
		t.Fatal("shopify orders are paid and carry the buyer (customers.read)")
	}
	// a new process (empty memory) rehydrates the account from the token with the same seeded catalog
	s2 := NewSimulator(ikit.Config{Clock: clk, WebhookSecret: "test-link-secret-0123456789abcdef"}, SimOptions{})
	p2, err := s2.Provider(PlatformShopify, Config{Grant: g})
	if err != nil {
		t.Fatal(err)
	}
	a1, _ := p.ListListings(ctx, ListingQuery{})
	a2, err := p2.ListListings(ctx, ListingQuery{})
	if err != nil || len(a2.Items) != len(a1.Items) || a2.Items[0].Variants[0].ExternalID != a1.Items[0].Variants[0].ExternalID {
		t.Fatalf("rehydrate %v", err)
	}
	// a variant published before the restart is recreated on its first inventory push
	vid := g.AccountID + "-V-0123456789"
	if res, err := p2.SetInventory(ctx, []InventoryUpdate{{ExternalVariantID: vid, Available: 3}}); err != nil || res[0].Error != "" {
		t.Fatalf("rehydrated variant %+v %v", res, err)
	}
	// a token signed by another link secret is refused
	s3 := NewSimulator(ikit.Config{Clock: clk, WebhookSecret: "other-secret-xxxxxxxxxxxxxxxxxxxxxxx"}, SimOptions{})
	p3, _ := s3.Provider(PlatformShopify, Config{Grant: g})
	if _, err := p3.Account(ctx); err == nil {
		t.Fatal("foreign token accepted")
	}
}

func TestSimulatorSourcing(t *testing.T) {
	s, clk := newSim(t)
	ctx := context.Background()
	_, p := connectSim(t, s, PlatformAliExpress)
	offers, err := p.SearchOffers(ctx, OfferQuery{Text: "cotton tee", Limit: 3})
	if err != nil || len(offers.Items) != 3 {
		t.Fatalf("offers %v", err)
	}
	off, err := p.GetOffer(ctx, offers.Items[0].ExternalID)
	if err != nil || off.Title != offers.Items[0].Title {
		t.Fatalf("offer %v", err)
	}
	o, err := p.PlaceSourcingOrder(ctx, SourcingOrderInput{OfferID: off.ExternalID, Quantity: 2, Ref: "po-1"})
	o2, _ := p.PlaceSourcingOrder(ctx, SourcingOrderInput{OfferID: off.ExternalID, Quantity: 2, Ref: "po-1"})
	if err != nil || o.ExternalID != o2.ExternalID || o.Status != "placed" {
		t.Fatalf("sourcing order %v", err)
	}
	clk.Advance(2 * time.Minute)
	if so, _ := p.GetSourcingOrder(ctx, o.ExternalID); so.Status != "shipped" || so.TrackingNumber == "" {
		t.Fatalf("tracking %+v", so)
	}
	if _, err := p.ListOrders(ctx, OrderQuery{}); !errors.Is(err, ErrUnsupported) {
		t.Fatal("aliexpress has no orders.read")
	}
}

func TestWebhookVerification(t *testing.T) {
	s, clk := newSim(t)
	ev := WebhookEvent{ID: "simevt_1", Platform: PlatformShopify, Topic: TopicOrderCreated, AccountID: "shopify-bdt-x", ObjectID: "o1", OccurredAt: clk.Now()}
	body, h := s.SignedWebhook(ev)
	got, err := s.VerifyWebhook(WebhookRequest{Body: body, Header: h, Now: clk.Now()})
	if err != nil || got.ID != "simevt_1" || !got.Verified {
		t.Fatalf("%+v %v", got, err)
	}
	tampered := append([]byte{}, body...)
	tampered[len(tampered)-3] ^= 1
	if _, err := s.VerifyWebhook(WebhookRequest{Body: tampered, Header: h, Now: clk.Now()}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered: %v", err)
	}
	if _, err := s.VerifyWebhook(WebhookRequest{Body: body, Header: h, Now: clk.Now().Add(10 * time.Minute)}); !errors.Is(err, ErrSignatureExpired) {
		t.Fatalf("replay window: %v", err)
	}
	if _, err := s.VerifyWebhook(WebhookRequest{Body: body, Header: h, Now: clk.Now().Add(10 * time.Minute), Tolerance: time.Hour}); err != nil {
		t.Fatalf("custom window: %v", err)
	}
	if _, err := s.VerifyWebhook(WebhookRequest{Body: body, Header: http.Header{}, Now: clk.Now()}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatal("missing signature")
	}
	// the base64 helper (Shopify / WooCommerce style)
	b := []byte(`{"id":1}`)
	sig := SignHMACBase64("whsec", b)
	if !VerifyHMACBase64(b, sig, "other", "whsec") || VerifyHMACBase64(b, sig, "other") || VerifyHMACBase64(b, "!!", "whsec") {
		t.Fatal("base64 hmac")
	}
	if !WithinWindow(clk.Now(), clk.Now().Add(time.Minute), 0) || WithinWindow(clk.Now(), clk.Now().Add(time.Hour), 0) {
		t.Fatal("window")
	}
}

func TestOAuth2Helper(t *testing.T) {
	var lastForm url.Values
	var lastAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		lastForm, lastAuth = r.PostForm, r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		switch r.PostForm.Get("code") + r.PostForm.Get("refresh_token") {
		case "good":
			_, _ = io.WriteString(w, `{"access_token":"at_1","refresh_token":"rt_1","expires_in":"3600","scope":"read write","token_type":"bearer"}`)
		case "rt_1":
			_, _ = io.WriteString(w, `{"access_token":"at_2","expires_in":7200}`)
		case "slow":
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
		case "boom":
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"code expired"}`)
		}
	}))
	defer srv.Close()
	now := epoch
	o := OAuth2{AuthURL: "https://platform.test/oauth/authorize?x=1", TokenURL: srv.URL, ClientID: "cid", ClientSecret: "csecret",
		Scopes: []string{"a", "b"}, PKCE: true, ExtraAuth: map[string]string{"grant_options[]": "per-user"}, HTTP: srv.Client(), Now: func() time.Time { return now }}
	verifier, challenge, err := NewPKCE()
	if err != nil || len(verifier) < 43 || ChallengeS256(verifier) != challenge {
		t.Fatal("pkce")
	}
	u, err := o.AuthorizeURL(AuthRequest{State: "st", RedirectURI: "https://app.test/cb", CodeChallenge: challenge})
	if err != nil {
		t.Fatal(err)
	}
	pu, _ := url.Parse(u)
	q := pu.Query()
	if q.Get("x") != "1" || q.Get("client_id") != "cid" || q.Get("scope") != "a b" || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") != challenge || q.Get("response_type") != "code" || q.Get("grant_options[]") != "per-user" || strings.Contains(u, "csecret") {
		t.Fatalf("authorize url %s", u)
	}
	if _, err := o.AuthorizeURL(AuthRequest{State: "st", RedirectURI: "https://app.test/cb"}); err == nil {
		t.Fatal("PKCE challenge required")
	}
	g, err := o.Exchange(context.Background(), "good", verifier, "https://app.test/cb")
	if err != nil || g.AccessToken != "at_1" || g.RefreshToken != "rt_1" || g.ExpiresAt == nil || !g.ExpiresAt.Equal(now.Add(time.Hour)) || len(g.Scopes) != 2 {
		t.Fatalf("exchange %+v %v", g, err)
	}
	if lastForm.Get("code_verifier") != verifier || lastForm.Get("client_secret") != "csecret" || lastForm.Get("grant_type") != "authorization_code" {
		t.Fatalf("form %v", lastForm)
	}
	g2, err := o.Refresh(context.Background(), "rt_1")
	if err != nil || g2.AccessToken != "at_2" || g2.RefreshToken != "rt_1" {
		t.Fatalf("refresh keeps the old refresh token: %+v %v", g2, err)
	}
	_, err = o.Exchange(context.Background(), "bad", verifier, "https://app.test/cb")
	if !apperr.HasCode(err, "channel_unauthorized") || strings.Contains(err.Error(), "csecret") {
		t.Fatalf("invalid_grant: %v", err)
	}
	if _, err := o.Exchange(context.Background(), "slow", verifier, ""); err == nil {
		t.Fatal("429")
	} else if d, ok := RetryAfterOf(err); !ok || d != 7*time.Second {
		t.Fatalf("retry after %v", d)
	}
	if _, err := o.Exchange(context.Background(), "boom", verifier, ""); !IsRetryable(err) {
		t.Fatalf("5xx retryable: %v", err)
	}
	// basic auth style
	o.AuthStyle, o.PKCE = AuthStyleBasic, false
	if _, err := o.Exchange(context.Background(), "good", "", "https://app.test/cb"); err != nil {
		t.Fatal(err)
	}
	if lastForm.Get("client_secret") != "" || !strings.HasPrefix(lastAuth, "Basic ") {
		t.Fatalf("basic auth %q %v", lastAuth, lastForm)
	}
	dec, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(lastAuth, "Basic "))
	if string(dec) != "cid:csecret" {
		t.Fatalf("basic %q", dec)
	}
	if _, err := o.Refresh(context.Background(), ""); !apperr.HasCode(err, "channel_unauthorized") {
		t.Fatal("refresh without token")
	}
	var tr TokenResponse
	_ = json.Unmarshal([]byte(`{"access_token":"a","expires_in":0}`), &tr)
	if tr.Grant(now, "").ExpiresAt != nil {
		t.Fatal("zero expiry means no expiry")
	}
}

func TestRateLimitHints(t *testing.T) {
	now := epoch
	if ParseRetryAfter("2.5", now) != 2500*time.Millisecond || ParseRetryAfter("", now) != 0 || ParseRetryAfter("junk", now) != 0 {
		t.Fatal("seconds")
	}
	if ParseRetryAfter(now.Add(30*time.Second).Format(http.TimeFormat), now) != 30*time.Second {
		t.Fatal("http date")
	}
	if ParseRetryAfter("999999", now) != MaxRetryAfter {
		t.Fatal("cap")
	}
	c := CostHint{Requested: 100, Available: 40, Max: 1000, RestoreRate: 50}
	if c.Wait() != 1200*time.Millisecond || (CostHint{Requested: 10, Available: 40}).Wait() != 0 {
		t.Fatalf("cost wait %v", c.Wait())
	}
	if d, ok := RetryAfterOf(c.Throttled("shopify")); !ok || d != 1200*time.Millisecond {
		t.Fatal("throttled")
	}
	resp := &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"4"}}}
	if rl := FromResponse("x", resp, now); rl == nil || rl.RetryAfter != 4*time.Second {
		t.Fatal("from response")
	}
	if FromResponse("x", &http.Response{StatusCode: 500, Header: http.Header{}}, now) != nil {
		t.Fatal("500 is not a rate limit")
	}
}

type fakeResolver map[string][]netip.Addr

func (f fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if a, ok := f[host]; ok {
		return a, nil
	}
	return nil, errors.New("no such host")
}

func TestSSRFGuard(t *testing.T) {
	res := fakeResolver{
		"shop.example.com":   {netip.MustParseAddr("93.184.216.34")},
		"rebind.example":     {netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("10.0.0.5")},
		"meta.example.com":   {netip.MustParseAddr("169.254.169.254")},
		"v6.example.com":     {netip.MustParseAddr("2606:4700::1111")},
		"v6lo.example.com":   {netip.MustParseAddr("::1")},
		"mapped.example.com": {netip.MustParseAddr("::ffff:127.0.0.1")},
	}
	pol := URLPolicy{Resolver: res}
	ctx := context.Background()
	u, err := ValidateMerchantURL(ctx, "Shop.Example.com/store/?x=1#f", pol)
	if err != nil || u.String() != "https://shop.example.com/store" {
		t.Fatalf("%v %v", u, err)
	}
	if _, err := ValidateMerchantURL(ctx, "https://v6.example.com", pol); err != nil {
		t.Fatalf("public v6: %v", err)
	}
	for _, bad := range []string{"http://shop.example.com", "ftp://shop.example.com", "https://user:pw@shop.example.com",
		"https://localhost", "https://127.0.0.1", "https://10.1.2.3", "https://192.168.1.1", "https://[::1]", "https://rebind.example",
		"https://meta.example.com", "https://v6lo.example.com", "https://mapped.example.com", "https://intranet", "https://db.internal",
		"https://shop.example.com:8443", "https://100.64.1.1", "https://unknown.example.com", "", "https://"} {
		if _, err := ValidateMerchantURL(ctx, bad, pol); !apperr.HasCode(err, "unsafe_url") {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
	// simulator / development exception
	if _, err := ValidateMerchantURL(ctx, "http://localhost:8081/shop", URLPolicy{AllowInsecure: true}); err != nil {
		t.Fatalf("dev exception: %v", err)
	}
	// dial-time guard
	d := SafeDialer(false)
	if err := d.Control("tcp", "127.0.0.1:443", nil); err == nil {
		t.Fatal("dial loopback")
	}
	if err := d.Control("tcp", "93.184.216.34:443", nil); err != nil {
		t.Fatal(err)
	}
	// IPv6 forms that embed an IPv4 address are judged by that address (2026-12-05 review: NAT64 / 6to4 reached
	// 169.254.169.254 and 10/8 through a NAT64 gateway); Teredo is never public
	for _, s := range []string{"64:ff9b::a9fe:a9fe", "64:ff9b::a00:5", "64:ff9b::7f00:1", "2002:a9fe:a9fe::1", "2002:a00:1::1",
		"::a9fe:a9fe", "::a00:1", "2001:0:4136:e378:8000:63bf:3fff:fdd2", "64:ff9b:1::a00:1"} {
		if IsPublicAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s is public", s)
		}
		if err := d.Control("tcp", "["+s+"]:443", nil); err == nil {
			t.Errorf("dial %s", s)
		}
	}
	for _, s := range []string{"64:ff9b::5db8:d822", "2002:5db8:d822::1", "2606:4700::1111"} { // 93.184.216.34 embedded / plain public v6
		if !IsPublicAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s is not public", s)
		}
	}
	if SafeDialer(true).Control != nil {
		t.Fatal("dev dialer has no guard")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	if _, err := SafeHTTPClient(time.Second, false).Get(srv.URL); err == nil {
		t.Fatal("the safe client reached a loopback server")
	}
}

func TestValidators(t *testing.T) {
	if (ListingInput{Title: "x"}).Validate() == nil || (ListingInput{Variants: []VariantInput{{SKU: "a"}}}).Validate() == nil {
		t.Fatal("listing validate")
	}
	if (ListingInput{Title: "x", Variants: []VariantInput{{SKU: "a"}, {SKU: "a"}}}).Validate() == nil {
		t.Fatal("duplicate variant")
	}
	p := Payout{ExternalID: "p", Currency: "BDT", Gross: money.BDT(1000), Fees: money.BDT(100), Shipping: money.BDT(50), Refunds: money.BDT(0), Net: money.BDT(851)}
	if p.Validate() == nil {
		t.Fatal("net mismatch accepted")
	}
	p.Net = money.BDT(850)
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	p.Fees = money.New(100, "USD")
	if p.Validate() == nil {
		t.Fatal("currency mismatch accepted")
	}
	o := ExternalOrder{ExternalID: "o", Lines: []ExternalLine{{ExternalVariantID: "v", Quantity: 1, UnitPrice: money.BDT(100)}}, Total: money.BDT(150), Shipping: money.BDT(50)}
	if err := o.Validate(); err != nil {
		t.Fatal(err)
	}
	o.Total = money.BDT(999)
	if o.Validate() == nil {
		t.Fatal("total mismatch accepted")
	}
}

// SignHMACBase64 is the signer for VerifyHMACBase64.
func SignHMACBase64(secret string, body []byte) string {
	return base64.StdEncoding.EncodeToString(mac(secret, body))
}
