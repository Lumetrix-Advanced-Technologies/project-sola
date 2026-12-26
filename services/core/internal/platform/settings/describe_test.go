package settings

import (
	"encoding/json"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"reflect"
	"testing"
)

type describedRoute struct {
	Hosts []string `json:"hosts" min:"1" max:"3" unique:"true" elem.pattern:"^[a-z.]+$" elem.max:"40" default:"a.test,b.test" doc:"Hosts."`
}

type describedLimits struct {
	PerHour int     `json:"per_hour" min:"1" max:"100" default:"20"`
	Ratio   float64 `json:"ratio" xmin:"0" xmax:"1" default:"0.25"`
}

type described struct {
	Name   string                    `json:"name" min:"1" max:"80" pattern:"^[A-Z]" required:"true" default:"Shop" doc:"Shop name."`
	Mode   string                    `json:"mode" enum:"test,live" default:"test"`
	Codes  []int                     `json:"codes" elem.enum:"1,2,3" default:""`
	Token  string                    `json:"token" secret:"true" global:"true" check:"token_check"`
	Bps    int64                     `json:"bps,omitempty" const:"0" null:"true"`
	Prices map[string]int64          `json:"prices" keys:"^[A-Z]{3}$" max:"5" elem.min:"0" default:"BDT=100,USD=2"`
	Extra  map[string]any            `json:"extra" max:"40"`
	Routes map[string]describedRoute `json:"routes" default:"{\"BD\":{\"hosts\":[\"x.test\"]}}"`
	Limits describedLimits           `json:"limits" doc:"Limits."`
	Empty  struct {
		On *bool `json:"on"`
	} `json:"empty" default:""`
	Internal string `json:"-"`
	Computed string `json:"computed" schema:"-"`
	hidden   string // not exported: not a setting
}

func TestDescribe(t *testing.T) {
	_ = described{hidden: "skipped"}
	schema, defaults := Describe[described]()
	want := map[string]any{"type": "object", "additionalProperties": false, "required": []any{"name"},
		"properties": map[string]any{
			"name":  map[string]any{"type": "string", "minLength": 1, "maxLength": 80, "pattern": "^[A-Z]", "description": "Shop name."},
			"mode":  map[string]any{"type": "string", "enum": []any{"test", "live"}},
			"codes": map[string]any{"type": "array", "items": map[string]any{"type": "integer", "enum": []any{1, 2, 3}}},
			"token": map[string]any{"type": "string", "writeOnly": true, "format": "password", "x-global-only": true,
				"x-check": "token_check"},
			"bps": map[string]any{"type": []any{"integer", "null"}, "const": 0},
			"prices": map[string]any{"type": "object", "maxProperties": 5, "propertyNames": map[string]any{"pattern": "^[A-Z]{3}$"},
				"additionalProperties": map[string]any{"type": "integer", "minimum": 0}},
			"extra": map[string]any{"type": "object", "maxProperties": 40},
			"routes": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "object",
				"additionalProperties": false, "properties": map[string]any{
					"hosts": map[string]any{"type": "array", "minItems": 1, "maxItems": 3, "uniqueItems": true, "description": "Hosts.",
						"items": map[string]any{"type": "string", "pattern": "^[a-z.]+$", "maxLength": 40}}}}},
			"limits": map[string]any{"type": "object", "additionalProperties": false, "description": "Limits.",
				"properties": map[string]any{
					"per_hour": map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
					"ratio":    map[string]any{"type": "number", "exclusiveMinimum": 0.0, "exclusiveMaximum": 1.0},
				}},
			"empty": map[string]any{"type": "object", "additionalProperties": false,
				"properties": map[string]any{"on": map[string]any{"type": "boolean"}}},
		}}
	if !reflect.DeepEqual(schema, want) {
		t.Errorf("schema\n got %s\nwant %s", jsonText(t, schema), jsonText(t, want))
	}
	wantDefaults := map[string]any{"name": "Shop", "mode": "test", "codes": []any{},
		"prices": map[string]any{"BDT": 100, "USD": 2},
		"routes": map[string]any{"BD": map[string]any{"hosts": []any{"x.test"}}},
		"limits": map[string]any{"per_hour": 20, "ratio": 0.25},
		"empty":  map[string]any{}}
	if !reflect.DeepEqual(defaults, wantDefaults) {
		t.Errorf("defaults\n got %s\nwant %s", jsonText(t, defaults), jsonText(t, wantDefaults))
	}
	// the defaults satisfy the schema, as Register requires
	must.NoErr(t, NewStore(nil, nil, 0).Register("described", schema, defaults))
}

func TestDescribeOptions(t *testing.T) {
	schema, defaults := Describe[described](
		Node("extra", map[string]any{"type": "object", "maxProperties": 1}),
		Node("added", map[string]any{"type": "integer"}),
		Merge("routes{}.hosts[]", map[string]any{"minLength": 3}),
		Merge("limits.per_hour", map[string]any{"maximum": 50}),
		Include[describedLimits](),
		Default("limits.per_hour", 7),
		Default("deep.er", true),
	)
	props := schema["properties"].(map[string]any)
	if !reflect.DeepEqual(props["extra"], map[string]any{"type": "object", "maxProperties": 1}) || props["added"] == nil {
		t.Errorf("Node: extra %v added %v", props["extra"], props["added"])
	}
	hosts := props["routes"].(map[string]any)["additionalProperties"].(map[string]any)["properties"].(map[string]any)["hosts"].(map[string]any)
	if hosts["items"].(map[string]any)["minLength"] != 3 {
		t.Errorf("Merge through a map and a slice: %v", hosts)
	}
	if props["limits"].(map[string]any)["properties"].(map[string]any)["per_hour"].(map[string]any)["maximum"] != 50 {
		t.Error("Merge did not replace the limit")
	}
	if props["per_hour"] == nil || defaults["ratio"] != 0.25 {
		t.Errorf("Include: %v %v", props["per_hour"], defaults["ratio"])
	}
	if defaults["limits"].(map[string]any)["per_hour"] != 7 || !reflect.DeepEqual(defaults["deep"], map[string]any{"er": true}) {
		t.Errorf("Default: %v %v", defaults["limits"], defaults["deep"])
	}
}

func TestDefaultsOf(t *testing.T) {
	d := DefaultsOf[described]()
	if d.Name != "Shop" || d.Mode != "test" || d.Prices["USD"] != 2 || d.Limits.PerHour != 20 || d.Limits.Ratio != 0.25 ||
		len(d.Routes["BD"].Hosts) != 1 || d.Codes == nil {
		t.Fatalf("%+v", d)
	}
	if DefaultsOf[described](Default("mode", "live")).Mode != "live" {
		t.Fatal("options")
	}
	// a fresh value each time: decoding into one must not change the next
	d.Routes["BD"].Hosts[0] = "changed"
	if DefaultsOf[described]().Routes["BD"].Hosts[0] != "x.test" {
		t.Fatal("DefaultsOf shares its values")
	}
}

func TestDescribeRefusesWhatItCannotSay(t *testing.T) {
	for name, fn := range map[string]func(){
		"a channel": func() {
			Describe[struct {
				C chan int `json:"c"`
			}]()
		},
		"a bad number": func() {
			Describe[struct {
				N int `json:"n" min:"one"`
			}]()
		},
		"a bad JSON default": func() {
			Describe[struct {
				M map[string]int `json:"m" default:"{"`
			}]()
		},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			fn()
		}()
	}
}

func jsonText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	must.NoErr(t, err)
	return string(b)
}
