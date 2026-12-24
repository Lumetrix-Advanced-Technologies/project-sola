package identity_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/modules/notify"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// "Export my workspace" (E7): one export a day, a job that streams every tenant table into a ZIP, a signed 24-hour
// link that never says whether an export exists, and no other tenant's row in the archive.

type privacyView struct {
	Export *struct {
		ID          uuid.UUID `json:"id"`
		Status      string    `json:"status"`
		DownloadURL string    `json:"download_url"`
		RowCount    int64     `json:"row_count"`
		SizeBytes   int64     `json:"size_bytes"`
		Modules     []string  `json:"modules"`
	} `json:"export"`
	Closure *struct {
		Status           string     `json:"status"`
		ScheduledFor     *time.Time `json:"scheduled_for"`
		ConfirmedAt      *time.Time `json:"confirmed_at"`
		CancelledBy      string     `json:"cancelled_by"`
		ConfirmExpiresAt *time.Time `json:"confirm_expires_at"`
	} `json:"closure"`
	ExportNextAllowedAt *time.Time `json:"export_next_allowed_at"`
	Kept                []string   `json:"kept"`
}

// privacyEnv is a seeded identity (plus mods) with a notifier, as production has one.
func privacyEnv(t *testing.T, mods ...module.Module) (*testkit.Env, module.Module, *recordingNotifier) {
	t.Helper()
	mod := identity.New()
	env := testkit.New(t, append([]module.Module{mod}, mods...)...)
	if _, err := seed.Run(context.Background(), env.Deps); err != nil {
		t.Fatalf("seed: %v", err)
	}
	notes := &recordingNotifier{}
	ports.ProvideAs[contracts.Notifier](env.Deps.Ports, "notify-test", notes)
	return env, mod, notes
}

// otherTenant creates a second workspace with one owner (a membership row the export must never contain) and
// returns the tenant, the user and a token for that owner.
func otherTenant(t *testing.T, env *testkit.Env) (uuid.UUID, uuid.UUID, string) {
	t.Helper()
	ctx := context.Background()
	tid := testkit.NewTenant(t, env.DB)
	uid := ids.New()
	now := env.Clock.Now()
	err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO identity.users (id, email, name, password_hash, created_at, updated_at, email_verified_at) VALUES ($1, $2, 'Other Owner', 'x', $3, $3, $3)`,
			uid, "owner-"+uid.String()[:8]+"@other.test", now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO identity.memberships (id, tenant_id, user_id, roles, created_at, updated_at) VALUES ($1, $2, $3, '{owner}', $4, $4)`,
			ids.New(), tid, uid, now)
		return err
	})
	if err != nil {
		t.Fatalf("other tenant: %v", err)
	}
	return tid, uid, env.TokenFor(t, tid, uid, "owner")
}

func privacyOf(t *testing.T, env *testkit.Env, token string) privacyView {
	t.Helper()
	rec := env.Do(t, "GET", "/v1/identity/privacy", token, nil)
	testkit.Status(t, rec, 200)
	return testkit.JSON[privacyView](t, rec)
}

func TestWorkspaceExportFlow(t *testing.T) {
	env, mod, notes := privacyEnv(t)
	ctx := context.Background()
	owner := login(t, env, "owner@dhakathreads.test", pw)
	accounts := login(t, env, "accounts@dhakathreads.test", pw)
	_, otherUser, otherToken := otherTenant(t, env)
	var ownerID uuid.UUID
	if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM identity.users WHERE email = 'owner@dhakathreads.test'`).Scan(&ownerID)
	}); err != nil {
		t.Fatal(err)
	}

	// only a signed-in owner asks for an export
	rec := env.Do(t, "POST", "/v1/identity/privacy/exports", accounts.AccessToken, nil)
	testkit.Status(t, rec, 403)
	if testkit.ProblemCode(rec) != "owner_required" {
		t.Fatalf("code %s", testkit.ProblemCode(rec))
	}
	before := privacyOf(t, env, owner.AccessToken)
	if before.Export != nil || before.Closure != nil || len(before.Kept) == 0 {
		t.Fatalf("empty privacy view = %+v", before)
	}

	rec = env.Do(t, "POST", "/v1/identity/privacy/exports", owner.AccessToken, nil)
	testkit.Status(t, rec, 202)
	// one a day
	rec = env.Do(t, "POST", "/v1/identity/privacy/exports", owner.AccessToken, nil)
	testkit.Status(t, rec, 409)
	if testkit.ProblemCode(rec) != "export_too_soon" {
		t.Fatalf("code %s", testkit.ProblemCode(rec))
	}
	if v := privacyOf(t, env, owner.AccessToken); v.Export == nil || v.Export.Status != "pending" || v.ExportNextAllowedAt == nil {
		t.Fatalf("pending view = %+v", v)
	}

	// the job builds the archive
	if n := env.RunJobs(t, identity.JobWorkspaceExport); n != 1 {
		t.Fatalf("export jobs run = %d", n)
	}
	v := privacyOf(t, env, owner.AccessToken)
	if v.Export == nil || v.Export.Status != "ready" || v.Export.DownloadURL == "" || v.Export.RowCount == 0 || v.Export.SizeBytes == 0 {
		t.Fatalf("ready view = %+v", v)
	}
	if len(notes.of("generic_alert")) != 1 || notes.of("generic_alert")[0].Audience != contracts.NoticeOwners {
		t.Fatalf("owners not told: %+v", notes.sent)
	}
	// the other workspace sees nothing of it (RLS)
	if o := privacyOf(t, env, otherToken); o.Export != nil {
		t.Fatalf("other tenant sees export %+v", o.Export)
	}

	// the link is the capability: no session, the archive streams
	u, err := url.Parse(v.Export.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	rec = env.Do(t, "GET", u.Path+"?"+u.RawQuery, "", nil)
	testkit.Status(t, rec, 200)
	if ct := rec.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("content type %q", ct)
	}
	body := rec.Body.Bytes()
	if int64(len(body)) != v.Export.SizeBytes {
		t.Fatalf("size %d, reported %d", len(body), v.Export.SizeBytes)
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r)
		_ = r.Close()
		files[f.Name] = b
	}
	if _, ok := files["manifest.json"]; !ok {
		t.Fatalf("no manifest: %v", keysOf(files))
	}
	if _, ok := files["identity/manifest.json"]; !ok {
		t.Fatalf("no identity manifest: %v", keysOf(files))
	}
	members, ok := files["identity/memberships.csv"]
	if !ok {
		t.Fatalf("no memberships.csv: %v", keysOf(files))
	}
	rows, err := csv.NewReader(bytes.NewReader(members)).ReadAll()
	if err != nil || len(rows) < 2 {
		t.Fatalf("memberships csv %v: %q", err, members)
	}
	if !strings.Contains(string(members), ownerID.String()) {
		t.Fatalf("the owner's membership is missing:\n%s", members)
	}
	if strings.Contains(string(members), otherUser.String()) {
		t.Fatalf("another tenant's membership is in the archive:\n%s", members)
	}
	// secrets never: api_keys carry key hashes, the export leaves those columns out
	if keys, ok := files["identity/api_keys.csv"]; ok {
		header := strings.ToLower(strings.SplitN(string(keys), "\n", 2)[0])
		for _, col := range strings.Split(header, ",") {
			if strings.HasSuffix(col, "_hash") || strings.HasSuffix(col, "_secret") || col == "secret" {
				t.Fatalf("secret column exported: %s", header)
			}
		}
	}
	for name := range files {
		if strings.HasPrefix(name, "identity/users") || strings.Contains(name, "workspace_exports") || strings.Contains(name, "oauth_tokens") {
			t.Fatalf("table must not be exported: %s", name)
		}
	}

	// the same 404 for every refusal: a tampered signature, an unknown id, a link past its time
	q := u.Query()
	q.Set("sig", "AAAA"+q.Get("sig")[4:])
	rec = env.Do(t, "GET", u.Path+"?"+q.Encode(), "", nil)
	testkit.Status(t, rec, 404)
	rec = env.Do(t, "GET", strings.Replace(u.Path, v.Export.ID.String(), uuid.New().String(), 1)+"?"+u.RawQuery, "", nil)
	testkit.Status(t, rec, 404)
	env.Clock.Advance(25 * time.Hour)
	rec = env.Do(t, "GET", u.Path+"?"+u.RawQuery, "", nil)
	testkit.Status(t, rec, 404)
	owner = login(t, env, "owner@dhakathreads.test", pw) // the 12-hour session ended with the clock
	if v := privacyOf(t, env, owner.AccessToken); v.Export.Status != "expired" || v.Export.DownloadURL != "" || v.ExportNextAllowedAt != nil {
		t.Fatalf("expired view = %+v", v.Export)
	}
	// the hourly job frees the archive
	if err := identity.RunExpireExports(ctx, mod); err != nil {
		t.Fatal(err)
	}
	var status string
	var oid *uint32
	var objects int
	if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT status, archive_oid FROM identity.workspace_exports WHERE id = $1`, v.Export.ID).Scan(&status, &oid); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM pg_largeobject_metadata`).Scan(&objects)
	}); err != nil {
		t.Fatal(err)
	}
	if status != "expired" || oid != nil || objects != 0 {
		t.Fatalf("after expiry: status %s oid %v objects %d", status, oid, objects)
	}
	// a day later the next export may be asked for
	rec = env.Do(t, "POST", "/v1/identity/privacy/exports", owner.AccessToken, nil)
	testkit.Status(t, rec, 202)

	// audited: the request, the archive, the download
	var actions []string
	if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT action FROM platform.audit_log WHERE tenant_id = $1 AND action LIKE 'identity.workspace.export%' ORDER BY 1`, owner.Tenant.ID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a string
			if err := rows.Scan(&a); err != nil {
				return err
			}
			actions = append(actions, a)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(actions, ",") != "identity.workspace.export_downloaded,identity.workspace.export_ready,identity.workspace.export_requested" {
		t.Fatalf("audit actions %v", actions)
	}
}

func keysOf(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestWorkspaceExportLeavesStoredMessagesOut: the emails and SMS Owletly sent the workspace (notify.messages) carry the
// capability links of identity.md §3 (closure confirmations, password resets, staff verification links); an export
// never contains them. And an archive that was built but whose row cannot be recorded is unlinked again rather than
// left behind as an orphaned large object.
func TestWorkspaceExportLeavesStoredMessagesOut(t *testing.T) {
	mod := identity.New()
	env := testkit.New(t, mod, notify.NewWithConfig(messaging.Config{}))
	ctx := context.Background()
	if _, err := seed.Run(ctx, env.Deps); err != nil {
		t.Fatalf("seed: %v", err)
	}
	owner := login(t, env, "owner@dhakathreads.test", pw)
	tenant := owner.Tenant.ID
	const planted = "https://console.owletly.test/privacy/closure/confirm?token=planted-secret-token-7f3a"
	now := env.Clock.Now()
	if err := env.DB.InTenantTx(ctx, tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO notify.messages (id, tenant_id, channel, template, category, locale, recipient, recipient_hash, subject,
			body_text, body_html, status, created_at, updated_at, sent_at)
			VALUES ($1, $2, 'email', 'generic_alert', 'privacy', 'en', 'owner@dhakathreads.test', 'h', 'Confirm closing your workspace', $3, $4, 'sent', $5, $5, $5)`,
			ids.New(), tenant, "Confirm here: "+planted, `<a href="`+planted+`">Confirm</a>`, now)
		return err
	}); err != nil {
		t.Fatalf("stored message: %v", err)
	}

	rec := env.Do(t, "POST", "/v1/identity/privacy/exports", owner.AccessToken, nil)
	testkit.Status(t, rec, 202)
	if n := env.RunJobs(t, identity.JobWorkspaceExport); n != 1 {
		t.Fatalf("export jobs run = %d", n)
	}
	v := privacyOf(t, env, owner.AccessToken)
	if v.Export == nil || v.Export.Status != "ready" {
		t.Fatalf("ready view = %+v", v)
	}
	u, err := url.Parse(v.Export.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	rec = env.Do(t, "GET", u.Path+"?"+u.RawQuery, "", nil)
	testkit.Status(t, rec, 200)
	body := rec.Body.Bytes()
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
		if strings.HasPrefix(f.Name, "notify/messages") {
			t.Fatalf("the stored emails are in the archive: %s", f.Name)
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r)
		_ = r.Close()
		if bytes.Contains(b, []byte(planted)) || bytes.Contains(b, []byte("planted-secret-token")) {
			t.Fatalf("an emailed capability link is in the archive: %s", f.Name)
		}
		if f.Name == "manifest.json" && !bytes.Contains(b, []byte("emails and SMS Owletly sent you")) {
			t.Fatalf("the root manifest does not say the stored messages are left out:\n%s", b)
		}
	}
	if _, ok := zr.Open("identity/memberships.csv"); ok != nil {
		t.Fatalf("the workspace's own tables are still there: %v", names)
	}

	// a built archive whose row cannot be recorded is unlinked again
	oid, err := identity.BuildExportArchive(ctx, mod, tenant)
	if err != nil {
		t.Fatal(err)
	}
	var objects int
	if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM pg_largeobject_metadata WHERE oid = $1`, oid).Scan(&objects)
	}); err != nil {
		t.Fatal(err)
	}
	if objects != 1 {
		t.Fatalf("built archive objects = %d", objects)
	}
	if err := identity.RecordExport(ctx, mod, tenant, uuid.New(), oid); err == nil {
		t.Fatal("recording on a row that does not exist must fail")
	}
	if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM pg_largeobject_metadata WHERE oid = $1`, oid).Scan(&objects)
	}); err != nil {
		t.Fatal(err)
	}
	if objects != 0 {
		t.Fatalf("the archive nobody recorded is still stored (%d)", objects)
	}
}
