# checkout — owlKEEPER · Checkout module

> Status: Living · Owner: checkout team · Created 2026-11-19 · Last reviewed 2026-12-02 (country-locked tax label)
> Manifest: `services/core/internal/modules/checkout/module.go` · Version: 0.2.0 · Tier: suite

## 1. Purpose

checkout turns a chat message into an order. It issues **signed, expiring, revocable public links** — a prefilled
cart from closer, a private stock-locked cart from live, an advance-fee payment page from shield, a tracking page
for the customer — and serves the **public checkout API** behind the mobile page (`apps/checkout`, route
`/o/<token>`): show the cart with live prices, price delivery by district, take name / phone / address / payment
choice, create the order through sales, and answer "what happens next" while shield decides. The merchant side lists,
creates and revokes links and reads the open → submit conversion funnel.

Since ADR-0021 (2026-12-01) the page also takes **online prepayment** ("pay first", §3.5): the payment choices follow
the workspace's country pack (Bangladesh: cash on delivery + bKash; elsewhere: card through Stripe) and a customer
who pays online is sent to the provider's hosted page; the order is confirmed only when payments reports the capture.

Out of scope: moving money (attempts, refunds, webhooks belong to **payments**; checkout only opens attempts through
`contracts.Payments`, follows their events and shows their state; the legacy advance-fee state machine belongs to
shield), fraud scoring (shield), order lifecycle and prices (sales, stock), messages (closer). checkout never prices anything itself: every number on the page comes from
`contracts.Orders.QuoteOrder` / `Catalog.QuotePrice`.

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `checkout` / `keeper` / `owlKEEPER · Checkout` |
| Colour | `#F26B0F` |
| DependsOn | `sales` (D-027: orders are the whole point; stock and crm are reached lazily through `contracts.Catalog` / `contracts.Contacts` and are optional at runtime — see §6) |
| Permissions | `checkout.read` (every role incl. viewer) · `checkout.link.manage` (sales, admin, owner — rbac grants `checkout.*` to sales). The shareable `url` of a link is a bearer secret and is returned only to holders of `checkout.link.manage` · `checkout.settings.manage` (sales, admin, owner): the checkout settings a workspace owns, the "Powered by Owletly" line (D-587) and, since 2026-12-19, the shop's details and policies on its pages (§3.7, BUG-0600) |
| Settings | `link_ttl_hours` 72 · `order_status_ttl_hours` 720 · `advance_fee_link_ttl_hours` 24 · `max_link_ttl_hours` 2160 · `allow_qty_edit` true · `max_qty_per_line` 10 · `max_cart_lines` 30 · `payment_methods` ["cod","bkash","card"] · `legacy_wallet_methods` false · `online_hold_grace_minutes` 15 · `require_address_area` false · `public_base_url` "" · `link_path_prefix` "/o" · `merchant_name` "" · `logo_color` "" (neutral page) · `show_powered_by` true · `submit_attempts_per_hour` 20 · `quote_requests_per_hour` 120 · `status_poll_seconds` 5 · `purge_after_days` 90 (§8) |
| Flags | `checkout.vouchers` (default on) — show the voucher field; also needs `sales.vouchers` and the play module (owlKEEPER vouchers) |
| Actions | `checkout.revoke_link` `{link_id, reason?}` (tenant) · `checkout.purge_expired_links` `{older_than_days?, dry_run?}` (tenant, **dangerous**) |
| Publishes | `checkout.link.issued`, `checkout.link.opened`, `checkout.link.completed`, `checkout.link.expired`, `checkout.link.revoked`, `checkout.submission.received` ([catalog §3.7](../event-catalog.md)) |
| Consumes | `live.lock.expired`, `live.lock.released` → `checkout__revoke_link` · `sales.order.cancelled` → `checkout__revoke_for_cancelled_order` (also closes a pay-first order's open payment) · `shield.advance_fee.paid` → `checkout__complete_advance_link` · `shield.advance_fee.expired` → `checkout__revoke_expired_advance_link` · `payments.payment.captured` / `.failed` / `.expired` / `.cancelled` → `checkout__online_payment` (§3.5) · `crm.contact.archived` (reason `erasure`) → `checkout__forget_erased_devices` (the device pseudonyms of the contact's orders, §3.7, beta D6) |
| Integrations | None (payment providers are payments'; the page sends the customer to the provider's hosted page payments returns) |
| Metrics | `checkout_links_issued_total{purpose}`, `checkout_link_opens_total{purpose}`, `checkout_submissions_total{outcome}`, `checkout_links_revoked_total{reason}`, `checkout_links_expired_total{purpose}` |

## 3. Domain model

### 3.1 Links

A **link** is one row of `checkout.links`. Its **purpose** says what the customer can do with it (constants live in
`contracts/links.go`); its **kind** says what it points at:

| Purpose | Kind | Issued by | What the page does |
|---|---|---|---|
| `checkout` | `cart` (prefilled lines; order created on submit) or `order` (a draft order to confirm) | closer, staff (`POST /v1/checkout/links`) | the order form |
| `live_checkout` | `cart` + `reservation_ref` (the live stock lock) | live | the order form; the order **adopts** the lock instead of reserving twice; the link dies with the lock |
| `advance_fee` | `order` + amount | shield | the advance-fee page (amount, wallet choices); completed when shield reports the fee paid |
| `order_status` | `order` | checkout itself after a submit; staff | tracking page: status, courier, tracking id |

A link's **state** is derived, never stored: `revoked` (wins over everything) → `submitted` (used: `uses >= max_uses`,
a used link stays `submitted` after its expiry because it still leads to the order status) → `expired` (clock) →
`open`.

```mermaid
stateDiagram-v2
    [*] --> open: IssueOrderLink
    open --> submitted: submit accepted / advance fee paid
    open --> expired: expires_at passes (sweep stamps expired_at, announces once)
    open --> revoked: staff, ops action, live lock gone, order cancelled, superseded
    submitted --> [*]: status link keeps working until its own expiry
    expired --> [*]: purged after purge_after_days
    revoked --> [*]
```

### 3.2 Tokens

A token is **one URL-safe string of 71 characters** over 53 bytes (`platform/linktoken`, shared with play and try,
each under its own key domain; `newSigner` in `service.go` signs in the domain `checkout`):
`version(1) | link id(16) | tenant id XOR keystream(16) | expiry(4, unix s) | MAC(16)`, base64url without padding.

* The MAC is `HMAC-SHA256(derived key, bytes 0..36)[:16]`, derived from `OWLETLY_LINK_SECRET` with domain separation;
  verification is constant time (`hmac.Equal`) and every structural failure (length, version, MAC) returns the same
  opaque error.
* A public request has no credential and every table is under forced RLS, so the **tenant must travel with the
  token**. It is masked with a per-link keystream (`HMAC(maskKey, version|link id)`), so neither tenant id nor order
  id is readable from a link; the order id is not in the token at all.
* The token is a pure function of `(link id, tenant id, expires_at)` and the secret. It is **never stored**: the row
  keeps `token_hash` (sha256) as a defence-in-depth check, and the URL is re-derived whenever it must be shown again
  (idempotent issue, status polling, the console). Token ≡ row is enforced on every request.
* Expiry is signed (a forged longer lifetime fails the MAC) and truncated to whole seconds; the row's `expires_at`
  must agree.
* Rotation (BUG-1001, 2026-12-18): tokens are signed with `OWLETLY_LINK_SECRET` and verified with it, then each
  `OWLETLY_LINK_SECRET_PREVIOUS`. A link shown again after a rotation is re-derived with the new secret, so it is not
  the token fingerprinted at issue: the row accepts its stored fingerprint **or** its own id, tenant and expiry
  re-derived under a listed secret (`signer.Derives`), so a reissued link (new expiry) never takes its old token back.

### 3.3 Invariants

| Invariant | Enforced by | Test |
|---|---|---|
| The token reveals neither tenant nor order id; any tampering, truncation or foreign secret is the same 404 | `signer.Verify` | `TestTokenRoundTrip`, `TestTokenHidesTenantAndOrder`, `TestTokenRejectsTampering`, `TestDeadLinks` |
| A signed expiry cannot be extended; the boundary is exact | MAC covers the expiry | `TestTokenExpiryBoundary`, `TestTokenExpiryIsSignedAndTruncatedToSeconds` |
| A link produces at most one accepted submission, however many times a flaky phone retries or two taps race | partial unique index `submissions_accepted_uq` + `SELECT … FOR UPDATE` on the link row | `TestSubmitConcurrentlyCreatesOneOrder`, `TestSubmitCreatesOrderAndIsIdempotent` |
| The order exists **iff** the link is marked used: sales joins the submit transaction (`db.WithTx`); a rejection rolls the whole attempt back and is recorded separately | `service.Submit` | `TestRejectedSubmissionKeepsOrderTxClean`, `TestServerErrorsOnSubmitAreNotRecordedAsCustomerRejections` |
| The same customer (same phone, any format) retrying gets the original answer; anyone else gets 409 `link_used` and learns nothing about the order | `phone_hmac` on the submission | `TestOnlyTheCustomerWhoOrderedGetsTheReplay` |
| A customer can only change what the merchant put on the link: quantities within `max_qty_per_line`, removal only when `allow_qty_edit`, a variant only of a template line, at least one line left | `pickLines` | `TestPickLines`, `TestSubmitLineRules`, `TestQuantityBeyondTheMaxIsRejectedAndTheSettingIsLive` |
| Only a plain cart link is editable: a draft-order link confirms the order as typed, and a link backed by a stock reservation (live lock) sells exactly what the reservation holds, because sales adopts the reservation without reserving again and commits it as is at dispatch | `lineRuleFor` | `TestReviewLiveLinkQuantitiesAreFixedByTheLock` |
| A reference that is matched later (`reservation_ref`, `conversation_id`) is stored exactly as it is matched: trimmed once (`normRef`), refused when too long or containing control characters, never silently rewritten | `normRef` in `planLink`, `RevokeLinksFor`, the `live.lock.*` consumer | `TestReviewReservationRefsAreMatchedAsStored`, `TestReviewNormRef` |
| A draft-order link exists only for a draft that has a phone (the link can change the address, not the customer); outside Bangladesh, where the phone is optional, also for one without (§3.6) | `checkReferences`, `baseLines`, `place` | `TestReviewDraftOrderLinkNeedsAPhoneOnTheOrder`, `TestInternationalSavedDetailsAndDraftWithoutPhone` |
| Outside Bangladesh the page never lists Bangladesh's districts or prices the Dhaka zones: the international address is checked against the rules of a country the merchant ships to and delivery is the merchant's shipping or pickup; Bangladesh is unchanged (§3.6) | `service.form`, `normalizeInternational`, `addressform.Normalize`, `quoteMethod` | `TestInternationalCheckoutPage`, `TestInternationalCheckoutSubmit` |
| Page totals never add amounts in different currencies | `fillOrderable` (`currency_mismatch`) | `TestReviewPageNeverAddsDifferentCurrencies` |
| One live link per thing sold: an advance fee or tracking link per order, a live link per stock reservation; re-issuing returns the live one or supersedes it | advisory lock + `activeByRef` | `TestAdvanceAndLiveLinksAreIdempotent` |
| A dead link (expired, revoked) never creates an order | `resolve` + the row lock in submit | `TestDeadLinks`, `TestEventConsumers` |
| Public payloads never contain a full phone, a street address, an order id or a tenant id; events never contain the token | masking helpers, DTOs | `TestIssueAndPublicView`, `TestStatusEndpoint`, `TestSubmitCreatesOrderAndIsIdempotent`, `TestMasking` |
| A price the customer was shown but that changed answers 422 `price_changed` instead of surprising them | `checkExpectedPrices` + sales' own check | `TestSubmitLineRules` |
| Another tenant can neither see, resolve nor revoke a link | forced RLS + token tenant check | `TestTenantIsolation`, `TestReviewRLSOnEveryCheckoutTable` (every table in schema `checkout` has `tenant_id` and ENABLE + FORCE RLS; a second tenant reads and updates zero rows) |
| A paid advance fee completes its link even when the payment is confirmed after the link's lifetime; the sweep then never announces it as expired | `completeByOrder` (newest unused link when none is alive) | `TestReviewLateAdvancePaymentStillCompletesTheLink` |
| ... but a second "paid" for the same order never turns an older attempt that simply ran out into a paid one | `completedFor` in `completeByOrder` | `TestReview2SecondPaidEventDoesNotPayAnOlderAttempt` |
| Only a payment shield **applied to the order** completes an advance-fee link: `shield.advance_fee.paid` with `unallocated: true` (an older attempt paid after a newer one, a wrong amount, a second payment) leaves the current link payable | `onAdvanceFeePaid` | `TestReview3UnallocatedAdvancePaymentLeavesTheLinkPayable` |
| A used link outlives its token's expiry (page, replay, status, quote = 409) for as long as the tracking link issued at submit lives (`order_status_ttl_hours` from the submission); an unused link dies with its token; `Links.ResolveLink` keeps "expired = error" | `resolve` (`UsedAfterExpiry`, `usedLinkUntil`) | `TestReview2UsedLinkOutlivesItsTokenExpiry` |
| The status token handed back (submit, replay, used-link page) is the order's **live** tracking link: the newest unrevoked, unexpired `order_status` link of the order, else the one issued from the link | `store.liveStatusLink` | `TestReview2StatusTokenIsTheOrdersLiveTrackingLink` |
| A draft-order link shows, quotes and price-checks the draft's own unit prices, order discount and (fixed) delivery charge, because confirming keeps them | `fillOrderable`, `draftDelivery`, `draftTotals`, `checkExpectedPrices` | `TestReview2DraftLinkShowsTheDraftsOwnPrices` |
| A draft-order link offers no payment choice (Orders cannot change a draft's method); quote, submission record and events carry the order's own method | `PublicView`, `Quote`, `Submit` | `TestReview3DraftLinkPaymentIsTheDrafts` |
| The advance-fee page lists the providers whatever the store's `payment_methods` (which is how the *order* is paid): since 2026-12-02 the usable payments providers | `advanceMethods` | `TestReview3AdvanceFeePageOffersWalletsOnACODOnlyStore` |
| An advance-fee currency is a 3-letter ISO code, upper-cased (" bdt " → BDT); anything else is a validation error, never a 500 | `planLink` | `TestReview2AdvanceFeeCurrencyIsAnISOCode` |
| Submit and quote budgets are per link **and client IP** (security §9): another holder of the link cannot lock the customer out | `hit` | `TestRateLimit`, `TestReview3RateLimitIsPerLinkAndClient` |
| No link is deleted before its `checkout.link.expired` was published: the sweep purges only stamped expiries (however many were due), the manual purge stamps every due expiry first and its dry run counts exactly that | `purgeDead`, `Purge` | `TestReviewPurgeNeverDeletesAnUnannouncedExpiry`, `TestReview3SweepNeverPurgesAnUnannouncedExpiry`, `TestActions` |
| A link the sweep had to skip (row locked by a submit) is swept on the next run: a due expiry is rescheduled into the next bucket, never its own (running) one | `scheduleExpiry` | `TestReview2SweepComesBackForALinkItHadToSkip` |

### 3.4 What the customer sees after submit

`next_action.type` is derived from the **order status** (sales owns it; shield decides asynchronously):

| Order status | `stage` | `next_action` |
|---|---|---|
| `draft` | `received` | `none` |
| `pending_verification` | `verifying` | `none` (poll) |
| `voice_confirming` | `verifying` | `await_call` — "our team will call you to confirm" |
| `advance_required` | `awaiting_payment` | `pay_advance` + `payment_url` + `amount_minor` — the live `advance_fee` link shield issued for the order; without `payment_url` the link is still being issued (the page says it is preparing the link and polls, BUG-0563); `advance_expired` once every link lapsed (§12.1) |
| `ready_for_dispatch` | `confirmed` | `none` |
| `dispatched` | `shipped` | `none` (+ `tracking`) |
| `delivered` | `delivered` | `none` (final) |
| `refused`, `returned` | `returned` | `none` (final) |
| `cancelled` | `cancelled` | `none` (final) |

A **pay-first** order (§3.5) is a `draft` until its payment is captured; while it is, the next action is the
payment:

| Online payment state | `stage` | `next_action` |
|---|---|---|
| attempt open | `awaiting_payment` | `pay_online` + `payment_url` (the provider's hosted page; simulator: the TEST page `/pay/sim/<token>`) + `amount_minor`, `currency`, `expires_at`, `provider`, `cod_available` (the store offers cash on delivery; `…/cod` cancels the open attempt, BUG-0456) |
| attempt failed / expired / cancelled, or not opened (provider down), or the open attempt cannot be read (`payment_unavailable`) | `awaiting_payment` | `payment_failed` + `failure_code`, `can_retry: true`, `cod_available` (the store offers cash on delivery; not while payments does not answer for the attempt on record, since `…/cod` could not cancel it; an attempt payments no longer knows counts as closed) |
| captured, the order being confirmed | `received` | `paid` (keep polling) |
| confirmed | as the order status above | as above (`none` once shield approved it as prepaid) |

The status carries `payment {state, provider, method, mode, amount_minor, currency, attempts, failure_code,
can_retry, cod_available}` for every pay-first order.

`poll_after_seconds` is `status_poll_seconds` while pre-dispatch, 60 s when ready, 120 s when dispatched, 0 when final.
Choosing bKash or Nagad does **not** make checkout collect money: the order is created with that payment method and
shield decides whether an advance fee is required; when it is, the status endpoint hands the customer to shield's
payment page.

**Advance fee on online payments (2026-12-02, ADR-0021 step 4).** shield collects the advance through
`contracts.Payments`: the advance page (`pay_advance` → the `advance_fee` link) lists `advance.methods` = the
workspace's usable payments providers, pack default first (`advanceMethods`; Bangladesh: `bkash` and `nagad`, both
enabled by default since the founders' decision of 2026-12-02, each once ready; the legacy wallets only when payments is not
installed); the checkout app's advance screen
calls shield's `POST /public/v1/shield/advance/{token}/pay`, which answers the payments attempt's `next_action` (the
provider's page, or the simulator's TEST page at `/pay/sim/:token`); the payer comes back through payments' return
page and shield's return endpoint to the same page with `?payment=`. When the shop recorded a payment since the link was
sent, shield replaces the advance with one for what is still due, and its new `advance_fee` link supersedes (revokes) the
old one: the pay call answers 409 `advance_amount_changed` with that link (`payment_url`) and the screen goes to it with
`?payment=changed` (BUG-1011). checkout's `payments.payment.*` consumer ignores
`advance_fee` attempts (it acts on `order_prepayment` attempts of its own pay-first orders); a legacy
`collect_prepayment` request is an `order_prepayment` attempt for which checkout has no online-payment row, so it is
ignored too. Since 2026-12-02 `nagad` is a checkout method of the Bangladesh pack (`cod, bkash, nagad`): the shopper chooses
`online:bkash` or `online:nagad` on the pay-first page (§3.5).

### 3.5 Pay first: online prepayment (ADR-0021 Flow B)

**Choices.** `paymentChoices` = the workspace's country pack checkout methods (`contracts.Workspace` → `Pack`; the
Bangladesh pack when identity is unreachable), in pack order, that `payment_methods` allows:

* `cod` → cash on delivery (BD pack only);
* an online method (`bkash`, `nagad`, `card`) → `online:<provider>` when a payments provider serving it is available,
  enabled and ready for the tenant (`contracts.Payments.ListProviders`; the pack default provider wins), with its
  `mode` so the page can show a TEST badge. Bangladesh (founders, 2026-12-02): bKash and Nagad are both first-class —
  the page offers each one that is usable (`online:bkash`, `online:nagad`, "Pay now with Nagad" / "এখনই নগদে পেমেন্ট
  করুন"), the order records the chosen provider and the payments attempt is opened with it; a killed or unready
  provider is simply not offered (`nagad_test.go`: approve, decline, expiry, kill per provider, AU never offers Nagad);
* otherwise, a wallet (`bkash`, `nagad`) → the **legacy** "pay in advance" choice collected by
  shield's advance-fee flow, only with `legacy_wallet_methods` (enable together with shield's `collect_prepayment`);
* nothing left → cash on delivery when `payment_methods` allows it (a store must always be able to take an order,
  e.g. an international store before its Stripe onboarding finishes).

The default is cash on delivery when the pack's default is COD (Bangladesh), else the first choice. Quote and submit
accept exactly these choices (400 `validation_failed` / `payment_method: not_available` otherwise): Bangladeshi
shoppers can never pick a card (ADR-0021 §7).

**Goods not ready to ship** (BUG-1012, 2026-12-18): where the country allows only a small advance for goods not ready
to ship (Bangladesh: at most 10 % of the goods value, DCOG 2021 ৩.২.১০; D-541, D-1472) pay-first, which takes the whole
price and cannot be capped, is not offered for them. Goods are not ready on the same two counts as shield's capped
advance (`advanceRules.readyToShip`): the merchant's attestation, and a pre-order line.

* **The merchant says so** (shield's `advance_fee_goods_ready_to_ship` off; read-only from the settings store like
  payments' attempt TTL, on when shield is not installed; settings that cannot be read count as not ready): no
  online choice is offered at all, nor the legacy wallet choice in its place (shield sends a prepayment above its
  cap to review). Quote and submit then refuse `online:<provider>` like any choice not offered (400
  `payment_method: not_available`, before anything is held or created): a page loaded before the switch. Cash on
  delivery still orders, with shield's capped advance. A shop that also disallows cash on delivery has no choice
  left (§12).
* **A pre-order cart**: a cart with a pre-order line is never paid in full online. The page says so with
  `payment.online_blocked_for_pre_order` (BD workspaces offering an online choice) next to each line's and variant's
  `pre_order`; apps/checkout then hides the pay-now choices and moves the choice to cash on delivery (`preOrder.ts`;
  a shop without cash on delivery has no way to take such a cart, so the page says so and its submit is disabled),
  and a submit of `online:<provider>` with a pre-order line is refused before anything is held or created: 422
  `prepayment_not_for_pre_order` {cod_available}, recorded as a rejection. Cash on delivery places the order, and
  shield may ask its capped advance (BUG-0502).

A draft-order link never pays first here (its method is staff's), and a staff draft paid by bKash goes through
shield's prepayment, which is capped the same way.

**Submit `online:<provider>`** (cart links; a draft-order link keeps its own method):

1. In the submit transaction (the link row locked, sales and stock join it): prices through sales (`QuoteOrder` /
   `CreateOrderWith`, never client totals), **holds the stock** under `checkout:<link id>` with TTL = payments'
   `attempt_ttl_minutes` + `online_hold_grace_minutes` (a live link keeps its own stock lock; pre-order lines hold
   nothing), creates the order as a **draft** adopting that hold (`CreateOrderOptions.ReservationRef`, payment
   method = the provider → sales stores `prepaid`), marks the link used, records the submission
   (`payment_method: "online:<provider>"`), issues the tracking link and inserts `checkout.online_payments`
   (`awaiting_payment`). Out of stock → 422 `insufficient_stock`, recorded as a rejection, the link stays open.
2. After the commit (never inside a transaction: the simulator delivers webhooks synchronously): `ensureAttempt`
   opens attempt 1 — `CreatePayment{purpose: order_prepayment, ref: sales.order/<order>, amount: the order's due,
   return_url = cancel_url = the tracking page, provider, customer, idempotency key checkout:<order>:<n>}` — and the
   answer is `201 {…, status: draft, stage: awaiting_payment, next_action: {type: pay_online, payment_url}, payment}`.
   A provider refusal (`provider_disabled`, …) leaves a working order: `payment_failed` with retry / COD.
3. **`payments.payment.captured`** (purpose `order_prepayment`, an order checkout created): in one transaction the
   capture is recorded on the order (`Orders.RecordPayment`, dedupe `payments:<attempt>` — the key sales' own consumer
   uses), the hold is **pinned** (Release + Reserve TTL 0, like live's lock conversion) and the draft is confirmed
   (`Transition → pending_verification`, "paid online (bkash)"). shield then sees an order whose paid equals its
   total and approves it as **PREPAID / auto_approve** (shield.md). A business refusal (stock gone after the hold
   expired, order cancelled meanwhile) flags the row `needs_review` — the money is recorded either way.
4. **`.failed` / `.expired` / `.cancelled`** of the **current** attempt: the hold is released and the row is `failed`
   (events of an older attempt change nothing). `POST /orders/{token}/pay` opens attempt n+1 (the hold is taken
   again; 422 `insufficient_stock` if it is gone); `POST /orders/{token}/cod` switches the order to cash on delivery
   when the store offers it (`Orders.SetPaymentMethod("cod")`, hold re-taken and pinned, `→ pending_verification`).
   The open attempt is cancelled first (`CancelAttempt`); a capture that won that race keeps the order paid
   (409 `already_paid`).
5. A capture that arrives after the switch to COD or after a second attempt is still recorded on the order (sales'
   `refund_due_minor` shows the surplus); `sales.order.cancelled` of an unpaid pay-first order cancels its attempt.

```mermaid
stateDiagram-v2
    [*] --> awaiting_payment: submit online:<provider> (draft + stock hold + attempt 1)
    awaiting_payment --> paid: payments.payment.captured (order confirmed, hold pinned)
    awaiting_payment --> failed: attempt failed / expired / cancelled (hold released)
    failed --> awaiting_payment: POST …/pay (attempt n+1, hold re-taken)
    failed --> cod_fallback: POST …/cod (order confirmed as COD)
    awaiting_payment --> cod_fallback: POST …/cod (attempt cancelled first)
    awaiting_payment --> needs_review: captured but the order cannot be confirmed
    awaiting_payment --> cancelled: order cancelled before payment
    failed --> cancelled
    paid --> [*]
    cod_fallback --> [*]
```

Invariants (tests in `online_test.go`, and through the real modules in
`shield/prepaid_flow_integration_test.go`):

| Invariant | Test |
|---|---|
| Choices follow the pack, the setting and provider readiness; cards are never offered in Bangladesh; COD is the last resort | `TestPaymentChoicesFollowTheCountryPack` |
| The draft holds its stock for the attempt's lifetime + grace; the amount, reference, return URL and idempotency key are the order's; a replay hands back the same attempt | `TestPayFirstCaptureConfirmsThePaidOrder` |
| Only the capture event confirms; it records the money once, pins the hold and confirms; duplicates do nothing | same |
| A failure releases the hold; a retry opens n+1 and re-holds; a stale event of an older attempt changes nothing; COD fallback confirms as COD; a later capture is recorded but does not change the choice | `TestPayFirstFailureRetryAndCashOnDelivery` |
| No COD fallback where the store has no COD; a capture racing the COD switch wins; provider down at submit leaves a payable order; out of stock is a recorded rejection; a cancelled order's attempt is cancelled and a late capture is flagged; a live link keeps its lock | `TestPayFirstEdgeCases` |
| Bangladesh: a cart with a pre-order line (or a pre-order variant picked) is never paid first: the page flags it and the submit refuses it before holding or creating anything; cash on delivery still orders; other countries unaffected (BUG-1012) | `TestPayFirstRefusedForPreOrderInBangladesh`; apps/checkout `preOrder.test.ts` |
| Bangladesh: a merchant whose goods are not ready to ship (shield's `advance_fee_goods_ready_to_ship` off) is offered no online choice (nor the legacy wallet in its place); quote and submit refuse one before holding or creating anything; cash on delivery still orders; back on, pay-first returns; other countries unaffected (BUG-1012) | `TestPayFirstNotOfferedWhenGoodsAreNotReadyToShip` |
| End to end: pay on the simulator page → sales paid, order confirmed, shield PREPAID auto-approve, books Dr bKash wallet / Cr customer advances balanced, pulse real fee, return refunded through payments | `TestPayFirstOrderIsApprovedAsPrepaidThroughTheRealModules` |

### 3.6 International checkout: address and shipping outside Bangladesh (2026-12-18)

Founders' default of 2026-12-18 for BUG-0490, built complete under D-1097 ("international checkout after the
Bangladesh launch") but **behind the country pack**: it is on for every workspace whose pack is not Bangladesh's (the
`INTL` pack: Australia and every other country) and Bangladesh is exactly as before. The pack says which model applies
(`countrypack.Pack.AddressModel` / `DeliveryModel`, ADR-0019): `bd_district` + `bd_zones` in Bangladesh,
`international` + `merchant_shipping` everywhere else. `service.form` reads it through `contracts.Workspace`
(Bangladesh's when identity is unreachable).

| | Bangladesh (`bd_district`, unchanged) | Outside Bangladesh (`international`) |
|---|---|---|
| Page payload | `districts` (64) + `divisions`, `delivery` (inside / outside Dhaka charge), `address_form{model: bd_district, phone_required: true}` | no districts and no `delivery`; `address_form{model: international, country, phone_required: false, countries[]}` and `shipping{currency, ship_minor, free_over_minor, pickup, pickup_instructions, method?}` |
| Address | line1, area (when `require_address_area`), one of the 64 districts | country (one the merchant ships to; default the workspace's), line1 (≥ 3), line2, city, region, post_code — checked per country where the platform knows the rules (`internal/platform/addressform`; Australia: one of its 8 states and territories, stored as its code — "new south wales" → `NSW` — and a 4-digit postcode), generic limits elsewhere (free-text region, optional postcode of letters, digits, spaces and dashes). `address_form.countries[]` carries each country's rules (labels, `regions`, `postcode_pattern`, `postcode_required`, examples) for the page |
| Phone | a Bangladeshi mobile, required unless one is on file | optional; any number in the international form (`+61 412 345 678`, `0061…`) or the national form of a country whose calling code the platform knows, stored in E.164 (`addressform.NormalizePhone`) |
| Delivery | sales' inside / outside Dhaka charge for the district (operator-set) | the merchant's own shipping (sales' `contracts.Shipping`, set by the merchant on the console's Checkout links page): a flat rate per order, free once the items total after discounts reaches `free_over_minor`, or **pickup** (free, no address) when the shop offers it. The charge is known before any address: `quote` reads `delivery_method` (`ship` / `pickup`) and answers `delivery_known: true` |
| Submit | as before; `delivery_method` other than `ship` is a field error | `{name, phone?, address{country?, line1, line2?, city, region?, post_code?}, delivery_method?: ship\|pickup, …}`; field errors `address.country` `not_shipped` / `invalid`, `address.region` `unknown_region`, `address.post_code` `invalid_postcode`, `phone` `invalid_phone`, `delivery_method` `not_available` |
| Status | `delivery_district` | `delivery_method`, `delivery_city`, `delivery_region`, `delivery_country` (never the street) |

`shipping` is on the page whether or not the cart can be priced yet: from the merchant's policy alone
(`policyShipping`: the flat rate, 0 once the items reach `free_over_minor`, pickup and its instructions) while a line
still needs its variant or the cart is otherwise not orderable, and the quoted charge once it is, so pickup is offered
before the shopper picks a size too.

What is on file is offered only where the page can use it (`addressForm.keeps`): an international page never offers a
saved Bangladeshi address, nor one in a country the shop does not ship to (`prefill.has_address` false, the shopper
types a new one); a draft-order link keeps the delivery method staff chose (`shipping.method`; a pickup draft is
confirmed without an address). Because the phone is optional outside Bangladesh, a draft without a phone can be sent
and confirmed through its link there (`order_phone_missing` stays Bangladesh's). A submission without a phone stores
no `phone_hmac`: its replay goes to whoever holds the link, who also sees the order through the used link (§12). The
dispute record (`submissions.payload`) carries the delivery method, city, region and country, never the street.

Tests: `intl_checkout_test.go` (`TestInternationalCheckoutPage`, `TestInternationalCheckoutSubmit`,
`TestInternationalDraftKeepsItsDeliveryMethod`, `TestInternationalSavedDetailsAndDraftWithoutPhone`,
`TestInternationalPageWithoutTheShippingPolicy`, `TestInternationalPageOffersPickupBeforeAVariantIsPicked`),
`intl_flow_integration_test.go`
(`TestInternationalCheckoutThroughTheRealModules`: an AU signup's page, quote and submits through the real identity,
stock, sales and checkout modules), `intl_internal_test.go`, `internal/platform/addressform`, sales
`TestMerchantShippingOutsideBangladesh`; apps/checkout
`intl.test.ts`, `IntlAddress.test.ts` (renders the page and the international fields); e2e `TestPaymentsInternational` (an Australian shopper without a phone).

### 3.7 The shop's own content on its pages: details, policies and consent (2026-12-19, BUG-0600)

Founders' default of 2026-12-18 for Q73 (backlog item BUG-0600, built complete for the founders to review).
SSLCommerz's website review binds the page where its payment is offered
([sslcommerz.md §3.3](../integrations/sslcommerz.md)): the seller's legal name, address and contacts, a trade licence
or other registration number, terms and conditions, a refund and return policy with its timeline, a privacy policy,
delivery times and an **unchecked** consent checkbox before the order. Every Owletly-hosted checkout page now carries
them **from the merchant's own settings**, and nothing is invented on the merchant's behalf.

| What | Where it is set | Shown |
|---|---|---|
| Legal name, business address, phone, e-mail | `PUT /v1/checkout/shop/details` (`checkout.shop_details`, one row per workspace) | the page footer (`site`) |
| Registration number (trade licence, TIN, BIN, VAT enlistment, UBID, DBID, PRA) | shield's `merchant_identity_type` / `merchant_identity_number` (`PUT /v1/shield/settings`): one number for the advance page's disclosures and these pages (DCOG ৩.১.১২); checkout only reads it | the footer, with its English and Bangla name |
| Terms, refund and return, privacy, delivery policies | `PUT /v1/checkout/shop/policies/{kind}` (`checkout.shop_policies`, every published version kept) | footer links; each opens over the page (`GET /public/v1/checkout/links/{token}/policies/{kind}`) |
| The shopper's consent | the shopper ticks the box (`accept_terms`) | `checkout.consents` with the policy versions agreed to |

* **The merchant writes every text.** It may start from a plain template (`GET /v1/checkout/shop/templates?lang=en|bn`,
  `shop_templates.go`): the template fills in only the shop's own details from its settings and leaves a `[[blank]]`
  for every fact only the merchant knows (return days, refund working days, delivery days, couriers, who pays a return;
  in the privacy policy, whom else the shop shares the shopper's details with and whether it sends offers). A policy is
  published only with **no blank left** (422 `template_blanks_left`; since the review of
  2026-12-19 what is left of a blank whose brackets were partly deleted counts too: the template's words next to a
  bracket, as in `[[number of days` or `[number of days]`, and any `[[` or `]]` on its own) and with the
  merchant's confirmation that it read the text (`reviewed: true`, else 422 `review_required`). A template states only
  what the checkout itself does (the shop is paid directly, card details are never typed on the page, what the page
  collects), names nobody but the shop (D-587), is not legal advice, and its wording is for counsel before go-live (legal
  R13). The **privacy template never promises less than the platform does** with the shopper's details, which the
  merchant cannot know from its review (second review of 2026-12-19): it names what is recorded (also the IP address
  and browser, kept with every submit and consent), every kind of recipient (the courier that delivers; couriers asked
  about the phone's earlier deliveries, shield's `courier_history_providers`, by default its enabled couriers; the
  payment provider chosen; the phone, SMS and chat services that carry calls, advance links and messages; the software
  that runs the page and keeps the records), and **no keeping period**: submissions and consents are the dispute record,
  never purged with their link, and no job deletes them. Bodies are plain text, 20 to 20 000 characters, paragraphs
  kept, never cut (a text too long is refused). A phone is digits (ASCII or Bangla) with spaces, brackets, dots and
  dashes, a leading `+` or an area code in brackets first (`(02) 9000 0000`), at least six digits.
* **Versions.** A publish appends a version (`version` = last + 1 under an advisory lock; the same text again
  publishes nothing); `DELETE …/policies/{kind}` appends a `withdrawn` version that takes it off the pages. Earlier
  versions stay: they are what earlier shoppers agreed to. Every change is audited (`checkout.shop.details_updated`,
  `checkout.shop.policy_published`, `checkout.shop.policy_withdrawn`).
* **The setup checklist** (`GET /v1/checkout/shop` → `checklist[]`, `complete`): legal name, address, phone, e-mail,
  registration number and the four policies. The registration number is on it only where `identity_required`
  (Bangladesh: DCOG 2021 ৩.১.১২; shield's identity types are Bangladesh's); elsewhere the list has eight items, a
  number given anyway is still shown, and the console leaves out the number card and the trade-licence and Dhaka
  wording (`country`). The console's "Shop details and policies" page (`/checkout/shop`, linked from the Checkout links
  page and, with how much of the list is done, from the SSLCommerz store on Payments → Providers; the operators'
  card-contingency procedure in ops names it) shows it, the forms, the templates (English, বাংলা; read again on every
  click, never a copy cached before the details were saved) and the review box.
* **The page.** Every link payload carries `site` (absent while the shop gave nothing): `legal_name`, `address`, `phone`,
  `email`, `identity {type, label, label_bn, number}`, `policies[] {kind, version, published_at}` and
  `consent_policies` (the published ones of terms, refund, privacy). apps/checkout shows them at the foot of every
  checkout screen (form, status, advance page) and opens a policy in a sheet, so a shopper half way through the form
  keeps what they typed. A footer that cannot be read is logged and left out; the page never fails for it. The phone,
  e-mail and address in `site` are the **seller's** published contacts, shown on purpose; the customer's own phone and
  street still never appear in a public payload (§3.3).
* **Consent before paying online.** While the shop publishes any of terms, refund or privacy, a submit with an online
  choice (`online:<provider>`) needs `accept_terms: true`, else 400 `validation_failed`, field `accept_terms`
  `required` (nothing is held, created or recorded); the page shows an unchecked box ("I have read and agree to the
  shop's terms and conditions, refund and return policy and privacy policy", each name opening the policy) under the
  payment choices. The page sends the versions it showed (`accepted_policies`, from `site.policies`); they must be the
  ones published now, else 409 `policies_changed` with `policies` = the current versions (nothing created): the page
  unticks the box, says the shop has just updated its policies, loads itself again and asks again. So the consent,
  inserted in the submit transaction (it exists iff the order does) with the submission, the order, the payment method,
  IP and user agent, names exactly the versions the shopper was offered. Cash on delivery shows no box; a box ticked
  anyway is recorded when it names the current versions (otherwise the order goes ahead without a consent). A shop that
  published none of the three has no box: there is nothing to agree to. On the **advance-fee page** the same box sits
  above the pay buttons; the page records the consent through `POST /public/v1/checkout/links/{token}/consent`
  (`advance_pay`, the same `accepted_policies` rule) **before** calling shield's pay (`payAfterConsent`), and shield's
  pay refuses an advance whose payer has no consent to the versions published now (422 `consent_required`, asked through
  `contracts.ShopSite.AdvanceConsent`, keyed by the order). A link with a consent is never purged. Staff see the
  consents on the link (`GET /v1/checkout/links/{id}` → `consents[]`).
* **The shopper fraud-check notice (2026-12-25, public beta D1; D-1686).** Every shopper page (checkout, advance fee,
  tracking, try and play) shows the EN and BN text of the legal footer draft §3, "How your information is used", in its
  footer (apps/checkout `components/NetworkNotice.tsx`, `lib/networkNotice.ts`): it names Owletly whatever the shop's
  `show_powered_by` (the notice is about the Owletly network, not branding). The page sends the version it shows
  (`network_notice_version`, `contracts.ShopperNoticeVersion`) with the submit and with the advance page's consent;
  checkout keeps it on the consent record (`checkout.consents.network_notice_version`, only a version the pages have
  shown, `contracts.KnownShopperNotice`). A checkout consent is now written for every submitted order whose page sent
  the notice, with `[]` policies when there was nothing to agree to. shield asks for it through
  `contracts.ShopperNotices.NoticeVersion(tenant, order)` (the order's `checkout_submit` consent; an advance-page
  consent is not the order's notice) and shares the order with the network only when it is the version recorded as
  current ([shield.md](shield.md) §10.2). The console's link drawer shows it in the consent record.
* **The device code (2026-12-25, public beta D6; ADR-0031).** Notice version 2026-12-25 also tells the shopper about a
  random code the checkout page keeps in the browser (apps/checkout `lib/deviceKey.ts`: 128 random bits in
  `localStorage`, nothing read from the device; none when storage is blocked) and sends with the order (`device_key`),
  where the shop has turned the device check on. It is collected only where it is used (2026-12-26, the D6 review): only
  for a workspace with shield's flag `shield.device_reuse` on (`contracts.FlagShieldDeviceReuse`, off by default) does
  the page payload say `rules.device_check: true`, and only then does the page make, keep and send the code; for every
  other workspace the page neither makes nor sends one, and a `device_key` sent anyway is dropped (`shownDevice`). The
  notice's sentence is conditional to match ("if {shop} has turned on the device check of its … page").
  Checkout never stores the code: it keeps `contracts.DeviceHMAC` of it (`checkout.consents.device_hmac`, never in an API
  answer), only when the page showed a notice version that names it (`contracts.ShopperNoticeCoversDevice`; any other
  shape of code is ignored), and shield reads it for its `DEVICE_REUSE` signal through
  `contracts.ShopperNotices.DeviceKey(tenant, order)` ([shield.md](shield.md) §10.3). The daily job
  `checkout.forget_device_keys` blanks it 30 days after the consent (`contracts.DeviceKeyRetention`; `DeviceKey` already
  answers nothing older), and the consumer `checkout__forget_erased_devices` blanks it at once when the order's contact
  is erased (`crm.contact.archived` reason `erasure`; the orders are the contact's in sales, `ListOrdersByContact`, and
  those of the links checkout issued for the contact), so no later re-assessment hands it to shield again.
* **The Bangladesh card contingency waits for it.** `online:sslcommerz` is offered only while the shop's checklist is
  `complete` (`cardSiteReady`, read only when the provider is usable at all; unreadable = not ready), so the card is
  never offered on a page that lacks what SSLCommerz's review lists. A card order paid again from its status page
  (`…/pay` after a decline) opens a new SSLCommerz attempt only while the list is still complete; otherwise the attempt
  fails `provider_unavailable` ("paying online is not possible right now") and cash on delivery is offered (2026-12-19,
  `TestCardRetryNeedsTheShopsSite`). Shield's advance-fee page applies the same rule
  through `contracts.ShopSite.CardSiteReady`: its methods (`providers`, `provider_options`) and its pay leave
  `sslcommerz` out until then. bKash, Stripe and cash on delivery do not wait.

| Invariant | Test |
|---|---|
| A shop that gave nothing shows nothing; the page shows exactly what was published; details are validated (lengths, a phone, an e-mail) and audited; only `checkout.settings.manage` changes them; a phone may start with an area code in brackets or use dots (outside Bangladesh) | `TestShopSiteDetailsPoliciesAndChecklist`, `TestShopChecklistOutsideBangladesh` |
| A template has a blank for every fact only the merchant knows, the shop's own details, never the vendor; it is published only with no blank left (a partly deleted one and a lone `[[` / `]]` included) and the review confirmed; same text = no new version; withdrawn = off the page, versions kept; the privacy template names the IP address and browser recorded, every kind of recipient (couriers' delivery-history checks, messaging services, the software included) and no keeping period, its blanks being whom else the shop shares with and whether it sends offers | `TestShopSiteDetailsPoliciesAndChecklist`; console `shop.test.tsx` |
| Paying online needs the box while terms, refund or privacy are published; refused without it before anything is created; the consent names the versions the page showed, which must be the ones published now (409 `policies_changed`, nothing created); a new version is named by the next consent; COD has no box | `TestConsentBeforePayingOnline` |
| The advance page records its consent to the versions it shows; only an advance link; `AdvanceConsent` says whether the order's payer agreed to what is published now; a link with a consent is never purged | `TestConsentOnTheAdvancePage` |
| Shield's advance page hides the SSLCommerz card and its pay refuses it until the checklist is complete, and refuses to pay without the payer's consent; a closed advance answers 409 `payment_closed` first; the refusal names the checkout page the payer agrees on (`payment_url`), issued then for an advance sent on shield's own link | shield `TestAdvancePageFollowsTheShopsSite`, `TestAdvanceConsentIsAskedWhereItCanBeGiven`, e2e `TestBangladeshCardContingency` |
| The SSLCommerz card is offered only while every checklist item is there; one item missing again and it goes; a card order paid again (`…/pay` after a decline) opens no new attempt while an item is missing (`provider_unavailable`, cash on delivery offered) | `TestSSLCommerzCardNeedsTheShopsSite`, `TestCardRetryNeedsTheShopsSite`, `TestPayFirstByCardContingency`, e2e `TestBangladeshCardContingency` |
| Outside Bangladesh the checklist asks for no registration number | `TestShopChecklistOutsideBangladesh`; console `shop.test.tsx` |
| Where the merchant switches the card on (Payments → Providers, its SSLCommerz store), it sees how much of the checklist is done and is led to it | console `SSLCommerzCard.test.tsx` |
| The box starts unticked, is required only before paying online, maps the server's field error and a `policies_changed`; the footer shows only what the shop gave and never names the vendor | apps/checkout `consent.test.ts`, `advanceConsent.test.ts`; console `shop.test.tsx` |
| The order's consent keeps the notice version the page showed (a consent with no policies when only the notice was shown; nothing for a version no page showed); `ShopperNotices` answers the checkout consent's version only, in its own workspace | `TestNoticeVersionOnTheOrdersConsent`; shield `TestNoticeFromTheCheckoutPageReachesShield` |
| Every shopper page shows the notice in English and Bangla whatever the Powered-by choice, and every submit sends its version | apps/checkout `networkNotice.test.ts`, `advancePay.dom.test.ts` |
| The device code is collected only where `shield.device_reuse` is on (`rules.device_check`; one sent anyway is dropped), kept only as its pseudonym, only under a notice that names it, never in the link detail, only for 30 days and not past the erasure of the order's contact; `DeviceKey` answers its own workspace only; the page sends a remembered random code, none when storage is blocked and none (making none) for a shop that does not check devices | `TestDeviceKeyOnTheOrdersConsent`; apps/checkout `deviceKey.test.ts`, `deviceSubmit.dom.test.ts` |
| The advance page (its own page and the status page's block) shows the unticked box; unticked it pays nothing; ticked it records the consent before shield's pay; a consent overtaken by a new version, or one shield does not find, unticks the box and asks again | apps/checkout `advanceConsent.test.ts`, `advancePay.dom.test.ts` |

## 4. Data

| Table | Purpose | Notes |
|---|---|---|
| `checkout.links` | every signed link: purpose, kind, order / reservation reference, prefilled `cart jsonb`, `source jsonb` (conversation, live session, ad, campaign), expiry, open / submit / revoke timestamps, `uses` / `max_uses` | RLS forced. `token_hash` unique per tenant. Partial indexes by order, reservation, contact and a sweep index over still-live links. `parent_link_id` ties an `order_status` link to the cart link it came from |
| `checkout.submissions` | every submit attempt, accepted or rejected: outcome, `reject_code`, order id / number, `phone_hmac`, payment method, IP, user agent, `payload jsonb` (lines, prices and totals shown, district — **no** name, phone or street) | RLS forced. Unique partial index: one accepted submission per link |

| `checkout.online_payments` | one row per pay-first order: link, order, provider, checkout method, stock hold (`reservation_ref`, `own_reservation`), amount, `state` (§3.5), current `attempt_no` / `attempt_id` (payments ids, no card data, no PII), `paid_attempt_id`, `failure_code`, `return_url` (the tracking page) | RLS forced; unique (tenant, order) |
| `checkout.shop_details` | one row per workspace: the seller's legal name, address, phone and e-mail as its pages show them (§3.7) | RLS forced; tenant is the key |
| `checkout.shop_policies` | every published version of the shop's terms, refund, privacy and delivery policies (`kind`, `version`, `body`, `source` own / template / withdrawn) | RLS forced; append-only; PK (tenant, kind, version); a withdrawn version has an empty body |
| `checkout.consents` | a shopper's consent before paying online: link, submission, order, `context` (`checkout_submit` / `advance_pay`), payment method, `policies` `[{kind, version}]`, `network_notice_version` (the fraud-check notice the page showed, since 0007; `''` none), `device_hmac` (the device pseudonym under a notice that names it, since 0008; `''` none or forgotten after 30 days), IP, user agent | RLS forced; a link with a consent is never purged |

Migrations: `0001_schema.sql` (schema), `0002_links.sql` (both link tables, checks, indexes), `0003_online_payments.sql`
(pay-first rows; submissions' `payment_method` bounded to 40 characters), `0006_shop_site.sql` (the shop's details,
policies and shoppers' consents, §3.7), `0007_network_notice.sql` (the notice version on consents, §3.7, D-1686), `0008_device_key.sql` (the device
pseudonym on consents, §3.7, beta D6). Conventions: [data-model §3](../data-model.md)
(tenant first, forced RLS, no FKs to other modules' schemas — D-048; `order_id`, `contact_id` are plain uuids).
Volume: one row per link (a few per order) and per attempt; unused expired links are purged after `purge_after_days`,
links with a submission are kept as the dispute record (retention decisions for them belong to the privacy policy).

## 5. API

Public routes are mounted at `/public/v1/checkout` (no authentication, per-IP rate limit, kill switch applies to the
**link's tenant**); every response carries `Cache-Control: no-store`, `Referrer-Policy: no-referrer`,
`X-Content-Type-Options: nosniff`.

| Method and path | Permission | Idempotent? | Purpose |
|---|---|---|---|
| `GET /public/v1/checkout/links/{token}` | token | n/a | Page payload: merchant `{name, initials, logo_color, show_powered_by}`, `lines` with live quotes, `address_form` (the address model, §3.6), in Bangladesh `delivery` charge per zone, 64 `districts` + 8 `divisions`, elsewhere `shipping` (the merchant's flat rate, free-over threshold, pickup), `payment` options (cart links only: a draft-order link keeps the draft's method), masked `prefill`, `rules`; a used link returns `submitted` (+ `status`), an advance link `advance` (`methods` = the wallets, whatever `payment_methods` says), a tracking link `status`. Records the first open |
| `POST /public/v1/checkout/links/{token}/quote` | token | n/a (no side effects) | Price edited quantities / a district / a voucher / a payment method; takes the submit-shaped body, reads only `lines`, `address.district` (Bangladesh), `delivery_method` (elsewhere: `ship` / `pickup`, the charge is known without an address), `payment_method`, `voucher_code` (a draft-order link ignores `payment_method` and answers with the draft's, and outside Bangladesh its own delivery method) |
| `POST /public/v1/checkout/links/{token}/submit` | token | **yes** — replay-safe by construction; also honours `Idempotency-Key` | `{name, phone, address{line1, area, district}, lines[{product_id, qty}], payment_method, voucher_code?, note, accept_terms?, accepted_policies?, network_notice_version?}`; outside Bangladesh `{name, phone?, address{country?, line1, line2?, city, region?, post_code?}, delivery_method?, …}` (§3.6) → `201 {order_number, public_status_token, status_url, status, stage, next_action, totals, outcome, replayed}`; the same customer again → `200` with `replayed: true` |
| `GET /public/v1/checkout/orders/{token}/status` | token | n/a | `{status, stage, next_action{type, payment_url, amount_minor, currency, expires_at, provider?, failure_code?, can_retry?, cod_available?}, poll_after_seconds, totals, lines, tracking, payment?, …}`; the token is a `public_status_token`, an advance-fee token or a used checkout token |
| `POST /public/v1/checkout/orders/{token}/pay` | token | yes (an open attempt is handed back) | pay-first order: a new payment attempt after a failed one → the status with `next_action: pay_online`; 422 `not_an_online_payment`, `insufficient_stock`; 409 `cod_chosen`; budget `submit_attempts_per_hour` |
| `POST /public/v1/checkout/orders/{token}/cod` | token | yes | pay-first order not paid: switch to cash on delivery (only when the store offers it: 422 `cod_not_available`; also while an attempt is open, which is cancelled first) → the status; 409 `already_paid` (a capture won); 422 `order_cancelled` |
| `GET /public/v1/checkout/links/{token}/policies/{kind}` | token | n/a | One of the shop's published policies (`terms`, `refund`, `privacy`, `delivery`): `{kind, version, body, published_at}`; 404 `policy_not_found`. Any link that resolves (a used one too) (§3.7) |
| `POST /public/v1/checkout/links/{token}/consent` | token | n/a (each call is a record) | The advance-fee page, before shield's pay (which refuses without it: 422 `consent_required`): `{accept_terms: true, accepted_policies: [{kind, version}], network_notice_version?}` (the versions the page shows, and the fraud-check notice it shows, §3.7) records the consent to the shop's published terms, refund and privacy policies → `{recorded, policies[], consented_at?}` (`recorded: false` when the shop published none); 400 `accept_terms` `required`; 409 `policies_changed` (`policies` = the versions published now) when `accepted_policies` names others; 422 `link_purpose_mismatch` for any other purpose; budget `submit_attempts_per_hour` |
| `GET /v1/checkout/links` | `checkout.read` | n/a | Newest first; filters `purpose`, `channel`, `state`, `order_id`, `contact_id`; `limit` / `cursor` |
| `GET /v1/checkout/links/{id}` | `checkout.read` | n/a | One link with its submissions and its shoppers' `consents` (§3.7) |
| `POST /v1/checkout/links` | `checkout.link.manage` | yes | Staff-created `checkout` (cart or draft order) or `order_status` link; returns the URL |
| `POST /v1/checkout/links/{id}/revoke` | `checkout.link.manage` | yes (revoking twice is a no-op) | `{reason?}`; a link that already produced an order cannot be revoked |
| `GET /v1/checkout/stats?days=` | `checkout.read` | n/a | Funnel (issued → opened → submitted, expired, revoked) in total, by purpose, by channel, per day of the workspace's zone (`timezone`, BUG-1043); rates; median minutes to submit; rejected-submission reasons; `online_payments` (pay-first orders by state) |
| `GET /v1/checkout/meta` | `checkout.read` | n/a | Effective settings, payment methods, the payment choices a cart page offers right now (`payment`), districts, base URL — what the console's "new link" form needs |
| `PUT /v1/checkout/settings` | `checkout.settings.manage` | yes (last write wins) | The settings a workspace owns, today only `{show_powered_by: bool}`: the small "Powered by Owletly" line on shopper pages (D-587: on by default, the merchant turns it off from the console's Checkout links page). Any other key is 403 `setting_operator_only`; a non-boolean is 400. Audited as `checkout.settings.updated`. Answers `{settings}` (effective) |
| `GET /v1/checkout/shop` | `checkout.read` | n/a | The shop's `details`, `identity` (shield's), published `policies`, the setup `checklist[]`, `complete`, `card_needs_complete` (Bangladesh), `country`, `identity_required` (Bangladesh: the checklist has the registration number), `seller_name` (§3.7) |
| `GET /v1/checkout/shop/templates?lang=en\|bn` | `checkout.read` | n/a | A plain template per policy, the shop's details filled in, `[[blanks]]` counted |
| `PUT /v1/checkout/shop/details` | `checkout.settings.manage` | yes (replace) | `{legal_name, address, phone, email}` (every field; `""` clears); field errors `too_long`, `phone` / `email` `invalid` (a phone: digits with spaces, `+ ( ) . -`, at least six digits); audited → the shop view |
| `PUT /v1/checkout/shop/policies/{kind}` | `checkout.settings.manage` | yes (the same text publishes nothing new) | `{body, source?: own\|template, reviewed: true}` → a new version; 422 `template_blanks_left` {blanks}, 422 `review_required`, 400 `body` `required` / `too_short` / `too_long`, 404 unknown kind; audited → the shop view |
| `DELETE /v1/checkout/shop/policies/{kind}` | `checkout.settings.manage` | yes | Takes the policy off the pages (a withdrawn version; earlier versions stay); audited → the shop view |

Error codes (`problem+json` `code`): `link_not_found`, `link_expired`, `link_revoked` (all **404**, the page shows
"ask the seller for a new link"), `link_used` (409), `link_purpose_mismatch` (422), `validation_failed` (400, per-field
`errors[]`), `price_changed` (422, carries `unit_price_minor`), `qty_edit_disabled`, `vouchers_disabled`,
`voucher_not_applicable`, `order_not_draft`, `order_phone_missing`, `purpose_not_allowed` (422), `rate_limited` (429,
`retry_after`), `validation_failed` on `reservation_ref` / `conversation_id` for port callers (§3.3), and outside
Bangladesh the field codes of §3.6 (`not_shipped`, `unknown_region`, `invalid_postcode`, `delivery_method`
`not_available`); order-system
rejections such as `insufficient_stock` pass through as sales returned them. The page's non-fatal `quote_error.code`
can also be `currency_mismatch`, `order_phone_missing`, `order_not_draft`, `order_not_found` or `orders_unavailable`.
`voucher_applied` on a quote is true whenever the quote was priced with a code (sales refuses invalid and
non-qualifying codes), including free-delivery and gift vouchers that change no discount.

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Links` | **provides** | `IssueOrderLink` (URL + token), `ResolveLink(token)` (verifies signature, expiry, revocation; for other modules' public handlers — returns `LinkInfo`, never the token), `RevokeLink`, `RevokeLinksFor(ref)`, and the optional extensions `contracts.MerchantBrand.PublicMerchant(tenant)`: the page's seller header (`PublicMerchant` is `contracts.PublicMerchant`), so try-on and game pages show the same shop and the same `show_powered_by` (BUG-0625), and `contracts.ShopSite` (BUG-0600): `CardSiteReady(tenant)` (the checklist is complete: shield's advance page offers the SSLCommerz card only then) and `AdvanceConsent(tenant, order)` (required: the shop publishes consent policies; given: the order's payer agreed to the versions published now; shield's pay refuses without it). Used by closer (`checkout` links), live (`live_checkout`, revoke on lock end), shield (`advance_fee`, resolve on its payment page). Callers may pass a context carrying their own tenant transaction (`db.WithTx`): the link then exists iff they commit. Issue is trusted and skips staff-only reference checks so live links issue in milliseconds |
| `contracts.ShopperNotices` | **provides** (2026-12-25, D-1686) | `NoticeVersion(tenant, order)`: the shopper fraud-check notice version on the order's checkout consent (`''` none). Since beta D6 also `DeviceKey(tenant, order)`: the device pseudonym on that consent (`''` none or older than 30 days) and, since the 2026-12-26 D6 review, the consent's time, which shield keeps on its copies so that their 30 days also run from the order being taken. Used by shield, which shares an order with the network only when it is the version recorded as current. Read-only |
| `contracts.Orders` | consumes (declared dependency) | `QuoteOrder` (prices and delivery for the page), `CreateOrderWith` (idempotency key `checkout:<link id>`, `Submit=true`, voucher, adopted reservation, campaign), `GetOrder`, `UpdateShippingAddress` + `Transition` (confirming a draft order), `ListOrdersByContact` (seeder; and the erased contact's orders whose device pseudonyms are forgotten, beta D6) |
| `contracts.Catalog` | consumes (lazy) | `GetProduct`, `QuotePrice` (live quote per line), `ListVariants` (size/colour picker), `SearchProducts` (seeder) |
| `contracts.Payments` | consumes (lazy, optional) | `ListProviders` (page choices), `CreatePayment` (purpose `order_prepayment`, ref `sales.order`), `GetAttempt` (status page), `CancelAttempt` (COD fallback, cancelled orders). Without payments the page offers no online choice |
| `contracts.Inventory` | consumes (lazy, optional) | `Reserve` / `Release` / `GetReservation` for the pay-first stock hold `checkout:<link id>` (pinned with TTL 0 at confirmation) |
| `contracts.Workspace` | consumes (lazy, optional) | the tenant's country pack (payment choices, and since 2026-12-18 the address and delivery model, §3.6); the Bangladesh pack when identity is unreachable |
| shield settings (read-only) | reads | `merchant_identity_type` / `merchant_identity_number` from the settings store (like `advance_fee_goods_ready_to_ship`): the registration number of §3.7; empty when shield is not installed. Requested from shield: expose it on a port |
| `contracts.Shipping` | consumes (lazy, optional; provided by sales, 2026-12-18) | outside Bangladesh: the merchant's shipping policy (countries shipped to, pickup and its instructions, flat rate, free-over threshold) that the page offers and validates against; the charge itself always comes from `QuoteOrder`. Without it, or while sales answers 503 `workspace_unavailable` (the workspace's model cannot be read; it no longer guesses Bangladesh's, which shipped to BD only), the workspace's own country is shipped to and pickup is not offered (`TestInternationalPageWithoutTheShippingPolicy`) |
| `contracts.Orders` additions | consumes | `RecordPayment` (the capture, before confirming), `SetPaymentMethod` (COD fallback), `CreateOrderWith{Submit:false, ReservationRef}` (pay-first draft) |
| `contracts.Contacts` | consumes (lazy, **optional**) | `GetContact` (masked prefill), `UpsertByPhone`, `UpsertByChannelIdentity` (a chat contact without a phone gets the checkout phone attached to the same person), `FindByPhone` (seeder). Without crm the order keeps the customer snapshot only |

Health is `degraded` (not `down`) when the orders or catalog provider is missing — the page cannot price without them.

## 7. Events

Meanings only; payload sketches are in [catalog §3.7](../event-catalog.md). Implemented payloads carry ids, purposes
and timestamps — **never the token, a name, a phone or an address**.

**`purpose` follows the catalog enum** (`order` for `checkout` links, `live_lock` for `live_checkout`, `advance_fee`,
plus the additive `order_status`); every event also carries **`link_purpose`**, the module's own purpose
(`checkout | live_checkout | advance_fee | order_status`). Consumers such as pulse filter on `purpose = "order"`
(`TestReviewEventPurposeFollowsTheCatalog`).

Because `Links.IssueOrderLink` returns only a URL and a token, issuers never learn a link's `jti`. Every event
therefore also carries the **correlation context** `contact_id?, conversation_id?, live_session_id?, reservation_ref?`
(shown as "+ctx" below; `issued` has the same fields inline): closer matches `conversation_id` / `contact_id`
(`checkout_sent → ordered`, the unopened-link nudge), live matches `reservation_ref` / `live_session_id`
(lock → converted) without storing anything extra (`TestEventsCarryTheCorrelationContext`).

| Event | Meaning | Implemented payload |
|---|---|---|
| `checkout.link.issued` | a link was created (not on idempotent re-issue) | `jti, purpose, link_purpose, kind, ref, order_id?, contact_id?, parent_jti?, channel, conversation_id?, live_session_id?, amount_minor?, currency?, lines, expires_at` |
| `checkout.link.opened` | first open only | +ctx `jti, purpose, link_purpose, channel, opened_at, user_agent_class` (mobile \| desktop) |
| `checkout.link.completed` | submit accepted, or an advance fee paid (also after the link's lifetime) | +ctx `jti, purpose, link_purpose, order_id, channel, outcome (order_created \| order_updated \| advance_paid), opened_at?, completed_at` |
| `checkout.link.expired` | TTL elapsed unused (not for `order_status` links), once per link, always before a purge deletes it | +ctx `jti, purpose, link_purpose, ref, channel, opened, expires_at` |
| `checkout.link.revoked` | revoked (staff, ops, live lock gone, order cancelled, superseded) | +ctx `jti, purpose, link_purpose, ref, reason` |
| `checkout.submission.received` | every attempt, accepted or rejected | +ctx `submission_id, link_jti, purpose, link_purpose, channel, order_id?, outcome, reject_code?, payment_method?, submitted_at` |

Consumers are idempotent by construction (revocation and completion only act on still-active links; a duplicate
delivery changes nothing and republishes nothing) and by the platform inbox. `shield.advance_fee.paid` with shield's
additive `unallocated: true` is ignored: the money was not applied to the order, which still waits for its fee, so the
customer's current link must stay payable (`TestReview3UnallocatedAdvancePaymentLeavesTheLinkPayable`). A payload that cannot be understood is
`events.Permanent` and dead-lettered at once (`TestMalformedEventsAreDeadLetteredNotRetried`). Ordering: a late
`shield.advance_fee.expired` cannot undo a `paid` (a used link is not revocable).

checkout does **not** consume `sales.order.created`: it marks the link used inside the very transaction that creates
the order (§3.3), so there is nothing to catch up on. `ops.tenant.status_changed` needs no consumer either: every
public request re-checks the tenant's enablement, suspension and kill switch.

## 8. Settings, flags and actions

| Key | Kind | Default | Effect | Safe range / danger |
|---|---|---|---|---|
| `link_ttl_hours` | setting | 72 | Lifetime of a link when the issuer does not ask for one (live links use the lock's lifetime) | 1–8760; short values cost conversions |
| `order_status_ttl_hours` | setting | 720 | Lifetime of the tracking link given after checkout | 1–8760 |
| `advance_fee_link_ttl_hours` | setting | 24 | Advance-fee link lifetime when shield passes none | 1–8760 |
| `max_link_ttl_hours` | setting | 2160 | Hard cap on any lifetime, whatever the issuer asks | 1–8760; lowering it does not shorten existing links |
| `allow_qty_edit` | setting | true | Customers may change quantities / drop lines on **plain cart links**; off = the cart is fixed. Draft-order and live (stock-lock) links are always fixed; the page's `rules.allow_qty_edit` is the value for the link | |
| `max_qty_per_line` | setting | 10 | Highest quantity per line (a cart that already holds more keeps its own as the limit) | 1–1000 |
| `max_cart_lines` | setting | 30 | Most distinct products per link | 1–100 |
| `payment_methods` | setting | cod, bkash, nagad, card | How the customer may pay the **order** (cart links), filtered by the country pack (§3.5): `cod`; `bkash` / `nagad` / `card` online through payments once that provider is ready; without a ready provider `bkash` / `nagad` only as legacy advance choices. Migration 0004 added `nagad` to Bangladeshi workspaces whose own list offers `bkash` (`SELECT checkout.backfill_nagad_method();`). Does not limit the providers of an advance-fee page | at least one |
| `legacy_wallet_methods` | setting | false | Offer bKash / Nagad as "pay in advance" (shield's advance-fee flow collects it after the order is placed) where online payments do not serve the method | turn on together with shield's `collect_prepayment`, else nobody asks for the money |
| `online_hold_grace_minutes` | setting | 15 | Added to payments' `attempt_ttl_minutes` for the pay-first stock hold | 0–1440; 0 risks a capture finding the stock released |
| `require_address_area` | setting | false | Area / thana becomes mandatory | |
| `public_base_url` | setting | "" | Origin of the checkout app in links (empty = `OWLETLY_PUBLIC_BASE_URL`) | existing links keep working: the token does not contain the URL |
| `link_path_prefix` | setting | /o | Path the app serves links under (`<base><prefix>/<token>`) | must match `apps/checkout` routing |
| `merchant_name`, `logo_color` | setting | "", "" | Store header on the page (the seller). An empty `logo_color` (the default since the Owletly rebrand) keeps shopper pages neutral ink on mist: they never wear Owletly's teal (brand guidelines §9). Empty `merchant_name` = the workspace's name from identity (`contracts.Workspace`), so the business owner is always presented as the seller (D-587; since 2026-12-03, found by the E2E card contingency scenario); neutral only when identity cannot say | |
| `submit_attempts_per_hour` | setting | 20 | Submit attempts per link **and client IP** per hour (form-stuffing bots; another holder of the link cannot use up the customer's budget) | too low blocks honest retries |
| `quote_requests_per_hour` | setting | 120 | Price-preview requests per link and client IP per hour | |
| `status_poll_seconds` | setting | 5 | Poll interval returned while shield is still deciding | 2–300 |
| `purge_after_days` | setting | 90 | The sweep deletes unused dead links this long after they died; 0 = never | links with a submission are never purged |
| `checkout.vouchers` | flag | on | Voucher field on the page and `voucher_code` accepted | off → 422 `vouchers_disabled` |
| `checkout.revoke_link` | action | — | Revoke one link now (audited, publishes `checkout.link.revoked`) | 409 if it already produced an order |
| `checkout.purge_expired_links` | action, **dangerous** | — | Delete dead links older than N days (default: `purge_after_days`, 30 when that is 0); `dry_run: true` only counts. A real run first stamps and announces (`checkout.link.expired`) every due expiry the sweep has not reached | irreversible; run the dry run first; needs `confirm: true` |

Settings are read per request, so a change in ops takes effect on the next call (`TestQuantityBeyondTheMaxIsRejectedAndTheSettingIsLive`).

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| How do I know it is healthy? | `Health()`: database ping, `orders_port` and `catalog_port` present (else `degraded`), `contacts_port` informational, `expiry_sweep` (last run / success / error of the sweep in this process; `degraded` when the last run failed; an API-only process reports `ran_in_this_process: false`). Metrics above; `http_request_duration_seconds{module="checkout"}`. Funnel in `GET /v1/checkout/stats` — a sudden fall in `open_rate` means links are not reaching customers (closer), in `submit_rate` means the page or pricing is broken |
| "Customers say the link is invalid" | 404 `link_expired` → TTL too short (`link_ttl_hours`) or the lock ended (live); `link_revoked` → find the reason in `GET /v1/checkout/links/{id}` (`revoke_reason`: `live_lock_expired`, `order_cancelled`, `superseded`, …); `link_not_found` for **every** link at once → `OWLETLY_LINK_SECRET` changed without the old one in `OWLETLY_LINK_SECRET_PREVIOUS` (tokens signed with a secret that is not listed no longer verify; kb/runbooks/payments.md §6) |
| "Submit fails with `insufficient_stock` / `price_changed`" | The order system refused: recorded as a `rejected` submission (visible in the link detail and `submissions.reject_codes` in stats); the link stays open and works again once stock/price is fixed |
| "An Australian (non-Bangladeshi) shop's page lists Bangladesh's districts" / "shipping is wrong" | The page follows the workspace's country pack (§3.6): districts appear only when `GET /v1/identity/me` `tenant.pack.address_model` is `bd_district`, i.e. the workspace's country is Bangladesh or identity could not be read (then the quote answers 503 `workspace_unavailable` rather than pricing the Dhaka zones). Shipping is the merchant's own: `GET /v1/sales/settings/shipping` (flat rate, free-over threshold, pickup, `ship_to_countries`), set by the merchant on the console's Checkout links page (permission `sales.settings.manage`); an address refused as `not_shipped` is a country missing from that list |
| "A link was posted publicly by mistake" | `POST /v1/checkout/links/{id}/revoke` or ops action `checkout.revoke_link`. A link that already produced an order cannot be revoked (the order exists; cancel it in sales) |
| What does the kill switch do? | The public and tenant API answer `503 module_killed` (the check uses the **link's tenant**, so a per-tenant kill stops that merchant's links only); consumers and jobs pause and resume on release. In-process ports (`Links`) are not guarded (open question D-064). Nothing is lost: links and submissions persist |
| How do I replay or repair? | Re-run the sweep: enqueue `checkout.expire_links` for the tenant (unique per 5-minute bucket). Event consumers are replayable from the outbox/inbox ([outbox runbook](../../runbooks/outbox-and-events.md)); double deliveries are harmless |
| Which jobs run? | `checkout.expire_links` (per tenant): created in the same transaction as every link, scheduled for the first 5-minute bucket after `expires_at`; stamps `expired_at`, publishes `checkout.link.expired` once per link, purges per `purge_after_days`, then reschedules itself for the next expiry. 5 attempts, 2-minute timeout ([jobs runbook](../../runbooks/jobs.md)). `checkout.forget_device_keys` (daily, all workspaces, beta D6): blanks the device pseudonyms of consents older than 30 days (`contracts.DeviceKeyRetention`). |
| What can wake someone up? | Checkout down for all tenants is SEV1 ([incident matrix](../../logbook/incidents/README.md)); a spike of `checkout_submissions_total{outcome="rejected"}`; dead-lettered `checkout__*` consumers (`platform.inbox status='dead'`) |
| Demo data | `owletly seed` prints the clickable demo URLs (3 carts, a tracking link, an advance-fee link) and fills ~30 days of history for the funnel. Re-running never fails: an expired or revoked demo link is renewed in place (new URL), a demo link someone ordered through is kept and `<key>-r2` takes its place. For one-link-per-subject purposes (advance fee, tracking) a live link the seeder did not make (shield's advance-fee link) is shown instead and never superseded (`TestReviewSeedLeavesShieldsAdvanceLinkAlone`) |

## 10. Security and privacy

* **Bearer links.** A link is not a login (security §4.3): it authorises only the actions of its purpose on its
  reference. Anyone holding a link can place the order, so links are single-use, expiring and revocable, and the URL
  is only shown to holders of `checkout.link.manage`. A forwarded link shows the page with **masked** prefill
  (`01•••••5678`, first four characters of the street); the first submit by anyone else on a used link is 409.
* **Forgery and probing.** HMAC-SHA256 with a key derived from `OWLETLY_LINK_SECRET` (≥ 32 characters in prod; the dev
  default is refused in prod by the platform config), constant-time compare, one opaque 404 for malformed / forged /
  unknown tokens, distinct 404 codes only for *validly signed* dead links. The link id is a UUIDv7 and the 16-byte MAC
  makes guessing infeasible.
* **Tenant isolation.** The tenant is read from the token only after the MAC verified, then every query runs under
  forced RLS in that tenant's transaction; the row's tenant must equal the token's. Staff routes take the tenant from
  the credential.
* **PII.** Names, phones and street addresses live on the order and the CRM contact, not in checkout: `submissions`
  keeps `phone_hmac` (HMAC-SHA256 with `OWLETLY_PII_PEPPER`, for replay detection), IP and user agent (dispute record,
  R in [security §2.3](../security.md)), and a payload of what was shown (lines, prices, district). Events and logs never
  carry the token or PII.
* **Abuse.** Platform per-IP limit on `/public/v1/*`; per link **and client IP** hourly budgets for submit and quote
  (security §9; `submit_attempts_per_hour`, `quote_requests_per_hour`, 429 + `retry_after`; fails open if the cache is
  down; someone else holding the link cannot lock the customer out); request
  bodies are strictly decoded (unknown fields rejected, 1 MiB cap); text is trimmed, control characters dropped and
  length-bounded; no raw SQL concatenation (the only dynamic SQL is a whitelist of group-by expressions chosen in code).
* **Headers.** `Cache-Control: no-store`, `Referrer-Policy: no-referrer`, `X-Content-Type-Options: nosniff` on every public
  response; no cookies, so no CSRF surface.
* **Tokens in request logs (platform).** The token is a path segment, so the platform access log (`path`) and the
  problem+json `instance` carry it, and `platform.idempotency_keys.path` stores it. Requested from platform: log the
  route pattern (or a redacted path) for `/public/v1/checkout/*` (§12).
* **Idempotency table.** The platform stores responses of POSTs that carry an `Idempotency-Key` for 24 h, scoped per
  client IP on public routes; a submit response contains the (re-derivable) status token. Accepted.

Module rows of the STRIDE tables: [security §2.3](../security.md), §4.3, §9.

## 11. Testing

`cd services/core && OWLETLY_TEST_DATABASE_URL='postgres://owletly:owletly@localhost:55432/postgres?sslmode=disable' go test -p 2 ./internal/modules/checkout/...`

* **Unit / table tests** (no database): token format, tampering and expiry boundary (`platform/linktoken/linktoken_test.go`, with
  the tokens each module issued before the move, byte for byte); manifest and
  settings schema validate their own defaults, link state, line picking, cart merging, customer validation, districts
  (the 64 districts equal `apps/checkout/src/districts.ts`), masking, stages and next actions, link planning, TTL / URL
  rules, deterministic seed ids (`domain_test.go`).
* **Integration** (`testkit`, isolated database per run, ports faked by *embedding* the interface so providers can add
  methods freely — `fakes_test.go`): issue and page, submit + replay + concurrency, validation, line rules, vouchers and
  quote, dead links, status and advance flow, draft-order links, event consumers (including poison payloads), tenant API
  and permissions per role, tenant isolation, expiry sweep, actions, rate limits, module guards on public links, the
  `Links` port, settings as live knobs, stats, health, running without crm, contact linking, rejected submissions and
  rollback (`checkout_integration_test.go`, `extra_test.go`); the seeder — alive, idempotent, survives use, renews
  expired demo links, no-op without a catalog (`seed_test.go`); the review regressions of 2026-11-21
  (`review_test.go`, `review_internal_test.go`), 2026-11-22 (`review2_test.go`) and 2026-11-27 (`review3_test.go`), §13.
* **End to end** (manual, last run 2026-11-20): migrate + seed an empty database with the real identity, books, stock,
  crm, sales and checkout modules, start `owletly-core --role=api`, then: page → quote → submit → replay → stranger (409) →
  status → advance link (`pay_advance`) → tracking link → tenant list / stats / create / revoke → role checks.

**Tax (2026-12-02).** The page never computes tax: totals come from sales, which prices with the workspace
country's regime (sales.md §3.2.1: VAT-inclusive in Bangladesh, GST-inclusive in Australia, no tax where the country
has no regime). Every `totals` object (quote, submit, status, draft totals) adds `tax_label`, the regime's tax name
from the workspace's country pack (`"VAT"`, `"GST"`, `""` = none computed). The page names that tax and no other
(BUG-0549, 2026-12-13; apps/checkout `taxShown`): "Prices include GST." under the total when the prices include it,
a line of its own when it is added on top, nothing when no tax is computed (`tax_minor` 0) or it has no name.
`TestQuoteNamesTheCountrysTax`; apps/checkout `form.test.ts`, `StatusScreen.test.ts`. Since the link's own totals
carry no tax, the page never calls its own sum (items − discount + delivery) the total (BUG-1054, 2026-12-18;
apps/checkout `preQuoteTotal`): while the first quote loads the total is a dash beside the updating spinner, and
without a quote (`quote_error`, or the quote failed) the row reads "Subtotal, before any added tax".

## 12. Known limitations and open questions

**Pay-first (2026-12-01):** the hold's TTL reads payments' `attempt_ttl_minutes` from the settings store (read-only;
requested from payments: expose the attempt lifetime on `PaymentProviderStatus` or a port method), and the choices
read shield's `advance_fee_goods_ready_to_ship` the same way (BUG-1012) · a Bangladeshi shop that disallows cash on
delivery and attests its goods are not ready to ship has no payment choice left, so its page cannot take an order
(correct under DCOG ৩.২.১০, but nothing warns the merchant yet) · a retry of a pay-first order already placed
(`POST …/orders/{token}/pay`) does not re-read the choices, so it is still paid online after the merchant switches
the attestation off (the order was placed while the goods were ready) · a voucher on a
pay-first order is validated when priced but redeemed only at confirmation (two concurrent unpaid drafts can carry the
same single-use code; the second confirmation is refused by play and the order flagged `needs_review`) · a live link
paid online keeps live's lock TTL; a capture after the lock lapsed is confirmed only if stock is still there · the
status page opens a missing first attempt on GET (repair after a crash between commit and `CreatePayment`) ·
`apps/checkout` must render `pay_online` / `payment_failed` / `paid` and call `…/pay` and `…/cod` (owned by the
checkout app).


| Limitation / question | Impact | Owner | Tracking |
|---|---|---|---|
| ~~No key rotation~~ Fixed 2026-12-18 (BUG-1001): tokens are verified with `OWLETLY_LINK_SECRET`, then each `OWLETLY_LINK_SECRET_PREVIOUS`; a link re-derived with the new secret (shown again) is accepted as the same link when it is the row's own id, tenant and expiry under a listed secret (`signer.Derives`), so the stored fingerprint keeps its reissue protection | A rotation keeps open links working while the old secret is listed (kb/runbooks/payments.md §6) | checkout | `TestTokenVerifiesWithPreviousSecret`, `TestLinkSurvivesSecretRotation` |
| Token format is a fixed 53-byte binary layout, not the JSON payload sketched in D-056 / security §4.3 (that payload would expose `tid` and `ref` in clear, against the "no order or tenant ids in clear" requirement) | Documentation drift; behaviour is stricter than the sketch | architecture (update D-056) | decision recorded in the 2026-11-20 report |
| Link purposes are the contract constants (`checkout`, `live_checkout`, `advance_fee`, `order_status`) in the API and the port; events use the catalog enum in `purpose` and the constant in `link_purpose` (fixed 2026-11-21; pulse had been dropping every event) | Catalog §3.7 should list `link_purpose` and the additive `order_status` value | architecture (catalog update) | 2026-11-21 report |
| A draft-order link cannot change the customer's name, phone, payment method or note: `contracts.Orders` only offers `UpdateShippingAddress`. A phoneless draft is refused (`order_phone_missing`); a different phone typed on the page is used for the crm contact and the replay key but the order keeps the draft's phone. The page offers no payment choice for a draft (since 2026-11-27) and the record carries the draft's method | Shield calls the phone staff typed | sales (`Orders.UpdateCustomer`) | platform request, 2026-11-21 report |
| ~~Link tokens appear in the platform access log `path`, in problem+json `instance` and in `platform.idempotency_keys.path`~~ **Resolved 2026-12-01** (httpx `RedactPath`) | Bearer secrets in logs (security §8: "secrets never logged") | platform (httpx) | platform request, 2026-11-21 report |
| shield's `linkJTI` parses a D-056 JSON token and always gets nil from checkout's D-112 token | `shield.advance_payments.link_jti` stays empty; use `Links.ResolveLink(token).ID` | shield | 2026-11-21 report |
| `checkout.link.*` and `checkout.submission.received` for a contact that crm later merges keep the old `contact_id` (checkout is not a `crm.contact.merged` consumer) | Prefill for an old link falls back to nothing if crm stops resolving the merged id | checkout | open |
| ~~In-process port calls ignore kill switches (D-064 open)~~ **Resolved 2026-12-01**: mutating `Links` calls refuse with `module_killed` | A killed checkout can still issue links to closer / live | platform | D-064 |
| `payment_methods` bkash / nagad rely on shield to require and collect the advance fee; with shield absent the order is simply created with that method | Customer is not asked to pay | shield | — |
| A used checkout token also serves the order status (items, totals, tracking, district) and, while it lives, the status token, so anyone holding the forwarded link can see them; D-115's "anyone else … learns nothing" holds for submit only | Same sensitivity as the status link itself; no PII; a tracking id can be looked up at the courier | checkout | accepted (design), noted in the 2026-11-21 review |
| ~~Choosing bKash / Nagad for the order makes sales store `prepaid`, but nothing collects a full prepayment~~ **Resolved 2026-12-01**: shield `collect_prepayment` requests the full due amount (the stored method stays sales' `prepaid`) | A "pay by bKash" customer is not asked to pay unless shield asks for an advance | sales / shield (who collects a prepaid order) | 2026-11-27 report |
| ~~The advance-fee page's `methods` is the fixed wallet set (bkash, nagad)~~ **Resolved 2026-12-02**: `methods` = the workspace's usable payments providers (`advanceMethods`) | — | — | ADR-0021 step 4 |
| `live.lock.created → checkout__link_for_lock` (catalog §3.10 / §4) is not consumed: live issues the link synchronously through `Links.IssueOrderLink` (one link per reservation, so a consumer would only re-find it) | Catalog drift | architecture (catalog update) | 2026-11-27 report |
| District list is duplicated in Go and `apps/checkout` | Drift risk | checkout app | `TestDistricts` asserts the Go list; the page should prefer the API's `districts` |
| The shop's site (§3.7, 2026-12-19): an open SSLCommerz attempt the shopper resumes (its own page) is not closed when the checklist stops being complete (a new attempt, `…/pay` after a decline, is: it fails `provider_unavailable`); outside Bangladesh no registration number can be given (shield's identity types are Bangladesh's); whether an Owletly-hosted page counts as the merchant's website for SSLCommerz is still SSLCommerz's Q-S2; the templates' wording and a mandatory Bangla block are for counsel (legal R13–R15); SSLCommerz's own payment banner (an image asset of theirs) is not shown, the card choice names the card brands and SSLCommerz in text | Founders to review the default (decision log, BUG-0600) | checkout / shield / legal | BUG-0600 |
| International checkout (§3.6, 2026-12-18): crm keys contacts by a Bangladeshi mobile, so a shopper outside Bangladesh is not linked to a contact (the order keeps the customer snapshot and the link's own contact); a submission without a phone has no `phone_hmac`, so its replay (and the used link's status) goes to whoever holds the link; only Australia's rules are known (every other country gets the generic limits); shipping amounts are in the workspace currency and an order in another currency is charged the same minor amounts | Founders to review the default (decision log, BUG-0490) | checkout / crm | BUG-0490 |

### 12.1 Changes from the UI review (2026-12-01)

- **Quote prices contact-bound vouchers.** `POST …/quote` passes the link's `contact_id` to `Orders.QuoteOrder`
  (submit already did), so a play voucher bound to the link's customer no longer fails `voucher_not_for_this_customer`.
- **Unknown district.** While no district is chosen (`delivery_known: false`) the quote's `delivery_minor` is 0 and
  `total_minor` / `due_minor` exclude delivery (sales would otherwise price the outside-Dhaka rate).
- **Lapsed advance request.** The status endpoint answers `next_action.type = "advance_expired"` (nothing to pay;
  shield's `advance_fee_expired_action` hands the order to the shop) when every advance-fee link of the order has
  lapsed; `pay_advance` without `payment_url` now only means the link is still being issued. The page (apps/checkout
`advanceNotice`) shows "Preparing your payment link" for the latter and "The advance was not paid in time" for
`advance_expired`; until 2026-12-13 it called a link still being issued expired (BUG-0563).
- **Sandbox links.** `contracts.LinkInput.Sandbox` (closer's "Try the agent") is stored in `source.sandbox`, exposed
  as `sandbox` on the link, filterable (`GET /links?sandbox=true|false`), carried on every `checkout.link.*` /
  `checkout.submission.received` event, and excluded from `GET /stats` unless `include_sandbox=true`.
- **Voucher problem codes** are sales' (`voucher_not_found`, `voucher_expired`, `voucher_already_redeemed`,
  `voucher_min_order_not_met`, `voucher_not_for_this_customer`, 503 `vouchers_unavailable`) plus checkout's
  `vouchers_disabled` / `voucher_not_applicable`; the SDK's `CheckoutProblemCode` lists them.
- Rows resolved below: link tokens in logs (httpx `RedactPath` replaces token segments with `{token}` in the access
  log, problem `instance` and `platform.idempotency_keys.path`); in-process port kill switches (D-064: issue/revoke
  refuse with `module_killed` while checkout is killed; `ResolveLink` keeps working); bKash / Nagad orders (shield
  `collect_prepayment` now asks for the full amount).

### 12.x Bangladesh card contingency (2026-12-03, dormant)

D-585 / D-586: the Bangladesh pack lists `card` as a GATED checkout method (`Pack.CheckoutMethodsGated`), served by the
gated provider `sslcommerz` (the merchant's own SSLCommerz store). Checkout appends the pack's gated methods after its
regular ones but offers them **only through a usable payments provider** — payments reports `sslcommerz` usable only
while the operator switch `payments.bd_card_contingency` is on and the merchant has enabled its store — never as a
legacy advance choice and never as the COD fallback. The option is `online:sslcommerz` (channel `card`), labelled
"Pay now by card (Visa / Mastercard)", with `note` / `note_bn` telling the shopper they pay the shop directly on
SSLCommerz's page and card details never reach Owletly (Owletly's role, founders 2026-12-03). The pay-first flow, retries,
cash-on-delivery fallback and capture handling are unchanged (provider-agnostic). A store whose own `payment_methods`
list leaves out `card` keeps its choice. Tests: `card_contingency_test.go`.

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-11-19 | Module built: links, tokens, public API, tenant API, events, sweep, seeder | — |
| 2026-11-20 | Verified end to end against the real providers; seeder survives used demo links and no longer pre-stamps `expired_at` on live history; `public_base_url` accepts a trailing slash; quote accepts the submit-shaped body; SDK client and this document | — |
| 2026-11-21 | Adversarial review: 10 defects fixed with regression tests (table below), KB and SDK updated | — |
| 2026-11-22 | Second adversarial review: R11–R16 and the sweep's health (tables below; this entry was written by the third review, the second was interrupted before documenting) | — |
| 2026-11-27 | Third adversarial review: R17–R21 fixed with regression tests, the second review's findings documented, SDK and this document updated | — |
| 2026-12-01 | Pay-first checkout (online prepayment): choices by country pack + payments providers, draft + stock hold + attempt, capture confirms, retry / COD fallback, `checkout.online_payments`, settings `legacy_wallet_methods`, `online_hold_grace_minutes`, `payment_methods` default `cod, bkash, card` | ADR-0021 |
| 2026-12-01 | UI review: quote contact, unknown-district totals, `advance_expired`, sandbox links, token redaction, D-064 | §12.1 |
| 2026-12-02 | Country-locked tax: `totals.tax_label` (VAT / GST / none) from the workspace's regime; pricing follows sales' regime defaults | §11 |
| 2026-12-02 | Advance fee on online payments: `advance.methods` = usable payments providers; the advance flow uses the payments `next_action` through shield's pay / return endpoints | §3.4, ADR-0021 step 4 |
| 2026-12-02 | Nagad first-class (founders): BD checkout methods `cod, bkash, nagad`; pay-first offers `online:nagad` next to `online:bkash` when usable; default `payment_methods` gains `nagad`; migration 0004 backfills Bangladeshi workspaces that offer bKash | §3.5, founders 2026-12-02 |
| 2026-12-03 | Bangladesh card contingency (dormant): gated method `card` offered through a usable `sslcommerz` provider only; `PaymentOption.note` / `note_bn` (who is paid) | §12.x, D-585 / D-586 |
| 2026-12-07 | Nagad left the checkout methods (founders: "Nagad only for our subscriptions"): `payment_methods` default and enum `cod, bkash, card`; legacy advance choices bKash only; migration `0005_nagad_subscriptions_only.sql` (`checkout.remove_nagad_method()`). **B-08:** "Powered by Owletly" can be hidden only on a paid plan (`contracts.Billing`: a priced plan, active / past due / grace); on a trial, the free or the alpha plan `PUT /v1/checkout/settings {show_powered_by:false}` answers `403 paid_plan_required` and a page whose plan lapsed shows the footer again. Tests: `TestNagadIsNeverOfferedToShoppers`, `TestPoweredByNeedsAPaidPlan` | founders 2026-12-07 (B-08) |
| 2026-12-12 | BUG-0456: `cod_available` is also offered with `pay_online` (an attempt open), where the store offers cash on delivery; `POST …/cod` cancels the open attempt. Not offered while payments does not answer for the attempt on record (`POST …/cod` could not cancel it); an attempt payments no longer knows counts as closed, so it is offered. The status page shows the cash-on-delivery button beside the pay button; which buttons each view renders is `onlineChoicesOf` (apps/checkout `online.ts`). Tests: `TestCODOfferedWhileAwaitingPayment`, apps/checkout `OnlinePay.test.ts` (renders the component) and `online.test.ts` | BUG-0456 |
| 2026-12-13 | apps/checkout: the summary and status page name the tax from `totals.tax_label` (VAT, GST or nothing) instead of a fixed "Prices include VAT." (BUG-0549); the status page says the advance link is being prepared for `pay_advance` without `payment_url`, and that the advance was not paid in time for `advance_expired` (BUG-0563). Tests: apps/checkout `form.test.ts`, `status.test.ts`, `StatusScreen.test.ts` (renders the screen) | §11, §12.1 |
| 2026-12-18 | BUG-0490 (founders' default, under D-1097, behind the country pack): international checkout. Outside Bangladesh the page asks for an international address (country, two lines, city, state / region, postcode; Australia's states and 4-digit postcode checked) with an optional phone and prices the merchant's own shipping (flat rate, free-over threshold, pickup) instead of the 64 districts and the Dhaka zones: `address_form`, `shipping`, `delivery_method` on quote / submit, status `delivery_method` / `delivery_city` / `delivery_region` / `delivery_country`; consumes sales' `contracts.Shipping`; a draft without a phone can be confirmed there; saved addresses the page cannot ship to are not offered. Bangladesh unchanged | §3.6 |
| 2026-12-19 | BUG-0600 (founders' default for Q73, backlog): the shop's own content on its pages, from its settings — legal name, address, phone, e-mail (`checkout.shop_details`), shield's registration number, and its terms, refund, privacy and delivery policies (`checkout.shop_policies`, versioned; plain templates in English and Bangla whose blanks the merchant fills and whose review it confirms); `site` on every link payload, the footer and a policy sheet in apps/checkout; an unchecked consent box before paying online (`accept_terms`, recorded in `checkout.consents` with the versions agreed to; the advance page through `POST …/consent`); the setup checklist on the console's `/checkout/shop`; the SSLCommerz card is offered only while the checklist is complete. Migration `0006_shop_site.sql`. After review the same day: a consent names the versions the page showed (`accepted_policies`, 409 `policies_changed`); shield's advance page hides the card and its pay refuses it until the checklist is complete, and refuses to pay without the payer's consent (`contracts.ShopSite`); a partly deleted blank is still a blank; templates are never served from a stale cache; no registration number outside Bangladesh (`country`, `identity_required`); a card order paid again (`…/pay` after a decline) opens no new SSLCommerz attempt while the checklist is incomplete (`provider_unavailable`, `TestCardRetryNeedsTheShopsSite`) Second review the same day: the privacy template says what the platform does with the shopper's details (the IP address and browser recorded; couriers' delivery-history checks, the messaging services and the software as recipients; no keeping period, the records being kept), with blanks for whom else the shop shares with and for offers; a phone may start with an area code in brackets or use dots; the console's done line names a registration number only when one is shown; shield's pay answers 409 `payment_closed` before `consent_required` and names the checkout page to agree on (`payment_url`). Tests: `TestShopSiteDetailsPoliciesAndChecklist`, `TestShopChecklistOutsideBangladesh`, shield `TestAdvanceConsentIsAskedWhereItCanBeGiven`, console `shop.test.tsx` | §3.7 |
| 2026-12-18 | BUG-1012: pay-first is not offered for Bangladeshi goods not ready to ship: a cart with a pre-order line (`payment.online_blocked_for_pre_order`, `PublicVariant.pre_order`; submit 422 `prepayment_not_for_pre_order`, recorded; apps/checkout hides the pay-now choices and preselects cash on delivery), and any cart of a merchant who switched shield's `advance_fee_goods_ready_to_ship` off (no online choice offered; quote / submit 400 `payment_method: not_available`). Advance page (BUG-1011): a 409 `advance_amount_changed` from shield's pay goes to the replacement advance's link it names (`payment_url`, marked `?payment=changed`: the new page shows the new amount and says why), because that link superseded, so revoked, the one paid on; without a link the page can open it says the new amount and reloads shield's view. `payment_closed` reloads the view. A view or pay call answering a dead link (`link_revoked`) offers nothing more and reloads the link or status page around it | §3 pay-first |
| 2026-12-25 | Public beta D1 (D-1686): the shopper fraud-check notice on every shopper page (apps/checkout's page frame), its version sent with the submit and the advance consent and stored on `checkout.consents.network_notice_version` (migration `0007_network_notice.sql`; a consent row is written whenever the page showed it), `contracts.ShopperNotices` for shield; the console's link drawer shows it. Tests: `TestNoticeVersionOnTheOrdersConsent`, apps/checkout `networkNotice.test.ts` | §3.7, [shield.md](shield.md) §10.2 |
| 2026-12-25 | Public beta D6 (ADR-0031): the device code — `device_key` on the submit, its pseudonym `checkout.consents.device_hmac` (migration `0008_device_key.sql`) only under a notice that names it (version 2026-12-25), `contracts.ShopperNotices.DeviceKey` for shield, the daily `checkout.forget_device_keys` (30 days). apps/checkout `lib/deviceKey.ts`; the notice text names the code. Tests: `TestDeviceKeyOnTheOrdersConsent`, apps/checkout `deviceKey.test.ts`, `deviceSubmit.dom.test.ts` | §3.7, [shield.md](shield.md) §10.3 |
| 2026-12-26 | D6 review: the device code is collected only where shield scores it (`rules.device_check` from `shield.device_reuse`, `contracts.FlagShieldDeviceReuse`; `shownDevice` drops a code sent otherwise), the notice's device sentence is conditional, and the new consumer `checkout__forget_erased_devices` (`crm.contact.archived` reason `erasure`) blanks the erased contact's device pseudonyms at once. Tests: `TestDeviceKeyOnTheOrdersConsent`, apps/checkout `deviceKey.test.ts`, `deviceSubmit.dom.test.ts`, `networkNotice.test.ts` | §3.7 |
| 2026-12-26 | D6 second review: `contracts.ShopperNotices.DeviceKey` also returns when the consent recorded the pseudonym (zero with `''`); shield keeps that time on its assessment and network copies, so a re-assessment cannot keep a copy past 30 days from the order. Tests: `TestDeviceKeyOnTheOrdersConsent` (the time is the submission's), shield `TestDeviceKeyRetentionRunsFromTheOrder` | §3.7, [shield.md](shield.md) §10.3 |

### Review log (2026-11-21)

| # | Severity | Defect | Fix | Test |
|---|---|---|---|---|
| R1 | high | Event `purpose` used the module constants (`checkout`, `live_checkout`) instead of the catalog enum (`order`, `live_lock`); pulse filters on `order` and dropped every checkout link event (empty cart funnel) | `purpose` = catalog value, `link_purpose` = constant | `TestReviewEventPurposeFollowsTheCatalog` |
| R2 | high | Live (stock-lock) links let the viewer raise or lower the quantity (`allow_qty_edit` applied to every cart link); sales adopts the reservation without reserving again, so an order for 3 rode on a 1-unit lock (oversell during a live sale) and dispatch committed the wrong quantity | reservation-backed links are fixed (`lineRuleFor`); no variant swap either | `TestReviewLiveLinkQuantitiesAreFixedByTheLock` |
| R3 | medium | `shield.advance_fee.paid` confirmed after the link's lifetime left the link expired; the sweep then published `checkout.link.expired` for a paid customer and the funnel counted it as lost | complete the newest unused link when none is alive | `TestReviewLateAdvancePaymentStillCompletesTheLink` |
| R4 | medium | The seeder's demo advance-fee link superseded shield's when the amounts differed, and a later `owletly seed` renewed its own superseded link in place: two payable links with different amounts for one order (D-117) | seeder shows an existing non-seeded live link for one-per-subject purposes | `TestReviewSeedLeavesShieldsAdvanceLinkAlone` |
| R5 | medium | Staff could send a draft-order link for a draft without a phone; the link cannot add one and sales refuses to confirm, so the customer hit `customer.phone required` | 422 `order_phone_missing` at create, page `quote_error`, submit (recorded) | `TestReviewDraftOrderLinkNeedsAPhoneOnTheOrder` |
| R6 | low | `reservation_ref` / `conversation_id` were cleaned when stored but matched raw (reuse, `RevokeLinksFor`, `live.lock.*`): duplicate live links, a link surviving its lock | `normRef` everywhere; invalid refs refused | `TestReviewReservationRefsAreMatchedAsStored`, `TestReviewNormRef` |
| R7 | low | A valid free-delivery or gift voucher was reported as `voucher_applied: false` (derived from a positive discount) | applied = priced with a code | `TestReviewFreeDeliveryVoucherIsReportedAsApplied` |
| R8 | low | The page summed line totals across currencies and still offered the cart | `currency_mismatch` quote error, other-currency lines not summed | `TestReviewPageNeverAddsDifferentCurrencies` |
| R9 | low | The manual purge deleted links whose expiry the sweep had not announced yet (no `checkout.link.expired`) | purge stamps and announces due expiries first | `TestReviewPurgeNeverDeletesAnUnannouncedExpiry` |
| R10 | low | `cleanText` counted only non-space runes, so names and addresses could be nearly twice their limit; a returning customer's typed area was dropped when the saved address was used | separators count; typed area / upazila / post code complete the saved address | `TestReviewCleanTextBoundsTheWholeString`, `TestReviewTypedAreaIsKeptWithTheSavedAddress` |

### Review log (2026-11-22)

| # | Severity | Defect | Fix | Test |
|---|---|---|---|---|
| R11 | high | A used link died with its token's signed expiry (checked before the row was read): a live viewer who ordered at minute 9 of a 10-minute lock link and reloaded (or whose phone retried the submit) at minute 11 was told "expired" instead of seeing the order; a paid advance page turned into "expired" | a correctly signed expired token may still read its row; only a used link passes, for a tracking link's lifetime from the submission | `TestReview2UsedLinkOutlivesItsTokenExpiry` |
| R12 | medium | The status token on replay / the used-link page was looked up only through `parent_link_id` and without checking it was alive: a draft-order submit that re-used staff's tracking link replayed with no token; a superseded tracking link was handed back (polling answered `link_revoked`) | `liveStatusLink`: the order's newest live `order_status` link, else the parent's | `TestReview2StatusTokenIsTheOrdersLiveTrackingLink` |
| R13 | medium | A draft-order link showed and quoted catalog prices, but confirming keeps the draft's own prices, discounts and delivery override (shown ৳2,800, confirmed at ৳3,200); the expected-price check compared with the catalog | draft lines, discount and fixed delivery on page and quote; expected price = the draft's | `TestReview2DraftLinkShowsTheDraftsOwnPrices` |
| R14 | medium | When no advance link was alive, a second `shield.advance_fee.paid` for the same order (webhook + reconciliation) marked an older attempt that ran out as paid and announced a second `checkout.link.completed` | `completedFor` guard | `TestReview2SecondPaidEventDoesNotPayAnOlderAttempt` |
| R15 | low | A link the sweep skipped (`FOR UPDATE SKIP LOCKED`, a submit held it) had a due expiry whose bucket was the running job: the unique key swallowed the reschedule and the link was never announced until an unrelated link was issued | a due expiry is scheduled into the next bucket after now | `TestReview2SweepComesBackForALinkItHadToSkip` |
| R16 | low | An advance-fee currency was stored as given ("usd" never equals "USD"; a non-ISO value 500'd in the database or was padded) | upper-cased, 3-letter ISO shape enforced (422) | `TestReview2AdvanceFeeCurrencyIsAnISOCode` |
| — | low (operability) | `Health` said nothing about the expiry sweep, the one background process behind `checkout.link.expired` and purging | `expiry_sweep` details; degraded when its last run failed | `TestReview2HealthReportsTheExpirySweep` |

### Review log (2026-11-27)

| # | Severity | Defect | Fix | Test |
|---|---|---|---|---|
| R17 | high | `shield.advance_fee.paid` with `unallocated: true` (shield kept the money without applying it: an older attempt paid after a newer one was created, a wrong amount, a second payment) completed the order's **current** advance-fee link: the customer's payment page said "paid", the status page's `pay_advance` lost its `payment_url` (no live link left) and the order sat in `advance_required` until shield expired or cancelled it | unallocated payments are ignored; only an allocated payment completes the link | `TestReview3UnallocatedAdvancePaymentLeavesTheLinkPayable` |
| R18 | medium | The advance-fee page's wallets were filtered by `payment_methods` (how the *order* is paid): a COD-only store (`["cod"]`, the common Bangladesh setup) that shield asks for an advance delivery fee showed an advance page with no wallet at all | `advance.methods` = the wallet set, independent of `payment_methods` (shield's page is authoritative) | `TestReview3AdvanceFeePageOffersWalletsOnACODOnlyStore` |
| R19 | medium | Submit / quote budgets were per link only (security §9 says "link jti + IP"): whoever else held a forwarded link could burn its hourly budget with garbage submits and lock the customer out of their own checkout (429 on a valid submit); this document claimed "honest customers are unaffected" | budget key = tenant, link, kind and client IP | `TestReview3RateLimitIsPerLinkAndClient` |
| R20 | low | A draft-order link offered the cod / bKash / Nagad picker although confirming a draft cannot change its payment method: the choice was silently dropped, a COD-only store refused a submit over a choice that did not apply, and the submission (dispute record) and `checkout.submission.received` recorded a method the order does not have | no `payment` block for draft links; `payment_method` ignored on quote / submit; record and events carry the order's method | `TestReview3DraftLinkPaymentIsTheDrafts` |
| R21 | low | The sweep purged in the same run that stamped expiries without requiring the stamp: with more than one batch (500) of expiries due (worker down, bulk import), links beyond the batch were deleted without their `checkout.link.expired` (R9 had fixed only the manual purge) | purge deletes only stamped expiries; the manual purge's dry run still counts what its real run deletes | `TestReview3SweepNeverPurgesAnUnannouncedExpiry`, `TestActions` |
