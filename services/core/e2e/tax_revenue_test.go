package e2e

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

// TestTaxAndRevenue (founders' request 2026-12-02): tax per market, country-locked; Owletly's own revenue shown in
// total and categorised by holder account; Bangladesh paying Owletly by bKash or Nagad.
//
//	bd_books_codes_are_bd_only   the demo (BD) workspace's books hold BD VAT codes only; an AU GST code → 422 tax_country_locked
//	bd_invoice_vat_mushak        a BD workspace buys a plan by bKash: the invoice carries the configured BD VAT rule
//	                             (code, rate, inclusive basis), the issuer's BIN and the Mushak-6.3 title, and says it
//	                             is not adviser-verified (legal care: never presented as settled)
//	bd_invoice_paid_by_nagad     another BD workspace pays its invoice by Nagad: Owletly's Nagad settlement account, same issuer and VAT
//	au_workspace_gst_only        a workspace signed up in Australia: GST codes only (BD VAT → 422), neither bKash nor
//	                             Nagad anywhere, and its card invoice from the Stripe rail (Lumetrix) carries GST 10 %
//	ops_revenue_by_holder_account the operator's revenue report over exactly the window of this test reconciles with
//	                             those three invoices — per settlement account (bKash, Nagad, Stripe; every one held by
//	                             Lumetrix, ADR-0028), per holder (Lumetrix: one row per currency, BDT = bKash + Nagad,
//	                             AUD = Stripe), per currency, tax per regime — its reporting-currency total uses the FX
//	                             table, CSV downloads agree, and ?holder=patihash is a 400 (D-1675)
//
// The issuer registration ids are test values set in billing's global settings for the duration of the test (and
// restored): the invoices issued meanwhile print them. Expected tax is derived from the configuration the stack
// reports (billing's tax rules and price basis, the books tax regime), never hard-coded as a legal fact.
func TestTaxAndRevenue(t *testing.T) {
	e := E2E(t)
	start := time.Now().UTC().Add(-2 * time.Second).Truncate(time.Second)
	bin, abn := "E2E-BIN-"+strings.ToUpper(e.RunID), "E2E-ABN-"+strings.ToUpper(e.RunID)
	e.OpsGlobalSettings(t, "billing", map[string]any{
		"issuer_bd":   map[string]any{"registration_id": bin},
		"issuer_intl": map[string]any{"registration_id": abn},
	})
	cfg := e.EffectiveSettings(t, "billing", "")
	bdCode, auCode := cfg.Get("tax.rules.BD.domestic_code").Str(), cfg.Get("tax.rules.AU.domestic_code").Str()
	bdIncl, audIncl := cfg.Get("tax.price_basis.BDT").Str() == "inclusive", cfg.Get("tax.price_basis.AUD").Str() == "inclusive"
	if bdCode == "" || auCode == "" || !cfg.Get("issuer_bd.tax_registered").Bool() || !cfg.Get("issuer_intl.tax_registered").Bool() {
		t.Fatalf("billing tax settings: BD rule %q, AU rule %q, issuers registered %v/%v — the scenario needs both issuers registered with a rule",
			bdCode, auCode, cfg.Get("issuer_bd.tax_registered").Bool(), cfg.Get("issuer_intl.tax_registered").Bool())
	}
	if cfg.Get("issuer_bd.registration_id").Str() != bin {
		t.Fatalf("the issuer BIN was not applied: %s", cfg.Get("issuer_bd"))
	}
	const reporting = "USD"
	e.EnsureFXRate(t, "BDT", reporting, "0.0082")
	e.EnsureFXRate(t, "AUD", reporting, "0.65")

	var bk, ng, st J // the paid invoices of the three workspaces

	t.Run("bd_books_codes_are_bd_only", func(t *testing.T) {
		e.verifyBooksCodesLocked(t, e.Owner, "BD", "BD_VAT", "GST10", bdCode)
	})

	t.Run("bd_invoice_vat_mushak", func(t *testing.T) {
		w := e.NewWorkspace(t, "BD", "BD Tax")
		e.verifyBooksCodesLocked(t, w.Owner, "BD", "BD_VAT", "GST10", bdCode)
		rate := regimeRate(t, w, bdCode)
		s := e.Subscription(t, w.Owner)
		Eq(t, s, "BD rail", s.J.Get("rail").Str(), "bkash")
		var offered []string
		for _, p := range s.J.Get("pay_providers").Arr() {
			if p.Get("usable").Bool() {
				offered = append(offered, p.Get("name").Str())
			}
			// operators see the holder in the revenue reports; the merchant only the public issuer (B-01, review 2026-12-08)
			Check(t, s, !p.Get("holder").Exists() && p.Get("holder_entity").Str() != "", "BD pay provider %s: internal holder shown or no issuer: %s", p.Get("name").Str(), p)
		}
		Check(t, s, !strings.Contains(strings.ToLower(string(s.Body)), "patihash"), "the subscription names patiHash to the merchant")
		Eq(t, s, "a Bangladeshi workspace pays Owletly by bKash or Nagad", strings.Join(offered, ","), "bkash,nagad")
		Soft(t, s, strings.Contains(s.J.Get("collection_notice").String(), "Nagad"), "the collection notice should name both wallets: %s", s.J.Get("collection_notice"))
		price := planPrice(t, w, "closer", "BDT")

		inv := e.BuyPlanBD(t, w, "closer", "bkash")
		bk = inv.J
		e.verifyTaxInvoice(t, inv, taxInvoiceWant{currency: "BDT", amount: price, code: bdCode, rateBps: rate, inclusive: bdIncl,
			status: "computed", regime: "BD_VAT", country: "BD", title: "Tax Invoice", form: "Mushak-6.3", idLabel: "BIN", id: bin,
			numberPrefix: fmt.Sprintf("OWL-BD-%d-", fiscalYear(time.Now(), "Asia/Dhaka", 7)), account: "bkash"})
		Check(t, inv, inv.J.Get("tax.title_local").Str() != "", "the Mushak-6.3 title has no Bangla form")
		Check(t, inv, len(inv.J.Get("tax.required_fields").Arr()) > 0, "the invoice does not list the regime's required fields")
		Eq(t, inv, "no VAT withheld at source (not declared)", inv.J.Get("vds_withheld_minor").Int(), 0)
	})

	t.Run("bd_invoice_paid_by_nagad", func(t *testing.T) {
		w := e.NewWorkspace(t, "BD", "BD Nagad")
		rate := regimeRate(t, w, bdCode)
		price := planPrice(t, w, "closer", "BDT")
		inv := e.BuyPlanBD(t, w, "closer", "nagad")
		ng = inv.J
		e.verifyTaxInvoice(t, inv, taxInvoiceWant{currency: "BDT", amount: price, code: bdCode, rateBps: rate, inclusive: bdIncl,
			status: "computed", regime: "BD_VAT", country: "BD", title: "Tax Invoice", form: "Mushak-6.3", idLabel: "BIN", id: bin,
			numberPrefix: fmt.Sprintf("OWL-BD-%d-", fiscalYear(time.Now(), "Asia/Dhaka", 7)), account: "nagad"})
		Eq(t, inv, "the Nagad invoice's collecting provider", inv.J.Get("provider").Str(), "nagad")
		Eq(t, inv, "same issuer as bKash (Lumetrix)", inv.J.Get("legal_issuer.name").Str(), cfg.Get("issuer_bd.name").Str())
	})

	t.Run("au_workspace_gst_only", func(t *testing.T) {
		w := e.NewWorkspace(t, "AU", "AU Tax")
		e.verifyBooksCodesLocked(t, w.Owner, "AU", "AU_GST", "VAT15", auCode)
		rate := regimeRate(t, w, auCode)

		// neither Bangladeshi wallet, anywhere
		provs, pr := e.Providers(t, w.Owner)
		for _, name := range []string{"bkash"} {
			Check(t, pr, !provs[name].Get("available").Bool() && !provs[name].Get("enabled").Bool(), "an AU workspace is offered %s: %s", name, provs[name])
			Eq(t, pr, name+" outside Bangladesh", provs[name].Get("reason").Str(), "not_in_country_pack")
		}
		_, nagadListed := provs["nagad"] // Nagad is no shopper rail anywhere (Owletly's subscriptions only, 2026-12-07)
		Check(t, pr, !nagadListed, "Nagad is listed to an AU workspace: %s", provs["nagad"])
		w.Owner.Post(t, "/v1/payments/providers/nagad/enable", nil).Expect(t, 404)
		s := e.Subscription(t, w.Owner)
		Eq(t, s, "INTL rail", s.J.Get("rail").Str(), "stripe")
		var names []string
		for _, p := range s.J.Get("pay_providers").Arr() {
			names = append(names, p.Get("name").Str())
		}
		Eq(t, s, "an AU workspace pays Owletly by card only", strings.Join(names, ","), "stripe")
		w.Owner.Post(t, "/v1/billing/subscription/checkout", map[string]any{"plan_code": "closer", "provider": "nagad"}).Expect(t, 400, 422)

		// a card subscription on the Stripe rail: the mirrored invoice carries GST
		e.OpsAction(t, "billing", "billing.set_plan", w.ID, map[string]any{"plan_code": "free", "reason": "e2e: trial over"})
		e.WaitSubscription(t, w.Owner, "the free plan", func(j J) bool { return j.Get("plan").Str() == "free" })
		price := planPrice(t, w, "closer", "AUD")
		co := w.Owner.Post(t, "/v1/billing/subscription/checkout", map[string]any{"plan_code": "closer"}).Expect(t, 200)
		sim := SimToken(t, co, co.J.Get("next_action.url").Str())
		sp := e.SimPage(t, sim)
		Eq(t, sp, "Stripe subscription page", sp.J.Get("kind").Str(), "subscription")
		e.SimComplete(t, sim, "approve")
		e.WaitSubscription(t, w.Owner, "active on closer by card", func(j J) bool { return j.Get("status").Str() == "active" && j.Get("plan").Str() == "closer" })
		list := e.Eventually(t, "the Stripe invoice to be mirrored as paid", func() (*Res, bool) {
			r := w.Owner.Get(t, "/v1/billing/invoices")
			_, ok := r.J.Get("data").Find(func(x J) bool { return x.Get("kind").Str() == "provider" && x.Get("status").Str() == "paid" })
			return r, r.Status == 200 && ok
		})
		pi, _ := list.J.Get("data").Find(func(x J) bool { return x.Get("kind").Str() == "provider" && x.Get("status").Str() == "paid" })
		inv := w.Owner.Get(t, "/v1/billing/invoices/"+pi.Get("id").Str()).Expect(t, 200)
		st = inv.J
		amount := price
		if !audIncl {
			_, tax := ExpectedTax(price, rate, false)
			amount = price + tax
		}
		e.verifyTaxInvoice(t, inv, taxInvoiceWant{currency: "AUD", amount: amount, code: auCode, rateBps: rate, inclusive: audIncl,
			status: "provider", regime: "AU_GST", country: "AU", title: "Tax invoice", idLabel: "ABN", id: abn,
			numberPrefix: fmt.Sprintf("OWL-INT-%d-", fiscalYear(time.Now(), "Australia/Sydney", 1)), account: "stripe"})
		Eq(t, inv, "Stripe rail invoice", inv.J.Get("rail").Str(), "stripe")
	})

	t.Run("ops_revenue_by_holder_account", func(t *testing.T) {
		if !bk.Exists() || !ng.Exists() || !st.Exists() {
			t.Skip("an invoice scenario failed: nothing to reconcile")
		}
		end := time.Now().UTC().Add(time.Minute).Truncate(time.Second)
		window := "from=" + url.QueryEscape(start.Format(time.RFC3339)) + "&to=" + url.QueryEscape(end.Format(time.RFC3339)) + "&reporting_currency=" + reporting
		rep := e.Ops.Get(t, "/ops/v1/billing/revenue?"+window).Expect(t, 200)
		Check(t, rep, rep.J.Get("reconciliation.balanced").Bool(), "the report's levels do not reconcile: %s", rep.J.Get("reconciliation"))
		e.Accountant.Get(t, "/ops/v1/billing/revenue?"+window).Expect(t, 401, 403) // platform administrators only

		inv := func(j J) revFigures {
			return revFigures{invoices: 1, invoiced: j.Get("amount_minor").Int(), net: j.Get("net_minor").Int(), tax: j.Get("tax_minor").Int()}
		}
		want := map[string]revFigures{"bkash": inv(bk), "nagad": inv(ng), "stripe": inv(st)}
		holderOf := map[string]string{"bkash": "lumetrix", "nagad": "lumetrix", "stripe": "lumetrix"} // one holder (ADR-0028)
		curOf := map[string]string{"bkash": "BDT", "nagad": "BDT", "stripe": "AUD"}

		// settlement accounts: exactly the three invoices of this test
		accts := rep.J.Get("by_account").Arr()
		Eq(t, rep, "settlement accounts with revenue in the window", len(accts), 3)
		for _, a := range accts {
			acct := a.Get("account").Str()
			w, ok := want[acct]
			Check(t, rep, ok, "unexpected settlement account %q in the window: %s", acct, a)
			Eq(t, rep, acct+": holder", a.Get("holder").Str(), holderOf[acct])
			Eq(t, rep, acct+": currency", a.Get("currency").Str(), curOf[acct])
			Check(t, rep, a.Get("account_label").Str() != "" && a.Get("holder_entity").Str() != "", "%s: no account label / holder entity", acct)
			w.check(t, rep, "account "+acct, a)
		}
		// the one holder, Lumetrix, one row per currency: BDT = bKash + Nagad (the Bangladesh rail), AUD = Stripe
		bdt := want["bkash"].plus(want["nagad"])
		holders := rep.J.Get("by_holder").Arr()
		Eq(t, rep, "holder rows in the window (Lumetrix × currency)", len(holders), 2)
		for _, h := range holders {
			Eq(t, rep, "holder", h.Get("holder").Str(), "lumetrix")
			Check(t, rep, !strings.Contains(strings.ToLower(h.Get("holder_entity").Str()), "patihash"), "holder entity names patiHash: %s", h)
			switch h.Get("currency").Str() {
			case "BDT":
				bdt.check(t, rep, "holder lumetrix, BDT (bKash + Nagad)", h)
			case "AUD":
				want["stripe"].check(t, rep, "holder lumetrix, AUD (Stripe)", h)
			default:
				t.Fatalf("unexpected holder row %s", h)
			}
		}
		for _, c := range rep.J.Get("by_currency").Arr() {
			switch c.Get("currency").Str() {
			case "BDT":
				bdt.check(t, rep, "currency BDT", c)
			case "AUD":
				want["stripe"].check(t, rep, "currency AUD", c)
			default:
				t.Fatalf("unexpected currency %s", c)
			}
		}
		// detail rows (account × currency × plan × month) add up to the accounts
		sum := map[string]revFigures{}
		for _, r := range rep.J.Get("rows").Arr() {
			Eq(t, rep, "detail row plan", r.Get("plan").Str(), "closer")
			sum[r.Get("account").Str()] = sum[r.Get("account").Str()].plus(figuresOf(r))
		}
		for acct, w := range want {
			Eq(t, rep, "detail rows of "+acct, sum[acct], w)
		}
		// tax per regime (both Lumetrix's), never netted across regimes
		taxes := map[string]int64{}
		for _, x := range rep.J.Get("tax_by_regime").Arr() {
			taxes[x.Get("holder").Str()+"/"+x.Get("regime").Str()+"/"+x.Get("currency").Str()] += x.Get("tax_collected_minor").Int()
		}
		Eq(t, rep, "Lumetrix BD VAT collected", taxes["lumetrix/BD_VAT/BDT"], bdt.tax)
		Eq(t, rep, "Lumetrix AU GST collected", taxes["lumetrix/AU_GST/AUD"], want["stripe"].tax)

		// the reporting-currency total uses the FX table, per account, then holders, then the total — exactly
		tot := rep.J.Get("total")
		Eq(t, rep, "reporting currency", tot.Get("currency").Str(), reporting)
		Check(t, rep, tot.Get("complete").Bool(), "the total is incomplete (missing %s)", tot.Get("missing_currencies"))
		Check(t, rep, strings.Contains(strings.ToLower(tot.Get("label").Str()), "management"), "the total is not labelled a management view: %q", tot.Get("label").Str())
		table := e.FXRates(t)
		rateOf := map[string]string{}
		for _, r := range tot.Get("rates").Arr() {
			Eq(t, rep, "rate target", r.Get("to").Str(), reporting)
			rateOf[r.Get("from").Str()] = r.Get("rate").Str()
			Check(t, rep, fxTableHas(table, r, end), "rate %s is not the FX table's newest rate on or before %s: %v", r, end.Format(time.DateOnly), table)
		}
		Check(t, rep, rateOf["BDT"] != "" && rateOf["AUD"] != "", "rates used: %s", tot.Get("rates"))
		conv := func(acct string, minor int64) int64 {
			return Convert(minor, rateOf[curOf[acct]], curOf[acct], reporting)
		}
		convHolder := map[string]revFigures{}
		for _, a := range tot.Get("by_account").Arr() {
			acct := a.Get("account").Str()
			w := want[acct]
			c := revFigures{invoices: w.invoices, invoiced: conv(acct, w.invoiced), net: conv(acct, w.net), tax: conv(acct, w.tax)}
			c.check(t, rep, "converted account "+acct, a)
			convHolder[a.Get("holder").Str()] = convHolder[a.Get("holder").Str()].plus(c)
		}
		Eq(t, rep, "converted accounts", len(tot.Get("by_account").Arr()), 3)
		var all revFigures
		for _, h := range tot.Get("by_holder").Arr() {
			convHolder[h.Get("holder").Str()].check(t, rep, "converted holder "+h.Get("holder").Str(), h)
			all = all.plus(convHolder[h.Get("holder").Str()])
		}
		all.check(t, rep, "reporting total", tot)

		// filters: the one holder (every account), the removed holder (a 400, D-1675), one settlement account
		lu := e.Ops.Get(t, "/ops/v1/billing/revenue?"+window+"&holder=lumetrix").Expect(t, 200)
		Eq(t, lu, "holder filter: accounts", len(lu.J.Get("by_account").Arr()), 3)
		Eq(t, lu, "holder filter: holder rows", len(lu.J.Get("by_holder").Arr()), 2)
		e.Ops.Get(t, "/ops/v1/billing/revenue?"+window+"&holder=patihash").Problem(t, 400, "validation_failed")
		na := e.Ops.Get(t, "/ops/v1/billing/revenue?"+window+"&account=nagad").Expect(t, 200)
		Eq(t, na, "account filter: one account", len(na.J.Get("by_account").Arr()), 1)
		Eq(t, na, "account filter: the Nagad account", na.J.Get("by_account.0.account").Str(), "nagad")
		Eq(t, na, "account filter: one holder row", len(na.J.Get("by_holder").Arr()), 1)
		want["nagad"].check(t, na, "account filter: Nagad (Lumetrix, BDT)", na.J.Get("by_holder.0"))

		// CSV download: every level, the same figures
		csvRes := e.Ops.Get(t, "/ops/v1/billing/revenue?"+window+"&format=csv", Header("Accept", "text/csv")).Expect(t, 200)
		rows := CSVRows(t, csvRes)
		find := func(rowType string, kv ...string) map[string]string { // kv: column, value pairs the row must match
			for _, r := range rows {
				ok := r["row_type"] == rowType
				for i := 0; i+1 < len(kv); i += 2 {
					ok = ok && r[kv[i]] == kv[i+1]
				}
				if ok {
					return r
				}
			}
			t.Fatalf("CSV has no %s row with %v\n%s", rowType, kv, clip(csvRes.Body))
			return nil
		}
		for acct, w := range want {
			r := find("account_total", "account", acct)
			Eq(t, csvRes, "CSV "+acct+" holder", r["holder"], holderOf[acct])
			Eq(t, csvRes, "CSV "+acct+" invoiced", r["invoiced"], Decimal(w.invoiced))
			Eq(t, csvRes, "CSV "+acct+" tax", r["invoiced_tax"], Decimal(w.tax))
		}
		Eq(t, csvRes, "CSV Lumetrix BDT total", find("holder_total", "holder", "lumetrix", "currency", "BDT")["invoiced"], Decimal(bdt.invoiced))
		Eq(t, csvRes, "CSV Lumetrix AUD total", find("holder_total", "holder", "lumetrix", "currency", "AUD")["invoiced"], Decimal(want["stripe"].invoiced))
		Eq(t, csvRes, "CSV reporting total", find("reporting_total")["invoiced"], Decimal(all.invoiced))
		Check(t, csvRes, len(find("fx_rate")["fx_rate"]) > 0, "CSV lists no FX rate")
		find("reconciliation")

		// the tax summary (filing support) agrees, per regime × code (one holder); the removed holder is a 400 there too
		tsPath := "/ops/v1/billing/tax-summary?from=" + url.QueryEscape(start.Format(time.RFC3339)) + "&to=" + url.QueryEscape(end.Format(time.RFC3339))
		ts := e.Ops.Get(t, tsPath).Expect(t, 200)
		tax := map[string]int64{}
		for _, r := range ts.J.Get("rows").Arr() {
			Check(t, ts, !r.Get("verified_by_adviser").Bool(), "a tax row claims adviser verification: %s", r)
			Eq(t, ts, "tax row holder", r.Get("holder").Str(), "lumetrix")
			tax[r.Get("regime").Str()+"/"+r.Get("code").Str()] += r.Get("tax_minor").Int()
		}
		Eq(t, ts, "tax summary: BD VAT "+bdCode, tax["BD_VAT/"+bdCode], bdt.tax)
		Eq(t, ts, "tax summary: AU GST "+auCode, tax["AU_GST/"+auCode], want["stripe"].tax)
		e.Ops.Get(t, tsPath+"&holder=patihash").Problem(t, 400, "validation_failed")
		tsv := e.Ops.Get(t, tsPath+"&format=csv").Expect(t, 200)
		Check(t, tsv, len(CSVRows(t, tsv)) >= 2, "tax summary CSV without rows")
	})
}

// verifyBooksCodesLocked: a workspace's books tax codes are its own country's only, the regime is its country's, and a
// code of another country cannot be created (422 tax_country_locked).
func (e *Env) verifyBooksCodesLocked(t *testing.T, c *Client, country, regime, foreignCode, mustHave string) {
	t.Helper()
	tr := c.Get(t, "/v1/books/tax-regime").Expect(t, 200)
	Eq(t, tr, "tax regime country", tr.J.Get("country").Str(), country)
	Eq(t, tr, "tax regime", tr.J.Get("regime.code").Str(), regime)
	Check(t, tr, tr.J.Get("configured").Bool(), "the %s regime is not configured", regime)
	// the code invoices use cites its source (legal care); research gaps in other codes are logged, not invented. A
	// statutory reference (source_ref) cites as well as a URL (BUG-0562; taxpack's TestEveryRateCitesASourceOrIsMarkedUnresearched)
	var uncited []string
	for _, r := range tr.J.Get("regime.rates").Arr() {
		if r.Get("source_url").Str() == "" && r.Get("source_ref").Str() == "" {
			uncited = append(uncited, r.Get("code").Str())
		}
		if r.Get("code").Str() == mustHave {
			Check(t, tr, r.Get("source_url").Str() != "", "regime rate %s cites no source", mustHave)
			Check(t, tr, !r.Get("verified_by_adviser").Bool(), "regime rate %s claims adviser verification", mustHave)
		}
	}
	if len(uncited) > 0 {
		t.Logf("%s codes without a cited source (research gap, not a test failure): %v", regime, uncited)
	}
	taxes := c.Get(t, "/v1/books/taxes?limit=200").Expect(t, 200)
	codes := map[string]bool{}
	for _, x := range taxes.J.Get("data").Arr() {
		if x.Get("archived_at").Exists() {
			continue
		}
		Eq(t, taxes, "books tax code "+x.Get("code").Str()+" country", x.Get("country").Str(), country)
		codes[x.Get("code").Str()] = true
	}
	Check(t, taxes, codes[mustHave], "the %s workspace's books lack %s: %v", country, mustHave, codes)
	Check(t, taxes, !codes[foreignCode], "the %s workspace's books hold the foreign code %s", country, foreignCode)
	c.Post(t, "/v1/books/taxes", map[string]any{"code": foreignCode, "scope": "sales"}).Problem(t, 422, "tax_country_locked")
}

// regimeRate is the rate of a sales code in the workspace's effective regime (built-in data plus operator overrides).
func regimeRate(t *testing.T, w *Workspace, code string) int64 {
	t.Helper()
	tr := w.Owner.Get(t, "/v1/books/tax-regime").Expect(t, 200)
	r, ok := tr.J.Get("regime.rates").Find(func(x J) bool { return x.Get("code").Str() == code })
	Check(t, tr, ok, "the regime has no code %s", code)
	return r.Get("rate_bps").Int()
}

// planPrice is a plan's price for the workspace (its billing currency).
func planPrice(t *testing.T, w *Workspace, code, currency string) int64 {
	t.Helper()
	plans := w.Owner.Get(t, "/v1/billing/plans").Expect(t, 200)
	p, ok := plans.J.Get("data").Find(func(x J) bool { return x.Get("code").Str() == code })
	Check(t, plans, ok, "no %s plan", code)
	Eq(t, plans, "plan currency", p.Get("amount.currency").Str(), currency)
	return p.Get("amount.minor").Int()
}

// fiscalYear is the year an invoice number carries: the year the fiscal year containing now started, in tz.
func fiscalYear(now time.Time, tz string, startMonth int) int {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	l := now.In(loc)
	if int(l.Month()) < startMonth {
		return l.Year() - 1
	}
	return l.Year()
}

type taxInvoiceWant struct {
	currency, code, status, regime, country, title, form, idLabel, id, numberPrefix, account string
	amount, rateBps                                                                          int64
	inclusive                                                                                bool
}

// verifyTaxInvoice checks a paid Owletly invoice's tax: the configured code and rate, amounts per the tax engine's
// rule, the issuer's registration id, the document title — and that it is not presented as adviser-verified.
func (e *Env) verifyTaxInvoice(t *testing.T, inv *Res, w taxInvoiceWant) {
	t.Helper()
	j := inv.J
	Eq(t, inv, "invoice status", j.Get("status").Str(), "paid")
	Check(t, inv, strings.HasPrefix(j.Get("number").Str(), w.numberPrefix), "invoice number %q, want prefix %s", j.Get("number").Str(), w.numberPrefix)
	Eq(t, inv, "invoice currency", j.Get("currency").Str(), w.currency)
	Eq(t, inv, "invoice amount", j.Get("amount_minor").Int(), w.amount)
	Eq(t, inv, "settlement account", j.Get("account").Str(), w.account)
	Eq(t, inv, "tax status", j.Get("tax_status").Str(), w.status)
	tax := j.Get("tax")
	Eq(t, inv, "tax regime (the issuer's)", tax.Get("regime").Str(), w.regime)
	Eq(t, inv, "tax country (the issuer's)", tax.Get("country").Str(), w.country)
	Eq(t, inv, "tax code (the configured rule)", tax.Get("code").Str(), w.code)
	Eq(t, inv, "tax rate (the regime's rate of that code)", tax.Get("rate_bps").Int(), w.rateBps)
	Eq(t, inv, "price basis", tax.Get("inclusive").Bool(), w.inclusive)
	base := w.amount
	if !w.inclusive {
		base = j.Get("net_minor").Int()
	}
	net, want := ExpectedTax(base, w.rateBps, w.inclusive)
	Eq(t, inv, "tax amount (half up)", j.Get("tax_minor").Int(), want)
	Eq(t, inv, "net amount", j.Get("net_minor").Int(), net)
	Eq(t, inv, "net + tax == total", j.Get("net_minor").Int()+j.Get("tax_minor").Int(), j.Get("amount_minor").Int())
	Eq(t, inv, "document title", tax.Get("title").Str(), w.title)
	Check(t, inv, tax.Get("tax_invoice").Bool(), "a registered issuer's invoice is not a tax invoice")
	if w.form != "" {
		Eq(t, inv, "document form", tax.Get("form").Str(), w.form)
	}
	Eq(t, inv, "issuer registration label", tax.Get("issuer.id_label").Str(), w.idLabel)
	Eq(t, inv, "issuer registration id", tax.Get("issuer.id").Str(), w.id)
	Eq(t, inv, "issuer country", tax.Get("issuer.country").Str(), w.country)
	Check(t, inv, strings.Contains(tax.Get("issuer.name").Str(), "Owletly team"), "the issuer %q is not presented as the Owletly team", tax.Get("issuer.name").Str())
	for _, x := range tax.Get("warnings").Arr() {
		Check(t, inv, !strings.Contains(x.Str(), "registration_id"), "the issuer's registration id is reported missing: %s", x.Str())
	}
	// legal care: research, not advice — never presented as adviser-verified, and the rate cites its source
	Check(t, inv, !tax.Get("verified_by_adviser").Bool(), "the invoice claims an adviser verified its tax")
	if w.status == "computed" {
		Check(t, inv, tax.Get("source_url").Str() != "", "the tax rate cites no source")
		l := j.Get("lines.0")
		Eq(t, inv, "line tax code", l.Get("tax_code").Str(), w.code)
		Eq(t, inv, "line tax", l.Get("tax_minor").Int(), want)
		Eq(t, inv, "line net + tax == gross", l.Get("net_minor").Int()+l.Get("tax_minor").Int(), l.Get("gross_minor").Int())
	}
}

// revFigures are the figures of a revenue group that one paid invoice per group determines.
type revFigures struct {
	invoices           int64
	invoiced, net, tax int64
}

func (a revFigures) plus(b revFigures) revFigures {
	return revFigures{invoices: a.invoices + b.invoices, invoiced: a.invoiced + b.invoiced, net: a.net + b.net, tax: a.tax + b.tax}
}

func figuresOf(j J) revFigures {
	return revFigures{invoices: j.Get("invoices").Int(), invoiced: j.Get("invoiced_minor").Int(), net: j.Get("invoiced_net_minor").Int(),
		tax: j.Get("invoiced_tax_minor").Int()}
}

// check: invoiced, its net and tax, every invoice paid (collected = invoiced, nothing outstanding), net revenue = net.
func (a revFigures) check(t *testing.T, r *Res, what string, j J) {
	t.Helper()
	Eq(t, r, what+": invoices", j.Get("invoices").Int(), a.invoices)
	Eq(t, r, what+": paid invoices", j.Get("paid_invoices").Int(), a.invoices)
	Eq(t, r, what+": invoiced", j.Get("invoiced_minor").Int(), a.invoiced)
	Eq(t, r, what+": invoiced net", j.Get("invoiced_net_minor").Int(), a.net)
	Eq(t, r, what+": invoiced tax", j.Get("invoiced_tax_minor").Int(), a.tax)
	Eq(t, r, what+": collected", j.Get("collected_minor").Int(), a.invoiced)
	Eq(t, r, what+": tax collected", j.Get("tax_collected_minor").Int(), a.tax)
	Eq(t, r, what+": outstanding", j.Get("outstanding_minor").Int(), 0)
	Eq(t, r, what+": net revenue (excl. tax)", j.Get("net_revenue_minor").Int(), a.net)
}

// fxTableHas reports whether a rate the report used is the FX table's newest rate for the pair (direct, or the
// reverse pair inverted) dated on or before the report's end.
func fxTableHas(table []J, used J, end time.Time) bool {
	from, to, day := used.Get("from").Str(), used.Get("to").Str(), end.UTC().Format(time.DateOnly)
	var direct, reverse J
	for _, r := range table { // newest first
		if r.Get("as_of").Str() > day {
			continue
		}
		f, tt := r.Get("from_currency").Str(), r.Get("to_currency").Str()
		if f == from && tt == to && !direct.Exists() {
			direct = r
		}
		if f == to && tt == from && !reverse.Exists() {
			reverse = r
		}
	}
	if used.Get("inverted").Bool() {
		return reverse.Exists() && used.Get("as_of").Str() == reverse.Get("as_of").Str() &&
			(!direct.Exists() || reverse.Get("as_of").Str() > direct.Get("as_of").Str())
	}
	return direct.Exists() && used.Get("as_of").Str() == direct.Get("as_of").Str() && RatesEqual(used.Get("rate").Str(), direct.Get("rate").Str())
}
