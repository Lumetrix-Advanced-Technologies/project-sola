package try_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/try"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

const (
	apiBase = "/v1/try"
	pubBase = "/public/v1/try"

	uaIPhone  = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1"
	uaAndroid = "Mozilla/5.0 (Linux; Android 14; SM-A546E) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Mobile Safari/537.36"
	uaDesktop = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36"
	uaBot     = "facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php)"
)

type harness struct {
	env    *testkit.Env
	mod    module.Module
	cat    *fakeCatalog
	links  *fakeLinks
	crm    *fakeContacts
	prober *fakeProber
	tenant uuid.UUID

	hoodie, jacket contracts.Product
}

// setup builds a try environment: a real database, the real module, fake stock / checkout / crm ports and a
// scripted URL checker.
func setup(t *testing.T) *harness {
	t.Helper()
	h := &harness{cat: newFakeCatalog(), links: &fakeLinks{}, crm: newFakeContacts(), prober: newFakeProber()}
	h.mod = try.NewWithProber(h.prober)
	h.env = testkit.New(t, h.mod)
	h.tenant = h.env.Tenant
	ports.Replace[contracts.Catalog](h.env.Deps.Ports, h.cat)
	ports.Replace[contracts.Links](h.env.Deps.Ports, h.links)
	ports.Replace[contracts.Contacts](h.env.Deps.Ports, h.crm)
	h.hoodie = h.cat.add("DT-HOOD-001", "Fleece Hoodie", 189000)
	h.jacket = h.cat.add("DT-JKT-001", "Puffer Jacket", 345000)
	return h
}

// set overrides tenant settings (merging into what is already overridden).
func (h *harness) set(t *testing.T, kv map[string]any) {
	t.Helper()
	h.env.MergeSettings(t, h.tenant, try.ModuleID, kv)
}

func (h *harness) flag(t *testing.T, key string, on bool) {
	t.Helper()
	if err := h.env.Deps.Flags.Set(context.Background(), &h.tenant, key, on, "test"); err != nil {
		t.Fatalf("flag %s: %v", key, err)
	}
}

// api performs an authenticated request as the given role.
func (h *harness) api(t *testing.T, role, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return h.env.Do(t, method, apiBase+path, h.env.Token(t, role), body)
}

// pub performs a public request (no credentials). headers are key, value pairs.
func (h *harness) pub(t *testing.T, method, path string, body any, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	return h.env.Do(t, method, pubBase+path, "", body, headers...)
}

// createAsset registers an asset through the API as an admin and returns it.
func (h *harness) createAsset(t *testing.T, product uuid.UUID, kind, assetURL string) try.Asset {
	t.Helper()
	rec := h.api(t, "admin", "POST", "/assets", map[string]any{"product_id": product, "kind": kind, "url": assetURL})
	return testkit.StatusJSON[try.Asset](t, rec, 201)
}

// readyAsset registers an asset and runs the validation job so it is served.
func (h *harness) readyAsset(t *testing.T, product uuid.UUID, kind, assetURL string) try.Asset {
	t.Helper()
	a := h.createAsset(t, product, kind, assetURL)
	h.env.RunJobs(t, try.JobValidateAsset)
	got := testkit.StatusJSON[try.Asset](t, h.api(t, "viewer", "GET", "/assets/"+a.ID.String(), nil), 200)
	if got.Status != try.StatusReady {
		t.Fatalf("asset %s is %s (%s), want ready", assetURL, got.Status, got.StatusReason)
	}
	return got
}

// shareLink issues a link through the API and returns it (with its url and token).
func (h *harness) shareLink(t *testing.T, product uuid.UUID, extra map[string]any) try.ShareLink {
	t.Helper()
	body := map[string]any{"product_id": product}
	for k, v := range extra {
		body[k] = v
	}
	l := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links", body), 201)
	if l.Token == "" || l.URL == "" {
		t.Fatalf("a freshly issued link must carry its token and url: %+v", l)
	}
	return l
}

func (h *harness) experience(t *testing.T, token string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	return h.pub(t, "GET", "/experiences/"+token, nil, headers...)
}

// visit sends one event and returns the result.
func (h *harness) visit(t *testing.T, token string, body map[string]any, ua string) try.EventResult {
	t.Helper()
	rec := h.pub(t, "POST", "/experiences/"+token+"/events", body, "User-Agent", ua)
	return testkit.StatusJSON[try.EventResult](t, rec, 200)
}

// events returns the tenant's outbox rows whose type starts with prefix, oldest first.
func (h *harness) events(t *testing.T, prefix string) []testkit.OutboxEvent {
	t.Helper()
	return testkit.OutboxEvents(t, h.env.DB, h.tenant, prefix)
}

func count(rows []testkit.OutboxEvent, typ string) int { return testkit.CountType(rows, typ) }

// publish puts a foreign event on the bus the way its producer would (inside a tenant transaction).
func (h *harness) publish(t *testing.T, typ string, data map[string]any) {
	t.Helper()
	h.env.Publish(t, testkit.Event(t, h.tenant, typ, uuid.NewString(), data))
}

// sessionRows reads every visit of the tenant straight from the database (as the runtime role, in the tenant).
func (h *harness) sessions(t *testing.T) []try.Session {
	t.Helper()
	page := testkit.StatusJSON[httpx.Page[try.Session]](t, h.api(t, "viewer", "GET", "/sessions?limit=200", nil), 200)
	return page.Data
}

// queryInt runs a count query in the tenant's scope.
func (h *harness) queryInt(t *testing.T, sql string, args ...any) int {
	t.Helper()
	return testkit.TenantScalar[int](t, h.env.DB, h.tenant, sql, args...)
}

func (h *harness) advance(d time.Duration) { h.env.Clock.Advance(d) }

func hashHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func contractsUnavailable() error { return apperr.Unavailable("catalog_down", "the catalog is down") }

// countJobs counts the tenant's not-yet-finished jobs of a kind.
func countJobs(t *testing.T, h *harness, kind string) int {
	t.Helper()
	var n int
	err := h.env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.jobs WHERE kind = $1 AND tenant_id = $2 AND status IN ('pending','running','failed')`,
			kind, h.tenant).Scan(&n)
	})
	must.NoErr(t, err, "count jobs")
	return n
}

// action runs a manifest action the way the ops console does (schema validation, confirm, audit) and returns
// its result as a generic map.
func (h *harness) action(t *testing.T, key string, input map[string]any, confirm bool) map[string]any {
	t.Helper()
	res, err := h.actionErr(key, input, confirm)
	if err != nil {
		t.Fatalf("action %s: %v", key, err)
	}
	return res
}

func (h *harness) actionErr(key string, input map[string]any, confirm bool) (map[string]any, error) {
	raw, _ := json.Marshal(input)
	tenant := h.tenant
	out, err := h.env.Deps.Platform.Registry.Invoke(context.Background(), module.ActionCall{Key: key, TenantID: &tenant, Input: raw, Confirm: confirm}, h.env.Deps.Audit)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m, nil
}

// auditActions lists the audit actions recorded for the tenant, oldest first.
func (h *harness) auditActions(t *testing.T) []string {
	t.Helper()
	var out []string
	err := h.env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		var err error
		out, err = db.All(context.Background(), tx, db.Column[string], `SELECT action FROM platform.audit_log WHERE tenant_id = $1 ORDER BY at, id`, h.tenant)
		return err
	})
	must.NoErr(t, err, "audit")
	return out
}
