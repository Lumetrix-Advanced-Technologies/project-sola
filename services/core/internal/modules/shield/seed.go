package shield

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Demo data for "Dhaka Threads Ltd." (`owletly seed`, idempotent).
//
//   - Network history (other, anonymous merchants) for crm's demo contacts (crm.md §4.1: phone of
//     contact NN = "+880" + operator cycling 17/18/19/15/16/13 + "115000" + NN), consistent with the
//     sales seed: the four risk:high contacts (6, 10, 16, 34) were refused elsewhere too, regular
//     customers delivered elsewhere, contact 40 (prank orders) carries verified blacklist reports from
//     two merchants. Rows go through the SECURITY DEFINER functions (idempotent order keys / ids).
//   - For every order sales seeded for those contacts (Contacts.FindByPhone → Orders.ListOrdersByContact):
//     an SRS-2 assessment computed as of the order's confirmation (prior local history, network, courier
//     simulator), the verification record matching the order's status, voice calls / advance payments,
//     courier parcels (simulator-trackable codes so the worker keeps them moving), merchant-local outcomes.
//     pending_verification orders are left to the live flow (shield__assess_order).
//   - One verified blacklist report by Dhaka Threads itself, merchant_name and auto-dispatch for the demo.
//
// Every id is a UUIDv5 of the tenant + order (+ kind): a re-run skips orders that already have a
// verification.

var seedNS = uuid.MustParse("5e1d5eed-0000-5000-8000-0000005e1d00")

func seedID(tenantID uuid.UUID, parts ...any) uuid.UUID {
	return uuid.NewSHA1(seedNS, []byte(fmt.Sprint(append([]any{tenantID.String()}, parts...)...)))
}

// seedPhone is crm's coordination phone of demo contact n (crm.md §4.1).
func seedPhone(n int) string {
	ops := []string{"17", "18", "19", "15", "16", "13"}
	return fmt.Sprintf("+880%s115000%02d", ops[(n-1)%len(ops)], n)
}

var (
	seedRisky   = []int{6, 10, 16, 34}
	seedRegular = []int{1, 2, 3, 4, 5, 7, 8, 9, 11, 12, 13, 14, 15, 17, 18, 19, 20, 31, 32, 33, 35}
	seedPrank   = 40
)

// seedMerchant is an anonymous other merchant of the demo network.
func seedMerchant(pepper string, n int) string {
	return contributorKey(pepper, uuid.NewSHA1(seedNS, []byte(fmt.Sprintf("network-merchant-%d", n))))
}

// Seed implements module.Seeder.
func (m *Module) Seed(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	s := m.svc
	if s == nil {
		s = newService(d)
	}
	ctx = audit.WithActor(ctx, audit.System("seed"))
	if err := s.seedSettings(ctx, tenantID); err != nil {
		return err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	if err := s.seedNetwork(ctx, tenantID); err != nil {
		return fmt.Errorf("shield seed: network: %w", err)
	}
	contacts, okC := s.contacts()
	orders, errO := s.orders()
	if !okC || errO != nil {
		d.Log.Info("shield seed: crm or sales not available, seeded network history only")
		return nil
	}
	seeded := 0
	for _, n := range append(append([]int{}, seedRegular...), append(seedRisky, seedPrank)...) {
		c, err := contacts.FindByPhone(ctx, tenantID, seedPhone(n))
		if err != nil {
			continue // crm seed without this contact
		}
		list, err := orders.ListOrdersByContact(ctx, tenantID, c.ID, 100)
		if err != nil {
			return fmt.Errorf("shield seed: orders of contact %d: %w", n, err)
		}
		slices.SortFunc(list, func(a, b contracts.OrderSnapshot) int { return placedAt(a).Compare(placedAt(b)) })
		var dl, rl int
		for _, o := range list {
			done, err := s.seedOrder(ctx, tenantID, cfg, o, dl, rl)
			if err != nil {
				return fmt.Errorf("shield seed: order %s: %w", o.Number, err)
			}
			if done {
				seeded++
			}
			switch o.Status {
			case contracts.StatusDelivered:
				dl++
			case contracts.StatusRefused, contracts.StatusReturned:
				rl++
			}
		}
	}
	if err := s.seedOwnReport(ctx, tenantID, contacts, orders); err != nil {
		return err
	}
	d.Log.Info("shield seed: done", "orders", seeded)
	return nil
}

func placedAt(o contracts.OrderSnapshot) time.Time {
	if o.ConfirmedAt != nil {
		return o.ConfirmedAt.UTC()
	}
	return o.CreatedAt.UTC()
}

// seedSettings names the merchant for calls/messages and turns auto-dispatch on for the demo.
func (s *service) seedSettings(ctx context.Context, tenantID uuid.UUID) error {
	layer, err := s.d.Settings.Get(ctx, &tenantID, ModuleID)
	if err != nil {
		return err
	}
	if _, ok := layer["merchant_name"]; !ok {
		layer["merchant_name"] = "Dhaka Threads"
		layer["courier_history_cache_ttl_hours"] = 720 // demo: the seeded courier telemetry stays in effect for 30 days
		if _, err := s.d.Settings.Set(ctx, &tenantID, ModuleID, layer, "seed"); err != nil {
			return err
		}
		if err := s.d.Flags.Set(ctx, &tenantID, FlagAutoDispatch, true, "seed"); err != nil {
			return err
		}
	}
	return nil
}

// seedNetwork writes the other merchants' history for the demo phones (idempotent order keys).
func (s *service) seedNetwork(ctx context.Context, tenantID uuid.UUID) error {
	pepper := s.d.Config.PIIPepper
	now := s.now()
	day := 24 * time.Hour
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rec := func(n, merchant, i int, outcome string, ago time.Duration) error {
			h := s.phoneKey(seedPhone(n))
			key := hmacHex(pepper, fmt.Sprintf("seed-network:%d:%d:%d", n, merchant, i))
			_, err := s.st.netRecordOutcome(ctx, tx, seedID(uuid.Nil, "net", n, merchant, i), key, h, seedMerchant(pepper, merchant), outcome, now.Add(-ago))
			return err
		}
		for k, n := range seedRegular {
			for j := 0; j < 1+k%3; j++ { // deliveries at two other merchants
				if err := rec(n, 1+j%2, j, OutcomeDelivered, time.Duration(20+15*j+k)*day); err != nil {
					return err
				}
			}
			if k%7 == 3 { // the occasional refusal, long ago
				if err := rec(n, 3, 9, OutcomeRefused, time.Duration(300+k)*day); err != nil {
					return err
				}
			}
		}
		for k, n := range seedRisky {
			for j := 0; j < 3+k%2; j++ { // refusals at three other merchants
				if err := rec(n, 1+j%3, 10+j, OutcomeRefused, time.Duration(12+25*j+5*k)*day); err != nil {
					return err
				}
			}
			if err := rec(n, 2, 20, OutcomeDelivered, time.Duration(150+k)*day); err != nil {
				return err
			}
		}
		for j := 0; j < 4; j++ {
			if err := rec(seedPrank, 1+j%2, 30+j, OutcomeRefused, time.Duration(5+9*j)*day); err != nil {
				return err
			}
		}
		// velocity: contact 34 ordered at two other merchants in the last day
		for j := 0; j < 3; j++ {
			key := hmacHex(pepper, fmt.Sprintf("seed-network-order:34:%d", j))
			if _, err := s.st.netRecordOrder(ctx, tx, seedID(uuid.Nil, "netorder", j), key, s.phoneKey(seedPhone(34)),
				seedMerchant(pepper, 1+j%2), now.Add(-time.Duration(2+5*j)*time.Hour)); err != nil {
				return err
			}
		}
		// courier telemetry of the risky customers (consistent with their refusals; cached per tenant)
		tele := map[int][3][2]int{}
		for _, n := range seedRisky {
			tele[n] = [3][2]int{{2, 5}, {1, 3}, {0, 1}}
		}
		tele[seedPrank] = [3][2]int{{0, 4}, {0, 3}, {0, 2}}
		for n, per := range tele {
			for i, p := range courierProviders {
				if err := s.st.putHistory(ctx, tx, tenantID, seedID(tenantID, "courier", n, p), s.phoneKey(seedPhone(n)),
					cachedHistory{Provider: p, Delivered: per[i][0], Returned: per[i][1], FetchedAt: now}); err != nil {
					return err
				}
			}
		}
		// contact 40: verified reports from two merchants (evidence: their refusals above)
		for j := 1; j <= 2; j++ {
			if _, err := s.st.netBlacklistAdd(ctx, tx, seedID(uuid.Nil, "netreport", j), s.phoneKey(seedPhone(seedPrank)), seedMerchant(pepper, j),
				hmacHex(pepper, fmt.Sprintf("seed-network:%d:%d:%d", seedPrank, j, 30+j-1)), "fake_order", true, "evidence",
				now.Add(-time.Duration(3+j)*day), now.Add(300*day), true); err != nil {
				return err
			}
		}
		return nil
	})
}

// seedOrder records shield's side of one seeded order (false when it already exists or is left to the live flow).
func (s *service) seedOrder(ctx context.Context, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot, dl, rl int) (bool, error) {
	switch o.Status {
	case contracts.StatusDraft, contracts.StatusPendingVerification, "":
		return false, nil
	}
	e164, err := contracts.NormalizePhone(o.Customer.Phone)
	if err != nil {
		return false, nil
	}
	exists := false
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := s.st.verification(ctx, tx, o.ID, false)
		exists = err == nil
		return nil
	}); err != nil || exists {
		return false, err
	}
	phone := s.phoneKey(e164)
	placed := placedAt(o)
	// --- SRS-2 as of the confirmation
	in := ScoreInputs{Dl: dl, Rl: rl, AmountMinor: dueAtConfirmation(o), Currency: orDefault(o.Currency, "BDT"), Prepaid: o.IsPrepaid()}
	aq := AssessAddress(o.ShippingAddress, o.Notes, "")
	in.Q = aq.Q
	providers := map[string]any{}
	var cached map[string]cachedHistory
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		cached, err = s.st.cachedHistories(ctx, tx, s.phoneKey(e164))
		return err
	}); err != nil {
		return false, err
	}
	if s.d.Integr != nil && s.d.Integr.Simulated() {
		for _, p := range cfg.HistoryProviders() {
			if h, ok := cached[p]; ok {
				in.Dc += h.Delivered
				in.Rc += h.Returned
				providers[p] = map[string]any{"delivered": h.Delivered, "returned": h.Returned, "cached": true}
				continue
			}
			if prov, err := s.d.Integr.Courier(p, nil); err == nil {
				if h, err := prov.CustomerHistory(ctx, e164); err == nil {
					in.Dc += h.Delivered
					in.Rc += h.Returned
					providers[p] = map[string]any{"delivered": h.Delivered, "returned": h.Returned, "cached": false}
				}
			}
		}
	}
	var net networkSignals
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		net, err = s.st.netSignals(ctx, tx, signalQuery{PhoneHMAC: phone, Requester: contributorKey(s.d.Config.PIIPepper, tenantID),
			AsOf: placed, ExcludeOrder: orderKey(s.d.Config.PIIPepper, o.ID), Participation: true}, cfg)
		return err
	}); err != nil {
		return false, err
	}
	in.DnetW, in.RnetW, in.B, in.V = net.DnetW, net.RnetW, net.BTotal, net.VOther
	res := Score(in, cfg)
	a := Assessment{ID: seedID(tenantID, "assessment", o.ID), OrderID: o.ID, ContactID: o.ContactID, Trigger: "seed", ModelVersion: ModelVersion,
		Score: res.Score, Decision: res.Decision, DecisionBasis: res.DecisionBasis, Probability: res.Probability, Confidence: res.Confidence,
		Reasons: res.Reasons, AmountMinor: in.AmountMinor, Currency: in.Currency, SettingsHash: cfg.Hash(), CreatedAt: placed.Add(2 * time.Minute),
		phoneHMAC: phone, placedAt: placed, branchID: orderBranch(o)}
	if res.Decision == contracts.DecisionAdvanceFee {
		// a past order's paid may include the very advance this assessment asked for: its 0 is not known (DueUnknown)
		fee := AdvanceFeeMinor(cfg, o.Totals.Delivery.Minor, o.Totals.Total.Minor, dueOrUnknown(in.AmountMinor))
		a.AdvanceFeeMinor = &fee
	}
	snap := map[string]any{"as_of": placed, "phone_hmac": phone, "pepper_version": pepperVersion, "seeded": true,
		"network": map[string]any{"dnet_w": in.DnetW, "rnet_w": in.RnetW, "k_other_merchants": net.KOther, "suppressed": net.Suppressed, "participation": true},
		"courier": map[string]any{"dc": in.Dc, "rc": in.Rc, "providers": providers}, "local": map[string]any{"dl": dl, "rl": rl},
		"blacklist_reports": in.B, "velocity_24h": in.V,
		"order": map[string]any{"amount_minor": in.AmountMinor, "currency": in.Currency, "prepaid": in.Prepaid, "first_order": dl+rl == 0,
			"address_quality": aq.Q, "address_parser": aq.Parser, "channel": o.Channel, "total_minor": o.Totals.Total.Minor,
			"delivery_charge_minor": o.Totals.Delivery.Minor},
		"derived":       map[string]any{"D": res.D, "R": res.R, "alpha": res.Alpha, "beta": res.Beta, "base": res.Base, "raw": res.Raw, "new_customer": res.NewCustomer},
		"settings_hash": a.SettingsHash}
	if a.AdvanceFeeMinor != nil {
		snap["advance_fee"] = map[string]any{"amount_minor": *a.AdvanceFeeMinor, "currency": in.Currency, "mode": cfg.AdvanceFeeMode}
	}
	a.Inputs, _ = json.Marshal(snap)

	// the path the order actually took decides the verification record
	path := contracts.DecisionAutoApprove
	switch {
	case o.Status == contracts.StatusVoiceConfirming:
		path = contracts.DecisionVoiceConfirm
	case o.Status == contracts.StatusAdvanceRequired:
		path = contracts.DecisionAdvanceFee
	case res.Decision != contracts.DecisionAutoApprove && !in.Prepaid:
		path = res.Decision
	}
	if path == contracts.DecisionAdvanceFee && o.Status != contracts.StatusAdvanceRequired && o.Totals.Paid.Minor == 0 {
		path = contracts.DecisionVoiceConfirm // finished without an advance: the merchant confirmed by phone
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.insertAssessment(ctx, tx, tenantID, a); err != nil {
			return err
		}
		// A path the state machine reaches on its own (unanswered calls escalating to an advance fee)
		// needs no override; any other difference is told as a merchant decision with a plausible reason.
		if path != a.Decision && !seedEscalated(cfg, a.Decision, path) {
			if err := s.st.setOverride(ctx, tx, a.ID, "system:seed", string(path), seedOverrideReason(path), a.CreatedAt.Add(time.Minute)); err != nil {
				return err
			}
		}
		if err := s.publishSeedAssessment(ctx, tx, tenantID, a); err != nil {
			return err
		}
		return s.seedVerification(ctx, tx, tenantID, cfg, o, a, path, e164, phone)
	})
	return err == nil, err
}

// seedCallScript is the Bengali confirmation script of a seeded call (what the live flow stores from
// owletly-brain), so the console's script view shows real text instead of a placeholder.
func seedCallScript(cfg Settings, o contracts.OrderSnapshot) json.RawMessage {
	merchant := cfg.MerchantName
	if merchant == "" {
		merchant = "আমাদের দোকান"
	}
	turns := []string{
		fmt.Sprintf("আসসালামু আলাইকুম। %s থেকে একটি স্বয়ংক্রিয় কল। আপনার অর্ডার %s নিশ্চিত করার জন্য কল করছি।", merchant, o.Number),
		fmt.Sprintf("ডেলিভারির সময় আপনাকে %s পরিশোধ করতে হবে।", taka(dueAtConfirmation(o), o.Currency)),
		"অর্ডার নিশ্চিত করতে ১ চাপুন, বাতিল করতে ২ চাপুন, ঠিকানা বদলাতে ৩ চাপুন।",
	}
	b, _ := json.Marshal(map[string]any{"language": "bn", "turns": turns})
	return b
}

// seedEscalated: a voice confirmation that the live flow turns into an advance fee after
// voice_max_attempts unanswered calls (voice_exhausted_action = advance_fee).
func seedEscalated(cfg Settings, decision, path contracts.Decision) bool {
	return decision == contracts.DecisionVoiceConfirm && path == contracts.DecisionAdvanceFee && cfg.VoiceExhaustedAction == ActionAdvanceFee
}

// seedOverrideReason is the demo merchant's reason for choosing another treatment than shield's.
func seedOverrideReason(path contracts.Decision) string {
	switch path {
	case contracts.DecisionVoiceConfirm:
		return "Customer changed the delivery address in chat after ordering: confirm by phone before packing"
	case contracts.DecisionAdvanceFee:
		return "Customer wants delivery before a fixed date: collect the delivery charge first"
	}
	return "Known regular customer: approve without a call"
}

func (s *service) publishSeedAssessment(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a Assessment) error {
	rc := make([]reasonCode, len(a.Reasons))
	for i, r := range a.Reasons {
		rc[i] = reasonCode{Code: r.Code, Points: r.Points}
	}
	evt, err := events.New(tenantID, EvAssessmentCompleted, a.OrderID.String(), assessmentEvent{AssessmentID: a.ID, OrderID: a.OrderID,
		ContactID: a.ContactID, ModelVersion: a.ModelVersion, Score: a.Score, Decision: a.Decision, DecisionBasis: a.DecisionBasis,
		Probability: a.Probability, Confidence: a.Confidence, Reasons: rc, SettingsHash: a.SettingsHash, Trigger: a.Trigger,
		AdvanceFeeMinor: a.AdvanceFeeMinor, Currency: a.Currency})
	if err != nil {
		return err
	}
	evt.OccurredAt = a.CreatedAt
	return s.d.Bus.PublishTx(ctx, tx, evt)
}

// seedVerification writes the verification, calls, payments, parcel and outcome of one order.
func (s *service) seedVerification(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot, a Assessment,
	path contracts.Decision, e164, phone string) error {
	now := s.now()
	t0 := a.CreatedAt
	v := Verification{ID: seedID(tenantID, "verification", o.ID), OrderID: o.ID, ContactID: o.ContactID, AssessmentID: a.ID, Decision: path,
		State: StApproved, CreatedAt: t0, UpdatedAt: t0, branchID: orderBranch(o)}
	script := seedCallScript(cfg, o)
	call := func(attempt int, status, outcome string, at time.Time) VoiceCall {
		pid := fmt.Sprintf("SEEDCALL-%s-%d", o.ID, attempt)
		vc := VoiceCall{ID: seedID(tenantID, "call", o.ID, attempt), VerificationID: v.ID, OrderID: o.ID, Attempt: attempt, Provider: cfg.TelephonyProvider,
			ProviderCallID: &pid, Status: status, Script: script, StartedAt: &at, CreatedAt: at}
		if outcome != "" {
			vc.Outcome = &outcome
		}
		if callFinal(status) {
			end := at.Add(45 * time.Second)
			dur := 38
			vc.EndedAt, vc.DurationS = &end, &dur
			if status == CallConfirmed {
				d := "1"
				vc.DTMF = &d
			}
		}
		return vc
	}
	var calls []VoiceCall
	var payments []AdvancePayment
	terminalOrMoving := o.Status != contracts.StatusVoiceConfirming && o.Status != contracts.StatusAdvanceRequired
	switch {
	case path == contracts.DecisionVoiceConfirm && o.Status == contracts.StatusCancelled:
		calls = append(calls, call(1, CallDeclined, "declined", t0.Add(5*time.Minute)))
		v.VoiceAttempts, v.State = 1, StRejected
		why := "shield: customer cancelled on the confirmation call"
		out := "declined"
		v.OutcomeReason, v.LastVoiceResult = &why, &out
	case o.Status == contracts.StatusCancelled:
		v.State = StRejected
		why := "order cancelled"
		v.OutcomeReason = &why
	case path == contracts.DecisionVoiceConfirm && terminalOrMoving:
		calls = append(calls, call(1, CallConfirmed, "confirmed", t0.Add(5*time.Minute)))
		v.VoiceAttempts = 1
		why, out := "shield: customer confirmed on the voice call", "confirmed"
		v.OutcomeReason, v.LastVoiceResult = &why, &out
	case path == contracts.DecisionAdvanceFee && terminalOrMoving:
		paid := o.Totals.Paid.Minor
		at := t0.Add(40 * time.Minute)
		tail := strings.ToUpper(strings.ReplaceAll(o.ID.String(), "-", "")[20:])
		trx := "SEEDTRX" + tail
		// historical demo payment: on the payments rail with no payments attempt and no wallet id (BUG-0523: the old
		// fake wallet ids, SEEDPAY-…, sent refunds to a wallet that never saw them and kept the D-1098 legacy-wallet
		// removal from clearing). A refund answers refund_outside_owletly: the merchant refunds from its own wallet.
		payments = append(payments, AdvancePayment{ID: seedID(tenantID, "advance", o.ID, 1), VerificationID: v.ID, OrderID: o.ID, Attempt: 1,
			Rail: RailPayments, Provider: cfg.WalletProvider, AmountMinor: paid, Currency: orDefault(o.Currency, "BDT"), Mode: cfg.AdvanceFeeMode,
			Status: PayPaid, TrxID: &trx, PaidAmountMinor: &paid, ExpiresAt: t0.Add(time.Duration(cfg.AdvanceFeeTTLHours) * time.Hour), PaidAt: &at, CreatedAt: t0})
		v.AdvancePaidAt = &at
		why := "shield: advance fee paid"
		v.OutcomeReason = &why
	case o.Status == contracts.StatusVoiceConfirming:
		// one unanswered attempt; the worker places attempt 2 (simulator) shortly after the seed
		calls = append(calls, call(1, CallNoAnswer, "", now.Add(-20*time.Minute)))
		next := nextCallTime(cfg, now.Add(10*time.Minute))
		out := "no_answer"
		v.Decision, v.State, v.VoiceAttempts, v.NextAttemptAt, v.LastVoiceResult = contracts.DecisionVoiceConfirm, StRetryWait, 1, &next, &out
		tid := tenantID
		if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobVoiceCall, TenantID: &tid, RunAt: next,
			Payload: jobs.MustJSON(voiceJob{OrderID: o.ID, Attempt: 2}), UniqueKey: fmt.Sprintf("shield:voice:%s:%d", o.ID, 2)}); err != nil {
			return err
		}
	case o.Status == contracts.StatusAdvanceRequired:
		fee := AdvanceFeeMinor(cfg, o.Totals.Delivery.Minor, o.Totals.Total.Minor, dueOrUnknown(dueAtConfirmation(o)))
		if a.AdvanceFeeMinor != nil {
			fee = *a.AdvanceFeeMinor
		}
		exp := now.Add(time.Duration(cfg.AdvanceFeeTTLHours) * time.Hour)
		requested := now.Add(-time.Hour)
		if seedEscalated(cfg, a.Decision, path) {
			// the escalation happened when sales moved the order to advance_required (its updated_at), after
			// the unanswered calls; the calls must not appear after the request they led to
			if esc := o.UpdatedAt; esc.After(t0) && esc.Before(requested) {
				requested = esc
			}
		}
		// an open advance is collected through online payments (ADR-0021 step 4): the shopper picks the provider
		// (Bangladesh: bKash) on the payment page, which opens the payments attempt
		p := AdvancePayment{ID: seedID(tenantID, "advance", o.ID, 1), VerificationID: v.ID, OrderID: o.ID, Attempt: 1, Rail: RailPayments,
			AmountMinor: fee, Currency: orDefault(o.Currency, "BDT"), Mode: cfg.AdvanceFeeMode, Status: PayInitiated, ExpiresAt: exp, CreatedAt: requested}
		v.Decision, v.State, v.AdvanceDueAt = contracts.DecisionAdvanceFee, StAwaitingPayment, &exp
		if seedEscalated(cfg, a.Decision, path) {
			// voice_max_attempts unanswered calls, voice_retry_interval_minutes apart, then the advance request
			n, gap := max(cfg.VoiceMaxAttempts, 1), time.Duration(cfg.VoiceRetryIntervalMinutes)*time.Minute
			if span := requested.Sub(t0); span < time.Duration(n)*gap+5*time.Minute {
				gap = span / time.Duration(n+1) // a short assessment → request window: spread the calls evenly inside it
			}
			for i := 1; i <= n; i++ {
				at := requested.Add(-2*time.Minute - time.Duration(n-i)*gap)
				if !at.After(t0) {
					at = t0.Add(time.Duration(i) * gap)
				}
				calls = append(calls, call(i, CallNoAnswer, "", at))
			}
			v.UpdatedAt = requested
			out := "no_answer"
			v.VoiceAttempts, v.LastVoiceResult = n, &out
		}
		url, jti := s.issueLink(ctx, tx, tenantID, cfg, o, p)
		p.LinkURL, p.LinkJTI = &url, jti
		payments = append(payments, p)
		tid := tenantID
		for _, j := range []jobs.Job{
			{Kind: JobAdvanceExpire, TenantID: &tid, RunAt: exp, Payload: jobs.MustJSON(advanceJob{OrderID: o.ID}), UniqueKey: fmt.Sprintf("shield:advexp:%s:%d", o.ID, exp.Unix())},
			{Kind: JobAdvanceRemind, TenantID: &tid, RunAt: now.Add(time.Duration(cfg.AdvanceFeeReminderHours) * time.Hour), Payload: jobs.MustJSON(advanceJob{OrderID: o.ID}), UniqueKey: "shield:advrem:" + o.ID.String()},
		} {
			if _, err := s.d.Jobs.EnqueueTx(ctx, tx, j); err != nil {
				return err
			}
		}
	}
	if v.State == StApproved && v.OutcomeReason == nil {
		why := "shield: auto-approved (" + decisionNote(a) + ")"
		v.OutcomeReason = &why
	}
	if err := s.st.insertVerification(ctx, tx, tenantID, v); err != nil {
		return err
	}
	for _, c := range calls {
		if err := s.st.insertCall(ctx, tx, tenantID, c); err != nil {
			return err
		}
	}
	for _, p := range payments {
		if err := s.st.insertAdvance(ctx, tx, tenantID, p); err != nil {
			return err
		}
		if p.Status == PayPaid {
			if _, err := tx.Exec(ctx, `UPDATE shield.advance_payments SET status='paid', trx_id=$2, paid_amount_minor=$3, paid_at=$4 WHERE id=$1`,
				p.ID, p.TrxID, p.PaidAmountMinor, p.PaidAt); err != nil {
				return err
			}
		}
		if p.ProviderPaymentID != nil {
			if err := s.st.routePut(ctx, tx, "wallet", p.Provider, *p.ProviderPaymentID, tenantID); err != nil {
				return err
			}
		}
		if p.Status == PayInitiated {
			if _, err := tx.Exec(ctx, `UPDATE shield.advance_payments SET provider_payment_id=$2, payment_url=$3, link_url=$4, link_jti=$5 WHERE id=$1`,
				p.ID, p.ProviderPaymentID, p.PaymentURL, p.LinkURL, p.LinkJTI); err != nil {
				return err
			}
		}
	}
	return s.seedParcel(ctx, tx, tenantID, cfg, o, e164, phone)
}

// seedParcel writes the courier parcel and the local/network outcome of a dispatched or finished order.
func (s *service) seedParcel(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o contracts.OrderSnapshot, e164, phone string) error {
	switch o.Status {
	case contracts.StatusDispatched, contracts.StatusDelivered, contracts.StatusRefused, contracts.StatusReturned:
	default:
		return nil
	}
	name := orDefault(o.Courier, cfg.DefaultCourier)
	if !contains(courierProviders, name) {
		name = cfg.DefaultCourier
	}
	booked := placedAt(o).Add(2 * time.Hour)
	end := o.UpdatedAt.UTC()
	if o.Status == contracts.StatusDispatched {
		booked = o.UpdatedAt.UTC()
	}
	ref := merchantRef(o, 1)
	tracking := courier.SimTrackingID(name, ref, e164, o.ShippingAddress.District, booked)
	simulated := s.d.Integr != nil && s.d.Integr.Simulated()
	if !simulated && o.TrackingID != "" {
		tracking = o.TrackingID
	}
	fee := int64(12000)
	if strings.EqualFold(o.ShippingAddress.District, "dhaka") {
		fee = 6000
	}
	sh := Shipment{ID: seedID(tenantID, "shipment", o.ID), OrderID: o.ID, Attempt: 1, Courier: name, MerchantRef: ref, TrackingCode: &tracking,
		Status: ShipInTransit, CODAmountMinor: dueAtConfirmation(o), DeliveryFeeMinor: fee, ReturnFeeMinor: fee, Currency: orDefault(o.Currency, "BDT"),
		Source: "seed", BookedAt: booked, CreatedAt: booked, UpdatedAt: end,
		Events: []ShipmentEvent{{Status: ShipBooked, CourierStatus: courier.StatusPending, At: booked, Source: "seed"},
			{Status: ShipInTransit, CourierStatus: courier.StatusPickedUp, At: booked.Add(2 * time.Hour), Source: "seed"}}}
	if o.TrackingID != "" && o.TrackingID != tracking {
		sh.ConsignmentID = &o.TrackingID
	}
	picked := booked.Add(2 * time.Hour)
	sh.PickedUpAt = &picked
	outcome := ""
	switch o.Status {
	case contracts.StatusDelivered:
		sh.Status, sh.DeliveredAt = ShipDelivered, &end
		c := sh.CODAmountMinor
		sh.CODCollectedMinor = &c
		sh.Events = append(sh.Events, ShipmentEvent{Status: ShipDelivered, CourierStatus: courier.StatusDelivered, At: end, Source: "seed", Note: "delivered, COD collected"})
		outcome = OutcomeDelivered
	case contracts.StatusRefused, contracts.StatusReturned:
		sh.Status, sh.ReturnedAt = ShipReturned, &end
		reason := courier.ReasonRefused
		outcome = OutcomeRefused
		if o.Status == contracts.StatusReturned {
			reason, outcome = courier.ReasonUndeliverable, OutcomeReturned
		}
		sh.ReturnReason = &reason
		sh.Events = append(sh.Events, ShipmentEvent{Status: ShipReturned, CourierStatus: courier.StatusReturned, At: end, Source: "seed", Note: reason})
	}
	cs := sh.Events[len(sh.Events)-1].CourierStatus
	sh.CourierStatus = &cs
	if err := s.st.insertShipment(ctx, tx, tenantID, sh); err != nil {
		return err
	}
	if err := s.st.updateShipment(ctx, tx, &sh, end); err != nil { // terminal timestamps, return reason
		return err
	}
	if err := s.st.routePut(ctx, tx, "courier", name, tracking, tenantID); err != nil { // courier ids only, never the merchant ref
		return err
	}
	if outcome != "" {
		if _, err := s.st.insertLocalOutcome(ctx, tx, tenantID, seedID(tenantID, "outcome", o.ID), o.ID, o.ContactID, phone, outcome, end, "seed", s.now()); err != nil {
			return err
		}
		origin := networkOrigin(o)
		// a seeded order's shopper saw no fraud-check notice: it stays merchant-local (D-1686)
		share, err := s.st.putOrigin(ctx, tx, tenantID, o.ID, origin, "", networkEligible(origin, "", cfg), "seed", s.now())
		if err != nil {
			return err
		}
		if !o.IsPrepaid() && share { // P2v: a platform channel's order stays merchant-local
			if _, err := s.st.netRecordOutcome(ctx, tx, seedID(tenantID, "netoutcome", o.ID), orderKey(s.d.Config.PIIPepper, o.ID), phone,
				contributorKey(s.d.Config.PIIPepper, tenantID), outcome, end); err != nil {
				return err
			}
		}
		return nil
	}
	// still moving: align sales' tracking with the parcel and let the worker poll it
	if simulated && o.TrackingID != tracking {
		if op, err := s.orders(); err == nil {
			if err := op.AttachTracking(db.WithTx(ctx, tx), tenantID, o.ID, name, tracking); err != nil {
				s.d.Log.Warn("shield seed: tracking not aligned", "order", o.Number, "err", err)
			}
		}
	}
	if simulated {
		return s.scheduleTrack(ctx, tx, tenantID, cfg, sh.ID, s.now().Add(-time.Duration(cfg.TrackingPollMinutes-1)*time.Minute))
	}
	return nil
}

// seedOwnReport: Dhaka Threads reported one of its risky customers (verified by the refusal).
func (s *service) seedOwnReport(ctx context.Context, tenantID uuid.UUID, contacts contracts.Contacts, orders contracts.Orders) error {
	c, err := contacts.FindByPhone(ctx, tenantID, seedPhone(16))
	if err != nil {
		return nil
	}
	list, err := orders.ListOrdersByContact(ctx, tenantID, c.ID, 100)
	if err != nil {
		return err
	}
	for _, o := range list {
		if o.Status != contracts.StatusRefused {
			continue
		}
		cid := c.ID
		oid := o.ID
		_, err := s.report(ctx, tenantID, ReportInput{OrderID: &oid, ContactID: &cid, ReasonCode: "refused_delivery",
			Note: "Refused at the door twice, phone switched off afterwards"})
		return err
	}
	return nil
}

// dueAtConfirmation is what the courier was to collect when a (historical) order was confirmed: total − paid. The
// snapshot's Totals.Due is 0 once an order is delivered, refused, returned or cancelled (sales, 2026-12-01), so the
// seed, which rebuilds assessments and parcels of past orders, must not read it.
func dueAtConfirmation(o contracts.OrderSnapshot) int64 {
	return max(o.Totals.Total.Minor-o.Totals.Paid.Minor, 0)
}
