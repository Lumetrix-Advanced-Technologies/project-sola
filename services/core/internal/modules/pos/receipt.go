package pos

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Receipt is GET /v1/pos/sales/{id}/receipt: what the till prints (58/80 mm, the POS app, track B4). It carries the
// fields of a Mushak-6.3 tax invoice — the seller's name, address and BIN, the receipt number and time, each item with
// its quantity, price and VAT, the VAT split and the total — whenever the branch is VAT-registered (D-1689: no fiscal
// device; POS is marketed outside the NBR's EFD categories). The register's header and footer frame it.
type Receipt struct {
	Number string `json:"number"`
	// ProvisionalNumber is the number of the receipt the till printed offline before this one ("" when none): the
	// customer's first receipt, which this one replaces.
	ProvisionalNumber string              `json:"provisional_number"`
	OrderNumber       string              `json:"order_number"`
	SoldAt            time.Time           `json:"sold_at"`
	Header            string              `json:"header"`
	Footer            string              `json:"footer"`
	Seller            ReceiptSeller       `json:"seller"`
	Register          string              `json:"register"`
	Cashier           string              `json:"cashier"`
	Customer          string              `json:"customer"`
	Currency          string              `json:"currency"`
	Lines             []SaleLine          `json:"lines"`
	Subtotal          int64               `json:"subtotal_minor"`
	Discount          int64               `json:"discount_minor"`
	Tax               int64               `json:"tax_minor"`
	Total             int64               `json:"total_minor"`
	Taxes             []contracts.TaxLine `json:"taxes"` // the VAT split by rate (empty for an unregistered seller)
	Payments          []Payment           `json:"payments"`
	Tendered          int64               `json:"tendered_minor"`
	Change            int64               `json:"change_minor"`
	// Mushak63 reports whether the receipt is a VAT invoice (Mushak-6.3): the branch has a BIN.
	Mushak63 bool `json:"mushak_6_3"`
}

// ReceiptSeller is the seller block (the workspace and the selling branch).
type ReceiptSeller struct {
	Name         string            `json:"name"`
	Branch       string            `json:"branch"`
	Address      contracts.Address `json:"address"`
	BIN          string            `json:"bin"`
	TradeLicence string            `json:"trade_licence"`
	Phone        string            `json:"phone"`
}

func (s *service) receipt(ctx context.Context, tenantID, saleID uuid.UUID) (Receipt, error) {
	var sale Sale
	var reg Register
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if sale, err = s.st.getSale(ctx, tx, saleID, false); err != nil {
			return err
		}
		reg, err = s.st.getRegister(ctx, tx, sale.RegisterID, false)
		return err
	})
	if err != nil {
		return Receipt{}, err
	}
	if err := httpx.BranchScopeFrom(ctx).Check(sale.BranchID); err != nil {
		return Receipt{}, err
	}
	out := Receipt{Number: sale.Number, ProvisionalNumber: sale.ProvisionalNumber, OrderNumber: sale.OrderNumber, SoldAt: sale.SoldAt, Header: reg.ReceiptHeader, Footer: reg.ReceiptFooter,
		Register: reg.Name, Cashier: sale.CashierName, Currency: sale.Currency, Lines: sale.Lines,
		Subtotal: sale.SubtotalMinor, Discount: sale.DiscountMinor, Tax: sale.TaxMinor, Total: sale.TotalMinor, Taxes: []contracts.TaxLine{},
		Tendered: sale.TenderedMinor, Change: sale.ChangeMinor, Payments: []Payment{}}
	for _, p := range sale.Payments {
		if p.Kind == KindPayment {
			out.Payments = append(out.Payments, p)
		}
	}
	switch {
	case sale.Seller != nil: // as printed: a reprint is the invoice the customer was given
		out.Seller = *sale.Seller
	default: // recorded before the sale kept its seller (migration 0007), or the branch could not be read then
		// the branch as it is now, even without the workspace's name (identity failing): the BIN still prints
		if seller, _ := s.sellerNow(ctx, tenantID, sale.BranchID); seller != nil {
			out.Seller = *seller
		}
	}
	out.Mushak63 = out.Seller.BIN != ""
	o, err := s.orders()
	if err != nil {
		return Receipt{}, err
	}
	snap, err := o.GetOrder(ctx, tenantID, sale.OrderID) // the customer as the order holds them (erased with it)
	if err != nil {
		return Receipt{}, err
	}
	out.Customer = snap.Customer.Name
	if out.Mushak63 && snap.Taxes != nil {
		out.Taxes = snap.Taxes
	}
	return out, nil
}

// soldSeller is the seller block a sale keeps (B9): the one the till printed (the customer's receipt), flagged when it
// is not the branch as read now (now nil: the branch could not be read, so the printed block is unchecked and flagged
// too); without a printed block, the branch as read now (nil: the receipt reads it at print time). Both are compared
// cleaned: stock keeps a branch's address as typed, and the till's block is trimmed and bounded, so a branch saved with
// "Mirpur " or a field past 300 runes is still the block a current till printed.
func soldSeller(printed, now *ReceiptSeller) (*ReceiptSeller, bool) {
	if printed == nil {
		return now, false
	}
	if now == nil {
		return printed, true
	}
	p, n := *printed, *now
	p.clean()
	n.clean()
	return printed, p != n
}

// clean trims the till's seller block and bounds its fields (a stored copy, never longer than a branch's own fields).
func (r *ReceiptSeller) clean() {
	for _, f := range []*string{&r.Name, &r.Branch, &r.BIN, &r.TradeLicence, &r.Phone, &r.Address.Line1, &r.Address.Line2,
		&r.Address.Area, &r.Address.Upazila, &r.Address.District, &r.Address.Division, &r.Address.City, &r.Address.Region,
		&r.Address.PostCode, &r.Address.Country} {
		*f = clean(*f, 300)
	}
}

// sellerNow is the receipt's seller block as the workspace and the branch read now: the workspace's name (empty when
// identity is not running) and the branch's name, address, BIN, trade licence and phone. nil when the branch cannot be
// read; complete is false when the workspace's profile could not be read either (the name is then empty). Recording
// keeps only a complete block, so a sale never keeps an incomplete one (its receipt then reads them at print time);
// printing takes what it has, so a reprint keeps the BIN when identity fails.
func (s *service) sellerNow(ctx context.Context, tenantID, branchID uuid.UUID) (seller *ReceiptSeller, complete bool) {
	bs, err := s.branches()
	if err != nil {
		return nil, false
	}
	b, err := bs.GetBranch(ctx, tenantID, branchID)
	if err != nil {
		return nil, false
	}
	out := &ReceiptSeller{Branch: b.Name, Address: b.Address, BIN: b.BIN, TradeLicence: b.TradeLicence, Phone: b.Phone}
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		p, err := ws.Profile(ctx, tenantID)
		if err != nil {
			return out, false
		}
		out.Name = p.Name
	}
	return out, true
}

// recordedSeller is the branch as read at recording, for soldSeller: nil unless the block is complete.
func (s *service) recordedSeller(ctx context.Context, tenantID, branchID uuid.UUID) *ReceiptSeller {
	if seller, complete := s.sellerNow(ctx, tenantID, branchID); complete {
		return seller
	}
	return nil
}
