package all

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/modules/books"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/modules/crm"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/modules/sales"
	"github.com/patihash/owletly/core/internal/modules/stock"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Beta D5 end to end on the real modules (D-746, D-1685): a workspace opted in to the training-data programme
// exports its sandbox chat and its web order, de-identified; its Messenger conversation (Meta's data), its order
// imported from Shopify and everything of a workspace that did not opt in never reach the export, and neither does a
// phone number, the customer's name or a workspace id.
func TestTrainingExportOnTheRealModules(t *testing.T) {
	ctx := context.Background()
	env := testkit.NewWith(t, []module.Module{identity.New(), books.New(), stock.New(), crm.New(), sales.New(), checkout.New(),
		closer.New(), ops.New()}, []testkit.Option{testkit.WithConfig(func(c *config.Config) {
		c.TrainingExportPepper = "training-export-pepper-for-tests-0123456789abcdef"
	})})
	// two workspaces with real owners (identity's sign-up): `in` opts in, `out` does not
	signup := func(slug string) (uuid.UUID, string) {
		t.Helper()
		rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Shop " + slug, "slug": slug,
			"email": "owner@" + slug + ".test", "password": "long-enough-pass", "name": "Owner", "country": "BD"})
		testkit.Status(t, rec, 201)
		sess := testkit.JSON[struct {
			AccessToken string `json:"access_token"`
			Tenant      struct {
				ID uuid.UUID `json:"id"`
			} `json:"tenant"`
		}](t, rec)
		return sess.Tenant.ID, sess.AccessToken
	}
	in, inOwner := signup("training-in")
	out, outOwner := signup("training-out")
	owners := map[uuid.UUID]string{in: inOwner, out: outOwner}
	for _, tid := range []uuid.UUID{in, out} {
		tid := tid
		if _, err := env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: stock.ActionProvision, TenantID: &tid, Actor: audit.System("test")}, nil); err != nil {
			t.Fatal(err)
		}
		// the programme is open for both; only `in`'s owner opts in
		if err := env.Deps.Flags.Set(ctx, &tid, closer.FlagTrainingOptIn, true, "test"); err != nil {
			t.Fatal(err)
		}
	}
	testkit.Status(t, env.Do(t, "PUT", "/v1/closer/training-consent", inOwner, map[string]any{"opted_in": true}), 200)

	product := func(tid uuid.UUID) uuid.UUID {
		t.Helper()
		rec := env.Do(t, "POST", "/v1/stock/products", owners[tid],
			map[string]any{"sku": "PJ-1", "name": "Eid Panjabi", "list_price_minor": 250000})
		testkit.Status(t, rec, 201)
		return testkit.JSON[struct {
			ID uuid.UUID `json:"id"`
		}](t, rec).ID
	}
	orders := ports.MustGet[contracts.Orders](env.Deps.Ports)
	for _, tid := range []uuid.UUID{in, out} {
		pid := product(tid)
		if _, err := orders.CreateOrder(ctx, tid, contracts.CreateOrderInput{Channel: contracts.ChannelWeb,
			Customer:        contracts.Customer{Name: "Nusrat Jahan", Phone: "+8801552000104"},
			ShippingAddress: contracts.Address{Line1: "House 12, Road 7", District: "Dhaka"},
			Lines:           []contracts.OrderLineInput{{ProductID: pid, Qty: qty.Int(1)}}}); err != nil {
			t.Fatal(err)
		}
		if _, err := orders.ImportOrder(ctx, tid, contracts.ImportOrderInput{
			Source:   contracts.MarketplaceRef{ConnectionID: uuid.New(), Platform: "shopify", ExternalOrderID: "SH-" + tid.String()[:8], PlatformCollected: true},
			Customer: contracts.Customer{Name: "Shopify Buyer", Phone: "+8801711000555"}, ShippingAddress: contracts.Address{Line1: "Shopify Road 1", District: "Khulna"},
			Lines: []contracts.ImportLine{{ProductID: pid, Qty: qty.Int(1), UnitPrice: money.BDT(240000)}}, Currency: "BDT"}); err != nil {
			t.Fatal(err)
		}
		testkit.Status(t, env.Do(t, "POST", "/v1/closer/sandbox/messages", owners[tid],
			map[string]any{"channel": "messenger", "external_user_id": "SB-1", "name": "Rahim Uddin", "text": "ami Rahim, amar number 01712345678"}), 200)
	}
	// a Messenger conversation of the opted-in workspace (Owletly's Meta app, a connected page, a signed webhook)
	const appSecret = "app-secret-training"
	env.Deps.Integr.SetPlatformCredentials(config.PlatformCredentials{Meta: config.MetaApp{AppID: "1234567890", AppSecret: appSecret, VerifyToken: "vt"}})
	testkit.Status(t, env.Do(t, "POST", "/v1/closer/channel-accounts", inOwner,
		map[string]any{"channel": "messenger", "account_id": "PAGE-TR", "name": "Shop"}), 201)
	body, hdr := channel.NewSimulator(ikit.Config{Name: "messenger", Clock: env.Clock}).InboundWebhook(channel.Inbound{Kind: channel.KindMessage,
		Channel: "messenger", AccountID: "PAGE-TR", SenderID: "PSID-TR", SenderName: "Meta Buyer", MessageID: "mid.tr-1",
		Text: "META-CHAT-TEXT price?", Timestamp: env.Clock.Now()}, appSecret)
	req := httptest.NewRequest(http.MethodPost, "/hooks/closer/meta", strings.NewReader(string(body)))
	req.Header = hdr.Clone()
	rec := httptest.NewRecorder()
	env.Handler.ServeHTTP(rec, req)
	testkit.Status(t, rec, 200)

	// a real operator (identity's platform admin, its one-time password changed) runs the export
	raw, _ := json.Marshal(map[string]any{"email": "ops@training.test", "name": "Ops"})
	created, err := env.Deps.Platform.Registry.Invoke(ctx, module.ActionCall{Key: identity.ActionCreatePlatformAdmin, Input: raw, Confirm: true,
		Actor: audit.System("test")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	admin := created.(identity.AdminResult)
	login := func(password string) string {
		t.Helper()
		rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": admin.Email, "password": password})
		testkit.Status(t, rec, 200)
		return testkit.JSON[struct {
			AccessToken string `json:"access_token"`
		}](t, rec).AccessToken
	}
	testkit.Status(t, env.Do(t, "POST", "/v1/identity/auth/change-password", login(admin.TemporaryPassword),
		map[string]string{"current_password": admin.TemporaryPassword, "new_password": "a-long-operator-password-1"}), 204)
	opTok := login("a-long-operator-password-1")
	// the operator cannot opt `out` in through ops' generic settings, on its layer or on the platform-wide one (review
	// of D5a: the consent is not a setting; only its owner's PUT /training-consent gives it)
	for _, path := range []string{"/ops/v1/modules/closer/settings?tenant_id=" + out.String(), "/ops/v1/modules/closer/settings"} {
		for _, method := range []string{"PATCH", "PUT"} {
			rec := env.Do(t, method, path, opTok, map[string]any{"values": map[string]any{"training_opt_in": true},
				"reason": "the owner asked on the phone"})
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
			}
		}
	}
	if v := testkit.JSON[closer.TrainingConsentView](t, env.Do(t, "GET", "/v1/closer/training-consent", outOwner, nil)); v.OptedIn || v.Effective {
		t.Fatalf("`out` is opted in: %+v", v)
	}
	rec = env.Do(t, "POST", "/ops/v1/training/exports", opTok, map[string]any{"reason": "D5 end to end",
		"until": env.Clock.Now().Add(30 * time.Second)}) // the test clock stands still: every record is at "now"

	testkit.Status(t, rec, http.StatusCreated)
	exp := testkit.JSON[ops.TrainingExport](t, rec)
	m := exp.Manifest
	if m.Workspaces != 1 || m.Rejected != 0 || m.Counts[contracts.TrainingKindOrder] != 1 || m.Counts[contracts.TrainingKindMessage] < 1 {
		t.Fatalf("manifest %+v", m)
	}
	for _, leak := range []string{"META-CHAT-TEXT", "Shopify", "Khulna", "01712345678", "1712345678", "Rahim", "Nusrat", "House 12",
		"+8801552000104", in.String(), out.String()} {
		if strings.Contains(exp.Data, leak) {
			t.Fatalf("the export holds %q:\n%s", leak, exp.Data)
		}
	}
	for _, l := range strings.Split(strings.TrimSpace(exp.Data), "\n") {
		var line struct {
			Kind, Provenance, Consent string
		}
		if err := json.Unmarshal([]byte(l), &line); err != nil || line.Provenance != contracts.ProvenanceOwletly || line.Consent != contracts.TrainingGranted {
			t.Fatalf("line %s (%v)", l, err)
		}
	}
	if !strings.Contains(exp.Data, "<phone>") || !strings.Contains(exp.Data, "Eid Panjabi") {
		t.Fatalf("the sandbox chat and the web order are missing:\n%s", exp.Data)
	}
}
