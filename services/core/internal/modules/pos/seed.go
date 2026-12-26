package pos

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// seed gives the demo workspace a register per branch ("<branch code>-1", Counter 1) and, on the default branch's,
// one closed session with three counter sales rung up through the real path (an order each, stock, books): one paid
// in cash with change, one on the merchant's bKash QR (TrxID DEMO8K2J4M) and one on the merchant's card terminal
// (approval code 482913), so the demo's POS day has a till, a wallet and a card receipt to reconcile (B5). Keyed by
// register code and by the register's sessions: running it again changes nothing.
func (s *service) seed(ctx context.Context, tenantID uuid.UUID) error {
	ctx = audit.WithActor(ctx, audit.System("pos seed"))
	bs, err := s.branches()
	if err != nil {
		return nil // no stock: nothing to sell from
	}
	branches, err := bs.ListBranches(ctx, tenantID)
	if err != nil {
		return err
	}
	existing, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Register, error) {
		return s.st.listRegisters(ctx, tx, nil, true)
	})
	if err != nil {
		return err
	}
	byCode := map[string]Register{}
	for _, r := range existing {
		byCode[r.Code] = r
	}
	var main *Register
	for _, b := range branches {
		code := b.Code + "-1"
		r, ok := byCode[code]
		if !ok {
			if b.DefaultWarehouseID == nil {
				continue
			}
			r, err = s.createRegister(ctx, tenantID, RegisterInput{BranchID: b.ID, Code: code, Name: "Counter 1 · " + b.Name,
				ReceiptHeader: "Thank you for shopping at " + b.Name, ReceiptFooter: "Exchange within 7 days with this receipt."})
			if err != nil {
				return err
			}
		}
		if b.IsDefault {
			reg := r
			main = &reg
		}
	}
	if main == nil {
		return nil
	}
	var sessions int
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		sessions, err = s.st.sessionsOfRegister(ctx, tx, main.ID)
		return err
	}); err != nil || sessions > 0 {
		return err
	}
	picks, err := s.seedProducts(ctx, tenantID, *main)
	if err != nil || len(picks) < 2 {
		if err == nil {
			s.d.Log.Info("pos seed: no two products in stock at the main branch; the register stays without a session")
		}
		return err
	}
	sess, err := s.openSession(ctx, tenantID, main.ID, OpenInput{OpeningFloatMinor: 200_000})
	if err != nil {
		return err
	}
	// each product has two in stock: the first sells twice (cash, then card), the second once (bKash)
	for i, p := range []uuid.UUID{picks[0], picks[1], picks[0]} {
		lines := []SaleLineInput{{ProductID: p, Qty: qty.Int(1)}}
		total, err := s.seedTotal(ctx, tenantID, *main, sess.Currency, lines)
		if err != nil {
			return err
		}
		pay := TenderInput{Method: MethodCash, AmountMinor: roundUp(total, 50_000)}
		switch i {
		case 1:
			pay = TenderInput{Method: MethodBkashQR, AmountMinor: total, Reference: SeedBkashTrxID}
		case 2:
			pay = TenderInput{Method: MethodCardTerminal, AmountMinor: total, Reference: SeedCardApproval}
		}
		if _, err := s.sell(ctx, tenantID, main.ID, SaleInput{ClientID: fmt.Sprintf("seed-%d", i+1), Lines: lines,
			Payments: []TenderInput{pay}}); err != nil {
			return err
		}
	}
	rep, err := s.report(ctx, tenantID, sess.ID)
	if err != nil {
		return err
	}
	counted := rep.Cash.ExpectedMinor
	_, err = s.closeSession(ctx, tenantID, sess.ID, CloseInput{CountedCashMinor: &counted, Note: "Demo shift"})
	return err
}

// The references of the seeded wallet and card receipts: what the merchant's bKash statement and the acquirer's
// settlement report of the demo name (B5).
const (
	SeedBkashTrxID   = "DEMO8K2J4M"
	SeedCardApproval = "482913"
)

// seedProducts picks stock-tracked products of the demo catalogue the register's warehouse has at least two of.
func (s *service) seedProducts(ctx context.Context, tenantID uuid.UUID, reg Register) ([]uuid.UUID, error) {
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return nil, nil
	}
	inv, err := ports.Get[contracts.Inventory](s.d.Ports)
	if err != nil {
		return nil, nil
	}
	ps, err := cat.SearchProducts(ctx, tenantID, "", 100)
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	for _, p := range ps {
		if p.Tracked && p.Type != contracts.ProductConsumable && p.BasePrice.Minor > 0 {
			ids = append(ids, p.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	wh := reg.WarehouseID
	avail, err := inv.AvailableMany(ctx, tenantID, ids, &wh)
	if err != nil {
		return nil, err
	}
	var out []uuid.UUID
	for _, id := range ids {
		if avail[id] >= qty.Int(2) {
			if variants, err := cat.ListVariants(ctx, tenantID, id); err == nil && len(variants) > 0 {
				continue // a template: the variant is what is sold
			}
			out = append(out, id)
		}
	}
	return out, nil
}

// seedTotal prices a counter sale as the order will (Orders.QuoteOrder, no delivery charge).
func (s *service) seedTotal(ctx context.Context, tenantID uuid.UUID, reg Register, cur string, lines []SaleLineInput) (int64, error) {
	o, err := s.orders()
	if err != nil {
		return 0, err
	}
	probe := uuid.New()
	wh, branch := reg.WarehouseID, reg.BranchID
	in := contracts.CreateOrderInput{Channel: contracts.ChannelPOS, Currency: cur, Source: contracts.OrderSource{POSSaleID: &probe},
		BranchID: &branch, Customer: contracts.Customer{Name: "Walk-in customer"}}
	for _, l := range lines {
		in.Lines = append(in.Lines, contracts.OrderLineInput{ProductID: l.ProductID, Qty: l.Qty, WarehouseID: &wh, Discount: money.Zero(cur)})
	}
	q, err := o.QuoteOrder(ctx, tenantID, in, contracts.CreateOrderOptions{})
	if err != nil {
		return 0, err
	}
	return q.Totals.Total.Minor, nil
}

// roundUp rounds an amount up to a multiple of step (the note the customer hands over).
func roundUp(v, step int64) int64 {
	if step <= 0 || v%step == 0 {
		return v
	}
	return (v/step + 1) * step
}
