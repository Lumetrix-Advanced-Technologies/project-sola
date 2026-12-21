package sales_test

import (
	"testing"

	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-0490: expected_unit_price_minor (the price the customer was shown) was read as taka when the request named no
// currency, and the console's New order page never names one, so once stock priced an Australian workspace's products
// in AUD every order of them was refused as price_changed ("the price of AU-TEE is now AUD 45.00"). A shown price
// without a currency is in the line's own price currency; an explicit order currency still applies.
func TestShownPriceIsInTheLineCurrency(t *testing.T) {
	h := setup(t)
	tee := h.cat.add("AU-TEE", "Merino Tee", 4500, false)
	h.cat.mu.Lock()
	p := h.cat.products[tee.ID]
	p.BasePrice = money.New(4500, "AUD")
	h.cat.products[tee.ID] = p
	h.cat.mu.Unlock()
	shown := func(minor int64) map[string]any {
		return map[string]any{"product_id": tee.ID, "qty": "2", "expected_unit_price_minor": minor}
	}

	o := h.create(t, orderBody(shown(4500)))
	if o.Currency != "AUD" || len(o.Lines) != 1 || o.Lines[0].UnitPriceMinor != 4500 || o.ItemsTotalMinor != 9000 {
		t.Fatalf("AUD order with the shown price: %s lines %+v items %d", o.Currency, o.Lines, o.ItemsTotalMinor)
	}
	// a stale shown price is still refused, and named in the line's currency
	rec := h.do(t, "POST", "/orders", "sales", orderBody(shown(4000)))
	if rec.Code != 422 || testkit.ProblemCode(rec) != "price_changed" {
		t.Fatalf("stale AUD price: %d %s", rec.Code, rec.Body)
	}
	// the order's explicit currency still applies to the shown price
	body := orderBody(shown(4500))
	body["currency"] = "AUD"
	if o2 := h.create(t, body); o2.Currency != "AUD" {
		t.Fatalf("explicit AUD: %s", o2.Currency)
	}
	body["currency"] = "BDT"
	if rec := h.do(t, "POST", "/orders", "sales", body); rec.Code != 422 || testkit.ProblemCode(rec) != "currency_mismatch" {
		t.Fatalf("BDT order of an AUD product: %d %s", rec.Code, rec.Body)
	}

	// editing the lines (PUT never carries a currency) with the shown price
	rec = h.do(t, "PUT", "/orders/"+o.ID.String()+"/lines", "sales", map[string]any{"lines": []any{
		map[string]any{"product_id": tee.ID, "qty": "3", "expected_unit_price_minor": 4500}}, "version": o.Version})
	testkit.Status(t, rec, 200)
	if o3 := testkit.JSON[sales.Order](t, rec); o3.Currency != "AUD" || o3.ItemsTotalMinor != 13500 {
		t.Fatalf("edited AUD order: %s items %d", o3.Currency, o3.ItemsTotalMinor)
	}

	// Bangladesh is unchanged: a taka shown price without a currency
	if bd := h.create(t, orderBody(map[string]any{"product_id": h.panjabi.ID, "qty": "1", "expected_unit_price_minor": 250000})); bd.Currency != "BDT" {
		t.Fatalf("BD order: %s", bd.Currency)
	}
}
