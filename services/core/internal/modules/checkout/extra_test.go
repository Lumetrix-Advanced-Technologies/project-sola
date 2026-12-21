package checkout_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// deadConsumers lists the consumers that dead-lettered an event of the given type for this tenant.
func (h *harness) deadConsumers(t *testing.T, eventType string) []string {
	t.Helper()
	var out []string
	err := h.env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT consumer FROM platform.inbox
			WHERE status='dead' AND tenant_id=$1 AND event_type=$2 ORDER BY consumer`, h.tenant, eventType)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMalformedEventsAreDeadLetteredNotRetried(t *testing.T) {
	h := setup(t)
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	for _, c := range []struct {
		typ      string
		data     map[string]any
		consumer string
	}{
		{"live.lock.expired", map[string]any{"lock_id": "x"}, "checkout__revoke_link"},
		{"live.lock.released", map[string]any{"reservation_ref": ""}, "checkout__revoke_link"},
		{"sales.order.cancelled", map[string]any{"reason": "customer"}, "checkout__revoke_for_cancelled_order"},
		{"shield.advance_fee.paid", map[string]any{"order_id": "not-a-uuid"}, "checkout__complete_advance_link"},
		{"shield.advance_fee.expired", map[string]any{"order_id": uuid.Nil.String()}, "checkout__revoke_expired_advance_link"},
	} {
		h.publish(t, c.typ, c.data)
		got := h.deadConsumers(t, c.typ)
		if len(got) != 1 || got[0] != c.consumer {
			t.Errorf("%s: dead-lettered by %v, want [%s]", c.typ, got, c.consumer)
		}
	}
	// poison events never touch real links
	testkit.Status(t, h.pub(t, "GET", "/links/"+tok, nil), 200)
}

func TestEventsForOtherTenantsOrUnknownThingsAreNoOps(t *testing.T) {
	h := setup(t)
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	// well-formed events that match nothing: processed, nothing revoked, nothing fails
	h.publish(t, "live.lock.expired", map[string]any{"lock_id": uuid.NewString(), "reservation_ref": "live:nobody"})
	h.publish(t, "sales.order.cancelled", map[string]any{"order_id": uuid.NewString()})
	h.publish(t, "shield.advance_fee.paid", map[string]any{"order_id": uuid.NewString()})
	h.publish(t, "shield.advance_fee.expired", map[string]any{"order_id": uuid.NewString()})
	for _, typ := range []string{"live.lock.expired", "sales.order.cancelled", "shield.advance_fee.paid", "shield.advance_fee.expired"} {
		if got := h.deadConsumers(t, typ); len(got) != 0 {
			t.Errorf("%s dead-lettered: %v", typ, got)
		}
	}
	if rec := h.pub(t, "GET", "/links/"+tok, nil); rec.Code != 200 {
		t.Errorf("an unrelated event broke a link: %d", rec.Code)
	}
}

func TestQuoteFailureDegradesThePageButNotTheForm(t *testing.T) {
	h := setup(t)
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))

	// sales refuses to price: the customer still sees items, districts and the form, with a reason instead of delivery charges
	h.ord.failQuote = apperr.Unprocessable("product_unavailable", "an item is not available")
	view := mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if view.QuoteErr == nil || view.QuoteErr.Code != "product_unavailable" || view.Delivery != nil || len(view.Lines) != 1 ||
		len(view.Districts) != 64 || view.Totals == nil || view.Totals.ItemsMinor != 189000 {
		t.Errorf("degraded view = quote_error %+v, delivery %+v, %d lines, %d districts", view.QuoteErr, view.Delivery, len(view.Lines), len(view.Districts))
	}

	// an unexpected failure does not leak internals
	h.ord.failQuote = errors.New("pq: connection refused at 10.0.0.7:5432")
	view = mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if view.QuoteErr == nil || view.QuoteErr.Code != "quote_unavailable" || strings.Contains(view.QuoteErr.Message, "10.0.0.7") {
		t.Errorf("internal error leaked into the page: %+v", view.QuoteErr)
	}

	// recovered
	h.ord.failQuote = nil
	view = mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if view.QuoteErr != nil || view.Delivery == nil || view.Delivery.InsideDhakaMinor != 7000 || view.Delivery.OutsideDhakaMinor != 13000 {
		t.Errorf("recovered view = %+v / %+v", view.QuoteErr, view.Delivery)
	}
}

func TestServerErrorsOnSubmitAreNotRecordedAsCustomerRejections(t *testing.T) {
	h := setup(t)
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	h.ord.failCreate = errors.New("sales: deadlock detected")
	rec := h.pub(t, "POST", "/links/"+tok+"/submit", goodSubmit())
	if rec.Code != 500 {
		t.Fatalf("internal failure: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "deadlock") {
		t.Errorf("the 500 leaked the internal error: %s", rec.Body.String())
	}
	d := h.detail(t, h.linkID(t, tok))
	if d.State != "open" || len(d.Submissions) != 0 {
		t.Errorf("a server error was recorded as a submission or used the link: %+v / %d", d.LinkView, len(d.Submissions))
	}
	h.ord.failCreate = nil
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/submit", goodSubmit()), 201)
}

func TestOnlyTheCustomerWhoOrderedGetsTheReplay(t *testing.T) {
	h := setup(t)
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1), cl(h.saree, 1)))
	first := mustJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", goodSubmit()), 201)

	// the same phone, in another format, is the same customer: same order, same status link
	again := mustJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", with(goodSubmit(), map[string]any{"phone": "+880 1712-345678"})), 200)
	if !again.Replayed || again.OrderNumber != first.OrderNumber || again.PublicStatusToken != first.PublicStatusToken {
		t.Errorf("replay = %+v, first = %+v", again, first)
	}
	// a stranger who got hold of the forwarded link gets nothing about the order
	rec := h.pub(t, "POST", "/links/"+tok+"/submit", with(goodSubmit(), map[string]any{"phone": "01999888777", "name": "Someone Else"}))
	if rec.Code != 409 || code(rec) != "link_used" || strings.Contains(rec.Body.String(), first.OrderNumber) {
		t.Errorf("stranger: %d %s", rec.Code, rec.Body.String())
	}
	if h.ord.createCount() != 1 {
		t.Errorf("orders created = %d", h.ord.createCount())
	}
	// the link page of a used link shows the order number and the status link, but no way to place another
	view := mustJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if view.Link.State != "submitted" || view.Submitted == nil || view.Submitted.OrderNumber != first.OrderNumber || len(view.Districts) != 0 || view.Payment != nil {
		t.Errorf("used link view = %+v", view.Link)
	}
}

func TestQuantityBeyondTheMaxIsRejectedAndTheSettingIsLive(t *testing.T) {
	h := setup(t)
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	body := func(n string) map[string]any {
		return with(goodSubmit(), map[string]any{"lines": []any{map[string]any{"product_id": h.hoodie.ID, "qty": n}}})
	}
	if rec := h.pub(t, "POST", "/links/"+tok+"/quote", body("11")); rec.Code != 400 {
		t.Errorf("qty 11 with max 10: %d %s", rec.Code, rec.Body.String())
	}
	// ops raises the limit: the very next request honours it (settings are read per request, not cached forever)
	h.set(t, map[string]any{"max_qty_per_line": 12})
	if rec := h.pub(t, "POST", "/links/"+tok+"/quote", body("11")); rec.Code != 200 {
		t.Errorf("qty 11 with max 12: %d %s", rec.Code, rec.Body.String())
	}
	// fractional and zero quantities never get through
	for _, bad := range []string{"0", "-1", "abc", ""} {
		if rec := h.pub(t, "POST", "/links/"+tok+"/quote", body(bad)); rec.Code != 400 && rec.Code != 422 {
			t.Errorf("qty %q accepted: %d", bad, rec.Code)
		}
	}
}

func TestCreateLinkForAnUnsellableOrUnknownThingFails(t *testing.T) {
	h := setup(t)
	missing := uuid.New()
	for name, body := range map[string]map[string]any{
		"unknown product": {"cart": []any{map[string]any{"product_id": missing, "qty": "1"}}},
		"empty cart":      {"cart": []any{}},
		"unknown order":   {"order_id": missing},
		"cart and order":  {"order_id": missing, "cart": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "1"}}},
		"live purpose":    {"purpose": "live_checkout", "cart": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "1"}}},
		"advance purpose": {"purpose": "advance_fee", "order_id": missing},
		"unknown contact": {"contact_id": missing, "cart": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "1"}}},
		"negative ttl":    {"ttl_minutes": -5, "cart": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "1"}}},
	} {
		rec := h.api(t, "owner", "POST", "/links", body)
		if rec.Code < 400 || rec.Code >= 500 {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	h.cat.mu.Lock()
	p := h.cat.products[h.shawl.ID]
	p.Active = false
	h.cat.products[h.shawl.ID] = p
	h.cat.mu.Unlock()
	if rec := h.api(t, "owner", "POST", "/links", map[string]any{"cart": []any{map[string]any{"product_id": h.shawl.ID, "qty": "1"}}}); rec.Code != 400 {
		t.Errorf("inactive product: %d %s", rec.Code, rec.Body.String())
	}
}

func TestPortRefusesBadInput(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	oid := uuid.New()
	for name, in := range map[string]contracts.LinkInput{
		"unknown purpose":      {Purpose: "mystery", Cart: []contracts.CartLine{cl(h.hoodie, 1)}},
		"no cart":              {Purpose: contracts.LinkCheckout},
		"zero qty":             {Cart: []contracts.CartLine{{ProductID: h.hoodie.ID, Qty: qty.Int(0)}}},
		"nil product":          {Cart: []contracts.CartLine{{Qty: qty.Int(1)}}},
		"advance without fee":  {Purpose: contracts.LinkAdvanceFee, OrderID: &oid},
		"status without order": {Purpose: contracts.LinkOrderStatus},
		"negative ttl":         {Cart: []contracts.CartLine{cl(h.hoodie, 1)}, TTL: -1},
		"bad channel":          {Cart: []contracts.CartLine{cl(h.hoodie, 1)}, Channel: "carrier-pigeon"},
	} {
		if _, _, err := h.links.IssueOrderLink(ctx, h.tenant, in); err == nil {
			t.Errorf("%s: accepted", name)
		} else if ae, ok := apperr.As(err); !ok || ae.Kind != apperr.KindInvalid {
			t.Errorf("%s: error %v is not a validation error", name, err)
		}
	}
	if n, err := h.links.RevokeLinksFor(ctx, h.tenant, contracts.LinkRef{}, "x"); err == nil || n != 0 {
		t.Errorf("RevokeLinksFor with no reference: %d, %v", n, err)
	}
	if _, err := h.links.RevokeLinksFor(ctx, h.tenant, contracts.LinkRef{OrderID: &oid, Purpose: "mystery"}, "x"); err == nil {
		t.Error("RevokeLinksFor accepted an unknown purpose")
	}
	for _, tok := range []string{"", "x", strings.Repeat("A", 71)} {
		if _, err := h.links.ResolveLink(ctx, tok); err == nil {
			t.Errorf("ResolveLink accepted %q", tok)
		} else if ae, ok := apperr.As(err); !ok || ae.Kind != apperr.KindNotFound {
			t.Errorf("ResolveLink(%q) = %v, want a not-found kind", tok, err)
		}
	}
}

// IssueOrderLink returns only a URL and a token, so closer and live never learn a link's jti. Every lifecycle
// event therefore carries the correlation context (conversation, contact, live session, stock reservation).
func TestEventsCarryTheCorrelationContext(t *testing.T) {
	h := setup(t)
	ct := h.crm.add(contracts.Contact{Name: "Rina Akter", Phone: "+8801812345678"})
	session := uuid.New()
	live := contracts.LinkInput{Purpose: contracts.LinkLiveCheckout, ReservationRef: "live:cmt-7", LiveSessionID: &session, ContactID: &ct.ID,
		Cart: []contracts.CartLine{cl(h.hoodie, 1)}, TTL: 10 * time.Minute}
	_, tok := h.issue(t, live)
	testkit.Status(t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/submit", goodSubmit()), 201)

	chat := h.cart(cl(h.saree, 1))
	chat.ContactID, chat.ConversationID, chat.TTL = &ct.ID, "conv-77", time.Hour
	_, tok2 := h.issue(t, chat)
	id2 := h.linkID(t, tok2)
	h.env.Clock.Advance(2 * time.Hour)
	h.env.RunJobs(t, checkout.JobExpire)
	_, tok3 := h.issue(t, chat)
	if err := h.links.RevokeLink(context.Background(), h.tenant, h.linkID(t, tok3), "customer changed their mind"); err != nil {
		t.Fatal(err)
	}
	h.env.Drain(t)

	ev := h.events(t, "checkout.")
	find := func(typ string, pred func(map[string]any) bool) map[string]any {
		t.Helper()
		for _, e := range ev {
			if e.Type == typ && pred(e.Data) {
				return e.Data
			}
		}
		t.Fatalf("no %s event matched in %d events", typ, len(ev))
		return nil
	}
	is := func(k, v string) func(map[string]any) bool { return func(d map[string]any) bool { return d[k] == v } }
	for _, typ := range []string{"checkout.link.opened", "checkout.link.completed", "checkout.submission.received"} {
		d := find(typ, is("reservation_ref", "live:cmt-7"))
		if d["live_session_id"] != session.String() || d["contact_id"] != ct.ID.String() {
			t.Errorf("%s context = %+v", typ, d)
		}
	}
	exp := find("checkout.link.expired", is("conversation_id", "conv-77"))
	if exp["contact_id"] != ct.ID.String() || exp["jti"] != id2.String() || exp["opened"] != false {
		t.Errorf("expired context = %+v", exp)
	}
	rev := find("checkout.link.revoked", is("conversation_id", "conv-77"))
	if rev["contact_id"] != ct.ID.String() || rev["reason"] != "customer changed their mind" {
		t.Errorf("revoked context = %+v", rev)
	}
	for _, e := range ev { // and still: never the token, never PII
		if raw := toJSON(e.Data); strings.Contains(raw, tok) || strings.Contains(raw, "Rina") || strings.Contains(raw, "01812345678") {
			t.Errorf("%s leaks: %s", e.Type, raw)
		}
	}
}
