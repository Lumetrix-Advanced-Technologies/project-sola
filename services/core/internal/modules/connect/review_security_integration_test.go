package connect_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// 2026-12-05 review (run 5) security regressions: outbound-webhook secrets in the idempotency store, and development
// exceptions that followed the integrations mode instead of the environment.

// The console sends an Idempotency-Key with "create endpoint"; the signing secret must not be stored for a replay.
func TestWebhookSecretIsNotKeptForReplay(t *testing.T) {
	w := newWorld(t)
	rc := newReceiver(t)
	body := map[string]any{"url": rc.srv.URL + "/hook", "event_types": []string{"sales.order.created"}}
	rec := w.env.Do(t, "POST", "/v1/connect/webhook-endpoints", w.owner, body, "Idempotency-Key", "ep-once-1")
	created := testkit.StatusJSON[connect.EndpointWithSecret](t, rec, 201)
	rot := w.env.Do(t, "POST", "/v1/connect/webhook-endpoints/"+created.Endpoint.ID.String()+"/rotate-secret", w.owner, nil, "Idempotency-Key", "rot-once-1")
	rotated := testkit.StatusJSON[connect.EndpointWithSecret](t, rot, 200)
	for _, secret := range []string{created.Secret, rotated.Secret} {
		if !strings.HasPrefix(secret, "whsec_") {
			t.Fatalf("secret %q", secret)
		}
		var n int
		must.NoErr(t, w.env.DB.InPlatformReadTx(w.ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(w.ctx, `SELECT count(*) FROM platform.idempotency_keys WHERE response_body IS NOT NULL
				AND position(convert_to($1, 'UTF8') IN response_body) > 0`, secret).Scan(&n)
		}))
		if n != 0 {
			t.Fatalf("a webhook signing secret is stored in platform.idempotency_keys (%d rows)", n)
		}
	}
	again := w.env.Do(t, "POST", "/v1/connect/webhook-endpoints", w.owner, body, "Idempotency-Key", "ep-once-1")
	if again.Code != http.StatusConflict || testkit.ProblemCode(again) != "idempotent_secret_not_replayable" || strings.Contains(again.Body.String(), "whsec_") {
		t.Fatalf("replay %d %s", again.Code, again.Body)
	}
	list := testkit.JSON[struct {
		Data []connect.WebhookEndpoint `json:"data"`
	}](t, w.call("GET", "/v1/connect/webhook-endpoints", nil, 200))
	if len(list.Data) != 1 {
		t.Fatalf("the replay created %d endpoints", len(list.Data))
	}
}

// A simulator-mode deployment with OWLETLY_ENV=prod (staging, D-026) is reachable from the internet: the SSRF
// guard's development exception (http / private addresses for outbound webhooks) does not apply there.
func TestStagingKeepsTheWebhookSSRFGuard(t *testing.T) {
	prod := []testkit.Option{testkit.WithConfig(func(c *config.Config) { c.Env = config.EnvProd })}
	w := newWorldOpts(t, prod, connect.New())
	rc := newReceiver(t) // http://127.0.0.1:<port>
	for _, u := range []string{rc.srv.URL + "/hook", "http://169.254.169.254/latest/meta-data/", "https://10.0.0.5/x", "https://localhost/x"} {
		rec := w.env.Do(t, "POST", "/v1/connect/webhook-endpoints", w.owner, map[string]any{"url": u, "event_types": []string{"sales.order.created"}})
		if rec.Code != 422 || testkit.ProblemCode(rec) != "unsafe_url" {
			t.Fatalf("staging accepted %s: %d %s", u, rec.Code, rec.Body)
		}
	}
	// dev / test with the simulator keep the exception (a local receiver)
	dev := newWorld(t)
	testkit.Status(t, dev.env.Do(t, "POST", "/v1/connect/webhook-endpoints", dev.owner, map[string]any{"url": rc.srv.URL + "/hook",
		"event_types": []string{"sales.order.created"}}), 201)
}

// ... and the simulated Meta app's secret, which is in the source, does not verify Meta webhooks there.
func TestStagingRefusesTheSimulatorMetaSecret(t *testing.T) {
	prod := []testkit.Option{testkit.WithConfig(func(c *config.Config) { c.Env = config.EnvProd })}
	env := testkit.NewWith(t, []module.Module{closer.New(), connect.New()}, prod)
	owner := env.Token(t, "owner")
	status := connectMetaSim(t, env, owner)
	var pageID string
	for _, a := range status.Assets {
		if a.Channel == "messenger" {
			pageID = a.AccountID
		}
	}
	body := []byte(fmt.Sprintf(`{"object":"page","entry":[{"id":%q,"time":1764846000000,"messaging":[{"sender":{"id":"PSID-STG"},`+
		`"recipient":{"id":%q},"timestamp":1764846000000,"message":{"mid":"m.stg.1","text":"hoodie ache?"}}]}]}`, pageID, pageID))
	rec := env.Do(t, "POST", "/hooks/closer/meta", "", body, "X-Hub-Signature-256", channel.SignMeta(body, channel.SimulatorAppSecret),
		"Content-Type", "application/json")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("a webhook signed with the public simulator secret was accepted on staging: %d %s", rec.Code, rec.Body)
	}
	deletion := channel.SignRequest(channel.SignedRequest{Algorithm: "HMAC-SHA256", UserID: "10229999999999", IssuedAt: env.Clock.Now().Unix()},
		channel.SimulatorAppSecret)
	rec = env.Do(t, "POST", closer.MetaDataDeletionPath, "", url.Values{"signed_request": {deletion}}.Encode(),
		"Content-Type", "application/x-www-form-urlencoded")
	if rec.Code != http.StatusBadRequest || testkit.ProblemCode(rec) != "invalid_signed_request" {
		t.Fatalf("a data deletion request signed with the public simulator secret was accepted on staging: %d %s", rec.Code, rec.Body)
	}
}
