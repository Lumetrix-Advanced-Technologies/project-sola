package all

import (
	"testing"

	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
)

// Every module's settings: the schema compiles, the defaults satisfy it, every default is a property of the schema and
// every property has a default. (Since compaction R1 for every module, in place of the copies in the modules' own
// manifest tests, which keep their module's own defaults.)
func TestSettingsSchemasCoverTheirDefaults(t *testing.T) {
	noDefault := map[string]bool{"payments.providers_enabled": true} // no default on purpose: unset is the country pack's providers (payments settings.go)

	for _, mod := range Modules() {
		m := mod.Manifest()
		if m.Settings.Schema == nil {
			continue
		}
		sch, err := jsonschemax.Compile("settings/"+m.ID, m.Settings.Schema)
		if err != nil {
			t.Errorf("%s settings schema: %v", m.ID, err)
			continue
		}
		if err := sch.Validate(m.Settings.Defaults); err != nil {
			t.Errorf("%s defaults do not satisfy the schema: %v", m.ID, err)
		}
		props, _ := m.Settings.Schema["properties"].(map[string]any)
		for k := range m.Settings.Defaults {
			if _, ok := props[k]; !ok {
				t.Errorf("%s default %q is not in the schema", m.ID, k)
			}
		}
		for k := range props {
			if _, ok := m.Settings.Defaults[k]; !ok && !noDefault[m.ID+"."+k] {
				t.Errorf("%s schema property %q has no default", m.ID, k)
			}
		}
	}
}
