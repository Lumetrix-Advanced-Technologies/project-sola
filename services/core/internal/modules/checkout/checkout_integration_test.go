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
	"github.com/patihash/owletly/core/internal/platform/events"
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
	h.set(t, map[string]any{"legacy_wallet_methods": true, "payment_methods": []any{"cod", "bkash"}})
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
	if v.Payment == nil || v.Payment.Default != "cod" || len(v.Payment.Options) != 2 || v.Payment.Options[1].Method != "bkash" || v.Payment.Options[1].Kind != "advance" {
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
