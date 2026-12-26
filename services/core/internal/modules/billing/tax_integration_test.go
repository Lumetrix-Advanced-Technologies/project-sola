package billing

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// checkout buys plan and returns the purchase invoice (bKash rail).
func (h *harness) checkoutInvoice(tid uuid.UUID, plan string, body map[string]any) (CheckoutResult, Invoice) {
	h.t.Helper()
	if body == nil {
		body = map[string]any{}
	}
	body["plan_code"] = plan
	rec := h.do("POST", "/v1/billing/subscription/checkout", h.token(tid), body)
	testkit.Status(h.t, rec, 200)
	res := testkit.JSON[CheckoutResult](h.t, rec)
	if res.Invoice == nil {
		h.t.Fatalf("no invoice: %+v", res)
	}
	return res, *res.Invoice
}

func (h *harness) lastAttempt(name string) payment.Attempt {
	h.t.Helper()
	as := h.sim(name).Attempts()
	if len(as) == 0 {
		h.t.Fatal("no attempt")
	}
	return as[len(as)-1]
}

// A Bangladeshi workspace's invoice is a Mushak-6.3 tax invoice from Lumetrix (the one issuer, ADR-0028): VAT15 carved out of the
// VAT-inclusive Tk price (or added on top with an exclusive basis), every line taxed, the snapshot frozen.
func TestBDInvoicesCarryVAT(t *testing.T) {
	h := newHarness(t)
	h.pinLegacyTaxDefaults() // this test's arithmetic predates the 2026-12-07 defaults (VAT5, tax-inclusive USD, AUD total)
	tid := h.env.Tenant
	h.setSettings(map[string]any{"issuer_bd": map[string]any{"name": "Lumetrix · Owletly team", "country": "BD", "registration_id": "000999888-0101",
		"tax_registered": true, "timezone": "Asia/Dhaka", "fiscal_year_start_month": 7}})
	plans := testkit.JSON[struct {
		Data []PlanView `json:"data"`
	}](t, h.do("GET", "/v1/billing/plans", h.token(tid), nil)).Data
	if plans[4].Code != "growth" || plans[4].Amount.Minor != 499_000 || !plans[4].TaxInclusive || plans[4].TaxLabel != "includes VAT 15%" ||
		plans[0].Code != "free" || plans[0].TaxLabel != "" {
		t.Fatalf("plan tax labels %+v / %+v", plans[4], plans[0])
	}
	res, inv := h.checkoutInvoice(tid, "growth", nil)
	if inv.AmountMinor != 499_000 || inv.TaxMinor != 65_087 || inv.NetMinor != 433_913 || inv.TaxStatus != TaxComputed ||
		inv.AmountDueMinor != 499_000 || inv.VDSStatus != VDSNone || !strings.HasPrefix(inv.Number, "OWL-BD-2026-") {
		t.Fatalf("invoice %+v", inv)
	}
	x := inv.Tax
	if x.Regime != "BD_VAT" || x.Code != "VAT15" || x.RateBps != 1500 || !x.Inclusive || x.Title != "Tax Invoice" || x.Form != "Mushak-6.3" ||
		x.Issuer.ID != "000999888-0101" || x.Issuer.IDLabel != "BIN" || x.Buyer.Country != "BD" || x.VerifiedByAdviser || !x.DecisionRequired {
		t.Fatalf("snapshot %+v", x)
	}
	if l := inv.Lines[0]; l.TaxCode != "VAT15" || l.NetMinor != 433_913 || l.TaxMinor != 65_087 || l.GrossMinor != 499_000 || l.AmountMinor != 499_000 {
		t.Fatalf("line %+v", l)
	}
	if n := res.Subscription.CollectionNotice; n == nil || n.Automatic || !strings.Contains(n.Text, "OTP and PIN") || n.TextBN == "" {
		t.Fatalf("collection notice %+v", n)
	}
	// the bKash attempt charges the invoice total; paying it pays the invoice
	if a := h.lastAttempt(payment.NameBkash); a.Amount.Minor != 499_000 {
		t.Fatalf("attempt %v", a.Amount)
	}
	h.complete(payment.NameBkash, res.NextAction.URL, payment.OutcomeApprove)
	got := testkit.JSON[Invoice](t, h.do("GET", "/v1/billing/invoices/"+inv.ID.String(), h.token(tid), nil))
	if got.Status != InvoicePaid || got.TaxMinor != 65_087 || got.Tax.Form != "Mushak-6.3" {
		t.Fatalf("paid invoice %+v", got)
	}
	// the stored columns match the snapshot (reports read them)
	var regime, code, cc, status string
	var rate int
	var incl bool
	_ = h.env.DB.InTenantReadTx(h.ctx, tid, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT tax_regime, tax_code, tax_rate_bps, tax_inclusive, customer_country, tax_status FROM billing.invoices WHERE id=$1`,
			inv.ID).Scan(&regime, &code, &rate, &incl, &cc, &status)
	})
	if regime != "BD_VAT" || code != "VAT15" || rate != 1500 || !incl || cc != "BD" || status != TaxComputed {
		t.Fatalf("columns %s %s %d %v %s %s", regime, code, rate, incl, cc, status)
	}
	// exclusive basis: the Tk price is net, VAT is added (renewal of scale next cycle → check with a new purchase)
	h.setSettings(map[string]any{"tax": legacyTax(map[string]any{"BDT": BasisExclusive})})
	bd2 := h.tenant("BD", "BDT")
	_, inv2 := h.checkoutInvoice(bd2, "closer", nil)
	if inv2.AmountMinor != 149_000+22_350 || inv2.NetMinor != 149_000 || inv2.TaxMinor != 22_350 || inv2.Tax.Inclusive ||
		inv2.Lines[0].UnitAmountMinor != 149_000 || inv2.Lines[0].GrossMinor != 171_350 {
		t.Fatalf("exclusive %+v", inv2)
	}
	if a := h.lastAttempt(payment.NameBkash); a.Amount.Minor != 171_350 {
		t.Fatalf("exclusive attempt %v", a.Amount)
	}
	// the event payload carries the split (no PII)
	var payload map[string]any
	_ = h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		var raw []byte
		if err := tx.QueryRow(h.ctx, `SELECT data FROM platform.outbox WHERE tenant_id=$1 AND type=$2 ORDER BY occurred_at DESC LIMIT 1`,
			bd2, EventInvoiceIssued).Scan(&raw); err != nil {
			return err
		}
		return json.Unmarshal(raw, &payload)
	})
	if payload["tax_minor"] != float64(22_350) || payload["net_minor"] != float64(149_000) || payload["tax_code"] != "VAT15" ||
		payload["tax_status"] != TaxComputed {
		t.Fatalf("event payload %v", payload)
	}
}

// VAT withheld at source: a withholding entity pays the net by bKash; the VAT part waits for its Mushak-6.6
// certificate, is never dunned and counts as paid VAT in the reports.
func TestVATWithheldAtSource(t *testing.T) {
	h := newHarness(t)
	h.pinLegacyTaxDefaults() // this test's arithmetic predates the 2026-12-07 defaults (VAT5, tax-inclusive USD, AUD total)
	tid := h.env.Tenant
	owner := h.token(tid)
	rec := h.do("PUT", "/v1/billing/tax-profile", owner, map[string]any{"legal_name": "Dhaka Threads Ltd", "address": "Banani, Dhaka",
		"tax_id": "000123456-0101", "withholding_entity": true})
	testkit.Status(t, rec, 200)
	if v := testkit.JSON[TaxProfileView](t, rec); !v.Complete || v.IDLabel != "BIN" || !v.WithholdingEntity || v.DeclaredAt == nil {
		t.Fatalf("profile %+v", v)
	}
	// P2-07: an operator reviews the declaration (BIN) before any invoice is issued net of VAT
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionReviewWithholding, &tid, `{"approve":true,"note":"BIN checked on the NBR register"}`)); err != nil {
		t.Fatal(err)
	}
	res, inv := h.checkoutInvoice(tid, "growth", nil)
	if inv.VDSWithheldMinor != 65_087 || inv.VDSStatus != VDSPending || inv.AmountDueMinor != 433_913 || !inv.Tax.WithholdingAtSource ||
		inv.Tax.Buyer.ID != "000123456-0101" || inv.Tax.Buyer.Name != "Dhaka Threads Ltd" {
		t.Fatalf("VDS invoice %+v", inv)
	}
	if n := res.Subscription.CollectionNotice; n == nil || !strings.Contains(n.VDS, "Mushak-6.6") {
		t.Fatalf("notice %+v", n)
	}
	if a := h.lastAttempt(payment.NameBkash); a.Amount.Minor != 433_913 {
		t.Fatalf("bKash charges the amount due, not the VAT: %v", a.Amount)
	}
	h.complete(payment.NameBkash, res.NextAction.URL, payment.OutcomeApprove)
	if s := h.sub(tid); s.Status != StatusActive || s.PastDueSince != nil {
		t.Fatalf("paid net of VAT is settled: %+v", s)
	}
	h.env.Clock.Set(h.env.Clock.Now().Add(20 * 24 * time.Hour))
	h.runDunning()
	for _, d := range h.dunning(tid) {
		if d.InvoiceID != nil && *d.InvoiceID == inv.ID {
			t.Fatalf("withheld VAT was dunned: %+v", d)
		}
	}
	// the certificate: validated, then recorded by the owner
	owner = h.token(tid) // a fresh token after the clock moved
	path := "/v1/billing/invoices/" + inv.ID.String() + "/vds-certificate"
	if rec := h.do("POST", path, owner, map[string]any{"certificate_number": "M66-2026-0042", "certificate_date": "02-12-2026"}); rec.Code != 400 {
		t.Fatalf("bad date %d", rec.Code)
	}
	if rec := h.do("POST", path, h.token(tid, "accountant"), map[string]any{"certificate_number": "M66", "certificate_date": "2026-12-01"}); rec.Code != 403 {
		t.Fatalf("accountant recorded a certificate: %d", rec.Code)
	}
	rec = h.do("POST", path, owner, map[string]any{"certificate_number": "M66-2026-0042", "certificate_date": "2026-12-01"})
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[Invoice](t, rec); got.VDSStatus != VDSReceived || got.VDSCertificate != "M66-2026-0042" || got.VDSCertificateDate == nil {
		t.Fatalf("certificate %+v", got)
	}
	// revenue: collected is the cash; the withheld VAT is paid VAT, not outstanding
	b, _ := ports.Get[contracts.Billing](h.env.Deps.Ports)
	from := h.env.Clock.Now().AddDate(0, -2, 0)
	rep, err := b.Revenue(h.ctx, contracts.RevenueQuery{From: from, To: h.env.Clock.Now().Add(time.Hour), ReportingCurrency: "BDT"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.ByHolder) != 1 || rep.ByHolder[0].CollectedMinor != 433_913 || rep.ByHolder[0].VATWithheldMinor != 65_087 ||
		rep.ByHolder[0].OutstandingMinor != 0 || rep.ByHolder[0].TaxCollectedMinor != 65_087 || rep.ByHolder[0].NetRevenueMinor != 433_913 ||
		!rep.Total.Complete || rep.Total.CollectedMinor != 433_913 {
		t.Fatalf("revenue %+v total %+v", rep.ByHolder, rep.Total)
	}
	sum, err := b.TaxSummary(h.ctx, contracts.TaxSummaryQuery{From: from, To: h.env.Clock.Now().Add(time.Hour), Country: "BD"})
	if err != nil || len(sum.Rows) != 1 || sum.Rows[0].VATWithheldMinor != 65_087 || sum.Rows[0].CertificatesPending != 0 || sum.Rows[0].TaxMinor != 65_087 {
		t.Fatalf("tax summary %+v %v", sum, err)
	}
	// a refund of an invoice paid net of VAT goes through the adviser (off the rail)
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionRecordRefund, &tid, `{"invoice_id":"`+inv.ID.String()+`","amount_minor":1000,"reference":"bk-ref-1","reason":"goodwill"}`)); apperr.From(err).Code != "vds_refund_manual" {
		t.Fatalf("VDS refund: %v", err)
	}
	// a certificate on an invoice without VDS is refused
	other := h.tenant("BD", "BDT")
	_, plain := h.checkoutInvoice(other, "closer", nil)
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionRecordVDS, &other, `{"invoice_id":"`+plain.ID.String()+`","certificate_number":"X1","certificate_date":"2026-12-01"}`)); apperr.From(err).Code != "vds_not_applicable" {
		t.Fatalf("certificate without VDS: %v", err)
	}
}

// Above Tk 25,000 the Mushak-6.3 must carry the buyer's name, address and BIN: a purchase without them is refused
// with the missing fields; with them it goes through and the invoice shows them.
func TestBuyerDetailsRequiredAboveThreshold(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	plans := settingsSpec().Defaults["plans"].([]any)
	for _, p := range plans {
		pm := p.(map[string]any)
		if pm["code"] == "scale" {
			pm["prices"].(map[string]any)["BDT"] = map[string]any{"amount_minor": 3_000_000, "interval": IntervalYear}
		}
	}
	h.setSettings(map[string]any{"plans": plans})
	rec := h.do("POST", "/v1/billing/subscription/checkout", h.token(tid), map[string]any{"plan_code": "scale"})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "tax_profile_required" || !strings.Contains(rec.Body.String(), "tax_id") {
		t.Fatalf("without BIN: %d %s", rec.Code, rec.Body)
	}
	if invs := h.invoices(tid); len(invs) != 0 {
		t.Fatalf("a refused purchase issued an invoice (number used): %+v", invs)
	}
	// the details can come with the checkout itself
	_, inv := h.checkoutInvoice(tid, "scale", map[string]any{"tax_profile": map[string]any{"legal_name": "Dhaka Threads Ltd",
		"address": "House 1, Road 2, Banani, Dhaka", "tax_id": "000123456-0101"}})
	if !inv.Tax.BuyerDetailsRequired || len(inv.Tax.BuyerDetailsMissing) != 0 || inv.Tax.Buyer.ID != "000123456-0101" ||
		inv.Tax.Buyer.Address == "" || inv.AmountMinor != 3_000_000 || !strings.HasSuffix(inv.Number, "-000001") {
		t.Fatalf("invoice %+v", inv.Tax)
	}
}

// Customers of the international rail outside Australia: consumers are held for review; a business with no
// Australian establishment is invoiced GST-free (export) through a 0 % Stripe tax rate; Australians pay GST that the
// provider charges and billing mirrors.
func TestInternationalCustomersTax(t *testing.T) {
	h := newHarness(t)
	h.pinLegacyTaxDefaults() // this test's arithmetic predates the 2026-12-07 defaults (VAT5, tax-inclusive USD, AUD total)
	us := h.tenant("US", "USD")
	owner := h.token(us)
	h.view(us)
	rec := h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "growth",
		"tax_profile": map[string]any{"business_status": "consumer"}})
	if rec.Code != 422 || testkit.ProblemCode(rec) != "tax_review_required" {
		t.Fatalf("consumer abroad: %d %s", rec.Code, rec.Body)
	}
	// an operator reviews (audited); the consumer may now subscribe; without an AU establishment it is an export
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionReviewTaxProf, &us, `{"note":"individual developer in the US; adviser OK"}`)); err != nil {
		t.Fatal(err)
	}
	rec = h.do("POST", "/v1/billing/subscription/checkout", owner, map[string]any{"plan_code": "growth"})
	testkit.Status(t, rec, 200)
	res := testkit.JSON[CheckoutResult](t, rec)
	ss := h.complete(payment.NameStripe, res.NextAction.URL, payment.OutcomeApprove)
	_ = ss
	stripe := h.sim(payment.NameStripe)
	rates := stripe.TaxRates()
	if len(rates) != 1 || rates[0].RateBps != 0 || rates[0].Key != "AU_GST:GST_EXPORT:0:exclusive" {
		t.Fatalf("export tax rate %+v", rates)
	}
	sub := h.sub(us)
	if _, err := stripe.Renew(h.ctx, sub.ProviderSubscriptionID, payment.RenewPaid); err != nil {
		t.Fatal(err)
	}
	invs := h.invoices(us)
	if len(invs) != 1 || invs[0].TaxStatus != TaxProvider || invs[0].Tax.Code != "GST_EXPORT" || invs[0].TaxMinor != 0 ||
		invs[0].AmountMinor != 3900 || len(invs[0].Tax.Warnings) == 0 || invs[0].Tax.Buyer.Country != "US" {
		t.Fatalf("export invoice %+v", invs)
	}
	for _, w := range invs[0].Tax.Warnings {
		if strings.Contains(w, "provider charged") {
			t.Fatalf("no mismatch expected: %v", invs[0].Tax.Warnings)
		}
	}

	// Australia: GST10 inclusive, charged by the provider and mirrored
	au := h.tenant("AU", "AUD")
	h.view(au)
	rec = h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"})
	testkit.Status(t, rec, 200)
	h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove)
	if _, err := stripe.Renew(h.ctx, h.sub(au).ProviderSubscriptionID, payment.RenewPaid); err != nil {
		t.Fatal(err)
	}
	ai := h.invoices(au)
	if len(ai) != 1 || ai[0].AmountMinor != 5900 || ai[0].TaxMinor != 536 || ai[0].NetMinor != 5364 || ai[0].Tax.Code != "GST10" ||
		ai[0].Tax.Title != "Tax invoice" || ai[0].Status != InvoicePaid {
		t.Fatalf("AU invoice %+v", ai)
	}
	// a BD workspace can never be billed through the international rail (country lock)
	cfg := h.cfg()
	if _, err := decideTax(cfg, mustRegistry(), taxInput{Rail: "stripe", CustomerCountry: "BD", Currency: "USD", On: h.env.Clock.Now()}); apperr.From(err).Code != "billing_country_locked" {
		t.Fatalf("lock: %v", err)
	}
}

// Invoices issued before tax existed stay as they were: tax_status legacy, net = total, tax 0.
func TestLegacyInvoicesUntouched(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.view(tid)
	sub := h.sub(tid)
	id := ids.New()
	now := h.env.Clock.Now()
	err := h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
		// exactly the columns a 0.1 binary wrote
		_, err := tx.Exec(h.ctx, `INSERT INTO billing.invoices (id, tenant_id, subscription_id, number, rail, kind, plan_code, period_start,
			period_end, lines, amount_minor, currency, status, issued_at, due_at, paid_at, legal_issuer, provider, created_at, updated_at)
			VALUES ($1,$2,$3,'OWL-BD-2026-900001','bkash','renewal','growth',$4,$5,'[{"description":"growth","quantity":1,"unit_amount_minor":499000,"amount_minor":499000}]',
			499000,'BDT','paid',$4,$4,$4,'{"name":"Lumetrix · Owletly team"}','bkash',$4,$4)`, id, tid, sub.ID, now, now.AddDate(0, 1, 0))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := h.s.readInvoice(h.ctx, tid, id)
	if err != nil || inv.TaxStatus != TaxLegacy || inv.NetMinor != 499_000 || inv.TaxMinor != 0 || inv.AmountMinor != 499_000 ||
		inv.Tax.Status != TaxLegacy || inv.VDSStatus != VDSNone || inv.AmountDueMinor != 499_000 {
		t.Fatalf("legacy %+v %v", inv, err)
	}
	b, _ := ports.Get[contracts.Billing](h.env.Deps.Ports)
	rep, err := b.Revenue(h.ctx, contracts.RevenueQuery{From: now.Add(-time.Hour), To: now.Add(time.Hour), ReportingCurrency: "BDT"})
	if err != nil || len(rep.TaxByRegime) != 1 || rep.TaxByRegime[0].Regime != "LEGACY" || rep.ByHolder[0].NetRevenueMinor != 499_000 {
		t.Fatalf("legacy revenue %+v %v", rep, err)
	}
	sum, err := b.TaxSummary(h.ctx, contracts.TaxSummaryQuery{From: now.Add(-time.Hour), To: now.Add(time.Hour)})
	if err != nil || sum.LegacyInvoices != 1 || len(sum.Rows) != 0 {
		t.Fatalf("legacy tax summary %+v %v", sum, err)
	}
}

// Refunds are credit notes (Mushak-6.7 for BD): gapless numbers, tax pro rata (the last refund takes the rest),
// never more than paid, bKash's 60-day window and partial-refund limit unless off-platform.
func TestRefundsAreCreditNotes(t *testing.T) {
	h := newHarness(t)
	h.pinLegacyTaxDefaults() // this test's arithmetic predates the 2026-12-07 defaults (VAT5, tax-inclusive USD, AUD total)
	tid := h.env.Tenant
	h.activate(tid, "growth")
	inv := h.invoices(tid)[0]
	refund := func(amount int64, ref string, off bool) (CreditNote, error) {
		in, _ := json.Marshal(RefundInput{InvoiceID: inv.ID, AmountMinor: amount, Reference: ref, Reason: "service outage credit", OffPlatform: off})
		out, err := h.mod.RunAction(h.ctx, actionCall(ActionRecordRefund, &tid, string(in)))
		if err != nil {
			return CreditNote{}, err
		}
		return out.(CreditNote), nil
	}
	cn, err := refund(100_000, "TRX-RFD-1", false)
	if err != nil || cn.Number != "OWL-BD-CN-2026-000001" || cn.TaxMinor != 13_043 || cn.NetMinor != 86_957 || cn.Tax.Form != "Mushak-6.7" ||
		cn.Tax.OriginalNumber != inv.Number || cn.Tax.TaxEffectMinor != -13_043 || cn.Tax.Code != "VAT15" {
		t.Fatalf("credit note %+v %v", cn, err)
	}
	// ADR-0028: the credit note's seller is the invoice's (Lumetrix, the public issuer line); no agent unless one is set
	if cn.Tax.Issuer.Name != "Lumetrix · Owletly team" || cn.Tax.Issuer.LegalName != "Lumetrix" || cn.Tax.Issuer.Country != "BD" || cn.Tax.CollectionAgent != nil {
		t.Fatalf("credit note seller %+v agent %+v", cn.Tax.Issuer, cn.Tax.CollectionAgent)
	}
	if _, err := refund(100_000, "TRX-RFD-1", false); apperr.From(err).Code != "refund_already_recorded" {
		t.Fatalf("duplicate reference: %v", err)
	}
	if _, err := refund(400_000, "TRX-RFD-2", false); apperr.From(err).Code != "refund_exceeds_paid" {
		t.Fatalf("over-refund: %v", err)
	}
	last, err := refund(399_000, "TRX-RFD-3", false)
	if err != nil || last.Number != "OWL-BD-CN-2026-000002" || last.TaxMinor != 65_087-13_043 {
		t.Fatalf("last refund %+v %v", last, err)
	}
	got := testkit.JSON[Invoice](t, h.do("GET", "/v1/billing/invoices/"+inv.ID.String(), h.token(tid), nil))
	if got.RefundedMinor != 499_000 || len(got.CreditNotes) != 2 {
		t.Fatalf("invoice refunds %+v", got)
	}
	if ev := h.events(tid); count(ev, EventCreditNoteIssued) != 2 {
		t.Fatalf("events %v", ev)
	}
	// the bKash window: a refund 61 days after the payment must be off-platform
	other := h.tenant("BD", "BDT")
	h.activate(other, "closer")
	oinv := h.invoices(other)[0]
	inv = oinv
	tid = other
	h.env.Clock.Set(h.env.Clock.Now().Add(61 * 24 * time.Hour))
	if _, err := refund(10_000, "TRX-LATE", false); apperr.From(err).Code != "refund_window_passed" {
		t.Fatalf("late refund: %v", err)
	}
	if cn, err := refund(10_000, "BANK-REF-77", true); err != nil || !cn.Tax.OffPlatform {
		t.Fatalf("off-platform refund %+v %v", cn, err)
	}
	// partial refunds are limited per payment; the recipient is required above the threshold
	h.setSettings(map[string]any{"bkash": map[string]any{"max_partial_refunds": 1}, "tax": map[string]any{"rules": map[string]any{
		"BD": map[string]any{"credit_note_recipient_threshold_minor": 100}}}})
	third := h.tenant("BD", "BDT")
	h.activate(third, "closer")
	inv, tid = h.invoices(third)[0], third
	cn, err = refund(10_000, "TRX-P-1", false)
	if err != nil || !cn.Tax.RecipientNeeded || len(cn.Tax.Warnings) == 0 {
		t.Fatalf("recipient %+v %v", cn, err)
	}
	if _, err := refund(10_000, "TRX-P-2", false); apperr.From(err).Code != "refund_limit_reached" {
		t.Fatalf("limit: %v", err)
	}
	// only paid invoices are refunded
	fourth := h.tenant("BD", "BDT")
	_, open := h.checkoutInvoice(fourth, "closer", nil)
	in, _ := json.Marshal(RefundInput{InvoiceID: open.ID, AmountMinor: 1, Reference: "x-1-2", Reason: "nope"})
	if _, err := h.mod.RunAction(h.ctx, actionCall(ActionRecordRefund, &fourth, string(in))); apperr.From(err).Code != "invoice_not_paid" {
		t.Fatalf("open invoice refund: %v", err)
	}
}

// The FX table: operator-entered, validated, audited with before / after, listed; the revenue total uses it.
func TestFXRateActions(t *testing.T) {
	h := newHarness(t)
	h.pinLegacyTaxDefaults() // this test's arithmetic predates the 2026-12-07 defaults (VAT5, tax-inclusive USD, AUD total)
	set := func(in string) (any, error) { return h.mod.RunAction(h.ctx, actionCall(ActionSetFXRate, nil, in)) }
	out, err := set(`{"from_currency":"bdt","to_currency":"USD","rate":"0.00817","as_of":"2026-12-01","source":"Bangladesh Bank reference rate"}`)
	if err != nil {
		t.Fatal(err)
	}
	if r := out.(FXRate); r.FromCurrency != "BDT" || r.Rate != "0.00817" || r.AsOf != "2026-12-01" {
		t.Fatalf("rate %+v", r)
	}
	if _, err := set(`{"from_currency":"BDT","to_currency":"USD","rate":"0.0082","as_of":"2026-12-01","source":"correction: BB 1 Dec"}`); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"from_currency":"BDT","to_currency":"BDT","rate":"1","as_of":"2026-12-01","source":"xx"}`,
		`{"from_currency":"BDT","to_currency":"USD","rate":"0","as_of":"2026-12-01","source":"xx"}`,
		`{"from_currency":"BDT","to_currency":"USD","rate":"0.1","as_of":"1 Dec","source":"xx"}`,
		`{"from_currency":"BDT","to_currency":"USD","rate":"0.1","as_of":"2026-12-01","source":""}`,
	} {
		if _, err := set(bad); apperr.From(err).Kind != apperr.KindInvalid {
			t.Errorf("%s: %v", bad, err)
		}
	}
	list, err := h.mod.RunAction(h.ctx, actionCall(ActionListFXRates, nil, `{"currency":"USD"}`))
	if err != nil {
		t.Fatal(err)
	}
	rates := list.(map[string]any)["data"].([]FXRate)
	if len(rates) != 1 || rates[0].Rate != "0.0082" || rates[0].Source != "correction: BB 1 Dec" {
		t.Fatalf("list %+v", rates)
	}
	var n int
	_ = h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.audit_log WHERE action='billing.fx_rate.set' AND before IS NOT NULL`).Scan(&n)
	})
	if n != 1 {
		t.Fatalf("audited corrections: %d", n)
	}
	// the report uses the latest rate on or before its end date
	if _, err := set(`{"from_currency":"BDT","to_currency":"USD","rate":"0.0082","as_of":"2026-11-17","source":"BB 17 Nov"}`); err != nil {
		t.Fatal(err)
	}
	h.activate(h.env.Tenant, "growth")
	b, _ := ports.Get[contracts.Billing](h.env.Deps.Ports)
	now := h.env.Clock.Now()
	rep, err := b.Revenue(h.ctx, contracts.RevenueQuery{From: now.AddDate(0, 0, -1), To: now.AddDate(0, 0, 1)})
	if err != nil || !rep.Total.Complete || rep.Total.Currency != "USD" || len(rep.Total.Rates) != 1 || rep.Total.Rates[0].AsOf != "2026-11-17" ||
		rep.Total.CollectedMinor != 4092 { // Tk 4,990 × 0.0082 = $40.918 → $40.92
		t.Fatalf("revenue total %+v %v", rep.Total, err)
	}
	if _, err := b.Revenue(h.ctx, contracts.RevenueQuery{From: now, To: now}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("empty period: %v", err)
	}
}

// The settings store refuses a rule that would apply another country's code (operators cannot apply AU GST to
// BD invoices through ops).
func TestSettingsRefuseForeignTaxCodes(t *testing.T) {
	h := newHarness(t)
	cur, err := h.env.Deps.Settings.Get(h.ctx, nil, ModuleID)
	if err != nil {
		t.Fatal(err)
	}
	cur["tax"] = map[string]any{"rules": map[string]any{"BD": map[string]any{"domestic_code": "GST10"}}}
	if _, err := h.env.Deps.Settings.Set(h.ctx, nil, ModuleID, cur, "test"); err == nil {
		t.Fatal("GST10 accepted for the BD issuer")
	}
	cur["tax"] = map[string]any{"rules": map[string]any{"BD": map[string]any{"domestic_code": "VAT5"}}}
	if _, err := h.env.Deps.Settings.Set(h.ctx, nil, ModuleID, cur, "test"); err != nil {
		t.Fatalf("VAT5 is a BD code: %v", err)
	}
	if c := h.cfg(); c.Tax.Rules["BD"].DomesticCode != "VAT5" || c.Tax.Rules["AU"].DomesticCode != "GST10" {
		t.Fatalf("rules %+v", c.Tax.Rules)
	}
	_, inv := h.checkoutInvoice(h.env.Tenant, "closer", nil)
	if inv.Tax.Code != "VAT5" || inv.TaxMinor != 7095 { // 1,490 × 5 / 105 = 70.952 → 70.95
		t.Fatalf("VAT5 invoice %+v", inv.Tax)
	}
}

func mustRegistry() *taxpack.Registry { return taxpack.Builtin() }
