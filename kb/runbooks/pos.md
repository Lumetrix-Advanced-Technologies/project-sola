# Runbook — owlERP POS at the counter: registers, a day's close, offline rules and printers

> Status: **Living** · Owner: owlERP team with Ops · Created 2026-12-25 · Last reviewed 2026-12-25 (B5: §2.1)
> Module: [`pos.md`](../architecture/modules/pos.md) (§3 the sale, §5 the API, §12 the app) · Decisions: D-587 and D-1679 (counter payments
> are record-only), D-1680 (Android, tablets and Chrome; offline replay; the oversell flag), D-1689 (no fiscal device; Mushak-6.3 fields on
> the receipt), D-1081 ("Owletly" only as an optional footer) · [ADR-0029](../adr/0029-branches-branch-scoped-roles-and-pos.md) ·
> Code: `apps/console/src/pos` (the app), `services/core/internal/modules/pos` (the API)

Contents: 1 Register set-up · 2 A day's close · 3 Offline rules · 4 Printers and scanners · 5 When a sale is held · 6 Troubleshooting ·
7 Limitations

The POS app is the console's `/pos` route tree: full-screen, keyboard-first, on the same sign-in as the console. Open it from the
sidebar ("Point of sale"), or install the console from Chrome on the till ("Add to Home screen") and use its "Point of sale" shortcut.

---

## 1. Register set-up

One register per till of a branch. A branch manager (role `branch_manager`) or an owner or admin sets them up; a cashier cannot
(`pos.register.manage`).

1. **Branch and warehouse.** The branch must exist (Stock → Branches) with a default warehouse: the register sells from that
   warehouse as it is when the register is created. Receive the branch's stock into it first.
2. **Create the register** at `/pos/setup` → New register: the branch, a short code (receipts are numbered `CODE-000001`, gapless
   per register) and a name.
3. **Payment methods.** Cash, the merchant's **own** bKash merchant QR or number, the merchant's **own** card terminal. Owletly never
   takes, holds or settles a counter payment (D-587, D-1679): the customer pays the merchant, the cashier records the TrxID or the
   terminal's approval code. Nagad is built but off (flag `pos.nagad_counter`, D-1120): leave it unticked.
4. **bKash.** Enter the bKash merchant number (`01XXXXXXXXX`; `+880` is accepted and stored in the local form) and the bKash
   merchant QR: on a device with a camera, "Scan it" reads the printed QR (the browser's own reader or zxing); otherwise paste
   the text the QR holds. The till draws the QR for the customer; nothing of it is a payment request of Owletly's.
5. **Receipt.** Header and footer (up to 500 characters each), the paper (80 mm by default, or 58 mm) and whether "Owletly" prints
   at the foot (off by default: the receipt is the merchant's, D-1081). A branch with a **BIN** (Stock → Branches) prints a
   Mushak-6.3 VAT invoice with the seller's name, address and BIN and the VAT split; a branch without one prints a cash memo.
6. **Selling past the stock** (`allow_negative`): off by default. Off, the till refuses a sale its last synced stock cannot cover,
   and the server refuses one its stock cannot (422 `insufficient_stock`). On, such a sale goes through only once the cashier
   confirms it, and it is flagged to the manager: on the till's Manager screen and the server's `GET /v1/pos/sales?oversold=true`.
   Never silently accepted (D-1680).
7. **Members.** Give cashiers the `cashier` role for their branch (Settings → Team): they sell, take returns, open, count and close
   sessions and pay cash in and out, at their branch's registers only.
8. **The till device.** Chrome on Android, a tablet or a computer. Open `/pos` once **online**, pick the register and let it sync
   (the bar says "All synced"): the app, the register, its branch and the catalogue are now on the device for offline use. Do this
   again after a new release: a new version installs in the background and takes over the next time the app starts, or at once
   with "Update now" (the register picker, or the download button of the till's bar); it never reloads in the middle of a sale.
9. **Language.** বাংলা / English on the register picker or the till's bar: every screen and the receipt follow it, on this device.

## 2. A day's close

1. **Open** in the morning: the register → Open a session with the float counted in the drawer (online).
2. **During the day**, cash paid out (a delivery, petty expenses) or in (a float top-up) goes through Session report → Cash in or
   out with a reason; with an account code it is posted to the books (an expense, or a cash transfer account: petty cash 1102, the
   bank 1110 / 1111), without one it is moved to or from the safe and posts nothing.
3. **Before the close, sync.** The Close screen refuses to close while sales are still on the till ("N sales have not reached the
   server yet"): press "Send now" online. Settle every **held** sale first (§5), or the count will be over by their cash.
4. **Count** the drawer and close: the expected cash = float + cash sales after change − cash refunds + paid in − paid out; the
   variance (counted − expected) is posted to the books (over: Dr till 1101 / Cr 6990; short: Dr 6990 / Cr till), once per
   session. The session report opens: print it for the day's file (Print).
5. **Card and bKash** takings are not in the drawer: they wait on 1154 (card terminal clearing) and 1150 (bKash wallet) until the
   merchant's own statement import settles them (§2.1).

### 2.1 Reconciling the day with the merchant's statements (B5)

Owletly takes no money at the counter (D-587, D-1679): the customer paid the merchant's bKash and the merchant's card terminal, and
the cashier recorded the TrxID or the approval code. The merchant's own statements are what confirm the money arrived.

1. **The POS day.** `GET /v1/pos/day?date=YYYY-MM-DD` (or, for an operator, the tenant page's **POS day** card in ops; it is an
   audited read with your access reason). `reconciled: true` means till cash + recorded wallet and card receipts = sales − refunds
   for the sessions opened that day. `reconciled: false` is a defect in the counter's own records, not a missing statement: report
   it with the date and the branch.
2. **bKash.** Export the merchant's bKash statement for the day and import it in Books → Bank statements on account **1150** with
   auto-match (`POST /v1/books/bank-statements`, `auto_match: true`; JSON lines are accepted). Each receipt whose description or
   reference names the TrxID the cashier recorded is matched to its sale's payment. Reconcile the transfer to the bank with the
   counterpart **1110** (and match it again on the bank's statement), a bKash fee with **6310**.
3. **Card.** Import the acquirer's settlement report on **1154** the same way: each sale by its approval code; the fee (MDR) with
   **6310**; the net payout with **1110**. 1154 is then back to what the acquirer still owes.
4. **What stays awaiting.** The POS day's `awaiting_*` lists the receipts no statement line was matched to yet: a statement not
   imported, or a TrxID typed wrong at the counter (match it by hand: the line's suggestions, then Reconcile with its ledger line).
   A TrxID already recorded for another sale is refused at the counter (409 `reference_taken`, §5).
5. **Refunds paid back by bKash or card.** The POS day does not follow a refund to the statement: reconcile the outbound line
   on the merchant's statement (on 1150 or 1154) by hand with the refund's ledger line (the line's suggestions, then Reconcile).

A session closed from another device (the manager's phone) while the till was offline is fine: the till's sales from that shift
land in their own session when it syncs, as **late** sales, and the server restates that session's expected cash and variance with
a correcting entry (Dr 6990 / Cr till for the late cash; pos.md §3). The session report shows "N synced after the close: cash
restated"; `GET /v1/pos/sales?late=true` lists them.

## 3. Offline rules

| Rule | What the till does |
|---|---|
| **What works offline** | Selling: search, scan, cart, discounts, totals with the VAT split (priced exactly as sales will: the pricing terms come with the catalogue), cash, bKash and card payments recorded, the provisional receipt printed. |
| **What needs the server** | Opening and closing a session, returns, cash in and out, the session report, the customer lookup, setting registers up. |
| **Customer phone** | Type the number and press "Find" to name a known customer on the sale and its receipt. Change the number afterwards and the customer found is dropped: the sale then carries the new phone only, until "Find" is pressed again. |
| **The queue** | Every sale is written to the till's queue (IndexedDB) first and sent at once when online; offline it waits. On reconnect (or "Sync now", or every minute) the queue is sent **in the order the sales were rung up**. Each sale carries its `client_id`: a sale sent twice (a lost answer) is answered with the first one (200 `replayed`), never sold twice. |
| **Sessions** | Each queued sale names the session it was rung up in and its time; it lands in that session (late if the session has closed since) or is refused and held (§5). It never lands in the session open now. |
| **How long a till may stay offline** | A sale reaches the server no later than `max_offline_hours` after it was rung up (72 h by default; ops sets it per workspace, pos.md §8): older, it is refused (`sold_too_long_ago`) and held. The bar warns once the oldest waiting sale is half that old: connect the till. |
| **Prices** | The price shown is the catalogue's at the last sync; the server prices the sale **as of its `sold_at`**, so a festival price that began in between does not refuse it. A list price changed in between does (`price_changed`, §5). |
| **Stock** | The till knows the register warehouse's stock at the last sync, less what synced sales took since and what its queue still has to send. A sale past that is refused, or on an `allow_negative` register confirmed and flagged (§1.6). |
| **Catalogue sync** | Full the first time, once a day and when a held price's `valid_until` has passed (an event ends, a season turns); otherwise only what changed since the last sync (`updated_since`). A price event written or begun since makes the server send everything again. |
| **Receipts offline** | Numbered provisionally, `CODE-P<device>-00001` (the register's code, this device's four-character tag, a sequence), with "Offline receipt: the sale is recorded when the till syncs, and keeps this provisional number". The server keeps the number with the sale: the real receipt (a reprint once synced) prints it as the provisional receipt it replaces, and Returns finds the sale by either number. A sale the server refused prints no receipt (§5). |
| **The seller on the receipt** | The till prints the receipt from its copy of the branch (name, address, BIN, trade licence, phone) and sends that seller block with the sale; the sale keeps it, so a reprint is always the receipt the customer holds. A sale rung up before a change to the branch reached the till (a BIN added while it was offline) is recorded as printed — a cash memo stays a cash memo — and listed for the manager under "Receipt shows the branch as it was" (`GET /v1/pos/sales?seller_differs=true`). The branch manager checks it against the branch's change in the audit log (Stock → Branches, `stock.branch.updated`); a block the branch never had is a cashier's error or worse, and is handled like a cash variance. After changing a branch's BIN or address, let every till of the branch sync before selling (it refreshes its copy). |
| **Signed out offline** | A till renews its sign-in while it is online, so it stays signed in through a shift. One offline for longer than its session (12 hours by default) keeps selling: the bar says the sign-in expired. Once online the sign-in page says so; sign in again on the same browser and the queue is sent. Never clear the browser's site data on a till with sales waiting (the bar says "N to sync"). |
| **Private windows** | The till warns "This browser does not let the till keep data": sales cannot wait offline there. Use a normal Chrome window. |
| **A device that leaves the shop** | The till keeps the catalogue, the sales waiting to be sent (with a customer's phone and name when one was given) and the last 100 receipts in the browser, unencrypted ([security.md §2.1.3](../architecture/security.md)). Before a phone or tablet is handed on, sold or repaired elsewhere: sync until the bar shows nothing to send, sign out, then clear the browser's site data for the console (Chrome: Settings → Privacy → Site settings → the console's address → Delete data). |

## 4. Printers and scanners

**Receipt printers (D-1680: the system print dialog first).** Any ESC/POS thermal printer the device can print to: on Android, the
printer's own print service app (or Mopria) over USB OTG, Bluetooth or Wi-Fi; on a computer, its system driver. In the print dialog
choose the printer, set the paper to the roll (58 or 80 mm, as the register's setting), margins none, scale 100 %, headers and
footers off; Chrome remembers it. The receipt is black on white, monospaced, at the roll's width; only the receipt prints.

**The printer on the till directly (ESC/POS, the second step).** The printer button of the till's bar → Print receipts:
- **On a USB receipt printer**: plug it in (USB OTG on Android), Connect a printer, pick it in Chrome's list. Chrome remembers it:
  the till reconnects by itself next time. On Windows the printer must not be claimed by an installed driver (use the WinUSB
  driver, e.g. with Zadig, or the Android / ChromeOS till); on Linux the user needs access to the device (a udev rule).
- **On a Bluetooth receipt printer** (BLE): switch it on, Connect a printer, pick it. After Chrome restarts, press Reconnect.
- Characters per line: 32 for 58 mm paper, 48 for 80 mm (42 on some 80 mm printers): "Print a test" shows which fits.
A receipt then prints at once, with no dialog, in the till's language: a Bangla line is printed as an image drawn with the Bengali
font. If the printer does not answer, the receipt goes through the print dialog instead and the bar's printer button turns amber.

**The cash drawer** plugs into the printer's drawer port (RJ-11). Tick "Open the cash drawer after a cash sale": it opens when a sale
paid (partly) in cash is completed. "Open the drawer" opens it by hand (giving change for a note, a float top-up). A drawer works
only through an ESC/POS printer connected this way; the print dialog cannot open it.

**Scanners.** A USB or Bluetooth **keyboard-wedge** scanner works everywhere: set it to send Enter after the code (most do by
default). Scanned into the search box, the product is added; scanned anywhere else on the sale screen, it is caught and added too.
Type `3*` before a code to add three. The **camera** scans too, on any device with one (the camera button by the search box; the
console allows the camera for its own origin only): Chrome on Android reads with its own barcode reader, every other browser with
zxing (hold the code steady and close). Without a camera the button is not shown.

**Keys.** F2 or `/` search, ↑ ↓ pick, Enter add, F4 the sale's discount, F8 clear the sale, F9 (or Ctrl+Enter) pay, Enter in
the payment completes the sale, then Enter prints the receipt.

## 5. When a sale is held

The server refused a queued sale for a reason a retry will not fix. The till keeps it, shows "N held for the manager" in its bar,
and the **Manager** screen lists each with the server's code. Nothing is dropped silently.

| Code | Meaning | What to do |
|---|---|---|
| `sold_outside_session` | Rung up after its session was closed (from another device, while the till was offline), or before it opened. | **Ring up again in the open session**: it is sent again in the session open now, its time now, its note saying when it was really sold. A branch manager rings it up **at the price paid** (priced as of when it was sold); a cashier's re-ring is priced now. |
| `sold_too_long_ago` | The till kept it offline longer than `max_offline_hours`. | **Ring up again in the open session** (priced now: an older price is out of reach too); settle any difference with the customer. |
| `insufficient_stock` | The register does not sell past its stock and the warehouse has not enough. | Receive the stock (or correct the count), then **Send again**. |
| `price_changed` | A list price changed between the sale and the sync, or a price the sale took (a flash price) has ended since: a cashier's sale stated as sold earlier is never cheaper than now. | A branch manager signs in on the till and rings it up again **at the price paid**; otherwise settle the difference with the customer, or **Give up** and record it by hand. |
| `priced_at_forbidden` | A cashier's till sent a sale re-rung at the price paid. | A branch manager signs in on the till and sends it again. |
| `method_unavailable` | The register no longer takes a method the sale was paid with (or Nagad while `pos.nagad_counter` is off). | Put the method back on the register, **Send again**. |
| `reference_taken` | The bKash or Nagad TrxID is already recorded for another counter sale (a typo, or the same screen shown twice). | Check the TrxID in the merchant's bKash app. The same payment: the sale is already recorded, **Give up** this one. A TrxID typed wrong: **Give up** this one and sell it again at the till with the right TrxID (a resend or a re-ring would send the same TrxID again, so the app offers only **Give up**). |
| `branch_forbidden`, `session_mismatch`, `register_archived` | The member, the session or the register does not fit any more. | Fix the member's branch or the register; **Send again**. |

**Give up** removes the sale from the till: no order, no stock moved, no money in the books. Account for the goods and the money
by hand (a manual order in Sales, a journal in Books). It cannot be undone.

## 6. Troubleshooting

| Symptom | Check |
|---|---|
| "This till does not know the register yet" | The device never synced the register: connect once and open it. |
| "No catalogue on this till yet" | The first sync has not finished: stay online until the bar says "All synced". |
| A product scans as unknown | It is new or its barcode changed since the last sync: "Sync now". Check the barcode on the product in Stock. |
| The till says offline but the network is up | A captive Wi-Fi portal or the API is down: open any console page; the queue keeps the sales meanwhile. |
| `till_account_mismatch` when opening, closing or moving cash | pos's `till_account_code` is not books' account of cash payments (`payment_method_accounts.cash`): set the two to the same account in ops (module settings of pos and books) and try again; nothing was posted. A late sale refused with it is held on the till: once the two agree, the manager sends it again from the held list (Manager page). |
| Sales stay "to sync" online | The API answers 5xx or the member was signed out: sign in again; see the API's health (`pos` in ops Health: `degraded` names a missing port). |
| The receipt prints at the wrong width | The print dialog's paper size, not the register: §4. |
| The camera button is missing | The device has no camera the browser offers: use a wedge scanner. |
| "Connect a printer" lists nothing | USB: the printer is claimed by a system driver (Windows: see §4), or the cable is charge-only. Bluetooth: the printer is classic Bluetooth, not BLE: print through the dialog with its print service app. |
| The receipt prints garbled characters | The characters per line do not match the paper (§4), or the printer is not ESC/POS: use the print dialog. |
| The till keeps an old version after a release | It takes over at the next start of the app; or press "Update now". Other console pages load the new version at once. |

## 7. Limitations

Returns, opening and closing sessions need the network. A Bluetooth printer is reconnected by hand after Chrome restarts; printing
with no dialog at all through the system print dialog is Chrome's kiosk mode, not the app's. Whether a provisional serial on a
Mushak-6.3 invoice given offline satisfies the NBR is for D-1689 / track B8 (pos.md §13). Branch prices are track B7. Wallet and
card takings are confirmed only by the merchant's own statement import (§2.1): there is no bKash or acquirer API at the counter.
