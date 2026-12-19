package payments_test

import (
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-0481: ADR-0021 §3 "ops can override per tenant", built as the founders' default of 2026-12-18. An operator may
// change a workspace's payment providers only within what its country pack offers (never Stripe or cards for a
// Bangladeshi workspace outside the card contingency, never bKash elsewhere); each override needs a reason, is
// audited, is shown to ops (contracts.PaymentProviderOverrides) and to the merchant (settings view), and is cleared back
// to the pack's own choice. None exists by default.

func (h *harness) overrideAction(tenant uuid.UUID, key string, input any) (contracts.PaymentProviderOverride, error) {
	raw, _ := json.Marshal(input)
	out, err := h.mod.RunAction(h.ctx, module.ActionCall{Key: key, TenantID: &tenant, Input: raw, Actor: audit.System("ops-test")})
	if err != nil {
		return contracts.PaymentProviderOverride{}, err
	}
	st, ok := out.(contracts.PaymentProviderOverride)
	if !ok {
		return contracts.PaymentProviderOverride{}, errors.New("unexpected action result")
	}
	return st, nil
}

func (h *harness) setOverride(t *testing.T, tenant uuid.UUID, providers []string, reason string) contracts.PaymentProviderOverride {
	t.Helper()
	st, err := h.overrideAction(tenant, payments.ActionSetProviderOverride, map[string]any{"providers": providers, "reason": reason})
	if err != nil {
		t.Fatalf("set override %v: %v", providers, err)
	}
	return st
}

func (h *harness) overrideOf(t *testing.T, tenant uuid.UUID) contracts.PaymentProviderOverride {
	t.Helper()
	ext, ok := h.port.(contracts.PaymentProviderOverrides)
	if !ok {
		t.Fatal("payments must offer contracts.PaymentProviderOverrides")
	}
	st, err := ext.ProviderOverride(h.ctx, tenant)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func refusedWith(t *testing.T, err error, target error, reason string) {
	t.Helper()
	if !errors.Is(err, target) || apperr.From(err).Meta["reason"] != reason {
		t.Fatalf("want %v (reason %s), got %v (meta %v)", target, reason, err, apperr.From(err).Meta)
	}
}

func TestOperatorProviderOverrideBangladesh(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")
	tok := h.owner(t, bd)

	// none by default: the pack decides
	if st := h.overrideOf(t, bd); st.Active || !slices.Equal(st.Allowed, []string{"bkash"}) || len(st.Providers) != 0 || len(st.Withheld) != 0 || st.SetAt != nil {
		t.Fatalf("no override by default: %+v", st)
	}
	sv := testkit.JSON[payments.SettingsView](t, h.do(t, "GET", "/v1/payments/settings", tok, nil))
	if sv.Override.Active || len(sv.Override.Withheld) != 0 {
		t.Fatalf("settings view without an override: %+v", sv.Override)
	}
	// the merchant's own explicit choice, which the override must leave as it is
	testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", tok, map[string]any{"providers_enabled": []string{"bkash"}}), 200)

	// an override can never add a provider the country does not offer, nor the dormant card contingency's
	_, err := h.overrideAction(bd, payments.ActionSetProviderOverride, map[string]any{"providers": []string{"bkash", "stripe"}, "reason": "Pilot cards"})
	refusedWith(t, err, contracts.ErrProviderUnavailable, contracts.PaymentReasonNotInPack)
	_, err = h.overrideAction(bd, payments.ActionSetProviderOverride, map[string]any{"providers": []string{"sslcommerz"}, "reason": "Pilot cards"})
	refusedWith(t, err, contracts.ErrProviderUnavailable, contracts.PaymentReasonContingencyOff)
	for _, bad := range []map[string]any{
		{"providers": []string{"paypal"}, "reason": "Unknown provider"},
		{"providers": []string{"nagad"}, "reason": "Nagad for shoppers"}, // D-1120: Owletly's own subscription rail only
		{"providers": []string{}, "reason": "  "},
		{"providers": []string{}},
		{"providers": []string{}, "reason": "Card 4242 4242 4242 4242 reported"},
		{"providers": []string{}, "reason": strings.Repeat("x", 501)},
		{"reason": "No providers given"},
	} {
		if _, err := h.overrideAction(bd, payments.ActionSetProviderOverride, bad); apperr.From(err).Kind != apperr.KindInvalid {
			t.Fatalf("%v must be refused as invalid: %v", bad, err)
		}
	}
	if st := h.overrideOf(t, bd); st.Active {
		t.Fatalf("a refused override must store nothing: %+v", st)
	}

	// withhold bKash: cash on delivery only
	reason := "Merchant's bKash account is under review"
	st := h.setOverride(t, bd, []string{}, reason)
	if !st.Active || len(st.Providers) != 0 || !slices.Equal(st.Withheld, []string{"bkash"}) || st.Reason != reason || st.SetBy == "" || st.SetAt == nil {
		t.Fatalf("override to none: %+v", st)
	}
	ps, err := h.port.ListProviders(h.ctx, bd)
	if err != nil || ps[0].Name != "bkash" || ps[0].Available || ps[0].Default || ps[0].Reason != contracts.PaymentReasonOperatorOverride {
		t.Fatalf("withheld bkash: %+v %v", ps, err)
	}
	_, err = h.port.CreatePayment(h.ctx, bd, h.request(50000, "BDT", ""))
	refusedWith(t, err, contracts.ErrProviderUnavailable, contracts.PaymentReasonOperatorOverride)
	_, err = h.port.CreatePayment(h.ctx, bd, h.request(50000, "BDT", "bkash"))
	refusedWith(t, err, contracts.ErrProviderUnavailable, contracts.PaymentReasonOperatorOverride)
	// the merchant cannot enable it, but its own settings form still saves (the stored choice may stay)
	problem(t, h.do(t, "POST", "/v1/payments/providers/bkash/enable", tok, nil), 422, "provider_unavailable")
	sv = testkit.JSON[payments.SettingsView](t, h.do(t, "GET", "/v1/payments/settings", tok, nil))
	if !sv.Override.Active || !slices.Equal(sv.Override.Withheld, []string{"bkash"}) || sv.Override.Reason != reason || sv.Override.SetAt == nil ||
		len(sv.Pack.Providers) != 0 || strings.Join(sv.Pack.Methods, ",") != "cod" || strings.Join(sv.ProvidersEnabled, ",") != "bkash" {
		t.Fatalf("settings view under the override: %+v", sv)
	}
	if raw := h.do(t, "GET", "/v1/payments/settings", tok, nil).Body.String(); strings.Contains(raw, "ops-test") || strings.Contains(raw, "set_by") {
		t.Fatalf("the merchant is never told which operator set the override: %s", raw)
	}
	testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", tok, map[string]any{"providers_enabled": []string{"bkash"}, "attempt_ttl_minutes": 45}), 200)
	problem(t, h.do(t, "PUT", "/v1/payments/settings", tok, map[string]any{"providers_enabled": []string{"bkash", "stripe"}}), 422, "provider_unavailable")
	// its local account shows disabled with the reason, and comes back when the override goes
	if n := len(h.events(t, bd, contracts.EventProviderDisconnect)); n != 1 {
		t.Fatalf("disconnected events after withholding bkash: %d", n)
	}
	if ev := h.events(t, bd, contracts.EventProviderDisconnect)[0]; ev["reason"] != contracts.PaymentReasonOperatorOverride {
		t.Fatalf("disconnect reason: %+v", ev)
	}

	// audited with the reason; the same override again writes nothing
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.provider_override.set'
		AND after->>'reason' = $2 AND after->'withheld' = '["bkash"]'::jsonb`, bd, reason); n != 1 {
		t.Fatalf("override audit rows: %d", n)
	}
	h.setOverride(t, bd, []string{}, reason)
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.provider_override.set'`, bd); n != 1 {
		t.Fatalf("an unchanged override must not write again: %d audit rows", n)
	}

	// under the card contingency: the operator may keep this workspace out of it, or leave cards only
	h.setFlag(t, &bd, flagContingency, true)
	if st := h.overrideOf(t, bd); !slices.Equal(st.Allowed, []string{"bkash", "sslcommerz"}) || !slices.Equal(st.Withheld, []string{"bkash", "sslcommerz"}) {
		t.Fatalf("an empty override withholds the contingency too: %+v", st)
	}
	st = h.setOverride(t, bd, []string{"bkash"}, "Not part of the card pilot")
	if !slices.Equal(st.Providers, []string{"bkash"}) || !slices.Equal(st.Withheld, []string{"sslcommerz"}) {
		t.Fatalf("bKash only under the contingency: %+v", st)
	}
	ps, _ = h.port.ListProviders(h.ctx, bd)
	if bk, _ := contains(ps, "bkash"); !bk.Available || !bk.Enabled || !bk.Ready || !bk.Default {
		t.Fatalf("bkash kept: %+v", bk)
	}
	if sc, _ := contains(ps, "sslcommerz"); sc.Available || sc.Reason != contracts.PaymentReasonOperatorOverride {
		t.Fatalf("sslcommerz withheld (not contingency_off): %+v", sc)
	}
	problem(t, h.do(t, "POST", "/v1/payments/providers/sslcommerz/enable", tok, nil), 422, "provider_unavailable")
	st = h.setOverride(t, bd, []string{"sslcommerz", "bkash", "sslcommerz"}, "Both rails for the pilot") // pack order, no duplicates
	if !slices.Equal(st.Providers, []string{"bkash", "sslcommerz"}) || len(st.Withheld) != 0 {
		t.Fatalf("both kept: %+v", st)
	}
	st = h.setOverride(t, bd, []string{"sslcommerz"}, "bKash rejected this merchant; cards only")
	ps, _ = h.port.ListProviders(h.ctx, bd)
	if sc, _ := contains(ps, "sslcommerz"); !sc.Available || !sc.Default || !slices.Equal(st.Withheld, []string{"bkash"}) {
		t.Fatalf("cards only: %+v %+v", sc, st)
	}
	// the contingency switched off again: the stored SSLCommerz is not offered (the switch still decides), bKash stays
	// withheld
	h.setFlag(t, &bd, flagContingency, false)
	st = h.overrideOf(t, bd)
	if !st.Active || !slices.Equal(st.Providers, []string{"sslcommerz"}) || !slices.Equal(st.Allowed, []string{"bkash"}) || !slices.Equal(st.Withheld, []string{"bkash"}) {
		t.Fatalf("stored override with the contingency off: %+v", st)
	}
	ps, _ = h.port.ListProviders(h.ctx, bd)
	if sc, _ := contains(ps, "sslcommerz"); sc.Available || sc.Reason != contracts.PaymentReasonContingencyOff {
		t.Fatalf("sslcommerz with the contingency off: %+v", sc)
	}

	// cleared back to the pack's own choice: needs a reason, is audited, restores the merchant's enablement
	if _, err := h.overrideAction(bd, payments.ActionClearProviderOverride, map[string]any{}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("clearing needs a reason: %v", err)
	}
	st, err = h.overrideAction(bd, payments.ActionClearProviderOverride, map[string]any{"reason": "bKash review closed"})
	if err != nil || st.Active || len(st.Withheld) != 0 || !slices.Equal(st.Allowed, []string{"bkash"}) {
		t.Fatalf("cleared: %+v %v", st, err)
	}
	ps, _ = h.port.ListProviders(h.ctx, bd)
	if bk, _ := contains(ps, "bkash"); !bk.Available || !bk.Enabled || !bk.Ready || !bk.Default || bk.Reason != "" {
		t.Fatalf("bkash after clearing: %+v", bk)
	}
	if _, err := h.port.CreatePayment(h.ctx, bd, h.request(50000, "BDT", "")); err != nil {
		t.Fatalf("payments after clearing: %v", err)
	}
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.provider_override.cleared'
		AND after->>'reason' = 'bKash review closed' AND before->'providers' = '["sslcommerz"]'::jsonb`, bd); n != 1 {
		t.Fatalf("clear audit rows: %d", n)
	}
	if _, err := h.overrideAction(bd, payments.ActionClearProviderOverride, map[string]any{"reason": "Again"}); err != nil {
		t.Fatalf("clearing without an override changes nothing: %v", err)
	}
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.provider_override.cleared'`, bd); n != 1 {
		t.Fatalf("a no-op clear must not audit: %d", n)
	}
	// enabled; back when the contingency override kept bKash; back again after clearing
	if n := len(h.events(t, bd, contracts.EventProviderConnected)); n != 3 {
		t.Fatalf("connected events: %d", n)
	}
}

func TestOperatorProviderOverrideInternational(t *testing.T) {
	h := newHarness(t)
	au, bd := h.tenant(t, "AU"), h.tenant(t, "BD")
	h.enable(t, au, "stripe")

	_, err := h.overrideAction(au, payments.ActionSetProviderOverride, map[string]any{"providers": []string{"bkash"}, "reason": "bKash abroad"})
	refusedWith(t, err, contracts.ErrProviderUnavailable, contracts.PaymentReasonNotInPack)
	st := h.setOverride(t, au, []string{}, "Chargeback review")
	if !slices.Equal(st.Allowed, []string{"stripe"}) || !slices.Equal(st.Withheld, []string{"stripe"}) {
		t.Fatalf("AU override: %+v", st)
	}
	_, err = h.port.CreatePayment(h.ctx, au, h.request(5000, "AUD", ""))
	refusedWith(t, err, contracts.ErrProviderUnavailable, contracts.PaymentReasonOperatorOverride)
	list := testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", h.owner(t, au), nil))
	if s := providerOf(t, list.Data, "stripe"); s.Available || s.Reason != contracts.PaymentReasonOperatorOverride {
		t.Fatalf("stripe withheld: %+v", s)
	}
	// another workspace is untouched (one row per workspace, tenant-isolated)
	if st := h.overrideOf(t, bd); st.Active {
		t.Fatalf("BD sees AU's override: %+v", st)
	}
	if ps, err := h.port.ListProviders(h.ctx, bd); err != nil || !ps[0].Available {
		t.Fatalf("BD providers: %+v %v", ps, err)
	}
	if _, err := h.overrideAction(au, payments.ActionClearProviderOverride, map[string]any{"reason": "Review done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.port.CreatePayment(h.ctx, au, h.request(5000, "AUD", "")); err != nil {
		t.Fatalf("stripe after clearing: %v", err)
	}
}

// The ops actions are declared in the manifest (the ops console runs them) and need a reason; the read is an optional
// extension of contracts.Payments the ops tenant page type-asserts.
func TestProviderOverrideActionsAreDeclared(t *testing.T) {
	h := newHarness(t)
	got := map[string]module.ActionSpec{}
	for _, a := range h.mod.Manifest().Actions {
		got[a.Key] = a
	}
	for _, key := range []string{payments.ActionSetProviderOverride, payments.ActionClearProviderOverride} {
		a, ok := got[key]
		if !ok || a.Scope != module.ScopeTenant {
			t.Fatalf("%s must be a tenant action: %+v", key, a)
		}
		req, _ := a.InputSchema["required"].([]any)
		if !slices.Contains(req, any("reason")) {
			t.Fatalf("%s must require a reason: %+v", key, a.InputSchema)
		}
	}
	p, err := ports.Get[contracts.Payments](h.env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.(contracts.PaymentProviderOverrides); !ok {
		t.Fatal("the payments port must offer contracts.PaymentProviderOverrides")
	}
}

// problemReason is the reason member of a problem response.
func problemReason(t *testing.T, rec interface{ Bytes() []byte }) string {
	t.Helper()
	var p map[string]any
	_ = json.Unmarshal(rec.Bytes(), &p)
	r, _ := p["reason"].(string)
	return r
}

// BUG-0481 (review): the override changes what is offered, never what the merchant chose. A merchant who never set
// providers_enabled has bKash on by its pack's default; an enable or disable under an override, or a settings form
// round trip, used to start from the NARROWED pack and so wrote a list without the withheld provider: clearing the
// override then left bKash disabled_for_tenant.
func TestClearingAnOverrideRestoresTheMerchantsDefaultEnablement(t *testing.T) {
	h := newHarness(t)

	// cards only under the contingency; the merchant then enables SSLCommerz itself
	bd := h.tenant(t, "BD")
	tok := h.owner(t, bd)
	h.setFlag(t, &bd, flagContingency, true)
	h.setOverride(t, bd, []string{"sslcommerz"}, "bKash rejected this merchant; cards only")
	sv := testkit.JSON[payments.SettingsView](t, h.do(t, "GET", "/v1/payments/settings", tok, nil))
	if strings.Join(sv.ProvidersEnabled, ",") != "bkash" || !sv.ProvidersEnabledDefault || strings.Join(sv.Pack.Providers, ",") != "sslcommerz" {
		t.Fatalf("the view shows the merchant's own (default) choice beside the narrowed pack: %+v", sv)
	}
	h.enable(t, bd, "sslcommerz")
	sv = testkit.JSON[payments.SettingsView](t, h.do(t, "GET", "/v1/payments/settings", tok, nil))
	if strings.Join(sv.ProvidersEnabled, ",") != "bkash,sslcommerz" || sv.ProvidersEnabledDefault {
		t.Fatalf("enabling under the override keeps the default bKash: %+v", sv.ProvidersEnabled)
	}
	if _, err := h.overrideAction(bd, payments.ActionClearProviderOverride, map[string]any{"reason": "bKash approved the merchant"}); err != nil {
		t.Fatal(err)
	}
	ps, err := h.port.ListProviders(h.ctx, bd)
	if err != nil {
		t.Fatal(err)
	}
	if bk, _ := contains(ps, "bkash"); !bk.Available || !bk.Enabled || !bk.Default || bk.Reason != "" {
		t.Fatalf("bkash after clearing: %+v", bk)
	}
	if sc, _ := contains(ps, "sslcommerz"); !sc.Available || !sc.Enabled {
		t.Fatalf("sslcommerz after clearing: %+v", sc)
	}
	if _, err := h.port.CreatePayment(h.ctx, bd, h.request(50000, "BDT", "")); err != nil {
		t.Fatalf("bKash payments after clearing: %v", err)
	}

	// bKash withheld: the settings form sends the merchant's own list back unchanged, and clearing gives bKash back
	bd2 := h.tenant(t, "BD")
	tok2 := h.owner(t, bd2)
	h.setOverride(t, bd2, []string{}, "Merchant's bKash account is under review")
	sv = testkit.JSON[payments.SettingsView](t, h.do(t, "GET", "/v1/payments/settings", tok2, nil))
	testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", tok2, map[string]any{"providers_enabled": sv.ProvidersEnabled, "attempt_ttl_minutes": 45}), 200)
	if _, err := h.overrideAction(bd2, payments.ActionClearProviderOverride, map[string]any{"reason": "Review closed"}); err != nil {
		t.Fatal(err)
	}
	if ps, err := h.port.ListProviders(h.ctx, bd2); err != nil || !ps[0].Available || !ps[0].Enabled || !ps[0].Default {
		t.Fatalf("bkash after a form round trip under the override: %+v %v", ps, err)
	}

	// and a merchant that switches the withheld bKash off keeps it off once the override goes (its own choice)
	bd3 := h.tenant(t, "BD")
	h.setOverride(t, bd3, []string{}, "Merchant's bKash account is under review")
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/bkash/disable", h.owner(t, bd3), nil), 200)
	if _, err := h.overrideAction(bd3, payments.ActionClearProviderOverride, map[string]any{"reason": "Review closed"}); err != nil {
		t.Fatal(err)
	}
	if ps, err := h.port.ListProviders(h.ctx, bd3); err != nil || !ps[0].Available || ps[0].Enabled || ps[0].Reason != contracts.PaymentReasonDisabled {
		t.Fatalf("bkash the merchant switched off: %+v %v", ps, err)
	}
}

// BUG-0481 (review): Stripe onboarding follows the override like enablement and CreatePayment do. Connect and link
// used the raw country pack, so a merchant could onboard the very provider an operator had withheld; a link started
// before the override is not completed after it (its one-time code stays unused).
func TestStripeOnboardingFollowsTheOverride(t *testing.T) {
	h := newHarness(t)
	au := h.tenant(t, "AU")
	tok := h.owner(t, au)
	h.enable(t, au, "stripe")
	h.setOverride(t, au, []string{}, "Chargeback review")

	for _, path := range []string{"/v1/payments/providers/stripe/connect", "/v1/payments/providers/stripe/link"} {
		rec := h.do(t, "POST", path, tok, nil)
		problem(t, rec, 422, "provider_unavailable")
		if r := problemReason(t, rec.Body); r != contracts.PaymentReasonOperatorOverride {
			t.Fatalf("%s while Stripe is withheld: reason %q", path, r)
		}
	}
	connected := `SELECT count(*) FROM payments.provider_accounts WHERE provider = 'stripe' AND external_account_id <> ''`
	if n := h.count(t, au, connected); n != 0 {
		t.Fatalf("a connected account was created while Stripe is withheld: %d", n)
	}

	// a link started before the override is refused on its return, without using the code
	if _, err := h.overrideAction(au, payments.ActionClearProviderOverride, map[string]any{"reason": "Review paused"}); err != nil {
		t.Fatal(err)
	}
	res := testkit.JSON[payments.LinkResult](t, h.do(t, "POST", "/v1/payments/providers/stripe/link", tok, nil))
	h.setOverride(t, au, []string{}, "Chargeback review reopened")
	if loc := h.linkReturn(t, res.AuthorizeURL, simCode(t, res.AuthorizeURL)); loc.Query().Get("result") != "unavailable" {
		t.Fatalf("link return while Stripe is withheld: %s", loc)
	}
	if n := h.count(t, au, connected); n != 0 {
		t.Fatalf("a link completed while Stripe is withheld: %d", n)
	}
	if n := auditCount(t, h, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'payments.provider.link_refused'
		AND after->>'reason' = 'operator_override'`, au); n != 1 {
		t.Fatalf("refused link audit rows: %d", n)
	}

	// cleared: the same return now links (the code was never used), and connecting works again
	if _, err := h.overrideAction(au, payments.ActionClearProviderOverride, map[string]any{"reason": "Review done"}); err != nil {
		t.Fatal(err)
	}
	if loc := h.linkReturn(t, res.AuthorizeURL, simCode(t, res.AuthorizeURL)); loc.Query().Get("result") != "linked" {
		t.Fatalf("link return after clearing: %s", loc)
	}
	testkit.Status(t, h.do(t, "POST", "/v1/payments/providers/stripe/connect", tok, nil), 200)
}

// simCode is the code the Stripe simulator puts straight into its authorise URL (it approves at once).
func simCode(t *testing.T, authorizeURL string) string {
	t.Helper()
	u, err := url.Parse(authorizeURL)
	if err != nil || u.Query().Get("code") == "" {
		t.Fatalf("simulator authorise URL without a code: %s", authorizeURL)
	}
	return u.Query().Get("code")
}

// BUG-0481 (review, data-model C11): a change or a clear applies only to the override version it read, so two
// operators changing one workspace at once never write an audit row whose "before" is not what was replaced.
func TestProviderOverrideWritesAreOptimisticallyLocked(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")
	stale := func(found bool, version int, clear bool) error {
		return h.mod.StaleOverrideWriteForTest(h.ctx, bd, found, version, clear)
	}
	h.setOverride(t, bd, []string{}, "First review")                   // version 1
	h.setOverride(t, bd, []string{"bkash"}, "Second look, keep bKash") // version 2
	for _, err := range []error{stale(false, 0, false), stale(true, 1, false), stale(true, 1, true)} {
		if !apperr.IsConflict(err) {
			t.Fatalf("a write against an override it did not read must conflict: %v", err)
		}
	}
	if st := h.overrideOf(t, bd); !st.Active || st.Reason != "Second look, keep bKash" || !slices.Equal(st.Providers, []string{"bkash"}) {
		t.Fatalf("a refused stale write changed the override: %+v", st)
	}
	if err := stale(true, 2, false); err != nil {
		t.Fatalf("a write at the version read: %v", err)
	}
	if err := stale(true, 3, true); err != nil {
		t.Fatalf("a clear at the version read: %v", err)
	}
	if st := h.overrideOf(t, bd); st.Active {
		t.Fatalf("cleared: %+v", st)
	}
}
