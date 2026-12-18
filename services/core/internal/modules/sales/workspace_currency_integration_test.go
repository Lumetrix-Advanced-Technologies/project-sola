package sales_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// fakeWorkspace stands in for identity's contracts.Workspace (embedded: a new method panics instead of compiling
// silently). err makes Profile fail (identity unreachable).
type fakeWorkspace struct {
	contracts.Workspace
	country, currency string
	err               error
}

func (f fakeWorkspace) Profile(_ context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	if f.err != nil {
		return contracts.WorkspaceProfile{}, f.err
	}
	return contracts.WorkspaceProfile{TenantID: tenantID, Country: f.country, Currency: f.currency,
		Pack: countrypack.ForTenant(f.country, f.currency)}, nil
}

// BUG-0490 (review): an order that names no currency and has no line to take one from was BDT whatever the
// workspace. An Australian draft created without lines was stored in BDT and then refused its AUD products as
// currency_mismatch; a marketplace order sent without a currency stored its AUD lines as taka. Such orders now take
// their lines' currency, else the workspace's; an explicit currency still wins, and an unreadable workspace is refused
// rather than guessed.
func TestOrdersWithoutACurrencyTakeTheWorkspaceCurrency(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "AU", currency: "AUD"})
	tee := h.cat.add("AU-TEE", "Merino Tee", 4500, true)
	h.cat.mu.Lock()
	p := h.cat.products[tee.ID]
	p.BasePrice = money.New(4500, "AUD")
	h.cat.products[tee.ID] = p
	h.cat.mu.Unlock()
	h.inv.stock(tee.ID, 20)

	// a draft without lines or a currency is in AUD, and its AUD products can be added (PUT lines has no currency)
	d := h.create(t, orderBody())
	if d.Currency != "AUD" || len(d.Lines) != 0 {
		t.Fatalf("AU draft without lines: %s %+v", d.Currency, d.Lines)
	}
	rec := h.do(t, "PUT", "/orders/"+d.ID.String()+"/lines", "sales", map[string]any{"lines": []any{ln(tee.ID, "2")}, "version": d.Version})
	testkit.Status(t, rec, 200)
	if o := testkit.JSON[sales.Order](t, rec); o.Currency != "AUD" || o.ItemsTotalMinor != 9000 {
		t.Fatalf("AUD lines on the AU draft: %s items %d", o.Currency, o.ItemsTotalMinor)
	}
	// an explicit currency still wins
	body := orderBody()
	body["currency"] = "usd"
	if o := h.create(t, body); o.Currency != "USD" {
		t.Fatalf("explicit currency: %s", o.Currency)
	}

	// marketplace orders without a currency: their lines' currency, else the workspace's; mixed lines are refused
	orders, err := ports.Get[contracts.Orders](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	imp := func(ext string, lines ...contracts.ImportLine) (contracts.ImportOrderResult, error) {
		in := importInput(uuid.New(), ext, lines...)
		in.Currency, in.DeliveryFee = "", money.Amount{Minor: 1000}
		return orders.ImportOrder(ctx, h.env.Tenant, in)
	}
	res, err := imp("AU-1", contracts.ImportLine{ProductID: tee.ID, Qty: qty.Int(1), UnitPrice: money.Amount{Minor: 4000}})
	if err != nil || res.Order.Currency != "AUD" || res.Order.Totals.Total != money.New(5000, "AUD") {
		t.Fatalf("marketplace order without any currency: %+v %v", res.Order.Totals, err)
	}
	res, err = imp("AU-2", contracts.ImportLine{ProductID: tee.ID, Qty: qty.Int(1), UnitPrice: money.New(3000, "USD")})
	if err != nil || res.Order.Currency != "USD" || res.Order.Totals.Total != money.New(4000, "USD") {
		t.Fatalf("marketplace order priced in USD: %+v %v", res.Order.Totals, err)
	}
	if _, err := imp("AU-3", contracts.ImportLine{ProductID: tee.ID, Qty: qty.Int(1), UnitPrice: money.New(4000, "AUD")},
		contracts.ImportLine{ProductID: h.wrap.ID, Qty: qty.Int(1), UnitPrice: money.New(500, "USD")}); apperr.From(err).Code != "currency_mismatch" {
		t.Fatalf("lines in two currencies: %v", err)
	}

	// the workspace cannot be read: a draft that needs its currency is refused (503), one whose lines name it is not
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{err: apperr.Unavailable("down", "identity down")})
	if rec := h.do(t, "POST", "/orders", "sales", orderBody()); rec.Code != 503 || testkit.ProblemCode(rec) != "workspace_unavailable" {
		t.Fatalf("draft without the workspace currency: %d %s", rec.Code, rec.Body)
	}
	if o := h.create(t, orderBody(ln(tee.ID, "1"))); o.Currency != "AUD" {
		t.Fatalf("order of an AUD product: %s", o.Currency)
	}

	// Bangladesh is unchanged
	ports.Replace[contracts.Workspace](h.env.Deps.Ports, fakeWorkspace{country: "BD", currency: "BDT"})
	if o := h.create(t, orderBody()); o.Currency != "BDT" {
		t.Fatalf("BD draft without lines: %s", o.Currency)
	}
}
