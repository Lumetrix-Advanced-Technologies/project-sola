package all

import (
	"sort"
	"strings"
	"testing"
)

// A setting's description is what ops shows next to it, so one that resolves to the console's or ops console's origin
// names the variable that sets it, not only the label guess (WEB-4, EDGE-3: OWLETLY_CONSOLE_URL and OWLETLY_OPS_URL),
// and none promises a fallback to the checkout's host for the API origin, which prod no longer has (EDGE-8:
// OWLETLY_PUBLIC_API_URL is required there).
func TestSettingDocsNameTheConfiguredOrigins(t *testing.T) {
	rules := []struct{ says, mustSay, why string }{
		{"app.<domain>", "OWLETLY_CONSOLE_URL", "the console's origin is OWLETLY_CONSOLE_URL; app.<domain> is only its fallback"},
		{"ops.<domain>", "OWLETLY_OPS_URL", "the ops console's origin is OWLETLY_OPS_URL; ops.<domain> is only its fallback"},
	}
	forbidden := []struct{ says, why string }{
		{"OWLETLY_PUBLIC_API_URL, else OWLETLY_PUBLIC_BASE_URL", "OWLETLY_PUBLIC_API_URL is required in prod; there is no checkout-host fallback"},
		{"the console being app.<domain>", "the console's origin is OWLETLY_CONSOLE_URL"},
	}
	for _, mod := range Modules() {
		m := mod.Manifest()
		if m.Settings.Schema == nil {
			continue
		}
		docs := map[string]string{}
		collectDescriptions(m.ID, m.Settings.Schema, docs)
		keys := make([]string, 0, len(docs))
		for k := range docs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			d := docs[k]
			for _, r := range rules {
				if strings.Contains(d, r.says) && !strings.Contains(d, r.mustSay) {
					t.Errorf("%s: description says %q without %s (%s): %q", k, r.says, r.mustSay, r.why, d)
				}
			}
			for _, f := range forbidden {
				if strings.Contains(d, f.says) {
					t.Errorf("%s: description says %q (%s): %q", k, f.says, f.why, d)
				}
			}
		}
	}
}

// collectDescriptions walks a JSON schema and records every property's description under its dotted path.
func collectDescriptions(path string, schema map[string]any, out map[string]string) {
	props, _ := schema["properties"].(map[string]any)
	for name, raw := range props {
		p, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if d, ok := p["description"].(string); ok {
			out[path+"."+name] = d
		}
		collectDescriptions(path+"."+name, p, out)
		if items, ok := p["items"].(map[string]any); ok {
			collectDescriptions(path+"."+name+"[]", items, out)
		}
	}
}
