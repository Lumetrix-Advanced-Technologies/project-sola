package checkout_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

const (
	pubBase = "/public/v1/checkout"
	apiBase = "/v1/checkout"
)

type harness struct {
	env    *testkit.Env
	mod    module.Module
	cat    *fakeCatalog
	ord    *fakeOrders
	crm    *fakeContacts
	links  contracts.Links
	tenant uuid.UUID

	hoodie, saree, shawl contracts.Product
}

func setup(t *testing.T) *harness {
	t.Helper()
	mod := checkout.New()
	env := testkit.New(t, mod)
	h := &harness{env: env, mod: mod, cat: newFakeCatalog(), crm: newFakeContacts(), tenant: env.Tenant}
	h.ord = newFakeOrders(h.cat)
	ports.Replace[contracts.Catalog](env.Deps.Ports, h.cat)
	ports.Replace[contracts.Orders](env.Deps.Ports, h.ord)
	ports.Replace[contracts.Contacts](env.Deps.Ports, h.crm)
	h.links = ports.MustGet[contracts.Links](env.Deps.Ports)
	h.hoodie = h.cat.add("DT-HOOD-001", "Fleece Hoodie", 189000)
	h.saree = h.cat.add("DT-SAREE-010", "Tangail Taant Saree", 320000)
	h.shawl = h.cat.add("DT-SHAWL-004", "Wool Shawl", 120000)
	h.set(t, map[string]any{"merchant_name": "Dhaka Threads"})
	return h
}

// set overrides tenant settings (merging into what is already overridden).
func (h *harness) set(t *testing.T, kv map[string]any) {
	t.Helper()
	cur, err := h.env.Deps.Settings.Get(context.Background(), &h.tenant, checkout.ModuleID)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range kv {
		cur[k] = v
	}
	if _, err := h.env.Deps.Settings.Set(context.Background(), &h.tenant, checkout.ModuleID, cur, "test"); err != nil {
		t.Fatalf("settings: %v", err)
	}
}

func (h *harness) cart(lines ...contracts.CartLine) contracts.LinkInput {
	return contracts.LinkInput{Purpose: contracts.LinkCheckout, Channel: contracts.ChannelMessenger, ConversationID: "conv-1", Cart: lines}
}

func cl(p contracts.Product, n int64) contracts.CartLine {
	return contracts.CartLine{ProductID: p.ID, Qty: qty.Int(n)}
}

func (h *harness) issue(t *testing.T, in contracts.LinkInput) (url, token string) {
	t.Helper()
	url, token, err := h.links.IssueOrderLink(context.Background(), h.tenant, in)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if !strings.HasSuffix(url, "/"+token) {
		t.Fatalf("url %q does not end with the token", url)
	}
	return url, token
}

// pub performs a public request (no credentials). headers are key, value pairs.
func (h *harness) pub(t *testing.T, method, path string, body any, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	return h.env.Do(t, method, pubBase+path, "", body, headers...)
}

func (h *harness) api(t *testing.T, role, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return h.env.Do(t, method, apiBase+path, h.env.Token(t, role), body)
}

func goodSubmit() map[string]any {
	return map[string]any{"name": "Nusrat Jahan", "phone": "01712345678",
		"address":        map[string]any{"line1": "House 12, Road 5", "area": "Dhanmondi", "district": "Dhaka"},
		"payment_method": "cod", "note": "call before delivery"}
}

func with(base map[string]any, kv map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range kv {
		out[k] = v
	}
	return out
}

type outboxRow struct {
	Type    string
	Subject string
	Data    map[string]any
}

// events returns the tenant's outbox rows whose type starts with prefix, oldest first.
func (h *harness) events(t *testing.T, prefix string) []outboxRow {
	t.Helper()
	var out []outboxRow
	err := h.env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT type, subject, data FROM platform.outbox
			WHERE tenant_id=$1 AND type LIKE $2 ORDER BY created_at, id`, h.tenant, prefix+"%")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r outboxRow
			var b []byte
			if err := rows.Scan(&r.Type, &r.Subject, &b); err != nil {
				return err
			}
			if err := json.Unmarshal(b, &r.Data); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("outbox: %v", err)
	}
	return out
}

func count(rows []outboxRow, typ string) int {
	n := 0
	for _, r := range rows {
		if r.Type == typ {
			n++
		}
	}
	return n
}

// publish puts a foreign event on the bus the way its producer would (inside a tenant transaction).
func (h *harness) publish(t *testing.T, typ string, data map[string]any) {
	t.Helper()
	e, err := events.New(h.tenant, typ, uuid.NewString(), data)
	if err != nil {
		t.Fatal(err)
	}
	err = h.env.DB.InTenantTx(context.Background(), h.tenant, func(tx pgx.Tx) error {
		return h.env.Deps.Bus.PublishTx(context.Background(), tx, e)
	})
	if err != nil {
		t.Fatalf("publish %s: %v", typ, err)
	}
	h.env.Drain(t)
}

func code(rec *httptest.ResponseRecorder) string { return testkit.ProblemCode(rec) }

func mustJSON[T any](t *testing.T, rec *httptest.ResponseRecorder, want int) T {
	t.Helper()
	testkit.Status(t, rec, want)
	return testkit.JSON[T](t, rec)
}

func (h *harness) detail(t *testing.T, id uuid.UUID) checkout.LinkDetail {
	t.Helper()
	return mustJSON[checkout.LinkDetail](t, h.api(t, "owner", "GET", "/links/"+id.String(), nil), 200)
}

// linkID resolves the id behind a token through the port.
func (h *harness) linkID(t *testing.T, token string) uuid.UUID {
	t.Helper()
	info, err := h.links.ResolveLink(context.Background(), token)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	return info.ID
}

// ---------------------------------------------------------------------------------------------------

func TestIssueAndPublicView(t *testing.T) {
	h := setup(t)
	// the legacy "pay in advance" wallet choices (shield's advance flow) are offered only when asked for
	h.set(t, map[string]any{"legacy_wallet_methods": true, "payment_methods": []any{"cod", "bkash", "nagad"}})
	farhana := h.crm.add(contracts.Contact{Name: "Farhana Akter", Phone: "+8801712345678",
		DefaultAddress: &contracts.Address{Line1: "Flat 4B, Green Road", Area: "Farmgate", District: "Dhaka"}})
	h.cat.setQuote(h.hoodie.ID, contracts.Quote{Price: money.BDT(151200), ListPrice: money.BDT(189000), Rule: "event:winter_sale", Detail: "Winter Sale: 20% off",
		EventName: "Winter Sale", Available: true})
	in := h.cart(cl(h.hoodie, 1), cl(h.saree, 2))
	in.ContactID = &farhana.ID
	url, token := h.issue(t, in)
	if !strings.HasPrefix(url, "http://localhost:5175/o/") || len(token) != 71 {
		t.Fatalf("url = %s (token %d chars)", url, len(token))
	}

	rec := h.pub(t, "GET", "/links/"+token, nil, "User-Agent", "Mozilla/5.0 (Linux; Android 13) Mobile Safari/537.36")
	v := mustJSON[checkout.PublicLink](t, rec, 200)
	for header, want := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff"} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("header %s = %q, want %q", header, got, want)
		}
	}
	if v.Link.Purpose != "checkout" || v.Link.Kind != "cart" || v.Link.State != "open" || v.Link.ExpiresInSeconds != 72*3600 {
		t.Errorf("link meta = %+v", v.Link)
	}
	// no accent until the merchant picks one: the page stays neutral and never wears owletly's teal (brand §9); the
	// "Powered by owletly" footer defaults on (D-587)
	if v.Merchant.Name != "Dhaka Threads" || v.Merchant.Initials != "DT" || v.Merchant.LogoColor != "" || !v.Merchant.ShowPoweredBy {
		t.Errorf("merchant = %+v", v.Merchant)
	}
	if len(v.Lines) != 2 {
		t.Fatalf("lines = %+v", v.Lines)
	}
	l0 := v.Lines[0]
	if l0.Name != "Fleece Hoodie" || l0.NameBN == "" || l0.ImageURL == "" || l0.UnitPriceMinor != 151200 || l0.ListPriceMinor != 189000 || l0.PriceRule != "event:winter_sale" ||
		l0.PriceDetail != "Winter Sale: 20% off" || l0.LineTotalMinor != 151200 || !l0.Available || !l0.Editable || l0.MaxQty != qty.Int(10) || l0.Currency != "BDT" {
		t.Errorf("hoodie line = %+v", l0)
	}
	if v.Lines[1].LineTotalMinor != 640000 || v.Lines[1].Qty != qty.Int(2) {
		t.Errorf("saree line = %+v", v.Lines[1])
	}
	if v.Totals == nil || v.Totals.ItemsMinor != 151200+640000 || v.Totals.ItemCount != 3 || v.Totals.Currency != "BDT" {
		t.Errorf("totals = %+v", v.Totals)
	}
	if v.Delivery == nil || v.Delivery.InsideDhakaMinor != 7000 || v.Delivery.OutsideDhakaMinor != 13000 {
		t.Errorf("delivery = %+v", v.Delivery)
	}
	if len(v.Districts) != 64 || len(v.Divisions) != 8 {
		t.Errorf("districts = %d, divisions = %d", len(v.Districts), len(v.Divisions))
	}
	if v.Payment == nil || v.Payment.Default != "cod" || len(v.Payment.Options) != 3 || v.Payment.Options[1].Method != "bkash" || v.Payment.Options[1].Kind != "advance" {
		t.Errorf("payment = %+v", v.Payment)
	}
	if v.Prefill == nil || v.Prefill.Name != "Farhana Akter" || v.Prefill.PhoneMasked != "01•••••5678" || !v.Prefill.HasPhone || !v.Prefill.HasAddress ||
		v.Prefill.Address.District != "Dhaka" || v.Prefill.Address.Line1Hint != "Flat•••" {
		t.Errorf("prefill = %+v", v.Prefill)
	}
	if body := rec.Body.String(); strings.Contains(body, "01712345678") || strings.Contains(body, "Green Road") {
		t.Error("the page payload leaks the saved phone or street address")
	}
	if v.Rules == nil || !v.Rules.AllowQtyEdit || v.Rules.MaxQtyPerLine != 10 || !v.Rules.VouchersEnabled || v.Rules.RequireAddressArea {
		t.Errorf("rules = %+v", v.Rules)
	}

	// the first open is an event (once), carrying the client class; the open is stamped on the link
	h.pub(t, "GET", "/links/"+token, nil)
	h.pub(t, "GET", "/links/"+token, nil)
	h.env.Drain(t)
	ev := h.events(t, "checkout.link.")
	if count(ev, "checkout.link.issued") != 1 || count(ev, "checkout.link.opened") != 1 {
		t.Fatalf("events = %+v", ev)
	}
	for _, e := range ev {
		if e.Type == "checkout.link.opened" && (e.Data["user_agent_class"] != "mobile" || e.Data["purpose"] != "order" || e.Data["link_purpose"] != "checkout") {
			t.Errorf("opened payload = %+v", e.Data)
		}
		if strings.Contains(toJSON(e.Data), token) {
			t.Errorf("%s leaks the token", e.Type)
		}
	}
	d := h.detail(t, h.linkID(t, token))
	if d.OpenedAt == nil || d.OpenCount != 1 { // the two quick re-opens fall inside the throttle window
		t.Errorf("opened_at = %v, open_count = %d", d.OpenedAt, d.OpenCount)
	}
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestSubmitCreatesOrderAndIsIdempotent(t *testing.T) {
	h := setup(t)
	in := h.cart(cl(h.hoodie, 1), cl(h.saree, 2))
	_, token := h.issue(t, in)
	id := h.linkID(t, token)

	rec := h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit(), "User-Agent", "Mozilla/5.0 (iPhone) Instagram")
	res := mustJSON[checkout.SubmitResult](t, rec, 201)
	if res.OrderNumber != "SO-2026-000001" || res.Replayed || res.Outcome != "order_created" || res.Status != contracts.StatusPendingVerification ||
		res.Stage != "verifying" || res.NextAction.Type != "none" || len(res.PublicStatusToken) != 71 || !strings.HasSuffix(res.StatusURL, "/"+res.PublicStatusToken) {
		t.Fatalf("result = %+v", res)
	}
	if res.PublicStatusToken == token {
		t.Fatal("the status link must be a different token than the checkout link")
	}
	if res.Totals.ItemsMinor != 189000+640000 || res.Totals.DeliveryMinor != 7000 || res.Totals.TotalMinor != 189000+640000+7000 || res.Totals.DueMinor != res.Totals.TotalMinor {
		t.Errorf("totals = %+v", res.Totals)
	}

	if h.ord.createCount() != 1 {
		t.Fatalf("orders created = %d", h.ord.createCount())
	}
	c := h.ord.created[0]
	if c.In.IdempotencyKey != "checkout:"+id.String() || !c.In.Submit || c.In.Channel != contracts.ChannelMessenger || c.In.PaymentMethod != "cod" ||
		c.In.Customer.Phone != "+8801712345678" || c.In.Customer.Name != "Nusrat Jahan" || c.In.Notes != "call before delivery" ||
		c.In.ShippingAddress.District != "Dhaka" || c.In.ShippingAddress.Division != "Dhaka" || c.In.ShippingAddress.Area != "Dhanmondi" ||
		c.In.ShippingAddress.Line1 != "House 12, Road 5" || len(c.In.Lines) != 2 || c.In.Lines[1].Qty != qty.Int(2) {
		t.Errorf("order input = %+v", c.In)
	}
	if c.In.Source.CheckoutLinkID == nil || *c.In.Source.CheckoutLinkID != id || c.In.Source.ConversationID != "conv-1" {
		t.Errorf("order source = %+v", c.In.Source)
	}
	if c.In.ContactID == nil || len(h.crm.upserts) != 1 || h.crm.upserts[0].Phone != "+8801712345678" || h.crm.upserts[0].Source != contracts.ChannelMessenger {
		t.Errorf("contact upsert = %+v (order contact %v)", h.crm.upserts, c.In.ContactID)
	}

	// link bookkeeping, submission record, events, audit
	d := h.detail(t, id)
	if d.State != "submitted" || d.Uses != 1 || d.OrderID == nil || d.SubmittedAt == nil || len(d.Submissions) != 1 {
		t.Fatalf("link detail = %+v", d.LinkView)
	}
	sub := d.Submissions[0]
	if sub.Outcome != "order_created" || sub.OrderNumber != res.OrderNumber || sub.PaymentMethod != "cod" || sub.UserAgent == "" {
		t.Errorf("submission = %+v", sub)
	}
	if p := string(sub.Payload); strings.Contains(p, "01712345678") || strings.Contains(p, "House 12") || strings.Contains(p, "Nusrat") {
		t.Errorf("the dispute record keeps PII: %s", p)
	}
	h.env.Drain(t)
	ev := h.events(t, "checkout.")
	if count(ev, "checkout.submission.received") != 1 || count(ev, "checkout.link.completed") != 1 || count(ev, "checkout.link.issued") != 2 {
		t.Fatalf("events = %v", ev)
	}
	for _, e := range ev {
		if e.Type == "checkout.submission.received" && (e.Data["outcome"] != "order_created" || e.Data["order_id"] == nil || e.Data["link_jti"] != id.String()) {
			t.Errorf("submission event = %+v", e.Data)
		}
		if e.Type == "checkout.link.completed" && (e.Data["order_id"] == nil || e.Data["jti"] != id.String()) {
			t.Errorf("completed event = %+v", e.Data)
		}
		for _, secret := range []string{token, res.PublicStatusToken, "01712345678", "Nusrat", "House 12"} {
			if strings.Contains(toJSON(e.Data), secret) {
				t.Errorf("%s payload leaks %q", e.Type, secret)
			}
		}
	}
	if n := auditCount(t, h, "checkout.link.submitted"); n != 1 {
		t.Errorf("audit entries = %d", n)
	}

	// a flaky phone retries: same customer → same answer, no second order
	rec = h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit())
	again := mustJSON[checkout.SubmitResult](t, rec, 200)
	if !again.Replayed || again.OrderNumber != res.OrderNumber || again.PublicStatusToken != res.PublicStatusToken || again.Status != contracts.StatusPendingVerification {
		t.Errorf("replay = %+v", again)
	}
	// ... and omitting the phone (saved details) is not a way to dodge the check: another number is refused
	rec = h.pub(t, "POST", "/links/"+token+"/submit", with(goodSubmit(), map[string]any{"phone": "01999999999"}))
	if rec.Code != 409 || code(rec) != "link_used" {
		t.Errorf("other phone: %d %s", rec.Code, rec.Body.String())
	}
	if h.ord.createCount() != 1 {
		t.Fatalf("orders created after retries = %d", h.ord.createCount())
	}

	// the page now says "already ordered" and points at the status page
	view := mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200)
	if view.Link.State != "submitted" || view.Submitted == nil || view.Submitted.OrderNumber != res.OrderNumber || view.Submitted.PublicStatusToken != res.PublicStatusToken ||
		view.Status == nil || view.Lines != nil {
		t.Errorf("submitted view = %+v", view)
	}

	// status endpoint: the status token, and (as a convenience) the used checkout token
	for _, tok := range []string{res.PublicStatusToken, token} {
		st := mustJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+tok+"/status", nil), 200)
		if st.OrderNumber != res.OrderNumber || st.Status != contracts.StatusPendingVerification || st.Stage != "verifying" || st.NextAction.Type != "none" ||
			st.PollAfterSeconds != 5 || st.PaymentMethod == "" || len(st.Lines) != 2 || st.DeliveryDistrict != "Dhaka" {
			t.Errorf("status = %+v", st)
		}
	}
}

func auditCount(t *testing.T, h *harness, action string) int {
	t.Helper()
	var n int
	err := h.env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.audit_log WHERE tenant_id=$1 AND action=$2`, h.tenant, action).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSubmitConcurrentlyCreatesOneOrder(t *testing.T) {
	h := setup(t)
	h.ord.createDelay = 40 * time.Millisecond // widen the race window
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))

	const n = 6
	var wg sync.WaitGroup
	codes := make([]int, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit()).Code
		}(i)
	}
	wg.Wait()
	created, replayed := 0, 0
	for _, c := range codes {
		switch c {
		case 201:
			created++
		case 200:
			replayed++
		default:
			t.Errorf("unexpected status %d in %v", c, codes)
		}
	}
	if created != 1 || replayed != n-1 || h.ord.createCount() != 1 {
		t.Fatalf("created=%d replayed=%d orders=%d (codes %v)", created, replayed, h.ord.createCount(), codes)
	}
}

func TestSubmitValidation(t *testing.T) {
	h := setup(t)
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1), cl(h.saree, 1)))
	post := func(body map[string]any) *httptest.ResponseRecorder {
		return h.pub(t, "POST", "/links/"+token+"/submit", body)
	}
	fieldsOf := func(rec *httptest.ResponseRecorder) map[string]string {
		var p struct {
			Errors []struct{ Field, Code string } `json:"errors"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		out := map[string]string{}
		for _, e := range p.Errors {
			out[e.Field] = e.Code
		}
		return out
	}

	cases := []struct {
		name  string
		body  map[string]any
		field string
		code  string
	}{
		{"bad phone", with(goodSubmit(), map[string]any{"phone": "12345"}), "phone", "invalid_phone"},
		{"landline", with(goodSubmit(), map[string]any{"phone": "02-9876543"}), "phone", "invalid_phone"},
		{"missing name", with(goodSubmit(), map[string]any{"name": ""}), "name", "required"},
		{"unknown district", with(goodSubmit(), map[string]any{"address": map[string]any{"line1": "House 12, Road 5", "district": "Atlantis"}}), "address.district", "unknown_district"},
		{"missing district", with(goodSubmit(), map[string]any{"address": map[string]any{"line1": "House 12, Road 5"}}), "address.district", "required"},
		{"short address", with(goodSubmit(), map[string]any{"address": map[string]any{"line1": "x", "district": "Dhaka"}}), "address.line1", "required"},
		{"unavailable payment method", with(goodSubmit(), map[string]any{"payment_method": "card"}), "payment_method", "not_available"},
		{"qty over the limit", with(goodSubmit(), map[string]any{"lines": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "11"}}}), "lines[0].qty", "out_of_range"},
		{"zero qty", with(goodSubmit(), map[string]any{"lines": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "0"}}}), "lines[0].qty", "invalid"},
		{"product not on the link", with(goodSubmit(), map[string]any{"lines": []any{map[string]any{"product_id": h.shawl.ID, "qty": "1"}}}), "lines[0].product_id", "not_in_link"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := post(c.body)
			if rec.Code != 400 || code(rec) != "validation_failed" {
				t.Fatalf("status %d code %s: %s", rec.Code, code(rec), rec.Body.String())
			}
			if got := fieldsOf(rec)[c.field]; got != c.code {
				t.Errorf("field %s code = %q, want %q (all: %v)", c.field, got, c.code, fieldsOf(rec))
			}
		})
	}
	if rec := post(with(goodSubmit(), map[string]any{"role": "owner"})); rec.Code != 400 {
		t.Errorf("unknown field accepted: %d", rec.Code)
	}
	if rec := h.pub(t, "POST", "/links/"+token+"/submit", "{not json"); rec.Code != 400 {
		t.Errorf("malformed body: %d", rec.Code)
	}
	if h.ord.createCount() != 0 {
		t.Fatalf("an invalid submit created an order")
	}
	// validation failures are not recorded as rejected submissions (the customer just fixes the field)
	d := h.detail(t, h.linkID(t, token))
	if len(d.Submissions) != 0 || d.State != "open" {
		t.Errorf("after validation errors: %+v", d)
	}
}

func TestSubmitLineRules(t *testing.T) {
	h := setup(t)
	post := func(token string, body map[string]any) *httptest.ResponseRecorder {
		return h.pub(t, "POST", "/links/"+token+"/submit", body)
	}
	ln := func(p contracts.Product, q string) map[string]any {
		return map[string]any{"product_id": p.ID, "qty": q}
	}

	t.Run("change quantity and remove a line", func(t *testing.T) {
		_, token := h.issue(t, h.cart(cl(h.hoodie, 1), cl(h.saree, 1)))
		res := mustJSON[checkout.SubmitResult](t, post(token, with(goodSubmit(), map[string]any{"lines": []any{ln(h.saree, "3")}})), 201)
		c := h.ord.created[len(h.ord.created)-1]
		if len(c.In.Lines) != 1 || c.In.Lines[0].ProductID != h.saree.ID || c.In.Lines[0].Qty != qty.Int(3) || res.Totals.ItemsMinor != 3*320000 {
			t.Errorf("order lines = %+v, totals %+v", c.In.Lines, res.Totals)
		}
	})
	t.Run("a link with locked quantities", func(t *testing.T) {
		h.set(t, map[string]any{"allow_qty_edit": false})
		defer h.set(t, map[string]any{"allow_qty_edit": true})
		_, token := h.issue(t, h.cart(cl(h.hoodie, 2)))
		view := mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200)
		if view.Lines[0].Editable || view.Lines[0].MaxQty != qty.Int(2) || view.Rules.AllowQtyEdit {
			t.Errorf("locked line = %+v rules %+v", view.Lines[0], view.Rules)
		}
		if rec := post(token, with(goodSubmit(), map[string]any{"lines": []any{ln(h.hoodie, "3")}})); rec.Code != 422 || code(rec) != "qty_edit_disabled" {
			t.Errorf("locked qty change: %d %s", rec.Code, rec.Body.String())
		}
		testkit.Status(t, post(token, goodSubmit()), 201) // the cart as it is
	})
	t.Run("a stricter max quantity", func(t *testing.T) {
		h.set(t, map[string]any{"max_qty_per_line": 2})
		defer h.set(t, map[string]any{"max_qty_per_line": 10})
		_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
		if rec := post(token, with(goodSubmit(), map[string]any{"lines": []any{ln(h.hoodie, "3")}})); rec.Code != 400 {
			t.Errorf("qty 3 with max 2: %d", rec.Code)
		}
		testkit.Status(t, post(token, with(goodSubmit(), map[string]any{"lines": []any{ln(h.hoodie, "2")}})), 201)
	})
	t.Run("pick a size for a template line", func(t *testing.T) {
		tpl, vs := h.cat.addTemplate("DT-KURTI-020", "Cotton Kurti", 95000, "S", "M", "L")
		_, token := h.issue(t, h.cart(cl(tpl, 1)))
		view := mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200)
		l := view.Lines[0]
		if !l.VariantRequired || l.Available || len(l.Variants) != 3 || l.Unavailable != "variant_required" || view.Delivery != nil {
			t.Errorf("template line = %+v (delivery %+v)", l, view.Delivery)
		}
		// without choosing, the order system says variant_required and the attempt is recorded
		if rec := post(token, goodSubmit()); rec.Code != 422 || code(rec) != "variant_required" {
			t.Fatalf("no variant: %d %s", rec.Code, rec.Body.String())
		}
		// a variant of some other template is not allowed
		other, ovs := h.cat.addTemplate("DT-KURTI-021", "Silk Kurti", 125000, "M")
		_ = other
		if rec := post(token, with(goodSubmit(), map[string]any{"lines": []any{ln(ovs[0], "1")}})); rec.Code != 400 {
			t.Errorf("foreign variant: %d %s", rec.Code, rec.Body.String())
		}
		res := mustJSON[checkout.SubmitResult](t, post(token, with(goodSubmit(), map[string]any{"lines": []any{ln(vs[1], "2")}})), 201)
		c := h.ord.created[len(h.ord.created)-1]
		if c.In.Lines[0].ProductID != vs[1].ID || c.In.Lines[0].Qty != qty.Int(2) || res.Totals.ItemsMinor != 190000 {
			t.Errorf("order lines = %+v totals %+v", c.In.Lines, res.Totals)
		}
	})
	t.Run("a stale price is refused", func(t *testing.T) {
		_, token := h.issue(t, h.cart(cl(h.shawl, 1)))
		stale := map[string]any{"product_id": h.shawl.ID, "qty": "1", "expected_unit_price_minor": 99000}
		rec := post(token, with(goodSubmit(), map[string]any{"lines": []any{stale}}))
		if rec.Code != 422 || code(rec) != "price_changed" {
			t.Fatalf("stale price: %d %s", rec.Code, rec.Body.String())
		}
		fresh := map[string]any{"product_id": h.shawl.ID, "qty": "1", "expected_unit_price_minor": 120000}
		testkit.Status(t, post(token, with(goodSubmit(), map[string]any{"lines": []any{fresh}})), 201)
	})
	t.Run("a product that went off sale", func(t *testing.T) {
		p := h.cat.add("DT-RAIN-001", "Raincoat", 150000)
		h.cat.setQuote(p.ID, contracts.Quote{Price: money.BDT(150000), Rule: contracts.RuleOffSeason, Available: false})
		_, token := h.issue(t, h.cart(cl(p, 1), cl(h.hoodie, 1)))
		view := mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200)
		if view.Lines[0].Available || view.Lines[0].Unavailable != "unavailable" || view.Delivery != nil || view.Totals == nil {
			t.Errorf("view = %+v", view.Lines[0])
		}
		if rec := post(token, goodSubmit()); rec.Code != 422 || code(rec) != "product_unavailable" {
			t.Errorf("unavailable: %d %s", rec.Code, rec.Body.String())
		}
	})
}

func TestVouchersAndQuote(t *testing.T) {
	h := setup(t)
	h.set(t, map[string]any{"legacy_wallet_methods": true})
	_, token := h.issue(t, h.cart(cl(h.saree, 1)))
	quote := func(body map[string]any) *httptest.ResponseRecorder {
		return h.pub(t, "POST", "/links/"+token+"/quote", body)
	}

	q := mustJSON[checkout.PublicQuote](t, quote(map[string]any{"address": map[string]any{"district": "Dhaka"}}), 200)
	if !q.DeliveryKnown || q.Totals.DeliveryMinor != 7000 || q.Totals.TotalMinor != 327000 || q.VoucherApplied || q.District != "Dhaka" {
		t.Errorf("inside Dhaka = %+v", q)
	}
	q = mustJSON[checkout.PublicQuote](t, quote(map[string]any{"address": map[string]any{"district": "Sylhet"}, "payment_method": "bkash"}), 200)
	if q.Totals.DeliveryMinor != 13000 || q.Totals.TotalMinor != 333000 || q.PaymentMethod != "bkash" {
		t.Errorf("outside Dhaka = %+v", q)
	}
	q = mustJSON[checkout.PublicQuote](t, quote(map[string]any{}), 200)
	if q.DeliveryKnown || q.District != "" {
		t.Errorf("no district yet = %+v", q)
	}
	q = mustJSON[checkout.PublicQuote](t, quote(map[string]any{"address": map[string]any{"district": "ঢাকা"}, "voucher_code": "welcome10",
		"lines": []any{map[string]any{"product_id": h.saree.ID, "qty": "2"}}}), 200)
	if !q.VoucherApplied || q.Totals.DiscountMinor != 64000 || q.Totals.TotalMinor != 640000-64000+7000 {
		t.Errorf("voucher quote = %+v", q)
	}
	if rec := quote(map[string]any{"voucher_code": "NOPE"}); rec.Code != 422 || code(rec) != "voucher_not_found" {
		t.Errorf("unknown voucher: %d %s", rec.Code, rec.Body.String())
	}
	if rec := quote(map[string]any{"address": map[string]any{"district": "Atlantis"}}); rec.Code != 400 {
		t.Errorf("unknown district: %d", rec.Code)
	}
	if rec := quote(map[string]any{"payment_method": "card"}); rec.Code != 400 {
		t.Errorf("bad payment method: %d", rec.Code)
	}
	if len(h.ord.created) != 0 {
		t.Fatal("quoting must not create orders")
	}

	// the voucher flows into the order; a rejected code is recorded and leaves the link usable
	rec := h.pub(t, "POST", "/links/"+token+"/submit", with(goodSubmit(), map[string]any{"voucher_code": "BADCODE"}))
	if rec.Code != 422 || code(rec) != "voucher_not_found" {
		t.Fatalf("bad voucher on submit: %d %s", rec.Code, rec.Body.String())
	}
	d := h.detail(t, h.linkID(t, token))
	if d.State != "open" || len(d.Submissions) != 1 || d.Submissions[0].Outcome != "rejected" || d.Submissions[0].RejectCode != "voucher_not_found" {
		t.Fatalf("rejected attempt = %+v / %+v", d.LinkView, d.Submissions)
	}
	if d.Uses != 0 || h.ord.createCount() != 0 {
		t.Fatal("a rejected attempt must not consume the link or create an order")
	}
	res := mustJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+token+"/submit", with(goodSubmit(), map[string]any{"voucher_code": "WELCOME10"})), 201)
	if res.Totals.DiscountMinor != 32000 || h.ord.created[0].Opts.VoucherCode != "WELCOME10" {
		t.Errorf("order with voucher: %+v / %+v", res.Totals, h.ord.created[0].Opts)
	}
	h.env.Drain(t)
	ev := h.events(t, "checkout.submission.received")
	if len(ev) != 2 || ev[0].Data["outcome"] != "rejected" || ev[0].Data["reject_code"] != "voucher_not_found" || ev[1].Data["outcome"] != "order_created" {
		t.Errorf("submission events = %+v", ev)
	}

	// the flag switches vouchers off everywhere
	if err := h.env.Deps.Flags.Set(context.Background(), &h.tenant, checkout.FlagVouchers, false, "test"); err != nil {
		t.Fatal(err)
	}
	_, token2 := h.issue(t, h.cart(cl(h.saree, 1)))
	if rec := h.pub(t, "POST", "/links/"+token2+"/submit", with(goodSubmit(), map[string]any{"voucher_code": "WELCOME10"})); rec.Code != 422 || code(rec) != "vouchers_disabled" {
		t.Errorf("flag off: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.pub(t, "POST", "/links/"+token2+"/quote", map[string]any{"voucher_code": "WELCOME10"}); rec.Code != 422 || code(rec) != "vouchers_disabled" {
		t.Errorf("flag off (quote): %d", rec.Code)
	}
	view := mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token2, nil), 200)
	if view.Rules.VouchersEnabled {
		t.Error("the page still offers a voucher field")
	}
}

func TestDeadLinks(t *testing.T) {
	h := setup(t)
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))

	// tampered, truncated, random and foreign tokens are all the same 404
	flip := []byte(token)
	if flip[10] == 'A' {
		flip[10] = 'B'
	} else {
		flip[10] = 'A'
	}
	for name, bad := range map[string]string{"flipped": string(flip), "short": token[:40], "random": strings.Repeat("Ab3_", 20)[:71], "garbage": "not-a-token!", "nul": "%00%00"} {
		for _, path := range []string{"/links/" + bad, "/orders/" + bad + "/status"} {
			rec := h.pub(t, "GET", path, nil)
			if rec.Code != 404 || code(rec) != "link_not_found" {
				t.Errorf("%s %s: %d %s", name, path, rec.Code, rec.Body.String())
			}
		}
		if rec := h.pub(t, "POST", "/links/"+bad+"/submit", goodSubmit()); rec.Code != 404 {
			t.Errorf("%s submit: %d", name, rec.Code)
		}
	}

	// a path that tries to leave the route never reaches a handler: still a plain 404
	for _, path := range []string{"/links/../../etc/passwd", "/orders/../../etc/passwd/status"} {
		if rec := h.pub(t, "GET", path, nil); rec.Code != 404 {
			t.Errorf("traversal %s: %d", path, rec.Code)
		}
	}

	// revoked
	if err := h.links.RevokeLink(context.Background(), h.tenant, h.linkID(t, token), "customer asked"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ method, path string }{{"GET", "/links/" + token}, {"POST", "/links/" + token + "/quote"}, {"POST", "/links/" + token + "/submit"}} {
		rec := h.pub(t, c.method, c.path, map[string]any{})
		if rec.Code != 404 || code(rec) != "link_revoked" {
			t.Errorf("revoked %s %s: %d %s", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
	if _, err := h.links.ResolveLink(context.Background(), token); err == nil {
		t.Error("ResolveLink accepted a revoked link")
	}

	// expired: the signed expiry and the row agree
	_, token2 := h.issue(t, h.cart(cl(h.hoodie, 1)))
	h.env.Clock.Advance(73 * time.Hour)
	for _, c := range []struct{ method, path string }{{"GET", "/links/" + token2}, {"POST", "/links/" + token2 + "/submit"}, {"GET", "/orders/" + token2 + "/status"}} {
		rec := h.pub(t, c.method, c.path, goodSubmit())
		if rec.Code != 404 || code(rec) != "link_expired" {
			t.Errorf("expired %s %s: %d %s", c.method, c.path, rec.Code, rec.Body.String())
		}
	}
	if h.ord.createCount() != 0 {
		t.Fatal("a dead link created an order")
	}
}

func TestStatusEndpoint(t *testing.T) {
	h := setup(t)
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
	res := mustJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit()), 201)
	orderID := h.ord.created[0]
	_ = orderID
	var oid uuid.UUID
	for id := range h.ord.orders {
		oid = id
	}
	get := func() checkout.PublicStatus {
		return mustJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil), 200)
	}

	type row struct {
		status contracts.OrderStatus
		stage  string
		next   string
		poll   int
	}
	for _, r := range []row{
		{contracts.StatusPendingVerification, "verifying", "none", 5},
		{contracts.StatusVoiceConfirming, "verifying", "await_call", 5},
		{contracts.StatusAdvanceRequired, "awaiting_payment", "pay_advance", 5},
		{contracts.StatusReadyForDispatch, "confirmed", "none", 60},
		{contracts.StatusDispatched, "shipped", "none", 120},
		{contracts.StatusDelivered, "delivered", "none", 0},
		{contracts.StatusCancelled, "cancelled", "none", 0},
		{contracts.StatusRefused, "returned", "none", 0},
	} {
		h.ord.setStatus(oid, r.status)
		st := get()
		if st.Status != r.status || st.Stage != r.stage || st.NextAction.Type != r.next || st.PollAfterSeconds != r.poll {
			t.Errorf("%s: %+v", r.status, st)
		}
	}

	// pay_advance without a link yet: the action is known, the payment page is not
	h.ord.setStatus(oid, contracts.StatusAdvanceRequired)
	if st := get(); st.NextAction.PaymentURL != "" || st.NextAction.AmountMinor != nil {
		t.Errorf("no advance link yet: %+v", st.NextAction)
	}
	// shield issues the advance-fee link through the port: now the status carries the payment URL and amount
	fee := money.BDT(7000)
	advURL, advTok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee, Channel: contracts.ChannelMessenger, TTL: 24 * time.Hour})
	st := get()
	if st.NextAction.Type != "pay_advance" || st.NextAction.PaymentURL != advURL || st.NextAction.AmountMinor == nil || *st.NextAction.AmountMinor != 7000 ||
		st.NextAction.Currency != "BDT" || st.NextAction.ExpiresAt == nil {
		t.Errorf("pay_advance = %+v", st.NextAction)
	}
	adv := mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+advTok, nil), 200)
	if adv.Link.Purpose != "advance_fee" || adv.Advance == nil || adv.Advance.AmountMinor != 7000 || adv.Advance.Paid || len(adv.Advance.Methods) != 2 ||
		adv.Status == nil || adv.Status.OrderNumber != res.OrderNumber || adv.Lines != nil {
		t.Errorf("advance page = %+v", adv)
	}
	if rec := h.pub(t, "POST", "/links/"+advTok+"/submit", goodSubmit()); rec.Code != 422 || code(rec) != "link_purpose_mismatch" {
		t.Errorf("submitting an advance link: %d %s", rec.Code, rec.Body.String())
	}

	// tracking appears once there is a parcel
	h.ord.setStatus(oid, contracts.StatusDispatched)
	h.ord.setTracking(oid, "steadfast", "SF123456")
	if st := get(); st.Tracking == nil || st.Tracking.Courier != "steadfast" || st.Tracking.TrackingID != "SF123456" {
		t.Errorf("tracking = %+v", st.Tracking)
	}
	// the status page never carries contact details
	body := h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil).Body.String()
	for _, secret := range []string{"01712345678", "House 12", "Nusrat"} {
		if strings.Contains(body, secret) {
			t.Errorf("status leaks %q", secret)
		}
	}
	// a plain order-status link works the same through GET link
	view := mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+res.PublicStatusToken, nil), 200)
	if view.Link.Purpose != "order_status" || view.Status == nil || view.Status.OrderNumber != res.OrderNumber || view.Lines != nil {
		t.Errorf("status link view = %+v", view)
	}
	// an order that vanished is a 404, not a 500
	delete(h.ord.orders, oid)
	if rec := h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil); rec.Code != 404 {
		t.Errorf("missing order: %d", rec.Code)
	}
	// a cart link that never produced an order has no status
	_, open := h.issue(t, h.cart(cl(h.hoodie, 1)))
	if rec := h.pub(t, "GET", "/orders/"+open+"/status", nil); rec.Code != 404 {
		t.Errorf("status of an unused cart link: %d", rec.Code)
	}
}

func TestAdvanceAndLiveLinksAreIdempotent(t *testing.T) {
	h := setup(t)
	oid := uuid.New()
	fee := money.BDT(7000)
	in := contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee, TTL: 24 * time.Hour}
	u1, t1 := h.issue(t, in)
	u2, t2 := h.issue(t, in)
	if u1 != u2 || t1 != t2 {
		t.Fatal("re-issuing the same advance fee must return the same link")
	}
	// a different fee supersedes the old link
	fee2 := money.BDT(12000)
	in.Amount = &fee2
	_, t3 := h.issue(t, in)
	if t3 == t1 {
		t.Fatal("a new amount needs a new link")
	}
	if rec := h.pub(t, "GET", "/links/"+t1, nil); rec.Code != 404 || code(rec) != "link_revoked" {
		t.Errorf("superseded link: %d %s", rec.Code, rec.Body.String())
	}
	if view := mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+t3, nil), 200); view.Advance.AmountMinor != 12000 {
		t.Errorf("new link amount = %+v", view.Advance)
	}
	h.env.Drain(t)
	if n := count(h.events(t, "checkout.link."), "checkout.link.revoked"); n != 1 {
		t.Errorf("revoked events = %d", n)
	}

	// the live lock: one link per reservation
	live := contracts.LinkInput{Purpose: contracts.LinkLiveCheckout, ReservationRef: "live:cmt-1", Cart: []contracts.CartLine{cl(h.saree, 1)}, TTL: 10 * time.Minute,
		LiveSessionID: ptr(uuid.New())}
	_, l1 := h.issue(t, live)
	_, l2 := h.issue(t, live)
	if l1 != l2 {
		t.Fatal("one live link per reservation")
	}
	info, err := h.links.ResolveLink(context.Background(), l1)
	if err != nil || info.Purpose != contracts.LinkLiveCheckout || info.ReservationRef != "live:cmt-1" || info.LiveSessionID == nil || info.Channel != contracts.ChannelLiveStream ||
		time.Until(info.ExpiresAt) > 0 && info.ExpiresAt.Sub(h.env.Clock.Now()) != 10*time.Minute {
		t.Errorf("live info = %+v, %v", info, err)
	}
	// and it expires with the lock: 11 minutes later the link is dead
	h.env.Clock.Advance(11 * time.Minute)
	if rec := h.pub(t, "GET", "/links/"+l1, nil); rec.Code != 404 || code(rec) != "link_expired" {
		t.Errorf("live link after the lock expired: %d %s", rec.Code, rec.Body.String())
	}
}

func ptr[T any](v T) *T { return &v }

func TestEventConsumers(t *testing.T) {
	h := setup(t)
	oid := h.ord.addDraft("Rahim Uddin", "+8801712345678", contracts.OrderLineInput{ProductID: h.hoodie.ID, Qty: qty.Int(1)}).ID
	fee := money.BDT(7000)
	_, advTok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee})
	_, statusTok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkOrderStatus, OrderID: &oid})
	_, liveTok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkLiveCheckout, ReservationRef: "live:cmt-9", Cart: []contracts.CartLine{cl(h.saree, 1)}, TTL: 10 * time.Minute})
	_, otherLive := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkLiveCheckout, ReservationRef: "live:cmt-10", Cart: []contracts.CartLine{cl(h.saree, 1)}, TTL: 10 * time.Minute})
	state := func(tok string) string {
		rec := h.pub(t, "GET", "/links/"+tok, nil)
		if rec.Code != 200 {
			return code(rec)
		}
		return testkit.JSON[checkout.PublicLink](t, rec).Link.State
	}

	// live.lock.expired revokes exactly the link of that reservation (and a duplicate delivery is harmless)
	for i := 0; i < 2; i++ {
		h.publish(t, "live.lock.expired", map[string]any{"lock_id": uuid.NewString(), "reservation_ref": "live:cmt-9"})
	}
	if state(liveTok) != "link_revoked" || state(otherLive) != "open" {
		t.Errorf("after live.lock.expired: lock-9 %s, lock-10 %s", state(liveTok), state(otherLive))
	}
	h.publish(t, "live.lock.released", map[string]any{"lock_id": uuid.NewString(), "reservation_ref": "live:cmt-10", "by": "merchant"})
	if state(otherLive) != "link_revoked" {
		t.Errorf("after live.lock.released: %s", state(otherLive))
	}
	h.env.Drain(t)
	revs := h.events(t, "checkout.link.revoked")
	if len(revs) != 2 || revs[0].Data["reason"] != "live_lock_expired" || revs[1].Data["reason"] != "live_lock_released" {
		t.Errorf("revoked events = %+v", revs)
	}

	// a cancelled order loses its actionable links but keeps the tracking link ("cancelled" is the answer it shows)
	h.publish(t, "sales.order.cancelled", map[string]any{"order_id": oid, "reason": "customer"})
	if state(advTok) != "link_revoked" || state(statusTok) != "open" {
		t.Errorf("after sales.order.cancelled: advance %s, status %s", state(advTok), state(statusTok))
	}

	// shield.advance_fee.paid completes the advance link; a late "expired" for the same order cannot undo it
	oid2 := uuid.New()
	_, adv2 := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid2, Amount: &fee})
	h.publish(t, "shield.advance_fee.paid", map[string]any{"advance_fee_id": uuid.NewString(), "order_id": oid2, "amount_minor": 7000, "currency": "BDT", "wallet_provider": "bkash", "trx_id": "TX1"})
	h.publish(t, "shield.advance_fee.paid", map[string]any{"advance_fee_id": uuid.NewString(), "order_id": oid2, "amount_minor": 7000, "currency": "BDT", "wallet_provider": "bkash", "trx_id": "TX1"})
	h.publish(t, "shield.advance_fee.expired", map[string]any{"advance_fee_id": uuid.NewString(), "order_id": oid2, "action": "manual_review"})
	if state(adv2) != "submitted" {
		t.Errorf("paid advance link: %s", state(adv2))
	}
	if view := mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+adv2, nil), 200); !view.Advance.Paid {
		t.Error("advance page does not say paid")
	}
	if n := count(h.events(t, "checkout.link.completed"), "checkout.link.completed"); n != 1 {
		t.Errorf("completed events = %d, want exactly 1 (duplicate delivery must not republish)", n)
	}
	// ... and shield.advance_fee.expired revokes an unpaid one
	oid3 := uuid.New()
	_, adv3 := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid3, Amount: &fee})
	h.publish(t, "shield.advance_fee.expired", map[string]any{"advance_fee_id": uuid.NewString(), "order_id": oid3, "action": "manual_review"})
	if state(adv3) != "link_revoked" {
		t.Errorf("expired advance link: %s", state(adv3))
	}
}

func TestDraftOrderLink(t *testing.T) {
	h := setup(t)
	draft := h.ord.addDraft("Rafiul Karim", "+8801811223344", contracts.OrderLineInput{ProductID: h.saree.ID, Qty: qty.Int(2)})
	// staff sends the customer a "confirm your order" link for a draft they typed in the console
	rec := h.api(t, "sales", "POST", "/links", map[string]any{"order_id": draft.ID, "channel": "whatsapp"})
	created := mustJSON[checkout.CreatedLink](t, rec, 201)
	token := created.URL[strings.LastIndex(created.URL, "/")+1:]
	if created.Link.Kind != "order" || created.Link.Purpose != "checkout" || created.Link.OrderID == nil {
		t.Fatalf("created = %+v", created.Link)
	}

	view := mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200)
	if len(view.Lines) != 1 || view.Lines[0].Editable || view.Lines[0].MaxQty != qty.Int(2) || view.Prefill.Name != "Rafiul Karim" || view.Prefill.PhoneMasked != "01•••••3344" ||
		!view.Prefill.HasAddress || view.QuoteErr != nil || view.Delivery == nil {
		t.Errorf("draft view = %+v / %+v", view.Lines, view.Prefill)
	}
	// its lines are fixed, a voucher cannot be bolted on
	rec = h.pub(t, "POST", "/links/"+token+"/submit", with(goodSubmit(), map[string]any{"lines": []any{map[string]any{"product_id": h.saree.ID, "qty": "3"}}}))
	if rec.Code != 422 || code(rec) != "qty_edit_disabled" {
		t.Errorf("edit lines of a draft: %d %s", rec.Code, rec.Body.String())
	}
	if rec = h.pub(t, "POST", "/links/"+token+"/submit", with(goodSubmit(), map[string]any{"voucher_code": "WELCOME10"})); rec.Code != 422 || code(rec) != "voucher_not_applicable" {
		t.Errorf("voucher on a draft: %d %s", rec.Code, rec.Body.String())
	}

	res := mustJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+token+"/submit", with(goodSubmit(), map[string]any{"phone": "01811223344"})), 201)
	if res.Outcome != "order_updated" || res.OrderNumber != draft.Number || res.Status != contracts.StatusPendingVerification {
		t.Fatalf("result = %+v", res)
	}
	if h.ord.createCount() != 0 || len(h.ord.addrs) != 1 || h.ord.addrs[0].Addr.District != "Dhaka" || h.ord.addrs[0].Addr.Line1 != "House 12, Road 5" ||
		len(h.ord.trans) != 1 || h.ord.trans[0].To != contracts.StatusPendingVerification {
		t.Errorf("order calls: created=%d addrs=%+v trans=%+v", h.ord.createCount(), h.ord.addrs, h.ord.trans)
	}
	again := mustJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+token+"/submit", with(goodSubmit(), map[string]any{"phone": "01811223344"})), 200)
	if !again.Replayed || len(h.ord.trans) != 1 {
		t.Errorf("replay = %+v, transitions %d", again, len(h.ord.trans))
	}

	// an order that was confirmed some other way meanwhile cannot be confirmed twice
	draft2 := h.ord.addDraft("Imran Kabir", "+8801911223355", contracts.OrderLineInput{ProductID: h.hoodie.ID, Qty: qty.Int(1)})
	_, tok2 := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkCheckout, OrderID: &draft2.ID})
	h.ord.setStatus(draft2.ID, contracts.StatusPendingVerification)
	view = mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok2, nil), 200)
	if view.QuoteErr == nil || view.QuoteErr.Code != "order_not_draft" || view.Delivery != nil {
		t.Errorf("confirmed draft view = %+v", view.QuoteErr)
	}
	if rec = h.pub(t, "POST", "/links/"+tok2+"/submit", with(goodSubmit(), map[string]any{"phone": "01911223355"})); rec.Code != 422 || code(rec) != "order_not_draft" {
		t.Errorf("confirming twice: %d %s", rec.Code, rec.Body.String())
	}
}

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
	created := mustJSON[checkout.CreatedLink](t, h.api(t, "sales", "POST", "/links", body), 201)
	if created.Link.State != "open" || created.Link.Channel != contracts.ChannelInstagram || len(created.Link.Cart) != 1 || created.Link.Cart[0].Qty != qty.Int(3) ||
		created.Link.Source.CampaignID != "dt-winter" || created.Link.Source.Note != "from the story" || created.Link.URL != created.URL ||
		!strings.HasPrefix(created.Link.CreatedBy, "user:") || created.Link.ExpiresAt.Sub(h.env.Clock.Now()) != 90*time.Minute {
		t.Errorf("created = %+v", created)
	}
	if view := mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+created.URL[strings.LastIndex(created.URL, "/")+1:], nil), 200); len(view.Lines) != 1 || view.Lines[0].Variant != "M / black" {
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
	all := mustJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?limit=200", nil), 200)
	if len(all.Data) != 5 { // 1 staff cart + 3 carts + 1 tracking link
		t.Fatalf("links = %d", len(all.Data))
	}
	for i := 1; i < len(all.Data); i++ {
		if all.Data[i].CreatedAt.After(all.Data[i-1].CreatedAt) {
			t.Error("list is not newest first")
		}
	}
	page1 := mustJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?limit=2", nil), 200)
	if len(page1.Data) != 2 || page1.NextCursor == "" {
		t.Fatalf("page 1 = %d, cursor %v", len(page1.Data), page1.NextCursor)
	}
	page2 := mustJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?limit=2&cursor="+page1.NextCursor, nil), 200)
	if len(page2.Data) != 2 || page2.Data[0].ID == page1.Data[0].ID || page2.Data[0].ID == page1.Data[1].ID {
		t.Errorf("page 2 = %+v", page2.Data)
	}
	status := mustJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?purpose=order_status", nil), 200)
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
	viewer := mustJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "viewer", "GET", "/links", nil), 200)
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
	rv := mustJSON[checkout.LinkView](t, h.api(t, "sales", "POST", "/links/"+id.String()+"/revoke", map[string]any{"reason": "posted by mistake"}), 200)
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
	if st := mustJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?state=revoked", nil), 200); len(st.Data) != 1 {
		t.Errorf("revoked filter = %d", len(st.Data))
	}
	if st := mustJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?state=submitted&purpose=checkout", nil), 200); len(st.Data) != 1 {
		t.Errorf("submitted filter = %d", len(st.Data))
	}

	// meta
	meta := mustJSON[checkout.Meta](t, h.api(t, "viewer", "GET", "/meta", nil), 200)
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
	if page := mustJSON[httpx.Page[checkout.LinkView]](t, rec, 200); len(page.Data) != 0 {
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
	if st := mustJSON[checkout.Stats](t, h.env.Do(t, "GET", apiBase+"/stats", tok, nil), 200); st.Funnel.Issued != 0 || st.ActiveLinks != 0 {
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
	if st := mustJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?state=expired", nil), 200); len(st.Data) != 2 { // the unopened and the opened one; revoked and submitted are their own states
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
	st := mustJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?state=submitted&purpose=checkout", nil), 200)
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

	st := mustJSON[checkout.Stats](t, h.api(t, "viewer", "GET", "/stats?days=7", nil), 200)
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
	empty := mustJSON[checkout.Stats](t, h.env.Do(t, "GET", apiBase+"/stats", h.env.TokenFor(t, testkit.NewTenant(t, h.env.DB), uuid.New(), "owner"), nil), 200)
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
	view := mustJSON[checkout.PublicLink](t, env.Do(t, "GET", pubBase+"/links/"+tok2, "", nil), 200)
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
	view := mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200)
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
	res := mustJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok2+"/submit", map[string]any{}), 201)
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
	if st := mustJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?purpose=order_status", nil), 200); len(st.Data) != 0 {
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
	q := mustJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+token+"/quote", map[string]any{"payment_method": "cod"}), 200)
	h.ord.mu.Lock()
	last := h.ord.quoted[len(h.ord.quoted)-1]
	h.ord.mu.Unlock()
	if last.In.ContactID == nil || *last.In.ContactID != contact {
		t.Fatalf("quote contact = %v, want the link's %s", last.In.ContactID, contact)
	}
	if q.DeliveryKnown || q.Totals.DeliveryMinor != 0 || q.Totals.TotalMinor != q.Totals.ItemsMinor-q.Totals.DiscountMinor || q.Totals.DueMinor != q.Totals.TotalMinor {
		t.Fatalf("no-district quote totals = %+v", q.Totals)
	}
	q = mustJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+token+"/quote", map[string]any{"address": map[string]any{"district": "Sylhet"}}), 200)
	if !q.DeliveryKnown || q.Totals.DeliveryMinor != 13000 {
		t.Fatalf("district quote = %+v", q.Totals)
	}

	// advance request lapsed: nothing to pay, the shop takes over
	res := mustJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit()), 201)
	var oid uuid.UUID
	for id := range h.ord.orders {
		oid = id
	}
	h.ord.setStatus(oid, contracts.StatusAdvanceRequired)
	get := func() checkout.PublicStatus {
		return mustJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil), 200)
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
	st := mustJSON[checkout.Stats](t, h.api(t, "viewer", "GET", "/stats?days=7", nil), 200)
	if st.Funnel.Issued != 1 || st.Funnel.Opened != 0 {
		t.Fatalf("default stats count the sandbox link: %+v", st.Funnel)
	}
	st = mustJSON[checkout.Stats](t, h.api(t, "viewer", "GET", "/stats?days=7&include_sandbox=true", nil), 200)
	if st.Funnel.Issued != 2 || st.Funnel.Opened != 1 {
		t.Fatalf("include_sandbox stats: %+v", st.Funnel)
	}
	d := h.detail(t, h.linkID(t, tok))
	if !d.Sandbox || !d.Source.Sandbox {
		t.Fatalf("sandbox link view: %+v", d.LinkView)
	}
	page := mustJSON[struct {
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
