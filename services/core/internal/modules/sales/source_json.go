package sales

import (
	"encoding/json"
	"reflect"
	"strings"

	"github.com/patihash/owletly/core/internal/contracts"
)

// Order source (sales.orders.source jsonb) round trip without field loss (2026-12-04). During a rolling deploy an
// older worker loads an order a newer one wrote: keys it does not know (a new source field, a new
// source.marketplace field) are kept aside on decode and written back on encode, so re-saving the order (any status
// change) never drops them. Known keys always come from the struct (a cleared field stays cleared).

// jsonKeys lists the JSON names of a struct's exported fields.
func jsonKeys(v any) map[string]bool {
	out := map[string]bool{}
	t := reflect.TypeOf(v)
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out[name] = true
	}
	return out
}

var (
	sourceKnownKeys      = jsonKeys(Source{})
	marketplaceKnownKeys = jsonKeys(contracts.MarketplaceRef{})
)

// sourceWire is Source without its methods (plain encoding of the known fields).
type sourceWire Source

// unknownKeys returns the keys of raw (a JSON object) that known does not list.
func unknownKeys(raw json.RawMessage, known map[string]bool) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	var out map[string]json.RawMessage
	for k, v := range m {
		if !known[k] {
			if out == nil {
				out = map[string]json.RawMessage{}
			}
			out[k] = v
		}
	}
	return out
}

// merge adds extra's keys to the encoded object b (known keys in b win).
func merge(b []byte, extra map[string]json.RawMessage) ([]byte, error) {
	if len(extra) == 0 {
		return b, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	for k, v := range extra {
		if _, ok := m[k]; !ok {
			m[k] = v
		}
	}
	return json.Marshal(m)
}

// UnmarshalJSON decodes the known fields and keeps the unknown keys (also inside "marketplace").
func (s *Source) UnmarshalJSON(b []byte) error {
	var w sourceWire
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*s = Source(w)
	s.extra = unknownKeys(b, sourceKnownKeys)
	s.marketplaceExtra = nil
	var top map[string]json.RawMessage
	if json.Unmarshal(b, &top) == nil {
		if mp, ok := top["marketplace"]; ok && len(mp) > 0 && mp[0] == '{' {
			s.marketplaceExtra = unknownKeys(mp, marketplaceKnownKeys)
		}
	}
	return nil
}

// MarshalJSON encodes the known fields and writes the kept unknown keys back.
func (s Source) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(sourceWire(s))
	if err != nil {
		return nil, err
	}
	if len(s.marketplaceExtra) > 0 && s.Marketplace != nil {
		mp, err := json.Marshal(s.Marketplace)
		if err != nil {
			return nil, err
		}
		if mp, err = merge(mp, s.marketplaceExtra); err != nil {
			return nil, err
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, err
		}
		m["marketplace"] = mp
		if b, err = json.Marshal(m); err != nil {
			return nil, err
		}
	}
	return merge(b, s.extra)
}
