package checkout_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func TestTenantAPI(t *testing.T) {
	h := setup(t)

	// permissions: every role reads (viewer rights are implied), only sales/admin/owner manage
	for _, role := range []string{"viewer", "warehouse", "marketer", "accountant"} {
		if rec := h.api(t, role, "GET", "/links", nil); rec.Code != 200 {
			t.Errorf("%s list: %d", role, rec.Code)
		}
		if rec := h.api(t, role, "POST", "/links", map[string]any{"cart": []any{}}); rec.Code != 403 {
			t.Errorf("%s create: %d", role, rec.Code)
		}
		if rec := h.api(t, role, "POST", "/links/"+uuid.NewString()+"/revoke", nil); rec.Code != 403 {
			t.Errorf("%s revoke: %d", role, rec.Code)
		}
	}
	if rec := h.env.Do(t, "GET", apiBase+"/links", "", nil); rec.Code != 401 {
		t.Errorf("anonymous list: %d", rec.Code)
	}

	// create
	body := map[string]any{"cart": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "2", "variant": "M / black"}, map[string]any{"product_id": h.hoodie.ID, "qty": "1", "variant": "m / black"}},
		"channel": "instagram", "ttl_minutes": 90, "campaign_id": "dt-winter", "note": "from the story"}
	created := testkit.StatusJSON[checkout.CreatedLink](t, h.api(t, "sales", "POST", "/links", body), 201)
	if created.Link.State != "open" || created.Link.Channel != contracts.ChannelInstagram || len(created.Link.Cart) != 1 || created.Link.Cart[0].Qty != qty.Int(3) ||
		created.Link.Source.CampaignID != "dt-winter" || created.Link.Source.Note != "from the story" || created.Link.URL != created.URL ||
		!strings.HasPrefix(created.Link.CreatedBy, "user:") || created.Link.ExpiresAt.Sub(h.env.Clock.Now()) != 90*time.Minute {
		t.Errorf("created = %+v", created)
	}
	if view := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+created.URL[strings.LastIndex(created.URL, "/")+1:], nil), 200); len(view.Lines) != 1 || view.Lines[0].Variant != "M / black" {
		t.Errorf("created link view = %+v", view.Lines)
	}
	if auditCount(t, h, "checkout.link.issued") != 1 {
		t.Error("link creation is not audited")
	}

	// validation and purposes
	for name, c := range map[string]struct {
		body map[string]any
		code int
	}{
		"unknown product":      {map[string]any{"cart": []any{map[string]any{"product_id": uuid.New(), "qty": "1"}}}, 400},
		"empty cart":           {map[string]any{"cart": []any{}}, 400},
		"zero qty":             {map[string]any{"cart": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "0"}}}, 400},
		"unknown order":        {map[string]any{"order_id": uuid.New()}, 400},
		"unknown contact":      {map[string]any{"cart": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "1"}}, "contact_id": uuid.New()}, 400},
		"advance is shield's":  {map[string]any{"purpose": "advance_fee", "order_id": uuid.New()}, 422},
		"live is live's":       {map[string]any{"purpose": "live_checkout", "cart": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "1"}}}, 422},
		"ttl out of range":     {map[string]any{"cart": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "1"}}, "ttl_minutes": -5}, 400},
		"unknown channel":      {map[string]any{"cart": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "1"}}, "channel": "telegram"}, 400},
		"unknown field":        {map[string]any{"cart": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "1"}}, "tenant_id": uuid.New()}, 400},
		"cart and order":       {map[string]any{"cart": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "1"}}, "order_id": h.ord.addDraft("A B", "+8801711111111", contracts.OrderLineInput{ProductID: h.hoodie.ID, Qty: qty.Int(1)}).ID}, 400},
		"status without order": {map[string]any{"purpose": "order_status"}, 400},
	} {
		if rec := h.api(t, "sales", "POST", "/links", c.body); rec.Code != c.code {
			t.Errorf("%s: status %d (%s), want %d", name, rec.Code, rec.Body.String(), c.code)
		}
	}
	// confirmed orders cannot be sent for confirmation, but their tracking link can be sent
	placed := h.ord.addDraft("C D", "+8801722222222", contracts.OrderLineInput{ProductID: h.hoodie.ID, Qty: qty.Int(1)})
	h.ord.setStatus(placed.ID, contracts.StatusReadyForDispatch)
	if rec := h.api(t, "sales", "POST", "/links", map[string]any{"order_id": placed.ID}); rec.Code != 422 || code(rec) != "order_not_draft" {
		t.Errorf("confirm a placed order: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.api(t, "sales", "POST", "/links", map[string]any{"purpose": "order_status", "order_id": placed.ID}); rec.Code != 201 {
		t.Errorf("tracking link: %d %s", rec.Code, rec.Body.String())
	}

	// list, filters, pagination, URL visibility
	for i := 0; i < 3; i++ {
		h.issue(t, h.cart(cl(h.saree, 1)))
	}
	all := testkit.StatusJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?limit=200", nil), 200)
	if len(all.Data) != 5 { // 1 staff cart + 3 carts + 1 tracking link
		t.Fatalf("links = %d", len(all.Data))
	}
	for i := 1; i < len(all.Data); i++ {
		if all.Data[i].CreatedAt.After(all.Data[i-1].CreatedAt) {
			t.Error("list is not newest first")
		}
	}
	page1 := testkit.StatusJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?limit=2", nil), 200)
	if len(page1.Data) != 2 || page1.NextCursor == "" {
		t.Fatalf("page 1 = %d, cursor %v", len(page1.Data), page1.NextCursor)
	}
	page2 := testkit.StatusJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?limit=2&cursor="+page1.NextCursor, nil), 200)
	if len(page2.Data) != 2 || page2.Data[0].ID == page1.Data[0].ID || page2.Data[0].ID == page1.Data[1].ID {
		t.Errorf("page 2 = %+v", page2.Data)
	}
	status := testkit.StatusJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?purpose=order_status", nil), 200)
	if len(status.Data) != 1 || status.Data[0].Purpose != "order_status" {
		t.Errorf("purpose filter = %+v", status.Data)
	}
	if rec := h.api(t, "owner", "GET", "/links?purpose=bogus", nil); rec.Code != 400 {
		t.Errorf("bad purpose filter: %d", rec.Code)
	}
	if rec := h.api(t, "owner", "GET", "/links?state=bogus", nil); rec.Code != 400 {
		t.Errorf("bad state filter: %d", rec.Code)
	}
	if rec := h.api(t, "owner", "GET", "/links?cursor=not-a-cursor", nil); rec.Code != 400 {
		t.Errorf("bad cursor: %d", rec.Code)
	}
	viewer := testkit.StatusJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "viewer", "GET", "/links", nil), 200)
	for _, l := range viewer.Data {
		if l.URL != "" {
			t.Fatal("a viewer must not receive link URLs (they are bearer secrets)")
		}
	}
	if owner := all.Data[0]; owner.URL == "" {
		t.Error("managers get the URL")
	}

	// revoke: idempotent, audited, blocks the public link; a used link cannot be revoked
	id := created.Link.ID
	rv := testkit.StatusJSON[checkout.LinkView](t, h.api(t, "sales", "POST", "/links/"+id.String()+"/revoke", map[string]any{"reason": "posted by mistake"}), 200)
	if rv.State != "revoked" || rv.RevokeReason != "posted by mistake" || rv.RevokedAt == nil {
		t.Errorf("revoked = %+v", rv)
	}
	if rec := h.api(t, "sales", "POST", "/links/"+id.String()+"/revoke", nil); rec.Code != 200 {
		t.Errorf("revoking twice: %d", rec.Code)
	}
	if rec := h.pub(t, "GET", "/links/"+created.URL[strings.LastIndex(created.URL, "/")+1:], nil); code(rec) != "link_revoked" {
		t.Errorf("revoked link: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.api(t, "viewer", "POST", "/links/"+id.String()+"/revoke", nil); rec.Code != 403 {
		t.Errorf("viewer revoke: %d", rec.Code)
	}
	if rec := h.api(t, "sales", "POST", "/links/"+uuid.NewString()+"/revoke", nil); rec.Code != 404 {
		t.Errorf("revoke unknown: %d", rec.Code)
	}
	if auditCount(t, h, "checkout.link.revoked") != 1 {
		t.Errorf("revocation audit entries = %d", auditCount(t, h, "checkout.link.revoked"))
	}
	_, used := h.issue(t, h.cart(cl(h.hoodie, 1)))
	testkit.Status(t, h.pub(t, "POST", "/links/"+used+"/submit", goodSubmit()), 201)
	if rec := h.api(t, "sales", "POST", "/links/"+h.linkID(t, used).String()+"/revoke", nil); rec.Code != 409 || code(rec) != "link_used" {
		t.Errorf("revoking a used link: %d %s", rec.Code, rec.Body.String())
	}
	if st := testkit.StatusJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?state=revoked", nil), 200); len(st.Data) != 1 {
		t.Errorf("revoked filter = %d", len(st.Data))
	}
	if st := testkit.StatusJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?state=submitted&purpose=checkout", nil), 200); len(st.Data) != 1 {
		t.Errorf("submitted filter = %d", len(st.Data))
	}

	// meta
	meta := testkit.StatusJSON[checkout.Meta](t, h.api(t, "viewer", "GET", "/meta", nil), 200)
	if len(meta.Districts) != 64 || meta.Settings.LinkTTLHours != 72 || !meta.VouchersEnabled || meta.BaseURL != "http://localhost:5175" || len(meta.Creatable) != 2 {
		t.Errorf("meta = %+v", meta)
	}
}

func TestTenantIsolation(t *testing.T) {
	h := setup(t)
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
	id := h.linkID(t, token)
	other := testkit.NewTenant(t, h.env.DB)
	tok := h.env.TokenFor(t, other, uuid.New(), "owner")

	rec := h.env.Do(t, "GET", apiBase+"/links", tok, nil)
	if page := testkit.StatusJSON[httpx.Page[checkout.LinkView]](t, rec, 200); len(page.Data) != 0 {
		t.Fatal("tenant leak in the list")
	}
	if rec := h.env.Do(t, "GET", apiBase+"/links/"+id.String(), tok, nil); rec.Code != 404 {
		t.Errorf("foreign link detail: %d", rec.Code)
	}
	if rec := h.env.Do(t, "POST", apiBase+"/links/"+id.String()+"/revoke", tok, nil); rec.Code != 404 {
		t.Errorf("foreign revoke: %d", rec.Code)
	}
	if n, err := h.links.RevokeLinksFor(context.Background(), other, contracts.LinkRef{ReservationRef: "x"}, "t"); err != nil || n != 0 {
		t.Errorf("foreign RevokeLinksFor = %d, %v", n, err)
	}
	if err := h.links.RevokeLink(context.Background(), other, id, "attack"); err != nil {
		t.Errorf("foreign RevokeLink should be a silent no-op, got %v", err)
	}
	if st := testkit.StatusJSON[checkout.Stats](t, h.env.Do(t, "GET", apiBase+"/stats", tok, nil), 200); st.Funnel.Issued != 0 || st.ActiveLinks != 0 {
		t.Errorf("foreign stats = %+v", st)
	}
	// the link is untouched
	if rec := h.pub(t, "GET", "/links/"+token, nil); rec.Code != 200 {
		t.Errorf("the owner's link broke: %d", rec.Code)
	}
}

func TestExpirySweep(t *testing.T) {
	h := setup(t)
	short := h.cart(cl(h.hoodie, 1))
	short.TTL = time.Hour
	_, tShort := h.issue(t, short)
	long := h.cart(cl(h.saree, 1))
	long.TTL = 5 * time.Hour
	_, tLong := h.issue(t, long)
	_, tUsed := h.issue(t, short)
	testkit.Status(t, h.pub(t, "POST", "/links/"+tUsed+"/submit", goodSubmit()), 201)
	_, tOpened := h.issue(t, short)
	h.pub(t, "GET", "/links/"+tOpened, nil)
	_, tRevoked := h.issue(t, short)
	if err := h.links.RevokeLink(context.Background(), h.tenant, h.linkID(t, tRevoked), "x"); err != nil {
		t.Fatal(err)
	}

	if n := h.env.RunJobs(t, checkout.JobExpire); n != 0 {
		t.Fatalf("sweep ran before anything expired: %d", n)
	}
	h.env.Clock.Advance(90 * time.Minute)
	if n := h.env.RunJobs(t, checkout.JobExpire); n == 0 {
		t.Fatal("the expiry sweep did not run")
	}
	h.env.Drain(t)
	exp := h.events(t, "checkout.link.expired")
	if len(exp) != 2 { // the unopened and the opened link; not the used, revoked or longer-lived ones
		t.Fatalf("expired events = %+v", exp)
	}
	opened := 0
	for _, e := range exp {
		if e.Data["purpose"] != "order" || e.Data["link_purpose"] != "checkout" || e.Data["jti"] == nil || e.Data["channel"] != "messenger" {
			t.Errorf("expired payload = %+v", e.Data)
		}
		if e.Data["opened"] == true {
			opened++
		}
	}
	if opened != 1 {
		t.Errorf("exactly one expired link had been opened, got %d", opened)
	}
	if st := testkit.StatusJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?state=expired", nil), 200); len(st.Data) != 2 { // the unopened and the opened one; revoked and submitted are their own states
		t.Errorf("expired links = %d", len(st.Data))
	}

	// running the sweep again must not announce them twice, and it reschedules itself for the next expiry
	h.env.Clock.Advance(time.Second)
	h.env.RunJobs(t, checkout.JobExpire)
	h.env.Drain(t)
	if n := count(h.events(t, "checkout.link.expired"), "checkout.link.expired"); n != 2 {
		t.Fatalf("expired events after a rerun = %d", n)
	}
	h.env.Clock.Advance(4 * time.Hour)
	if n := h.env.RunJobs(t, checkout.JobExpire); n == 0 {
		t.Fatal("the sweep was not rescheduled for the longer-lived link")
	}
	h.env.Drain(t)
	if n := count(h.events(t, "checkout.link.expired"), "checkout.link.expired"); n != 3 {
		t.Fatalf("expired events = %d, want 3", n)
	}
	if rec := h.pub(t, "GET", "/links/"+tLong, nil); code(rec) != "link_expired" {
		t.Errorf("long link: %d %s", rec.Code, rec.Body.String())
	}
	_ = tShort
}

func TestActions(t *testing.T) {
	h := setup(t)
	runner := h.mod.(module.ActionRunner)
	call := func(key string, input any) (any, error) {
		raw, _ := json.Marshal(input)
		return runner.RunAction(context.Background(), module.ActionCall{Key: key, TenantID: &h.tenant, Input: raw})
	}
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
	id := h.linkID(t, token)

	if _, err := runner.RunAction(context.Background(), module.ActionCall{Key: checkout.ActionRevokeLink}); err == nil {
		t.Error("a tenant action without a tenant must fail")
	}
	if _, err := call("checkout.nope", map[string]any{}); err == nil {
		t.Error("unknown action accepted")
	}
	out, err := call(checkout.ActionRevokeLink, map[string]any{"link_id": id, "reason": "ops cleanup"})
	if err != nil || out.(map[string]any)["state"] != "revoked" {
		t.Fatalf("revoke action = %v, %v", out, err)
	}
	if rec := h.pub(t, "GET", "/links/"+token, nil); code(rec) != "link_revoked" {
		t.Errorf("after the action: %s", rec.Body.String())
	}
	if _, err := call(checkout.ActionRevokeLink, map[string]any{"link_id": uuid.New()}); err == nil {
		t.Error("revoking an unknown link must fail")
	}

	// purge: dead links without submissions go; links with a submission stay
	_, dead := h.issue(t, h.cart(cl(h.hoodie, 1)))
	_, kept := h.issue(t, h.cart(cl(h.hoodie, 1)))
	testkit.Status(t, h.pub(t, "POST", "/links/"+kept+"/submit", goodSubmit()), 201)
	_, fresh := h.issue(t, h.cart(cl(h.hoodie, 1)))
	h.env.Clock.Advance(40 * 24 * time.Hour)
	_, freshLater := h.issue(t, h.cart(cl(h.hoodie, 1)))

	dry, err := call(checkout.ActionPurge, map[string]any{"older_than_days": 30, "dry_run": true})
	if err != nil || dry.(map[string]any)["would_delete"] != int64(3) {
		t.Fatalf("dry run = %v, %v", dry, err) // the revoked link, the dead one and the fresh-but-expired one
	}
	got, err := call(checkout.ActionPurge, map[string]any{"older_than_days": 30})
	if err != nil || got.(map[string]any)["deleted"] != int64(3) {
		t.Fatalf("purge = %v, %v", got, err)
	}
	for name, tok := range map[string]string{"revoked": token, "dead": dead, "fresh": fresh} {
		if rec := h.pub(t, "GET", "/links/"+tok, nil); rec.Code != 404 {
			t.Errorf("purged %s link: %d", name, rec.Code)
		}
	}
	if rec := h.pub(t, "GET", "/links/"+freshLater, nil); rec.Code != 200 {
		t.Errorf("a young link was purged: %d", rec.Code)
	}
	if d := h.detail(t, h.linkID2(t, kept)); len(d.Submissions) != 1 {
		t.Errorf("the dispute record was purged")
	}
	if _, err := call(checkout.ActionPurge, map[string]any{"older_than_days": -1}); err == nil {
		t.Error("negative days accepted")
	}
}

// linkID2 reads a link id from the tenant list when the token itself has expired (ResolveLink refuses dead links).
func (h *harness) linkID2(t *testing.T, token string) uuid.UUID {
	t.Helper()
	st := testkit.StatusJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?state=submitted&purpose=checkout", nil), 200)
	for _, l := range st.Data {
		if strings.HasSuffix(l.URL, "/"+token) {
			return l.ID
		}
	}
	t.Fatalf("no submitted link for token %s", token)
	return uuid.Nil
}

func TestRateLimit(t *testing.T) {
	h := setup(t)
	h.set(t, map[string]any{"submit_attempts_per_hour": 3, "quote_requests_per_hour": 2})
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
	bad := with(goodSubmit(), map[string]any{"phone": "nope"})
	for i := 0; i < 3; i++ {
		if rec := h.pub(t, "POST", "/links/"+token+"/submit", bad); rec.Code != 400 {
			t.Fatalf("attempt %d: %d", i, rec.Code)
		}
	}
	rec := h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit())
	if rec.Code != 429 || code(rec) != "rate_limited" || h.ord.createCount() != 0 {
		t.Fatalf("4th attempt: %d %s", rec.Code, rec.Body.String())
	}
	for i := 0; i < 2; i++ {
		testkit.Status(t, h.pub(t, "POST", "/links/"+token+"/quote", map[string]any{}), 200)
	}
	if rec := h.pub(t, "POST", "/links/"+token+"/quote", map[string]any{}); rec.Code != 429 {
		t.Errorf("3rd quote: %d", rec.Code)
	}
	// another link has its own budget
	_, other := h.issue(t, h.cart(cl(h.hoodie, 1)))
	testkit.Status(t, h.pub(t, "POST", "/links/"+other+"/submit", goodSubmit()), 201)
}

func TestModuleGuardsApplyToPublicLinks(t *testing.T) {
	h := setup(t)
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
	tn := h.env.Deps.Platform.Tenancy

	if err := tn.SetModuleEnabled(context.Background(), h.tenant, checkout.ModuleID, false, "test"); err != nil {
		t.Fatal(err)
	}
	rec := h.pub(t, "GET", "/links/"+token, nil)
	if rec.Code != 403 || code(rec) != "module_disabled" {
		t.Errorf("disabled module: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit()); rec.Code != 403 {
		t.Errorf("submit while disabled: %d", rec.Code)
	}
	if err := tn.SetModuleEnabled(context.Background(), h.tenant, checkout.ModuleID, true, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := tn.Kill(context.Background(), checkout.ModuleID, &h.tenant, "incident", "test"); err != nil {
		t.Fatal(err)
	}
	if rec := h.pub(t, "GET", "/links/"+token, nil); rec.Code != 503 || code(rec) != "module_killed" {
		t.Errorf("killed module: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := tn.Revive(context.Background(), checkout.ModuleID, &h.tenant); err != nil {
		t.Fatal(err)
	}
	testkit.Status(t, h.pub(t, "GET", "/links/"+token, nil), 200)
}

func TestPortResolveAndRevoke(t *testing.T) {
	h := setup(t)
	oid := uuid.New()
	contact := uuid.New()
	fee := money.BDT(9000)
	_, tok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, ContactID: &contact, Amount: &fee, Channel: contracts.ChannelWhatsApp, ConversationID: "c-7"})
	info, err := h.links.ResolveLink(context.Background(), tok)
	if err != nil {
		t.Fatal(err)
	}
	if info.TenantID != h.tenant || info.Purpose != contracts.LinkAdvanceFee || info.OrderID == nil || *info.OrderID != oid || info.ContactID == nil || *info.ContactID != contact ||
		info.Amount == nil || info.Amount.Minor != 9000 || info.Amount.Currency != "BDT" || info.Channel != contracts.ChannelWhatsApp || info.ConversationID != "c-7" || info.SubmittedAt != nil {
		t.Errorf("info = %+v", info)
	}
	if _, err := h.links.ResolveLink(context.Background(), "nonsense"); err == nil {
		t.Error("garbage resolved")
	}
	n, err := h.links.RevokeLinksFor(context.Background(), h.tenant, contracts.LinkRef{OrderID: &oid, Purpose: contracts.LinkOrderStatus}, "x")
	if err != nil || n != 0 {
		t.Errorf("revoking the wrong purpose = %d, %v", n, err)
	}
	if _, err := h.links.RevokeLinksFor(context.Background(), h.tenant, contracts.LinkRef{}, "x"); err == nil {
		t.Error("an empty reference must be refused (it would revoke everything)")
	}
	if _, err := h.links.RevokeLinksFor(context.Background(), h.tenant, contracts.LinkRef{OrderID: &oid, Purpose: "bogus"}, "x"); err == nil {
		t.Error("unknown purpose accepted")
	}
	n, err = h.links.RevokeLinksFor(context.Background(), h.tenant, contracts.LinkRef{OrderID: &oid}, "order gone")
	if err != nil || n != 1 {
		t.Errorf("revoke by order = %d, %v", n, err)
	}
	if _, err := h.links.ResolveLink(context.Background(), tok); err == nil {
		t.Error("a revoked link still resolves")
	}
	if err := h.links.RevokeLink(context.Background(), h.tenant, uuid.New(), "nothing"); err != nil {
		t.Errorf("revoking an unknown id must be a no-op: %v", err)
	}
	// issue validation
	for name, in := range map[string]contracts.LinkInput{
		"no cart":             {Purpose: contracts.LinkCheckout},
		"bad purpose":         {Purpose: "x", Cart: []contracts.CartLine{cl(h.hoodie, 1)}},
		"advance no amount":   {Purpose: contracts.LinkAdvanceFee, OrderID: &oid},
		"negative ttl":        {Cart: []contracts.CartLine{cl(h.hoodie, 1)}, TTL: -time.Hour},
		"order status no ord": {Purpose: contracts.LinkOrderStatus},
	} {
		if _, _, err := h.links.IssueOrderLink(context.Background(), h.tenant, in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// the TTL cap
	h.set(t, map[string]any{"max_link_ttl_hours": 48})
	long := h.cart(cl(h.hoodie, 1))
	long.TTL = 400 * time.Hour
	_, lt := h.issue(t, long)
	if info, _ := h.links.ResolveLink(context.Background(), lt); info.ExpiresAt.Sub(h.env.Clock.Now()) != 48*time.Hour {
		t.Errorf("ttl cap: expires in %s", info.ExpiresAt.Sub(h.env.Clock.Now()))
	}
}

func TestPublicBaseURLAndPathAreSettings(t *testing.T) {
	h := setup(t)
	h.set(t, map[string]any{"public_base_url": "https://pay.dhakathreads.test/", "link_path_prefix": "/c"})
	url, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
	if url != "https://pay.dhakathreads.test/c/"+token {
		t.Errorf("url = %s", url)
	}
	h.set(t, map[string]any{"public_base_url": "", "link_path_prefix": ""})
	if url, token = h.issue(t, h.cart(cl(h.hoodie, 1))); url != "http://localhost:5175/"+token {
		t.Errorf("url without prefix = %s", url)
	}
}

func TestStats(t *testing.T) {
	h := setup(t)
	// 5 cart links: 4 opened, 2 submitted (one after a rejection), 1 revoked, plus 1 status link and 1 advance link (not part of the funnel)
	var toks []string
	for i := 0; i < 5; i++ {
		in := h.cart(cl(h.hoodie, 1))
		if i == 4 {
			in.Channel = contracts.ChannelInstagram
		}
		_, tk := h.issue(t, in)
		toks = append(toks, tk)
	}
	for _, tk := range toks[:4] {
		h.pub(t, "GET", "/links/"+tk, nil)
	}
	h.ord.failCreate = nil
	rejected := h.pub(t, "POST", "/links/"+toks[0]+"/submit", with(goodSubmit(), map[string]any{"voucher_code": "BAD"}))
	if rejected.Code != 422 {
		t.Fatalf("setup: %d", rejected.Code)
	}
	testkit.Status(t, h.pub(t, "POST", "/links/"+toks[0]+"/submit", goodSubmit()), 201)
	testkit.Status(t, h.pub(t, "POST", "/links/"+toks[1]+"/submit", with(goodSubmit(), map[string]any{"phone": "01811111111"})), 201)
	if err := h.links.RevokeLink(context.Background(), h.tenant, h.linkID(t, toks[3]), "x"); err != nil {
		t.Fatal(err)
	}
	h.env.Clock.Advance(10 * time.Minute)

	st := testkit.StatusJSON[checkout.Stats](t, h.api(t, "viewer", "GET", "/stats?days=7", nil), 200)
	if st.Days != 7 || len(st.Daily) != 7 {
		t.Fatalf("window = %d days, %d rows", st.Days, len(st.Daily))
	}
	if st.Funnel.Issued != 5 || st.Funnel.Opened != 4 || st.Funnel.Submitted != 2 || st.Funnel.Revoked != 1 || st.Funnel.Expired != 0 {
		t.Errorf("funnel = %+v", st.Funnel)
	}
	if st.Rates.Open == nil || *st.Rates.Open != 0.8 || *st.Rates.Submit != 0.5 || *st.Rates.Conversion != 0.4 {
		t.Errorf("rates = %v %v %v", st.Rates.Open, st.Rates.Submit, st.Rates.Conversion)
	}
	if st.Submissions.Accepted != 2 || st.Submissions.Rejected != 1 || st.Submissions.Reasons["voucher_not_found"] != 1 {
		t.Errorf("submissions = %+v", st.Submissions)
	}
	if st.MedianMinutesToSubmit == nil || *st.MedianMinutesToSubmit < 0 {
		t.Errorf("median = %v", st.MedianMinutesToSubmit)
	}
	byCh := map[string]int64{}
	for _, r := range st.ByChannel {
		byCh[r.Key] = r.Issued
	}
	if byCh["messenger"] != 4 || byCh["instagram"] != 1 {
		t.Errorf("by channel = %v", byCh)
	}
	byPurpose := map[string]int64{}
	for _, r := range st.ByPurpose {
		byPurpose[r.Key] = r.Issued
	}
	if byPurpose["checkout"] != 5 || byPurpose["order_status"] != 2 { // one status link per submitted order
		t.Errorf("by purpose = %v", byPurpose)
	}
	today := st.Daily[len(st.Daily)-1]
	if today.Issued != 5 || st.To != today.Key {
		t.Errorf("today = %+v, window to %s", today, st.To)
	}
	if st.ActiveLinks < 2 {
		t.Errorf("active links = %d", st.ActiveLinks)
	}
	if rec := h.api(t, "viewer", "GET", "/stats?days=0", nil); rec.Code != 400 {
		t.Errorf("days=0: %d", rec.Code)
	}
	if rec := h.api(t, "viewer", "GET", "/stats?days=abc", nil); rec.Code != 400 {
		t.Errorf("days=abc: %d", rec.Code)
	}
	// an empty tenant has nil rates, not NaN
	empty := testkit.StatusJSON[checkout.Stats](t, h.env.Do(t, "GET", apiBase+"/stats", h.env.TokenFor(t, testkit.NewTenant(t, h.env.DB), uuid.New(), "owner"), nil), 200)
	if empty.Rates.Open != nil || empty.Rates.Conversion != nil || len(empty.Daily) != 30 {
		t.Errorf("empty stats = %+v", empty.Rates)
	}
}

func TestHealth(t *testing.T) {
	h := setup(t)
	hc := h.mod.(module.HealthChecker)
	got := hc.Health(context.Background())
	if got.Status != module.HealthOK || got.Details["orders_port"] != true || got.Details["catalog_port"] != true {
		t.Errorf("health = %+v", got)
	}
	// without the order system the public page cannot work: degraded, not ok
	mod2 := checkout.New()
	env2 := testkit.New(t, mod2)
	if got := mod2.(module.HealthChecker).Health(context.Background()); got.Status != module.HealthDegraded || got.Details["orders_port"] != false {
		t.Errorf("health without ports = %+v", got)
	}
	_ = env2
}

func TestWithoutContacts(t *testing.T) {
	// "no crm" is exercised through an environment in which no module provides contracts.Contacts
	mod := checkout.New()
	env := testkit.New(t, mod)
	cat := newFakeCatalog()
	ord := newFakeOrders(cat)
	ports.Replace[contracts.Catalog](env.Deps.Ports, cat)
	ports.Replace[contracts.Orders](env.Deps.Ports, ord)
	p := cat.add("X-1", "Thing", 10000)
	links := ports.MustGet[contracts.Links](env.Deps.Ports)
	_, tok, err := links.IssueOrderLink(context.Background(), env.Tenant, contracts.LinkInput{Cart: []contracts.CartLine{cl(p, 1)}})
	if err != nil {
		t.Fatal(err)
	}
	rec := env.Do(t, "POST", pubBase+"/links/"+tok+"/submit", "", goodSubmit())
	testkit.Status(t, rec, 201) // crm is optional: the order keeps the customer snapshot
	if ord.created[0].In.ContactID != nil || ord.created[0].In.Customer.Phone != "+8801712345678" {
		t.Errorf("order without crm = %+v", ord.created[0].In)
	}
	_, tok2, err := links.IssueOrderLink(context.Background(), env.Tenant, contracts.LinkInput{Cart: []contracts.CartLine{cl(p, 1)}})
	if err != nil {
		t.Fatal(err)
	}
	view := testkit.StatusJSON[checkout.PublicLink](t, env.Do(t, "GET", pubBase+"/links/"+tok2, "", nil), 200)
	if view.Prefill == nil || view.Prefill.HasPhone || view.Prefill.HasAddress {
		t.Errorf("prefill without crm = %+v", view.Prefill)
	}
}

func TestContactLinking(t *testing.T) {
	h := setup(t)
	// a chat contact without a phone: the checkout phone is attached to the same person
	chat := h.crm.add(contracts.Contact{Name: "Messenger User", Identities: []contracts.ChannelIdentity{{Channel: contracts.ChannelMessenger, ExternalID: "psid-1", AccountID: "page-9"}}})
	in := h.cart(cl(h.hoodie, 1))
	in.ContactID = &chat.ID
	_, token := h.issue(t, in)
	view := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200)
	if view.Prefill.HasPhone || view.Prefill.Name != "Messenger User" {
		t.Errorf("prefill = %+v", view.Prefill)
	}
	testkit.Status(t, h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit()), 201)
	if len(h.crm.channels) != 1 || h.crm.channels[0].Phone != "+8801712345678" || h.crm.channels[0].AccountID != "page-9" || len(h.crm.upserts) != 0 {
		t.Errorf("channel merge = %+v, phone upserts = %+v", h.crm.channels, h.crm.upserts)
	}
	if got := h.ord.created[0].In.ContactID; got == nil || *got != chat.ID {
		t.Errorf("order contact = %v, want the chat contact %s", got, chat.ID)
	}

	// a returning customer confirms with blank fields: the saved phone and address are used
	known := h.crm.add(contracts.Contact{Name: "Farhana Akter", Phone: "+8801911000001", DefaultAddress: &contracts.Address{Line1: "Flat 4B, Green Road", Area: "Farmgate", District: "Dhaka"}})
	in2 := h.cart(cl(h.saree, 1))
	in2.ContactID = &known.ID
	_, tok2 := h.issue(t, in2)
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok2+"/submit", map[string]any{}), 201)
	c := h.ord.created[1].In
	if c.Customer.Phone != "+8801911000001" || c.Customer.Name != "Farhana Akter" || c.ShippingAddress.Line1 != "Flat 4B, Green Road" || c.ContactID == nil || *c.ContactID != known.ID || res.OrderNumber == "" {
		t.Errorf("confirm with saved details = %+v", c)
	}
	// a different person using the forwarded link (different phone) is its own contact
	in3 := h.cart(cl(h.saree, 1))
	in3.ContactID = &known.ID
	_, tok3 := h.issue(t, in3)
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok3+"/submit", goodSubmit()), 201)
	if got := h.ord.created[2].In.ContactID; got == nil || *got == known.ID {
		t.Errorf("a stranger's order was attached to the link contact: %v", got)
	}
}

func TestRejectedSubmissionKeepsOrderTxClean(t *testing.T) {
	h := setup(t)
	h.ord.failCreate = apperr.Unprocessable("insufficient_stock", "not enough stock")
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
	rec := h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit())
	if rec.Code != 422 || code(rec) != "insufficient_stock" {
		t.Fatalf("rejected submit: %d %s", rec.Code, rec.Body.String())
	}
	d := h.detail(t, h.linkID(t, token))
	if d.State != "open" || d.Uses != 0 || d.OrderID != nil || len(d.Submissions) != 1 || d.Submissions[0].Outcome != "rejected" || d.Submissions[0].RejectCode != "insufficient_stock" {
		t.Fatalf("detail after rejection = %+v / %+v", d.LinkView, d.Submissions)
	}
	if st := testkit.StatusJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?purpose=order_status", nil), 200); len(st.Data) != 0 {
		t.Error("a status link was issued for a rejected submission (the transaction must roll back as a whole)")
	}
	h.env.Drain(t)
	ev := h.events(t, "checkout.")
	if count(ev, "checkout.link.completed") != 0 || count(ev, "checkout.submission.received") != 1 || count(ev, "checkout.link.issued") != 1 {
		t.Errorf("events after a rejection = %+v", ev)
	}
	// stock came back: the same link works
	h.ord.failCreate = nil
	testkit.Status(t, h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit()), 201)
	d = h.detail(t, h.linkID2(t, token))
	if d.State != "submitted" || len(d.Submissions) != 2 {
		t.Errorf("after the retry = %+v / %d submissions", d.LinkView, len(d.Submissions))
	}
}

// Regressions from the UI review (2026-12-01): the quote prices contact-bound vouchers with the link's
// contact, an unknown district leaves delivery out of the quote totals, and a lapsed advance-fee request
// reports advance_expired instead of pay_advance without a payment link.
func TestUIReviewCheckoutRegressions(t *testing.T) {
	h := setup(t)
	contact := uuid.New()
	in := h.cart(cl(h.saree, 1))
	in.ContactID = &contact
	_, token := h.issue(t, in)
	q := testkit.StatusJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+token+"/quote", map[string]any{"payment_method": "cod"}), 200)
	h.ord.mu.Lock()
	last := h.ord.quoted[len(h.ord.quoted)-1]
	h.ord.mu.Unlock()
	if last.In.ContactID == nil || *last.In.ContactID != contact {
		t.Fatalf("quote contact = %v, want the link's %s", last.In.ContactID, contact)
	}
	if q.DeliveryKnown || q.Totals.DeliveryMinor != 0 || q.Totals.TotalMinor != q.Totals.ItemsMinor-q.Totals.DiscountMinor || q.Totals.DueMinor != q.Totals.TotalMinor {
		t.Fatalf("no-district quote totals = %+v", q.Totals)
	}
	q = testkit.StatusJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+token+"/quote", map[string]any{"address": map[string]any{"district": "Sylhet"}}), 200)
	if !q.DeliveryKnown || q.Totals.DeliveryMinor != 13000 {
		t.Fatalf("district quote = %+v", q.Totals)
	}

	// advance request lapsed: nothing to pay, the shop takes over
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit()), 201)
	var oid uuid.UUID
	for id := range h.ord.orders {
		oid = id
	}
	h.ord.setStatus(oid, contracts.StatusAdvanceRequired)
	get := func() checkout.PublicStatus {
		return testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil), 200)
	}
	if st := get(); st.NextAction.Type != "pay_advance" || st.NextAction.PaymentURL != "" {
		t.Fatalf("before the request is issued: %+v", st.NextAction)
	}
	fee := money.BDT(7000)
	h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee, Channel: contracts.ChannelMessenger, TTL: time.Hour})
	if st := get(); st.NextAction.Type != "pay_advance" || st.NextAction.PaymentURL == "" {
		t.Fatalf("live request: %+v", st.NextAction)
	}
	h.env.Clock.Advance(2 * time.Hour)
	if st := get(); st.NextAction.Type != checkout.NextAdvanceExpired || st.NextAction.PaymentURL != "" {
		t.Fatalf("lapsed request: %+v", st.NextAction)
	}
}

// Regression (UI review 2026-12-01): links issued from closer's "Try the agent" sandbox are flagged and kept
// out of the funnel unless include_sandbox=true.
func TestSandboxLinksAreFlaggedAndLeftOutOfStats(t *testing.T) {
	h := setup(t)
	h.issue(t, h.cart(cl(h.hoodie, 1)))
	in := h.cart(cl(h.hoodie, 1))
	in.ConversationID, in.Sandbox = "sandbox-conv", true
	_, tok := h.issue(t, in)
	h.pub(t, "GET", "/links/"+tok, nil)
	st := testkit.StatusJSON[checkout.Stats](t, h.api(t, "viewer", "GET", "/stats?days=7", nil), 200)
	if st.Funnel.Issued != 1 || st.Funnel.Opened != 0 {
		t.Fatalf("default stats count the sandbox link: %+v", st.Funnel)
	}
	st = testkit.StatusJSON[checkout.Stats](t, h.api(t, "viewer", "GET", "/stats?days=7&include_sandbox=true", nil), 200)
	if st.Funnel.Issued != 2 || st.Funnel.Opened != 1 {
		t.Fatalf("include_sandbox stats: %+v", st.Funnel)
	}
	d := h.detail(t, h.linkID(t, tok))
	if !d.Sandbox || !d.Source.Sandbox {
		t.Fatalf("sandbox link view: %+v", d.LinkView)
	}
	page := testkit.StatusJSON[struct {
		Data []checkout.LinkView `json:"data"`
	}](t, h.api(t, "owner", "GET", "/links?sandbox=true", nil), 200)
	if len(page.Data) != 1 || !page.Data[0].Sandbox {
		t.Fatalf("sandbox filter: %+v", page.Data)
	}
	h.env.Drain(t)
	for _, ev := range h.events(t, "checkout.link.issued") {
		if ev.Data["conversation_id"] == "sandbox-conv" && ev.Data["sandbox"] != true {
			t.Fatalf("issued event without sandbox flag: %+v", ev.Data)
		}
	}
}
