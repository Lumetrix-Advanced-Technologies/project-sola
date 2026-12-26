package ops_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The retention schedule (kb/architecture/data-protection/retention-schedule.md, E16) names, row by row, the setting,
// constant or compose default that enforces each period. These tests hold the two sides together: the number in the
// schedule's "Default (as built)" cell is the number in the code, and the folder is reachable from the KB index and
// from security.md §6. Changing a retention in code without the schedule, or the other way round, fails here.

// repoRoot is the repository, seen from this package (services/core/internal/modules/ops).
var repoRoot = filepath.Join("..", "..", "..", "..", "..")

func readRepo(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
	if os.IsNotExist(err) {
		t.Skipf("%s not in this checkout", rel)
	}
	must.NoErr(t, err)
	return string(b)
}

// scheduleRows returns the schedule's rows by their "#" cell (R01…), each as its cells trimmed.
func scheduleRows(t *testing.T) map[string][]string {
	t.Helper()
	rows := map[string][]string{}
	header := 0
	for _, line := range strings.Split(readRepo(t, "kb/architecture/data-protection/retention-schedule.md"), "\n") {
		if !strings.HasPrefix(line, "| ") {
			continue
		}
		cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if cells[0] == "#" {
			header = len(cells)
			continue
		}
		if header == 0 || !regexp.MustCompile(`^R\d{2}$`).MatchString(cells[0]) {
			continue
		}
		if len(cells) != header {
			t.Errorf("retention-schedule.md row %s has %d cells, the header %d", cells[0], len(cells), header)
			continue
		}
		rows[cells[0]] = cells
	}
	if len(rows) == 0 {
		t.Fatal("retention-schedule.md: no R rows found")
	}
	return rows
}

func TestRetentionScheduleMatchesTheCode(t *testing.T) {
	rows := scheduleRows(t)
	const defaultCol = 3 // "#", "Data", "Where it lives", "Default (as built)", …
	// Each check: the schedule row must say `doc` in its Default cell, and the source file must match `code`.
	checks := []struct {
		row, doc, file, code string
	}{
		{"R01", "730 days", "services/core/internal/modules/shield/settings.go", `json:"network_max_age_days"[^\x60]* default:"730"`},
		{"R02", "365 days", "services/core/internal/modules/shield/settings.go", `json:"blacklist_report_ttl_days"[^\x60]* default:"365"`},
		{"R03", "730 days", "services/core/internal/modules/closer/settings.go", `json:"message_retention_days"[^\x60]* default:"730"`},
		{"R05", "7 years", "services/core/internal/modules/ops/actions.go", `AuditRetentionFloorDays = 7 \* 365\b`},
		{"R08", "7 days", "services/core/internal/platform/app/app.go", `Relay\.Prune\(ctx, 7\*24\*time\.Hour\)`},
		{"R09", "14 days", "services/core/internal/platform/app/app.go", `Jobs\.Prune\(ctx, 14\*24\*time\.Hour\)`},
		{"R10", "24 hours", "services/core/internal/platform/httpx/idempotency.go", `IdempotencyTTL\s*=\s*24 \* time\.Hour`},
		{"R11", "7 days", "deploy/prod/compose.yml", `-retentionPeriod=\$\{OWLETLY_LOGS_RETENTION:-7d\}`},
		{"R12", "30 days", "deploy/prod/compose.yml", `-retentionPeriod=\$\{OWLETLY_METRICS_RETENTION:-30d\}`},
		{"R13", "14 days", "deploy/prod/compose.yml", `OWLETLY_BACKUP_KEEP_WITHIN: \$\{OWLETLY_BACKUP_KEEP_WITHIN:-14d\}`},
		{"R13", "14 days", "deploy/prod/backup/lib.sh", `OWLETLY_BACKUP_KEEP_WITHIN:=14d`},
		{"R14", "7 nightly fulls", "deploy/prod/compose.yml", `OWLETLY_PITR_KEEP_FULL: \$\{OWLETLY_PITR_KEEP_FULL:-7\}`},
		{"R15", "30 days after the order closes", "services/core/internal/integrations/commerce/amazon.go", `AmazonPIIRetentionDays = 30\b`},
		{"R15", "90 days after it was placed", "services/core/internal/modules/connect/retention.go", `retentionOpenDays = 90\b`},
		{"R17", "`meta_deletion_review_days`", "services/core/internal/modules/connect/settings.go", `json:"meta_deletion_review_days"[^\x60]* default:"7"`},
		{"R18", "24 hours", "services/core/internal/modules/identity/export.go", `exportLinkTTL\s*=\s*24 \* time\.Hour`},
		{"R18", "one export a day", "services/core/internal/modules/identity/export.go", `exportInterval\s*=\s*24 \* time\.Hour`},
		{"R19", "30 days", "services/core/internal/modules/identity/close.go", `closureDelay\s*=\s*30 \* 24 \* time\.Hour`},
		{"R19", "24 hours", "services/core/internal/modules/identity/close.go", `closureConfirmTTL\s*=\s*24 \* time\.Hour`},
		{"R21", "180 days", "services/core/internal/modules/notify/settings.go", `json:"messages_days"[^\x60]* default:"180"`},
		{"R22", "365 days", "services/core/internal/modules/notify/settings.go", `json:"feedback_days"[^\x60]* default:"365"`},
		{"R22", "90 days", "services/core/internal/modules/notify/settings.go", `json:"screenshots_days"[^\x60]* default:"90"`},
		{"R24", "90 days", "services/core/internal/modules/checkout/settings.go", `json:"purge_after_days"[^\x60]* default:"90"`},
		{"R25", "12 hours", "services/core/internal/modules/identity/domain.go", `json:"session_ttl_hours"[^\x60]* default:"12"`},
		{"R26", "access 60 minutes", "services/core/internal/modules/identity/oauth.go", `json:"access_token_minutes"[^\x60]* default:"60"`},
		{"R26", "refresh 30 days", "services/core/internal/modules/identity/oauth.go", `json:"refresh_token_days"[^\x60]* default:"30"`},
		{"R26", "codes deleted 24 h after expiry", "services/core/internal/modules/identity/oauth.go", `DELETE FROM identity\.oauth_codes WHERE expires_at < \$1\x60, now\.Add\(-24\*time\.Hour\)`},
		{"R26", "tokens 7 days after expiry", "services/core/internal/modules/identity/oauth.go", `DELETE FROM identity\.oauth_tokens WHERE expires_at < \$1 OR revoked_at < \$1\x60, now\.Add\(-7\*24\*time\.Hour\)`},
		{"R27", "verification link 24 h", "services/core/internal/modules/identity/recovery.go", `emailVerifyTTL\s*=\s*24 \* time\.Hour`},
		{"R27", "reset link 30 minutes", "services/core/internal/modules/identity/recovery.go", `passwordResetTTL\s*=\s*30 \* time\.Minute`},
		{"R28", "challenge 5 minutes", "services/core/internal/modules/identity/mfa.go", `mfaChallengeTTL\s*=\s*5 \* time\.Minute`},
		{"R28", "7 days from the first wrong code", "services/core/internal/modules/identity/mfa.go", `mfaFailWindow\s*=\s*7 \* 24 \* time\.Hour`},
		{"R29", "15 minutes", "services/core/internal/modules/closer/meta_connect.go", `metaSessionTTL\s*=\s*15 \* time\.Minute`},
		{"R33", "24 hours", "services/core/internal/modules/shield/settings.go", `json:"courier_history_cache_ttl_hours"[^\x60]* default:"24"`},
		{"R34", "30 days", "services/core/internal/contracts/shopper_notice.go", `DeviceKeyRetention = 30 \* 24 \* time\.Hour`},
		{"R34", "30 days", "services/core/internal/modules/checkout/module.go", `d\.Jobs\.Every\(JobForgetDeviceKeys, 24\*time\.Hour\)`},
		{"R34", "30 days", "services/core/internal/modules/shield/device.go", `device_recorded_at < \$1`},
	}
	for _, c := range checks {
		row, ok := rows[c.row]
		if !ok {
			t.Errorf("retention-schedule.md has no row %s", c.row)
			continue
		}
		if !strings.Contains(row[defaultCol], c.doc) {
			t.Errorf("%s: the Default cell %q does not say %q", c.row, row[defaultCol], c.doc)
		}
		if src := readRepo(t, c.file); !regexp.MustCompile(c.code).MatchString(src) {
			t.Errorf("%s: %s no longer matches %q: the code moved or the number changed; change the schedule with it", c.row, c.file, c.code)
		}
	}
	// The two numbers this package can see directly agree with the schedule as well.
	if ops.AuditRetentionFloorDays != 7*365 {
		t.Errorf("AuditRetentionFloorDays = %d, the schedule's R05 says 7 years", ops.AuditRetentionFloorDays)
	}
	if httpx.IdempotencyTTL != 24*time.Hour {
		t.Errorf("httpx.IdempotencyTTL = %s, the schedule's R10 says 24 hours", httpx.IdempotencyTTL)
	}
	// Every row names what enforces it, or says that nothing does.
	for id, row := range rows {
		if strings.TrimSpace(row[4]) == "" {
			t.Errorf("%s: the Enforced by cell is empty", id)
		}
	}
}

// The schedule's jobs exist under the names it gives (a renamed job would leave the runbooks pointing at nothing).
func TestRetentionScheduleNamesRealJobs(t *testing.T) {
	schedule := readRepo(t, "kb/architecture/data-protection/retention-schedule.md")
	for _, j := range []struct{ name, file string }{
		{"shield.purge_network", "services/core/internal/modules/shield/domain.go"},
		{"closer.retention_purge", "services/core/internal/modules/closer/domain.go"},
		{"ops.audit_retention", "services/core/internal/modules/ops/domain.go"},
		{"connect.pii_retention", "services/core/internal/modules/connect/retention.go"},
		{"identity.privacy_expire_exports", "services/core/internal/modules/identity/export.go"},
		{"identity.privacy_purge_due", "services/core/internal/modules/identity/close.go"},
		{"identity.oauth_prune", "services/core/internal/modules/identity/oauth.go"},
		{"notify.maintenance", "services/core/internal/modules/notify/service.go"},
	} {
		if !strings.Contains(schedule, "`"+j.name+"`") {
			t.Errorf("retention-schedule.md does not name job %s", j.name)
		}
		if !strings.Contains(readRepo(t, j.file), `"`+j.name+`"`) {
			t.Errorf("%s does not define job %q any more; rename it in the schedule and the runbooks too", j.file, j.name)
		}
	}
}

// The folder is indexed where readers look for it, and its own README lists every document in it.
func TestDataProtectionFolderIsIndexed(t *testing.T) {
	const folder = "kb/architecture/data-protection"
	readme := readRepo(t, folder+"/README.md")
	entries, err := os.ReadDir(filepath.Join(repoRoot, filepath.FromSlash(folder)))
	must.NoErr(t, err)
	n := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") || e.Name() == "README.md" {
			continue
		}
		n++
		if !strings.Contains(readme, "]("+e.Name()+")") {
			t.Errorf("%s/README.md does not link %s", folder, e.Name())
		}
	}
	if n < 5 {
		t.Errorf("%s holds %d documents besides the README, E16 asks for five", folder, n)
	}
	if kb := readRepo(t, "kb/README.md"); !strings.Contains(kb, "architecture/data-protection/README.md") {
		t.Error("kb/README.md §2 does not list architecture/data-protection/README.md")
	}
	sec := readRepo(t, "kb/architecture/security.md")
	start := strings.Index(sec, "\n## 6. Data protection")
	end := strings.Index(sec, "\n## 7. ")
	if start < 0 || end < start {
		t.Fatal("security.md: §6 Data protection not found")
	}
	if !strings.Contains(sec[start:end], "data-protection/README.md") || !strings.Contains(sec[start:end], "data-protection/retention-schedule.md") {
		t.Error("security.md §6 does not link the data-protection folder and its retention schedule")
	}
}
