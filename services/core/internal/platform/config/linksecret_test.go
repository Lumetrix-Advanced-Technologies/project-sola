package config

import (
	"slices"
	"strings"
	"testing"
)

// BUG-0479: OWLETLY_LINK_SECRET_PREVIOUS lists earlier link secrets for verification during a rotation. Unset keeps
// today's behaviour; an entry must meet the current secret's bar (32 characters; in prod no dev secret and no other
// owletly secret) and differ from the current secret. Errors never echo a secret.
func TestLinkSecretPrevious(t *testing.T) {
	c, err := FromLookup(lookup(prodEnv()))
	if err != nil || len(c.LinkSecretPrevious) != 0 || !slices.Equal(c.LinkSecrets(), []string{strings.Repeat("l", 40)}) {
		t.Fatalf("unset: %v %v", c.LinkSecrets(), err)
	}
	old1, old2 := strings.Repeat("o", 40), strings.Repeat("q", 40)
	c, err = FromLookup(lookup(with(prodEnv(), "OWLETLY_LINK_SECRET_PREVIOUS", " "+old1+", ,"+old2+" ")))
	if err != nil || !slices.Equal(c.LinkSecrets(), []string{strings.Repeat("l", 40), old1, old2}) {
		t.Fatalf("two previous secrets: %v %v", c.LinkSecrets(), err)
	}
	for name, v := range map[string]string{
		"the current secret": strings.Repeat("l", 40),
		"too short":          "short-previous-secret",
		"the dev secret":     DevLinkSecret,
		"a dev-only secret":  "dev-only-" + strings.Repeat("x", 40),
		"the JWT secret":     strings.Repeat("j", 40),
		"the PII pepper":     strings.Repeat("p", 40),
	} {
		_, err := FromLookup(lookup(with(prodEnv(), "OWLETLY_LINK_SECRET_PREVIOUS", old1+","+v)))
		if err == nil || !strings.Contains(err.Error(), "OWLETLY_LINK_SECRET_PREVIOUS: entry 2") {
			t.Errorf("%s accepted as a previous secret in prod: %v", name, err)
		} else if strings.Contains(err.Error(), v) {
			t.Errorf("%s: the error echoes the secret: %v", name, err)
		}
	}
	// dev: the current secret is refused there too (it would be pointless), a short one as well
	if _, err := FromLookup(lookup(map[string]string{"OWLETLY_LINK_SECRET_PREVIOUS": DevLinkSecret})); err == nil {
		t.Fatal("dev: the current secret accepted as a previous one")
	}
}
