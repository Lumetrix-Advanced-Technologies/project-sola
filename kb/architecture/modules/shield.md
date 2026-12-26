# shield — owlERP · Shield module

> Status: Living · Owner: Shield team · Created 2026-11-20 · Last reviewed 2026-12-26 (the shopper fraud-check notice, §10.2; voice off by default and the manual call queue, §3.2; Owletly's voice gateway, §3.3; the call's Bangla voice, §3.4)
> Manifest: `services/core/internal/modules/shield/module.go` · Version: 0.4.0 · Tier: suite

## 1. Purpose

owlERP Shield protects cash-on-delivery merchants from refused parcels. It scores every order that sales moves to
`pending_verification` with **Shield Risk Score v2** ([fraud-scoring.md](../fraud-scoring.md), binding), then
drives the verification state machine of fraud-scoring §10: auto-approve, a Bengali voice confirmation call, or an
advance fee collected **through the payments integration** (`contracts.Payments`, ADR-0021 step 4, since 2026-12-02:
bKash in Bangladesh, into the merchant's own account). Approved orders are booked with Steadfast, Pathao or RedX and
tracked to delivery or return; outcomes feed the merchant-local history and (opt-in, pseudonymous) the Owletly network.
It provides `contracts.Risk` and owns the `courier`, `wallet` (**deprecated**: only advance attempts created before
2026-12-02 still finish on it) and `telephony` integration kinds.

Out of scope: the order lifecycle itself (sales owns statuses; shield moves them only through `contracts.Orders`),
customer messaging channels (closer, through `contracts.Messenger`), the advance-fee landing page (checkout renders
it; shield serves the payment step), accounting (books consumes shield's money events).

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `shield` / `erp` / `owlERP · Shield` |
| Colour | `#2563EB` |
| DependsOn | `sales` (orders to verify and move), `crm` (contacts for reports / seed). closer (`Messenger`) and checkout (`Links`) are resolved lazily — shield works without them. |
| Permissions | `shield.read` (every role via `*.read`), `shield.override` (approve/cancel/change treatment, refunds), `shield.verification.manage` (retry calls, mark a call staff made, re-assess), `shield.dispatch.manage` (book/cancel parcels, payouts — warehouse role via the `shield.dispatch.*` grant, which expands to `shield.dispatch.manage`; `/v1/identity/me` lists it with the viewer's `shield.read`), `shield.blacklist.manage` (report/withdraw), `shield.settings.manage` (tenant settings & credentials). Admin and owner hold all. |
| Settings | All SRS-2 keys of fraud-scoring §4 with their binding defaults (the srs-2.1 `device_reuse_*` and the calibration keys since 2026-12-25), plus operational keys (§8). |
| Flags | `shield.voice_enabled` (**off** since 2026-12-25 until a SIP trunk is contracted, D-1683: voice decisions wait in the manual call queue, §3.2), `shield.advance_fee_enabled` (on), `shield.network_sharing` (on; contributes only orders taken under the recorded shopper notice, and graduation switches it off unless that notice is recorded, §10.2), `shield.auto_dispatch` (off; the demo seed turns it on for Dhaka Threads), `shield.device_reuse` (off; on scores `srs-2.1` with `DEVICE_REUSE`, §10.3) |
| Actions | `shield.reassess_order`, `shield.override_decision` (dangerous), `shield.simulate_score`, `shield.flush_courier_cache`, `shield.backfill_network_from_orders` (dangerous), `shield.verify_blacklist_report`, `shield.reject_blacklist_report` (tenant); `shield.purge_network` (dangerous), `shield.erase_network_phone` (dangerous), `shield.migrate_advance_payments` (dangerous; `dry_run` default true; one-off, §3.1), `shield.withdraw_platform_contributions` (dangerous; P2v, §10.1), `shield.calibration_snapshot {tenant_id?}` (calibration now, §10.3) (global); `shield.expire_advances {order_id?, as_of?}` (tenant; applies `advance_fee_expired_action` now to unpaid advances past their deadline — what the job `shield.advance_expire` does; `as_of` is a dev/test time lever refused in production, used by the E2E suite; 2026-12-02) |
| Publishes | `shield.assessment.completed`, `shield.voice_call.scheduled`, `shield.voice_call.completed`, `shield.verification.review_requested`, `shield.verification.overridden`, `shield.advance_fee.requested`, `shield.advance_fee.paid`, `shield.advance_fee.expired`, `shield.advance_fee.refunded`, `shield.advance_fee.refund_due` (additive 2026-12-02), `shield.advance_fee.refund_overdue` (additive 2026-12-02), `shield.dispatch_sla.breached`, `shield.parcel.booked`, `shield.parcel.status_changed`, `shield.parcel.delivered` (additive), `shield.parcel.returned`, `shield.parcel.settled`, `shield.blacklist.reported`, `shield.blacklist.verified`, `shield.blacklist.rejected`, `shield.blacklist.withdrawn`, `shield.calibration.snapshot_computed` (2026-12-25, §10.3) (→ [event catalog](../event-catalog.md) §3.8) |
| Consumes | `sales.order.pending_verification` → `shield__assess_order`; `sales.order.amended` → `shield__reassess_amended`; `sales.order.ready_for_dispatch` → `shield__book_parcel`; `sales.order.delivered\|refused\|returned` → `shield__record_outcome`; `sales.order.cancelled` → `shield__close_verification` (and the advance refund, §3.1); `crm.contact.merged` → `shield__repoint_contact`; `crm.contact.archived` → `shield__erase_contact`; `payments.payment.{captured,failed,expired,cancelled,refunded}` → `shield__advance_payment_result` (attempts shield created only); `ops.setting.updated` (shield's settings, a not-ready cap key changed) → `shield__advance_recheck_settings` (BUG-1014) |
| Integrations | `courier.steadfast`, `courier.pathao`, `courier.redx`, `wallet.bkash`, `wallet.nagad` (**deprecated**, in-flight advances only), `telephony.gateway` (simulators in dev/test); advance fees go through `contracts.Payments` (payments module: `payment.bkash`, `payment.nagad` off by default) |
| Metrics | `shield_assessments_total{decision,basis}`, `shield_score`, `shield_assess_duration_seconds`, `shield_courier_history_errors_total{provider}`, `shield_voice_calls_total{outcome}`, `shield_advance_fee_total{state}`, `shield_parcels_total{status}`, `shield_webhooks_total{kind,result}` |

## 3. Domain model

**Scoring** (`scoring.go`) is the pure function `Score(ScoreInputs, Settings)` of fraud-scoring §5: Beta-Binomial
base rate over network (recency-weighted, k-threshold), courier and merchant-local (×1.5) evidence; reason-coded
adjustments in fixed order; prepaid short-circuit → score bands → new-customer policy floor → blacklist hard rule.
`AdvanceFeeMinor` is §11 in integer arithmetic. Input gathering (`service.evaluate`): courier `CustomerHistory`
in parallel with per-provider timeout and a per-tenant cache; `bd-v1` address parser (`address.go`, owletly-brain
district fallback); local counts, own velocity and `shield.net_signals()` in one read transaction.

**Verification** (one row per order, `shield.verifications`):

```mermaid
stateDiagram-v2
    [*] --> assessing: sales.order.pending_verification
    assessing --> approved: auto_approve
    assessing --> voice_pending: voice_confirm (order voice_confirming)
    assessing --> advance_pending: advance_fee (order advance_required)
    voice_pending --> calling: job shield.voice_call (outside quiet hours)
    calling --> approved: confirmed (or corrected address)
    calling --> rejected: declined
    calling --> retry_wait: no answer / busy / failed / unclear
    retry_wait --> calling: after voice_retry_interval_minutes
    calling --> advance_pending: exhausted, voice_exhausted_action advance_fee
    calling --> manual_review: exhausted, manual_review
    calling --> rejected: exhausted, cancel
    advance_pending --> awaiting_payment: job shield.advance_request (a payments provider is ready, link, message)
    advance_pending --> manual_review: no payments provider ready
    advance_pending --> manual_review: nothing left to collect (paid in full meanwhile, BUG-0198)
    awaiting_payment --> paid: payments.payment.captured (verified by payments)
    awaiting_payment --> manual_review: expired, advance_fee_expired_action manual_review
    awaiting_payment --> rejected: expired, cancel
    paid --> approved: order ready_for_dispatch, dispatch SLA timer
    manual_review --> approved: override
    manual_review --> rejected: override
    approved --> [*]
    rejected --> [*]
```

**Shipments** (`shield.shipments`, one active per order): `booked → in_transit → delivered | returned`, or
`booked → cancelled` (before pickup only). Statuses never move backwards (stale webhooks are ignored). The order
follows: `dispatched` at booking (`dispatch_on = booking`) or at pickup; `delivered`; `refused` (courier reason
refused, default) or `returned` (undeliverable).

**A booking whose outcome is unknown** (BUG-1565, `dispatch_unknown.go`): when the courier's answer to a booking is lost
after the request may have reached it (`courier.BookingUnknown`: a transport error once sent, a 5xx, a 2xx that cannot
be read; not a refused connection, a 429 or Pathao's token grant), the parcel may be booked. The booking is recorded as
a shipment that holds the order's place: `booked`, no tracking code, courier status `booking_unknown`, needs attention,
audit `shield.parcel.booking_unknown`; the order is not moved and nothing is published. It is never booked again under
another ref. It is settled by the courier's lookup by merchant ref (`courier.ParcelFinder`: the simulator; Steadfast's
`status_by_invoice`), which a `shield.book_parcel` job runs a minute later (queued only for a courier with a lookup) and
every booking of the order runs again: the parcel found becomes the shipment's (tracking code, the order dispatched,
`shield.parcel.booked`, the COD it was booked with), or the order is booked under the same ref, for the COD due now,
when the courier has none; a booking under the ref that fails is looked up once more (a concurrent settlement may have
booked the ref first, which Steadfast then refuses, or the courier booked it before its answer was lost). The settling
write locks the shipment's row, so overlapping settlements (the settle job, the auto-dispatch job's retries, a booking
by hand) settle it once; one that finds the row settled with another parcel, or cancelled by an operator meanwhile,
writes nothing and cancels its parcel at the courier. A settlement whose write fails keeps its parcel only while a
settlement follows (`settlementFollows`): the booking is still unknown and the order is not cancelled, so the next
settlement finds the parcel again. A cancelled order's booking is settled by nobody (its cancel may have asked the
courier before the parcel existed), so that parcel is cancelled at the courier, as it is when the row cannot be read.
**A parcel taken back that the courier will not cancel** (Steadfast and Pathao have no cancel API, or the courier
refuses) collects its COD unless an operator cancels it in the courier's panel, so it is never only logged
(`noteLiveParcel`): the booking goes to the `needs_attention` queue with a note naming the parcel and its ref, and the
audit log records `shield.parcel.not_cancelled` (courier, tracking code, merchant ref, the courier's error). A booking
still unknown records that parcel as its own (tracking code), so it is no longer unknown and a cancel of it neither
clears its attention nor misses the parcel; a booking cancelled or settled with another parcel keeps its own and its
note; a new booking whose write failed has no row, so the audit row is filed under the order (`sales.order`). A parcel
the lookup finds cancelled at the courier is never recorded as booked: an operator settles the booking. The settle job
(`bookJob.settles`) settles that booking only: once it is settled or cancelled the job books nothing, and it settles
with the booking's own courier. A courier the merchant has disabled since is never asked, nor its adapter resolved (its
credentials may be gone), whether the settle job or a booking by hand settles it; the shipment's events say so.
`POST /v1/shield/shipments` on an unknown booking answers `201` with the shipment as it now stands: settled (tracking
code), still unknown (an operator settles it), or `cancelled` when an operator cancelled it while this booking settled it;
after a `cancelled` answer the order is booked again. A shipment's cancel (`cancelShipment`) that finds, under the row
lock, a tracking code it did not read (a settlement recorded the parcel meanwhile) starts again, so the parcel is
cancelled at the courier too; where the courier cannot cancel it, the cancelled shipment keeps its tracking code and
stays in the attention queue with the same note (the operator never saw that parcel). An ordinary cancel of a Steadfast
or Pathao parcel the operator saw still cancels it here only (cancel it in the courier's panel). Where the lookup cannot
tell (Pathao and RedX have none, so their unknown bookings wait for an operator; Steadfast's answers the status but not
the tracking code; the courier is disabled), an operator settles it, and the shipment's events say why, once: having
checked the courier's panel (and cancelled a parcel found there), the operator cancels the shipment
(`POST /v1/shield/shipments/{id}/cancel`, which also takes it out of the `needs_attention` queue), and the order is
booked again under the next ref. **An order cancelled** while its booking is unknown (`sales.order.cancelled`,
`closeUnknownBooking`) is closed by the same lookup: no parcel, and the shipment is cancelled; a parcel with its
tracking id, and it is cancelled at the courier, then the shipment. Otherwise (no lookup, the lookup down, a parcel
without its tracking id or one the courier will not cancel) the shipment stays booked and in the attention queue, with a
note saying what the operator cancels (`dispatch_unknown_integration_test.go`). The shipment stats count an unknown
booking as `booked`: it holds the order's place and its parcel may exist.

**COD amount** (`codDue`, at booking): total − the allocated advance (net of refunds) − the order's other payments.
It starts from sales' `due` (total − paid) and corrects what sales may not know yet: its `paid` may lag behind the
advance (never more than total − allocated advance), and an unallocated (late / duplicate / mismatching) advance that
shield holds to refund is money owed back to the shopper. Since BUG-1009 (2026-12-18) sales leaves such money out of
`paid` / `due` once it has seen the hold (`shield.advance_fee.paid` with `unallocated`) and reports it in the snapshot
as `Totals.Held`; only the part sales has not left out yet (shield's held − `Totals.Held`) is taken back out of `paid`,
at most what `paid` holds beyond the allocated advance (BUG-0199's mitigation, for the seconds before sales sees the
hold). Once sales has seen the hold the amount is exact, also with other payments and when shield refunds the held
money before sales records the refund.

One seconds-long window remains: while sales has seen the hold but not yet the capture (or neither), COD can be too
*high* by at most the order's other payments.

* **Ledger at delivery.** At the parcel's delivery shield moves the order through `contracts.OrderDelivery.MarkDelivered`
  with what the courier collected (the parcel's `cod_collected_minor`; the booked COD when the courier reports none),
  so sales' `cod_collected_minor` and books' COD collection (Dr courier receivable / Cr AR, at most the invoice's due)
  are the amount `shield.parcel.settled` later credits: the courier receivable nets to zero, also in the window above
  and for a partial collection, whose rest stays on the invoice (BUG-1010, 2026-12-18; before, sales recorded its own
  due, total − `paid_minor`). Without the port (sales absent) the plain transition is used. A courier collecting more
  than the invoice's due (a payment recorded after the parcel was booked) still leaves the excess on the receivable.

Invariants and their tests:

| Invariant | Test |
|---|---|
| Every row of fraud-scoring §7 (T01–T33) reproduces exactly (p/confidence ±1e-4) | `TestSRS2Vectors` |
| §5 invariants (range, prepaid, hard rule, monotonic in b/v/D, R same-side + bounded cross-boundary drop) | `TestSRS2Invariants` (5 000 random cases) |
| §11 advance-fee table, total, amount-due and cap rules; never more than the amount still due, nothing asked of an order paid in full (BUG-0198) | `TestAdvanceFeeTable`, `TestAdvanceFeeNeverExceedsAmountDue` |
| Recency weights of §3.1 (incl. 730 d = 0.0601) | `TestRecencyWeights`; SQL reproduces T21/T22 in `TestNetworkSignalsPrivacyAndBlacklist` |
| Shield never cancels on its own initiative by default (D-046) | `TestAdvanceFeeFlow` (expiry → manual_review; cancel only when opted in) |
| A payment is accepted only after server-side verification; a late/duplicate payment is never dropped | `TestAdvanceFeeFlow` (callback → execute; unallocated late payment; duplicate callback/IPN) |
| One allocated paid advance per order | partial unique index `advance_payments_one_paid` |
| New advance fees go through `contracts.Payments` (never the wallet kind); a decline / attempt expiry only closes that attempt | `TestAdvanceFeeThroughPaymentsDecisionPaths`, `TestAdvanceThroughPaymentsDeclineRetryAndExpiry` |
| Books (and sales) record an advance fee once, whatever is redelivered | `TestAdvanceFeeIsPostedExactlyOnce` (real modules, both events redelivered twice) |
| A cancelled order's advance is refunded in full to the original payment, within the country's deadline | `TestAdvanceRefundsOnCancellation`, `TestAdvanceFeeIsPostedExactlyOnce` |
| A refund to make by hand (automatic off or refused) and an overdue refund reach the owners, once per advance and deadline (BUG-0503) | `TestAdvanceRefundAlertsReachTheOwners` (with the real notify), notify's `TestShieldRefundAlertsOncePerDeadline` |
| A refund payments answered as pending is followed: a later failure, or a refund handed to the merchant, reaches the owners at once; a success says nothing (BUG-0503 review) | `TestPendingAdvanceRefundIsFollowed` (real payments + notify) |
| A full refund stops the refund clock on the legacy wallet kind too (no false "Refund overdue" in the console) | `TestLegacyWalletRefundStopsTheRefundClock`; console `advance.test.tsx` |
| A second (late / duplicate) payment is kept and owed back, never dropped | `TestAdvanceSecondPaymentIsKeptAndOwedBack` |
| COD = total − allocated advance − other payments; a held (unallocated) advance does not lower it (BUG-0199; exact once sales has seen the hold and reports it as `Totals.Held`, BUG-1009; the window in §3 "COD amount") | `TestCODDue`, `TestCODIgnoresAHeldDuplicateAdvance`, `TestCODAfterReinstatingALateAdvanceSalesCounted` |
| Reinstating a late advance announces it (`shield.advance_fee.allocated`), so sales and books stop holding it (BUG-1009) | `TestAdvanceAllocatedIsPublished` |
| In-flight wallet advances finish on the legacy path; the one-off action moves stragglers | `TestAdvanceFeeThroughPaymentsIsolationAndMigration` |
| Bangladesh's advance-fee rules apply only to BD workspaces (country-locked) | `TestAdvanceFeeRulesAreCountryLocked`, `TestAdvanceRulesAreCountryLocked` |
| An order with a pre-order line is not ready to ship: its advance is at most 10 % of the goods value, a prepayment of it goes to review (BUG-0502) | `TestAdvanceIsCappedForPreOrders`, `TestAdvanceRulesAreCountryLocked` |
| The order records what the courier collected at delivery (the parcel's COD), so the courier receivable nets to zero at settlement (BUG-1010) | `TestDeliveredCODComesFromTheParcel`; sales `TestMarkDeliveredRecordsTheCourierCollection`; books `TestCODCollectedByTheCourierNetsTheReceivable` |
| An open advance never asks more than the order still owes (nor the not-ready cap): the pay page, the request and the reminder re-check it and replace it, or send the order to review when nothing is left; the shopper's own capture (on the current attempt or one they switched away from) is never taken for a payment made meanwhile (BUG-1011) | `TestOpenAdvanceIsRecappedWhenTheOrderIsPaidMeanwhile`, `TestCaptureOnASwitchedAwayAttemptIsNotPaidMeanwhile` |
| With checkout, the replacement's link (issued with the recap) supersedes the link the shopper holds: the pay call's 409 names it (`payment_url`) and the page goes there; the request job messages that same link; a pay click holding the advance as read before a concurrent recap gets the same answer and never resumes the replaced advance's attempt (BUG-1011) | `TestRecappedAdvanceSendsThePayerToItsNewLink` |
| An amendment (`sales.order.amended`: a pre-order line swapped in, a lower total) re-checks the open advance against the amended order (re-assessment, also `POST …/reassess`): one asking more than the not-ready cap or the due is replaced, a prepayment above the cap goes to review. An amendment is re-assessed when its `changed` names the address, the lines, the discount, the delivery charge, the delivery method (ship / pickup), the total (a channel's total-only reduction of an import) or a recalculation, when `total_before_minor` ≠ `total_after_minor`, or when it has no `changed` list. Tightening the cap in the settings (`advance_fee_goods_ready_to_ship` off, a lower `advance_fee_cap_percent_not_ready`) re-checks every open advance (job `shield.advance_recheck`): from `PUT /settings`, and from the ops console (`ops.setting.updated` naming a cap key: the workspace's layer re-checks its advances, the global layer those of every workspace holding one, `open_advance_tenants()`). An advance past its expiry is left to the expiry (BUG-1014) | `TestAmendingAnOpenAdvanceOrderRecapsIt`, `TestTighterNotReadyCapRecapsOpenAdvances`, `TestAmendmentsLoweringTheTotalRecapTheAdvance`, `TestOperatorCapChangeRecapsOpenAdvances`, `TestAmendedRelevant` |
| A refund made outside Owletly of an advance Owletly cannot refund (no payments attempt, past bKash's refund window on either rail, Nagad on the deprecated wallet rail, the rest after a partial wallet-rail refund) is recorded (`POST …/record-refund`): its refunded amount grows and, once nothing is held, the refund clock and its overdue alert stop; any other advance answers 409 `refund_through_owletly`, and the wallet rail's refund refuses the same advances before asking the wallet (BUG-1021) | `TestRefundOutsideReason`, `TestRecordOutsideRefundClearsTheClock`, `TestRecordOutsideRefundOnlyWhenOwletlyCannotRefund`, `TestRecordOutsideRefundOfAWalletRest`, `TestRecordOutsideRefundOnTheWalletRail`; console `advanceOutside.test.tsx` |

### 3.1 Advance fee on the payments integration (ADR-0021 step 4, 2026-12-02)

**Flow.** `startAdvance` creates attempt n+1 with `rail = payments` and no provider yet. The request job checks that
a provider can take the payment (`contracts.Payments.ListProviders`: available in the workspace's country pack,
enabled, ready — BD → bKash; none → **manual review** with the reason, never a dead link), issues the link and
messages it. The shopper's `POST /public/v1/shield/advance/{token}/pay` opens (or resumes, when still open on the same
provider) a payments attempt: `CreatePayment(purpose advance_fee — order_prepayment for the legacy
`collect_prepayment` mode —, ref sales.order <order>, amount = the advance, provider = the shopper's choice or the
pack default, idempotency key shield:advance:<advance>:<seq>)` and answers its `next_action` (bKash's page, or the
simulator's TEST page). Every payments attempt is recorded in `shield.advance_payment_attempts` and the advance links
the current one (`payment_attempt_id`). shield follows `payments.payment.*` (purpose advance_fee / order_prepayment,
attempts it created): **captured** → paid → order `ready_for_dispatch` + dispatch SLA, and the advance's other open
attempts are cancelled (a capture of an attempt the shopper switched away from still pays an advance that is open);
*unallocated* when the advance had closed, was already paid, or the amount mismatches; **failed / expired / cancelled** → only that attempt closed (`failure_code` shown on the
page; the shopper tries again: a new attempt); **refunded** → refunded (cumulative amounts, so a redelivery never
counts twice). The payer returns through payments' return page to `GET /public/v1/shield/advance/{token}/return`
(shield reads the verified attempt and redirects with `?payment=`). At the advance's own deadline every attempt is
read once more (a capture wins), open ones are cancelled at payments, then `advance_fee_expired_action` (D-046:
manual review by default). A closed advance (superseded, approved another way, order cancelled) gets its open
attempts cancelled by the job `shield.advance_close_attempts`.

**Exactly-once accounting (decision).** books keys off **`payments.payment.captured` / `payments.payment.refunded`**
for advance fees collected through payments (the money event of the module that verified the money, with the
provider fee, settlement and disputes on the same attempt; posting key `attempt:<id>:captured:advance`, so books'
D-051 advance policy applies). `shield.advance_fee.paid` / `refunded` now carry `rail` and `payment_attempt_id`;
books and sales **ignore them for rail `payments`** and still post them only for the deprecated wallet kind. Proven
by `TestAdvanceFeeIsPostedExactlyOnce` (both events redelivered under new event ids, twice; the test fails when
books also posts the shield event).

**Refunds (Bangladesh rules, kb/legal/bangladesh-payments-and-bkash.md §5).** When an order holding a paid advance is
cancelled, shield starts the refund clock (`refund_due_at`: `advance_refund_due_days`, default 3, ≤ 10 in BD — DCOG
2021 ৩.৫.১ / Bangladesh Bank PSD Circular 10/2023 as reported; 72 h when the reason names force majeure or out of
stock — ৩.৪.৪), publishes `shield.advance_fee.refund_due` and, with `advance_refund_on_cancel` (default on), refunds
the **full** amount still held to the **original payment** (job `shield.advance_refund`; never store credit, never
fees deducted). A late or duplicate payment gets the same clock (A11); one that lands after its order was cancelled
(the shopper was still on the provider's page — Nagad captures on its own page — and shield saw the cancellation
first) is money held for a cancelled order and, with `advance_refund_on_cancel`, is refunded automatically like an
advance paid just before the cancellation (`refund_due` with `automatic: true`; adversarial review 2026-12-02,
`TestReviewCaptureAfterCancellationIsRefundedAutomatically`). The cancellation is handled once per advance: its
`refund_due_reason` then starts with "order cancelled" (set by the cancellation, or by a payment that landed after it,
with or without `advance_refund_on_cancel`), and a cancellation delivered again (a new event id the inbox cannot
dedupe) starts nothing — no second `refund_due`, and no second automatic refund after one that is pending at the
provider or was refused for good (the finished job no longer holds its unique key). An advance owed back since a late
or duplicate payment on a live order keeps its clock and, when the order is cancelled, takes the cancellation's reason
and automatic refund (one more `refund_due`, `automatic: true`) — since 2026-12-13, BUG-0546,
`TestRefundDueIsPublishedOnceWhenTheCancellationIsRedelivered`. At the deadline money still held raises
`shield.advance_fee.refund_overdue`. bKash refunds only within 60 days of the payment (`refund_window_closed` after
`advance_refund_window_days`, and the same code when bKash itself refuses with error 2071); Nagad has no refund API
(`refund_outside_owletly`); the merchant's bKash collection balance too low for the refund (bKash error 2023) is
`insufficient_provider_balance` (since 2026-12-12, BUG-0505: the wallet adapter maps bKash's refund error codes); any
other failed refund is `refund_failed`, or a rejection carrying bKash's message and code (`payment_rejected` through
payments, `wallet_rejected` when shield calls the wallet itself). An automatic refund refused for good publishes `refund_due` again with
`automatic: false` and its `failure_code`. payments publishes only a refund's success, so a refund it answers as
**pending** (a provider outage: its reconcile job sends it again; SSLCommerz: polled; a manual refund) is followed by
the job `shield.advance_refund_check` (`contracts.Payments.GetRefund`; at once for a manual refund, else 15 min after,
then at doubling intervals up to 6 h, for 7 days): a failure publishes `refund_due` again with `automatic: false`, its
`failure_code` and `payment_refund_id`; a refund handed to the merchant (Nagad, or SSLCommerz's lost refund reference)
does so with `failure_code: refund_manual_required` and the provider's `refund_mode` (since 2026-12-19, BUG-1002: `api`
means payments asked the provider and lost its answer — a bKash refund whose call may have reached bKash, or
SSLCommerz's lost reference — so it may be made already and the owners are told to look in the provider's panel before
refunding, never to refund outright; `manual`, Nagad: to make in its panel); a success or a manual refund the merchant withdrew says nothing,
and only money still owed back to the shopper is announced: a cancelled order's advance, a late, duplicate or
mismatching one, or one under a refund clock, with or without a deadline (`due_at` null outside Bangladesh, which has
no refund clock; until 2026-12-19 only clocked money was announced, so there a pending refund that later failed was
only logged while a refusal at once was announced — BUG-1016, `TestFailedPendingRefundIsAnnouncedWithoutAClock`). A
refund the merchant chose to make of an advance applied to its order stays silent. notify tells the owners (email, SMS where opted in) of every
refund to make by hand, at once and again, urgently, when it is overdue — once per advance and deadline, and once per
payments refund that failed or waits for them (`notify__shield_refunds`, BUG-0503; `TestAdvanceRefundAlertsReachTheOwners`,
`TestPendingAdvanceRefundIsFollowed`). A refund that leaves nothing held clears `refund_due_at` on both rails (the
deprecated wallet kind too since 2026-12-12; `TestLegacyWalletRefundStopsTheRefundClock`). A partial refund leaves the
advance `refunded` with money still held and the clock running: on the payments rail the console's advance card still
offers "Refund to the customer" for the rest (`refundViaPayments` takes a refunded advance while `NetPaid` > 0); the
deprecated wallet kind refunds a `paid` advance only, so the card says to refund the rest from the wallet's merchant
panel (BUG-1015; console `advance.test.tsx`). The refund's answer is the advance re-read, whose `refunded_amount_minor`
is the running total (earlier refunds included), so the console's toast names this refund from what it took off the
money held (`refundedNow`), or, while the provider has not settled it, the amount asked ("on its way back"). **Refunds made outside Owletly** (BUG-1021, 2026-12-18): money Owletly
cannot send back — an advance paid without a payments attempt (the demo seed's history), a bKash payment past its
60-day refund window (on either rail), a Nagad advance on the deprecated wallet rail (its wallet connection has no
refund call: the live adapter answers `refund_unsupported`), the rest of a partly refunded wallet-rail advance — is
refunded from the provider's merchant panel and then recorded with `POST /advance-payments/{id}/record-refund` `{amount_minor?, reference, reason}` (console: "Record
refund made outside Owletly" on the advance card, offered while the response-only `refund_outside` names why). It raises
`refunded_amount_minor` (status `refunded`), clears the refund clock once nothing is held (the overdue job then does
nothing), is audited (`shield.advance_fee.refund_recorded`) and publishes `shield.advance_fee.refunded` with
`recorded_outside: true`, which books does not book (rail `payments`; on the wallet rail books books one refund per
advance, the first): the merchant records the refund in Books as well. An advance Owletly refunds itself answers 409
`refund_through_owletly`. Since 2026-12-19 (BUG-1021 review) the wallet rail's refund refuses the same advances before
it claims the refund or asks the wallet: 422 `refund_window_closed` past bKash's window (bKash itself answered 2071,
and the card offered only "Refund to the customer"), 422 `refund_outside_owletly` for Nagad and for the rest after a
partial refund (this was 409 `not_refundable`); an automatic refund so refused publishes `refund_due` with that
`failure_code`. A refused delivery's advance is never refunded automatically: whether
the merchant may keep it is counsel question Q8d.

**Country-locked rules (compliance.go, `GET /v1/shield/compliance`).** Only a BD workspace gets the Bangladeshi rules;
every value is operator-editable with its source, access date and `verified_by_advisor: false`:

| Rule (KB §5) | How it is encoded | Certainty |
|---|---|---|
| A1 Owletly never holds the money | invariant: `contracts.Payments` with the merchant's own credentials | by design |
| A3 not ready to ship → ≤ 10 % of the goods value in advance (৩.২.১০) | `advance_fee_goods_ready_to_ship` (default true) + `advance_fee_cap_percent_not_ready` (10; write-validated ≤ 10 in BD, clamped at run time); an order with a pre-order line (`OrderSnapshot.has_pre_order`) is never ready to ship, whatever the setting (BUG-0502); a prepayment above the cap → manual review; checkout reads the same two counts and never offers pay-first (the whole price online) for goods not ready to ship: no online choice with the setting off, none for a cart with a pre-order line (BUG-1012, checkout.md §3.5) | P; 48 vs 72 h and delivery-charge applicability: **needs counsel** (Q8a/b) |
| A4 never more than the order total (৩.১.১৯) | the fee is capped at the amount still due (≤ total; BUG-0198; an order paid in full is asked nothing and goes to manual review); override `amount_minor` ≤ total (400 `exceeds_total`) and ≤ the amount due, ৳0 included (400 `exceeds_due`). The assessment keeps the policy's uncapped `advance_fee_minor`: the console's assessment page shows the advance payment's own amount as "Advance asked" (with the policy's fee when capped or set by a teammate) and "Advance by policy" when nothing is asked (BUG-1013). The advance belongs to the assessment it was asked from: the verification's `assessment_id`, or a later assessment overridden to an advance (the override takes its fee but leaves `assessment_id`), whichever is newer. A re-score while the advance is open keeps it (shield only lowers it, to what is due or the not-ready cap), so that page and the current one say what is asked; a later re-score says it was "set under an earlier assessment" beside its own fee, never "capped". Only an advance waiting, or paid to the order, is "deducted from what the customer pays at the door"; one paid late, twice, short or for a cancelled order (unallocated, or a refund reason or clock, with money held: shield's `owedBack`) is "owed back to the customer" (BUG-1013 review) | P |
| A5 hand-over within 48 h (৩.৩.১) | compliance warning when `dispatch_sla_hours` > 48 (not a rule) | partial advances: **needs counsel** (Q8c) |
| A7 / A9 refund within 3 (≤ 10) days, full, same channel (৩.৫.১) | `advance_refund_due_days` (BD 1–10), `advance_refund_on_cancel` | P (10 days) / S (3 days) |
| A8 force majeure: 72 h (৩.৪.৪) | `advance_refund_force_majeure_hours` (BD ≤ 72) | P |
| A10 bKash refund window 60 days | `advance_refund_window_days` | P (bKash docs) |
| A11 late / duplicate payments owed back | refund clock on unallocated payments | P |
| A12 keep the advance on refusal? | note only; never automatic | **needs counsel** (Q8d) |
| A13 Bangla disclosures before payment | `AdvanceView.disclosures` (bn + en, source per line; `merchant_identity_type/number`, `complaint_contact`; warnings when missing) | P; wording for counsel review |
| A16 bKash Auth & Capture hold | note (not used) | **needs counsel** (Q6/Q8g) |
| A17 no automatic cancellation to keep money | `advance_fee_expired_action` default `manual_review` (unchanged) | P |

**In-flight migration.** Rows created before 2026-12-02 are `rail = wallet`: they finish on the legacy wallet path
(callbacks, IPN, expiry pull, wallet refunds), which no new attempt uses (DEPRECATED, `advance.go`). The global ops
action `shield.migrate_advance_payments {dry_run (default true), tenant_id?}` lists every workspace with open or
paid-and-refundable wallet advances (`shield.legacy_wallet_advances()`, counts only; also in `Health`) and, without
`dry_run`, pulls each open wallet attempt one last time and moves the still-unpaid ones onto payments on the same link
(the old attempt becomes `cancelled`, `failure_code moved_to_payments`; a wallet payment completed later is still found
and kept as an unallocated advance, owed back). Paid wallet advances stay refundable through the wallet.

**Nagad, first-class (founders' decision 2026-12-02, superseding the earlier "off by default").** The wallet Nagad
client is wrapped as the payment adapter `nagad`; the BD pack lists bKash **and** Nagad, both enabled by default
(`payments.provider.{bkash,nagad}.enabled` on; payments' `providers_enabled` unset → the pack defaults), each usable once
the merchant's own credentials are saved (or in simulator mode). The advance page offers every usable provider
(`providers`, `provider_options` with `refund_mode`), bKash first; the shopper chooses and the payments attempt records the
chosen provider (`advance_payment_attempts.provider`); with bKash killed or unready the default falls to Nagad; with none
usable the advance goes to manual review. Nagad's callback is unsigned: payments pulls to verify (D-057). Nagad has no
refund API: a cancellation's refund becomes a **pending manual refund** at payments (`refund_mode: manual`,
`ManualRefundID` on the advance, audit `shield.advance_fee.manual_refund_required`); the merchant refunds in the Nagad
merchant panel and confirms it in Owletly (payments `POST /v1/payments/refunds/{id}/confirm`), after which
`payments.payment.refunded` closes the advance and books posts the refund (`advance_nagad_integration_test.go`,
`advance_payments_integration_test.go`).
| One active parcel per order; booking is idempotent | index `shipments_one_active`; `TestDispatchAndTracking` |
| No raw phone in snapshots or events; no reporter identity anywhere | `TestVerificationFlows`, `TestNetworkSignalsPrivacyAndBlacklist` |

### 3.2 The manual call queue (public beta D2, 2026-12-25; D-1683)

No licensed SIP trunk exists (gate G2), so `shield.voice_enabled` ships **off**: a `voice_confirm` order moves to
`voice_confirming` and its verification to `manual_review` ("voice confirmation is turned off"), the safety net that
was already built; an unconfigured gateway still falls back the same way when the flag is on. The console's
**Verification → Needs your review** tab is the queue (`manual_call.go`):

- each row shows the customer's number normalised by shield (`GET /verifications?include=call`: every row in manual
  review carries `call {phone, phone_local, tel_url}`, `contracts.NormalizePhone` whatever form the order stores;
  none when the number cannot be called, the order's data was erased or the order is outside the caller's branches)
  as a `tel:` link; **Call and mark** opens the call drawer with the same number (`GET …/call-script`) and the
  **Bangla script card**,
  owletly-brain's `/v1/voice/script` for the order (the automated call's script, the shop's name, items, amount due
  and address; staff skip the DTMF lines), and a note field (kept per order: closing the drawer or opening it for
  another order never carries a note over, since it is saved as that call's transcript);
- **Mark as called: Confirmed / Declined / No answer** (`POST …/manual-call`) inserts a `voice_calls` row with provider
  `manual` (attempt n + 1, the note as its transcript) as the attempt in progress and applies the result through the
  automated call's path (`applyCallResultTx` → `afterCall`) in one transaction: confirmed approves the order
  (`ready_for_dispatch`), declined cancels it, both publish `shield.voice_call.completed` like an automated result; no
  answer returns the order to the queue ("no answer when the shop called (attempt k of n)") — while voice is off no
  automated call is scheduled, for a manual or an automated attempt, and one scheduled before the flag went off is not
  placed (the job sends the order to the queue) — and after `voice_max_attempts` applies
  `voice_exhausted_action` (default: advance fee). A manual call uses no action tokens and no telephony; audit
  `shield.voice_call.marked`. Only an order still in `voice_confirming` can be marked (409 otherwise; 409
  `call_in_progress` while an automated call rings). The request names the attempt it marks (`attempt` =
  `voice_attempts + 1`, required): a repeat of the same mark (a double click, a retry after a lost answer) is refused
  with 409 `attempt_already_marked` and never counts as another unanswered call toward `voice_max_attempts`; the SDK
  also sends an `Idempotency-Key`, so a retried request replays the first answer. On any 409 the console reloads the
  queue, and the open drawer follows the fresh row, so the next mark names the attempt the server expects.
- **Branch scope** (public beta B2): the number, the script and the mark read the order through sales as the caller, so
  a member scoped to other branches gets 403 `branch_forbidden` for the script and the mark. Shield's own lists are
  narrowed too (BUG-1460, migration 0047): every assessment and verification keeps its order's branch (`branch_id`,
  the default branch for an order that names none), voice calls and advance payments follow their verification, and
  `GET /verifications` (with its `total`), `/assessments`, `/voice-calls` and `/advance-payments` list a branch-scoped
  caller's branches only; `GET /assessments/{id}`, `/voice-calls/{id}`, `/advance-payments/{id}` and
  `/orders/{order_id}` refuse another branch's order with 403 `branch_forbidden`. A single read whose order has no
  labelled shield row (an order shield never assessed, such as a prepaid order booked through Dispatch, or rows not yet
  labelled) asks sales for the order's branch as the caller, so a branch manager still opens their own branch's order
  from the Dispatch drawer; an order sales does not hold is refused. A row written before 0047 has no
  branch until the hourly `shield.network_provenance` pass labels it from the order (sales' `contracts.Orders`), and
  until then the lists leave it out for a scoped caller. One run labels at most 25 pages of 200 orders per workspace within
  4 minutes; what it leaves is continued at once by `shield.label_branches` (one job, coalesced, carrying the order id
  each workspace stopped at, merged workspace by workspace so the hourly pass's new sweep and a running follow-up's
  continuation are both kept), so a backlog is labelled in minutes rather than over days of hourly passes. Each sweep
  walks a workspace's unlabelled rows once in order id order: an order sales does not hold stays unlabelled (hidden from
  a scoped caller) and is read again only by the next hour's sweep, so it never keeps the follow-up running. A `port`
  assessment (`contracts.Risk.Assess`, which requires its order id) is written with its order's branch when sales hands
  the order over, and is otherwise labelled the same way (migration 0048). The
  dashboard (`GET /stats`) and the calibration (`GET /calibration`) are the whole workspace's and are refused to a
  scoped caller (`RequireUnscoped`, BUG-1502). The console does not ask for them for a scoped member: the home page
  leaves out its Order risk card, the Order risk overview shows why with links to Verification and Assessments and
  keeps "Waiting on you" (the narrowed queue), and the Calibration tab is hidden (its page, opened directly, explains
  instead of loading). Shipments (dispatch) are not yet branch-aware ([identity.md](identity.md) §8). Customer reports
  (`GET /blacklist`) stay workspace-wide by design: a report is about a customer's phone number, not an order; the
  workspace holds one active report per number (`blacklist_reports_one_active`) and it weighs on every order from that
  number whichever branch takes it (reason `BLACKLISTED` once verified), like crm's contacts, which a branch manager
  also reads workspace-wide. Tests `TestShieldListsKeepToTheCallersBranches`, `TestOrderViewOfAnUnassessedOrderKeepsToTheCallersBranches`,
  `TestAdvancePaymentsKeepToTheCallersBranches`, `TestBranchLabellingFinishesABacklog`,
  `TestBranchLabellingRequestsMerge`, console `overview.test.tsx` and `calibration.test.tsx`.

The order and contact pages keep their `tel:` links. Tests: `TestVoiceIsOffByDefault`,
`TestManualCallMovesTheVerificationLikeAnAutomatedOne` (the same verification state, order status, call status and
event outcome as an automated confirmation), `TestScheduledCallWaitsForStaffOnceVoiceIsOff`,
`TestCallScriptForTheManualQueue` (the facts sent to owletly-brain included), `TestManualQueueKeepsToTheCallersBranches`;
the console's `manualCall.test.tsx`.

### 3.3 Owletly's voice gateway (public beta A13 part 1, 2026-12-26)

The automated call now has a real gateway to go through: `services/telephony-gateway` (Asterisk 22 and
`owletly-voice-gateway`, `deploy/voice/compose.voice.yml`; [runbook](../../runbooks/voice.md)). It speaks the
`telephony.gateway` contract this module always used, so shield's adapter, state machine and webhook are unchanged; what
changed around it:

- **Platform credentials.** A workspace without a gateway of its own (no `base_url` in shield's `telephony_provider`
  credentials) calls through Owletly's, with `OWLETLY_VOICE_GATEWAY_URL`, `_API_KEY`, `_WEBHOOK_SECRET`, `_CALLER_ID`
  from the server's `.env` (D-1676; the hub's `platformCredentialsFor`). All of them or none: a workspace's own
  `base_url` never receives Owletly's key, and the call request carries no `from`, so no workspace setting changes the
  number shown on Owletly's trunk. The result webhook verifies with the same platform secret.
- **The structured script.** The call request carries owletly-brain's turns as `script` (`telephony.ScriptTurn`: say,
  ask with keys mapped to answers, reprompts, closings with an outcome) besides the plain `turns`; the gateway walks it
  (key 1 yes, 2 no, 3 a person). Core's heuristic script stays three plain turns (1 confirm, 2 cancel, 3 change the
  address).
- **Outcomes that need the shop** (`callNeedsStaff`): an answered call ending `agent` (the customer asked for a person),
  `wrong_person`, or `address_changed` without a new address (confirmed, but the call could not take an address down:
  no speech recognition yet) puts the verification in `manual_review` with that reason; the order stays in
  `voice_confirming`, nothing is approved and no further call is scheduled. A corrected address the gateway did capture
  is applied as before.
- **Voice stays off** (D-1683): `shield.voice_enabled` defaults to false and the gateway refuses every call while no trunk
  is configured (`503 trunk_not_configured`), so the manual queue of §3.2 is what workspaces use until G2.

Tests: `TestAnsweredCallsThatNeedTheShopWaitForStaff` (the three outcomes, then nothing more happens; a corrected
address still approves); integrations `TestHubTelephonyGatewayFallsBackToOwletlysVoiceGateway`; against the real gateway
and a softphone (`deploy/voice/tests/e2e.sh`, skipped without it): telephony `TestGatewayAdapterAgainstTheVoiceGateway`
and `TestVoiceGatewayEndToEnd` (two voice-confirm orders, the brain's Bangla script, DTMF answers, the signed webhooks
applied by `applyCallResult`: one ready for dispatch, one cancelled).

### 3.4 The call's Bangla voice (public beta A13 part 2, 2026-12-26; ADR-0032)

Nothing changes in this module: shield still sends owletly-brain's script and the gateway still renders it before
dialling. What changed is who speaks it ([ai.md §8](../ai.md), [runbook §9](../../runbooks/voice.md)):

- The gateway's default `OWLETLY_VOICE_TTS=brain,espeak` asks owletly-brain's `/v1/tts` for every prompt; the brain
  speaks with `OWLETLY_BRAIN_TTS_PROVIDER=selfhosted` (a Bangla voice on a speech server Owletly runs, never a vendor's:
  D-1685) once that voice passed the word-accuracy gates (word accuracy ≥ 0.85 on the synthetic Bangla set through the
  phone line, ≥ 0.80 in every kind of row, a committed server run). Until then the brain answers 501 and espeak-ng's
  Bengali voice speaks, as before. The call's result names the voice (`tts`: `brain:selfhosted` or `espeak`).
- Speech recognition (`OWLETLY_BRAIN_STT_PROVIDER`, a Whisper-class recogniser) exists in the brain but is not wired
  into the call: an address change still ends with `address_changed` and the manual queue (§3.3).
- `shield.voice_enabled` stays off by default (D-1683): a better voice turns no call on; G2 does (runbook §7).

One real call through the softphone is committed as a fixture (`services/telephony-gateway/e2e/testdata/recorded-call`:
the recording and its transcript), the reference a recogniser is scored against on the server. Tests: brain
`tests/test_speech.py`, `tests/test_speech_eval.py`; gateway `TestBrainSimulatorFixture`, `TestCallWithTheBrainVoice`
(the e2e suite's second phase: the gateway speaking with the brain's TTS simulator), `TestRecordedCallFixture`.

## 4. Data

| Table | Purpose | Notes |
|---|---|---|
| `shield.assessments` | one row per SRS-2 assessment (order, port, re-assessment, seed) with reasons, inputs snapshot, override fields; since 0045 `device_hmac`, the order's device pseudonym where `shield.device_reuse` is on (forgotten after 30 days, §10.3); since 0047 `branch_id`, the order's branch (NULL until labelled, or while sales does not hold the order; a `port` check is written with its order's branch when sales holds it, else labelled from its order since 0048; §3.2) | RLS forced; `(tenant, order_id, created_at)`, `(tenant, phone_hmac, placed_at)` for own velocity, `(tenant, device_hmac, placed_at)` for own device reuse |
| `shield.calibration_snapshots` | 0045 (beta D6): the day's calibration sums per workspace — labelled, refused, Σp, Σ(p − y)², Σ log loss, ten bins, per decision band, per model version, a 100-bin histogram of p (fraud-scoring §9); aggregates only | FORCED RLS; `UNIQUE (tenant, day)` |
| `shield.verifications` | verification state machine per order; since 0047 `branch_id`, the order's branch (voice calls and advance payments are listed under it; §3.2) | RLS; `UNIQUE (tenant, order_id)` |
| `shield.voice_calls` | call attempts: provider (`gateway`, or `manual` for a call staff marked, §3.2), provider call id, status, script (owletly-brain VoiceScript), DTMF, transcript (a manual call's note), corrected address | RLS; `UNIQUE (tenant, order_id, attempt)`, `(tenant, provider, provider_call_id)` |
| `shield.advance_payments` | advance attempts: `rail` (payments · wallet, deprecated), provider, amount, `payment_attempt_id`, payment URL, link, status, trx id, refunds (`refund_started_at` claim, `refunded_amount_minor`), unallocated flag, refund clock (`refund_due_at`, `refund_due_reason`) | RLS; one allocated paid row per order; `payment_attempt_id` unique |
| `shield.advance_payment_attempts` | every `contracts.Payments` attempt created for an advance attempt (`seq` 1, 2, …): a capture of any of them is found and applied | RLS; unique (tenant, payment_attempt_id), (tenant, advance_id, seq) |
| `shield.wallet_payments` | every wallet payment created for an advance attempt (a customer switching bKash ↔ Nagad keeps the earlier payment findable for callbacks and the expiry pull) | RLS; `UNIQUE (tenant, provider, provider_payment_id)` |
| `shield.shipments` | courier parcels with events, COD, delivery/return/COD fees, payout (settlement) | RLS; one active per order; `(tenant, courier, tracking_code)` unique |
| `shield.courier_history_cache` | courier `CustomerHistory` per phone_hmac + provider (TTL setting) | RLS |
| `shield.local_outcomes` | merchant-local ledger (Dl, Rl), projected from sales outcome events | RLS; `UNIQUE (tenant, order_id)` |
| `shield.order_origins` | P2v (2026-12-07): each order shield learned from (an outcome or a network-recorded assessment) — `origin` (`owletly` or the platform id; `unknown` when sales no longer has it), `network` (may reach the network), `classified_by`, `withdrawn` (network rows withdrawn by the provenance pass); since 0044 `notice_version`, the shopper notice the order was taken under (§10.2) | FORCED RLS; PK (tenant, order_id) |
| `shield.blacklist_reports` | tenant-local view of what this merchant reported; `status` active · withdrawn · rejected · expired (past `blacklist_report_ttl_days`; closed when the merchant reports the customer again, shown as expired by `GET /blacklist`) | RLS; one active report per phone |
| `shield.network_outcomes`, `network_orders`, `network_blacklist`, `network_devices` (0045: device, phone and contributor pseudonyms and the placement time of orders that may reach the network, kept 30 days) | **network tables** (D-049): `phone_hmac`, `contributor_hmac = HMAC(pepper, 'tenant:'+id)`, `order_key = HMAC(pepper, 'order:'+id)`; no PII, no tenant ids | RLS **enabled, not forced, no policies** — the runtime role sees nothing; only `SECURITY DEFINER` functions (owner) read/write |
| `shield.hook_routes` | provider reference → tenant for webhooks (same fence) | purged with network retention |

Functions (`0002_core.sql`, `SECURITY DEFINER`, `search_path` pinned, `EXECUTE` granted to `owletly_app` by the
runner): `net_signals` (aggregates of §3.1/§3.4/§3.5 with exclusion, k-threshold, recency, participation),
`net_record_outcome`, `net_record_order`, `net_blacklist_add`, `net_blacklist_update`, `net_erase_contribution`,
`net_erase_phone`, `net_purge`, `net_stats`, `route_put`, `route_get`; since `0008_network_provenance.sql`
`net_withdraw_orders(contributor, order_keys[])` and `provenance_due()` (tenant ids and counts); since
`0045_device_reuse_calibration.sql` `net_record_device`, `net_device_signals` (counts only, the k-threshold floored at
2), `net_purge_devices`, `net_device_stats`, and `net_erase_phone`, `net_erase_contribution` and `net_withdraw_orders`
take the device sightings too; since `0046_device_recorded_at.sql` `net_record_device` also takes the consent's time
(`recorded_at`) and `net_purge_devices` deletes by it. Go never SELECTs a network table.

Migrations: `0001_schema.sql` (schema), `0002_core.sql` (everything above), `0003_review_fixes.sql` (`wallet_payments`,
refund claim columns, `net_signals` enforces `min_merchants ≥ 2` itself), `0004_review2_fixes.sql` (report status
`expired`; `net_blacklist_add` never returns an expired report), `0005_prepayment.sql` (mode `prepayment`),
`0006_payments_rail.sql` (`rail`, `payment_attempt_id`, refund clock, `advance_payment_attempts`,
`legacy_wallet_advances()`), `0007_nagad_subscriptions_only.sql`, `0008_network_provenance.sql` (P2v: `order_origins`,
`net_withdraw_orders`, `provenance_due`), `0041_legacy_wallet_removal.sql`, `0042_seeded_advances_off_wallet_rail.sql`
(BUG-0523: seeded paid advances off the wallet rail), `0043_open_advance_tenants.sql` (BUG-1014: `open_advance_tenants()`,
the workspaces holding an open advance, ids only, for a cap tightened on the global settings layer), `0044_network_notice.sql`
(D-1686: `order_origins.notice_version`; the network flag of earlier rows cleared), `0045_device_reuse_calibration.sql`
(beta D6: `assessments.device_hmac`, `network_devices` and its functions, `calibration_snapshots`),
`0046_device_recorded_at.sql` (D6 review: `assessments.device_recorded_at` and `network_devices.recorded_at`, the
consent's time from which a device pseudonym's 30 days run). Retention: network
rows older than `network_max_age_days` (730) and expired reports are deleted daily (`shield.purge_network`), and so are
device sightings whose consent is older than 30 days, whose pseudonyms the same job blanks on the assessments (§10.3).

Demo seed (`seed.go`, idempotent, deterministic UUIDv5 ids): anonymous network history for crm's demo contacts
(regulars delivered elsewhere; risky contacts 6/10/16/34 refused elsewhere; contact 40 with two verified network
reports), courier telemetry cache, and for every non-draft order sales seeded an SRS-2 assessment as of its
confirmation plus the verification, calls, advance payment, parcel and outcome that match the order's status.
Where sales' status differs from the computed decision, the seed tells the story the live flow would produce:
a `voice_confirm` order left in `advance_required` gets `voice_max_attempts` unanswered calls (escalation via
`voice_exhausted_action = advance_fee`); any other difference is a merchant override with a plausible reason.
`pending_verification` orders are left to the live consumer; in-transit parcels are polled by the worker.
A past order whose advance was paid gets a paid advance on the **payments rail with no payments attempt and no
provider payment id** (the demo reference stays in `trx_id`): no wallet or payments simulator knows a demo payment,
so its refund answers 422 `refund_outside_owletly` (refund from the wallet's merchant panel, then record it with
`POST …/record-refund` and in Books, BUG-1021), and
it never counts as a legacy wallet advance. The console's advance card says so and offers no refund button for a paid
payments-rail advance without `payment_attempt_id` (only such rows lack one). Until 2026-12-12 these rows were on the deprecated wallet rail with fake
ids (`SEEDPAY-<order>`), which sent refunds to a wallet that never saw them and kept `legacy_wallet_removal` from
clearing on every seeded stack; migration `0042_seeded_advances_off_wallet_rail.sql` moves such rows (and drops their
fake wallet routes) (BUG-0523).

## 5. API

All `/v1/shield` routes are tenant-scoped (credential) and behind the listed permission; POSTs accept `Idempotency-Key`.

| Method and path | Permission | Purpose |
|---|---|---|
| `POST /simulate` | `shield.read` | what-if assessment `{phone?, amount_minor, total_minor?, delivery_charge_minor?, district?, address?, note?, prepaid?, channel?, evidence{dnet_w,rnet_w,dc,rc,dl,rl,b,v,q,device_phones}?, settings{…}?}` → full assessment + derived numbers; nothing stored (`device_phones` scores `srs-2.1` even with `shield.device_reuse` off) |
| `GET /assessments` (`order_id, decision, basis, min_score, max_score, from, to`, cursor), `GET /assessments/{id}` | `shield.read` | assessments |
| `GET /orders/{order_id}` | `shield.read` | one-stop order view: assessment history, verification, calls, advances, parcels |
| `POST /orders/{order_id}/override` `{decision: auto_approve\|voice_confirm\|advance_fee\|cancel, reason, amount_minor?}` | `shield.override` | audited override (D-046 merchant decision) |
| `POST /orders/{order_id}/reassess` | `shield.verification.manage` | re-score; escalates a pending voice confirmation to advance fee when needed |
| `GET /verifications?state=manual_review,…&include=call` | `shield.read` | review queue; with `include=call` each row in manual review carries the customer's number to call, normalised (`call {phone, phone_local, tel_url}`, §3.2) |
| `GET /voice-calls`, `GET /voice-calls/{id}` | `shield.read` | calls |
| `POST /voice-calls/{id}/retry`, `POST /orders/{order_id}/retry-call` | `shield.verification.manage` | place another call now |
| `POST /orders/{order_id}/manual-call` `{result: confirmed\|declined\|no_answer, attempt, note?}` | `shield.verification.manage` | "mark as called" (§3.2, D-1683): records a call staff made themselves (`voice_calls.provider = manual`) and applies the result like an automated call's; `attempt` is the attempt being marked (`voice_attempts + 1`); 409 `not_voice_confirming` / `call_in_progress` / `not_callable` / `attempt_already_marked` (meta `voice_attempts`); audit `shield.voice_call.marked` |
| `GET /orders/{order_id}/call-script?language=bn\|en` | `shield.read` | for the manual queue: the customer's number normalised (`phone` E.164, `phone_local`, `tel_url`) and owletly-brain's call script (`/v1/voice/script`, Bangla by default) as `turns[{id, text}]` |
| `GET /network-notice` | `shield.read` | the shopper fraud-check notice (§10.2): the version the pages show and the one recorded as current (`current`, `sharing`), its EN / BN text for the shop, and the WooCommerce snippet for `network_share_woocommerce` |
| `GET /advance-payments`, `GET /advance-payments/{id}` | `shield.read` | advance fees |
| `POST /advance-payments/{id}/refund` `{reason, amount_minor?}` | `shield.override` | refund to the original payment (payments rail: `contracts.Payments.Refund`; legacy: the wallet); automatic only for a cancelled order with `advance_refund_on_cancel`. The answer carries `refund_mode` and `refund_outside` like every read of the advance (since 2026-12-19: what a partial refund left on the legacy wallet rail answers `wallet_rest` at once) |
| `POST /advance-payments/{id}/record-refund` `{amount_minor?, reference, reason}` | `shield.override` | records a refund the merchant made outside Owletly of an advance Owletly cannot refund (`refund_outside`: `no_online_payment`, `refund_window_closed`, `wallet_rest`, `no_refund_api` (Nagad on the deprecated wallet rail, since 2026-12-19), `refund_outcome_unknown` (a bKash refund the deprecated wallet rail sent and lost the answer of: look in the panel first, since 2026-12-22, BUG-1092)); no money moves; 409 `refund_through_owletly` otherwise (BUG-1021, 2026-12-18) |
| `GET /compliance` | `shield.read` | the advance-fee rules of the workspace's country (§3.1) with sources, counsel status and warnings (never legal advice) |
| `GET /shipments` (`order_id, status, courier, needs_attention`), `GET /shipments/{id}` | `shield.read` | parcels |
| `POST /shipments` `{order_id, courier?, weight_grams?, note?}` | `shield.dispatch.manage` | book manually (idempotent per order) |
| `POST /shipments/{id}/cancel`, `POST /shipments/{id}/refresh` | `shield.dispatch.manage` | cancel before pickup / poll now |
| `POST /settlements` `{courier, settlement_id, settled_at?, bank_ref?, parcels[{tracking_code, cod_fee_minor, delivery_fee_minor?}]}` | `shield.dispatch.manage` | courier payout → one `shield.parcel.settled` per delivered parcel |
| `GET /blacklist`, `POST /blacklist` `{order_id\|contact_id\|phone, reason_code, note?}`, `POST /blacklist/{id}/withdraw` | read / `shield.blacklist.manage` | reports |
| `GET /calibration?history=30` | `shield.read` | the workspace's latest calibration snapshot (`latest`: Brier, Brier skill, log loss, ECE, ROC-AUC, the ten reliability bins with Wilson intervals, per decision band and per model version, `ready` from `calibration_min_labels`) and up to `history` (0–366) earlier days; `latest` is null before the first snapshot (§10.3) |
| `GET /stats?from&to` | `shield.read` | decisions, outcomes, refusal rate per decision, funnel, savings estimate (default: last 30 days); `currency` is the workspace's (`contracts.Workspace`, BDT when identity is unreachable), which the money figures are in (BUG-1048) |
| `GET /settings`, `PUT /settings` (partial) | read / `shield.settings.manage` | tenant settings; credentials write-only (masked — secrets under 16 characters fully, longer ones keep their last 4; a masked value sent back keeps the stored secret). `webhook_base_url` and every `credentials.*.base_url` are **operator-only**: a merchant PUT that changes them answers 403 `setting_operator_only` (SSRF guard; the ops console sets them). `network_notice_version` is **global only** (400 `global_only`; `POST /simulate` refuses it too) |

Window filters (`from`, `to` on `/assessments` and `/stats`): an RFC 3339 instant is used as given (half-open
`[from, to)`); a calendar day `YYYY-MM-DD` is a day in the tenant's `timezone` (Asia/Dhaka) and inclusive —
`from=2026-11-19&to=2026-11-19` is that whole local day.

Public (`/public/v1/shield`, no auth, rate-limited): `GET /advance/{token}` (amount, providers, status, `rail`,
`next_action` of an open attempt, `failure_code`, `country`, `disclosures` — no PII; the refund disclosure names the
provider the advance goes back to — once paid the one used, before that only when the page offers exactly one — else
"the same account you paid from", and `provider` / `next_action` only ever point at a provider the page offers: since
2026-12-13, BUG-0589, `TestRefundStatementNamesOnlyUsableProviders`),
`POST /advance/{token}/pay {provider?, return_url?}` → `{redirect_url, next_action, attempt_id, rail}` (payments rail;
422 `consent_required` {payment_url} while the shop publishes policies its payer has not agreed to, §12.x, BUG-0600;
`provider` defaults to the pack default; `return_url` must be on Owletly's public origin or the payment link's origin —
never an open redirect; an advance asking more than the order still owes — the merchant recorded a payment since the
link was sent — is first replaced by one for the amount due, whose link is issued with the replacement and messaged by
its request job, and the call answers 409 `advance_amount_changed` {amount_minor, currency, payment_url}: with checkout
that new `advance_fee` link supersedes, so revokes, the one paid on (which then answers 404 `link_revoked`), and the
page goes to `payment_url`; 409 `payment_closed` when nothing is left to pay and the order went to manual review, or
the advance was found paid or closed under its lock (a concurrent recap by the request or reminder job: the stale copy
never resumes its still-open attempt); the view then offers no resume of an advance asking too much, BUG-1011) and `GET /advance/{token}/return?payment_attempt=` (where payments' return page sends the
payer: the verified attempt is applied, then a redirect with `?payment=paid|unallocated|failed|pending`). The token is a checkout `advance_fee` link
(`Links.ResolveLink`) or shield's own `sa1.` token (HMAC with `OWLETLY_LINK_SECRET`, verified with it, then each
`OWLETLY_LINK_SECRET_PREVIOUS`, so pay and return links survive a rotation, BUG-1001) when checkout is absent. On
shield's own link a browser (`Accept: text/html`) gets a shopper page instead of the JSON view (`advance_page.go`,
BUG-1136): seller, order, amount, the disclosures (Bangla first) and one button per provider calling `…/pay` and
following the provider's page (or `payment_url` on `consent_required` / `advance_amount_changed`); `?payment=` from the
return redirect is shown. API clients and the checkout page keep the JSON.

Provider names: on the payments rail the advance's `provider` (public view, `PayStart`, the tenant's
`AdvancePayment`) is any usable payments provider of the workspace — shield applies no country filter: `bkash`,
`sslcommerz` (the card contingency), elsewhere e.g. `stripe` — and `''` on `AdvancePayment` until the shopper chooses.
The SDK types it so (`AdvanceProvider` open-ended, `AdvancePayment.provider: AdvanceProvider | ''`; BUG-1052 / BUG-1053,
2026-12-18, `packages/sdk shield.test.ts`); the advance page names a provider it has no words for by its
`provider_options[].label`, and the console labels `sslcommerz` / `stripe` as cards (`ADVANCE_PROVIDER`).

Hooks (`/hooks/shield`, tenant resolved by `route_get`, then verified with that tenant's credentials):
`POST /courier/{steadfast|pathao|redx}` (Steadfast Bearer token, Pathao `X-PATHAO-Signature`, RedX `?token=`;
unsigned → pull `Track` before acting, D-057), `POST /telephony` (HMAC `X-Owletly-Signature`, required),
`POST /bkash`, `POST /nagad` (IPN hints → `Verify`), `GET /bkash/callback`, `GET /nagad/callback` (customer
return → server-side execute/verify → redirect to the payment page with `?payment=paid|failed|pending|unallocated`).

Error codes: `phone_required`, `order_not_assessable`, `not_in_verification`, `not_voice_confirming`,
`not_retryable`, `call_already_scheduled`, `voice_disabled`, `payment_closed`, `wallet_unavailable`,
`not_refundable`, `refund_failed`, `not_ready_for_dispatch`, `parcel_not_cancellable`, `report_closed`,
`network_participation_off`, `invalid_settings`, `link_expired`, `refund_in_progress`, `setting_operator_only`,
`advance_provider_not_ready`, `payments_unavailable`, `refund_window_closed`, `refund_outside_owletly`, `refund_through_owletly`,
`insufficient_provider_balance`, `out_of_legal_range` (field code), `exceeds_due` (field code), `exceeds_total` (field code); payments' own codes
pass through.

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Risk` | provides | `Assess`, `LatestAssessment`, `Simulate`, `CustomerRisk` (risk badge for crm/closer) |
| `contracts.UsageCounter` | provides (extension of `Risk`, 2026-12-11) | `CountUsage(shield_checks)`: assessments in the month, re-assessments included, the demo seed's excluded — billing's warn-first limit ([billing.md](billing.md) §3.11.8; `usage.go`) |
| `contracts.RiskCalibration` | provides (2026-12-25, beta D6) | `Calibration(tenant, history)` and `NetworkCalibration()` for ops (§10.3): the snapshots' metrics, aggregates only |
| `contracts.ShopperNotices` | consumes (checkout, lazy, optional) | `NoticeVersion` (§10.2) and, where `shield.device_reuse` is on, `DeviceKey` (the order's device pseudonym, §10.3); without checkout no order carries either |
| `contracts.Orders` | consumes (sales, lazy `ports.Get`) | `GetOrder`, `Transition` / `AttachTracking` / `UpdateShippingAddress` **inside shield's transaction** (`db.WithTx`), `ListOrdersByContact` (seed) |
| `contracts.Contacts` | consumes (crm, lazy) | blacklist report by contact; seed |
| `contracts.Messenger` | consumes (closer, lazy, optional) | payment link + one reminder (`send_advance_link`); idempotency keys `shield:advance:<id>[:reminder]` |
| `contracts.Links` | consumes (checkout, lazy, optional) | `IssueOrderLink(purpose advance_fee)` in shield's tx; `ResolveLink` on the payment page |
| `contracts.Payments` | consumes (payments, lazy, optional) | `ListProviders`, `CreatePayment`, `GetAttempt`, `CancelAttempt`, `Refund` for advance fees (§3.1); missing → advance fees go to manual review (health warning) |
| `contracts.Workspace` | consumes (identity, lazy, optional) | the workspace's country for the country-locked rules (missing → BD, the default pack) |
| `courier.steadfast` | owns | API key + secret; create / status by tracking code / status by invoice (the lookup of a booking whose outcome is unknown) / fraud-check history; no cancel API |
| `courier.pathao` | owns | OAuth password grant (token cached); create / info / customer success rate; no cancel API |
| `courier.redx` | owns | access token; area lookup by district, create, info, cancel; no history (`ErrUnsupported`) |
| `wallet.bkash` | owns (**deprecated** for advance fees: in-flight wallet attempts only; still wrapped by `payment.bkash`) | tokenized checkout v1.2.0-beta: grant (cached), create, execute, status, refund; since 2026-12-18 also v2 (`bkash_v2.go`, credential `api_version`, used only through `payment.bkash`: Auth & Capture, Void, Refund Status; a preview until its sandbox run, BUG-0501, payments.md §16). Shield's hold-until-dispatch advance (legal research A16) is not built |
| `wallet.nagad` | owns (**deprecated** for advance fees; wrapped by `payment.nagad`) | check-out v-0.2.0: RSA-encrypted initialize + complete, verify; refunds in the Nagad panel |
| `telephony.gateway` | owns | generic HTTP gateway contract (see `integrations/telephony/gateway.go`); Owletly's own gateway (`services/telephony-gateway`, §3.3) with the platform credentials `OWLETLY_VOICE_GATEWAY_*` for every workspace without a gateway of its own |
| simulators | dev/test | deterministic by the phone's last digit: courier history 0-1 none · 2-6 good · 7 6/4 · 8 3/7 · 9 2/8, parcels delivered 36 h after booking (9 → refused); calls 0-4 confirm · 5 decline · 6 new address · 7 no answer · 8 busy · 9 failed; wallet 0-6 paid · 7 failed · 8 cancelled · 9 expired. Ids are self-describing so any process can track them. |

## 7. Events

Payloads are documented in the [event catalog](../event-catalog.md) §3.8; differences to report there:
`assessment.completed` adds `contact_id, settings_hash, trigger, advance_fee_minor, currency` (`settings_version` is
`null` until the platform exposes it); `advance_fee.requested` adds `attempt, wallet_provider`;
`advance_fee.paid` adds `unallocated`; `advance_fee.refunded` adds `wallet_provider, trx_id`; since 2026-12-18 a
reinstated late advance publishes `shield.advance_fee.allocated {advance_fee_id, order_id, amount_minor, currency,
wallet_provider, trx_id, rail, provider, payment_attempt_id?, allocated_at, reason}` (BUG-1009); since 2026-12-02
`advance_fee.requested|paid|refunded` add `rail` (`payments` | `wallet`), `provider` and `payment_attempt_id`
(payments rail; books and sales ignore the money of rail-`payments` events, §3.1), `refunded` adds
`refunded_total_minor`; new `shield.advance_fee.refund_due {advance_fee_id, order_id, amount_minor, currency, due_at,
reason, automatic, rail, provider, payment_attempt_id}` and `shield.advance_fee.refund_overdue` (same, `due_at`
required); since 2026-12-12 both add `order_number` and `refund_due` adds `failure_code` and `payment_refund_id` (BUG-0503);
since 2026-12-19 `refund_due` with `failure_code: refund_manual_required` adds `refund_mode` (`api` | `manual`, BUG-1002);
`parcel.booked` adds `consignment_id, delivery_fee_minor, source`; `parcel.status_changed` adds `at`;
`parcel.returned` adds `tracking_id, delivery_fee_minor, reason`; new `shield.parcel.delivered`
`{parcel_id, order_id, courier, tracking_id, cod_amount_minor, cod_collected_minor, delivery_fee_minor, currency, delivered_at}`;
`blacklist.reported` adds `verified`; new 2026-12-25 `shield.calibration.snapshot_computed {snapshot_id, day, window_start,
window_end, labelled, refused, brier, brier_skill, ece, auc, ready}` (aggregates only, §10.3); `assessment.completed`'s
`model_version` is `srs-2.1` where `shield.device_reuse` is on.

Consumers are idempotent and commutative: `assess_order` skips orders that already have a verification or left
`pending_verification`; outcomes use `UNIQUE (tenant, order_id)` and network `order_key`; parcels never move
backwards; wallet results check the row status under `FOR UPDATE`.

## 8. Settings, flags and actions

SRS-2 keys and defaults are exactly fraud-scoring §4 (the module spec's shorter names map as
`velocity_points` → `velocity_points_per_order`, `velocity_cap` → `velocity_points_cap`, `voice_retry_minutes` →
`voice_retry_interval_minutes`, `no_answer_action` → `voice_exhausted_action`, `courier_history_ttl_hours` →
`courier_history_cache_ttl_hours`). Operational keys:

| Key | Default | Effect |
|---|---|---|
| `wallet_provider` / `wallet_providers_offered` | `bkash` / `[bkash, nagad]` | **deprecated**: wallet-kind advances requested before 2026-12-02 only; new ones offer the payments providers |
| `advance_refund_on_cancel` | `true` | refund a cancelled order's advance automatically, in full, to the original payment |
| `advance_refund_due_days`, `advance_refund_force_majeure_hours`, `advance_refund_window_days` | 3, 72, 60 | refund clock (BD: 1–10 days, ≤ 72 h, validated on write and clamped at run time) and bKash's refund window |
| `advance_fee_goods_ready_to_ship`, `advance_fee_cap_percent_not_ready` | `true`, 10 | DCOG ৩.২.১০ cap when goods are not ready to ship (BD ≤ 10); always applied to an order with a pre-order line. Off in BD also removes checkout's pay-first choices (read-only by checkout, BUG-1012) |
| `merchant_identity_type`, `merchant_identity_number`, `complaint_contact` | `""` | shown in the advance page's Bangla disclosures (BD; warnings when empty). Since 2026-12-19 checkout reads the identity number (read-only) for the footer of every checkout page and its setup checklist, and the console's Checkout → Shop details and policies page edits it here (BUG-0600, checkout.md §3.7) |
| `send_advance_link`, `advance_message` | `true`, `""` | message the link through closer; custom text (`{amount} {order} {link}`) |
| `voice_result_poll_seconds`, `voice_result_max_polls`, `voice_max_duration_seconds` | 90, 5, 120 | polling fallback when no result webhook arrives |
| `telephony_provider`, `merchant_name`, `timezone` | `gateway`, `""`, `Asia/Dhaka` | call disclosure name, quiet-hours zone; the public advance page and its seller disclosure show the workspace's name when `merchant_name` is empty (the business owner is the seller, D-587; since 2026-12-03), and since 2026-12-25 so does the call script |
| `address_brain_fallback` | `true` | ask owletly-brain for the district when the gazetteer fails |
| `default_courier`, `enabled_couriers`, `dispatch_on` | `steadfast`, all three, `booking` | auto-dispatch courier; `pickup` keeps parcels cancellable until collected |
| `default_parcel_weight_grams`, `tracking_poll_minutes`, `tracking_max_days`, `tracking_max_failures` | 500, 60, 14, 6 | parcel tracking |
| `courier_return_status` | `refused` | order status for a courier return without a reason |
| `savings_return_cost_minor` | 15000 | average cost of one refused parcel for the savings estimate, in minor units of the workspace currency |
| `webhook_base_url` | `http://localhost:8080` | public base URL for provider callbacks — **operator-only** (ops console) |
| `network_share_woocommerce` | `false` | the merchant's own WooCommerce shop shows the fraud-check notice (the snippet of `GET /network-notice`), so its orders that record the current notice version (order meta `_owletly_network_notice_version`) may be shared (§10.1, §10.2) |
| `device_reuse_window_hours`, `device_reuse_min_phones`, `device_reuse_points_per_phone`, `device_reuse_points_cap` | 168, 2, 5, 15 | srs-2.1 `DEVICE_REUSE` (fraud-scoring §3.8; scored only with `shield.device_reuse` on); the window is at most 720 hours (the device pseudonym's 30 days) and `min_phones ≥ 2` |
| `calibration_window_days`, `calibration_min_labels` | 90, 400 | the calibration snapshot's trailing window and the labels it needs to be ready (§10.3) |
| `network_notice_version` | `""` | **global only** (`x-global-only`): the shopper fraud-check notice version recorded as current (D-1686). Only orders taken under it reach the network; empty = nothing is shared. Owletly's team records `contracts.ShopperNoticeVersion` (the pages' version, `GET /network-notice` → `shown_version`) once the text is approved ([alpha runbook](../../runbooks/alpha.md) §10) |
| `credentials.{steadfast,pathao,redx,bkash,nagad,gateway}` | — | write-only provider secrets (masked); `base_url` of each is **operator-only** |

Cross-field rules checked by shield (400 on `PUT /settings`): `low_threshold < high_threshold`, `0 < μ0 < 1`,
`min_merchants ≥ 2`, `loyal_points ≤ 0`, `device_reuse_min_phones ≥ 2`, `1 ≤ device_reuse_window_hours ≤ 720`, valid
`timezone`, `default_courier ∈ enabled_couriers`; for a Bangladeshi
workspace also the advance-fee bounds of §3.1 (`out_of_legal_range`).
Flags: `voice_enabled` off (the default, D-1683) → voice decisions go to manual review, where staff call and mark the result (§3.2); an inconclusive manual or automated call never schedules an automated one while it is off; `advance_fee_enabled` off → advance decisions go to
manual review; `network_sharing` off → `network_participation = false` (neither contributes nor receives);
`auto_dispatch` on → book the default courier on `ready_for_dispatch`; `device_reuse` on → `srs-2.1` (§10.3; off: `srs-2`, no
device code collected by the workspace's checkout pages, no device pseudonym read or kept).

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| How do I know it is healthy? | `Health()`: network ledger sizes (`net_stats`), ports present (`orders` missing → degraded), integrations mode. Metrics above; a flat `shield_assessments_total` with orders piling in `pending_verification` means the consumer is dead-lettered or killed. |
| Usual failure modes | `TELEMETRY_DEGRADED` reasons + `shield_courier_history_errors_total` → courier API down (assessment continues with 0). `review_requested` spikes → voice/advance flags off, telephony not configured, or no payments provider ready ("cannot be collected online": enable bKash under Payments → Providers). Parcels `needs_attention` → tracking failing `tracking_max_failures` times or courier-cancelled: refresh or re-book. Unallocated advances → late/duplicate payments: reinstate (override) or refund before `refund_due_at`. `shield.advance_fee.refund_overdue` → refund by hand (runbook payments.md §advance fee). |
| Legacy wallet advances | `Health().legacy_wallet_advances` (open / paid_refundable); run `shield.migrate_advance_payments` with `dry_run` first. |
| Kill switch | API 503, consumers and jobs pause; orders wait in `pending_verification` and are processed on release. Hooks answer 503 so providers retry (they are not persisted while killed — platform request). |
| Replay / repair | Dead letters replay safely (idempotent). `shield.reassess_order`, override, `POST /shipments/{id}/refresh`, `shield.flush_courier_cache`, `shield.backfill_network_from_orders` (after enabling sharing). |
| Jobs | `shield.voice_call` (5 attempts, unique per order+attempt), `shield.voice_poll`, `shield.advance_request`, `shield.advance_remind`, `shield.advance_expire` (last pull-to-verify first), `shield.advance_close_attempts`, `shield.advance_refund` (8 attempts), `shield.advance_refund_overdue`, `shield.advance_refund_check` (self-rescheduling while payments holds the refund pending; unique per refund and check), `shield.advance_recheck` (re-checks a workspace's open advances after its not-ready cap was tightened; one per workspace, coalesced; BUG-1014), `shield.dispatch_sla`, `shield.book_parcel` (6 attempts), `shield.track_parcel` (self-rescheduling), `shield.purge_network` (daily; also the device pseudonyms' 30 days), `shield.network_provenance` (hourly and at start-up; P2v §10.1; also labels rows without a branch, BUG-1460), `shield.label_branches` (continues that labelling while a backlog is left; one at a time, coalesced), `shield.calibration_snapshot` (daily; §10.3). |
| Calibration and weight changes | Read the snapshot first (console Shield → Calibration; ops module page → calibration card, the network and the workspaces counted by verdict; one workspace's figures through `GET /ops/v1/tenants/{id}/shield/calibration?reason=`, audited). Change an SRS-2 weight or switch `shield.device_reuse` on for a workspace only with a **ready** snapshot (≥ `calibration_min_labels` labels) as the baseline, and compare Brier skill per model version afterwards (fraud-scoring §9; ADR-0031). A Brier skill at or below 0 means the model does no better than the constant base rate: investigate before widening anything. |
| What can wake someone up? | Mass advance-fee / review decisions (SEV2, fraud-scoring §13): raise `high_threshold`, set `voice_exhausted_action = manual_review` or engage the kill switch. |

## 10. Security and privacy

### 10.1 Network provenance (P2v, 2026-12-07; D-746, NEW-13)

Found in review on 2026-12-07: `onOutcome` and `backfillNetwork` contributed every participating tenant's COD outcomes
to the shared network with no channel filter, so outcomes of orders imported from Shopify, Daraz, Amazon, the Meta
catalog or Whop reached other merchants' scores — against D-746 and the platforms' terms (Shopify API terms
2026-02-27, Amazon's data-protection policy, Meta's platform terms), which let their data serve that merchant only.
Now (`provenance.go`):

- **What reaches the network.** An order's provenance is `owletly` when it was taken on Owletly's own surfaces
  (closer conversations, checkout links, live sessions, POS, manual and web orders) — shared; the merchant's own
  **WooCommerce** shop only with shield setting `network_share_woocommerce` (the merchant shows the network notice on
  the shop; default off) and, since 2026-12-25, the notice version recorded on each order (§10.2); every other platform (`source.marketplace.platform`: shopify, daraz, amazon, meta_catalog,
  whop, google_merchant, …, or a `marketplace` order without its reference) — never. Outcomes (`network_outcomes`) and
  placements (`network_orders`, velocity) both follow it; the order's provenance is recorded in `order_origins` with
  the outcome or the assessment. Platform orders still count in the merchant's own history (Dl, Rl) and the merchant
  still receives network signals for them (give-to-get is about what it contributes).
- **Backfill** (`shield.backfill_network_from_orders`) contributes only native (and noticed WooCommerce) outcomes and
  reports `kept_local`.
- **Withdrawal of rows contributed before the fix.** Job `shield.network_provenance` (every hour, and once at start-up)
  takes the workspaces with unclassified outcomes or network-recorded assessments (`provenance_due()`), asks sales for
  each order (≤ 500 per workspace per pass) and withdraws the workspace's network rows of every order that may not be
  there (`net_withdraw_orders`: outcomes and placements of that contributor and order key; the network keys orders by
  HMAC, which SQL cannot compute, so this runs in Go). An order sales no longer has is `unknown` and withdrawn (fail
  closed). Global action `shield.withdraw_platform_contributions {tenant_id?, dry_run?}` (dangerous) runs it now;
  `Health()` shows `network_provenance_pending`.
- **Blacklist reports citing a platform order** (review 2026-12-08): a fake-order report that cites an order whose
  provenance may not reach the network (`report` → `resolveReportPhone` → `networkOrigin` / `networkEligible`) is
  filed **merchant-local** (`network_blacklist.shared = false`, audit `shared: false`): it counts for the reporting
  merchant — and is still verified from that merchant's own outcome — but never reaches other merchants. The privacy
  policy (§5.4) tells shoppers platform orders are never shared, and the platforms' terms let that data serve the
  merchant only. Reports filed before the fix exist only in the alpha's made-up network, which graduation purges.
- **Not covered** (founders' question, alpha-plan §11): a report filed by contact or by phone (no order cited) is
  shared like any report while a shopper notice version is recorded (§10.2), whatever channel the merchant first met
  the buyer on; closer conversations on Messenger / Instagram / WhatsApp count as Owletly's own surface, but since
  2026-12-25 their orders reach the network only when the shopper submitted them on a checkout page showing the notice.

Tests: `TestNetworkProvenance` (a Shopify-imported order never writes `network_outcomes` or `network_orders`; Daraz,
Amazon, the Meta catalog, Whop and Google likewise; WooCommerce only with the notice; backfill; the withdrawal of
earlier rows including an order sales no longer has; isolation of `order_origins`), `TestReviewRLSCoverageAndIsolation`
(forced RLS on the new table), `TestBlacklistReportOnAPlatformOrderStaysLocal` (a report citing a Shopify order is
verified but unshared; one citing a native order is shared).

### 10.2 Shopper fraud-check notice (public beta D1, 2026-12-25; D-1686)

`shield.network_sharing` was on by default with no notice shown to shoppers. The notice is now the EN and BN text of the
legal footer draft §3 ([shopper-page-footer.md](../../legal/drafts/shopper-page-footer.md), "How your information is
used"), and an order reaches the network only when its shopper was shown it in the version recorded as current
(`notice.go`). The pages show version `2026-12-25` since beta D6 (it also names the checkout page's device code, §10.3);
`2026-12-07` stays a known version, so orders taken under it keep their record, but only the version an operator
records as current is shared, and the WooCommerce snippet must be replaced by the current one:

- **Where it is shown.** Every shopper page: the checkout app's page frame (`Shell`, `lib/networkNotice.ts`) on
  checkout, advance-fee, order-tracking, try and play pages, whatever the shop's "Powered by" choice (the notice is
  about the network, not branding); shield's own advance page (`sa1.` links, BUG-1136) in its footer, Bangla first;
  the merchant's WooCommerce checkout through the PHP snippet of `GET /network-notice` (classic checkout hook and the
  checkout block, the shop's name from WordPress, the version as `data-owletly-notice-version`), which also writes
  the version it showed on each order (`woocommerce_checkout_create_order`, and the checkout block's
  `woocommerce_store_api_checkout_update_order_from_request`: order meta `_owletly_network_notice_version`).
- **What is recorded.** The checkout page sends `network_notice_version` with the submit (and the advance page with its
  consent); checkout stores it on the order's consent record (`checkout.consents.network_notice_version`, only a
  version the pages have shown, `contracts.KnownShopperNotice`) and answers it through `contracts.ShopperNotices`
  (the order's `checkout_submit` consent; an advance-page consent is not the order's notice: the order was taken
  before). A WooCommerce order carries the snippet's order meta through connect's import
  (`ExternalOrder.NoticeVersion` → `contracts.MarketplaceRef.NoticeVersion`, the sales order's
  `source.marketplace.notice_version`; sales keeps it only when it is a version the pages have shown, since the meta is
  the merchant's shop's text). shield keeps the version with the order's provenance (`order_origins.notice_version`,
  migration 0044); `noticeOf` also reads anything but a known version as none, so an odd value never reaches the
  column's CHECK and fails the order's assessment.
- **The rule** (`networkEligible(origin, notice, cfg)`): the platform-wide setting `network_notice_version` names the
  current version; an Owletly-native order is shared only when its notice is that version, a WooCommerce order only
  with `network_share_woocommerce` on and that version recorded on the order itself (the merchant's switch alone is no
  evidence: an order from an older snippet, or none, stays merchant-local); everything else (staff-entered, chat and POS orders,
  drafts confirmed before the notice, imports, seeded orders) stays merchant-local. Placements, outcomes, the backfill,
  the provenance pass and blacklist reports citing an order follow it; a report citing no order is shared only while a
  version is recorded. Migration 0044 cleared the network flag of every provenance row written before it.
- **The graduation rule** ("the default stays on only once a notice version is recorded; otherwise the flag flips to
  false at graduation"). shield is a `module.LiveEpochStarter` (`StartLiveEpoch`): the moment the database becomes
  live — the first migrate of a fresh data plane born live (`app.Migrate`, in the transaction that writes the epoch
  marker; the procedure of record, deploy.md §9) or a confirmed in-place graduation (`owletly alpha graduate
  --confirm`, in the run-once marker's transaction; reported as `live_epoch` and audited) — `shield.network_sharing`
  is switched off globally and for every workspace that has it on, unless the global `network_notice_version` is the
  version the pages show (`contracts.ShopperNoticeVersion`). A fresh data plane has nothing recorded, so it always
  starts with the flag off: the operator records the version, then switches the flag on
  ([alpha runbook](../../runbooks/alpha.md) §10). Live gate `shield.network_notice_recorded` (**not blocking**: graduation
  fixes it itself) reports the state: it passes when the recorded version is the pages', or when the flag is off
  globally and for every workspace, and warns otherwise (nothing is shared then either).
- **A new text** is a new version: `apps/checkout/src/lib/networkNotice.ts`, `contracts.ShopperNoticeVersion` and
  shield's copy change together (`TestShopperNoticeMatchesThePagesAndTheDraft` compares them with each other and with
  the draft's §3), and nothing taken under it is shared until an operator records it.

Tests: `TestOrderWithoutTheNoticeNeverReachesTheNetwork` (no notice, an older one, none recorded, WooCommerce with and
without the order's notice record, the backfill and a report), `TestNoticeFromTheCheckoutPageReachesShield` (the real
checkout, sales and shield: an order submitted without the version is assessed but never placed on the ledger),
`TestLiveEpochSwitchesNetworkSharingOffWithoutTheNotice`, platform `TestTesterWorkspacesAndGraduation` (the starters
run in the graduation's transaction) and cmd `TestMigrateWritesTheEpochOnceAndRefusesTheOtherModeInProd` (a fresh
live data plane starts with the flag off), connect `TestWooOrderCarriesItsShopperNotice`, commerce
`TestWooOrderCarriesTheShopperNotice`, `TestNetworkNoticeLiveGate`,
`TestNetworkNoticeVersionIsGlobalOnly`, `TestNetworkNoticeView`, `TestOwnAdvancePageShowsTheNotice`,
`TestNoticeEligibility`; checkout `TestNoticeVersionOnTheOrdersConsent`; the checkout app's `networkNotice.test.ts`.

**Courier switch (P2j, NEW-20, D-1077):** auto-dispatch books a courier for an order imported from a channel only
when the merchant switched automatic courier booking on for that connection (`contracts.ConnectPolicies`; off by
default; without connect, never); orders taken on Owletly are booked as before
(`TestChannelFulfilledOrdersAreNeverBooked`).

Raw phones exist only in sales/crm; shield stores `phone_hmac` (ADR-0010) in tenant tables and the network.
Network tables are reachable only through `SECURITY DEFINER` functions returning aggregates with the requester's own
rows excluded and the k-threshold applied (T22 privacy guard tested against SQL); contributor and order keys are
HMACs, so reporters and merchants stay anonymous; events carry no phone and no hmac for blacklist reports.
Give-to-get: non-participating tenants neither contribute nor receive (their reports count only for themselves).
**Provenance (P2v, §10.1):** only orders taken on Owletly's own surfaces reach the network; platform channels' orders
stay merchant-local. **Notice (D-1686, §10.2):** and only those whose shopper was shown the current fraud-check notice.
Erasure: `crm.contact.archived` (erasure) deletes the merchant's local traces and its own network contributions;
`shield.erase_network_phone` (ops) deletes a phone across the network. Webhooks: HMAC (simulators, telephony) or
provider tokens compared in constant time; unsigned updates are hints (pull-to-verify, D-057). Wallet payments are
accepted only after server-side execute/verify with amount and currency checks. Credentials are write-only; provider
endpoints (`*.base_url`, `webhook_base_url`) are operator-only so a merchant cannot point the server at an arbitrary
host (SSRF). Cached provider tokens (bKash id_token, Pathao access token) are keyed by a hash of the complete
credential set, so only the credentials that obtained a token reuse it. What-if simulations may narrow network
access but never widen it (a non-participating workspace reads nothing, whatever the simulated settings).

### 10.3 Device reuse and calibration (public beta D6, 2026-12-25; ADR-0031)

**DEVICE_REUSE (srs-2.1).** The checkout page keeps one random code per browser (apps/checkout `lib/deviceKey.ts`: 128
random bits in `localStorage`, nothing read from the device) and sends it with the order while it shows a notice version
that names it (legal footer draft §3, version 2026-12-25), and only for a workspace with `shield.device_reuse` on: the
flag (`contracts.FlagShieldDeviceReuse`) also decides collection, so the page payload's `rules.device_check` tells the
page to make and send a code there and nowhere else, and checkout drops a code sent otherwise (the notice's sentence is
conditional to match; 2026-12-26, the D6 review). Checkout keeps only the pseudonym `contracts.DeviceHMAC`
(HMAC with the PII pepper and the label `owletly:device:v1`) on the order's consent record. Where `shield.device_reuse` is
on (`device.go`), an assessment of an Owletly-native order reads it (`contracts.ShopperNotices.DeviceKey`, only under
such a notice) and counts the distinct other phone numbers the device placed orders with in
`device_reuse_window_hours`: the merchant's own (`assessments.device_hmac`) always, other merchants' through
`net_device_signals` only from ≥ `min_merchants` of them, the two sets united. Each of the merchant's own orders counts
with its latest assessment only (`ownDevicePhones`): an order whose phone number was corrected on an amended
re-assessment is one number, the corrected one; the network keeps one sighting per order (its placement). From `device_reuse_min_phones` numbers
on, `DEVICE_REUSE` adds `device_reuse_points_per_phone` per number (the first qualifying one included), capped at
`device_reuse_points_cap`; it follows `VELOCITY` in the reasons, the detail reads "this device placed orders with 3 other
phone numbers in 7 days", and the assessment's `inputs.device` carries the counts, never the pseudonym. The order's own
sighting reaches `network_devices` only where its placement reaches `network_orders` (provenance, the recorded notice,
participation). The workspace's assessments say `model_version = srs-2.1`; with the flag off shield reads and keeps
nothing and scores `srs-2`. Privacy: the code never leaves the browser except to checkout, which hashes it at once;
every copy of the pseudonym is forgotten 30 days after checkout's consent recorded it, when the order was taken (`DeviceKey`
answers that time with the pseudonym and shield keeps it on both copies, so a re-assessment does not restart the 30
days; `contracts.DeviceKeyRetention`: checkout's
`checkout.forget_device_keys`, shield's `shield.purge_network`; retention schedule R34); a phone's erasure, a contact's
erasure (the assessments' column here, and checkout's consents at once through `checkout__forget_erased_devices`, so a
re-assessment of the erased contact's order finds no pseudonym to copy back) and a withdrawn contribution take it too.

**Calibration (fraud-scoring §9 as built, `calibration.go`).** The daily job `shield.calibration_snapshot` (and the ops
action of the same key) computes, for every workspace with a recorded outcome, today's snapshot of the trailing
`calibration_window_days`: each finished order labelled with its last assessment before the outcome (prepaid orders and
seeded rows left out), stored as sums in `shield.calibration_snapshots` (one row per workspace and day; recomputing
replaces it) and announced by `shield.calibration.snapshot_computed`. The metrics are derived on read, so the network
view adds workspaces up exactly: Brier, its skill against μ(1 − μ), log loss, ECE over ten bins with Wilson intervals,
mean p against the observed rate, ROC-AUC, per decision band (the selective-labels caveat) and per model version.
`ready` from `calibration_min_labels`. Console: Shield → Calibration (`GET /v1/shield/calibration`). Ops: the shield
module page's calibration card (`GET /ops/v1/shield/calibration`: every workspace's latest added up and the
workspaces counted by verdict — none, gathering, skilled, unskilled — naming none, since one workspace's figures are
business data, and only from `contracts.CalibrationMinWorkspaces` (3) workspaces with labelled orders: below it the view
is `suppressed` and says only how many workspaces have a snapshot, because the sums of one or two would be theirs or one
audited read away from them) and a workspace's own figures (`GET /ops/v1/tenants/{id}/shield/calibration?reason=`, audited
`ops.tenant_data.viewed` with resource `shield.calibration`), both through `contracts.RiskCalibration`.

| Guarantee | Enforced by | Test |
|---|---|---|
| Off by default: srs-2, no device collected, read or kept; on: srs-2.1, own count (each order's latest assessment), the network count under the k-threshold, bounded points, the reason after VELOCITY | `evaluate`, `deviceSignalsTx`, `ownDevicePhones`, `net_device_signals`, `Score`; checkout `deviceCheck` | `TestDeviceReuseSignal`, checkout `TestDeviceKeyOnTheOrdersConsent`, `TestSRS2Vectors` (T34–T41, every srs-2 row under srs-2.1), `TestSRS2Invariants`, `TestReasonDetailsAndOrder` |
| The device is read only under a notice that names it, reaches the network only with the placement, never appears in the inputs, goes with an erasure and 30 days after the order was taken (also a re-assessment's copy) | `deviceKeyOf`, `persist`, `net_erase_phone`, `purgeNow`, `forgetDeviceKeys`, `net_purge_devices` | `TestDeviceReuseSignal`, `TestDeviceKeyRetentionRunsFromTheOrder`; checkout `TestDeviceKeyOnTheOrdersConsent` |
| The what-if takes `device_phones` | `evidenceOverride` | `TestDeviceReuseWhatIf` |
| Calibration labels, sums, metrics, readiness, one row per day, own workspace only, the network view (aggregates and counts by verdict, no workspace named, suppressed below 3 workspaces with labelled orders) | `calibrateTenant`, `calSnapshot.report`, `NetworkCalibration`, `CalibrationSpread.Add` | `TestCalibrationMetrics`, `TestCalibrationSnapshot`; ops `TestOpsShieldCalibration` |

## 11. Testing

`go test -p 2 ./internal/modules/shield/... ./internal/integrations/{courier,wallet,telephony}/...`
(integration tests need `OWLETLY_TEST_DATABASE_URL`).

- Unit: `scoring_test.go` (T01–T33, PRD-v1 arithmetic, recency table, rounding, 5 000-case property test, reason
  order/details, §11 table, settings schema/defaults/cross-field), `address_test.go` (bd-v1 parser).
- Integration (testkit, fakes embedding `contracts.Orders/Messenger/Contacts`): verification flows (auto, voice
  confirm/decline/new address, exhaustion → advance, cancel elsewhere), quiet hours, advance fee (public page,
  Nagad callback, IPN dedupe, SLA, refund, expiry, reminder, late payment, flags off), overrides and permissions,
  actions and the Risk port, dispatch (auto-dispatch, polling, webhook refusal, stale webhook, cancel + re-book,
  payouts), network SQL (T21/T22, own-row exclusion, give-to-get, RLS fence), blacklist lifecycle, stats,
  settings API (masking), tenant isolation, seed idempotency.
- Adapters: `httptest` servers for Steadfast, Pathao, RedX, bKash, Nagad (real RSA round trip), gateway; simulator
  determinism.
- Payments rail (2026-12-02): `advance_payments_integration_test.go` — shield with the REAL payments module and its
  simulator (decision paths, decline / retry / attempt expiry / advance expiry, refunds on cancellation incl. force
  majeure, overdue and the 60-day bKash window, a second payment kept and owed back with Nagad switched on, in-flight
  wallet completion + the migration action + isolation, legacy `collect_prepayment`, country-locked rules);
  `advance_books_integration_test.go` — real identity/books/stock/crm/sales/checkout/payments/shield/pulse, books and
  sales exactly-once under redelivery of both events, refund on cancellation; `compliance_test.go` (clamps, bounds,
  disclosures). The older integration tests run their advances on the deprecated wallet kind
  (`shield.UseLegacyWalletRail`, standing for in-flight attempts).

### 11.1 Review findings (bug log)

Independent adversarial reviews (2026-11-22, interrupted, R1–R9; continued 2026-11-27, R10–R18). Every fix has a
regression test that failed before it: `review_integration_test.go` (R1–R9), `review2_integration_test.go`
(R10–R16, R18), `integrations/{wallet,courier}/review_test.go` (R17).

| # | Severity | Bug | Fix | Test |
|---|---|---|---|---|
| R1 | medium | "Retry call now" in `retry_wait` placed nothing now: the job of attempt n+1 already existed with the same unique key | merchant retries get their own job key; the second job of an attempt is a no-op | `TestReviewRetryCallPlacesTheCallNow` |
| R2 | high | A merchant retry while a call was in flight discarded that call's conclusive answer (customer confirmed, order stayed in verification, customer called again) | a confirmed/declined result applies whenever the verification still waits for voice | `TestReviewAnswerOfInFlightCallSurvivesRetry` |
| R3 | high | Concurrent refund requests (double click) both reached the wallet | refund claim (`refund_started_at`) taken under `FOR UPDATE` before the wallet call; stable wallet idempotency key | `TestReviewConcurrentRefundsReachTheWalletOnce` |
| R4 | high | Switching wallets replaced the advance's payment id: a completed payment on the first wallet was captured and then 404'd (money taken, nothing recorded); a Nagad payment completed without callback was never pulled at expiry | `shield.wallet_payments` keeps every payment of an attempt; callbacks and the expiry pull find them; a second payment is kept unallocated | `TestReviewSwitchingWalletsNeverDropsAPayment` |
| R5 | medium | Open redirect: the public pay step stored any `https://` (or `http://localhost…`) `return_url` and the wallet callback redirected there | `return_url` restricted to Owletly's public origin or the payment link's origin, re-checked at redirect | `TestReviewReturnURLIsRestrictedToOwletlyOrigins` |
| R6 | high | Courier webhooks were routed by any body reference in map order, including the merchant ref (order numbers are identical across tenants): tenant B's webhook moved tenant A's parcel; the simulator deduplicated bookings across tenants | only courier-issued ids are registered/looked up, in fixed key order; simulator dedupe per tenant ref | `TestReviewCourierWebhookReachesTheOwningTenant` |
| R7 | medium | After a refunded advance the courier still collected total − advance | COD uses the advance net of refunds | `TestReviewRefundedAdvanceIsCollectedOnDelivery` |
| R8 | high (privacy) | `shield.net_signals` trusted the caller's `p_min_merchants`: any EXECUTE holder could read a single competitor's outcomes | the SECURITY DEFINER function enforces `greatest(2, p_min_merchants)` (0003) | `TestReviewNetSignalsEnforcesThePrivacyFloor` |
| R9 | coverage | No test proved RLS on every tenant table or the network-table fence | catalogue test: every shield table has forced RLS + policy (network tables: RLS, no policy), a second tenant sees no rows, the runtime role cannot read/write network rows | `TestReviewRLSCoverageAndIsolation` |
| R10 | high (privacy) | A non-participating workspace read the network through `POST /simulate {"settings": {"network_participation": true}}` (give-to-get bypass; `shield.read` is held by every role) | simulated settings may narrow network access, never widen it | `TestReview2SimulateCannotWidenNetworkAccess` |
| R11 | high (security) | SSRF: a merchant could set `credentials.*.base_url` (gateway over plain http to any host, e.g. the metadata endpoint) and `webhook_base_url` through `PUT /settings`; the server then sent requests with credentials there | these keys are operator-only on the merchant API (403 `setting_operator_only`; echoing the current value or null is allowed); values compared type-safely | `TestReview2ProviderURLsAreOperatorOnly` |
| R12 | medium | A report past `blacklist_report_ttl_days` stopped counting but stayed `active`: the merchant could never report the customer again (`POST /blacklist` returned the dead report; `net_blacklist_add` returned the expired network id) | status `expired` (0004); an expired report is closed on the next report, shown as expired, cannot be verified/withdrawn; `net_blacklist_add` drops expired rows first | `TestReview2ExpiredReportCanBeFiledAgain` |
| R13 | medium | Date-only `from`/`to` on `/stats` and `/assessments` were UTC midnights and `to` excluded its own day: a Dhaka merchant's day was shifted by 6 h and `from=to=<day>` was rejected (400) | calendar days are tenant-local (`timezone`) and inclusive; instants unchanged | `TestReview2DateFiltersUseTheTenantDay` |
| R14 | medium (money) | Reinstating an order after a late (unallocated) advance left it unallocated: the parcel was booked for the full total (advance paid twice), no dispatch SLA, the advance still offered as "to refund" | override `auto_approve` allocates the latest unrefunded late advance (audited `shield.advance_fee.allocated`, SLA from `paid_at`) | `TestReview2ReinstatingALatePaymentAppliesIt` |
| R15 | low | A late reminder job (backlog, kill switch released) messaged the customer to pay an already expired link | no reminder once the attempt's TTL elapsed | `TestReview2NoReminderAfterExpiry` |
| R16 | medium (security) | Masked credentials always showed the last 4 characters: short secrets (Pathao password, short tokens) were mostly revealed to every `shield.read` holder | only secrets ≥ 16 characters keep a 4-character hint; rune-safe | `TestReview2ShortSecretsAreFullyMasked` |
| R17 | high (security) | Provider token caches were keyed by base URL + `app_key` (bKash) / `client_id` + login e-mail (Pathao): another configuration with the same public-ish ids and wrong secrets got the cached token and could create payments/refunds or book parcels on the other merchant's account | cache key = SHA-256 of the complete credential set | `TestBkashTokenCacheRequiresTheFullCredentials`, `TestPathaoTokenCacheRequiresTheFullCredentials` |
| R18 | low | Override `voice_confirm` during `retry_wait` restarted the attempt count but placed no call (same unique-key fold as R1) | override gets its own job key | `TestReview2VoiceOverrideCallsNow` |

Reported, not changed (spec or other owners): `net_blacklist_add` still trusts the caller's `p_verified` (evidence
is checked in Go against `local_outcomes`; moving the check into SQL needs a design for non-participating reporters
whose evidence is not in the network ledger). In `delivery_charge` mode a delivery charge paid upfront is still asked
again as the advance (the base is not reduced by earlier payments: a product policy, BUG-0198 only caps the fee at
the amount due). Held advances across modules (BUG-1009, 2026-12-18; BUG-0199 was the courier-only mitigation):
shield announces a held payment with `shield.advance_fee.paid` (`unallocated: true`) and its reinstatement with
`shield.advance_fee.allocated` (`allocateLateAdvance`); sales keeps the money's rows (capture, refunds, lost
chargebacks, keyed by the payments attempt or, on the wallet rail, the advance) out of `paid_minor` / `due_minor` and
shows `held_minor` (`Totals.Held`); books keeps it a customer advance that never settles the invoice nor is forfeited.
Since BUG-1010 (2026-12-18) sales' `cod_collected_minor` follows the parcel's COD (`contracts.OrderDelivery`, §3
"Ledger at delivery").

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking |
|---|---|---|---|
| Platform does not expose the settings row `version` to modules | snapshot has `settings_hash` and `settings_version: null` | platform | report 2026-11-20 |
| Hooks of a killed module answer 503 instead of being persisted (D-059) | providers retry; ones with short retry windows may give up | platform | report 2026-11-20 |
| Courier telemetry overlaps local/network evidence (fraud-scoring §8.2) | confidence somewhat over-stated | shield | srs-3 |
| Steadfast/Pathao history endpoints are merchant-account features; Pathao create omits city/zone ids | `ErrUnsupported` → 0 evidence; Pathao may require ids for some stores | shield | live onboarding |
| `shield.recompute_local_outcomes` (fraud-scoring §13) needs an orders listing port | backfill covers network only | sales / shield | report |
| Calibration job and `shield.calibration.snapshot_computed` | not implemented in 0.2.0 | shield | next |

### 12.1 Changes from the UI review (2026-12-01)

- **Prepayment.** Setting `collect_prepayment`: an order whose `payment_method` is `prepaid` (the customer chose
  bKash / Nagad) with money due is asked for the full due amount through the advance flow (attempt mode
  `prepayment`, migration 0005) whatever the risk score; off, such orders are scored like COD. **Default off since
  2026-12-01 (ADR-0021, §12.2)**: online prepayment belongs to payments; this is the legacy wallet path, opt-in.

### 12.2 Online payments (ADR-0021, 2026-12-01)

- **payments owns online prepayment.** checkout's pay-first flow confirms an order only once payments captured its
  money and sales recorded it, so the order reaches `pending_verification` already fully paid. The SRS-2 prepaid
  short-circuit (`IsPrepaid`: paid ≥ total) then approves it with decision `auto_approve`, basis `prepaid`, history
  "shield: auto-approved (risk 0, fully prepaid)" — no voice call, no advance. Tested end to end through the real
  identity, books, stock, crm, sales, checkout, payments (bKash simulator), shield and pulse modules
  (`prepaid_flow_integration_test.go`), including the refund of a return through payments afterwards.
- **`collect_prepayment` default off.** The legacy wallet path keeps working when an operator turns it on (together
  with checkout's `legacy_wallet_methods`); `TestPrepaidOrderCollectsTheFullAmount` now enables it explicitly.
- **Due on closed orders.** sales reports `Totals.Due = 0` for refused / returned / cancelled orders (sales.md §3.4);
  `IsPrepaid` reads `paid ≥ total`, so a refused COD order is never mistaken for a prepaid one (outcome sharing). The
  demo seed rebuilds past assessments and parcels from `total − paid` (`dueAtConfirmation`), not from the closed
  order's `Due`.
- **Merchant wording.** Order-history reasons read "risk 70" (plus "new-customer policy", "reported by other shops",
  "fully prepaid" when a rule decided) instead of the internal basis code. Assessments carry `summary`: the delivery
  history behind the score ("24 refused or returned out of 30 parcels …; estimated refusal risk 70%") and the
  adjustments, since SRS-2 `reasons` list adjustments only and are empty for a history-driven decision. The counts
  are printed in whole parcels, "about" marking each weighted, decayed count that was rounded ("about 12 refused or
  returned out of about 16 parcels", "less than 1" for a trace; never "15.623 parcels"), and the console shows
  `summary` on the order's risk card and in the assessment's decision header (BUG-0299, 2026-12-12; "No individual
  reasons were recorded" only when a server sends no summary).
- **`POST /simulate`** validates `evidence` (counts ≥ 0, `q` in [0, 1]) and names settings errors with their
  request path (`settings.low_threshold`).
- **`GET /verifications`** answers `total`: the exact count of the state filter (e.g. `?state=manual_review`).
- **Cancelling a booking** before pickup: sales clears the dead parcel's tracking from the order (it stays
  `dispatched` under `dispatch_on = booking`, awaiting re-booking).
- **Demo seed.** Escalated orders place their unanswered calls between the assessment and the escalation (the
  order's `updated_at`), and seeded calls carry a Bengali script instead of a placeholder (fresh seeds).
- **Roles (§2).** `shield.dispatch.*` for the warehouse role expands to `shield.dispatch.manage`; with the viewer's
  `shield.read`, `/v1/identity/me` lists exactly those two.
- **Wallet simulator.** Outcomes follow the payer phone's last digit (0–6 completed, 7 failed, 8 cancelled,
  9 expired); demo customers whose numbers end in 7–9 exercise the failure paths on purpose.
- **D-064**: `Risk.Assess` refuses with `module_killed` while shield is killed.

### 12.x Bangladesh card contingency (2026-12-03, dormant)

D-585 / D-586: while the operator switch `payments.bd_card_contingency` is on and the merchant has enabled its own
SSLCommerz store, payments lists `sslcommerz` as usable and the advance-fee page offers it after the wallets:
`provider_options[]` entry `{name: sslcommerz, label: "Card (Visa / Mastercard)", refund_mode: api, note: "You pay the
shop directly on SSLCommerz's secure page…"}`; the refund disclosure says "the same card account" once paid by card or
while card is the only provider offered ("the same account you paid from" while the shopper still chooses, BUG-0589). The advance is
collected, verified and accounted exactly like a wallet advance (purpose `advance_fee`, books posts from
`payments.payment.*` only). A refund of a card advance is **pending** at payments until SSLCommerz reports it done
(the reconcile job polls the refund status), so the advance stays `paid` with its refund claim until
`payments.payment.refunded` arrives; the Bangladeshi refund clock keeps running meanwhile. Tests:
`advance_card_contingency_integration_test.go`.

**The shop's pages (2026-12-19, BUG-0600; checkout.md §3.7).** The advance page shield serves on checkout's link follows
checkout's two rules for the shop's pages, asked through the Links port's optional extension `contracts.ShopSite`
(`advance_shop_site.go`; a Links port without it, such as a test fake or no checkout at all, applies neither):
SSLCommerz's website review binds the page its card is offered on, so `sslcommerz` is left out of the usable advance
providers (`providers`, `provider_options`, the default pick and `…/pay`, 400 `provider` `invalid`) until checkout's
setup checklist is complete (`CardSiteReady`; with no other provider the advance goes to manual review, reason
"sslcommerz: the shop's details and policies are not complete"); and while the shop publishes terms, refund or privacy
policies, `…/pay` refuses with 422 `consent_required` until the order's payer has agreed to the versions published now
(`AdvanceConsent`, recorded by the page through checkout's `POST /public/v1/checkout/links/{token}/consent` before it
calls pay). An advance that can no longer be paid (paid, closed, expired, or its order no longer needs it) answers 409
`payment_closed` first, never a consent it could not use. The consent is recorded only through checkout's link, so the
refusal names that page (`payment_url`); an advance sent on shield's own `sa1.` link (checkout could not issue one at
the request) gets its checkout page then, kept on the advance (`link_url`, `link_jti`) like one issued with the
request, and `payment_url` is absent only while checkout still cannot issue it (review of 2026-12-19). Tests:
`advance_shop_site_integration_test.go` (`TestAdvancePageFollowsTheShopsSite`, `TestAdvanceConsentIsAskedWhereItCanBeGiven`).

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-11-20 | First implementation: SRS-2, verification state machine, advance fee (bKash/Nagad), voice (gateway), dispatch (Steadfast/Pathao/RedX), network SQL, blacklist, stats, settings API, payouts, demo seed | ADR-0009, D-046, D-049, D-057 |
| 2026-11-21 | Demo seed: voice-exhaustion escalation story for `advance_required` orders, realistic override reasons | — |
| 2026-12-01 | Online payments: `collect_prepayment` default off (legacy, opt-in), prepaid short-circuit through the real pay-first flow, seed reads `total − paid` | ADR-0021, §12.2 |
| 2026-11-22 | Independent review R1–R9 (retry/in-flight call races, refund claim, wallet switching, open redirect, webhook tenant routing, refunded advance COD, SQL privacy floor, RLS catalogue test); migration 0003 | §11.1 |
| 2026-11-27 | Independent review R10–R18 (simulate give-to-get, operator-only provider URLs, report expiry, tenant-local date filters, reinstated late advance, late reminder, short-secret masking, provider token cache keys, voice override); migration 0004; version 0.2.1 | §11.1 |
| 2026-12-01 | UI review: prepayment collection, merchant wording + assessment summary, simulate validation, verification totals, seed call timing/scripts; migration 0005 | §12.1 |
| 2026-12-02 | Advance fee on the payments integration (rail payments; wallet kind deprecated for in-flight attempts), exactly-once accounting via payments events, refunds on cancellation with the Bangladeshi refund clock, country-locked advance-fee rules + Bangla disclosures + `GET /compliance`, `shield.migrate_advance_payments`, Nagad as a disabled-by-default payments adapter; migration 0006; version 0.3.0 | ADR-0021 step 4, §3.1 |
| 2026-12-02 | Nagad first-class next to bKash (founders): enabled by default, the shopper chooses on the advance page, the attempt records the provider, Nagad refunds become pending manual refunds confirmed at payments | §3 (Nagad), founders 2026-12-02 |
| 2026-12-03 | Bangladesh card contingency (dormant): `sslcommerz` on the advance page as "Card (Visa / Mastercard)" with a who-is-paid note (`AdvanceProviderOption.note`); card advances and their (pending, then confirmed) refunds through payments | §12.x, D-585 / D-586 |
| 2026-12-04 | Owletly connect run 2: never books a courier for a marketplace order the channel ships itself (`source.marketplace.fulfilled_by_channel`): auto-dispatch skips it and a manual booking answers `409 channel_fulfilled` (the owner marks it ready to ship in connect); merchant-shipped COD marketplace orders reach shield's COD checks (sales `marketplace_cod_verification`) | [connect.md](connect.md), ADR-0025 |
| 2026-12-07 | Advance fees never offer Nagad (founders: Owletly's subscriptions only): the payments rail follows the pack (bKash); the deprecated wallet kind defaults to bKash and keeps "nagad" only to let an advance started before 2026-12-02 finish; migration `0007_nagad_subscriptions_only.sql` (`shield.remove_nagad_from_advances()`). The late-capture and second-payment review tests run on the SSLCommerz contingency instead of Nagad. `PurgeAlpha` (module.AlphaPurger) empties the network ledger through `net_stats` / `net_purge` for `owletly alpha graduate`. Tests: `TestAdvanceFeeNeverOffersNagad`, `TestAlphaPurgeEmptiesTheNetwork` | founders 2026-12-07, [alpha runbook](../../runbooks/alpha.md) |
| 2026-12-07 | P2v network provenance: only orders taken on Owletly's own surfaces (and, with the notice, the merchant's WooCommerce shop) reach the network; platform orders stay merchant-local; earlier contributions withdrawn by `shield.network_provenance` / `shield.withdraw_platform_contributions` (migration `0008_network_provenance.sql`, `order_origins`); setting `network_share_woocommerce`. P2j: auto-dispatch honours connect's per-connection courier switch. Version 0.4.0. Tests: `TestNetworkProvenance`, `TestChannelFulfilledOrdersAreNeverBooked` | D-746, NEW-13, NEW-20, alpha-plan §5 P2v, P2j |
| 2026-12-07 | P3-13 (D-1098): health `legacy_wallet_removal` {removable, last_paid_at, removable_after, open, paid} says when the deprecated wallet path may be deleted (nothing open, the newest paid wallet advance past bKash's 60-day refund window); migration 0041 `shield.legacy_wallet_last_paid()` (SECURITY DEFINER, dates only); `TestLegacyWalletRemovalWindow`, `TestLegacyWalletRemovalInHealth` | P3-13, D-1098 |
| 2026-12-12 | BUG-0198: the advance fee never exceeds the amount still due (`AdvanceFeeMinor(cfg, delivery, total, due)`, `DueUnknown` only for what-ifs, assess calls without an amount and the seed; capped again when an attempt is requested, since an assessment's fee may predate a payment). A live order's due of 0 is known: an order paid in full meanwhile (sales does not tell shield) is asked nothing and goes to manual review ("nothing is left to collect"); override `amount_minor` above the due, ৳0 included, answers 400 `exceeds_due`. Spec amendment recorded in fraud-scoring's header and ADR-0009 (`srs-2` kept: scoring unchanged). BUG-0199 (mitigated): the COD amount ignores held (unallocated) advances that sales counts in `paid_minor` (`codDue`, `heldAdvances`); windows and the delivery ledger effect in §3. Tests: `TestAdvanceFeeTable`, `TestAdvanceFeeNeverExceedsAmountDue`, `TestCODDue`, `TestCODIgnoresAHeldDuplicateAdvance`, `TestCODAfterReinstatingALateAdvanceSalesCounted` | [fraud-scoring](../fraud-scoring.md) §11, ADR-0009 |
| 2026-12-18 | BUG-1009: `allocateLateAdvance` publishes `shield.advance_fee.allocated`; sales holds unallocated advances out of `paid_minor` / `due_minor` (`held_minor`, `Totals.Held`) and books keeps them customer advances; `codDue` subtracts only the held money sales has not left out yet (`held − Totals.Held`). BUG-1001: `sa1.` advance tokens verify with `OWLETLY_LINK_SECRET_PREVIOUS` too. Tests: `TestCODDue`, `TestAdvanceAllocatedIsPublished`, `TestAdvanceLinkSurvivesRotation` | [event catalog](../event-catalog.md) §3.8 |
| 2026-12-18 | BUG-1010: at delivery the order is moved through `contracts.OrderDelivery.MarkDelivered` with the parcel's `cod_collected_minor`, so sales and books record what the courier collected and the courier receivable nets to zero at settlement. BUG-1011: an open advance is re-checked against the order's current due (and the not-ready cap) when the shopper pays, when the request is sent and before the reminder (`recapOpenAdvance` / `recapAdvance`): one asking too much is replaced through `startAdvance` (old payments attempts closed, new link and message, audit `shield.advance_fee.recapped`, metric `shield_advance_fee_total{state="recapped"}`), the pay call answers 409 `advance_amount_changed` (or `payment_closed` when nothing is due: manual review), the page does not resume the old attempt; an advance with any payments attempt already captured at payments (current or switched away from) is never recapped (sales may count it first). Review repair: the replacement's link is issued with the recap and named in the 409 (`payment_url`), because with checkout it revokes the shopper's link (`link_revoked` on reload), and apps/checkout goes to it (`?payment=changed`) and treats a dead view as closed; an advance found closed under its lock answers the stale pay click instead of resuming its attempt. Tests: `TestDeliveredCODComesFromTheParcel`, `TestOpenAdvanceIsRecappedWhenTheOrderIsPaidMeanwhile`, `TestRecappedAdvanceSendsThePayerToItsNewLink`, `TestCaptureOnASwitchedAwayAttemptIsNotPaidMeanwhile` | BUG-1010, BUG-1011 |
| 2026-12-18 | BUG-1014: re-assessing an order (`sales.order.amended`, `POST …/reassess`) re-checks its open advance against the amended order (`recheckOpenAdvance` → `recapAdvance`): a pre-order line swapped in caps it at the not-ready share, a lower total at the due, a prepayment above the cap goes to manual review; tightening the not-ready cap in `PUT /settings` enqueues `shield.advance_recheck`, which re-checks every open advance of the workspace. Sales marks an oversold marketplace import `HasPreOrder` until it wins its stock (`ReserveImportedOrder`). BUG-1021: `POST /advance-payments/{id}/record-refund` records a refund made outside Owletly of an advance Owletly cannot refund (response-only `refund_outside`; event `shield.advance_fee.refunded` with `recorded_outside`; audit `shield.advance_fee.refund_recorded`; metric `shield_advance_fee_total{state="refund_recorded"}`), clearing the refund clock once nothing is held; the 422 `refund_outside_owletly` / `refund_window_closed` messages and the console card point at it. Tests: `TestAmendingAnOpenAdvanceOrderRecapsIt`, `TestTighterNotReadyCapRecapsOpenAdvances`, `TestRecordOutsideRefundClearsTheClock`, `TestRecordOutsideRefundOnlyWhenOwletlyCannotRefund`, `TestRecordOutsideRefundOfAWalletRest`; sales `TestImportOrderOversoldIsRecorded` | BUG-1014, BUG-1021 |
| 2026-12-18 | BUG-0490: an international address (a workspace outside Bangladesh: city, region, postcode, no district) is never sent to owletly-brain to guess a Bangladeshi district (`needsBrain`); the address-quality score q is still bd-v1, so such an address scores low on the district and thana terms (open: an international address-quality model, founders) | fraud-scoring §3.6 |
| 2026-12-19 | BUG-1014 (review): `sales.order.amended` is re-assessed (and its open advance re-checked) also for `delivery_method` (a switch to pickup), `total` (a channel's total-only reduction of an import), `recalculated`, and whenever `total_before_minor` ≠ `total_after_minor` (`amendedRelevant`); an operator's change of a not-ready cap key in the ops console (`ops.setting.updated`, subscription `advance_recheck_settings`) enqueues `shield.advance_recheck` for the workspace, or, on the global layer, for every workspace holding an open advance (migration `0043_open_advance_tenants.sql`). Sales keeps `has_pre_order` on an import awaiting its stock through every edit. Tests: `TestAmendmentsLoweringTheTotalRecapTheAdvance`, `TestOperatorCapChangeRecapsOpenAdvances`, `TestAmendedRelevant`; sales `TestOversoldImportStaysNotReadyWhenAmended` | BUG-1014 |
| 2026-12-19 | BUG-1016: `shield.advance_refund_check` announces a failed or merchant-pending refund of any advance still owed back (`owedBack`: cancelled order, late / duplicate / mismatching payment, or a refund clock), not only clocked ones, so outside Bangladesh a pending refund that later fails reaches the owners like one refused at once (`refund_due` with `automatic: false`, `due_at` null). Tests: `TestFailedPendingRefundIsAnnouncedWithoutAClock`, `TestOwedBackDoesNotNeedARefundClock` | BUG-1016 |
| 2026-12-19 | BUG-1020: the merchant-facing reason details are plain words: `POOR_ADDRESS` "address looks incomplete (district, area or road missing)", `NEW_CUSTOMER` "no delivery history yet" or "little delivery history (about N parcels delivered or refused)" in whole parcels as the summary counts them, instead of "address quality 0.43 < 0.50" and "D+R = 0.7929 < 2"; D, R and q stay in `inputs`. Assessments stored earlier keep their rows and are worded the same way in API answers (`Assessment.plainReasons`). Tests: `TestReasonDetailsArePlainWords`, `TestStoredFormulaDetailsAreShownInPlainWords` | [fraud-scoring](../fraud-scoring.md) §5 |
| 2026-12-19 | BUG-1021 (review): on the deprecated wallet rail a paid bKash advance past its 60-day refund window and a paid Nagad advance (the Nagad wallet connection has no refund call) are refunded outside Owletly and recorded: `refund_outside` is `refund_window_closed` / the new `no_refund_api`, `POST …/record-refund` accepts them, and `POST …/refund` refuses them (and the rest after a partial wallet refund, `refund_outside_owletly` instead of `not_refundable`) before claiming the refund or calling the wallet, so the automatic refund announces the refusal. The wallet simulator still refunds Nagad; shield no longer asks it. Tests: `TestRefundOutsideReason`, `TestRecordOutsideRefundOnTheWalletRail`; the wallet-refund tests pay with bKash | BUG-1021 |
| 2026-12-19 | BUG-0600 (review): the advance page follows checkout's rules for the shop's pages through `contracts.ShopSite`: the SSLCommerz card is offered and paid only while the shop's setup checklist is complete, and `…/pay` refuses with 422 `consent_required` until the order's payer agreed to the shop's published terms, refund and privacy policies (the versions published now). Second review: a closed advance answers 409 `payment_closed` before `consent_required`, and the refusal names the checkout page to agree on (`payment_url`), issued then for an advance sent on shield's own `sa1.` link. Tests: `TestAdvancePageFollowsTheShopsSite`, `TestAdvanceConsentIsAskedWhereItCanBeGiven` | BUG-0600 |
| 2026-12-22 | BUG-1092 / BUG-1108: on the deprecated wallet rail a bKash refund whose answer was lost (`wallet.ErrRefundOutcomeUnknown`, maybeSent) is never sent again: `refundAdvance` keeps the refund claim, marks the advance `failure_code = refund_outcome_unknown` and publishes `refund_due` as `refund_manual_required` with `refund_mode: api` (notify's look-in-the-panel wording); `transient()` no longer retries it (the `shield.advance_refund` job stops at one bKash call); every further `…/refund` answers 422 `refund_outside_owletly` with `refund_outside: refund_outcome_unknown`, and `record-refund` records what the panel shows at once (the claim does not block it); the SDK's `AdvanceRefundOutside` and the console's `refundOutsideText`, the card's refund-clock line and the record dialog carry the reason with look-first wording (never "refund the customer from your bKash merchant panel", a second refund). BUG-1136: shield's own `sa1.` link renders a shopper page for browsers (`advance_page.go`); the wallet-rail view carries the disclosures too. Tests: `TestBUG1092WalletRefundWithLostAnswerIsNeverSentTwice`, `TestBUG1108AutomaticWalletRefundWithLostAnswerIsNotRetried`, `TestBUG1136ShieldsOwnAdvanceLinkIsAShopperPage`, wallet `TestWalletSimulatorLosesTheRefundAnswer`; console `labels.test.ts` (refund outside Owletly), `advanceRefundLost.test.tsx` (a wallet-rail refund whose answer was lost) | BUG-1092, BUG-1108, BUG-1136 |
| 2026-12-25 | Public beta, tracks D1 and D2 (D-1686, D-1683): the shopper fraud-check notice (§10.2) — `networkEligible` also requires an order taken under the notice version recorded as current (global-only setting `network_notice_version`, read from checkout's consent record through `contracts.ShopperNotices`; migration 0044 `order_origins.notice_version`), shield's own advance page shows it, `GET /network-notice` with the WooCommerce snippet, live gate `shield.network_notice_recorded`; `shield.voice_enabled` defaults to off and the manual call queue (§3.2): `POST /orders/{id}/manual-call`, `GET /orders/{id}/call-script`, no automated retry while voice is off, manual calls unmetered. The call script's facts now use owletly-brain's field names (`shop_name`, `items[].quantity`, `cod_amount_minor`, `address`), so the script names the shop and reads the order. Tests in §3.2 and §10.2 | D-1686, D-1683, beta plan D1, D2 |
| 2026-12-25 | Public beta, track D6 (ADR-0031): the device-reuse signal `DEVICE_REUSE` of `srs-2.1` behind `shield.device_reuse` (off by default; settings `device_reuse_*`; `device.go`; the device pseudonym from checkout's consent through `contracts.ShopperNotices.DeviceKey`; `assessments.device_hmac`, `network_devices`, `net_device_signals` with the k-threshold; kept 30 days) and the calibration programme (`calibration.go`: daily `shield.calibration_snapshot`, `calibration_snapshots`, `shield.calibration.snapshot_computed`, `GET /calibration`, `contracts.RiskCalibration` for ops; settings `calibration_*`); migration `0045_device_reuse_calibration.sql`; the erasures, the provenance withdrawal and the alpha purge take the device sightings. Tests in §10.3 | ADR-0031, beta plan D6 |
| 2026-12-26 | D6 review: the workspace's checkout pages collect the device code only while `shield.device_reuse` is on (`contracts.FlagShieldDeviceReuse`, checkout's `rules.device_check`; the notice's device sentence is conditional); an erased contact's device pseudonyms go from checkout's consents at once (`checkout__forget_erased_devices`); the own device count takes each order's latest assessment only (a corrected phone is one number); the ops network calibration view counts workspaces by verdict and names none (`contracts.CalibrationSpread`). Tests: `TestDeviceReuseSignal` (the corrected phone), `TestCalibrationSnapshot` (no workspace named), checkout `TestDeviceKeyOnTheOrdersConsent`, ops `TestOpsShieldCalibration` | ADR-0031, D-1686 |
| 2026-12-26 | D6 second review: a device pseudonym's 30 days run from the order's consent on every copy — `contracts.ShopperNotices.DeviceKey` also returns when the consent recorded it, the assessment keeps it (`device_recorded_at`) and so does the network sighting (`recorded_at`, `net_record_device` takes it), and `shield.purge_network` blanks and deletes by it (migration `0046_device_recorded_at.sql`), so an order re-assessed on day 29 no longer keeps its copy until day 59; the ops network calibration view shows its sums and verdict counts only from `contracts.CalibrationMinWorkspaces` (3) workspaces with labelled orders (`suppressed`, `contributing`, `min_workspaces`). Tests: `TestDeviceKeyRetentionRunsFromTheOrder`, `TestCalibrationSnapshot` (suppressed with one and two workspaces), checkout `TestDeviceKeyOnTheOrdersConsent`, ops `TestOpsShieldCalibration`, apps/ops `ShieldCalibrationCard.test.tsx` | ADR-0031, R34 |
| 2026-12-25 | Public beta D1 / D2 review: the graduation flip is code, not an operator step — `StartLiveEpoch` (`module.LiveEpochStarter`, run by the first live migrate and by a confirmed in-place graduation) switches `shield.network_sharing` off unless the pages' notice version is recorded; `shield.network_notice_recorded` no longer blocks and the rehearsal asserts it. WooCommerce orders are shared on per-order evidence (the snippet writes `_owletly_network_notice_version`, connect carries it to `source.marketplace.notice_version`), not on the merchant's switch alone. The manual call names the attempt it marks (409 `attempt_already_marked`; the SDK adds an Idempotency-Key); review rows carry the server-normalised number (`GET /verifications?include=call`); the console call drawer keeps a note per order. Tests: `TestLiveEpochSwitchesNetworkSharingOffWithoutTheNotice`, `TestReviewRowsCarryTheNormalisedNumber`, `TestManualCallMovesTheVerificationLikeAnAutomatedOne` (a repeated mark, a replayed key), the WooCommerce cases of `TestOrderWithoutTheNoticeNeverReachesTheNetwork`; console `manualCall.test.tsx` | D-1686, D-1683, beta plan D1, D2 |
| 2026-12-25 | Public beta D1 / D2 second review: a WooCommerce order's notice meta counts only when it is a version the shopper pages have shown (`contracts.KnownShopperNotice`, in sales' import and in `noticeOf`): a merchant value such as `V2` no longer violates `order_origins.notice_version`'s CHECK and dead-letters the order's assessment or fails the backfill. The review list treats another branch's order (403 `branch_forbidden`) as expected, without a warning; the console reloads the queue after a refused mark and the drawer follows the fresh row. Tests: the malformed-meta cases of `TestOrderWithoutTheNoticeNeverReachesTheNetwork`, `TestManualQueueKeepsToTheCallersBranches`, connect `TestWooOrderCarriesItsShopperNotice`, console `manualCall.test.tsx` (a refused mark) | D-1686, D-1683, beta plan D1, D2 |
| 2026-12-25 | Public beta, track B3: auto-dispatch never books a courier for a counter sale of owlERP POS (channel `pos` with `source.pos_sale_id`; it passes `ready_for_dispatch` on its way to delivered at the counter), and shield never assesses one (sales approves it at confirmation; a counter sale seen `pending_verification` gets no score, call or SMS). Test `TestCounterSalesAreNeverBooked` | [pos.md](pos.md), [ADR-0029](../../adr/0029-branches-branch-scoped-roles-and-pos.md) |
| 2026-12-26 | Public beta A13 part 1: Owletly's voice gateway as the `telephony.gateway` provider for workspaces without their own (platform credentials, all or none; no `from` in the request), owletly-brain's structured script in the call request, `agent` / `wrong_person` / an address change without an address to the manual queue; voice still off by default | §3.3, D-1683, D-1676 |
| 2026-12-26 | Public beta A13 part 2: the call's Bangla voice is owletly-brain's (`/v1/tts` with the self-hosted TTS provider once it passed the word-accuracy gates; espeak-ng otherwise); the result names the voice; no module code changed, voice still off by default | §3.4, ADR-0032, D-1683, D-1685 |
| 2026-12-26 | Phase-5 follow-ups (F3): shield's lists and single reads keep to a branch-scoped caller's branches (`branch_id` on assessments and verifications, migration 0047, labelled from the order for older rows; BUG-1460) and `/stats` and `/calibration` refuse them (BUG-1502); a voice gateway's own quiet hours (422 `quiet_hours` with `retry_at`, `telephony.QuietHoursError`) postpone the same attempt instead of counting a failed one, three times at most before the manual queue (BUG-1509); a prod server left at the development `webhook_base_url` uses owletly-core's public API origin for its callbacks and advance links (BUG-1511); the fallback call script's key 3 asks for a person, as owletly-brain's does (BUG-1508). Review: the console's Order risk overview and Calibration page no longer ask a branch-scoped member for the figures (they explain instead; the Calibration tab is hidden); a backlog of unlabelled rows is continued by `shield.label_branches` instead of one bounded run an hour; a `port` assessment is written with its order's branch and older ones are labelled from their order (migration 0048); a single read whose order has no labelled shield row asks sales for its branch as the caller (an unassessed prepaid order opens from Dispatch for its branch's manager); the follow-up's requests merge workspace by workspace; the call's token hold is freed when the third quiet-hours refusal sends the order to the manual queue; customer reports stay workspace-wide by design. Tests `TestShieldListsKeepToTheCallersBranches`, `TestOrderViewOfAnUnassessedOrderKeepsToTheCallersBranches`, `TestAdvancePaymentsKeepToTheCallersBranches`, `TestBranchLabellingFinishesABacklog`, `TestBranchLabellingRequestsMerge`, `TestGatewayQuietHoursIsNoAttempt`, `TestGatewayQuietDelay`, `TestWebhookBaseOnAProdServer`, integrations/brain `TestFallbackVoiceScriptKeysMatchTheBrains`, console `overview.test.tsx`, `calibration.test.tsx` | BUG-1460, BUG-1502, BUG-1508, BUG-1509, BUG-1511 |

### Network erasure (beta E7, 2026-12-23)

`erase.go`: the ops action `shield.network_erase_phone` (alias `shield.erase_network_phone`) removes one phone's
pseudonym from the network ledger on a verified data-subject request — by number or by `phone_hmac` — and audits the
request reference with a prefix of the pseudonym, never the number (`shield.network.phone_erased`).
[security.md §6.7](../security.md#67-privacy-requests-as-built-beta-e7-2026-12-23), [runbooks/privacy.md §4](../../runbooks/privacy.md).
