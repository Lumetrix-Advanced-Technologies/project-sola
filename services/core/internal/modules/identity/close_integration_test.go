package identity_test

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/billing"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// "Close workspace" (E7): an owner's request, confirmed from an email, scheduled 30 days later, cancellable by the
// owner or an operator until the purge starts; the purge runs on the owner connection, keeps Owletly's invoices to
// the merchant (and nothing of another workspace is touched), anonymises the tenant row and deletes the people who
// were members of nothing else.

// billingInvoice inserts a subscription and an invoice of Owletly to the workspace (what a closure must keep).
func billingInvoice(t *testing.T, env *testkit.Env, tenant uuid.UUID, number string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	now := env.Clock.Now()
	sub, inv := ids.New(), ids.New()
	err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		// billing's seed may have given the demo workspace its subscription already (one per tenant)
		if err := tx.QueryRow(ctx, `INSERT INTO billing.subscriptions (id, tenant_id, plan_code, rail, collection, status, currency, amount_minor, "interval",
			current_period_start, current_period_end, created_at, updated_at) VALUES ($1, $2, 'starter', 'simulator', 'owletly_managed', 'active', 'BDT', 150000, 'month', $3, $4, $3, $3)
			ON CONFLICT (tenant_id) DO UPDATE SET updated_at = EXCLUDED.updated_at RETURNING id`,
			sub, tenant, now, now.Add(30*24*time.Hour)).Scan(&sub); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO billing.invoices (id, tenant_id, subscription_id, number, rail, kind, plan_code, period_start, period_end, amount_minor, currency,
			status, issued_at, due_at, paid_at, legal_issuer, provider, created_at, updated_at)
			VALUES ($1, $2, $3, $4, 'simulator', 'subscribe', 'starter', $5, $6, 150000, 'BDT', 'paid', $5, $5, $5, '{"name":"Lumetrix"}', 'simulator', $5, $5)`,
			inv, tenant, sub, number, now, now.Add(30*24*time.Hour))
		return err
	})
	if err != nil {
		t.Fatalf("billing fixture: %v", err)
	}
	return inv
}

func count(t *testing.T, env *testkit.Env, q string, args ...any) int {
	t.Helper()
	var n int
	if err := env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error { return tx.QueryRow(context.Background(), q, args...).Scan(&n) }); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

// closureToken is the token of the confirmation email sent to one person.
func closureToken(t *testing.T, notes *recordingNotifier) string {
	t.Helper()
	for _, n := range notes.of("identity_closure_confirm") {
		if n.Audience != contracts.NoticeUser {
			continue
		}
		u, err := url.Parse(n.Data["action_url"])
		if err != nil || u.Path != "/settings/privacy" || u.Query().Get("closure") == "" {
			t.Fatalf("confirmation link %q: %v", n.Data["action_url"], err)
		}
		return u.Query().Get("closure")
	}
	t.Fatalf("no confirmation email: %+v", notes.sent)
	return ""
}

func TestWorkspaceClosureFlow(t *testing.T) {
	env, mod, notes := privacyEnv(t, billing.New())
	ctx := context.Background()
	owner := login(t, env, "owner@dhakathreads.test", pw)
	sales := login(t, env, "sales@dhakathreads.test", pw)
	demo := owner.Tenant.ID
	otherID, otherUser, otherToken := otherTenant(t, env)
	billingInvoice(t, env, demo, "OWL-2026-000001")
	billingInvoice(t, env, otherID, "OWL-2026-000002")
	ownerDB, err := db.Open(ctx, testkit.URL(env.DB), db.Options{Admin: true, MaxConns: 2, AppName: "privacy-test-owner"})
	if err != nil {
		t.Fatal(err)
	}
	defer ownerDB.Close()

	// only an owner; the reason is bounded
	rec := env.Do(t, "POST", "/v1/identity/privacy/closure", sales.AccessToken, map[string]string{"reason": "moving on"})
	testkit.Status(t, rec, 403)
	rec = env.Do(t, "POST", "/v1/identity/privacy/closure", owner.AccessToken, map[string]string{"reason": strings.Repeat("x", 501)})
	testkit.Status(t, rec, 400)

	// the request: pending until the emailed link is used
	rec = env.Do(t, "POST", "/v1/identity/privacy/closure", owner.AccessToken, map[string]string{"reason": "closing the shop"})
	testkit.Status(t, rec, 202)
	v := privacyOf(t, env, owner.AccessToken)
	if v.Closure == nil || v.Closure.Status != "pending_confirmation" || v.Closure.ConfirmExpiresAt == nil {
		t.Fatalf("pending view %+v", v.Closure)
	}
	token := closureToken(t, notes)
	// nothing public says whether a token exists: the wrong shape, a wrong token and a used token answer alike
	for _, bad := range []string{"", "short", strings.Repeat("A", 43)} {
		rec = env.Do(t, "POST", "/public/v1/identity/privacy/closure/confirm", "", map[string]string{"token": bad})
		testkit.Status(t, rec, 401)
		if testkit.ProblemCode(rec) != "invalid_token" {
			t.Fatalf("code %s", testkit.ProblemCode(rec))
		}
	}
	rec = env.Do(t, "POST", "/public/v1/identity/privacy/closure/confirm", "", map[string]string{"token": token})
	testkit.Status(t, rec, 200)
	rec = env.Do(t, "POST", "/public/v1/identity/privacy/closure/confirm", "", map[string]string{"token": token})
	testkit.Status(t, rec, 401)
	v = privacyOf(t, env, owner.AccessToken)
	if v.Closure == nil || v.Closure.Status != "scheduled" || v.Closure.ScheduledFor == nil || v.Closure.ConfirmedAt == nil {
		t.Fatalf("scheduled view %+v", v.Closure)
	}
	// the 30-day schedule
	if d := v.Closure.ScheduledFor.Sub(*v.Closure.ConfirmedAt); d != 30*24*time.Hour {
		t.Fatalf("scheduled %v after confirmation", d)
	}
	if !v.Closure.ScheduledFor.Equal(env.Clock.Now().Add(30 * 24 * time.Hour)) {
		t.Fatalf("scheduled_for %v, now %v", v.Closure.ScheduledFor, env.Clock.Now())
	}
	if len(notes.of("generic_alert")) < 1 || len(notes.of("identity_closure_confirm")) < 1 {
		t.Fatalf("owners not told of the schedule: %+v", notes.sent)
	}
	// a second request while one is scheduled is refused
	rec = env.Do(t, "POST", "/v1/identity/privacy/closure", owner.AccessToken, nil)
	testkit.Status(t, rec, 409)
	if testkit.ProblemCode(rec) != "closure_exists" {
		t.Fatalf("code %s", testkit.ProblemCode(rec))
	}
	// the other workspace sees no closure (RLS by design: the row is read for the caller's tenant only)
	if o := privacyOf(t, env, otherToken); o.Closure != nil {
		t.Fatalf("other tenant sees a closure %+v", o.Closure)
	}

	// not due: the purge job does nothing and the workspace works
	identity.SetPurgeDB(mod, ownerDB)
	env.Clock.Advance(29 * 24 * time.Hour)
	if err := identity.RunPurgeDue(ctx, mod); err != nil {
		t.Fatal(err)
	}
	owner = login(t, env, "owner@dhakathreads.test", pw) // the 12-hour session ended with the clock
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/me", owner.AccessToken, nil), 200)
	if v := privacyOf(t, env, owner.AccessToken); v.Closure.Status != "scheduled" {
		t.Fatalf("status %s before the day", v.Closure.Status)
	}

	// the owner cancels; everything stays
	rec = env.Do(t, "DELETE", "/v1/identity/privacy/closure", owner.AccessToken, nil)
	testkit.Status(t, rec, 200)
	if v := privacyOf(t, env, owner.AccessToken); v.Closure != nil {
		t.Fatalf("cancelled closure still shown %+v", v.Closure)
	}
	rec = env.Do(t, "DELETE", "/v1/identity/privacy/closure", owner.AccessToken, nil)
	testkit.Status(t, rec, 404)
	env.Clock.Advance(2 * 24 * time.Hour)
	if err := identity.RunPurgeDue(ctx, mod); err != nil {
		t.Fatal(err)
	}
	owner = login(t, env, "owner@dhakathreads.test", pw)
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/me", owner.AccessToken, nil), 200)

	// asked again, confirmed again; the day comes without the owner connection: the purge waits, access is closed
	notes.mu.Lock()
	notes.sent = nil
	notes.mu.Unlock()
	rec = env.Do(t, "POST", "/v1/identity/privacy/closure", owner.AccessToken, nil)
	testkit.Status(t, rec, 202)
	rec = env.Do(t, "POST", "/public/v1/identity/privacy/closure/confirm", "", map[string]string{"token": closureToken(t, notes)})
	testkit.Status(t, rec, 200)
	identity.SetPurgeUnavailable(mod)
	env.Clock.Advance(30*24*time.Hour + time.Minute)
	owner = login(t, env, "owner@dhakathreads.test", pw) // signed in on the day: the purge must end this session
	if err := identity.RunPurgeDue(ctx, mod); err == nil || !strings.Contains(err.Error(), "could not be purged") {
		t.Fatalf("purge without the owner connection: %v", err)
	}
	privacy, err := ports.Get[contracts.PrivacyOps](env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	list, err := privacy.ListWorkspaceClosures(ctx, contracts.ClosureQuery{Status: []string{"purging"}})
	if err != nil || len(list) != 1 || list[0].WorkspaceID != demo || !strings.Contains(list[0].Error, "owner database connection") {
		t.Fatalf("ops view while waiting: %+v %v", list, err)
	}
	if rec := env.Do(t, "GET", "/v1/identity/me", owner.AccessToken, nil); rec.Code != 401 && rec.Code != 403 {
		t.Fatalf("access still open while purging: %d %s", rec.Code, rec.Body)
	}
	if _, err := privacy.CancelWorkspaceClosure(ctx, demo, "ops@owletly.test", "PRIV-1"); !apperr.HasCode(err, "closure_not_cancellable") {
		t.Fatalf("cancel while purging: %v", err)
	}
	if count(t, env, `SELECT count(*) FROM identity.memberships WHERE tenant_id = $1`, demo) == 0 {
		t.Fatal("rows deleted without the owner connection")
	}
	// the closure row remembers the members from the moment access closed (migration 0021) ...
	if n := count(t, env, `SELECT jsonb_array_length(members) FROM identity.workspace_closures WHERE workspace_id = $1`, demo); n < 2 {
		t.Fatalf("members recorded on the closure: %d", n)
	}
	if n := count(t, env, `SELECT count(*) FROM identity.workspace_closures WHERE workspace_id = $1
		AND members @> '[{"email": "owner@dhakathreads.test", "owner": true}]'`, demo); n != 1 {
		t.Fatal("the owner is not recorded as one on the closure")
	}
	// ... so a worker that died between deleting the rows and deleting the people still finishes the job on the retry
	if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM identity.memberships WHERE tenant_id = $1`, demo)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// with the owner connection the purge resumes: every row gone but Owletly's invoices, the tenant anonymised
	invoices := count(t, env, `SELECT count(*) FROM billing.invoices WHERE tenant_id = $1`, demo) // the seed's and the fixture's
	identity.SetPurgeDB(mod, ownerDB)
	if err := identity.RunPurgeDue(ctx, mod); err != nil {
		t.Fatal(err)
	}
	list, err = privacy.ListWorkspaceClosures(ctx, contracts.ClosureQuery{})
	if err != nil || len(list) != 1 || list[0].Status != "done" || list[0].RowsDeleted == 0 || list[0].Error != "" || list[0].ExecutedAt == nil {
		t.Fatalf("ops view after the purge: %+v %v", list, err)
	}
	kept := strings.Join(list[0].Kept, ",")
	if !strings.Contains(kept, "billing.invoices") || !strings.Contains(kept, "billing.subscriptions") {
		t.Fatalf("kept %s", kept)
	}
	if n := count(t, env, `SELECT count(*) FROM identity.memberships WHERE tenant_id = $1`, demo); n != 0 {
		t.Fatalf("memberships left: %d", n)
	}
	if n := count(t, env, `SELECT count(*) FROM identity.companies WHERE tenant_id = $1`, demo); n != 0 {
		t.Fatalf("companies left: %d", n)
	}
	if n := count(t, env, `SELECT count(*) FROM billing.invoices WHERE tenant_id = $1`, demo); n != invoices || n == 0 {
		t.Fatalf("Owletly's invoices to the merchant must stay: %d of %d", n, invoices)
	}
	if n := count(t, env, `SELECT count(*) FROM billing.subscriptions WHERE tenant_id = $1`, demo); n != 1 {
		t.Fatalf("the invoice's subscription must stay: %d", n)
	}
	if n := count(t, env, `SELECT count(*) FROM identity.users WHERE email IN ('owner@dhakathreads.test', 'sales@dhakathreads.test')`); n != 0 {
		t.Fatalf("members of nothing else must go: %d", n)
	}
	if n := count(t, env, `SELECT count(*) FROM identity.users WHERE is_platform_admin`); n == 0 {
		t.Fatal("the platform operator must stay")
	}
	if n := count(t, env, `SELECT jsonb_array_length(members) FROM identity.workspace_closures WHERE workspace_id = $1`, demo); n != 0 {
		t.Fatalf("the closure row keeps the members after the purge: %d", n)
	}
	var name, slug, status string
	if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT name, slug::text, status FROM platform.tenants WHERE id = $1`, demo).Scan(&name, &slug, &status)
	}); err != nil {
		t.Fatalf("tenant row must stay (kept rows reference it): %v", err)
	}
	if name != "Closed workspace" || slug == "dhaka-threads" || status != "archived" {
		t.Fatalf("tenant after the purge: %q %q %q", name, slug, status)
	}
	// the other workspace is untouched
	if n := count(t, env, `SELECT count(*) FROM identity.memberships WHERE tenant_id = $1 AND user_id = $2`, otherID, otherUser); n != 1 {
		t.Fatalf("other tenant's membership: %d", n)
	}
	if n := count(t, env, `SELECT count(*) FROM billing.invoices WHERE tenant_id = $1`, otherID); n != 1 {
		t.Fatalf("other tenant's invoice: %d", n)
	}
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/privacy", env.TokenFor(t, otherID, otherUser, "owner"), nil), 200) // a fresh token: the clock moved
	// the former owners were told by email (their rows are gone, so by address)
	var told []string
	for _, n := range notes.of("generic_alert") {
		if n.Audience == contracts.NoticeEmail {
			told = append(told, n.Email)
		}
	}
	if len(told) != 1 || told[0] != "owner@dhakathreads.test" {
		t.Fatalf("owners told: %v", told)
	}
	// a second run changes nothing
	if err := identity.RunPurgeDue(ctx, mod); err != nil {
		t.Fatal(err)
	}
	if n := count(t, env, `SELECT count(*) FROM platform.audit_log WHERE tenant_id = $1 AND action = 'identity.workspace.closed'`, demo); n != 1 {
		t.Fatalf("closed audit rows: %d", n)
	}
}

func TestWorkspaceClosureCancelledByOperator(t *testing.T) {
	env, _, notes := privacyEnv(t)
	ctx := context.Background()
	owner := login(t, env, "owner@dhakathreads.test", pw)
	rec := env.Do(t, "POST", "/v1/identity/privacy/closure", owner.AccessToken, nil)
	testkit.Status(t, rec, 202)
	// the emailed link stops working after 24 hours; the owner asks again and gets a fresh one
	stale := closureToken(t, notes)
	env.Clock.Advance(25 * time.Hour)
	rec = env.Do(t, "POST", "/public/v1/identity/privacy/closure/confirm", "", map[string]string{"token": stale})
	testkit.Status(t, rec, 401)
	owner = login(t, env, "owner@dhakathreads.test", pw) // the 12-hour session ended with the clock
	rec = env.Do(t, "POST", "/v1/identity/privacy/closure", owner.AccessToken, nil)
	testkit.Status(t, rec, 202)
	tokens := 0
	for _, n := range notes.of("identity_closure_confirm") {
		if n.Audience == contracts.NoticeUser {
			tokens++
		}
	}
	if tokens != 2 {
		t.Fatalf("confirmation emails %d", tokens)
	}
	fresh := notes.of("identity_closure_confirm")[len(notes.of("identity_closure_confirm"))-1]
	u, _ := url.Parse(fresh.Data["action_url"])
	rec = env.Do(t, "POST", "/public/v1/identity/privacy/closure/confirm", "", map[string]string{"token": u.Query().Get("closure")})
	testkit.Status(t, rec, 200)

	privacy, err := ports.Get[contracts.PrivacyOps](env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := privacy.CancelWorkspaceClosure(ctx, owner.Tenant.ID, "", ""); err == nil {
		t.Fatal("who and why are required")
	}
	c, err := privacy.CancelWorkspaceClosure(ctx, owner.Tenant.ID, "ops@owletly.test", "owner wrote to privacy@ (PRIV-7)")
	if err != nil || c.Status != "cancelled" || c.CancelledBy != "operator:ops@owletly.test" || c.CancelReason == "" {
		t.Fatalf("operator cancel: %+v %v", c, err)
	}
	if v := privacyOf(t, env, owner.AccessToken); v.Closure != nil {
		t.Fatalf("cancelled closure shown %+v", v.Closure)
	}
	if _, err := privacy.CancelWorkspaceClosure(ctx, owner.Tenant.ID, "ops@owletly.test", "again"); !apperr.IsNotFound(err) {
		t.Fatalf("cancel twice: %v", err)
	}
	// the owner may ask again afterwards
	rec = env.Do(t, "POST", "/v1/identity/privacy/closure", owner.AccessToken, nil)
	testkit.Status(t, rec, 202)
	exports, err := privacy.ListWorkspaceExports(ctx, 10)
	if err != nil || len(exports) != 0 {
		t.Fatalf("exports %+v %v", exports, err)
	}
	// the merchant is told who cancelled only as "operator"
	rec = env.Do(t, "DELETE", "/v1/identity/privacy/closure", owner.AccessToken, nil)
	testkit.Status(t, rec, 200)
	if out := testkit.JSON[map[string]any](t, rec); out["cancelled_by"] != "owner" {
		t.Fatalf("cancelled_by %v", out["cancelled_by"])
	}
}
