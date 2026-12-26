package shield_test

// Regression tests from the independent adversarial review of the shield module
// (2026-11-22). Each test failed against the pre-review code; see the bug log in the
// module doc (kb/architecture/modules/shield.md, "Review findings").

import (
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// advanceOrder creates a COD order the courier history sends to advance_fee and runs the
// advance request (bKash payment + link). It returns the order and the public page token.
func (h *harness) advanceOrder(t *testing.T, phone string, total, delivery int64) (contracts.OrderSnapshot, string) {
	t.Helper()
	h.courierSim(t, "steadfast").SetHistory(phone, courier.History{Delivered: 0, Returned: 20})
	o := h.newOrder(t, phone, total, delivery)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	v := h.view(t, o.ID)
	if v.Verification == nil || v.Verification.State != shield.StAwaitingPayment || len(v.Advances) != 1 || v.Advances[0].LinkURL == nil {
		t.Fatalf("advance not requested: %+v", v.Verification)
	}
	link := *v.Advances[0].LinkURL
	return o, link[strings.LastIndex(link, "/")+1:]
}

// payWithNagad pays the advance on shield's page with Nagad (server-side verified).
func (h *harness) payWithNagad(t *testing.T, token string) shield.PayStart {
	t.Helper()
	rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "nagad"})
	testkit.Status(t, rec, 200)
	start := testkit.JSON[shield.PayStart](t, rec)
	u, _ := url.Parse(start.RedirectURL)
	testkit.Status(t, h.env.Do(t, "GET", "/hooks/shield/nagad/callback?"+u.RawQuery, "", nil, "Accept", "application/json"), 200)
	return start
}

func (h *harness) callsTo(t *testing.T, phone string) int {
	t.Helper()
	n := 0
	for _, c := range h.phoneSim(t).Calls() {
		if c.To == phone {
			n++
		}
	}
	return n
}

// R1: a merchant "retry call now" while the verification waits for its next attempt placed
// nothing — the job of that attempt already existed (same unique key) with the later run_at.
func TestReviewRetryCallPlacesTheCallNow(t *testing.T) {
	h := newHarness(t)
	const phone = "+8801711000207" // courier 6/4 → voice; callee never answers
	o := h.newOrder(t, phone, 150000, 12000)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)                 // call 1
	h.advance(t, 2*time.Minute) // poll → no_answer → retry_wait (attempt 2 in 30 min)
	if v := h.view(t, o.ID); v.Verification.State != shield.StRetryWait || len(v.Calls) != 1 {
		t.Fatalf("setup: %s calls=%d", v.Verification.State, len(v.Calls))
	}
	testkit.Status(t, h.do(t, "POST", "/v1/shield/orders/"+o.ID.String()+"/retry-call", nil), 200)
	h.settle(t) // no clock change: "retry now" must place the call now
	if n := h.callsTo(t, phone); n != 2 {
		t.Fatalf("retry-call placed no call now: %d calls", n)
	}
	// the originally scheduled attempt-2 job is a no-op when it comes due
	h.advance(t, 31*time.Minute)
	if v := h.view(t, o.ID); len(v.Calls) != 2 && len(v.Calls) != 3 {
		t.Fatalf("calls after the old due time: %d", len(v.Calls))
	} else if v.Calls[0].Attempt == v.Calls[1].Attempt {
		t.Fatalf("attempt placed twice: %+v", v.Calls)
	}
}

// R2: a merchant retry while a call was in progress made the verification ignore that call's
// conclusive answer (state was no longer "calling"): the customer's confirmation was lost and
// the customer was called again.
func TestReviewAnswerOfInFlightCallSurvivesRetry(t *testing.T) {
	h := newHarness(t)
	const phone = "+8801711000201" // callee confirms
	h.courierSim(t, "steadfast").SetHistory(phone, courier.History{Delivered: 6, Returned: 4})
	o := h.newOrder(t, phone, 150000, 12000)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t) // call 1 in flight
	v := h.view(t, o.ID)
	if v.Verification.State != shield.StCalling || len(v.Calls) != 1 {
		t.Fatalf("setup: %s calls=%d", v.Verification.State, len(v.Calls))
	}
	testkit.Status(t, h.do(t, "POST", "/v1/shield/orders/"+o.ID.String()+"/retry-call", nil), 200)
	body, hdr, err := h.phoneSim(t).ResultWebhook(*v.Calls[0].ProviderCallID)
	if err != nil {
		t.Fatal(err)
	}
	testkit.Status(t, testkit.Do(t, h.env.Handler, "POST", "/hooks/shield/telephony", "", jsonRaw(body), hdrPairs(hdr)...), 200)
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("the customer confirmed but the order is %s", st)
	}
	h.settle(t)
	if n := h.callsTo(t, phone); n != 1 {
		t.Fatalf("confirmed customer called again: %d calls", n)
	}
}

// R3: two concurrent refund requests (double click) both reached the wallet.
func TestReviewConcurrentRefundsReachTheWalletOnce(t *testing.T) {
	h := newHarness(t)
	o, token := h.advanceOrder(t, "+8801711000203", 250000, 12500)
	start := h.payWithBkash(t, token) // Nagad's wallet connection has no refund call (BUG-1021)
	adv := h.view(t, o.ID).Advances[0]
	if adv.Status != shield.PayPaid {
		t.Fatalf("setup: advance %s", adv.Status)
	}
	sim := h.walletSim(t, "bkash")
	sim.SetLatency("refund", 300*time.Millisecond)
	defer sim.SetLatency("refund", 0)
	var wg sync.WaitGroup
	codes := make([]int, 4)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := h.do(t, "POST", "/v1/shield/advance-payments/"+adv.ID.String()+"/refund",
				map[string]any{"reason": "customer cancelled", "amount_minor": 1000})
			codes[i] = rec.Code
		}(i)
	}
	wg.Wait()
	n := 0
	for _, r := range sim.Refunds() {
		if r.PaymentID == start.PaymentID {
			n++
		}
	}
	ok := 0
	for _, c := range codes {
		if c == 200 {
			ok++
		}
	}
	if n != 1 || ok != 1 {
		t.Fatalf("wallet refunds=%d, successful requests=%d (codes %v)", n, ok, codes)
	}
	if got := h.view(t, o.ID).Advances[0]; got.Status != shield.PayRefunded {
		t.Fatalf("advance after refund: %s", got.Status)
	}
}

// R4: switching wallets on the payment page replaced the advance's payment id, so the first
// wallet's payment — when the customer completed it anyway — was captured and then 404'd
// (money taken, nothing recorded). A Nagad payment completed without a callback was likewise
// never pulled at expiry.
func TestReviewSwitchingWalletsNeverDropsAPayment(t *testing.T) {
	h := newHarness(t)
	o, token := h.advanceOrder(t, "+8801711000204", 150000, 12000)
	p1 := *h.view(t, o.ID).Advances[0].ProviderPaymentID // bKash payment created with the request
	rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "nagad"})
	testkit.Status(t, rec, 200)
	p2 := testkit.JSON[shield.PayStart](t, rec).PaymentID
	// the customer completes the bKash payment after all
	rec = h.env.Do(t, "GET", "/hooks/shield/bkash/callback?paymentID="+p1+"&status=success", "", nil, "Accept", "application/json")
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[map[string]string](t, rec); got["status"] != "paid" {
		t.Fatalf("bKash payment after a switch: %+v", got)
	}
	if st := h.orders.status(o.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("order is %s", st)
	}
	// and then the Nagad one too: kept as an unallocated advance to refund
	rec = h.env.Do(t, "GET", "/hooks/shield/nagad/callback?payment_ref_id="+p2+"&status=Success", "", nil, "Accept", "application/json")
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[map[string]string](t, rec); got["status"] != "unallocated" {
		t.Fatalf("second wallet payment: %+v", got)
	}
	v := h.view(t, o.ID)
	paid, unalloc := 0, 0
	for _, a := range v.Advances {
		switch {
		case a.Status == shield.PayPaid && a.Unallocated && a.Provider == "nagad" && a.ProviderPaymentID != nil && *a.ProviderPaymentID == p2:
			unalloc++
		case a.Status == shield.PayPaid && !a.Unallocated && a.Provider == "bkash" && *a.ProviderPaymentID == p1:
			paid++
		}
	}
	if paid != 1 || unalloc != 1 {
		t.Fatalf("advances after two wallet payments: %+v", v.Advances)
	}
	if ev := h.outbox(t, h.env.Tenant, shield.EvAdvancePaid); len(ev) != 2 {
		t.Fatalf("advance_fee.paid events: %d", len(ev))
	}

	// a Nagad payment completed at the wallet without any callback is pulled before expiry
	o2, token2 := h.advanceOrder(t, "+8801711000214", 150000, 12000)
	rec = h.env.Do(t, "POST", "/public/v1/shield/advance/"+token2+"/pay", "", map[string]any{"provider": "nagad"})
	testkit.Status(t, rec, 200)
	n2 := testkit.JSON[shield.PayStart](t, rec).PaymentID
	testkit.Status(t, h.env.Do(t, "POST", "/public/v1/shield/advance/"+token2+"/pay", "", map[string]any{"provider": "bkash"}), 200)
	if _, err := h.walletSim(t, "nagad").ExecutePayment(h.ctx, n2); err != nil {
		t.Fatal(err)
	}
	h.advance(t, 25*time.Hour)
	if st := h.orders.status(o2.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("Nagad payment completed without callback: order is %s (%s)", st, h.view(t, o2.ID).Verification.State)
	}
}

// R5: the public pay step stored any https:// (or "http://localhost<anything>") return_url and
// the wallet callback redirected the customer there — an open redirect on Owletly's domain.
func TestReviewReturnURLIsRestrictedToOwletlyOrigins(t *testing.T) {
	h := newHarness(t)
	_, token := h.advanceOrder(t, "+8801711000205", 150000, 12000)
	for _, bad := range []string{"https://evil.example/phish", "http://localhost.evil.example/x", "javascript:alert(1)"} {
		rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "bkash", "return_url": bad})
		if rec.Code != 400 {
			t.Fatalf("return_url %q accepted: %d %s", bad, rec.Code, rec.Body.String())
		}
	}
	rec := h.env.Do(t, "POST", "/public/v1/shield/advance/"+token+"/pay", "", map[string]any{"provider": "bkash",
		"return_url": "http://localhost:8080/public/v1/shield/advance/" + token})
	testkit.Status(t, rec, 200)
}

// R6: courier webhooks were routed by any reference in the body, in random (map) order,
// including the merchant ref — the order number, identical across tenants ("SO-2026-000001")
// and first-writer-wins in shield.hook_routes. Tenant B's webhook then updated tenant A's
// parcel (signed simulator webhooks are trusted) or was dropped. The courier simulator also
// deduplicated bookings by merchant ref across tenants (B got A's parcel).
func TestReviewCourierWebhookReachesTheOwningTenant(t *testing.T) {
	h := newHarness(t)
	sf := h.courierSim(t, "steadfast")
	other := testkit.NewTenant(t, h.env.DB)
	tokB := h.env.TokenFor(t, other, uuid.New(), "owner")
	for i := 0; i < 8; i++ {
		a := h.newOrder(t, "+8801711000232", 150000, 6000)
		b := h.newOrder(t, "+8801711000243", 150000, 6000)
		b.Number = a.Number // both merchants number orders the same way
		h.orders.put(b)
		h.orders.setStatus(a.ID, contracts.StatusReadyForDispatch)
		h.orders.setStatus(b.ID, contracts.StatusReadyForDispatch)
		sa := testkit.JSON[shield.Shipment](t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": a.ID}))
		rec := h.env.Do(t, "POST", "/v1/shield/shipments", tokB, map[string]any{"order_id": b.ID})
		testkit.Status(t, rec, 201)
		sb := testkit.JSON[shield.Shipment](t, rec)
		if *sa.TrackingCode == *sb.TrackingCode {
			t.Fatalf("tenant B got tenant A's parcel %s", *sa.TrackingCode)
		}
		body, hdr, err := sf.StatusWebhook(*sb.TrackingCode, courier.StatusInTransit)
		if err != nil {
			t.Fatal(err)
		}
		testkit.Status(t, testkit.Do(t, h.env.Handler, "POST", "/hooks/shield/courier/steadfast", "", jsonRaw(body), hdrPairs(hdr)...), 200)
		if got := testkit.JSON[shield.Shipment](t, h.do(t, "GET", "/v1/shield/shipments/"+sa.ID.String(), nil)); got.Status != shield.ShipBooked {
			t.Fatalf("round %d: tenant B's webhook moved tenant A's parcel to %s", i, got.Status)
		}
		if got := testkit.JSON[shield.Shipment](t, h.env.Do(t, "GET", "/v1/shield/shipments/"+sb.ID.String(), tokB, nil)); got.Status != shield.ShipInTransit {
			t.Fatalf("round %d: tenant B's parcel is %s", i, got.Status)
		}
	}
}

// R7: after a refunded advance the courier still collected total − advance (codDue counted the
// refunded advance as paid).
func TestReviewRefundedAdvanceIsCollectedOnDelivery(t *testing.T) {
	h := newHarness(t)
	o, token := h.advanceOrder(t, "+8801711000206", 250000, 12500)
	h.payWithBkash(t, token) // Nagad's wallet connection has no refund call (BUG-1021)
	adv := h.view(t, o.ID).Advances[0]
	testkit.Status(t, h.do(t, "POST", "/v1/shield/advance-payments/"+adv.ID.String()+"/refund", map[string]any{"reason": "refunded on request"}), 200)
	// sales has seen the refund: nothing is prepaid any more
	rec := h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID})
	testkit.Status(t, rec, 201)
	if sh := testkit.JSON[shield.Shipment](t, rec); sh.CODAmountMinor != 250000 {
		t.Fatalf("COD after a refunded advance: %d, want 250000", sh.CODAmountMinor)
	}
}

// R8: shield.net_signals trusted p_min_merchants from its caller: the SECURITY DEFINER boundary
// itself must enforce the k ≥ 2 privacy floor (ADR-0010), whatever the caller passes.
func TestReviewNetSignalsEnforcesThePrivacyFloor(t *testing.T) {
	h := newHarness(t)
	now := h.env.Clock.Now()
	const phone, competitor, me = "phone-hmac-r8", "contributor-x", "contributor-me"
	err := h.env.DB.InTenantTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
		for i := 0; i < 2; i++ {
			if _, err := tx.Exec(h.ctx, `SELECT shield.net_record_outcome($1, $2, $3, 1::smallint, $4, 'delivered', $5)`,
				ids.New(), "order-key-r8-"+string(rune('a'+i)), phone, competitor, now.Add(-time.Hour)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []int{1, 0, -5} {
		var dnet float64
		var kOther int
		var suppressed bool
		err := h.env.DB.InTenantReadTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(h.ctx, `SELECT dnet_w, k_other, suppressed FROM shield.net_signals($1, 1::smallint, $2, $3, 180, 730, $4, 24, '', true, 365)`,
				phone, me, now, k).Scan(&dnet, &kOther, &suppressed)
		})
		if err != nil {
			t.Fatal(err)
		}
		if dnet != 0 || kOther != 0 || !suppressed {
			t.Fatalf("min_merchants=%d: a single competitor's outcomes leaked (dnet_w=%v k=%d suppressed=%v)", k, dnet, kOther, suppressed)
		}
	}
}

// R9 (coverage): every shield tenant table has forced RLS with a policy, the network tables have
// RLS without policies, and a second tenant sees none of the first tenant's rows.
func TestReviewRLSCoverageAndIsolation(t *testing.T) {
	h := newHarness(t)
	network := map[string]bool{"network_outcomes": true, "network_orders": true, "network_blacklist": true, "network_devices": true, "hook_routes": true}
	type tbl struct {
		name                   string
		rls, forced, hasTenant bool
		policies               int
	}
	var tables []tbl
	err := h.env.DB.InTenantReadTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity,
			EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'tenant_id' AND NOT a.attisdropped),
			(SELECT count(*)::int FROM pg_policy p WHERE p.polrelid = c.oid)
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'shield' AND c.relkind IN ('r','p') ORDER BY 1`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x tbl
			if err := rows.Scan(&x.name, &x.rls, &x.forced, &x.hasTenant, &x.policies); err != nil {
				return err
			}
			tables = append(tables, x)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	var tenantTables []string
	for _, x := range tables {
		switch {
		case network[x.name]:
			if !x.rls || x.policies != 0 {
				t.Errorf("network table %s: rls=%v policies=%d (want RLS on, no policies)", x.name, x.rls, x.policies)
			}
		case !x.hasTenant:
			t.Errorf("shield.%s has no tenant_id and is not an allow-listed network table", x.name)
		default:
			if !x.rls || !x.forced || x.policies == 0 {
				t.Errorf("tenant table %s: rls=%v forced=%v policies=%d", x.name, x.rls, x.forced, x.policies)
			}
			tenantTables = append(tenantTables, x.name)
		}
	}
	if len(tenantTables) < 8 {
		t.Fatalf("tenant tables found: %v", tenantTables)
	}

	// populate tenant A: auto-approve, voice, advance, parcel, outcome, report
	good := h.newOrder(t, "+8801711000302", 150000, 12000)
	h.orderEvent(t, good, contracts.StatusPendingVerification, nil)
	h.courierSim(t, "steadfast").SetHistory("+8801711000301", courier.History{Delivered: 6, Returned: 4})
	vo := h.newOrder(t, "+8801711000301", 150000, 12000)
	h.orderEvent(t, vo, contracts.StatusPendingVerification, nil)
	o, token := h.advanceOrder(t, "+8801711000303", 150000, 12000)
	h.payWithNagad(t, token)
	testkit.Status(t, h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID}), 201)
	h.orderEvent(t, good, contracts.StatusRefused, map[string]any{"refused_at": h.env.Clock.Now()})
	testkit.Status(t, h.do(t, "POST", "/v1/shield/blacklist", map[string]any{"order_id": good.ID, "reason_code": "refused_delivery"}), 201)
	h.settle(t)
	// the day's calibration snapshot (beta D6) labels the refused order
	if _, err := findShield(t, h).RunAction(h.ctx, actionCall(shield.ActCalibrate, nil, map[string]any{})); err != nil {
		t.Fatal(err)
	}

	other := testkit.NewTenant(t, h.env.DB)
	for _, name := range tenantTables {
		q := `SELECT count(*)::int FROM shield.` + pgx.Identifier{name}.Sanitize()
		mine, theirs := h.queryInt(t, h.env.Tenant, q), h.queryInt(t, other, q)
		if theirs != 0 {
			t.Errorf("tenant B sees %d rows of shield.%s", theirs, name)
		}
		// advance_payment_attempts is exercised by TestAdvanceFeeThroughPaymentsIsolationAndMigration (this harness
		// has no payments module: its advances use the deprecated wallet kind)
		if mine == 0 && name != "wallet_payments" && name != "advance_payment_attempts" {
			t.Errorf("flow left shield.%s empty (isolation not exercised)", name)
		}
	}
	// the runtime role reads no network rows directly, and cannot write them
	var st struct{ outcomes, raw int }
	_ = h.env.DB.InTenantReadTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
		if err := tx.QueryRow(h.ctx, `SELECT outcomes::int FROM shield.net_stats()`).Scan(&st.outcomes); err != nil {
			return err
		}
		return tx.QueryRow(h.ctx, `SELECT count(*)::int FROM shield.network_outcomes`).Scan(&st.raw)
	})
	if st.outcomes == 0 || st.raw != 0 {
		t.Fatalf("network rows: %d via net_stats, %d via a raw SELECT (want >0 and 0)", st.outcomes, st.raw)
	}
	err = h.env.DB.InTenantTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `INSERT INTO shield.network_outcomes (id, phone_hmac, pepper_version, contributor_hmac, order_key, outcome, occurred_at)
			VALUES ($1, 'x', 1, 'y', 'z', 'refused', now())`, ids.New())
		return err
	})
	if err == nil {
		t.Fatal("the runtime role inserted a network row directly")
	}
}
