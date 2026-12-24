package pos_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/modules/pos"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Counter payments end to end (public beta B5, D-1679, D-587): the cashier records the method, the amount and the
// TrxID or approval code; books settles the wallet and card receivables from the merchant's own statement import, the
// matcher finding each receipt by the reference the cashier recorded; the POS day reconciles the till's cash plus the
// recorded receipts against the sales, and tells the receipts a statement confirmed from those awaiting one.

func dayMethod(f contracts.POSDayFigures, method string) contracts.POSDayMethod {
	for _, m := range f.Methods {
		if m.Method == method {
			return m
		}
	}
	return contracts.POSDayMethod{Method: method}
}

// The demo's seeded day: one closed session at the main branch with a cash, a bKash and a card sale. It reconciles
// (cash + bKash + card = sales, counted without a variance) with the two non-cash receipts awaiting their statements;
// the merchant's bKash statement (the receipt by its TrxID, the transfer to the bank) and the acquirer's settlement
// report (the sale by its approval code, the fee, the net payout) confirm both and leave the wallet and the card
// clearing account where they were before the day. ops reads the same day through contracts.POSDays.
func TestPosDayReconcilesTheSeededDay(t *testing.T) {
	env := testkit.New(t, identity.New(), books.New(), stock.New(), crm.New(), sales.New(), pos.New())
	ctx := context.Background()
	res, err := seed.Run(ctx, env.Deps)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	login := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": "owner@dhakathreads.test",
		"password": env.Deps.Config.SeedPassword})
	testkit.Status(t, login, 200)
	owner := testkit.JSON[struct {
		AccessToken string `json:"access_token"`
	}](t, login).AccessToken
	get := func(path string, want int) contracts.POSDay {
		t.Helper()
		rec := env.Do(t, "GET", path, owner, nil)
		testkit.Status(t, rec, want)
		return testkit.JSON[contracts.POSDay](t, rec)
	}
	balance := func(code string) int64 {
		t.Helper()
		b, err := ports.MustGet[contracts.Ledger](env.Deps.Ports).BalanceOf(ctx, res.TenantID, code, env.Clock.Now().AddDate(0, 0, 2))
		if err != nil {
			t.Fatalf("balance of %s: %v", code, err)
		}
		return b.Balance.Minor
	}

	day := get("/v1/pos/day", 200)
	tot := day.Total
	cash, bk, card := dayMethod(tot, pos.MethodCash), dayMethod(tot, pos.MethodBkashQR), dayMethod(tot, pos.MethodCardTerminal)
	if day.Timezone != "Asia/Dhaka" || day.Currency != "BDT" || !day.StatementsAvailable || len(day.Branches) != 1 ||
		tot.Sessions != 1 || tot.OpenSessions != 0 || tot.SalesCount != 3 || tot.SalesMinor <= 0 || tot.RefundsMinor != 0 ||
		cash.Count != 1 || bk.Count != 1 || card.Count != 1 || cash.NetMinor+bk.NetMinor+card.NetMinor != tot.SalesMinor ||
		tot.TillCashMinor != cash.NetMinor || tot.RecordedReceiptsMinor != bk.NetMinor+card.NetMinor || !tot.Reconciled ||
		tot.DifferenceMinor != 0 || tot.VarianceMinor != 0 || tot.CountedCashMinor != tot.ExpectedCashMinor ||
		tot.AwaitingCount != 2 || tot.AwaitingMinor != bk.NetMinor+card.NetMinor || tot.ConfirmedCount != 0 {
		t.Fatalf("the seeded day %+v", day)
	}
	if b := day.Branches[0]; b.BranchName == "" || b.BranchID == nil || b.NetMinor != tot.NetMinor || !b.Reconciled {
		t.Fatalf("the main branch's day %+v", b)
	}
	// the till holds the float and the cash sale: what was counted at the close
	if tot.ExpectedCashMinor != 200_000+cash.NetMinor {
		t.Fatalf("expected cash %d, float 200000 + cash %d", tot.ExpectedCashMinor, cash.NetMinor)
	}
	// ops' port: the same day
	viaPort, err := ports.MustGet[contracts.POSDays](env.Deps.Ports).POSDay(ctx, res.TenantID, day.Date, nil)
	if err != nil || viaPort.Total.NetMinor != tot.NetMinor || viaPort.Total.AwaitingCount != 2 || viaPort.Date != day.Date {
		t.Fatalf("POSDays %+v %v", viaPort, err)
	}

	wallet, clearing, bank := balance("1150"), balance("1154"), balance("1110")
	stmt := func(account string, lines []map[string]any) books.ImportResult {
		t.Helper()
		rec := env.Do(t, "POST", "/v1/books/bank-statements", owner, map[string]any{"account_code": account, "name": account + " " + day.Date,
			"auto_match": true, "lines": lines})
		testkit.Status(t, rec, 201)
		return testkit.JSON[books.ImportResult](t, rec)
	}
	reconcile := func(line uuid.UUID, counterpart string) {
		t.Helper()
		testkit.Status(t, env.Do(t, "POST", "/v1/books/bank-statement-lines/"+line.String()+"/reconcile", owner,
			map[string]any{"counterpart_account_code": counterpart}), 200)
	}
	// the merchant's bKash statement: the customer's payment by its TrxID, then the transfer to the bank
	bkash := stmt("1150", []map[string]any{
		{"date": day.Date, "amount_minor": bk.NetMinor, "description": "Payment received TrxID " + pos.SeedBkashTrxID, "external_id": "bk-demo-1"},
		{"date": day.Date, "amount_minor": -bk.NetMinor, "description": "Transfer to bank account", "external_id": "bk-demo-2"},
	})
	if bkash.AutoMatch == nil || bkash.AutoMatch.Matched != 1 {
		t.Fatalf("bKash statement auto-match %+v", bkash.AutoMatch)
	}
	reconcile(bkash.Statement.Lines[1].ID, "1110")
	// the acquirer's settlement report: the sale by its approval code, the fee (1.5 %) and the net payout
	fee := card.NetMinor * 15 / 1000
	acq := stmt("1154", []map[string]any{
		{"date": day.Date, "amount_minor": card.NetMinor, "description": "Purchase auth " + pos.SeedCardApproval + " terminal 0001", "external_id": "acq-1"},
		{"date": day.Date, "amount_minor": -fee, "description": "MDR", "external_id": "acq-2"},
		{"date": day.Date, "amount_minor": -(card.NetMinor - fee), "description": "Settlement to the merchant's account", "external_id": "acq-3"},
	})
	if acq.AutoMatch == nil || acq.AutoMatch.Matched != 1 {
		t.Fatalf("settlement report auto-match %+v", acq.AutoMatch)
	}
	reconcile(acq.Statement.Lines[1].ID, "6310")
	reconcile(acq.Statement.Lines[2].ID, "1110")
	if balance("1150") != wallet-bk.NetMinor || balance("1154") != clearing-card.NetMinor || balance("1110") != bank+bk.NetMinor+card.NetMinor-fee {
		t.Fatalf("after the statements: wallet %d → %d, card clearing %d → %d, bank %d → %d", wallet, balance("1150"), clearing, balance("1154"),
			bank, balance("1110"))
	}
	if clearing-card.NetMinor != 0 {
		t.Fatalf("the card clearing account holds %d once the acquirer settled the day", clearing-card.NetMinor)
	}

	day = get("/v1/pos/day?date="+day.Date, 200)
	if tot = day.Total; tot.ConfirmedCount != 2 || tot.ConfirmedMinor != bk.NetMinor+card.NetMinor || tot.AwaitingCount != 0 || !tot.Reconciled {
		t.Fatalf("after the statements %+v", tot)
	}
	if b := dayMethod(tot, pos.MethodBkashQR); b.ConfirmedCount != 1 || b.AwaitingCount != 0 {
		t.Fatalf("bKash row %+v", b)
	}

	// another day: nothing; a date that is not one: 400
	if other := get("/v1/pos/day?date=2020-01-01", 200); other.Total.Sessions != 0 || len(other.Branches) != 0 || !other.Total.Reconciled {
		t.Fatalf("an empty day %+v", other)
	}
	rec := env.Do(t, "GET", "/v1/pos/day?date=25-12-2026", owner, nil)
	if rec.Code != 400 || testkit.ProblemCode(rec) != "validation_failed" {
		t.Fatalf("a bad date: %d %s", rec.Code, rec.Body.String())
	}
}

// Two bKash receipts of the same amount on the same day are told apart by their TrxIDs: the merchant's statement
// lists them the other way round and each is matched to its own sale's payment. A TrxID already recorded at a counter
// (any case, any register) is refused before anything is written (409 reference_taken), so a typo or a receipt shown
// twice cannot be recorded as a second sale the statement would never confirm; a card approval code may repeat. A
// return paid back by bKash keeps the day reconciled. A cashier sees the day of their branch only. With the online
// payments module registered, no counter payment creates a payment attempt (Owletly never takes one, D-587).
func TestCounterReceiptsMatchTheMerchantStatement(t *testing.T) {
	w := newWorld(t, payments.New())
	a := w.product("POS-ST", 72_500, 20, w.main.DefaultWarehouseID)
	reg := w.register(w.owner, w.main, "STM-1", nil)
	w.open(w.owner, reg, 100_000)
	path := "/v1/pos/registers/" + reg.ID.String() + "/sales"
	bkash := func(ref string) map[string]any {
		return map[string]any{"method": "merchant_bkash_qr", "amount_minor": 72_500, "reference": ref}
	}
	s1 := testkit.JSON[pos.Sale](t, w.call("POST", path, w.owner, map[string]any{"client_id": "st-1", "lines": []any{line(a, 1)},
		"payments": []any{bkash("9KJ2M4X7Q1")}}, 201))
	s2 := testkit.JSON[pos.Sale](t, w.call("POST", path, w.owner, map[string]any{"client_id": "st-2", "lines": []any{line(a, 1)},
		"payments": []any{bkash("7HH1Q2W3E4")}}, 201))
	w.call("POST", path, w.owner, map[string]any{"client_id": "st-3", "lines": []any{line(a, 1)}, "payments": []any{
		map[string]any{"method": "merchant_card_terminal", "amount_minor": 72_500, "reference": "482913"}}}, 201)
	// the same approval code on another card sale is an approval code, not a reused transfer
	w.call("POST", path, w.owner, map[string]any{"client_id": "st-4", "lines": []any{line(a, 1)}, "payments": []any{
		map[string]any{"method": "merchant_card_terminal", "amount_minor": 72_500, "reference": "482913"}}}, 201)

	orders, sales := w.count(`SELECT count(*) FROM sales.orders`), w.count(`SELECT count(*) FROM pos.sales`)
	other := w.register(w.owner, w.main, "STM-2", nil)
	w.open(w.owner, other, 0)
	w.problem("POST", "/v1/pos/registers/"+other.ID.String()+"/sales", w.owner, map[string]any{"client_id": "st-5", "lines": []any{line(a, 1)},
		"payments": []any{bkash("9kj2m4x7q1")}}, 409, "reference_taken")
	rec := w.env.Do(t, "POST", path, w.owner, map[string]any{"client_id": "st-6", "lines": []any{line(a, 2)}, "payments": []any{
		map[string]any{"method": "merchant_bkash_qr", "amount_minor": 72_500, "reference": "5TT6Y7U8I9"},
		map[string]any{"method": "merchant_bkash_qr", "amount_minor": 72_500, "reference": "5tt6y7u8i9"}}})
	if rec.Code != 409 || testkit.ProblemCode(rec) != "reference_taken" || !strings.Contains(rec.Body.String(), "payments[1].reference") {
		t.Fatalf("one TrxID twice in a sale: %d %s", rec.Code, rec.Body.String())
	}
	if w.count(`SELECT count(*) FROM sales.orders`) != orders || w.count(`SELECT count(*) FROM pos.sales`) != sales {
		t.Fatal("a refused TrxID left an order or a sale behind")
	}
	// the replay of a recorded sale is still answered (the client_id first, the TrxID check after it)
	if again := testkit.JSON[pos.Sale](t, w.call("POST", path, w.owner, map[string]any{"client_id": "st-1", "lines": []any{line(a, 1)},
		"payments": []any{bkash("9KJ2M4X7Q1")}}, 200)); !again.Replayed || again.ID != s1.ID {
		t.Fatalf("replay %+v", again)
	}
	// books keeps the TrxID as each payment's statement reference
	if n := w.count(`SELECT count(*) FROM books.payments WHERE method = 'bkash' AND statement_ref IN ('9KJ2M4X7Q1', '7HH1Q2W3E4')`); n != 2 {
		t.Fatalf("%d bKash payments carry their TrxID as the statement reference", n)
	}
	if n := w.count(`SELECT count(*) FROM books.payments WHERE method = 'card' AND statement_ref = '482913'`); n != 2 {
		t.Fatalf("%d card payments carry their approval code", n)
	}

	if n := w.count(`SELECT count(*) FROM payments.attempts`); n != 0 {
		t.Fatalf("%d payment attempts after counter sales: a counter payment is recorded, never taken", n)
	}
	day := testkit.JSON[contracts.POSDay](t, w.call("GET", "/v1/pos/day", w.owner, nil, 200))
	date := day.Date
	rec = w.call("POST", "/v1/books/bank-statements", w.owner, map[string]any{"account_code": "1150", "name": "bKash " + date, "auto_match": true,
		"lines": []map[string]any{
			{"date": date, "amount_minor": 72_500, "description": "Cash In TrxID-7HH1Q2W3E4 01711XXXXXX", "external_id": "b-1"},
			{"date": date, "amount_minor": 72_500, "description": "Cash In TrxID:9KJ2M4X7Q1 01819XXXXXX", "external_id": "b-2"},
		}}, 201)
	imp := testkit.JSON[books.ImportResult](t, rec)
	if imp.AutoMatch == nil || imp.AutoMatch.Matched != 2 {
		t.Fatalf("auto-match %+v", imp.AutoMatch)
	}
	matches, err := ports.MustGet[contracts.PaymentStatements](w.env.Deps.Ports).StatementMatches(w.ctx, w.tid,
		[]uuid.UUID{*s1.Payments[0].BooksPaymentID, *s2.Payments[0].BooksPaymentID})
	if err != nil || matches[*s1.Payments[0].BooksPaymentID].LineID != imp.Statement.Lines[1].ID ||
		matches[*s2.Payments[0].BooksPaymentID].LineID != imp.Statement.Lines[0].ID {
		t.Fatalf("each receipt matched to its own line: %+v %v", matches, err)
	}

	// a return of the first sale paid back by bKash: the day still reconciles
	w.call("POST", "/v1/pos/sales/"+s1.ID.String()+"/returns", w.owner, map[string]any{"client_id": "rt-1", "lines": []any{line(a, 1)},
		"reason": "wrong size", "refund_method": "merchant_bkash_qr"}, 201)
	w.settle()
	day = testkit.JSON[contracts.POSDay](t, w.call("GET", "/v1/pos/day?branch_id="+w.main.ID.String(), w.owner, nil, 200))
	tot := day.Total
	bk, card := dayMethod(tot, pos.MethodBkashQR), dayMethod(tot, pos.MethodCardTerminal)
	if tot.SalesCount != 4 || tot.SalesMinor != 4*72_500 || tot.ReturnsCount != 1 || tot.RefundsMinor != 72_500 || tot.NetMinor != 3*72_500 ||
		tot.TillCashMinor != 0 || tot.RecordedReceiptsMinor != 3*72_500 || !tot.Reconciled ||
		bk.Count != 2 || bk.RefundsMinor != 72_500 || bk.ConfirmedCount != 2 || bk.AwaitingCount != 0 ||
		card.Count != 2 || card.AwaitingCount != 2 || tot.AwaitingMinor != 2*72_500 || tot.Sessions != 2 {
		t.Fatalf("the day after the return %+v", day)
	}

	// a Chattogram cashier: their branch's day only (empty), never Mirpur's
	cashier := w.member("cashier@counter.test", []string{"cashier"}, w.ctg.ID)
	if own := testkit.JSON[contracts.POSDay](t, w.call("GET", "/v1/pos/day", cashier, nil, 200)); own.Total.Sessions != 0 || len(own.Branches) != 0 {
		t.Fatalf("a CTG cashier reads %+v", own)
	}
	w.problem("GET", "/v1/pos/day?branch_id="+w.main.ID.String(), cashier, nil, 403, "branch_forbidden")
	if n := w.count(`SELECT count(*) FROM payments.attempts`); n != 0 {
		t.Fatalf("%d payment attempts after the counter's sales and refund", n)
	}
}

// Tills replaying their queues at once (the network back after an outage) may send the same bKash TrxID from several
// registers in the same instant: the TrxID is locked for the sale's transaction, so exactly one of them is recorded and
// the others are refused with reference_taken, in every round (without the lock both pass the check and commit).
func TestConcurrentTrxIDIsRecordedOnce(t *testing.T) {
	w := newWorld(t)
	a := w.product("POS-RC", 10_000, 100, w.main.DefaultWarehouseID)
	var regs [3]pos.Register
	for i := range regs {
		regs[i] = w.register(w.owner, w.main, fmt.Sprintf("TRX-%d", i+1), nil)
		w.open(w.owner, regs[i], 0)
	}
	for round := range 6 {
		ref := fmt.Sprintf("RACE%02dTRX", round)
		recs := make([]*httptest.ResponseRecorder, len(regs))
		var wg sync.WaitGroup
		for i := range regs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				typed := ref
				if i%2 == 1 { // the same transfer whatever case the cashier typed it in
					typed = strings.ToLower(ref)
				}
				recs[i] = w.env.Do(t, "POST", "/v1/pos/registers/"+regs[i].ID.String()+"/sales", w.owner, map[string]any{
					"client_id": fmt.Sprintf("race-%d-%d", round, i), "lines": []any{line(a, 1)},
					"payments": []any{map[string]any{"method": "merchant_bkash_qr", "amount_minor": 10_000, "reference": typed}}})
			}(i)
		}
		wg.Wait()
		recorded := 0
		for i, rec := range recs {
			switch {
			case rec.Code == 201:
				recorded++
			case rec.Code != 409 || testkit.ProblemCode(rec) != "reference_taken":
				t.Fatalf("round %d till %d = %d %s", round, i, rec.Code, rec.Body)
			}
		}
		if n := w.count(`SELECT count(*) FROM pos.payments WHERE upper(reference) = $1`, ref); recorded != 1 || n != 1 {
			t.Fatalf("round %d: %d sales recorded, %d payments under TrxID %s, want 1 and 1", round, recorded, n, ref)
		}
	}
}

// Nagad at the counter is built and held behind pos.nagad_counter (off by default, D-1679, D-1120): with the flag off
// a register that lists merchant_nagad refuses it (422 method_unavailable naming the flag) and nothing is written; on,
// the sale is recorded against the Nagad merchant wallet (1151) with its TrxID as the statement reference, and the day
// counts it as awaiting the merchant's Nagad statement.
func TestNagadCounterRecordingIsBehindItsFlag(t *testing.T) {
	w := newWorld(t)
	a := w.product("POS-NG", 30_000, 5, w.main.DefaultWarehouseID)
	reg := w.register(w.owner, w.main, "NGD-1", map[string]any{"payment_methods": []string{"cash", "merchant_nagad"}})
	w.open(w.owner, reg, 0)
	path := "/v1/pos/registers/" + reg.ID.String() + "/sales"
	body := map[string]any{"client_id": "ng-1", "lines": []any{line(a, 1)}, "payments": []any{
		map[string]any{"method": "merchant_nagad", "amount_minor": 30_000, "reference": "NG7T5R3E1W"}}}
	if w.env.Deps.Flags.Enabled(w.ctx, w.tid, pos.FlagNagadCounter) {
		t.Fatal("pos.nagad_counter is on by default")
	}
	rec := w.env.Do(t, "POST", path, w.owner, body)
	if rec.Code != 422 || testkit.ProblemCode(rec) != "method_unavailable" || !strings.Contains(rec.Body.String(), pos.FlagNagadCounter) {
		t.Fatalf("Nagad with the flag off: %d %s", rec.Code, rec.Body.String())
	}
	if w.count(`SELECT count(*) FROM pos.sales`) != 0 || w.count(`SELECT count(*) FROM sales.orders`) != 0 || w.balance("1151") != 0 {
		t.Fatal("a refused Nagad sale left a trace")
	}

	tid := w.tid
	if err := w.env.Deps.Flags.Set(w.ctx, &tid, pos.FlagNagadCounter, true, "test"); err != nil {
		t.Fatal(err)
	}
	sale := testkit.JSON[pos.Sale](t, w.call("POST", path, w.owner, body, 201))
	w.settle()
	if len(sale.Payments) != 1 || sale.Payments[0].BooksMethod != contracts.PayNagad || w.balance("1151") != 30_000 {
		t.Fatalf("Nagad sale %+v, wallet 1151 %d", sale, w.balance("1151"))
	}
	if n := w.count(`SELECT count(*) FROM books.payments WHERE method = 'nagad' AND statement_ref = 'NG7T5R3E1W'`); n != 1 {
		t.Fatalf("%d Nagad payments carry the TrxID", n)
	}
	day := testkit.JSON[contracts.POSDay](t, w.call("GET", "/v1/pos/day", w.owner, nil, 200))
	if ng := dayMethod(day.Total, pos.MethodNagad); ng.Count != 1 || ng.AwaitingCount != 1 || !day.Total.Reconciled {
		t.Fatalf("the day's Nagad row %+v (%+v)", ng, day.Total)
	}

	// off again: refused again, the recorded sale stays
	if err := w.env.Deps.Flags.Set(w.ctx, &tid, pos.FlagNagadCounter, false, "test"); err != nil {
		t.Fatal(err)
	}
	body["client_id"], body["payments"] = "ng-2", []any{map[string]any{"method": "merchant_nagad", "amount_minor": 30_000, "reference": "NG0Q9W8E7R"}}
	w.problem("POST", path, w.owner, body, 422, "method_unavailable")
	if n := w.count(`SELECT count(*) FROM pos.sales`); n != 1 {
		t.Fatalf("%d sales after the flag went off again, want the one recorded", n)
	}
}
