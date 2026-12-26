package all

import (
	"encoding"
	"fmt"
	"go/constant"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// The environment contract of owletly-core (config.txt): every OWLETLY_* name the non-test source holds as a
// constant, and what the two readers of the environment make of it. config.FromLookup (the server's configuration)
// and messaging.FromLookup (mail, SMS and team-chat transports) run over a recording lookup: from an empty environment
// (dev) and from OWLETLY_ENV=prod alone, with every variable they look up, every field and every derived value
// (Config's methods without arguments) and every validation error; then once per variable looked up, set to each of
// probeValues, with the fields and errors that differ from the base. A renamed variable, a changed default, a dropped
// parse or validation rule changes the file. Not covered: the few variables read outside these two (cmd/owletly's
// OWLETLY_LOG_FORMAT and OWLETLY_SIM_STATE_DIR, notify's OWLETLY_ALERT_TELEGRAM_*), which are in the name list only.

// probeValues are the values each variable is set to in turn: a word, a number (a flag, a count) and an https URL.
var probeValues = []string{"probe", "1", "https://probe.example:8443/x"}

// extraProbes are further values for a variable whose words and URLs above all fail one parse.
var extraProbes = map[string][]string{
	"OWLETLY_SMTP_URL":        {"smtp://probe@probe.example:587"},
	"OWLETLY_MAIL_BOUNCE_URL": {"pop3s://probe@probe.example:995"},
}

var envName = regexp.MustCompile(`^OWLETLY_[A-Z0-9_]+$`)

func shapeConfig(t *testing.T, _ *module.Deps) string {
	var b strings.Builder
	names := map[string]bool{}
	for _, p := range loadSource(t) {
		for _, tv := range p.info.Types {
			if tv.Value != nil && tv.Value.Kind() == constant.String && envName.MatchString(constant.StringVal(tv.Value)) {
				names[constant.StringVal(tv.Value)] = true
			}
		}
	}
	fmt.Fprintf(&b, "# %d OWLETLY_* names in the non-test source; then config.FromLookup and messaging.FromLookup over a recording\n", len(names))
	b.WriteString("# lookup: < a variable looked up, = a field or derived value (name()=…), ! a validation error; a probe block lists\n")
	b.WriteString("# what differs from its base (- base, + probe)\n")
	b.WriteString("names\n")
	for _, n := range slices.Sorted(maps.Keys(names)) {
		fmt.Fprintf(&b, "  %s\n", n)
	}

	readers := []struct {
		name string
		run  func(env map[string]string) (fields, errs []string, looked []string)
	}{
		{"config.FromLookup", func(env map[string]string) ([]string, []string, []string) {
			var looked []string
			c, err := config.FromLookup(func(k string) (string, bool) {
				looked = append(looked, k)
				v, ok := env[k]
				return v, ok
			})
			return flatten(reflect.ValueOf(c), ""), errorLines(err), looked
		}},
		{"messaging.FromLookup", func(env map[string]string) ([]string, []string, []string) {
			var looked []string
			c := messaging.FromLookup(func(k string) string {
				looked = append(looked, k)
				return env[k]
			})
			mode := map[bool]string{true: "live", false: "simulator"}[env["OWLETLY_ENV"] == "prod"]
			envOf := env["OWLETLY_ENV"]
			if envOf == "" {
				envOf = "dev"
			}
			return flatten(reflect.ValueOf(c), ""), errorLines(c.Validate(envOf, mode)), looked
		}},
	}
	for _, r := range readers {
		for _, base := range []map[string]string{{}, {"OWLETLY_ENV": "prod"}} {
			label0 := "dev"
			if len(base) > 0 {
				label0 = "prod (OWLETLY_ENV=prod; messaging: Validate(prod, live))"
			}
			fields, errs, looked := r.run(base)
			fmt.Fprintf(&b, "%s %s\n", r.name, label0)
			looked = uniqSorted(looked)
			for _, k := range looked {
				fmt.Fprintf(&b, "  < %s\n", k)
				if !names[k] {
					t.Errorf("snapshot tool: %s looks up %s, which is no constant of the source", r.name, k)
				}
			}
			for _, f := range fields {
				fmt.Fprintf(&b, "  = %s\n", f)
			}
			for _, e := range errs {
				fmt.Fprintf(&b, "  ! %s\n", e)
			}
			// each variable looked up, set to each probe value; a variable that only such a probe makes the reader look
			// up (OWLETLY_SMTP_PASSWORD once OWLETLY_SMTP_URL is a URL) is probed on top of it
			type probe struct{ keys, vals []string }
			queue := []probe{}
			queued := map[string]bool{}
			for _, k := range looked {
				queued[k] = true
				if _, set := base[k]; !set {
					for _, v := range append(slices.Clone(probeValues), extraProbes[k]...) {
						queue = append(queue, probe{[]string{k}, []string{v}})
					}
				}
			}
			for len(queue) > 0 {
				p := queue[0]
				queue = queue[1:]
				env := maps.Clone(base)
				var label []string
				for i, k := range p.keys {
					env[k] = p.vals[i]
					label = append(label, k+"="+p.vals[i])
				}
				pf, pe, pl := r.run(env)
				fmt.Fprintf(&b, "%s %s %s\n", r.name, strings.Fields(label0)[0], strings.Join(label, " "))
				for _, l := range lineDiff(fields, pf, "=") {
					fmt.Fprintf(&b, "  %s\n", l)
				}
				for _, l := range lineDiff(errs, pe, "!") {
					fmt.Fprintf(&b, "  %s\n", l)
				}
				for _, k := range uniqSorted(pl) {
					if queued[k] || len(p.keys) > 1 {
						continue
					}
					queued[k] = true
					fmt.Fprintf(&b, "  < %s\n", k)
					for _, v := range append(slices.Clone(probeValues), extraProbes[k]...) {
						queue = append(queue, probe{append(slices.Clone(p.keys), k), append(slices.Clone(p.vals), v)})
					}
				}
			}
		}
	}
	return b.String()
}

// errorLines splits a (joined) error into its lines, sorted.
func errorLines(err error) []string {
	if err == nil {
		return nil
	}
	lines := strings.Split(err.Error(), "\n")
	sort.Strings(lines)
	return lines
}

// lineDiff lists the lines only one side has: "- <mark> line" (base) and "+ <mark> line" (probe).
func lineDiff(base, probe []string, mark string) []string {
	in := func(s []string) map[string]bool {
		m := map[string]bool{}
		for _, l := range s {
			m[l] = true
		}
		return m
	}
	bm, pm := in(base), in(probe)
	var out []string
	for _, l := range base {
		if !pm[l] {
			out = append(out, "- "+mark+" "+l)
		}
	}
	for _, l := range probe {
		if !bm[l] {
			out = append(out, "+ "+mark+" "+l)
		}
	}
	return out
}

var errorType = reflect.TypeFor[error]()

// flatten writes every exported field of v as path=value (a map by sorted key, a slice by index) and, for a struct,
// every exported method without arguments that returns one value: path.Name()=value.
func flatten(v reflect.Value, path string) []string {
	var out []string
	leaf := func(s string) { out = append(out, path+"="+s) }
	if v.Type() == errorType {
		if v.IsNil() {
			leaf("nil")
		} else {
			leaf("error: " + strings.Join(errorLines(v.Interface().(error)), " | "))
		}
		return out
	}
	if v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer {
		if v.IsNil() {
			leaf("nil")
			return out
		}
		return flatten(v.Elem(), path)
	}
	if v.CanInterface() {
		switch x := v.Interface().(type) {
		case fmt.Stringer:
			leaf(x.String())
			return out
		case encoding.TextMarshaler:
			b, err := x.MarshalText()
			if err != nil {
				leaf("error: " + err.Error())
			} else {
				leaf(string(b))
			}
			return out
		}
	}
	join := func(name string) string {
		if path == "" {
			return name
		}
		return path + "." + name
	}
	switch v.Kind() {
	case reflect.Struct:
		ty := v.Type()
		for i := 0; i < ty.NumField(); i++ {
			if ty.Field(i).IsExported() {
				out = append(out, flatten(v.Field(i), join(ty.Field(i).Name))...)
			}
		}
		for i := 0; i < ty.NumMethod(); i++ {
			m := ty.Method(i)
			if m.Type.NumIn() != 1 || m.Type.NumOut() != 1 {
				continue
			}
			out = append(out, flatten(v.Method(i).Call(nil)[0], join(m.Name+"()"))...)
		}
	case reflect.Map:
		if v.Len() == 0 {
			leaf("{}")
			return out
		}
		keys := v.MapKeys()
		sort.Slice(keys, func(i, j int) bool { return fmt.Sprint(keys[i]) < fmt.Sprint(keys[j]) })
		for _, k := range keys {
			out = append(out, flatten(v.MapIndex(k), join(fmt.Sprint(k)))...)
		}
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			leaf("nil")
			return out
		}
		if v.Len() == 0 {
			leaf("[]")
			return out
		}
		if v.Type().Elem().Kind() == reflect.Uint8 {
			leaf(fmt.Sprintf("%d bytes", v.Len()))
			return out
		}
		for i := 0; i < v.Len(); i++ {
			out = append(out, flatten(v.Index(i), fmt.Sprintf("%s[%d]", path, i))...)
		}
	case reflect.String:
		leaf(fmt.Sprintf("%q", v.String()))
	default:
		leaf(fmt.Sprint(v.Interface()))
	}
	return out
}
