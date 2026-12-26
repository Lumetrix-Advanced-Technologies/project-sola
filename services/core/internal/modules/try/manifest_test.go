package try

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/module"
)

func TestSettingsSchemaValidatesItsOwnDefaults(t *testing.T) {
	sch, err := jsonschemax.Compile("try-settings", New().Manifest().Settings.Schema)
	if err != nil {
		t.Fatalf("settings schema does not compile: %v", err)
	}
	if err := sch.Validate(New().Manifest().Settings.Defaults); err != nil {
		t.Fatalf("defaults violate the schema: %v", err)
	}
	// and the typed struct decodes every default key (no key is silently dropped by a typo)
	b, _ := json.Marshal(New().Manifest().Settings.Defaults)
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	var cfg Settings
	if err := dec.Decode(&cfg); err != nil {
		t.Fatalf("defaults do not decode into Settings: %v", err)
	}
	// BUG-0624: no accent by default: the shopper page stays neutral ink, never owlXR indigo (D-587)
	if cfg.MaxAssetMB != 20 || cfg.ShareLinkTTLHours != 168 || len(cfg.EnabledKinds) != 6 || cfg.ViewerTheme.Primary != "" {
		t.Fatalf("spec defaults wrong: %+v", cfg)
	}
	// every Settings field has a default and a schema property
	props := New().Manifest().Settings.Schema["properties"].(map[string]any)
	def := New().Manifest().Settings.Defaults
	for k := range props {
		if _, ok := def[k]; !ok {
			t.Errorf("schema property %q has no default", k)
		}
	}
	for k := range def {
		if _, ok := props[k]; !ok {
			t.Errorf("default %q has no schema property", k)
		}
	}
	// the schema rejects values the service relies on being sane
	bad := []map[string]any{
		{"max_asset_mb": 0}, {"max_asset_mb": 201}, {"enabled_kinds": []any{"mp4"}}, {"enabled_kinds": []any{"glb", "glb"}},
		{"share_link_ttl_hours": 0}, {"viewer_theme": map[string]any{"primary": "red"}}, {"viewer_theme": map[string]any{"environment": "disco"}},
		{"link_path_prefix": "try"}, {"public_base_url": "ftp://x"}, {"unknown_key": 1}, {"session_retention_days": 3},
		{"asset_host_allowlist": []any{"bad host"}},
	}
	for _, b := range bad {
		doc := map[string]any{}
		for k, v := range New().Manifest().Settings.Defaults {
			doc[k] = v
		}
		for k, v := range b {
			doc[k] = v
		}
		if err := sch.Validate(doc); err == nil {
			t.Errorf("schema accepted %v", b)
		}
	}
	// a shop's own accent, and none (neutral ink), are both valid
	for _, primary := range []string{"#F26B0F", ""} {
		doc := map[string]any{}
		for k, v := range New().Manifest().Settings.Defaults {
			doc[k] = v
		}
		theme := map[string]any{}
		for k, v := range New().Manifest().Settings.Defaults["viewer_theme"].(map[string]any) {
			theme[k] = v
		}
		theme["primary"] = primary
		doc["viewer_theme"] = theme
		if err := sch.Validate(doc); err != nil {
			t.Errorf("schema refused primary %q: %v", primary, err)
		}
	}
}

func TestManifest(t *testing.T) {
	m := New().Manifest()
	if err := module.ValidateManifest(m); err != nil {
		t.Fatalf("manifest invalid: %v", err)
	}
	if m.ID != "try" || m.Product != "xr" || m.Tier != module.TierExtension || m.Color != "#5048E0" {
		t.Fatalf("identity: %+v", m)
	}
	if len(m.DependsOn) != 1 || m.DependsOn[0] != "stock" {
		t.Fatalf("depends on %v", m.DependsOn)
	}
	has := func(keys []string, want string) bool {
		for _, k := range keys {
			if k == want {
				return true
			}
		}
		return false
	}
	var perms, flags, actions []string
	for _, p := range m.Permissions {
		perms = append(perms, p.Key)
	}
	for _, f := range m.Flags {
		flags = append(flags, f.Key)
	}
	for _, a := range m.Actions {
		actions = append(actions, a.Key)
	}
	for _, p := range []string{"try.read", "try.asset.manage"} { // the spec's two permissions
		if !has(perms, p) {
			t.Errorf("permission %s missing: %v", p, perms)
		}
	}
	for _, f := range []string{"try.face_ar", FlagViewer3D} {
		if !has(flags, f) {
			t.Errorf("flag %s missing: %v", f, flags)
		}
	}
	for _, a := range []string{"try.purge_expired_links", "try.validate_assets"} {
		if !has(actions, a) {
			t.Errorf("action %s missing: %v", a, actions)
		}
	}
	for _, f := range m.Flags {
		if f.Key == "try.face_ar" && f.Default {
			t.Error("try.face_ar is a horizon flag: it must default off")
		}
		if f.Key == FlagViewer3D && !f.Default {
			t.Error("the 3D viewer must default on")
		}
	}
	// every published event is declared, valid and unique; consumed events are not published by us
	pub := map[string]bool{}
	for _, e := range m.Publishes {
		if pub[e] {
			t.Errorf("duplicate published event %s", e)
		}
		pub[e] = true
	}
	for _, e := range []string{EventAssetPublished, EventAssetFailed} { // the event catalog's two
		if !pub[e] {
			t.Errorf("catalog event %s is not published", e)
		}
	}
	for _, e := range m.Consumes {
		if pub[e] {
			t.Errorf("consumes its own event %s", e)
		}
	}
	if len(m.Consumes) != len(consumedEvents()) || len(m.Publishes) != len(publishedEvents()) {
		t.Error("manifest lists differ from the code constants")
	}
	// action input schemas compile
	for _, a := range m.Actions {
		if a.InputSchema == nil {
			continue
		}
		if _, err := jsonschemax.Compile("try-action-"+a.Key, a.InputSchema); err != nil {
			t.Errorf("action %s input schema: %v", a.Key, err)
		}
	}
	// the migrations are embedded, numbered and forward-only
	files, err := fs.ReadDir(New().Migrations(), "migrations")
	if err != nil || len(files) < 2 || files[0].Name() != "0001_schema.sql" {
		t.Fatalf("migrations = %v err=%v", files, err)
	}
}
