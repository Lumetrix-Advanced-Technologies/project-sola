package live_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/modules/live"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// D-1676: Owletly's Meta app (id, secret and verify token) comes from the server environment (OWLETLY_META_*, loaded
// once into the integrations hub) and from nowhere else: the handshake answers the environment's token only, comment
// webhooks of every workspace verify with the environment's secret, a rotation takes effect at once, and the settings
// schema refuses the old meta_app_secret / meta_verify_token keys on both layers.
func TestPlatformEnvMetaApp(t *testing.T) {
	if testing.Short() {
		t.Skip("integration")
	}
	h := newHarness(t)
	env := h.env
	h.stock.add("A3", "DT-JKT-001", "Puffer Jacket", 3200, 4)
	rec := h.do(t, "POST", "/sessions", map[string]any{"title": "Jacket live", "external_video_id": "1029384756_5550001", "featured": []map[string]any{{"code": "A3"}}})
	testkit.Status(t, rec, 201)

	// nothing in the environment: no handshake answers, no webhook verifies
	if rec := env.Do(t, "GET", "/hooks/live/meta?hub.mode=subscribe&hub.verify_token=anything&hub.challenge=42", "", nil); rec.Code != 403 {
		t.Fatalf("handshake without an app: %d", rec.Code)
	}
	sim := channel.NewSimulator(ikit.Config{Name: channel.Messenger, Clock: env.Clock})
	post := func(secret string) *httptest.ResponseRecorder {
		in := channel.Inbound{Kind: channel.KindComment, Channel: channel.Messenger, AccountID: "1029384756", SenderID: "psid-777",
			SenderName: "Tania Akter", CommentID: "5550001_9001", PostID: "1029384756_5550001", Text: "A3 2ta", Timestamp: env.Clock.Now()}
		body, hdr := sim.InboundWebhook(in, secret)
		req := httptest.NewRequest("POST", "/hooks/live/meta", strings.NewReader(string(body)))
		for k, v := range hdr {
			req.Header[k] = v
		}
		w := httptest.NewRecorder()
		env.Handler.ServeHTTP(w, req)
		return w
	}
	if rec := post("env-meta-app-secret-0001"); rec.Code != 401 {
		t.Fatalf("a webhook verified without an app: %d %s", rec.Code, rec.Body.String())
	}

	h.setMetaApp(t, "env-meta-app-secret-0001", "env-verify-0001")
	for tok, want := range map[string]int{"env-verify-0001": 200, "dev-verify": 403, "nope": 403} {
		rec := env.Do(t, "GET", "/hooks/live/meta?hub.mode=subscribe&hub.verify_token="+tok+"&hub.challenge=42", "", nil)
		if rec.Code != want || want == 200 && rec.Body.String() != "42" {
			t.Fatalf("handshake with %q: %d %s", tok, rec.Code, rec.Body.String())
		}
	}
	if rec := post("some-other-secret"); rec.Code != 401 {
		t.Fatalf("another secret verifies: %d %s", rec.Code, rec.Body.String())
	}
	rec = post("env-meta-app-secret-0001")
	testkit.Status(t, rec, 200)
	if hr := testkit.JSON[live.HookResult](t, rec); hr.Stored != 1 {
		t.Fatalf("hook %+v", hr)
	}
	// a rotation (the file changed, owletly-core restarted): the old secret stops verifying at once
	h.setMetaApp(t, "env-meta-app-secret-0002", "env-verify-0001")
	if rec := post("env-meta-app-secret-0001"); rec.Code != 401 {
		t.Fatalf("the rotated-out secret still verifies: %d", rec.Code)
	}
	if rec := post("env-meta-app-secret-0002"); rec.Code != 200 {
		t.Fatalf("the rotated-in secret: %d %s", rec.Code, rec.Body.String())
	}

	// the settings view reports presence, never the values
	rec = h.do(t, "GET", "/settings", nil)
	testkit.Status(t, rec, 200)
	v := testkit.JSON[live.SettingsView](t, rec)
	if !v.MetaAppSecretSet || !v.MetaVerifyTokenSet || strings.Contains(rec.Body.String(), "meta-app-secret") || strings.Contains(rec.Body.String(), "env-verify") {
		t.Fatalf("settings view %s", rec.Body.String())
	}
	// the old keys are no settings any more: the schema refuses them on the workspace layer and on the global layer
	// alike (what the ops settings editor answers as 400 validation_failed)
	tid := env.Tenant
	for _, layer := range []*uuid.UUID{&tid, nil} {
		for _, values := range []map[string]any{{"meta_app_secret": "own-meta-app-secret-0001"}, {"meta_verify_token": "x"}} {
			if _, err := env.Deps.Settings.Set(context.Background(), layer, live.ModuleID, values, "test"); err == nil || apperr.From(err).Code != "validation_failed" {
				t.Fatalf("layer %v accepted %v: %v", layer, values, err)
			}
		}
	}
}
