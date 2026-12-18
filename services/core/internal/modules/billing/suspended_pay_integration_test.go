package billing

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// signInProblem is a refused sign-in as identity answers it (problem members included).
type signInProblem struct {
	Code          string        `json:"code"`
	Detail        string        `json:"detail"`
	AccessToken   string        `json:"access_token"`
	Workspace     string        `json:"workspace"`
	PayURL        string        `json:"pay_url"`
	PayVia        string        `json:"pay_via"`
	InvoiceNumber string        `json:"invoice_number"`
	Amount        *money.Amount `json:"amount"`
}

// storedNotices reads a workspace's notifications of kind from the store (the API is closed to a suspended workspace).
func (h *harness) storedNotices(tid uuid.UUID, kind string) []Notification {
	h.t.Helper()
	var out []Notification
	if err := h.env.DB.InTenantReadTx(h.ctx, tid, func(tx pgx.Tx) error {
		ns, err := h.s.st.notifications(h.ctx, tx, tid, true, 100)
		for _, n := range ns {
			if n.Kind == kind {
				out = append(out, n)
			}
		}
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
	return out
}

// BUG-0438: the owner of a workspace billing suspended for non-payment gets no session for it (the guard would refuse
// every /v1 route, billing's included), so the sign-in tells them where to pay instead: 403 tenant_suspended with the
// link of the suspension notice, never a token. Other members get no link; an operator suspension gets no link.
func TestSuspendedOwnerSignInGetsThePayLink(t *testing.T) {
	mod := New().(*Module)
	env := testkit.New(t, identity.New(), mod)
	h := &harness{t: t, env: env, mod: mod, s: mod.svc, ctx: t.Context()}
	h.wireSimulator()
	if _, err := seed.Run(h.ctx, env.Deps); err != nil {
		t.Fatalf("seed: %v", err)
	}
	demo, err := env.Deps.Platform.Tenancy.TenantBySlug(h.ctx, seed.DemoTenantSlug)
	if err != nil {
		t.Fatal(err)
	}
	pw := env.Deps.Config.SeedPassword
	login := func(email, slug string) *httptest.ResponseRecorder {
		t.Helper()
		return h.do("POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": pw, "tenant_slug": slug})
	}
	refused := func(rec *httptest.ResponseRecorder, code string) signInProblem {
		t.Helper()
		p := testkit.JSON[signInProblem](t, rec)
		if rec.Code != http.StatusForbidden || p.Code != code || p.AccessToken != "" {
			t.Fatalf("want 403 %s without a token: %d %s", code, rec.Code, rec.Body)
		}
		return p
	}
	owner, sales := "owner@dhakathreads.test", "sales@dhakathreads.test"
	testkit.Status(t, login(owner, ""), 200)

	// the demo workspace's renewal goes unpaid through dunning: suspended by billing
	start := h.sub(demo.ID).CurrentPeriodEnd
	for _, d := range []int{0, 1, 7, 14} {
		env.Clock.Set(start.Add(time.Duration(d) * 24 * time.Hour))
		h.runDunning()
	}
	if s := h.sub(demo.ID); s.Status != StatusSuspended || !s.SuspendedByBilling || h.tenantRow(demo.ID).Status != tenancy.StatusSuspended {
		t.Fatalf("not suspended by billing: %+v tenant %s", s, h.tenantRow(demo.ID).Status)
	}
	open := h.invoices(demo.ID)[0]
	link := h.s.payURL(h.cfg(), open)
	if open.Kind != KindRenewal || open.Status != InvoiceOpen || link == "" {
		t.Fatalf("open renewal %+v", open)
	}
	// the same link as the suspension notice
	if n := h.storedNotices(demo.ID, "suspended"); len(n) != 1 || !strings.Contains(n[0].Body, link) {
		t.Fatalf("suspension notice %+v", n)
	}

	// the owner: refused with the pay link, by default and when asking for the workspace by slug
	for _, slug := range []string{"", seed.DemoTenantSlug} {
		p := refused(login(owner, slug), "tenant_suspended")
		if p.PayURL != link || p.PayVia != contracts.PayViaPayLink || p.Workspace != seed.DemoTenantSlug || p.InvoiceNumber != open.Number ||
			p.Amount == nil || p.Amount.Minor != open.Due().Minor || p.Amount.Currency != "BDT" || !strings.Contains(p.Detail, "unpaid Owletly invoice") {
			t.Fatalf("owner (slug %q) %+v", slug, p)
		}
	}
	// signed in after the notice's link ran out (payLinkTTL after the due date, then 404): a fresh link to the same
	// invoice that works for a week, never the dead one
	suspendedAt := env.Clock.Now()
	for _, late := range []time.Duration{payLinkTTL - 24*time.Hour, payLinkTTL + 30*24*time.Hour} {
		env.Clock.Set(open.DueAt.Add(late))
		now := env.Clock.Now()
		if _, err := parseLink(env.Deps.Config.LinkSecrets(), pathAfter(t, link, "/public/v1/billing/pay/"), tokenPay, now); (err == nil) != (late < payLinkTTL) {
			t.Fatalf("the notice's link %v after the due date: %v", late, err)
		}
		pay, ok, err := (port{s: h.s}).SuspendedPayment(h.ctx, demo.ID)
		if err != nil || !ok || pay.URL == link || pay.InvoiceNumber != open.Number {
			t.Fatalf("%v after the due date: %+v ok %v err %v", late, pay, ok, err)
		}
		c, err := parseLink(env.Deps.Config.LinkSecrets(), pathAfter(t, pay.URL, "/public/v1/billing/pay/"), tokenPay, now.Add(signInPayLinkTTL))
		if err != nil || c.T != demo.ID || c.I != open.ID {
			t.Fatalf("%v after the due date, the fresh link %+v %v", late, c, err)
		}
	}
	env.Clock.Set(suspendedAt)
	if pay, ok, err := (port{s: h.s}).SuspendedPayment(h.ctx, demo.ID); err != nil || !ok || pay.URL != link {
		t.Fatalf("back within the notice link's life: %+v ok %v err %v", pay, ok, err)
	}

	// another member: no link (only the owner pays Owletly)
	if p := refused(login(sales, ""), "no_workspace"); p.PayURL != "" {
		t.Fatalf("sales %+v", p)
	}
	if p := refused(login(sales, seed.DemoTenantSlug), "not_a_member"); p.PayURL != "" {
		t.Fatalf("sales by slug %+v", p)
	}

	// an owner who also owns an active workspace signs in to that one: the session lists the suspended workspace apart,
	// and switching to it (how the console reaches it) answers with the same link
	membership := func(sql string) {
		t.Helper()
		if err := env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(h.ctx, sql, env.Tenant, owner)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	membership(`INSERT INTO identity.memberships (id, tenant_id, user_id, roles, created_at, updated_at)
		SELECT gen_random_uuid(), $1, id, ARRAY['owner'], now(), now() FROM identity.users WHERE email = $2`)
	srec := login(owner, "")
	testkit.Status(t, srec, 200)
	other := testkit.JSON[struct {
		AccessToken         string `json:"access_token"`
		SuspendedWorkspaces []struct {
			ID uuid.UUID `json:"id"`
		} `json:"suspended_workspaces"`
	}](t, srec)
	if len(other.SuspendedWorkspaces) != 1 || other.SuspendedWorkspaces[0].ID != demo.ID {
		t.Fatalf("an owner with another workspace %s", srec.Body)
	}
	if p := refused(h.do("POST", "/v1/identity/auth/switch-tenant", other.AccessToken, map[string]any{"tenant_id": demo.ID}), "tenant_suspended"); p.PayURL != link ||
		p.PayVia != contracts.PayViaPayLink || p.InvoiceNumber != open.Number {
		t.Fatalf("switch to the suspended workspace %+v", p)
	}
	membership(`DELETE FROM identity.memberships WHERE tenant_id = $1 AND user_id = (SELECT id FROM identity.users WHERE email = $2)`)

	// the link works without a session; paying it reactivates the workspace and the owner signs in again
	rec := h.do("GET", "/public/v1/billing/pay/"+pathAfter(t, link, "/public/v1/billing/pay/"), "", nil)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), payment.SimPagePath) {
		t.Fatalf("pay link %d %s", rec.Code, rec.Header().Get("Location"))
	}
	h.complete(payment.NameBkash, rec.Header().Get("Location"), payment.OutcomeApprove)
	if h.tenantRow(demo.ID).Status != tenancy.StatusActive {
		t.Fatalf("not reactivated: %+v", h.sub(demo.ID))
	}
	testkit.Status(t, login(owner, ""), 200)

	// an operator suspension is not billing's: paying would not lift it, so no link
	st := tenancy.StatusSuspended
	if _, _, err := env.Deps.Platform.Tenancy.UpdateTenant(h.ctx, demo.ID, tenancy.TenantPatch{Status: &st}); err != nil {
		t.Fatal(err)
	}
	if p := refused(login(owner, ""), "tenant_suspended"); p.PayURL != "" || p.PayVia != "" || p.Workspace != seed.DemoTenantSlug ||
		!strings.Contains(p.Detail, "contact Owletly support") {
		t.Fatalf("operator suspension %+v", p)
	}
	if _, ok, err := (port{s: h.s}).SuspendedPayment(h.ctx, demo.ID); ok || err != nil {
		t.Fatalf("operator suspension: ok %v err %v", ok, err)
	}

	// without billing's extension (a fake port) identity still names the suspension, with no link
	ports.Replace[contracts.Billing](env.Deps.Ports, struct{ contracts.Billing }{port{s: h.s}})
	if p := refused(login(owner, ""), "tenant_suspended"); p.PayURL != "" {
		t.Fatalf("without the extension %+v", p)
	}
}

// BUG-0438 on the card rail: a card renewal that failed until suspension is paid through a fresh customer portal
// session (as POST /invoices/{id}/pay does), one waiting for 3-D Secure through the provider's confirmation page.
func TestSuspendedPaymentOnTheCardRail(t *testing.T) {
	h := newHarness(t)
	pt := port{s: h.s}
	for _, tc := range []struct {
		renew, via string
	}{{payment.RenewFailed, contracts.PayViaCardPortal}, {payment.RenewActionRequired, contracts.PayViaConfirmCard}} {
		au := h.tenant("AU", "AUD")
		rec := h.do("POST", "/v1/billing/subscription/checkout", h.token(au), map[string]any{"plan_code": "growth"})
		testkit.Status(t, rec, 200)
		h.complete(payment.NameStripe, testkit.JSON[CheckoutResult](t, rec).NextAction.URL, payment.OutcomeApprove)
		sub := h.sub(au)
		stripeSim := h.sim(payment.NameStripe)
		if _, err := stripeSim.Renew(h.ctx, sub.ProviderSubscriptionID, payment.RenewPaid); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := pt.SuspendedPayment(h.ctx, au); ok || err != nil {
			t.Fatalf("%s: not suspended yet: ok %v err %v", tc.via, ok, err)
		}
		if _, err := stripeSim.Renew(h.ctx, sub.ProviderSubscriptionID, tc.renew); err != nil {
			t.Fatal(err)
		}
		failedAt := h.env.Clock.Now()
		for _, d := range []int{7, 14} {
			h.env.Clock.Set(failedAt.Add(time.Duration(d) * 24 * time.Hour))
			h.runDunning()
		}
		if s := h.sub(au); s.Status != StatusSuspended || !s.SuspendedByBilling {
			t.Fatalf("%s: not suspended %+v", tc.via, s)
		}
		pay, ok, err := pt.SuspendedPayment(h.ctx, au)
		if err != nil || !ok || pay.Via != tc.via || !strings.Contains(pay.URL, payment.SimPagePath) {
			t.Fatalf("%s: %+v ok %v err %v", tc.via, pay, ok, err)
		}
		var open *Invoice
		for _, inv := range h.invoices(au) {
			if inv.Status == InvoiceOpen && inv.Kind == KindProvider {
				open = &inv
				break
			}
		}
		switch tc.via {
		case contracts.PayViaConfirmCard:
			if open == nil || pay.URL != open.ActionURL || pay.InvoiceNumber != open.Number {
				t.Fatalf("confirmation %+v open %+v", pay, open)
			}
		case contracts.PayViaCardPortal:
			ss, err := stripeSim.Session(pathAfter(t, pay.URL, payment.SimPagePath))
			if err != nil || ss.Kind != payment.SimKindPortal {
				t.Fatalf("portal %+v %v", ss, err)
			}
			// the suspension notice no longer sends the owner to the Billing page a suspended workspace cannot open
			if n := h.storedNotices(au, "suspended"); len(n) != 1 || strings.Contains(n[0].Body, "Billing page") || !strings.Contains(n[0].Body, "sign in to Owletly") {
				t.Fatalf("suspension notice %+v", n)
			}
		}
	}
}

// BUG-0453: the control plane lists a tenant's invoices from billing itself (contracts.BillingInvoices), newest first
// with the ids billing's invoice actions take, however old they are (the ops app used to fold ~7 days of events).
func TestRecentInvoicesForTheControlPlane(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	pt := port{s: h.s}
	if got, more, err := pt.RecentInvoices(h.ctx, tid, 25); err != nil || got == nil || len(got) != 0 || more {
		t.Fatalf("no invoices yet: %+v %v %v", got, more, err)
	}
	h.activate(tid, "growth") // a purchase paid through the bKash simulator
	h.env.Clock.Set(h.sub(tid).CurrentPeriodEnd)
	h.runDunning() // the renewal: open
	all := h.invoices(tid)
	got, more, err := pt.RecentInvoices(h.ctx, tid, 25)
	if err != nil || more || len(got) != 2 || len(all) != 2 {
		t.Fatalf("invoices %+v more %v err %v (billing has %d)", got, more, err, len(all))
	}
	renewal, purchase := got[0], got[1]
	if renewal.ID != all[0].ID || renewal.Kind != KindRenewal || renewal.Status != InvoiceOpen || renewal.PaidAt != nil ||
		!strings.HasPrefix(renewal.Number, "OWL-BD-") || renewal.Plan != "growth" || renewal.Currency != "BDT" ||
		renewal.AmountMinor != 499_000 || renewal.AmountDueMinor != 499_000 || !renewal.DueAt.Equal(all[0].DueAt) {
		t.Fatalf("renewal %+v", renewal)
	}
	if purchase.ID != all[1].ID || purchase.Kind != KindSubscribe || purchase.Status != InvoicePaid || purchase.PaidAt == nil ||
		purchase.PaymentRef == "" || purchase.Account != contracts.AccountBkash || purchase.Number != all[1].Number || purchase.Rail != "bkash" {
		t.Fatalf("purchase %+v", purchase)
	}
	// limits are clamped to 1..50; more says older ones exist
	if got, more, err := pt.RecentInvoices(h.ctx, tid, 1); err != nil || len(got) != 1 || !more || got[0].ID != renewal.ID {
		t.Fatalf("limit 1: %+v %v %v", got, more, err)
	}
	if got, more, err := pt.RecentInvoices(h.ctx, tid, 0); err != nil || len(got) != 1 || !more {
		t.Fatalf("limit 0: %+v %v %v", got, more, err)
	}
	if got, _, err := pt.RecentInvoices(h.ctx, tid, 10_000); err != nil || len(got) != 2 {
		t.Fatalf("limit 10000: %+v %v", got, err)
	}
	// another tenant's invoices never leak
	if got, _, err := pt.RecentInvoices(h.ctx, h.tenant("BD", "BDT"), 25); err != nil || len(got) != 0 {
		t.Fatalf("other tenant %+v %v", got, err)
	}
	// the wire names the ops app's invoice table reads
	raw, err := json.Marshal(renewal)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"id"`, `"number"`, `"kind"`, `"plan"`, `"rail"`, `"status"`, `"currency"`, `"amount_minor"`, `"period_start"`,
		`"period_end"`, `"due_at"`, `"issued_at"`, `"updated_at"`} {
		if !strings.Contains(string(raw), k+":") {
			t.Fatalf("%s missing from %s", k, raw)
		}
	}
}
