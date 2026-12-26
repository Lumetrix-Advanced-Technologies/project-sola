package settings

import "strings"

// What a module's own settings write (PUT /v1/<module>/settings) repeats around Set.

// KeepMasked keeps the stored secrets of a patch's credentials (patch[key], provider → field → value) that the
// settings view showed masked and the form sent back as they were (a value starting with "•"): the layer's value is
// kept, or the field is dropped so a lower layer's shows.
func KeepMasked(patch, layer map[string]any, key string) {
	creds, ok := patch[key].(map[string]any)
	if !ok {
		return
	}
	old, _ := layer[key].(map[string]any)
	for prov, kv := range creds {
		fields, ok := kv.(map[string]any)
		if !ok {
			continue
		}
		oldProv, _ := old[prov].(map[string]any)
		for k, v := range fields {
			if s, ok := v.(string); ok && strings.HasPrefix(s, "•") {
				if ov, ok := oldProv[k]; ok {
					fields[k] = ov
				} else {
					delete(fields, k)
				}
			}
		}
	}
}
