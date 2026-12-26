package module

import (
	"context"
	"encoding/json"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"io/fs"
	"strings"
	"testing"
)

type fake struct{ m Manifest }

func (f fake) Manifest() Manifest                { return f.m }
func (f fake) Migrations() fs.FS                 { return nil }
func (f fake) Init(context.Context, *Deps) error { return nil }

func mod(id string, deps ...string) Module {
	return fake{Manifest{ID: id, Product: id, Name: "owletly " + id, Version: "0.1.0", Tier: TierCore, DependsOn: deps}}
}

func TestRegistryTopologicalOrder(t *testing.T) {
	// input order deliberately reversed
	r, err := NewRegistry(mod("closer", "crm", "sales"), mod("sales", "crm", "stock"), mod("stock", "identity"),
		mod("crm", "identity"), mod("identity"))
	must.NoErr(t, err)
	pos := map[string]int{}
	for i, id := range r.IDs() {
		pos[id] = i
	}
	for _, m := range r.Modules() {
		for _, d := range m.Manifest().DependsOn {
			if pos[d] > pos[m.Manifest().ID] {
				t.Fatalf("%s initialised before its dependency %s: %v", m.Manifest().ID, d, r.IDs())
			}
		}
	}
	if r.IDs()[0] != "identity" {
		t.Fatalf("order %v", r.IDs())
	}
	if _, ok := r.Get("sales"); !ok {
		t.Fatal("Get(sales) failed")
	}
	if _, ok := r.Get("nope"); ok {
		t.Fatal("Get(nope) succeeded")
	}
	if len(r.Manifests()) != 5 {
		t.Fatal("Manifests() length")
	}
}

func TestRegistryDeterministicTieBreak(t *testing.T) {
	r := MustRegistry(mod("bbb"), mod("aaa"), mod("ccc"))
	if got := strings.Join(r.IDs(), ","); got != "bbb,aaa,ccc" {
		t.Fatalf("independent modules must keep input order, got %s", got)
	}
}

func TestRegistryErrors(t *testing.T) {
	_, err := NewRegistry(mod("aa", "bb"), mod("bb", "cc"), mod("cc", "aa"))
	if err == nil || !strings.Contains(err.Error(), "cycle") || !strings.Contains(err.Error(), "->") {
		t.Fatalf("cycle err = %v", err)
	}
	if _, err := NewRegistry(mod("aa", "missing")); err == nil || !strings.Contains(err.Error(), "not registered") {
		t.Fatalf("missing dep err = %v", err)
	}
	r, err := NewRegistryWith(Options{IgnoreMissingDeps: true}, mod("aa", "missing"))
	if err != nil || len(r.IDs()) != 1 {
		t.Fatalf("IgnoreMissingDeps: %v", err)
	}
	if _, err := NewRegistry(mod("aa"), mod("aa")); err == nil {
		t.Fatal("duplicate id accepted")
	}
	if _, err := NewRegistry(mod("aa", "aa")); err == nil {
		t.Fatal("self dependency accepted")
	}
}

func TestValidateManifest(t *testing.T) {
	good := Manifest{ID: "books", Product: "books", Name: "owlERP Books", Version: "1.2.3", Tier: TierCore, Color: "#0E8C7E",
		Permissions: []Permission{{Key: "books.journal.post"}}, Flags: []FlagSpec{{Key: "books.multi_currency"}},
		Actions:   []ActionSpec{{Key: "books.close_period", Title: "Close", Scope: ScopeTenant}},
		Publishes: []string{"books.invoice.issued"}}
	must.NoErr(t, ValidateManifest(good))
	bad := []func(m *Manifest){
		func(m *Manifest) { m.ID = "Books" },
		func(m *Manifest) { m.Version = "v1" },
		func(m *Manifest) { m.Tier = "gold" },
		func(m *Manifest) { m.Color = "teal" },
		func(m *Manifest) { m.Permissions = []Permission{{Key: "stock.item.read"}} },
		func(m *Manifest) { m.Flags = []FlagSpec{{Key: "multi_currency"}} },
		func(m *Manifest) { m.Actions = []ActionSpec{{Key: "books.x", Title: "x", Scope: "everywhere"}} },
		func(m *Manifest) { m.Publishes = []string{"books.invoice"} },
		func(m *Manifest) { m.Permissions = append(m.Permissions, Permission{Key: "books.journal.post"}) },
	}
	for i, mut := range bad {
		m := good
		m.Permissions = append([]Permission(nil), good.Permissions...)
		mut(&m)
		if err := ValidateManifest(m); err == nil {
			t.Errorf("case %d: invalid manifest accepted: %+v", i, m)
		}
	}
}

func TestPermissionKeysAndCapabilities(t *testing.T) {
	a := fake{Manifest{ID: "aa", Product: "aa", Name: "a", Version: "0.1.0", Tier: TierCore,
		Permissions: []Permission{{Key: "aa.x.read"}, {Key: "aa.x.write"}}}}
	r := MustRegistry(a)
	if got := strings.Join(r.PermissionKeys(), ","); got != "aa.x.read,aa.x.write" {
		t.Fatal(got)
	}
	if c := CapabilitiesOf(a); c.Router || c.Seeder || c.Migrations {
		t.Fatalf("caps %+v", c)
	}
}

// Registry.Invoke's audit never stores a shown-once value (one-time passwords, recovery codes, secrets).
func TestRedactShownOnce(t *testing.T) {
	got := RedactShownOnce(map[string]any{"email": "a@b.test", "temporary_password": "Tmp-1", "nested": []any{
		map[string]any{"recovery_codes": []string{"x"}, "secret": "owletly_sk_1", "keep": 1}}})
	b, _ := json.Marshal(got)
	s := string(b)
	for _, leak := range []string{"Tmp-1", `"x"`, "owletly_sk_1"} {
		if strings.Contains(s, leak) {
			t.Fatalf("leaked %s: %s", leak, s)
		}
	}
	if !strings.Contains(s, "a@b.test") || !strings.Contains(s, `"keep":1`) {
		t.Fatalf("dropped data: %s", s)
	}
}

// MustRegistry is NewRegistry that panics.
func MustRegistry(mods ...Module) *Registry {
	r, err := NewRegistry(mods...)
	if err != nil {
		panic(err)
	}
	return r
}
