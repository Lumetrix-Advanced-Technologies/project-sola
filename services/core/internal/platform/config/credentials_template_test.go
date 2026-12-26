package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// D-1676: the one template (deploy/prod/.env.example §5.7) lists every platform credential variable the code reads,
// compose.yml passes each one to core-api and core-worker, and gen-secrets.sh --check knows each one, so a variable
// cannot be added to the code without the deployment learning it (and the other way round: the template names no
// variable the code ignores). The identifiers --check never judges as test values (PLATFORM_PUBLIC) are exactly the
// fields marked public here, so a live file --check passes is never refused at the container's start. Skipped when the
// deploy tree is not beside the module (a packaged build).
func TestCredentialEnvNamesMatchTheDeployTemplate(t *testing.T) {
	prod := filepath.Join("..", "..", "..", "..", "..", "deploy", "prod")
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(prod, name))
		if err != nil {
			t.Skipf("deploy tree not available: %v", err)
		}
		return string(b)
	}
	example, compose, gen := read(".env.example"), read("compose.yml"), read("gen-secrets.sh")
	names := CredentialEnvNames()
	if len(names) < 40 {
		t.Fatalf("only %d credential variables", len(names))
	}
	for _, n := range names {
		if !strings.Contains(example, "\n# "+n+"=") && !strings.Contains(example, "\n"+n+"=") {
			t.Errorf("%s is not in deploy/prod/.env.example §5.7", n)
		}
		if !strings.Contains(compose, "    "+n+": ${"+n+":-}") {
			t.Errorf("%s is not passed to core-api / core-worker in deploy/prod/compose.yml (&core-env)", n)
		}
		if !strings.Contains(gen, n) {
			t.Errorf("%s is unknown to deploy/prod/gen-secrets.sh --check", n)
		}
	}
	// nothing in the template's §5.7 that the code does not read (a typo in the template would configure nothing)
	known := map[string]bool{}
	for _, n := range names {
		known[n] = true
	}
	section := example[strings.Index(example, "# 5.7 "):]
	section = section[:strings.Index(section, "\n# ───")]
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, "# OWLETLY_") || !strings.HasSuffix(line, "=") {
			continue
		}
		if n := strings.TrimSuffix(strings.TrimPrefix(line, "# "), "="); !known[n] {
			t.Errorf("%s is in .env.example §5.7 but owletly-core reads no such variable", n)
		}
	}
	// the public identifiers: one list in the shell, the `public` flags here
	const marker = "\nPLATFORM_PUBLIC=\""
	i := strings.Index(gen, marker)
	if i < 0 {
		t.Fatal("gen-secrets.sh has no PLATFORM_PUBLIC list")
	}
	list := gen[i+len(marker):]
	list = list[:strings.Index(list, "\"")]
	shellPublic := map[string]bool{}
	for _, n := range strings.Fields(list) {
		shellPublic[n] = true
	}
	goPublic := map[string]bool{}
	for _, p := range providers() {
		for _, f := range p.fields {
			if f.public {
				goPublic[f.env] = true
			}
		}
	}
	for n := range goPublic {
		if !shellPublic[n] {
			t.Errorf("%s is public in config but gen-secrets.sh PLATFORM_PUBLIC judges it as a secret (a live file --check passes could be refused at start, or the reverse)", n)
		}
	}
	for n := range shellPublic {
		if !goPublic[n] {
			t.Errorf("%s is in gen-secrets.sh PLATFORM_PUBLIC but config judges it as a secret (a live file --check passes would be refused at start)", n)
		}
	}
}

// The ops System page names every provider in plain words (apps/ops PlatformCredentialsPanel PROVIDER_LABEL): a
// provider added here without a label would show its bare id there (the voice gateway joined with beta A13).
func TestEveryCredentialProviderHasAnOpsLabel(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", "apps", "ops", "src", "pages", "system", "PlatformCredentialsPanel.tsx"))
	if err != nil {
		t.Skipf("ops app not available: %v", err)
	}
	for _, p := range CredentialProviders() {
		if !strings.Contains(string(b), "\n  "+p+": '") {
			t.Errorf("provider %s has no PROVIDER_LABEL in apps/ops PlatformCredentialsPanel.tsx", p)
		}
	}
}
