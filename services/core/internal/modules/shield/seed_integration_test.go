package shield_test

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func crmPhone(n int) string {
	ops := []string{"17", "18", "19", "15", "16", "13"}
	return fmt.Sprintf("+880%s115000%02d", ops[(n-1)%len(ops)], n)
}

// TestSeedIsIdempotentAndCoherent seeds against fake sales/crm data shaped like their seeds.
func TestSeedIsIdempotentAndCoherent(t *testing.T) {
	h := newHarness(t)
	now := h.env.Clock.Now()
	contact := func(n int) uuid.UUID {
		id := ids.New()
		h.contacts.byID[id] = contracts.Contact{ID: id, Name: fmt.Sprintf("Contact %d", n), Phone: crmPhone(n)}
		return id
	}
	add := func(cid uuid.UUID, phone string, st contracts.OrderStatus, age time.Duration, paid int64) uuid.UUID {
		o := h.newOrder(t, phone, 150000, 6000)
		delete(h.contacts.byID, *o.ContactID) // newOrder's throw-away contact shares the phone
		o.ContactID = &cid
		o.Status = st
		placed := now.Add(-age)
		o.ConfirmedAt, o.CreatedAt, o.UpdatedAt = &placed, placed, placed.Add(30*time.Hour)
		if st == contracts.StatusDispatched {
			o.UpdatedAt = now.Add(-4 * time.Hour)
			o.Courier, o.TrackingID = "pathao", "PT26110037"
		}
		if paid > 0 {
			o.Totals.Paid.Minor, o.Totals.Due.Minor = paid, o.Totals.Total.Minor-paid
		}
		delete(h.orders.orders, o.ID)
		h.orders.byContact = map[uuid.UUID][]uuid.UUID{}
		h.orders.put(o)
		return o.ID
	}
	c1, c6, c40 := contact(1), contact(6), contact(40)
	var all []uuid.UUID
	for _, x := range []struct {
		c   uuid.UUID
		n   int
		st  contracts.OrderStatus
		age time.Duration
		pd  int64
	}{
		{c1, 1, contracts.StatusDelivered, 60 * 24 * time.Hour, 0}, {c1, 1, contracts.StatusDelivered, 30 * 24 * time.Hour, 12000},
		{c1, 1, contracts.StatusDispatched, 30 * time.Hour, 0}, {c1, 1, contracts.StatusReadyForDispatch, 6 * time.Hour, 0},
		{c6, 6, contracts.StatusRefused, 40 * 24 * time.Hour, 0}, {c6, 6, contracts.StatusVoiceConfirming, 5 * time.Hour, 0},
		{c6, 6, contracts.StatusAdvanceRequired, 3 * time.Hour, 0}, {c40, 40, contracts.StatusCancelled, 10 * 24 * time.Hour, 0},
		{c40, 40, contracts.StatusPendingVerification, time.Hour, 0},
	} {
		all = append(all, add(x.c, crmPhone(x.n), x.st, x.age, x.pd))
	}
	// rebuild the contact index (add() reset it to keep put() simple)
	h.orders.byContact = map[uuid.UUID][]uuid.UUID{}
	for _, id := range all {
		o := h.orders.orders[id]
		h.orders.byContact[*o.ContactID] = append(h.orders.byContact[*o.ContactID], id)
	}

	mod := findShield(t, h).(module.Seeder)
	count := func() string {
		q := func(sql string) int { return h.queryInt(t, h.env.Tenant, sql) }
		return fmt.Sprintf("a=%d v=%d c=%d p=%d s=%d o=%d r=%d", q(`SELECT count(*) FROM shield.assessments`), q(`SELECT count(*) FROM shield.verifications`),
			q(`SELECT count(*) FROM shield.voice_calls`), q(`SELECT count(*) FROM shield.advance_payments`), q(`SELECT count(*) FROM shield.shipments`),
			q(`SELECT count(*) FROM shield.local_outcomes`), q(`SELECT count(*) FROM shield.blacklist_reports`))
	}
	if err := mod.Seed(h.ctx, h.env.Deps, h.env.Tenant); err != nil {
		t.Fatalf("seed: %v", err)
	}
	first := count()
	if err := mod.Seed(h.ctx, h.env.Deps, h.env.Tenant); err != nil {
		t.Fatalf("seed again: %v", err)
	}
	if again := count(); again != first {
		t.Fatalf("seed not idempotent: %s → %s", first, again)
	}
	if first != "a=8 v=8 c=6 p=1 s=4 o=3 r=0" {
		t.Fatalf("seeded %s", first)
	}
	// the pending order is left to the live flow
	if v := h.env.Do(t, "GET", "/v1/shield/orders/"+all[8].String(), h.env.Token(t), nil); v.Code != 404 {
		t.Fatalf("pending order seeded: %d", v.Code)
	}
	vc := h.view(t, all[5])
	if vc.Verification.State != shield.StRetryWait || len(vc.Calls) != 1 {
		t.Fatalf("voice_confirming seed: %s calls=%d", vc.Verification.State, len(vc.Calls))
	}
	ar := h.view(t, all[6])
	// an open advance is collected through online payments (ADR-0021 step 4): a link, no wallet payment; the
	// payments attempt is opened when the shopper picks a provider on the payment page
	if a := ar.Advances[0]; ar.Verification.State != shield.StAwaitingPayment || a.LinkURL == nil || a.Rail != shield.RailPayments ||
		a.ProviderPaymentID != nil || a.PaymentAttemptID != nil {
		t.Fatalf("advance seed: %+v", ar.Advances)
	}
	// a voice_confirm score that sales left in advance_required is told as the live escalation
	// (voice_max_attempts unanswered calls → advance fee), not as an unexplained override
	if ar.Assessment.Decision != contracts.DecisionVoiceConfirm || ar.Assessment.OverrideDecision != nil {
		t.Fatalf("escalated seed assessment: decision %s override %v", ar.Assessment.Decision, ar.Assessment.OverrideDecision)
	}
	if len(ar.Calls) != 3 || ar.Verification.VoiceAttempts != 3 || ar.Verification.Decision != contracts.DecisionAdvanceFee {
		t.Fatalf("escalated seed: calls=%d attempts=%d decision=%s", len(ar.Calls), ar.Verification.VoiceAttempts, ar.Verification.Decision)
	}
	for _, c := range ar.Calls {
		if c.Status != shield.CallNoAnswer || c.StartedAt == nil || !c.StartedAt.Before(ar.Advances[0].CreatedAt) {
			t.Fatalf("escalated seed call %d: %s at %v (advance requested %v)", c.Attempt, c.Status, c.StartedAt, ar.Advances[0].CreatedAt)
		}
		// UI review 2026-12-01: calls fall between the assessment and the escalation, with a real Bengali script
		if c.StartedAt.Before(ar.Assessment.CreatedAt) || strings.Contains(string(c.Script), "demo call") || !strings.Contains(string(c.Script), "নিশ্চিত") {
			t.Fatalf("escalated seed call %d: at %v (assessed %v), script %s", c.Attempt, c.StartedAt, ar.Assessment.CreatedAt, c.Script)
		}
	}
	// the auto-approvable voice_confirming order carries a merchant override with a real reason
	if vc.Assessment.OverrideDecision == nil || *vc.Assessment.OverrideDecision != string(contracts.DecisionVoiceConfirm) ||
		vc.Assessment.OverrideReason == nil || strings.HasPrefix(*vc.Assessment.OverrideReason, "demo:") {
		if vc.Assessment.Decision != contracts.DecisionVoiceConfirm {
			t.Fatalf("voice_confirming seed override: %+v", vc.Assessment)
		}
	}
	ds := h.view(t, all[2])
	if len(ds.Shipments) != 1 || ds.Shipments[0].Status != shield.ShipInTransit || !strings.HasPrefix(*ds.Shipments[0].TrackingCode, "SIM-PATH-") {
		t.Fatalf("dispatched seed: %+v", ds.Shipments)
	}
	// the worker keeps the demo moving: the dispatched parcel is tracked to its outcome
	h.advance(t, 2*time.Minute)
	for i := 0; i < 34; i++ { // booked 4 h ago; the simulator delivers 36 h after booking
		h.advance(t, time.Hour)
	}
	if st := h.orders.status(all[2]); st != contracts.StatusDelivered {
		t.Fatalf("seeded parcel not tracked: order is %s", st)
	}
	// network history makes the prank contact a hard-rule advance fee and the risky one high risk
	rec := h.do(t, "POST", "/v1/shield/simulate", map[string]any{"phone": crmPhone(40), "amount_minor": 150000, "evidence": map[string]any{"q": 0.8}})
	testkit.Status(t, rec, 200)
	if b := rec.Body.String(); !strings.Contains(b, `"decision":"advance_fee"`) || !strings.Contains(b, `"BLACKLISTED"`) {
		t.Fatalf("prank contact: %s", b)
	}
	if st := testkit.JSON[shield.Stats](t, h.do(t, "GET", "/v1/shield/stats?from=2026-08-01", nil)); st.Assessed < 7 {
		t.Fatalf("stats after seed %+v", st)
	}
}

// BUG-0523: the demo seed records a historical paid advance on the payments rail, with no payments attempt and no
// fake wallet id (it used to be the deprecated wallet rail with SEEDPAY-<order>, which a refund sent to a wallet that
// never saw it and which kept the D-1098 legacy-wallet removal from clearing). A refund answers 422
// refund_outside_owletly; migration 0042 moves the rows older seeds left on the wallet rail.
func TestSeedAdvancesAreNotOnTheLegacyWalletRail(t *testing.T) {
	h := newHarness(t)
	now := h.env.Clock.Now()
	// the prank contact (verified reports from two shops: an advance is always required) paid its advance; the order
	// is ready for dispatch
	cid := ids.New()
	h.contacts.byID[cid] = contracts.Contact{ID: cid, Name: "Contact 40", Phone: crmPhone(40)}
	o := h.newOrder(t, crmPhone(40), 150000, 6000)
	delete(h.contacts.byID, *o.ContactID)
	o.ContactID, o.Status = &cid, contracts.StatusReadyForDispatch
	placed := now.Add(-6 * time.Hour)
	o.ConfirmedAt, o.CreatedAt, o.UpdatedAt = &placed, placed, placed.Add(time.Hour)
	o.Totals.Paid.Minor, o.Totals.Due.Minor = 6000, o.Totals.Total.Minor-6000
	delete(h.orders.orders, o.ID)
	h.orders.byContact = map[uuid.UUID][]uuid.UUID{}
	h.orders.put(o)
	if err := findShield(t, h).(module.Seeder).Seed(h.ctx, h.env.Deps, h.env.Tenant); err != nil {
		t.Fatalf("seed: %v", err)
	}
	v := h.view(t, o.ID)
	if len(v.Advances) != 1 {
		t.Fatalf("seeded advances: %+v", v.Advances)
	}
	adv := v.Advances[0]
	if adv.Status != shield.PayPaid || adv.Rail != shield.RailPayments || adv.ProviderPaymentID != nil || adv.PaymentAttemptID != nil ||
		adv.TrxID == nil || adv.PaidAmountMinor == nil || *adv.PaidAmountMinor != 6000 {
		t.Fatalf("seeded paid advance: %+v", adv)
	}
	q := func(sql string) int { return h.queryInt(t, h.env.Tenant, sql) }
	if n := q(`SELECT count(*) FROM shield.advance_payments WHERE rail = 'wallet' OR provider_payment_id LIKE 'SEEDPAY-%'`); n != 0 {
		t.Fatalf("%d seeded advances on the legacy wallet rail", n)
	}
	if n := q(`SELECT paid_count::int FROM shield.legacy_wallet_last_paid()`); n != 0 {
		t.Fatalf("legacy wallet paid count %d", n)
	}
	rm := findShield(t, h).(module.HealthChecker).Health(h.ctx).Details["legacy_wallet_removal"].(shield.LegacyWalletRemoval)
	if !rm.Removable || rm.Paid != 0 {
		t.Fatalf("legacy wallet removal after the seed: %+v", rm)
	}
	// a refund never reaches a wallet that does not know the payment: refund outside Owletly
	rec := h.do(t, "POST", "/v1/shield/advance-payments/"+adv.ID.String()+"/refund", map[string]any{"reason": "customer asked"})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), `"refund_outside_owletly"`) || !strings.Contains(rec.Body.String(), "bKash merchant panel") {
		t.Fatalf("refund of a seeded advance: %d %s", rec.Code, rec.Body)
	}
	// migration 0042 on a stack seeded before the fix: the old wallet-rail row and its fake wallet route move off the
	// wallet rail; a real wallet route stays (replayed as the database owner, like the migration runner)
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := h.env.DB.InTenantTx(h.ctx, h.env.Tenant, func(tx pgx.Tx) error { _, err := tx.Exec(h.ctx, sql, args...); return err }); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`UPDATE shield.advance_payments SET rail = 'wallet', provider_payment_id = 'SEEDPAY-' || order_id WHERE id = $1`, adv.ID)
	exec(`SELECT shield.route_put('wallet', 'bkash', 'SEEDPAY-' || $1::text, $2)`, o.ID.String(), h.env.Tenant)
	exec(`SELECT shield.route_put('wallet', 'bkash', 'REALPAY-1', $1)`, h.env.Tenant)
	if n := q(`SELECT paid_count::int FROM shield.legacy_wallet_last_paid()`); n != 1 {
		t.Fatalf("legacy wallet paid count before migration 0042: %d", n)
	}
	sql, err := os.ReadFile("migrations/0042_seeded_advances_off_wallet_rail.sql")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := pgx.Connect(h.ctx, testkit.URL(h.env.DB))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(h.ctx)
	if err := pgx.BeginFunc(h.ctx, owner, func(tx pgx.Tx) error { _, err := tx.Exec(h.ctx, string(sql)); return err }); err != nil {
		t.Fatalf("migration 0042: %v", err)
	}
	if n := q(`SELECT count(*) FROM shield.advance_payments WHERE rail = 'wallet' OR provider_payment_id IS NOT NULL`); n != 0 {
		t.Fatalf("migration 0042 left %d seeded advances on the wallet rail", n)
	}
	if n := q(`SELECT paid_count::int FROM shield.legacy_wallet_last_paid()`); n != 0 {
		t.Fatalf("legacy wallet paid count after migration 0042: %d", n)
	}
	var fake, kept int
	if err := owner.QueryRow(h.ctx, `SELECT count(*) FILTER (WHERE ref LIKE 'SEEDPAY-%'), count(*) FILTER (WHERE ref = 'REALPAY-1')
		FROM shield.hook_routes WHERE kind = 'wallet'`).Scan(&fake, &kept); err != nil {
		t.Fatal(err)
	}
	if fake != 0 || kept != 1 {
		t.Fatalf("wallet routes after migration 0042: %d fake, %d real", fake, kept)
	}
}
