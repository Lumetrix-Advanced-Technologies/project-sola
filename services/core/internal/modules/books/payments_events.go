package books

// Online payments (ADR-0021 §9, Flow B): books posts what the payments module reports, never the other way round.
//
//	payments.payment.captured     Dr <provider> clearing (bKash merchant wallet 1150 / card processor clearing 1156)
//	                              Cr customer advances 2310 (D-051) — or the order's open invoice (AR) when it has one
//	payments.payment.refunded     the capture is paid back: against the order's open credit note when there is one
//	                              (Dr AR / Cr clearing), else Dr customer advances (un-applying it from the invoice when
//	                              needed) / Cr clearing
//	payments.dispute.opened       Dr payments held in disputes 1157 / Cr clearing (the processor took the money)
//	payments.dispute.closed       won (or closed): Dr clearing / Cr held; lost: the capture is paid back from the held
//	                              account (like a refund)
//	payments.settlement.recorded  Dr bank (net) + Dr payment gateway fees (fees) / Cr clearing (gross)
//
// SSLCommerz (the Bangladesh card contingency, D-585 / D-586) posts its captures to card & gateway clearing 1155 and,
// because it pays out net with no payout report, its own per-payment fee at capture (setting capture_fee_providers):
// Dr payment gateway fees 6310 / Cr 1155, in the capture's transaction — 1155 then holds what SSLCommerz owes the
// merchant and is matched against the net bank deposit.
//
// Clearing accounts per provider are the setting payment_provider_accounts; gateway fees and the dispute hold are
// accounts.gateway_fees / accounts.disputes_held. Posting keys are (payments, "attempt:<id>:captured" |
// "refund:<id>" | "dispute:<id>:<step>" | "settlement:<id>") — every delivery after the first is a no-op, and the
// books payments recorded here carry source_module "payments" so sales ignores their books.payment.recorded echo
// (it records the money from payments.* itself). Fees are booked at settlement only (a capture's fee is an
// estimate until the payout reports it; bKash has no payout API, so its fees stay with the bank reconciliation).

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
)

const sourcePayments = "payments"

// payments events consumed by books.
var paymentsEvents = []string{contracts.EventPaymentCaptured, contracts.EventPaymentRefunded, contracts.EventDisputeOpened,
	contracts.EventDisputeClosed, contracts.EventSettlementRecorded}

// refCapture is the source ref of a capture's books payment; an advance-fee capture is marked ":advance" so the
// advance policy (D-051: retain on refusal / cancellation) applies to it and not to full order prepayments.
func refCapture(attemptID uuid.UUID) string { return "attempt:" + attemptID.String() + ":captured" }

func refCaptureFor(p contracts.PaymentEvent) string {
	if p.Purpose == contracts.PaymentPurposeAdvanceFee {
		return refCapture(p.AttemptID) + ":advance"
	}
	return refCapture(p.AttemptID)
}

// providerAccount is the clearing account of a payments provider (setting payment_provider_accounts; the provider's
// method account as a fallback for a provider the setting does not list).
func (s Settings) providerAccount(provider string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	if c, ok := s.PaymentProviderAccounts[p]; ok && c != "" {
		return c
	}
	if p == "stripe" {
		return "1156"
	}
	return s.methodAccount(providerMethod(p))
}

// providerMethod is the books payment method money from a provider is recorded with (bKash wallet, else card).
func providerMethod(provider string) string {
	if m := NormalizeMethod(provider); m != "" {
		return m
	}
	return MethodCard
}

// paymentsChartCodes are the template accounts the payments postings need; a chart provisioned before they existed
// gets them on first use (provisionChart only adds missing accounts).
var paymentsChartCodes = []string{"1150", "1155", "1156", "1157", "6310"}

func (s *service) ensurePaymentsAccounts(ctx context.Context, tx pgx.Tx, tid uuid.UUID) (Company, error) {
	c, err := s.company(ctx, tx, tid, uuid.Nil)
	if err != nil {
		return c, err
	}
	if _, done := s.paymentsChart.Load(c.ID); done {
		return c, nil
	}
	for _, code := range paymentsChartCodes {
		if err := ensureTemplateAccount(ctx, tx, tid, c, code, s.now()); err != nil {
			return c, err
		}
	}
	s.paymentsChart.Store(c.ID, struct{}{})
	return c, nil
}

func (s *service) onPaymentsEvent(ctx context.Context, e events.Event) error {
	switch e.Type {
	case contracts.EventPaymentCaptured, contracts.EventPaymentRefunded:
		var p contracts.PaymentEvent
		if err := decode(e, &p); err != nil {
			return err
		}
		if p.AttemptID == uuid.Nil || p.Amount.Currency == "" {
			return events.Permanent(fmt.Errorf("books: %s without attempt or amount", e.Type))
		}
		if e.Type == contracts.EventPaymentCaptured {
			return s.handle(ctx, e, refCapture(p.AttemptID), func(ctx context.Context, tx pgx.Tx) error {
				return s.paymentCaptured(ctx, tx, e.TenantID, p, DateOf(e.OccurredAt))
			})
		}
		if p.Refund == nil || p.Refund.ID == uuid.Nil || p.Refund.Amount.Minor <= 0 {
			return events.Permanent(fmt.Errorf("books: %s without a refund", e.Type))
		}
		return s.handle(ctx, e, "refund:"+p.Refund.ID.String(), func(ctx context.Context, tx pgx.Tx) error {
			return s.paymentRefunded(ctx, tx, e.TenantID, p, DateOf(e.OccurredAt))
		})
	case contracts.EventDisputeOpened, contracts.EventDisputeClosed:
		var d contracts.DisputeEvent
		if err := decode(e, &d); err != nil {
			return err
		}
		if d.DisputeID == uuid.Nil || d.AttemptID == uuid.Nil || d.Amount.Minor <= 0 {
			return events.Permanent(fmt.Errorf("books: %s without dispute, attempt or amount", e.Type))
		}
		return s.handle(ctx, e, "dispute:"+d.DisputeID.String(), func(ctx context.Context, tx pgx.Tx) error {
			return s.disputeChanged(ctx, tx, e.TenantID, d, e.Type == contracts.EventDisputeOpened, DateOf(e.OccurredAt))
		})
	case contracts.EventSettlementRecorded:
		var st contracts.SettlementEvent
		if err := decode(e, &st); err != nil {
			return err
		}
		if st.SettlementID == uuid.Nil {
			return events.Permanent(fmt.Errorf("books: %s without settlement_id", e.Type))
		}
		return s.handle(ctx, e, "settlement:"+st.SettlementID.String(), func(ctx context.Context, tx pgx.Tx) error {
			return s.settlementRecorded(ctx, tx, e.TenantID, st, DateOf(e.OccurredAt))
		})
	}
	return nil
}

// paymentCaptured books a capture as money in the provider's clearing account owed to the customer (customer
// advance) until the order's invoice takes it (D-051).
func (s *service) paymentCaptured(ctx context.Context, tx pgx.Tx, tid uuid.UUID, p contracts.PaymentEvent, date Date) error {
	st, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	c, err := s.ensurePaymentsAccounts(ctx, tx, tid)
	if err != nil {
		return err
	}
	amt := p.AmountCaptured
	if amt.Minor <= 0 {
		amt = p.Amount
	}
	if amt.Minor <= 0 {
		return nil
	}
	in := PaymentInput{Method: providerMethod(p.Provider), AmountMinor: amt.Minor, Currency: amt.Currency, Date: date, Ref: p.AttemptID.String(),
		AccountCode: st.providerAccount(p.Provider), Memo: fmt.Sprintf("%s online payment (%s)", providerLabel(p.Provider), purposeLabel(p.Purpose)),
		sourceModule: sourcePayments, sourceRef: refCaptureFor(p), automated: true}
	if p.RefType == "sales.order" && p.RefID != uuid.Nil {
		id := p.RefID
		in.OrderID = &id
		// an advance shield holds to refund stays a customer advance (holds.go, BUG-1009); under the order's lock, so a
		// hold processed at the same time either is seen here or finds this payment booked
		if err := lockOrder(ctx, tx, id); err != nil {
			return err
		}
		if in.heldForRefund, err = isHeld(ctx, tx, holdRefAttempt(p.AttemptID)); err != nil {
			return err
		}
	}
	// a foreign-currency capture keeps its presentment currency at the provider's settlement rate (ADR-0021 §9, D-106)
	if !strings.EqualFold(amt.Currency, c.BaseCurrency) && p.Settlement != nil && strings.EqualFold(p.Settlement.Gross.Currency, c.BaseCurrency) {
		if r, err := ParseRate(p.Settlement.ExchangeRate); err == nil && r > 0 {
			in.FXRate = r
		}
	}
	if _, _, err = s.recordPaymentTx(ctx, tx, tid, in); err != nil {
		return err
	}
	return s.captureFee(ctx, tx, tid, st, c, p, amt, date)
}

// payoutFeeProviders report their payouts WITH the fees (payments.settlement.recorded: Dr bank net + Dr fees / Cr
// clearing gross): their fees are booked from the payout, so they can never be capture-fee providers — the fee would be
// expensed twice and the clearing account left short (the settings schema refuses them; captureFee ignores them).
// Review 2026-12-03.
var payoutFeeProviders = []string{"stripe"}

func anySlice(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// captureFee posts the provider's own fee of a capture for providers listed in capture_fee_providers (they pay out
// net without a payout report): Dr gateway fees / Cr the provider's clearing, keyed "attempt:<id>:fee" (exactly once).
func (s *service) captureFee(ctx context.Context, tx pgx.Tx, tid uuid.UUID, st Settings, c Company, p contracts.PaymentEvent, amt money.Amount, date Date) error {
	prov := strings.ToLower(strings.TrimSpace(p.Provider))
	if p.Fee == nil || p.Fee.Minor <= 0 || p.Fee.Minor >= amt.Minor || !strings.EqualFold(p.Fee.Currency, amt.Currency) ||
		!slices.Contains(st.CaptureFeeProviders, prov) || slices.Contains(payoutFeeProviders, prov) {
		return nil
	}
	id := p.AttemptID
	label := providerLabel(p.Provider)
	_, err := s.postTx(ctx, tx, tid, PostInput{CompanyID: c.ID, JournalCode: "BNK", Date: date, Ref: truncate(p.AttemptID.String(), 60),
		Memo: label + " fee on an online payment", SourceModule: sourcePayments, SourceType: "payment_fee", SourceID: &id,
		SourceRef: refCapture(p.AttemptID) + ":fee", Currency: amt.Currency, Automated: true,
		Lines: []PostLine{{AccountCode: st.Accounts.gatewayFees(), Debit: p.Fee.Minor, Description: label + " fee"},
			{AccountCode: st.providerAccount(p.Provider), Credit: p.Fee.Minor, Description: label + " clearing"}}})
	return err
}

// capturedPayment is the books payment of a capture (nil, false when the capture has not been booked yet).
func capturedPayment(ctx context.Context, tx pgx.Tx, attemptID uuid.UUID) (Payment, bool, error) {
	return paymentWhere(ctx, tx, true, `p.source_module = $1 AND p.source_ref IN ($2, $3)`, sourcePayments, refCapture(attemptID),
		refCapture(attemptID)+":advance")
}

// paymentRefunded pays a capture back: first against the order's open credit note (a return credited the invoice),
// the rest out of the customer advance (un-applying it from the invoice when needed).
func (s *service) paymentRefunded(ctx context.Context, tx pgx.Tx, tid uuid.UUID, p contracts.PaymentEvent, date Date) error {
	key := "refund:" + p.Refund.ID.String()
	if _, ok, err := paymentWhere(ctx, tx, false, `p.source_module = $1 AND (p.source_ref = $2 OR p.source_ref = $3)`, sourcePayments,
		key, key+":cn"); err != nil || ok {
		return err
	}
	orig, ok, err := capturedPayment(ctx, tx, p.AttemptID)
	if err != nil {
		return err
	}
	if !ok { // the capture is not booked yet: retried (commutative handling)
		return fmt.Errorf("books: capture %s not recorded yet", p.AttemptID)
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	amount := p.Refund.Amount.Minor
	ref := "refund-" + p.Refund.ID.String()[:8]
	if orig.OrderID != nil && !orig.HeldForRefund { // a held advance never settled the order: its refund pays no credit note
		if cn, ok, err := openOrderCreditNote(ctx, tx, *orig.OrderID, true); err != nil {
			return err
		} else if ok {
			if pay := min(amount, cn.amountDue()); pay > 0 {
				cnID := cn.ID
				if _, _, err := s.recordPaymentTx(ctx, tx, tid, PaymentInput{Direction: DirOutbound, Method: orig.Method, AmountMinor: pay,
					Currency: orig.Currency, Date: date, InvoiceID: &cnID, OrderID: orig.OrderID, Ref: ref,
					AccountCode: st.providerAccount(p.Provider), Memo: providerLabel(p.Provider) + " refund of " + orig.Number,
					sourceModule: sourcePayments, sourceRef: key + ":cn", automated: true}); err != nil {
					return err
				}
				amount -= pay
			}
		}
	}
	if amount <= 0 {
		return nil
	}
	if _, err := s.refundTxFrom(ctx, tx, tid, orig.ID, amount, ref, date, sourcePayments, key, "online refund", ""); err != nil {
		return err
	}
	return s.reapply(ctx, tx, tid, orig.ID)
}

// reapply allocates what is left of an order payment to the order's open invoice. refundTx re-applies what it
// un-applied beyond the refund itself (BUG-0449); this settles the order's invoice with whatever else is unapplied
// (money the refund un-applied from a document that could not take it back), dated no earlier than the payment's
// last un-apply like every allocation (allocatePaymentTx).
func (s *service) reapply(ctx context.Context, tx pgx.Tx, tid, paymentID uuid.UUID) error {
	p, err := paymentByID(ctx, tx, paymentID, true)
	if err != nil || p.OrderID == nil || p.unapplied() <= 0 || p.HeldForRefund { // a held advance is the shopper's (BUG-1009)
		return err
	}
	inv, ok, err := orderInvoice(ctx, tx, *p.OrderID, true)
	if err != nil || !ok || (inv.State != InvPosted && inv.State != InvPartial) || inv.Currency != p.Currency {
		return err
	}
	if amt := min(p.unapplied(), inv.amountDue()); amt > 0 {
		return s.allocatePaymentTx(ctx, tx, tid, p.ID, inv.ID, amt)
	}
	return nil
}

// openOrderCreditNote is the order's oldest credit note that still has an amount due (a return not paid back yet).
func openOrderCreditNote(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, lock bool) (Invoice, bool, error) {
	q := `SELECT ` + invoiceCols + invoiceFrom + ` WHERE i.kind = 'out_refund' AND i.state IN ('posted','partial')
		AND i.origin_invoice_id IN (SELECT id FROM books.invoices WHERE order_id = $1 AND kind = 'out_invoice')
		ORDER BY i.created_at LIMIT 1`
	if lock {
		q += ` FOR UPDATE OF i`
	}
	v, err := scanInvoice(tx.QueryRow(ctx, q, orderID))
	if isNoRows(err) {
		return v, false, nil
	}
	return v, err == nil, err
}

// disputeChanged holds disputed money in its own account while the processor keeps it, releases it when the
// merchant wins and pays the capture back from it when the merchant loses.
func (s *service) disputeChanged(ctx context.Context, tx pgx.Tx, tid uuid.UUID, d contracts.DisputeEvent, opened bool, date Date) error {
	st, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	c, err := s.ensurePaymentsAccounts(ctx, tx, tid)
	if err != nil {
		return err
	}
	held, clearing := st.Accounts.disputesHeld(), st.providerAccount(d.Provider)
	base := "dispute:" + d.DisputeID.String()
	_, wasOpened, err := entryIDBySource(ctx, tx, sourcePayments, base+":opened")
	if err != nil {
		return err
	}
	_, wasClosed, err := entryIDBySource(ctx, tx, sourcePayments, base+":won")
	if err != nil {
		return err
	}
	if !wasClosed {
		if _, lost, err := paymentWhere(ctx, tx, false, `p.source_module = $1 AND p.source_ref = $2`, sourcePayments, base+":lost"); err != nil {
			return err
		} else if lost {
			wasClosed = true
		}
	}
	post := func(ref, memo, dr, cr string) error {
		_, err := s.postTx(ctx, tx, tid, PostInput{CompanyID: c.ID, JournalCode: "BNK", Date: date, Ref: d.DisputeID.String()[:8], Memo: memo,
			SourceModule: sourcePayments, SourceType: "payment_dispute", SourceRef: ref, Currency: d.Amount.Currency, Automated: true,
			Lines: []PostLine{{AccountCode: dr, Debit: d.Amount.Minor}, {AccountCode: cr, Credit: d.Amount.Minor}}})
		return err
	}
	if opened {
		if wasOpened || wasClosed { // a duplicate, or the closing arrived first and settled it
			return nil
		}
		return post(base+":opened", providerLabel(d.Provider)+" chargeback opened ("+orDefault(d.Reason, "dispute")+")", held, clearing)
	}
	if wasClosed {
		return nil
	}
	if d.Outcome != "lost" {
		if !wasOpened {
			// the closing arrived before the opening (a redelivery after a failed attempt reorders them): book the hold
			// and its release together, so the late opening finds the dispute settled. Returning here without a trace
			// let that opening hold the money for good (found by the BUG-0480 property test).
			if err := post(base+":opened", providerLabel(d.Provider)+" chargeback opened ("+orDefault(d.Reason, "dispute")+")", held, clearing); err != nil {
				return err
			}
		}
		return post(base+":won", providerLabel(d.Provider)+" chargeback "+orDefault(d.Outcome, "closed")+": funds released", clearing, held)
	}
	orig, ok, err := capturedPayment(ctx, tx, d.AttemptID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("books: capture %s not recorded yet", d.AttemptID)
	}
	from := clearing
	if wasOpened {
		from = held
	}
	_, err = s.refundTxFrom(ctx, tx, tid, orig.ID, min(d.Amount.Minor, orig.AmountMinor-orig.AmountRefundedMinor-orig.AmountForfeitedMinor),
		"chargeback-"+d.DisputeID.String()[:8], date, sourcePayments, base+":lost", "chargeback lost", from)
	return err
}

// settlementRecorded books a payout: the net reaches the bank, the fees are expensed, the gross leaves clearing.
func (s *service) settlementRecorded(ctx context.Context, tx pgx.Tx, tid uuid.UUID, se contracts.SettlementEvent, date Date) error {
	if se.Gross.Minor == 0 && se.Fees.Minor == 0 {
		return nil
	}
	if st := strings.ToLower(strings.TrimSpace(se.Status)); st != "" && st != "paid" {
		return nil // a payout that has not arrived (or failed) is not money in the bank; payments publishes it once paid
	}
	st, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	c, err := s.ensurePaymentsAccounts(ctx, tx, tid)
	if err != nil {
		return err
	}
	if se.ArrivalDate != nil {
		date = DateOf(*se.ArrivalDate)
	}
	cur := se.Gross.Currency
	if cur == "" {
		cur = se.Net.Currency
	}
	clearing, bank, fees := st.providerAccount(se.Provider), st.methodAccount(MethodBank), st.Accounts.gatewayFees()
	var lines []PostLine
	add := func(code string, amount int64, desc string) {
		switch {
		case amount > 0:
			lines = append(lines, PostLine{AccountCode: code, Debit: amount, Description: desc})
		case amount < 0:
			lines = append(lines, PostLine{AccountCode: code, Credit: -amount, Description: desc})
		}
	}
	add(bank, se.Net.Minor, "payout "+se.ProviderSettlementID)
	add(fees, se.Fees.Minor, providerLabel(se.Provider)+" fees")
	add(clearing, -se.Gross.Minor, providerLabel(se.Provider)+" clearing")
	if len(lines) < 2 {
		return nil
	}
	// gross − fees = net by construction; a provider rounding difference goes to rounding rather than failing the payout
	var dr, cr int64
	for _, l := range lines {
		dr, cr = dr+l.Debit, cr+l.Credit
	}
	if diff := dr - cr; diff != 0 {
		add(st.Accounts.Rounding, -diff, "settlement rounding")
	}
	id := se.SettlementID
	_, err = s.postTx(ctx, tx, tid, PostInput{CompanyID: c.ID, JournalCode: "BNK", Date: date, Ref: truncate(se.ProviderSettlementID, 60),
		Memo: fmt.Sprintf("%s payout %s (%d payments)", providerLabel(se.Provider), se.ProviderSettlementID, se.Lines), SourceModule: sourcePayments,
		SourceType: "payment_settlement", SourceID: &id, SourceRef: "settlement:" + se.SettlementID.String(), Currency: cur, Automated: true,
		Lines: lines})
	return err
}

func providerLabel(p string) string {
	switch strings.ToLower(p) {
	case "bkash":
		return "bKash"
	case "stripe":
		return "Card (Stripe)"
	case "sslcommerz":
		return "Card (SSLCommerz)"
	}
	return p
}

func purposeLabel(p string) string {
	switch p {
	case contracts.PaymentPurposeOrderPrepayment:
		return "order prepayment"
	case contracts.PaymentPurposeAdvanceFee:
		return "advance fee"
	}
	return p
}

// ensureTemplateAccount adds one template account of the chart to a company that does not have it yet.
func ensureTemplateAccount(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c Company, code string, now time.Time) error {
	for _, a := range bdChart {
		if a.Code != code {
			continue
		}
		_, err := tx.Exec(ctx, `INSERT INTO books.accounts (id, tenant_id, company_id, code, name, name_bn, type, subtype, parent_id,
			reconcilable, is_system, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,(SELECT id FROM books.accounts WHERE company_id=$3 AND code=$9), $10,$11,$12,$12)
			ON CONFLICT (tenant_id, company_id, code) DO NOTHING`,
			ids.New(), tid, c.ID, a.Code, a.Name, a.NameBn, a.Type, a.Subtype, a.Parent, a.Reconcilable, a.System, now)
		return err
	}
	return nil
}
