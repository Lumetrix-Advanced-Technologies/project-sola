package pos

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The change rule: cash covers what card and wallet payments leave and its surplus is given back, from the last cash
// payment first; a card or wallet payment never exceeds what is due (no change from a terminal); short is refused.
func TestSettleChange(t *testing.T) {
	cases := []struct {
		name    string
		total   int64
		ps      []TenderInput
		applied []int64
		change  int64
		code    string
	}{
		{"exact cash", 85_000, []TenderInput{{Method: MethodCash, AmountMinor: 85_000}}, []int64{85_000}, 0, ""},
		{"cash with change", 85_000, []TenderInput{{Method: MethodCash, AmountMinor: 100_000}}, []int64{85_000}, 15_000, ""},
		{"split card and cash", 250_000, []TenderInput{{Method: MethodCardTerminal, AmountMinor: 200_000, Reference: "A1"},
			{Method: MethodCash, AmountMinor: 100_000}}, []int64{200_000, 50_000}, 50_000, ""},
		{"change from the last note first", 120_000, []TenderInput{{Method: MethodCash, AmountMinor: 100_000},
			{Method: MethodCash, AmountMinor: 50_000}}, []int64{100_000, 20_000}, 30_000, ""},
		{"a whole note given back", 100_000, []TenderInput{{Method: MethodCash, AmountMinor: 100_000},
			{Method: MethodCash, AmountMinor: 20_000}}, []int64{100_000, 0}, 20_000, ""},
		{"wallet exact", 99_000, []TenderInput{{Method: MethodBkashQR, AmountMinor: 99_000, Reference: "TRX"}}, []int64{99_000}, 0, ""},
		{"free sale", 0, nil, []int64{}, 0, ""},
		{"wallet over the total", 99_000, []TenderInput{{Method: MethodBkashQR, AmountMinor: 100_000, Reference: "TRX"}}, nil, 0, "change_without_cash"},
		{"underpaid", 99_000, []TenderInput{{Method: MethodCash, AmountMinor: 50_000}}, nil, 0, "underpaid"},
		{"nothing paid", 1, nil, nil, 0, "underpaid"},
		{"zero amount", 10, []TenderInput{{Method: MethodCash, AmountMinor: 0}}, nil, 0, "validation_failed"},
	}
	for _, c := range cases {
		got, err := settle(c.total, c.ps)
		if c.code != "" {
			if !apperr.HasCode(err, c.code) {
				t.Errorf("%s: err %v, want %s", c.name, err, c.code)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got.Change != c.change || len(got.Applied) != len(c.applied) {
			t.Errorf("%s: change %d applied %v, want %d %v", c.name, got.Change, got.Applied, c.change, c.applied)
			continue
		}
		var sum, tendered int64
		for i := range c.applied {
			if got.Applied[i] != c.applied[i] {
				t.Errorf("%s: applied %v, want %v", c.name, got.Applied, c.applied)
			}
			sum += got.Applied[i]
			tendered += c.ps[i].AmountMinor
		}
		if sum != c.total || got.Tendered != tendered || got.Tendered-got.Change != c.total {
			t.Errorf("%s: applied sum %d, tendered %d, change %d for a total of %d", c.name, sum, got.Tendered, got.Change, c.total)
		}
	}
}

// The till's expected cash and the variance: float + cash sales − cash refunds + paid in − paid out; counted − expected.
func TestCashVariance(t *testing.T) {
	c := CashSummary{OpeningFloatMinor: 200_000, CashSalesMinor: 535_000, CashRefundsMinor: 35_000, PaidInMinor: 50_000, PaidOutMinor: 20_000}
	if got := c.expected(); got != 730_000 {
		t.Fatalf("expected cash %d, want 730000", got)
	}
	for counted, want := range map[int64]int64{730_000: 0, 725_000: -5_000, 731_000: 1_000, 0: -730_000} {
		if v := variance(counted, c.expected()); v != want {
			t.Errorf("counted %d: variance %d, want %d", counted, v, want)
		}
		if l := varianceLabel(want); (want < 0 && l != "short") || (want > 0 && l != "over") || (want == 0 && l != "none") {
			t.Errorf("variance %d labelled %s", want, l)
		}
	}
}

// A refund goes back the way the customer paid: newest payment of the method first, each up to what earlier refunds
// left of it; more than the method took is refused.
func TestRefundParts(t *testing.T) {
	cashA, cashB, card := uuid.New(), uuid.New(), uuid.New()
	ps := []Payment{
		{ID: cashA, Kind: KindPayment, Method: MethodCash, AmountMinor: 30_000},
		{ID: card, Kind: KindPayment, Method: MethodCardTerminal, AmountMinor: 50_000},
		{ID: cashB, Kind: KindPayment, Method: MethodCash, AmountMinor: 20_000},
		{ID: uuid.New(), Kind: KindRefund, Method: MethodCash, AmountMinor: 15_000, RefundOf: &cashB},
	}
	parts, err := refundParts(ps, MethodCash, 25_000)
	must.NoErr(t, err)
	if len(parts) != 2 || parts[0].pay.ID != cashB || parts[0].amount != 5_000 || parts[1].pay.ID != cashA || parts[1].amount != 20_000 {
		t.Fatalf("parts %+v", parts)
	}
	if _, err := refundParts(ps, MethodCash, 35_001); !apperr.HasCode(err, "refund_exceeds_method") {
		t.Fatalf("over the cash taken: %v", err)
	}
	if _, err := refundParts(ps, MethodBkashQR, 1); !apperr.HasCode(err, "refund_exceeds_method") {
		t.Fatalf("a method the sale was not paid with: %v", err)
	}
	if parts, err := refundParts(ps, MethodCash, 0); err != nil || parts != nil {
		t.Fatalf("a zero refund moves no money: %v %v", parts, err)
	}
	// "" = any method, newest first: the remaining 5,000 of cashB, then the card, then cashA
	if parts, err := refundParts(ps, "", 60_000); err != nil || len(parts) != 3 || parts[0].pay.ID != cashB || parts[1].pay.ID != card ||
		parts[1].amount != 50_000 || parts[2].amount != 5_000 {
		t.Fatalf("over every method: %+v %v", parts, err)
	}
}

// A sale paid by more than one method is paid back by all of them: with no plan over every method newest first, with
// a plan each method's own amount (adding up to the refund); one method with no amount takes the whole refund.
func TestRefundOverASplitSale(t *testing.T) {
	card, cash := uuid.New(), uuid.New()
	ps := []Payment{
		{ID: card, Kind: KindPayment, Method: MethodCardTerminal, AmountMinor: 50_000},
		{ID: cash, Kind: KindPayment, Method: MethodCash, AmountMinor: 150_000},
	}
	parts, err := refundOver(ps, nil, 200_000)
	if err != nil || len(parts) != 2 || parts[0].pay.ID != cash || parts[0].amount != 150_000 || parts[1].pay.ID != card || parts[1].amount != 50_000 {
		t.Fatalf("a full refund of a card + cash sale: %+v %v", parts, err)
	}
	plan := []RefundAmount{{Method: MethodCardTerminal, AmountMinor: 50_000}, {Method: MethodCash, AmountMinor: 50_000}}
	if parts, err := refundOver(ps, plan, 100_000); err != nil || len(parts) != 2 || parts[0].pay.ID != card || parts[1].amount != 50_000 {
		t.Fatalf("a planned split: %+v %v", parts, err)
	}
	if _, err := refundOver(ps, plan, 90_000); !apperr.HasCode(err, "refund_split_mismatch") {
		t.Fatalf("a plan that is not the refund: %v", err)
	}
	if _, err := refundOver(ps, []RefundAmount{{Method: MethodCardTerminal}}, 60_000); !apperr.HasCode(err, "refund_exceeds_method") {
		t.Fatalf("all of it by card: %v", err)
	}
	if _, err := refundOver(ps, nil, 200_001); !apperr.HasCode(err, "refund_exceeds_method") {
		t.Fatalf("more than the sale took: %v", err)
	}

	for name, in := range map[string]ReturnInput{
		"both":         {RefundMethod: "cash", Refunds: []RefundAmount{{Method: "cash", AmountMinor: 1}}},
		"unknown":      {Refunds: []RefundAmount{{Method: "bkash", AmountMinor: 1}}},
		"twice":        {Refunds: []RefundAmount{{Method: "cash", AmountMinor: 1}, {Method: " CASH ", AmountMinor: 1}}},
		"zero":         {Refunds: []RefundAmount{{Method: "cash"}}},
		"not the sum":  {Refunds: []RefundAmount{{Method: "cash", AmountMinor: 1}}, RefundMinor: ptr(int64(2))},
		"bad method":   {RefundMethod: "wire"},
		"three, dup'd": {Refunds: []RefundAmount{{Method: "cash", AmountMinor: 1}, {Method: "merchant_nagad", AmountMinor: 1}, {Method: "cash", AmountMinor: 1}}},
	} {
		if _, _, err := in.refundPlan(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	in := ReturnInput{Refunds: []RefundAmount{{Method: " Cash ", AmountMinor: 30_000}, {Method: MethodBkashQR, AmountMinor: 20_000}}}
	if plan, sum, err := in.refundPlan(); err != nil || len(plan) != 2 || plan[0].Method != MethodCash || sum == nil || *sum != 50_000 {
		t.Fatalf("plan %+v %v %v", plan, sum, err)
	}
	if plan, sum, err := (&ReturnInput{RefundMethod: "CASH"}).refundPlan(); err != nil || len(plan) != 1 || plan[0].AmountMinor != 0 || sum != nil {
		t.Fatalf("one method %+v %v %v", plan, sum, err)
	}
}

func ptr[T any](v T) *T { return &v }

// A posted cash movement names an allowed account: paid out to an expense or a cash transfer account, paid in from a
// cash transfer account only; never the till, an archived account, revenue, equity or a receivable.
func TestMovementAccountAllowed(t *testing.T) {
	cfg := Settings{TillAccountCode: "1101", CashTransferAccountCodes: []string{"1102", "1110"}}
	acc := func(code, typ string) contracts.Account {
		return contracts.Account{Code: code, Type: typ, Active: true}
	}
	cases := []struct {
		kind string
		acc  contracts.Account
		want bool
	}{
		{CashOut, acc("6900", contracts.AccountExpense), true},
		{CashIn, acc("6900", contracts.AccountExpense), false},
		{CashOut, acc("1110", contracts.AccountAsset), true},
		{CashIn, acc("1110", contracts.AccountAsset), true},
		{CashIn, acc("1101", contracts.AccountAsset), false},
		{CashIn, acc("4100", contracts.AccountIncome), false},
		{CashOut, acc("4100", contracts.AccountIncome), false},
		{CashIn, acc("3100", contracts.AccountEquity), false},
		{CashOut, acc("1120", contracts.AccountAsset), false},
		{CashOut, contracts.Account{Code: "6901", Type: contracts.AccountExpense}, false}, // archived
	}
	for _, c := range cases {
		if got := movementAccountAllowed(cfg, c.kind, c.acc); got != c.want {
			t.Errorf("%s %s (%s) = %v, want %v", c.kind, c.acc.Code, c.acc.Type, got, c.want)
		}
	}
}

// The walk to delivered starts where sales left the order (approved at confirmation: ready_for_dispatch).
func TestWalkToDelivered(t *testing.T) {
	if got := walkToDelivered(contracts.StatusReadyForDispatch); len(got) != 2 || got[0] != contracts.StatusDispatched {
		t.Fatalf("from ready_for_dispatch %v", got)
	}
	if got := walkToDelivered(contracts.StatusPendingVerification); len(got) != 3 || got[0] != contracts.StatusReadyForDispatch {
		t.Fatalf("from pending_verification %v", got)
	}
	if got := walkToDelivered(contracts.StatusDelivered); len(got) != 0 {
		t.Fatalf("from delivered %v", got)
	}
}

func TestRegisterRulesAndBooksMethods(t *testing.T) {
	if got := receiptNumber("mir-1", 42); got != "MIR-1-000042" {
		t.Fatalf("receipt number %s", got)
	}
	if ms, err := validMethods([]string{" Cash ", "merchant_bkash_qr"}); err != nil || len(ms) != 2 || ms[0] != MethodCash {
		t.Fatalf("methods %v %v", ms, err)
	}
	for _, bad := range [][]string{nil, {"cash", "cash"}, {"bkash"}} {
		if _, err := validMethods(bad); err == nil {
			t.Errorf("methods %v accepted", bad)
		}
	}
	want := map[string]string{MethodCash: "cash", MethodBkashQR: "bkash", MethodCardTerminal: "card", MethodNagad: "nagad"}
	for m, b := range want {
		if got := booksMethod(m); got != b {
			t.Errorf("books method of %s = %s, want %s", m, got, b)
		}
	}
}

// A sale names its till's client_id; card and wallet payments need their reference; the till's clock may not run
// ahead; a walk-in gets the setting's name.
func TestSaleInputNormalize(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	cfg := Settings{WalkInName: "Walk-in customer", MaxClockSkewMinutes: 10}
	line := []SaleLineInput{{ProductID: uuid.New(), Qty: qty.Int(1)}}
	ok := SaleInput{ClientID: " t-1 ", Lines: line, Payments: []TenderInput{{Method: " CASH ", AmountMinor: 1}}}
	must.NoErr(t, ok.normalize(cfg, now))
	if ok.ClientID != "t-1" || ok.Customer.Name != "Walk-in customer" || ok.Payments[0].Method != MethodCash || !ok.SoldAt.Equal(now) {
		t.Fatalf("normalized %+v", ok)
	}
	later := now.Add(11 * time.Minute)
	for name, in := range map[string]SaleInput{
		"no client id":    {Lines: line},
		"no lines":        {ClientID: "x"},
		"wallet, no ref":  {ClientID: "x", Lines: line, Payments: []TenderInput{{Method: MethodBkashQR, AmountMinor: 1}}},
		"unknown method":  {ClientID: "x", Lines: line, Payments: []TenderInput{{Method: "bkash", AmountMinor: 1}}},
		"clock ahead":     {ClientID: "x", Lines: line, SoldAt: &later},
		"zero qty":        {ClientID: "x", Lines: []SaleLineInput{{ProductID: uuid.New()}}},
		"negative charge": {ClientID: "x", Lines: line, DiscountMinor: -1},
	} {
		if err := in.normalize(cfg, now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// An offline sale lands in its own session (B4): never before the session opened, never after it closed, give or take
// the till's clock skew.
func TestSoldWithin(t *testing.T) {
	opened := time.Date(2026, 12, 25, 4, 0, 0, 0, time.UTC)
	closed := opened.Add(8 * time.Hour)
	skew := 10 * time.Minute
	open := Session{ID: uuid.New(), OpenedAt: opened, Status: SessionOpen}
	shut := Session{ID: uuid.New(), OpenedAt: opened, ClosedAt: &closed, Status: SessionClosed}
	cases := []struct {
		name string
		ss   Session
		at   time.Time
		ok   bool
	}{
		{"during the open session", open, opened.Add(time.Hour), true},
		{"a till a little behind at the opening", open, opened.Add(-5 * time.Minute), true},
		{"before the open session opened", open, opened.Add(-time.Hour), false},
		{"during the closed session", shut, closed.Add(-time.Minute), true},
		{"a till a little ahead at the close", shut, closed.Add(5 * time.Minute), true},
		{"after the session closed", shut, closed.Add(time.Hour), false},
		{"before the closed session opened", shut, opened.Add(-time.Hour), false},
	}
	for _, c := range cases {
		err := soldWithin(c.ss, c.at, skew)
		if (err == nil) != c.ok || (err != nil && !apperr.HasCode(err, "sold_outside_session")) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestCashAppliedAndRegisterFields(t *testing.T) {
	ps := []TenderInput{{Method: MethodCardTerminal, AmountMinor: 50_000, Reference: "A1"}, {Method: MethodCash, AmountMinor: 100_000}}
	st, err := settle(120_000, ps)
	if err != nil || cashApplied(ps, st) != 70_000 {
		t.Fatalf("cash applied = %d (%v), want 70000: the cash the sale leaves in the till", cashApplied(ps, st), err)
	}
	for in, want := range map[string]string{"": "", "01712345678": "01712345678", "+880 1712-345678": "01712345678", "8801912345678": "01912345678"} {
		if got, err := bkashNumber(in); err != nil || got != want {
			t.Errorf("bkashNumber(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"0171234567", "01212345678", "0171234567a", "+61412345678"} {
		if _, err := bkashNumber(in); err == nil {
			t.Errorf("bkashNumber(%q) accepted", in)
		}
	}
	for in, want := range map[int]int{0: 80, 58: 58, 80: 80} {
		if got, err := receiptWidth(in); err != nil || got != want {
			t.Errorf("receiptWidth(%d) = %d, %v", in, got, err)
		}
	}
	if _, err := receiptWidth(76); err == nil {
		t.Error("a 76 mm receipt accepted")
	}
	if _, err := qrPayload("00020101021226\n"); err != nil {
		t.Errorf("a trailing newline is trimmed: %v", err)
	}
	if _, err := qrPayload("0002\x0101"); err == nil {
		t.Error("a control character accepted in the QR text")
	}
}

// The POS day (B5): per branch and in total, the till's cash plus the recorded wallet and card receipts equal the sales
// less the refunds (Reconciled), the non-cash receipts a statement confirmed are counted apart from those awaiting
// it, cash is never "awaiting", the closed sessions' counted cash and variance add up and an open one counts its
// expected cash so far. A day whose rows do not add up (a payment missing) is not reconciled and says by how much.
func TestAggregateDay(t *testing.T) {
	main, ctg := uuid.New(), uuid.New()
	s1, s2, s3 := uuid.New(), uuid.New(), uuid.New()
	bk1, bk2, card, bkRefund := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	sessions := []daySession{
		{ID: s1, BranchID: main, SalesCount: 3, SalesMinor: 300_000, ReturnsCount: 1, RefundMinor: 40_000, ExpectedCash: 260_000,
			CountedCash: 259_500, Variance: -500, Late: 1},
		{ID: s2, BranchID: main, Open: true, SalesCount: 1, SalesMinor: 50_000, ExpectedCash: 150_000, Oversold: 1},
		{ID: s3, BranchID: ctg, SalesCount: 1, SalesMinor: 70_000, ExpectedCash: 100_000, CountedCash: 100_000},
	}
	pays := []dayPayment{
		{SessionID: s1, Method: MethodCash, Kind: KindPayment, AmountMinor: 100_000},
		{SessionID: s1, Method: MethodBkashQR, Kind: KindPayment, AmountMinor: 120_000, BooksPaymentID: &bk1},
		{SessionID: s1, Method: MethodCardTerminal, Kind: KindPayment, AmountMinor: 80_000, BooksPaymentID: &card},
		{SessionID: s1, Method: MethodBkashQR, Kind: KindRefund, AmountMinor: 40_000, BooksPaymentID: &bkRefund},
		{SessionID: s2, Method: MethodCash, Kind: KindPayment, AmountMinor: 50_000},
		{SessionID: s3, Method: MethodBkashQR, Kind: KindPayment, AmountMinor: 70_000, BooksPaymentID: &bk2},
	}
	confirmed := map[uuid.UUID]bool{bk1: true, bkRefund: true}
	total, branches := aggregateDay(sessions, pays, confirmed, map[uuid.UUID]string{main: "Mirpur", ctg: "Agrabad"})
	if len(branches) != 2 || branches[0].BranchName != "Agrabad" || *branches[1].BranchID != main {
		t.Fatalf("branches by name: %+v", branches)
	}
	m := branches[1]
	if m.Sessions != 2 || m.OpenSessions != 1 || m.SalesMinor != 350_000 || m.RefundsMinor != 40_000 || m.NetMinor != 310_000 ||
		m.TillCashMinor != 150_000 || m.RecordedReceiptsMinor != 160_000 || m.DifferenceMinor != 0 || !m.Reconciled ||
		m.ConfirmedMinor != 120_000 || m.ConfirmedCount != 1 || m.AwaitingMinor != 80_000 || m.AwaitingCount != 1 ||
		m.ExpectedCashMinor != 410_000 || m.CountedCashMinor != 259_500 || m.VarianceMinor != -500 || m.LateSales != 1 || m.OversoldSales != 1 {
		t.Fatalf("Mirpur %+v", m)
	}
	if len(m.Methods) != 3 || m.Methods[0].Method != MethodCash || m.Methods[1].Method != MethodBkashQR || m.Methods[2].Method != MethodCardTerminal {
		t.Fatalf("methods in Methods' order: %+v", m.Methods)
	}
	if c := m.Methods[0]; c.Count != 2 || c.NetMinor != 150_000 || c.AwaitingCount != 0 || c.ConfirmedCount != 0 {
		t.Fatalf("cash row %+v (cash never awaits a statement)", c)
	}
	if b := m.Methods[1]; b.Count != 1 || b.PaymentsMinor != 120_000 || b.RefundsMinor != 40_000 || b.NetMinor != 80_000 || b.ConfirmedMinor != 120_000 {
		t.Fatalf("bKash row %+v", b)
	}
	if total.Sessions != 3 || total.NetMinor != 380_000 || total.TillCashMinor+total.RecordedReceiptsMinor != total.NetMinor || !total.Reconciled ||
		total.AwaitingMinor != 150_000 || total.AwaitingCount != 2 || total.BranchID != nil {
		t.Fatalf("total %+v", total)
	}

	// a card receipt missing from the rows: not reconciled, short by it
	total, _ = aggregateDay(sessions, pays[:2], confirmed, nil)
	if total.Reconciled || total.DifferenceMinor != 380_000-100_000-120_000 {
		t.Fatalf("incomplete day %+v", total)
	}
	// nothing: zeros, empty lists
	total, branches = aggregateDay(nil, nil, nil, nil)
	if !total.Reconciled || total.Methods == nil || len(branches) != 0 {
		t.Fatalf("empty day %+v %+v", total, branches)
	}
}

// The seller block a sale keeps (B9 review): the one the till printed, flagged when it is not the branch as read at
// recording (or the branch could not be read); without one, the branch as read; the till's fields are trimmed and
// bounded.
func TestSoldSeller(t *testing.T) {
	branch := &ReceiptSeller{Name: "Counter Test Ltd.", Branch: "Mirpur 10", BIN: "000111222-0101", Address: contracts.Address{Line1: "Road 2"}}
	same := *branch
	memo := *branch
	memo.BIN = ""
	// stock keeps a branch's address as typed (only line1 is trimmed by the console): the till prints it so, and its
	// block is cleaned on the way in, so the branch is compared cleaned too
	typed := *branch
	typed.Address.Area, typed.Address.Line2 = "Mirpur ", " Block C"
	typed.Address.Upazila = strings.Repeat("প", 320)
	printedTyped := typed
	printedTyped.clean()
	renamed := printedTyped
	renamed.Address.Area = "Pallabi"
	for _, c := range []struct {
		name         string
		printed, now *ReceiptSeller
		want         *ReceiptSeller
		differs      bool
	}{
		{"printed as the branch is", &same, branch, &same, false},
		{"printed before the BIN", &memo, branch, &memo, true},
		{"branch unreadable", &memo, nil, &memo, true},
		{"branch saved with spaces and a long field", &printedTyped, &typed, &printedTyped, false},
		{"printed under another area", &renamed, &typed, &renamed, true},
		{"nothing printed", nil, branch, branch, false},
		{"nothing at all", nil, nil, nil, false},
	} {
		got, differs := soldSeller(c.printed, c.now)
		if got != c.want || differs != c.differs {
			t.Errorf("%s: %+v %v, want %+v %v", c.name, got, differs, c.want, c.differs)
		}
	}
	long := ReceiptSeller{Name: "  Counter Test Ltd.  ", Address: contracts.Address{Line1: string(make([]rune, 400))}}
	long.clean()
	if long.Name != "Counter Test Ltd." || len([]rune(long.Address.Line1)) != 300 {
		t.Fatalf("cleaned %q, line1 %d runes", long.Name, len([]rune(long.Address.Line1)))
	}
}

// capStatements is a books PaymentStatements that refuses more ids per call than its cap, as books does past 5000.
type capStatements struct {
	cap   int
	calls int
}

func (c *capStatements) StatementMatches(_ context.Context, _ uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]contracts.StatementMatch, error) {
	c.calls++
	if len(ids) > c.cap {
		return nil, apperr.Invalid("too many payments", apperr.Field("payment_ids", "too_many", "too many"))
	}
	out := map[uuid.UUID]contracts.StatementMatch{}
	for i, id := range ids {
		if i%2 == 0 {
			out[id] = contracts.StatementMatch{PaymentID: id}
		}
	}
	return out, nil
}

// A POS day with more non-cash receipts than books answers in one call is read in batches (BUG-1354: past 5000 the day
// failed with 400 payment_ids too_many, a field the caller never sent).
func TestStatementMatchedInBatches(t *testing.T) {
	defer func(n int) { statementBatch = n }(statementBatch)
	statementBatch = 3
	ps := &capStatements{cap: 3}
	ids := make([]uuid.UUID, 7)
	for i := range ids {
		ids[i] = uuid.New()
	}
	got, err := statementMatched(context.Background(), ps, uuid.New(), ids)
	must.NoErr(t, err)
	if ps.calls != 3 || len(got) != 5 { // batches of 3, 3 and 1; every other id of each batch confirmed
		t.Fatalf("%d calls, %d confirmed", ps.calls, len(got))
	}
	for _, i := range []int{0, 2, 3, 5, 6} {
		if !got[ids[i]] {
			t.Errorf("id %d not confirmed", i)
		}
	}
	if got, err := statementMatched(context.Background(), ps, uuid.New(), nil); err != nil || len(got) != 0 || ps.calls != 3 {
		t.Fatalf("no ids: %v %v, %d calls", got, err, ps.calls)
	}
}
