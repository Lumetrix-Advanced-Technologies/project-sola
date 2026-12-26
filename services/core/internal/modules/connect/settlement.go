package connect

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Money the channel collected (ADR-0025 §2, D-587, D-742): recorded, never held.
//
//	order paid on the channel   Dr clearing 1158.<conn> (total)          Cr customer advances (books RecordPayment)
//	channel fee on the order    Dr platform fees 6330 (fee)              Cr clearing (fee)                 [bookOrderFee]
//	order refunded by channel   Dr customer advances (paid)              Cr clearing (paid)                [refundChannelMoney]
//	payout paid to the bank     Dr bank (net) + fees + shipping           Cr clearing (gross − refunds − order fees already booked)
//	manual settlement           Dr bank (amount − fees) + fees            Cr clearing (amount)              [SettleClearing]
//
// Payouts are upserted by external id and booked only when final (paid). A posted payout whose status or amounts
// change is reversed (Ledger.ReverseEntry) and, when still paid, posted again under a new version of its source
// ref; one that stops being final (failed) stays reversed. Ledger.Post is idempotent on its source ref, so a crash
// between posting and recording never books twice. Sale lines settle their orders (clearing view).

// PullPayouts records the channel's payouts (new and changed) and brings books in line with them.
func (s *service) PullPayouts(ctx context.Context, tid, connID uuid.UUID, trigger string) error {
	c, err := s.connFor(ctx, tid, connID)
	if err != nil {
		return err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		return setNextPoll(ctx, tx, c.ID, "next_payouts_poll_at", s.now().Add(time.Duration(cfg.PayoutsPollMinutes)*time.Minute))
	})
	if err := s.gate(ctx, tid, c, commerce.CapPayoutsRead, c.Settings.Sync.Payouts); err != nil {
		return err
	}
	r := s.startRun(tid, c, RunPayouts, trigger)
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return s.finish(ctx, r, err, nil)
	}
	var cursor string
	_ = s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		cursor, err = getCursor(ctx, tx, c.ID, "payouts")
		return err
	})
	for page := 0; page < 10; page++ {
		pg, err := p.ListPayouts(ctx, commerce.PayoutQuery{Cursor: commerce.Cursor(cursor), Limit: 50})
		if err != nil {
			return s.finish(ctx, r, err, nil)
		}
		for _, po := range pg.Items {
			if err := s.recordPayout(ctx, tid, c, po); err != nil {
				r.itemFailed(po.ExternalID, err)
				continue
			}
			r.ItemsOK++
		}
		if string(pg.Next) != cursor {
			cursor = string(pg.Next)
			if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return setCursor(ctx, tx, tid, c.ID, "payouts", cursor, s.now()) }); err != nil {
				return s.finish(ctx, r, err, nil)
			}
		}
		if !pg.HasMore {
			break
		}
	}
	res, perr := s.reconcilePayouts(ctx, tid, c, cfg)
	if perr != nil {
		r.itemFailed("books posting", perr)
	}
	return s.finish(ctx, r, nil, map[string]any{"posted": res.Posted, "reversed": res.Reversed, "waiting": res.Waiting})
}

// recordPayout upserts one payout and its lines.
func (s *service) recordPayout(ctx context.Context, tid uuid.UUID, c Connection, po commerce.Payout) error {
	if err := po.Validate(); err != nil {
		return apperr.Unprocessable("invalid_payout", err.Error())
	}
	row := Payout{ID: ids.New(), ConnectionID: c.ID, ExternalPayoutID: cleanText(po.ExternalID, 200), Status: cleanCode(po.Status),
		Currency: strings.ToUpper(po.Currency), GrossMinor: po.Gross.Minor, FeesMinor: po.Fees.Minor, ShippingMinor: po.Shipping.Minor,
		RefundsMinor: po.Refunds.Minor, AdjustmentsMinor: po.Adjustments.Minor, NetMinor: po.Net.Minor, PaidAt: po.PaidAt,
		LinesCount: min(len(po.Lines), 5000)}
	now := s.now()
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		up, err := upsertPayout(ctx, tx, tid, row, now)
		if err != nil {
			return err
		}
		lines := po.Lines
		if len(lines) > 5000 {
			lines = lines[:5000]
		}
		return replacePayoutLines(ctx, tx, tid, up, lines, now)
	})
}

// payoutResult counts what reconcilePayouts did.
type payoutResult struct {
	Posted, Reversed, Waiting int
}

// reconcilePayouts posts final payouts, reverses postings that no longer match the channel, and leaves the rest
// waiting (scheduled / in transit: nothing reached the bank yet).
func (s *service) reconcilePayouts(ctx context.Context, tid uuid.UUID, c Connection, cfg Settings) (payoutResult, error) {
	var res payoutResult
	led, err := ports.Get[contracts.Ledger](s.d.Ports)
	if err != nil {
		return res, nil // books not installed: payouts stay recorded (pending)
	}
	var pending []Payout
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		pending, err = pendingPayouts(ctx, tx, c.ID)
		return err
	}); err != nil || len(pending) == 0 {
		return res, err
	}
	clearing := c.ClearingAccountCode
	if clearing == "" {
		if clearing, err = s.ensureClearing(ctx, tid, c); err != nil {
			return res, err
		}
	}
	if _, err := led.EnsureAccount(ctx, tid, contracts.AccountSpec{Code: cfg.Accounts.Fees, Name: "Marketplace & platform fees",
		Type: contracts.AccountExpense, Subtype: "platform_fees"}); err != nil {
		return res, err
	}
	var lastErr error
	for _, po := range pending {
		now := s.now()
		fp := po.fingerprint()
		// 1. the booked version no longer matches the channel: reverse it (idempotent in books)
		if po.PostingStatus == "posted" && po.postedFingerprint != fp && po.JournalEntryID != nil {
			rev, err := led.ReverseEntry(ctx, tid, *po.JournalEntryID, cleanText("payout "+po.ExternalPayoutID+" changed on "+c.Platform+" ("+po.Status+")", 200))
			if err != nil {
				lastErr = err
				_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
					_, err := tx.Exec(ctx, `UPDATE connect.payouts SET posting_error=left($2,500), updated_at=$3 WHERE id=$1`, po.ID,
						"reversal failed: "+apperr.From(err).Message, now)
					return err
				})
				continue
			}
			if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
				if err := setPayoutReversed(ctx, tx, po.ID, rev, now); err != nil {
					return err
				}
				// the orders this payout settled are owed again until another payout (or the next version) settles them
				if _, err := tx.Exec(ctx, `UPDATE connect.order_links SET settled_payout_id=NULL, settled_at=NULL, settlement='', updated_at=$2
					WHERE settled_payout_id=$1`, po.ID, now); err != nil {
					return err
				}
				return s.publish(ctx, tx, tid, contracts.EventConnectPayoutReversed, po.ID.String(), contracts.PayoutRecordedEvent{ConnectionID: c.ID,
					Platform: c.Platform, ExternalPayoutID: po.ExternalPayoutID, Currency: po.Currency, GrossMinor: po.GrossMinor,
					FeesMinor: po.FeesMinor, ShippingMinor: po.ShippingMinor, RefundsMinor: po.RefundsMinor, NetMinor: po.NetMinor, JournalEntryID: &rev})
			}); err != nil {
				lastErr = err
				continue
			}
			res.Reversed++
			po.PostingStatus = "reversed"
		}
		// 2. not final yet (scheduled, in transit) or failed: nothing reached the bank
		if !po.final() {
			res.Waiting++
			if po.PostingStatus == "failed" {
				_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return setPayoutPosting(ctx, tx, po.ID, "pending", "", nil, now) })
			}
			continue
		}
		// 3. book the current version: the fees already booked per order are read, netted out and the posting recorded
		// in one transaction under the connection's fee lock (bookOrderFee takes it too), so an order's fee booked
		// concurrently is either netted out here or sees this payout and is not booked again
		version := po.PostingVersion + 1
		var postErr error
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			if err := lockFees(ctx, tx, c.ID); err != nil {
				return err
			}
			lines, err := payoutLines(ctx, tx, po.ID)
			if err != nil {
				return err
			}
			prebooked, err := prebookedFees(ctx, tx, c.ID, lines)
			if err != nil {
				return err
			}
			prebooked = min(prebooked, po.FeesMinor, po.GrossMinor)
			entry, err := led.Post(db.WithTx(ctx, tx), tid, payoutEntry(c, po, clearing, cfg, prebooked, version))
			if err != nil {
				postErr = err
				return err // rolled back; recorded as failed below
			}
			if err := setPayoutPosted(ctx, tx, po.ID, entry, fp, version, prebooked, now); err != nil {
				return err
			}
			if ext := saleOrders(lines); len(ext) > 0 {
				pid := po.ID
				if _, err := settleOrderLinks(ctx, tx, c.ID, ext, &pid, "payout", now); err != nil {
					return err
				}
			}
			return s.publish(ctx, tx, tid, contracts.EventConnectPayout, po.ID.String(), contracts.PayoutRecordedEvent{ConnectionID: c.ID,
				Platform: c.Platform, ExternalPayoutID: po.ExternalPayoutID, Currency: po.Currency, GrossMinor: po.GrossMinor,
				FeesMinor: po.FeesMinor, ShippingMinor: po.ShippingMinor, RefundsMinor: po.RefundsMinor, NetMinor: po.NetMinor, JournalEntryID: &entry})
		}); err != nil {
			if postErr != nil {
				_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
					return setPayoutPosting(ctx, tx, po.ID, "failed", apperr.From(postErr).Message, nil, now)
				})
			}
			lastErr = err
			continue
		}
		res.Posted++
	}
	return res, lastErr
}

// saleOrders are the external order ids a payout's sale lines settle.
func saleOrders(lines []PayoutLine) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range lines {
		if l.Type == commerce.PayoutSale && l.ExternalOrderID != "" && !seen[l.ExternalOrderID] {
			seen[l.ExternalOrderID] = true
			out = append(out, l.ExternalOrderID)
		}
	}
	return out
}

// lockFees serialises a connection's fee bookings for the rest of the transaction: an order's fee booked per order
// (bookOrderFee) and a payout posting that nets it out (prebookedFees) take the same lock, so whichever comes second
// sees the first one's booking and the fee is never booked twice.
func lockFees(ctx context.Context, tx pgx.Tx, connID uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "connect:fees:"+connID.String())
	return err
}

// feeBookedByPayout reports whether a posted payout already booked an order's fee: it lists a fee line for the order,
// and the order's fee was not booked per order when it posted (fee_entry_id is never cleared, so a link still without
// one cannot have been netted out). Typical case: the order's import failed and succeeded only after the payout.
func feeBookedByPayout(ctx context.Context, tx pgx.Tx, connID uuid.UUID, ext string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM connect.payout_lines l JOIN connect.payouts p ON p.id = l.payout_id
		WHERE l.connection_id=$1 AND l.external_order_id=$2 AND l.type='fee' AND l.amount_minor < 0 AND p.posting_status='posted')`,
		connID, ext).Scan(&ok)
	return ok, err
}

// settleFromPostedPayouts marks an order link settled when a payout already posted pays it out (a sale line), for a
// link created or imported after that payout: otherwise the clearing view would count it as owed and a manual
// settlement could book it a second time.
func settleFromPostedPayouts(ctx context.Context, tx pgx.Tx, connID uuid.UUID, ext string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links o SET settled_payout_id=p.id, settled_at=$3, settlement='payout', updated_at=$3
		FROM connect.payout_lines l JOIN connect.payouts p ON p.id = l.payout_id
		WHERE o.connection_id=$1 AND o.external_order_id=$2 AND o.settled_at IS NULL
		  AND l.connection_id=$1 AND l.external_order_id=$2 AND l.type='sale' AND p.posting_status='posted'`, connID, ext, now)
	return err
}

// prebookedFees is the part of a payout's per-order fee lines connect already booked per order (ExternalOrder.ChannelFee):
// for each order, at most the fee booked on it.
func prebookedFees(ctx context.Context, tx pgx.Tx, connID uuid.UUID, lines []PayoutLine) (int64, error) {
	perOrder := map[string]int64{}
	for _, l := range lines {
		if l.Type == commerce.PayoutFee && l.ExternalOrderID != "" && l.AmountMinor < 0 {
			perOrder[l.ExternalOrderID] += -l.AmountMinor
		}
	}
	if len(perOrder) == 0 {
		return 0, nil
	}
	keys := make([]string, 0, len(perOrder))
	for k := range perOrder {
		keys = append(keys, k)
	}
	rows, err := tx.Query(ctx, `SELECT external_order_id, fee_minor FROM connect.order_links WHERE connection_id=$1 AND external_order_id = ANY($2)
		AND fee_entry_id IS NOT NULL`, connID, keys)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	total := int64(0)
	for rows.Next() {
		var ext string
		var fee int64
		if err := rows.Scan(&ext, &fee); err != nil {
			return 0, err
		}
		total += min(fee, perOrder[ext])
	}
	return total, rows.Err()
}

// payoutRef is the books source ref of a payout version (version 1 keeps the original ref).
func payoutRef(c Connection, p Payout, version int) string {
	ref := "payout:" + c.ID.String() + ":" + p.ExternalPayoutID
	if version > 1 {
		ref += fmt.Sprintf(":v%d", version)
	}
	return ref
}

// payoutEntry is the balanced books entry of a payout:
//
//	Dr bank (net, Cr when negative) + Dr fees (− order fees already booked) + Dr shipping
//	(+ Dr misc for negative adjustments) = Cr clearing (gross − refunds − order fees already booked; Dr when negative)
//	(+ Cr other income)
func payoutEntry(c Connection, p Payout, clearing string, cfg Settings, prebooked int64, version int) contracts.JournalEntryInput {
	cur := p.Currency
	m := func(v int64) money.Amount { return money.New(v, cur) }
	var ls []contracts.JournalLine
	add := func(code string, debit, credit int64, memo string) {
		if debit > 0 {
			ls = append(ls, contracts.JournalLine{AccountCode: code, Debit: m(debit), Memo: memo})
		} else if credit > 0 {
			ls = append(ls, contracts.JournalLine{AccountCode: code, Credit: m(credit), Memo: memo})
		}
	}
	if p.NetMinor >= 0 {
		add(cfg.Accounts.Bank, p.NetMinor, 0, "payout received")
	} else {
		add(cfg.Accounts.Bank, 0, -p.NetMinor, "payout debit")
	}
	add(cfg.Accounts.Fees, p.FeesMinor-prebooked, 0, "platform fees")
	add(cfg.Accounts.Shipping, p.ShippingMinor, 0, "shipping fees")
	if p.AdjustmentsMinor < 0 {
		add(cfg.Accounts.Misc, -p.AdjustmentsMinor, 0, "payout adjustments")
	} else {
		add(cfg.Accounts.Other, 0, p.AdjustmentsMinor, "payout adjustments")
	}
	// refunds the channel paid buyers out of this payout were booked per order against the clearing account
	// (refundChannelMoney: Dr customer advances / Cr clearing), so they offset what the payout clears: Cr clearing
	// (gross − refunds − order fees already booked). 2026-12-05 review: they debited 2320 "Customer refunds payable",
	// which nothing credits, and a refund Shopify reported in the same payout as the sale was booked twice.
	if cl := p.GrossMinor - prebooked - p.RefundsMinor; cl >= 0 {
		add(clearing, 0, cl, "collected by "+c.Platform+" less refunds")
	} else {
		add(clearing, -cl, 0, "refunds taken back by "+c.Platform)
	}
	date := time.Time{}
	if p.PaidAt != nil {
		date = *p.PaidAt
	}
	memo := "Payout " + p.ExternalPayoutID + " from " + c.Platform
	if version > 1 {
		memo += fmt.Sprintf(" (version %d)", version)
	}
	return contracts.JournalEntryInput{Date: date, Memo: memo, SourceModule: ModuleID, SourceRef: payoutRef(c, p, version), Currency: cur, Lines: ls}
}

// bookOrderFee books the fee the channel kept from an order's money (ExternalOrder.ChannelFee) once the money is
// recorded: Dr platform fees / Cr the connection's clearing account. Idempotent (source ref per order).
func (s *service) bookOrderFee(ctx context.Context, tid uuid.UUID, c Connection, o commerce.ExternalOrder) {
	if o.ChannelFee.Minor <= 0 {
		return
	}
	var link OrderLink
	var ok bool
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		link, ok, err = orderLinkByExternal(ctx, tx, c.ID, o.ExternalID, false)
		return err
	}); err != nil || !ok || !link.PaymentRecorded || link.FeeEntryID != nil {
		return
	}
	led, err := ports.Get[contracts.Ledger](s.d.Ports)
	if err != nil {
		return
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return
	}
	clearing := c.ClearingAccountCode
	if clearing == "" {
		if clearing, err = s.ensureClearing(ctx, tid, c); err != nil {
			return
		}
	}
	if _, err := led.EnsureAccount(ctx, tid, contracts.AccountSpec{Code: cfg.Accounts.Fees, Name: "Marketplace & platform fees",
		Type: contracts.AccountExpense, Subtype: "platform_fees"}); err != nil {
		s.d.Log.Warn("connect: fees account unavailable; order fee not booked yet", "connection", c.ID, "code", apperr.From(err).Code)
		return
	}
	cur := strings.ToUpper(orDefault(o.ChannelFee.Currency, o.Currency))
	fee := o.ChannelFee.Minor
	// checked again, booked and recorded in one transaction under the connection's fee lock (reconcilePayouts takes
	// it too): a payout posted before this order was imported already booked its fee line
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if err := lockFees(ctx, tx, c.ID); err != nil {
			return err
		}
		link, ok, err := orderLinkByExternal(ctx, tx, c.ID, o.ExternalID, true)
		if err != nil || !ok || !link.PaymentRecorded || link.FeeEntryID != nil {
			return err
		}
		if covered, err := feeBookedByPayout(ctx, tx, c.ID, o.ExternalID); err != nil || covered {
			return err
		}
		entry, err := led.Post(db.WithTx(ctx, tx), tid, contracts.JournalEntryInput{Date: orTime(o.UpdatedAt, s.now()), Currency: cur,
			SourceModule: ModuleID, SourceRef: "fee:" + c.ID.String() + ":" + o.ExternalID,
			Memo: "Fee kept by " + c.Platform + " on order " + orDefault(o.Number, o.ExternalID),
			Lines: []contracts.JournalLine{
				{AccountCode: cfg.Accounts.Fees, Debit: money.New(fee, cur), Memo: "channel fee"},
				{AccountCode: clearing, Credit: money.New(fee, cur), Memo: "kept by " + c.Platform},
			}})
		if err != nil {
			return err
		}
		return setOrderLinkFee(ctx, tx, link.ID, fee, entry, s.now())
	}); err != nil {
		s.d.Log.Warn("connect: order fee not booked", "connection", c.ID, "code", apperr.From(err).Code)
	}
}

// --- clearing view ----------------------------------------------------------------------------------------------

// ClearingOrder is one channel-collected order still owed to the merchant.
type ClearingOrder struct {
	OrderLinkID     uuid.UUID  `json:"order_link_id"`
	OrderID         *uuid.UUID `json:"order_id,omitempty"`
	ExternalOrderID string     `json:"external_order_id"`
	ExternalNumber  string     `json:"external_number,omitempty"`
	PaymentMethod   string     `json:"payment_method,omitempty"`
	AmountMinor     int64      `json:"amount_minor"` // collected − fee kept by the channel
	Currency        string     `json:"currency"`
	CollectedAt     time.Time  `json:"collected_at"`
	AgeDays         int        `json:"age_days"`
}

// ClearingView is what a channel (or the payment gateway behind it) still owes the merchant, aged.
type ClearingView struct {
	ConnectionID uuid.UUID         `json:"connection_id"`
	Platform     commerce.Platform `json:"platform"`
	DisplayName  string            `json:"display_name"`
	AccountCode  string            `json:"account_code"`
	Currency     string            `json:"currency"`
	// BalanceMinor is the clearing account's ledger balance (books): the money still owed. BooksAvailable false =
	// books is not installed and the balance is derived from the orders alone.
	BalanceMinor   int64 `json:"balance_minor"`
	BooksAvailable bool  `json:"books_available"`
	// OutstandingMinor is the part of the balance the unsettled orders explain (oldest settled first when a payout
	// does not list its orders); UnexplainedMinor = balance − outstanding (adjustments, refunds, older history).
	OutstandingMinor int64 `json:"outstanding_minor"`
	UnexplainedMinor int64 `json:"unexplained_minor"`
	// LedgerBalanceMinor / LedgerCurrency: the clearing account's books balance as books keeps it (the workspace's
	// base currency). When that is not the connection's currency (a USD Whop shop in a BDT workspace) the view is
	// built from the orders in the connection's currency instead and BooksAvailable is false (2026-12-05 review: a
	// BDT balance was compared with USD order amounts).
	LedgerBalanceMinor int64  `json:"ledger_balance_minor" ts:"?"`
	LedgerCurrency     string `json:"ledger_currency,omitempty"`
	// PerOrder: the channel's payouts list the orders they pay, so every unsettled order is outstanding; otherwise
	// the balance is explained newest orders first (FIFO).
	PerOrder   bool             `json:"per_order" ts:"?"`
	Buckets    map[string]int64 `json:"buckets" ts:"Record<'0_7' | '8_14' | '15_30' | '31_60' | '61_plus', number>"` // 0_7 | 8_14 | 15_30 | 31_60 | 61_plus days since collected
	ByMethod   map[string]int64 `json:"by_method"`
	OldestDays int              `json:"oldest_days"`
	Orders     []ClearingOrder  `json:"orders"` // outstanding, oldest first (at most 100)
}

func ageBucket(days int) string {
	switch {
	case days <= 7:
		return "0_7"
	case days <= 14:
		return "8_14"
	case days <= 30:
		return "15_30"
	case days <= 60:
		return "31_60"
	}
	return "61_plus"
}

// Clearing builds the clearing view of one connection (or every connection that collects money).
func (s *service) Clearing(ctx context.Context, tid uuid.UUID, connID *uuid.UUID) ([]ClearingView, error) {
	conns, err := s.List(ctx, tid, true)
	if err != nil {
		return nil, err
	}
	led, _ := ports.Get[contracts.Ledger](s.d.Ports)
	now := s.now()
	out := []ClearingView{}
	for _, c := range conns {
		if connID != nil && c.ID != *connID {
			continue
		}
		if connID == nil && c.ClearingAccountCode == "" {
			continue
		}
		v := ClearingView{ConnectionID: c.ID, Platform: c.Platform, DisplayName: c.DisplayName, AccountCode: c.ClearingAccountCode,
			Currency: c.Currency, Buckets: map[string]int64{"0_7": 0, "8_14": 0, "15_30": 0, "31_60": 0, "61_plus": 0},
			ByMethod: map[string]int64{}, Orders: []ClearingOrder{}}
		var open []ClearingOrder
		if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT id, order_id, external_order_id, external_number, payment_method, total_minor - fee_minor - reduced_minor,
				coalesce(currency,''), coalesce(collected_at, created_at) FROM connect.order_links
				WHERE connection_id=$1 AND payment_recorded AND settled_at IS NULL AND platform_collected
				ORDER BY coalesce(collected_at, created_at) DESC, id DESC LIMIT 5000`, c.ID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var o ClearingOrder
				if err := rows.Scan(&o.OrderLinkID, &o.OrderID, &o.ExternalOrderID, &o.ExternalNumber, &o.PaymentMethod, &o.AmountMinor,
					&o.Currency, &o.CollectedAt); err != nil {
					return err
				}
				o.AgeDays = int(now.Sub(o.CollectedAt).Hours() / 24)
				open = append(open, o)
			}
			return rows.Err()
		}); err != nil {
			return nil, err
		}
		sum := int64(0)
		for _, o := range open {
			sum += o.AmountMinor
			if v.Currency == "" {
				v.Currency = o.Currency
			}
		}
		v.BalanceMinor = sum
		if led != nil && c.ClearingAccountCode != "" {
			if b, err := led.BalanceOf(ctx, tid, c.ClearingAccountCode, now); err == nil {
				v.LedgerBalanceMinor, v.LedgerCurrency = b.Balance.Minor, b.Balance.Currency
				// books keeps balances in the base currency: comparable with the orders only in that currency
				if v.Currency == "" || b.Balance.Currency == "" || strings.EqualFold(b.Balance.Currency, v.Currency) {
					v.BalanceMinor, v.BooksAvailable = b.Balance.Minor, true
					if b.Balance.Currency != "" {
						v.Currency = b.Balance.Currency
					}
				}
			}
		}
		if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM connect.payout_lines WHERE connection_id=$1 AND type='sale'
				AND external_order_id <> '')`, c.ID).Scan(&v.PerOrder)
		}); err != nil {
			return nil, err
		}
		var outstanding []ClearingOrder
		add := func(o ClearingOrder) {
			outstanding = append(outstanding, o)
			v.OutstandingMinor += o.AmountMinor
			v.Buckets[ageBucket(o.AgeDays)] += o.AmountMinor
			v.ByMethod[orDefault(o.PaymentMethod, c.Platform)] += o.AmountMinor
			v.OldestDays = max(v.OldestDays, o.AgeDays)
		}
		if v.PerOrder || !v.BooksAvailable {
			// payouts name their orders (settled_at is exact) or there is no comparable balance: every unsettled order
			// is outstanding; whatever the balance does not explain (negative included) shows as unexplained
			// (2026-12-05 review: a negative balance hid every genuinely unpaid order)
			for _, o := range open {
				add(o)
			}
		} else {
			// newest first: the orders that make up the balance are outstanding; older ones were settled by payouts
			// that do not list their orders (FIFO)
			remaining := max(v.BalanceMinor, 0)
			for _, o := range open {
				if remaining <= 0 {
					break
				}
				o.AmountMinor = min(o.AmountMinor, remaining)
				remaining -= o.AmountMinor
				add(o)
			}
		}
		v.UnexplainedMinor = v.BalanceMinor - v.OutstandingMinor
		sort.Slice(outstanding, func(i, j int) bool { return outstanding[i].CollectedAt.Before(outstanding[j].CollectedAt) })
		if len(outstanding) > 100 {
			outstanding = outstanding[:100]
		}
		v.Orders = append(v.Orders, outstanding...)
		out = append(out, v)
	}
	if connID != nil && len(out) == 0 {
		return nil, apperr.NotFound("connection", *connID)
	}
	return out, nil
}

// SettleInput settles channel-collected orders the channel (or its payment gateway) paid out outside a payout
// owletly can read: a Shopify order paid through a bKash or SSLCOMMERZ app, a WooCommerce gateway payment.
type SettleInput struct {
	ExternalOrderIDs []string   `json:"external_order_ids" ts:"!"`
	FeesMinor        int64      `json:"fees_minor"`       // what the gateway kept
	Reference        string     `json:"reference" ts:"!"` // the gateway's settlement / bank reference
	SettledAt        *time.Time `json:"settled_at,omitempty"`
}

// SettleResult is the outcome of SettleClearing.
type SettleResult struct {
	Settled        int        `json:"settled"`
	AmountMinor    int64      `json:"amount_minor"`
	FeesMinor      int64      `json:"fees_minor"`
	Currency       string     `json:"currency"`
	JournalEntryID *uuid.UUID `json:"journal_entry_id,omitempty"`
}

// SettleClearing books a manual settlement: Dr bank (amount − fees) + Dr fees / Cr clearing (amount), and marks the
// orders settled. Idempotent per (connection, orders, reference).
func (s *service) SettleClearing(ctx context.Context, tid, connID uuid.UUID, in SettleInput) (SettleResult, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return SettleResult{}, err
	}
	ref := cleanText(in.Reference, 120)
	if len(in.ExternalOrderIDs) == 0 || len(in.ExternalOrderIDs) > 500 || ref == "" || in.FeesMinor < 0 {
		return SettleResult{}, apperr.Invalid("invalid settlement", apperr.Field("external_order_ids", "required",
			"1 to 500 external order ids, a reference and non-negative fees"))
	}
	c, err := s.getConnection(ctx, tid, connID)
	if err != nil {
		return SettleResult{}, err
	}
	led, err := ports.Get[contracts.Ledger](s.d.Ports)
	if err != nil {
		return SettleResult{}, err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return SettleResult{}, err
	}
	ext := make([]string, 0, len(in.ExternalOrderIDs))
	for _, e := range in.ExternalOrderIDs {
		if e = strings.TrimSpace(e); e != "" {
			ext = append(ext, e)
		}
	}
	sort.Strings(ext)
	clearing := c.ClearingAccountCode
	if clearing == "" {
		if clearing, err = s.ensureClearing(ctx, tid, c); err != nil {
			return SettleResult{}, err
		}
	}
	if in.FeesMinor > 0 {
		if _, err := led.EnsureAccount(ctx, tid, contracts.AccountSpec{Code: cfg.Accounts.Fees, Name: "Marketplace & platform fees",
			Type: contracts.AccountExpense, Subtype: "platform_fees"}); err != nil {
			return SettleResult{}, err
		}
	}
	at := s.now()
	if in.SettledAt != nil && !in.SettledAt.IsZero() {
		at = in.SettledAt.UTC()
	}
	// read, post and mark settled in ONE transaction under the connection's fee lock (payout postings take it too),
	// with the links locked: two settlements of the same orders (or a payout settling them meanwhile) can never both
	// book (2026-12-05 review: three concurrent settlements posted three entries for one order)
	var res SettleResult
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if err := lockFees(ctx, tx, c.ID); err != nil {
			return err
		}
		var amount int64
		var cur string
		var found []string
		rows, err := tx.Query(ctx, `SELECT external_order_id, total_minor - fee_minor - reduced_minor, coalesce(currency,'') FROM connect.order_links
			WHERE connection_id=$1 AND external_order_id = ANY($2) AND payment_recorded AND platform_collected AND settled_at IS NULL
			ORDER BY external_order_id FOR UPDATE`, c.ID, ext)
		if err != nil {
			return err
		}
		for rows.Next() {
			var e, oc string
			var a int64
			if err := rows.Scan(&e, &a, &oc); err != nil {
				rows.Close()
				return err
			}
			if cur != "" && oc != cur {
				rows.Close()
				return apperr.Unprocessable("currency_mismatch", "the orders are in different currencies")
			}
			cur, amount, found = oc, amount+a, append(found, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(found) == 0 {
			return apperr.Unprocessable("nothing_to_settle", "none of these orders is collected and unsettled")
		}
		if in.FeesMinor > amount {
			return apperr.Invalid("invalid settlement", apperr.Field("fees_minor", "out_of_range", "fees exceed the amount settled"))
		}
		m := func(v int64) money.Amount { return money.New(v, cur) }
		lines := []contracts.JournalLine{{AccountCode: clearing, Credit: m(amount), Memo: "settled outside a payout"}}
		if net := amount - in.FeesMinor; net > 0 {
			lines = append(lines, contracts.JournalLine{AccountCode: cfg.Accounts.Bank, Debit: m(net), Memo: "settlement " + ref})
		}
		if in.FeesMinor > 0 {
			lines = append(lines, contracts.JournalLine{AccountCode: cfg.Accounts.Fees, Debit: m(in.FeesMinor), Memo: "gateway fees"})
		}
		entry, err := led.Post(db.WithTx(ctx, tx), tid, contracts.JournalEntryInput{Date: at, Currency: cur, SourceModule: ModuleID,
			SourceRef: "settle:" + c.ID.String() + ":" + digestHex([]byte(strings.Join(found, ",") + "|" + ref))[:24],
			Memo:      "Settlement " + ref + " of " + fmt.Sprint(len(found)) + " " + c.Platform + " orders", Lines: lines})
		if err != nil {
			return err
		}
		n, err := settleOrderLinks(ctx, tx, c.ID, found, nil, "manual", s.now())
		if err != nil {
			return err
		}
		if n != int64(len(found)) { // cannot happen under the lock; never book more than what is marked settled
			return apperr.Conflict("settlement_conflict", "some of these orders were settled meanwhile; try again")
		}
		if err := s.audit(ctx, tx, "connect.clearing.settled", "connect.connection", c.ID.String(), nil,
			map[string]any{"orders": len(found), "amount_minor": amount, "fees_minor": in.FeesMinor, "reference": ref, "journal_entry_id": entry}); err != nil {
			return err
		}
		res = SettleResult{Settled: len(found), AmountMinor: amount, FeesMinor: in.FeesMinor, Currency: cur, JournalEntryID: &entry}
		return nil
	})
	if err != nil {
		return SettleResult{}, err
	}
	return res, nil
}

// refundChannelMoney: the channel paid the buyer back money it had collected (an order cancelled, refunded or
// returned on the channel, before or after its payout). The recorded channel payment is refunded out of the
// connection's clearing account (books: Dr customer advances / Cr clearing; sales then shows the order's paid amount
// back to zero instead of a refund the merchant would still owe). Before a payout the order leaves the clearing view
// (settlement "refunded"); after one, the channel takes the money back from a later payout, whose refund line then
// offsets clearing (payoutEntry). Idempotent (books refund reference; refund_recorded_at).
// BUG found by the E2E scenario TestConnect (2026-12-04): before, such an order stayed "owed" by the channel in the
// clearing account forever and sales showed its whole total as refund due. 2026-12-05 review: returned orders and
// refunds after a payout were not covered (customer advances stayed open; the payout's refund line debited 2320).
func (s *service) refundChannelMoney(ctx context.Context, tid uuid.UUID, c Connection, o commerce.ExternalOrder) error {
	if !o.PlatformCollected || o.PaymentStatus != commerce.PaymentRefunded {
		return nil
	}
	var link OrderLink
	var ok bool
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		link, ok, err = orderLinkByExternal(ctx, tx, c.ID, o.ExternalID, false)
		return err
	}); err != nil || !ok || !link.PaymentRecorded || link.RefundRecordedAt != nil {
		return err
	}
	if rf, err := ports.Get[contracts.PaymentRefunds](s.d.Ports); err == nil {
		ref := linkPaymentRef(c, link)
		if _, err := rf.RefundRecordedPayment(ctx, tid, contracts.RecordedRefundInput{Method: contracts.PayPlatform, Reference: ref,
			RefundReference: ref + ":refund", RefundedAt: orTime(o.UpdatedAt, s.now()), Reason: "paid back to the buyer by " + c.Platform}); err != nil &&
			!apperr.IsNotFound(err) {
			return err
		}
	}
	now := s.now()
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := settleOrderLinks(ctx, tx, c.ID, []string{o.ExternalID}, nil, "refunded", now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE connect.order_links SET refund_recorded_at=$2, updated_at=$2 WHERE id=$1`, link.ID, now)
		return err
	})
}
