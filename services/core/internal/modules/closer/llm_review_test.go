package closer

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// repoRoot is the repository checkout, from this package's directory (services/core/internal/modules/closer).
var repoRoot = filepath.Join("..", "..", "..", "..", "..")

// llmOnPreset matches a configuration that switches the AI model on: a Go map or struct literal or an assignment
// (cfg.LLMEnabled = true), a setter call or SQL (jsonb_build_object('llm_enabled', true), jsonb_set(…,
// '{llm_enabled}', 'true')), JSON in a migration, seed or fixture, YAML, an env-style line, or a TypeScript object
// (llmEnabled: true, llm_enabled: on ? true : null). A comparison (== true) is not a preset.
var llmOnPreset = regexp.MustCompile(`(?i)\bllm_?enabled\b["']?\s*(?::=|=>|[:=])\s*["']?true\b` +
	`|\bllm_?enabled\b\}?["']?\s*,\s*["']?true\b` +
	`|\bllm_?enabled\b["']?\s*[:=]\s*[^,;}\n=]*\?\s*true\b`)

// acceptedReviews lists the committed model reviews that say "Status: accepted" (services/brain/scorecards/<run>/
// REVIEW.md, beta D3). owletly-brain's own checker (`python -m owletly_brain.scorecards check`, CI's brain-scorecard
// workflow) enforces everything else an accepted review needs: a rater, the date, 50 accepted replies and none
// rejected, the scorecard's gates on the server profile.
func acceptedReviews(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(repoRoot, "services", "brain", "scorecards", "*", "REVIEW.md"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	status := regexp.MustCompile(`(?im)^- Status:\s*accepted\s*$`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if status.Match(b) {
			out = append(out, filepath.Base(filepath.Dir(f)))
		}
	}
	return out
}

// Beta D3 (D-1125, kb/runbooks/ai-models.md §4.6): the AI model phrases no shop's replies until it passed the
// scorecard on the real server AND a Bangla speaker's review of 50 accepted replies is committed. Until then
// llm_enabled stays off for every workspace: the default is off, and nothing in the repository — core's code, its
// migrations and seeds, the deploy files, the web apps and the SDK — switches it on. Even after an accepted review the
// default stays off: a workspace turns it on only by its owner's consent under the merchant terms (§9 AI features), or
// the operator does for a pilot workspace whose owner agreed (decision log, beta D7).
//
// What this test cannot see is a switch-on at run time: an owner or an operator can still set llm_enabled on a
// workspace before any review exists. That step is held by process, not code — the runbook (ai-models.md §4.6 step
// 7), the audited settings change, and ops' System card, which shows "Awaiting review" until owletly-brain reports an
// accepted review for the server's profile. closer does not refuse the setting at run time because the demo
// recorder and the E2E flows switch it on against the fake model (owletly_brain.fakellm) on throw-away stacks.
func TestLLMEnabledStaysOffUntilACommittedModelReview(t *testing.T) {
	if on, _ := settingsSpec().Defaults["llm_enabled"].(bool); on {
		t.Fatal("closer's llm_enabled defaults to on: it is off for every workspace until the owner consents")
	}
	if (Settings{}).ReplyMode() != "template" {
		t.Fatal("a workspace without llm_enabled must get templates only")
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "services", "brain", "scorecards", "README.md")); err != nil {
		t.Fatalf("the tracked scorecards folder is missing: %v", err)
	}
	var presets []string
	scan := func(root string, skip func(rel string) bool) {
		err := filepath.WalkDir(filepath.Join(repoRoot, root), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(repoRoot, path)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				// never the git-ignored model files (deploy/ai/models: gigabytes), build output or scratch space
				switch d.Name() {
				case "node_modules", "testdata", "models", "tmp", "out", "bin", "dist":
					return filepath.SkipDir
				}
				if strings.HasPrefix(d.Name(), ".") && path != filepath.Join(repoRoot, root) {
					return filepath.SkipDir
				}
				return nil
			}
			if skip(rel) || !configFile(rel) {
				return nil
			}
			if info, err := d.Info(); err != nil || info.Size() > 2<<20 {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for i, line := range strings.Split(string(b), "\n") {
				if llmOnPreset.MatchString(line) && !strings.HasPrefix(strings.TrimSpace(line), "//") &&
					!strings.HasPrefix(strings.TrimSpace(line), "#") {
					presets = append(presets, rel+":"+strconv.Itoa(i+1)+": "+strings.TrimSpace(line))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// core: production code, migrations and seeds (tests switch it on for their own throw-away tenants)
	scan(filepath.Join("services", "core"), func(rel string) bool { return strings.HasSuffix(rel, "_test.go") })
	// the server's files: compose, env templates, profiles, scripts
	scan("deploy", func(rel string) bool { return strings.Contains(rel, "/tests/") })
	// the web apps and the SDK (console defaults, seeds, fixtures). Not their tests, and not apps/demo: the demo
	// recorder switches AI replies on for its own throw-away stack whose only model is owletly_brain.fakellm.
	webTest := func(rel string) bool {
		base := filepath.Base(rel)
		return strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") || strings.Contains(rel, "/e2e/") ||
			strings.Contains(rel, "/__tests__/")
	}
	scan("apps", func(rel string) bool { return strings.HasPrefix(rel, "apps/demo/") || webTest(rel) })
	scan("packages", webTest)
	if len(presets) > 0 {
		if reviews := acceptedReviews(t); len(reviews) == 0 {
			t.Fatalf("llm_enabled is switched on in the repository while no model review is accepted "+
				"(services/brain/scorecards/*/REVIEW.md, kb/runbooks/ai-models.md §4.6):\n%s", strings.Join(presets, "\n"))
		}
		t.Logf("presets with an accepted review (%v): %v", acceptedReviews(t), presets)
	}
	// the self-check itself: the pattern sees each way a preset could be written
	for _, s := range []string{`"llm_enabled": true`, `'{"llm_enabled":true}'::jsonb`, `llm_enabled: true`, `LLM_ENABLED=true`,
		`LLMEnabled: true,`, `cfg.LLMEnabled = true`, `s.LLMEnabled=true`, `LLMEnabled := true`,
		`jsonb_build_object('llm_enabled', true)`, `jsonb_set(settings, '{llm_enabled}', 'true')`,
		`set(ctx, "llm_enabled", true)`, `llmEnabled: true`, `values: { llm_enabled: true }`,
		`values: { llm_enabled: on ? true : null }`, `"llm_enabled" => true`} {
		if !llmOnPreset.MatchString(s) {
			t.Fatalf("the preset pattern misses %s", s)
		}
	}
	for _, s := range []string{`"llm_enabled":       false,`, `llm_enabled_note: true`, `if s.LLMEnabled == true {`,
		`"llm_enabled", false)`, `llm_enabled: on ? false : null`, `cfg.LLMEnabled = false`} {
		if llmOnPreset.MatchString(s) {
			t.Fatalf("the preset pattern matches %s", s)
		}
	}
}

// configFile: the kinds of file a preset could live in (source, migrations, seeds, compose, env templates, scripts,
// the web apps' code and fixtures).
func configFile(rel string) bool {
	switch filepath.Ext(rel) {
	case ".go", ".sql", ".json", ".yaml", ".yml", ".env", ".example", ".sh", ".toml", ".conf",
		".ts", ".tsx", ".js", ".mjs", ".cjs":
		return true
	}
	return false
}
