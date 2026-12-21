package identity_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// payLinkBilling is a Billing port with the optional contracts.SuspendedPayLink (only that method is called).
type payLinkBilling struct {
	contracts.Billing
	pay   map[uuid.UUID]contracts.SuspendedPayment
	err   error
	asked []uuid.UUID
}

func (f *payLinkBilling) SuspendedPayment(_ context.Context, tenantID uuid.UUID) (contracts.SuspendedPayment, bool, error) {
	f.asked = append(f.asked, tenantID)
	if f.err != nil {
		return contracts.SuspendedPayment{}, false, f.err
	}
	p, ok := f.pay[tenantID]
	return p, ok, nil
}

// refusedSignIn is a refused sign-in or switch as identity answers it (problem members included).
type refusedSignIn struct {
	Code          string        `json:"code"`
	Detail        string        `json:"detail"`
	AccessToken   string        `json:"access_token"`
	Workspace     string        `json:"workspace"`
	PayURL        string        `json:"pay_url"`
	PayVia        string        `json:"pay_via"`
	InvoiceNumber string        `json:"invoice_number"`
	Amount        *money.Amount `json:"amount"`
	// SuspendedWorkspaces: all the owner's suspended workspaces (BUG-0987)
	SuspendedWorkspaces []workspace `json:"suspended_workspaces"`
}

// workspaces is a session or GET /me as far as its workspaces go.
type workspaces struct {
	AccessToken string `json:"access_token"`
	Tenant      *struct {
		ID uuid.UUID `json:"id"`
	} `json:"tenant"`
	Tenants             []workspace `json:"tenants"`
	SuspendedWorkspaces []workspace `json:"suspended_workspaces"`
}

type workspace struct {
	ID    uuid.UUID `json:"id"`
	Slug  string    `json:"slug"`
	Name  string    `json:"name"`
	Roles []string  `json:"roles"`
}

// only reports whether ws is exactly the one workspace id.
func only(ws []workspace, id uuid.UUID) bool { return len(ws) == 1 && ws[0].ID == id }

// BUG-0438: the owner of a suspended workspace gets no session for it (the platform guard refuses every /v1 route of
// it, billing's included). Login (default or by slug) and switch-tenant (by slug or id) answer 403 tenant_suspended
// naming the workspace and, when billing says how to pay (contracts.SuspendedPayLink), the link — never a token. Other
// members keep no_workspace / not_a_member; without billing, or when it fails or has no link, there is no pay_url.
func TestSuspendedOwnerIsToldWhereToPay(t *testing.T) {
	env := seeded(t)
	ctx := t.Context()
	demo, err := env.Deps.Platform.Tenancy.TenantBySlug(ctx, seed.DemoTenantSlug)
	if err != nil {
		t.Fatal(err)
	}
	owner, sales := "owner@dhakathreads.test", "sales@dhakathreads.test"
	before := login(t, env, owner, pw)
	// the owner also owns a second, active workspace (joined after the demo, so the demo is their default)
	if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO identity.memberships (id, tenant_id, user_id, roles, created_at, updated_at)
			SELECT $1, $2, user_id, ARRAY['owner'], now(), now() FROM identity.memberships WHERE tenant_id = $3 AND 'owner' = ANY(roles)
			AND user_id = (SELECT id FROM identity.users WHERE email = $4)`, ids.New(), env.Tenant, demo.ID, owner)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if before.Tenant == nil || before.Tenant.Slug != seed.DemoTenantSlug {
		t.Fatalf("before the suspension the owner signs in to the demo: %+v", before.Tenant)
	}
	st := tenancy.StatusSuspended
	if _, _, err := env.Deps.Platform.Tenancy.UpdateTenant(ctx, demo.ID, tenancy.TenantPatch{Status: &st}); err != nil {
		t.Fatal(err)
	}

	do := func(path, token string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		return env.Do(t, "POST", path, token, body)
	}
	signIn := func(email, slug string) *httptest.ResponseRecorder {
		t.Helper()
		return do("/public/v1/identity/auth/login", "", map[string]any{"email": email, "password": pw, "tenant_slug": slug})
	}
	refused := func(rec *httptest.ResponseRecorder, code string) refusedSignIn {
		t.Helper()
		p := testkit.JSON[refusedSignIn](t, rec)
		if rec.Code != http.StatusForbidden || p.Code != code || p.AccessToken != "" {
			t.Fatalf("want 403 %s without a token: %d %s", code, rec.Code, rec.Body)
		}
		return p
	}

	// the owner's default sign-in skips the suspended demo for the active workspace, and the session and GET /me list
	// the demo apart: the console offers it (switching to it is how the owner reaches the pay link below)
	rec := signIn(owner, "")
	testkit.Status(t, rec, 200)
	sess := testkit.JSON[workspaces](t, rec)
	if sess.Tenant == nil || sess.Tenant.ID != env.Tenant || !only(sess.Tenants, env.Tenant) || !only(sess.SuspendedWorkspaces, demo.ID) ||
		sess.SuspendedWorkspaces[0].Slug != seed.DemoTenantSlug || sess.SuspendedWorkspaces[0].Name != demo.Name {
		t.Fatalf("default sign-in %s", rec.Body)
	}
	rec = env.Do(t, "GET", "/v1/identity/me", sess.AccessToken, nil)
	testkit.Status(t, rec, 200)
	if m := testkit.JSON[workspaces](t, rec); !only(m.Tenants, env.Tenant) || !only(m.SuspendedWorkspaces, demo.ID) || m.SuspendedWorkspaces[0].Slug != seed.DemoTenantSlug {
		t.Fatalf("me %s", rec.Body)
	}
	toDemo := []func() *httptest.ResponseRecorder{
		func() *httptest.ResponseRecorder { return signIn(owner, seed.DemoTenantSlug) },
		func() *httptest.ResponseRecorder {
			return do("/v1/identity/auth/switch-tenant", sess.AccessToken, map[string]any{"tenant_slug": seed.DemoTenantSlug})
		},
		func() *httptest.ResponseRecorder {
			return do("/v1/identity/auth/switch-tenant", sess.AccessToken, map[string]any{"tenant_id": demo.ID})
		},
	}

	// no billing registered: the suspension is named, with no link
	for i, req := range toDemo {
		if p := refused(req(), "tenant_suspended"); p.PayURL != "" || p.Workspace != seed.DemoTenantSlug || !strings.Contains(p.Detail, "contact Owletly support") {
			t.Fatalf("without billing (%d) %+v", i, p)
		}
	}

	// billing suspended it for an unpaid invoice: the owner gets the notice's link
	amt := money.New(499_000, "BDT")
	fake := &payLinkBilling{pay: map[uuid.UUID]contracts.SuspendedPayment{demo.ID: {URL: "https://api.owletly.test/public/v1/billing/pay/tok",
		Via: contracts.PayViaPayLink, InvoiceNumber: "OWL-BD-2026-000042", Amount: &amt}}}
	ports.Replace[contracts.Billing](env.Deps.Ports, fake)
	for i, req := range toDemo {
		p := refused(req(), "tenant_suspended")
		if p.PayURL != "https://api.owletly.test/public/v1/billing/pay/tok" || p.PayVia != contracts.PayViaPayLink || p.Workspace != seed.DemoTenantSlug ||
			p.InvoiceNumber != "OWL-BD-2026-000042" || p.Amount == nil || p.Amount.Minor != 499_000 || p.Amount.Currency != "BDT" ||
			!strings.Contains(p.Detail, "unpaid Owletly invoice") {
			t.Fatalf("owner (%d) %+v", i, p)
		}
	}
	for _, tid := range fake.asked {
		if tid != demo.ID {
			t.Fatalf("billing was asked about %s", tid)
		}
	}
	// a switch into the active workspace is unaffected (and still lists the demo apart)
	rec = do("/v1/identity/auth/switch-tenant", sess.AccessToken, map[string]any{"tenant_id": env.Tenant})
	testkit.Status(t, rec, 200)
	if sw := testkit.JSON[workspaces](t, rec); !only(sw.SuspendedWorkspaces, demo.ID) {
		t.Fatalf("switch %s", rec.Body)
	}

	// another member of the suspended workspace: no link, and billing is not even asked
	asked := len(fake.asked)
	if p := refused(signIn(sales, ""), "no_workspace"); p.PayURL != "" || p.Workspace != "" {
		t.Fatalf("sales %+v", p)
	}
	if p := refused(signIn(sales, seed.DemoTenantSlug), "not_a_member"); p.PayURL != "" {
		t.Fatalf("sales by slug %+v", p)
	}
	if len(fake.asked) != asked {
		t.Fatal("billing was asked for a non-owner")
	}

	// billing has no link (an operator suspension) or fails: named, with no link
	fake.pay = nil
	if p := refused(signIn(owner, seed.DemoTenantSlug), "tenant_suspended"); p.PayURL != "" || p.PayVia != "" {
		t.Fatalf("no link %+v", p)
	}
	fake.err = errors.New("billing database down")
	if p := refused(signIn(owner, seed.DemoTenantSlug), "tenant_suspended"); p.PayURL != "" || !strings.Contains(p.Detail, "contact Owletly support") {
		t.Fatalf("billing failing %+v", p)
	}

	// a member who is not the owner is not told about it, even with an active workspace to sign in to
	if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO identity.memberships (id, tenant_id, user_id, roles, created_at, updated_at)
			SELECT $1, $2, id, ARRAY['sales'], now(), now() FROM identity.users WHERE email = $3`, ids.New(), env.Tenant, sales)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	rec = signIn(sales, "")
	testkit.Status(t, rec, 200)
	if ss := testkit.JSON[workspaces](t, rec); !only(ss.Tenants, env.Tenant) || ss.SuspendedWorkspaces == nil || len(ss.SuspendedWorkspaces) != 0 {
		t.Fatalf("sales with an active workspace %s", rec.Body)
	}

	// reactivated: the demo is a workspace like any other again
	act := tenancy.StatusActive
	if _, _, err := env.Deps.Platform.Tenancy.UpdateTenant(ctx, demo.ID, tenancy.TenantPatch{Status: &act}); err != nil {
		t.Fatal(err)
	}
	rec = signIn(owner, "")
	testkit.Status(t, rec, 200)
	if again := testkit.JSON[workspaces](t, rec); len(again.Tenants) != 2 || again.SuspendedWorkspaces == nil || len(again.SuspendedWorkspaces) != 0 {
		t.Fatalf("after reactivation %s", rec.Body)
	}
}

// BUG-0987: an owner whose workspaces are all suspended, the oldest by the Owletly team (no link) and a newer one by
// billing for non-payment, signs in without tenant_slug (the console never sends one). The refusal names the one billing
// can link a payment for, not the oldest, and lists every suspended workspace so a sign-in by slug reaches each; with
// no link anywhere it names the oldest and points to support.
func TestSuspendedOwnerOfOnlySuspendedWorkspacesIsShownThePayLink(t *testing.T) {
	env := seeded(t)
	ctx := t.Context()
	demo, err := env.Deps.Platform.Tenancy.TenantBySlug(ctx, seed.DemoTenantSlug)
	if err != nil {
		t.Fatal(err)
	}
	newer, err := env.Deps.Platform.Tenancy.GetTenant(ctx, env.Tenant)
	if err != nil {
		t.Fatal(err)
	}
	owner := "owner@dhakathreads.test"
	// the demo's owner also owns env.Tenant, joined after the demo (so the demo is the oldest membership)
	if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO identity.memberships (id, tenant_id, user_id, roles, created_at, updated_at)
			SELECT $1, $2, id, ARRAY['owner'], now(), now() FROM identity.users WHERE email = $3`, ids.New(), env.Tenant, owner)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	st := tenancy.StatusSuspended
	for _, id := range []uuid.UUID{demo.ID, env.Tenant} {
		if _, _, err := env.Deps.Platform.Tenancy.UpdateTenant(ctx, id, tenancy.TenantPatch{Status: &st}); err != nil {
			t.Fatal(err)
		}
	}
	signIn := func(slug string) refusedSignIn {
		t.Helper()
		rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]any{"email": owner, "password": pw, "tenant_slug": slug})
		p := testkit.JSON[refusedSignIn](t, rec)
		if rec.Code != http.StatusForbidden || p.Code != "tenant_suspended" || p.AccessToken != "" {
			t.Fatalf("want 403 tenant_suspended without a token: %d %s", rec.Code, rec.Body)
		}
		if len(p.SuspendedWorkspaces) != 2 || p.SuspendedWorkspaces[0].ID != demo.ID || p.SuspendedWorkspaces[0].Slug != demo.Slug ||
			p.SuspendedWorkspaces[1].ID != env.Tenant || p.SuspendedWorkspaces[1].Slug != newer.Slug || p.SuspendedWorkspaces[1].Name != newer.Name {
			t.Fatalf("suspended_workspaces lists both, oldest first: %+v", p.SuspendedWorkspaces)
		}
		return p
	}

	// billing suspended only the newer one: its link, although the demo is older
	link := "https://api.owletly.test/public/v1/billing/pay/newer"
	fake := &payLinkBilling{pay: map[uuid.UUID]contracts.SuspendedPayment{env.Tenant: {URL: link, Via: contracts.PayViaPayLink,
		InvoiceNumber: "OWL-BD-2026-000077"}}}
	ports.Replace[contracts.Billing](env.Deps.Ports, fake)
	if p := signIn(""); p.Workspace != newer.Slug || p.PayURL != link || p.PayVia != contracts.PayViaPayLink ||
		p.InvoiceNumber != "OWL-BD-2026-000077" || !strings.Contains(p.Detail, "unpaid Owletly invoice") {
		t.Fatalf("default sign-in %+v", p)
	}
	if len(fake.asked) != 2 || fake.asked[0] != demo.ID || fake.asked[1] != env.Tenant {
		t.Fatalf("billing asked about %v, want the demo then the newer one", fake.asked)
	}
	// the demo by slug: named, with no link (an Owletly team suspension); billing is asked about it alone
	fake.asked = nil
	if p := signIn(demo.Slug); p.Workspace != demo.Slug || p.PayURL != "" || !strings.Contains(p.Detail, "contact Owletly support") {
		t.Fatalf("demo by slug %+v", p)
	}
	if len(fake.asked) != 1 || fake.asked[0] != demo.ID {
		t.Fatalf("billing asked about %v for a sign-in by slug", fake.asked)
	}

	// both have a link: the oldest
	fake.pay[demo.ID] = contracts.SuspendedPayment{URL: "https://api.owletly.test/public/v1/billing/pay/demo", Via: contracts.PayViaPayLink}
	if p := signIn(""); p.Workspace != demo.Slug || p.PayURL != "https://api.owletly.test/public/v1/billing/pay/demo" {
		t.Fatalf("both linked %+v", p)
	}

	// no link anywhere: the oldest, pointing to support
	fake.pay = nil
	if p := signIn(""); p.Workspace != demo.Slug || p.PayURL != "" || p.PayVia != "" || !strings.Contains(p.Detail, "contact Owletly support") {
		t.Fatalf("no link %+v", p)
	}
}

// BUG-0988: identity's refusal of a non-active workspace always names it. A platform admin who is a non-owner member of
// a workspace suspended while they were signed in elsewhere (or no member at all) is refused 403 tenant_suspended with
// workspace and no pay link (only the owner pays), so the console shows "this workspace is suspended" and not "this
// session's workspace was suspended". Only the platform guard, refusing a session whose own workspace is suspended,
// answers without a workspace.
func TestPlatformAdminSwitchIntoSuspendedWorkspaceNamesIt(t *testing.T) {
	env := seeded(t)
	ctx := t.Context()
	member, err := env.Deps.Platform.Tenancy.GetTenant(ctx, env.Tenant)
	if err != nil {
		t.Fatal(err)
	}
	stranger, err := env.Deps.Platform.Tenancy.GetTenant(ctx, testkit.NewTenant(t, env.DB))
	if err != nil {
		t.Fatal(err)
	}
	// the operator is a sales member (not an owner) of env.Tenant
	if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO identity.memberships (id, tenant_id, user_id, roles, created_at, updated_at)
			SELECT $1, $2, id, ARRAY['sales'], now(), now() FROM identity.users WHERE email = $3`, ids.New(), env.Tenant, identity.PlatformAdminEmail)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ops := login(t, env, identity.PlatformAdminEmail, pw)
	// support access: the operator works in the demo, which stays active
	rec := env.Do(t, "POST", "/v1/identity/auth/switch-tenant", ops.AccessToken, map[string]string{"tenant_slug": seed.DemoTenantSlug})
	testkit.Status(t, rec, 200)
	inDemo := testkit.JSON[session](t, rec)

	st := tenancy.StatusSuspended
	for _, id := range []uuid.UUID{member.ID, stranger.ID} {
		if _, _, err := env.Deps.Platform.Tenancy.UpdateTenant(ctx, id, tenancy.TenantPatch{Status: &st}); err != nil {
			t.Fatal(err)
		}
	}
	// billing would link a payment for both: never shown to anyone but the owner
	fake := &payLinkBilling{pay: map[uuid.UUID]contracts.SuspendedPayment{
		member.ID:   {URL: "https://api.owletly.test/public/v1/billing/pay/m", Via: contracts.PayViaPayLink},
		stranger.ID: {URL: "https://api.owletly.test/public/v1/billing/pay/s", Via: contracts.PayViaPayLink}}}
	ports.Replace[contracts.Billing](env.Deps.Ports, fake)

	refused := func(rec *httptest.ResponseRecorder, slug string) {
		t.Helper()
		p := testkit.JSON[refusedSignIn](t, rec)
		if rec.Code != http.StatusForbidden || p.Code != "tenant_suspended" || p.AccessToken != "" || p.Workspace != slug || p.PayURL != "" {
			t.Fatalf("want 403 tenant_suspended naming %s, without a token or a link: %d %s", slug, rec.Code, rec.Body)
		}
	}
	for _, tn := range []tenancy.Tenant{member, stranger} {
		refused(env.Do(t, "POST", "/v1/identity/auth/switch-tenant", inDemo.AccessToken, map[string]any{"tenant_id": tn.ID}), tn.Slug)
		refused(env.Do(t, "POST", "/v1/identity/auth/switch-tenant", inDemo.AccessToken, map[string]any{"tenant_slug": tn.Slug}), tn.Slug)
		refused(env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]any{"email": identity.PlatformAdminEmail, "password": pw,
			"tenant_slug": tn.Slug}), tn.Slug)
	}
	if len(fake.asked) != 0 {
		t.Fatalf("billing was asked about %v for an operator", fake.asked)
	}
	// the demo session is unaffected
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/me", inDemo.AccessToken, nil), 200)

	// the session's own workspace suspended: the platform guard refuses every switch, naming no workspace
	if _, _, err := env.Deps.Platform.Tenancy.UpdateTenant(ctx, inDemo.Tenant.ID, tenancy.TenantPatch{Status: &st}); err != nil {
		t.Fatal(err)
	}
	other := testkit.NewTenant(t, env.DB)
	rec = env.Do(t, "POST", "/v1/identity/auth/switch-tenant", inDemo.AccessToken, map[string]any{"tenant_id": other})
	if p := testkit.JSON[refusedSignIn](t, rec); rec.Code != http.StatusForbidden || p.Code != "tenant_suspended" || p.Workspace != "" {
		t.Fatalf("own workspace suspended: %d %s", rec.Code, rec.Body)
	}
}
