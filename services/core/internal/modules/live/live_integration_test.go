package live_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/modules/live"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type harness struct {
	env    *testkit.Env
	mod    module.Module
	stock  *fakeStock
	crm    *fakeContacts
	links  *fakeLinks
	msg    *fakeMessenger
	orders *fakeOrders
	owner  string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	mod := live.New()
	env := testkit.New(t, mod)
	h := &harness{env: env, mod: mod, stock: newFakeStock(env.Clock), crm: newFakeContacts(), links: newFakeLinks(),
		msg: &fakeMessenger{}, orders: newFakeOrders()}
	ports.Replace[contracts.Catalog](env.Deps.Ports, h.stock)
	ports.Replace[contracts.Inventory](env.Deps.Ports, fakeInventory{s: h.stock})
	ports.Replace[contracts.Contacts](env.Deps.Ports, h.crm)
	ports.Replace[contracts.Links](env.Deps.Ports, h.links)
	ports.Replace[contracts.Messenger](env.Deps.Ports, h.msg)
	ports.Replace[contracts.Orders](env.Deps.Ports, h.orders)
	h.owner = env.Token(t, "owner")
	return h
}

// setMetaApp puts Owletly's Meta app in the integrations hub, as the server environment does (OWLETLY_META_APP_ID,
// _APP_SECRET, _VERIFY_TOKEN; D-1676): the one place live reads the secret and the verify token from.
func (h *harness) setMetaApp(t *testing.T, appSecret, verifyToken string) {
	t.Helper()
	h.env.Deps.Integr.SetPlatformCredentials(config.PlatformCredentials{Meta: config.MetaApp{AppID: "1234567890", AppSecret: appSecret, VerifyToken: verifyToken}})
}

func (h *harness) do(t *testing.T, method, path string, body any, token ...string) *httptest.ResponseRecorder {
	t.Helper()
	tok := h.owner
	if len(token) > 0 {
		tok = token[0]
	}
	return h.env.Do(t, method, "/v1/live"+path, tok, body)
}

func (h *harness) createLive(t *testing.T, body map[string]any) live.Session {
	t.Helper()
	rec := h.do(t, "POST", "/sessions", body)
	testkit.Status(t, rec, 201)
	s := testkit.JSON[live.Session](t, rec)
	rec = h.do(t, "POST", "/sessions/"+s.ID.String()+"/start", nil)
	testkit.Status(t, rec, 200)
	return testkit.JSON[live.Session](t, rec)
}

func (h *harness) comment(t *testing.T, sessionID uuid.UUID, author, text string) live.ProcessResult {
	t.Helper()
	rec := h.do(t, "POST", "/sessions/"+sessionID.String()+"/simulate-comment", map[string]any{"text": text, "author_id": author,
		"author_name": "Nusrat " + author})
	testkit.Status(t, rec, 201)
	return testkit.JSON[live.ProcessResult](t, rec)
}

type outboxRow struct {
	Type string
	Data map[string]any
}

func outbox(t *testing.T, env *testkit.Env, typ string) []outboxRow {
	t.Helper()
	var out []outboxRow
	err := env.DB.InPlatformTx(context.Background(), func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT type, data FROM platform.outbox WHERE tenant_id = $1 AND type = $2
			ORDER BY occurred_at, id`, env.Tenant, typ)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r outboxRow
			var b []byte
			if err := rows.Scan(&r.Type, &b); err != nil {
				return err
			}
			_ = json.Unmarshal(b, &r.Data)
			out = append(out, r)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// publish injects another module's event (as if sales / stock had published it) and delivers it.
func publish(t *testing.T, env *testkit.Env, typ string, data any) {
	t.Helper()
	err := env.DB.InTenantTx(context.Background(), env.Tenant, func(tx pgx.Tx) error {
		e, err := events.New(env.Tenant, typ, ids.New().String(), data)
		if err != nil {
			return err
		}
		return env.Deps.Bus.PublishTx(context.Background(), tx, e)
	})
	if err != nil {
		t.Fatal(err)
	}
	env.Drain(t)
}

func TestClaimFlow(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	env := h.env
	saree := h.stock.add("A12", "DT-SAR-003", "Katan Silk Saree", 4500, 3)
	hoodie, sizes := h.stock.addVariants("A2", "DT-HOOD-001", "Fleece Hoodie", 1850, map[string]int64{"M": 4, "L": 0, "XL": 2},
		[]string{"M", "L", "XL"})
	pre := h.stock.add("A9", "DT-PRE-001", "Eid 2027 Designer Panjabi", 6500, 10)
	h.stock.preOrder[pre.ID] = true

	sess := h.createLive(t, map[string]any{"title": "Friday Night Live", "platform": "facebook", "current_code": "A12",
		"featured": []map[string]any{{"product_id": saree.ID}, {"product_id": hoodie.ID, "max_per_customer": 3}, {"sku": "DT-PRE-001"}}})
	if sess.Status != live.SessionLive || len(sess.Featured) != 3 || sess.EffectiveLockTTLMinutes != 15 {
		t.Fatalf("session: %+v", sess)
	}

	t.Run("claim locks stock, issues the link and replies privately", func(t *testing.T) {
		res := h.comment(t, sess.ID, "psid-1", "#a-12 2ta nibo")
		if res.Comment.Action != live.ActionClaimed || res.Claim == nil {
			t.Fatalf("not claimed: %+v", res.Comment)
		}
		cl := *res.Claim
		if cl.Status != live.ClaimLocked || cl.Qty.String() != "2" || cl.ProductID != saree.ID || cl.ValueMinor != 900000 {
			t.Fatalf("claim: %+v", cl)
		}
		if cl.ReservationRef != live.ReservationRef(res.Comment.ID) || cl.CheckoutURL == "" || cl.LinkID == nil || cl.ContactID == nil {
			t.Fatalf("claim wiring: %+v", cl)
		}
		if !cl.ExpiresAt.Equal(env.Clock.Now().Add(15 * time.Minute).Truncate(time.Second)) {
			t.Fatalf("expires_at %v", cl.ExpiresAt)
		}
		r, ok := h.stock.reservation(cl.ReservationRef)
		if !ok || r.Status != contracts.ReservationActive || r.ExpiresAt == nil || !r.ExpiresAt.Equal(env.Clock.Now().Add(16*time.Minute)) {
			t.Fatalf("reservation %+v (ttl + grace expected)", r)
		}
		if h.stock.available(saree.ID) != 1 {
			t.Fatal("stock not held")
		}
		li := h.links.issued[len(h.links.issued)-1]
		if li.Purpose != contracts.LinkLiveCheckout || li.ReservationRef != cl.ReservationRef || li.LiveSessionID == nil ||
			*li.LiveSessionID != sess.ID || li.TTL != 15*time.Minute || len(li.Cart) != 1 || li.Cart[0].Qty.String() != "2" {
			t.Fatalf("link input %+v", li)
		}
		ev := outbox(t, env, live.EvLockCreated)
		if len(ev) != 1 || ev[0].Data["lock_id"] != cl.ID.String() || ev[0].Data["reservation_ref"] != cl.ReservationRef ||
			ev[0].Data["qty"] != "2" || ev[0].Data["session_id"] != sess.ID.String() {
			t.Fatalf("lock.created %+v", ev)
		}
		env.RunJobs(t)
		rs := h.msg.replies()
		if len(rs) != 1 || rs[0].Kind != "private" || !strings.Contains(rs[0].Msg.Text, cl.CheckoutURL) ||
			!strings.Contains(rs[0].Msg.Text, "৳9,000") || rs[0].Msg.IdempotencyKey == "" {
			t.Fatalf("reply %+v", rs)
		}
		got := testkit.JSON[live.ProcessResult](t, h.do(t, "GET", "/comments/"+res.Comment.ID.String(), nil))
		if got.Comment.ReplyStatus != live.ReplySent || got.Comment.RepliedAt == nil {
			t.Fatalf("reply status %+v", got.Comment)
		}
	})

	t.Run("same viewer again is a duplicate and gets the existing link", func(t *testing.T) {
		res := h.comment(t, sess.ID, "psid-1", "A12")
		if res.Comment.Action != live.ActionDuplicate || res.Claim == nil || res.Claim.Status != live.ClaimLocked {
			t.Fatalf("dup: %+v", res.Comment)
		}
		before := len(h.msg.replies())
		env.RunJobs(t)
		rs := h.msg.replies()
		if len(rs) != before+1 || !strings.Contains(rs[len(rs)-1].Msg.Text, res.Claim.CheckoutURL) {
			t.Fatalf("dup reply %+v", rs)
		}
	})

	t.Run("not enough stock, partial claim and sold out", func(t *testing.T) {
		res := h.comment(t, sess.ID, "psid-2", "A12 x3") // 1 left, allow_partial_claims → 1
		if res.Comment.Action != live.ActionClaimed || res.Claim.Qty.String() != "1" || res.Claim.RequestedQty.String() != "3" ||
			res.Claim.ReleaseReason != "partial" {
			t.Fatalf("partial: %+v %+v", res.Comment, res.Claim)
		}
		res = h.comment(t, sess.ID, "psid-3", "A12")
		if res.Comment.Action != live.ActionOutOfStock {
			t.Fatalf("sold out: %+v", res.Comment)
		}
	})

	t.Run("variants: size picks the variant, missing size asks, sold-out size refuses", func(t *testing.T) {
		res := h.comment(t, sess.ID, "psid-4", "A2 M 2ta")
		if res.Comment.Action != live.ActionClaimed || res.Claim.ProductID != sizes["M"].ID || res.Claim.VariantLabel != "M" {
			t.Fatalf("variant: %+v", res.Comment)
		}
		// only M and XL are in stock: ambiguous → asks for the size
		res = h.comment(t, sess.ID, "psid-5", "A2 nibo")
		if res.Comment.Action != live.ActionNeedsVariant {
			t.Fatalf("needs variant: %+v", res.Comment)
		}
		res = h.comment(t, sess.ID, "psid-6", "A2 L")
		if res.Comment.Action != live.ActionOutOfStock {
			t.Fatalf("size L sold out: %+v", res.Comment)
		}
		// max_per_customer 3 across sizes: psid-4 holds 2 M, asks 2 XL → gets 1
		res = h.comment(t, sess.ID, "psid-4", "A2 XL 2")
		if res.Comment.Action != live.ActionClaimed || res.Claim.Qty.String() != "1" || res.Claim.ReleaseReason != "qty_capped" {
			t.Fatalf("cap: %+v %+v", res.Comment, res.Claim)
		}
		res = h.comment(t, sess.ID, "psid-4", "A2 XL")
		if res.Comment.Action != live.ActionDuplicate {
			t.Fatalf("dup variant: %+v", res.Comment)
		}
	})

	t.Run("questions, unknown codes, pre-orders and chatter never lock", func(t *testing.T) {
		env.RunJobs(t) // replies of the earlier subtests
		before := h.stock.available(saree.ID)
		for _, tc := range []struct{ text, action, reason string }{
			{"A12 dam koto?", live.ActionNone, "price_question"},
			{"dam koto", live.ActionNone, "price_question"}, // the product on screen (current_code A12)
			{"Z99 nibo", live.ActionUnknownCode, "code_not_found"},
			{"A9 L nibo", live.ActionOutOfStock, "pre_order"},
			{"wow so nice 😍", live.ActionNone, "not_a_claim"},
			{"A12 nibo na", live.ActionNone, "not_a_claim"},
		} {
			res := h.comment(t, sess.ID, "psid-q", tc.text)
			if res.Comment.Action != tc.action || res.Comment.ActionReason != tc.reason || res.Claim != nil {
				t.Errorf("%q → %s/%s", tc.text, res.Comment.Action, res.Comment.ActionReason)
			}
		}
		if h.stock.available(saree.ID) != before {
			t.Fatal("a question locked stock")
		}
		n := len(h.msg.replies())
		env.RunJobs(t)
		var price int
		for _, r := range h.msg.replies()[n:] {
			if strings.Contains(r.Msg.Text, "৳4,500") {
				price++
			}
		}
		if price != 2 {
			t.Fatalf("price replies: %d %+v", price, h.msg.replies()[n:])
		}
	})

	t.Run("auto-claim flag off: classified, not locked; staff claims by hand", func(t *testing.T) {
		if err := env.Deps.Flags.Set(context.Background(), &env.Tenant, live.FlagAutoClaim, false, "test"); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = env.Deps.Flags.Set(context.Background(), &env.Tenant, live.FlagAutoClaim, true, "test") }()
		res := h.comment(t, sess.ID, "psid-7", "A2 XL")
		if res.Comment.Action != live.ActionIgnored || res.Comment.ActionReason != "auto_claim_off" {
			t.Fatalf("flag: %+v", res.Comment)
		}
		rec := h.do(t, "POST", "/comments/"+res.Comment.ID.String()+"/claim", map[string]any{"size": "XL", "qty": 1})
		testkit.Status(t, rec, 201)
		got := testkit.JSON[live.ProcessResult](t, rec)
		if got.Comment.Action != live.ActionClaimed || got.Claim.ProductID != sizes["XL"].ID {
			t.Fatalf("manual: %+v", got.Comment)
		}
	})

	t.Run("rbac: viewer reads without links, cannot simulate", func(t *testing.T) {
		viewer := env.Token(t, "viewer")
		if rec := h.do(t, "POST", "/sessions/"+sess.ID.String()+"/simulate-comment", map[string]any{"text": "A12"}, viewer); rec.Code != 403 {
			t.Fatalf("viewer simulated: %d", rec.Code)
		}
		rec := h.do(t, "GET", "/sessions/"+sess.ID.String()+"/claims", nil, viewer)
		testkit.Status(t, rec, 200)
		page := testkit.JSON[httpx.Page[live.Claim]](t, rec)
		if len(page.Data) == 0 {
			t.Fatal("no claims")
		}
		for _, c := range page.Data {
			if c.CheckoutURL != "" {
				t.Fatal("viewer sees a bearer checkout link")
			}
		}
		sales := env.Token(t, "sales")
		rec = h.do(t, "GET", "/sessions/"+sess.ID.String()+"/claims?status=locked", nil, sales)
		page = testkit.JSON[httpx.Page[live.Claim]](t, rec)
		if len(page.Data) == 0 || page.Data[0].CheckoutURL == "" {
			t.Fatal("sales (live.session.manage) must see the link")
		}
		other := testkit.NewTenant(t, env.DB)
		if rec := h.do(t, "GET", "/sessions/"+sess.ID.String(), nil, env.TokenFor(t, other, ids.New(), "owner")); rec.Code != 404 {
			t.Fatalf("tenant leak: %d", rec.Code)
		}
	})

	t.Run("stats", func(t *testing.T) {
		st := testkit.JSON[live.Stats](t, h.do(t, "GET", "/sessions/"+sess.ID.String()+"/stats", nil))
		if st.Claims != 5 || st.Locked != 5 || st.CommentsByAction[live.ActionDuplicate] != 2 || st.Viewers < 6 ||
			st.LockedValueMinor != 450000*3+185000*4 || st.ConversionBP != 0 {
			t.Fatalf("stats %+v", st)
		}
	})
}

func TestExpiryConversionAndRelease(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	env := h.env
	p := h.stock.add("A5", "DT-MUF-001", "Woolen Muffler", 650, 10)
	sess := h.createLive(t, map[string]any{"title": "Muffler live", "lock_ttl_minutes": 10,
		"featured": []map[string]any{{"code": "A5"}}})

	t.Run("unconverted lock expires and gives the stock back", func(t *testing.T) {
		res := h.comment(t, sess.ID, "v1", "A5 2ta")
		cl := res.Claim
		if h.stock.available(p.ID) != 8 {
			t.Fatal("not held")
		}
		env.Clock.Advance(10*time.Minute + 30*time.Second) // link expired, still in grace
		env.RunJobs(t)
		got := testkit.JSON[live.Claim](t, h.do(t, "GET", "/claims/"+cl.ID.String(), nil))
		if got.Status != live.ClaimLocked {
			t.Fatalf("expired inside the grace period: %s", got.Status)
		}
		env.Clock.Advance(time.Minute)
		env.RunJobs(t)
		got = testkit.JSON[live.Claim](t, h.do(t, "GET", "/claims/"+cl.ID.String(), nil))
		if got.Status != live.ClaimExpired || got.CheckoutURL != "" || got.ExpiredAt == nil {
			t.Fatalf("not expired: %+v", got)
		}
		if h.stock.available(p.ID) != 10 {
			t.Fatal("stock not released")
		}
		// BUG-0561: the lock's reservation ends as expired (as stock's own TTL job ends it), never "released"
		if r, _ := h.stock.reservation(cl.ReservationRef); r.Status != contracts.ReservationExpired {
			t.Fatalf("reservation after expiry: %s, want expired", r.Status)
		}
		if calls := strings.Join(h.stock.callsFor(cl.ReservationRef), ","); calls != "reserve,expire" {
			t.Fatalf("inventory calls for the lock: %s, want reserve,expire", calls)
		}
		if ev := outbox(t, env, live.EvLockExpired); len(ev) != 1 || ev[0].Data["lock_id"] != cl.ID.String() {
			t.Fatalf("lock.expired %+v", ev)
		}
		// the viewer may claim again
		again := h.comment(t, sess.ID, "v1", "A5")
		if again.Comment.Action != live.ActionClaimed {
			t.Fatalf("re-claim: %+v", again.Comment)
		}
	})

	t.Run("checkout order adopts and pins the lock; cancellation ends it", func(t *testing.T) {
		res := h.comment(t, sess.ID, "v2", "A5 x3")
		cl := res.Claim
		oid := uuid.New()
		ref := cl.ReservationRef
		h.orders.put(contracts.OrderSnapshot{ID: oid, Number: "SO-2026-000901", Status: contracts.StatusPendingVerification,
			ContactID: cl.ContactID, ReservationRef: ref, Totals: contracts.OrderTotals{Total: money.New(207000, "BDT")}})
		ev := map[string]any{"order_id": oid, "number": "SO-2026-000901", "contact_id": cl.ContactID, "currency": "BDT",
			"total_minor": 207000, "reservation_ref": ref, "confirmed_at": env.Clock.Now(),
			"snapshot": map[string]any{"source": map[string]any{"live_session_id": sess.ID}}}
		publish(t, env, "sales.order.pending_verification", ev)
		publish(t, env, "sales.order.pending_verification", ev) // redelivery is a no-op
		got := testkit.JSON[live.Claim](t, h.do(t, "GET", "/claims/"+cl.ID.String(), nil))
		if got.Status != live.ClaimOrdered || got.OrderID == nil || *got.OrderID != oid || !got.Pinned || *got.OrderTotalMinor != 207000 {
			t.Fatalf("not converted: %+v", got)
		}
		r, _ := h.stock.reservation(ref)
		if r.Status != contracts.ReservationActive || r.ExpiresAt != nil {
			t.Fatalf("reservation not pinned: %+v", r)
		}
		if conv := outbox(t, env, live.EvLockConverted); len(conv) != 1 || conv[0].Data["order_id"] != oid.String() {
			t.Fatalf("lock.converted %+v", conv)
		}
		// the expiry job must not release stock held for the order
		env.Clock.Advance(time.Hour)
		env.RunJobs(t)
		if r, _ := h.stock.reservation(ref); r.Status != contracts.ReservationActive {
			t.Fatal("expiry released an ordered lock")
		}
		st := testkit.JSON[live.Stats](t, h.do(t, "GET", "/sessions/"+sess.ID.String()+"/stats", nil))
		if st.Ordered != 1 || st.Orders != 1 || st.RevenueMinor != 207000 {
			t.Fatalf("stats %+v", st)
		}
		// stale stock event of the pin's release does not touch the ordered claim
		publish(t, env, "stock.reservation.released", map[string]any{"ref": ref, "reason": "released"})
		publish(t, env, "sales.order.cancelled", map[string]any{"order_id": oid, "number": "SO-2026-000901", "reservation_ref": ref})
		got = testkit.JSON[live.Claim](t, h.do(t, "GET", "/claims/"+cl.ID.String(), nil))
		if got.Status != live.ClaimCancelled {
			t.Fatalf("cancel: %s", got.Status)
		}
	})

	t.Run("cancelled before conversion: no pin, claim cancelled", func(t *testing.T) {
		res := h.comment(t, sess.ID, "v3", "A5")
		cl := res.Claim
		oid := uuid.New()
		h.orders.put(contracts.OrderSnapshot{ID: oid, Number: "SO-2026-000902", Status: contracts.StatusCancelled, ContactID: cl.ContactID,
			ReservationRef: cl.ReservationRef})
		publish(t, env, "sales.order.cancelled", map[string]any{"order_id": oid, "reservation_ref": cl.ReservationRef})
		publish(t, env, "sales.order.pending_verification", map[string]any{"order_id": oid, "reservation_ref": cl.ReservationRef,
			"total_minor": 65000, "currency": "BDT"})
		got := testkit.JSON[live.Claim](t, h.do(t, "GET", "/claims/"+cl.ID.String(), nil))
		if got.Status != live.ClaimCancelled || got.Pinned {
			t.Fatalf("out-of-order cancel: %+v", got)
		}
	})

	t.Run("staff order for the session releases the claim's own hold (no double hold)", func(t *testing.T) {
		res := h.comment(t, sess.ID, "v4", "A5 2ta")
		cl := res.Claim
		held := h.stock.available(p.ID)
		oid := uuid.New()
		publish(t, env, "sales.order.pending_verification", map[string]any{"order_id": oid, "number": "SO-2026-000903",
			"contact_id": cl.ContactID, "total_minor": 130000, "currency": "BDT", "reservation_ref": "order:" + oid.String(),
			"lines":    []map[string]any{{"product_id": p.ID}},
			"snapshot": map[string]any{"source": map[string]any{"live_session_id": sess.ID}}})
		got := testkit.JSON[live.Claim](t, h.do(t, "GET", "/claims/"+cl.ID.String(), nil))
		if got.Status != live.ClaimOrdered || got.Pinned {
			t.Fatalf("session order: %+v", got)
		}
		if r, _ := h.stock.reservation(cl.ReservationRef); r.Status != contracts.ReservationReleased {
			t.Fatalf("claim hold kept next to the order's own reservation: %+v", r)
		}
		if h.stock.available(p.ID) != held+2 {
			t.Fatal("stock not handed back")
		}
	})

	t.Run("manual release revokes the link and frees stock", func(t *testing.T) {
		res := h.comment(t, sess.ID, "v5", "A5")
		cl := res.Claim
		rec := h.do(t, "POST", "/claims/"+cl.ID.String()+"/release", map[string]any{"reason": "customer cancelled in chat"})
		testkit.Status(t, rec, 200)
		got := testkit.JSON[live.Claim](t, rec)
		if got.Status != live.ClaimReleased || got.ReleaseReason != "customer cancelled in chat" {
			t.Fatalf("release %+v", got)
		}
		if r, _ := h.stock.reservation(cl.ReservationRef); r.Status != contracts.ReservationReleased {
			t.Fatal("stock still held")
		}
		if len(h.links.revoked) == 0 || h.links.revoked[len(h.links.revoked)-1].ReservationRef != cl.ReservationRef {
			t.Fatal("link not revoked")
		}
		if ev := outbox(t, env, live.EvLockReleased); len(ev) == 0 || ev[len(ev)-1].Data["lock_id"] != cl.ID.String() {
			t.Fatalf("lock.released %+v", ev)
		}
		if rec := h.do(t, "POST", "/claims/"+cl.ID.String()+"/release", nil); rec.Code != 409 {
			t.Fatalf("double release: %d", rec.Code)
		}
	})

	t.Run("stock expiring the reservation expires the claim", func(t *testing.T) {
		res := h.comment(t, sess.ID, "v6", "A5")
		cl := res.Claim
		_ = fakeInventory{s: h.stock}.Release(context.Background(), env.Tenant, cl.ReservationRef)
		publish(t, env, "stock.reservation.expired", map[string]any{"ref": cl.ReservationRef, "reason": "ttl"})
		got := testkit.JSON[live.Claim](t, h.do(t, "GET", "/claims/"+cl.ID.String(), nil))
		if got.Status != live.ClaimExpired {
			t.Fatalf("sync: %s", got.Status)
		}
	})

	t.Run("end session releases the rest and freezes stats", func(t *testing.T) {
		res := h.comment(t, sess.ID, "v7", "A5")
		rec := h.do(t, "POST", "/sessions/"+sess.ID.String()+"/end", map[string]any{"release_locked": true})
		testkit.Status(t, rec, 200)
		er := testkit.JSON[live.EndResult](t, rec)
		if er.Session.Status != live.SessionEnded || len(er.Released) != 1 || er.Released[0] != res.Claim.ID || er.Session.Stats["claims"] == nil {
			t.Fatalf("end %+v", er)
		}
		got := testkit.JSON[live.Claim](t, h.do(t, "GET", "/claims/"+res.Claim.ID.String(), nil))
		if got.Status != live.ClaimReleased {
			t.Fatalf("not released at end: %s", got.Status)
		}
		ended := outbox(t, env, live.EvSessionEnded)
		if len(ended) != 1 || ended[0].Data["stats"] == nil {
			t.Fatalf("session.ended %+v", ended)
		}
	})
}

func TestSimulateOnEndedSessionAndLifecycleRules(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	h.stock.add("A1", "DT-WTS-001", "Thermal Inner Set", 1200, 5)
	rec := h.do(t, "POST", "/sessions", map[string]any{"title": "Draft", "featured": []map[string]any{{"code": "A1"}}})
	testkit.Status(t, rec, 201)
	s := testkit.JSON[live.Session](t, rec)
	// invalid input
	if rec := h.do(t, "POST", "/sessions", map[string]any{"title": "", "platform": "tiktok", "code_pattern": "("}); rec.Code != 400 {
		t.Fatalf("validation: %d", rec.Code)
	}
	if rec := h.do(t, "POST", "/sessions", map[string]any{"title": "x", "featured": []map[string]any{{"code": "A1"}, {"code": "a-1"}}}); rec.Code != 400 {
		t.Fatalf("duplicate code accepted: %d", rec.Code)
	}
	// optimistic locking
	if rec := h.do(t, "PATCH", "/sessions/"+s.ID.String(), map[string]any{"version": 99, "title": "y"}); rec.Code != 409 {
		t.Fatalf("version: %d", rec.Code)
	}
	rec = h.do(t, "PATCH", "/sessions/"+s.ID.String(), map[string]any{"version": s.Version, "lock_ttl_minutes": 5, "code_pattern": `(?i)\b(p)\s*(\d{2})\b`})
	testkit.Status(t, rec, 200)
	s = testkit.JSON[live.Session](t, rec)
	if s.EffectiveLockTTLMinutes != 5 {
		t.Fatalf("ttl override %d", s.EffectiveLockTTLMinutes)
	}
	// a comment on a scheduled session is ignored (simulate does not auto-start)
	res := h.comment(t, s.ID, "x", "A1")
	if res.Comment.Action != live.ActionIgnored || res.Comment.ActionReason != "session_not_live" {
		t.Fatalf("scheduled: %+v", res.Comment)
	}
	// it has comments now: delete refused, end works, then simulate refused
	if rec := h.do(t, "DELETE", "/sessions/"+s.ID.String(), nil); rec.Code != 409 {
		t.Fatalf("delete with history: %d", rec.Code)
	}
	testkit.Status(t, h.do(t, "POST", "/sessions/"+s.ID.String()+"/end", nil), 200)
	if rec := h.do(t, "POST", "/sessions/"+s.ID.String()+"/simulate-comment", map[string]any{"text": "A1"}); rec.Code != 409 {
		t.Fatalf("simulate on ended: %d", rec.Code)
	}
	if rec := h.do(t, "POST", "/sessions/"+s.ID.String()+"/start", nil); rec.Code != 409 {
		t.Fatalf("restart ended: %d", rec.Code)
	}
	// parser preview with a custom pattern
	rec = h.do(t, "POST", "/parse", map[string]any{"text": "p 12 dui ta", "code_pattern": `(?i)(p)\s*(\d{2})`})
	testkit.Status(t, rec, 200)
	pv := testkit.JSON[map[string]live.Parsed](t, rec)
	if pv["parsed"].Code != "P12" || pv["parsed"].Qty != 2 {
		t.Fatalf("preview %+v", pv)
	}
	// list + pagination
	for i := 0; i < 3; i++ {
		testkit.Status(t, h.do(t, "POST", "/sessions", map[string]any{"title": fmt.Sprintf("S%d", i)}), 201)
	}
	page := testkit.JSON[httpx.Page[live.Session]](t, h.do(t, "GET", "/sessions?limit=2", nil))
	if len(page.Data) != 2 || page.NextCursor == "" {
		t.Fatalf("page %+v", page)
	}
	page2 := testkit.JSON[httpx.Page[live.Session]](t, h.do(t, "GET", "/sessions?limit=2&cursor="+page.NextCursor, nil))
	if len(page2.Data) != 2 || page2.Data[0].ID == page.Data[1].ID {
		t.Fatalf("page2 %+v", page2)
	}
	// a scheduled session without comments can be deleted
	last := page.Data[0]
	testkit.Status(t, h.do(t, "DELETE", "/sessions/"+last.ID.String(), nil), 204)
}

func TestWebhook(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	env := h.env
	h.stock.add("A3", "DT-JKT-001", "Puffer Jacket", 3200, 4)
	const secret = "test-app-secret"
	h.setMetaApp(t, secret, "vt-123")
	rec := h.do(t, "POST", "/sessions", map[string]any{"title": "Jacket live", "external_video_id": "1029384756_5550001",
		"featured": []map[string]any{{"code": "A3"}}})
	testkit.Status(t, rec, 201)
	sess := testkit.JSON[live.Session](t, rec)
	// another tenant cannot take the same video
	other := testkit.NewTenant(t, env.DB)
	if rec := env.Do(t, "POST", "/v1/live/sessions", env.TokenFor(t, other, ids.New(), "owner"),
		map[string]any{"title": "thief", "external_video_id": "1029384756_5550001"}); rec.Code != 409 {
		t.Fatalf("video taken twice: %d", rec.Code)
	}

	// handshake
	if rec := env.Do(t, "GET", "/hooks/live/meta?hub.mode=subscribe&hub.verify_token=vt-123&hub.challenge=42", "", nil); rec.Code != 200 || rec.Body.String() != "42" {
		t.Fatalf("handshake: %d %s", rec.Code, rec.Body.String())
	}
	if rec := env.Do(t, "GET", "/hooks/live/meta?hub.mode=subscribe&hub.verify_token=nope&hub.challenge=42", "", nil); rec.Code != 403 {
		t.Fatalf("bad token: %d", rec.Code)
	}

	sim := channel.NewSimulator(ikit.Config{Name: channel.Messenger, Clock: env.Clock})
	post := func(in channel.Inbound, secret string) *httptest.ResponseRecorder {
		body, hdr := sim.InboundWebhook(in, secret)
		req := httptest.NewRequest("POST", "/hooks/live/meta", strings.NewReader(string(body)))
		for k, v := range hdr {
			req.Header[k] = v
		}
		w := httptest.NewRecorder()
		env.Handler.ServeHTTP(w, req)
		return w
	}
	in := channel.Inbound{Kind: channel.KindComment, Channel: channel.Messenger, AccountID: "1029384756", SenderID: "psid-777",
		SenderName: "Tania Akter", CommentID: "5550001_9001", PostID: "1029384756_5550001", Text: "A3 2ta", Timestamp: env.Clock.Now()}
	if rec := post(in, "wrong-secret"); rec.Code != 401 {
		t.Fatalf("bad signature: %d", rec.Code)
	}
	rec = post(in, secret)
	testkit.Status(t, rec, 200)
	hr := testkit.JSON[live.HookResult](t, rec)
	if hr.Stored != 1 {
		t.Fatalf("hook %+v", hr)
	}
	if hr := testkit.JSON[live.HookResult](t, post(in, secret)); hr.Duplicates != 1 {
		t.Fatalf("redelivery %+v", hr)
	}
	unknown := in
	unknown.PostID, unknown.CommentID = "999_888", "888_1"
	if hr := testkit.JSON[live.HookResult](t, post(unknown, secret)); hr.Status != "ignored" {
		t.Fatalf("unrouted %+v", hr)
	}
	// the comment arrived on a scheduled session: auto_start_on_comment starts it, the worker claims
	env.RunJobs(t)
	s := testkit.JSON[live.Session](t, h.do(t, "GET", "/sessions/"+sess.ID.String(), nil))
	if s.Status != live.SessionLive {
		t.Fatalf("not auto-started: %s", s.Status)
	}
	page := testkit.JSON[httpx.Page[live.Comment]](t, h.do(t, "GET", "/sessions/"+sess.ID.String()+"/comments", nil))
	if len(page.Data) != 1 || page.Data[0].Action != live.ActionClaimed || page.Data[0].Source != live.SourceWebhook {
		t.Fatalf("comments %+v", page.Data)
	}
	env.RunJobs(t)
	rs := h.msg.replies()
	if len(rs) != 1 || rs[0].CommentID != "5550001_9001" {
		t.Fatalf("private reply %+v", rs)
	}
	if started := outbox(t, env, live.EvSessionStarted); len(started) != 1 || started[0].Data["video_id"] != "1029384756_5550001" {
		t.Fatalf("session.started %+v", started)
	}
}

func TestStreamFeedAndPublicReplies(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	env := h.env
	ports.Replace[contracts.Messenger](env.Deps.Ports, publicMessenger{h.msg})
	h.stock.add("A4", "DT-SHWL-001", "Kashmiri Shawl", 2800, 9)
	if _, err := env.Deps.Settings.Set(context.Background(), &env.Tenant, live.ModuleID, map[string]any{"reply_publicly": true}, "test"); err != nil {
		t.Fatal(err)
	}
	if err := env.Deps.Flags.Set(context.Background(), &env.Tenant, live.FlagPublicReplies, true, "test"); err != nil {
		t.Fatal(err)
	}
	sess := h.createLive(t, map[string]any{"title": "Shawl live", "featured": []map[string]any{{"code": "A4"}}})
	h.comment(t, sess.ID, "s1", "A4")
	env.RunJobs(t)
	var public int
	for _, r := range h.msg.replies() {
		if r.Kind == "public" {
			public++
		}
	}
	if public != 1 {
		t.Fatalf("public replies %d", public)
	}

	// SSE snapshot
	req := httptest.NewRequest("GET", "/v1/live/sessions/"+sess.ID.String()+"/stream?snapshot_only=true", nil)
	req.Header.Set("Authorization", "Bearer "+env.Token(t, "viewer"))
	w := httptest.NewRecorder()
	env.Handler.ServeHTTP(w, req)
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream %d %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "event: snapshot") || !strings.Contains(body, `"stats"`) || strings.Contains(body, "pay.test") {
		t.Fatalf("snapshot body %s", body)
	}

	// live stream: a change made while connected arrives as events
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	req = httptest.NewRequest("GET", "/v1/live/sessions/"+sess.ID.String()+"/stream", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+h.owner)
	sw := &syncRecorder{ResponseRecorder: httptest.NewRecorder()}
	done := make(chan struct{})
	go func() { env.Handler.ServeHTTP(sw, req); close(done) }()
	time.Sleep(300 * time.Millisecond)
	h.comment(t, sess.ID, "s2", "A4 2ta")
	<-done
	streamed := sw.String()
	if strings.Count(streamed, "event: comment") < 2 || !strings.Contains(streamed, "event: claim") || !strings.Contains(streamed, "s2") {
		t.Fatalf("stream did not push the new claim:\n%s", streamed)
	}

	// JSON feed with a cursor returns only newer changes
	f := testkit.JSON[live.Feed](t, h.do(t, "GET", "/sessions/"+sess.ID.String()+"/feed", nil))
	if len(f.Comments) != 2 || f.Cursor == "" || f.Stats == nil {
		t.Fatalf("feed %+v", f)
	}
	time.Sleep(3100 * time.Millisecond) // the old rows fall out of the cursor's overlap window
	h.comment(t, sess.ID, "s3", "A4")
	f2 := testkit.JSON[live.Feed](t, h.do(t, "GET", "/sessions/"+sess.ID.String()+"/feed?cursor="+f.Cursor, nil))
	// rows inside the cursor's overlap window may repeat (same id + rev: clients dedupe); everything new is there
	seen := map[string]bool{}
	for _, c := range f.Comments {
		seen[fmt.Sprintf("%s/%d", c.ID, c.Rev)] = true
	}
	for _, c := range f.Claims {
		seen[fmt.Sprintf("%s/%d", c.ID, c.Rev)] = true
	}
	newComments, newClaims := 0, 0
	for _, c := range f2.Comments {
		if !seen[fmt.Sprintf("%s/%d", c.ID, c.Rev)] {
			newComments++
			if c.AuthorExternalID != "s3" {
				t.Fatalf("unexpected new comment %+v", c)
			}
		}
	}
	for _, c := range f2.Claims {
		if !seen[fmt.Sprintf("%s/%d", c.ID, c.Rev)] {
			newClaims++
		}
	}
	if newComments != 1 || newClaims != 1 || f2.Cursor <= f.Cursor {
		t.Fatalf("feed after cursor: %d new comments, %d new claims, cursor %s → %s", newComments, newClaims, f.Cursor, f2.Cursor)
	}
	if rec := h.do(t, "GET", "/sessions/"+sess.ID.String()+"/feed?cursor=bogus", nil); rec.Code != 400 {
		t.Fatalf("bad cursor: %d", rec.Code)
	}
}

func TestActionsAndHealth(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	env := h.env
	h.stock.add("A6", "DT-PNJ-001", "Eid Cotton Panjabi", 2200, 20)
	if _, err := env.Deps.Settings.Set(context.Background(), &env.Tenant, live.ModuleID, map[string]any{
		"reply_on": []any{"claimed", "unknown_code"}}, "test"); err != nil {
		t.Fatal(err)
	}
	sess := h.createLive(t, map[string]any{"title": "Panjabi live"})
	// no featured products and no catalog code P6: unknown until the featured list is fixed
	res := h.comment(t, sess.ID, "a1", "P6 nibo")
	if res.Comment.Action != live.ActionUnknownCode {
		t.Fatalf("before fix: %+v", res.Comment)
	}
	env.RunJobs(t)
	if rs := h.msg.replies(); len(rs) != 1 || !strings.Contains(rs[0].Msg.Text, "P6") {
		t.Fatalf("unknown-code reply %+v", rs)
	}
	testkit.Status(t, h.do(t, "PUT", "/sessions/"+sess.ID.String()+"/featured", map[string]any{"featured": []map[string]any{
		{"code": "P6", "sku": "DT-PNJ-001"}}}), 200)
	runner := h.mod.(module.ActionRunner)
	tid := env.Tenant
	out, err := runner.RunAction(context.Background(), module.ActionCall{Key: live.ActionReplayComments, TenantID: &tid,
		Input: json.RawMessage(fmt.Sprintf(`{"session_id":%q}`, sess.ID)), Actor: audit.System("test")})
	if err != nil {
		t.Fatal(err)
	}
	if rr := out.(live.ReplayResult); rr.Claimed != 1 || rr.Processed != 1 {
		t.Fatalf("replay %+v", rr)
	}
	// replayed comment had an unknown-code reply already: the claim link goes by DM, not a second private reply
	env.RunJobs(t)
	var dm int
	for _, r := range h.msg.replies() {
		if r.Kind == "dm" && strings.Contains(r.Msg.Text, "pay.test") {
			dm++
		}
	}
	if dm != 1 {
		t.Fatalf("follow-up dm %d %+v", dm, h.msg.replies())
	}
	// release_expired_claims after the expiry job was lost
	if err := env.DB.InPlatformTx(context.Background(), func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `DELETE FROM platform.jobs WHERE kind = 'live.expire_claim'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	env.Clock.Advance(20 * time.Minute)
	out, err = runner.RunAction(context.Background(), module.ActionCall{Key: live.ActionReleaseExpiredClaim, TenantID: &tid,
		Input: json.RawMessage(`{}`), Actor: audit.System("test")})
	if err != nil {
		t.Fatal(err)
	}
	if sr := out.(live.SweepResult); sr.Expired != 1 {
		t.Fatalf("sweep %+v", sr)
	}
	hc := h.mod.(module.HealthChecker).Health(context.Background())
	if hc.Status != module.HealthOK || hc.Details["inventory_port"] != true {
		t.Fatalf("health %+v", hc)
	}
	out, err = runner.RunAction(context.Background(), module.ActionCall{Key: live.ActionEndSession, TenantID: &tid,
		Input: json.RawMessage(fmt.Sprintf(`{"session_id":%q}`, sess.ID)), Actor: audit.System("test"), Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	if er := out.(live.EndResult); er.Session.Status != live.SessionEnded {
		t.Fatalf("end action %+v", er)
	}
	// the periodic sweep finds nothing to do and does not fail
	env.Clock.Advance(2 * time.Minute)
	env.RunJobs(t)
}

func TestSeedIsIdempotent(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	env := h.env
	for i, c := range []string{"A1", "A3", "A4", "A5", "A15", "A23"} {
		h.stock.add(c, "DT-X-"+c, "Product "+c, int64(1000+100*i), 30)
	}
	h.stock.addVariants("A2", "DT-HOOD-001", "Fleece Hoodie", 1850, map[string]int64{"M": 5, "L": 5}, []string{"M", "L"})
	hood, _ := h.stock.GetProductByCode(context.Background(), env.Tenant, "A2-M")
	cid := uuid.New()
	h.crm.byPhone["+88017115000"+"01"] = contracts.Contact{ID: cid, Name: "Rahima Begum"}
	oid := uuid.New()
	created := env.Clock.Now().Add(-30 * time.Hour)
	h.orders.put(contracts.OrderSnapshot{ID: oid, Number: "SO-2026-000077", Status: contracts.StatusDelivered,
		Channel: contracts.ChannelLiveStream, ContactID: &cid, CreatedAt: created, ConfirmedAt: &created,
		Customer: contracts.Customer{Name: "Rahima Begum"}, Totals: contracts.OrderTotals{Total: money.New(380000, "BDT")},
		Lines: []contracts.OrderLine{{Line: contracts.Line{ProductID: hood.ID, Qty: mustQty(t, "2"), UnitPrice: money.New(185000, "BDT")}}}})
	seeder := h.mod.(module.Seeder)
	for range 2 {
		if err := seeder.Seed(context.Background(), env.Deps, env.Tenant); err != nil {
			t.Fatal(err)
		}
	}
	page := testkit.JSON[httpx.Page[live.Session]](t, h.do(t, "GET", "/sessions", nil))
	if len(page.Data) != 2 {
		t.Fatalf("sessions %d", len(page.Data))
	}
	var ended, scheduled *live.Session
	for i := range page.Data {
		switch page.Data[i].Status {
		case live.SessionEnded:
			ended = &page.Data[i]
		case live.SessionScheduled:
			scheduled = &page.Data[i]
		}
	}
	if ended == nil || scheduled == nil || ended.ID != live.SeedSessionID(env.Tenant, "ended-1") {
		t.Fatalf("seed sessions %+v", page.Data)
	}
	st := testkit.JSON[live.Stats](t, h.do(t, "GET", "/sessions/"+ended.ID.String()+"/stats", nil))
	if st.Comments < 15 || st.Claims != 4 || st.Ordered != 1 || st.RevenueMinor != 380000 || st.Expired != 2 || st.Released != 1 {
		t.Fatalf("seed stats %+v", st)
	}
	if ended.Stats["claims"] == nil {
		t.Fatal("ended session has no frozen stats")
	}
	sc := testkit.JSON[live.Session](t, h.do(t, "GET", "/sessions/"+scheduled.ID.String(), nil))
	if len(sc.Featured) < 5 || sc.ScheduledAt == nil || clock.InDhaka(*sc.ScheduledAt).Hour() != 21 {
		t.Fatalf("scheduled %+v", sc)
	}
	claims := testkit.JSON[httpx.Page[live.Claim]](t, h.do(t, "GET", "/claims?status=ordered", nil))
	if len(claims.Data) != 1 || claims.Data[0].OrderID == nil || *claims.Data[0].OrderID != oid || claims.Data[0].ProductID != hood.ID {
		t.Fatalf("ordered claim %+v", claims.Data)
	}
	if n := len(outbox(t, env, live.EvLockCreated)); n != 0 {
		t.Fatalf("seed published %d events", n)
	}
	_ = http.StatusOK
}

// Regressions from the UI review (2026-12-01): session list featured, effective TTL in the stream, settings
// read route, rehearsal viewers tagged "sandbox", end-of-session releases reach open streams before "end",
// and the re-frozen stats snapshot.
func TestUIReviewLiveRegressions(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	env := h.env
	h.stock.add("A4", "DT-SHWL-001", "Kashmiri Shawl", 2800, 9)
	h.stock.add("A2", "DT-HOOD-001", "Fleece Hoodie", 1850, 9)
	sess := h.createLive(t, map[string]any{"title": "Winter live", "featured": []map[string]any{{"code": "A4"}, {"code": "A2"}}})

	// list carries featured products like GET /sessions/{id}
	list := testkit.JSON[struct {
		Data []live.Session `json:"data"`
	}](t, h.do(t, "GET", "/sessions", nil))
	if len(list.Data) != 1 || len(list.Data[0].Featured) != 2 {
		t.Fatalf("list featured = %+v", list.Data)
	}

	// settings: readable by viewers; Owletly's Meta app secret is reported as present, never shown
	h.setMetaApp(t, "s3cret", "")
	rec := h.do(t, "GET", "/settings", nil, env.Token(t, "viewer"))
	testkit.Status(t, rec, 200)
	if body := rec.Body.String(); strings.Contains(body, "s3cret") || !strings.Contains(body, `"meta_app_secret_set":true`) ||
		!strings.Contains(body, `"reply_templates"`) || !strings.Contains(body, `"code_pattern"`) {
		t.Fatalf("settings view %s", body)
	}

	// rehearsal viewers are tagged sandbox in crm
	a := h.comment(t, sess.ID, "r1", "A4")
	b := h.comment(t, sess.ID, "r2", "A2")
	if a.Claim == nil || b.Claim == nil {
		t.Fatalf("claims %+v %+v", a, b)
	}
	if tags := h.crm.tagsOf("r1"); !slices.Contains(tags, live.SandboxContactTag) {
		t.Fatalf("simulated viewer tags %v", tags)
	}

	// an open stream sees the end-of-session releases before "end", and the snapshot carries the effective TTL
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req := httptest.NewRequest("GET", "/v1/live/sessions/"+sess.ID.String()+"/stream", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+h.owner)
	sw := &syncRecorder{ResponseRecorder: httptest.NewRecorder()}
	done := make(chan struct{})
	go func() { env.Handler.ServeHTTP(sw, req); close(done) }()
	time.Sleep(300 * time.Millisecond)
	if !strings.Contains(sw.String(), `"effective_lock_ttl_minutes":15`) {
		t.Fatalf("snapshot without effective ttl:\n%s", sw.String())
	}
	rec = h.do(t, "POST", "/sessions/"+sess.ID.String()+"/end", map[string]any{"release_locked": true})
	testkit.Status(t, rec, 200)
	if er := testkit.JSON[live.EndResult](t, rec); len(er.Released) != 2 {
		t.Fatalf("released %+v", er.Released)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatalf("stream did not end:\n%s", sw.String())
	}
	streamed := sw.String()
	endAt := strings.Index(streamed, "event: end")
	if endAt < 0 || strings.Count(streamed[:endAt], `"status":"released"`) < 2 {
		t.Fatalf("releases missing before end:\n%s", streamed)
	}
	got := testkit.JSON[live.Session](t, h.do(t, "GET", "/sessions/"+sess.ID.String(), nil))
	if fmt.Sprint(got.Stats["locked"]) != "0" || fmt.Sprint(got.Stats["released"]) != "2" {
		t.Fatalf("frozen stats not refreshed: %+v", got.Stats)
	}
}

// Regression (UI review 2026-12-01): the server's WriteTimeout cut every stream after a minute; each SSE
// write now extends the connection's write deadline.
func TestStreamOutlivesServerWriteTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	h.stock.add("A4", "DT-SHWL-001", "Kashmiri Shawl", 2800, 9)
	sess := h.createLive(t, map[string]any{"title": "Long live", "featured": []map[string]any{{"code": "A4"}}})
	srv := httptest.NewUnstartedServer(h.env.Handler)
	srv.Config.WriteTimeout = 700 * time.Millisecond
	srv.Start()
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/v1/live/sessions/"+sess.ID.String()+"/stream", nil)
	req.Header.Set("Authorization", "Bearer "+h.owner)
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	got := make(chan string, 1)
	go func() {
		var sb strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := res.Body.Read(buf)
			sb.Write(buf[:n])
			if strings.Contains(sb.String(), `"author_external_id":"late"`) || err != nil {
				got <- sb.String()
				return
			}
		}
	}()
	time.Sleep(1500 * time.Millisecond) // past the server's WriteTimeout
	h.comment(t, sess.ID, "late", "A4")
	select {
	case body := <-got:
		if !strings.Contains(body, `"author_external_id":"late"`) {
			t.Fatalf("stream cut before the late comment:\n%s", body)
		}
	case <-ctx.Done():
		t.Fatal("no late comment on the stream")
	}
}
