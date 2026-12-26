package pos

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// A counter sale (kb/architecture/modules/pos.md §3). One transaction does it all, so the till's client_id either
// names a complete sale or nothing:
//
//  1. the register is locked (its sales are serialised; the receipt numbers stay gapless) and the sale's session read:
//     the one the till names (session_id, an offline sale: B4) or else the open one, sold_at within its time; a sale
//     replayed after its session closed is recorded in it as late and the session's cash is restated;
//  2. a sale already recorded under the client_id is returned as it is (the till sent it again: a retry, an offline
//     replay);
//  3. the sales order is created through the Orders port — channel pos, the register's branch, every line from the
//     register's warehouse, source.pos_sale_id — so prices, VAT, the stock reservation and the order's events are the
//     ones of every order; a register that sells past its stock reserves with AllowNegativeStock and the sale is
//     flagged oversold (D-1680) for every product the warehouse is below zero of once the reservation holds its
//     stock locked (so a concurrent sale at another register of the warehouse cannot slip an oversell past the flag);
//  4. the payments are settled against the order's total (cash gives change, nothing else does) and each is recorded
//     twice, never initiated (D-587, D-1679): on the order (Orders.RecordPayment) and in books
//     (Invoicing.RecordPayment against the method's money account: the till 1101, the merchant's bKash or Nagad wallet,
//     the card terminal's clearing account), under the same method and reference, so books' echo
//     (books.payment.recorded) counts once on the order; the TrxID or approval code goes to books as the payment's
//     statement reference, so the merchant's own statement import settles the wallet and card receivables (B5);
//  5. the order is walked to delivered (sales approves a counter sale at confirmation whatever verification_mode says;
//     ready_for_dispatch → dispatched → delivered): dispatch commits the reservation
//     (stock moves the goods to the customer, books posts COGS) and books invoices the order and applies the payments
//     from the events, exactly as for every order;
//  6. the sale, its lines and payments are stored and pos.sale.recorded is published.

// SaleInput is POST /v1/pos/registers/{id}/sales.
type SaleInput struct {
	ClientID      string             `json:"client_id" ts:"!"` // the till's id of the sale: sent again, it returns the same sale
	ContactID     *uuid.UUID         `json:"contact_id"`
	Customer      contracts.Customer `json:"customer" ts:"{ name?: string; phone?: string; email?: string }"` // optional (walk-in)
	Lines         []SaleLineInput    `json:"lines" ts:"!"`
	DiscountMinor int64              `json:"discount_minor"` // order-level discount
	Payments      []TenderInput      `json:"payments" ts:"!"`
	SoldAt        *time.Time         `json:"sold_at"` // the till's clock (default now)
	// SessionID is the session the till rang the sale up in (the POS app always sends it; an offline sale replayed
	// later keeps its own). Omitted = the register's open session. Either way sold_at must fall within the session
	// (422 sold_outside_session); a session of another register is 422 session_mismatch.
	SessionID *uuid.UUID `json:"session_id"`
	Notes     string     `json:"notes"`
	// ProvisionalNumber is the number the till printed on the receipt it gave the customer before the server answered
	// (an offline sale: <code>-P<device>-00001). It is kept with the sale, shown on its receipt and found by
	// GET /sales?number=, so a provisional receipt always leads to the sale in the books (B4 review).
	ProvisionalNumber string `json:"provisional_number"`
	// PricedAt prices the sale at an earlier instant than sold_at: the manager ringing a held offline sale up again
	// in the open session at the price the customer paid (pos.register.manage only, the branch manager's and not the
	// cashier's: 403 priced_at_forbidden otherwise; not after sold_at, not older than max_offline_hours). Omitted =
	// sold_at.
	PricedAt *time.Time `json:"priced_at"`
	// Seller is the seller block the till printed on the customer's receipt (the POS app always sends it: the workspace's
	// name and the branch as its copy had them). The sale keeps it, so a reprint is the invoice the customer holds; when
	// it is not the branch as read now, the sale is flagged seller_differs for the manager. Omitted = the branch as read
	// now (an API client that prints the server's receipt).
	Seller *ReceiptSeller `json:"seller"`
}

// SaleLineInput is a line rung up at the till.
type SaleLineInput struct {
	ProductID uuid.UUID `json:"product_id" ts:"!"`
	Qty       qty.Qty   `json:"qty" ts:"! number | string"`
	// UnitPriceMinor is the price the till showed (optional): it must be the catalogue's (422 price_changed).
	UnitPriceMinor *int64 `json:"unit_price_minor"`
	DiscountMinor  int64  `json:"discount_minor"` // the line's discount (total, not per unit)
}

// saleRecordedEvent is the pos.sale.recorded payload (event-catalog §3.19). No customer name or phone.
type saleRecordedEvent struct {
	SaleID             uuid.UUID      `json:"sale_id"`
	Number             string         `json:"number"`
	RegisterID         uuid.UUID      `json:"register_id"`
	SessionID          uuid.UUID      `json:"session_id"`
	BranchID           uuid.UUID      `json:"branch_id"`
	OrderID            uuid.UUID      `json:"order_id"`
	OrderNumber        string         `json:"order_number"`
	ContactID          *uuid.UUID     `json:"contact_id"`
	Currency           string         `json:"currency"`
	TotalMinor         int64          `json:"total_minor"`
	TaxMinor           int64          `json:"tax_minor"`
	ChangeMinor        int64          `json:"change_minor"`
	Payments           []eventPayment `json:"payments"`
	Oversold           bool           `json:"oversold"`
	OversoldProductIDs []uuid.UUID    `json:"oversold_product_ids"`
	Late               bool           `json:"late"` // replayed after its session closed (the session's cash was restated)
	CashierID          *uuid.UUID     `json:"cashier_id"`
	SoldAt             time.Time      `json:"sold_at"`
}

type eventPayment struct {
	Method      string `json:"method"`
	AmountMinor int64  `json:"amount_minor"`
}

func (in *SaleInput) normalize(cfg Settings, now time.Time) error {
	in.ClientID = strings.TrimSpace(in.ClientID)
	if in.ClientID == "" || len(in.ClientID) > 100 {
		return fieldErr("client_id", "required", "the till's id of the sale (1 to 100 characters)")
	}
	if len(in.Lines) == 0 {
		return fieldErr("lines", "required", "at least one line")
	}
	if len(in.Lines) > 200 {
		return fieldErr("lines", "too_many", "at most 200 lines")
	}
	for i, l := range in.Lines {
		switch {
		case l.ProductID == uuid.Nil:
			return fieldErr(fmt.Sprintf("lines[%d].product_id", i), "required", "a product")
		case l.Qty.Raw() <= 0:
			return fieldErr(fmt.Sprintf("lines[%d].qty", i), "invalid", "a positive quantity")
		case l.DiscountMinor < 0:
			return fieldErr(fmt.Sprintf("lines[%d].discount_minor", i), "invalid", "a discount is zero or more")
		}
	}
	if in.DiscountMinor < 0 {
		return fieldErr("discount_minor", "invalid", "a discount is zero or more")
	}
	if len(in.Payments) > 10 {
		return fieldErr("payments", "too_many", "at most 10 payments")
	}
	for i := range in.Payments {
		p := &in.Payments[i]
		p.Method = strings.ToLower(strings.TrimSpace(p.Method))
		p.Reference = clean(p.Reference, 100)
		if !slices.Contains(Methods, p.Method) {
			return fieldErr(fmt.Sprintf("payments[%d].method", i), "invalid", "one of "+strings.Join(Methods, ", "))
		}
		if p.Method != MethodCash && p.Reference == "" {
			return fieldErr(fmt.Sprintf("payments[%d].reference", i), "required",
				"the transaction id (bKash TrxID) or the terminal's approval code: the payment is recorded, never taken by Owletly")
		}
	}
	if in.SoldAt == nil {
		in.SoldAt = &now
	} else if in.SoldAt.After(now.Add(time.Duration(cfg.MaxClockSkewMinutes) * time.Minute)) {
		return fieldErr("sold_at", "in_future", "the till's clock is ahead: set it and send the sale again")
	}
	in.Customer.Name = clean(in.Customer.Name, 200)
	in.Customer.Phone = strings.TrimSpace(in.Customer.Phone)
	in.Customer.Email = clean(in.Customer.Email, 200)
	if in.Customer.Name == "" && in.ContactID == nil {
		in.Customer.Name = cfg.WalkInName
	}
	in.Notes = clean(in.Notes, 1000)
	in.ProvisionalNumber = clean(in.ProvisionalNumber, 40)
	if in.Seller != nil {
		in.Seller.clean()
	}
	if in.PricedAt != nil && in.PricedAt.After(*in.SoldAt) {
		return fieldErr("priced_at", "after_sold_at", "a sale is priced at its sold_at or earlier")
	}
	return nil
}

// fresh refuses a sale older than the till may keep one offline (max_offline_hours): sold_at, and priced_at when the
// manager names one. Checked after the client_id dedupe, so a sale already recorded is still answered when its till
// sends it again later.
func (in SaleInput) fresh(cfg Settings, now time.Time) error {
	oldest := now.Add(-cfg.maxOffline())
	if in.SoldAt.Before(oldest) {
		return errTooOld.WithMeta("field", "sold_at").WithMeta("max_offline_hours", cfg.MaxOfflineHours)
	}
	if in.PricedAt != nil && in.PricedAt.Before(oldest) {
		return errTooOld.WithMeta("field", "priced_at").WithMeta("max_offline_hours", cfg.MaxOfflineHours)
	}
	return nil
}

// sell records a counter sale at a register (idempotent by client_id: a replay answers the first sale, Replayed).
func (s *service) sell(ctx context.Context, tenantID, registerID uuid.UUID, in SaleInput) (Sale, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Sale{}, err
	}
	if err := in.normalize(cfg, s.now()); err != nil {
		return Sale{}, err
	}
	// a replay is answered without locking the register (an offline till sends its queue again)
	if sale, ok, err := s.saleByClient(ctx, tenantID, registerID, in.ClientID); err != nil || ok {
		return sale, err
	}
	if err := in.fresh(cfg, s.now()); err != nil {
		return Sale{}, err
	}
	if in.PricedAt != nil {
		// an earlier price is the manager's call (a held sale rung up again), never the cashier's
		if p, ok := httpx.PrincipalFrom(ctx); !ok || !p.Can(PermRegisterManage) {
			return Sale{}, errPricedAt
		}
	}
	orders, err := s.orders()
	if err != nil {
		return Sale{}, err
	}
	books, err := s.invoicing()
	if err != nil {
		return Sale{}, err
	}
	var out Sale
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		reg, err := s.st.getRegister(tctx, tx, registerID, true)
		if err != nil {
			return err
		}
		if err := httpx.BranchScopeFrom(ctx).Check(reg.BranchID); err != nil { // a cashier sells at their branch's registers only
			return err
		}
		if prev, ok, err := s.st.saleByClient(tctx, tx, reg.ID, in.ClientID); err != nil || ok { // a concurrent replay won
			prev.Replayed = ok
			out = prev
			return err
		}
		if reg.ArchivedAt != nil {
			return errRegisterArchive
		}
		ss, err := s.saleSession(tctx, tx, reg, in, time.Duration(cfg.MaxClockSkewMinutes)*time.Minute)
		if err != nil {
			return err
		}
		late := ss.Status == SessionClosed
		// a TrxID's check and its payment row are one step: two tills replaying the same TrxID wait on each other here,
		// so the second sees the first's row once it commits (READ COMMITTED; there is no unique index, migration 0006)
		if err := s.st.lockWalletRefs(tctx, tx, tenantID, in.Payments); err != nil {
			return err
		}
		for i, p := range in.Payments {
			if !slices.Contains(reg.PaymentMethods, p.Method) {
				return errMethodOff.WithMeta("field", fmt.Sprintf("payments[%d].method", i)).WithMeta("method", p.Method)
			}
			if p.Method == MethodNagad && !s.d.Flags.Enabled(ctx, tenantID, FlagNagadCounter) {
				return errMethodOff.WithMeta("field", fmt.Sprintf("payments[%d].method", i)).WithMeta("method", p.Method).
					WithMeta("flag", FlagNagadCounter)
			}
			// a wallet's TrxID names one transfer of the customer's money (B5): recorded at the counter once. Another sale
			// under it is a typo or the same receipt shown twice, and the merchant's statement would confirm only one.
			if walletMethod(p.Method) {
				taken := slices.ContainsFunc(in.Payments[:i], func(q TenderInput) bool {
					return q.Method == p.Method && strings.EqualFold(q.Reference, p.Reference)
				})
				if !taken {
					if taken, err = s.st.walletRefTaken(tctx, tx, p.Method, p.Reference); err != nil {
						return err
					}
				}
				if taken {
					return errRefTaken.WithMeta("field", fmt.Sprintf("payments[%d].reference", i)).WithMeta("method", p.Method)
				}
			}
		}
		if !reg.AllowNegative {
			// the order would be refused by the reservation anyway: say which products, before anything is written
			short, err := s.shortOf(tctx, tenantID, reg, in.Lines, false)
			if err != nil {
				return err
			}
			if len(short) > 0 {
				return contracts.ErrInsufficientStock.WithMeta("product_ids", idStrings(short)).WithMeta("warehouse_id", reg.WarehouseID.String())
			}
		}
		cardAccount := ""
		if slices.ContainsFunc(in.Payments, func(p TenderInput) bool { return p.Method == MethodCardTerminal }) {
			if cardAccount, err = s.cardAccount(tctx, tenantID, cfg); err != nil {
				return err
			}
		}

		saleID := ids.New()
		wh, branch := reg.WarehouseID, reg.BranchID
		oin := contracts.CreateOrderInput{IdempotencyKey: "pos:" + reg.ID.String() + ":" + in.ClientID, Channel: contracts.ChannelPOS,
			ContactID: in.ContactID, Customer: in.Customer, Currency: ss.Currency, Discount: money.New(in.DiscountMinor, ss.Currency),
			PaymentMethod: contracts.PayCash, Notes: in.Notes, Source: contracts.OrderSource{POSSaleID: &saleID}, Submit: true,
			BranchID: &branch, AllowNegativeStock: reg.AllowNegative, PricedAt: in.SoldAt}
		if in.PricedAt != nil {
			oin.PricedAt = in.PricedAt
		}
		if len(in.Payments) > 0 {
			oin.PaymentMethod = booksMethod(in.Payments[0].Method)
		}
		for _, l := range in.Lines {
			ol := contracts.OrderLineInput{ProductID: l.ProductID, Qty: l.Qty, Discount: money.New(l.DiscountMinor, ss.Currency), WarehouseID: &wh}
			if l.UnitPriceMinor != nil {
				p := money.New(*l.UnitPriceMinor, ss.Currency)
				ol.UnitPrice = &p
			}
			oin.Lines = append(oin.Lines, ol)
		}
		if in.PricedAt == nil {
			oin.PricedAt = s.backdatedPrice(ctx, tctx, tenantID, orders, oin, cfg)
		}
		o, err := orders.CreateOrder(tctx, tenantID, oin)
		if err != nil {
			return err
		}
		if o.Source.POSSaleID == nil || *o.Source.POSSaleID != saleID {
			// the idempotency key named an order of an earlier, rolled-back attempt that is not this sale's: never
			// expected (the order and the sale commit together), refused rather than paid twice
			return apperr.Conflict("order_conflict", "the order of this sale belongs to another sale").WithMeta("order_id", o.ID.String())
		}
		var oversold []uuid.UUID
		if reg.AllowNegative {
			// the reservation holds the warehouse's quants of these products locked until this transaction ends (a
			// concurrent sale of them at another register waits): what is below zero now, this sale sold past the stock
			if oversold, err = s.shortOf(tctx, tenantID, reg, in.Lines, true); err != nil {
				return err
			}
		}
		total := o.Totals.Total.Minor
		st, err := settle(total, in.Payments)
		if err != nil {
			return err
		}

		now := s.now()
		by, name := who(ctx)
		no, err := s.st.takeSaleNo(tctx, tx, reg.ID)
		if err != nil {
			return err
		}
		sale := Sale{ID: saleID, RegisterID: reg.ID, SessionID: ss.ID, BranchID: reg.BranchID, WarehouseID: reg.WarehouseID,
			ClientID: in.ClientID, Number: receiptNumber(reg.Code, no), OrderID: o.ID, OrderNumber: o.Number, ContactID: o.ContactID,
			Currency: o.Currency, SubtotalMinor: o.Totals.Subtotal.Minor,
			DiscountMinor: o.Totals.Discount.Minor, TaxMinor: o.Totals.Tax.Minor, TotalMinor: total, PaidMinor: total,
			TenderedMinor: st.Tendered, ChangeMinor: st.Change, Oversold: len(oversold) > 0, OversoldProductIDs: oversold,
			CashierID: by, CashierName: name, Notes: in.Notes, SoldAt: *in.SoldAt, CreatedAt: now, Late: late, Payments: []Payment{},
			ProvisionalNumber: in.ProvisionalNumber}
		sale.Seller, sale.SellerDiffers = soldSeller(in.Seller, s.recordedSeller(tctx, tenantID, reg.BranchID))
		if sale.OversoldProductIDs == nil {
			sale.OversoldProductIDs = []uuid.UUID{}
		}
		if late { // counted and closed without this sale: its cash is the session's again (restated, posted)
			if sale.LateEntryID, err = s.restateLate(tctx, tx, tenantID, cfg, ss, sale, cashApplied(in.Payments, st), now); err != nil {
				return err
			}
		}
		for i, l := range o.Lines {
			sale.Lines = append(sale.Lines, SaleLine{ID: ids.New(), Position: i + 1, ProductID: l.ProductID, SKU: l.SKU, Name: l.Name, Qty: l.Qty,
				UnitPriceMinor: l.UnitPrice.Minor, DiscountMinor: l.Discount.Minor, LineTotalMinor: l.LineTotal.Minor, TaxRateBP: l.TaxRateBP,
				TaxMinor: l.TaxAmount.Minor})
		}
		if err := s.st.insertSale(tctx, tx, tenantID, sale); err != nil {
			return err
		}

		// the money, recorded on the order and in books (record-only, D-587)
		memo := "owlERP POS sale " + sale.Number + " at " + reg.Name
		for i, p := range in.Payments {
			amt := st.Applied[i]
			if amt <= 0 {
				continue // a cash note given back whole as change
			}
			pay := Payment{ID: ids.New(), SaleID: sale.ID, SessionID: ss.ID, RegisterID: reg.ID, Position: i + 1, Kind: KindPayment,
				Method: p.Method, Currency: sale.Currency, AmountMinor: amt, TenderedMinor: p.AmountMinor, Reference: p.Reference,
				BooksMethod: booksMethod(p.Method), BooksRef: fmt.Sprintf("pos:%s:%d", sale.ID, i+1), CreatedAt: now}
			if pay.Method != MethodCash {
				pay.TenderedMinor = amt
			}
			value := money.New(amt, sale.Currency)
			if _, err := orders.RecordPayment(tctx, tenantID, o.ID, contracts.OrderPayment{DedupeKey: pay.BooksMethod + ":" + pay.BooksRef,
				Kind: contracts.OrderPaymentPayment, Method: pay.BooksMethod, Reference: pay.BooksRef, Amount: value, ReceivedAt: *in.SoldAt}); err != nil {
				return err
			}
			pm := memo
			if p.Reference != "" {
				pm += " · ref " + p.Reference
			}
			bin := contracts.PaymentInput{OrderID: &o.ID, ContactID: o.ContactID, Amount: value, Method: pay.BooksMethod, Reference: pay.BooksRef,
				ReceivedAt: *in.SoldAt, Memo: pm}
			if p.Method == MethodCardTerminal {
				bin.AccountCode = cardAccount
			}
			if p.Method != MethodCash { // what the merchant's own statement shows: books matches its line to this payment (B5)
				bin.StatementRef = p.Reference
			}
			ref, err := books.RecordPayment(tctx, tenantID, bin)
			if err != nil {
				return err
			}
			pay.BooksPaymentID = &ref.ID
			if err := s.st.insertPayment(tctx, tx, tenantID, pay); err != nil {
				return err
			}
			sale.Payments = append(sale.Payments, pay)
		}

		// handed over at the counter: the order is delivered now (stock and COGS at dispatch, as for every order)
		reason := "counter sale " + sale.Number
		for _, to := range walkToDelivered(o.Status) {
			if _, err := orders.Transition(tctx, tenantID, o.ID, to, reason); err != nil {
				return err
			}
		}

		ev := saleRecordedEvent{SaleID: sale.ID, Number: sale.Number, RegisterID: reg.ID, SessionID: ss.ID, BranchID: reg.BranchID, OrderID: o.ID,
			OrderNumber: o.Number, ContactID: sale.ContactID, Currency: sale.Currency, TotalMinor: total, TaxMinor: sale.TaxMinor,
			ChangeMinor: st.Change, Payments: []eventPayment{}, Oversold: sale.Oversold, OversoldProductIDs: sale.OversoldProductIDs,
			Late: late, CashierID: by, SoldAt: sale.SoldAt}
		for _, p := range sale.Payments {
			ev.Payments = append(ev.Payments, eventPayment{Method: p.Method, AmountMinor: p.AmountMinor})
		}
		if err := s.publish(tctx, tx, tenantID, EventSaleRecorded, sale.ID, ev); err != nil {
			return err
		}
		if err := s.d.Audit.Record(tctx, tx, audit.Entry{Action: EventSaleRecorded, Resource: "pos.sale", ResourceID: sale.ID.String(),
			After: map[string]any{"number": sale.Number, "order_id": o.ID, "total_minor": total, "change_minor": st.Change,
				"oversold": sale.Oversold, "late": late, "seller_differs": sale.SellerDiffers, "session_id": ss.ID, "client_id": sale.ClientID}, At: now}); err != nil {
			return err
		}
		if s.sales != nil {
			mix := "single"
			if len(sale.Payments) > 1 {
				mix = "split"
			}
			s.sales.WithLabelValues(mix, fmt.Sprint(sale.Oversold)).Inc()
		}
		out = sale
		return nil
	})
	return out, err
}

// backdatedPrice is the instant a counter sale without priced_at is priced at (BUG-1343): its sold_at, so an offline
// sale replayed later keeps the price the till showed (an Eid price begun in between does not refuse it) — unless the
// sale was sold earlier than now (beyond max_clock_skew_minutes), the caller does not hold pos.register.manage and the
// sale would cost more now. Then it is priced now (nil): a cashier cannot back-date a sale to a promotion that has ended
// or a price raised since, into the open session or a closed one. A till that showed the old price is refused
// price_changed and holds the sale, and the branch manager rings it up again at the price the customer paid
// (priced_at, theirs alone). Both quotes are sales' own (Orders.QuoteOrder, the till's shown prices left out); when
// either cannot be had, the order prices at sold_at and refuses what it must, as before.
func (s *service) backdatedPrice(ctx, tctx context.Context, tenantID uuid.UUID, orders contracts.Orders, oin contracts.CreateOrderInput,
	cfg Settings) *time.Time {
	soldAt := oin.PricedAt
	if soldAt == nil || !soldAt.Before(s.now().Add(-time.Duration(cfg.MaxClockSkewMinutes)*time.Minute)) {
		return soldAt
	}
	if p, ok := httpx.PrincipalFrom(ctx); ok && p.Can(PermRegisterManage) {
		return soldAt // the manager's sale: priced as it was sold
	}
	q := oin
	q.Lines = make([]contracts.OrderLineInput, len(oin.Lines))
	for i, l := range oin.Lines {
		l.UnitPrice = nil
		q.Lines[i] = l
	}
	then, err := orders.QuoteOrder(tctx, tenantID, q, contracts.CreateOrderOptions{})
	if err != nil {
		return soldAt
	}
	q.PricedAt = nil
	now, err := orders.QuoteOrder(tctx, tenantID, q, contracts.CreateOrderOptions{})
	if err != nil || now.Totals.Total.Minor <= then.Totals.Total.Minor {
		return soldAt
	}
	return nil
}

// saleSession reads, locked, the session a sale is recorded in: the one the till names, or else the register's open
// one; sold_at must fall within it (soldWithin), so an offline sale replayed after its shift closed never lands in the
// session open now (pos.md §3, B4).
func (s *service) saleSession(ctx context.Context, tx pgx.Tx, reg Register, in SaleInput, skew time.Duration) (Session, error) {
	var ss Session
	var err error
	if in.SessionID == nil {
		if ss, err = s.st.openSession(ctx, tx, reg.ID); err != nil {
			return Session{}, err
		}
	} else {
		ss, err = s.st.getSession(ctx, tx, *in.SessionID, true)
		if apperr.IsNotFound(err) || (err == nil && ss.RegisterID != reg.ID) {
			return Session{}, errSessionMismatch.WithMeta("session_id", in.SessionID.String()).WithMeta("register_id", reg.ID.String())
		}
		if err != nil {
			return Session{}, err
		}
	}
	return ss, soldWithin(ss, *in.SoldAt, skew)
}

// restateLate records a late sale in its closed session (B4): the cash it took was not in the expected cash of the
// close, so the session's expected cash grows by it and its variance shrinks by it. When the cash was in the drawer at
// the count, the close posted it as over (Dr till / Cr variance) and the sale's payment posts it to the till again:
// the correcting entry gives it back (Dr variance / Cr till), idempotently per sale; when it never reached the drawer,
// the same entry leaves the session short by it, as it is. pos.session.restated carries the session's new figures, so
// a consumer of pos.session.closed never keeps the figures of the close (BUG-1334).
func (s *service) restateLate(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, ss Session, sale Sale, cash int64,
	now time.Time) (*uuid.UUID, error) {
	if cash <= 0 || ss.ExpectedCashMinor == nil || ss.CountedCashMinor == nil {
		return nil, nil // no cash: the session's figures stand
	}
	expected := *ss.ExpectedCashMinor + cash
	v := variance(*ss.CountedCashMinor, expected)
	ss.ExpectedCashMinor, ss.VarianceMinor, ss.UpdatedAt = &expected, &v, now
	if err := s.st.restateSession(ctx, tx, ss); err != nil {
		return nil, err
	}
	var entryID *uuid.UUID
	if l, ok := s.ledger(); ok {
		if err := s.checkTill(ctx, tenantID, cfg); err != nil {
			return nil, err
		}
		amt := money.New(cash, ss.Currency)
		branch := ss.BranchID
		entry, err := l.Post(ctx, tenantID, contracts.JournalEntryInput{Date: now,
			Memo:         "owlERP POS: sale " + sale.Number + " synced after its session closed (the till's cash restated)",
			SourceModule: ModuleID, SourceRef: "pos:session:" + ss.ID.String() + ":late:" + sale.ID.String(), Currency: ss.Currency,
			Lines: []contracts.JournalLine{{AccountCode: cfg.VarianceAccountCode, Debit: amt, Memo: "late sale " + sale.Number},
				{AccountCode: cfg.TillAccountCode, Credit: amt, Memo: "late sale " + sale.Number}}, BranchID: &branch})
		if err != nil {
			return nil, err
		}
		entryID = &entry
	}
	err := s.publish(ctx, tx, tenantID, EventSessionRestated, ss.ID, sessionRestatedEvent{SessionID: ss.ID, RegisterID: ss.RegisterID,
		BranchID: ss.BranchID, Currency: ss.Currency, SaleID: sale.ID, SaleNumber: sale.Number, LateCashMinor: cash,
		ExpectedCashMinor: expected, CountedCashMinor: *ss.CountedCashMinor, VarianceMinor: v, LateEntryID: entryID, RestatedAt: now})
	return entryID, err
}

// sessionRestatedEvent is the pos.session.restated payload (event-catalog §3.19): a closed session's figures after a
// late sale, superseding those of pos.session.closed.
type sessionRestatedEvent struct {
	SessionID         uuid.UUID  `json:"session_id"`
	RegisterID        uuid.UUID  `json:"register_id"`
	BranchID          uuid.UUID  `json:"branch_id"`
	Currency          string     `json:"currency"`
	SaleID            uuid.UUID  `json:"sale_id"`
	SaleNumber        string     `json:"sale_number"`
	LateCashMinor     int64      `json:"late_cash_minor"`
	ExpectedCashMinor int64      `json:"expected_cash_minor"`
	CountedCashMinor  int64      `json:"counted_cash_minor"`
	VarianceMinor     int64      `json:"variance_minor"`
	LateEntryID       *uuid.UUID `json:"late_entry_id"`
	RestatedAt        time.Time  `json:"restated_at"`
}

// walkToDelivered is what is left of ready_for_dispatch → dispatched → delivered from an order's status (sales
// approves a counter sale at confirmation, so it is normally ready_for_dispatch; any earlier status walks it all).
func walkToDelivered(from contracts.OrderStatus) []contracts.OrderStatus {
	walk := []contracts.OrderStatus{contracts.StatusReadyForDispatch, contracts.StatusDispatched, contracts.StatusDelivered}
	if i := slices.Index(walk, from); i >= 0 {
		return walk[i+1:]
	}
	return walk
}

func idStrings(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

// saleByClient reads a recorded sale of the register by its client_id (branch-checked).
func (s *service) saleByClient(ctx context.Context, tenantID, registerID uuid.UUID, clientID string) (Sale, bool, error) {
	var out Sale
	var ok bool
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, ok, err = s.st.saleByClient(ctx, tx, registerID, clientID)
		return err
	})
	if err != nil || !ok {
		return Sale{}, false, err
	}
	if err := httpx.BranchScopeFrom(ctx).Check(out.BranchID); err != nil {
		return Sale{}, false, err
	}
	out.Replayed = true
	return out, true, nil
}

// shortOf lists the stock-tracked products of a sale the register's warehouse is short of: before the order, those it
// asks more of than is available (refused unless the register sells past its stock); after the order's reservation
// (reserved), those now below zero (the sale is flagged oversold for the manager: D-1680).
func (s *service) shortOf(ctx context.Context, tenantID uuid.UUID, reg Register, lines []SaleLineInput, reserved bool) ([]uuid.UUID, error) {
	inv, err := ports.Get[contracts.Inventory](s.d.Ports)
	if err != nil {
		return nil, unavailable("owlERP Stock (inventory)")
	}
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return nil, unavailable("owlERP Stock (catalogue)")
	}
	want := map[uuid.UUID]qty.Qty{}
	var pids []uuid.UUID
	for _, l := range lines {
		if _, ok := want[l.ProductID]; !ok {
			pids = append(pids, l.ProductID)
		}
		want[l.ProductID] = want[l.ProductID].Add(l.Qty)
	}
	wh := reg.WarehouseID
	avail, err := inv.AvailableMany(ctx, tenantID, pids, &wh)
	if err != nil {
		return nil, err
	}
	var out []uuid.UUID
	for _, id := range pids {
		if (reserved && avail[id] >= 0) || (!reserved && want[id] <= avail[id]) {
			continue
		}
		p, err := cat.GetProduct(ctx, tenantID, id)
		if err != nil {
			if apperr.IsNotFound(err) {
				continue // the order refuses it with its own field error
			}
			return nil, err
		}
		if p.Tracked && p.Type != contracts.ProductConsumable { // consumables are recorded, never enforced (stock)
			out = append(out, id)
		}
	}
	return out, nil
}

// cardAccount is the books account card-terminal payments are recorded against: the default (1154) is created when the
// chart has none; any other code must exist.
func (s *service) cardAccount(ctx context.Context, tenantID uuid.UUID, cfg Settings) (string, error) {
	l, ok := s.ledger()
	if !ok {
		return "", unavailable("owlERP Books (ledger)")
	}
	if cfg.CardTerminalAccountCode == defaultCardTerminalAcc {
		_, err := l.EnsureAccount(ctx, tenantID, contracts.AccountSpec{Code: defaultCardTerminalAcc, Name: "Card terminal clearing (own acquirer)",
			Type: contracts.AccountAsset, Subtype: "gateway_clearing", Reconcilable: true})
		return defaultCardTerminalAcc, err
	}
	if _, err := l.AccountByCode(ctx, tenantID, cfg.CardTerminalAccountCode); err != nil {
		return "", err
	}
	return cfg.CardTerminalAccountCode, nil
}

func (s *service) getSale(ctx context.Context, tenantID, id uuid.UUID) (Sale, error) {
	var out Sale
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.getSale(ctx, tx, id, false)
		return err
	})
	if err != nil {
		return out, err
	}
	return out, httpx.BranchScopeFrom(ctx).Check(out.BranchID)
}

// listSales lists the sales the caller's branches may see; f carries the flags, the number and the limit (its branches,
// register and session are set here).
func (s *service) listSales(ctx context.Context, tenantID uuid.UUID, branchID, registerID, sessionID *uuid.UUID, f saleFilter) ([]Sale, error) {
	scope, err := httpx.BranchScopeFrom(ctx).Narrow(branchID)
	if err != nil {
		return nil, err
	}
	var out []Sale
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		f.BranchIDs, f.RegisterID, f.SessionID = scope, registerID, sessionID
		out, err = s.st.listSales(ctx, tx, f)
		return err
	})
	return out, err
}
