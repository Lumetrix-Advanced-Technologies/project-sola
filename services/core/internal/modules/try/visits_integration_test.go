package try_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/try"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func sessionByID(t *testing.T, h *harness, id *uuid.UUID) try.Session {
	t.Helper()
	if id == nil {
		t.Fatal("no session id")
	}
	for _, s := range h.sessions(t) {
		if s.ID == *id {
			return s
		}
	}
	t.Fatalf("session %s not found", id)
	return try.Session{}
}

func TestVisitLifecycle(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)

	// a view starts a visit and stamps the link as opened
	v := h.visit(t, l.Token, map[string]any{"type": "view"}, uaIPhone)
	if !v.Recorded || !v.Started || v.SessionID == nil {
		t.Fatalf("view = %+v", v)
	}
	got := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "GET", "/share-links/"+l.ID.String(), nil), 200)
	if got.ViewsCount != 1 || got.OpenedAt == nil || got.LastViewedAt == nil || !got.OpenedAt.Equal(h.env.Clock.Now()) {
		t.Fatalf("link after view = %+v", got)
	}
	s := sessionByID(t, h, v.SessionID)
	if s.LinkID != l.ID || s.ProductID != h.hoodie.ID || s.Device != "mobile" || s.OS != "ios" || s.ARLaunched || s.CTAClicked || s.Converted || s.DurationMS != 0 {
		t.Fatalf("session = %+v", s)
	}

	// later events of the same visit name the session; the retry of a view does not double count
	h.advance(10 * time.Second)
	again := h.visit(t, l.Token, map[string]any{"type": "view", "session_id": v.SessionID, "duration_ms": 1000}, uaIPhone)
	if again.Started || *again.SessionID != *v.SessionID {
		t.Fatalf("repeated view = %+v", again)
	}
	for i := 0; i < 3; i++ {
		h.visit(t, l.Token, map[string]any{"type": "rotate", "session_id": v.SessionID}, uaIPhone)
	}
	h.visit(t, l.Token, map[string]any{"type": "ar_launch", "session_id": v.SessionID, "duration_ms": 8000}, uaIPhone)
	h.visit(t, l.Token, map[string]any{"type": "ar_launch", "session_id": v.SessionID}, uaIPhone)
	h.visit(t, l.Token, map[string]any{"type": "cta_click", "session_id": v.SessionID, "duration_ms": 9000}, uaIPhone)
	s = sessionByID(t, h, v.SessionID)
	if s.Rotations != 3 || !s.ARLaunched || s.ARLaunches != 2 || !s.CTAClicked || s.CTAClicks != 1 || s.DurationMS != 9000 {
		t.Fatalf("session = %+v", s)
	}
	if !s.LastEventAt.Equal(h.env.Clock.Now()) {
		t.Fatalf("last_event_at = %v", s.LastEventAt)
	}
	// the duration never shrinks, and a forged one is clamped to the wall clock (10s elapsed + 5s slack)
	h.visit(t, l.Token, map[string]any{"type": "heartbeat", "session_id": v.SessionID, "duration_ms": 100}, uaIPhone)
	h.visit(t, l.Token, map[string]any{"type": "heartbeat", "session_id": v.SessionID, "duration_ms": 86_000_000}, uaIPhone)
	if s = sessionByID(t, h, v.SessionID); s.DurationMS != 15000 {
		t.Fatalf("duration = %d, want 15000 (clamped)", s.DurationMS)
	}
	if got := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "GET", "/share-links/"+l.ID.String(), nil), 200); got.ViewsCount != 1 {
		t.Fatalf("views_count = %d: only the start of a visit counts", got.ViewsCount)
	}
}

func TestVisitSessionJoining(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)

	// a non-view event without a session id starts a visit when there is none, and joins the latest one after
	first := h.visit(t, l.Token, map[string]any{"type": "rotate"}, uaAndroid)
	if !first.Started {
		t.Fatalf("first event = %+v", first)
	}
	h.advance(5 * time.Minute)
	joined := h.visit(t, l.Token, map[string]any{"type": "ar_launch"}, uaAndroid)
	if joined.Started || *joined.SessionID != *first.SessionID {
		t.Fatalf("event within the session window = %+v, want to join %s", joined, first.SessionID)
	}
	// a view with no session id is always a new visit (the customer opened the page again)
	view := h.visit(t, l.Token, map[string]any{"type": "view"}, uaAndroid)
	if !view.Started || *view.SessionID == *first.SessionID {
		t.Fatalf("view = %+v", view)
	}
	// the window is a setting: 30 minutes by default
	h.advance(31 * time.Minute)
	late := h.visit(t, l.Token, map[string]any{"type": "rotate"}, uaAndroid)
	if !late.Started {
		t.Fatalf("event after the window = %+v, want a new visit", late)
	}
	h.set(t, map[string]any{"session_window_minutes": 120})
	h.advance(90 * time.Minute)
	if again := h.visit(t, l.Token, map[string]any{"type": "rotate"}, uaAndroid); again.Started {
		t.Fatalf("with a 120-minute window the event must join: %+v", again)
	}
	if n := len(h.sessions(t)); n != 3 {
		t.Fatalf("sessions = %d, want 3", n)
	}
}

func TestVisitRejectsForeignAndInvalidEvents(t *testing.T) {
	h := setup(t)
	a := h.shareLink(t, h.hoodie.ID, nil)
	b := h.shareLink(t, h.hoodie.ID, nil)
	mine := h.visit(t, a.Token, map[string]any{"type": "view"}, uaIPhone)

	// a session id of another link (or an unknown one) is "not found": one customer cannot write into another's visit
	for _, sid := range []uuid.UUID{*mine.SessionID, uuid.New()} {
		rec := h.pub(t, "POST", "/experiences/"+b.Token+"/events", map[string]any{"type": "rotate", "session_id": sid}, "User-Agent", uaIPhone)
		testkit.Problem(t, rec, 404, "session_not_found")
	}
	if s := sessionByID(t, h, mine.SessionID); s.Rotations != 0 {
		t.Fatal("a foreign event changed the visit")
	}

	for name, body := range map[string]map[string]any{
		"unknown type":        {"type": "purchase"},
		"no type":             {},
		"negative duration":   {"type": "view", "duration_ms": -1},
		"huge duration":       {"type": "view", "duration_ms": 90_000_000},
		"nil session id":      {"type": "view", "session_id": uuid.Nil.String()},
		"unknown member":      {"type": "view", "admin": true},
		"duration as string":  {"type": "view", "duration_ms": "5"},
		"session id not uuid": {"type": "view", "session_id": "abc"},
	} {
		rec := h.pub(t, "POST", "/experiences/"+a.Token+"/events", body, "User-Agent", uaIPhone)
		if rec.Code != 400 {
			t.Errorf("%s: status %d, want 400 (%s)", name, rec.Code, rec.Body.String())
		}
	}
	// an unparsable body is a 400 too
	if rec := h.pub(t, "POST", "/experiences/"+a.Token+"/events", "{not json", "User-Agent", uaIPhone); rec.Code != 400 {
		t.Errorf("garbage body: %d", rec.Code)
	}
	if n := len(h.sessions(t)); n != 1 {
		t.Fatalf("sessions = %d, want 1: rejected events must leave nothing behind", n)
	}
}

func TestVisitDeviceClassification(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)
	for _, ua := range []string{uaIPhone, uaAndroid, uaDesktop, ""} {
		h.visit(t, l.Token, map[string]any{"type": "view"}, ua)
	}
	got := map[string]int{}
	for _, s := range h.sessions(t) {
		got[s.Device+"/"+s.OS]++
	}
	want := map[string]int{"mobile/ios": 1, "mobile/android": 1, "desktop/windows": 1, "unknown/other": 1}
	for k, n := range want {
		if got[k] != n {
			t.Errorf("sessions by device/os = %v, want %v", got, want)
			break
		}
	}
	// nothing identifying is stored: the table has no ip / user-agent column
	var cols int
	err := h.env.DB.InTenantReadTx(context.Background(), h.tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM information_schema.columns
			WHERE table_schema = 'try' AND table_name = 'sessions' AND column_name IN ('ip','ip_address','user_agent','ua','fingerprint')`).Scan(&cols)
	})
	if err != nil || cols != 0 {
		t.Fatalf("sessions stores identifying columns (%d, err %v)", cols, err)
	}
}

func TestVisitBotsAreNotCustomers(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)
	res := h.visit(t, l.Token, map[string]any{"type": "view"}, uaBot)
	if res.Recorded || res.Reason != "bot" || res.SessionID != nil {
		t.Fatalf("bot = %+v", res)
	}
	if n := len(h.sessions(t)); n != 0 {
		t.Fatalf("a link-preview fetch created %d sessions", n)
	}
	if got := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "GET", "/share-links/"+l.ID.String(), nil), 200); got.ViewsCount != 0 || got.OpenedAt != nil {
		t.Fatalf("a link-preview fetch opened the link: %+v", got)
	}
	// bots cannot mint cart links either
	testkit.Problem(t, h.pub(t, "POST", "/experiences/"+l.Token+"/checkout", nil, "User-Agent", uaBot), 403, "not_available")
	if h.links.count() != 0 {
		t.Fatal("a bot got a cart link")
	}
	// an invalid token is still 404 for a bot: events are checked for the link first
	testkit.Problem(t, h.pub(t, "POST", "/experiences/nope/events", map[string]any{"type": "view"}, "User-Agent", uaBot), 404, "link_not_found")
}

func TestVisitRateLimits(t *testing.T) {
	h := setup(t)
	h.set(t, map[string]any{"events_per_link_per_hour": 4, "sessions_per_link_per_hour": 2})
	l := h.shareLink(t, h.hoodie.ID, nil)
	other := h.shareLink(t, h.hoodie.ID, nil)

	h.visit(t, l.Token, map[string]any{"type": "view"}, uaIPhone)
	h.visit(t, l.Token, map[string]any{"type": "view"}, uaIPhone) // second visit: allowed
	rec := h.pub(t, "POST", "/experiences/"+l.Token+"/events", map[string]any{"type": "view"}, "User-Agent", uaIPhone)
	testkit.Problem(t, rec, 429, "rate_limited") // third visit within the hour on one link
	h.visit(t, l.Token, map[string]any{"type": "rotate"}, uaIPhone)
	// the 5th event of the hour on this link is refused, whatever it is
	rec = h.pub(t, "POST", "/experiences/"+l.Token+"/events", map[string]any{"type": "rotate"}, "User-Agent", uaIPhone)
	testkit.Problem(t, rec, 429, "rate_limited")
	// the budget is per link: another link is unaffected
	testkit.Status(t, h.pub(t, "POST", "/experiences/"+other.Token+"/events", map[string]any{"type": "view"}, "User-Agent", uaIPhone), 200)
	// 0 switches the limit off
	h.set(t, map[string]any{"events_per_link_per_hour": 0, "sessions_per_link_per_hour": 0})
	for i := 0; i < 8; i++ {
		testkit.Status(t, h.pub(t, "POST", "/experiences/"+l.Token+"/events", map[string]any{"type": "view"}, "User-Agent", uaIPhone), 200)
	}
}

func TestVisitOnExpiredLink(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, map[string]any{"ttl_hours": 1})
	h.visit(t, l.Token, map[string]any{"type": "view"}, uaIPhone)
	h.advance(61 * time.Minute)
	testkit.Problem(t, h.experience(t, l.Token), 404, "link_expired")
	testkit.Problem(t, h.pub(t, "POST", "/experiences/"+l.Token+"/events", map[string]any{"type": "rotate"}, "User-Agent", uaIPhone), 404, "link_expired")
	// the history of the visit is kept for the merchant
	if n := len(h.sessions(t)); n != 1 {
		t.Fatalf("sessions = %d", n)
	}
}

func TestCheckoutAndConversion(t *testing.T) {
	h := setup(t)
	h.set(t, map[string]any{"cta_prefetch": false})
	c := h.crm.add("Nusrat Jahan", "+8801712345678")
	l := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links", map[string]any{"product_id": h.hoodie.ID, "contact_id": c.ID}), 201)

	v := h.visit(t, l.Token, map[string]any{"type": "view"}, uaIPhone)
	h.visit(t, l.Token, map[string]any{"type": "ar_launch", "session_id": v.SessionID}, uaIPhone)
	res := testkit.StatusJSON[try.CheckoutResult](t, h.pub(t, "POST", "/experiences/"+l.Token+"/checkout", map[string]any{"session_id": v.SessionID}, "User-Agent", uaIPhone), 200)
	if res.URL != "https://shop.example.test/o/cart-token-1" || res.SessionID == nil || *res.SessionID != *v.SessionID {
		t.Fatalf("checkout = %+v", res)
	}
	in := h.links.last()
	if in.ConversationID != "try:"+l.ID.String()+":"+v.SessionID.String() || in.ContactID == nil || *in.ContactID != c.ID || in.Cart[0].ProductID != h.hoodie.ID {
		t.Fatalf("cart link input = %+v", in)
	}
	if s := sessionByID(t, h, v.SessionID); !s.CTAClicked || s.CTAClicks != 1 || s.Converted {
		t.Fatalf("session after the tap = %+v", s)
	}

	// checkout reports the order: the visit converts
	orderID := uuid.New()
	completed := map[string]any{"jti": uuid.NewString(), "order_id": orderID, "purpose": "checkout", "outcome": "order_created", "conversation_id": in.ConversationID}
	h.publish(t, "checkout.link.completed", completed)
	h.env.Drain(t)
	s := sessionByID(t, h, v.SessionID)
	if !s.Converted || s.ConvertedAt == nil || !s.ConvertedAt.Equal(h.env.Clock.Now()) {
		t.Fatalf("session after the order = %+v", s)
	}
	ev := h.events(t, "try.session.converted")
	if len(ev) != 1 || ev[0].Subject != v.SessionID.String() {
		t.Fatalf("events = %+v", ev)
	}
	for k, want := range map[string]any{"session_id": v.SessionID.String(), "link_id": l.ID.String(), "product_id": h.hoodie.ID.String(),
		"contact_id": c.ID.String(), "order_id": orderID.String(), "device": "mobile", "ar_launched": true} {
		if ev[0].Data[k] != want {
			t.Errorf("payload %s = %v, want %v", k, ev[0].Data[k], want)
		}
	}

	// redelivery and a second completion of the same visit change nothing
	h.publish(t, "checkout.link.completed", completed)
	h.env.Drain(t)
	if n := len(h.events(t, "try.session.converted")); n != 1 {
		t.Fatalf("converted events after a redelivery = %d, want 1", n)
	}
	an := testkit.StatusJSON[try.Analytics](t, h.api(t, "viewer", "GET", "/analytics", nil), 200)
	if an.Totals.Conversions != 1 {
		t.Fatalf("conversions = %d", an.Totals.Conversions)
	}
}

func TestConversionAttributionRules(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil) // prefetch on: the cart link names the share link, not the visit
	complete := func(conversation, outcome string) {
		data := map[string]any{"jti": uuid.NewString(), "order_id": uuid.NewString(), "conversation_id": conversation}
		if outcome != "" {
			data["outcome"] = outcome
		}
		h.publish(t, "checkout.link.completed", data)
		h.env.Drain(t)
	}
	conv := "try:" + l.ID.String()

	// no visit tapped the button: nothing to attribute
	v1 := h.visit(t, l.Token, map[string]any{"type": "view"}, uaIPhone)
	complete(conv, "order_created")
	if sessionByID(t, h, v1.SessionID).Converted {
		t.Fatal("a visit that never tapped the order button was credited with an order")
	}
	// other conversations and advance-fee payments are not purchases of the viewed product
	h.visit(t, l.Token, map[string]any{"type": "cta_click", "session_id": v1.SessionID}, uaIPhone)
	complete("demo-conv-001", "order_created")
	complete("play:"+l.ID.String(), "order_created")
	complete("try:not-a-uuid", "order_created")
	complete("", "")
	complete(conv, "advance_paid")
	if sessionByID(t, h, v1.SessionID).Converted {
		t.Fatal("an unrelated completion converted the visit")
	}
	// the link-level reference credits the latest visit that tapped the button
	v2 := h.visit(t, l.Token, map[string]any{"type": "view"}, uaAndroid)
	h.advance(time.Minute)
	h.visit(t, l.Token, map[string]any{"type": "cta_click", "session_id": v2.SessionID}, uaAndroid)
	complete(conv, "order_created")
	if !sessionByID(t, h, v2.SessionID).Converted || sessionByID(t, h, v1.SessionID).Converted {
		t.Fatal("the latest button-tapping visit must be credited, not an older one")
	}
	// ... then the older one on a second order, and then nothing is left
	complete(conv, "order_updated")
	if !sessionByID(t, h, v1.SessionID).Converted {
		t.Fatal("the second order must credit the remaining button-tapping visit")
	}
	complete(conv, "order_created")
	if n := len(h.events(t, "try.session.converted")); n != 2 {
		t.Fatalf("converted events = %d, want 2", n)
	}
	// a session id that belongs to another link is ignored
	other := h.shareLink(t, h.hoodie.ID, nil)
	ov := h.visit(t, other.Token, map[string]any{"type": "cta_click"}, uaIPhone)
	complete("try:"+l.ID.String()+":"+ov.SessionID.String(), "order_created")
	if sessionByID(t, h, ov.SessionID).Converted {
		t.Fatal("a forged conversation reference credited another link's visit")
	}
}

func TestCheckoutRefusals(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)

	h.set(t, map[string]any{"cta_enabled": false})
	testkit.Problem(t, h.pub(t, "POST", "/experiences/"+l.Token+"/checkout", nil, "User-Agent", uaIPhone), 422, "cta_disabled")
	h.set(t, map[string]any{"cta_enabled": true})

	// a product that stopped being sellable gets no cart link, and no tap is recorded for it
	h.cat.SetQuote(h.hoodie.ID, contracts.Quote{Price: h.hoodie.BasePrice, ListPrice: h.hoodie.BasePrice, Rule: "off_season", Available: false})
	testkit.Problem(t, h.pub(t, "POST", "/experiences/"+l.Token+"/checkout", nil, "User-Agent", uaIPhone), 422, "product_unavailable")
	h.cat.archive(h.hoodie.ID)
	testkit.Problem(t, h.pub(t, "POST", "/experiences/"+l.Token+"/checkout", nil, "User-Agent", uaIPhone), 422, "product_unavailable")
	if h.links.count() != 0 {
		t.Fatal("cart links were issued for an unsellable product")
	}

	// checkout failing: the customer did tap, so the tap is counted, and the error is the checkout's
	h2 := setup(t)
	l2 := h2.shareLink(t, h2.hoodie.ID, nil)
	h2.links.err = errors.New("checkout down")
	if rec := h2.pub(t, "POST", "/experiences/"+l2.Token+"/checkout", nil, "User-Agent", uaIPhone); rec.Code < 500 {
		t.Fatalf("checkout failure -> %d, want 5xx", rec.Code)
	}
	if n := h2.queryInt(t, `SELECT coalesce(sum(cta_clicks), 0)::int FROM try.sessions`); n != 1 {
		t.Fatalf("cta clicks = %d, want 1", n)
	}
	// a session id of someone else's visit is refused
	other := h2.shareLink(t, h2.hoodie.ID, nil)
	ov := h2.visit(t, other.Token, map[string]any{"type": "view"}, uaIPhone)
	testkit.Problem(t, h2.pub(t, "POST", "/experiences/"+l2.Token+"/checkout", map[string]any{"session_id": ov.SessionID}, "User-Agent", uaIPhone), 404, "session_not_found")
	testkit.Problem(t, h2.pub(t, "POST", "/experiences/"+l2.Token+"/checkout", map[string]any{"bogus": 1}, "User-Agent", uaIPhone), 400, "validation_failed")
}

func TestConsumersProductArchivedRevokesLinks(t *testing.T) {
	h := setup(t)
	a := h.shareLink(t, h.hoodie.ID, nil)
	b := h.shareLink(t, h.hoodie.ID, nil)
	keep := h.shareLink(t, h.jacket.ID, nil)
	// an already revoked link keeps its own reason
	testkit.Status(t, h.api(t, "admin", "POST", "/share-links/"+b.ID.String()+"/revoke", map[string]any{"reason": "mine"}), 200)

	data := map[string]any{"product_id": h.hoodie.ID, "sku": "DT-HOOD-001", "changed_fields": []string{"archived_at"}, "active": false}
	h.publish(t, "stock.product.archived", data)
	h.env.Drain(t)
	h.publish(t, "stock.product.archived", data) // redelivery
	h.env.Drain(t)

	testkit.Problem(t, h.experience(t, a.Token), 404, "link_revoked")
	testkit.Status(t, h.experience(t, keep.Token), 200)
	ga := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "GET", "/share-links/"+a.ID.String(), nil), 200)
	gb := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "GET", "/share-links/"+b.ID.String(), nil), 200)
	if ga.State != try.LinkRevoked || ga.RevokedReason != "product_archived" || gb.RevokedReason != "mine" {
		t.Fatalf("a = %s/%q b = %s/%q", ga.State, ga.RevokedReason, gb.State, gb.RevokedReason)
	}
	// a malformed event is dead-lettered instead of retried forever, and harms nothing
	h.publish(t, "stock.product.archived", map[string]any{"sku": "x"})
	h.env.Drain(t)
	var dead int
	err := h.env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.inbox WHERE consumer = 'try__revoke_links_on_product_archived' AND status = 'dead'`).Scan(&dead)
	})
	if err != nil || dead != 1 {
		t.Fatalf("dead letters = %d (err %v), want 1", dead, err)
	}
}

func TestConsumersContactMergedAndErased(t *testing.T) {
	h := setup(t)
	winner := h.crm.add("Nusrat", "+8801712345678")
	dup1, dup2 := uuid.New(), uuid.New()
	// links created for duplicate contacts before the merge (the fake resolves ids, so insert them directly)
	mk := func(contact uuid.UUID) try.ShareLink {
		h.crm.Mu.Lock()
		h.crm.ByID[contact] = contracts.Contact{ID: contact, Name: "dup"}
		h.crm.Mu.Unlock()
		return testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links", map[string]any{"product_id": h.hoodie.ID, "contact_id": contact, "label": "for " + contact.String()[:4]}), 201)
	}
	l1, l2 := mk(dup1), mk(dup2)

	h.publish(t, "crm.contact.merged", map[string]any{"winner_id": winner.ID, "merged_ids": []uuid.UUID{dup1, dup2}})
	h.env.Drain(t)
	for _, id := range []uuid.UUID{l1.ID, l2.ID} {
		g := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "GET", "/share-links/"+id.String(), nil), 200)
		if g.ContactID == nil || *g.ContactID != winner.ID {
			t.Fatalf("link %s contact = %v, want the survivor", id, g.ContactID)
		}
	}
	// the survivor's links are found by the survivor's id now
	byContact := testkit.StatusJSON[httpx.Page[try.ShareLink]](t, h.api(t, "admin", "GET", "/share-links?contact_id="+winner.ID.String(), nil), 200)
	if len(byContact.Data) != 2 {
		t.Fatalf("links of the survivor = %d, want 2", len(byContact.Data))
	}

	// a plain archive keeps the links
	h.publish(t, "crm.contact.archived", map[string]any{"contact_id": winner.ID, "reason": "archived"})
	h.env.Drain(t)
	if g := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "GET", "/share-links/"+l1.ID.String(), nil), 200); g.State != try.LinkActive || g.ContactID == nil {
		t.Fatalf("an archive must not touch the links: %+v", g)
	}
	// erasure (data-subject request): no contact reference, no free-text label, and the link stops working
	h.publish(t, "crm.contact.archived", map[string]any{"contact_id": winner.ID, "reason": "erasure"})
	h.env.Drain(t)
	for _, l := range []try.ShareLink{l1, l2} {
		g := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "GET", "/share-links/"+l.ID.String(), nil), 200)
		if g.ContactID != nil || g.Label != "" || g.State != try.LinkRevoked || g.RevokedReason != "contact_erased" {
			t.Fatalf("after erasure: %+v", g)
		}
		testkit.Problem(t, h.experience(t, l.Token), 404, "link_revoked")
	}
}

func TestAnalytics(t *testing.T) {
	h := setup(t)
	la := h.shareLink(t, h.hoodie.ID, nil)
	lb := h.shareLink(t, h.jacket.ID, nil)

	// hoodie: an iPhone visit that rotates, launches AR, taps the button and orders; an Android visit that only
	// looks; a desktop visit that only opens the page. jacket: one iPhone visit that taps the button.
	s1 := h.visit(t, la.Token, map[string]any{"type": "view"}, uaIPhone)
	h.visit(t, la.Token, map[string]any{"type": "rotate", "session_id": s1.SessionID}, uaIPhone)
	h.visit(t, la.Token, map[string]any{"type": "ar_launch", "session_id": s1.SessionID, "duration_ms": 4000}, uaIPhone)
	h.advance(20 * time.Second)
	h.visit(t, la.Token, map[string]any{"type": "cta_click", "session_id": s1.SessionID, "duration_ms": 20000}, uaIPhone)
	s2 := h.visit(t, la.Token, map[string]any{"type": "view"}, uaAndroid)
	h.visit(t, la.Token, map[string]any{"type": "rotate", "session_id": s2.SessionID}, uaAndroid)
	h.visit(t, la.Token, map[string]any{"type": "view"}, uaDesktop)
	s4 := h.visit(t, lb.Token, map[string]any{"type": "view"}, uaIPhone)
	h.visit(t, lb.Token, map[string]any{"type": "cta_click", "session_id": s4.SessionID}, uaIPhone)
	h.publish(t, "checkout.link.completed", map[string]any{"jti": uuid.NewString(), "order_id": uuid.NewString(), "outcome": "order_created",
		"conversation_id": "try:" + la.ID.String() + ":" + s1.SessionID.String()})
	h.env.Drain(t)

	an := testkit.StatusJSON[try.Analytics](t, h.api(t, "viewer", "GET", "/analytics", nil), 200)
	tot := an.Totals
	if tot.Views != 4 || tot.Links != 2 || tot.ARSessions != 1 || tot.ARLaunches != 1 || tot.CTASessions != 2 || tot.CTAClicks != 2 || tot.Conversions != 1 {
		t.Fatalf("totals = %+v", tot)
	}
	if tot.ARRateBP != 2500 || tot.CTARateBP != 5000 || tot.ConversionRateBP != 2500 || tot.CTAConversionRateBP != 5000 {
		t.Fatalf("rates = %+v", tot)
	}
	if tot.AvgDurationMS != 5000 { // 20000 over 4 visits
		t.Fatalf("avg duration = %d", tot.AvgDurationMS)
	}
	if len(an.Products) != 2 || an.Products[0].ProductID != h.hoodie.ID || an.Products[0].Views != 3 || an.Products[0].Name != "Fleece Hoodie" || an.Products[0].SKU != "DT-HOOD-001" ||
		an.Products[0].ARRateBP != 3333 || an.Products[0].CTARateBP != 3333 || an.Products[1].ProductID != h.jacket.ID || an.Products[1].CTARateBP != 10000 || an.Products[1].Conversions != 0 {
		t.Fatalf("products = %+v", an.Products)
	}
	dev := map[string]int64{}
	for _, d := range an.Devices {
		dev[d.Key] = d.Views
	}
	os := map[string]int64{}
	for _, d := range an.OS {
		os[d.Key] = d.Views
	}
	if dev["mobile"] != 3 || dev["desktop"] != 1 || os["ios"] != 2 || os["android"] != 1 || os["windows"] != 1 {
		t.Fatalf("devices = %v os = %v", dev, os)
	}
	// 30 Dhaka days (no workspace port: Asia/Dhaka, BUG-1043), zero-filled, today holds everything
	if an.Timezone != "Asia/Dhaka" || len(an.Daily) != 30 || an.Daily[29].Day != "2026-11-18" || an.Daily[29].Views != 4 || an.Daily[0].Day != "2026-10-20" || an.Daily[0].Views != 0 {
		t.Fatalf("daily = first %+v last %+v len %d", an.Daily[0], an.Daily[len(an.Daily)-1], len(an.Daily))
	}

	// product filter and ranges
	af := testkit.StatusJSON[try.Analytics](t, h.api(t, "viewer", "GET", "/analytics?product_id="+h.jacket.ID.String(), nil), 200)
	if af.Totals.Views != 1 || len(af.Products) != 1 || af.Totals.CTASessions != 1 {
		t.Fatalf("product filter = %+v", af.Totals)
	}
	past := testkit.StatusJSON[try.Analytics](t, h.api(t, "viewer", "GET", "/analytics?from=2026-10-01&to=2026-10-31", nil), 200)
	if past.Totals.Views != 0 || len(past.Daily) != 31 || past.Totals.ARRateBP != 0 {
		t.Fatalf("empty range = %+v daily %d", past.Totals, len(past.Daily))
	}
	// the whole of today counts when `to` is a date
	today := testkit.StatusJSON[try.Analytics](t, h.api(t, "viewer", "GET", "/analytics?from=2026-11-18&to=2026-11-18", nil), 200)
	if today.Totals.Views != 4 || len(today.Daily) != 1 {
		t.Fatalf("one-day range = %+v", today.Totals)
	}
	if lim := testkit.StatusJSON[try.Analytics](t, h.api(t, "viewer", "GET", "/analytics?limit=1", nil), 200); len(lim.Products) != 1 {
		t.Fatalf("limit=1 -> %d products", len(lim.Products))
	}
	for _, bad := range []string{"?from=yesterday", "?from=2026-11-05&to=2026-11-01", "?from=2024-01-01&to=2026-11-01", "?limit=0", "?limit=101", "?product_id=x"} {
		if rec := h.api(t, "viewer", "GET", "/analytics"+bad, nil); rec.Code != 400 {
			t.Errorf("GET /analytics%s = %d, want 400", bad, rec.Code)
		}
	}
	// product names are best effort: a catalog outage leaves them blank, the numbers stay
	h.cat.getErr = errors.New("down")
	blank := testkit.StatusJSON[try.Analytics](t, h.api(t, "viewer", "GET", "/analytics", nil), 200)
	if blank.Totals.Views != 4 || blank.Products[0].Name != "" {
		t.Fatalf("catalog outage = %+v", blank.Products[0])
	}
}

func TestSessionList(t *testing.T) {
	h := setup(t)
	c := h.crm.add("Rahim", "+8801812345678")
	la := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links", map[string]any{"product_id": h.hoodie.ID, "contact_id": c.ID}), 201)
	lb := h.shareLink(t, h.jacket.ID, nil)
	s1 := h.visit(t, la.Token, map[string]any{"type": "view"}, uaIPhone)
	h.advance(time.Minute)
	h.visit(t, lb.Token, map[string]any{"type": "view"}, uaDesktop)
	h.visit(t, la.Token, map[string]any{"type": "cta_click", "session_id": s1.SessionID}, uaIPhone)
	h.publish(t, "checkout.link.completed", map[string]any{"jti": uuid.NewString(), "order_id": uuid.NewString(), "outcome": "order_created",
		"conversation_id": "try:" + la.ID.String() + ":" + s1.SessionID.String()})
	h.env.Drain(t)

	list := func(q string) []try.Session {
		return testkit.StatusJSON[httpx.Page[try.Session]](t, h.api(t, "viewer", "GET", "/sessions"+q, nil), 200).Data
	}
	all := list("")
	if len(all) != 2 || all[0].LinkID != lb.ID {
		t.Fatalf("newest first: %+v", all)
	}
	if got := list("?product_id=" + h.hoodie.ID.String()); len(got) != 1 || got[0].ID != *s1.SessionID || got[0].ContactID == nil || *got[0].ContactID != c.ID {
		t.Fatalf("product filter: %+v", got)
	}
	if got := list("?device=desktop"); len(got) != 1 || got[0].LinkID != lb.ID {
		t.Fatalf("device filter: %+v", got)
	}
	if got := list("?converted=true"); len(got) != 1 || got[0].ID != *s1.SessionID {
		t.Fatalf("converted filter: %+v", got)
	}
	if got := list("?converted=false"); len(got) != 1 || got[0].LinkID != lb.ID {
		t.Fatalf("converted=false filter: %+v", got)
	}
	if got := list("?link_id=" + la.ID.String()); len(got) != 1 {
		t.Fatalf("link filter: %+v", got)
	}
	for _, bad := range []string{"?device=fridge", "?converted=maybe", "?link_id=x"} {
		if rec := h.api(t, "viewer", "GET", "/sessions"+bad, nil); rec.Code != 400 {
			t.Errorf("GET /sessions%s = %d, want 400", bad, rec.Code)
		}
	}
}
