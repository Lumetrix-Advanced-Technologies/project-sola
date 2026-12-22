package main

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/all"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// The alpha's CLI (founders' answers of 2026-12-07): the first operator (A-13), the access list (A-14), a tester
// workspace (A-27) and the graduation dry run, against a real database. One-time passwords are printed once and never
// reach the audit log.
func TestAlphaCLI(t *testing.T) {
	database := testkit.NewDB(t, all.Modules()...)
	t.Setenv("OWLETLY_DATABASE_URL", testkit.URL(database))
	t.Setenv("OWLETLY_ENV", "dev")
	t.Setenv("OWLETLY_NATS_URL", "")
	t.Setenv("OWLETLY_REDIS_URL", "")
	t.Setenv("OWLETLY_BRAIN_URL", "")
	t.Setenv("OWLETLY_KB_DIR", "")
	t.Setenv("OWLETLY_LOG_LEVEL", "error")
	t.Setenv("OWLETLY_SIM_STATE_DIR", "")
	cli := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(args, &out)
		return out.String(), err
	}
	pwRe := regexp.MustCompile(`one-time password \(shown once[^)]*\): (\S+)`)

	out, err := cli("admin", "create", "--email", "Ops-Lead@Owletly.test", "--name", "Ops Lead")
	if err != nil || !strings.Contains(out, "created (1 operator(s) now)") {
		t.Fatalf("admin create: %v\n%s", err, out)
	}
	m := pwRe.FindStringSubmatch(out)
	if m == nil || len(m[1]) != 20 {
		t.Fatalf("no one-time password in %q", out)
	}
	opsPassword := m[1]
	if out, err = cli("admin", "list"); err != nil || !strings.Contains(out, "ops-lead@owletly.test") {
		t.Fatalf("admin list: %v\n%s", err, out)
	}

	out, err = cli("workspace", "create", "--name", "Rangpur Crafts", "--slug", "rangpur-crafts", "--owner-email", "mina@rangpur.test",
		"--owner-name", "Mina", "--profile", "shop")
	if err != nil || !strings.Contains(out, `workspace "Rangpur Crafts" (rangpur-crafts) created: profile shop, plan alpha (applied: true)`) ||
		!strings.Contains(out, "on the access list: true") {
		t.Fatalf("workspace create: %v\n%s", err, out)
	}
	m = pwRe.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no owner password in %q", out)
	}
	ownerPassword := m[1]
	if out, err = cli("allowlist", "add", "rafi@rangpur.test", "--note", "shop staff"); err != nil || !strings.Contains(out, "1 new") {
		t.Fatalf("allowlist add: %v\n%s", err, out)
	}
	if out, err = cli("allowlist", "list"); err != nil || !strings.Contains(out, "mina@rangpur.test") || !strings.Contains(out, "rafi@rangpur.test") {
		t.Fatalf("allowlist list: %v\n%s", err, out)
	}
	// BUG-0852: the reset says whether the person was told (here: two-step login was never on, so nobody is)
	if out, err = cli("admin", "reset-two-step", "--email", "mina@rangpur.test"); err != nil || !strings.Contains(out, "was reset") ||
		!strings.Contains(out, "it was already off, so no security notice was sent") {
		t.Fatalf("admin reset-two-step: %v\n%s", err, out)
	}
	// dev configuration: every live gate that needs prod blocks, nothing is deleted
	out, err = cli("alpha", "graduate")
	if err == nil || !strings.Contains(out, "REFUSED") || !strings.Contains(out, "env.live_mode") || !strings.Contains(out, "rangpur-crafts") {
		t.Fatalf("graduate dry run: %v\n%s", err, out)
	}
	if out, err = cli("alpha", "status"); err != nil || !strings.Contains(out, "live gates:") {
		t.Fatalf("alpha status must never fail: %v\n%s", err, out)
	}
	// the payments live gates (beta plan A5) are printed with the rest: the rails, the platform Stripe keys, no simulated
	// account left (none connected here)
	for _, key := range []string{"payments.live_rail.bkash", "payments.live_rail.stripe", "payments.stripe_keys", "payments.stripe_mode",
		"payments.stripe_connect_secret", "payments.no_simulated_accounts"} {
		if !strings.Contains(out, key) {
			t.Fatalf("alpha status lacks the %s gate:\n%s", key, out)
		}
	}
	if !regexp.MustCompile(`ok\s+payments\.no_simulated_accounts`).MatchString(out) || !regexp.MustCompile(`ok\s+payments\.live_rail\.bkash`).MatchString(out) {
		t.Fatalf("payments gates on a fresh database:\n%s", out)
	}

	// the audit log has the CLI as actor and never a one-time password
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, testkit.URL(database))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var n, leaks int
	if err := conn.QueryRow(ctx, `SELECT count(*) FILTER (WHERE actor_id = 'owletly-cli'),
		count(*) FILTER (WHERE coalesce(after::text, '') LIKE '%' || $1 || '%' OR coalesce(after::text, '') LIKE '%' || $2 || '%')
		FROM platform.audit_log`, opsPassword, ownerPassword).Scan(&n, &leaks); err != nil {
		t.Fatal(err)
	}
	if n < 4 || leaks != 0 {
		t.Fatalf("audit: %d CLI entries, %d with a one-time password", n, leaks)
	}
}

func TestRedactHidesShownOnceValues(t *testing.T) {
	got := module.RedactShownOnce(map[string]any{"owner": map[string]any{"email": "a@b.test", "temporary_password": "Secret-123"},
		"list": []any{map[string]any{"recovery_codes": []string{"x"}}}})
	s := strings.Join(strings.Fields(strings.ReplaceAll(strings.ReplaceAll(fmtAny(got), "\n", " "), "\t", " ")), " ")
	if strings.Contains(s, "Secret-123") || strings.Contains(s, `"x"`) || !strings.Contains(s, "a@b.test") {
		t.Fatalf("redacted %s", s)
	}
}

func fmtAny(v any) string {
	var b bytes.Buffer
	_ = printJSON(&b, v)
	return b.String()
}
