package books

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

type rateNotes struct {
	mu   sync.Mutex
	keys map[string]int
}

func (n *rateNotes) Notify(_ context.Context, _ uuid.UUID, x contracts.Notice) (contracts.NoticeResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.keys[x.DedupeKey]++
	return contracts.NoticeResult{Queued: 1}, nil
}

type fakeProductRates struct{ calls []string }

func (f *fakeProductRates) ReplaceTaxRate(_ context.Context, tid uuid.UUID, from, to int, _ string) (int, error) {
	f.calls = append(f.calls, tid.String()+":"+taxpack.PercentLabel(from)+"→"+taxpack.PercentLabel(to))
	return 3, nil
}

// P2-11 (D-1096, alpha-plan P2t): a statutory rate change scheduled by an operator is announced to owners 30 days
// ahead and applied on its date to each workspace's tax code and products, once.
func TestScheduledTaxRateChange(t *testing.T) {
	e := newCountryEnv(t, "BD", "BDT")
	e.company(t)
	notes := &rateNotes{keys: map[string]int{}}
	products := &fakeProductRates{}
	ports.ProvideAs[contracts.Notifier](e.Deps.Ports, "test", contracts.Notifier(notes))
	ports.ProvideAs[contracts.ProductTaxRates](e.Deps.Ports, "test", contracts.ProductTaxRates(products))
	run := func() {
		t.Helper()
		if err := e.s.runTaxRateSwitch(e.ctx, jobs.Job{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.Deps.Settings.Set(e.ctx, nil, ModuleID, map[string]any{taxpack.SettingKey: map[string]any{
		"BD": map[string]any{"VAT15": map[string]any{"rate_bps": 1000, "effective_from": "2027-07-01", "source_ref": "Finance Act 2027 (example)"}}}}, "test"); err != nil {
		t.Fatal(err)
	}
	e.Clock.Set(time.Date(2027, 5, 1, 6, 0, 0, 0, time.UTC))
	run()
	out, err := e.s.taxRateChangesAction(e.ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	ch := out["changes"].([]TaxRateChange)
	if len(ch) != 1 || ch[0].FromBps != 1500 || ch[0].ToBps != 1000 || ch[0].NoticeSentAt != nil || ch[0].AppliedAt != nil {
		t.Fatalf("scheduled %+v", ch)
	}
	// 26 days before: owners are told (once), nothing changes yet
	e.Clock.Set(time.Date(2027, 6, 5, 6, 0, 0, 0, time.UTC))
	run()
	run()
	notice := "books:tax_rate_notice:" + ch[0].ID.String()
	if notes.keys[notice] != 1 {
		t.Fatalf("notices %v", notes.keys)
	}
	if c := e.taxCodes(t, false)["VAT15"]; c.RateBps != 1500 {
		t.Fatalf("switched early: %+v", c)
	}
	// on the date: the books code and the products move, owners are told, once
	e.Clock.Set(time.Date(2027, 7, 1, 1, 0, 0, 0, time.UTC))
	run()
	run()
	if c := e.taxCodes(t, false)["VAT15"]; c.RateBps != 1000 {
		t.Fatalf("not switched: %+v", c)
	}
	if p := e.taxCodes(t, false)["VAT15P"]; p.RateBps != 1500 {
		t.Fatalf("the purchase code has its own override: %+v", p)
	}
	if len(products.calls) != 1 || products.calls[0] != e.Tenant.String()+":15%→10%" {
		t.Fatalf("products %v", products.calls)
	}
	if notes.keys["books:tax_rate_applied:"+ch[0].ID.String()] != 1 {
		t.Fatalf("applied notices %v", notes.keys)
	}
	view, err := e.s.TaxRegime(e.ctx, e.Tenant)
	if err != nil || len(view.Drift) != 0 {
		t.Fatalf("drift after the switch %+v %v", view.Drift, err)
	}
	out, _ = e.s.taxRateChangesAction(e.ctx, false)
	if ch := out["changes"].([]TaxRateChange); ch[0].AppliedAt == nil || ch[0].CodesUpdated != 1 || ch[0].ProductsUpdated != 3 || ch[0].Workspaces < 1 {
		t.Fatalf("recorded %+v", ch)
	}
	// a change withdrawn before its date is cancelled, never applied
	if _, err := e.Deps.Settings.Set(e.ctx, nil, ModuleID, map[string]any{taxpack.SettingKey: map[string]any{
		"BD": map[string]any{"VAT15": map[string]any{"rate_bps": 1000, "effective_from": "2027-07-01", "source_ref": "Finance Act 2027 (example)"},
			"VAT5": map[string]any{"rate_bps": 400, "effective_from": "2027-09-01", "source_ref": "draft"}}}}, "test"); err != nil {
		t.Fatal(err)
	}
	run()
	if _, err := e.Deps.Settings.Set(e.ctx, nil, ModuleID, map[string]any{taxpack.SettingKey: map[string]any{
		"BD": map[string]any{"VAT15": map[string]any{"rate_bps": 1000, "effective_from": "2027-07-01", "source_ref": "Finance Act 2027 (example)"}}}}, "test"); err != nil {
		t.Fatal(err)
	}
	e.Clock.Set(time.Date(2027, 9, 2, 6, 0, 0, 0, time.UTC))
	run()
	out, _ = e.s.taxRateChangesAction(e.ctx, false)
	for _, c := range out["changes"].([]TaxRateChange) {
		if c.Code == "VAT5" && (c.CancelledAt == nil || c.AppliedAt != nil) {
			t.Fatalf("withdrawn change %+v", c)
		}
	}
	if c := e.taxCodes(t, false)["VAT5"]; c.RateBps != 500 {
		t.Fatalf("a withdrawn change was applied: %+v", c)
	}
}

// TestRateChangeWithoutADateIsRefused (BUG-0555): every rate change goes through the dated switch. An undated rate_bps
// used to move billing, sales and new workspaces at once while the codes stored in merchants' books kept the old rate,
// with nothing to migrate them (the drift warning promised that support would). It is now refused on write; an
// immediate correction is dated today and the switch (hourly, or ops action books.tax_rate_changes {"run": true})
// moves the stored code, leaving no drift. An undated change stored before the rule still reads (never a fall-back
// to the built-in rates) and is listed for the operator to date.
func TestRateChangeWithoutADateIsRefused(t *testing.T) {
	e := newCountryEnv(t, "BD", "BDT")
	e.company(t)
	notes := &rateNotes{keys: map[string]int{}}
	products := &fakeProductRates{}
	ports.ProvideAs[contracts.Notifier](e.Deps.Ports, "test", contracts.Notifier(notes))
	ports.ProvideAs[contracts.ProductTaxRates](e.Deps.Ports, "test", contracts.ProductTaxRates(products))
	set := func(bd map[string]any) error {
		_, err := e.Deps.Settings.Set(e.ctx, nil, ModuleID, map[string]any{taxpack.SettingKey: map[string]any{"BD": bd}}, "test")
		return err
	}
	vat15 := func() int { r, _ := e.s.taxRegistry(e.ctx).For("BD").Rate("VAT15"); return r.RateBps }

	// undated: refused on effective_from, nothing changes
	ae := wantCode(t, set(map[string]any{"VAT15": map[string]any{"rate_bps": 1000, "source_ref": "Finance Act (example)"}}), "validation_failed")
	onDate := false
	for _, f := range ae.Fields {
		onDate = onDate || (strings.HasSuffix(f.Field, "BD.VAT15") && strings.Contains(f.Message, "effective_from"))
	}
	if !onDate || vat15() != 1500 {
		t.Fatalf("undated rate change: fields %+v, VAT15 %d", ae.Fields, vat15())
	}

	// dated today: in force at once for billing and sales; the merchant sees the drift until the switch moves the code
	dated := map[string]any{"VAT15": map[string]any{"rate_bps": 1000, "effective_from": e.today().String(), "source_ref": "Finance Act (example)"}}
	if err := set(dated); err != nil {
		t.Fatal(err)
	}
	view, err := e.s.TaxRegime(e.ctx, e.Tenant)
	if err != nil || vat15() != 1000 || len(view.Drift) != 1 || view.Drift[0].Code != "VAT15" {
		t.Fatalf("before the switch: VAT15 %d, drift %+v, %v", vat15(), view.Drift, err)
	}
	warned := false
	for _, w := range view.Warnings {
		if strings.Contains(w, "will migrate") {
			t.Errorf("the drift warning promises a manual migration: %q", w)
		}
		warned = warned || strings.Contains(w, "automatically")
	}
	if !warned {
		t.Errorf("no drift warning: %v", view.Warnings)
	}
	out, err := e.s.taxRateChangesAction(e.ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	ch := out["changes"].([]TaxRateChange)
	if len(ch) != 1 || ch[0].AppliedAt == nil || ch[0].CodesUpdated != 1 || ch[0].ProductsUpdated != 3 || len(out["undated"].([]string)) != 0 {
		t.Fatalf("switch of a change dated today %+v (undated %v)", ch, out["undated"])
	}
	if c := e.taxCodes(t, false)["VAT15"]; c.RateBps != 1000 {
		t.Fatalf("stored VAT15 not moved: %+v", c)
	}
	if view, err := e.s.TaxRegime(e.ctx, e.Tenant); err != nil || len(view.Drift) != 0 {
		t.Fatalf("drift after the switch %+v %v", view.Drift, err)
	}

	// an undated change stored before the rule (written past today's schema): still in force, never a fall-back to
	// the built-in rates, and listed for the operator to date
	legacy := map[string]any{taxpack.SettingKey: map[string]any{"BD": map[string]any{"VAT15": dated["VAT15"],
		"VAT5": map[string]any{"rate_bps": 400, "source_ref": "stored before BUG-0555"}}}}
	b, _ := json.Marshal(legacy)
	if err := e.DB.InPlatformTx(e.ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(e.ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data, updated_by, updated_at) VALUES ($1, NULL, $2, 'test', $3)
			ON CONFLICT ON CONSTRAINT module_settings_scope_uq DO UPDATE SET data = EXCLUDED.data, updated_at = EXCLUDED.updated_at`, ModuleID, b, e.Clock.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.Deps.Settings.Invalidate(ModuleID)
	if r, _ := e.s.taxRegistry(e.ctx).For("BD").Rate("VAT5"); r.RateBps != 400 || vat15() != 1000 {
		t.Fatalf("a stored undated override no longer reads: VAT5 %d, VAT15 %d", r.RateBps, vat15())
	}
	out, err = e.s.taxRateChangesAction(e.ctx, true)
	if u := out["undated"].([]string); err != nil || len(u) != 1 || u[0] != "BD.VAT5 5% → 4%" {
		t.Fatalf("undated overrides %v %v", out["undated"], err)
	}
}

// BUG-1022: the date rule of BUG-0555 lived in the JSON Schema, and settings validate the whole merged document on
// every write (ops merges the stored layer into each PATCH), so one undated override stored before the rule refused
// every books settings write, global or per workspace, whatever key it changed. The rule is now a settings check on
// the taxable codes, run only on a code the write sets or changes: unrelated writes go through, and writing the legacy
// code again still needs its date.
func TestLegacyUndatedOverrideDoesNotBlockOtherBooksSettings(t *testing.T) {
	e := newCountryEnv(t, "BD", "BDT")
	e.company(t)
	legacy := map[string]any{"BD": map[string]any{"VAT5": map[string]any{"rate_bps": 400, "source_ref": "stored before BUG-0555"}}}
	b, _ := json.Marshal(map[string]any{taxpack.SettingKey: legacy})
	if err := e.DB.InPlatformTx(e.ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(e.ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data, updated_by, updated_at) VALUES ($1, NULL, $2, 'test', $3)
			ON CONFLICT ON CONSTRAINT module_settings_scope_uq DO UPDATE SET data = EXCLUDED.data, updated_at = EXCLUDED.updated_at`, ModuleID, b, e.Clock.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.Deps.Settings.Invalidate(ModuleID)

	// a global write of another key, with the stored layer merged in as the ops PATCH does
	if _, err := e.Deps.Settings.Set(e.ctx, nil, ModuleID, map[string]any{taxpack.SettingKey: legacy, "tax_rate_change_notice_days": 20}, "test"); err != nil {
		t.Fatalf("a global books write was refused over a stored undated override: %v %+v", err, wantFields(err))
	}
	// a workspace write (validated against defaults + the global layer + the workspace's values)
	tid := e.Tenant
	if _, err := e.Deps.Settings.Set(e.ctx, &tid, ModuleID, map[string]any{"invoice_prefix": "DTI"}, "test"); err != nil {
		t.Fatalf("a workspace books write was refused over a stored undated override: %v %+v", err, wantFields(err))
	}
	if r, _ := e.s.taxRegistry(e.ctx).For("BD").Rate("VAT5"); r.RateBps != 400 {
		t.Fatalf("the stored undated override no longer reads: VAT5 %d", r.RateBps)
	}

	// writing the legacy code again (any change to it) still needs the date
	changed := map[string]any{"BD": map[string]any{"VAT5": map[string]any{"rate_bps": 400, "source_ref": "stored before BUG-0555", "note": "reviewed"}}}
	ae := wantCode(t, func() error {
		_, err := e.Deps.Settings.Set(e.ctx, nil, ModuleID, map[string]any{taxpack.SettingKey: changed}, "test")
		return err
	}(), "validation_failed")
	onDate := false
	for _, f := range ae.Fields {
		onDate = onDate || (strings.HasSuffix(f.Field, "BD.VAT5") && strings.Contains(f.Message, "effective_from"))
	}
	if !onDate {
		t.Fatalf("re-writing the undated code: fields %+v", ae.Fields)
	}
	changed["BD"].(map[string]any)["VAT5"].(map[string]any)["effective_from"] = e.today().String()
	if _, err := e.Deps.Settings.Set(e.ctx, nil, ModuleID, map[string]any{taxpack.SettingKey: changed}, "test"); err != nil {
		t.Fatalf("dating the legacy override: %v %+v", err, wantFields(err))
	}
}

// BUG-1023: during the notice window of a dated rate change (applyOverrides sets RateBps to the new rate) a merchant's
// stored code matches the rate in force, so GET /v1/books/tax-regime must not list it as drift with the "contact Owletly
// support" warning. Drift is against the rate in force today (the view's regime is Regime.At(today); the comparison is
// now explicit, BpsOn(today)); the change dated later is shown apart as scheduled, and after the switch there is no
// drift either.
func TestNoDriftBeforeAScheduledRateChange(t *testing.T) {
	e := newCountryEnv(t, "BD", "BDT")
	e.company(t)
	ports.ProvideAs[contracts.Notifier](e.Deps.Ports, "test", contracts.Notifier(&rateNotes{keys: map[string]int{}}))
	ports.ProvideAs[contracts.ProductTaxRates](e.Deps.Ports, "test", contracts.ProductTaxRates(&fakeProductRates{}))
	from := e.today().AddDays(30)
	if _, err := e.Deps.Settings.Set(e.ctx, nil, ModuleID, map[string]any{taxpack.SettingKey: map[string]any{
		"BD": map[string]any{"VAT15": map[string]any{"rate_bps": 1000, "effective_from": from.String(), "source_ref": "Finance Act (example)"}}}}, "test"); err != nil {
		t.Fatal(err)
	}
	state := func(view TaxRegimeView, code string) TaxCodeState {
		t.Helper()
		for _, c := range view.Codes {
			if c.Code == code {
				return c
			}
		}
		t.Fatalf("no %s in %+v", code, view.Codes)
		return TaxCodeState{}
	}
	support := func(view TaxRegimeView) bool {
		for _, w := range view.Warnings {
			if strings.Contains(w, "contact Owletly support") {
				return true
			}
		}
		return false
	}

	view, err := e.s.TaxRegime(e.ctx, e.Tenant)
	if err != nil {
		t.Fatal(err)
	}
	c := state(view, "VAT15")
	if len(view.Drift) != 0 || support(view) || c.RegimeRateBps == nil || *c.RegimeRateBps != 1500 ||
		c.ScheduledRateBps == nil || *c.ScheduledRateBps != 1000 || c.ScheduledFrom == nil || c.ScheduledFrom.String() != from.String() {
		t.Fatalf("before the date: drift %+v, VAT15 %+v, warnings %v", view.Drift, c, view.Warnings)
	}
	announced := false
	for _, w := range view.Warnings {
		announced = announced || (strings.Contains(w, "VAT15 from 15% to 10%") && strings.Contains(w, "automatically"))
	}
	if !announced {
		t.Errorf("the scheduled change is not announced: %v", view.Warnings)
	}
	if v := state(view, "VAT5"); v.ScheduledRateBps != nil || v.ScheduledFrom != nil {
		t.Errorf("an unchanged code shows a schedule: %+v", v)
	}

	// past the date and the switch: the stored code moved, no drift, nothing scheduled
	e.Clock.Set(e.Clock.Now().AddDate(0, 0, 31))
	if _, err := e.s.taxRateChangesAction(e.ctx, true); err != nil {
		t.Fatal(err)
	}
	if got := e.taxCodes(t, false)["VAT15"]; got.RateBps != 1000 {
		t.Fatalf("stored VAT15 not moved: %+v", got)
	}
	view, err = e.s.TaxRegime(e.ctx, e.Tenant)
	if err != nil {
		t.Fatal(err)
	}
	c = state(view, "VAT15")
	if len(view.Drift) != 0 || support(view) || *c.RegimeRateBps != 1000 || c.ScheduledRateBps != nil || c.ScheduledFrom != nil {
		t.Fatalf("after the switch: drift %+v, VAT15 %+v, warnings %v", view.Drift, c, view.Warnings)
	}
}

// wantFields is an error's field errors (for failure messages).
func wantFields(err error) []apperr.FieldError { return apperr.From(err).Fields }
