package settings

import (
	"reflect"
	"testing"
)

func TestKeepMasked(t *testing.T) {
	layer := map[string]any{"credentials": map[string]any{"bkash": map[string]any{"app_secret": "stored", "username": "u"}}}
	patch := map[string]any{"credentials": map[string]any{
		"bkash":  map[string]any{"app_secret": "••••ored", "username": "new"}, // the masked secret sent back as shown
		"nagad":  map[string]any{"private_key": "••••0001"},                   // masked, but this layer stores none
		"broken": "not an object",
	}, "other": "•kept"}
	KeepMasked(patch, layer, "credentials")
	want := map[string]any{"credentials": map[string]any{
		"bkash":  map[string]any{"app_secret": "stored", "username": "new"},
		"nagad":  map[string]any{},
		"broken": "not an object",
	}, "other": "•kept"}
	if !reflect.DeepEqual(patch, want) {
		t.Fatalf("patch %v, want %v", patch, want)
	}
	KeepMasked(map[string]any{}, layer, "credentials") // no credentials in the patch: nothing to do
}
