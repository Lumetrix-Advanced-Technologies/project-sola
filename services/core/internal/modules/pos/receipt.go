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
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if p, err := ws.Profile(ctx, tenantID); err == nil {
			out.Seller.Name = p.Name
		}
	}
	if bs, err := s.branches(); err == nil {
		if b, err := bs.GetBranch(ctx, tenantID, sale.BranchID); err == nil {
			out.Seller.Branch, out.Seller.Address, out.Seller.BIN = b.Name, b.Address, b.BIN
			out.Seller.TradeLicence, out.Seller.Phone = b.TradeLicence, b.Phone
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
