package try_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/modules/try"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func TestShareLinkCreate(t *testing.T) {
	h := setup(t)
	now := h.env.Clock.Now()

	l := h.shareLink(t, h.hoodie.ID, map[string]any{"label": "  For Nusrat  ", "channel": "whatsapp"})
	if l.ProductID != h.hoodie.ID || l.Label != "For Nusrat" || l.Channel != "whatsapp" || l.State != try.LinkActive || l.ViewsCount != 0 || l.OpenedAt != nil {
		t.Fatalf("link = %+v", l)
	}
	if want := now.Add(168 * time.Hour); !l.ExpiresAt.Equal(want) {
		t.Fatalf("expires_at = %v, want %v (share_link_ttl_hours 168)", l.ExpiresAt, want)
	}
	if want := "http://localhost:5175/try/" + l.Token; l.URL != want {
		t.Fatalf("url = %q, want %q", l.URL, want)
	}
	if len(l.Token) != 71 {
		t.Fatalf("token length = %d", len(l.Token))
	}
	// the token is never stored, only its hash, and the page resolves with it
	if n := h.queryInt(t, `SELECT count(*) FROM try.share_links WHERE token_hash = $1`, hashHex(l.Token)); n != 1 {
		t.Fatalf("token hash not stored (rows %d)", n)
	}
	if n := h.queryInt(t, `SELECT count(*) FROM try.share_links WHERE token_hash = $1 OR label = $1`, l.Token); n != 0 {
		t.Fatal("the raw token was stored")
	}
	testkit.Status(t, h.experience(t, l.Token), 200)

	// event: ids only, never the token
	ev := h.events(t, "try.share_link.")
	if len(ev) != 1 || ev[0].Type != "try.share_link.created" || ev[0].Subject != l.ID.String() {
		t.Fatalf("events = %+v", ev)
	}
	for k, want := range map[string]any{"link_id": l.ID.String(), "product_id": h.hoodie.ID.String(), "channel": "whatsapp"} {
		if ev[0].Data[k] != want {
			t.Errorf("payload %s = %v, want %v", k, ev[0].Data[k], want)
		}
	}
	for k, v := range ev[0].Data {
		if s, ok := v.(string); ok && (strings.Contains(s, l.Token) || strings.Contains(strings.ToLower(k), "token") || strings.Contains(strings.ToLower(k), "url")) {
			t.Errorf("the event leaks the link secret in %q", k)
		}
	}

	// the daily clean-up chain was started for the tenant
	if jobs := countJobs(t, h, try.JobMaintenance); jobs != 1 {
		t.Fatalf("maintenance jobs = %d, want 1", jobs)
	}
	// a second link does not start a second chain for the same day
	h.shareLink(t, h.jacket.ID, nil)
	if got := countJobs(t, h, try.JobMaintenance); got != 1 {
		t.Fatalf("maintenance jobs after a second link = %d, want 1", got)
	}
}

func TestShareLinkValidation(t *testing.T) {
	h := setup(t)
	c := h.crm.add("Nusrat Jahan", "+8801712345678")
	archived := h.cat.add("DT-OLD-001", "Old Jacket", 100000)
	h.cat.archive(archived.ID)

	cases := []struct {
		name   string
		body   map[string]any
		status int
		code   string
		field  string
	}{
		{"no product", map[string]any{}, 400, "validation_failed", "product_id"},
		{"unknown product", map[string]any{"product_id": uuid.NewString()}, 400, "validation_failed", "product_id"},
		{"archived product", map[string]any{"product_id": archived.ID}, 422, "product_unavailable", ""},
		{"unknown contact", map[string]any{"product_id": h.hoodie.ID, "contact_id": uuid.NewString()}, 400, "validation_failed", "contact_id"},
		{"bad channel", map[string]any{"product_id": h.hoodie.ID, "channel": "telegram"}, 400, "validation_failed", "channel"},
		{"ttl zero", map[string]any{"product_id": h.hoodie.ID, "ttl_hours": 0}, 400, "validation_failed", "ttl_hours"},
		{"ttl over cap", map[string]any{"product_id": h.hoodie.ID, "ttl_hours": 721}, 400, "validation_failed", "ttl_hours"},
		{"long label", map[string]any{"product_id": h.hoodie.ID, "label": strings.Repeat("x", 201)}, 400, "validation_failed", "label"},
		{"unknown member", map[string]any{"product_id": h.hoodie.ID, "token": "x"}, 400, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.api(t, "admin", "POST", "/share-links", tc.body)
			testkit.Status(t, rec, tc.status)
			if tc.code != "" && testkit.ProblemCode(rec) != tc.code {
				t.Fatalf("code = %q, want %q: %s", testkit.ProblemCode(rec), tc.code, rec.Body.String())
			}
			if tc.field != "" && !strings.Contains(rec.Body.String(), `"`+tc.field+`"`) {
				t.Fatalf("no error on field %s: %s", tc.field, rec.Body.String())
			}
		})
	}
	// a known contact is accepted, and a custom ttl within the cap is honoured
	l := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links", map[string]any{"product_id": h.hoodie.ID, "contact_id": c.ID, "ttl_hours": 24}), 201)
	if l.ContactID == nil || *l.ContactID != c.ID || !l.ExpiresAt.Equal(h.env.Clock.Now().Add(24*time.Hour)) {
		t.Fatalf("link = %+v", l)
	}
	if n := h.queryInt(t, `SELECT count(*) FROM try.share_links`); n != 1 {
		t.Fatalf("%d links stored (rejected requests must not leave rows)", n)
	}
}

func TestShareLinkSettingsTTL(t *testing.T) {
	h := setup(t)
	h.set(t, map[string]any{"share_link_ttl_hours": 48, "max_share_link_ttl_hours": 72, "public_base_url": "https://try.dhakathreads.test/", "link_path_prefix": "/v"})
	l := h.shareLink(t, h.hoodie.ID, nil)
	if !l.ExpiresAt.Equal(h.env.Clock.Now().Add(48 * time.Hour)) {
		t.Fatalf("default ttl ignored: %v", l.ExpiresAt)
	}
	if l.URL != "https://try.dhakathreads.test/v/"+l.Token {
		t.Fatalf("url = %q: public_base_url and link_path_prefix are settings", l.URL)
	}
	testkit.Status(t, h.api(t, "admin", "POST", "/share-links", map[string]any{"product_id": h.hoodie.ID, "ttl_hours": 73}), 400)
	testkit.Status(t, h.api(t, "admin", "POST", "/share-links", map[string]any{"product_id": h.hoodie.ID, "ttl_hours": 72}), 201)
}

func TestShareLinkReuseForSameContact(t *testing.T) {
	h := setup(t)
	c := h.crm.add("Rahim", "+8801812345678")
	body := map[string]any{"product_id": h.hoodie.ID, "contact_id": c.ID}

	first := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links", body), 201)
	// pressing "send the viewer" twice must not mint a duplicate: 200 with the same link and the same url
	rec := h.api(t, "admin", "POST", "/share-links", body)
	second := testkit.StatusJSON[try.ShareLink](t, rec, 200)
	if second.ID != first.ID || second.URL != first.URL || second.Token != first.Token {
		t.Fatalf("second = %+v, want the first link again", second)
	}
	// UI review 2026-12-01: the body says it was reused (the SDK hides the 200 vs 201)
	if first.Reused == nil || *first.Reused || second.Reused == nil || !*second.Reused {
		t.Fatalf("reused flags: first %v second %v", first.Reused, second.Reused)
	}
	if n := h.queryInt(t, `SELECT count(*) FROM try.share_links`); n != 1 {
		t.Fatalf("links = %d, want 1", n)
	}
	if n := len(h.events(t, "try.share_link.")); n != 1 {
		t.Fatalf("events = %d, want 1 (a reuse is not a new link)", n)
	}
	// without a contact a link is always new
	if a, b := h.shareLink(t, h.hoodie.ID, nil), h.shareLink(t, h.hoodie.ID, nil); a.ID == b.ID {
		t.Fatal("anonymous links must not be merged")
	}
	// another product for the same contact is a new link
	other := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links", map[string]any{"product_id": h.jacket.ID, "contact_id": c.ID}), 201)
	if other.ID == first.ID {
		t.Fatal("different product, same link")
	}
	// when less than half of its life is left a fresh link is minted
	h.advance(100 * time.Hour) // 168h link: 68h left, under half
	third := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links", body), 201)
	if third.ID == first.ID {
		t.Fatal("a link that is more than half spent must be replaced")
	}
	// a revoked link is never reused
	testkit.Status(t, h.api(t, "admin", "POST", "/share-links/"+third.ID.String()+"/revoke", nil), 200)
	fourth := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links", body), 201)
	if fourth.ID == third.ID {
		t.Fatal("a revoked link was handed out again")
	}
}

func TestShareLinkContactMergedResolvesToSurvivor(t *testing.T) {
	h := setup(t)
	winner := h.crm.add("Nusrat", "+8801712345678")
	loser := uuid.New()
	h.crm.Mu.Lock()
	h.crm.Merged[loser] = winner.ID
	h.crm.Mu.Unlock()
	l := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links", map[string]any{"product_id": h.hoodie.ID, "contact_id": loser}), 201)
	if l.ContactID == nil || *l.ContactID != winner.ID {
		t.Fatalf("contact = %v, want the surviving contact %s", l.ContactID, winner.ID)
	}
}

func TestShareLinkRevoke(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)
	testkit.Status(t, h.experience(t, l.Token), 200)

	r := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links/"+l.ID.String()+"/revoke", map[string]any{"reason": "posted in a public group"}), 200)
	if r.State != try.LinkRevoked || r.RevokedAt == nil || r.RevokedReason != "posted in a public group" {
		t.Fatalf("revoked = %+v", r)
	}
	if r.Token != "" || r.URL != "" {
		t.Fatal("a dead link must not hand out its url")
	}
	testkit.Problem(t, h.experience(t, l.Token), 404, "link_revoked")
	testkit.Problem(t, h.pub(t, "POST", "/experiences/"+l.Token+"/events", map[string]any{"type": "view"}), 404, "link_revoked")
	testkit.Problem(t, h.pub(t, "POST", "/experiences/"+l.Token+"/checkout", nil), 404, "link_revoked")

	// idempotent: revoking again keeps the first reason and time
	again := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links/"+l.ID.String()+"/revoke", map[string]any{"reason": "second"}), 200)
	if again.RevokedReason != "posted in a public group" || !again.RevokedAt.Equal(*r.RevokedAt) {
		t.Fatalf("second revoke changed the record: %+v", again)
	}
	// no body at all is fine; a default reason is recorded
	l2 := h.shareLink(t, h.jacket.ID, nil)
	r2 := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links/"+l2.ID.String()+"/revoke", nil), 200)
	if r2.RevokedReason == "" {
		t.Fatal("no default revoke reason")
	}
	testkit.Status(t, h.api(t, "admin", "POST", "/share-links/"+l2.ID.String()+"/revoke", map[string]any{"reason": strings.Repeat("x", 201)}), 400)
	testkit.Problem(t, h.api(t, "admin", "POST", "/share-links/"+uuid.NewString()+"/revoke", nil), 404, "not_found")
}

func TestShareLinkListAndSecretVisibility(t *testing.T) {
	h := setup(t)
	a := h.shareLink(t, h.hoodie.ID, nil)
	h.advance(time.Minute)
	b := h.shareLink(t, h.jacket.ID, map[string]any{"ttl_hours": 1})
	h.advance(time.Minute)
	c := h.shareLink(t, h.hoodie.ID, nil)
	testkit.Status(t, h.api(t, "admin", "POST", "/share-links/"+c.ID.String()+"/revoke", nil), 200)
	h.advance(2 * time.Hour) // b expires

	list := func(role, q string) httpx.Page[try.ShareLink] {
		return testkit.StatusJSON[httpx.Page[try.ShareLink]](t, h.api(t, role, "GET", "/share-links"+q, nil), 200)
	}
	all := list("admin", "")
	if len(all.Data) != 3 || all.Data[0].ID != c.ID || all.Data[2].ID != a.ID {
		t.Fatalf("list must be newest first: %+v", all.Data)
	}
	states := map[uuid.UUID]string{}
	for _, l := range all.Data {
		states[l.ID] = l.State
	}
	if states[a.ID] != try.LinkActive || states[b.ID] != try.LinkExpired || states[c.ID] != try.LinkRevoked {
		t.Fatalf("states = %v", states)
	}
	for _, s := range []struct {
		state string
		id    uuid.UUID
	}{{"active", a.ID}, {"expired", b.ID}, {"revoked", c.ID}} {
		if got := list("admin", "?state="+s.state).Data; len(got) != 1 || got[0].ID != s.id {
			t.Errorf("state=%s -> %v", s.state, got)
		}
	}
	if got := list("admin", "?product_id="+h.jacket.ID.String()).Data; len(got) != 1 || got[0].ID != b.ID {
		t.Errorf("product filter -> %v", got)
	}
	if pg := list("admin", "?limit=2"); len(pg.Data) != 2 || pg.NextCursor == "" {
		t.Errorf("paging: %+v", pg)
	}

	// the url / token are bearer secrets: only holders of try.link.manage see them, and only while the link works
	for _, l := range all.Data {
		if (l.ID == a.ID) != (l.URL != "" && l.Token != "") {
			t.Errorf("admin: link %s (%s) url=%q token=%q", l.ID, l.State, l.URL, l.Token)
		}
	}
	for _, role := range []string{"viewer", "warehouse"} {
		for _, l := range list(role, "").Data {
			if l.URL != "" || l.Token != "" {
				t.Errorf("%s sees the secret of link %s", role, l.ID)
			}
		}
		g := testkit.StatusJSON[try.ShareLink](t, h.api(t, role, "GET", "/share-links/"+a.ID.String(), nil), 200)
		if g.URL != "" || g.Token != "" {
			t.Errorf("%s sees the secret of a single link", role)
		}
	}
	g := testkit.StatusJSON[try.ShareLink](t, h.api(t, "marketer", "GET", "/share-links/"+a.ID.String(), nil), 200)
	if g.URL != a.URL || g.Token != a.Token {
		t.Errorf("the url must re-derive to the same value: %q vs %q", g.URL, a.URL)
	}
	// only link managers create or revoke; since 2026-12-01 the sales role manages try links too (rbac
	// try.link.*, the try.md platform request: agents send viewer links in chat like checkout links)
	if rec := h.api(t, "sales", "POST", "/share-links", map[string]any{"product_id": h.hoodie.ID}); rec.Code != 201 {
		t.Errorf("sales could not create a link: %d", rec.Code)
	}
	for _, role := range []string{"viewer", "warehouse"} {
		if rec := h.api(t, role, "POST", "/share-links", map[string]any{"product_id": h.hoodie.ID}); rec.Code != 403 {
			t.Errorf("%s created a link: %d", role, rec.Code)
		}
		if rec := h.api(t, role, "POST", "/share-links/"+a.ID.String()+"/revoke", nil); rec.Code != 403 {
			t.Errorf("%s revoked a link: %d", role, rec.Code)
		}
	}
	for _, bad := range []string{"?state=dead", "?product_id=x", "?contact_id=x"} {
		if rec := h.api(t, "admin", "GET", "/share-links"+bad, nil); rec.Code != 400 {
			t.Errorf("GET /share-links%s = %d, want 400", bad, rec.Code)
		}
	}
}

func TestShareLinkListByContact(t *testing.T) {
	h := setup(t)
	c := h.crm.add("Rahim", "+8801812345678")
	testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links", map[string]any{"product_id": h.hoodie.ID, "contact_id": c.ID}), 201)
	h.shareLink(t, h.hoodie.ID, nil)
	got := testkit.StatusJSON[httpx.Page[try.ShareLink]](t, h.api(t, "admin", "GET", "/share-links?contact_id="+c.ID.String(), nil), 200)
	if len(got.Data) != 1 || got.Data[0].ContactID == nil || *got.Data[0].ContactID != c.ID {
		t.Fatalf("contact filter -> %+v", got.Data)
	}
}

func TestShareLinkCatalogDown(t *testing.T) {
	h := setup(t)
	// without the catalog we cannot tell whether the product exists: refuse rather than guess
	h.cat.getErr = contractsUnavailable()
	rec := h.api(t, "admin", "POST", "/share-links", map[string]any{"product_id": h.hoodie.ID})
	if rec.Code < 500 {
		t.Fatalf("status = %d with the catalog failing, want a 5xx; body %s", rec.Code, rec.Body.String())
	}
	if n := h.queryInt(t, `SELECT count(*) FROM try.share_links`); n != 0 {
		t.Fatal("a link was stored although the product could not be verified")
	}
}
