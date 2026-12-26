package ops_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// fakeConnectOps answers the ops read port with fixed JSON and records the workspace it was asked about.
type fakeConnectOps struct{ asked []uuid.UUID }

func (f *fakeConnectOps) OpsPlatforms(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"data":[{"platform":"shopify","live_adapter":true}]}`), nil
}
func (f *fakeConnectOps) OpsAppCredentials(context.Context) (json.RawMessage, error) {
	return json.RawMessage(`{"data":[{"platform":"shopify","client_secret":{"set":true,"hint":"••••9876"}}]}`), nil
}
func (f *fakeConnectOps) OpsConnections(_ context.Context, tid uuid.UUID, all bool) (json.RawMessage, error) {
	f.asked = append(f.asked, tid)
	if all {
		return json.RawMessage(`{"data":[{"id":"c1","platform":"meta_catalog","status":"active"},{"id":"c2","platform":"daraz","status":"disconnected"}]}`), nil
	}
	return json.RawMessage(`{"data":[{"id":"c1","platform":"meta_catalog","status":"active"}]}`), nil
}
func (f *fakeConnectOps) OpsConnection(_ context.Context, tid, cid uuid.UUID) (json.RawMessage, error) {
	f.asked = append(f.asked, tid)
	return json.RawMessage(`{"connection":{"id":"` + cid.String() + `"},"counts":{}}`), nil
}
func (f *fakeConnectOps) OpsSyncRuns(_ context.Context, tid, _ uuid.UUID, q contracts.ConnectOpsQuery) (json.RawMessage, error) {
	f.asked = append(f.asked, tid)
	return json.RawMessage(`{"data":[{"status":"` + q.Status + `","error":"1 of 1 items failed"}],"next_cursor":null}`), nil
}
func (f *fakeConnectOps) OpsWebhooks(_ context.Context, tid, _ uuid.UUID, q contracts.ConnectOpsQuery) (json.RawMessage, error) {
	f.asked = append(f.asked, tid)
	return json.RawMessage(`{"data":[{"status":"` + q.Status + `","topic":"` + q.Kind + `","replayable":true}],"next_cursor":null}`), nil
}
func (f *fakeConnectOps) OpsOrderLinks(_ context.Context, tid, _ uuid.UUID, q contracts.ConnectOpsQuery) (json.RawMessage, error) {
	f.asked = append(f.asked, tid)
	return json.RawMessage(`{"data":[{"state":"` + q.Status + `","import_error":"unlinked_listing: x"}],"next_cursor":null}`), nil
}
func (f *fakeConnectOps) OpsAllConnections(_ context.Context, q contracts.ConnectOpsQuery) (json.RawMessage, error) {
	return json.RawMessage(`{"data":[{"platform":"` + q.Kind + `","status":"` + q.Status + `"}]}`), nil
}
func (f *fakeConnectOps) OpsPrivacyReviews(_ context.Context, ref string, _ int) ([]contracts.ConnectPrivacyReview, error) {
	return []contracts.ConnectPrivacyReview{{Platform: "meta_catalog", Reason: "meta_data_deletion", Ref: ref}}, nil
}

type fakeMetaPrivacy struct{}

func (fakeMetaPrivacy) MetaUserHash(context.Context, string) (string, error) {
	return strings.Repeat("a", 64), nil
}
func (fakeMetaPrivacy) MetaDataDeletions(_ context.Context, q contracts.MetaDataDeletionQuery) ([]contracts.MetaDataDeletion, error) {
	return []contracts.MetaDataDeletion{{ConfirmationCode: "ABCDEFGHIJKLMNOPQRST", Kind: "data_deletion", Status: "completed", CatalogFlagged: 1,
		WorkspaceIDs: []uuid.UUID{}, RequestedAt: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)}}, nil
}

type fakeMetaChannels struct{ contracts.MetaChannels }

func (fakeMetaChannels) MetaStatus(context.Context, uuid.UUID) (contracts.MetaConnectStatus, error) {
	return contracts.MetaConnectStatus{Mode: "simulator", Logins: []contracts.MetaLogin{{Kind: "facebook", ExternalID: "10229876543210001", Name: "Rahim Uddin",
		TokenHint: "••••oken"}}, Assets: []contracts.MetaAsset{{Channel: "messenger", Name: "Dhaka Threads", SubscriptionState: "subscribed",
		RegistrationState: "not_applicable"}}}, nil
}

type fakeKeys struct{}

func (fakeKeys) WorkspaceAPIKeys(context.Context, uuid.UUID) ([]contracts.APIKeySummary, error) {
	return []contracts.APIKeySummary{{Name: "Zapier", Prefix: "owk_live_ab", Scopes: []string{"read"}, Roles: []string{"viewer"}}}, nil
}

// The connect read APIs relay the providers' views, audit every workspace read with the access reason, hide the
// Facebook user behind a Meta login and answer 503 when a provider is missing.
func TestOpsConnectReads(t *testing.T) {
	h := newHarness(t)
	tid := testkit.NewTenant(t, h.DB)
	// without connect / closer / identity ports: 503 (the fake identity of the harness provides no key directory)
	asProblem(t, h.do(t, "GET", "/ops/v1/connect/platforms", h.admin, nil, http.StatusServiceUnavailable))
	asProblem(t, h.do(t, "GET", "/ops/v1/tenants/"+tid.String()+"/api-keys?reason=INC-0042", h.admin, nil, http.StatusServiceUnavailable))

	fc := &fakeConnectOps{}
	ports.Replace[contracts.ConnectOps](h.Deps.Ports, contracts.ConnectOps(fc))
	ports.Replace[contracts.MetaPrivacy](h.Deps.Ports, contracts.MetaPrivacy(fakeMetaPrivacy{}))
	ports.Replace[contracts.MetaChannels](h.Deps.Ports, contracts.MetaChannels(fakeMetaChannels{}))
	ports.Replace[contracts.APIKeyDirectory](h.Deps.Ports, contracts.APIKeyDirectory(fakeKeys{}))

	if body := h.do(t, "GET", "/ops/v1/connect/platforms", h.admin, nil, http.StatusOK).Body.String(); !strings.Contains(body, `"live_adapter":true`) {
		t.Fatalf("platforms %s", body)
	}
	if body := h.do(t, "GET", "/ops/v1/connect/app-credentials", h.admin, nil, http.StatusOK).Body.String(); !strings.Contains(body, "••••9876") {
		t.Fatalf("app credentials %s", body)
	}
	dd := decode[struct {
		Data []struct {
			contracts.MetaDataDeletion
			CatalogReviews []contracts.ConnectPrivacyReview `json:"catalog_reviews"`
		} `json:"data"`
	}](t, h.do(t, "GET", "/ops/v1/connect/meta/data-deletions?status=completed", h.admin, nil, http.StatusOK))
	if len(dd.Data) != 1 || len(dd.Data[0].CatalogReviews) != 1 || dd.Data[0].CatalogReviews[0].Ref != "ABCDEFGHIJKLMNOPQRST" {
		t.Fatalf("data deletions %+v", dd)
	}
	h.do(t, "GET", "/ops/v1/connect/meta/data-deletions?before=yesterday", h.admin, nil, http.StatusBadRequest)
	if body := h.do(t, "GET", "/ops/v1/connect/connections?platform=shopify&status=disconnected", h.admin, nil, http.StatusOK).Body.String(); !strings.Contains(body, `"status":"disconnected"`) || !strings.Contains(body, `"platform":"shopify"`) {
		t.Fatalf("all connections %s", body)
	}
	if len(h.auditRows(t, "ops.tenant_data.viewed")) != 0 {
		t.Fatal("global reads must not be audited as workspace reads")
	}

	cid := uuid.New()
	base := "/ops/v1/tenants/" + tid.String()
	list := decode[struct {
		Data []map[string]any `json:"data"`
	}](t, h.do(t, "GET", base+"/connect/connections?reason=INC-0042+shop+cannot+sync", h.admin, nil, http.StatusOK))
	if len(list.Data) != 2 {
		t.Fatalf("connections (disconnected included by default) %+v", list)
	}
	if live := decode[struct {
		Data []map[string]any `json:"data"`
	}](t, h.do(t, "GET", base+"/connect/connections?include_disconnected=false&reason=INC-0042+shop+cannot+sync", h.admin, nil, http.StatusOK)); len(live.Data) != 1 {
		t.Fatalf("live only %+v", live)
	}
	views := h.auditRows(t, "ops.tenant_data.viewed")
	if len(views) != 1 || views[0].Resource != "connect.connections" || !strings.Contains(string(views[0].After), "INC-0042 shop cannot sync") {
		t.Fatalf("audit %+v", views)
	}
	h.do(t, "GET", base+"/connect/connections/"+cid.String()+"?reason=INC-0042", h.admin, nil, http.StatusOK)
	if body := h.do(t, "GET", base+"/connect/connections/"+cid.String()+"/runs?status=failed&reason=INC-0042", h.admin, nil, http.StatusOK).Body.String(); !strings.Contains(body, `"status":"failed"`) {
		t.Fatalf("runs %s", body)
	}
	if body := h.do(t, "GET", base+"/connect/connections/"+cid.String()+"/webhooks?status=dead&topic=order.updated&reason=INC-0042", h.admin, nil, http.StatusOK).Body.String(); !strings.Contains(body, `"topic":"order.updated"`) {
		t.Fatalf("webhooks %s", body)
	}
	if body := h.do(t, "GET", base+"/connect/connections/"+cid.String()+"/order-links?status=failed&reason=INC-0042", h.admin, nil, http.StatusOK).Body.String(); !strings.Contains(body, `"state":"failed"`) {
		t.Fatalf("order links %s", body)
	}
	// dead letters: dead webhooks and this connection's dead connect jobs (another connection's are not listed)
	for _, conn := range []uuid.UUID{cid, uuid.New()} {
		j, err := h.Deps.Jobs.Enqueue(context.Background(), jobs.Job{Kind: "connect.pull_orders", TenantID: &tid, MaxAttempts: 1,
			Payload: jobs.MustJSON(map[string]any{"connection_id": conn})})
		must.NoErr(t, err)
		_, err = h.DB.Pool().Exec(context.Background(), `UPDATE platform.jobs SET status='dead' WHERE id=$1`, j)
		must.NoErr(t, err)
	}
	dl := decode[struct {
		Webhooks json.RawMessage `json:"webhooks"`
		Jobs     []jobs.Job      `json:"jobs"`
	}](t, h.do(t, "GET", base+"/connect/connections/"+cid.String()+"/dead-letters?reason=INC-0042", h.admin, nil, http.StatusOK))
	if len(dl.Jobs) != 1 || !strings.Contains(string(dl.Webhooks), `"status":"dead"`) {
		t.Fatalf("dead letters %+v %s", dl.Jobs, dl.Webhooks)
	}
	meta := h.do(t, "GET", base+"/connect/meta?reason=INC-0042", h.admin, nil, http.StatusOK).Body.String()
	if strings.Contains(meta, "Rahim Uddin") || strings.Contains(meta, "10229876543210001") || !strings.Contains(meta, "••••0001") ||
		!strings.Contains(meta, `"subscription_state":"subscribed"`) || !strings.Contains(meta, `"catalog_connections":[{`) || strings.Contains(meta, `"daraz"`) {
		t.Fatalf("meta view %s", meta)
	}
	keys := h.do(t, "GET", base+"/api-keys?reason=INC-0042", h.admin, nil, http.StatusOK).Body.String()
	if !strings.Contains(keys, `"prefix":"owk_live_ab"`) || !strings.Contains(keys, `"expires_at":null`) {
		t.Fatalf("api keys %s", keys)
	}
	resources := map[string]bool{}
	for _, v := range h.auditRows(t, "ops.tenant_data.viewed") {
		resources[v.Resource] = true
	}
	for _, r := range []string{"connect.connections", "connect.connection", "connect.sync_runs", "connect.webhook_inbox", "connect.dead_letters", "connect.order_links",
		"closer.meta_connect", "identity.api_keys"} {
		if !resources[r] {
			t.Errorf("read of %s not audited (%v)", r, resources)
		}
	}
	for _, id := range fc.asked {
		if id != tid {
			t.Fatalf("asked about another workspace %s", id)
		}
	}
	// an unknown workspace is 404, never relayed
	asked := len(fc.asked)
	asProblem(t, h.do(t, "GET", "/ops/v1/tenants/"+uuid.NewString()+"/connect/connections?reason=INC-0042", h.admin, nil, http.StatusNotFound))
	if len(fc.asked) != asked {
		t.Fatal("a read for an unknown workspace reached connect")
	}
	// P2o (NEW-17): no reason, no read — every connect, Meta and API-key view of a workspace needs one
	for _, path := range []string{"/connect/connections", "/connect/connections/" + cid.String(), "/connect/connections/" + cid.String() + "/runs",
		"/connect/connections/" + cid.String() + "/webhooks", "/connect/connections/" + cid.String() + "/dead-letters",
		"/connect/connections/" + cid.String() + "/order-links", "/connect/meta", "/api-keys"} {
		asProblem(t, h.do(t, "GET", base+path, h.admin, nil, http.StatusBadRequest))
		asProblem(t, h.do(t, "GET", base+path+"?reason=+x+", h.admin, nil, http.StatusBadRequest))
	}
	if len(fc.asked) != asked {
		t.Fatal("a read without a reason reached connect")
	}
}
