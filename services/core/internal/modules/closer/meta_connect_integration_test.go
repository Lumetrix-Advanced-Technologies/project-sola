package closer_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

// One-click Meta connect (ADR-0025 §4) on the simulator: the TEST consent page, Facebook Login for Business
// (Pages + Instagram) and WhatsApp Embedded Signup, sealed tokens, webhook subscriptions, closer channel
// accounts, a simulated inbound message reaching the inbox, token health, re-subscription and disconnect.

const consoleReturn = "https://console.owletly.test/apps/channels"

func (h *harness) meta() contracts.MetaChannels {
	return ports.MustGet[contracts.MetaChannels](h.env.Deps.Ports)
}

func (h *harness) metaSim() *channel.MetaSimulator { return h.mod.(*closer.Module).MetaSimulator() }

func (h *harness) world() channel.MetaSimWorld {
	t, err := h.env.Deps.Platform.Tenancy.GetTenant(h.ctx, h.env.Tenant)
	if err != nil {
		panic(err)
	}
	return channel.SimulatedMetaWorld(h.env.Tenant.String(), t.Name)
}

// consentGET renders the TEST consent page of a start.
func (h *harness) consentGET(t *testing.T, consentURL string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", consentURL, nil)
	rec := httptest.NewRecorder()
	h.env.Handler.ServeHTTP(rec, req)
	return rec
}

// consentPOST answers the TEST consent page.
func (h *harness) consentPOST(t *testing.T, consentURL string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", consentURL, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.env.Handler.ServeHTTP(rec, req)
	return rec
}

// consentRedirect answers the consent page and returns the redirect's query (what the console's callback gets).
func (h *harness) consentRedirect(t *testing.T, st contracts.MetaStart, form url.Values) url.Values {
	t.Helper()
	form.Set("state", st.State)
	rec := h.consentPOST(t, st.ConsentURL, form)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("consent decision = %d: %s", rec.Code, rec.Body.String())
	}
	u, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || u.Host != "console.owletly.test" || u.Path != "/apps/channels" {
		t.Fatalf("redirect %q", rec.Header().Get("Location"))
	}
	return u.Query()
}

// connectFacebook runs the whole simulated Facebook flow (both pages, the Instagram account).
func (h *harness) connectFacebook(t *testing.T) contracts.MetaConnectStatus {
	t.Helper()
	w := h.world()
	st, err := h.meta().StartMetaConnect(h.ctx, h.env.Tenant, contracts.MetaStartInput{Kind: contracts.MetaKindFacebook, ReturnURL: consoleReturn})
	if err != nil {
		t.Fatal(err)
	}
	q := h.consentRedirect(t, st, url.Values{"decision": {"allow"}, "page_ids": {w.Pages[0].ID, w.Pages[1].ID}, "ig_ids": {w.Pages[0].Instagram.ID}})
	out, err := h.meta().CompleteFacebook(h.ctx, h.env.Tenant, contracts.MetaFacebookComplete{State: q.Get("state"), Code: q.Get("code")})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assetOf(t *testing.T, st contracts.MetaConnectStatus, ch, account string) contracts.MetaAsset {
	t.Helper()
	for _, a := range st.Assets {
		if a.Channel == ch && a.AccountID == account {
			return a
		}
	}
	t.Fatalf("no %s asset %s in %+v", ch, account, st.Assets)
	return contracts.MetaAsset{}
}

func TestMetaConnectFacebookSimulator(t *testing.T) {
	h := newHarness(t)
	w := h.world()
	p1, p2, ig := w.Pages[0], w.Pages[1], w.Pages[0].Instagram

	st, err := h.meta().StartMetaConnect(h.ctx, h.env.Tenant, contracts.MetaStartInput{Kind: contracts.MetaKindFacebook, ReturnURL: consoleReturn})
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode != "simulator" || st.AppID != channel.SimulatorAppID || !strings.HasPrefix(st.ConsentURL, closer.MetaConsentPath+"?state=") ||
		st.GraphVersion != channel.MetaGraphVersion || !st.ExpiresAt.After(h.env.Clock.Now()) {
		t.Fatalf("start %+v", st)
	}
	// the TEST consent page: strict headers, TEST everywhere, the tenant's simulated pages and Instagram account
	page := h.consentGET(t, st.ConsentURL)
	testkit.Status(t, page, 200)
	body := page.Body.String()
	if !strings.Contains(body, "TEST") || !strings.Contains(body, p1.ID) || !strings.Contains(body, p2.ID) || !strings.Contains(body, ig.ID) ||
		strings.Contains(body, "password") {
		t.Fatalf("consent page %s", body)
	}
	if csp := page.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") || page.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("consent headers %v", page.Header())
	}
	// pick page 1 with its Instagram account (page 2 not chosen)
	q := h.consentRedirect(t, st, url.Values{"decision": {"allow"}, "page_ids": {p1.ID}, "ig_ids": {ig.ID}})
	if q.Get("meta") != "facebook" || q.Get("state") != st.State || !strings.HasPrefix(q.Get("code"), "SIMCODE.") {
		t.Fatalf("callback query %v", q)
	}
	res, err := h.meta().CompleteFacebook(h.ctx, h.env.Tenant, contracts.MetaFacebookComplete{State: q.Get("state"), Code: q.Get("code")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Logins) != 1 || len(res.Assets) != 2 || len(res.Warnings) != 0 {
		t.Fatalf("status %+v", res)
	}
	l := res.Logins[0]
	if l.Kind != "facebook" || l.Status != "active" || l.TokenType != "USER" || l.ExpiresAt == nil ||
		l.ExpiresAt.Sub(h.env.Clock.Now()) < 50*24*time.Hour || !strings.HasPrefix(l.TokenHint, "••••") {
		t.Fatalf("login %+v (the user token must be long-lived)", l)
	}
	pa, ia := assetOf(t, res, "messenger", p1.ID), assetOf(t, res, "instagram", ig.ID)
	if pa.SubscriptionState != "subscribed" || len(pa.SubscribedFields) != len(channel.PageWebhookFields) || !pa.TokenValid || pa.ChannelAccountID == nil ||
		pa.TokenExpiresAt != nil || pa.RegistrationState != "not_applicable" {
		t.Fatalf("page asset %+v", pa)
	}
	if ia.ParentID != p1.ID || ia.Name != "@"+ig.Username || ia.ChannelAccountID == nil {
		t.Fatalf("instagram asset %+v", ia)
	}
	if got := h.metaSim().Subscribed(p1.ID); len(got) != len(channel.PageWebhookFields) {
		t.Fatalf("page subscription at Meta %v", got)
	}
	// nothing the owner sees carries a token
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), "SIMPAGE") || strings.Contains(string(raw), "SIMUSER") || strings.Contains(string(raw), "SIMLONG") {
		t.Fatalf("token leaked: %s", raw)
	}
	// tokens are vault-sealed per asset in the database
	err = h.env.DB.InTenantReadTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `SELECT sealed_token FROM closer.meta_assets UNION ALL SELECT sealed_token FROM closer.meta_logins`)
		if err != nil {
			return err
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			if !vault.IsSealed(s) || strings.Contains(s, "SIM") {
				t.Errorf("token not sealed: %.20q", s)
			}
			n++
		}
		if n != 3 {
			t.Errorf("sealed rows %d", n)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	// closer's channel accounts exist (no pasted token), webhook routes claimed
	accts := testkit.JSON[struct {
		Data []closer.ChannelAccount `json:"data"`
	}](t, h.env.Do(t, "GET", "/v1/closer/channel-accounts", h.env.Token(t, "viewer"), nil)).Data
	if len(accts) != 2 || accts[0].Status != "connected" || accts[1].Status != "connected" {
		t.Fatalf("channel accounts %+v", accts)
	}
	// a state completes once
	if _, err := h.meta().CompleteFacebook(h.ctx, h.env.Tenant, contracts.MetaFacebookComplete{State: q.Get("state"), Code: q.Get("code")}); !apperr.HasCode(err, "meta_session_used") {
		t.Fatalf("second completion: %v", err)
	}
	// a simulated Messenger message for the new page reaches the inbox through the real webhook path
	sim, err := h.meta().SimulateMetaInbound(h.ctx, h.env.Tenant, contracts.MetaSimulatedInbound{AssetID: pa.ID, Text: "A2 er dam koto?", Name: "Nadia"})
	if err != nil {
		t.Fatal(err)
	}
	if sim.Status != "ok" || sim.Stored != 1 || sim.ConversationID == nil {
		t.Fatalf("simulated inbound %+v", sim)
	}
	conv := h.conversation(t, *sim.ConversationID)
	if conv.Channel != "messenger" || conv.AccountID != p1.ID || conv.Sandbox { // Messenger webhooks carry no sender name
		t.Fatalf("conversation %+v", conv)
	}
	msgs := h.messages(t, conv.ID)
	if len(msgs) == 0 || msgs[len(msgs)-1].Body != "A2 er dam koto?" {
		t.Fatalf("messages %+v", msgs)
	}
	// Instagram DMs of the linked account too
	if sim, err := h.meta().SimulateMetaInbound(h.ctx, h.env.Tenant, contracts.MetaSimulatedInbound{AssetID: ia.ID, Text: "price?"}); err != nil || sim.Stored != 1 {
		t.Fatalf("instagram inbound %+v %v", sim, err)
	}
	// reconnecting (page 2 this time) keeps the login and adds the page; ids stay stable
	st2, _ := h.meta().StartMetaConnect(h.ctx, h.env.Tenant, contracts.MetaStartInput{Kind: contracts.MetaKindFacebook, ReturnURL: consoleReturn})
	q2 := h.consentRedirect(t, st2, url.Values{"decision": {"allow"}, "page_ids": {p1.ID, p2.ID}})
	res2, err := h.meta().CompleteFacebook(h.ctx, h.env.Tenant, contracts.MetaFacebookComplete{State: q2.Get("state"), Code: q2.Get("code")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Logins) != 1 || res2.Logins[0].ID != l.ID || len(res2.Assets) != 3 || assetOf(t, res2, "messenger", p1.ID).ID != pa.ID {
		t.Fatalf("reconnect %+v", res2)
	}
	// audit trail of the connect, without tokens
	h.assertAuditClean(t)
}

func (h *harness) assertAuditClean(t *testing.T) {
	t.Helper()
	err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.audit_log WHERE action LIKE 'closer.meta_%'`).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			t.Error("no audit entries for Meta connect")
		}
		var leaks int
		if err := tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.audit_log WHERE (coalesce(before::text, '') || coalesce(after::text, '')) ~ 'SIM(PAGE|USER|LONG|BIZ)'`).Scan(&leaks); err != nil {
			return err
		}
		if leaks != 0 {
			t.Errorf("%d audit entries carry a token", leaks)
		}
		var evLeaks int
		if err := tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.outbox WHERE data::text ~ 'SIM(PAGE|USER|LONG|BIZ)'`).Scan(&evLeaks); err != nil {
			return err
		}
		if evLeaks != 0 {
			t.Errorf("%d events carry a token", evLeaks)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMetaConnectWhatsAppSimulator(t *testing.T) {
	h := newHarness(t)
	n1, n2 := h.world().Numbers[0], h.world().Numbers[1]
	st, err := h.meta().StartMetaConnect(h.ctx, h.env.Tenant, contracts.MetaStartInput{Kind: contracts.MetaKindWhatsApp, ReturnURL: consoleReturn})
	if err != nil {
		t.Fatal(err)
	}
	page := h.consentGET(t, st.ConsentURL)
	testkit.Status(t, page, 200)
	if !strings.Contains(page.Body.String(), n1.PhoneNumberID) || !strings.Contains(page.Body.String(), "TEST") {
		t.Fatalf("consent page %s", page.Body.String())
	}
	q := h.consentRedirect(t, st, url.Values{"decision": {"allow"}, "phone_number_id": {n2.PhoneNumberID}})
	if q.Get("waba_id") != n2.WABAID || q.Get("phone_number_id") != n2.PhoneNumberID || q.Get("business_id") != n2.BusinessID {
		t.Fatalf("signup session info %v", q)
	}
	in := contracts.MetaWhatsAppComplete{State: q.Get("state"), Code: q.Get("code"), WABAID: q.Get("waba_id"), PhoneNumberID: n1.PhoneNumberID}
	// the browser reports another number than the signup chose: refused, the attempt stays usable
	if _, err := h.meta().CompleteWhatsApp(h.ctx, h.env.Tenant, in); !apperr.HasCode(err, channel.CodeMetaBadAsset) {
		t.Fatalf("mismatched number: %v", err)
	}
	in.PhoneNumberID, in.PIN = n2.PhoneNumberID, "12345"
	if _, err := h.meta().CompleteWhatsApp(h.ctx, h.env.Tenant, in); !apperr.HasCode(err, "validation_failed") {
		t.Fatalf("5-digit PIN: %v", err)
	}
	in.PIN = "246810"
	res, err := h.meta().CompleteWhatsApp(h.ctx, h.env.Tenant, in)
	if err != nil {
		t.Fatal(err)
	}
	a := assetOf(t, res, "whatsapp", n2.PhoneNumberID)
	if a.ParentID != n2.WABAID || a.RegistrationState != "registered" || a.SubscriptionState != "subscribed" || a.RegisterBy != nil ||
		a.Info["display_phone_number"] != n2.Display || a.ChannelAccountID == nil {
		t.Fatalf("whatsapp asset %+v", a)
	}
	if h.metaSim().Registered(n2.PhoneNumberID) != "246810" || !h.metaSim().WABASubscription(n2.WABAID) {
		t.Fatal("number not registered / WABA not subscribed at Meta")
	}
	if len(res.Logins) != 1 || res.Logins[0].Kind != "whatsapp" || res.Logins[0].ExternalID != n2.WABAID || res.Logins[0].ExpiresAt != nil {
		t.Fatalf("whatsapp login %+v", res.Logins)
	}
	// a customer writes on WhatsApp: it reaches the inbox
	sim, err := h.meta().SimulateMetaInbound(h.ctx, h.env.Tenant, contracts.MetaSimulatedInbound{AssetID: a.ID, Text: "Hijab ache?"})
	if err != nil || sim.Stored != 1 || sim.ConversationID == nil {
		t.Fatalf("whatsapp inbound %+v %v", sim, err)
	}
	if c := h.conversation(t, *sim.ConversationID); c.Channel != "whatsapp" || c.AccountID != n2.PhoneNumberID {
		t.Fatalf("conversation %+v", c)
	}
	// without a PIN owletly chooses one (6 digits) and keeps it sealed; a failed registration is retried in the window
	st2, _ := h.meta().StartMetaConnect(h.ctx, h.env.Tenant, contracts.MetaStartInput{Kind: contracts.MetaKindWhatsApp, ReturnURL: consoleReturn})
	q2 := h.consentRedirect(t, st2, url.Values{"decision": {"allow"}, "phone_number_id": {n1.PhoneNumberID}})
	h.metaSim().FailWith("register", apperr.Unprocessable("channel_rejected", "meta (simulated): two-step verification required"))
	res2, err := h.meta().CompleteWhatsApp(h.ctx, h.env.Tenant, contracts.MetaWhatsAppComplete{State: q2.Get("state"), Code: q2.Get("code"),
		WABAID: q2.Get("waba_id"), PhoneNumberID: q2.Get("phone_number_id")})
	if err != nil {
		t.Fatal(err)
	}
	b := assetOf(t, res2, "whatsapp", n1.PhoneNumberID)
	if b.RegistrationState != "failed" || b.RegisterBy == nil || b.RegisterBy.Sub(h.env.Clock.Now()) != 14*24*time.Hour || len(res2.Warnings) == 0 {
		t.Fatalf("failed registration %+v / %v", b, res2.Warnings)
	}
	h.metaSim().FailWith("register", nil)
	chk, err := h.meta().CheckMetaTokens(h.ctx, h.env.Tenant, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b = assetOf(t, chk, "whatsapp", n1.PhoneNumberID); b.RegistrationState != "registered" || len(h.metaSim().Registered(n1.PhoneNumberID)) != 6 {
		t.Fatalf("registration retry %+v", b)
	}
	// past the 14-day window an unregistered number expires (re-run signup)
	st3, _ := h.meta().StartMetaConnect(h.ctx, h.env.Tenant, contracts.MetaStartInput{Kind: contracts.MetaKindWhatsApp})
	h.metaSim().FailWith("register", apperr.Unprocessable("channel_rejected", "meta (simulated): rejected"))
	form := url.Values{"decision": {"allow"}, "phone_number_id": {n1.PhoneNumberID}, "state": {st3.State}}
	rec := h.consentPOST(t, st3.ConsentURL, form) // no return URL: the TEST page shows the values
	testkit.Status(t, rec, 200)
	if !strings.Contains(rec.Body.String(), "SIMCODE.") {
		t.Fatalf("result page %s", rec.Body.String())
	}
}

func TestMetaConnectSessionSafety(t *testing.T) {
	h := newHarness(t)
	w := h.world()
	start := func(kind string) contracts.MetaStart {
		st, err := h.meta().StartMetaConnect(h.ctx, h.env.Tenant, contracts.MetaStartInput{Kind: kind, ReturnURL: consoleReturn})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	// denied consent: no code, the completion is refused
	st := start(contracts.MetaKindFacebook)
	q := h.consentRedirect(t, st, url.Values{"decision": {"deny"}})
	if q.Get("error") != "access_denied" || q.Get("code") != "" {
		t.Fatalf("denied %v", q)
	}
	if _, err := h.meta().CompleteFacebook(h.ctx, h.env.Tenant, contracts.MetaFacebookComplete{State: st.State, Code: "SIMCODE.forged"}); !apperr.HasCode(err, "meta_consent_mismatch") {
		t.Fatalf("denied completion: %v", err)
	}
	// a decided consent page cannot be answered twice
	if rec := h.consentPOST(t, st.ConsentURL, url.Values{"state": {st.State}, "decision": {"allow"}, "page_ids": {w.Pages[0].ID}}); rec.Code != 409 {
		t.Fatalf("second decision = %d", rec.Code)
	}
	// concurrent answers race: exactly one is recorded (compare-and-set), the others get 409, so the code the
	// console received is the one that completes
	st = start(contracts.MetaKindFacebook)
	const racers = 6
	codes := make(chan int, racers)
	var wg sync.WaitGroup
	for range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- h.consentPOST(t, st.ConsentURL, url.Values{"state": {st.State}, "decision": {"allow"}, "page_ids": {w.Pages[0].ID}}).Code
		}()
	}
	wg.Wait()
	close(codes)
	won, lost := 0, 0
	for c := range codes {
		switch c {
		case http.StatusSeeOther:
			won++
		case http.StatusConflict:
			lost++
		default:
			t.Fatalf("racing decision = %d", c)
		}
	}
	if won != 1 || lost != racers-1 {
		t.Fatalf("racing decisions: %d recorded, %d refused", won, lost)
	}
	// a forged code (a valid grant for other pages) is refused: only the code the page issued counts
	st = start(contracts.MetaKindFacebook)
	q = h.consentRedirect(t, st, url.Values{"decision": {"allow"}, "page_ids": {w.Pages[1].ID}})
	forged := channel.SimMetaCode(channel.MetaSimGrant{Kind: "facebook", Seed: h.env.Tenant.String(), Pages: []string{w.Pages[0].ID}, Nonce: "x"})
	if _, err := h.meta().CompleteFacebook(h.ctx, h.env.Tenant, contracts.MetaFacebookComplete{State: st.State, Code: forged}); !apperr.HasCode(err, "meta_consent_mismatch") {
		t.Fatalf("forged code: %v", err)
	}
	// unknown pages on the consent page, unknown states, a page not granted
	if rec := h.consentPOST(t, st.ConsentURL, url.Values{"state": {"x"}, "decision": {"allow"}}); rec.Code != 400 {
		t.Fatalf("bad state = %d", rec.Code)
	}
	if _, err := h.meta().CompleteFacebook(h.ctx, h.env.Tenant, contracts.MetaFacebookComplete{State: q.Get("state"), Code: q.Get("code"),
		PageIDs: []string{w.Pages[0].ID}}); !apperr.HasCode(err, channel.CodeMetaBadAsset) {
		t.Fatalf("page not granted: %v", err)
	}
	// the wrong kind and an expired attempt
	st = start(contracts.MetaKindWhatsApp)
	q = h.consentRedirect(t, st, url.Values{"decision": {"allow"}, "phone_number_id": {w.Numbers[0].PhoneNumberID}})
	if _, err := h.meta().CompleteFacebook(h.ctx, h.env.Tenant, contracts.MetaFacebookComplete{State: st.State, Code: q.Get("code")}); !apperr.HasCode(err, "meta_session_invalid") {
		t.Fatalf("wrong kind: %v", err)
	}
	h.env.Clock.Advance(16 * time.Minute)
	if _, err := h.meta().CompleteWhatsApp(h.ctx, h.env.Tenant, contracts.MetaWhatsAppComplete{State: st.State, Code: q.Get("code"),
		WABAID: q.Get("waba_id"), PhoneNumberID: q.Get("phone_number_id")}); !apperr.HasCode(err, "meta_session_expired") {
		t.Fatalf("expired: %v", err)
	}
	if rec := h.consentGET(t, st.ConsentURL); rec.Code != 422 {
		t.Fatalf("expired consent page = %d", rec.Code)
	}
	// another workspace cannot complete this workspace's attempt
	st = start(contracts.MetaKindFacebook)
	q = h.consentRedirect(t, st, url.Values{"decision": {"allow"}, "page_ids": {w.Pages[0].ID}})
	other := testkit.NewTenant(t, h.env.DB)
	if _, err := h.meta().CompleteFacebook(h.ctx, other, contracts.MetaFacebookComplete{State: st.State, Code: q.Get("code")}); !apperr.HasCode(err, "meta_session_invalid") {
		t.Fatalf("cross-tenant completion: %v", err)
	}
	// operations switch the flag off: new connects are refused
	if err := h.env.Deps.Flags.Set(h.ctx, &h.env.Tenant, closer.FlagMetaConnect, false, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.meta().StartMetaConnect(h.ctx, h.env.Tenant, contracts.MetaStartInput{Kind: "facebook"}); !apperr.HasCode(err, "meta_connect_disabled") {
		t.Fatalf("flag off: %v", err)
	}
	if _, err := h.meta().StartMetaConnect(h.ctx, other, contracts.MetaStartInput{Kind: "tiktok"}); !apperr.HasCode(err, "validation_failed") {
		t.Fatalf("bad kind: %v", err)
	}
	if _, err := h.meta().StartMetaConnect(h.ctx, other, contracts.MetaStartInput{Kind: "facebook", ReturnURL: "javascript:alert(1)"}); !apperr.HasCode(err, "validation_failed") {
		t.Fatalf("bad return url: %v", err)
	}
}

func TestMetaTokenHealthResubscribeAndDisconnect(t *testing.T) {
	h := newHarness(t)
	res := h.connectFacebook(t)
	w := h.world()
	p1, ig := w.Pages[0], w.Pages[0].Instagram
	pa, ia := assetOf(t, res, "messenger", p1.ID), assetOf(t, res, "instagram", ig.ID)

	// Meta lost the subscriptions: the check repairs them
	h.metaSim().DropSubscriptions()
	chk, err := h.meta().CheckMetaTokens(h.ctx, h.env.Tenant, nil)
	if err != nil {
		t.Fatal(err)
	}
	if assetOf(t, chk, "messenger", p1.ID).SubscriptionState != "subscribed" || len(h.metaSim().Subscribed(p1.ID)) == 0 {
		t.Fatalf("subscription not repaired %+v", chk.Assets)
	}
	// a failing subscription is reported and the ops health degrades; re-subscribe fixes it
	h.metaSim().FailWith("subscribe_page", apperr.Unprocessable(channel.CodeRejected, "meta (simulated): temporarily refused"))
	rs, err := h.meta().ResubscribeMeta(h.ctx, h.env.Tenant, &pa.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a := assetOf(t, rs, "messenger", p1.ID); a.SubscriptionState != "failed" || len(rs.Warnings) == 0 {
		t.Fatalf("failed subscription %+v", a)
	}
	hl := h.mod.(module.HealthChecker).Health(h.ctx)
	if hl.Status != module.HealthDegraded || hl.Details["meta_connect"] == nil {
		t.Fatalf("health %+v", hl)
	}
	h.metaSim().FailWith("subscribe_page", nil)
	if _, err := h.action(t, closer.ActionMetaResubscribe, map[string]any{"channel_account_id": pa.ChannelAccountID.String()}); err != nil {
		t.Fatal(err)
	}
	st, _ := h.meta().MetaStatus(h.ctx, h.env.Tenant)
	if assetOf(t, st, "messenger", p1.ID).SubscriptionState != "subscribed" {
		t.Fatal("resubscribe action did not repair the page")
	}

	// the seller removed owletly in Meta: the check flags the login, the assets and the channel accounts
	h.metaSim().RevokeEverything()
	out, err := h.action(t, closer.ActionMetaRefresh, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	chk = out.(contracts.MetaConnectStatus)
	if chk.Logins[0].Status != "reauth_required" || !assetOf(t, chk, "messenger", p1.ID).ReauthRequired || len(chk.Warnings) == 0 {
		t.Fatalf("revoked %+v", chk)
	}
	for _, a := range h.accounts(t) {
		if a.Status != "needs_attention" {
			t.Fatalf("channel account %+v", a)
		}
	}
	// the seller allows owletly again: the next check brings everything back
	h.metaSim().Restore()
	if chk, err = h.meta().CheckMetaTokens(h.ctx, h.env.Tenant, nil); err != nil {
		t.Fatal(err)
	}
	if chk.Logins[0].Status != "active" || assetOf(t, chk, "messenger", p1.ID).ReauthRequired {
		t.Fatalf("restored %+v", chk)
	}
	for _, a := range h.accounts(t) {
		if a.Status != "connected" {
			t.Fatalf("channel account after recovery %+v", a)
		}
	}

	// disconnecting the page takes its Instagram account along: webhooks off at Meta, tokens deleted, routes released
	dis, err := h.meta().DisconnectMeta(h.ctx, h.env.Tenant, contracts.MetaDisconnectInput{AssetID: &pa.ID, Reason: "closing the page"})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range dis.Assets {
		if a.ID == pa.ID || a.ID == ia.ID {
			t.Fatalf("still listed after disconnect: %+v", a)
		}
	}
	if len(h.metaSim().Subscribed(p1.ID)) != 0 {
		t.Fatal("page still subscribed at Meta")
	}
	err = h.env.DB.InTenantReadTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(h.ctx, `SELECT count(*) FROM closer.meta_assets WHERE id = ANY($1) AND status = 'disconnected' AND sealed_token = ''`,
			[]uuid.UUID{pa.ID, ia.ID}).Scan(&n); err != nil {
			return err
		}
		if n != 2 {
			t.Errorf("disconnected assets with tokens deleted: %d", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if res := h.inbound(t, channel.Inbound{Channel: "messenger", AccountID: p1.ID, SenderID: "PSID-1", Text: "hello"}); res.Status != "ignored" {
		t.Fatalf("webhook for a disconnected page: %+v", res)
	}
	if _, err := h.meta().SimulateMetaInbound(h.ctx, h.env.Tenant, contracts.MetaSimulatedInbound{AssetID: pa.ID, Text: "x"}); !apperr.HasCode(err, "meta_asset_inactive") {
		t.Fatalf("simulate on a disconnected asset: %v", err)
	}
	// disconnect everything: the login goes too
	if dis, err = h.meta().DisconnectMeta(h.ctx, h.env.Tenant, contracts.MetaDisconnectInput{All: true}); err != nil || len(dis.Assets) != 0 || len(dis.Logins) != 0 {
		t.Fatalf("disconnect all %+v %v", dis, err)
	}
	if _, err := h.meta().DisconnectMeta(h.ctx, h.env.Tenant, contracts.MetaDisconnectInput{}); !apperr.HasCode(err, "validation_failed") {
		t.Fatalf("empty disconnect: %v", err)
	}
	h.assertAuditClean(t)
}

func (h *harness) accounts(t *testing.T) []closer.ChannelAccount {
	t.Helper()
	return testkit.JSON[struct {
		Data []closer.ChannelAccount `json:"data"`
	}](t, h.env.Do(t, "GET", "/v1/closer/channel-accounts", h.env.Token(t, "viewer"), nil)).Data
}

func TestMetaConnectRLSIsolation(t *testing.T) {
	h := newHarness(t)
	h.connectFacebook(t)
	tables := []string{"closer.meta_sessions", "closer.meta_logins", "closer.meta_assets", "closer.capi_events"}
	other := testkit.NewTenant(t, h.env.DB)
	err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		for _, tb := range tables {
			var forced bool
			if err := tx.QueryRow(h.ctx, `SELECT relforcerowsecurity FROM pg_class WHERE oid = $1::regclass`, tb).Scan(&forced); err != nil {
				return err
			}
			if !forced {
				t.Errorf("%s: RLS not forced", tb)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// the owner's tenant sees its rows, another tenant sees none and cannot write into the owner's
	err = h.env.DB.InTenantReadTx(h.ctx, other, func(tx pgx.Tx) error {
		for _, tb := range tables[:3] {
			var n int
			if err := tx.QueryRow(h.ctx, `SELECT count(*) FROM `+tb).Scan(&n); err != nil {
				return err
			}
			if n != 0 {
				t.Errorf("%s: other tenant sees %d rows", tb, n)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = h.env.DB.InTenantTx(h.ctx, other, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `INSERT INTO closer.meta_logins (id, tenant_id, kind, external_id, mode) VALUES ($1, $2, 'facebook', '1', 'simulator')`,
			ids.New(), h.env.Tenant)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "row-level security") {
		t.Fatalf("cross-tenant insert: %v", err)
	}
	err = h.env.DB.InTenantReadTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(h.ctx, `SELECT count(*) FROM closer.meta_assets`).Scan(&n); err != nil {
			return err
		}
		if n != 3 {
			t.Errorf("owner sees %d assets", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Meta's Private Replies policy: one private reply per comment, within 7 days of the comment.
func TestPrivateReplyPolicyEnforced(t *testing.T) {
	h := newHarness(t)
	h.connect(t, "messenger", "PAGE-1")
	msgr := ports.MustGet[contracts.Messenger](h.env.Deps.Ports)
	in := channel.Inbound{Kind: channel.KindComment, Channel: "messenger", AccountID: "PAGE-1", SenderID: "PSID-c1", SenderName: "Rina",
		CommentID: "PAGE-1_post1_c1", PostID: "PAGE-1_post1", Text: "Price?"}
	if res := h.inbound(t, in); res.Stored != 1 {
		t.Fatalf("comment %+v", res)
	}
	if _, err := msgr.ReplyToComment(h.ctx, h.env.Tenant, contracts.ChannelMessenger, in.CommentID, nil, contracts.Message{Text: "Inbox e janalam!",
		IdempotencyKey: "live:c1"}); err != nil {
		t.Fatal(err)
	}
	// the same key is idempotent; another reply to the same comment is refused
	if _, err := msgr.ReplyToComment(h.ctx, h.env.Tenant, contracts.ChannelMessenger, in.CommentID, nil, contracts.Message{Text: "Inbox e janalam!",
		IdempotencyKey: "live:c1"}); err != nil {
		t.Fatalf("idempotent retry: %v", err)
	}
	if _, err := msgr.ReplyToComment(h.ctx, h.env.Tenant, contracts.ChannelMessenger, in.CommentID, nil, contracts.Message{Text: "Again"}); !apperr.HasCode(err, closer.CodePrivateReplyUsed) {
		t.Fatalf("second private reply: %v", err)
	}
	// a comment older than 7 days cannot be answered privately
	old := in
	old.CommentID, old.Text = "PAGE-1_post1_c2", "Size?"
	if res := h.inbound(t, old); res.Stored != 1 {
		t.Fatalf("comment 2 %+v", res)
	}
	h.env.Clock.Advance(7*24*time.Hour + time.Hour)
	if _, err := msgr.ReplyToComment(h.ctx, h.env.Tenant, contracts.ChannelMessenger, old.CommentID, nil, contracts.Message{Text: "Late"}); !apperr.HasCode(err, closer.CodePrivateReplyExpired) {
		t.Fatalf("late private reply: %v", err)
	}
}
