package crm_test

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func TestContactsCRUDSearchAndIsolation(t *testing.T) {
	env := newEnv(t)
	owner := env.Token(t)

	c := createContact(t, env, owner, map[string]any{"name": "  Farhana   Akter ", "phone": "01711-500001", "email": "farhana@example.com",
		"tags": []string{"VIP", "winter"}, "addresses": []map[string]any{{"line1": "House 23, Road 7/A", "area": "Dhanmondi", "district": "Dhaka"}},
		"locale": "bn-BD", "marketing_opt_in": true})
	if c.Name != "Farhana Akter" || c.Phone != "+8801711500001" || !slices.Equal(c.Tags, []string{"vip", "winter"}) || c.Locale != "bn" ||
		c.District != "Dhaka" || len(c.Addresses) != 1 || !c.Addresses[0].IsDefault || c.Addresses[0].Country != "BD" ||
		c.OptedInAt == nil || c.Lifecycle != crm.LifecycleLead || c.SourceChannel != "manual" || c.Version != 1 {
		t.Fatalf("created %+v", c)
	}
	// Bangla digits normalise to the same phone → 409 phone_taken naming the holder
	rec := env.Do(t, "POST", "/v1/crm/contacts", owner, map[string]any{"name": "Dup", "phone": "+880 ১৭১১-৫০০০০১"})
	if rec.Code != 409 || testkit.ProblemCode(rec) != "phone_taken" || !strings.Contains(rec.Body.String(), c.ID.String()) {
		t.Fatalf("dup phone: %d %s", rec.Code, rec.Body)
	}
	problem(t, env, "POST", "/v1/crm/contacts", owner, map[string]any{"phone": "12345"}, 400, "validation_failed")
	problem(t, env, "POST", "/v1/crm/contacts", owner, map[string]any{"email": "x@y.z"}, 400, "validation_failed") // name or phone needed
	problem(t, env, "POST", "/v1/crm/contacts", owner, map[string]any{"name": "X", "bogus": 1}, 400, "")           // unknown field

	b := createContact(t, env, owner, map[string]any{"name": "Rakibul Hasan", "phone": "+8801811500002", "kind": "person"})
	co := createContact(t, env, owner, map[string]any{"name": "Rangdhonu Boutique", "kind": "company", "tags": []string{"wholesale"}})

	search := func(q string) []crm.Contact {
		t.Helper()
		return call[page[crm.Contact]](t, env, "GET", "/v1/crm/contacts?"+q, owner, nil, 200).Data
	}
	for q, want := range map[string]uuid.UUID{
		"q=01711500001": c.ID, "q=" + url.QueryEscape("+880 1711 500001"): c.ID, "q=500001": c.ID, "q=farhana": c.ID,
		"q=WINTER": c.ID, "tags=vip": c.ID, "kind=company": co.ID, "q=boutique": co.ID, "q=" + url.QueryEscape("০১৮১১৫০০০০২"): b.ID,
	} {
		got := search(q)
		if len(got) != 1 || got[0].ID != want {
			t.Errorf("search %s → %d rows", q, len(got))
		}
	}
	if got := search("q=" + url.QueryEscape("%")); len(got) != 0 {
		t.Errorf("LIKE wildcard must be escaped, got %d", len(got))
	}
	if got := search("lifecycle=customer"); len(got) != 0 {
		t.Errorf("no customers yet, got %d", len(got))
	}
	problem(t, env, "GET", "/v1/crm/contacts?lifecycle=vip", owner, nil, 400, "validation_failed")

	// pagination
	p1 := call[page[crm.Contact]](t, env, "GET", "/v1/crm/contacts?limit=2", owner, nil, 200)
	if len(p1.Data) != 2 || p1.NextCursor == nil {
		t.Fatalf("page 1 %+v", p1)
	}
	p2 := call[page[crm.Contact]](t, env, "GET", "/v1/crm/contacts?limit=2&cursor="+*p1.NextCursor, owner, nil, 200)
	if len(p2.Data) != 1 || p2.NextCursor != nil || p2.Data[0].ID == p1.Data[0].ID {
		t.Fatalf("page 2 %+v", p2)
	}

	// PATCH with optimistic locking
	got := call[crm.Contact](t, env, "PATCH", "/v1/crm/contacts/"+c.ID.String(), owner, map[string]any{"name": "Farhana A.", "version": 1,
		"email": nil, "lifecycle": "customer"}, 200)
	if got.Name != "Farhana A." || got.Email != "" || got.Version != 2 || got.Lifecycle != crm.LifecycleCustomer {
		t.Fatalf("patched %+v", got)
	}
	problem(t, env, "PATCH", "/v1/crm/contacts/"+c.ID.String(), owner, map[string]any{"name": "Stale", "version": 1}, 409, "version_conflict")
	problem(t, env, "PATCH", "/v1/crm/contacts/"+c.ID.String(), owner, map[string]any{"phone": b.Phone}, 409, "phone_taken")

	// atomic tags
	got = call[crm.Contact](t, env, "POST", "/v1/crm/contacts/"+c.ID.String()+"/tags", owner, map[string]any{"add": []string{"Eid 2026"},
		"remove": []string{"winter"}}, 200)
	if !slices.Equal(got.Tags, []string{"eid-2026", "vip"}) {
		t.Fatalf("tags %v", got.Tags)
	}
	tags := call[struct {
		Data []crm.TagCount `json:"data"`
	}](t, env, "GET", "/v1/crm/tags", owner, nil, 200)
	if len(tags.Data) != 3 {
		t.Fatalf("tag counts %+v", tags.Data)
	}

	// RBAC: viewer reads, cannot write; sales can write
	viewer := env.Token(t, "viewer")
	call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), viewer, nil, 200)
	problem(t, env, "POST", "/v1/crm/contacts", viewer, map[string]any{"name": "X"}, 403, "permission_denied")
	createContact(t, env, env.Token(t, "sales"), map[string]any{"name": "By sales"})
	problem(t, env, "GET", "/v1/crm/contacts", env.Token(t, "warehouse"), nil, 200, "") // viewer grants crm.read to every role

	// archive / restore
	call[any](t, env, "DELETE", "/v1/crm/contacts/"+b.ID.String(), owner, nil, 204)
	if got := search("q=rakibul"); len(got) != 0 {
		t.Fatal("archived contact listed")
	}
	if got := search("q=rakibul&include_archived=true"); len(got) != 1 || got[0].ArchivedAt == nil {
		t.Fatal("include_archived")
	}
	if r := call[crm.Contact](t, env, "POST", "/v1/crm/contacts/"+b.ID.String()+"/restore", owner, nil, 200); r.ArchivedAt != nil {
		t.Fatal("restore")
	}

	// tenant isolation (RLS)
	other := testkit.NewTenant(t, env.DB)
	ot := env.TokenFor(t, other, ids.New(), "owner")
	problem(t, env, "GET", "/v1/crm/contacts/"+c.ID.String(), ot, nil, 404, "not_found")
	if p := call[page[crm.Contact]](t, env, "GET", "/v1/crm/contacts", ot, nil, 200); len(p.Data) != 0 {
		t.Fatal("tenant leak")
	}
	// another tenant may hold the same phone
	createContact(t, env, ot, map[string]any{"name": "Same phone", "phone": "01711500001"})

	// events: created carries phone_hmac, never the raw phone
	created := outbox(t, env, env.Tenant, crm.EventContactCreated)
	if len(created) != 4 {
		t.Fatalf("created events %d", len(created))
	}
	raw, _ := json.Marshal(created[0])
	if !strings.Contains(string(raw), "phone_hmac") || strings.Contains(string(raw), "1711500001") || created[0]["source"] != "manual" {
		t.Fatalf("created payload %s", raw)
	}
	upd := outbox(t, env, env.Tenant, crm.EventContactUpdated)
	if len(upd) < 2 || !strings.Contains(fmt.Sprint(upd[0]["changed_fields"]), "name") {
		t.Fatalf("updated events %+v", upd)
	}
}

func TestContactsPortUpsertsIdentitiesAndDedupe(t *testing.T) {
	env := newEnv(t)
	port := contactsPort(t, env)
	tid := env.Tenant

	addr := &contracts.Address{Line1: "Road 5, House 9", District: "Sylhet"}
	c1, err := port.UpsertByPhone(ctx, tid, contracts.UpsertContactInput{Phone: "01911500003", Name: "Sharmin", Address: addr,
		Source: contracts.ChannelWhatsApp, Tags: []string{"Winter"}})
	must.NoErr(t, err)
	if c1.Phone != "+8801911500003" || c1.Name != "Sharmin" || c1.DefaultAddress == nil || c1.DefaultAddress.District != "Sylhet" ||
		string(c1.Source) != "whatsapp" || c1.Lifecycle != "lead" || c1.District != "Sylhet" {
		t.Fatalf("upsert %+v", c1)
	}
	// second upsert fills only empty fields
	c2, err := port.UpsertByPhone(ctx, tid, contracts.UpsertContactInput{Phone: "+8801911500003", Name: "Someone Else", Email: "s@example.com",
		Tags: []string{"eid"}})
	if err != nil || c2.ID != c1.ID || c2.Name != "Sharmin" || c2.Email != "s@example.com" || !slices.Equal(c2.Tags, []string{"eid", "winter"}) {
		t.Fatalf("second upsert %+v %v", c2, err)
	}
	if _, err := port.UpsertByPhone(ctx, tid, contracts.UpsertContactInput{Phone: "999"}); !apperr.HasCode(err, "validation_failed") {
		t.Fatalf("invalid phone: %v", err)
	}

	// unknown identity without phone → new chat-only contact
	m1, err := port.UpsertByChannelIdentity(ctx, tid, contracts.ChannelMessenger, "psid-1", contracts.Profile{Name: "Rafi", Locale: "bn_BD"})
	if err != nil || m1.ID == c1.ID || m1.Phone != "" || len(m1.Identities) != 1 || m1.Locale != "bn" {
		t.Fatalf("identity contact %+v %v", m1, err)
	}
	// same identity → same contact, profile merged
	m1b, err := port.UpsertByChannelIdentity(ctx, tid, contracts.ChannelMessenger, "psid-1", contracts.Profile{AvatarURL: "https://cdn.example/a.jpg"})
	if err != nil || m1b.ID != m1.ID {
		t.Fatalf("same identity %+v %v", m1b, err)
	}
	x := call[crm.Identity](t, env, "GET", "/v1/crm/identities?channel=messenger&external_id=psid-1", env.Token(t), nil, 200)
	if x.Profile.Name != "Rafi" || x.Profile.AvatarURL == "" || x.ContactID != m1.ID {
		t.Fatalf("identity profile %+v", x)
	}
	// unknown identity whose profile phone matches an existing contact → linked to it
	w, err := port.UpsertByChannelIdentity(ctx, tid, contracts.ChannelWhatsApp, "8801911500003", contracts.Profile{Phone: "8801911500003", Name: "S"})
	if err != nil || w.ID != c1.ID || len(w.Identities) != 1 {
		t.Fatalf("phone link %+v %v", w, err)
	}
	// known chat-only identity later shares a phone held by another contact → merged into it
	merged, err := port.UpsertByChannelIdentity(ctx, tid, contracts.ChannelMessenger, "psid-1", contracts.Profile{Phone: "01911-500003"})
	if err != nil || merged.ID != c1.ID || len(merged.Identities) != 2 {
		t.Fatalf("identity phone merge %+v %v", merged, err)
	}
	ev := outbox(t, env, tid, crm.EventContactMerged)
	if len(ev) != 1 || ev[0]["winner_id"] != c1.ID.String() || fmt.Sprint(ev[0]["merged_ids"]) != fmt.Sprint([]any{m1.ID.String()}) {
		t.Fatalf("merged event %+v", ev)
	}
	// GetContact on the tombstone resolves to the winner
	g, err := port.GetContact(ctx, tid, m1.ID)
	if err != nil || g.ID != c1.ID {
		t.Fatalf("tombstone resolve %+v %v", g, err)
	}
	if _, err := port.GetContact(ctx, tid, uuid.New()); !apperr.IsNotFound(err) {
		t.Fatalf("unknown contact: %v", err)
	}
	// FindByPhone / TagContact
	f, err := port.FindByPhone(ctx, tid, "01911500003")
	if err != nil || f.ID != c1.ID {
		t.Fatalf("find %+v %v", f, err)
	}
	if _, err := port.FindByPhone(ctx, tid, "01711999999"); !apperr.IsNotFound(err) {
		t.Fatalf("find unknown: %v", err)
	}
	tg, err := port.TagContact(ctx, tid, m1.ID, []string{"Live Buyer"}, []string{"eid"}) // via tombstone id
	if err != nil || tg.ID != c1.ID || !slices.Equal(tg.Tags, []string{"live-buyer", "winter"}) {
		t.Fatalf("tag %+v %v", tg, err)
	}

	// dedupe_by_phone=false keeps a separate contact for a new identity
	setSettings(t, env, map[string]any{"dedupe_by_phone": false})
	ig, err := port.UpsertByChannelIdentity(ctx, tid, contracts.ChannelInstagram, "igsid-9", contracts.Profile{Name: "Insta", Phone: "01911500003"})
	if err != nil || ig.ID == c1.ID || ig.Phone != "" {
		t.Fatalf("no dedupe %+v %v", ig, err)
	}
	linked := outbox(t, env, tid, crm.EventIdentityLinked)
	if len(linked) != 3 {
		t.Fatalf("identity linked events %d", len(linked))
	}

	// manual link/unlink over HTTP (move requires move=true)
	owner := env.Token(t)
	problem(t, env, "POST", "/v1/crm/contacts/"+ig.ID.String()+"/identities", owner,
		map[string]any{"channel": "whatsapp", "external_id": "8801911500003"}, 409, "identity_linked")
	moved := call[crm.Identity](t, env, "POST", "/v1/crm/contacts/"+ig.ID.String()+"/identities", owner,
		map[string]any{"channel": "whatsapp", "external_id": "8801911500003", "move": true}, 201)
	if moved.ContactID != ig.ID {
		t.Fatal("identity not moved")
	}
	call[any](t, env, "DELETE", "/v1/crm/contacts/"+ig.ID.String()+"/identities/"+moved.ID.String(), owner, nil, 204)
	ids := call[struct {
		Data []crm.Identity `json:"data"`
	}](t, env, "GET", "/v1/crm/contacts/"+ig.ID.String()+"/identities", owner, nil, 200)
	if len(ids.Data) != 1 {
		t.Fatalf("identities after unlink %+v", ids.Data)
	}
}

func TestMergeAndErasure(t *testing.T) {
	env := newEnv(t)
	owner := env.Token(t)
	a := createContact(t, env, owner, map[string]any{"name": "Nadia Islam", "phone": "01911500009", "tags": []string{"vip"},
		"notes": "Bridal saree", "addresses": []map[string]any{{"line1": "Block D", "district": "Dhaka"}}})
	b := createContact(t, env, owner, map[string]any{"name": "Nadia (Insta)", "email": "nadia@example.com", "tags": []string{"winter"},
		"marketing_opt_in": true, "notes": "Asked about shawls", "addresses": []map[string]any{{"line1": "Office, Gulshan", "district": "Dhaka"}}})
	cdup := createContact(t, env, owner, map[string]any{"name": "N. Islam", "phone": "01711500077", "lifecycle": "customer"})
	call[crm.Identity](t, env, "POST", "/v1/crm/contacts/"+b.ID.String()+"/identities", owner,
		map[string]any{"channel": "instagram", "external_id": "ig-nadia"}, 201)
	deal := call[crm.Deal](t, env, "POST", "/v1/crm/deals", owner, map[string]any{"contact_id": b.ID, "title": "Bridal package", "value_minor": 8500000}, 201)
	call[crm.Activity](t, env, "POST", "/v1/crm/activities", owner, map[string]any{"type": "note", "subject": "Likes red", "contact_id": cdup.ID}, 201)

	problem(t, env, "POST", "/v1/crm/contacts/merge", owner, map[string]any{"primary_id": a.ID, "duplicate_ids": []uuid.UUID{a.ID}}, 400, "validation_failed")
	res := call[crm.MergeResult](t, env, "POST", "/v1/crm/contacts/merge", owner,
		map[string]any{"primary_id": a.ID, "duplicate_ids": []uuid.UUID{b.ID, cdup.ID, b.ID}}, 200)
	w := res.Contact
	if len(res.MergedIDs) != 2 || res.Repointed["identities"] != 1 || res.Repointed["deals"] != 1 || res.Repointed["activities"] != 1 {
		t.Fatalf("merge result %+v", res)
	}
	if w.Phone != a.Phone || w.Email != "nadia@example.com" || !slices.Equal(w.Tags, []string{"vip", "winter"}) || !w.MarketingOptIn ||
		w.Lifecycle != crm.LifecycleCustomer || len(w.Addresses) != 2 || !w.Addresses[0].IsDefault || len(w.Identities) != 1 ||
		!strings.Contains(w.Notes, "Asked about shawls") {
		t.Fatalf("winner %+v", w)
	}
	tomb := call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+cdup.ID.String(), owner, nil, 200)
	if tomb.MergedIntoID == nil || *tomb.MergedIntoID != a.ID || tomb.Phone != "" {
		t.Fatalf("tombstone %+v", tomb)
	}
	// the duplicate's phone is free again
	createContact(t, env, owner, map[string]any{"name": "New owner of the number", "phone": "01711500077"})
	if d := call[crm.Deal](t, env, "GET", "/v1/crm/deals/"+deal.ID.String(), owner, nil, 200); d.ContactID != a.ID {
		t.Fatal("deal not re-pointed")
	}
	tl := call[page[crm.TimelineItem]](t, env, "GET", "/v1/crm/contacts/"+cdup.ID.String()+"/timeline", owner, nil, 200)
	if len(tl.Data) == 0 || !slices.ContainsFunc(tl.Data, func(it crm.TimelineItem) bool { return it.Type == "contact.merged" }) {
		t.Fatalf("timeline via tombstone %+v", tl.Data)
	}
	// replaying the merge is a no-op; merging into a tombstone is refused
	again := call[crm.MergeResult](t, env, "POST", "/v1/crm/contacts/merge", owner, map[string]any{"primary_id": a.ID, "duplicate_ids": []uuid.UUID{b.ID}}, 200)
	if len(again.MergedIDs) != 0 {
		t.Fatalf("replay merged %v", again.MergedIDs)
	}
	problem(t, env, "POST", "/v1/crm/contacts/merge", owner, map[string]any{"primary_id": b.ID, "duplicate_ids": []uuid.UUID{a.ID}}, 422, "contact_inactive")
	if n := len(outbox(t, env, env.Tenant, crm.EventContactMerged)); n != 1 {
		t.Fatalf("merged events %d", n)
	}

	// ops actions through the registry: dangerous needs confirm; schema enforced
	reg := env.Deps.Platform.Registry
	_, err := reg.Invoke(ctx, module.ActionCall{Key: crm.ActionAnonymizeContact, TenantID: &env.Tenant,
		Input: json.RawMessage(fmt.Sprintf(`{"contact_id":%q}`, a.ID))}, nil)
	if !apperr.HasCode(err, "confirmation_required") {
		t.Fatalf("confirm: %v", err)
	}
	_, err = reg.Invoke(ctx, module.ActionCall{Key: crm.ActionAnonymizeContact, TenantID: &env.Tenant, Confirm: true,
		Input: json.RawMessage(`{"contact_id":"not-a-uuid"}`)}, nil)
	if err == nil {
		t.Fatal("schema must reject a bad id")
	}
	out, err := reg.Invoke(ctx, module.ActionCall{Key: crm.ActionAnonymizeContact, TenantID: &env.Tenant, Confirm: true,
		Input: json.RawMessage(fmt.Sprintf(`{"contact_id":%q}`, a.ID))}, env.Deps.Audit)
	must.NoErr(t, err)
	if fmt.Sprint(out.(map[string]any)["phone_hmac_kept"]) != "true" {
		t.Fatalf("erase result %+v", out)
	}
	erased := call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+a.ID.String(), owner, nil, 200)
	if erased.Name != "Erased contact" || erased.Phone != "" || erased.Email != "" || len(erased.Addresses) != 0 || erased.Notes != "" ||
		len(erased.Tags) != 0 || len(erased.Identities) != 0 || erased.AnonymizedAt == nil || erased.ArchivedAt == nil {
		t.Fatalf("erased %+v", erased)
	}
	var hmac, dealTitle string
	_ = env.DB.InTenantReadTx(ctx, env.Tenant, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT coalesce(phone_hmac,'') FROM crm.contacts WHERE id=$1`, a.ID).Scan(&hmac); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT title FROM crm.deals WHERE id=$1`, deal.ID).Scan(&dealTitle)
	})
	if len(hmac) != 64 || hmac != contracts.PhoneHMAC(env.Deps.Config.PIIPepper, "+8801911500009") || dealTitle != "[erased]" {
		t.Fatalf("hmac %q deal %q", hmac, dealTitle)
	}
	arch := outbox(t, env, env.Tenant, crm.EventContactArchived)
	if len(arch) != 3 || arch[0]["reason"] != "erasure" { // winner + 2 tombstones
		t.Fatalf("archived events %+v", arch)
	}
	problem(t, env, "PATCH", "/v1/crm/contacts/"+a.ID.String(), owner, map[string]any{"name": "Back"}, 422, "contact_inactive")
	// an order known only by the erased phone's HMAC is not re-linked to the erased contact
	before := call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+a.ID.String(), owner, nil, 200)
	publish(t, env, env.Tenant, "sales.order.pending_verification", env.Clock.Now(), map[string]any{"order_id": uuid.New(), "number": "SO-ERASED",
		"phone_hmac": hmac, "currency": "BDT", "total_minor": 99000})
	if after := call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+a.ID.String(), owner, nil, 200); after.Stats.OrdersCount != before.Stats.OrdersCount {
		t.Fatalf("erased contact got a new order: %d → %d", before.Stats.OrdersCount, after.Stats.OrdersCount)
	}
	// the freed phone starts a fresh relationship
	if back := contactsPort(t, env); back != nil {
		nc, err := back.UpsertByPhone(ctx, env.Tenant, contracts.UpsertContactInput{Phone: "01911500009", Name: "Returning"})
		if err != nil || nc.ID == a.ID || nc.Name != "Returning" {
			t.Fatalf("returning customer %+v %v", nc, err)
		}
	}
	_, err = reg.Invoke(ctx, module.ActionCall{Key: crm.ActionAnonymizeContact, TenantID: &env.Tenant, Confirm: true,
		Input: json.RawMessage(fmt.Sprintf(`{"contact_id":%q}`, a.ID))}, nil)
	must.NoErr(t, err, "erasure must be idempotent")
	// merge action via registry
	x := createContact(t, env, owner, map[string]any{"name": "X"})
	y := createContact(t, env, owner, map[string]any{"name": "Y"})
	_, err = reg.Invoke(ctx, module.ActionCall{Key: crm.ActionMergeContacts, TenantID: &env.Tenant, Confirm: true,
		Input: json.RawMessage(fmt.Sprintf(`{"primary_id":%q,"duplicate_ids":[%q]}`, x.ID, y.ID))}, nil)
	must.NoErr(t, err)
	h := env.Deps.Platform.Registry
	mod, _ := h.Get(crm.ModuleID)
	if hc := mod.(module.HealthChecker).Health(ctx); hc.Status != module.HealthOK {
		t.Fatalf("health %+v", hc)
	}
}
