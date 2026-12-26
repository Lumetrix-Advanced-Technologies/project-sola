package ops

// Unit regression tests added by the adversarial review (see
// review_regression_test.go for the integration ones).

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// R12: the two-person rule compared approved_by with the operator's user id
// (and, in the transaction, display name) but not their email, so an
// operator could approve their own global kill switch with their address.
func TestReviewSelfApprovalByEmailRefused(t *testing.T) {
	strict := defaultSettings()
	strict.RequireIncidentForGlobalKill = true
	me := httpx.Principal{UserID: uuid.New(), Name: "Rahim Uddin", Email: "rahim@owletly.local", PlatformAdmin: true}
	for _, approver := range []string{"rahim@owletly.local", " RAHIM@owletly.local ", me.UserID.String(), "rahim uddin"} {
		err := validateKill("closer", KillSwitchInput{Reason: "loops on customers", ApprovedBy: approver}, strict, me)
		if err == nil || apperr.From(err).Code != "global_kill_needs_approval" {
			t.Errorf("approved_by %q (the operator themselves) accepted: %v", approver, err)
		}
	}
	must.NoErr(t, validateKill("closer", KillSwitchInput{Reason: "loops on customers", ApprovedBy: "farzana@owletly.local"}, strict, me), "a second operator must be accepted")
}

// R13: the tenant-data read reason was cut at 200 bytes, splitting Bengali
// (multi-byte) text mid-rune and storing U+FFFD garbage in the audit log.
func TestReviewReasonTruncationKeepsUTF8(t *testing.T) {
	in := strings.Repeat("গ্রাহকের অভিযোগ যাচাই ", 20) // Bengali, 3 bytes per rune
	out := cleanReason(in)
	if !utf8.ValidString(out) {
		t.Fatalf("reason is not valid UTF-8: %q", out)
	}
	if n := utf8.RuneCountInString(out); n == 0 || n > reasonMaxRunes {
		t.Fatalf("reason runes = %d", n)
	}
	if got := cleanReason("  line1\nline2\x00 "); got != "line1 line2" {
		t.Fatalf("control characters: %q", got)
	}
	if got := cleanReason(" "); got != "ops console" {
		t.Fatalf("empty reason: %q", got)
	}
}

// R9 (unit): even a stale stored layer without identity in
// maintenance_exempt_modules never blocks identity (operators must be able
// to sign in to end maintenance), and the schema refuses such a layer.
func TestReviewMaintenanceNeverBlocksIdentity(t *testing.T) {
	st := defaultSettings()
	st.MaintenanceMode = true
	st.MaintenanceExemptModules = nil
	now := time.Now()
	for _, surface := range []string{surfaceAPI, surfacePublic, surfaceHooks} {
		if maintenanceBlocks(st, now, maintenanceRequest{Module: "identity", Surface: surface}) {
			t.Errorf("identity blocked on %s", surface)
		}
	}
	if !maintenanceBlocks(st, now, maintenanceRequest{Module: "closer", Surface: surfacePublic}) {
		t.Error("closer must be blocked")
	}
	fields := schemaErrors(t, map[string]any{"maintenance_exempt_modules": []any{"closer"}})
	if len(fields) == 0 || !strings.Contains(fields[0].Field, "maintenance_exempt_modules") {
		t.Fatalf("exempt list without identity accepted: %+v", fields)
	}
}

// R4 (unit): tenant patches validate the timezone like creation does.
func TestReviewTenantPatchTimezone(t *testing.T) {
	for _, tz := range []string{"", " ", "Local", "Mars/Olympus"} {
		p := TenantPatchInput{Timezone: &tz}
		if err := p.validate(); err == nil {
			t.Errorf("timezone %q accepted", tz)
		}
	}
	tz := " Asia/Dhaka "
	p := TenantPatchInput{Timezone: &tz}
	if err := p.validate(); err != nil || *p.Timezone != "Asia/Dhaka" {
		t.Fatalf("Asia/Dhaka: %v %q", err, *p.Timezone)
	}
	in := CreateTenantInput{Slug: "ok-shop", Name: "OK", Timezone: "Local"}
	if err := in.validate(); err == nil {
		t.Fatal("create with timezone Local accepted")
	}
}

// R1 (unit): the page fetch never asks the platform queue for more than 200.
func TestReviewJobFetchLimit(t *testing.T) {
	for _, c := range []struct{ limit, fetch int }{{1, 2}, {50, 51}, {199, 200}, {200, 200}} {
		if got := jobFetchLimit(c.limit); got != c.fetch {
			t.Errorf("jobFetchLimit(%d) = %d, want %d", c.limit, got, c.fetch)
		}
	}
}

// schemaErrors validates defaults ⊕ over against the ops settings schema and
// returns the field errors (nil when valid).
func schemaErrors(t *testing.T, over map[string]any) []apperr.FieldError {
	t.Helper()
	err := jsonschemax.MustCompile("ops-review", New().Manifest().Settings.Schema).Validate(mergeInto(New().Manifest().Settings.Defaults, over))
	if err == nil {
		return nil
	}
	return apperr.From(err).Fields
}

// R14: masked settings revealed the last 4 characters of every secret of 12+
// characters, merchant PASSWORDS included (shield credentials.bkash.password,
// credentials.pathao.password): a third of a 12-character password shown to
// every operator and kept in the audit log for good. Tails stay for tokens
// and keys; password-like fields never reveal anything.
func TestReviewPasswordsNeverRevealTail(t *testing.T) {
	secret := func() map[string]any {
		return map[string]any{"type": "string", "writeOnly": true, "format": "password"}
	}
	schema := map[string]any{"type": "object", "properties": map[string]any{
		"api_key": secret(),
		"credentials": map[string]any{"type": "object", "properties": map[string]any{
			"bkash":  map[string]any{"type": "object", "properties": map[string]any{"app_key": secret(), "password": secret(), "username": secret()}},
			"nagad":  map[string]any{"type": "object", "properties": map[string]any{"merchant_private_key": secret()}},
			"portal": map[string]any{"type": "object", "properties": map[string]any{"passphrase": secret(), "login_pin": secret()}},
		}},
	}}
	doc := map[string]any{"api_key": "sk_live_0123456789abcd", "credentials": map[string]any{
		"bkash":  map[string]any{"app_key": "bk_app_key_0001112223", "password": "Dhaka@Threads2026", "username": "dhakathreads01"},
		"nagad":  map[string]any{"merchant_private_key": "MIIEvQIBADANBgkqhkiG9w0BAQEFAASC"},
		"portal": map[string]any{"passphrase": "correct horse battery", "login_pin": "123456789012"},
	}}
	masked := maskDoc(doc, secretPaths(schema), 4)
	creds := masked["credentials"].(map[string]any)
	for _, leaf := range []struct{ group, key string }{{"bkash", "password"}, {"nagad", "merchant_private_key"}, {"portal", "passphrase"}, {"portal", "login_pin"}} {
		if got := creds[leaf.group].(map[string]any)[leaf.key]; got != maskDots {
			t.Errorf("%s.%s masked as %q: password-like secrets must not reveal a tail", leaf.group, leaf.key, got)
		}
	}
	if got := masked["api_key"]; got != maskDots+"abcd" {
		t.Errorf("api_key = %q (tokens keep their tail)", got)
	}
	if got := creds["bkash"].(map[string]any)["app_key"]; got != maskDots+"2223" {
		t.Errorf("app_key = %q", got)
	}
}

// R15: tenant creation checked only the LENGTH of country and currency
// ("B1", "৳৳" passed: the byte length of "৳" is 3) and not the locale at all,
// so codes that country packs and money formatting key on could be garbage.
func TestReviewTenantCodesValidated(t *testing.T) {
	bad := []CreateTenantInput{
		{Country: "B1"}, {Country: "1D"}, {Currency: "৳"}, {Currency: "BD1"}, {Locale: strings.Repeat("x", 300)}, {Locale: "bn_BD!"},
	}
	for _, in := range bad {
		in.Slug, in.Name = "code-check", "Code Check"
		if err := in.validate(); err == nil {
			t.Errorf("accepted %+v", in)
		}
	}
	ok := CreateTenantInput{Slug: "code-check", Name: "Code Check", Country: "bd", Currency: "bdt", Locale: "bn-BD"}
	if err := ok.validate(); err != nil || ok.Country != "BD" || ok.Currency != "BDT" {
		t.Fatalf("valid codes rejected: %v %+v", err, ok)
	}
	loc := "en_US!"
	if err := (&TenantPatchInput{Locale: &loc}).validate(); err == nil {
		t.Error("patch accepted locale en_US!")
	}
}
