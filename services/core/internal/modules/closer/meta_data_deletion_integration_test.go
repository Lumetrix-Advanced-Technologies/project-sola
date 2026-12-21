package closer_test

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func (h *harness) postSigned(t *testing.T, path, signed string) (int, map[string]any) {
	t.Helper()
	form := url.Values{}
	if signed != "" {
		form.Set("signed_request", signed)
	}
	rec := h.env.Do(t, "POST", path, "", form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
	out := map[string]any{}
	if strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") || strings.HasPrefix(rec.Header().Get("Content-Type"), "application/problem+json") {
		out = testkit.JSON[map[string]any](t, rec)
	}
	return rec.Code, out
}

// Meta's Data Deletion Request Callback (App Review requirement; follow-up 2026-12-04): a signed request verified
// with the app secret (HMAC-SHA256, constant time, algorithm checked) erases that Facebook user in every workspace —
// sealed tokens and PINs, the assets connected with them, the login's name and id — keeps the shops' conversations,
// answers {url, confirmation_code}, shows the status on a public page, is idempotent and audited, and never stores or
// logs the user id.
func TestMetaDataDeletionCallback(t *testing.T) {
	h := newHarness(t)
	ctx := h.ctx
	st := h.connectFacebook(t)
	if len(st.Logins) != 1 || len(st.Assets) < 2 {
		t.Fatalf("connected %+v", st)
	}
	tidA := h.env.Tenant
	var userID string
	if err := h.env.DB.InTenantReadTx(ctx, tidA, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT external_id FROM closer.meta_logins WHERE kind='facebook'`).Scan(&userID)
	}); err != nil {
		t.Fatal(err)
	}
	// a customer conversation on the page (the shop's business record: it stays)
	page := assetOf(t, st, "messenger", h.world().Pages[0].ID)
	if sim, err := h.meta().SimulateMetaInbound(ctx, tidA, contracts.MetaSimulatedInbound{AssetID: page.ID, Text: "hoodie ache?", Name: "Mitu"}); err != nil || sim.Stored != 1 {
		t.Fatalf("simulated message: %+v %v", sim, err)
	}
	// the same Facebook user in another workspace, and another user in a third one
	tidB, tidC := testkit.NewTenant(t, h.env.DB), testkit.NewTenant(t, h.env.DB)
	seedLogin := func(tid uuid.UUID, ext string) uuid.UUID {
		t.Helper()
		id := ids.New()
		sealed, err := h.env.Deps.Vault.SealString(tid, "closer:meta_login:"+id.String()+":token", "EAAG-other-token")
		if err != nil {
			t.Fatal(err)
		}
		if err := h.env.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO closer.meta_logins (id, tenant_id, kind, external_id, name, mode, sealed_token, token_hint, status)
				VALUES ($1,$2,'facebook',$3,'Rahim Uddin','simulator',$4,'••••oken','active')`, id, tid, ext, sealed)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	loginB := seedLogin(tidB, userID)
	loginC := seedLogin(tidC, "10229999999999")

	// refused: no signed request, a wrong secret, a payload signed then swapped, algorithm none
	good := channel.SignRequest(channel.SignedRequest{Algorithm: "HMAC-SHA256", UserID: userID, IssuedAt: h.env.Clock.Now().Unix()}, channel.SimulatorAppSecret)
	for name, sr := range map[string]string{
		"missing":      "",
		"wrong secret": channel.SignRequest(channel.SignedRequest{Algorithm: "HMAC-SHA256", UserID: userID, IssuedAt: 1}, "not-the-app-secret"),
		"algorithm":    channel.SignRequest(channel.SignedRequest{Algorithm: "none", UserID: userID, IssuedAt: 1}, channel.SimulatorAppSecret),
		"tampered":     strings.Split(good, ".")[0] + "." + strings.Split(channel.SignRequest(channel.SignedRequest{Algorithm: "HMAC-SHA256", UserID: "1", IssuedAt: 1}, channel.SimulatorAppSecret), ".")[1],
	} {
		if code, out := h.postSigned(t, closer.MetaDataDeletionPath, sr); code != 400 || out["code"] != "invalid_signed_request" {
			t.Fatalf("%s: %d %v", name, code, out)
		}
	}

	code, out := h.postSigned(t, closer.MetaDataDeletionPath, good)
	if code != 200 || len(out) != 2 {
		t.Fatalf("callback: %d %v", code, out)
	}
	conf, _ := out["confirmation_code"].(string)
	statusURL, _ := out["url"].(string)
	if len(conf) != 20 || !strings.HasSuffix(statusURL, closer.MetaDataDeletionPath+"/"+conf) {
		t.Fatalf("answer %v", out)
	}
	path := closer.MetaDataDeletionPath + "/" + conf
	if s := testkit.JSON[map[string]any](t, h.env.Do(t, "GET", path, "", nil, "Accept", "application/json")); s["status"] != "received" {
		t.Fatalf("before the job: %v", s)
	}
	// idempotent: Meta retrying the same signed request gets the same code
	if code, again := h.postSigned(t, closer.MetaDataDeletionPath, good); code != 200 || again["confirmation_code"] != conf {
		t.Fatalf("retry: %d %v", code, again)
	}
	h.env.RunJobs(t)
	s := testkit.JSON[map[string]any](t, h.env.Do(t, "GET", path, "", nil, "Accept", "application/json"))
	if s["status"] != "completed" || s["workspaces"] != float64(2) || s["logins_erased"] != float64(2) || s["assets_disconnected"].(float64) < 2 ||
		s["completed_at"] == nil {
		t.Fatalf("after the job: %v", s)
	}
	// workspace A: tokens, PINs and identity gone, assets and channel accounts disconnected, the conversation kept
	if err := h.env.DB.InTenantReadTx(ctx, tidA, func(tx pgx.Tx) error {
		var ext, name, tok, status string
		if err := tx.QueryRow(ctx, `SELECT external_id, name, sealed_token, status FROM closer.meta_logins`).Scan(&ext, &name, &tok, &status); err != nil {
			return err
		}
		if !strings.HasPrefix(ext, "erased:") || name != "" || tok != "" || status != "disconnected" {
			t.Fatalf("login after erasure: %q %q %q %q", ext, name, tok, status)
		}
		var live int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM closer.meta_assets WHERE status <> 'disconnected' OR sealed_token <> '' OR sealed_pin <> ''`).Scan(&live); err != nil {
			return err
		}
		if live != 0 {
			t.Fatalf("%d assets still connected or sealed", live)
		}
		var accts int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM closer.channel_accounts WHERE status <> 'disconnected'`).Scan(&accts); err != nil {
			return err
		}
		if accts != 0 {
			t.Fatalf("%d channel accounts still connected", accts)
		}
		var convs int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM closer.conversations`).Scan(&convs); err != nil {
			return err
		}
		if convs != 1 {
			t.Fatalf("the shop's conversations were deleted: %d", convs)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	check := func(tid, login uuid.UUID, erased bool) {
		t.Helper()
		var ext, tok string
		if err := h.env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT external_id, sealed_token FROM closer.meta_logins WHERE id=$1`, login).Scan(&ext, &tok)
		}); err != nil {
			t.Fatal(err)
		}
		if erased != (strings.HasPrefix(ext, "erased:") && tok == "") {
			t.Fatalf("login %s erased=%v: %q token set %v", login, erased, ext, tok != "")
		}
	}
	check(tidB, loginB, true)  // the same user in another workspace
	check(tidC, loginC, false) // another user
	// the user id is stored and audited nowhere; the erasure is audited per workspace
	var leaks, audits int
	if err := h.env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM platform.audit_log WHERE coalesce(before::text,'')||coalesce(after::text,'')||resource_id LIKE '%'||$1||'%')
			+ (SELECT count(*) FROM platform.outbox WHERE data::text LIKE '%'||$1||'%')
			+ (SELECT count(*) FROM closer.meta_data_deletions WHERE targets::text||user_hash LIKE '%'||$1||'%')
			+ (SELECT count(*) FROM closer.meta_logins WHERE external_id=$1 AND tenant_id <> $2)`, userID, tidC).Scan(&leaks); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.audit_log WHERE action='closer.meta_login.erased'`).Scan(&audits)
	}); err != nil {
		t.Fatal(err)
	}
	if leaks != 0 || audits != 2 {
		t.Fatalf("user id found %d times; erasure audits %d", leaks, audits)
	}
	// a later retry of the completed request changes nothing and answers the same code
	if code, again := h.postSigned(t, closer.MetaDataDeletionPath, good); code != 200 || again["confirmation_code"] != conf {
		t.Fatalf("retry after completion: %d %v", code, again)
	}
	if n := h.env.RunJobs(t); n != 0 {
		t.Fatalf("a completed request ran again: %d jobs", n)
	}
	// the human-readable status page (strict headers) and an unknown code
	rec := h.env.Do(t, "GET", path, "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), conf) || !strings.Contains(rec.Body.String(), "Completed") ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status page %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.env.Do(t, "GET", closer.MetaDataDeletionPath+"/AAAAAAAAAAAAAAAAAAAA", "", nil); rec.Code != 404 || !strings.Contains(rec.Body.String(), "not found") {
		t.Fatalf("unknown code %d", rec.Code)
	}
	if rec := h.env.Do(t, "GET", closer.MetaDataDeletionPath+"/<script>", "", nil, "Accept", "application/json"); rec.Code != 404 {
		t.Fatalf("malformed code %d", rec.Code)
	}

	// the Deauthorize callback: the same erasure, Meta only needs a 200
	h.env.Clock.Advance(time.Minute)
	deauth := channel.SignRequest(channel.SignedRequest{Algorithm: "HMAC-SHA256", UserID: "10229999999999", IssuedAt: h.env.Clock.Now().Unix()}, channel.SimulatorAppSecret)
	if code, out := h.postSigned(t, closer.MetaDeauthorizePath, deauth); code != 200 || out["status"] != "ok" {
		t.Fatalf("deauthorize: %d %v", code, out)
	}
	h.env.RunJobs(t)
	check(tidC, loginC, true)
}
