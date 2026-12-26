package crm_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// A pepper rotation (ADR-0010 §4, beta E10): contacts carry the version of the pepper their pseudonym was derived
// with; after OWLETLY_PII_PEPPER gains a new first entry, the rewrap job re-derives every contact with a phone and
// stamps the new version, idempotently, across workspaces; an erased contact (no phone) keeps its old pseudonym and is
// counted, not touched; a contact created after the rotation already carries the new version; the global action runs
// the same rewrap now and reports what is left.
func TestPepperRotationRewrapsContacts(t *testing.T) {
	pepper1, pepper2 := strings.Repeat("1", 40), strings.Repeat("2", 40)
	env := testkit.NewWith(t, []module.Module{crm.New()}, []testkit.Option{testkit.WithConfig(func(c *config.Config) {
		c.PIIPepper, c.PIIPepperVersion, c.PIIPeppers = pepper1, 1, []config.Pepper{{Version: 1, Secret: pepper1}}
	})})
	owner := env.Token(t)
	a := createContact(t, env, owner, map[string]any{"name": "Rina Akter", "phone": "01711500071"})
	b := createContact(t, env, owner, map[string]any{"name": "Kamal Hossain", "phone": "01711500072"})
	erased := createContact(t, env, owner, map[string]any{"name": "Gone Person", "phone": "01711500073"})
	noPhone := createContact(t, env, owner, map[string]any{"name": "Company Ltd", "kind": "company"})
	testkit.Status(t, env.Do(t, "POST", "/v1/crm/contacts/"+erased.ID.String()+"/erase", owner, map[string]any{"reason": "asked"}), 200)
	// a second workspace: the rewrap is platform-wide
	other := testkit.NewTenant(t, env.DB)
	otherOwner := env.TokenFor(t, other, uuid.New())
	c := createContact(t, env, otherOwner, map[string]any{"name": "Other Shop Customer", "phone": "01711500074"})

	hmac := func(pepper, phone string) string { return contracts.PhoneHMAC(pepper, "+88"+phone) }
	for _, want := range []struct {
		id      uuid.UUID
		hmac    string
		version int
	}{{a.ID, hmac(pepper1, "01711500071"), 1}, {b.ID, hmac(pepper1, "01711500072"), 1}, {erased.ID, hmac(pepper1, "01711500073"), 1},
		{c.ID, hmac(pepper1, "01711500074"), 1}, {noPhone.ID, "", 0}} {
		gotHMAC, gotVersion, _ := pseudonym(t, env, want.id)
		if gotHMAC != want.hmac || gotVersion != want.version {
			t.Fatalf("before the rotation %s: hmac %q v%d, want %q v%d", want.id, gotHMAC, gotVersion, want.hmac, want.version)
		}
	}
	// the created event carried the version too
	created := outbox(t, env, env.Tenant, crm.EventContactCreated)
	if len(created) < 3 || created[0]["pepper_version"] != float64(1) || created[0]["phone_hmac"] != hmac(pepper1, "01711500071") {
		t.Fatalf("contact.created payload: %v", created)
	}

	// the rotation: the new pepper first, the old one kept behind it, and a restart (the same database, a fresh
	// process reading the new configuration)
	env = restart(t, env, func(c *config.Config) {
		c.PIIPepper, c.PIIPepperVersion = pepper2, 2
		c.PIIPeppers = []config.Pepper{{Version: 2, Secret: pepper2}, {Version: 1, Secret: pepper1}}
	})
	d := createContact(t, env, owner, map[string]any{"name": "New After Rotation", "phone": "01711500075"})
	if h, v, _ := pseudonym(t, env, d.ID); h != hmac(pepper2, "01711500075") || v != 2 {
		t.Fatalf("a contact created after the rotation: hmac %q v%d", h, v)
	}

	// the hourly job (enqueued at every worker start) rewraps everything with a phone
	if _, err := env.Deps.Jobs.Enqueue(ctx, jobs.Job{Kind: "crm.pepper_rewrap", RunAt: env.Clock.Now()}); err != nil {
		t.Fatal(err)
	}
	if n := env.RunJobs(t, "crm.pepper_rewrap"); n != 1 {
		t.Fatalf("job runs = %d", n)
	}
	for _, want := range []struct {
		id      uuid.UUID
		hmac    string
		version int
	}{{a.ID, hmac(pepper2, "01711500071"), 2}, {b.ID, hmac(pepper2, "01711500072"), 2}, {c.ID, hmac(pepper2, "01711500074"), 2},
		{d.ID, hmac(pepper2, "01711500075"), 2}, {erased.ID, hmac(pepper1, "01711500073"), 1}, {noPhone.ID, "", 0}} {
		gotHMAC, gotVersion, _ := pseudonym(t, env, want.id)
		if gotHMAC != want.hmac || gotVersion != want.version {
			t.Fatalf("after the rewrap %s: hmac %q v%d, want %q v%d", want.id, gotHMAC, gotVersion, want.hmac, want.version)
		}
	}
	// the rewrap is a system write: no version bump, no updated_at change, no event
	if _, _, version := pseudonym(t, env, a.ID); version != a.Version {
		t.Fatalf("the rewrap bumped the contact version: %d → %d", a.Version, version)
	}
	if got := outbox(t, env, env.Tenant, crm.EventContactUpdated); len(got) != 0 {
		t.Fatalf("the rewrap published %d contact.updated events", len(got))
	}
	// a pseudonym derived with the new pepper by another module now finds the contact (sales events carry phone_hmac)
	orderID := uuid.New()
	publish(t, env, env.Tenant, "sales.order.delivered", env.Clock.Now(), orderEvent(orderID, nil, "SO-2001", 50000,
		map[string]any{"phone_hmac": hmac(pepper2, "01711500071"), "pepper_version": 2}))
	if got := call[crm.Contact](t, env, "GET", "/v1/crm/contacts/"+a.ID.String(), owner, nil, 200); got.Stats.OrdersCount != 1 {
		t.Fatalf("the order did not reach the rewrapped contact: %+v", got.Stats)
	}

	// the action: idempotent (nothing left to rewrap), and it names what cannot be rewrapped
	res, err := env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: crm.ActionRewrapPepper, Input: json.RawMessage(`{}`), Confirm: true}, nil)
	must.NoErr(t, err)
	out, ok := res.(crm.PepperRewrapResult)
	if !ok || out != (crm.PepperRewrapResult{CurrentVersion: 2, Rewrapped: 0, Remaining: 0, KeptOldVersion: 1}) {
		t.Fatalf("action result = %#v", res)
	}
	// and the job, run again, changes nothing and schedules no follow-up
	_, err = env.Deps.Jobs.Enqueue(ctx, jobs.Job{Kind: "crm.pepper_rewrap", RunAt: env.Clock.Now()})
	must.NoErr(t, err)
	if n := env.RunJobs(t, "crm.pepper_rewrap"); n != 1 {
		t.Fatalf("second job runs = %d", n)
	}
	if h, v, _ := pseudonym(t, env, a.ID); h != hmac(pepper2, "01711500071") || v != 2 {
		t.Fatalf("second run changed a: %q v%d", h, v)
	}
	// a phone changed by hand after the rotation is stamped by that write, not the job
	testkit.Status(t, env.Do(t, "PATCH", "/v1/crm/contacts/"+b.ID.String(), owner, map[string]any{"phone": "01711500076", "version": b.Version}), 200)
	if h, v, _ := pseudonym(t, env, b.ID); h != hmac(pepper2, "01711500076") || v != 2 {
		t.Fatalf("a phone edit: %q v%d", h, v)
	}
}

// restart builds a second process over the same database and workspace with another configuration (the modules are
// initialised again against it, as a restarted owletly-core would).
func restart(t *testing.T, env *testkit.Env, cfg func(*config.Config)) *testkit.Env {
	t.Helper()
	d := testkit.NewDeps(t, env.DB, testkit.WithConfig(cfg))
	testkit.InitModules(t, d)
	return &testkit.Env{DB: env.DB, Deps: d, Clock: testkit.Clock(d), Tenant: env.Tenant, Handler: app.NewHandler(d, nil)}
}

// pseudonym reads a contact's stored phone_hmac, pepper_version and row version straight from the table.
func pseudonym(t *testing.T, env *testkit.Env, id uuid.UUID) (string, int, int) {
	t.Helper()
	var hmac string
	var pepperVersion, version int
	err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT coalesce(phone_hmac, ''), coalesce(pepper_version, 0), version FROM crm.contacts WHERE id=$1`, id).
			Scan(&hmac, &pepperVersion, &version)
	})
	must.NoErr(t, err)
	return hmac, pepperVersion, version
}
