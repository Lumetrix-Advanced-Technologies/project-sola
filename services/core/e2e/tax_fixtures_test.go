package e2e

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// Helpers of the tax, revenue and Nagad scenarios (founders' request 2026-12-02): country-locked tax per market,
// Owletly's own revenue by settlement account and holder entity, Bangladesh offering bKash and Nagad. Everything here
// is read through documented surfaces (the merchant API, /ops/v1); nothing in it is a tax rule — expected values
// are derived from the configuration the stack reports (billing settings, the books tax regime, the FX table).

// ---------------------------------------------------------------------------------------------------------
// Operator settings (global layer) — restored when the test ends
// ---------------------------------------------------------------------------------------------------------

// OpsGlobalSettings merges patch into a module's GLOBAL settings layer through /ops/v1 and puts the previous layer
// back when the test ends (also when it fails): the layer is replaced by what it was, or removed when there was none.
func (e *Env) OpsGlobalSettings(t *testing.T, module string, patch map[string]any) *Res {
	t.Helper()
	path := "/ops/v1/modules/" + module + "/settings"
	before := e.Ops.Get(t, path).Expect(t, 200)
	prev := before.J.Get("global").Raw() // nil = no global layer (secrets come back masked: the server keeps them)
	var once sync.Once
	t.Cleanup(func() {
		once.Do(func() {
			reason := "e2e restore " + e.RunID
			var r *Res
			if m, ok := prev.(map[string]any); ok && len(m) > 0 {
				r = e.Ops.call(http.MethodPut, path, map[string]any{"values": m, "reason": reason}, nil)
			} else {
				r = e.Ops.call(http.MethodDelete, path+"?reason="+url.QueryEscape(reason), nil, nil)
			}
			if r.Status != 200 {
				t.Errorf("restore %s global settings: %s", module, r.Dump())
			}
		})
	})
	return e.Ops.Patch(t, path, map[string]any{"values": patch, "reason": "e2e " + e.RunID}).Expect(t, 200)
}

// EffectiveSettings reads a module's effective settings as the operator sees them (global scope, or a tenant's).
func (e *Env) EffectiveSettings(t *testing.T, module, tenantID string) J {
	t.Helper()
	path := "/ops/v1/modules/" + module + "/settings"
	if tenantID != "" {
		path += "?tenant_id=" + tenantID
	}
	return e.Ops.Get(t, path).Expect(t, 200).J.Get("effective")
}

// ---------------------------------------------------------------------------------------------------------
// Tax arithmetic (what the platform tax engine documents: integer minor units, half up)
// ---------------------------------------------------------------------------------------------------------

// ExpectedTax is the tax of one amount at bps: inclusive carves it out (amount × bps / (10000 + bps)), exclusive adds
// it (amount × bps / 10000), rounded half up — the documented rule of the tax engine (BD per line, AU per document;
// one line here).
func ExpectedTax(amountMinor int64, bps int64, inclusive bool) (net, tax int64) {
	den := int64(10000)
	if inclusive {
		den += bps
	}
	n := amountMinor * bps
	tax = n / den
	if (n%den)*2 >= den {
		tax++
	}
	if inclusive {
		return amountMinor - tax, tax
	}
	return amountMinor, tax
}

// ---------------------------------------------------------------------------------------------------------
// FX (billing's platform FX table) and conversion
// ---------------------------------------------------------------------------------------------------------

// FXRates lists billing's FX table through the ops action billing.list_fx_rates (newest first).
func (e *Env) FXRates(t *testing.T) []J {
	t.Helper()
	return e.OpsAction(t, "billing", "billing.list_fx_rates", "", map[string]any{"limit": 500}).J.Get("result.data").Arr()
}

// EnsureFXRate makes sure the FX table has a rate between from and to dated today or earlier: an existing rate (direct
// or reverse) is kept — the operator's figures are never overwritten; only when there is none is a clearly labelled
// test rate added for today (a fresh stack).
func (e *Env) EnsureFXRate(t *testing.T, from, to, testRate string) {
	t.Helper()
	today := time.Now().UTC().Format(time.DateOnly)
	for _, r := range e.FXRates(t) {
		pair := r.Get("from_currency").Str() + r.Get("to_currency").Str()
		if (pair == from+to || pair == to+from) && r.Get("as_of").Str() <= today {
			return
		}
	}
	e.OpsAction(t, "billing", "billing.set_fx_rate", "", map[string]any{"from_currency": from, "to_currency": to, "rate": testRate,
		"as_of": today, "source": "E2E test rate (not a market rate)", "note": "added by the E2E suite run " + e.RunID + " (no rate existed)"})
}

// Convert converts minor units of one currency into another at a decimal rate, half away from zero, honouring both
// currencies' exponents (the documented rule of billing's reporting total).
func Convert(minor int64, rate string, fromCur, toCur string) int64 {
	r, ok := new(big.Rat).SetString(rate)
	if !ok {
		panic("bad rate " + rate)
	}
	v := new(big.Rat).Mul(new(big.Rat).SetInt64(minor), r)
	if d := exponent(toCur) - exponent(fromCur); d > 0 {
		v.Mul(v, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(d)), nil)))
	} else if d < 0 {
		v.Quo(v, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-d)), nil)))
	}
	neg := v.Sign() < 0
	v.Abs(v)
	q, rem := new(big.Int).QuoRem(v.Num(), v.Denom(), new(big.Int))
	if new(big.Int).Mul(rem, big.NewInt(2)).Cmp(v.Denom()) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	return q.Int64()
}

func exponent(cur string) int {
	switch strings.ToUpper(cur) {
	case "JPY", "KRW", "VND":
		return 0
	case "BHD", "KWD", "OMR", "JOD", "TND":
		return 3
	}
	return 2
}

// RatesEqual compares decimal rate strings numerically ("0.65" == "0.65000000").
func RatesEqual(a, b string) bool {
	x, ok1 := new(big.Rat).SetString(a)
	y, ok2 := new(big.Rat).SetString(b)
	return ok1 && ok2 && x.Cmp(y) == 0
}

// ---------------------------------------------------------------------------------------------------------
// CSV downloads
// ---------------------------------------------------------------------------------------------------------

// CSVRows parses a CSV download into one map per data row (keyed by the header), checking that it is a CSV
// attachment.
func CSVRows(t *testing.T, r *Res) []map[string]string {
	t.Helper()
	Check(t, r, strings.HasPrefix(r.Header.Get("Content-Type"), "text/csv"), "not a CSV download: %s", r.Header.Get("Content-Type"))
	Check(t, r, strings.Contains(r.Header.Get("Content-Disposition"), "attachment") && strings.Contains(r.Header.Get("Content-Disposition"), ".csv"),
		"CSV without an attachment file name: %q", r.Header.Get("Content-Disposition"))
	recs, err := csv.NewReader(bytes.NewReader(r.Body)).ReadAll()
	Check(t, r, err == nil && len(recs) >= 1, "unreadable CSV: %v", err)
	head := recs[0]
	out := make([]map[string]string, 0, len(recs)-1)
	for _, rec := range recs[1:] {
		Check(t, r, len(rec) == len(head), "CSV row with %d cells under a %d-column header", len(rec), len(head))
		m := map[string]string{}
		for i, h := range head {
			m[h] = rec[i]
		}
		out = append(out, m)
	}
	return out
}

// Decimal renders minor units as the CSV does ("1490.00"), for a two-decimal currency.
func Decimal(minor int64) string {
	neg := minor < 0
	if neg {
		minor = -minor
	}
	s := fmt.Sprintf("%d.%02d", minor/100, minor%100)
	if neg {
		s = "-" + s
	}
	return s
}

// ---------------------------------------------------------------------------------------------------------
// Platform billing purchases
// ---------------------------------------------------------------------------------------------------------

// BuyPlanBD buys a plan for a Bangladeshi workspace on the wallet the payer chooses (bkash | nagad; "" = the
// default), approves the TEST page and returns the paid invoice (GET /v1/billing/invoices/{id}).
func (e *Env) BuyPlanBD(t *testing.T, w *Workspace, plan, provider string) *Res {
	t.Helper()
	body := map[string]any{"plan_code": plan}
	if provider != "" {
		body["provider"] = provider
	}
	co := w.Owner.Post(t, "/v1/billing/subscription/checkout", body).Expect(t, 200)
	Eq(t, co, "checkout next action", co.J.Get("next_action.type").Str(), "redirect")
	inv := co.J.Get("invoice")
	if !inv.Exists() {
		inv = co.J.Get("subscription.open_invoice")
	}
	id := inv.Get("id").Str()
	Check(t, co, id != "", "the purchase issued no invoice")
	sim := SimToken(t, co, co.J.Get("next_action.url").Str())
	sp := e.SimPage(t, sim)
	if provider != "" {
		Eq(t, sp, "TEST page provider (the payer's choice)", sp.J.Get("provider").Str(), provider)
	}
	Eq(t, sp, "TEST page owner", sp.J.Get("owner").Str(), "billing")
	Eq(t, sp, "TEST page amount == the invoice's amount due", sp.J.Get("amount.minor").Int(), inv.Get("amount_due_minor").Int())
	e.SimComplete(t, sim, "approve")
	e.WaitSubscription(t, w.Owner, "active on "+plan+" after the payment", func(j J) bool {
		return j.Get("status").Str() == "active" && j.Get("plan").Str() == plan
	})
	return e.Eventually(t, "invoice "+id+" to be paid", func() (*Res, bool) {
		r := w.Owner.Get(t, "/v1/billing/invoices/"+id)
		return r, r.Status == 200 && r.J.Get("status").Str() == "paid"
	})
}
