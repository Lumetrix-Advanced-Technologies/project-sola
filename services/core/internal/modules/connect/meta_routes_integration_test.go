package connect_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Meta connect through owletly connect → Apps & channels (/v1/connect/meta, ADR-0025 §4): authorization of every
// route, the simulated Facebook & Instagram and WhatsApp flows end to end through the TEST consent page, a simulated
// Messenger message reaching closer's inbox, maintenance routes, disconnect and tenant isolation.

func metaConsent(t *testing.T, env *testkit.Env, consentURL string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	u, err := url.Parse(consentURL)
	must.NoErr(t, err)
	method, path := "GET", u.Path+"?"+u.RawQuery
	var req *http.Request
	if form == nil {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	rec := httptest.NewRecorder()
	env.Handler.ServeHTTP(rec, req)
	return rec
}

func TestConnectMetaRoutes(t *testing.T) {
	env := testkit.New(t, closer.New(), connect.New())
	owner, viewer, sales := env.Token(t, "admin"), env.Token(t, "viewer"), env.Token(t, "sales")

	// authorization: read for viewers, manage for managers only, nothing without a credential
	testkit.Status(t, env.Do(t, "GET", "/v1/connect/meta", viewer, nil), 200)
	manage := []struct{ path string }{{"/v1/connect/meta/facebook/start"}, {"/v1/connect/meta/whatsapp/start"}, {"/v1/connect/meta/facebook/complete"},
		{"/v1/connect/meta/whatsapp/complete"}, {"/v1/connect/meta/resubscribe"}, {"/v1/connect/meta/check"}, {"/v1/connect/meta/disconnect"},
		{"/v1/connect/meta/simulate"}}
	for _, tok := range []string{viewer, sales} {
		for _, m := range manage {
			if rec := env.Do(t, "POST", m.path, tok, map[string]any{}); rec.Code != 403 {
				t.Fatalf("POST %s with a non-manager = %d", m.path, rec.Code)
			}
		}
	}
	if rec := env.Do(t, "GET", "/v1/connect/meta", "", nil); rec.Code != 401 {
		t.Fatalf("no credential = %d", rec.Code)
	}
	if rec := env.Do(t, "POST", "/v1/connect/meta/tiktok/start", owner, nil); rec.Code != 404 {
		t.Fatalf("unknown kind = %d", rec.Code)
	}
	if rec := env.Do(t, "POST", "/v1/connect/meta/facebook/start", owner, map[string]any{"return_path": "//evil.example"}); rec.Code != 400 {
		t.Fatalf("foreign return path = %d", rec.Code)
	}

	// Facebook & Instagram: start → TEST consent page → back to the console → complete
	st := testkit.JSON[contracts.MetaStart](t, env.Do(t, "POST", "/v1/connect/meta/facebook/start", owner, map[string]any{"return_path": "/apps/channels"}))
	if st.Mode != "simulator" || !strings.Contains(st.ConsentURL, closer.MetaConsentPath) || !strings.HasPrefix(st.ConsentURL, "http://localhost:5173") {
		t.Fatalf("start %+v", st)
	}
	testkit.Status(t, metaConsent(t, env, st.ConsentURL, nil), 200)
	ten, err := env.Deps.Platform.Tenancy.GetTenant(t.Context(), env.Tenant)
	must.NoErr(t, err)
	w := channel.SimulatedMetaWorld(env.Tenant.String(), ten.Name)
	rec := metaConsent(t, env, st.ConsentURL, url.Values{"state": {st.State}, "decision": {"allow"}, "page_ids": {w.Pages[0].ID}, "ig_ids": {w.Pages[0].Instagram.ID}})
	testkit.Status(t, rec, 303)
	back, _ := url.Parse(rec.Header().Get("Location"))
	if back.Host != "localhost:5173" || back.Path != "/apps/channels" || back.Query().Get("meta") != "facebook" {
		t.Fatalf("back to the console: %s", back)
	}
	res := testkit.JSON[contracts.MetaConnectStatus](t, env.Do(t, "POST", "/v1/connect/meta/facebook/complete", owner,
		map[string]any{"state": back.Query().Get("state"), "code": back.Query().Get("code")}))
	if len(res.Assets) != 2 || len(res.Logins) != 1 {
		t.Fatalf("connected %+v", res)
	}
	var page contracts.MetaAsset
	for _, a := range res.Assets {
		if a.Channel == "messenger" {
			page = a
		}
	}
	status := env.Expect(t, "GET", "/v1/connect/meta", viewer, nil, 200)
	if strings.Contains(status.Body.String(), "SIMPAGE") || strings.Contains(status.Body.String(), "SIMLONG") || !strings.Contains(status.Body.String(), page.ID.String()) {
		t.Fatalf("status %s", status.Body.String())
	}
	// a simulated Messenger message for the new page reaches closer's inbox
	sim := testkit.JSON[contracts.MetaSimulatedResult](t, env.Do(t, "POST", "/v1/connect/meta/simulate", owner,
		map[string]any{"asset_id": page.ID, "text": "Fleece hoodie ache?", "sender_id": "PSID-route-1"}))
	if sim.Stored != 1 || sim.ConversationID == nil {
		t.Fatalf("simulate %+v", sim)
	}
	conv := testkit.JSON[closer.Conversation](t, env.Do(t, "GET", "/v1/closer/conversations/"+sim.ConversationID.String(), viewer, nil))
	if conv.Channel != "messenger" || conv.AccountID != w.Pages[0].ID || conv.ExternalThreadID != "PSID-route-1" {
		t.Fatalf("inbox conversation %+v", conv)
	}
	// maintenance routes
	testkit.Status(t, env.Do(t, "POST", "/v1/connect/meta/check", owner, nil), 200)
	testkit.Status(t, env.Do(t, "POST", "/v1/connect/meta/resubscribe", owner, map[string]any{"asset_id": page.ID}), 200)

	// WhatsApp Embedded Signup
	st = testkit.JSON[contracts.MetaStart](t, env.Do(t, "POST", "/v1/connect/meta/whatsapp/start", owner, nil))
	rec = metaConsent(t, env, st.ConsentURL, url.Values{"state": {st.State}, "decision": {"allow"}, "phone_number_id": {w.Numbers[0].PhoneNumberID}})
	testkit.Status(t, rec, 303)
	back, _ = url.Parse(rec.Header().Get("Location"))
	q := back.Query()
	res = testkit.JSON[contracts.MetaConnectStatus](t, env.Do(t, "POST", "/v1/connect/meta/whatsapp/complete", owner, map[string]any{"state": q.Get("state"),
		"code": q.Get("code"), "waba_id": q.Get("waba_id"), "phone_number_id": q.Get("phone_number_id"), "pin": "135790"}))
	found := false
	for _, a := range res.Assets {
		found = found || (a.Channel == "whatsapp" && a.RegistrationState == "registered")
	}
	if !found {
		t.Fatalf("whatsapp %+v", res.Assets)
	}

	// another workspace sees nothing of it
	other := testkit.NewTenant(t, env.DB)
	if o := testkit.JSON[contracts.MetaConnectStatus](t, env.Do(t, "GET", "/v1/connect/meta", env.TokenFor(t, other, uuid.New(), "owner"), nil)); len(o.Assets) != 0 {
		t.Fatalf("other tenant sees %+v", o.Assets)
	}
	if rec := env.Do(t, "POST", "/v1/connect/meta/simulate", env.TokenFor(t, other, uuid.New(), "owner"), map[string]any{"asset_id": page.ID, "text": "x"}); rec.Code != 404 {
		t.Fatalf("other tenant simulating on this page = %d", rec.Code)
	}

	// disconnect everything
	res = testkit.JSON[contracts.MetaConnectStatus](t, env.Do(t, "POST", "/v1/connect/meta/disconnect", owner, map[string]any{"all": true}))
	if len(res.Assets) != 0 || len(res.Logins) != 0 {
		t.Fatalf("after disconnect %+v", res)
	}
}
